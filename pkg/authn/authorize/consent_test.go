package authorize

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/audit"
	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/authntest"
	"github.com/vislake/speed/pkg/authn/internal/mount/mounttest"
	speedhttp "github.com/vislake/speed/pkg/http"
)

const (
	consentAccount = authn.AccountID("acct-1")
	consentSession = authn.SessionID("session-1")
)

type fakeSessions struct {
	authn.Sessions
	status authn.SessionStatus
	err    error
}

func (f *fakeSessions) Status(context.Context, authn.SessionID) (authn.SessionStatus, error) {
	return f.status, f.err
}

type fakeMemberships struct {
	authn.Memberships
	list      []authn.Membership
	member    bool
	listErr   error
	memberErr error
}

func (f *fakeMemberships) Tenants(context.Context, authn.AccountID) ([]authn.Membership, error) {
	return f.list, f.listErr
}

func (f *fakeMemberships) IsMember(context.Context, authn.AccountID, string) (bool, error) {
	return f.member, f.memberErr
}

type fakeNames struct {
	authn.TenantNameResolver
	names map[string]string
	err   error
}

func (f *fakeNames) TenantNameOf(_ context.Context, id string) (string, error) {
	return f.names[id], f.err
}

type fakeDirectory struct {
	authn.TenantDirectory
	ids      map[string]string
	notFound bool
	err      error
}

func (f *fakeDirectory) TenantIDOf(_ context.Context, name string) (string, bool, error) {
	id, ok := f.ids[name]
	if f.notFound {
		return id, false, f.err
	}
	return id, ok, f.err
}

type recordingAudit struct {
	audit.Audit
	mu      sync.Mutex
	entries []audit.Entry
	err     error
}

func (r *recordingAudit) Record(ctx context.Context, entry audit.Entry) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	r.entries = append(r.entries, entry)
	return r.err
}

func (r *recordingAudit) recorded() []audit.Entry {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]audit.Entry(nil), r.entries...)
}

func browserStatus(kind authn.SessionKind) authn.SessionStatus {
	return authn.SessionStatus{
		Active:     true,
		Account:    consentAccount,
		Kind:       kind,
		Methods:    []authn.Method{authn.MethodPassword},
		Assurance:  authn.AssuranceMulti,
		AuthTime:   time.Unix(1700000000, 0).UTC(),
		Provider:   "password",
		Attributes: map[string]string{"idp.email": "a@example.com"},
	}
}

type consentRig struct {
	p           *product
	mounter     *mounttest.Mounter
	sessions    *fakeSessions
	memberships *fakeMemberships
	names       *fakeNames
	directory   *fakeDirectory
	audit       *recordingAudit
}

func newConsentRig(t *testing.T) *consentRig {
	t.Helper()
	r := &consentRig{
		sessions:    &fakeSessions{status: browserStatus(authn.SessionBrowser)},
		memberships: &fakeMemberships{},
		names:       &fakeNames{names: map[string]string{}},
		directory:   &fakeDirectory{ids: map[string]string{}},
		audit:       &recordingAudit{},
	}
	r.p = newEndpointRig(t, func(p *product) {
		p.sessions = r.sessions
		p.memberships = r.memberships
		p.names = r.names
		p.directory = r.directory
		p.audit = r.audit
	})
	r.mounter = r.p.mounter.(*mounttest.Mounter)
	return r
}

func (r *consentRig) writer() []authntest.Option {
	return []authntest.Option{authntest.WithAccount(consentAccount), authntest.WithSession(consentSession)}
}

func (r *consentRig) pending(t *testing.T) string {
	t.Helper()
	id, err := r.p.store.createPending(context.Background(), pendingRequest{
		ClientID:      "example-cli",
		ClientName:    "Example CLI",
		RedirectURI:   "http://127.0.0.1:7777/callback",
		CodeChallenge: validChallenge,
		State:         "state-1",
		Resource:      "https://api.example.com",
	})
	if err != nil {
		t.Fatalf("createPending: %v", err)
	}
	return id
}

func (r *consentRig) get(t *testing.T, id string, opts ...authntest.Option) *httptest.ResponseRecorder {
	t.Helper()
	r.mounter.As(opts...)
	target := r.mounter.BaseIn("") + "/authorize/requests/" + id
	return r.mounter.Do(httptest.NewRequest(http.MethodGet, target, nil))
}

