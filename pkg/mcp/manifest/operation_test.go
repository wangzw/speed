package manifest

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/vislake/speed/pkg/core"
	speedhttp "github.com/vislake/speed/pkg/http"
)

func unexportedOperation(operationID string, parameters []any,
	responses map[string]any,
) map[string]any {
	operation := map[string]any{
		"operationId": operationID,
		"summary":     operationID,
		"responses":   responses,
	}
	if len(parameters) > 0 {
		operation["parameters"] = parameters
	}
	return operation
}

func pathParameter(name string) map[string]any {
	return map[string]any{
		"name": name, "in": "path", "required": true,
		"schema": map[string]any{"type": "string"},
	}
}

func queryParameter(name string) map[string]any {
	return map[string]any{
		"name": name, "in": "query",
		"schema": map[string]any{"type": "string"},
	}
}

// TestBuildOperationBuildsAnUnexportedOperation checks the replay facts and the
// definition of an operation without an x-speed-mcp extension, including one
// declared in a later fragment.
func TestBuildOperationBuildsAnUnexportedOperation(t *testing.T) {
	target := fragmentDocument(t, map[string]any{
		"/items/{item}": map[string]any{
			"get": unexportedOperation("items.get",
				[]any{pathParameter("item"), queryParameter("fields")},
				jsonResponses(map[string]any{"type": "object"})),
		},
	})
	other := fragmentDocument(t, map[string]any{
		"/other": map[string]any{
			"get": unexportedOperation("other.get", nil,
				jsonResponses(map[string]any{"type": "object"})),
		},
	})
	specs := []core.Resource[speedhttp.Spec]{
		specResource("test.other", "api", speedhttp.ScopeSystem, other),
		specResource("test.items", "api", speedhttp.ScopeSystem, target),
	}
	built, err := BuildOperation(specs, "items.get", Options{
		DeclaredEndpoints: []string{"api"},
		Servers:           []string{"unused"},
		OnUnknownServer: func(module, operation, server string) {
			t.Errorf("BuildOperation called OnUnknownServer for %s/%s/%s", module, operation, server)
		},
	})
	if err != nil {
		t.Fatalf("BuildOperation returned %v", err)
	}
	if built.Definition == nil {
		t.Fatal("BuildOperation returned a nil Definition")
	}
	if built.Definition.Name != "items.get" {
		t.Errorf("the name is %q", built.Definition.Name)
	}
	if built.Definition.Title != "items.get" {
		t.Errorf("the title is %q", built.Definition.Title)
	}
	if built.Definition.Description != "items.get" {
		t.Errorf("the description is %q", built.Definition.Description)
	}
	annotations := built.Definition.Annotations
	if annotations == nil {
		t.Fatal("the annotations are nil")
	}
	if annotations.ReadOnlyHint || annotations.IdempotentHint {
		t.Errorf("the annotations are %+v, want both hints false", annotations)
	}
	if annotations.DestructiveHint == nil || *annotations.DestructiveHint {
		t.Errorf("destructiveHint is %v, want false", annotations.DestructiveHint)
	}
	if annotations.OpenWorldHint != nil {
		t.Errorf("openWorldHint is %v, want nil", annotations.OpenWorldHint)
	}
	if built.Module != "test.items" || built.Endpoint != "api" || built.Method != "GET" ||
		built.Path != "/api/v1/system/items/{item}" {
		t.Errorf("the target facts are %+v", built)
	}
	if !reflect.DeepEqual(built.PathParams, []string{"item"}) {
		t.Errorf("the path parameters are %v", built.PathParams)
	}
	if !reflect.DeepEqual(built.Query, []string{"fields"}) {
		t.Errorf("the query parameters are %v", built.Query)
	}
	if built.Body || built.Tenanted {
		t.Errorf("Body and Tenanted are %v and %v, want false", built.Body, built.Tenanted)
	}
	if built.SuccessMediaType != "application/json" {
		t.Errorf("SuccessMediaType is %q, want application/json", built.SuccessMediaType)
	}
}

