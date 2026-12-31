package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/vislake/speed/pkg/authn/authntest"
	"github.com/vislake/speed/pkg/authz"
	"github.com/vislake/speed/pkg/credential"
	speedhttp "github.com/vislake/speed/pkg/http"
	"github.com/vislake/speed/pkg/tenant"
	"github.com/vislake/speed/pkg/tenant/pathguard"
)

const (
	tenantBase = "/api/v1/tenants/" + rigTenant + "/credentials"
	selfBase   = "/api/v1/credentials"

	secretMarker = "s3cr3t-field-value-4711"
)

type ginEndpoint struct{ engine *gin.Engine }

func (e ginEndpoint) Route(method, path string, handlers ...gin.HandlerFunc) {
	e.engine.Handle(method, path, handlers...)
}

func (ginEndpoint) Use(speedhttp.Middleware) {}

func (ginEndpoint) Accepting() bool { return true }

type ginRouter struct{ endpoint ginEndpoint }

func (r ginRouter) Endpoint(string) (speedhttp.Endpoint, error) { return r.endpoint, nil }

func (ginRouter) Endpoints() []string { return []string{"api"} }

type rigCredentials struct {
	*stubCredentials
	mu     sync.Mutex
	stored []credential.Credential
	refuse map[string]error
	inUse  bool
}

func (c *rigCredentials) refusal(op string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.refuse[op]
}

func (c *rigCredentials) Create(_ context.Context, s credential.Spec) (credential.Credential, error) {
	if err := c.note(credentialCall{op: "Create", id: s.ID, spec: s}); err != nil {
		return credential.Credential{}, err
	}
	if err := c.refusal("Create"); err != nil {
		return credential.Credential{}, err
	}
	created := credential.Credential{
		ID: s.ID, Name: s.Name, Description: s.Description, Owner: s.Owner, Kind: s.Kind,
		Form: credential.FormValue, State: credential.StateValid, Unattended: s.Unattended, CreatedBy: s.CreatedBy,
	}
	c.mu.Lock()
	c.stored = append(c.stored, created)
	c.mu.Unlock()
	return created, nil
}

func (c *rigCredentials) Replace(ctx context.Context, id string, fields map[string][]byte) (credential.Credential, error) {
	if err := c.refusal("Replace"); err != nil {
		return credential.Credential{}, err
	}
	return c.stubCredentials.Replace(ctx, id, fields)
}

func (c *rigCredentials) Update(ctx context.Context, id string, p credential.Patch) (credential.Credential, error) {
	if err := c.refusal("Update"); err != nil {
		return credential.Credential{}, err
	}
	return c.stubCredentials.Update(ctx, id, p)
}

func (c *rigCredentials) Disable(ctx context.Context, id string) error {
	if err := c.refusal("Disable"); err != nil {
		return err
	}
	return c.stubCredentials.Disable(ctx, id)
}

func (c *rigCredentials) Enable(ctx context.Context, id string) error {
	if err := c.refusal("Enable"); err != nil {
		return err
	}
	return c.stubCredentials.Enable(ctx, id)
}

func (c *rigCredentials) Delete(ctx context.Context, id string, o credential.DeleteOptions) error {
	if err := c.refusal("Delete"); err != nil {
		return err
	}
	if c.inUse && !o.Force {
		_ = c.note(credentialCall{op: "Delete", id: id, opts: o})
		return credential.ErrInUse
	}
	return c.stubCredentials.Delete(ctx, id, o)
}

func (c *rigCredentials) Get(ctx context.Context, id string) (credential.Credential, error) {
	if err := c.refusal("Get"); err != nil {
		return credential.Credential{}, err
	}
	return c.stubCredentials.Get(ctx, id)
}

func (c *rigCredentials) List(ctx context.Context, q credential.ListQuery) ([]credential.Credential, error) {
	if err := c.refusal("List"); err != nil {
		return nil, err
	}
	return c.stubCredentials.List(ctx, q)
}

