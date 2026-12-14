package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	nethttp "net/http"
	"slices"
	"strings"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"

	speedhttp "github.com/vislake/speed/pkg/http"
	"github.com/vislake/speed/pkg/tenant"
)

// tool is one tool a server offers, built once from an exported operation and
// read-only after Init.
type tool struct {
	def      *mcpsdk.Tool
	target   target
	tenanted bool
	catalog  tenant.Catalog
	call     func(call) (*mcpsdk.CallToolResult, error)
}

// target is the operation a tool replays: the endpoint and absolute path
// template its Spec gives, and the parameters the tool's arguments fill.
type target struct {
	module     string
	endpoint   string
	method     string
	path       string
	pathParams []string
	query      []string
	body       bool
	// stream reports that the operation's success response is
	// text/event-stream, so a call is a push tool call.
	stream bool
}

// call is one tool call: the MCP HTTP request it arrived on, the arguments, the
// SDK handler context the progress notifications must use, the session they
// route through, and the caller's progress token.
type call struct {
	request       *nethttp.Request
	args          json.RawMessage
	ctx           context.Context
	session       *mcpsdk.ServerSession
	progressToken any
}

// handlerFor binds the tool to the MCP request it is called under. While call
// is nil, every call answers the placeholder error result. A push tool call is
// checked for its protocol version and progress token before any replay.
func (t *tool) handlerFor(r *nethttp.Request) mcpsdk.ToolHandler {
	return func(ctx context.Context, request *mcpsdk.CallToolRequest) (*mcpsdk.CallToolResult, error) {
		if t.call == nil {
			return &mcpsdk.CallToolResult{
				IsError: true,
				Content: []mcpsdk.Content{&mcpsdk.TextContent{Text: "the tool is not available"}},
			}, nil
		}
		c := call{request: r, ctx: ctx, session: request.Session}
		if request.Params != nil {
			c.args = request.Params.Arguments
			c.progressToken = request.Params.GetProgressToken()
		}
		if t.target.stream {
			if refusal := pushCallRefusal(request.ProtocolVersion(), c.progressToken); refusal != "" {
				return errorResult(refusal), nil
			}
		}
		return t.call(c)
	}
}

// toolExtensionMembers are the members an x-speed-mcp extension takes. The
// extension is decoded strictly: another member is a malformed extension.
var toolExtensionMembers = []string{
	"servers", "description", "read_only", "destructive", "idempotent", "open_world",
}

// requiredToolExtensionMembers are the members every extension states. A missing
// hint is not read as its zero value, because a missing destructive hint read as
// false would present a destructive operation as safe.
var requiredToolExtensionMembers = []string{"servers", "read_only", "destructive", "idempotent"}