// TestBuildOperationRefusesAnEventStream checks that an operation whose 2xx
// response declares text/event-stream fails like Build, exact reason included.
func TestBuildOperationRefusesAnEventStream(t *testing.T) {
	document := fragmentDocument(t, map[string]any{
		"/events": map[string]any{
			"get": unexportedOperation("events.list", nil, eventStreamResponses()),
		},
	})
	_, err := BuildOperation([]core.Resource[speedhttp.Spec]{
		specResource("test.events", "api", speedhttp.ScopeSystem, document),
	}, "events.list", Options{DeclaredEndpoints: []string{"api"}})
	if !errors.Is(err, ErrUnsupportedOperation) {
		t.Fatalf("BuildOperation returned %v, want ErrUnsupportedOperation", err)
	}
	want := `mcp: an exported operation cannot be a tool: the operation "events.list" of ` +
		`module "test.events": the 200 response is text/event-stream, and a tool reads ` +
		`application/json or no body; a module offers events to agents through pkg/mcp/events`
	if err.Error() != want {
		t.Errorf("the error is\n%s\nwant\n%s", err.Error(), want)
	}
}

// TestBuildOperationTenanted checks tenants-scope operations and operations on
// tenant-resolving endpoints are marked tenanted.
func TestBuildOperationTenanted(t *testing.T) {
	t.Run("tenants scope", func(t *testing.T) {
		built, err := BuildOperation([]core.Resource[speedhttp.Spec]{
			specResource("test.tasks", "api", speedhttp.ScopeTenants, fixtureDocument(t)),
		}, "tasks.get", Options{DeclaredEndpoints: []string{"api"}})
		if err != nil {
			t.Fatalf("BuildOperation returned %v", err)
		}
		if !built.Tenanted {
			t.Error("a tenants-scope operation is not marked tenanted")
		}
		schema, ok := built.Definition.InputSchema.(map[string]any)
		if !ok {
			t.Fatalf("the input schema is %T, want map[string]any", built.Definition.InputSchema)
		}
		properties, ok := schema["properties"].(map[string]any)
		if !ok {
			t.Fatalf("the properties are %T, want map[string]any", schema["properties"])
		}
		if _, present := properties["tenant"]; present {
			t.Error("a tenanted operation's input schema carries the tenant parameter")
		}
	})

	t.Run("tenant-resolving endpoint", func(t *testing.T) {
		document := fragmentDocument(t, map[string]any{
			"/items": map[string]any{
				"get": unexportedOperation("items.get", nil,
					jsonResponses(map[string]any{"type": "object"})),
			},
		})
		built, err := BuildOperation([]core.Resource[speedhttp.Spec]{
			specResource("test.items", "api", speedhttp.ScopeSystem, document),
		}, "items.get", Options{
			DeclaredEndpoints:        []string{"api"},
			TenantResolvingEndpoints: []string{"api"},
		})
		if err != nil {
			t.Fatalf("BuildOperation returned %v", err)
		}
		if !built.Tenanted {
			t.Error("an operation on a tenant-resolving endpoint is not marked tenanted")
		}
	})

	t.Run("system scope on another endpoint", func(t *testing.T) {
		document := fragmentDocument(t, map[string]any{
			"/items": map[string]any{
				"get": unexportedOperation("items.get", nil,
					jsonResponses(map[string]any{"type": "object"})),
			},
		})
		built, err := BuildOperation([]core.Resource[speedhttp.Spec]{
			specResource("test.items", "api", speedhttp.ScopeSystem, document),
		}, "items.get", Options{
			DeclaredEndpoints:        []string{"api"},
			TenantResolvingEndpoints: []string{"other"},
		})
		if err != nil {
			t.Fatalf("BuildOperation returned %v", err)
		}
		if built.Tenanted {
			t.Error("an operation on a non-resolving endpoint is marked tenanted")
		}
	})
}

