package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	nethttp "net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/vislake/speed/pkg/authz"
	"github.com/vislake/speed/pkg/core"
	speedhttp "github.com/vislake/speed/pkg/http"
	"github.com/vislake/speed/pkg/mcp/manifest"
)

// tasksDocument reads the fragment fixture as bytes, for a Spec declaration.
func tasksDocument(t *testing.T) []byte {
	t.Helper()
	document, err := os.ReadFile(filepath.Join("manifest", "testdata", "tasks.json"))
	if err != nil {
		t.Fatalf("reading the fragment fixture: %v", err)
	}
	return document
}

func tasksSpec(t *testing.T, endpoint string, scope speedhttp.Scope) speedhttp.Spec {
	t.Helper()
	return speedhttp.Spec{
		Endpoint: endpoint,
		Prefix:   "api",
		Version:  "v1",
		Scope:    scope,
		Document: tasksDocument(t),
	}
}

func registerSpecModule(reg *core.Registry, name string, resources ...any) {
	reg.Register(core.Module{Name: name, Resources: resources})
}

// withParticipants returns the default assembly's participants plus names.
func withParticipants(names ...string) []string {
	return append(append([]string(nil), defaultParticipants...), names...)
}

// connectSession connects an SDK client to a listening MCP endpoint.
func connectSession(t *testing.T, endpoint string) *mcpsdk.ClientSession {
	t.Helper()
	client := mcpsdk.NewClient(&mcpsdk.Implementation{Name: "test", Version: "1"}, nil)
	session, err := client.Connect(t.Context(), &mcpsdk.StreamableClientTransport{
		Endpoint:             endpoint,
		DisableStandaloneSSE: true,
	}, nil)
	if err != nil {
		t.Fatalf("connecting the SDK client: %v", err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session
}

func toolNames(tools []*mcpsdk.Tool) []string {
	names := make([]string, len(tools))
	for i, tool := range tools {
		names[i] = tool.Name
	}
	slices.Sort(names)
	return names
}

func toolByName(tools []*mcpsdk.Tool, name string) *mcpsdk.Tool {
	for _, tool := range tools {
		if tool.Name == name {
			return tool
		}
	}
	return nil
}

// TestToolsListEqualsTheExportedOperations checks through an SDK client that a
// server lists the exported operations of the enabled set, the same list for
// every caller.
func TestToolsListEqualsTheExportedOperations(t *testing.T) {
	servers := map[string]any{
		"agent": map[string]any{"endpoint": "mcp", "path": "/mcp/agent"},
	}
	a := newAssembly(t, workingSections(servers))
	registerSpecModule(a.reg, "test.tasks", tasksSpec(t, "mcp", speedhttp.ScopeTenants))
	participants := withParticipants(append(tenantParticipants(a), "test.tasks")...)
	err := a.drive(t, core.StageServe, participants, nil,
		func(_ context.Context, _ *core.Registry) error {
			endpoint := a.baseURL(t, "backend") + "/mcp/agent"
			session := connectSession(t, endpoint)
			listed, err := session.ListTools(t.Context(), nil)
			if err != nil {
				t.Fatalf("tools/list: %v", err)
			}
			names := toolNames(listed.Tools)
			want := []string{"tasks.get", "tasks.patch"}
			if !slices.Equal(names, want) {
				t.Errorf("tools/list returned %v, want %v", names, want)
			}
			get := toolByName(listed.Tools, "tasks.get")
			patch := toolByName(listed.Tools, "tasks.patch")
			if get == nil || patch == nil {
				return nil
			}
			if get.Title != "Read a task" {
				t.Errorf("the title of tasks.get is %q", get.Title)
			}
			if patch.Annotations == nil || patch.Annotations.OpenWorldHint == nil ||
				*patch.Annotations.OpenWorldHint {
				t.Errorf("openWorldHint of tasks.patch is %v", patch.Annotations)
			}
			properties := inputProperties(t, patch)
			if _, tenanted := properties["tenant"]; tenanted {
				t.Error("the tenant-scoped tool's input schema keeps the tenant property")
			}
			if _, hasTask := properties["task"]; !hasTask {
				t.Error("the tenant-scoped tool's input schema drops the task property")
			}

			second := connectSession(t, endpoint)
			again, err := second.ListTools(t.Context(), nil)
			if err != nil {
				t.Fatalf("the second caller's tools/list: %v", err)
			}
			if got := toolNames(again.Tools); !slices.Equal(got, names) {
				t.Errorf("the second caller sees %v, want %v", got, names)
			}
			return nil
		})
	if err != nil {
		t.Fatalf("the assembly failed: %v", err)
	}
}

// inputProperties returns the properties object of a listed tool's input schema.
func inputProperties(t *testing.T, tool *mcpsdk.Tool) map[string]any {
	t.Helper()
	schema, ok := tool.InputSchema.(map[string]any)
	if !ok {
		t.Fatalf("the input schema of %q is %T, want an object", tool.Name, tool.InputSchema)
	}
	properties, ok := schema["properties"].(map[string]any)
	if !ok {
		t.Fatalf("the input schema of %q carries no properties: %v", tool.Name, schema)
	}
	return properties
}

// TestADisabledModuleGivesNoTool checks that a module the run turns off
// contributes no tool even though its fragment is declared.
func TestADisabledModuleGivesNoTool(t *testing.T) {
	servers := map[string]any{
		"agent": map[string]any{"endpoint": "mcp", "path": "/mcp/agent"},
	}
	a := newAssembly(t, workingSections(servers))
	a.reg.Register(core.Module{
		Name:      "test.off",
		Resources: []any{tasksSpec(t, "mcp", speedhttp.ScopeTenants)},
		Prepare: func(context.Context, *core.Registry) (core.Enablement, error) {
			return core.Enablement{State: core.StateDisabled, Reason: "turned off for the test"}, nil
		},
	})
	if err := a.drive(t, core.StageStart, withParticipants("test.off"), nil, nil); err != nil {
		t.Fatalf("the assembly failed: %v", err)
	}
	assertServerWithoutTools(t, a)
}

// TestAModuleReachedOnlyThroughAllResourcesGivesNoTool checks that a module the
// run reads for declarations alone contributes no tool.
func TestAModuleReachedOnlyThroughAllResourcesGivesNoTool(t *testing.T) {
	servers := map[string]any{
		"agent": map[string]any{"endpoint": "mcp", "path": "/mcp/agent"},
	}
	a := newAssembly(t, workingSections(servers))
	registerSpecModule(a.reg, "test.declared", tasksSpec(t, "mcp", speedhttp.ScopeTenants))
	declared := []core.Declaration{{Name: "test.declared", AllResources: true}}
	if err := a.drive(t, core.StageStart, nil, declared, nil); err != nil {
		t.Fatalf("the assembly failed: %v", err)
	}
	assertServerWithoutTools(t, a)
}

// assertServerWithoutTools checks that Start wrote the no-tools warning.
func assertServerWithoutTools(t *testing.T, a *assembly) {
	t.Helper()
	for _, record := range records(t, a.logs) {
		if record["msg"] == "mcp: a server is mounted without tools" {
			return
		}
	}
	t.Errorf("Start wrote no warning for a server without tools; its log is:\n%s", a.logs.String())
}

// TestStartListsTheBuiltToolNames checks that the per-server info line names
// the tools the server offers.
func TestStartListsTheBuiltToolNames(t *testing.T) {
	servers := map[string]any{
		"agent": map[string]any{"endpoint": "mcp", "path": "/mcp/agent"},
	}
	a := newAssembly(t, workingSections(servers))
	registerSpecModule(a.reg, "test.tasks", tasksSpec(t, "mcp", speedhttp.ScopeTenants))
	participants := withParticipants(append(tenantParticipants(a), "test.tasks")...)
	if err := a.drive(t, core.StageStart, participants, nil, nil); err != nil {
		t.Fatalf("the assembly failed: %v", err)
	}
	for _, record := range records(t, a.logs) {
		if record["msg"] != "mcp: a server is mounted" {
			continue
		}
		raw, ok := record["tools"].([]any)
		if !ok {
			t.Fatalf("the info line carries no tools list: %v", record)
		}
		var names []string
		for _, rawName := range raw {
			name, ok := rawName.(string)
			if !ok {
				t.Fatalf("the info line's tools list carries %v, want names", record["tools"])
			}
			names = append(names, name)
		}
		if want := []string{"tasks.get", "tasks.patch"}; !slices.Equal(names, want) {
			t.Errorf("the info line lists %v, want %v", names, want)
		}
		return
	}
	t.Errorf("Start wrote no server info line; its log is:\n%s", a.logs.String())
}

// TestAnUnconfiguredServerIsSkippedWithInfo checks that an export to a server
// the configuration does not define is logged and skipped.
func TestAnUnconfiguredServerIsSkippedWithInfo(t *testing.T) {
	servers := map[string]any{
		"user": map[string]any{"endpoint": "mcp", "path": "/mcp/user"},
	}
	a := newAssembly(t, workingSections(servers))
	registerSpecModule(a.reg, "test.tasks", tasksSpec(t, "mcp", speedhttp.ScopeTenants))
	if err := a.drive(t, core.StageInit, withParticipants("test.tasks"), nil, nil); err != nil {
		t.Fatalf("the assembly failed: %v", err)
	}
	for _, record := range records(t, a.logs) {
		if record["msg"] != "mcp: an operation exports a tool to a server the configuration "+
			"does not define" {
			continue
		}
		if record["server"] != "agent" || record["module"] != "test.tasks" {
			t.Errorf("the skipped export is recorded as %v", record)
		}
		return
	}
	t.Errorf("the export to the unconfigured server was not logged; its log is:\n%s",
		a.logs.String())
}

// TestAnUndeclaredSpecEndpointFailsInit checks that a Spec naming an endpoint
// the assembly does not declare fails with http.ErrUnknownEndpoint.
func TestAnUndeclaredSpecEndpointFailsInit(t *testing.T) {
	servers := map[string]any{
		"agent": map[string]any{"endpoint": "mcp", "path": "/mcp/agent"},
	}
	a := newAssembly(t, workingSections(servers))
	registerSpecModule(a.reg, "test.tasks", tasksSpec(t, "missing", speedhttp.ScopeSystem))
	err := a.drive(t, core.StageInit, withParticipants("test.tasks"), nil, nil)
	if !errors.Is(err, speedhttp.ErrUnknownEndpoint) {
		t.Fatalf("Init returned %v, want an error wrapping http.ErrUnknownEndpoint", err)
	}
	for _, want := range []string{"test.tasks", `"missing"`} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the error does not name %s: %v", want, err)
		}
	}
}

