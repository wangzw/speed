package mcp

import (
	"context"
	"encoding/json"
	nethttp "net/http"
	"sync"
	"testing"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/vislake/speed/pkg/core"
	speedhttp "github.com/vislake/speed/pkg/http"
	"github.com/vislake/speed/pkg/internal/openapigen"
	"github.com/vislake/speed/pkg/mcp/manifest"
)

// requiredBodyFragment exports one operation declaring a required JSON request
// body, for a replay to reach the operation's real HTTP binding.
const requiredBodyFragment = `{
  "openapi": "3.1.0",
  "info": {"title": "tasks", "version": "1.0.0"},
  "paths": {
    "/tasks/{task}": {
      "patch": {
        "operationId": "tasks.update",
        "summary": "Update a task",
        "parameters": [
          {"name": "task", "in": "path", "required": true, "schema": {"type": "string"}}
        ],
        "requestBody": {
          "required": true,
          "content": {
            "application/json": {
              "schema": {"$ref": "#/components/schemas/TaskPatch"}
            }
          }
        },
        "responses": {
          "200": {
            "description": "The updated task",
            "content": {
              "application/json": {
                "schema": {"$ref": "#/components/schemas/Task"}
              }
            }
          },
          "400": {
            "description": "The request body could not be read"
          }
        },
        "x-speed-mcp": {
          "servers": ["agent"],
          "read_only": false,
          "destructive": false,
          "idempotent": true
        }
      }
    }
  },
  "components": {
    "schemas": {
      "Task": {
        "type": "object",
        "properties": {"id": {"type": "string"}}
      },
      "TaskPatch": {
        "type": "object",
        "properties": {"title": {"type": "string"}}
      }
    }
  }
}`

const badRequestBodyType = "urn:speed:test:bad-request"

type updateBodyInput struct {
	Task  string `path:"task" description:"The task's identifier."`
	Title string `json:"title" description:"The task's new title."`
}

type updateBodyReply struct {
	ID string `json:"id" description:"The task's identifier."`
}

// TestARequiredBodyCallWithoutBodyAnswersItsDeclared400 checks end to end that
// a tool call omitting the body of an operation declaring a required JSON
// request body replays with Content-Type: application/json, so the real HTTP
// binding refuses the empty body with the operation's declared 400 problem
// document rather than a 415, and the handler does not run.
func TestARequiredBodyCallWithoutBodyAnswersItsDeclared400(t *testing.T) {
	var handlerRan bool
	spec := speedhttp.Spec{
		Endpoint: "api", Prefix: "api", Version: "v1", Scope: speedhttp.ScopeSystem,
		Document: []byte(requiredBodyFragment),
	}
	operation := speedhttp.NewOperation[updateBodyInput, updateBodyReply](
		"tasks.update", nethttp.MethodPatch, "/tasks/:task", "Update a task", "",
		&speedhttp.RequestBody{MediaType: "application/json", Required: true},
		[]speedhttp.Response{
			{
				Status: nethttp.StatusOK, Description: "The updated task",
				Body: &speedhttp.Body{MediaType: "application/json"},
			},
			{
				Status: nethttp.StatusBadRequest, Description: "The request body could not be read",
				ProblemType: badRequestBodyType,
			},
		},
	)
	a := newAssembly(t, apiSections())
	a.reg.Register(core.Module{
		Name:      "test.update",
		Resources: []any{spec},
		Init: func(_ context.Context, reg *core.Registry, _ any) error {
			router, err := core.Resolve[speedhttp.Router](reg)
			if err != nil {
				return err
			}
			endpoint, err := router.Endpoint("api")
			if err != nil {
				return err
			}
			endpoint.Route(nethttp.MethodPatch, spec.ResolvePath("/tasks/:task"),
				operation.Handle(func(context.Context, updateBodyInput) (updateBodyReply, error) {
					handlerRan = true
					return updateBodyReply{ID: "42"}, nil
				}))
			return nil
		},
	})
	err := a.drive(t, core.StageServe, withParticipants("test.update"), nil,
		func(_ context.Context, _ *core.Registry) error {
			client := mcpsdk.NewClient(&mcpsdk.Implementation{Name: "test", Version: "1"}, nil)
			session, err := client.Connect(t.Context(), &mcpsdk.StreamableClientTransport{
				Endpoint:             a.baseURL(t, "backend") + "/mcp/agent",
				DisableStandaloneSSE: true,
			}, nil)
			if err != nil {
				t.Fatalf("connecting the SDK client: %v", err)
			}
			t.Cleanup(func() { _ = session.Close() })
			result, err := session.CallTool(t.Context(), &mcpsdk.CallToolParams{
				Name:      "tasks.update",
				Arguments: map[string]any{"task": "42"},
			})
			if err != nil {
				t.Fatalf("calling tasks.update: %v", err)
			}
			if !result.IsError {
				t.Fatalf("the refused call is not an error result: %v", result.Content)
			}
			if handlerRan {
				t.Error("the handler ran with a body the binding refused")
			}
			var problem struct {
				Type   string `json:"type"`
				Status int    `json:"status"`
			}
			text := resultMessage(result)
			if err := json.Unmarshal([]byte(text), &problem); err != nil {
				t.Fatalf("the error result is not a problem document: %q: %v", text, err)
			}
			if problem.Status != nethttp.StatusBadRequest {
				t.Errorf("the refusal status is %d, want %d (the declared 400)",
					problem.Status, nethttp.StatusBadRequest)
			}
			if problem.Type != badRequestBodyType {
				t.Errorf("the refusal problem type is %q, want %q", problem.Type, badRequestBodyType)
			}
			return nil
		})
	if err != nil {
		t.Fatalf("the assembly failed: %v", err)
	}
}

