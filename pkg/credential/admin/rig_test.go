package admin

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/vislake/speed/pkg/audit"
	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/authntest"
	"github.com/vislake/speed/pkg/authz"
	"github.com/vislake/speed/pkg/authz/guard"
	"github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/credential"
	speedhttp "github.com/vislake/speed/pkg/http"
	"github.com/vislake/speed/pkg/log"
	"github.com/vislake/speed/pkg/tenant"
)

var (
	_ credential.Credentials          = (*stubCredentials)(nil)
	_ credential.Authorizer           = (*stubAuthorizer)(nil)
	_ guard.Guard                     = (*stubGuard)(nil)
	_ authn.SignupVerification        = (*stubVerification)(nil)
	_ authn.ScopeGuard                = (*stubScope)(nil)
	_ authn.Memberships               = (*stubMemberships)(nil)
	_ tenant.EndpointTenancy          = (*stubTenancy)(nil)
	_ audit.Audit                     = (*recordingAudit)(nil)
	_ speedhttp.Router                = (*stubRouter)(nil)
	_ speedhttp.Endpoint              = (*stubEndpoint)(nil)
	_ speedhttp.TenantAdminRouteGuard = (*stubRouteGuard)(nil)
)

type credentialCall struct {
	op     string
	id     string
	spec   credential.Spec
	fields map[string][]byte
	patch  credential.Patch
	query  credential.ListQuery
	opts   credential.DeleteOptions
}

// stubCredentials records every call and answers with the result and the
// error a case sets.
type stubCredentials struct {
	mu      sync.Mutex
	calls   []credentialCall
	err     error
	result  credential.Credential
	list    []credential.Credential
	holders []credential.Holder
	kinds   []credential.KindInfo
	onCall  func(op string)
}

func (s *stubCredentials) note(call credentialCall) error {
	s.mu.Lock()
	s.calls = append(s.calls, call)
	err, hook := s.err, s.onCall
	s.mu.Unlock()
	if hook != nil {
		hook(call.op)
	}
	return err
}

func (s *stubCredentials) recorded() []credentialCall {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]credentialCall(nil), s.calls...)
}

func (s *stubCredentials) fail(err error) { s.mu.Lock(); s.err = err; s.mu.Unlock() }

func (s *stubCredentials) answerWith() credential.Credential {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.result
}

func (s *stubCredentials) Create(_ context.Context, spec credential.Spec) (credential.Credential, error) {
	if err := s.note(credentialCall{op: "Create", id: spec.ID, spec: spec}); err != nil {
		return credential.Credential{}, err
	}
	return s.answerWith(), nil
}

func (s *stubCredentials) Replace(_ context.Context, id string, fields map[string][]byte) (credential.Credential, error) {
	if err := s.note(credentialCall{op: "Replace", id: id, fields: fields}); err != nil {
		return credential.Credential{}, err
	}
	return s.answerWith(), nil
}

func (s *stubCredentials) Update(_ context.Context, id string, p credential.Patch) (credential.Credential, error) {
	if err := s.note(credentialCall{op: "Update", id: id, patch: p}); err != nil {
		return credential.Credential{}, err
	}
	return s.answerWith(), nil
}

func (s *stubCredentials) Disable(_ context.Context, id string) error {
	return s.note(credentialCall{op: "Disable", id: id})
}

func (s *stubCredentials) Enable(_ context.Context, id string) error {
	return s.note(credentialCall{op: "Enable", id: id})
}

func (s *stubCredentials) Get(_ context.Context, id string) (credential.Credential, error) {
	if err := s.note(credentialCall{op: "Get", id: id}); err != nil {
		return credential.Credential{}, err
	}
	return s.answerWith(), nil
}

func (s *stubCredentials) List(_ context.Context, q credential.ListQuery) ([]credential.Credential, error) {
	if err := s.note(credentialCall{op: "List", query: q}); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]credential.Credential(nil), s.list...), nil
}

func (s *stubCredentials) Holders(_ context.Context, id string) ([]credential.Holder, error) {
	if err := s.note(credentialCall{op: "Holders", id: id}); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]credential.Holder(nil), s.holders...), nil
}

func (s *stubCredentials) Delete(_ context.Context, id string, o credential.DeleteOptions) error {
	return s.note(credentialCall{op: "Delete", id: id, opts: o})
}

func (s *stubCredentials) Kinds(context.Context) ([]credential.KindInfo, error) {
	if err := s.note(credentialCall{op: "Kinds"}); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]credential.KindInfo(nil), s.kinds...), nil
}

type authorizerCall struct {
	op      string
	id      string
	request credential.AuthRequest
	owner   credential.Owner
	state   string
	code    string
}

// stubAuthorizer records every call and answers with the session, the
// credential and the error a case sets.
type stubAuthorizer struct {
	mu        sync.Mutex
	calls     []authorizerCall
	err       error
	session   credential.AuthSession
	result    credential.Credential
	providers []string
}

