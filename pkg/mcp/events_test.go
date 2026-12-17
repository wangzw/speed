package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/vislake/speed/pkg/core"
	speedhttp "github.com/vislake/speed/pkg/http"
	"github.com/vislake/speed/pkg/mcp/events"
	"github.com/vislake/speed/pkg/tenant"
)

// eventTestSource is a Source that records only that it was registered.
type eventTestSource struct{ opened int }

func (s *eventTestSource) Open(context.Context, events.Caller, json.RawMessage) (events.Stream, error) {
	s.opened++
	return nil, errors.New("the test source does not open streams")
}

type eventTestRegistration struct {
	name   string
	source events.Source
}

type eventTestOp struct {
	operationID string
	method      string
	path        string
	parameters  []map[string]any
	responses   map[string]any
}

func eventTestJSONResponse() map[string]any {
	return map[string]any{
		"200": map[string]any{
			"description": "ok",
			"content": map[string]any{
				"application/json": map[string]any{"schema": map[string]any{"type": "object"}},
			},
		},
	}
}

func eventTestBodilessResponse() map[string]any {
	return map[string]any{"204": map[string]any{"description": "no content"}}
}

func eventTestSSEResponse() map[string]any {
	return map[string]any{
		"200": map[string]any{
			"description": "events",
			"content": map[string]any{
				"text/event-stream": map[string]any{"schema": map[string]any{"type": "string"}},
			},
		},
	}
}

func eventTestGuardSpec(t *testing.T, endpoint string, scope speedhttp.Scope,
	operations ...eventTestOp,
) speedhttp.Spec {
	t.Helper()
	paths := make(map[string]map[string]any)
	for _, op := range operations {
		method := strings.ToLower(op.method)
		if method == "" {
			method = "get"
		}
		entry := map[string]any{
			"operationId": op.operationID,
			"responses":   op.responses,
		}
		if len(op.parameters) > 0 {
			entry["parameters"] = op.parameters
		}
		item, ok := paths[op.path]
		if !ok {
			item = make(map[string]any)
			paths[op.path] = item
		}
		item[method] = entry
	}
	document, err := json.Marshal(map[string]any{
		"openapi": "3.1.0",
		"info":    map[string]any{"title": "test", "version": "1.0.0"},
		"paths":   paths,
	})
	if err != nil {
		t.Fatalf("building the guard fragment: %v", err)
	}
	return speedhttp.Spec{Endpoint: endpoint, Scope: scope, Document: document}
}

func eventTestBaseSpec(t *testing.T) speedhttp.Spec {
	t.Helper()
	return eventTestGuardSpec(t, "mcp", "", eventTestOp{
		operationID: "orders.listOrders",
		method:      "GET",
		path:        "/orders",
		parameters: []map[string]any{
			{"name": "group", "in": "query", "schema": map[string]any{"type": "string"}},
		},
		responses: eventTestJSONResponse(),
	})
}

func eventTestTenantSpec(t *testing.T) speedhttp.Spec {
	t.Helper()
	spec := eventTestGuardSpec(t, "mcp", speedhttp.ScopeTenants, eventTestOp{
		operationID: "orders.listOrders",
		method:      "GET",
		path:        "/{tenant}/orders",
		parameters: []map[string]any{
			{
				"name": "tenant", "in": "path", "required": true,
				"schema": map[string]any{"type": "string"},
			},
		},
		responses: eventTestJSONResponse(),
	})
	spec.Prefix = "api"
	spec.Version = "v1"
	return spec
}

func eventTestValidType() events.Type {
	return events.Type{
		Name:        "orders.order_shipped",
		Description: "An order of the caller was shipped.",
		Servers:     []string{"agent"},
		Arguments:   json.RawMessage(`{"type":"object","properties":{"group":{"type":"string"}}}`),
		Payload:     json.RawMessage(`{"type":"object","properties":{"order":{"type":"string"}}}`),
		Guard:       "orders.listOrders",
	}
}

func registerEventOfferingModule(reg *core.Registry, name string, types []events.Type,
	registrations []eventTestRegistration, specs ...speedhttp.Spec,
) {
	resources := make([]any, 0, len(types)+len(specs))
	for _, typ := range types {
		resources = append(resources, typ)
	}
	for _, spec := range specs {
		resources = append(resources, spec)
	}
	reg.Register(core.Module{
		Name:      name,
		Requires:  []core.Requirement{{Token: (*events.Registry)(nil), Optional: true}},
		Resources: resources,
		Init: func(_ context.Context, reg *core.Registry, _ any) error {
			registry, err := core.Resolve[events.Registry](reg)
			if err != nil {
				if errors.Is(err, core.ErrMissingProvider) {
					return nil
				}
				return err
			}
			for _, registration := range registrations {
				if err := registry.Register(registration.name, registration.source); err != nil {
					return err
				}
			}
			return nil
		},
	})
}

func eventProduct(t *testing.T, reg *core.Registry) *product {
	t.Helper()
	resolved, err := core.Resolve[events.Registry](reg)
	if err != nil {
		t.Fatalf("resolving the events registry: %v", err)
	}
	p, ok := resolved.(*product)
	if !ok {
		t.Fatalf("the events registry instance is %T, want *product", resolved)
	}
	return p
}