// TestBuildOperationNotFound checks a missing identifier wraps
// ErrUnknownOperation, including an empty identifier that matches no declared
// operation.
func TestBuildOperationNotFound(t *testing.T) {
	_, err := BuildOperation([]core.Resource[speedhttp.Spec]{
		specResource("test.tasks", "api", speedhttp.ScopeTenants, fixtureDocument(t)),
	}, "tasks.missing", Options{DeclaredEndpoints: []string{"api"}})
	if !errors.Is(err, ErrUnknownOperation) {
		t.Fatalf("BuildOperation returned %v, want ErrUnknownOperation", err)
	}
	if errors.Is(err, ErrUnsupportedOperation) {
		t.Errorf("the not-found error also matches ErrUnsupportedOperation: %v", err)
	}
	const want = `mcp: no operation has this identifier: "tasks.missing"`
	if err.Error() != want {
		t.Errorf("the error is %q, want %q", err.Error(), want)
	}

	withoutID := fragmentDocument(t, map[string]any{
		"/items": map[string]any{
			"get": map[string]any{
				"summary":   "No identifier",
				"responses": jsonResponses(map[string]any{"type": "object"}),
			},
		},
	})
	_, err = BuildOperation([]core.Resource[speedhttp.Spec]{
		specResource("test.items", "api", speedhttp.ScopeSystem, withoutID),
	}, "", Options{DeclaredEndpoints: []string{"api"}})
	if !errors.Is(err, ErrUnknownOperation) {
		t.Fatalf("BuildOperation with an empty identifier returned %v, want ErrUnknownOperation", err)
	}
}

// TestBuildOperationRefusesDuplicateIdentifier checks an operation identifier
// declared more than once within one fragment and across fragments wraps
// ErrUnsupportedOperation and names the declaring modules.
func TestBuildOperationRefusesDuplicateIdentifier(t *testing.T) {
	operation := unexportedOperation("items.get", nil,
		jsonResponses(map[string]any{"type": "object"}))
	cases := []struct {
		name    string
		specs   []core.Resource[speedhttp.Spec]
		modules []string
	}{
		{
			name: "one fragment",
			specs: []core.Resource[speedhttp.Spec]{
				specResource("test.items", "api", speedhttp.ScopeSystem,
					fragmentDocument(t, map[string]any{
						"/a": map[string]any{"get": operation},
						"/b": map[string]any{"get": operation},
					})),
			},
			modules: []string{"test.items"},
		},
		{
			name: "two fragments",
			specs: []core.Resource[speedhttp.Spec]{
				specResource("test.first", "api", speedhttp.ScopeSystem,
					fragmentDocument(t, map[string]any{
						"/a": map[string]any{"get": operation},
					})),
				specResource("test.second", "api", speedhttp.ScopeSystem,
					fragmentDocument(t, map[string]any{
						"/b": map[string]any{"get": operation},
					})),
			},
			modules: []string{"test.first", "test.second"},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := BuildOperation(c.specs, "items.get",
				Options{DeclaredEndpoints: []string{"api"}})
			if !errors.Is(err, ErrUnsupportedOperation) {
				t.Fatalf("BuildOperation returned %v, want ErrUnsupportedOperation", err)
			}
			if errors.Is(err, ErrUnknownOperation) {
				t.Errorf("the duplicate error also matches ErrUnknownOperation: %v", err)
			}
			if !strings.Contains(err.Error(), `"items.get"`) {
				t.Errorf("the error %q does not name the operation", err.Error())
			}
			for _, module := range c.modules {
				if !strings.Contains(err.Error(), `"`+module+`"`) {
					t.Errorf("the error %q does not name the module %q", err.Error(), module)
				}
			}
		})
	}
}