func (s *stubAuthorizer) note(call authorizerCall) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, call)
	return s.err
}

func (s *stubAuthorizer) recorded() []authorizerCall {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]authorizerCall(nil), s.calls...)
}

func (s *stubAuthorizer) sessionNow() credential.AuthSession {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.session
}

func (s *stubAuthorizer) Begin(_ context.Context, r credential.AuthRequest) (credential.AuthSession, error) {
	if err := s.note(authorizerCall{op: "Begin", request: r}); err != nil {
		return credential.AuthSession{}, err
	}
	return s.sessionNow(), nil
}

func (s *stubAuthorizer) Complete(_ context.Context, owner credential.Owner, state, code string) (credential.Credential, error) {
	if err := s.note(authorizerCall{op: "Complete", owner: owner, state: state, code: code}); err != nil {
		return credential.Credential{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.result, nil
}

func (s *stubAuthorizer) Poll(_ context.Context, id string) (credential.AuthSession, error) {
	if err := s.note(authorizerCall{op: "Poll", id: id}); err != nil {
		return credential.AuthSession{}, err
	}
	return s.sessionNow(), nil
}

func (s *stubAuthorizer) Session(_ context.Context, id string) (credential.AuthSession, error) {
	if err := s.note(authorizerCall{op: "Session", id: id}); err != nil {
		return credential.AuthSession{}, err
	}
	return s.sessionNow(), nil
}

func (s *stubAuthorizer) Cancel(_ context.Context, id string) error {
	return s.note(authorizerCall{op: "Cancel", id: id})
}

func (s *stubAuthorizer) Providers(context.Context) ([]string, error) {
	if err := s.note(authorizerCall{op: "Providers"}); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.providers...), nil
}

type stubGuard struct {
	mu      sync.Mutex
	allow   bool
	err     error
	asked   []authz.Permission
	domains []authz.Domain
}

func (g *stubGuard) note(p authz.Permission, domain authz.Domain) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.asked = append(g.asked, p)
	g.domains = append(g.domains, domain)
}

func (g *stubGuard) verdict() (bool, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.allow, g.err
}

func (g *stubGuard) Allowed(_ *gin.Context, perm authz.Permission) (bool, error) {
	g.note(perm, "")
	return g.verdict()
}

func (g *stubGuard) refuse(c *gin.Context) bool {
	allow, err := g.verdict()
	switch {
	case err != nil:
		speedhttp.Fail(c, speedhttp.Problem{Status: 503})
		return false
	case !allow:
		speedhttp.Fail(c, speedhttp.Problem{Status: 403})
		return false
	}
	return true
}

func (g *stubGuard) RequirePermission(c *gin.Context, perm authz.Permission) bool {
	g.note(perm, "")
	return g.refuse(c)
}

func (g *stubGuard) RequirePermissionIn(c *gin.Context, perm authz.Permission, domain authz.Domain) bool {
	g.note(perm, domain)
	return g.refuse(c)
}

type stubVerification struct {
	mu    sync.Mutex
	state authn.SignupState
	err   error
	reads int
}

func (v *stubVerification) SignupStateOf(context.Context, authn.AccountID) (authn.SignupStatus, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.reads++
	return authn.SignupStatus{State: v.state}, v.err
}

func (v *stubVerification) PendingAccountByContact(context.Context, string, string) (string, bool, error) {
	return "", false, errors.New("credential.admin: the pending-contact read is not part of this surface")
}

// stubScope covers the endpoints named in covered.
type stubScope struct{ covered map[string]bool }

func (s *stubScope) Covers(endpoint string) bool { return s.covered[endpoint] }

// stubTenancy resolves a tenant on the endpoints named in resolving.
type stubTenancy struct{ resolving map[string]bool }

func (s *stubTenancy) ResolvesTenant(endpoint string) bool { return s.resolving[endpoint] }

type membershipQuestion struct {
	tenant  string
	account authn.AccountID
}

type stubMemberships struct {
	mu        sync.Mutex
	member    authn.Membership
	present   bool
	err       error
	questions []membershipQuestion
}

func (m *stubMemberships) IsMember(context.Context, authn.AccountID, string) (bool, error) {
	return m.present, m.err
}

func (m *stubMemberships) Membership(_ context.Context, tenantID string, id authn.AccountID) (authn.Membership, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.questions = append(m.questions, membershipQuestion{tenant: tenantID, account: id})
	return m.member, m.present, m.err
}

func (m *stubMemberships) Tenants(context.Context, authn.AccountID) ([]authn.Membership, error) {
	return nil, errors.New("credential.admin: the tenant listing is not part of this surface")
}

