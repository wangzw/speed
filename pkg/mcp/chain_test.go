package mcp_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	nethttp "net/http"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/vislake/speed/pkg/audit/journal"
	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/authntest"
	"github.com/vislake/speed/pkg/authn/gate"
	"github.com/vislake/speed/pkg/authz"
	"github.com/vislake/speed/pkg/authz/authztest"
	"github.com/vislake/speed/pkg/authz/guard"
	"github.com/vislake/speed/pkg/clock"
	"github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/core/coretest"
	sqlite "github.com/vislake/speed/pkg/db/sqlite"
	speedhttp "github.com/vislake/speed/pkg/http"
	speedlog "github.com/vislake/speed/pkg/log"
	"github.com/vislake/speed/pkg/mcp"
	"github.com/vislake/speed/pkg/tenant"
	"github.com/vislake/speed/pkg/tenant/admission"
	"github.com/vislake/speed/pkg/tenant/resolve"
)

const (
	tasksRoute  = "/api/v1/tenants/:tenant/tasks/:task"
	secretRoute = "/api/v1/tenants/:tenant/secret/:task"
	agentURL    = "/mcp/agent"
)

func waitLimit() time.Duration { return coretest.Scale(60 * time.Second) }

// tasksFragment exports two tenant-scope operations, one the permissions allow
// and one they refuse.
const tasksFragment = `{
  "openapi": "3.1.0",
  "info": {"title": "tasks", "version": "1.0.0"},
  "paths": {
    "/{tenant}/tasks/{task}": {
      "get": {
        "operationId": "tasks.get",
        "summary": "Read a task",
        "parameters": [
          {"name": "tenant", "in": "path", "required": true, "schema": {"type": "string"}},
          {"name": "task", "in": "path", "required": true, "schema": {"type": "string"}},
          {"name": "probe", "in": "query", "schema": {"type": "string"}}
        ],
        "responses": {"200": {"description": "The task", "content": {"application/json": {"schema": {"$ref": "#/components/schemas/Task"}}}}},
        "x-speed-mcp": {"servers": ["agent"], "read_only": true, "destructive": false, "idempotent": true}
      }
    },
    "/{tenant}/secret/{task}": {
      "get": {
        "operationId": "tasks.secret",
        "summary": "Read a secret task",
        "parameters": [
          {"name": "tenant", "in": "path", "required": true, "schema": {"type": "string"}},
          {"name": "task", "in": "path", "required": true, "schema": {"type": "string"}}
        ],
        "responses": {"200": {"description": "The task", "content": {"application/json": {"schema": {"$ref": "#/components/schemas/Task"}}}}},
        "x-speed-mcp": {"servers": ["agent"], "read_only": true, "destructive": false, "idempotent": true}
      }
    }
  },
  "components": {"schemas": {"Task": {"type": "object", "properties": {"id": {"type": "string"}, "tenant": {"type": "string"}}}}}
}`

var tasksSpec = speedhttp.Spec{
	Endpoint: "api",
	Prefix:   "api",
	Version:  "v1",
	Scope:    speedhttp.ScopeTenants,
	Document: []byte(tasksFragment),
}

type credentials struct {
	clock clock.Clock
}

func (credentials) Name() string { return "stub" }

func (credentials) Accepts() authn.Accepts {
	return authn.Accepts{Schemes: []string{"bearer"}}
}

func (v credentials) Verify(_ context.Context, c authn.Credential) authn.Verdict {
	var bound string
	switch c.Value {
	case "alice":
		bound = "acme"
	case "alice-globex", "bob-globex":
		bound = "globex"
	case "alice-deleted":
		bound = "gone"
	case "alice-paused":
		bound = "paused"
	case "alice-unknown":
		bound = "nowhere"
	default:
		return authn.Denied(nil)
	}
	account := authn.AccountID("alice")
	if c.Value == "bob-globex" {
		account = "bob"
	}
	authTime := time.Now()
	if v.clock != nil {
		authTime = v.clock.Now()
	}
	return authn.Authenticated(authn.Principal{
		Account:     account,
		Methods:     []authn.Method{authn.MethodPassword},
		Assurance:   authn.AssuranceSingle,
		AuthTime:    authTime,
		BoundTenant: bound,
	})
}