func (c *rigCredentials) Holders(ctx context.Context, id string) ([]credential.Holder, error) {
	if err := c.refusal("Holders"); err != nil {
		return nil, err
	}
	return c.stubCredentials.Holders(ctx, id)
}

func (c *rigCredentials) Kinds(ctx context.Context) ([]credential.KindInfo, error) {
	if err := c.refusal("Kinds"); err != nil {
		return nil, err
	}
	return c.stubCredentials.Kinds(ctx)
}

func (c *rigCredentials) created() []credential.Credential {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.stored)
}

type routeRig struct {
	*accessRig
	store  *rigCredentials
	engine *gin.Engine
}

func newRouteRig(t *testing.T) *routeRig {
	t.Helper()
	return newRouteRigGuarded(t, stubRouteGuard{})
}

func newRouteRigGuarded(t *testing.T, routeGuard speedhttp.TenantAdminRouteGuard) *routeRig {
	t.Helper()
	r := &routeRig{accessRig: newAccessRig(t)}
	r.store = &rigCredentials{stubCredentials: r.credentials, refuse: map[string]error{}}
	r.p.credentials = r.store
	r.p.routeGuard = routeGuard
	gin.SetMode(gin.TestMode)
	r.engine = gin.New()
	if err := r.p.mount(ginRouter{endpoint: ginEndpoint{engine: r.engine}}); err != nil {
		t.Fatalf("mounting the routes: %v", err)
	}
	return r
}

func (r *routeRig) call(ctx context.Context, method, target string, body any) *httptest.ResponseRecorder {
	r.t.Helper()
	var reader io.Reader
	switch b := body.(type) {
	case nil:
	case string:
		reader = strings.NewReader(b)
	default:
		raw, err := json.Marshal(b)
		if err != nil {
			r.t.Fatalf("encoding the request body: %v", err)
		}
		reader = bytes.NewReader(raw)
	}
	req := httptest.NewRequestWithContext(ctx, method, target, reader)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	r.engine.ServeHTTP(w, req)
	return w
}

type groupFixture struct {
	g    group
	name string
	base string
	own  credential.Owner
}

var groupFixtures = []groupFixture{
	{tenantGroup, "the tenant group", tenantBase, credential.Owner{}},
	{selfGroup, "the self-service group", selfBase, credential.Owner{User: string(memberAccount)}},
}

func (fx groupFixture) credential() credential.Credential {
	return credential.Credential{
		ID: "c1", Name: "deploy key", Owner: fx.own, Kind: "static", Form: credential.FormValue,
		State: credential.StateValid, Unattended: true,
	}
}

func (r *routeRig) prime(fx groupFixture) {
	own := fx.credential()
	r.credentials.result = own
	r.credentials.list = []credential.Credential{own}
	r.credentials.holders = []credential.Holder{{Kind: "vm", ID: "v1"}}
	r.credentials.kinds = []credential.KindInfo{{Name: "static", Form: credential.FormValue, FreeForm: true}}
	r.authorizer.providers = []string{"github"}
}

type routeSpec struct {
	name   string
	method string
	suffix string
	body   any
	status int
	op     string
	action string
	named  bool
}

func createBody() map[string]any {
	return map[string]any{"name": "ci token", "kind": "static", "fields": map[string]string{"token": secretMarker}}
}

var routeSpecs = []routeSpec{
	{"list", http.MethodGet, "", nil, http.StatusOK, "List", "", false},
	{"kinds", http.MethodGet, "/kinds", nil, http.StatusOK, "Kinds", "", false},
	{"get", http.MethodGet, "/c1", nil, http.StatusOK, "Get", "", true},
	{"holders", http.MethodGet, "/c1/holders", nil, http.StatusOK, "Holders", "", true},
	{"create", http.MethodPost, "", createBody(), http.StatusCreated, "Create", actionCreate, false},
	{
		"replace", http.MethodPut, "/c1/secret",
		map[string]any{"fields": map[string]string{"token": secretMarker}},
		http.StatusOK, "Replace", actionReplace, true,
	},
	{"update", http.MethodPatch, "/c1", map[string]any{"name": "renamed"}, http.StatusOK, "Update", actionUpdate, true},
	{"disable", http.MethodPost, "/c1/disable", nil, http.StatusNoContent, "Disable", actionDisable, true},
	{"enable", http.MethodPost, "/c1/enable", nil, http.StatusNoContent, "Enable", actionEnable, true},
	{"delete", http.MethodDelete, "/c1", nil, http.StatusNoContent, "Delete", actionDelete, true},
}

