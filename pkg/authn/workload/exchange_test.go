package workload

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/audit"
	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/internal/grant"
	"github.com/vislake/speed/pkg/authn/internal/tokenaddr"
	"github.com/vislake/speed/pkg/settings"
)

const testWorkloadSubject = "repo:example/owner/repo:ref:refs/heads/main"

var testEpoch = time.Unix(1700000000, 0).UTC()

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func serviceAccountWith(id authn.AccountID, status authn.AccountStatus, tenant string) authn.ServiceAccount {
	return authn.ServiceAccount{
		Account: authn.Account{ID: id, Kind: authn.KindService, Status: status},
		Tenant:  tenant,
	}
}

type resolverFunc func(context.Context, authn.Workload) (authn.WorkloadGrant, error)

func (f resolverFunc) Resolve(ctx context.Context, w authn.Workload) (authn.WorkloadGrant, error) {
	return f(ctx, w)
}

type fakeServiceAccounts struct {
	authn.ServiceAccounts
	services map[authn.AccountID]authn.ServiceAccount
	err      error
}

func (f *fakeServiceAccounts) ServiceAccount(_ context.Context, id authn.AccountID) (authn.ServiceAccount, error) {
	if f.err != nil {
		return authn.ServiceAccount{}, f.err
	}
	sa, ok := f.services[id]
	if !ok {
		return authn.ServiceAccount{}, authn.ErrAccountNotFound
	}
	return sa, nil
}

type fakeSessions struct {
	authn.Sessions
	mu        sync.Mutex
	created   []authn.NewSession
	issued    authn.Issued
	createErr error
	revoked   []authn.SessionID
	reasons   []string
	revokeErr error
}

func (f *fakeSessions) Create(_ context.Context, in authn.NewSession) (authn.Issued, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.created = append(f.created, in)
	return f.issued, f.createErr
}

func (f *fakeSessions) Revoke(ctx context.Context, id authn.SessionID, reason string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.revoked = append(f.revoked, id)
	f.reasons = append(f.reasons, reason)
	return f.revokeErr
}

type fakeTokens struct {
	authn.Tokens
	issued  []authn.IssueToken
	access  authn.AccessToken
	err     error
	onIssue func()
}

func (f *fakeTokens) Issue(_ context.Context, in authn.IssueToken) (authn.AccessToken, error) {
	f.issued = append(f.issued, in)
	if f.onIssue != nil {
		f.onIssue()
	}
	return f.access, f.err
}

type recordingAudit struct {
	mu      sync.Mutex
	entries []audit.Entry
	err     error
}

func (r *recordingAudit) Record(ctx context.Context, e audit.Entry) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.entries = append(r.entries, e)
	return r.err
}

func (r *recordingAudit) rows() []audit.Entry {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]audit.Entry(nil), r.entries...)
}

type ttlStore struct {
	settings.Store
	ttl time.Duration
	err error
}

func (s ttlStore) Get(_ settings.Layer, key string, target any) error {
	if key != accessTTLPath {
		return fmt.Errorf("unexpected setting %q", key)
	}
	if s.err != nil {
		return s.err
	}
	*target.(*time.Duration) = s.ttl
	return nil
}

type literalTTLStore struct {
	settings.Store
	key string
	ttl time.Duration
}

func (s literalTTLStore) Get(_ settings.Layer, key string, target any) error {
	if key != s.key {
		return fmt.Errorf("unexpected setting %q", key)
	}
	*target.(*time.Duration) = s.ttl
	return nil
}

type exchangeFixture struct {
	p               *product
	issuer          *localIssuer
	account         authn.AccountID
	sessions        *fakeSessions
	tokens          *fakeTokens
	auditor         *recordingAudit
	serviceAccounts *fakeServiceAccounts
}

