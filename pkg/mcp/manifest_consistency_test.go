package mcp

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/vislake/speed/pkg/core"
	speedhttp "github.com/vislake/speed/pkg/http"
	"github.com/vislake/speed/pkg/mcp/manifest"
)

// consistencyOpsDocument exports one ordinary JSON operation, one bodiless
// operation offered to both servers, and one push operation for the drift test.
const consistencyOpsDocument = `{
  "openapi": "3.1.0",
  "info": {"title": "ops", "version": "1.0.0"},
  "paths": {
    "/events": {
      "get": {
        "operationId": "events.stream",
        "summary": "Stream events",
        "responses": {
          "200": {
            "description": "The event stream",
            "content": {"text/event-stream": {"schema": {"type": "string"}}}
          }
        },
        "x-speed-mcp": {"servers": ["agent"], "read_only": true, "destructive": false, "idempotent": true}
      }
    },
    "/ping": {
      "get": {
        "operationId": "system.ping",
        "summary": "Ping the system",
        "responses": {"204": {"description": "No content"}},
        "x-speed-mcp": {"servers": ["agent", "ops"], "read_only": true, "destructive": false, "idempotent": true}
      }
    },
    "/status": {
      "get": {
        "operationId": "system.status",
        "summary": "Read the status",
        "responses": {
          "200": {
            "description": "The status",
            "content": {"application/json": {"schema": {"type": "object", "properties": {"ok": {"type": "boolean"}}}}}
          }
        },
        "x-speed-mcp": {"servers": ["ops"], "read_only": true, "destructive": false, "idempotent": false, "open_world": false}
      }
    }
  }
}`

func consistencySections() map[string]any {
	return map[string]any{
		"http": map[string]any{
			"listeners": map[string]any{
				"backend": map[string]any{"address": "127.0.0.1:0"},
			},
			"endpoints": map[string]any{
				"mcp":   map[string]any{"listener": "backend", "prefixes": []string{"/mcp"}},
				"admin": map[string]any{"listener": "backend", "prefixes": []string{"/admin"}},
				"api":   map[string]any{"listener": "backend", "prefixes": []string{"/api"}},
			},
		},
		"mcp": map[string]any{"servers": map[string]any{
			"agent": map[string]any{"endpoint": "mcp", "path": "/mcp/agent"},
			"ops":   map[string]any{"endpoint": "admin", "path": "/admin/ops"},
		}},
	}
}

func manifestToolNames(tools []manifest.Tool) []string {
	names := make([]string, len(tools))
	for i, tool := range tools {
		names[i] = tool.Definition.Name
	}
	slices.Sort(names)
	return names
}

func hasManifestTool(tools []manifest.Tool, name string) bool {
	for _, tool := range tools {
		if tool.Definition.Name == name {
			return true
		}
	}
	return false
}

func consistencyServer(t *testing.T, servers []manifest.Server, name string) manifest.Server {
	t.Helper()
	for _, server := range servers {
		if server.Name == name {
			return server
		}
	}
	t.Fatalf("no manifest server %q", name)
	return manifest.Server{}
}

func manifestToolOf(t *testing.T, server manifest.Server, name string) manifest.Tool {
	t.Helper()
	for _, tool := range server.Tools {
		if tool.Definition.Name == name {
			return tool
		}
	}
	t.Fatalf("server %q has no tool %q", server.Name, name)
	return manifest.Tool{}
}

func canonicalSchemaJSON(t *testing.T, value any) string {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshaling %v: %v", value, err)
	}
	return string(raw)
}