func (m *stubMemberships) Members(context.Context, string, authn.MemberQuery) ([]authn.Membership, error) {
	return nil, errors.New("credential.admin: the member listing is not part of this surface")
}

func (m *stubMemberships) Put(context.Context, authn.Membership) error {
	return errors.New("credential.admin: membership writes are not part of this surface")
}

func (m *stubMemberships) PutJoining(context.Context, authn.Membership, bool) (bool, error) {
	return false, errors.New("credential.admin: membership writes are not part of this surface")
}

func (m *stubMemberships) Remove(context.Context, authn.AccountID, string) error {
	return errors.New("credential.admin: membership writes are not part of this surface")
}

type recordingAudit struct {
	mu   sync.Mutex
	rows []audit.Entry
	err  error
}

func (a *recordingAudit) Record(_ context.Context, e audit.Entry) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.err != nil {
		return a.err
	}
	a.rows = append(a.rows, e)
	return nil
}

func (a *recordingAudit) entries() []audit.Entry {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]audit.Entry(nil), a.rows...)
}

func (a *recordingAudit) fail(err error) { a.mu.Lock(); a.err = err; a.mu.Unlock() }

type mountedRoute struct{ method, path string }

type stubEndpoint struct {
	mu     sync.Mutex
	routes []mountedRoute
}

func (e *stubEndpoint) Route(method, path string, _ ...gin.HandlerFunc) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.routes = append(e.routes, mountedRoute{method, path})
}

func (e *stubEndpoint) Use(speedhttp.Middleware) {}

func (e *stubEndpoint) Accepting() bool { return true }

func (e *stubEndpoint) registered() []mountedRoute {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]mountedRoute(nil), e.routes...)
}

type stubRouter struct {
	endpoints map[string]*stubEndpoint
	order     []string
}

func newStubRouter(names ...string) *stubRouter {
	r := &stubRouter{endpoints: make(map[string]*stubEndpoint, len(names)), order: names}
	for _, name := range names {
		r.endpoints[name] = &stubEndpoint{}
	}
	return r
}

func (r *stubRouter) Endpoint(name string) (speedhttp.Endpoint, error) {
	endpoint, ok := r.endpoints[name]
	if !ok {
		return nil, fmt.Errorf("the entry point declares no endpoint %q", name)
	}
	return endpoint, nil
}

func (r *stubRouter) Endpoints() []string { return append([]string(nil), r.order...) }

// routesOnAny reports every route any endpoint of the router carries.
func (r *stubRouter) routesOnAny() []mountedRoute {
	var all []mountedRoute
	for _, name := range r.order {
		all = append(all, r.endpoints[name].registered()...)
	}
	return all
}

type stubRouteGuard struct{}

func (stubRouteGuard) GuardTenantAdmin(next gin.HandlerFunc) gin.HandlerFunc { return next }

type loggerStub struct{ logger *slog.Logger }

func (l loggerStub) Named(string) *slog.Logger { return l.logger }
func (loggerStub) Redaction() log.Redaction    { return noRules{} }

type noRules struct{}

func (noRules) AddKeys(...string)              {}
func (noRules) AddPattern(string, log.Matcher) {}

type logBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *logBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *logBuffer) logger() *slog.Logger {
	return slog.New(slog.NewTextHandler(b, &slog.HandlerOptions{Level: slog.LevelDebug}))
}