func newExchangeFixture(t *testing.T) *exchangeFixture {
	t.Helper()
	d := newLocalIssuer(t)
	d.addRSAKey("rsa")
	account := authn.AccountID("acct-1")
	f := &exchangeFixture{
		issuer:   d,
		account:  account,
		sessions: &fakeSessions{issued: authn.Issued{ID: "sess-1", ExpiresAt: testEpoch.Add(accessTTLDefault)}},
		tokens:   &fakeTokens{access: authn.AccessToken{Value: "access-1", ExpiresAt: testEpoch.Add(accessTTLDefault)}},
		auditor:  &recordingAudit{},
		serviceAccounts: &fakeServiceAccounts{services: map[authn.AccountID]authn.ServiceAccount{
			account: serviceAccountWith(account, authn.StatusActive, "tenant-1"),
		}},
	}
	f.p = &product{
		verifier: testVerifier(t, d, []string{testAudience}, []string{"RS256"}),
		resolver: resolverFunc(func(context.Context, authn.Workload) (authn.WorkloadGrant, error) {
			return authn.WorkloadGrant{
				Account:    account,
				Attributes: map[string]string{"job": "42"},
			}, nil
		}),
		serviceAccounts: f.serviceAccounts,
		sessions:        f.sessions,
		tokens:          f.tokens,
		addresses:       tokenaddr.Addresses{Audience: []string{testAudience, "https://speed.example"}},
		audit:           f.auditor,
		logger:          discardLogger(),
		now:             func() time.Time { return testEpoch },
	}
	return f
}

func (f *exchangeFixture) form(t *testing.T) url.Values {
	t.Helper()
	return url.Values{
		"subject_token":      {mustSign(t, f.issuer, f.issuer.claims(), "rsa")},
		"subject_token_type": {subjectTokenTypeJWT},
	}
}

func (f *exchangeFixture) exchange(t *testing.T) (grant.Response, error) {
	t.Helper()
	return f.p.exchange(testContext(t), grant.Request{
		Form:   f.form(t),
		Client: authn.ClientInfo{IP: "192.0.2.10", UserAgent: "agent-1"},
	})
}

// TestASuccessfulExchangeCreatesAWorkloadSessionAndAToken checks the grant the
// handler hands back and the facts the session and the token are made from.
func TestASuccessfulExchangeCreatesAWorkloadSessionAndAToken(t *testing.T) {
	f := newExchangeFixture(t)
	response, err := f.exchange(t)
	if err != nil {
		t.Fatalf("exchanging a valid identity token: %v", err)
	}
	if response.IssuedType != issuedAccessTokenType {
		t.Errorf("IssuedType = %q, want %q", response.IssuedType, issuedAccessTokenType)
	}
	if response.Refresh != nil {
		t.Errorf("a workload exchange answers a refresh token: %+v", response.Refresh)
	}
	if response.Access.Value != "access-1" {
		t.Errorf("Access.Value = %q, want the issued value", response.Access.Value)
	}

	if len(f.sessions.created) != 1 {
		t.Fatalf("the handler created %d sessions, want one", len(f.sessions.created))
	}
	created := f.sessions.created[0]
	if created.Account != f.account || created.Kind != authn.SessionWorkload {
		t.Errorf("the session is %q/%q, want the account and the workload kind", created.Account, created.Kind)
	}
	if !slices.Equal(created.Methods, []authn.Method{authn.MethodWorkload}) {
		t.Errorf("the session methods are %q, want the workload method alone", created.Methods)
	}
	if created.Assurance != authn.AssuranceSingle {
		t.Errorf("the session assurance is %q, want single-factor", created.Assurance)
	}
	if !created.AuthTime.Equal(testEpoch) {
		t.Errorf("the session auth time is %v, want the exchange time %v", created.AuthTime, testEpoch)
	}
	if created.BoundTenant != "tenant-1" {
		t.Errorf("the session bound tenant is %q, want the service account's owning tenant", created.BoundTenant)
	}
	if created.AbsoluteTTL != accessTTLDefault {
		t.Errorf("the session period is %v, want the access-ttl default %v", created.AbsoluteTTL, accessTTLDefault)
	}
	if got := created.Attributes[authn.ReservedPrefixWorkload+"job"]; got != "42" {
		t.Errorf("the session carries %q=%q, want the prefixed attribute", authn.ReservedPrefixWorkload+"job", got)
	}
	if created.Client.IP != "192.0.2.10" || created.Client.UserAgent != "agent-1" {
		t.Errorf("the session client is %+v, want the request's", created.Client)
	}

	if len(f.tokens.issued) != 1 {
		t.Fatalf("the handler issued %d tokens, want one", len(f.tokens.issued))
	}
	issued := f.tokens.issued[0]
	if issued.Account != f.account || issued.Session != "sess-1" {
		t.Errorf("the token is issued for %q/%q, want the account and the new session", issued.Account, issued.Session)
	}
	if !slices.Equal(issued.Methods, []authn.Method{authn.MethodWorkload}) {
		t.Errorf("the token methods are %q, want the workload method alone", issued.Methods)
	}
	if issued.Assurance != authn.AssuranceSingle || !issued.AuthTime.Equal(testEpoch) {
		t.Errorf("the token assurance/time are %q/%v, want single-factor at the exchange time",
			issued.Assurance, issued.AuthTime)
	}
	if issued.BoundTenant != "tenant-1" {
		t.Errorf("the token bound tenant is %q, want the service account's owning tenant", issued.BoundTenant)
	}
	if issued.ClientID != string(f.account) {
		t.Errorf("the token client identifier is %q, want the account", issued.ClientID)
	}
	if issued.TTL != accessTTLDefault {
		t.Errorf("the token TTL is %v, want the access-ttl default %v", issued.TTL, accessTTLDefault)
	}

	rows := f.auditor.rows()
	if len(rows) != 1 {
		t.Fatalf("the exchange wrote %d audit rows, want one", len(rows))
	}
	row := rows[0]
	if row.Action != actionExchange || row.Outcome != outcomeSuccess {
		t.Errorf("the audit row is %q/%q, want the exchange and success", row.Action, row.Outcome)
	}
	if row.Object != audit.AccountObject(string(f.account)) {
		t.Errorf("the audit object is %q, want the accepted service account", row.Object)
	}
	if row.Detail[auditDetailIssuer] != f.issuer.issuerURL() || row.Detail[auditDetailSubject] != testWorkloadSubject {
		t.Errorf("the audit detail is %v, want the issuer and subject", row.Detail)
	}
}