func (r *consentRig) post(t *testing.T, id, body string, opts ...authntest.Option) *httptest.ResponseRecorder {
	t.Helper()
	r.mounter.As(opts...)
	req := httptest.NewRequest(http.MethodPost, r.mounter.BaseIn("")+"/authorize/requests/"+id, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "https://app.example.com")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	return r.mounter.Do(req)
}

// The consent read returns the pending request and the named tenants, sorted.
func TestTheConsentPageReadsAPendingRequest(t *testing.T) {
	r := newConsentRig(t)
	r.memberships.list = []authn.Membership{
		{Tenant: "t-acme", Active: true},
		{Tenant: "t-beta", Active: true},
		{Tenant: "t-gamma", Active: false},
		{Tenant: "t-orphan", Active: true},
	}
	r.names.names = map[string]string{"t-acme": "Acme", "t-beta": "Beta", "t-gamma": "Gamma"}

	rec := r.get(t, r.pending(t), r.writer()...)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	var body AuthnAuthorizeRequest
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decoding the body: %v", err)
	}
	if body.Client.ID != "example-cli" || body.Client.Name != "Example CLI" || body.Client.SelfDescribed {
		t.Errorf("client = %+v, want the pending client", body.Client)
	}
	if body.RedirectHost != "127.0.0.1:7777" {
		t.Errorf("redirect_host = %q, want the host and port", body.RedirectHost)
	}
	if body.Resource != "https://api.example.com" {
		t.Errorf("resource = %q, want the pending resource", body.Resource)
	}
	want := []string{"Acme", "Beta"}
	if len(body.Tenants) != len(want) || body.Tenants[0] != want[0] || body.Tenants[1] != want[1] {
		t.Errorf("tenants = %v, want %v (active memberships with a name, sorted)", body.Tenants, want)
	}
}

// A token or service session is refused 403 and leaves the request; an impersonating identity gets the gateway's 401.
func TestTheConsentRoutesNeedABrowserSession(t *testing.T) {
	for _, tc := range []struct {
		name string
		kind authn.SessionKind
		opts []authntest.Option
		want int
	}{
		{name: "token session", kind: authn.SessionToken, want: http.StatusForbidden},
		{name: "service session", kind: authn.SessionService, want: http.StatusForbidden},
		{
			name: "an impersonating identity",
			opts: []authntest.Option{
				authntest.WithAccount("target"), authntest.WithActor("operator"),
				authntest.WithSession(consentSession), authntest.WithScope("tenant-x"),
			},
			// The route is not impersonable, so the gateway refuses the identity
			// before the handler runs; the consent page follows that 401.
			want: http.StatusUnauthorized,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newConsentRig(t)
			if tc.kind != "" {
				r.sessions.status = browserStatus(tc.kind)
			}
			opts := tc.opts
			if opts == nil {
				opts = r.writer()
			}
			id := r.pending(t)
			for _, rec := range []*httptest.ResponseRecorder{
				r.get(t, id, opts...),
				r.post(t, id, `{"decision":"deny"}`, opts...),
			} {
				if rec.Code != tc.want {
					t.Fatalf("status = %d, want %d: %s", rec.Code, tc.want, rec.Body.String())
				}
				if tc.want == http.StatusForbidden && !strings.Contains(rec.Body.String(), "browser-session-required") {
					t.Errorf("the refusal does not carry browser-session-required: %s", rec.Body.String())
				}
			}
			if _, err := r.p.store.readPending(context.Background(), id); err != nil {
				t.Errorf("a refused call took the pending request: %v", err)
			}
		})
	}
}

// A session store outage answers 503.
func TestAStoreOutageOnTheConsentReadIsUnavailable(t *testing.T) {
	r := newConsentRig(t)
	r.sessions.err = errors.New("db is down")
	if rec := r.get(t, r.pending(t), r.writer()...); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", rec.Code)
	}
}