// decodeToolExtension reads an operation's x-speed-mcp extension strictly. It
// returns the reason the extension is malformed, or "" when it is usable.
func decodeToolExtension(raw json.RawMessage) (speedhttp.ToolExtension, string) {
	members, reason := extensionMembers(raw)
	if reason != "" {
		return speedhttp.ToolExtension{}, reason
	}
	var unknown []string
	for name := range members {
		if !slices.Contains(toolExtensionMembers, name) {
			unknown = append(unknown, name)
		}
	}
	if len(unknown) > 0 {
		return speedhttp.ToolExtension{}, fmt.Sprintf(
			"the x-speed-mcp extension gives %s, which %s not among the members it takes: %s",
			quotedList(slices.Sorted(slices.Values(unknown))), pluralVerb(len(unknown)),
			quotedList(slices.Clone(toolExtensionMembers)))
	}
	for _, required := range requiredToolExtensionMembers {
		if _, ok := members[required]; !ok {
			return speedhttp.ToolExtension{}, fmt.Sprintf(
				"the x-speed-mcp extension has no %q member, and every hint it resolves is "+
					"written", required)
		}
	}
	servers, ok := decodeMember[[]string](members["servers"])
	if !ok {
		return speedhttp.ToolExtension{}, `the "servers" member is not a list of server names`
	}
	if len(servers) == 0 {
		return speedhttp.ToolExtension{}, `the "servers" member names no server, and a tool is offered to at least one`
	}
	seen := make(map[string]bool, len(servers))
	for _, server := range servers {
		if seen[server] {
			return speedhttp.ToolExtension{}, fmt.Sprintf(
				"the server name %q is named more than once", server)
		}
		seen[server] = true
		if !validServerName(server) {
			return speedhttp.ToolExtension{}, fmt.Sprintf(
				"the server name %q is not lowercase letters, digits and \"-\", starting with "+
					"a letter", server)
		}
	}
	extension := speedhttp.ToolExtension{Servers: servers}
	if raw, ok := members["description"]; ok {
		description, valid := decodeMember[string](raw)
		if !valid {
			return speedhttp.ToolExtension{}, `the "description" member is not a string`
		}
		extension.Description = description
	}
	if readOnly, valid := decodeMember[bool](members["read_only"]); valid {
		extension.ReadOnly = readOnly
	} else {
		return speedhttp.ToolExtension{}, `the "read_only" member is not a boolean`
	}
	if destructive, valid := decodeMember[bool](members["destructive"]); valid {
		extension.Destructive = destructive
	} else {
		return speedhttp.ToolExtension{}, `the "destructive" member is not a boolean`
	}
	if idempotent, valid := decodeMember[bool](members["idempotent"]); valid {
		extension.Idempotent = idempotent
	} else {
		return speedhttp.ToolExtension{}, `the "idempotent" member is not a boolean`
	}
	if raw, ok := members["open_world"]; ok {
		openWorld, valid := decodeMember[bool](raw)
		if !valid {
			return speedhttp.ToolExtension{}, `the "open_world" member is not a boolean`
		}
		extension.OpenWorld = &openWorld
	}
	return extension, ""
}

// extensionMembers reads the top-level members of the extension object. A
// repeated member is refused, because a last-wins read would hide the first
// value.
func extensionMembers(raw json.RawMessage) (map[string]json.RawMessage, string) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	token, err := decoder.Token()
	if err != nil {
		return nil, fmt.Sprintf("the x-speed-mcp extension is not a JSON object: %v", err)
	}
	if token == nil {
		return nil, "the x-speed-mcp extension is null, and it has to be a JSON object"
	}
	delim, ok := token.(json.Delim)
	if !ok || delim != '{' {
		return nil, "the x-speed-mcp extension is not a JSON object"
	}
	members := make(map[string]json.RawMessage)
	for decoder.More() {
		key, err := decoder.Token()
		if err != nil {
			return nil, fmt.Sprintf("the x-speed-mcp extension is not a JSON object: %v", err)
		}
		name, ok := key.(string)
		if !ok {
			return nil, "the x-speed-mcp extension is not a JSON object"
		}
		if _, repeated := members[name]; repeated {
			return nil, fmt.Sprintf(
				"the x-speed-mcp extension states the member %q more than once", name)
		}
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return nil, fmt.Sprintf("the x-speed-mcp extension is not a JSON object: %v", err)
		}
		members[name] = value
	}
	if _, err := decoder.Token(); err != nil {
		return nil, fmt.Sprintf("the x-speed-mcp extension is not a JSON object: %v", err)
	}
	if _, err := decoder.Token(); err != io.EOF {
		return nil, "the x-speed-mcp extension is not a JSON object"
	}
	return members, ""
}

// nullLiteral is what JSON writes for null; a member written as null is not a
// value of the member's type.
const nullLiteral = "null"

// decodeMember reads one extension member. A member written as null, or of the
// wrong JSON type, is rejected rather than read as a zero value.
func decodeMember[T any](raw json.RawMessage) (T, bool) {
	var value T
	if bytes.Equal(bytes.TrimSpace(raw), []byte(nullLiteral)) {
		return value, false
	}
	if err := json.Unmarshal(raw, &value); err != nil {
		return value, false
	}
	return value, true
}