type rosterStub struct{ tenant.Catalog }

func (rosterStub) Get(_ context.Context, id tenant.ID) (tenant.Tenant, bool, error) {
	switch string(id) {
	case "acme", "globex":
		return tenant.Tenant{ID: id, Name: string(id), Status: tenant.StatusActive}, true, nil
	case "gone":
		return tenant.Tenant{ID: id, Name: string(id), Status: tenant.StatusDeleted}, true, nil
	case "paused":
		return tenant.Tenant{ID: id, Name: string(id), Status: tenant.StatusDisabled}, true, nil
	}
	return tenant.Tenant{}, false, nil
}

func (rosterStub) ByName(ctx context.Context, name string) (tenant.Tenant, bool, error) {
	return rosterStub{}.Get(ctx, tenant.ID(name))
}

type memberships struct{ authn.Memberships }

func (memberships) IsMember(_ context.Context, id authn.AccountID, tenantID string) (bool, error) {
	switch string(id) {
	case "alice":
		return tenantID == "acme", nil
	case "bob":
		return tenantID == "globex", nil
	}
	return false, nil
}

type names struct{}

func (names) NameOf(_ context.Context, id tenant.ID) (string, error) {
	switch string(id) {
	case "acme", "globex", "gone", "paused":
		return string(id), nil
	}
	return "", nil
}

type namedLogger struct{ logger *slog.Logger }

func (l namedLogger) Named(string) *slog.Logger   { return l.logger }
func (namedLogger) Redaction() speedlog.Redaction { return noRules{} }

type noRules struct{}

func (noRules) AddKeys(...string)                   {}
func (noRules) AddPattern(string, speedlog.Matcher) {}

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

func addressOf(t *testing.T, logs *syncBuffer, listener string) string {
	t.Helper()
	for _, line := range strings.Split(logs.String(), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var record map[string]any
		if json.Unmarshal([]byte(line), &record) != nil {
			continue
		}
		if record["msg"] == "an HTTP listener is listening" && record["listener"] == listener {
			address, _ := record["address"].(string)
			if address == "" {
				t.Fatalf("the listener %q record carries no address: %v", listener, record)
			}
			return address
		}
	}
	t.Fatalf("no listening record for %q; the log is:\n%s", listener, logs.String())
	return ""
}

func provide(reg *core.Registry, name string, token any, value any) string {
	reg.Register(core.Module{
		Name:     name,
		Provides: []core.Provision{{Token: token}},
		New:      func(context.Context, *core.Registry) (any, error) { return value, nil },
	})
	return name
}

// exportedModule is the test module: it declares the fragment and mounts its two
// operations on the api endpoint, guarded by their permissions.
func exportedModule() core.Module {
	return core.Module{
		Name:      "test.tasks",
		Resources: []any{tasksSpec},
		Init: func(_ context.Context, reg *core.Registry, _ any) error {
			router, err := core.Resolve[speedhttp.Router](reg)
			if err != nil {
				return err
			}
			guard, err := core.Resolve[authz.Gate](reg)
			if err != nil {
				return err
			}
			endpoint, err := router.Endpoint("api")
			if err != nil {
				return err
			}
			endpoint.Route(nethttp.MethodGet, tasksRoute, taskHandler)
			endpoint.Route(nethttp.MethodGet, secretRoute, taskHandler)
			guard.Require(nethttp.MethodGet, tasksRoute, authz.PermissionTenantProfileRead)
			guard.Require(nethttp.MethodGet, secretRoute, authz.PermissionTenantProfileWrite)
			return nil
		},
	}
}

func taskHandler(c *gin.Context) {
	body := map[string]any{"id": c.Param("task"), "tenant": c.Param("tenant")}
	if c.Query("probe") == "entry" {
		entry, ok := speedhttp.EntryOf(c.Request.Context())
		body["entry"] = map[string]any{
			"ok": ok, "endpoint": entry.Endpoint, "derived": entry.Derived,
		}
	}
	c.JSON(nethttp.StatusOK, body)
}