func eventTestStrings(t *testing.T, raw any) []string {
	t.Helper()
	items, ok := raw.([]any)
	if !ok {
		t.Fatalf("value %v is not a list of strings", raw)
	}
	names := make([]string, len(items))
	for i, item := range items {
		name, ok := item.(string)
		if !ok {
			t.Fatalf("list item %v is not a string", item)
		}
		names[i] = name
	}
	return names
}

func eventTestMountedEvents(t *testing.T, logs *syncBuffer, server string) []string {
	t.Helper()
	for _, record := range records(t, logs) {
		if record["msg"] != "mcp: a server is mounted" || record["server"] != server {
			continue
		}
		return eventTestStrings(t, record["events"])
	}
	t.Fatalf("Start wrote no mounted record for server %q; log:\n%s", server, logs.String())
	return nil
}

func eventTypeNames(types []*eventType) []string {
	names := make([]string, len(types))
	for i, typ := range types {
		names[i] = typ.declared.Name
	}
	return names
}

// TestEventDeclarationFailures runs one case per unusable event declaration and
// checks that Start fails with ErrInvalidEventType naming the module and type.
func TestEventDeclarationFailures(t *testing.T) {
	register := func(t *testing.T, a *assembly, types []events.Type, spec speedhttp.Spec,
		registrations []eventTestRegistration,
	) {
		t.Helper()
		if spec.Document == nil {
			spec = eventTestBaseSpec(t)
		}
		registerEventOfferingModule(a.reg, "test.events", types, registrations, spec)
	}
	oneType := func(t *testing.T, a *assembly, typ events.Type, spec speedhttp.Spec,
		withSource bool,
	) {
		t.Helper()
		var registrations []eventTestRegistration
		if withSource {
			registrations = []eventTestRegistration{{name: typ.Name, source: &eventTestSource{}}}
		}
		register(t, a, []events.Type{typ}, spec, registrations)
	}
	cases := []struct {
		name  string
		setup func(t *testing.T, a *assembly) []string
	}{
		{
			name: "empty name",
			setup: func(t *testing.T, a *assembly) []string {
				typ := eventTestValidType()
				typ.Name = ""
				oneType(t, a, typ, speedhttp.Spec{}, true)
				return []string{"test.events", `""`, "empty name"}
			},
		},
		{
			name: "duplicate name",
			setup: func(t *testing.T, a *assembly) []string {
				typ := eventTestValidType()
				register(t, a, []events.Type{typ, typ}, speedhttp.Spec{},
					[]eventTestRegistration{{name: typ.Name, source: &eventTestSource{}}})
				return []string{"test.events", typ.Name, "already declares"}
			},
		},
		{
			name: "empty description",
			setup: func(t *testing.T, a *assembly) []string {
				typ := eventTestValidType()
				typ.Description = ""
				oneType(t, a, typ, speedhttp.Spec{}, true)
				return []string{"test.events", typ.Name, "no description"}
			},
		},
		{
			name: "arguments invalid JSON",
			setup: func(t *testing.T, a *assembly) []string {
				typ := eventTestValidType()
				typ.Arguments = json.RawMessage(`{"type":`)
				oneType(t, a, typ, speedhttp.Spec{}, true)
				return []string{"test.events", typ.Name, "Arguments is not a JSON Schema"}
			},
		},
		{
			name: "arguments not object",
			setup: func(t *testing.T, a *assembly) []string {
				typ := eventTestValidType()
				typ.Arguments = json.RawMessage(`{"type":"string"}`)
				oneType(t, a, typ, speedhttp.Spec{}, true)
				return []string{"test.events", typ.Name, "root type of its Arguments is not object"}
			},
		},
		{
			name: "arguments root is a ref",
			setup: func(t *testing.T, a *assembly) []string {
				typ := eventTestValidType()
				typ.Arguments = json.RawMessage(
					`{"$ref":"#/$defs/arguments","$defs":{"arguments":{"type":"object"}}}`)
				oneType(t, a, typ, speedhttp.Spec{}, true)
				return []string{"test.events", typ.Name, "root type of its Arguments is not object"}
			},
		},
		{
			name: "arguments root type is a list",
			setup: func(t *testing.T, a *assembly) []string {
				typ := eventTestValidType()
				typ.Arguments = json.RawMessage(`{"type":["object"]}`)
				oneType(t, a, typ, speedhttp.Spec{}, true)
				return []string{"test.events", typ.Name, "root type of its Arguments is not object"}
			},
		},
		{
			name: "arguments unsupported dialect",
			setup: func(t *testing.T, a *assembly) []string {
				typ := eventTestValidType()
				typ.Arguments = json.RawMessage(
					`{"$schema":"https://example.com/unsupported","type":"object"}`)
				oneType(t, a, typ, speedhttp.Spec{}, true)
				return []string{"test.events", typ.Name, "Arguments cannot be resolved"}
			},
		},
		{
			name: "arguments remote ref",
			setup: func(t *testing.T, a *assembly) []string {
				typ := eventTestValidType()
				typ.Arguments = json.RawMessage(
					`{"type":"object","properties":{"group":{"$ref":"https://example.com/group.json"}}}`)
				oneType(t, a, typ, speedhttp.Spec{}, true)
				return []string{"test.events", typ.Name, "Arguments cannot be resolved"}
			},
		},
		{
			name: "arguments x-mcp-header annotation",
			setup: func(t *testing.T, a *assembly) []string {
				typ := eventTestValidType()
				typ.Arguments = json.RawMessage(
					`{"type":"object","properties":{"group":{"type":"string","x-mcp-header":"X-Group"}}}`)
				oneType(t, a, typ, speedhttp.Spec{}, true)
				return []string{"test.events", typ.Name, "x-mcp-header annotation"}
			},
		},
		{
			name: "payload invalid JSON",
			setup: func(t *testing.T, a *assembly) []string {
				typ := eventTestValidType()
				typ.Payload = json.RawMessage(`{"type":`)
				oneType(t, a, typ, speedhttp.Spec{}, true)
				return []string{"test.events", typ.Name, "Payload is not a JSON Schema"}
			},
		},
		{
			name: "payload not object",
			setup: func(t *testing.T, a *assembly) []string {
				typ := eventTestValidType()
				typ.Payload = json.RawMessage(`{"type":"array"}`)
				oneType(t, a, typ, speedhttp.Spec{}, true)
				return []string{"test.events", typ.Name, "root type of its Payload is not object"}
			},
		},
		{
			name: "payload root is a ref",
			setup: func(t *testing.T, a *assembly) []string {
				typ := eventTestValidType()
				typ.Payload = json.RawMessage(
					`{"$ref":"#/$defs/payload","$defs":{"payload":{"type":"object"}}}`)
				oneType(t, a, typ, speedhttp.Spec{}, true)
				return []string{"test.events", typ.Name, "root type of its Payload is not object"}
			},
		},
		{
			name: "payload root type is a list",
			setup: func(t *testing.T, a *assembly) []string {
				typ := eventTestValidType()
				typ.Payload = json.RawMessage(`{"type":["object"]}`)
				oneType(t, a, typ, speedhttp.Spec{}, true)
				return []string{"test.events", typ.Name, "root type of its Payload is not object"}
			},
		},
		{
			name: "payload unsupported dialect",
			setup: func(t *testing.T, a *assembly) []string {
				typ := eventTestValidType()
				typ.Payload = json.RawMessage(
					`{"$schema":"https://example.com/unsupported","type":"object"}`)
				oneType(t, a, typ, speedhttp.Spec{}, true)
				return []string{"test.events", typ.Name, "Payload cannot be resolved"}
			},
		},
		{
			name: "payload remote ref",
			setup: func(t *testing.T, a *assembly) []string {
				typ := eventTestValidType()
				typ.Payload = json.RawMessage(
					`{"type":"object","properties":{"order":{"$ref":"https://example.com/order.json"}}}`)
				oneType(t, a, typ, speedhttp.Spec{}, true)
				return []string{"test.events", typ.Name, "Payload cannot be resolved"}
			},
		},
		{
			name: "empty guard",
			setup: func(t *testing.T, a *assembly) []string {
				typ := eventTestValidType()
				typ.Guard = ""
				oneType(t, a, typ, speedhttp.Spec{}, true)
				return []string{"test.events", typ.Name, "with no guard"}
			},
		},
		{
			name: "unknown guard",
			setup: func(t *testing.T, a *assembly) []string {
				typ := eventTestValidType()
				typ.Guard = "orders.missing"
				oneType(t, a, typ, speedhttp.Spec{}, true)
				return []string{"test.events", typ.Name, "cannot be replayed"}
			},
		},
		{
			name: "guard is a POST",
			setup: func(t *testing.T, a *assembly) []string {
				typ := eventTestValidType()
				spec := eventTestGuardSpec(t, "mcp", "", eventTestOp{
					operationID: "orders.listOrders",
					method:      "POST",
					path:        "/orders",
					responses:   eventTestJSONResponse(),
				})
				oneType(t, a, typ, spec, true)
				return []string{"test.events", typ.Name, "not a GET"}
			},
		},
		{
			name: "guard answers without a body",
			setup: func(t *testing.T, a *assembly) []string {
				typ := eventTestValidType()
				spec := eventTestGuardSpec(t, "mcp", "", eventTestOp{
					operationID: "orders.listOrders",
					method:      "GET",
					path:        "/orders",
					responses:   eventTestBodilessResponse(),
				})
				oneType(t, a, typ, spec, true)
				return []string{"test.events", typ.Name, "answers without a body"}
			},
		},
		{
			name: "guard answers text/event-stream",
			setup: func(t *testing.T, a *assembly) []string {
				typ := eventTestValidType()
				spec := eventTestGuardSpec(t, "mcp", "", eventTestOp{
					operationID: "orders.listOrders",
					method:      "GET",
					path:        "/orders",
					responses:   eventTestSSEResponse(),
				})
				oneType(t, a, typ, spec, true)
				return []string{"test.events", typ.Name, "answers text/event-stream"}
			},
		},
		{
			name: "guard has a required parameter Arguments lacks",
			setup: func(t *testing.T, a *assembly) []string {
				typ := eventTestValidType()
				typ.Arguments = json.RawMessage(`{"type":"object"}`)
				spec := eventTestGuardSpec(t, "mcp", "", eventTestOp{
					operationID: "orders.listOrders",
					method:      "GET",
					path:        "/orders",
					parameters: []map[string]any{
						{
							"name": "warehouse", "in": "query", "required": true,
							"schema": map[string]any{"type": "string"},
						},
					},
					responses: eventTestJSONResponse(),
				})
				oneType(t, a, typ, spec, true)
				return []string{"test.events", typ.Name, "required parameter"}
			},
		},
		{
			name: "guard cannot be replayed",
			setup: func(t *testing.T, a *assembly) []string {
				typ := eventTestValidType()
				spec := eventTestGuardSpec(t, "mcp", "", eventTestOp{
					operationID: "orders.listOrders",
					method:      "GET",
					path:        "/orders",
					parameters: []map[string]any{
						{
							"name": "X-Trace", "in": "header",
							"schema": map[string]any{"type": "string"},
						},
					},
					responses: eventTestJSONResponse(),
				})
				oneType(t, a, typ, spec, true)
				return []string{"test.events", typ.Name, "cannot be replayed"}
			},
		},
		{
			name: "declared type without a source",
			setup: func(t *testing.T, a *assembly) []string {
				typ := eventTestValidType()
				oneType(t, a, typ, speedhttp.Spec{}, false)
				return []string{"test.events", typ.Name, "no source was registered"}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := newAssembly(t, startSections())
			wants := tc.setup(t, a)
			err := a.drive(t, core.StageStart, withParticipants("test.events"), nil, nil)
			if err == nil {
				t.Fatal("Start succeeded, want ErrInvalidEventType")
			}
			if !errors.Is(err, ErrInvalidEventType) {
				t.Fatalf("Start returned %v, want an error wrapping ErrInvalidEventType", err)
			}
			for _, want := range wants {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("the error does not name %q: %v", want, err)
				}
			}
		})
	}
}