// hostRouter is a Router the host supplied in place of the built-in one. Its
// Endpoint refuses every name with a marker text of its own, and Endpoints
// declares nothing.
type hostRouter struct{ endpointErr error }

func (r hostRouter) Endpoint(string) (speedhttp.Endpoint, error) { return nil, r.endpointErr }

func (hostRouter) Endpoints() []string { return nil }

func (hostRouter) Dispatch(context.Context, string, nethttp.ResponseWriter,
	*nethttp.Request,
) error {
	return nil
}

// TestASuppliedRouterEndpointTextIsPreserved checks that Init passes the
// Router's own acceptance decision and error text through CheckEndpoint rather
// than replacing them with the built-in router's wording.
func TestASuppliedRouterEndpointTextIsPreserved(t *testing.T) {
	const marker = "the router the host supplied rejects every endpoint"
	servers := map[string]any{
		"agent": map[string]any{"endpoint": "mcp", "path": "/mcp/agent"},
	}
	a := newAssembly(t, workingSections(servers))
	a.reg.Supply(hostRouter{
		endpointErr: fmt.Errorf("%w: %s", speedhttp.ErrUnknownEndpoint, marker),
	}, speedhttp.ModuleName)
	registerSpecModule(a.reg, "test.tasks", tasksSpec(t, "api", speedhttp.ScopeSystem))
	err := a.drive(t, core.StageInit, withParticipants("test.tasks"), nil, nil)
	if !errors.Is(err, speedhttp.ErrUnknownEndpoint) {
		t.Fatalf("Init returned %v, want an error wrapping http.ErrUnknownEndpoint", err)
	}
	if !strings.Contains(err.Error(), marker) {
		t.Errorf("the error does not preserve the supplied Router text: %v", err)
	}
	want := `core: module "mcp" Init: mcp: the operation "tasks.get" of module ` +
		`"test.tasks" declares a tool on the endpoint "api" of its Spec: ` +
		`http: endpoint name was never declared: ` + marker
	if err.Error() != want {
		t.Errorf("the error is\n%s\nwant\n%s", err.Error(), want)
	}
}

