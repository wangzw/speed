package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	nethttp "net/http"
	"slices"
	"strings"
	"testing"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/vislake/speed/pkg/authn/authntest"
	"github.com/vislake/speed/pkg/core"
	speedhttp "github.com/vislake/speed/pkg/http"
	"github.com/vislake/speed/pkg/tenant"
)

// systemFragment exports one ordinary-scope operation, so a Start case can
// watch a tenanted tool drop while an ordinary one stays.
const systemFragment = `{
  "openapi": "3.1.0",
  "info": {"title": "system", "version": "1.0.0"},
  "paths": {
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
        "x-speed-mcp": {"servers": ["agent"], "read_only": true, "destructive": false, "idempotent": true}
      }
    }
  }
}`

var systemSpec = speedhttp.Spec{Endpoint: "mcp", Document: []byte(systemFragment)}

var errNoName = errors.New("the roster is unreadable")

type stubNames struct {
	name string
	err  error
}

func (s stubNames) NameOf(context.Context, tenant.ID) (string, error) { return s.name, s.err }

type stubCatalog struct {
	tenant.Catalog
	row   tenant.Tenant
	found bool
	err   error
	id    tenant.ID
}

func (s *stubCatalog) Get(_ context.Context, id tenant.ID) (tenant.Tenant, bool, error) {
	s.id = id
	return s.row, s.found, s.err
}

type stubAddresser struct {
	addressable bool
	err         error
	addressed   string
}

func (s *stubAddresser) Addressable() bool { return s.addressable }

func (s *stubAddresser) Address(r *nethttp.Request, name string) error {
	if s.err != nil {
		return s.err
	}
	s.addressed = name
	r.Header.Set("X-Tenant", name)
	return nil
}