// TestEventTypeWithTenantPathParameterIsUsable checks that a tenant-addressed
// guard's tenant path parameter need not be a property of Arguments.
func TestEventTypeWithTenantPathParameterIsUsable(t *testing.T) {
	a := newAssembly(t, startSections())
	typ := eventTestValidType()
	typ.Arguments = json.RawMessage(`{"type":"object"}`)
	source := &eventTestSource{}
	registerEventOfferingModule(a.reg, "test.events", []events.Type{typ},
		[]eventTestRegistration{{name: typ.Name, source: source}}, eventTestTenantSpec(t))
	participants := append(tenantParticipants(a), "test.events")
	err := a.drive(t, core.StageStart, withParticipants(participants...), nil,
		func(_ context.Context, reg *core.Registry) error {
			p := eventProduct(t, reg)
			offered := p.servers["agent"].events
			if len(offered) != 1 {
				t.Errorf("the server offers %d event types, want 1", len(offered))
				return nil
			}
			if !offered[0].guard.tenanted {
				t.Error("the tenant-addressed guard is not marked tenanted")
			}
			if !slices.Contains(offered[0].guard.target.pathParams, "tenant") {
				t.Errorf("the guard's path parameters are %v, want tenant",
					offered[0].guard.target.pathParams)
			}
			return nil
		})
	if err != nil {
		t.Fatalf("the assembly failed: %v", err)
	}
}