// An unknown, expired or decided request answers 404.
func TestTheConsentReadIs404ForUnknownExpiredOrDecided(t *testing.T) {
	t.Run("unknown", func(t *testing.T) {
		r := newConsentRig(t)
		rec := r.get(t, "no-such-request", r.writer()...)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "authorize-request-invalid") {
			t.Errorf("the refusal does not carry authorize-request-invalid: %s", rec.Body.String())
		}
	})
	t.Run("decided", func(t *testing.T) {
		r := newConsentRig(t)
		id := r.pending(t)
		if _, err := r.p.store.takePending(context.Background(), id); err != nil {
			t.Fatalf("takePending: %v", err)
		}
		if rec := r.get(t, id, r.writer()...); rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})
	t.Run("expired", func(t *testing.T) {
		r := newConsentRig(t)
		r.p.store.pendingTTL = 20 * time.Millisecond
		id := r.pending(t)
		time.Sleep(60 * time.Millisecond)
		if rec := r.get(t, id, r.writer()...); rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})
}

// An approval writes the code record with the session facts and redirects with the code.
func TestApproveWritesTheCodeRecordAndRedirects(t *testing.T) {
	r := newConsentRig(t)
	r.directory.ids = map[string]string{"acme": "t-acme"}
	r.memberships.member = true
	r.sessions.status.IDPAssured = true
	id := r.pending(t)

	rec := r.post(t, id, `{"decision":"approve","tenant":"acme"}`, r.writer()...)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	var body AuthnAuthorizeRedirect
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decoding the body: %v", err)
	}
	u, err := url.Parse(body.RedirectTo)
	if err != nil {
		t.Fatalf("redirect_to is not a URL: %v", err)
	}
	code := u.Query().Get("code")
	if code == "" {
		t.Fatalf("the redirect carries no code: %s", body.RedirectTo)
	}
	if u.Query().Get("state") != "state-1" || u.Query().Get("iss") != "https://issuer.example.com" {
		t.Errorf("the redirect drops state or iss: %s", body.RedirectTo)
	}

	record, _, err := r.p.store.loadCode(context.Background(), code)
	if err != nil {
		t.Fatalf("the code record was not written: %v", err)
	}
	if record.Phase != phaseIssued {
		t.Errorf("phase = %q, want issued", record.Phase)
	}
	if record.ClientID != "example-cli" || record.RedirectURI != "http://127.0.0.1:7777/callback" ||
		record.CodeChallenge != validChallenge || record.Resource != "https://api.example.com" {
		t.Errorf("the record does not carry the pending request: %+v", record)
	}
	if record.BoundTenant != "t-acme" || record.Account != consentAccount {
		t.Errorf("the record binds %q for %q, want t-acme for the writer", record.BoundTenant, record.Account)
	}
	if len(record.Methods) != 1 || record.Methods[0] != authn.MethodPassword || record.Assurance != authn.AssuranceMulti {
		t.Errorf("the record authentication facts = %+v, want the browser session's", record)
	}
	if !record.IDPAssured || record.Provider != "password" || !record.AuthTime.Equal(time.Unix(1700000000, 0)) {
		t.Errorf("the record authentication facts = %+v, want the browser session's provider, assurance and time", record)
	}
	if record.Attributes["idp.email"] != "a@example.com" {
		t.Errorf("the record attributes = %v, want the browser session's idp.*", record.Attributes)
	}

	entries := r.audit.recorded()
	if len(entries) != 1 {
		t.Fatalf("%d audit entries, want 1", len(entries))
	}
	if entries[0].Action != actionDecide || entries[0].Object != "example-cli" || entries[0].Outcome != outcomeApproved {
		t.Errorf("audit entry = %+v, want an approved decision on the client", entries[0])
	}
	if entries[0].Detail["sid"] != string(consentSession) || entries[0].Detail["tenant"] != "t-acme" {
		t.Errorf("audit detail = %v, want the sid and the bound tenant", entries[0].Detail)
	}
}

