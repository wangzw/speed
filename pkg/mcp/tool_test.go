package mcp

import (
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"testing"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"

	speedhttp "github.com/vislake/speed/pkg/http"
)

// TestDecodeToolExtensionRejectsMalformedShapes checks that a missing hint, an
// unknown member, a null extension or a member of the wrong type is refused
// rather than read as a zero value.
func TestDecodeToolExtensionRejectsMalformedShapes(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want string
	}{
		{"null extension", `null`, "null"},
		{"not an object", `[]`, "not a JSON object"},
		{"unknown member", `{"servers":["agent"],"read_only":true,"destructive":false,"idempotent":true,"color":"red"}`, `"color"`},
		{"missing servers", `{"read_only":true,"destructive":false,"idempotent":true}`, `"servers"`},
		{"missing read_only", `{"servers":["agent"],"destructive":false,"idempotent":true}`, `"read_only"`},
		{"missing destructive", `{"servers":["agent"],"read_only":true,"idempotent":true}`, `"destructive"`},
		{"missing idempotent", `{"servers":["agent"],"read_only":true,"destructive":false}`, `"idempotent"`},
		{"empty servers", `{"servers":[],"read_only":true,"destructive":false,"idempotent":true}`, "no server"},
		{"server name off the domain", `{"servers":["Agent"],"read_only":true,"destructive":false,"idempotent":true}`, `"Agent"`},
		{"servers not a list", `{"servers":"agent","read_only":true,"destructive":false,"idempotent":true}`, `"servers"`},
		{"servers null", `{"servers":null,"read_only":true,"destructive":false,"idempotent":true}`, `"servers"`},
		{"a repeated member", `{"servers":["agent"],"read_only":true,"read_only":false,"destructive":false,"idempotent":true}`, `"read_only"`},
		{"a repeated server name", `{"servers":["agent","agent"],"read_only":true,"destructive":false,"idempotent":true}`, `"agent"`},
		{"read_only not a boolean", `{"servers":["agent"],"read_only":"yes","destructive":false,"idempotent":true}`, `"read_only"`},
		{"destructive null", `{"servers":["agent"],"read_only":true,"destructive":null,"idempotent":true}`, `"destructive"`},
		{"idempotent not a boolean", `{"servers":["agent"],"read_only":true,"destructive":false,"idempotent":1}`, `"idempotent"`},
		{"description not a string", `{"servers":["agent"],"description":3,"read_only":true,"destructive":false,"idempotent":true}`, `"description"`},
		{"open_world null", `{"servers":["agent"],"read_only":true,"destructive":false,"idempotent":true,"open_world":null}`, `"open_world"`},
		{"open_world not a boolean", `{"servers":["agent"],"read_only":true,"destructive":false,"idempotent":true,"open_world":"no"}`, `"open_world"`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, reason := decodeToolExtension(json.RawMessage(c.raw))
			if reason == "" {
				t.Fatal("the extension was accepted, want a refusal")
			}
			if !strings.Contains(reason, c.want) {
				t.Errorf("the reason %q does not name %q", reason, c.want)
			}
		})
	}
}

// TestDecodeToolExtensionReadsEveryMember checks a usable extension, with the
// optional members present and absent.
func TestDecodeToolExtensionReadsEveryMember(t *testing.T) {
	got, reason := decodeToolExtension(json.RawMessage(
		`{"servers":["agent","user"],"description":"Read","read_only":true,` +
			`"destructive":false,"idempotent":true,"open_world":true}`))
	if reason != "" {
		t.Fatalf("the extension was refused: %s", reason)
	}
	if len(got.Servers) != 2 || got.Servers[0] != "agent" || got.Servers[1] != "user" {
		t.Errorf("the servers are %v", got.Servers)
	}
	if got.Description != "Read" || !got.ReadOnly || got.Destructive || !got.Idempotent {
		t.Errorf("the extension reads %+v", got)
	}
	if got.OpenWorld == nil || !*got.OpenWorld {
		t.Errorf("open_world reads %v, want true", got.OpenWorld)
	}

	absent, reason := decodeToolExtension(json.RawMessage(
		`{"servers":["agent"],"read_only":false,"destructive":true,"idempotent":false}`))
	if reason != "" {
		t.Fatalf("the extension was refused: %s", reason)
	}
	if absent.OpenWorld != nil {
		t.Errorf("an absent open_world reads %v, want nil", absent.OpenWorld)
	}
}