// TestBuildOperationRefusesHeaderParameter checks the build checks run whether
// or not the operation carries an extension, and a header parameter fails with
// ErrUnsupportedOperation.
func TestBuildOperationRefusesHeaderParameter(t *testing.T) {
	parameters := []any{
		map[string]any{
			"name": "X-Trace", "in": "header",
			"schema": map[string]any{"type": "string"},
		},
	}
	document := fragmentDocument(t, map[string]any{
		"/items": map[string]any{
			"get": unexportedOperation("items.get", parameters,
				jsonResponses(map[string]any{"type": "object"})),
		},
	})
	exported := fragmentDocument(t, map[string]any{
		"/items": map[string]any{
			"get": func() map[string]any {
				operation := exportedOperation("items.get", []string{"agent"},
					jsonResponses(map[string]any{"type": "object"}))
				operation["parameters"] = parameters
				return operation
			}(),
		},
	})
	cases := []struct {
		name     string
		document []byte
	}{
		{"without extension", document},
		{"with extension", exported},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := BuildOperation([]core.Resource[speedhttp.Spec]{
				specResource("test.items", "api", speedhttp.ScopeSystem, c.document),
			}, "items.get", Options{DeclaredEndpoints: []string{"api"}})
			if !errors.Is(err, ErrUnsupportedOperation) {
				t.Fatalf("BuildOperation returned %v, want ErrUnsupportedOperation", err)
			}
			if errors.Is(err, ErrUnknownOperation) {
				t.Errorf("the refusal also matches ErrUnknownOperation: %v", err)
			}
			if !strings.Contains(err.Error(), `"X-Trace"`) ||
				!strings.Contains(err.Error(), "header") {
				t.Errorf("the error %q does not name the header parameter", err.Error())
			}
		})
	}
}

// TestBuildOperationRefusesUndeclaredEndpoint checks an operation on an
// endpoint no option declares fails like Build, using CheckEndpoint when given
// and ErrUnknownEndpoint otherwise.
func TestBuildOperationRefusesUndeclaredEndpoint(t *testing.T) {
	document := fragmentDocument(t, map[string]any{
		"/items": map[string]any{
			"get": unexportedOperation("items.get", nil,
				jsonResponses(map[string]any{"type": "object"})),
		},
	})

	t.Run("nothing declares the endpoint", func(t *testing.T) {
		_, err := BuildOperation([]core.Resource[speedhttp.Spec]{
			specResource("test.items", "missing", speedhttp.ScopeSystem, document),
		}, "items.get", Options{DeclaredEndpoints: []string{"mcp", "api"}})
		if !errors.Is(err, speedhttp.ErrUnknownEndpoint) {
			t.Fatalf("BuildOperation returned %v, want an error wrapping http.ErrUnknownEndpoint", err)
		}
		if errors.Is(err, ErrUnsupportedOperation) {
			t.Errorf("the endpoint error also matches ErrUnsupportedOperation: %v", err)
		}
		want := `mcp: the operation "items.get" of module "test.items" declares a tool on ` +
			`the endpoint "missing" of its Spec: http: endpoint name was never declared: ` +
			`"missing". The endpoints this assembly declares are "api", "mcp". Either register ` +
			`on one of them or add "missing" to http.endpoints in the configuration`
		if err.Error() != want {
			t.Errorf("the error is\n%s\nwant\n%s", err.Error(), want)
		}
	})

	t.Run("CheckEndpoint admits the endpoint", func(t *testing.T) {
		var checked string
		built, err := BuildOperation([]core.Resource[speedhttp.Spec]{
			specResource("test.items", "custom", speedhttp.ScopeSystem, document),
		}, "items.get", Options{
			CheckEndpoint: func(endpoint string) error {
				checked = endpoint
				return nil
			},
		})
		if err != nil {
			t.Fatalf("BuildOperation returned %v", err)
		}
		if checked != "custom" {
			t.Errorf("CheckEndpoint received %q, want custom", checked)
		}
		if built.Endpoint != "custom" {
			t.Errorf("the endpoint is %q, want custom", built.Endpoint)
		}
	})

	t.Run("CheckEndpoint refuses the endpoint", func(t *testing.T) {
		refusal := errors.New("the endpoint is closed")
		_, err := BuildOperation([]core.Resource[speedhttp.Spec]{
			specResource("test.items", "custom", speedhttp.ScopeSystem, document),
		}, "items.get", Options{
			CheckEndpoint: func(string) error { return refusal },
		})
		if !errors.Is(err, refusal) {
			t.Fatalf("BuildOperation returned %v, want the CheckEndpoint error", err)
		}
		wantPrefix := `mcp: the operation "items.get" of module "test.items" declares a tool on ` +
			`the endpoint "custom" of its Spec: `
		if !strings.HasPrefix(err.Error(), wantPrefix) {
			t.Errorf("the error is %q, want prefix %q", err.Error(), wantPrefix)
		}
	})
}