func (s routeSpec) write() bool { return s.method != http.MethodGet }

func coreOps(calls []credentialCall) []string {
	ops := make([]string, len(calls))
	for i, call := range calls {
		ops[i] = call.op
	}
	return ops
}

// TestCredentialRoutes checks that each route of each group answers its success status through its core operation, auditing exactly its writes and asking the guard only in the tenant group.
func TestCredentialRoutes(t *testing.T) {
	for _, fx := range groupFixtures {
		for _, spec := range routeSpecs {
			t.Run(fx.name+" "+spec.name, func(t *testing.T) {
				r := newRouteRig(t)
				r.prime(fx)
				w := r.call(r.as(), spec.method, fx.base+spec.suffix, spec.body)
				if w.Code != spec.status {
					t.Fatalf("%s %s%s answered %d, want %d: %s", spec.method, fx.base, spec.suffix, w.Code, spec.status, w.Body.String())
				}
				if ops := coreOps(r.credentials.recorded()); !slices.Contains(ops, spec.op) {
					t.Errorf("the core was called for %v, want %s among them", ops, spec.op)
				}

				switch {
				case spec.status == http.StatusNoContent:
					if w.Body.Len() != 0 {
						t.Errorf("the %d answer carries the body %q", spec.status, w.Body.String())
					}
				case spec.name == "list":
					wantMember(t, w, "credentials", 1)
				case spec.name == "kinds":
					wantMember(t, w, "kinds", 1)
				case spec.name == "holders":
					wantMember(t, w, "holders", 1)
				default:
					var view CredentialAdminCredentialView
					if err := json.Unmarshal(w.Body.Bytes(), &view); err != nil || view.ID == "" {
						t.Errorf("the answer %q is not a credential view: %v", w.Body.String(), err)
					}
				}

				rows := r.audit.entries()
				switch {
				case spec.write() && (len(rows) != 1 || rows[0].Action != spec.action):
					t.Errorf("audit rows = %+v, want the one %s row", rows, spec.action)
				case !spec.write() && len(rows) != 0:
					t.Errorf("a read wrote the audit rows %+v", rows)
				}

				asked, domains := r.guard.decisions()
				if fx.g == selfGroup {
					if len(asked) != 0 {
						t.Errorf("the guard was asked %v on a self-service route, want never", asked)
					}
					return
				}
				want := PermissionRead
				if spec.write() {
					want = PermissionManage
				}
				if !slices.Equal(asked, []authz.Permission{want}) || !slices.Equal(domains, []authz.Domain{rigTenant}) {
					t.Errorf("the guard was asked %v in %v, want %s in %s", asked, domains, want, rigTenant)
				}
			})
		}
	}
}

func wantMember(t *testing.T, w *httptest.ResponseRecorder, name string, n int) {
	t.Helper()
	var body map[string][]json.RawMessage
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("the answer %q is not a JSON object of lists: %v", w.Body.String(), err)
	}
	if len(body[name]) != n {
		t.Errorf("the answer %q carries %d %s, want %d", w.Body.String(), len(body[name]), name, n)
	}
}