// TestEventTypesAreServedInNameOrderWithGuardAndSource checks that each server
// receives its event types in name order, each with its resolved argument
// schema, its guard built from the operation and its registered source.
func TestEventTypesAreServedInNameOrderWithGuardAndSource(t *testing.T) {
	servers := map[string]any{
		"agent": map[string]any{"endpoint": "mcp", "path": "/mcp/agent"},
		"user":  map[string]any{"endpoint": "mcp", "path": "/mcp/user"},
	}
	a := newAssembly(t, workingSections(servers))
	zeta := eventTestValidType()
	zeta.Name = "orders.zeta"
	zeta.Servers = []string{"agent"}
	alpha := eventTestValidType()
	alpha.Name = "orders.alpha"
	alpha.Servers = []string{"agent", "user"}
	alpha.Arguments = json.RawMessage(
		`{"type":"object","properties":{"group":{"$ref":"#/$defs/group"}},` +
			`"$defs":{"group":{"type":"string"}}}`)
	zetaSource := &eventTestSource{}
	alphaSource := &eventTestSource{}
	registerEventOfferingModule(a.reg, "aaa.events", []events.Type{zeta, alpha},
		[]eventTestRegistration{
			{name: zeta.Name, source: zetaSource},
			{name: alpha.Name, source: alphaSource},
		}, eventTestBaseSpec(t))
	err := a.drive(t, core.StageStart, withParticipants("aaa.events"), nil,
		func(_ context.Context, reg *core.Registry) error {
			p := eventProduct(t, reg)
			agentEvents := p.servers["agent"].events
			if got, want := eventTypeNames(agentEvents), []string{alpha.Name, zeta.Name}; !slices.Equal(got, want) {
				t.Errorf("the agent server lists events %v, want %v", got, want)
			}
			userEvents := p.servers["user"].events
			if got, want := eventTypeNames(userEvents), []string{alpha.Name}; !slices.Equal(got, want) {
				t.Errorf("the user server lists events %v, want %v", got, want)
			}
			for _, typ := range agentEvents {
				if typ.arguments == nil {
					t.Errorf("the event type %q has no resolved argument schema", typ.declared.Name)
				} else {
					if err := typ.arguments.Validate(map[string]any{"group": "north"}); err != nil {
						t.Errorf("the argument schema of %q refused a valid argument: %v",
							typ.declared.Name, err)
					}
					if err := typ.arguments.Validate(map[string]any{"group": 7}); err == nil {
						t.Errorf("the argument schema of %q accepted a non-string group",
							typ.declared.Name)
					}
				}
				if typ.guard == nil {
					t.Errorf("the event type %q has no guard", typ.declared.Name)
					continue
				}
				if typ.guard.def.Name != "orders.listOrders" ||
					typ.guard.target.method != "GET" || typ.guard.target.endpoint != "mcp" {
					t.Errorf("the guard of %q is %q on %s %q, want orders.listOrders on GET mcp",
						typ.declared.Name, typ.guard.def.Name, typ.guard.target.method,
						typ.guard.target.endpoint)
				}
			}
			if len(agentEvents) == 2 {
				if agentEvents[0].source != alphaSource {
					t.Error("the alpha event type did not get its registered source")
				}
				if agentEvents[1].source != zetaSource {
					t.Error("the zeta event type did not get its registered source")
				}
			}
			return nil
		})
	if err != nil {
		t.Fatalf("the assembly failed: %v", err)
	}
	if got, want := eventTestMountedEvents(t, a.logs, "agent"), []string{alpha.Name, zeta.Name}; !slices.Equal(got, want) {
		t.Errorf("the mounted info line lists events %v, want %v", got, want)
	}
	if got, want := eventTestMountedEvents(t, a.logs, "user"), []string{alpha.Name}; !slices.Equal(got, want) {
		t.Errorf("the mounted info line of user lists events %v, want %v", got, want)
	}
}