// TestBuiltInRouterAndManifestAgreeOnUnknownEndpointText checks that the
// built-in Router's unknown-endpoint text and manifest.Build's endpoint check
// produce the same wording, both directly and through Init.
func TestBuiltInRouterAndManifestAgreeOnUnknownEndpointText(t *testing.T) {
	a := newAssembly(t, workingSections(nil))
	var manifestText string
	err := a.drive(t, core.StageInit, defaultParticipants, nil,
		func(_ context.Context, reg *core.Registry) error {
			router, err := core.Resolve[speedhttp.Router](reg)
			if err != nil {
				return err
			}
			_, routerErr := router.Endpoint("missing")
			if routerErr == nil {
				t.Fatal("the built-in router accepted an unknown endpoint")
			}
			want := fmt.Sprintf("mcp: the operation %q of module %q declares a tool on "+
				"the endpoint %q of its Spec: %s", "tasks.get", "test.tasks", "missing",
				routerErr.Error())
			_, buildErr := manifest.Build([]core.Resource[speedhttp.Spec]{
				{Module: "test.tasks", Value: tasksSpec(t, "missing", speedhttp.ScopeSystem)},
			}, manifest.Options{
				DeclaredEndpoints: router.Endpoints(),
				Servers:           []string{"agent"},
			})
			if buildErr == nil {
				t.Fatal("manifest.Build accepted an unknown endpoint")
			}
			if buildErr.Error() != want {
				t.Errorf("manifest.Build error is\n%s\nwant\n%s", buildErr.Error(), want)
			}
			manifestText = want
			return nil
		})
	if err != nil {
		t.Fatalf("the drive returned %v", err)
	}

	b := newAssembly(t, workingSections(map[string]any{
		"agent": map[string]any{"endpoint": "mcp", "path": "/mcp/agent"},
	}))
	registerSpecModule(b.reg, "test.tasks", tasksSpec(t, "missing", speedhttp.ScopeSystem))
	runtimeErr := b.drive(t, core.StageInit, withParticipants("test.tasks"), nil, nil)
	if runtimeErr == nil {
		t.Fatal("Init accepted an unknown endpoint")
	}
	if want := `core: module "mcp" Init: ` + manifestText; runtimeErr.Error() != want {
		t.Errorf("Init error is\n%s\nwant\n%s", runtimeErr.Error(), want)
	}
}