func assertAnnotationsMatch(t *testing.T, name string, want, got *mcpsdk.ToolAnnotations) {
	t.Helper()
	if (want == nil) != (got == nil) {
		t.Fatalf("tool %q annotations are %v, want %v", name, got, want)
	}
	if want == nil {
		return
	}
	if got.ReadOnlyHint != want.ReadOnlyHint {
		t.Errorf("tool %q readOnlyHint is %v, want %v", name, got.ReadOnlyHint, want.ReadOnlyHint)
	}
	if got.IdempotentHint != want.IdempotentHint {
		t.Errorf("tool %q idempotentHint is %v, want %v", name, got.IdempotentHint, want.IdempotentHint)
	}
	if got.Title != want.Title {
		t.Errorf("tool %q annotations title is %q, want %q", name, got.Title, want.Title)
	}
	for field, pair := range map[string][2]*bool{
		"destructiveHint": {want.DestructiveHint, got.DestructiveHint},
		"openWorldHint":   {want.OpenWorldHint, got.OpenWorldHint},
	} {
		w, g := pair[0], pair[1]
		if (w == nil) != (g == nil) {
			t.Errorf("tool %q %s is %v, want %v", name, field, g, w)
			continue
		}
		if w != nil && *w != *g {
			t.Errorf("tool %q %s is %v, want %v", name, field, *g, *w)
		}
	}
}

func assertToolDefinitionMatches(t *testing.T, want manifest.Tool, got *mcpsdk.Tool) {
	t.Helper()
	expected := want.Definition
	if got.Name != expected.Name {
		t.Errorf("tool name is %q, want %q", got.Name, expected.Name)
	}
	if got.Title != expected.Title {
		t.Errorf("tool %q title is %q, want %q", got.Name, got.Title, expected.Title)
	}
	if got.Description != expected.Description {
		t.Errorf("tool %q description is %q, want %q", got.Name, got.Description, expected.Description)
	}
	assertAnnotationsMatch(t, got.Name, expected.Annotations, got.Annotations)
	if gotJSON, wantJSON := canonicalSchemaJSON(t, got.InputSchema),
		canonicalSchemaJSON(t, expected.InputSchema); gotJSON != wantJSON {
		t.Errorf("tool %q input schema is\n%s\nwant\n%s", got.Name, gotJSON, wantJSON)
	}
	if gotJSON, wantJSON := canonicalSchemaJSON(t, got.OutputSchema),
		canonicalSchemaJSON(t, expected.OutputSchema); gotJSON != wantJSON {
		t.Errorf("tool %q output schema is\n%s\nwant\n%s", got.Name, gotJSON, wantJSON)
	}
}

