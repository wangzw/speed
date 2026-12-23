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

const remainderChainFragment = `{
  "openapi": "3.1.0",
  "info": {"title": "files", "version": "1.0.0"},
  "paths": {
    "/files/{target}": {
      "get": {
        "operationId": "files.read",
        "summary": "Read a file",
        "parameters": [
          {"name": "target", "in": "path", "required": true, "schema": {"type": "string"}, "x-speed-path-remainder": true}
        ],
        "responses": {"200": {"description": "The file", "content": {"application/json": {"schema": {"type": "object", "properties": {"target": {"type": "string"}}}}}}},
        "x-speed-mcp": {"servers": ["agent"], "read_only": true, "destructive": false, "idempotent": true}
      }
    }
  }
}`

type readFileInput struct {
	Target string `path:"target"`
}

type readFileOutput struct {
	Target string `json:"target"`
}

// TestACatchAllOperationReceivesTheSlashesOfAToolCall checks that a tool call
// with a slash-holding argument replays through Dispatch to an operation whose
// handler receives the value with its slashes.
func TestACatchAllOperationReceivesTheSlashesOfAToolCall(t *testing.T) {
	operation := speedhttp.NewOperation[readFileInput, readFileOutput](
		"files.read", nethttp.MethodGet, "/files/*target", "Read a file", "",
		nil,
		[]speedhttp.Response{{
			Status:      nethttp.StatusOK,
			Description: "The file",
			Body:        &speedhttp.Body{MediaType: "application/json"},
		}},
	)
	spec := speedhttp.Spec{
		Endpoint: "api", Prefix: "api", Version: "v1", Scope: speedhttp.ScopeSystem,
		Document: []byte(remainderChainFragment),
	}
	a := newAssembly(t, apiSections())
	a.reg.Register(core.Module{
		Name:      "test.files",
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
			endpoint.Route(nethttp.MethodGet, spec.ResolvePath("/files/*target"),
				operation.Handle(func(_ context.Context, in readFileInput) (readFileOutput, error) {
					return readFileOutput(in), nil
				}))
			return nil
		},
	})
	err := a.drive(t, core.StageServe, withParticipants("test.files"), nil,
		func(_ context.Context, _ *core.Registry) error {
			session := connectSession(t, a.baseURL(t, "backend")+"/mcp/agent")
			result, err := session.CallTool(t.Context(), &mcpsdk.CallToolParams{
				Name:      "files.read",
				Arguments: map[string]any{"target": "feature/x y"},
			})
			if err != nil {
				t.Fatalf("calling files.read: %v", err)
			}
			if result.IsError {
				t.Fatalf("the tool call is an error: %s", resultMessage(result))
			}
			var got readFileOutput
			if err := json.Unmarshal([]byte(resultMessage(result)), &got); err != nil {
				t.Fatalf("the tool result is not JSON: %q: %v", resultMessage(result), err)
			}
			if got.Target != "feature/x y" {
				t.Errorf("the handler received the target %q, want %q", got.Target, "feature/x y")
			}
			return nil
		})
	if err != nil {
		t.Fatalf("the assembly failed: %v", err)
	}
}