type optionalQueryToolInput struct {
	N    *int64 `query:"n" description:"How many items."`
	Flag *bool  `query:"flag" description:"Whether to include the flag."`
}

type optionalQueryToolSeen struct {
	nPresent    bool
	n           int64
	flagPresent bool
	flag        bool
}

// TestAToolFromAGeneratedOptionalQueryOperationSchemasAndReplaysItsPointerFields
// checks the MCP side of a pointer query field: the tool's input schema
// carries the element type and leaves the argument optional, an absent
// argument produces no query parameter, and a zero argument replays as the
// query parameter.
func TestAToolFromAGeneratedOptionalQueryOperationSchemasAndReplaysItsPointerFields(t *testing.T) {
	document, err := openapigen.Generate("test.optional", "1.0.0", speedhttp.Operations{
		speedhttp.NewOperation[optionalQueryToolInput, struct{}](
			"test.optional.read", nethttp.MethodGet, "/items", "Read items", "", nil,
			[]speedhttp.Response{{Status: nethttp.StatusNoContent, Description: "No content"}},
			speedhttp.ExportTool(speedhttp.Tool{Servers: []string{"agent"}}),
		),
	})
	if err != nil {
		t.Fatalf("generating the fragment: %v", err)
	}
	spec := speedhttp.Spec{
		Endpoint: "api",
		Prefix:   "api",
		Version:  "v1",
		Scope:    speedhttp.ScopeSystem,
		Document: document,
	}
	tools := buildRuntimeTools(t, []core.Resource[speedhttp.Spec]{
		{Module: "test.optional", Value: spec},
	}, manifest.Options{DeclaredEndpoints: []string{"api"}, Servers: []string{"agent"}})
	built := runtimeToolNamed(t, tools, "test.optional.read")
	schema, ok := built.def.InputSchema.(map[string]any)
	if !ok {
		t.Fatalf("the input schema is %T, want an object", built.def.InputSchema)
	}
	properties, _ := schema["properties"].(map[string]any)
	want := map[string]struct{ typ, format string }{
		"n":    {typ: "integer", format: "int64"},
		"flag": {typ: "boolean"},
	}
	for name, expected := range want {
		property, ok := properties[name].(map[string]any)
		if !ok {
			t.Fatalf("the input schema has no %q property: %v", name, schema)
		}
		if types, isArray := property["type"].([]any); isArray {
			t.Errorf("the %q property schema type is the array %v, want the single type %s",
				name, types, expected.typ)
		} else if property["type"] != expected.typ {
			t.Errorf("the %q property schema type reads %v, want %s", name, property["type"], expected.typ)
		}
		format, hasFormat := property["format"]
		if expected.format == "" {
			if hasFormat {
				t.Errorf("the %q property schema carries format %v, want none", name, format)
			}
		} else if format != expected.format {
			t.Errorf("the %q property schema format reads %v, want %s", name, format, expected.format)
		}
	}
	required, _ := schema["required"].([]string)
	for _, name := range required {
		if name == "n" || name == "flag" {
			t.Errorf("the optional query argument %q is in required: %v", name, required)
		}
	}

	cases := []struct {
		name      string
		args      map[string]any
		wantQuery string
	}{
		{name: "absent", args: map[string]any{}, wantQuery: ""},
		{name: "zero count", args: map[string]any{"n": 0}, wantQuery: "n=0"},
		{name: "false flag", args: map[string]any{"flag": false}, wantQuery: "flag=false"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			values, err := built.argumentValues(arguments(t, tc.args))
			if err != nil {
				t.Fatalf("checking the arguments %v: %v", tc.args, err)
			}
			replay, cancel, err := built.buildReplay(replayFrom(t, context.Background()), values, "")
			if err != nil {
				t.Fatalf("building the replay: %v", err)
			}
			defer cancel()
			if got := replay.URL.RawQuery; got != tc.wantQuery {
				t.Errorf("the replay query is %q, want %q", got, tc.wantQuery)
			}
		})
	}
}