// TestTwoToolsOfOneNameOnOneServerFailInit checks that a conflict names the
// server, the tool and both modules.
func TestTwoToolsOfOneNameOnOneServerFailInit(t *testing.T) {
	servers := map[string]any{
		"agent": map[string]any{"endpoint": "mcp", "path": "/mcp/agent"},
	}
	a := newAssembly(t, workingSections(servers))
	registerSpecModule(a.reg, "aaa.one", tasksSpec(t, "mcp", speedhttp.ScopeTenants))
	registerSpecModule(a.reg, "bbb.two", tasksSpec(t, "mcp", speedhttp.ScopeTenants))
	err := a.drive(t, core.StageInit, withParticipants("aaa.one", "bbb.two"), nil, nil)
	if !errors.Is(err, ErrToolConflict) {
		t.Fatalf("Init returned %v, want ErrToolConflict", err)
	}
	for _, want := range []string{`"agent"`, `"tasks.get"`, `"aaa.one"`, `"bbb.two"`} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the error does not name %s: %v", want, err)
		}
	}
}

const tasksPath = "/{tenant}/tasks/{task}"

// tasksDocumentWith decodes the shared fragment, applies mutate and encodes it
// again, so a case can break one part of a valid fragment.
func tasksDocumentWith(t *testing.T, mutate func(map[string]any)) []byte {
	t.Helper()
	var document map[string]any
	if err := json.Unmarshal(tasksDocument(t), &document); err != nil {
		t.Fatalf("decoding the fragment fixture: %v", err)
	}
	mutate(document)
	raw, err := json.Marshal(document)
	if err != nil {
		t.Fatalf("encoding the mutated fragment: %v", err)
	}
	return raw
}

func fragmentPathItemDocument(t *testing.T, document map[string]any, path string) map[string]any {
	t.Helper()
	paths, ok := document["paths"].(map[string]any)
	if !ok {
		t.Fatalf("the fragment has no paths object")
	}
	item, ok := paths[path].(map[string]any)
	if !ok {
		t.Fatalf("the fragment has no path item %q", path)
	}
	return item
}

func fragmentOperationDocument(t *testing.T, document map[string]any, path, method string) map[string]any {
	t.Helper()
	operation, ok := fragmentPathItemDocument(t, document, path)[method].(map[string]any)
	if !ok {
		t.Fatalf("the fragment has no %s operation at %q", method, path)
	}
	return operation
}