// TestTheTenantNameComesFromTheBoundTenant checks the tenant step of one call.
func TestTheTenantNameComesFromTheBoundTenant(t *testing.T) {
	tenanted := fixtureTool(t, "tasks.get")
	plain := &tool{}
	boundContext := func() context.Context {
		return authntest.Context(t, context.Background(), authntest.WithBoundTenant("tenant-id"))
	}
	var deletedRefusal string

	t.Run("an ordinary tool asks for no tenant", func(t *testing.T) {
		name, err := plain.tenantName(replayFrom(t, context.Background()), stubNames{name: "acme"})
		if err != nil || name != "" {
			t.Errorf("an ordinary tool asked for the tenant %q (%v)", name, err)
		}
	})

	t.Run("no identity", func(t *testing.T) {
		_, err := tenanted.tenantName(replayFrom(t, context.Background()), stubNames{name: "acme"})
		if err == nil || !strings.Contains(err.Error(), "bound tenant") {
			t.Errorf("a call without an identity returned %v", err)
		}
	})

	t.Run("no bound tenant", func(t *testing.T) {
		ctx := authntest.Context(t, context.Background())
		_, err := tenanted.tenantName(replayFrom(t, ctx), stubNames{name: "acme"})
		if err == nil || !strings.Contains(err.Error(), "bound tenant") {
			t.Errorf("a call without a bound tenant returned %v", err)
		}
	})

	t.Run("an absent catalog returns the name", func(t *testing.T) {
		tenanted.catalog = nil
		name, err := tenanted.tenantName(replayFrom(t, boundContext()), stubNames{name: "acme"})
		if err != nil || name != "acme" {
			t.Errorf("the name is %q (%v), want acme", name, err)
		}
	})

	t.Run("an empty name", func(t *testing.T) {
		_, err := tenanted.tenantName(replayFrom(t, boundContext()), stubNames{})
		if err == nil || !strings.Contains(err.Error(), "does not exist") ||
			!strings.Contains(err.Error(), "authorize again and choose a tenant") {
			t.Errorf("an empty tenant name returned %v, want a refusal that asks for "+
				"reauthorization", err)
		}
	})

	t.Run("a resolver error is not a missing tenant", func(t *testing.T) {
		_, err := tenanted.tenantName(replayFrom(t, boundContext()), stubNames{err: errNoName})
		if err == nil {
			t.Fatal("a resolver error returned no error")
		}
		if strings.Contains(err.Error(), "does not exist") {
			t.Errorf("a resolver error was reported as a missing tenant: %v", err)
		}
	})

	t.Run("a deleted tenant is refused", func(t *testing.T) {
		catalog := &stubCatalog{
			row:   tenant.Tenant{ID: "tenant-id", Name: "gone", Status: tenant.StatusDeleted},
			found: true,
		}
		tenanted.catalog = catalog
		_, err := tenanted.tenantName(replayFrom(t, boundContext()), stubNames{name: "gone"})
		if err == nil || !strings.Contains(err.Error(), "does not exist") ||
			!strings.Contains(err.Error(), "authorize again and choose a tenant") {
			t.Errorf("a deleted bound tenant returned %v, want a refusal that asks for "+
				"reauthorization", err)
		}
		if err != nil {
			deletedRefusal = err.Error()
		}
		if catalog.id != "tenant-id" {
			t.Errorf("the catalog was read for %q, want the bound identifier tenant-id", catalog.id)
		}
	})

	t.Run("a disabled tenant returns the name", func(t *testing.T) {
		tenanted.catalog = &stubCatalog{
			row:   tenant.Tenant{ID: "tenant-id", Name: "acme", Status: tenant.StatusDisabled},
			found: true,
		}
		name, err := tenanted.tenantName(replayFrom(t, boundContext()), stubNames{name: "acme"})
		if err != nil || name != "acme" {
			t.Errorf("a disabled tenant returned %q (%v), want acme to replay", name, err)
		}
	})

	t.Run("an active tenant returns the name", func(t *testing.T) {
		tenanted.catalog = &stubCatalog{
			row:   tenant.Tenant{ID: "tenant-id", Name: "acme", Status: tenant.StatusActive},
			found: true,
		}
		name, err := tenanted.tenantName(replayFrom(t, boundContext()), stubNames{name: "acme"})
		if err != nil || name != "acme" {
			t.Errorf("an active tenant returned %q (%v), want acme to replay", name, err)
		}
	})

	t.Run("a status value the constants do not declare replays", func(t *testing.T) {
		tenanted.catalog = &stubCatalog{
			row:   tenant.Tenant{ID: "tenant-id", Name: "acme", Status: tenant.Status(99)},
			found: true,
		}
		name, err := tenanted.tenantName(replayFrom(t, boundContext()), stubNames{name: "acme"})
		if err != nil || name != "acme" {
			t.Errorf("an unknown status returned %q (%v), want acme to replay", name, err)
		}
	})

	t.Run("a missing row is refused", func(t *testing.T) {
		tenanted.catalog = &stubCatalog{found: false}
		_, err := tenanted.tenantName(replayFrom(t, boundContext()), stubNames{name: "acme"})
		if err == nil || err.Error() != deletedRefusal {
			t.Errorf("a missing row returned %v, want the deleted tenant's refusal %q",
				err, deletedRefusal)
		}
	})

	t.Run("a catalog error is not a missing tenant", func(t *testing.T) {
		tenanted.catalog = &stubCatalog{err: errNoName}
		_, err := tenanted.tenantName(replayFrom(t, boundContext()), stubNames{name: "acme"})
		if err == nil {
			t.Fatal("a catalog error returned no error")
		}
		if strings.Contains(err.Error(), "does not exist") {
			t.Errorf("a catalog error was reported as a missing tenant: %v", err)
		}
	})
}

