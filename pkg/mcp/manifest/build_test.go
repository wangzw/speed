package manifest

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/vislake/speed/pkg/core"
	speedhttp "github.com/vislake/speed/pkg/http"
)

func jsonResponses(schema any) map[string]any {
	return map[string]any{
		"200": map[string]any{
			"description": "ok",
			"content": map[string]any{
				"application/json": map[string]any{"schema": schema},
			},
		},
	}
}

func bodilessResponses() map[string]any {
	return map[string]any{"204": map[string]any{"description": "empty"}}
}

func eventStreamResponses() map[string]any {
	return map[string]any{
		"200": map[string]any{
			"description": "stream",
			"content": map[string]any{
				"text/event-stream": map[string]any{
					"schema": map[string]any{"type": "string"},
				},
			},
		},
	}
}

func exportedOperation(operationID string, servers []string, responses map[string]any) map[string]any {
	return map[string]any{
		"operationId": operationID,
		"summary":     operationID,
		"responses":   responses,
		"x-speed-mcp": map[string]any{
			"servers":     servers,
			"read_only":   true,
			"destructive": false,
			"idempotent":  true,
		},
	}
}

func fragmentDocument(t *testing.T, paths map[string]any) []byte {
	t.Helper()
	document := map[string]any{
		"openapi": "3.1.0",
		"info":    map[string]any{"title": "test", "version": "1.0.0"},
		"paths":   paths,
	}
	raw, err := json.Marshal(document)
	if err != nil {
		t.Fatalf("encoding the fragment: %v", err)
	}
	return raw
}

func specResource(module, endpoint string, scope speedhttp.Scope, document []byte) core.Resource[speedhttp.Spec] {
	return core.Resource[speedhttp.Spec]{
		Module: module,
		Value: speedhttp.Spec{
			Endpoint: endpoint,
			Prefix:   "api",
			Version:  "v1",
			Scope:    scope,
			Document: document,
		},
	}
}

func toolNamesFrom(server Server) []string {
	names := make([]string, len(server.Tools))
	for i, tool := range server.Tools {
		names[i] = tool.Definition.Name
	}
	return names
}

// TestBuildSortsConfiguredServersAndKeepsEncounterOrder checks server sorting,
// empty configured servers, operation and method order, and extension server order.
func TestBuildSortsConfiguredServersAndKeepsEncounterOrder(t *testing.T) {
	document := fragmentDocument(t, map[string]any{
		"/b": map[string]any{
			"get": exportedOperation("zeta", []string{"ops", "agent"}, jsonResponses(map[string]any{"type": "object"})),
		},
		"/a": map[string]any{
			"post": exportedOperation("beta", []string{"agent"}, jsonResponses(map[string]any{"type": "object"})),
			"get":  exportedOperation("alpha", []string{"agent", "ops"}, jsonResponses(map[string]any{"type": "object"})),
		},
	})
	second := fragmentDocument(t, map[string]any{
		"/c": map[string]any{
			"get": exportedOperation("omega", []string{"agent"}, jsonResponses(map[string]any{"type": "object"})),
		},
	})
	specs := []core.Resource[speedhttp.Spec]{
		specResource("test.first", "api", speedhttp.ScopeSystem, document),
		specResource("test.second", "api", speedhttp.ScopeSystem, second),
	}
	servers, err := Build(specs, Options{
		DeclaredEndpoints: []string{"api"},
		Servers:           []string{"ops", "unused", "agent"},
	})
	if err != nil {
		t.Fatalf("Build returned %v", err)
	}
	if got, want := []string{servers[0].Name, servers[1].Name, servers[2].Name},
		[]string{"agent", "ops", "unused"}; !slices.Equal(got, want) {
		t.Fatalf("servers are %v, want %v", got, want)
	}
	if got, want := toolNamesFrom(servers[0]), []string{"alpha", "beta", "zeta", "omega"}; !slices.Equal(got, want) {
		t.Errorf("agent tools are %v, want %v", got, want)
	}
	if got, want := toolNamesFrom(servers[1]), []string{"alpha", "zeta"}; !slices.Equal(got, want) {
		t.Errorf("ops tools are %v, want %v", got, want)
	}
	if len(servers[2].Tools) != 0 {
		t.Errorf("unused server has %d tools, want 0", len(servers[2].Tools))
	}
}