// TestEventUnknownServerSkippedAndTypeWithoutServerNeedsSource checks that an
// unknown server is logged at info and skipped, that a type left without a
// server is not offered, and that such a type still needs its source.
func TestEventUnknownServerSkippedAndTypeWithoutServerNeedsSource(t *testing.T) {
	t.Run("unknown server is skipped and the type is not offered", func(t *testing.T) {
		a := newAssembly(t, startSections())
		shared := eventTestValidType()
		shared.Name = "orders.shared"
		shared.Servers = []string{"ghost", "agent"}
		ghostOnly := eventTestValidType()
		ghostOnly.Name = "orders.ghost"
		ghostOnly.Servers = []string{"ghost"}
		noServer := eventTestValidType()
		noServer.Name = "orders.silent"
		noServer.Servers = nil
		registerEventOfferingModule(a.reg, "test.events",
			[]events.Type{shared, ghostOnly, noServer},
			[]eventTestRegistration{
				{name: shared.Name, source: &eventTestSource{}},
				{name: ghostOnly.Name, source: &eventTestSource{}},
				{name: noServer.Name, source: &eventTestSource{}},
			}, eventTestBaseSpec(t))
		if err := a.drive(t, core.StageStart, withParticipants("test.events"), nil, nil); err != nil {
			t.Fatalf("the assembly failed: %v", err)
		}
		if got, want := eventTestMountedEvents(t, a.logs, "agent"), []string{shared.Name}; !slices.Equal(got, want) {
			t.Errorf("the agent server lists events %v, want %v", got, want)
		}
		logged := make(map[string]int)
		for _, record := range records(t, a.logs) {
			if record["msg"] != "mcp: an event type names a server the configuration does not define" {
				continue
			}
			if record["level"] != "INFO" {
				t.Errorf("the unknown-server line is at level %v, want INFO", record["level"])
			}
			if record["module"] != "test.events" || record["server"] != "ghost" {
				t.Errorf("the unknown-server line is %v", record)
			}
			name, _ := record["event"].(string)
			logged[name]++
		}
		if logged[shared.Name] != 1 || logged[ghostOnly.Name] != 1 {
			t.Errorf("the unknown-server lines name %v, want one each for %q and %q",
				logged, shared.Name, ghostOnly.Name)
		}
		if logged[noServer.Name] != 0 {
			t.Errorf("an event type with no server produced an unknown-server line: %v", logged)
		}
	})
	for name, servers := range map[string][]string{
		"unknown server only": {"ghost"},
		"no servers":          nil,
	} {
		t.Run("missing source for a type with "+name, func(t *testing.T) {
			a := newAssembly(t, startSections())
			typ := eventTestValidType()
			typ.Servers = servers
			registerEventOfferingModule(a.reg, "test.events", []events.Type{typ}, nil,
				eventTestBaseSpec(t))
			err := a.drive(t, core.StageStart, withParticipants("test.events"), nil, nil)
			if !errors.Is(err, ErrInvalidEventType) {
				t.Fatalf("Start returned %v, want ErrInvalidEventType", err)
			}
			for _, want := range []string{"test.events", typ.Name} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("the error does not name %q: %v", want, err)
				}
			}
		})
	}
}