// TestBuildToolFillsTheDefinitionAndTarget checks the name, title, description
// precedence, annotations and target of a built tool.
func TestBuildToolFillsTheDefinitionAndTarget(t *testing.T) {
	operations, components := tasksFixture(t)
	spec := speedhttp.Spec{Endpoint: "api", Prefix: "api", Version: "v1", Scope: speedhttp.ScopeTenants}

	t.Run("the export's description wins", func(t *testing.T) {
		op := operationByID(t, operations, "tasks.get")
		extension, reason := decodeToolExtension(op.Extension)
		if reason != "" {
			t.Fatalf("decoding the extension: %s", reason)
		}
		built, err := buildTool(op, spec, "test.tasks", components, extension)
		if err != nil {
			t.Fatalf("building the tool: %v", err)
		}
		if built.def.Name != "tasks.get" {
			t.Errorf("the name is %q", built.def.Name)
		}
		if built.def.Title != "Read a task" {
			t.Errorf("the title is %q", built.def.Title)
		}
		if built.def.Description != "Read a task by its identifier" {
			t.Errorf("the description is %q", built.def.Description)
		}
		annotations := built.def.Annotations
		if annotations == nil || !annotations.ReadOnlyHint || !annotations.IdempotentHint {
			t.Errorf("the annotations are %+v", annotations)
		}
		if annotations.DestructiveHint == nil || *annotations.DestructiveHint {
			t.Errorf("destructiveHint is %v, want false", annotations.DestructiveHint)
		}
		if annotations.OpenWorldHint != nil {
			t.Errorf("openWorldHint is %v, and the extension declares none", annotations.OpenWorldHint)
		}
		if built.target.module != "test.tasks" || built.target.endpoint != "api" ||
			built.target.method != "GET" ||
			built.target.path != "/api/v1/tenants/{tenant}/tasks/{task}" {
			t.Errorf("the target is %+v", built.target)
		}
		if !slices.Equal(built.target.pathParams, []string{"tenant", "task"}) {
			t.Errorf("the path parameters are %v", built.target.pathParams)
		}
		if !slices.Equal(built.target.query, []string{"fields"}) {
			t.Errorf("the query parameters are %v", built.target.query)
		}
		if built.target.body {
			t.Error("the GET tool takes a body")
		}
		if !built.tenanted {
			t.Error("the tenants-scope tool is not marked tenanted")
		}
	})

	t.Run("the operation's description is the fallback", func(t *testing.T) {
		op := operationByID(t, operations, "tasks.patch")
		extension, _ := decodeToolExtension(op.Extension)
		built, err := buildTool(op, spec, "test.tasks", components, extension)
		if err != nil {
			t.Fatalf("building the tool: %v", err)
		}
		if built.def.Description != "Updates one task." {
			t.Errorf("the description is %q", built.def.Description)
		}
		if built.def.Annotations.OpenWorldHint == nil || *built.def.Annotations.OpenWorldHint {
			t.Errorf("openWorldHint is %v, want false", built.def.Annotations.OpenWorldHint)
		}
		if !built.target.body {
			t.Error("the PATCH tool takes no body")
		}
	})

	t.Run("the summary is the last fallback", func(t *testing.T) {
		op := fragmentOperation{
			OperationID: "tasks.summary",
			Method:      "get",
			Summary:     "The summary",
			Responses: map[string]fragmentResponse{
				"204": {},
			},
		}
		built, err := buildTool(op, speedhttp.Spec{Endpoint: "api", Scope: speedhttp.ScopeSystem},
			"test.tasks", nil, speedhttp.ToolExtension{Servers: []string{"agent"}})
		if err != nil {
			t.Fatalf("building the tool: %v", err)
		}
		if built.def.Description != "The summary" {
			t.Errorf("the description is %q", built.def.Description)
		}
		if built.tenanted {
			t.Error("a system-scope tool is marked tenanted")
		}
	})
}