// TestBuildCallsOnUnknownServerInEncounterOrder checks unknown server callbacks
// follow extension server list order and are skipped from the result.
func TestBuildCallsOnUnknownServerInEncounterOrder(t *testing.T) {
	document := fragmentDocument(t, map[string]any{
		"/a": map[string]any{
			"get": exportedOperation("one", []string{"agent", "missing-two", "missing-one"},
				jsonResponses(map[string]any{"type": "object"})),
		},
		"/b": map[string]any{
			"get": exportedOperation("two", []string{"missing-one"},
				jsonResponses(map[string]any{"type": "object"})),
		},
	})
	var calls []string
	servers, err := Build([]core.Resource[speedhttp.Spec]{
		specResource("test.tools", "api", speedhttp.ScopeSystem, document),
	}, Options{
		DeclaredEndpoints: []string{"api"},
		Servers:           []string{"agent"},
		OnUnknownServer: func(module, operation, server string) {
			calls = append(calls, module+"/"+operation+"/"+server)
		},
	})
	if err != nil {
		t.Fatalf("Build returned %v", err)
	}
	want := []string{
		"test.tools/one/missing-two",
		"test.tools/one/missing-one",
		"test.tools/two/missing-one",
	}
	if !slices.Equal(calls, want) {
		t.Errorf("unknown server calls are %v, want %v", calls, want)
	}
	if got := toolNamesFrom(servers[0]); !slices.Equal(got, []string{"one"}) {
		t.Errorf("agent tools are %v, want [one]", got)
	}
}

// TestBuildUnknownServerCallbackMayBeNil checks a nil callback is a no-op.
func TestBuildUnknownServerCallbackMayBeNil(t *testing.T) {
	document := fragmentDocument(t, map[string]any{
		"/a": map[string]any{
			"get": exportedOperation("one", []string{"missing"},
				jsonResponses(map[string]any{"type": "object"})),
		},
	})
	servers, err := Build([]core.Resource[speedhttp.Spec]{
		specResource("test.tools", "api", speedhttp.ScopeSystem, document),
	}, Options{DeclaredEndpoints: []string{"api"}, Servers: []string{"agent"}})
	if err != nil {
		t.Fatalf("Build returned %v", err)
	}
	if len(servers[0].Tools) != 0 {
		t.Errorf("agent has %d tools, want 0", len(servers[0].Tools))
	}
}

// TestBuildEndpointErrorWrapsUnknownEndpoint checks the exact outer and inner
// texts and the declared endpoint list, empty and populated.
func TestBuildEndpointErrorWrapsUnknownEndpoint(t *testing.T) {
	fixture := fixtureDocument(t)
	t.Run("declared endpoints sorted", func(t *testing.T) {
		_, err := Build([]core.Resource[speedhttp.Spec]{
			specResource("test.tasks", "missing", speedhttp.ScopeSystem, fixture),
		}, Options{
			DeclaredEndpoints: []string{"mcp", "api"},
			Servers:           []string{"agent"},
		})
		if !errors.Is(err, speedhttp.ErrUnknownEndpoint) {
			t.Fatalf("Build returned %v, want an error wrapping http.ErrUnknownEndpoint", err)
		}
		want := `mcp: the operation "tasks.get" of module "test.tasks" declares a tool on the ` +
			`endpoint "missing" of its Spec: http: endpoint name was never declared: "missing". ` +
			`The endpoints this assembly declares are "api", "mcp". Either register on one of ` +
			`them or add "missing" to http.endpoints in the configuration`
		if err.Error() != want {
			t.Errorf("the error is\n%s\nwant\n%s", err.Error(), want)
		}
	})
	t.Run("no declared endpoints", func(t *testing.T) {
		_, err := Build([]core.Resource[speedhttp.Spec]{
			specResource("test.tasks", "missing", speedhttp.ScopeSystem, fixture),
		}, Options{Servers: []string{"agent"}})
		if !errors.Is(err, speedhttp.ErrUnknownEndpoint) {
			t.Fatalf("Build returned %v, want an error wrapping http.ErrUnknownEndpoint", err)
		}
		if !strings.Contains(err.Error(), "none: the configuration declares no endpoint at all") {
			t.Errorf("the error does not carry the no-endpoints phrase: %v", err)
		}
	})
}