// TestEventDisabledModuleTypeIsNotJudged checks that a disabled module's event
// type, even an unusable one, is not judged.
func TestEventDisabledModuleTypeIsNotJudged(t *testing.T) {
	a := newAssembly(t, startSections())
	a.reg.Register(core.Module{
		Name: "test.off",
		Resources: []any{events.Type{
			Name:  "orders.broken",
			Guard: "orders.missing",
		}},
		Prepare: func(context.Context, *core.Registry) (core.Enablement, error) {
			return core.Enablement{State: core.StateDisabled, Reason: "turned off for the test"}, nil
		},
	})
	if err := a.drive(t, core.StageStart, withParticipants("test.off"), nil, nil); err != nil {
		t.Fatalf("the assembly failed: %v", err)
	}
	got, ok := a.reg.Enablement("test.off")
	if !ok || got.State != core.StateDisabled {
		t.Errorf("the disabled module is %v (reported %v), want StateDisabled", got, ok)
	}
	if offered := eventTestMountedEvents(t, a.logs, "agent"); len(offered) != 0 {
		t.Errorf("the server lists events %v, want none", offered)
	}
}

// TestEventModuleDisabledWithoutServersStarts checks that with no server
// configured the module is disabled, its declarations are not judged, and an
// assembly with an offering module still starts.
func TestEventModuleDisabledWithoutServersStarts(t *testing.T) {
	a := newAssembly(t, workingSections(map[string]any{}))
	skipped := false
	a.reg.Register(core.Module{
		Name:     "aaa.events",
		Requires: []core.Requirement{{Token: (*events.Registry)(nil), Optional: true}},
		Resources: []any{events.Type{
			Name:  "orders.unjudged",
			Guard: "orders.missing",
		}},
		Init: func(_ context.Context, reg *core.Registry, _ any) error {
			if _, err := core.Resolve[events.Registry](reg); err != nil {
				if errors.Is(err, core.ErrMissingProvider) {
					skipped = true
					return nil
				}
				return err
			}
			return nil
		},
	})
	if err := a.drive(t, core.StageStart, withParticipants("aaa.events"), nil, nil); err != nil {
		t.Fatalf("the assembly failed: %v", err)
	}
	got, ok := a.reg.Enablement(ModuleName)
	if !ok || got.State != core.StateDisabled {
		t.Errorf("the mcp module is %v (reported %v), want StateDisabled", got, ok)
	}
	if !skipped {
		t.Error("the offering module did not see the missing registry provider")
	}
}

// TestEventModuleRegisteringInInitIsServed checks that a module whose Init runs
// after this module's Init can register its source and have its type served.
func TestEventModuleRegisteringInInitIsServed(t *testing.T) {
	a := newAssembly(t, startSections())
	typ := eventTestValidType()
	source := &eventTestSource{}
	registered := false
	a.reg.Register(core.Module{
		Name:     "aaa.events",
		Requires: []core.Requirement{{Token: (*events.Registry)(nil), Optional: true}},
		Resources: []any{
			typ,
			eventTestBaseSpec(t),
		},
		Init: func(_ context.Context, reg *core.Registry, _ any) error {
			registry, err := core.Resolve[events.Registry](reg)
			if err != nil {
				return err
			}
			if err := registry.Register(typ.Name, source); err != nil {
				return err
			}
			registered = true
			return nil
		},
	})
	err := a.drive(t, core.StageStart, withParticipants("aaa.events"), nil,
		func(_ context.Context, reg *core.Registry) error {
			p := eventProduct(t, reg)
			offered := p.servers["agent"].events
			if got, want := eventTypeNames(offered), []string{typ.Name}; !slices.Equal(got, want) {
				t.Errorf("the server lists events %v, want %v", got, want)
				return nil
			}
			if offered[0].source != source {
				t.Error("the served event type does not carry the registered source")
			}
			return nil
		})
	if err != nil {
		t.Fatalf("the assembly failed: %v", err)
	}
	if !registered {
		t.Error("the offering module's Init did not register its source")
	}
}

