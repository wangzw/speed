package manifest

import (
	"slices"
	"testing"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

func offeredTool(name string, tenanted bool) Tool {
	return Tool{
		Definition: &mcpsdk.Tool{Name: name},
		Method:     "GET",
		Path:       "/api/v1/tenants/{tenant}/items",
		PathParams: []string{"tenant"},
		Tenanted:   tenanted,
	}
}

func toolNames(tools []Tool) []string {
	names := make([]string, len(tools))
	for i, tool := range tools {
		names[i] = tool.Definition.Name
	}
	return names
}

// TestFilterForOfferingKeepsAllWithNoDrops checks ordinary tools and tenanted
// tools with a nil PathReason survive untouched.
func TestFilterForOfferingKeepsAllWithNoDrops(t *testing.T) {
	input := []Server{
		{Name: "agent", Tools: []Tool{
			offeredTool("ordinary.a", false),
			offeredTool("tenanted.a", true),
		}},
		{Name: "empty"},
	}
	kept, dropped := FilterForOffering(input, Offering{})
	if dropped != nil {
		t.Errorf("dropped is %v, want nil", dropped)
	}
	if len(kept) != 2 || kept[0].Name != "agent" || kept[1].Name != "empty" {
		t.Fatalf("kept servers are %+v", kept)
	}
	if got := toolNames(kept[0].Tools); !slices.Equal(got, []string{"ordinary.a", "tenanted.a"}) {
		t.Errorf("agent tools are %v", got)
	}
	if len(kept[1].Tools) != 0 {
		t.Errorf("empty server has %d tools", len(kept[1].Tools))
	}
}

// TestFilterForOfferingDoesNotMutateInput checks the input servers and Tools
// slices are left unchanged and the result owns new slices.
func TestFilterForOfferingDoesNotMutateInput(t *testing.T) {
	input := []Server{
		{Name: "agent", Tools: []Tool{
			offeredTool("ordinary.a", false),
			offeredTool("tenanted.a", true),
		}},
	}
	kept, _ := FilterForOffering(input, Offering{
		PathReason: func(string, string, []string) string { return "not addressable" },
	})
	if got := toolNames(input[0].Tools); !slices.Equal(got, []string{"ordinary.a", "tenanted.a"}) {
		t.Errorf("input tools changed to %v", got)
	}
	if len(input[0].Tools) != 2 || input[0].Tools[1].Definition.Name != "tenanted.a" {
		t.Errorf("input kept tools changed to %+v", input[0].Tools)
	}
	kept[0].Tools[0].Definition = &mcpsdk.Tool{Name: "changed"}
	if input[0].Tools[0].Definition.Name != "ordinary.a" {
		t.Error("kept tools alias the input Tools slice")
	}
	kept[0].Name = "changed-server"
	kept = append(kept, Server{Name: "extra"})
	if len(kept) != 2 {
		t.Errorf("appending to kept gave it %d servers, want 2", len(kept))
	}
	if input[0].Name != "agent" {
		t.Errorf("changing the kept server changed the input to %q", input[0].Name)
	}
	if len(input) != 1 {
		t.Errorf("appending to kept changed the input slice length to %d", len(input))
	}
}

// TestFilterForOfferingDropsAllTenantedWithReason checks TenantedReason drops
// every tenanted tool in one sorted group without calling PathReason.
func TestFilterForOfferingDropsAllTenantedWithReason(t *testing.T) {
	called := false
	input := []Server{
		{Name: "agent", Tools: []Tool{
			offeredTool("tasks.patch", true),
			offeredTool("system.status", false),
		}},
		{Name: "ops", Tools: []Tool{
			offeredTool("tasks.get", true),
		}},
		{Name: "still-empty"},
	}
	kept, dropped := FilterForOffering(input, Offering{
		TenantedReason: "no tenant addresser is assembled",
		PathReason: func(string, string, []string) string {
			called = true
			return "should not be called"
		},
	})
	if called {
		t.Error("PathReason was called with a TenantedReason")
	}
	if len(kept) != 3 {
		t.Fatalf("kept servers are %d, want 3", len(kept))
	}
	if got := toolNames(kept[0].Tools); !slices.Equal(got, []string{"system.status"}) {
		t.Errorf("agent kept tools are %v, want [system.status]", got)
	}
	if len(kept[1].Tools) != 0 || len(kept[2].Tools) != 0 {
		t.Errorf("ops has %d tools and still-empty has %d", len(kept[1].Tools), len(kept[2].Tools))
	}
	if len(dropped) != 1 {
		t.Fatalf("dropped groups are %+v, want one", dropped)
	}
	if dropped[0].Reason != "no tenant addresser is assembled" {
		t.Errorf("reason is %q", dropped[0].Reason)
	}
	if got, want := dropped[0].Tools, []string{"tasks.get", "tasks.patch"}; !slices.Equal(got, want) {
		t.Errorf("dropped tools are %v, want %v", got, want)
	}
}

// TestFilterForOfferingDropsNoTenantedToolsWithReason checks a non-empty
// TenantedReason with no tenanted tools produces no dropped groups.
func TestFilterForOfferingDropsNoTenantedToolsWithReason(t *testing.T) {
	input := []Server{{Name: "agent", Tools: []Tool{offeredTool("system.status", false)}}}
	kept, dropped := FilterForOffering(input, Offering{TenantedReason: "no addresser"})
	if len(kept) != 1 || len(kept[0].Tools) != 1 {
		t.Errorf("kept servers are %+v", kept)
	}
	if len(dropped) != 0 {
		t.Errorf("dropped is %v, want none", dropped)
	}
}

func pathTool(name, method, path string, pathParams []string, tenanted bool) Tool {
	return Tool{
		Definition: &mcpsdk.Tool{Name: name},
		Method:     method,
		Path:       path,
		PathParams: pathParams,
		Tenanted:   tenanted,
	}
}

// TestFilterForOfferingGroupsPathReasonsSorted checks per-tool PathReason
// grouping, sorting of reasons and names, ordinary tools untouched, and a
// duplicated name dropped on two servers.
func TestFilterForOfferingGroupsPathReasonsSorted(t *testing.T) {
	getTool := pathTool("tasks.get", "GET", "/api/v1/tenants/{tenant}/items",
		[]string{"tenant"}, true)
	patchTool := pathTool("tasks.patch", "PATCH", "/api/v1/tenants/{tenant}/items/{item}",
		[]string{"tenant", "item"}, true)
	input := []Server{
		{Name: "agent", Tools: []Tool{
			offeredTool("ordinary.a", false),
			getTool,
			patchTool,
		}},
		{Name: "ops", Tools: []Tool{
			getTool,
			offeredTool("system.status", false),
		}},
	}
	kept, dropped := FilterForOffering(input, Offering{
		PathReason: func(method, path string, pathParams []string) string {
			if path == getTool.Path {
				if method != "GET" || !slices.Equal(pathParams, []string{"tenant"}) {
					t.Errorf("PathReason got %s %s %v for the get tool", method, path, pathParams)
				}
				return "second reason"
			}
			if path == patchTool.Path {
				if method != "PATCH" ||
					!slices.Equal(pathParams, []string{"tenant", "item"}) {
					t.Errorf("PathReason got %s %s %v for the patch tool", method, path, pathParams)
				}
				return "first reason"
			}
			t.Errorf("PathReason was called for an ordinary tool: %s %s %v", method, path, pathParams)
			return ""
		},
	})
	if got := toolNames(kept[0].Tools); !slices.Equal(got, []string{"ordinary.a"}) {
		t.Errorf("agent kept tools are %v, want [ordinary.a]", got)
	}
	if got := toolNames(kept[1].Tools); !slices.Equal(got, []string{"system.status"}) {
		t.Errorf("ops kept tools are %v, want [system.status]", got)
	}
	if len(dropped) != 2 {
		t.Fatalf("dropped groups are %+v, want two", dropped)
	}
	if dropped[0].Reason != "first reason" || dropped[1].Reason != "second reason" {
		t.Errorf("reasons are %q then %q", dropped[0].Reason, dropped[1].Reason)
	}
	if got, want := dropped[0].Tools, []string{"tasks.patch"}; !slices.Equal(got, want) {
		t.Errorf("first reason tools are %v, want %v", got, want)
	}
	if got, want := dropped[1].Tools, []string{"tasks.get", "tasks.get"}; !slices.Equal(got, want) {
		t.Errorf("second reason tools are %v, want %v", got, want)
	}
}

// TestFilterForOfferingKeepsTenantedToolWithEmptyPathReason checks an empty
// PathReason answer keeps the tool in place while another tenanted tool with a
// reason is dropped.
func TestFilterForOfferingKeepsTenantedToolWithEmptyPathReason(t *testing.T) {
	keep := pathTool("tasks.keep", "GET", "/keep", []string{"tenant"}, true)
	drop := pathTool("tasks.drop", "GET", "/drop", []string{"tenant"}, true)
	input := []Server{{Name: "agent", Tools: []Tool{
		offeredTool("ordinary.a", false),
		keep,
		drop,
	}}}
	kept, dropped := FilterForOffering(input, Offering{
		PathReason: func(_ string, path string, _ []string) string {
			if path == keep.Path {
				return ""
			}
			return "not addressable"
		},
	})
	if got, want := toolNames(kept[0].Tools), []string{"ordinary.a", "tasks.keep"}; !slices.Equal(got, want) {
		t.Errorf("agent kept tools are %v, want %v", got, want)
	}
	if len(dropped) != 1 {
		t.Fatalf("dropped groups are %+v, want one", dropped)
	}
	if dropped[0].Reason != "not addressable" {
		t.Errorf("reason is %q, want %q", dropped[0].Reason, "not addressable")
	}
	if got, want := dropped[0].Tools, []string{"tasks.drop"}; !slices.Equal(got, want) {
		t.Errorf("dropped tools are %v, want %v", got, want)
	}
}

// TestFilterForOfferingOrdersReasonsAndNames checks dropped groups sort by
// reason ascending and names ascending within each group.
func TestFilterForOfferingOrdersReasonsAndNames(t *testing.T) {
	input := []Server{
		{Name: "agent", Tools: []Tool{
			pathTool("zeta", "GET", "/zeta", nil, true),
			pathTool("beta", "GET", "/beta", nil, true),
		}},
		{Name: "ops", Tools: []Tool{
			pathTool("alpha", "GET", "/alpha", nil, true),
			pathTool("omega", "GET", "/omega", nil, true),
		}},
	}
	reasons := map[string]string{
		"/zeta":  "z reason",
		"/beta":  "a reason",
		"/alpha": "z reason",
		"/omega": "a reason",
	}
	kept, dropped := FilterForOffering(input, Offering{
		PathReason: func(_ string, path string, _ []string) string {
			return reasons[path]
		},
	})
	if len(kept) != 2 || len(kept[0].Tools) != 0 || len(kept[1].Tools) != 0 {
		t.Errorf("kept servers are %+v, want two entries with zero tools", kept)
	}
	if len(dropped) != 2 {
		t.Fatalf("dropped groups are %+v, want two", dropped)
	}
	if dropped[0].Reason != "a reason" || dropped[1].Reason != "z reason" {
		t.Errorf("reasons are %q then %q", dropped[0].Reason, dropped[1].Reason)
	}
	if got, want := dropped[0].Tools, []string{"beta", "omega"}; !slices.Equal(got, want) {
		t.Errorf("a reason tools are %v, want %v", got, want)
	}
	if got, want := dropped[1].Tools, []string{"alpha", "zeta"}; !slices.Equal(got, want) {
		t.Errorf("z reason tools are %v, want %v", got, want)
	}
}