// TestAFormTheExchangeRefusesIsInvalidRequest checks every field refusal and
// that a refused request writes nothing.
func TestAFormTheExchangeRefusesIsInvalidRequest(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(url.Values)
	}{
		{"without subject_token", func(v url.Values) { v.Del("subject_token") }},
		{"without subject_token_type", func(v url.Values) { v.Del("subject_token_type") }},
		{"with an unsupported subject_token_type", func(v url.Values) {
			v.Set("subject_token_type", "urn:example:other")
		}},
		{"with another requested_token_type", func(v url.Values) {
			v.Set("requested_token_type", "urn:ietf:params:oauth:token-type:refresh_token")
		}},
		{"with an actor_token", func(v url.Values) { v.Set("actor_token", "an-actor") }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newExchangeFixture(t)
			form := f.form(t)
			c.mutate(form)
			_, err := f.p.exchange(testContext(t), grant.Request{Form: form})
			if !errors.Is(err, grant.ErrInvalidRequest) {
				t.Fatalf("the exchange answered %v, want invalid_request", err)
			}
			if len(f.sessions.created) != 0 || len(f.tokens.issued) != 0 || len(f.auditor.rows()) != 0 {
				t.Error("a refused form created a session, a token, or an audit row")
			}
		})
	}
}

// TestATargetOutsideTheAudienceIsInvalidTarget checks both addressing fields.
func TestATargetOutsideTheAudienceIsInvalidTarget(t *testing.T) {
	for _, field := range []string{"resource", "audience"} {
		t.Run(field, func(t *testing.T) {
			f := newExchangeFixture(t)
			form := f.form(t)
			form.Set(field, "https://other.example/x")
			_, err := f.p.exchange(testContext(t), grant.Request{Form: form})
			if !errors.Is(err, authn.ErrInvalidTarget) {
				t.Fatalf("the exchange answered %v, want invalid_target", err)
			}
			if len(f.sessions.created) != 0 || len(f.tokens.issued) != 0 {
				t.Error("a refused target created a session or a token")
			}
		})
	}
}