func extensionDocument(t *testing.T, document map[string]any, path, method string) map[string]any {
	t.Helper()
	extension, ok := fragmentOperationDocument(t, document, path, method)["x-speed-mcp"].(map[string]any)
	if !ok {
		t.Fatalf("the operation %s %s carries no extension", method, path)
	}
	return extension
}

func tasksSpecDocument(t *testing.T, document []byte, endpoint string, scope speedhttp.Scope) speedhttp.Spec {
	t.Helper()
	return speedhttp.Spec{
		Endpoint: endpoint,
		Prefix:   "api",
		Version:  "v1",
		Scope:    scope,
		Document: document,
	}
}

// assertInitRejectsFragment checks that a fragment fails Init with
// ErrUnsupportedOperation, naming the module and the operation.
func assertInitRejectsFragment(t *testing.T, document []byte, operation, module string) error {
	t.Helper()
	servers := map[string]any{
		"agent": map[string]any{"endpoint": "mcp", "path": "/mcp/agent"},
	}
	a := newAssembly(t, workingSections(servers))
	registerSpecModule(a.reg, module, tasksSpecDocument(t, document, "mcp", speedhttp.ScopeTenants))
	err := a.drive(t, core.StageInit, withParticipants(module), nil, nil)
	if !errors.Is(err, ErrUnsupportedOperation) {
		t.Fatalf("Init returned %v, want ErrUnsupportedOperation", err)
	}
	for _, want := range []string{module, `"` + operation + `"`} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the error does not name %s: %v", want, err)
		}
	}
	return err
}

// TestAnUnsupportedExtensionOrOperationFailsInit checks that the decode
// refusals and the unsupported-operation refusals fail Init at the assembly
// level, not only in a direct call.
func TestAnUnsupportedExtensionOrOperationFailsInit(t *testing.T) {
	cases := []struct {
		name      string
		document  func(t *testing.T) []byte
		operation string
	}{
		{"missing destructive", func(t *testing.T) []byte {
			return tasksDocumentWith(t, func(document map[string]any) {
				delete(extensionDocument(t, document, tasksPath, "get"), "destructive")
			})
		}, "tasks.get"},
		{"an unknown member", func(t *testing.T) []byte {
			return tasksDocumentWith(t, func(document map[string]any) {
				extensionDocument(t, document, tasksPath, "get")["color"] = "red"
			})
		}, "tasks.get"},
		{"a null extension", func(t *testing.T) []byte {
			return tasksDocumentWith(t, func(document map[string]any) {
				fragmentOperationDocument(t, document, tasksPath, "get")["x-speed-mcp"] = nil
			})
		}, "tasks.get"},
		{"a member of the wrong type", func(t *testing.T) []byte {
			return tasksDocumentWith(t, func(document map[string]any) {
				extensionDocument(t, document, tasksPath, "get")["idempotent"] = "yes"
			})
		}, "tasks.get"},
		{"a repeated server name", func(t *testing.T) []byte {
			return tasksDocumentWith(t, func(document map[string]any) {
				extensionDocument(t, document, tasksPath, "get")["servers"] = []any{"agent", "agent"}
			})
		}, "tasks.get"},
		{"a header parameter", func(t *testing.T) []byte {
			return tasksDocumentWith(t, func(document map[string]any) {
				operation := fragmentOperationDocument(t, document, tasksPath, "get")
				parameters, _ := operation["parameters"].([]any)
				operation["parameters"] = append(parameters, map[string]any{
					"name": "trace", "in": "header",
					"schema": map[string]any{"type": "string"},
				})
			})
		}, "tasks.get"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assertInitRejectsFragment(t, c.document(t), c.operation, "test.tasks")
		})
	}
}

