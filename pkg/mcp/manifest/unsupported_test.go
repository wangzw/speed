package manifest

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	speedhttp "github.com/vislake/speed/pkg/http"
)

// supportedOperation is the smallest operation that builds a tool; each case
// below breaks one part of its shape.
func supportedOperation() fragmentOperation {
	return fragmentOperation{
		OperationID: "tasks.get",
		Method:      "get",
		Path:        "/{task}",
		Parameters: []fragmentParameter{
			{Name: "task", In: "path", Required: true, Schema: json.RawMessage(`{"type":"string"}`)},
		},
		Responses: map[string]fragmentResponse{
			"200": {Content: map[string]fragmentMediaType{
				jsonMediaType: {Schema: json.RawMessage(`{"type":"object"}`)},
			}},
		},
	}
}

// TestUnsupportedReasonNamesEveryCase checks one case per refusal reason, and a
// supported operation that passes.
func TestUnsupportedReasonNamesEveryCase(t *testing.T) {
	cases := []struct {
		name string
		op   func() fragmentOperation
		want string
	}{
		{
			name: "a header parameter",
			op: func() fragmentOperation {
				op := supportedOperation()
				op.Parameters = append(op.Parameters, fragmentParameter{
					Name: "version", In: "header", Schema: json.RawMessage(`{"type":"string"}`),
				})
				return op
			},
			want: "header",
		},
		{
			name: "a cookie parameter",
			op: func() fragmentOperation {
				op := supportedOperation()
				op.Parameters = append(op.Parameters, fragmentParameter{
					Name: "session", In: "cookie", Schema: json.RawMessage(`{"type":"string"}`),
				})
				return op
			},
			want: "cookie",
		},
		{
			name: "a parameter read from an unknown location",
			op: func() fragmentOperation {
				op := supportedOperation()
				op.Parameters = append(op.Parameters, fragmentParameter{
					Name: "trace", In: "Header", Schema: json.RawMessage(`{"type":"string"}`),
				})
				return op
			},
			want: "not the path",
		},
		{
			name: "a path parameter the template does not name",
			op: func() fragmentOperation {
				op := supportedOperation()
				op.Parameters = append(op.Parameters, fragmentParameter{
					Name: "extra", In: "path", Required: true,
					Schema: json.RawMessage(`{"type":"string"}`),
				})
				return op
			},
			want: "not the template",
		},
		{
			name: "a template slot with no path parameter",
			op: func() fragmentOperation {
				op := supportedOperation()
				op.Path = "/{task}/{extra}"
				return op
			},
			want: "not the template",
		},
		{
			name: "a repeated path parameter",
			op: func() fragmentOperation {
				op := supportedOperation()
				op.Parameters = append(op.Parameters, fragmentParameter{
					Name: "task", In: "path", Required: true,
					Schema: json.RawMessage(`{"type":"string"}`),
				})
				return op
			},
			want: "repeated",
		},
		{
			name: "a request body that is not JSON",
			op: func() fragmentOperation {
				op := supportedOperation()
				op.RequestBody = &fragmentRequestBody{Content: map[string]fragmentMediaType{
					"text/plain": {Schema: json.RawMessage(`{"type":"string"}`)},
				}}
				return op
			},
			want: "text/plain",
		},
		{
			name: "a request body that declares no media type",
			op: func() fragmentOperation {
				op := supportedOperation()
				op.RequestBody = &fragmentRequestBody{
					Content: map[string]fragmentMediaType{},
				}
				return op
			},
			want: "no media type",
		},
		{
			name: "a success response that is not JSON",
			op: func() fragmentOperation {
				op := supportedOperation()
				op.Responses["200"] = fragmentResponse{Content: map[string]fragmentMediaType{
					"text/html": {Schema: json.RawMessage(`{"type":"string"}`)},
				}}
				return op
			},
			want: "text/html",
		},
		{
			name: "no success response",
			op: func() fragmentOperation {
				op := supportedOperation()
				op.Responses = map[string]fragmentResponse{
					"404": {Content: map[string]fragmentMediaType{
						jsonMediaType: {Schema: json.RawMessage(`{"type":"object"}`)},
					}},
				}
				return op
			},
			want: "no 2xx response",
		},
		{
			name: "a query parameter that is an object",
			op: func() fragmentOperation {
				op := supportedOperation()
				op.Parameters = append(op.Parameters, fragmentParameter{
					Name: "filter", In: "query", Schema: json.RawMessage(`{"type":"object"}`),
				})
				return op
			},
			want: `"filter"`,
		},
		{
			name: "a query parameter that is an array of objects",
			op: func() fragmentOperation {
				op := supportedOperation()
				op.Parameters = append(op.Parameters, fragmentParameter{
					Name: "filters", In: "query",
					Schema: json.RawMessage(`{"type":"array","items":{"type":"object"}}`),
				})
				return op
			},
			want: `"filters"`,
		},
		{
			name: "a parameter named body",
			op: func() fragmentOperation {
				op := supportedOperation()
				op.Parameters = append(op.Parameters, fragmentParameter{
					Name: "body", In: "query", Schema: json.RawMessage(`{"type":"string"}`),
				})
				return op
			},
			want: `"body"`,
		},
		{
			name: "a name shared by a path and a query parameter",
			op: func() fragmentOperation {
				op := supportedOperation()
				op.Parameters = append(op.Parameters, fragmentParameter{
					Name: "task", In: "query", Schema: json.RawMessage(`{"type":"string"}`),
				})
				return op
			},
			want: "both a path parameter and a query parameter",
		},
		{
			name: "an empty operation identifier",
			op: func() fragmentOperation {
				op := supportedOperation()
				op.OperationID = ""
				return op
			},
			want: "not a tool name",
		},
		{
			name: "an operation identifier over 128 characters",
			op: func() fragmentOperation {
				op := supportedOperation()
				op.OperationID = strings.Repeat("a", 129)
				return op
			},
			want: "not a tool name",
		},
		{
			name: "an operation identifier with a space",
			op: func() fragmentOperation {
				op := supportedOperation()
				op.OperationID = "tasks get"
				return op
			},
			want: "not a tool name",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			reason := unsupportedReason(c.op(), nil)
			if reason == "" {
				t.Fatal("the operation was accepted, want a refusal")
			}
			if !strings.Contains(reason, c.want) {
				t.Errorf("the reason %q does not name %q", reason, c.want)
			}
		})
	}
}