// TestATargetWithinTheAudienceIsAccepted checks that both addressing fields pass
// the audience rule when they lie within it.
func TestATargetWithinTheAudienceIsAccepted(t *testing.T) {
	f := newExchangeFixture(t)
	form := f.form(t)
	form.Set("resource", "https://speed.example/jobs")
	form.Set("audience", "https://speed.example/api")
	if _, err := f.p.exchange(testContext(t), grant.Request{Form: form}); err != nil {
		t.Fatalf("exchanging with an in-audience target: %v", err)
	}
}

// TestAnIdentityTokenFailureRecordsItsClass checks the audit outcome an
// undeclared issuer and a refused token each write.
func TestAnIdentityTokenFailureRecordsItsClass(t *testing.T) {
	t.Run("an undeclared issuer", func(t *testing.T) {
		f := newExchangeFixture(t)
		claims := f.issuer.claims()
		claims["iss"] = "https://undeclared.example"
		form := url.Values{
			"subject_token":      {mustSign(t, f.issuer, claims, "rsa")},
			"subject_token_type": {subjectTokenTypeJWT},
		}
		_, err := f.p.exchange(testContext(t), grant.Request{Form: form})
		if !errors.Is(err, authn.ErrTokenInvalid) {
			t.Fatalf("the exchange answered %v, want invalid_request by ErrTokenInvalid", err)
		}
		rows := f.auditor.rows()
		if len(rows) != 1 || rows[0].Outcome != outcomeIssuer {
			t.Fatalf("the audit rows are %v, want one with the issuer outcome", rows)
		}
		if rows[0].Detail != nil {
			t.Errorf("the row carries detail %v before the issuer and subject verified", rows[0].Detail)
		}
	})

	t.Run("a refused token", func(t *testing.T) {
		f := newExchangeFixture(t)
		claims := f.issuer.claims()
		claims["aud"] = []string{"somebody-else"}
		form := url.Values{
			"subject_token":      {mustSign(t, f.issuer, claims, "rsa")},
			"subject_token_type": {subjectTokenTypeJWT},
		}
		_, err := f.p.exchange(testContext(t), grant.Request{Form: form})
		if !errors.Is(err, authn.ErrTokenInvalid) {
			t.Fatalf("the exchange answered %v, want invalid_request by ErrTokenInvalid", err)
		}
		rows := f.auditor.rows()
		if len(rows) != 1 || rows[0].Outcome != outcomeToken {
			t.Fatalf("the audit rows are %v, want one with the token outcome", rows)
		}
	})
}

// TestTheResolverDecidesTheExchange checks a rejection and a dependency failure.
func TestTheResolverDecidesTheExchange(t *testing.T) {
	t.Run("a rejection", func(t *testing.T) {
		f := newExchangeFixture(t)
		f.p.resolver = resolverFunc(func(context.Context, authn.Workload) (authn.WorkloadGrant, error) {
			return authn.WorkloadGrant{}, authn.ErrWorkloadRejected
		})
		_, err := f.exchange(t)
		if !errors.Is(err, authn.ErrWorkloadRejected) {
			t.Fatalf("the exchange answered %v, want ErrWorkloadRejected", err)
		}
		rows := f.auditor.rows()
		if len(rows) != 1 || rows[0].Outcome != outcomeRejected {
			t.Fatalf("the audit rows are %v, want one with the rejected outcome", rows)
		}
		if rows[0].Object != "" {
			t.Errorf("the row names object %q before the resolver answered", rows[0].Object)
		}
		if rows[0].Detail[auditDetailSubject] != testWorkloadSubject {
			t.Errorf("the rejection row carries detail %v, want the verified subject", rows[0].Detail)
		}
	})

	t.Run("a dependency failure", func(t *testing.T) {
		f := newExchangeFixture(t)
		f.p.resolver = resolverFunc(func(context.Context, authn.Workload) (authn.WorkloadGrant, error) {
			return authn.WorkloadGrant{}, errors.New("the resolver's database is gone")
		})
		_, err := f.exchange(t)
		if !errors.Is(err, authn.ErrUnavailable) {
			t.Fatalf("the exchange answered %v, want temporarily_unavailable", err)
		}
		if rows := f.auditor.rows(); len(rows) != 0 {
			t.Errorf("a dependency failure wrote audit rows: %v", rows)
		}
	})
}

