package mcp

import (
	"encoding/json"
	"strings"
	"testing"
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