// TestAnnotationsFollowTheExtension checks that each annotation reads its own
// hint, so swapping two of them is caught, and that a destructive export says so.
func TestAnnotationsFollowTheExtension(t *testing.T) {
	operations, components := tasksFixture(t)
	spec := speedhttp.Spec{Endpoint: "api", Prefix: "api", Version: "v1", Scope: speedhttp.ScopeTenants}

	patch := operationByID(t, operations, "tasks.patch")
	extension, reason := decodeToolExtension(patch.Extension)
	if reason != "" {
		t.Fatalf("decoding the extension: %s", reason)
	}
	built, err := buildTool(patch, spec, "test.tasks", components, extension)
	if err != nil {
		t.Fatalf("building the tool: %v", err)
	}
	annotations := built.def.Annotations
	if annotations.ReadOnlyHint {
		t.Error("tasks.patch reports readOnlyHint true")
	}
	if !annotations.IdempotentHint {
		t.Error("tasks.patch reports idempotentHint false")
	}
	if annotations.DestructiveHint == nil || *annotations.DestructiveHint {
		t.Errorf("tasks.patch reports destructiveHint %v, want false", annotations.DestructiveHint)
	}

	destructive := operationByID(t, operations, "tasks.get")
	builtDestructive, err := buildTool(destructive, spec, "test.tasks", components, speedhttp.ToolExtension{
		Servers:     []string{"agent"},
		ReadOnly:    true,
		Destructive: true,
		Idempotent:  true,
	})
	if err != nil {
		t.Fatalf("building the destructive tool: %v", err)
	}
	destructiveAnnotations := builtDestructive.def.Annotations
	if destructiveAnnotations.DestructiveHint == nil || !*destructiveAnnotations.DestructiveHint {
		t.Errorf("a destructive export reports destructiveHint %v, want true",
			destructiveAnnotations.DestructiveHint)
	}
}

// TestEveryBuiltToolRegistersWithoutPanicOrLogLine checks that the definitions
// the rules produce are accepted by the SDK at registration time.
func TestEveryBuiltToolRegistersWithoutPanicOrLogLine(t *testing.T) {
	operations, components := tasksFixture(t)
	spec := speedhttp.Spec{Endpoint: "api", Prefix: "api", Version: "v1", Scope: speedhttp.ScopeTenants}
	logs := &syncBuffer{}
	logger := slog.New(slog.NewJSONHandler(logs, nil))
	sdkServer := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "test", Version: "1"},
		&mcpsdk.ServerOptions{Logger: logger})
	for _, op := range operations {
		if op.Extension == nil {
			continue
		}
		extension, reason := decodeToolExtension(op.Extension)
		if reason != "" {
			t.Fatalf("decoding the extension of %q: %s", op.OperationID, reason)
		}
		built, err := buildTool(op, spec, "test.tasks", components, extension)
		if err != nil {
			t.Fatalf("building the tool %q: %v", op.OperationID, err)
		}
		if recovered := registerTool(sdkServer, built); recovered != nil {
			t.Errorf("registering the tool %q panicked: %v", op.OperationID, recovered)
		}
	}
	for _, record := range records(t, logs) {
		t.Errorf("registering the tools logged %v", record)
	}
}

// registerTool adds the tool to server and reports a panic instead of letting
// the test crash.
func registerTool(server *mcpsdk.Server, built *tool) (recovered any) {
	defer func() { recovered = recover() }()
	server.AddTool(built.def, built.handlerFor(nil))
	return nil
}