// TestTheAccountMustBeAnEnabledServiceAccount checks each refusal of the account
// the resolver returned, and a dependency failure as its own class.
func TestTheAccountMustBeAnEnabledServiceAccount(t *testing.T) {
	cases := []struct {
		name     string
		account  authn.AccountID
		services map[authn.AccountID]authn.ServiceAccount
	}{
		{
			name:    "a user account",
			account: "acct-user",
			services: map[authn.AccountID]authn.ServiceAccount{
				"acct-user": {
					Account: authn.Account{ID: "acct-user", Kind: authn.KindUser, Status: authn.StatusActive},
					Tenant:  "tenant-1",
				},
			},
		},
		{
			name:    "an account the store does not hold",
			account: "acct-user",
			services: map[authn.AccountID]authn.ServiceAccount{
				"acct-1": serviceAccountWith("acct-1", authn.StatusActive, "tenant-1"),
			},
		},
		{
			name:    "an account that is not there",
			account: "acct-missing",
			services: map[authn.AccountID]authn.ServiceAccount{
				"acct-1": serviceAccountWith("acct-1", authn.StatusActive, "tenant-1"),
			},
		},
		{
			name:    "a disabled service account",
			account: "acct-1",
			services: map[authn.AccountID]authn.ServiceAccount{
				"acct-1": serviceAccountWith("acct-1", authn.StatusDisabled, "tenant-1"),
			},
		},
		{
			name:    "a deleted service account",
			account: "acct-1",
			services: map[authn.AccountID]authn.ServiceAccount{
				"acct-1": serviceAccountWith("acct-1", authn.StatusDeleted, "tenant-1"),
			},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newExchangeFixture(t)
			f.p.resolver = resolverFunc(func(context.Context, authn.Workload) (authn.WorkloadGrant, error) {
				return authn.WorkloadGrant{Account: c.account, Attributes: map[string]string{"job": "42"}}, nil
			})
			f.serviceAccounts.services = c.services
			_, err := f.exchange(t)
			if !errors.Is(err, authn.ErrWorkloadRejected) {
				t.Fatalf("the exchange answered %v, want ErrWorkloadRejected", err)
			}
			rows := f.auditor.rows()
			if len(rows) != 1 || rows[0].Outcome != outcomeAccount {
				t.Fatalf("the audit rows are %v, want one with the account outcome", rows)
			}
			if len(f.sessions.created) != 0 || len(f.tokens.issued) != 0 {
				t.Error("a refused account created a session or a token")
			}
		})
	}

	t.Run("an identifier the format refuses", func(t *testing.T) {
		f := newExchangeFixture(t)
		f.p.resolver = resolverFunc(func(context.Context, authn.Workload) (authn.WorkloadGrant, error) {
			return authn.WorkloadGrant{Account: "static.root", Attributes: map[string]string{"job": "42"}}, nil
		})
		f.serviceAccounts.err = authn.ErrInvalidAccountID
		_, err := f.exchange(t)
		if !errors.Is(err, authn.ErrWorkloadRejected) {
			t.Fatalf("the exchange answered %v, want ErrWorkloadRejected", err)
		}
		rows := f.auditor.rows()
		if len(rows) != 1 || rows[0].Outcome != outcomeAccount {
			t.Fatalf("the audit rows are %v, want one with the account outcome", rows)
		}
		if len(f.sessions.created) != 0 || len(f.tokens.issued) != 0 {
			t.Error("a refused account created a session or a token")
		}
	})

	t.Run("an unavailable account store", func(t *testing.T) {
		f := newExchangeFixture(t)
		f.serviceAccounts.err = fmt.Errorf("%w: the database is gone", authn.ErrUnavailable)
		_, err := f.exchange(t)
		if !errors.Is(err, authn.ErrUnavailable) {
			t.Fatalf("the exchange answered %v, want temporarily_unavailable", err)
		}
		if rows := f.auditor.rows(); len(rows) != 0 {
			t.Errorf("an unavailable store wrote audit rows: %v", rows)
		}
	})
}

