package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	nethttp "net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/vislake/speed/pkg/authz"
	"github.com/vislake/speed/pkg/clock"
	"github.com/vislake/speed/pkg/config"
	jsonformat "github.com/vislake/speed/pkg/config/format/json"
	filesource "github.com/vislake/speed/pkg/config/source/file"
	"github.com/vislake/speed/pkg/core"
	speedhttp "github.com/vislake/speed/pkg/http"
	speedlog "github.com/vislake/speed/pkg/log"
	"github.com/vislake/speed/pkg/mcp/events"
	"github.com/vislake/speed/pkg/tenant"
)

// staticReader serves one JSON document per configuration path, so an assembly
// can hand each module its own section without a real config source.
type staticReader struct {
	sections map[string]json.RawMessage
}

func newStaticReader(sections map[string]any) staticReader {
	out := make(map[string]json.RawMessage, len(sections))
	for path, value := range sections {
		raw, err := json.Marshal(value)
		if err != nil {
			panic(err)
		}
		out[path] = raw
	}
	return staticReader{sections: out}
}

func (r staticReader) Decode(path string, target any) error {
	raw, ok := r.sections[path]
	if !ok {
		return nil
	}
	return json.Unmarshal(raw, target)
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type captureLogger struct{ logger *slog.Logger }

func (l captureLogger) Named(string) *slog.Logger { return l.logger }

func (captureLogger) Redaction() speedlog.Redaction { return nil }

type assembly struct {
	reg    *core.Registry
	logs   *syncBuffer
	logger *slog.Logger
}

var defaultParticipants = []string{
	config.ModuleName, speedlog.ModuleName, speedhttp.ModuleName, ModuleName,
}

func newAssembly(t *testing.T, sections map[string]any) *assembly {
	t.Helper()
	logs := &syncBuffer{}
	logger := slog.New(slog.NewJSONHandler(logs, nil))
	reg := core.New()
	reg.Register(config.Module())
	reg.Register(speedlog.Module())
	reg.Register(speedhttp.Module())
	reg.Register(Module())
	reg.Supply(newStaticReader(sections), config.ModuleName)
	reg.Supply(captureLogger{logger: logger}, speedlog.ModuleName)
	return &assembly{reg: reg, logs: logs, logger: logger}
}

func newAssemblyWithDocument(t *testing.T, document map[string]any) *assembly {
	t.Helper()
	body, err := json.Marshal(document)
	if err != nil {
		t.Fatalf("encoding the configuration: %v", err)
	}
	path := filepath.Join(t.TempDir(), "config.json")
	if writeErr := os.WriteFile(path, body, 0o600); writeErr != nil {
		t.Fatalf("writing the configuration: %v", writeErr)
	}

	loading := core.New()
	loading.Register(jsonformat.Module())
	loading.Register(filesource.Module())
	loading.Register(core.Module{
		Name:      "host",
		Resources: []any{config.HostIdentity{Prefix: "MCPTEST", DefaultLocator: "file:" + path}},
	})
	loading.Register(speedlog.Module())
	loading.Register(speedhttp.Module())
	loading.Register(Module())
	reader, err := config.Load(t.Context(), loading, nil)
	if err != nil {
		t.Fatalf("loading the configuration: %v", err)
	}

	logs := &syncBuffer{}
	logger := slog.New(slog.NewJSONHandler(logs, nil))
	reg := core.New()
	reg.Register(config.Module())
	reg.Register(speedlog.Module())
	reg.Register(speedhttp.Module())
	reg.Register(Module())
	reg.Supply(reader, config.ModuleName)
	reg.Supply(captureLogger{logger: logger}, speedlog.ModuleName)
	return &assembly{reg: reg, logs: logs, logger: logger}
}

func (a *assembly) drive(t *testing.T, depth core.Stage, participants []string,
	declaringOnly []core.Declaration, action func(context.Context, *core.Registry) error,
) error {
	t.Helper()
	if participants == nil {
		participants = defaultParticipants
	}
	return a.reg.Drive(t.Context(), core.Drive{
		Depth:         depth,
		Participants:  participants,
		DeclaringOnly: declaringOnly,
		Action:        action,
	})
}

func (a *assembly) baseURL(t *testing.T, listener string) string {
	t.Helper()
	return "http://" + listeningAddress(t, a.logs, listener)
}

func listeningAddress(t *testing.T, logs *syncBuffer, listener string) string {
	t.Helper()
	for _, record := range records(t, logs) {
		if record["msg"] != "an HTTP listener is listening" || record["listener"] != listener {
			continue
		}
		address, ok := record["address"].(string)
		if !ok {
			t.Fatalf("the listening record for %q carries no address: %v", listener, record)
		}
		return address
	}
	t.Fatalf("the entry module wrote no listening record for %q; its log is:\n%s",
		listener, logs.String())
	return ""
}

func records(t *testing.T, logs *syncBuffer) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, line := range strings.Split(logs.String(), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var record map[string]any
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			continue
		}
		out = append(out, record)
	}
	return out
}