// TestEventRegistryRegisterRefusals checks every way Register refuses a source:
// outside the Init window, twice, nil, and for an undeclared name.
func TestEventRegistryRegisterRefusals(t *testing.T) {
	t.Run("before Init", func(t *testing.T) {
		a := newAssembly(t, startSections())
		typ := eventTestValidType()
		a.reg.Register(core.Module{
			Name:     "test.early",
			Requires: []core.Requirement{{Token: (*events.Registry)(nil), Optional: true}},
			Resources: []any{
				typ,
				eventTestBaseSpec(t),
			},
			New: func(_ context.Context, reg *core.Registry) (any, error) {
				registry, err := core.Resolve[events.Registry](reg)
				if err != nil {
					return nil, err
				}
				if err := registry.Register(typ.Name, &eventTestSource{}); err != nil {
					return nil, err
				}
				return struct{}{}, nil
			},
		})
		err := a.drive(t, core.StageInit, withParticipants("test.early"), nil, nil)
		if !errors.Is(err, ErrInvalidEventType) {
			t.Fatalf("the assembly returned %v, want ErrInvalidEventType", err)
		}
		for _, want := range []string{"test.early", typ.Name} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("the error does not name %q: %v", want, err)
			}
		}
	})

	t.Run("after Start", func(t *testing.T) {
		a := newAssembly(t, startSections())
		typ := eventTestValidType()
		a.reg.Register(core.Module{
			Name:     "test.late",
			Requires: []core.Requirement{{Token: (*events.Registry)(nil), Optional: true}},
			Resources: []any{
				typ,
				eventTestBaseSpec(t),
			},
			Init: func(_ context.Context, reg *core.Registry, _ any) error {
				registry, err := core.Resolve[events.Registry](reg)
				if err != nil {
					return err
				}
				return registry.Register(typ.Name, &eventTestSource{})
			},
			Start: func(_ context.Context, reg *core.Registry, _ any) error {
				registry, err := core.Resolve[events.Registry](reg)
				if err != nil {
					return err
				}
				return registry.Register(typ.Name, &eventTestSource{})
			},
		})
		err := a.drive(t, core.StageStart, withParticipants("test.late"), nil, nil)
		if !errors.Is(err, ErrInvalidEventType) {
			t.Fatalf("the assembly returned %v, want ErrInvalidEventType", err)
		}
		for _, want := range []string{"test.late", typ.Name} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("the error does not name %q: %v", want, err)
			}
		}
	})

	t.Run("twice", func(t *testing.T) {
		a := newAssembly(t, startSections())
		typ := eventTestValidType()
		registerEventOfferingModule(a.reg, "test.events", []events.Type{typ},
			[]eventTestRegistration{
				{name: typ.Name, source: &eventTestSource{}},
				{name: typ.Name, source: &eventTestSource{}},
			}, eventTestBaseSpec(t))
		err := a.drive(t, core.StageInit, withParticipants("test.events"), nil, nil)
		if !errors.Is(err, ErrInvalidEventType) {
			t.Fatalf("the assembly returned %v, want ErrInvalidEventType", err)
		}
		for _, want := range []string{"test.events", typ.Name} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("the error does not name %q: %v", want, err)
			}
		}
	})

	t.Run("nil source", func(t *testing.T) {
		a := newAssembly(t, startSections())
		typ := eventTestValidType()
		registerEventOfferingModule(a.reg, "test.events", []events.Type{typ},
			[]eventTestRegistration{{name: typ.Name, source: nil}}, eventTestBaseSpec(t))
		err := a.drive(t, core.StageInit, withParticipants("test.events"), nil, nil)
		if !errors.Is(err, ErrInvalidEventType) {
			t.Fatalf("the assembly returned %v, want ErrInvalidEventType", err)
		}
		for _, want := range []string{"test.events", typ.Name} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("the error does not name %q: %v", want, err)
			}
		}
	})

	t.Run("undeclared name", func(t *testing.T) {
		a := newAssembly(t, startSections())
		const name = "orders.undeclared"
		registerEventOfferingModule(a.reg, "test.events", nil,
			[]eventTestRegistration{{name: name, source: &eventTestSource{}}})
		err := a.drive(t, core.StageInit, withParticipants("test.events"), nil, nil)
		if !errors.Is(err, ErrInvalidEventType) {
			t.Fatalf("the assembly returned %v, want ErrInvalidEventType", err)
		}
		for _, want := range []string{"test.events", name} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("the error does not name %q: %v", want, err)
			}
		}
	})
}

