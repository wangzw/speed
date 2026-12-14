package mcp

import (
	"reflect"
	"testing"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/vislake/speed/pkg/core"
	speedhttp "github.com/vislake/speed/pkg/http"
	"github.com/vislake/speed/pkg/mcp/manifest"
)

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

// TestRuntimeToolRoundTripsManifestTool checks that wrapping a manifest tool
// for the runtime and exposing it back for offering filtering keeps every fact,
// including SuccessMediaType for JSON, bodiless and push tools.
func TestRuntimeToolRoundTripsManifestTool(t *testing.T) {
	specs := []core.Resource[speedhttp.Spec]{
		{Module: "test.ops", Value: speedhttp.Spec{
			Endpoint: "api", Prefix: "api", Version: "v1", Scope: speedhttp.ScopeSystem,
			Document: []byte(consistencyOpsDocument),
		}},
		{Module: "test.tasks", Value: tasksSpec(t, "api", speedhttp.ScopeTenants)},
	}
	built, err := manifest.Build(specs, manifest.Options{
		DeclaredEndpoints: []string{"api"},
		Servers:           []string{"agent", "ops"},
	})
	if err != nil {
		t.Fatalf("building the manifest: %v", err)
	}
	var seen int
	for _, server := range built {
		for _, want := range server.Tools {
			seen++
			got := manifestTool(runtimeTool(want))
			if !reflect.DeepEqual(got, want) {
				t.Errorf("tool %q round-trips to %+v, want %+v",
					want.Definition.Name, got, want)
			}
		}
	}
	if seen == 0 {
		t.Fatal("the fixture built no tools")
	}
}
