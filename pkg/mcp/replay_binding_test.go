package mcp

import (
	"context"
	"encoding/json"
	nethttp "net/http"
	"testing"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/vislake/speed/pkg/core"
	speedhttp "github.com/vislake/speed/pkg/http"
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