// TestBuildOperationEqualsBuildForExportedOperations checks the tool built for
// an exported operation matches Build's field for field, including when the
// options' server choices differ.
func TestBuildOperationEqualsBuildForExportedOperations(t *testing.T) {
	specs := []core.Resource[speedhttp.Spec]{
		specResource("test.tasks", "api", speedhttp.ScopeTenants, fixtureDocument(t)),
	}
	servers, err := Build(specs, Options{
		DeclaredEndpoints: []string{"api"},
		Servers:           []string{"agent"},
	})
	if err != nil {
		t.Fatalf("Build returned %v", err)
	}
	want := make(map[string]Tool, len(servers[0].Tools))
	for _, tool := range servers[0].Tools {
		want[tool.Definition.Name] = tool
	}
	for _, name := range []string{"tasks.get", "tasks.patch"} {
		t.Run(name, func(t *testing.T) {
			built, err := BuildOperation(specs, name, Options{
				DeclaredEndpoints: []string{"api"},
				Servers:           []string{"other"},
				OnUnknownServer: func(module, operation, server string) {
					t.Errorf("BuildOperation called OnUnknownServer for %s/%s/%s",
						module, operation, server)
				},
			})
			if err != nil {
				t.Fatalf("BuildOperation returned %v", err)
			}
			expected, ok := want[name]
			if !ok {
				t.Fatalf("Build returned no tool %q", name)
			}
			if !reflect.DeepEqual(built, expected) {
				t.Errorf("BuildOperation returned %+v, want Build's %+v", built, expected)
			}
		})
	}
}

// TestBuildOperationIgnoresServersAndOnUnknownServer checks an exported
// operation named on an unconfigured server is still built and the callback is
// not called.
func TestBuildOperationIgnoresServersAndOnUnknownServer(t *testing.T) {
	document := fragmentDocument(t, map[string]any{
		"/items": map[string]any{
			"get": exportedOperation("items.get", []string{"missing-server"},
				jsonResponses(map[string]any{"type": "object"})),
		},
	})
	var reported []string
	built, err := BuildOperation([]core.Resource[speedhttp.Spec]{
		specResource("test.items", "api", speedhttp.ScopeSystem, document),
	}, "items.get", Options{
		DeclaredEndpoints: []string{"api"},
		Servers:           []string{"agent"},
		OnUnknownServer: func(module, operation, server string) {
			reported = append(reported, module+"/"+operation+"/"+server)
		},
	})
	if err != nil {
		t.Fatalf("BuildOperation returned %v", err)
	}
	if built.Definition.Name != "items.get" {
		t.Errorf("the name is %q, want items.get", built.Definition.Name)
	}
	if len(reported) != 0 {
		t.Errorf("OnUnknownServer was called with %v, want no calls", reported)
	}
}