// TestANameResolverErrorAnswersThe503Result checks that a name lookup failure
// answers as an undispatched call does, without asking for reauthorization,
// and makes no replay.
func TestANameResolverErrorAnswersThe503Result(t *testing.T) {
	built := fixtureTool(t, "tasks.get")
	dispatcher := &capturingDispatcher{}
	built.call = built.makeCall(dispatcher, &stubAddresser{addressable: true},
		stubNames{err: errNoName}, 1<<20)
	ctx := authntest.Context(t, context.Background(), authntest.WithBoundTenant("tenant-id"))
	result, err := built.call(replayFrom(t, ctx), json.RawMessage(`{"task":"42"}`))
	if err != nil {
		t.Fatalf("the call returned %v", err)
	}
	if dispatcher.replay != nil {
		t.Error("the call made a replay although the bound tenant's name was unreadable")
	}
	if !result.IsError {
		t.Fatal("the result is not an error")
	}
	text, _ := result.Content[0].(*mcpsdk.TextContent)
	if text == nil {
		t.Fatalf("the result carries %T", result.Content[0])
	}
	if !strings.Contains(text.Text, `"status":503`) {
		t.Errorf("the result text is not the 503 problem document: %s", text.Text)
	}
	if strings.Contains(text.Text, "authorize again") {
		t.Errorf("the result asks for reauthorization: %s", text.Text)
	}
}

// TestACatalogErrorAnswersThe503Result checks that a transient read failure of
// the bound tenant's row answers as an undispatched call does, without asking
// for reauthorization, and makes no replay.
func TestACatalogErrorAnswersThe503Result(t *testing.T) {
	built := fixtureTool(t, "tasks.get")
	built.catalog = &stubCatalog{err: errNoName}
	dispatcher := &capturingDispatcher{}
	built.call = built.makeCall(dispatcher, &stubAddresser{addressable: true},
		stubNames{name: "acme"}, 1<<20)
	ctx := authntest.Context(t, context.Background(), authntest.WithBoundTenant("tenant-id"))
	result, err := built.call(replayFrom(t, ctx), json.RawMessage(`{"task":"42"}`))
	if err != nil {
		t.Fatalf("the call returned %v", err)
	}
	if dispatcher.replay != nil {
		t.Error("the call made a replay although the bound tenant's state was unreadable")
	}
	if !result.IsError {
		t.Fatal("the result is not an error")
	}
	text, _ := result.Content[0].(*mcpsdk.TextContent)
	if text == nil {
		t.Fatalf("the result carries %T", result.Content[0])
	}
	if !strings.Contains(text.Text, `"status":503`) {
		t.Errorf("the result text is not the 503 problem document: %s", text.Text)
	}
	if strings.Contains(text.Text, "authorize again") {
		t.Errorf("the result asks for reauthorization: %s", text.Text)
	}
}

// TestReplayTakesTheBoundTenantThroughTheAddresser checks that the bound tenant
// names the tenant path and reaches the replay through Address.
func TestReplayTakesTheBoundTenantThroughTheAddresser(t *testing.T) {
	built := fixtureTool(t, "tasks.get")
	ctx := authntest.Context(t, context.Background(), authntest.WithBoundTenant("tenant-id"))
	req := replayFrom(t, ctx)

	name, err := built.tenantName(req, stubNames{name: "acme"})
	if err != nil {
		t.Fatalf("reading the tenant name: %v", err)
	}
	if name != "acme" {
		t.Fatalf("the tenant name is %q, want acme", name)
	}
	values := map[string]json.RawMessage{"task": json.RawMessage(`"42"`)}
	replay, cancel, err := built.buildReplay(req, values, name)
	if err != nil {
		t.Fatalf("building the replay: %v", err)
	}
	defer cancel()
	addresser := &stubAddresser{}
	if err := built.addressReplay(addresser, replay, name); err != nil {
		t.Fatalf("addressing the replay: %v", err)
	}
	if want := "/api/v1/tenants/acme/tasks/42"; replay.URL.Path != want {
		t.Errorf("the replay path is %q, want %q", replay.URL.Path, want)
	}
	if got := replay.Header.Get("X-Tenant"); got != "acme" {
		t.Errorf("the replay carries X-Tenant %q, want acme", got)
	}
	if addresser.addressed != "acme" {
		t.Errorf("the addresser received %q, want acme", addresser.addressed)
	}
}