// TestAHostGrantTheSessionCannotHoldIsAHandlerDefect checks the two host
// defects: attributes beyond the bounds and an owning tenant without the shape.
// Both are plain errors, so the token endpoint answers temporarily_unavailable
// and logs at Error.
func TestAHostGrantTheSessionCannotHoldIsAHandlerDefect(t *testing.T) {
	tooMany := make(map[string]string, 9)
	for i := range 9 {
		tooMany[fmt.Sprintf("k%d", i)] = "v"
	}
	cases := []struct {
		name  string
		setup func(*exchangeFixture)
	}{
		{"attributes beyond the bounds", func(f *exchangeFixture) {
			f.p.resolver = resolverFunc(func(context.Context, authn.Workload) (authn.WorkloadGrant, error) {
				return authn.WorkloadGrant{Account: "acct-1", Attributes: tooMany}, nil
			})
		}},
		{"an owning tenant without the shape", func(f *exchangeFixture) {
			f.serviceAccounts.services["acct-1"] = serviceAccountWith("acct-1", authn.StatusActive, "tenant one")
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newExchangeFixture(t)
			c.setup(f)
			_, err := f.exchange(t)
			if err == nil {
				t.Fatal("the exchange accepted the defective grant")
			}
			for _, sentinel := range []error{
				grant.ErrInvalidRequest, authn.ErrInvalidTarget, authn.ErrTokenInvalid,
				authn.ErrWorkloadRejected, authn.ErrUnavailable, authn.ErrNoSigningKey,
			} {
				if errors.Is(err, sentinel) {
					t.Errorf("the defect wraps %v, so the endpoint maps it as a refusal rather than a defect", sentinel)
				}
			}
			if len(f.sessions.created) != 0 || len(f.tokens.issued) != 0 || len(f.auditor.rows()) != 0 {
				t.Error("a defective grant created a session, a token, or an audit row")
			}
		})
	}
}

// TestAFailedIssueRevokesTheNewSession checks the issue-failed revocation.
func TestAFailedIssueRevokesTheNewSession(t *testing.T) {
	f := newExchangeFixture(t)
	f.tokens.err = authn.ErrNoSigningKey
	_, err := f.exchange(t)
	if !errors.Is(err, authn.ErrNoSigningKey) {
		t.Fatalf("the exchange answered %v, want the issue failure", err)
	}
	if len(f.sessions.revoked) != 1 || f.sessions.revoked[0] != "sess-1" {
		t.Fatalf("the handler revoked %v, want the new session", f.sessions.revoked)
	}
	if len(f.sessions.reasons) != 1 || f.sessions.reasons[0] != authn.ReasonIssueFailed {
		t.Errorf("the revocation reason is %v, want issue-failed", f.sessions.reasons)
	}
	if rows := f.auditor.rows(); len(rows) != 0 {
		t.Errorf("a failed issue wrote audit rows: %v", rows)
	}
}

// TestAFailedSessionCreateIssuesNothing checks that no token is issued and no
// session is revoked when the session was never created.
func TestAFailedSessionCreateIssuesNothing(t *testing.T) {
	f := newExchangeFixture(t)
	f.sessions.createErr = fmt.Errorf("%w: the database is gone", authn.ErrUnavailable)
	_, err := f.exchange(t)
	if !errors.Is(err, authn.ErrUnavailable) {
		t.Fatalf("the exchange answered %v, want temporarily_unavailable", err)
	}
	if len(f.tokens.issued) != 0 || len(f.sessions.revoked) != 0 {
		t.Error("a failed session create issued a token or revoked a session")
	}
}