// TestBuildConflictErrorIdentityAndText checks the conflict sentinel and text.
func TestBuildConflictErrorIdentityAndText(t *testing.T) {
	fixture := fixtureDocument(t)
	_, err := Build([]core.Resource[speedhttp.Spec]{
		specResource("aaa.one", "api", speedhttp.ScopeTenants, fixture),
		specResource("bbb.two", "api", speedhttp.ScopeTenants, fixture),
	}, Options{DeclaredEndpoints: []string{"api"}, Servers: []string{"agent"}})
	if !errors.Is(err, ErrToolConflict) {
		t.Fatalf("Build returned %v, want ErrToolConflict", err)
	}
	want := `mcp: two tools on one server share a name: on the server "agent" the tool ` +
		`"tasks.get" comes from both the module "aaa.one" and the module "bbb.two"`
	if err.Error() != want {
		t.Errorf("the error is\n%s\nwant\n%s", err.Error(), want)
	}
}

// TestBuildEndpointCheckPrecedesConflict checks an endpoint failure on a later
// duplicate tool is reported before the conflict.
func TestBuildEndpointCheckPrecedesConflict(t *testing.T) {
	fixture := fixtureDocument(t)
	_, err := Build([]core.Resource[speedhttp.Spec]{
		specResource("aaa.one", "api", speedhttp.ScopeTenants, fixture),
		specResource("bbb.two", "missing", speedhttp.ScopeTenants, fixture),
	}, Options{DeclaredEndpoints: []string{"api"}, Servers: []string{"agent"}})
	if !errors.Is(err, speedhttp.ErrUnknownEndpoint) {
		t.Fatalf("Build returned %v, want an error wrapping http.ErrUnknownEndpoint", err)
	}
	if errors.Is(err, ErrToolConflict) {
		t.Errorf("the error also matches ErrToolConflict: %v", err)
	}
}

func sdkRefusedDocument(t *testing.T) []byte {
	t.Helper()
	return fragmentDocument(t, map[string]any{
		"/{task}": map[string]any{
			"get": map[string]any{
				"operationId": "tasks.get",
				"summary":     "Read a task",
				"parameters": []any{
					map[string]any{
						"name": "task", "in": "path", "required": true,
						"schema": map[string]any{"type": "string", "x-mcp-header": 5},
					},
				},
				"responses": jsonResponses(map[string]any{"type": "object"}),
				"x-speed-mcp": map[string]any{
					"servers": []string{"agent"}, "read_only": true,
					"destructive": false, "idempotent": true,
				},
			},
		},
	})
}