// TestAddressingTheReplay checks the write of the tenant name into the replay.
func TestAddressingTheReplay(t *testing.T) {
	tenanted := fixtureTool(t, "tasks.get")
	plain := &tool{}
	replay := replayFrom(t, context.Background())

	if err := plain.addressReplay(nil, replay, ""); err != nil {
		t.Errorf("an ordinary tool addressed its replay: %v", err)
	}
	if err := tenanted.addressReplay(nil, replay, "acme"); err == nil {
		t.Error("a tenanted tool addressed its replay with no addresser")
	}
	failing := &stubAddresser{err: errors.New("the header extraction is not selected")}
	err := tenanted.addressReplay(failing, replay, "acme")
	if err == nil || !strings.Contains(err.Error(), "the header extraction is not selected") {
		t.Errorf("a failed write returned %v", err)
	}
}

// TestATenantNameThatCannotBeAPathSegmentIsRefused checks that the resolved
// tenant name follows the rule of a path value.
func TestATenantNameThatCannotBeAPathSegmentIsRefused(t *testing.T) {
	built := fixtureTool(t, "tasks.get")
	values := map[string]json.RawMessage{"task": json.RawMessage(`"42"`)}
	for _, name := range []string{"", ".", "..", "a/b"} {
		_, _, err := built.buildReplay(replayFrom(t, context.Background()), values, name)
		if err == nil || !strings.Contains(err.Error(), "tenant name") {
			t.Errorf("the tenant name %q returned %v, want a refusal naming the tenant",
				name, err)
		}
	}
}

// TestDroppedTenantToolsAreNamedInOneWarning checks that the drop writes one
// warning naming every dropped tool, sorted, across all servers.
func TestDroppedTenantToolsAreNamedInOneWarning(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, nil))
	servers := map[string]*server{
		"agent": {name: "agent", tools: []*tool{
			{def: &mcpsdk.Tool{Name: "tasks.patch"}, tenanted: true},
			{def: &mcpsdk.Tool{Name: "system.status"}},
		}},
		"ops": {name: "ops", tools: []*tool{
			{def: &mcpsdk.Tool{Name: "tasks.get"}, tenanted: true},
		}},
	}
	dropTenantedTools(servers, logger, "no tenant addresser is assembled")
	var warnings []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		if line == "" {
			continue
		}
		var record map[string]any
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatalf("the warning is not JSON: %v", err)
		}
		if record["msg"] == "mcp: tenanted tools are not offered" {
			warnings = append(warnings, record)
		}
	}
	if len(warnings) != 1 {
		t.Fatalf("the drop wrote %d warnings, want one", len(warnings))
	}
	raw, _ := warnings[0]["tools"].([]any)
	got := make([]string, 0, len(raw))
	for _, name := range raw {
		got = append(got, name.(string))
	}
	if want := []string{"tasks.get", "tasks.patch"}; !slices.Equal(got, want) {
		t.Errorf("the warning names %v, want %v", got, want)
	}
	if kept := servers["agent"].tools; len(kept) != 1 || kept[0].def.Name != "system.status" {
		t.Errorf("the agent server kept %v, want only system.status", kept)
	}
}

func startSections() map[string]any {
	return workingSections(map[string]any{
		"agent": map[string]any{"endpoint": "mcp", "path": "/mcp/agent"},
	})
}

// startTools drives Start with the two fixture modules and returns the tools the
// server's info line lists.
func startTools(t *testing.T, a *assembly, participants ...string) []string {
	t.Helper()
	if err := a.drive(t, core.StageStart, withParticipants(participants...), nil, nil); err != nil {
		t.Fatalf("the assembly failed: %v", err)
	}
	for _, record := range records(t, a.logs) {
		if record["msg"] != "mcp: a server is mounted" {
			continue
		}
		raw, _ := record["tools"].([]any)
		names := make([]string, 0, len(raw))
		for _, name := range raw {
			names = append(names, name.(string))
		}
		return names
	}
	t.Fatalf("Start wrote no server info line; its log is:\n%s", a.logs.String())
	return nil
}