// TestASupportedOperationPasses checks that the fixture's exported operations
// are accepted.
func TestASupportedOperationPasses(t *testing.T) {
	operations, components := tasksFixture(t)
	for _, id := range []string{"tasks.get", "tasks.patch"} {
		op := operationByID(t, operations, id)
		if reason := unsupportedReason(op, components); reason != "" {
			t.Errorf("the operation %q was refused: %s", id, reason)
		}
	}
}

// TestAToolNameAtTheBoundaryIsAccepted checks the 1 and 128 character ends of
// the tool-name rule.
func TestAToolNameAtTheBoundaryIsAccepted(t *testing.T) {
	for _, name := range []string{"t", strings.Repeat("A", 128), "a.b_c-9"} {
		if !validToolName(name) {
			t.Errorf("%q is not accepted as a tool name", name)
		}
	}
	for _, name := range []string{"", strings.Repeat("A", 129), "a b", "a/b", "tasks.gét", "tasks:get"} {
		if validToolName(name) {
			t.Errorf("%q is accepted as a tool name", name)
		}
	}
}

// pushOperation is an operation whose sole success response is an event stream.
func pushOperation() fragmentOperation {
	return fragmentOperation{
		OperationID: "events.stream",
		Method:      "get",
		Path:        "/events",
		Responses: map[string]fragmentResponse{
			"200": {Content: map[string]fragmentMediaType{
				"text/event-stream": {Schema: json.RawMessage(`{"type":"string"}`)},
			}},
		},
	}
}