// workingSections is a valid assembly: one listener, one endpoint claiming
// /mcp, and the servers the caller names.
func workingSections(servers map[string]any) map[string]any {
	return map[string]any{
		"http": map[string]any{
			"listeners": map[string]any{
				"backend": map[string]any{"address": "127.0.0.1:0"},
			},
			"endpoints": map[string]any{
				"mcp": map[string]any{"listener": "backend", "prefixes": []string{"/mcp"}},
			},
		},
		"mcp": map[string]any{"servers": servers},
	}
}

// TestModuleDeclaresItsNameAndDependencies checks the module name, its required and
// optional dependencies, and its configuration schema.
func TestModuleDeclaresItsNameAndDependencies(t *testing.T) {
	m := Module()
	if m.Name != ModuleName || ModuleName != "mcp" {
		t.Fatalf("the module is named %q and the constant is %q, want mcp", m.Name, ModuleName)
	}
	wantRequired := map[reflect.Type]bool{
		reflect.TypeFor[*speedhttp.Router]():     true,
		reflect.TypeFor[*speedhttp.Dispatcher](): true,
	}
	wantOptional := map[reflect.Type]bool{
		reflect.TypeFor[*tenant.Addresser]():       true,
		reflect.TypeFor[*tenant.EndpointTenancy](): true,
		reflect.TypeFor[*tenant.NameResolver]():    true,
		reflect.TypeFor[*tenant.Catalog]():         true,
		reflect.TypeFor[*speedlog.Logger]():        true,
		reflect.TypeFor[*clock.Clock]():            true,
	}
	seen := map[reflect.Type]bool{}
	for _, req := range m.Requires {
		typ := reflect.TypeOf(req.Token)
		seen[typ] = true
		if wantOptional[typ] {
			if !req.Optional {
				t.Errorf("%v is required, and the design makes it optional", typ)
			}
			continue
		}
		if !wantRequired[typ] {
			t.Errorf("the module requires %v, which the design does not list", typ)
		}
		if req.Optional {
			t.Errorf("%v is optional, and the design makes it required", typ)
		}
	}
	for typ := range wantRequired {
		if !seen[typ] {
			t.Errorf("the module does not require %v", typ)
		}
	}
	for typ := range wantOptional {
		if !seen[typ] {
			t.Errorf("the module does not list the optional %v", typ)
		}
	}
	wantProvides := map[reflect.Type]bool{
		reflect.TypeFor[*events.Registry](): true,
	}
	seenProvides := map[reflect.Type]bool{}
	for _, prov := range m.Provides {
		typ := reflect.TypeOf(prov.Token)
		seenProvides[typ] = true
		if !wantProvides[typ] {
			t.Errorf("the module provides %v, which the design does not list", typ)
		}
		if !prov.Exclusive {
			t.Errorf("the module provides %v without Exclusive, and the capability is exclusive", typ)
		}
	}
	for typ := range wantProvides {
		if !seenProvides[typ] {
			t.Errorf("the module does not provide %v", typ)
		}
	}

	var schemaDeclared bool
	for _, resource := range m.Resources {
		if _, ok := resource.(config.Schema); ok {
			schemaDeclared = true
		}
	}
	if !schemaDeclared {
		t.Error("the module declares no configuration schema")
	}
}