// TestAToolTheSDKRefusesFailsInit checks that a schema the SDK refuses at
// registration fails Init instead of panicking in every request.
func TestAToolTheSDKRefusesFailsInit(t *testing.T) {
	cases := []struct {
		name      string
		document  func(t *testing.T) []byte
		operation string
	}{
		{"an x-mcp-header on an array parameter", func(t *testing.T) []byte {
			return tasksDocumentWith(t, func(document map[string]any) {
				parameters, _ := fragmentOperationDocument(t, document, tasksPath, "get")["parameters"].([]any)
				for _, raw := range parameters {
					parameter, _ := raw.(map[string]any)
					if parameter["name"] != "fields" {
						continue
					}
					schema, _ := parameter["schema"].(map[string]any)
					schema["x-mcp-header"] = "X-Fields"
				}
			})
		}, "tasks.get"},
		{"an x-mcp-header with a non-string value", func(t *testing.T) []byte {
			return tasksDocumentWith(t, func(document map[string]any) {
				parameters, _ := fragmentOperationDocument(t, document, tasksPath, "get")["parameters"].([]any)
				for _, raw := range parameters {
					parameter, _ := raw.(map[string]any)
					if parameter["name"] != "task" {
						continue
					}
					schema, _ := parameter["schema"].(map[string]any)
					schema["x-mcp-header"] = 5
				}
			})
		}, "tasks.get"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := assertInitRejectsFragment(t, c.document(t), c.operation, "test.tasks")
			if !strings.Contains(err.Error(), "SDK") {
				t.Errorf("the error does not say the SDK refused the tool: %v", err)
			}
		})
	}
}

// TestAnUnresolvedReferenceFailsInit checks that a path item carrying
// parameters, or a parameter, request body or response written as a $ref, is
// unsupported.
func TestAnUnresolvedReferenceFailsInit(t *testing.T) {
	cases := []struct {
		name      string
		document  func(t *testing.T) []byte
		operation string
		want      string
	}{
		{"a path item that carries parameters", func(t *testing.T) []byte {
			return tasksDocumentWith(t, func(document map[string]any) {
				fragmentPathItemDocument(t, document, tasksPath)["parameters"] = []any{
					map[string]any{
						"name":     "tenant",
						"in":       "path",
						"required": true,
						"schema":   map[string]any{"type": "string"},
					},
				}
			})
		}, "tasks.get", "carries parameters of its own"},
		{"a parameter that is a $ref", func(t *testing.T) []byte {
			return tasksDocumentWith(t, func(document map[string]any) {
				operation := fragmentOperationDocument(t, document, tasksPath, "get")
				parameters, _ := operation["parameters"].([]any)
				parameters[0] = map[string]any{"$ref": "#/components/parameters/Tenant"}
				operation["parameters"] = parameters
			})
		}, "tasks.get", "a parameter is a $ref"},
		{"a request body that is a $ref", func(t *testing.T) []byte {
			return tasksDocumentWith(t, func(document map[string]any) {
				patch := fragmentOperationDocument(t, document, tasksPath, "patch")
				patch["requestBody"] = map[string]any{"$ref": "#/components/requestBodies/TaskPatch"}
			})
		}, "tasks.patch", "the request body is a $ref"},
		{"a response that is a $ref", func(t *testing.T) []byte {
			return tasksDocumentWith(t, func(document map[string]any) {
				fragmentOperationDocument(t, document, tasksPath, "get")["responses"] = map[string]any{
					"200": map[string]any{"$ref": "#/components/responses/Task"},
				}
			})
		}, "tasks.get", "the 200 response is a $ref"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := assertInitRejectsFragment(t, c.document(t), c.operation, "test.tasks")
			if !strings.Contains(err.Error(), c.want) {
				t.Errorf("the error does not give the reason %q: %v", c.want, err)
			}
		})
	}
}