// A deny redirects with access_denied, takes the request and audits it. A
// tenant name sent with a deny is ignored.
func TestADenyRedirectsWithAccessDenied(t *testing.T) {
	for _, tc := range []struct {
		name string
		body string
	}{
		{name: "a plain deny", body: `{"decision":"deny"}`},
		{name: "a deny with a tenant name", body: `{"decision":"deny","tenant":"ghost"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newConsentRig(t)
			id := r.pending(t)
			rec := r.post(t, id, tc.body, r.writer()...)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
			}
			var body AuthnAuthorizeRedirect
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatalf("decoding the body: %v", err)
			}
			u, err := url.Parse(body.RedirectTo)
			if err != nil {
				t.Fatalf("redirect_to is not a URL: %v", err)
			}
			if u.Query().Get("error") != "access_denied" || u.Query().Get("code") != "" {
				t.Errorf("the redirect = %s, want access_denied and no code", body.RedirectTo)
			}
			if _, err := r.p.store.readPending(context.Background(), id); !errors.Is(err, authn.ErrAuthorizeRequestInvalid) {
				t.Errorf("the decision did not take the request: %v", err)
			}
			entries := r.audit.recorded()
			if len(entries) != 1 || entries[0].Outcome != outcomeDenied {
				t.Fatalf("audit entries = %+v, want one denied decision", entries)
			}
		})
	}
}

// Every tenant binding failure is one 400 and leaves the request.
func TestTenantFailuresAreIndistinguishableAndKeepTheRequest(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*consentRig)
	}{
		{name: "an unknown name", mutate: func(*consentRig) {}},
		{name: "no directory", mutate: func(r *consentRig) { r.p.directory = nil }},
		{name: "not a member", mutate: func(r *consentRig) {
			r.directory.ids = map[string]string{"acme": "t-acme"}
			r.memberships.member = false
		}},
		{name: "an id reported missing", mutate: func(r *consentRig) {
			r.directory.ids = map[string]string{"acme": "t-acme"}
			r.directory.notFound = true
			r.memberships.member = true
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newConsentRig(t)
			tc.mutate(r)
			id := r.pending(t)
			rec := r.post(t, id, `{"decision":"approve","tenant":"acme"}`, r.writer()...)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400", rec.Code)
			}
			if !strings.Contains(rec.Body.String(), "authorize-tenant-invalid") {
				t.Errorf("the refusal does not carry authorize-tenant-invalid: %s", rec.Body.String())
			}
			if _, err := r.p.store.readPending(context.Background(), id); err != nil {
				t.Errorf("the refused decision took the pending request: %v", err)
			}
		})
	}
}

// TestAClaimWhoseSwapFailsIsUnavailableAndWritesNoCode holds a failing
// compare-and-swap while claiming the request to the unavailable answer.
func TestAClaimWhoseSwapFailsIsUnavailableAndWritesNoCode(t *testing.T) {
	r := newConsentRig(t)
	recorder := &recordingKV{KV: &casFailingKV{KV: r.p.store.kv}}
	r.p.store = newStore(recorder)
	id := r.pending(t)

	rec := r.post(t, id, `{"decision":"approve"}`, r.writer()...)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503: %s", rec.Code, rec.Body.String())
	}
	if _, err := r.p.store.readPending(context.Background(), id); err != nil {
		t.Errorf("the failed claim took the request: %v", err)
	}
	for _, key := range recorder.setKeys() {
		if strings.HasPrefix(key, codeKeyPrefix) {
			t.Fatalf("a failed claim wrote a code record under %q", key)
		}
	}
}

// TestAMembershipOutageIsUnavailableAndKeepsTheRequest holds an IsMember
// failure to the unavailable answer without taking the request.
func TestAMembershipOutageIsUnavailableAndKeepsTheRequest(t *testing.T) {
	r := newConsentRig(t)
	r.directory.ids = map[string]string{"acme": "t-acme"}
	r.memberships.memberErr = errors.New("db is down")
	id := r.pending(t)

	rec := r.post(t, id, `{"decision":"approve","tenant":"acme"}`, r.writer()...)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503: %s", rec.Code, rec.Body.String())
	}
	if _, err := r.p.store.readPending(context.Background(), id); err != nil {
		t.Errorf("the failed membership read took the request: %v", err)
	}
}

// TestTheDecideHandlerRefusesIdentitiesWithoutABrowserSession holds the
// handler's own guard for an identity with no session and for an impersonating
// identity that reaches it directly.
func TestTheDecideHandlerRefusesIdentitiesWithoutABrowserSession(t *testing.T) {
	for _, tc := range []struct {
		name string
		opts []authntest.Option
	}{
		{name: "no session", opts: []authntest.Option{authntest.WithAccount(consentAccount)}},
		{name: "an impersonating identity", opts: []authntest.Option{
			authntest.WithAccount("target"), authntest.WithActor("operator"),
			authntest.WithSession(consentSession), authntest.WithScope("tenant-x"),
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newConsentRig(t)
			ctx := authntest.Context(t, context.Background(), tc.opts...)
			_, err := r.p.handleDecide(ctx, decideInput{ID: "whatever", Decision: "deny"}, nil)
			var fault speedhttp.Fault
			if !errors.As(err, &fault) || fault.Status != http.StatusForbidden {
				t.Fatalf("error = %v, want a 403 fault", err)
			}
			if !errors.Is(err, authn.ErrBrowserSessionRequired) {
				t.Fatalf("error = %v, want ErrBrowserSessionRequired", err)
			}
		})
	}
}

// TestTheConsentFaultsCarryTheirSentinels pins the sentinel each fault wraps,
// so the surface answers the documented problem the design names.
func TestTheConsentFaultsCarryTheirSentinels(t *testing.T) {
	p := newEndpointRig(t, nil)
	for _, tc := range []struct {
		name   string
		err    error
		want   error
		status int
	}{
		{"a gone request", p.requestFailure(errPendingGone()), authn.ErrAuthorizeRequestInvalid, http.StatusNotFound},
		{"a tenant refusal", tenantInvalidFault(), authn.ErrBoundTenantInvalid, http.StatusBadRequest},
		{"an unavailable dependency", p.unavailableFault(), authn.ErrUnavailable, http.StatusServiceUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if !errors.Is(tc.err, tc.want) {
				t.Errorf("the fault = %v, want it to wrap %v", tc.err, tc.want)
			}
			var fault speedhttp.Fault
			if !errors.As(tc.err, &fault) || fault.Status != tc.status {
				t.Errorf("the fault = %v, want a %d problem", tc.err, tc.status)
			}
		})
	}
}

// TestTheConsentReadRefusesAnInactiveOrUnknownSession holds the active check
// and the not-found answer.
func TestTheConsentReadRefusesAnInactiveOrUnknownSession(t *testing.T) {
	t.Run("an inactive session", func(t *testing.T) {
		r := newConsentRig(t)
		r.sessions.status.Active = false
		if rec := r.get(t, r.pending(t), r.writer()...); rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rec.Code)
		}
	})
	t.Run("a session the store does not know", func(t *testing.T) {
		r := newConsentRig(t)
		r.sessions.err = authn.ErrSessionNotFound
		if rec := r.get(t, r.pending(t), r.writer()...); rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rec.Code)
		}
	})
}

// Concurrent decisions take the request once.
func TestAConcurrentDecisionTakesTheRequestOnce(t *testing.T) {
	r := newConsentRig(t)
	id := r.pending(t)
	const deciders = 8
	start := make(chan struct{})
	var wg sync.WaitGroup
	codes := make(chan int, deciders)
	for range deciders {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			codes <- r.post(t, id, `{"decision":"deny"}`, r.writer()...).Code
		}()
	}
	close(start)
	wg.Wait()
	close(codes)
	ok, notFound := 0, 0
	for code := range codes {
		switch code {
		case http.StatusOK:
			ok++
		case http.StatusNotFound:
			notFound++
		default:
			t.Fatalf("a concurrent decision answered %d", code)
		}
	}
	if ok != 1 || notFound != deciders-1 {
		t.Fatalf("decisions answered %d ok and %d not found, want 1 and %d", ok, notFound, deciders-1)
	}
}

// A cross-site decision is refused and leaves the request.
func TestACrossSiteDecisionIsRefusedAndKeepsTheRequest(t *testing.T) {
	r := newConsentRig(t)
	id := r.pending(t)
	r.mounter.As(r.writer()...)
	req := httptest.NewRequest(http.MethodPost, r.mounter.BaseIn("")+"/authorize/requests/"+id,
		strings.NewReader(`{"decision":"deny"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "https://evil.example")
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	rec := r.mounter.Do(req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}
	if _, err := r.p.store.readPending(context.Background(), id); err != nil {
		t.Errorf("a refused cross-site decision took the request: %v", err)
	}
}

// A malformed decision is answered 400 and leaves the request.
func TestAMalformedDecisionIsABadRequest(t *testing.T) {
	for _, body := range []string{`not json`, `{}`, `{"decision":"maybe"}`} {
		t.Run(body, func(t *testing.T) {
			r := newConsentRig(t)
			id := r.pending(t)
			rec := r.post(t, id, body, r.writer()...)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400", rec.Code)
			}
			if _, err := r.p.store.readPending(context.Background(), id); err != nil {
				t.Errorf("a malformed decision took the request: %v", err)
			}
		})
	}
}