// TestGroupsDoNotSeeEachOthersCredentials checks that a group lists and reaches only its own credentials, answering any other the not-found 404 before a write.
func TestGroupsDoNotSeeEachOthersCredentials(t *testing.T) {
	tenantOwned := credential.Credential{ID: "t1", Owner: credential.Owner{}}
	mine := credential.Credential{ID: "u1", Owner: credential.Owner{User: string(memberAccount)}}
	others := credential.Credential{ID: "u2", Owner: credential.Owner{User: string(otherAccount)}}

	t.Run("a list shows only the group's own credentials", func(t *testing.T) {
		for _, fx := range groupFixtures {
			r := newRouteRig(t)
			r.credentials.list = []credential.Credential{tenantOwned, mine, others}
			w := r.call(r.as(), http.MethodGet, fx.base, nil)
			var body struct {
				Credentials []CredentialAdminCredentialView `json:"credentials"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || w.Code != http.StatusOK {
				t.Fatalf("%s: list answered %d %q: %v", fx.name, w.Code, w.Body.String(), err)
			}
			want := "t1"
			if fx.g == selfGroup {
				want = "u1"
			}
			if len(body.Credentials) != 1 || body.Credentials[0].ID != want {
				t.Errorf("%s lists %+v, want only %s", fx.name, body.Credentials, want)
			}
			queries := r.credentials.recorded()
			if len(queries) != 1 || queries[0].query.Owner == nil || *queries[0].query.Owner != fx.own {
				t.Errorf("%s asked the core for %+v, want the group's owner %+v", fx.name, queries, fx.own)
			}
		}
	})

	foreign := map[groupFixture][]credential.Credential{
		groupFixtures[0]: {mine, others},
		groupFixtures[1]: {tenantOwned, others},
	}
	for _, fx := range groupFixtures {
		for _, spec := range routeSpecs {
			if !spec.named {
				continue
			}
			for _, outside := range foreign[fx] {
				t.Run(fx.name+" "+spec.name+" "+outside.ID, func(t *testing.T) {
					r := newRouteRig(t)
					r.credentials.result = outside
					w := r.call(r.as(), spec.method, fx.base+spec.suffix, spec.body)
					if w.Code != http.StatusNotFound || problemType(t, w) != typeNotFound {
						t.Fatalf("answered %d %s, want the not-found 404", w.Code, w.Body.String())
					}
					for _, op := range coreOps(r.credentials.recorded()) {
						if op != "Get" {
							t.Errorf("the core was called for %s, want only the scope read", op)
						}
					}
					if rows := r.audit.entries(); len(rows) != 0 {
						t.Errorf("audit rows = %+v, want none", rows)
					}
				})
			}
		}
	}
}

type namedRoster struct {
	tenant.Catalog
	byName map[string]tenant.Tenant
}

func (n namedRoster) ByName(_ context.Context, name string) (tenant.Tenant, bool, error) {
	found, ok := n.byName[name]
	return found, ok, nil
}

// TestPlatformDomainTenantIs404 checks that the tenant group answers the platform domain and another tenant with the tenant guard's bare 404 before anything else runs.
func TestPlatformDomainTenantIs404(t *testing.T) {
	roster := namedRoster{byName: map[string]tenant.Tenant{
		rigTenant:  {ID: rigTenant, Name: rigTenant},
		"beta":     {ID: "beta", Name: "beta"},
		"platform": {ID: tenant.ID(authz.PlatformDomain), Name: "platform"},
	}}
	platform := enterTenant(t, tenant.ID(authz.PlatformDomain))

	cases := []struct {
		name string
		ctx  func(r *routeRig) context.Context
		path string
	}{
		{
			"the platform domain", func(*routeRig) context.Context { return authntest.Context(t, platform) },
			"/api/v1/tenants/platform/credentials",
		},
		{
			"another tenant than the resolved one", func(r *routeRig) context.Context { return r.as() },
			"/api/v1/tenants/beta/credentials",
		},
		{
			"a tenant the roster does not know", func(r *routeRig) context.Context { return r.as() },
			"/api/v1/tenants/nowhere/credentials",
		},
	}
	for _, tc := range cases {
		for _, spec := range []routeSpec{routeSpecs[0], routeSpecs[4]} {
			t.Run(tc.name+" "+spec.name, func(t *testing.T) {
				r := newRouteRigGuarded(t, pathguard.NewTenantAdmin(roster))
				w := r.call(tc.ctx(r), spec.method, tc.path, spec.body)
				if w.Code != http.StatusNotFound || problemType(t, w) == typeNotFound {
					t.Fatalf("answered %d %s, want the bare 404 of the tenant guard", w.Code, w.Body.String())
				}
				if asked, _ := r.guard.decisions(); len(asked) != 0 {
					t.Errorf("the permission guard was asked %v", asked)
				}
				if calls, rows := r.credentials.recorded(), r.audit.entries(); len(calls) != 0 || len(rows) != 0 {
					t.Errorf("the core saw %v and the audit %+v, want neither", calls, rows)
				}
			})
		}
	}

	t.Run("the resolved tenant passes", func(t *testing.T) {
		r := newRouteRigGuarded(t, pathguard.NewTenantAdmin(roster))
		if w := r.call(r.as(), http.MethodGet, tenantBase, nil); w.Code != http.StatusOK {
			t.Fatalf("the resolved tenant answered %d %s, want 200", w.Code, w.Body.String())
		}
	})
}

type countingGuard struct {
	mu      sync.Mutex
	wrapped int
}

func (g *countingGuard) GuardTenantAdmin(next gin.HandlerFunc) gin.HandlerFunc {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.wrapped++
	return next
}

type openGate struct {
	authz.Gate
	opened []mountedRoute
}

func (g *openGate) Open(method, path string) { g.opened = append(g.opened, mountedRoute{method, path}) }

// TestEveryRouteIsMountedGuardedAndDeclaredOpen checks that both groups mount their fifteen routes on every endpoint, only the tenant group passes the route guard, and the gate is told all thirty are open.
func TestEveryRouteIsMountedGuardedAndDeclaredOpen(t *testing.T) {
	rig := newProductRig()
	counting := &countingGuard{}
	gate := &openGate{}
	rig.p.routeGuard = counting
	rig.p.gate = gate
	rig.p.cfg = resolved{endpoints: []string{"api", "internal"}}
	router := newStubRouter("api", "internal")
	if err := rig.p.mount(router); err != nil {
		t.Fatalf("mounting: %v", err)
	}
	rig.p.declareOpen()

	if counting.wrapped != 30 {
		t.Errorf("the tenant administration guard wrapped %d handlers, want 30: fifteen routes on each of two endpoints", counting.wrapped)
	}
	for _, name := range []string{"api", "internal"} {
		var paths []string
		for _, route := range router.endpoints[name].registered() {
			paths = append(paths, route.method+" "+route.path)
		}
		if len(paths) != 30 {
			t.Errorf("endpoint %s carries %d routes %v, want 30", name, len(paths), paths)
		}
		for _, route := range router.endpoints[name].registered() {
			if !strings.HasPrefix(route.path, "/api/v1/tenants/:tenant/credentials") && !strings.HasPrefix(route.path, selfBase) {
				t.Errorf("endpoint %s carries %s, which is in neither group", name, route.path)
			}
		}
	}
	if len(gate.opened) != 30 {
		t.Fatalf("the gate was told %d routes are open, want 30: %v", len(gate.opened), gate.opened)
	}
	api := router.endpoints["api"].registered()
	for _, open := range gate.opened {
		if !slices.Contains(api, open) {
			t.Errorf("the gate opened %v, which the endpoint does not carry", open)
		}
	}
}

// TestNoOperationExportedAsTool checks that no declared operation exports an MCP tool.
func TestNoOperationExportedAsTool(t *testing.T) {
	for _, set := range []speedhttp.Operations{tenantOperations, selfOperations} {
		if len(set) != 15 {
			t.Errorf("an operation set holds %d operations, want 15", len(set))
		}
		for _, declared := range set {
			if d := declared.Descriptor(); d.Tool != nil {
				t.Errorf("the operation %s exports the tool %+v", d.ID, d.Tool)
			}
		}
	}
}