// TestACallToAGeneratedOptionalQueryToolBindsPointerFieldsAtTheHandler checks end to end that an
// MCP tool call replays its optional query arguments to the real HTTP binding: absent arguments
// bind nil, while zero and false bind pointers to those values.
func TestACallToAGeneratedOptionalQueryToolBindsPointerFieldsAtTheHandler(t *testing.T) {
	var seen []optionalQueryToolSeen
	operation := speedhttp.NewOperation[optionalQueryToolInput, struct{}](
		"test.optional.read", nethttp.MethodGet, "/items", "Read items", "", nil,
		[]speedhttp.Response{{Status: nethttp.StatusNoContent, Description: "No content"}},
		speedhttp.ExportTool(speedhttp.Tool{Servers: []string{"agent"}}),
	)
	document, generateErr := openapigen.Generate("test.optional", "1.0.0", speedhttp.Operations{operation})
	if generateErr != nil {
		t.Fatalf("generating the fragment: %v", generateErr)
	}
	spec := speedhttp.Spec{
		Endpoint: "api", Prefix: "api", Version: "v1", Scope: speedhttp.ScopeSystem,
		Document: document,
	}
	a := newAssembly(t, apiSections())
	a.reg.Register(core.Module{
		Name:      "test.optional",
		Resources: []any{spec},
		Init: func(_ context.Context, reg *core.Registry, _ any) error {
			router, resolveErr := core.Resolve[speedhttp.Router](reg)
			if resolveErr != nil {
				return resolveErr
			}
			endpoint, endpointErr := router.Endpoint("api")
			if endpointErr != nil {
				return endpointErr
			}
			endpoint.Route(nethttp.MethodGet, spec.ResolvePath("/items"),
				operation.Handle(func(_ context.Context, in optionalQueryToolInput) (struct{}, error) {
					observation := optionalQueryToolSeen{}
					if in.N != nil {
						observation.nPresent = true
						observation.n = *in.N
					}
					if in.Flag != nil {
						observation.flagPresent = true
						observation.flag = *in.Flag
					}
					seen = append(seen, observation)
					return struct{}{}, nil
				}))
			return nil
		},
	})
	calls := []struct {
		name string
		args map[string]any
		want optionalQueryToolSeen
	}{
		{name: "absent", args: map[string]any{}, want: optionalQueryToolSeen{}},
		{
			name: "zero and false",
			args: map[string]any{"n": 0, "flag": false},
			want: optionalQueryToolSeen{nPresent: true, n: 0, flagPresent: true, flag: false},
		},
		{
			name: "values",
			args: map[string]any{"n": 7, "flag": true},
			want: optionalQueryToolSeen{nPresent: true, n: 7, flagPresent: true, flag: true},
		},
	}
	driveErr := a.drive(t, core.StageServe, withParticipants("test.optional"), nil,
		func(_ context.Context, _ *core.Registry) error {
			client := mcpsdk.NewClient(&mcpsdk.Implementation{Name: "test", Version: "1"}, nil)
			session, connectErr := client.Connect(t.Context(), &mcpsdk.StreamableClientTransport{
				Endpoint:             a.baseURL(t, "backend") + "/mcp/agent",
				DisableStandaloneSSE: true,
			}, nil)
			if connectErr != nil {
				t.Fatalf("connecting the SDK client: %v", connectErr)
			}
			t.Cleanup(func() { _ = session.Close() })
			for _, call := range calls {
				result, callErr := session.CallTool(t.Context(), &mcpsdk.CallToolParams{
					Name:      "test.optional.read",
					Arguments: call.args,
				})
				if callErr != nil {
					t.Fatalf("calling test.optional.read for %s: %v", call.name, callErr)
				}
				if result.IsError {
					t.Fatalf("the %s call is an error result: %s", call.name, resultMessage(result))
				}
			}
			return nil
		})
	if driveErr != nil {
		t.Fatalf("the assembly failed: %v", driveErr)
	}
	if len(seen) != len(calls) {
		t.Fatalf("the handler ran %d times, want %d: %v", len(seen), len(calls), seen)
	}
	for i, call := range calls {
		if seen[i] != call.want {
			t.Errorf("the %s call reached the handler with %+v, want %+v", call.name, seen[i], call.want)
		}
	}
}