// TestBuildSDKRegistrationRefusal checks a schema the SDK refuses fails with
// ErrUnsupportedOperation and the SDK refusal text.
func TestBuildSDKRegistrationRefusal(t *testing.T) {
	document := sdkRefusedDocument(t)
	_, err := Build([]core.Resource[speedhttp.Spec]{
		specResource("test.tasks", "api", speedhttp.ScopeSystem, document),
	}, Options{DeclaredEndpoints: []string{"api"}, Servers: []string{"agent"}})
	if !errors.Is(err, ErrUnsupportedOperation) {
		t.Fatalf("Build returned %v, want ErrUnsupportedOperation", err)
	}
	wantPrefix := `mcp: an exported operation cannot be a tool: the operation "tasks.get" of module ` +
		`"test.tasks": the SDK refuses the tool:`
	if !strings.HasPrefix(err.Error(), wantPrefix) {
		t.Errorf("the error is %q, want prefix %q", err.Error(), wantPrefix)
	}
}

// TestBuildSDKRefusalPrecedesEndpointCheck checks that an operation whose
// schema the SDK refuses fails as unsupported even when its Spec also names an
// undeclared endpoint.
func TestBuildSDKRefusalPrecedesEndpointCheck(t *testing.T) {
	document := sdkRefusedDocument(t)
	_, err := Build([]core.Resource[speedhttp.Spec]{
		specResource("test.tasks", "missing", speedhttp.ScopeSystem, document),
	}, Options{DeclaredEndpoints: []string{"api"}, Servers: []string{"agent"}})
	if !errors.Is(err, ErrUnsupportedOperation) {
		t.Fatalf("Build returned %v, want ErrUnsupportedOperation", err)
	}
	if errors.Is(err, speedhttp.ErrUnknownEndpoint) {
		t.Errorf("the SDK refusal also matches http.ErrUnknownEndpoint: %v", err)
	}
	if !strings.Contains(err.Error(), "SDK refuses the tool") {
		t.Errorf("the error %q does not carry the SDK refusal text", err)
	}
}

// TestBuildPreservesEncounterOrderOverAlphabeticalOrdering checks spec slice
// order, path-name ascending order and method order on one path against fixture
// orders that contradict sorting by module, path or tool name. The first spec's
// module sorts after the second's, and the second spec's path sorts before the
// first's; on /m the post operation's tool name sorts lexically before the get
// operation's, so get must still come first.
func TestBuildPreservesEncounterOrderOverAlphabeticalOrdering(t *testing.T) {
	first := fragmentDocument(t, map[string]any{
		"/a": map[string]any{
			"get": exportedOperation("zzz-on-a", []string{"agent"},
				jsonResponses(map[string]any{"type": "object"})),
		},
		"/b": map[string]any{
			"get": exportedOperation("aaa-on-b", []string{"agent"},
				jsonResponses(map[string]any{"type": "object"})),
		},
		"/m": map[string]any{
			"post": exportedOperation("aaa-post", []string{"agent"},
				jsonResponses(map[string]any{"type": "object"})),
			"get": exportedOperation("zzz-get", []string{"agent"},
				jsonResponses(map[string]any{"type": "object"})),
		},
	})
	second := fragmentDocument(t, map[string]any{
		"/0-first": map[string]any{
			"get": exportedOperation("aaa-last-spec", []string{"agent"},
				jsonResponses(map[string]any{"type": "object"})),
		},
	})
	servers, err := Build([]core.Resource[speedhttp.Spec]{
		specResource("test.zeta", "api", speedhttp.ScopeSystem, first),
		specResource("test.alpha", "api", speedhttp.ScopeSystem, second),
	}, Options{DeclaredEndpoints: []string{"api"}, Servers: []string{"agent"}})
	if err != nil {
		t.Fatalf("Build returned %v", err)
	}
	want := []string{"zzz-on-a", "aaa-on-b", "zzz-get", "aaa-post", "aaa-last-spec"}
	if got := toolNamesFrom(servers[0]); !slices.Equal(got, want) {
		t.Errorf("agent tools are %v, want %v", got, want)
	}
}

