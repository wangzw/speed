package serviceaccount

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/vislake/speed/pkg/audit"
	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/authntest"
	"github.com/vislake/speed/pkg/authn/internal/mount/mounttest"
	speedhttp "github.com/vislake/speed/pkg/http"
)

const (
	routeAdminID = authn.AccountID("acct-admin")
	routeUserID  = authn.AccountID("acct-user")
	tenantA      = "tenant-a"
	tenantB      = "tenant-b"
)

type recordingAudit struct {
	mu      sync.Mutex
	entries []audit.Entry
	failErr error
	failAt  int
	calls   int
}

func (a *recordingAudit) Record(_ context.Context, e audit.Entry) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.calls++
	if a.failErr != nil && (a.failAt == 0 || a.calls == a.failAt) {
		return a.failErr
	}
	copied := e
	copied.Detail = make(map[string]string, len(e.Detail))
	maps.Copy(copied.Detail, e.Detail)
	a.entries = append(a.entries, copied)
	return nil
}

func (a *recordingAudit) list() []audit.Entry {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]audit.Entry(nil), a.entries...)
}

func (a *recordingAudit) reset() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.entries = nil
	a.calls = 0
}

type fakeDecider struct {
	mu        sync.Mutex
	allow     bool
	err       error
	panics    bool
	decisions []authn.Decision
}

func (d *fakeDecider) Decide(_ context.Context, decision authn.Decision) (bool, error) {
	d.mu.Lock()
	d.decisions = append(d.decisions, decision)
	panics, err, allow := d.panics, d.err, d.allow
	d.mu.Unlock()
	if panics {
		panic("decider panic")
	}
	return allow, err
}

func (d *fakeDecider) count() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.decisions)
}

func (d *fakeDecider) reset() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.decisions = nil
}

type fakeSignupVerification struct {
	mu     sync.Mutex
	states map[authn.AccountID]authn.SignupStatus
	err    error
	asked  []authn.AccountID
}

func (v *fakeSignupVerification) SignupStateOf(_ context.Context, id authn.AccountID) (authn.SignupStatus, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.asked = append(v.asked, id)
	if v.err != nil {
		return authn.SignupStatus{}, v.err
	}
	if status, ok := v.states[id]; ok {
		return status, nil
	}
	return authn.SignupStatus{State: authn.SignupNone}, nil
}

func (v *fakeSignupVerification) PendingAccountByContact(context.Context, string, string) (string, bool, error) {
	return "", false, nil
}

type fakeNames struct {
	mu    sync.Mutex
	names map[string]string
	err   error
}

func (n *fakeNames) TenantNameOf(_ context.Context, id string) (string, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.err != nil {
		return "", n.err
	}
	return n.names[id], nil
}

type policyCall struct {
	tenant string
	issuer authn.AccountID
	target authn.AccountID
}

type fakePolicy struct {
	mu    sync.Mutex
	err   error
	calls []policyCall
}

func (p *fakePolicy) Issuable(_ context.Context, tenant string, issuer, target authn.AccountID) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls = append(p.calls, policyCall{tenant: tenant, issuer: issuer, target: target})
	return p.err
}

type routeRig struct {
	*harness
	mounter      *mounttest.Mounter
	audit        *recordingAudit
	decider      *fakeDecider
	verification *fakeSignupVerification
	names        *fakeNames
	policy       *fakePolicy
}

type routeOption func(*routeRig)

func newRouteRig(t *testing.T, opts ...routeOption) *routeRig {
	t.Helper()
	h := newHarness(t)
	r := &routeRig{
		harness:      h,
		mounter:      mounttest.New(t),
		audit:        &recordingAudit{},
		decider:      &fakeDecider{allow: true},
		verification: &fakeSignupVerification{states: map[authn.AccountID]authn.SignupStatus{}},
		names:        &fakeNames{names: map[string]string{tenantA: "Acme", tenantB: "Beta", authn.SystemTenant: "Platform"}},
		policy:       &fakePolicy{},
	}
	h.accounts.put(authn.Account{
		ID: routeAdminID, Kind: authn.KindUser, Status: authn.StatusActive,
		DisplayName: "Ada Admin", CreatedAt: h.clock.read(),
	})
	h.accounts.putIdentifier(routeAdminID, authn.Identifier{Kind: authn.IdentifierUsername, Value: "ada"})
	h.accounts.put(authn.Account{
		ID: routeUserID, Kind: authn.KindUser, Status: authn.StatusActive,
		DisplayName: "Uma User", CreatedAt: h.clock.read(),
	})
	h.accounts.putIdentifier(routeUserID, authn.Identifier{Kind: authn.IdentifierUsername, Value: "uma"})
	h.addService("svc-a", tenantA, authn.StatusActive)
	h.addService("svc-sys", authn.SystemTenant, authn.StatusActive)
	h.addService("svc-b", tenantB, authn.StatusActive)
	h.accounts.putIdentifier(routeAdminID, authn.Identifier{Kind: authn.IdentifierUsername, Value: "ada"})
	h.p.mounter = r.mounter
	h.p.audit = r.audit
	h.p.decider = r.decider
	h.p.verification = r.verification
	h.p.names = r.names
	h.p.policy = r.policy
	for _, opt := range opts {
		opt(r)
	}
	h.p.mountRoutes()
	return r
}

func (r *routeRig) fresh(opts ...authntest.Option) []authntest.Option {
	base := []authntest.Option{
		authntest.WithAccount(routeAdminID),
		authntest.WithMethods(authn.MethodPassword, authn.MethodTOTP),
		authntest.WithAssurance(authn.AssuranceMulti),
		authntest.WithAuthTime(r.clock.read()),
	}
	return append(base, opts...)
}

func (r *routeRig) impersonating() []authntest.Option {
	return []authntest.Option{
		authntest.WithAccount(routeUserID),
		authntest.WithActor(routeAdminID),
		authntest.WithSession("session-imp"),
		authntest.WithScope(tenantA),
		authntest.WithAuthTime(r.clock.read()),
		authntest.WithAssurance(authn.AssuranceMulti),
	}
}

func (r *routeRig) do(method, path string, body any, opts ...authntest.Option) *httptest.ResponseRecorder {
	r.t.Helper()
	r.mounter.As(opts...)
	var reader *bytes.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			r.t.Fatalf("encoding body: %v", err)
		}
		reader = bytes.NewReader(encoded)
	} else {
		reader = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, path, reader)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return r.mounter.Do(req)
}

func problemDocument(t *testing.T, rec *httptest.ResponseRecorder) (status int, typ string) {
	t.Helper()
	var body struct {
		Type   string `json:"type"`
		Status int    `json:"status"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decoding problem body %q: %v", rec.Body.String(), err)
	}
	return body.Status, body.Type
}

func faultDetails(t *testing.T, err error) speedhttp.Fault {
	t.Helper()
	if err == nil {
		t.Fatal("want a Fault, got nil")
	}
	var fault speedhttp.Fault
	if !errors.As(err, &fault) {
		t.Fatalf("error %v is not a speedhttp.Fault", err)
	}
	return fault
}