// TestACatalogLookupFailureFailsInit checks that a catalog lookup failing for
// a reason other than the absence of a provider fails Init and names the
// catalog.
func TestACatalogLookupFailureFailsInit(t *testing.T) {
	servers := map[string]any{
		"agent": map[string]any{"endpoint": "mcp", "path": "/mcp/agent"},
	}
	a := newAssembly(t, workingSections(servers))
	participants := append([]string(nil), defaultParticipants...)
	for _, name := range []string{"test.catalog.one", "test.catalog.two"} {
		a.reg.Register(core.Module{
			Name:     name,
			Provides: []core.Provision{{Token: (*tenant.Catalog)(nil)}},
			New: func(context.Context, *core.Registry) (any, error) {
				return &stubCatalog{}, nil
			},
		})
		participants = append(participants, name)
	}
	err := a.drive(t, core.StageInit, participants, nil, nil)
	if err == nil {
		t.Fatal("Init succeeded although the catalog lookup could not choose a provider")
	}
	if errors.Is(err, core.ErrMissingProvider) {
		t.Errorf("Init reported the missing-provider error %v, want the catalog lookup failure", err)
	}
	if !strings.Contains(err.Error(), "tenant catalog") {
		t.Errorf("the error does not name the catalog: %v", err)
	}
}

// TestTheConfiguredServerRouteAnswers checks that a configured server answers
// initialize and refuses GET and DELETE with 405 and Allow: POST.
func TestTheConfiguredServerRouteAnswers(t *testing.T) {
	servers := map[string]any{
		"agent": map[string]any{"endpoint": "mcp", "path": "/mcp/agent"},
	}
	a := newAssembly(t, workingSections(servers))
	err := a.drive(t, core.StageServe, nil, nil, func(_ context.Context, _ *core.Registry) error {
		base := a.baseURL(t, "backend")

		answer := initialize(t, base+"/mcp/agent")
		if answer["jsonrpc"] != "2.0" {
			t.Errorf("the initialize answer is not JSON-RPC: %v", answer)
		}
		result, _ := answer["result"].(map[string]any)
		info, _ := result["serverInfo"].(map[string]any)
		if info["name"] != "agent" {
			t.Errorf("the server names itself %v, want the server name \"agent\"", info["name"])
		}

		for _, method := range []string{nethttp.MethodGet, nethttp.MethodDelete} {
			req, err := nethttp.NewRequestWithContext(t.Context(), method, base+"/mcp/agent", nil)
			if err != nil {
				t.Fatalf("building the %s request: %v", method, err)
			}
			resp, err := nethttp.DefaultClient.Do(req)
			if err != nil {
				t.Fatalf("%s /mcp/agent got no response: %v", method, err)
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			if resp.StatusCode != nethttp.StatusMethodNotAllowed {
				t.Errorf("%s /mcp/agent answered %d, want %d", method, resp.StatusCode,
					nethttp.StatusMethodNotAllowed)
			}
			if allow := resp.Header.Get("Allow"); allow != "POST" {
				t.Errorf("%s /mcp/agent answered Allow %q, want POST", method, allow)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("the assembly failed: %v", err)
	}
}

// TestAnUndeclaredEndpointFailsInit checks that an entry naming an undeclared
// endpoint fails Init with http.ErrUnknownEndpoint.
func TestAnUndeclaredEndpointFailsInit(t *testing.T) {
	servers := map[string]any{
		"agent": map[string]any{"endpoint": "missing", "path": "/mcp/agent"},
	}
	a := newAssembly(t, workingSections(servers))
	err := a.drive(t, core.StageInit, nil, nil, nil)
	if !errors.Is(err, speedhttp.ErrUnknownEndpoint) {
		t.Fatalf("Init with an undeclared endpoint returned %v, want an error wrapping "+
			"http.ErrUnknownEndpoint", err)
	}
	for _, want := range []string{"agent", `"mcp"`} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the error does not name %s: %v", want, err)
		}
	}
}

// TestAPathOutsideTheClaimFailsServe checks that a path outside the endpoint's claim
// fails Serve with http.ErrUnclaimedRoute.
func TestAPathOutsideTheClaimFailsServe(t *testing.T) {
	servers := map[string]any{
		"agent": map[string]any{"endpoint": "mcp", "path": "/other/agent"},
	}
	a := newAssembly(t, workingSections(servers))
	err := a.drive(t, core.StageServe, nil, nil, nil)
	if !errors.Is(err, speedhttp.ErrUnclaimedRoute) {
		t.Fatalf("Serve with a path outside the endpoint's claim returned %v, want an error "+
			"wrapping http.ErrUnclaimedRoute", err)
	}
}

type recordingGate struct {
	mu     sync.Mutex
	opened []string
}

func (g *recordingGate) Require(string, string, authz.Permission) {}

func (g *recordingGate) Open(method, path string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.opened = append(g.opened, method+" "+path)
}

func (g *recordingGate) Covered(string, string) bool { return false }

func (g *recordingGate) openedPaths() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]string(nil), g.opened...)
}

