package manifest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"

	speedhttp "github.com/vislake/speed/pkg/http"
)

// decodeToolExtension reads an operation's x-speed-mcp extension strictly. It
// returns the reason the extension is malformed, or "" when it is usable.
func decodeToolExtension(raw json.RawMessage) (speedhttp.ToolExtension, string) {
	// The members an x-speed-mcp extension takes. The extension is decoded
	// strictly: another member is a malformed extension.
	allowedMembers := [...]string{
		"servers", "description", "read_only", "destructive", "idempotent", "open_world",
	}
	// The members every extension states. A missing hint is not read as its
	// zero value, because a missing destructive hint read as false would
	// present a destructive operation as safe.
	requiredMembers := [...]string{"servers", "read_only", "destructive", "idempotent"}
	members, reason := extensionMembers(raw)
	if reason != "" {
		return speedhttp.ToolExtension{}, reason
	}
	var unknown []string
	for name := range members {
		if !slices.Contains(allowedMembers[:], name) {
			unknown = append(unknown, name)
		}
	}
	if len(unknown) > 0 {
		return speedhttp.ToolExtension{}, fmt.Sprintf(
			"the x-speed-mcp extension gives %s, which %s not among the members it takes: %s",
			quotedList(slices.Sorted(slices.Values(unknown))), pluralVerb(len(unknown)),
			quotedList(allowedMembers[:]))
	}
	for _, required := range requiredMembers {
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
) (Tool, error) {
	return buildToolFor(op, spec, module, components, extension,
		spec.Scope == speedhttp.ScopeTenants)
}

// buildToolFor builds one tool, given whether the operation is tenant-addressed.
func buildToolFor(op fragmentOperation, spec speedhttp.Spec, module string,
	components map[string]json.RawMessage, extension speedhttp.ToolExtension,
	tenanted bool,
) (Tool, error) {
	if reason := unsupportedReason(op, components); reason != "" {
		return Tool{}, fmt.Errorf("%w: the operation %q of module %q: %s",
			ErrUnsupportedOperation, op.OperationID, module, reason)
	}
	if tenanted {
		if reason := tenantParameterReason(op); reason != "" {
			return Tool{}, fmt.Errorf("%w: the operation %q of module %q: %s",
				ErrUnsupportedOperation, op.OperationID, module, reason)
		}
	}
	input, err := op.inputSchema(components, tenanted)
	if err != nil {
		return Tool{}, fmt.Errorf("%w: building the input schema of the tool %q of module "+
			"%q: %w", ErrUnsupportedOperation, op.OperationID, module, err)
	}
	output, err := op.outputSchema(components)
	if err != nil {
		return Tool{}, fmt.Errorf("%w: building the output schema of the tool %q of module "+
			"%q: %w", ErrUnsupportedOperation, op.OperationID, module, err)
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
	return Tool{
		Definition:       def,
		Module:           module,
		Endpoint:         spec.Endpoint,
		Method:           strings.ToUpper(op.Method),
		Path:             spec.ResolvePath(op.Path),
		PathParams:       pathParameterNames(op.Path),
		PathRemainder:    pathRemainderName(op.Parameters),
		Query:            queryParameterNames(op.Parameters),
		Body:             op.RequestBody != nil,
		SuccessMediaType: successMediaType(op),
		Tenanted:         tenanted,
	}, nil
}

func pathRemainderName(parameters []fragmentParameter) string {
	for _, parameter := range parameters {
		if len(parameter.PathRemainder) > 0 {
			return parameter.Name
		}
	}
	return ""
}

// tenantParameterReason reports why a tenant-addressed operation cannot be a
// tool: a parameter named "tenant" that is not the path parameter would let
// the caller choose the tenant, and the tenant comes from the bound identity;
// a tenant path parameter cannot carry the path-remainder marker, because the
// tenant name fills one segment.
func tenantParameterReason(op fragmentOperation) string {
	for _, parameter := range op.Parameters {
		if parameter.Name != "tenant" {
			continue
		}
		if parameter.In != "path" {
			return fmt.Sprintf("the operation is tenant-addressed, and its %s parameter %q "+
				"would let the caller name the tenant", parameter.In, parameter.Name)
		}
		if len(parameter.PathRemainder) > 0 {
			return fmt.Sprintf("the operation is tenant-addressed, and its path parameter %q "+
				"cannot carry the %s extension: the tenant name fills one path segment",
				parameter.Name, speedhttp.PathRemainderExtensionKey)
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

// validServerName reports whether name is in the server-name domain: lowercase
// letters, digits and "-", starting with a letter.
func validServerName(name string) bool {
	if name == "" {
		return false
	}
	for i, r := range name {
		switch {
		case r >= 'a' && r <= 'z':
		case i > 0 && (r >= '0' && r <= '9' || r == '-'):
		default:
			return false
		}
	}
	return true
}