// TestTheExchangeReadsTheAccessTTLByPath checks that the session and the token
// take the setting's value, and that a value outside its domain falls back to
// the declared default.
func TestTheExchangeReadsTheAccessTTLByPath(t *testing.T) {
	t.Run("a configured value", func(t *testing.T) {
		f := newExchangeFixture(t)
		f.p.settings = ttlStore{ttl: 20 * time.Minute}
		if _, err := f.exchange(t); err != nil {
			t.Fatalf("exchanging: %v", err)
		}
		if f.sessions.created[0].AbsoluteTTL != 20*time.Minute || f.tokens.issued[0].TTL != 20*time.Minute {
			t.Errorf("the session period and token TTL are %v/%v, want 20m",
				f.sessions.created[0].AbsoluteTTL, f.tokens.issued[0].TTL)
		}
	})

	t.Run("a value outside the domain", func(t *testing.T) {
		f := newExchangeFixture(t)
		f.p.settings = ttlStore{ttl: 2 * time.Hour}
		if _, err := f.exchange(t); err != nil {
			t.Fatalf("exchanging: %v", err)
		}
		if f.sessions.created[0].AbsoluteTTL != accessTTLDefault || f.tokens.issued[0].TTL != accessTTLDefault {
			t.Errorf("the session period and token TTL are %v/%v, want the default %v",
				f.sessions.created[0].AbsoluteTTL, f.tokens.issued[0].TTL, accessTTLDefault)
		}
	})
}

// TestTheExchangeWithoutAuditStillSucceeds checks that audit is optional.
func TestTheExchangeWithoutAuditStillSucceeds(t *testing.T) {
	f := newExchangeFixture(t)
	f.p.audit = nil
	if _, err := f.exchange(t); err != nil {
		t.Fatalf("exchanging without an audit capability: %v", err)
	}
}

// TestAResolverErrorKeepsNoPublicSentinel checks that a resolver failure other
// than a rejection answers unavailable whatever sentinel it wraps, and writes
// no audit row.
func TestAResolverErrorKeepsNoPublicSentinel(t *testing.T) {
	for _, inner := range []error{authn.ErrInvalidGrant, authn.ErrTokenInvalid, authn.ErrInvalidTarget} {
		t.Run(inner.Error(), func(t *testing.T) {
			f := newExchangeFixture(t)
			f.p.resolver = resolverFunc(func(context.Context, authn.Workload) (authn.WorkloadGrant, error) {
				return authn.WorkloadGrant{}, fmt.Errorf("host: %w", inner)
			})
			_, err := f.exchange(t)
			if !errors.Is(err, authn.ErrUnavailable) {
				t.Fatalf("the exchange answered %v, want temporarily_unavailable", err)
			}
			if errors.Is(err, inner) {
				t.Errorf("the refusal still matches %v, so the endpoint maps it as a refusal", inner)
			}
			if !strings.Contains(err.Error(), "host:") {
				t.Errorf("the refusal %q does not keep the host's text", err)
			}
			if rows := f.auditor.rows(); len(rows) != 0 {
				t.Errorf("a resolver dependency failure wrote audit rows: %v", rows)
			}
		})
	}
}

// TestTheAccessTTLIsReadByTheLiteralPath checks that the token setting is read
// by the path the token module declares, not one this package agrees with itself
// on.
func TestTheAccessTTLIsReadByTheLiteralPath(t *testing.T) {
	f := newExchangeFixture(t)
	f.p.settings = literalTTLStore{key: "authn.token.access-ttl", ttl: 20 * time.Minute}
	if _, err := f.exchange(t); err != nil {
		t.Fatalf("exchanging: %v", err)
	}
	if got := f.tokens.issued[0].TTL; got != 20*time.Minute {
		t.Errorf("the token TTL is %v, want the setting's 20m", got)
	}
}

// TestAnUnreachableIssuerAtTheExchangeWritesNoRow checks that a discovery
// failure answers unavailable and records nothing in the exchange's audit.
func TestAnUnreachableIssuerAtTheExchangeWritesNoRow(t *testing.T) {
	f := newExchangeFixture(t)
	f.issuer.setDiscoveryStatus(http.StatusInternalServerError)
	_, err := f.exchange(t)
	if !errors.Is(err, authn.ErrUnavailable) {
		t.Fatalf("the exchange answered %v, want temporarily_unavailable", err)
	}
	if rows := f.auditor.rows(); len(rows) != 0 {
		t.Errorf("an unreachable issuer wrote audit rows: %v", rows)
	}
}