type defaultedQueryToolInput struct {
	Limit int    `query:"limit" description:"How many items." default:"20"`
	Count *int64 `query:"count" description:"How many to count." default:"7"`
}

// TestAToolFromAGeneratedOperationWithParameterDefaultsSchemasReplaysAndAppliesThem
// checks the MCP side of a parameter default: the tool input schema carries the
// published default and leaves the argument optional, an absent argument replays
// no query parameter, and the real HTTP binding applies the default end to end
// while an explicit zero wins.
func TestAToolFromAGeneratedOperationWithParameterDefaultsSchemasReplaysAndAppliesThem(t *testing.T) {
	operation := speedhttp.NewOperation[defaultedQueryToolInput, struct{}](
		"test.defaults.read", nethttp.MethodGet, "/items", "Read items", "", nil,
		[]speedhttp.Response{{Status: nethttp.StatusNoContent, Description: "No content"}},
		speedhttp.ExportTool(speedhttp.Tool{Servers: []string{"agent"}}),
	)
	document, err := openapigen.Generate("test.defaults", "1.0.0", speedhttp.Operations{operation})
	if err != nil {
		t.Fatalf("generating the fragment: %v", err)
	}
	spec := speedhttp.Spec{
		Endpoint: "api",
		Prefix:   "api",
		Version:  "v1",
		Scope:    speedhttp.ScopeSystem,
		Document: document,
	}
	tools := buildRuntimeTools(t, []core.Resource[speedhttp.Spec]{
		{Module: "test.defaults", Value: spec},
	}, manifest.Options{DeclaredEndpoints: []string{"api"}, Servers: []string{"agent"}})
	built := runtimeToolNamed(t, tools, "test.defaults.read")
	schema, ok := built.def.InputSchema.(map[string]any)
	if !ok {
		t.Fatalf("the input schema is %T, want an object", built.def.InputSchema)
	}
	properties, _ := schema["properties"].(map[string]any)
	for name, want := range map[string]float64{"limit": 20, "count": 7} {
		property, ok := properties[name].(map[string]any)
		if !ok {
			t.Fatalf("the input schema has no %q property: %v", name, schema)
		}
		got, ok := property["default"].(float64)
		if !ok || got != want {
			t.Errorf("the %q property schema reads default %v (%T), want %v",
				name, property["default"], property["default"], want)
		}
	}
	required, _ := schema["required"].([]string)
	for _, name := range required {
		if name == "limit" || name == "count" {
			t.Errorf("the defaulted argument %q is in required: %v", name, required)
		}
	}

	values, err := built.argumentValues(arguments(t, map[string]any{}))
	if err != nil {
		t.Fatalf("checking the empty arguments: %v", err)
	}
	replay, cancel, err := built.buildReplay(replayFrom(t, context.Background()), values, "")
	if err != nil {
		t.Fatalf("building the replay: %v", err)
	}
	if got := replay.URL.RawQuery; got != "" {
		t.Errorf("the replay of {} carries query %q, want an empty query", got)
	}
	cancel()

	type call struct {
		limit        int
		count        int64
		countPresent bool
	}
	var mu sync.Mutex
	var calls []call
	a := newAssembly(t, apiSections())
	a.reg.Register(core.Module{
		Name:      "test.defaults",
		Resources: []any{spec},
		Init: func(_ context.Context, reg *core.Registry, _ any) error {
			router, resolveErr := core.Resolve[speedhttp.Router](reg)
			if resolveErr != nil {
				return resolveErr
			}
			endpoint, endpointErr := router.Endpoint("api")
			if endpointErr != nil {
				return endpointErr
			}
			endpoint.Route(nethttp.MethodGet, spec.ResolvePath("/items"), operation.Handle(
				func(_ context.Context, in defaultedQueryToolInput) (struct{}, error) {
					observed := call{limit: in.Limit}
					if in.Count != nil {
						observed.count = *in.Count
						observed.countPresent = true
					}
					mu.Lock()
					calls = append(calls, observed)
					mu.Unlock()
					return struct{}{}, nil
				}))
			return nil
		},
	})
	err = a.drive(t, core.StageServe, withParticipants("test.defaults"), nil,
		func(_ context.Context, _ *core.Registry) error {
			client := mcpsdk.NewClient(&mcpsdk.Implementation{Name: "test", Version: "1"}, nil)
			session, connectErr := client.Connect(t.Context(), &mcpsdk.StreamableClientTransport{
				Endpoint:             a.baseURL(t, "backend") + "/mcp/agent",
				DisableStandaloneSSE: true,
			}, nil)
			if connectErr != nil {
				t.Fatalf("connecting the SDK client: %v", connectErr)
			}
			t.Cleanup(func() { _ = session.Close() })
			for _, callArguments := range []map[string]any{{}, {"limit": 0}} {
				result, callErr := session.CallTool(t.Context(), &mcpsdk.CallToolParams{
					Name:      "test.defaults.read",
					Arguments: callArguments,
				})
				if callErr != nil {
					t.Fatalf("calling test.defaults.read with %v: %v", callArguments, callErr)
				}
				if result.IsError {
					t.Fatalf("the call with %v answered an error result: %v", callArguments, resultMessage(result))
				}
			}
			return nil
		})
	if err != nil {
		t.Fatalf("the assembly failed: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	want := []call{
		{limit: 20, count: 7, countPresent: true},
		{limit: 0, count: 7, countPresent: true},
	}
	if len(calls) != len(want) {
		t.Fatalf("the handler ran %d times, want %d: %+v", len(calls), len(want), calls)
	}
	for i := range want {
		if calls[i] != want[i] {
			t.Errorf("call %d reached the handler with %+v, want %+v", i, calls[i], want[i])
		}
	}
}

const badRequiredQueryType = "urn:speed:test:bad-required-query"

type requiredQueryToolInput struct {
	Layer string `query:"layer" required:"true" description:"The layer to read."`
	Limit int    `query:"limit" required:"true" description:"How many items to read."`
}

// TestARequiredQueryCallWithoutArgumentAnswersItsDeclared400 checks end to end
// that a tool call omitting a required query argument replays without it, so the
// real HTTP binding refuses the request with the operation's declared 400 problem
// document and the handler does not run, while a call giving both arguments
// reaches the handler.
func TestARequiredQueryCallWithoutArgumentAnswersItsDeclared400(t *testing.T) {
	operation := speedhttp.NewOperation[requiredQueryToolInput, struct{}](
		"test.required.read", nethttp.MethodGet, "/items", "Read items", "", nil,
		[]speedhttp.Response{
			{Status: nethttp.StatusNoContent, Description: "No content"},
			{
				Status: nethttp.StatusBadRequest, Description: "A required query argument is missing",
				ProblemType: badRequiredQueryType,
			},
		},
		speedhttp.ExportTool(speedhttp.Tool{Servers: []string{"agent"}}),
	)
	document, err := openapigen.Generate("test.required", "1.0.0",
		speedhttp.Operations{operation})
	if err != nil {
		t.Fatalf("generating the fragment: %v", err)
	}
	spec := speedhttp.Spec{
		Endpoint: "api", Prefix: "api", Version: "v1", Scope: speedhttp.ScopeSystem,
		Document: document,
	}
	tools := buildRuntimeTools(t, []core.Resource[speedhttp.Spec]{
		{Module: "test.required", Value: spec},
	}, manifest.Options{DeclaredEndpoints: []string{"api"}, Servers: []string{"agent"}})
	built := runtimeToolNamed(t, tools, "test.required.read")
	schema, ok := built.def.InputSchema.(map[string]any)
	if !ok {
		t.Fatalf("the input schema is %T, want an object", built.def.InputSchema)
	}
	required, _ := schema["required"].([]string)
	for _, name := range []string{"layer", "limit"} {
		found := false
		for _, listed := range required {
			if listed == name {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("the input schema's required list %v misses %q", required, name)
		}
	}

	var calls []requiredQueryToolInput
	a := newAssembly(t, apiSections())
	a.reg.Register(core.Module{
		Name:      "test.required",
		Resources: []any{spec},
		Init: func(_ context.Context, reg *core.Registry, _ any) error {
			router, resolveErr := core.Resolve[speedhttp.Router](reg)
			if resolveErr != nil {
				return resolveErr
			}
			endpoint, endpointErr := router.Endpoint("api")
			if endpointErr != nil {
				return endpointErr
			}
			endpoint.Route(nethttp.MethodGet, spec.ResolvePath("/items"),
				operation.Handle(func(_ context.Context, in requiredQueryToolInput) (struct{}, error) {
					calls = append(calls, in)
					return struct{}{}, nil
				}))
			return nil
		},
	})
	err = a.drive(t, core.StageServe, withParticipants("test.required"), nil,
		func(_ context.Context, _ *core.Registry) error {
			client := mcpsdk.NewClient(&mcpsdk.Implementation{Name: "test", Version: "1"}, nil)
			session, connectErr := client.Connect(t.Context(), &mcpsdk.StreamableClientTransport{
				Endpoint:             a.baseURL(t, "backend") + "/mcp/agent",
				DisableStandaloneSSE: true,
			}, nil)
			if connectErr != nil {
				t.Fatalf("connecting the SDK client: %v", connectErr)
			}
			t.Cleanup(func() { _ = session.Close() })
			for _, args := range []map[string]any{
				{},
				{"layer": "global"},
				{"limit": 3},
			} {
				before := len(calls)
				result, callErr := session.CallTool(t.Context(), &mcpsdk.CallToolParams{
					Name:      "test.required.read",
					Arguments: args,
				})
				if callErr != nil {
					t.Fatalf("calling test.required.read with %v: %v", args, callErr)
				}
				if !result.IsError {
					t.Errorf("the call with %v is not an error result: %v", args, result.Content)
					continue
				}
				if len(calls) != before {
					t.Errorf("the handler ran for the call with %v", args)
				}
				var problem struct {
					Type   string `json:"type"`
					Status int    `json:"status"`
				}
				text := resultMessage(result)
				if decodeErr := json.Unmarshal([]byte(text), &problem); decodeErr != nil {
					t.Fatalf("the error result of the call with %v is not a problem document: %q: %v",
						args, text, decodeErr)
				}
				if problem.Status != nethttp.StatusBadRequest {
					t.Errorf("the refusal status for %v is %d, want %d",
						args, problem.Status, nethttp.StatusBadRequest)
				}
				if problem.Type != badRequiredQueryType {
					t.Errorf("the refusal problem type for %v is %q, want %q",
						args, problem.Type, badRequiredQueryType)
				}
			}
			before := len(calls)
			result, callErr := session.CallTool(t.Context(), &mcpsdk.CallToolParams{
				Name:      "test.required.read",
				Arguments: map[string]any{"layer": "", "limit": 3},
			})
			if callErr != nil {
				t.Fatalf("calling test.required.read with both arguments: %v", callErr)
			}
			if result.IsError {
				t.Errorf("the call with both arguments is an error result: %v", result.Content)
			}
			if len(calls) != before+1 {
				t.Fatalf("the handler ran %d times for the call with both arguments, want once",
					len(calls)-before)
			}
			if got := calls[before]; got.Layer != "" || got.Limit != 3 {
				t.Errorf("the handler saw %+v, want layer %q and limit 3", got, "")
			}
			return nil
		})
	if err != nil {
		t.Fatalf("the assembly failed: %v", err)
	}
}