func (b *logBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func standIn(name string, instance any, tokens ...core.Token) core.Module {
	provides := make([]core.Provision, len(tokens))
	for i, tk := range tokens {
		provides[i] = core.Provision{Token: tk, Exclusive: true}
	}
	return core.Module{
		Name:     name,
		Provides: provides,
		New:      func(context.Context, *core.Registry) (any, error) { return instance, nil },
	}
}

const endpointsBody = `{"credential": {"admin": {"endpoints": ["api"]}}}`

// productRig is a product built over the stubs with no registry, for the
// cases that exercise what the product does once built.
type productRig struct {
	p           *product
	credentials *stubCredentials
	authorizer  *stubAuthorizer
	guard       *stubGuard
	audit       *recordingAudit
	logs        *logBuffer
}

func newProductRig() *productRig {
	logs := &logBuffer{}
	r := &productRig{
		credentials: &stubCredentials{},
		authorizer:  &stubAuthorizer{},
		guard:       &stubGuard{allow: true},
		audit:       &recordingAudit{},
		logs:        logs,
	}
	r.p = &product{
		credentials:  r.credentials,
		authorizer:   r.authorizer,
		guard:        r.guard,
		verification: &stubVerification{},
		scope:        &stubScope{covered: map[string]bool{"api": true}},
		memberships:  &stubMemberships{},
		tenancy:      &stubTenancy{resolving: map[string]bool{"api": true}},
		audit:        r.audit,
		routeGuard:   stubRouteGuard{},
		logger:       logs.logger(),
		cfg:          resolved{endpoints: []string{"api"}},
	}
	return r
}

// assembly drives the module over stand-ins for everything it requires. The
// zero value is a complete assembly serving the endpoint api; each no* flag
// leaves one capability out.
type assembly struct {
	body string

	noCredentials, noAuthorizer, noGuard, noVerification, noScope, noMemberships bool
	noTenancy, noAudit, noRouter, noRouteGuard                                   bool

	resolving map[string]bool
	covered   map[string]bool
	router    *stubRouter
	record    *any
}

func recordingModule(record *any) core.Module {
	m := Module()
	inner := m.New
	m.New = func(ctx context.Context, reg *core.Registry) (any, error) {
		instance, err := inner(ctx, reg)
		if err != nil {
			return nil, err
		}
		*record = instance
		return instance, nil
	}
	return m
}

func (a assembly) drive(t *testing.T, depth core.Stage) error {
	t.Helper()
	body := a.body
	if body == "" {
		body = endpointsBody
	}
	module := Module()
	if a.record != nil {
		module = recordingModule(a.record)
	}
	reader := authntest.ConfigReader(t, module, body)

	reg := core.New()
	reg.Register(config.Module())
	reg.Supply(reader, config.ModuleName)
	reg.Register(module)
	names := []string{ModuleName, config.ModuleName}
	add := func(skip bool, name string, instance any, token core.Token) {
		if skip {
			return
		}
		reg.Register(standIn(name, instance, token))
		names = append(names, name)
	}

	add(a.noCredentials, "stand-in.credentials", &stubCredentials{}, (*credential.Credentials)(nil))
	add(a.noAuthorizer, "stand-in.authorizer", &stubAuthorizer{}, (*credential.Authorizer)(nil))
	add(a.noGuard, "stand-in.guard", &stubGuard{allow: true}, (*guard.Guard)(nil))
	add(a.noVerification, "stand-in.verification", &stubVerification{}, (*authn.SignupVerification)(nil))
	covered := a.covered
	if covered == nil {
		covered = map[string]bool{"api": true}
	}
	add(a.noScope, "stand-in.scope", &stubScope{covered: covered}, (*authn.ScopeGuard)(nil))
	add(a.noMemberships, "stand-in.memberships", &stubMemberships{}, (*authn.Memberships)(nil))
	resolving := a.resolving
	if resolving == nil {
		resolving = map[string]bool{"api": true}
	}
	add(a.noTenancy, "stand-in.tenancy", &stubTenancy{resolving: resolving}, (*tenant.EndpointTenancy)(nil))
	add(a.noAudit, "stand-in.audit", &recordingAudit{}, (*audit.Audit)(nil))
	add(false, "stand-in.logger", loggerStub{logger: (&logBuffer{}).logger()}, (*log.Logger)(nil))
	router := a.router
	if router == nil {
		router = newStubRouter("api")
	}
	add(a.noRouter, "stand-in.router", router, (*speedhttp.Router)(nil))
	add(a.noRouteGuard, "stand-in.route-guard", stubRouteGuard{}, (*speedhttp.TenantAdminRouteGuard)(nil))

	return reg.Drive(t.Context(), core.Drive{
		Depth:        depth,
		Participants: names,
		Action:       func(context.Context, *core.Registry) error { return nil },
	})
}

// TestTheStubsRecordCallsAndAnswerWithTheSetError checks that the credential
// and authorizer stubs start empty, record each call, and answer with the error
// a case sets.
func TestTheStubsRecordCallsAndAnswerWithTheSetError(t *testing.T) {
	credentials, authorizer := &stubCredentials{}, &stubAuthorizer{}
	if got := credentials.recorded(); len(got) != 0 {
		t.Fatalf("a fresh credentials stub recorded %v, want nothing", got)
	}
	if got := authorizer.recorded(); len(got) != 0 {
		t.Fatalf("a fresh authorizer stub recorded %v, want nothing", got)
	}

	refusal := errors.New("refused")
	credentials.fail(refusal)
	if _, err := credentials.Get(t.Context(), "c1"); !errors.Is(err, refusal) {
		t.Errorf("Get = %v, want the set error", err)
	}
	if got := credentials.recorded(); len(got) != 1 || got[0].op != "Get" || got[0].id != "c1" {
		t.Errorf("the credentials stub recorded %+v, want the one Get of c1", got)
	}

	authorizer.mu.Lock()
	authorizer.err = refusal
	authorizer.mu.Unlock()
	if err := authorizer.Cancel(t.Context(), "s1"); !errors.Is(err, refusal) {
		t.Errorf("Cancel = %v, want the set error", err)
	}
	if got := authorizer.recorded(); len(got) != 1 || got[0].op != "Cancel" || got[0].id != "s1" {
		t.Errorf("the authorizer stub recorded %+v, want the one Cancel of s1", got)
	}
}