// TestManifestMatchesToolsList checks a real assembly's tools/list agrees with
// manifest.Build field by field and keeps the server filtering and flag facts.
func TestManifestMatchesToolsList(t *testing.T) {
	opsSpec := speedhttp.Spec{
		Endpoint: "api", Prefix: "api", Version: "v1", Scope: speedhttp.ScopeSystem,
		Document: []byte(consistencyOpsDocument),
	}
	tasksSpecValue := tasksSpec(t, "api", speedhttp.ScopeTenants)
	expected, err := manifest.Build([]core.Resource[speedhttp.Spec]{
		{Module: "test.first", Value: opsSpec},
		{Module: "test.second", Value: tasksSpecValue},
	}, manifest.Options{
		DeclaredEndpoints: []string{"admin", "api", "mcp"},
		Servers:           []string{"agent", "ops"},
	})
	if err != nil {
		t.Fatalf("building the expected manifest: %v", err)
	}
	if len(expected) != 2 || expected[0].Name != "agent" || expected[1].Name != "ops" {
		t.Fatalf("expected servers are %+v", expected)
	}
	agent := consistencyServer(t, expected, "agent")
	ops := consistencyServer(t, expected, "ops")
	if hasManifestTool(agent.Tools, "system.status") {
		t.Error("the agent server received a tool exported only to ops")
	}
	for _, name := range []string{"tasks.get", "tasks.patch", "events.stream"} {
		if hasManifestTool(ops.Tools, name) {
			t.Errorf("the ops server received %q, which is not exported to it", name)
		}
	}
	if !hasManifestTool(agent.Tools, "system.ping") || !hasManifestTool(ops.Tools, "system.ping") {
		t.Error("system.ping was not offered to both configured servers")
	}

	get := manifestToolOf(t, agent, "tasks.get")
	if get.Module != "test.second" || get.Endpoint != "api" || get.Method != "GET" ||
		get.Path != "/api/v1/tenants/{tenant}/tasks/{task}" ||
		!slices.Equal(get.PathParams, []string{"tenant", "task"}) ||
		!slices.Equal(get.Query, []string{"fields"}) || get.Body {
		t.Errorf("tasks.get facts are %+v", get)
	}
	if get.Stream || !get.Tenanted || get.SuccessMediaType != "application/json" {
		t.Errorf("tasks.get flags are stream=%v tenanted=%v media=%q",
			get.Stream, get.Tenanted, get.SuccessMediaType)
	}
	patch := manifestToolOf(t, agent, "tasks.patch")
	if patch.Stream || !patch.Tenanted || !patch.Body || patch.SuccessMediaType != "application/json" {
		t.Errorf("tasks.patch facts are %+v", patch)
	}
	pingAgent := manifestToolOf(t, agent, "system.ping")
	if pingAgent.Stream || pingAgent.Tenanted || pingAgent.SuccessMediaType != "" {
		t.Errorf("system.ping flags are stream=%v tenanted=%v media=%q",
			pingAgent.Stream, pingAgent.Tenanted, pingAgent.SuccessMediaType)
	}
	status := manifestToolOf(t, ops, "system.status")
	if status.Stream || status.Tenanted || status.SuccessMediaType != "application/json" {
		t.Errorf("system.status flags are stream=%v tenanted=%v media=%q",
			status.Stream, status.Tenanted, status.SuccessMediaType)
	}
	stream := manifestToolOf(t, agent, "events.stream")
	if !stream.Stream || stream.Tenanted || stream.SuccessMediaType != "text/event-stream" {
		t.Errorf("events.stream flags are stream=%v tenanted=%v media=%q",
			stream.Stream, stream.Tenanted, stream.SuccessMediaType)
	}

	a := newAssembly(t, consistencySections())
	registerSpecModule(a.reg, "test.first", opsSpec)
	registerSpecModule(a.reg, "test.second", tasksSpecValue)
	participants := withParticipants(append(tenantParticipants(a), "test.first", "test.second")...)
	err = a.drive(t, core.StageServe, participants, nil,
		func(_ context.Context, _ *core.Registry) error {
			base := a.baseURL(t, "backend")
			for _, mounted := range []struct {
				server manifest.Server
				url    string
			}{
				{server: agent, url: base + "/mcp/agent"},
				{server: ops, url: base + "/admin/ops"},
			} {
				session := connectSession(t, mounted.url)
				listed, listErr := session.ListTools(t.Context(), nil)
				if listErr != nil {
					t.Fatalf("tools/list on %s: %v", mounted.server.Name, listErr)
				}
				if got, want := manifestToolNamesFromListed(listed.Tools),
					manifestToolNames(mounted.server.Tools); !slices.Equal(got, want) {
					t.Errorf("server %s lists %v, want %v", mounted.server.Name, got, want)
				}
				byName := make(map[string]*mcpsdk.Tool, len(listed.Tools))
				for _, tool := range listed.Tools {
					byName[tool.Name] = tool
				}
				for _, want := range mounted.server.Tools {
					got, ok := byName[want.Definition.Name]
					if !ok {
						t.Errorf("server %s did not list %q", mounted.server.Name,
							want.Definition.Name)
						continue
					}
					assertToolDefinitionMatches(t, want, got)
				}
			}
			return nil
		})
	if err != nil {
		t.Fatalf("the assembly failed: %v", err)
	}
}

func manifestToolNamesFromListed(tools []*mcpsdk.Tool) []string {
	names := make([]string, len(tools))
	for i, tool := range tools {
		names[i] = tool.Name
	}
	slices.Sort(names)
	return names
}