// TestATenantScopedToolCannotSetTheTenant tries a tenants-scope operation that
// names the tenant only as a query parameter: the tool would let the caller
// choose the tenant, so it cannot be built.
func TestATenantScopedToolCannotSetTheTenant(t *testing.T) {
	op := fragmentOperation{
		OperationID: "tasks.list",
		Method:      "get",
		Path:        "/tasks",
		Parameters: []fragmentParameter{
			{Name: "tenant", In: "query", Schema: json.RawMessage(`{"type":"string"}`)},
		},
		Responses: map[string]fragmentResponse{
			"200": {Content: map[string]fragmentMediaType{
				jsonMediaType: {Schema: json.RawMessage(`{"type":"object"}`)},
			}},
		},
	}
	_, err := buildTool(op, speedhttp.Spec{Endpoint: "api", Scope: speedhttp.ScopeTenants},
		"test.tasks", nil, speedhttp.ToolExtension{Servers: []string{"agent"}})
	if !errors.Is(err, ErrUnsupportedOperation) {
		t.Fatalf("buildTool returned %v, want ErrUnsupportedOperation", err)
	}
}

// TestAnOutputSchemaThatCannotBeBuiltIsUnsupported checks that an output schema
// build failure carries the sentinel rather than a plain error.
func TestAnOutputSchemaThatCannotBeBuiltIsUnsupported(t *testing.T) {
	op := fragmentOperation{
		OperationID: "tasks.get",
		Method:      "get",
		Path:        "/{task}",
		Parameters: []fragmentParameter{
			{Name: "task", In: "path", Required: true, Schema: json.RawMessage(`{"type":"string"}`)},
		},
		Responses: map[string]fragmentResponse{
			"200": {Content: map[string]fragmentMediaType{
				jsonMediaType: {Schema: json.RawMessage(`"not a schema"`)},
			}},
		},
	}
	_, err := buildTool(op, speedhttp.Spec{Endpoint: "api", Scope: speedhttp.ScopeSystem},
		"test.tasks", nil, speedhttp.ToolExtension{Servers: []string{"agent"}})
	if !errors.Is(err, ErrUnsupportedOperation) {
		t.Fatalf("buildTool returned %v, want ErrUnsupportedOperation", err)
	}
	if !strings.Contains(err.Error(), "output schema") {
		t.Errorf("the error does not name the output schema: %v", err)
	}
}

// TestASchemaThatCannotBeBuiltIsUnsupported checks that a schema build failure
// carries the sentinel rather than a plain error.
func TestASchemaThatCannotBeBuiltIsUnsupported(t *testing.T) {
	op := fragmentOperation{
		OperationID: "tasks.get",
		Method:      "get",
		Path:        "/{task}",
		Parameters: []fragmentParameter{
			{Name: "task", In: "path", Required: true, Schema: json.RawMessage(`"not a schema"`)},
		},
		Responses: map[string]fragmentResponse{
			"200": {Content: map[string]fragmentMediaType{
				jsonMediaType: {Schema: json.RawMessage(`{"type":"object"}`)},
			}},
		},
	}
	_, err := buildTool(op, speedhttp.Spec{Endpoint: "api", Scope: speedhttp.ScopeSystem},
		"test.tasks", nil, speedhttp.ToolExtension{Servers: []string{"agent"}})
	if !errors.Is(err, ErrUnsupportedOperation) {
		t.Fatalf("buildTool returned %v, want ErrUnsupportedOperation", err)
	}
}

// TestTheHandlerAnswersThePlaceholder checks that a call answers the error
// result while the replay is unwired.
func TestTheHandlerAnswersThePlaceholder(t *testing.T) {
	built := &tool{def: &mcpsdk.Tool{Name: "tasks.get", InputSchema: map[string]any{"type": "object"}}}
	handler := built.handlerFor(nil)
	result, err := handler(t.Context(), &mcpsdk.CallToolRequest{
		Params: &mcpsdk.CallToolParamsRaw{Name: "tasks.get"},
	})
	if err != nil {
		t.Fatalf("the handler returned %v", err)
	}
	if !result.IsError {
		t.Error("the placeholder result is not an error")
	}
	text, ok := result.Content[0].(*mcpsdk.TextContent)
	if !ok || text.Text != "the tool is not available" {
		t.Errorf("the placeholder text is %v", result.Content[0])
	}
}