// TestBuildSuccessMediaType checks the success media type across JSON, bodiless
// and mixed success shapes.
func TestBuildSuccessMediaType(t *testing.T) {
	mixed := map[string]any{
		"200": jsonResponses(map[string]any{"type": "object"})["200"],
		"204": map[string]any{"description": "empty"},
	}
	cases := []struct {
		name     string
		response map[string]any
		wantType string
	}{
		{"json", jsonResponses(map[string]any{"type": "object"}), "application/json"},
		{"json parameters and case", map[string]any{
			"200": map[string]any{
				"description": "ok",
				"content": map[string]any{
					"Application/JSON; Charset=UTF-8": map[string]any{
						"schema": map[string]any{"type": "object"},
					},
				},
			},
		}, "application/json"},
		{"bodiless", bodilessResponses(), ""},
		{"mixed json and bodiless", mixed, "application/json"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			document := fragmentDocument(t, map[string]any{
				"/items": map[string]any{
					"get": exportedOperation("items.get", []string{"agent"}, c.response),
				},
			})
			servers, err := Build([]core.Resource[speedhttp.Spec]{
				specResource("test.tools", "api", speedhttp.ScopeSystem, document),
			}, Options{DeclaredEndpoints: []string{"api"}, Servers: []string{"agent"}})
			if err != nil {
				t.Fatalf("Build returned %v", err)
			}
			tool := servers[0].Tools[0]
			if tool.SuccessMediaType != c.wantType {
				t.Errorf("SuccessMediaType is %q, want %q", tool.SuccessMediaType, c.wantType)
			}
		})
	}
}

// TestBuildRefusesAnEventStreamSuccessResponse checks that an operation whose
// 2xx responses declare text/event-stream is refused with the exact reason,
// whatever statuses and media types accompany it.
func TestBuildRefusesAnEventStreamSuccessResponse(t *testing.T) {
	const reasonRest = " response is text/event-stream, and a tool reads " +
		"application/json or no body; a module offers events to agents through pkg/mcp/events"
	stream := func() map[string]any { return eventStreamResponses() }
	twoStatuses := func() map[string]any {
		responses := stream()
		responses["201"] = responses["200"]
		return responses
	}
	created := func() map[string]any {
		return map[string]any{"201": stream()["200"]}
	}
	withParameters := func() map[string]any {
		responses := stream()
		responses["200"] = map[string]any{
			"description": "stream",
			"content": map[string]any{
				"Text/Event-Stream; Charset=UTF-8": map[string]any{
					"schema": map[string]any{"type": "string"},
				},
			},
		}
		return responses
	}
	mixed := func() map[string]any {
		responses := stream()
		responses["200"] = map[string]any{
			"description": "stream or JSON",
			"content": map[string]any{
				"text/event-stream": map[string]any{"schema": map[string]any{"type": "string"}},
				"application/json":  map[string]any{"schema": map[string]any{"type": "object"}},
			},
		}
		return responses
	}
	jsonThenStream := func() map[string]any {
		responses := jsonResponses(map[string]any{"type": "object"})
		responses["201"] = map[string]any{
			"description": "stream",
			"content": map[string]any{
				"text/event-stream": map[string]any{"schema": map[string]any{"type": "string"}},
			},
		}
		return responses
	}
	cases := []struct {
		name      string
		responses map[string]any
		reason    string
	}{
		{"only an event stream response", stream(), "the 200" + reasonRest},
		{"a media type with parameters and another case", withParameters(), "the 200" + reasonRest},
		{"two event stream statuses", twoStatuses(), "the 200" + reasonRest},
		{"an event stream mixed with JSON", mixed(), "the 200" + reasonRest},
		{"an event stream on a 201 response", created(), "the 201" + reasonRest},
		{"a JSON 200 response and an event stream on 201", jsonThenStream(), "the 201" + reasonRest},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			document := fragmentDocument(t, map[string]any{
				"/items": map[string]any{
					"get": exportedOperation("items.get", []string{"agent"}, c.responses),
				},
			})
			_, err := Build([]core.Resource[speedhttp.Spec]{
				specResource("test.tools", "api", speedhttp.ScopeSystem, document),
			}, Options{DeclaredEndpoints: []string{"api"}, Servers: []string{"agent"}})
			if !errors.Is(err, ErrUnsupportedOperation) {
				t.Fatalf("Build returned %v, want ErrUnsupportedOperation", err)
			}
			want := `mcp: an exported operation cannot be a tool: the operation "items.get" of ` +
				`module "test.tools": ` + c.reason
			if err.Error() != want {
				t.Errorf("the error is\n%s\nwant\n%s", err.Error(), want)
			}
		})
	}
}