// TestEventTenantedGuardWithheldWithWarning checks that an event type whose
// guard is tenant-addressed is withheld at Start with a warning when the
// assembly cannot address a tenant, and kept when it can.
func TestEventTenantedGuardWithheldWithWarning(t *testing.T) {
	cases := []struct {
		name    string
		provide func(t *testing.T, a *assembly) []string
		reason  string
		offered bool
	}{
		{
			name:    "no tenant addresser",
			provide: func(*testing.T, *assembly) []string { return nil },
			reason:  "no tenant addresser is assembled",
		},
		{
			name: "addresser cannot write",
			provide: func(t *testing.T, a *assembly) []string {
				return []string{
					registerCapability(a.reg, "test.addresser", (*tenant.Addresser)(nil),
						&stubAddresser{addressable: false}),
					registerCapability(a.reg, "test.names", (*tenant.NameResolver)(nil),
						stubNames{name: "acme"}),
				}
			},
			reason: "the tenant addresser cannot write",
		},
		{
			name: "no tenant name resolver",
			provide: func(t *testing.T, a *assembly) []string {
				return []string{
					registerCapability(a.reg, "test.addresser", (*tenant.Addresser)(nil),
						&stubAddresser{addressable: true}),
				}
			},
			reason: "no tenant name resolver is assembled",
		},
		{
			name: "usable addresser",
			provide: func(t *testing.T, a *assembly) []string {
				return []string{
					registerCapability(a.reg, "test.addresser", (*tenant.Addresser)(nil),
						&stubAddresser{addressable: true}),
					registerCapability(a.reg, "test.names", (*tenant.NameResolver)(nil),
						stubNames{name: "acme"}),
				}
			},
			offered: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := newAssembly(t, startSections())
			typ := eventTestValidType()
			typ.Arguments = json.RawMessage(`{"type":"object"}`)
			registerEventOfferingModule(a.reg, "test.events", []events.Type{typ},
				[]eventTestRegistration{{name: typ.Name, source: &eventTestSource{}}},
				eventTestTenantSpec(t))
			participants := append(tc.provide(t, a), "test.events")
			if err := a.drive(t, core.StageStart, withParticipants(participants...), nil, nil); err != nil {
				t.Fatalf("the assembly failed: %v", err)
			}
			offered := eventTestMountedEvents(t, a.logs, "agent")
			if tc.offered {
				if !slices.Equal(offered, []string{typ.Name}) {
					t.Errorf("the server lists events %v, want %v", offered, []string{typ.Name})
				}
				return
			}
			if len(offered) != 0 {
				t.Errorf("the server lists events %v, want none", offered)
			}
			var warned bool
			for _, record := range records(t, a.logs) {
				if record["msg"] != "mcp: tenanted tools are not offered" {
					continue
				}
				if record["level"] != "WARN" {
					t.Errorf("the withholding line is at level %v, want WARN", record["level"])
				}
				warned = true
				if got := eventTestStrings(t, record["tools"]); !slices.Equal(got, []string{typ.Name}) {
					t.Errorf("the warning names %v, want %v", got, []string{typ.Name})
				}
				if record["reason"] != tc.reason {
					t.Errorf("the warning reason is %v, want %q", record["reason"], tc.reason)
				}
			}
			if !warned {
				t.Error("Start wrote no warning about the withheld event type")
			}
		})
	}

	t.Run("path extraction cannot write the guard path", func(t *testing.T) {
		a := newAssembly(t, startSections())
		typ := eventTestValidType()
		typ.Arguments = json.RawMessage(`{"type":"object"}`)
		registerEventOfferingModule(a.reg, "test.events", []events.Type{typ},
			[]eventTestRegistration{{name: typ.Name, source: &eventTestSource{}}},
			eventTestGuardSpec(t, "mcp", "", eventTestOp{
				operationID: "orders.listOrders",
				method:      "GET",
				path:        "/orders",
				responses:   eventTestJSONResponse(),
			}))
		participants := []string{
			registerCapability(a.reg, "test.addresser", (*tenant.Addresser)(nil),
				pathStubAddresser{index: 0, addressable: true}),
			registerCapability(a.reg, "test.names", (*tenant.NameResolver)(nil),
				stubNames{name: "acme"}),
			registerCapability(a.reg, "test.tenancy", (*tenant.EndpointTenancy)(nil),
				stubEndpointTenancy{"mcp": true}),
			"test.events",
		}
		if err := a.drive(t, core.StageStart, withParticipants(participants...), nil, nil); err != nil {
			t.Fatalf("the assembly failed: %v", err)
		}
		if offered := eventTestMountedEvents(t, a.logs, "agent"); len(offered) != 0 {
			t.Errorf("the server lists events %v, want none", offered)
		}
		var warned bool
		for _, record := range records(t, a.logs) {
			if record["msg"] != "mcp: tenanted tools are not offered" {
				continue
			}
			warned = true
			if got := eventTestStrings(t, record["tools"]); !slices.Equal(got, []string{typ.Name}) {
				t.Errorf("the warning names %v, want %v", got, []string{typ.Name})
			}
			reason, _ := record["reason"].(string)
			if !strings.Contains(reason, "tenant addresser") {
				t.Errorf("the warning reason is %q, want it to name the addresser", reason)
			}
		}
		if !warned {
			t.Error("Start wrote no warning about the withheld event type")
		}
	})
}

// TestStartListsEventNamesAndWarnsOnlyWithoutToolsOrEvents checks that the
// mounted info line lists the offered event names and that the without-tools
// warning goes out only when the server has neither tools nor event types.
func TestStartListsEventNamesAndWarnsOnlyWithoutToolsOrEvents(t *testing.T) {
	t.Run("events without tools", func(t *testing.T) {
		a := newAssembly(t, startSections())
		typ := eventTestValidType()
		registerEventOfferingModule(a.reg, "test.events", []events.Type{typ},
			[]eventTestRegistration{{name: typ.Name, source: &eventTestSource{}}},
			eventTestBaseSpec(t))
		if err := a.drive(t, core.StageStart, withParticipants("test.events"), nil, nil); err != nil {
			t.Fatalf("the assembly failed: %v", err)
		}
		if got, want := eventTestMountedEvents(t, a.logs, "agent"), []string{typ.Name}; !slices.Equal(got, want) {
			t.Errorf("the server lists events %v, want %v", got, want)
		}
		for _, record := range records(t, a.logs) {
			if record["msg"] == "mcp: a server is mounted without tools" {
				t.Errorf("Start warned that the server has no tools although it offers an event: %v",
					record)
			}
		}
	})

	t.Run("tools and events", func(t *testing.T) {
		a := newAssembly(t, startSections())
		registerSpecModule(a.reg, "test.system", systemSpec)
		typ := eventTestValidType()
		registerEventOfferingModule(a.reg, "test.events", []events.Type{typ},
			[]eventTestRegistration{{name: typ.Name, source: &eventTestSource{}}},
			eventTestBaseSpec(t))
		participants := withParticipants("test.system", "test.events")
		if err := a.drive(t, core.StageStart, participants, nil, nil); err != nil {
			t.Fatalf("the assembly failed: %v", err)
		}
		if got, want := eventTestMountedEvents(t, a.logs, "agent"), []string{typ.Name}; !slices.Equal(got, want) {
			t.Errorf("the server lists events %v, want %v", got, want)
		}
		var toolsFound bool
		for _, record := range records(t, a.logs) {
			if record["msg"] != "mcp: a server is mounted" {
				continue
			}
			if got := eventTestStrings(t, record["tools"]); slices.Equal(got, []string{"system.status"}) {
				toolsFound = true
			}
		}
		if !toolsFound {
			t.Errorf("the mounted info line does not list the built tool; log:\n%s", a.logs.String())
		}
	})
}