// TestTheGateReceivesEveryServerPath checks that Init registers every server's path
// open with the gate.
func TestTheGateReceivesEveryServerPath(t *testing.T) {
	gate := &recordingGate{}
	servers := map[string]any{
		"agent": map[string]any{"endpoint": "mcp", "path": "/mcp/agent"},
		"user":  map[string]any{"endpoint": "mcp", "path": "/mcp/user"},
	}
	a := newAssembly(t, workingSections(servers))
	a.reg.Register(core.Module{
		Name:     "test.gate",
		Provides: []core.Provision{{Token: (*authz.Gate)(nil)}},
		New:      func(context.Context, *core.Registry) (any, error) { return gate, nil },
	})
	participants := append(append([]string(nil), defaultParticipants...), "test.gate")
	if err := a.drive(t, core.StageInit, participants, nil, nil); err != nil {
		t.Fatalf("the assembly failed: %v", err)
	}
	got := gate.openedPaths()
	want := []string{"POST /mcp/agent", "POST /mcp/user"}
	if len(got) != len(want) {
		t.Fatalf("the gate received %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("the gate received %v, want %v", got, want)
			break
		}
	}
}

// TestStartWritesTheServerDiagnostics checks that Start writes the server info line at
// info and a warning for a server without tools.
func TestStartWritesTheServerDiagnostics(t *testing.T) {
	servers := map[string]any{
		"agent": map[string]any{"endpoint": "mcp", "path": "/mcp/agent"},
	}
	a := newAssembly(t, workingSections(servers))
	err := a.drive(t, core.StageStart, nil, nil, func(context.Context, *core.Registry) error {
		var info, warn bool
		for _, record := range records(t, a.logs) {
			switch record["msg"] {
			case "mcp: a server is mounted":
				info = true
				if record["level"] != "INFO" {
					t.Errorf("the mounted line is at level %v, want INFO", record["level"])
				}
				if record["server"] != "agent" || record["endpoint"] != "mcp" ||
					record["path"] != "/mcp/agent" {
					t.Errorf("the info line is %v", record)
				}
				offered, ok := record["events"].([]any)
				if !ok {
					t.Errorf("the info line carries no events list: %v", record)
				} else if len(offered) != 0 {
					t.Errorf("the info line lists events %v, want none", offered)
				}
			case "mcp: a server is mounted without tools":
				warn = true
				if record["level"] != "WARN" {
					t.Errorf("the no-tools line is at level %v, want WARN", record["level"])
				}
				if record["server"] != "agent" {
					t.Errorf("the warning names %v, want agent", record["server"])
				}
			}
		}
		if !info {
			t.Error("Start wrote no info line for the server")
		}
		if !warn {
			t.Error("Start wrote no warning for a server without tools")
		}
		return nil
	})
	if err != nil {
		t.Fatalf("the assembly failed: %v", err)
	}
}