// TestBuildDoesNotRefuseAnEventStreamOnAnUnknownServer checks that an event
// stream exported only to servers the configuration does not define is
// reported and skipped rather than refused.
func TestBuildDoesNotRefuseAnEventStreamOnAnUnknownServer(t *testing.T) {
	document := fragmentDocument(t, map[string]any{
		"/events": map[string]any{
			"get": exportedOperation("events.stream", []string{"missing"}, eventStreamResponses()),
		},
	})
	var reported []string
	servers, err := Build([]core.Resource[speedhttp.Spec]{
		specResource("test.tools", "api", speedhttp.ScopeSystem, document),
	}, Options{
		DeclaredEndpoints: []string{"api"},
		Servers:           []string{"agent"},
		OnUnknownServer: func(module, operation, server string) {
			reported = append(reported, module+"/"+operation+"/"+server)
		},
	})
	if err != nil {
		t.Fatalf("Build returned %v", err)
	}
	if len(servers[0].Tools) != 0 {
		t.Errorf("agent has %d tools, want 0", len(servers[0].Tools))
	}
	if want := []string{"test.tools/events.stream/missing"}; !slices.Equal(reported, want) {
		t.Errorf("unknown server calls are %v, want %v", reported, want)
	}
}

// TestBuildTenantedFlag checks Tenanted from scope and tenant-resolving
// endpoints.
func TestBuildTenantedFlag(t *testing.T) {
	plain := fragmentDocument(t, map[string]any{
		"/items": map[string]any{
			"get": exportedOperation("items.get", []string{"agent"},
				jsonResponses(map[string]any{"type": "object"})),
		},
	})
	cases := []struct {
		name            string
		scope           speedhttp.Scope
		endpoint        string
		tenantResolving []string
		wantTenanted    bool
		document        []byte
	}{
		{
			name:         "tenants scope",
			scope:        speedhttp.ScopeTenants,
			endpoint:     "api",
			wantTenanted: true,
			document:     plain,
		},
		{
			name:            "system scope with resolving endpoint",
			scope:           speedhttp.ScopeSystem,
			endpoint:        "api",
			tenantResolving: []string{"api"},
			wantTenanted:    true,
			document:        plain,
		},
		{
			name:            "system scope with another resolving endpoint",
			scope:           speedhttp.ScopeSystem,
			endpoint:        "api",
			tenantResolving: []string{"other"},
			document:        plain,
		},
		{
			name:            "system scope on another endpoint",
			scope:           speedhttp.ScopeSystem,
			endpoint:        "other",
			tenantResolving: []string{"api"},
			document:        plain,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			servers, err := Build([]core.Resource[speedhttp.Spec]{
				specResource("test.tools", c.endpoint, c.scope, c.document),
			}, Options{
				DeclaredEndpoints:        []string{"api", "other"},
				TenantResolvingEndpoints: c.tenantResolving,
				Servers:                  []string{"agent"},
			})
			if err != nil {
				t.Fatalf("Build returned %v", err)
			}
			tool := servers[0].Tools[0]
			if tool.Tenanted != c.wantTenanted {
				t.Errorf("Tenanted is %v, want %v", tool.Tenanted, c.wantTenanted)
			}
		})
	}
}