// chainSetup changes what the chain assembly takes beyond the walk-through's
// fixed modules: further modules, another mcp module, extra mcp configuration,
// and stand-ins a case holds on to.
type chainSetup struct {
	maxResultBytes int64
	modules        []core.Module
	mcpModule      *core.Module
	mcp            map[string]any
	verifier       authn.Verifier
	enforcer       *authztest.Enforcer
	catalog        *authztest.Catalog
	clock          clock.Clock
}

// assembly drives the walk-through's assembly: the real http module, the authn
// gate, tenant resolution with the header extraction, admission, the audit
// journal on SQLite and the authorization guard.
func assembly(t *testing.T, use func(t *testing.T, ctx context.Context, reg *core.Registry,
	apiAddress, mcpAddress string, logs *syncBuffer),
) {
	t.Helper()
	assemblyWithSetup(t, chainSetup{}, use)
}

// assemblyWithResultCap builds the same assembly with mcp.max-result-bytes set
// when maxResultBytes is positive.
func assemblyWithResultCap(t *testing.T, maxResultBytes int64,
	use func(t *testing.T, ctx context.Context, reg *core.Registry,
		apiAddress, mcpAddress string, logs *syncBuffer),
) {
	t.Helper()
	assemblyWithSetup(t, chainSetup{maxResultBytes: maxResultBytes}, use)
}

func assemblyWithSetup(t *testing.T, setup chainSetup,
	use func(t *testing.T, ctx context.Context, reg *core.Registry,
		apiAddress, mcpAddress string, logs *syncBuffer),
) {
	t.Helper()
	gin.SetMode(gin.ReleaseMode)

	dsn := filepath.Join(t.TempDir(), "audit.db")
	mcpConfig := map[string]any{
		"servers": map[string]any{
			"agent": map[string]any{"endpoint": "mcp", "path": agentURL},
		},
	}
	if setup.maxResultBytes > 0 {
		mcpConfig["max-result-bytes"] = setup.maxResultBytes
	}
	for key, value := range setup.mcp {
		mcpConfig[key] = value
	}
	mcpSection, err := json.Marshal(mcpConfig)
	if err != nil {
		t.Fatalf("encoding the mcp configuration section: %v", err)
	}
	body := fmt.Sprintf(`{
		"db": {"sqlite": {"dsn": %q}},
		"http": {
			"listeners": {"backend": {"address": "127.0.0.1:0"}},
			"endpoints": {
				"mcp": {"listener": "backend", "prefixes": ["/mcp"]},
				"api": {"listener": "backend", "prefixes": ["/api"]}
			}
		},
		"authn": {"gate": {"endpoints": ["mcp", "api"]}},
		"tenant": {
			"resolve": {"endpoints": ["api"], "extractor": "header"},
			"admission": {"endpoints": ["api"]}
		},
		"audit": {"journal": {"endpoints": ["api"], "requests": ["GET %s", "GET %s"]}},
		"authz": {"guard": {"endpoints": ["api"]}},
		"mcp": %s
	}`, dsn, tasksRoute, secretRoute, mcpSection)

	entry := speedhttp.Module()
	gateway := gate.Module()
	resolver := resolve.Module()
	admissionLayer := admission.Module()
	journalModule := journal.Module()
	database := sqlite.Module()
	enforcement := guard.Module()
	commands := mcp.Module()
	if setup.mcpModule != nil {
		commands = *setup.mcpModule
	}
	testModule := exportedModule()

	logs := &syncBuffer{}
	logger := slog.New(slog.NewJSONHandler(logs, nil))
	enforcer := setup.enforcer
	if enforcer == nil {
		enforcer = authztest.NewEnforcer()
		// The read permission is allowed; the write permission is refused, so the
		// secret operation is denied on both paths.
		enforcer.Answer(func(q authz.Query) bool { return q.Action == "read" })
	}
	catalog := setup.catalog
	if catalog == nil {
		catalog = authztest.NewCatalog(authz.PermissionTenantProfileRead,
			authz.PermissionTenantProfileWrite)
	}
	verifier := setup.verifier
	if verifier == nil {
		verifier = credentials{clock: setup.clock}
	}

	reader := authntest.ConfigReaderAll(t, body, database, journalModule, entry, gateway,
		resolver, admissionLayer, enforcement, commands)

	reg := core.New()
	reg.Register(config.Module())
	if setup.clock != nil {
		reg.Register(clock.Module())
		reg.Supply(setup.clock, clock.ModuleName)
	}
	reg.Register(database)
	reg.Register(journalModule)
	reg.Register(entry)
	reg.Register(gateway)
	reg.Register(resolver)
	reg.Register(admissionLayer)
	reg.Register(enforcement)
	reg.Register(commands)
	reg.Register(testModule)
	participants := []string{
		config.ModuleName, sqlite.ModuleName, journal.ModuleName, speedhttp.ModuleName,
		gate.ModuleName, resolve.ModuleName, admission.ModuleName, guard.ModuleName,
		commands.Name, "test.tasks",
	}
	for _, module := range setup.modules {
		reg.Register(module)
		participants = append(participants, module.Name)
	}
	participants = append(participants,
		provide(reg, "stand-in.credentials", (*authn.Verifier)(nil), verifier),
		provide(reg, "stand-in.roster", (*tenant.Catalog)(nil), rosterStub{}),
		provide(reg, "stand-in.memberships", (*authn.Memberships)(nil), memberships{}),
		provide(reg, "stand-in.enforcer", (*authz.Enforcer)(nil), enforcer),
		provide(reg, "stand-in.catalog", (*authz.Catalog)(nil), catalog),
		provide(reg, "stand-in.names", (*tenant.NameResolver)(nil), names{}),
		provide(reg, "stand-in.logger", (*speedlog.Logger)(nil), namedLogger{logger: logger}),
	)
	reg.Supply(reader, config.ModuleName)

	err = reg.Drive(t.Context(), core.Drive{
		Depth:        core.StageServe,
		Participants: participants,
		Action: func(ctx context.Context, reg *core.Registry) error {
			address := addressOf(t, logs, "backend")
			use(t, ctx, reg, address, address, logs)
			return nil
		},
	})
	if err != nil {
		t.Fatalf("the assembly failed: %v", err)
	}
}