func registerCapability(reg *core.Registry, name string, token any, value any) string {
	reg.Register(core.Module{
		Name:     name,
		Provides: []core.Provision{{Token: token}},
		New:      func(context.Context, *core.Registry) (any, error) { return value, nil },
	})
	return name
}

// tenantParticipants registers a usable addresser and name resolver and returns
// their module names.
func tenantParticipants(a *assembly) []string {
	return []string{
		registerCapability(a.reg, "test.addresser", (*tenant.Addresser)(nil),
			&stubAddresser{addressable: true}),
		registerCapability(a.reg, "test.names", (*tenant.NameResolver)(nil),
			stubNames{name: "acme"}),
	}
}

// TestStartDropsTheTenantedToolsWhenAddrAsUnavailable checks the three
// conditions that remove the tenanted tools, each keeping the ordinary one.
func TestStartDropsTheTenantedToolsWhenAddrAsUnavailable(t *testing.T) {
	conditions := map[string]func(t *testing.T, a *assembly) []string{
		"no addresser": func(t *testing.T, a *assembly) []string {
			return []string{registerCapability(a.reg, "test.names", (*tenant.NameResolver)(nil),
				stubNames{name: "acme"})}
		},
		"addresser cannot write": func(t *testing.T, a *assembly) []string {
			return []string{
				registerCapability(a.reg, "test.addresser", (*tenant.Addresser)(nil),
					&stubAddresser{addressable: false}),
				registerCapability(a.reg, "test.names", (*tenant.NameResolver)(nil),
					stubNames{name: "acme"}),
			}
		},
		"no name resolver": func(t *testing.T, a *assembly) []string {
			return []string{registerCapability(a.reg, "test.addresser", (*tenant.Addresser)(nil),
				&stubAddresser{addressable: true})}
		},
	}
	for name, provide := range conditions {
		t.Run(name, func(t *testing.T) {
			a := newAssembly(t, startSections())
			registerSpecModule(a.reg, "test.tasks", tasksSpec(t, "mcp", speedhttp.ScopeTenants))
			registerSpecModule(a.reg, "test.system", systemSpec)
			participants := provide(t, a)
			got := startTools(t, a, append(participants, "test.tasks", "test.system")...)
			if want := []string{"system.status"}; !slices.Equal(got, want) {
				t.Errorf("the server lists %v, want only %v", got, want)
			}
			var warned bool
			for _, record := range records(t, a.logs) {
				if record["level"] != "WARN" || record["msg"] != "mcp: tenanted tools are not offered" {
					continue
				}
				warned = true
				raw, _ := record["tools"].([]any)
				if len(raw) != 2 {
					t.Errorf("the warning names the tools %v, want both tenanted ones", record["tools"])
				}
			}
			if !warned {
				t.Error("Start wrote no warning about the dropped tools")
			}
		})
	}
}

// TestStartKeepsTheTenantedToolsWhenTheAddresserCanWrite checks that a usable
// addresser and resolver keep every tool.
func TestStartKeepsTheTenantedToolsWhenTheAddresserCanWrite(t *testing.T) {
	a := newAssembly(t, startSections())
	registerSpecModule(a.reg, "test.tasks", tasksSpec(t, "mcp", speedhttp.ScopeTenants))
	registerSpecModule(a.reg, "test.system", systemSpec)
	participants := []string{
		registerCapability(a.reg, "test.addresser", (*tenant.Addresser)(nil),
			&stubAddresser{addressable: true}),
		registerCapability(a.reg, "test.names", (*tenant.NameResolver)(nil), stubNames{name: "acme"}),
		"test.tasks", "test.system",
	}
	got := startTools(t, a, participants...)
	want := []string{"system.status", "tasks.get", "tasks.patch"}
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Errorf("the server lists %v, want %v", got, want)
	}
	for _, record := range records(t, a.logs) {
		if record["msg"] == "mcp: tenanted tools are not offered" {
			t.Errorf("Start dropped tools although the addresser is usable: %v", record)
		}
	}
}