var pushExtension = speedhttp.ToolExtension{
	Servers: []string{"agent"}, ReadOnly: true, Idempotent: true,
}

// TestSuccessShapeClassifiesPushResponses checks the acceptance rule: exactly
// one 2xx response whose sole media type is text/event-stream makes a push
// tool, and every other success shape is refused with a reason.
func TestSuccessShapeClassifiesPushResponses(t *testing.T) {
	push := func() fragmentOperation {
		return pushOperation()
	}
	cases := []struct {
		name   string
		op     func() fragmentOperation
		stream bool
		want   string
	}{
		{
			name:   "one SSE success response",
			op:     push,
			stream: true,
		},
		{
			name: "an SSE media type with parameters and another case",
			op: func() fragmentOperation {
				op := push()
				op.Responses["200"] = fragmentResponse{Content: map[string]fragmentMediaType{
					"Text/Event-Stream; Charset=UTF-8": {Schema: json.RawMessage(`{"type":"string"}`)},
				}}
				return op
			},
			stream: true,
		},
		{
			name: "two success statuses",
			op: func() fragmentOperation {
				op := push()
				op.Responses["201"] = op.Responses["200"]
				return op
			},
			want: "exactly one text/event-stream response",
		},
		{
			name: "SSE mixed with JSON in one response",
			op: func() fragmentOperation {
				op := push()
				op.Responses["200"] = fragmentResponse{Content: map[string]fragmentMediaType{
					"text/event-stream": {Schema: json.RawMessage(`{}`)},
					jsonMediaType:       {Schema: json.RawMessage(`{}`)},
				}}
				return op
			},
			want: "only text/event-stream",
		},
		{
			name: "a non-SSE success response",
			op: func() fragmentOperation {
				op := push()
				op.Responses["200"] = fragmentResponse{Content: map[string]fragmentMediaType{
					"text/html": {Schema: json.RawMessage(`{"type":"string"}`)},
				}}
				return op
			},
			want: "text/html",
		},
		{
			name: "no success response",
			op: func() fragmentOperation {
				op := push()
				op.Responses = map[string]fragmentResponse{"404": {}}
				return op
			},
			want: "no 2xx response",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			stream, reason := successShape(c.op())
			if c.want != "" {
				if reason == "" {
					t.Fatal("the shape was accepted, want a refusal")
				}
				if !strings.Contains(reason, c.want) {
					t.Errorf("the reason %q does not name %q", reason, c.want)
				}
				return
			}
			if reason != "" {
				t.Fatalf("the shape was refused: %s", reason)
			}
			if stream != c.stream {
				t.Errorf("stream is %v, want %v", stream, c.stream)
			}
		})
	}
}

// TestAPushToolHasNoOutputSchema checks that a push tool keeps the input schema
// and generates no output schema.
func TestAPushToolHasNoOutputSchema(t *testing.T) {
	spec := speedhttp.Spec{Endpoint: "api", Prefix: "api", Version: "v1", Scope: speedhttp.ScopeSystem}
	built, err := buildToolFor(pushOperation(), spec, "test.events", nil, pushExtension, false)
	if err != nil {
		t.Fatalf("building the push tool: %v", err)
	}
	if !built.Stream {
		t.Error("the tool is not marked as a push tool")
	}
	if built.Definition.OutputSchema != nil {
		t.Errorf("the push tool has an output schema: %v", built.Definition.OutputSchema)
	}
	input, ok := built.Definition.InputSchema.(map[string]any)
	if !ok || input["type"] != "object" {
		t.Errorf("the input schema is %v", built.Definition.InputSchema)
	}
	if built.SuccessMediaType != "text/event-stream" {
		t.Errorf("the success media type is %q, want text/event-stream", built.SuccessMediaType)
	}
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