type bearerTransport struct{ token string }

func (t bearerTransport) RoundTrip(r *nethttp.Request) (*nethttp.Response, error) {
	clone := r.Clone(r.Context())
	clone.Header.Set("Authorization", "Bearer "+t.token)
	return nethttp.DefaultTransport.RoundTrip(clone)
}

func session(t *testing.T, address, token string) *mcpsdk.ClientSession {
	t.Helper()
	client := mcpsdk.NewClient(&mcpsdk.Implementation{Name: "test", Version: "1"}, nil)
	attached, err := client.Connect(t.Context(), &mcpsdk.StreamableClientTransport{
		Endpoint:             "http://" + address + agentURL,
		HTTPClient:           &nethttp.Client{Transport: bearerTransport{token: token}},
		DisableStandaloneSSE: true,
	}, nil)
	if err != nil {
		t.Fatalf("connecting the SDK client: %v", err)
	}
	t.Cleanup(func() { _ = attached.Close() })
	return attached
}

type reply struct {
	status int
	body   string
}

func direct(t *testing.T, address, path, token, tenantName string) reply {
	t.Helper()
	req, err := nethttp.NewRequestWithContext(t.Context(), nethttp.MethodGet,
		"http://"+address+path, nil)
	if err != nil {
		t.Fatalf("building the direct request: %v", err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if tenantName != "" {
		req.Header.Set("X-Tenant", tenantName)
	}
	client := &nethttp.Client{Timeout: waitLimit()}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("the direct request got no response: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	payload, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("reading the direct answer: %v", err)
	}
	return reply{status: resp.StatusCode, body: string(payload)}
}

func call(t *testing.T, attached *mcpsdk.ClientSession, name string, args map[string]any,
) *mcpsdk.CallToolResult {
	t.Helper()
	result, err := attached.CallTool(t.Context(), &mcpsdk.CallToolParams{
		Name: name, Arguments: args,
	})
	if err != nil {
		t.Fatalf("calling %s: %v", name, err)
	}
	return result
}

func resultText(t *testing.T, result *mcpsdk.CallToolResult) string {
	t.Helper()
	if len(result.Content) == 0 {
		t.Fatalf("the tool result carries no content")
	}
	text, ok := result.Content[0].(*mcpsdk.TextContent)
	if !ok {
		t.Fatalf("the tool result is %T", result.Content[0])
	}
	return text.Text
}

func auditRows(t *testing.T, ctx context.Context, reg *core.Registry) []journal.Row {
	t.Helper()
	reader, err := core.Resolve[journal.Reader](reg)
	if err != nil {
		t.Fatalf("resolving the audit reader: %v", err)
	}
	rows, _, err := reader.Query(ctx, journal.Query{Limit: journal.MaxPageSize})
	if err != nil {
		t.Fatalf("reading the audit rows: %v", err)
	}
	return rows
}

func sameAuditRow(a, b journal.Row) bool {
	return a.Actor == b.Actor && a.Tenant == b.Tenant && a.Source == b.Source &&
		a.Action == b.Action && a.Object == b.Object && a.Outcome == b.Outcome &&
		a.Purpose == b.Purpose && reflect.DeepEqual(a.Detail, b.Detail)
}

// TestTheWalkThroughHolds runs the walk-through: one token through HTTP and
// through the tool gives the same answer and the same audit row, the replay
// carries the entry record, and the operation the permissions refuse gives an
// error result.
func TestTheWalkThroughHolds(t *testing.T) {
	assembly(t, func(t *testing.T, ctx context.Context, reg *core.Registry,
		apiAddress, mcpAddress string, _ *syncBuffer,
	) {
		attached := session(t, mcpAddress, "alice")

		directReply := direct(t, apiAddress, "/api/v1/tenants/acme/tasks/42", "alice", "acme")
		if directReply.status != nethttp.StatusOK {
			t.Fatalf("the direct call answered %d: %s", directReply.status, directReply.body)
		}

		result := call(t, attached, "tasks.get", map[string]any{"task": "42"})
		if result.IsError {
			t.Fatalf("the tool call is an error: %s", resultText(t, result))
		}
		if got := resultText(t, result); got != directReply.body {
			t.Errorf("the tool answered %s, and the direct call answered %s", got, directReply.body)
		}

		rows := auditRows(t, ctx, reg)
		if len(rows) < 2 {
			t.Fatalf("the audit table holds %d rows, want the direct and the replayed request", len(rows))
		}
		if !sameAuditRow(rows[0], rows[1]) {
			t.Errorf("the two requests wrote different audit rows: %+v and %+v", rows[0], rows[1])
		}
		if rows[0].Outcome != "200" || rows[0].Detail["endpoint"] != "api" {
			t.Errorf("the audit row is %+v", rows[0])
		}

		entry := call(t, attached, "tasks.get", map[string]any{"task": "42", "probe": "entry"})
		var body map[string]any
		if err := json.Unmarshal([]byte(resultText(t, entry)), &body); err != nil {
			t.Fatalf("the probe answer is not JSON: %v", err)
		}
		record, _ := body["entry"].(map[string]any)
		if record["ok"] != true || record["endpoint"] != "mcp" || record["derived"] != true {
			t.Errorf("the replay's entry record is %v, want the mcp entry point, derived", record)
		}

		deniedDirect := direct(t, apiAddress, "/api/v1/tenants/acme/secret/7", "alice", "acme")
		if deniedDirect.status != nethttp.StatusForbidden {
			t.Fatalf("the direct call to the secret operation answered %d: %s",
				deniedDirect.status, deniedDirect.body)
		}
		denied := call(t, attached, "tasks.secret", map[string]any{"task": "7"})
		if !denied.IsError {
			t.Fatal("the denied tool call is not an error")
		}
		if got := resultText(t, denied); got != deniedDirect.body {
			t.Errorf("the denied tool answered %s, and the direct call answered %s",
				got, deniedDirect.body)
		}
	})
}

// TestTheReplayCarriesAPathValueLikeADirectCall checks that a space and a
// non-ASCII character reach the handler exactly as a direct call carries them.
func TestTheReplayCarriesAPathValueLikeADirectCall(t *testing.T) {
	assembly(t, func(t *testing.T, ctx context.Context, reg *core.Registry,
		apiAddress, mcpAddress string, _ *syncBuffer,
	) {
		attached := session(t, mcpAddress, "alice")
		for _, c := range []struct{ value, escaped string }{
			{"a b", "a%20b"},
			{"任务", "%E4%BB%BB%E5%8A%A1"},
		} {
			directReply := direct(t, apiAddress, "/api/v1/tenants/acme/tasks/"+c.escaped,
				"alice", "acme")
			if directReply.status != nethttp.StatusOK {
				t.Fatalf("the direct call for %q answered %d: %s", c.value,
					directReply.status, directReply.body)
			}
			result := call(t, attached, "tasks.get", map[string]any{"task": c.value})
			if result.IsError {
				t.Fatalf("the tool call for %q is an error: %s", c.value, resultText(t, result))
			}
			if got := resultText(t, result); got != directReply.body {
				t.Errorf("the tool answered %s, and the direct call answered %s",
					got, directReply.body)
			}
		}
	})
}

// TestAPathValueWithASlashMakesNoRequest checks that a slash in a path value is
// refused before the replay reaches the endpoint.
func TestAPathValueWithASlashMakesNoRequest(t *testing.T) {
	assembly(t, func(t *testing.T, ctx context.Context, reg *core.Registry,
		apiAddress, mcpAddress string, _ *syncBuffer,
	) {
		attached := session(t, mcpAddress, "alice")
		before := len(auditRows(t, ctx, reg))
		result := call(t, attached, "tasks.get", map[string]any{"task": "a/b"})
		if !result.IsError {
			t.Fatal("the tool call with a slash is not an error")
		}
		if got := resultText(t, result); !strings.Contains(got, `"task"`) {
			t.Errorf("the refusal does not name task: %s", got)
		}
		if after := len(auditRows(t, ctx, reg)); after != before {
			t.Errorf("the refused call wrote %d audit rows", after-before)
		}
	})
}

// TestTheConfiguredResultCapStopsALongerBody checks that the configured cap
// bounds the recorded body of a call.
func TestTheConfiguredResultCapStopsALongerBody(t *testing.T) {
	assemblyWithResultCap(t, 8, func(t *testing.T, ctx context.Context, reg *core.Registry,
		apiAddress, mcpAddress string, _ *syncBuffer,
	) {
		attached := session(t, mcpAddress, "alice")
		result := call(t, attached, "tasks.get", map[string]any{"task": "42"})
		if !result.IsError {
			t.Fatal("the call past the configured cap is not an error")
		}
		if got := resultText(t, result); !strings.Contains(got,
			"exceeds the result limit of 8 bytes") {
			t.Errorf("the result does not name the configured cap: %s", got)
		}
	})
}

// TestTheBoundTenantNamesTheReplay checks that a token bound to globex replays
// into globex for an account that is a member of it.
func TestTheBoundTenantNamesTheReplay(t *testing.T) {
	assembly(t, func(t *testing.T, ctx context.Context, reg *core.Registry,
		apiAddress, mcpAddress string, _ *syncBuffer,
	) {
		attached := session(t, mcpAddress, "bob-globex")
		result := call(t, attached, "tasks.get", map[string]any{"task": "42"})
		if result.IsError {
			t.Fatalf("the tool call is an error: %s", resultText(t, result))
		}
		var body map[string]any
		if err := json.Unmarshal([]byte(resultText(t, result)), &body); err != nil {
			t.Fatalf("the answer is not JSON: %v", err)
		}
		if body["tenant"] != "globex" {
			t.Errorf("the replay entered the tenant %v, want globex", body["tenant"])
		}
	})
}

// TestABoundTenantTheAccountCannotEnter checks that a bound tenant the account
// cannot enter gives the same answer as a tenant that does not exist.
func TestABoundTenantTheAccountCannotEnter(t *testing.T) {
	assembly(t, func(t *testing.T, ctx context.Context, reg *core.Registry,
		apiAddress, mcpAddress string, _ *syncBuffer,
	) {
		attached := session(t, mcpAddress, "alice-globex")
		notMember := direct(t, apiAddress, "/api/v1/tenants/globex/tasks/42", "alice-globex", "globex")
		if notMember.status != nethttp.StatusNotFound {
			t.Fatalf("a non-member answered %d: %s", notMember.status, notMember.body)
		}
		result := call(t, attached, "tasks.get", map[string]any{"task": "42"})
		if !result.IsError {
			t.Fatal("the denied tool call is not an error")
		}
		if got := resultText(t, result); got != notMember.body {
			t.Errorf("the tool answered %s, and the direct call answered %s", got, notMember.body)
		}

		// A bound tenant that differs from the request's tenant is the same 404
		// the resolution layer gives a tenant that does not exist.
		mismatch := direct(t, apiAddress, "/api/v1/tenants/globex/tasks/42", "alice", "globex")
		missing := direct(t, apiAddress, "/api/v1/tenants/nowhere/tasks/42", "alice", "nowhere")
		if mismatch.status != nethttp.StatusNotFound || missing.status != nethttp.StatusNotFound {
			t.Fatalf("the bound mismatch answered %d and the missing tenant %d",
				mismatch.status, missing.status)
		}
		if mismatch.body != missing.body {
			t.Errorf("the bound mismatch answered %s, and the missing tenant answered %s",
				mismatch.body, missing.body)
		}
	})
}

// logRecords decodes the JSON log lines the assembly wrote.
func logRecords(t *testing.T, logs *syncBuffer) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, line := range strings.Split(logs.String(), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var record map[string]any
		if json.Unmarshal([]byte(line), &record) != nil {
			continue
		}
		out = append(out, record)
	}
	return out
}

// TestTheDeletedBoundTenantIsRefusedBeforeTheReplay checks that a token bound
// to a deleted tenant answers the same refusal as one bound to an unknown
// tenant, and that the deleted tenant's call makes no replay.
func TestTheDeletedBoundTenantIsRefusedBeforeTheReplay(t *testing.T) {
	assembly(t, func(t *testing.T, ctx context.Context, reg *core.Registry,
		apiAddress, mcpAddress string, logs *syncBuffer,
	) {
		deleted := call(t, session(t, mcpAddress, "alice-deleted"), "tasks.get",
			map[string]any{"task": "42"})
		if !deleted.IsError {
			t.Fatalf("the deleted bound tenant call is not an error: %s", resultText(t, deleted))
		}
		unknown := call(t, session(t, mcpAddress, "alice-unknown"), "tasks.get",
			map[string]any{"task": "42"})
		if !unknown.IsError {
			t.Fatalf("the unknown bound tenant call is not an error: %s", resultText(t, unknown))
		}
		if got, want := resultText(t, deleted), resultText(t, unknown); got != want {
			t.Errorf("the deleted bound tenant answered %q, and the unknown one answered %q",
				got, want)
		}
		for _, record := range logRecords(t, logs) {
			if record["msg"] == "tenant: tenant.resolve: request refused" {
				t.Errorf("the deleted tenant's call reached the target endpoint and was refused "+
					"there: %v", record)
			}
		}
	})
}

// TestADisabledBoundTenantStillReplays checks that a disabled bound tenant
// takes the replay path and answers the target endpoint's 404, equal to a
// direct call's body.
func TestADisabledBoundTenantStillReplays(t *testing.T) {
	assembly(t, func(t *testing.T, ctx context.Context, reg *core.Registry,
		apiAddress, mcpAddress string, logs *syncBuffer,
	) {
		directReply := direct(t, apiAddress, "/api/v1/tenants/paused/tasks/42",
			"alice-paused", "paused")
		if directReply.status != nethttp.StatusNotFound {
			t.Fatalf("the direct call answered %d: %s", directReply.status, directReply.body)
		}
		result := call(t, session(t, mcpAddress, "alice-paused"), "tasks.get",
			map[string]any{"task": "42"})
		if !result.IsError {
			t.Fatal("the disabled bound tenant call is not an error")
		}
		if got := resultText(t, result); got != directReply.body {
			t.Errorf("the tool answered %s, and the direct call answered %s", got, directReply.body)
		}
		var replayed bool
		for _, record := range logRecords(t, logs) {
			if record["msg"] == "tenant: tenant.resolve: request refused" &&
				record["path"] == "/api/v1/tenants/paused/tasks/42" {
				replayed = true
			}
		}
		if !replayed {
			t.Error("the disabled tenant's call did not reach the target endpoint's resolution " +
				"layer")
		}
	})
}