// TestAnIssuerIsMatchedVerbatim checks that a declared issuer is matched by the
// exact string: another case of the scheme and an extra path segment are both
// undeclared, refused before any discovery request.
func TestAnIssuerIsMatchedVerbatim(t *testing.T) {
	cases := []struct {
		name string
		iss  func(string) string
	}{
		{"the scheme in upper case", func(iss string) string {
			return strings.Replace(iss, "https://", "HTTPS://", 1)
		}},
		{"an extra path segment", func(iss string) string { return iss + "/extra" }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newExchangeFixture(t)
			claims := f.issuer.claims()
			claims["iss"] = c.iss(f.issuer.issuerURL())
			form := url.Values{
				"subject_token":      {mustSign(t, f.issuer, claims, "rsa")},
				"subject_token_type": {subjectTokenTypeJWT},
			}
			_, err := f.p.exchange(testContext(t), grant.Request{Form: form})
			if !errors.Is(err, authn.ErrTokenInvalid) {
				t.Fatalf("the exchange answered %v, want invalid_request by ErrTokenInvalid", err)
			}
			rows := f.auditor.rows()
			if len(rows) != 1 || rows[0].Outcome != outcomeIssuer {
				t.Fatalf("the audit rows are %v, want one with the issuer outcome", rows)
			}
			if discovery, _ := f.issuer.counts(); discovery != 0 {
				t.Errorf("discovery was fetched %d times, want none", discovery)
			}
		})
	}
}

// TestAnAccountReadFailureOtherThanNotFoundIsUnavailable checks that an account
// read error that is not the account being absent answers unavailable and
// writes no audit row.
func TestAnAccountReadFailureOtherThanNotFoundIsUnavailable(t *testing.T) {
	f := newExchangeFixture(t)
	f.serviceAccounts.err = errors.New("the database is gone")
	_, err := f.exchange(t)
	if !errors.Is(err, authn.ErrUnavailable) {
		t.Fatalf("the exchange answered %v, want temporarily_unavailable", err)
	}
	if errors.Is(err, authn.ErrWorkloadRejected) || errors.Is(err, grant.ErrInvalidRequest) {
		t.Errorf("the failure is classified as invalid_request")
	}
	if rows := f.auditor.rows(); len(rows) != 0 {
		t.Errorf("an account read failure wrote audit rows: %v", rows)
	}
	if len(f.sessions.created) != 0 || len(f.tokens.issued) != 0 {
		t.Error("an account read failure created a session or a token")
	}
}

// TestTheRevocationAndTheAuditRowOutliveTheRequest checks that cancelling the
// request does not stop the revocation or the audit row, which are written on a
// detached context.
func TestTheRevocationAndTheAuditRowOutliveTheRequest(t *testing.T) {
	t.Run("the revocation", func(t *testing.T) {
		f := newExchangeFixture(t)
		ctx, cancel := context.WithCancel(testContext(t))
		defer cancel()
		f.tokens.onIssue = cancel
		f.tokens.err = authn.ErrNoSigningKey
		_, err := f.p.exchange(ctx, grant.Request{Form: f.form(t)})
		if !errors.Is(err, authn.ErrNoSigningKey) {
			t.Fatalf("the exchange answered %v, want the issue failure", err)
		}
		if len(f.sessions.revoked) != 1 || f.sessions.revoked[0] != "sess-1" {
			t.Fatalf("the handler revoked %v, want the new session", f.sessions.revoked)
		}
	})

	t.Run("the audit row", func(t *testing.T) {
		f := newExchangeFixture(t)
		ctx, cancel := context.WithCancel(testContext(t))
		defer cancel()
		f.tokens.onIssue = cancel
		if _, err := f.p.exchange(ctx, grant.Request{Form: f.form(t)}); err != nil {
			t.Fatalf("exchanging: %v", err)
		}
		if rows := f.auditor.rows(); len(rows) != 1 {
			t.Errorf("the exchange wrote %d audit rows, want one", len(rows))
		}
	})
}