// declaringGate is an authz.Gate that keeps a declaration table the way the real
// gate does, so a test can see which declarations survived a refused startup.
type declaringGate struct {
	mu   sync.Mutex
	reqs map[string]authz.Permission
	open map[string]bool
}

func newDeclaringGate() *declaringGate {
	return &declaringGate{
		reqs: map[string]authz.Permission{},
		open: map[string]bool{},
	}
}

func routeKey(method, path string) string { return method + " " + path }

func (g *declaringGate) Require(method, path string, perm authz.Permission) {
	g.mu.Lock()
	defer g.mu.Unlock()
	k := routeKey(method, path)
	g.reqs[k] = perm
	delete(g.open, k)
}

func (g *declaringGate) Open(method, path string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	k := routeKey(method, path)
	g.open[k] = true
	delete(g.reqs, k)
}

func (g *declaringGate) Covered(method, path string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	k := routeKey(method, path)
	if _, ok := g.reqs[k]; ok {
		return true
	}
	return g.open[k]
}

func (g *declaringGate) requirement(method, path string) (authz.Permission, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	p, ok := g.reqs[routeKey(method, path)]
	return p, ok
}

func (g *declaringGate) isOpen(method, path string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.open[routeKey(method, path)]
}

// TestAnOpenThatWouldReplaceAnotherDeclarationFailsInit checks that Init refuses to
// open a route another module already declares, and leaves that declaration in place.
func TestAnOpenThatWouldReplaceAnotherDeclarationFailsInit(t *testing.T) {
	gate := newDeclaringGate()
	sections := map[string]any{
		"http": map[string]any{
			"listeners": map[string]any{
				"public":   map[string]any{"address": "127.0.0.1:0"},
				"internal": map[string]any{"address": "127.0.0.1:0"},
			},
			"endpoints": map[string]any{
				"admin":  map[string]any{"listener": "public", "prefixes": []string{"/admin"}},
				"agents": map[string]any{"listener": "internal", "prefixes": []string{"/admin"}},
			},
		},
		"mcp": map[string]any{"servers": map[string]any{
			"agent": map[string]any{"endpoint": "agents", "path": "/admin/reset"},
		}},
	}
	a := newAssembly(t, sections)
	a.reg.Register(core.Module{
		Name:     "test.gate",
		Provides: []core.Provision{{Token: (*authz.Gate)(nil)}},
		New:      func(context.Context, *core.Registry) (any, error) { return gate, nil },
	})
	a.reg.Register(core.Module{
		Name: "aaa.admin",
		Init: func(_ context.Context, reg *core.Registry, _ any) error {
			g, err := core.Resolve[authz.Gate](reg)
			if err != nil {
				return err
			}
			g.Require(nethttp.MethodPost, "/admin/reset", authz.Permission("admin.reset"))
			return nil
		},
	})
	participants := append(append([]string(nil), defaultParticipants...), "test.gate", "aaa.admin")
	err := a.drive(t, core.StageInit, participants, nil, nil)
	if !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("Init with a path another module declares returned %v, want ErrInvalidConfig", err)
	}
	for _, want := range []string{"agent", `endpoint "agents"`, "/admin/reset"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the error does not name %q: %v", want, err)
		}
	}
	perm, ok := gate.requirement(nethttp.MethodPost, "/admin/reset")
	if !ok || perm != authz.Permission("admin.reset") {
		t.Errorf("the gate requires %q for POST /admin/reset, want admin.reset kept", perm)
	}
	if gate.isOpen(nethttp.MethodPost, "/admin/reset") {
		t.Error("the route was opened although another module declares it")
	}
}