// TestBuildDoesNotFilterSpecsByEnablement checks every handed spec contributes
// its tools without consulting module enablement.
func TestBuildDoesNotFilterSpecsByEnablement(t *testing.T) {
	first := fragmentDocument(t, map[string]any{
		"/one": map[string]any{
			"get": exportedOperation("one", []string{"agent"},
				jsonResponses(map[string]any{"type": "object"})),
		},
	})
	second := fragmentDocument(t, map[string]any{
		"/two": map[string]any{
			"get": exportedOperation("two", []string{"agent"},
				jsonResponses(map[string]any{"type": "object"})),
		},
	})
	servers, err := Build([]core.Resource[speedhttp.Spec]{
		specResource("test.disabled", "api", speedhttp.ScopeSystem, first),
		specResource("test.all-resources", "api", speedhttp.ScopeSystem, second),
	}, Options{DeclaredEndpoints: []string{"api"}, Servers: []string{"agent"}})
	if err != nil {
		t.Fatalf("Build returned %v", err)
	}
	if got, want := toolNamesFrom(servers[0]), []string{"one", "two"}; !slices.Equal(got, want) {
		t.Errorf("agent tools are %v, want %v", got, want)
	}
}

// TestBuildDoesNotMutateInputs checks Build leaves input specs and option
// slices unchanged and builds fresh definitions.
func TestBuildDoesNotMutateInputs(t *testing.T) {
	fixture := fixtureDocument(t)
	documentCopy := slices.Clone(fixture)
	declared := []string{"mcp", "api"}
	declaredCopy := slices.Clone(declared)
	tenantResolving := []string{"api"}
	tenantResolvingCopy := slices.Clone(tenantResolving)
	serversOption := []string{"ops", "agent"}
	serversCopy := slices.Clone(serversOption)
	specs := []core.Resource[speedhttp.Spec]{
		specResource("test.tasks", "api", speedhttp.ScopeTenants, fixture),
	}
	specsCopy := slices.Clone(specs)
	opts := Options{
		DeclaredEndpoints:        declared,
		TenantResolvingEndpoints: tenantResolving,
		Servers:                  serversOption,
	}
	first, err := Build(specs, opts)
	if err != nil {
		t.Fatalf("first Build returned %v", err)
	}
	second, err := Build(specs, opts)
	if err != nil {
		t.Fatalf("second Build returned %v", err)
	}
	if !slices.EqualFunc(specs, specsCopy, func(a, b core.Resource[speedhttp.Spec]) bool {
		return a.Module == b.Module && a.Value.Endpoint == b.Value.Endpoint &&
			a.Value.Prefix == b.Value.Prefix && a.Value.Version == b.Value.Version &&
			a.Value.Scope == b.Value.Scope && slices.Equal(a.Value.Document, b.Value.Document)
	}) {
		t.Errorf("Build modified specs: %+v", specs)
	}
	if !slices.Equal(fixture, documentCopy) {
		t.Error("Build modified the input document")
	}
	if !slices.Equal(declared, declaredCopy) {
		t.Errorf("Build modified DeclaredEndpoints: %v", declared)
	}
	if !slices.Equal(tenantResolving, tenantResolvingCopy) {
		t.Errorf("Build modified TenantResolvingEndpoints: %v", tenantResolving)
	}
	if !slices.Equal(serversOption, serversCopy) {
		t.Errorf("Build modified Servers: %v", serversOption)
	}
	if first[0].Name != "agent" || len(first[0].Tools) == 0 || len(second[0].Tools) == 0 {
		t.Fatal("expected tools on agent")
	}
	if first[0].Tools[0].Definition == second[0].Tools[0].Definition {
		t.Error("Build reused a tool definition pointer across calls")
	}
}

func fixtureDocument(t *testing.T) []byte {
	t.Helper()
	document, err := os.ReadFile(filepath.Join("testdata", "tasks.json"))
	if err != nil {
		t.Fatalf("reading the fragment fixture: %v", err)
	}
	return document
}