// buildTool builds one tool from an exported operation, or reports why it
// cannot be a tool. The operation is tenant-addressed when its Spec is
// tenants-scope; buildToolFor adds the endpoint-tenancy case.
func buildTool(op fragmentOperation, spec speedhttp.Spec, module string,
	components map[string]json.RawMessage, extension speedhttp.ToolExtension,
) (*tool, error) {
	return buildToolFor(op, spec, module, components, extension,
		spec.Scope == speedhttp.ScopeTenants)
}

// buildToolFor builds one tool, given whether the operation is tenant-addressed.
func buildToolFor(op fragmentOperation, spec speedhttp.Spec, module string,
	components map[string]json.RawMessage, extension speedhttp.ToolExtension,
	tenanted bool,
) (*tool, error) {
	if reason := unsupportedReason(op, components); reason != "" {
		return nil, fmt.Errorf("%w: the operation %q of module %q: %s",
			ErrUnsupportedOperation, op.OperationID, module, reason)
	}
	stream, reason := successShape(op)
	if reason != "" {
		return nil, fmt.Errorf("%w: the operation %q of module %q: %s",
			ErrUnsupportedOperation, op.OperationID, module, reason)
	}
	if tenanted {
		if reason := tenantParameterReason(op); reason != "" {
			return nil, fmt.Errorf("%w: the operation %q of module %q: %s",
				ErrUnsupportedOperation, op.OperationID, module, reason)
		}
	}
	input, err := op.inputSchema(components, tenanted)
	if err != nil {
		return nil, fmt.Errorf("%w: building the input schema of the tool %q of module "+
			"%q: %w", ErrUnsupportedOperation, op.OperationID, module, err)
	}
	var output map[string]any
	if !stream {
		output, err = op.outputSchema(components)
		if err != nil {
			return nil, fmt.Errorf("%w: building the output schema of the tool %q of module "+
				"%q: %w", ErrUnsupportedOperation, op.OperationID, module, err)
		}
	}
	description := extension.Description
	if description == "" {
		description = op.Description
	}
	if description == "" {
		description = op.Summary
	}
	def := &mcpsdk.Tool{
		Name:        op.OperationID,
		Title:       op.Summary,
		Description: description,
		InputSchema: input,
		Annotations: &mcpsdk.ToolAnnotations{
			ReadOnlyHint:    extension.ReadOnly,
			DestructiveHint: &extension.Destructive,
			IdempotentHint:  extension.Idempotent,
			OpenWorldHint:   extension.OpenWorld,
		},
	}
	if output != nil {
		def.OutputSchema = output
	}
	return &tool{
		def: def,
		target: target{
			module:     module,
			endpoint:   spec.Endpoint,
			method:     strings.ToUpper(op.Method),
			path:       spec.ResolvePath(op.Path),
			pathParams: pathParameterNames(op.Path),
			query:      queryParameterNames(op.Parameters),
			body:       op.RequestBody != nil,
			stream:     stream,
		},
		tenanted: tenanted,
	}, nil
}

// tenantParameterReason reports why a tenant-addressed operation cannot be a
// tool: a parameter named "tenant" that is not the path parameter would let
// the caller choose the tenant, and the tenant comes from the bound identity.
func tenantParameterReason(op fragmentOperation) string {
	for _, parameter := range op.Parameters {
		if parameter.Name == "tenant" && parameter.In != "path" {
			return fmt.Sprintf("the operation is tenant-addressed, and its %s parameter %q "+
				"would let the caller name the tenant", parameter.In, parameter.Name)
		}
	}
	return ""
}

// pathParameterNames returns the parameter names of a path template in the
// order the template mentions them.
func pathParameterNames(path string) []string {
	var names []string
	for {
		open := strings.IndexByte(path, '{')
		if open < 0 {
			return names
		}
		end := strings.IndexByte(path[open:], '}')
		if end < 0 {
			return names
		}
		names = append(names, path[open+1:open+end])
		path = path[open+end+1:]
	}
}

// queryParameterNames returns the operation's query parameter names in the
// order the fragment declares them.
func queryParameterNames(parameters []fragmentParameter) []string {
	var names []string
	for _, parameter := range parameters {
		if parameter.In == "query" {
			names = append(names, parameter.Name)
		}
	}
	return names
}