// TestTwoServersOnOnePathInitSucceeds checks that two of this module's own
// servers may mount the same path on two endpoints, and that the first server's
// opening is not mistaken for another module's declaration.
func TestTwoServersOnOnePathInitSucceeds(t *testing.T) {
	gate := newDeclaringGate()
	sections := map[string]any{
		"http": map[string]any{
			"listeners": map[string]any{
				"public":   map[string]any{"address": "127.0.0.1:0"},
				"internal": map[string]any{"address": "127.0.0.1:0"},
			},
			"endpoints": map[string]any{
				"agents": map[string]any{"listener": "public", "prefixes": []string{"/mcp"}},
				"admin":  map[string]any{"listener": "internal", "prefixes": []string{"/mcp"}},
			},
		},
		"mcp": map[string]any{"servers": map[string]any{
			"agent": map[string]any{"endpoint": "agents", "path": "/mcp/shared"},
			"user":  map[string]any{"endpoint": "admin", "path": "/mcp/shared"},
		}},
	}
	a := newAssembly(t, sections)
	a.reg.Register(core.Module{
		Name:     "test.gate",
		Provides: []core.Provision{{Token: (*authz.Gate)(nil)}},
		New:      func(context.Context, *core.Registry) (any, error) { return gate, nil },
	})
	participants := append(append([]string(nil), defaultParticipants...), "test.gate")
	if err := a.drive(t, core.StageInit, participants, nil, nil); err != nil {
		t.Fatalf("Init with two servers on one path failed: %v", err)
	}
}

// TestPrepareDisablesTheModuleWithoutServers checks that Prepare stands the module
// down, with a reason naming mcp.servers, when no server is configured.
func TestPrepareDisablesTheModuleWithoutServers(t *testing.T) {
	absent := workingSections(nil)
	delete(absent, "mcp")
	for name, sections := range map[string]map[string]any{
		"absent": absent,
		"empty":  workingSections(map[string]any{}),
	} {
		t.Run(name, func(t *testing.T) {
			a := newAssembly(t, sections)
			if err := a.drive(t, core.StagePrepare, nil, nil, nil); err != nil {
				t.Fatalf("the assembly failed: %v", err)
			}
			got, ok := a.reg.Enablement(ModuleName)
			if !ok {
				t.Fatal("the registry has no verdict for the mcp module")
			}
			if got.State != core.StateDisabled {
				t.Errorf("the module is %v, want StateDisabled", got.State)
			}
			if !strings.Contains(got.Reason, "mcp.servers") {
				t.Errorf("the reason is %q, want it to name mcp.servers", got.Reason)
			}
		})
	}
}

func initialize(t *testing.T, url string) map[string]any {
	t.Helper()
	body := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{` +
		`"protocolVersion":"2025-06-18","capabilities":{},` +
		`"clientInfo":{"name":"test","version":"1"}}}`
	req, err := nethttp.NewRequestWithContext(t.Context(), nethttp.MethodPost, url,
		strings.NewReader(body))
	if err != nil {
		t.Fatalf("building the initialize request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	resp, err := nethttp.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("the initialize request got no response: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != nethttp.StatusOK {
		payload, _ := io.ReadAll(resp.Body)
		t.Fatalf("initialize answered %d: %s", resp.StatusCode, payload)
	}
	var answer map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&answer); err != nil {
		t.Fatalf("decoding the initialize answer: %v", err)
	}
	return answer
}