// TestBuildOperationRefusesMalformedExtension checks a malformed x-speed-mcp
// extension fails with ErrUnsupportedOperation as Build does.
func TestBuildOperationRefusesMalformedExtension(t *testing.T) {
	document := fragmentDocument(t, map[string]any{
		"/items": map[string]any{
			"get": map[string]any{
				"operationId": "items.get",
				"summary":     "Read an item",
				"responses":   jsonResponses(map[string]any{"type": "object"}),
				"x-speed-mcp": map[string]any{
					"servers":    []string{"agent"},
					"read_only":  true,
					"idempotent": true,
				},
			},
		},
	})
	_, err := BuildOperation([]core.Resource[speedhttp.Spec]{
		specResource("test.items", "api", speedhttp.ScopeSystem, document),
	}, "items.get", Options{DeclaredEndpoints: []string{"api"}})
	if !errors.Is(err, ErrUnsupportedOperation) {
		t.Fatalf("BuildOperation returned %v, want ErrUnsupportedOperation", err)
	}
	if !strings.Contains(err.Error(), `"destructive"`) {
		t.Errorf("the error %q does not name the missing destructive hint", err.Error())
	}
}

// TestBuildOperationSDKRefusalMatchesBuild checks a schema the SDK refuses fails
// with the same error as Build, also when the Spec names an endpoint nobody
// declares and the SDK refusal wins over the endpoint check.
func TestBuildOperationSDKRefusalMatchesBuild(t *testing.T) {
	document := sdkRefusedDocument(t)
	for _, endpoint := range []string{"api", "missing"} {
		t.Run(endpoint, func(t *testing.T) {
			specs := []core.Resource[speedhttp.Spec]{
				specResource("test.tasks", endpoint, speedhttp.ScopeSystem, document),
			}
			opts := Options{
				DeclaredEndpoints: []string{"api"},
				Servers:           []string{"agent"},
			}
			_, buildErr := Build(specs, opts)
			_, operationErr := BuildOperation(specs, "tasks.get", opts)
			if !errors.Is(buildErr, ErrUnsupportedOperation) {
				t.Fatalf("Build returned %v, want ErrUnsupportedOperation", buildErr)
			}
			if !errors.Is(operationErr, ErrUnsupportedOperation) {
				t.Fatalf("BuildOperation returned %v, want ErrUnsupportedOperation", operationErr)
			}
			if errors.Is(operationErr, speedhttp.ErrUnknownEndpoint) {
				t.Errorf("the SDK refusal also matches http.ErrUnknownEndpoint: %v", operationErr)
			}
			if operationErr.Error() != buildErr.Error() {
				t.Errorf("BuildOperation returned %q, Build returned %q",
					operationErr.Error(), buildErr.Error())
			}
			if !strings.Contains(operationErr.Error(), "SDK refuses the tool") {
				t.Errorf("the error %q does not carry the SDK refusal text", operationErr.Error())
			}
		})
	}
}

// TestBuildOperationRefusesUnreadableFragment checks a fragment that cannot be
// decoded fails with the same error as Build and names the module.
func TestBuildOperationRefusesUnreadableFragment(t *testing.T) {
	specs := []core.Resource[speedhttp.Spec]{
		specResource("test.broken", "api", speedhttp.ScopeSystem, []byte("{")),
	}
	opts := Options{DeclaredEndpoints: []string{"api"}, Servers: []string{"agent"}}
	_, buildErr := Build(specs, opts)
	_, operationErr := BuildOperation(specs, "items.get", opts)
	if buildErr == nil || operationErr == nil {
		t.Fatalf("Build returned %v and BuildOperation returned %v, want errors",
			buildErr, operationErr)
	}
	if operationErr.Error() != buildErr.Error() {
		t.Errorf("BuildOperation returned %q, Build returned %q",
			operationErr.Error(), buildErr.Error())
	}
	for _, want := range []string{`"test.broken"`, "reading the fragment"} {
		if !strings.Contains(operationErr.Error(), want) {
			t.Errorf("the error %q does not contain %q", operationErr.Error(), want)
		}
	}
}