// TestASchemaThatRelocationCannotKeepFailsInit checks that a schema carrying
// its own $defs, or a $ref outside the fragment's component schemas, is
// unsupported.
func TestASchemaThatRelocationCannotKeepFailsInit(t *testing.T) {
	ownDefs := func() map[string]any {
		return map[string]any{
			"type":  "object",
			"$defs": map[string]any{"Inner": map[string]any{"type": "integer"}},
		}
	}
	setResponseSchema := func(document map[string]any, schema map[string]any) {
		responses, _ := fragmentOperationDocument(t, document, tasksPath, "get")["responses"].(map[string]any)
		response, _ := responses["200"].(map[string]any)
		content, _ := response["content"].(map[string]any)
		media, _ := content[jsonMediaType].(map[string]any)
		media["schema"] = schema
	}
	cases := []struct {
		name      string
		document  func(t *testing.T) []byte
		operation string
	}{
		{"a body schema with its own $defs", func(t *testing.T) []byte {
			return tasksDocumentWith(t, func(document map[string]any) {
				body, _ := fragmentOperationDocument(t, document, tasksPath, "patch")["requestBody"].(map[string]any)
				content, _ := body["content"].(map[string]any)
				media, _ := content[jsonMediaType].(map[string]any)
				media["schema"] = ownDefs()
			})
		}, "tasks.patch"},
		{"a response schema with its own $defs", func(t *testing.T) []byte {
			return tasksDocumentWith(t, func(document map[string]any) {
				setResponseSchema(document, ownDefs())
			})
		}, "tasks.get"},
		{"a $ref outside the component schemas", func(t *testing.T) []byte {
			return tasksDocumentWith(t, func(document map[string]any) {
				setResponseSchema(document, map[string]any{"$ref": "#/components/parameters/Tenant"})
			})
		}, "tasks.get"},
		{"a nested $ref outside the component schemas", func(t *testing.T) []byte {
			return tasksDocumentWith(t, func(document map[string]any) {
				setResponseSchema(document, map[string]any{
					"type": "object",
					"properties": map[string]any{
						"tenant": map[string]any{"$ref": "#/components/parameters/Tenant"},
					},
				})
			})
		}, "tasks.get"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assertInitRejectsFragment(t, c.document(t), c.operation, "test.tasks")
		})
	}
}

// TestManifestErrorsMatchTheMCPSentinels checks errors returned by
// manifest.Build match both packages' sentinel values.
func TestManifestErrorsMatchTheMCPSentinels(t *testing.T) {
	t.Run("unsupported operation", func(t *testing.T) {
		document := tasksDocumentWith(t, func(document map[string]any) {
			extensionDocument(t, document, tasksPath, "get")["color"] = "red"
		})
		_, err := manifest.Build([]core.Resource[speedhttp.Spec]{
			{Module: "test.tasks", Value: tasksSpecDocument(t, document, "api", speedhttp.ScopeTenants)},
		}, manifest.Options{DeclaredEndpoints: []string{"api"}, Servers: []string{"agent"}})
		if !errors.Is(err, ErrUnsupportedOperation) {
			t.Fatalf("manifest.Build returned %v, want the pkg/mcp sentinel", err)
		}
		if !errors.Is(err, manifest.ErrUnsupportedOperation) {
			t.Fatalf("manifest.Build returned %v, want the manifest sentinel", err)
		}
	})
	t.Run("tool conflict", func(t *testing.T) {
		specs := []core.Resource[speedhttp.Spec]{
			{Module: "aaa.one", Value: tasksSpec(t, "api", speedhttp.ScopeTenants)},
			{Module: "bbb.two", Value: tasksSpec(t, "api", speedhttp.ScopeTenants)},
		}
		_, err := manifest.Build(specs, manifest.Options{
			DeclaredEndpoints: []string{"api"},
			Servers:           []string{"agent"},
		})
		if !errors.Is(err, ErrToolConflict) {
			t.Fatalf("manifest.Build returned %v, want the pkg/mcp sentinel", err)
		}
		if !errors.Is(err, manifest.ErrToolConflict) {
			t.Fatalf("manifest.Build returned %v, want the manifest sentinel", err)
		}
	})
}

// TestBuildingToolsHappensBeforeTheGateOpens pins the Init order: a fragment
// that cannot be built must fail before any server route is opened.
func TestBuildingToolsHappensBeforeTheGateOpens(t *testing.T) {
	gate := &recordingGate{}
	servers := map[string]any{
		"agent": map[string]any{"endpoint": "mcp", "path": "/mcp/agent"},
	}
	a := newAssembly(t, workingSections(servers))
	a.reg.Register(core.Module{
		Name:     "test.gate",
		Provides: []core.Provision{{Token: (*authz.Gate)(nil)}},
		New:      func(context.Context, *core.Registry) (any, error) { return gate, nil },
	})
	document := tasksDocumentWith(t, func(document map[string]any) {
		extensionDocument(t, document, tasksPath, "get")["color"] = "red"
	})
	registerSpecModule(a.reg, "test.tasks", tasksSpecDocument(t, document, "mcp", speedhttp.ScopeTenants))
	err := a.drive(t, core.StageInit, withParticipants("test.tasks", "test.gate"), nil, nil)
	if !errors.Is(err, ErrUnsupportedOperation) {
		t.Fatalf("Init returned %v, want ErrUnsupportedOperation", err)
	}
	if opened := gate.openedPaths(); len(opened) != 0 {
		t.Errorf("the gate opened %v before the tools were built", opened)
	}
}
