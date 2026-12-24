package serviceaccount

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/audit"
	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/internal/grant"
	"github.com/vislake/speed/pkg/authn/internal/grant/granttest"
)

type fakeThrottle struct {
	authn.Throttle
	mu          sync.Mutex
	checkRetry  time.Duration
	checkErr    error
	failErr     error
	succeedErr  error
	checkScopes []authn.ThrottleScope
	checkKeys   []string
	failedKeys  []string
	succeeded   []string
}

func (f *fakeThrottle) Check(_ context.Context, scope authn.ThrottleScope, key string) (time.Duration, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.checkScopes = append(f.checkScopes, scope)
	f.checkKeys = append(f.checkKeys, key)
	return f.checkRetry, f.checkErr
}

func (f *fakeThrottle) Fail(_ context.Context, scope authn.ThrottleScope, key string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.checkScopes = append(f.checkScopes, scope)
	f.failedKeys = append(f.failedKeys, key)
	return false, f.failErr
}

func (f *fakeThrottle) Succeed(_ context.Context, scope authn.ThrottleScope, key string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.checkScopes = append(f.checkScopes, scope)
	f.succeeded = append(f.succeeded, key)
	return f.succeedErr
}

type fakeTokens struct {
	authn.Tokens
	mu     sync.Mutex
	issued []authn.IssueToken
	access authn.AccessToken
	err    error
}

func (f *fakeTokens) Issue(_ context.Context, in authn.IssueToken) (authn.AccessToken, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.issued = append(f.issued, in.Clone())
	if f.err != nil {
		return authn.AccessToken{}, f.err
	}
	if f.access.Value != "" {
		return f.access, nil
	}
	return authn.AccessToken{Value: "access-token", ExpiresAt: in.AuthTime.Add(time.Hour)}, nil
}

type exchangeRig struct {
	*harness
	audit    *recordingAudit
	throttle *fakeThrottle
	tokens   *fakeTokens
}

func newExchangeRig(t *testing.T) *exchangeRig {
	t.Helper()
	h := newHarness(t)
	r := &exchangeRig{harness: h, audit: &recordingAudit{}, throttle: &fakeThrottle{}, tokens: &fakeTokens{}}
	h.p.audit = r.audit
	h.p.throttle = r.throttle
	h.p.tokens = r.tokens
	return r
}

// TestExchangeSuccessUsesServiceSessionAndBoundTenant checks a successful exchange creates a service session bound to the account tenant.
func TestExchangeSuccessUsesServiceSessionAndBoundTenant(t *testing.T) {
	r := newExchangeRig(t)
	ctx := context.Background()
	r.addService("svc-a", tenantA, authn.StatusActive)
	expiry := r.clock.read().Add(24 * time.Hour)
	secretID, secret, err := r.p.CreateServiceSecret(ctx, "svc-a", "", "deploy", &expiry)
	if err != nil {
		t.Fatalf("creating secret: %v", err)
	}
	response, err := r.p.handleClientCredentials(ctx, grant.Request{ClientID: "svc-a", ClientSecret: secret})
	if err != nil {
		t.Fatalf("handleClientCredentials: %v", err)
	}
	if response.Access.Value == "" || response.Refresh != nil {
		t.Errorf("response = %+v, want an access token and no refresh token", response)
	}
	if len(r.throttle.checkKeys) != 1 || r.throttle.checkKeys[0] != "svc-a" ||
		len(r.throttle.checkScopes) == 0 || r.throttle.checkScopes[0] != authn.ScopeClient {
		t.Errorf("throttle checks = %v scopes %v, want one client check for svc-a", r.throttle.checkKeys, r.throttle.checkScopes)
	}
	if len(r.throttle.failedKeys) != 0 || len(r.throttle.succeeded) != 1 || r.throttle.succeeded[0] != "svc-a" {
		t.Errorf("throttle failures=%v succeeded=%v, want only one success", r.throttle.failedKeys, r.throttle.succeeded)
	}
	if len(r.sessions.forCalls) != 1 {
		t.Fatalf("ForCredential calls = %d, want 1", len(r.sessions.forCalls))
	}
	call := r.sessions.forCalls[0]
	if call.account != "svc-a" || call.credential != secretID || call.boundTenant != tenantA ||
		call.expires == nil || !call.expires.Equal(expiry) {
		t.Errorf("ForCredential call = %+v, want svc-a/%s/tenant-a/expiry %v", call, secretID, expiry)
	}
	if len(r.tokens.issued) != 1 {
		t.Fatalf("Token.Issue calls = %d, want 1", len(r.tokens.issued))
	}
	in := r.tokens.issued[0]
	if in.Account != "svc-a" || in.Session != authn.SessionID("session-"+secretID) || in.BoundTenant != tenantA ||
		in.ClientID != "svc-a" || in.Assurance != authn.AssuranceSingle ||
		len(in.Methods) != 1 || in.Methods[0] != authn.MethodClientSecret ||
		!in.AuthTime.Equal(r.clock.read()) || in.Actor != "" || in.ImpersonationID != "" ||
		in.Scope != "" || in.TTL != 0 {
		t.Errorf("IssueToken = %+v, want account svc-a, session, bound tenant tenant-a, client-secret and single assurance", in)
	}
	entries := r.audit.list()
	if len(entries) != 1 || entries[0].Action != actionSecretExchange || entries[0].Outcome != exchangeOutcomeSuccess ||
		entries[0].Object != audit.AccountObject("svc-a") {
		t.Errorf("exchange audit = %+v, want one success row for svc-a", entries)
	}
	var row secretRow
	if err := r.handle.Where("id = ?", secretID).Take(&row).Error; err != nil {
		t.Fatalf("reading secret row: %v", err)
	}
	if row.LastUsedAt == nil || !row.LastUsedAt.Equal(r.clock.read()) {
		t.Errorf("last_used_at = %v, want %v", row.LastUsedAt, r.clock.read())
	}
}

// TestExchangeRegistersOnlyWhenExchangeIsAccepted checks that the grant is registered only when config accepts exchange.
func TestExchangeRegistersOnlyWhenExchangeIsAccepted(t *testing.T) {
	for _, exchange := range []bool{true, false} {
		registrar := granttest.New()
		p := newProduct(stubDatabase{dialect: "sqlite"}, uses{exchange: exchange})
		p.grants = registrar
		p.registerHandlers()
		_, registered := registrar.Handler(grant.ClientCredentials)
		if registered != exchange {
			t.Errorf("exchange=%v registered=%v, want %v", exchange, registered, exchange)
		}
	}
}

// TestExchangeMissingClientAuthSkipsThrottleAndWritesInvalidAudit checks that missing client authentication skips throttling and audits invalid.
func TestExchangeMissingClientAuthSkipsThrottleAndWritesInvalidAudit(t *testing.T) {
	for _, tc := range []struct {
		name   string
		id     string
		secret string
	}{
		{"neither", "", ""},
		{"only the secret", "", "spd_cs_x"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newExchangeRig(t)
			_, err := r.p.handleClientCredentials(context.Background(), grant.Request{ClientID: tc.id, ClientSecret: tc.secret})
			if !errors.Is(err, grant.ErrInvalidClient) {
				t.Fatalf("error = %v, want grant.ErrInvalidClient", err)
			}
			if len(r.throttle.checkKeys) != 0 || len(r.throttle.failedKeys) != 0 {
				t.Errorf("missing authentication reached the throttle: checks=%v fails=%v", r.throttle.checkKeys, r.throttle.failedKeys)
			}
			entries := r.audit.list()
			if len(entries) != 1 || entries[0].Action != actionSecretExchange ||
				entries[0].Outcome != exchangeOutcomeInvalid || entries[0].Object != "" {
				t.Errorf("audit = %+v, want one invalid row with an empty object", entries)
			}
		})
	}
}

// TestExchangeUnknownClientAndWrongSecretAnswerAlike checks that unknown client and wrong secret answer alike.
func TestExchangeUnknownClientAndWrongSecretAnswerAlike(t *testing.T) {
	r := newExchangeRig(t)
	r.addService("svc-a", tenantA, authn.StatusActive)
	_, secret, err := r.p.CreateServiceSecret(context.Background(), "svc-a", "", "k", nil)
	if err != nil {
		t.Fatalf("creating secret: %v", err)
	}
	_, unknownErr := r.p.handleClientCredentials(context.Background(), grant.Request{ClientID: "svc-unknown", ClientSecret: secret})
	_, wrongErr := r.p.handleClientCredentials(context.Background(), grant.Request{ClientID: "svc-a", ClientSecret: badSecretValue})
	if !errors.Is(unknownErr, grant.ErrInvalidClient) || !errors.Is(wrongErr, grant.ErrInvalidClient) {
		t.Fatalf("errors are %v and %v, want both invalid client", unknownErr, wrongErr)
	}
	if unknownErr.Error() != wrongErr.Error() {
		t.Errorf("unknown client and wrong secret read differently: %q vs %q", unknownErr, wrongErr)
	}
	if len(r.throttle.failedKeys) != 2 || r.throttle.failedKeys[0] != "svc-unknown" || r.throttle.failedKeys[1] != "svc-a" {
		t.Errorf("failedKeys = %v, want svc-unknown then svc-a", r.throttle.failedKeys)
	}
	if len(r.sessions.forCalls) != 0 || len(r.tokens.issued) != 0 {
		t.Errorf("a rejected exchange made a session or token")
	}
	entries := r.audit.list()
	if len(entries) != 2 || entries[0].Outcome != exchangeOutcomeInvalid || entries[0].Object != "" ||
		entries[1].Outcome != exchangeOutcomeInvalid || entries[1].Object != audit.AccountObject("svc-a") {
		t.Errorf("invalid audits = %+v, want empty object for unknown client and account object for svc-a", entries)
	}
}

const badSecretValue = "spd_cs_unknown_credential_value_that_does_not_exist"

// TestExchangeThrottledClientGetsRetryAfterAndSkipsVerification checks the throttle refusal and its retry-after value.
func TestExchangeThrottledClientGetsRetryAfterAndSkipsVerification(t *testing.T) {
	r := newExchangeRig(t)
	r.addService("svc-a", tenantA, authn.StatusActive)
	r.throttle.checkRetry = 30 * time.Second
	_, err := r.p.handleClientCredentials(context.Background(), grant.Request{ClientID: "svc-a", ClientSecret: "whatever"})
	if !errors.Is(err, authn.ErrThrottled) {
		t.Fatalf("error = %v, want ErrThrottled", err)
	}
	var throttled *authn.ThrottledError
	if !errors.As(err, &throttled) || throttled.RetryAfter != 30*time.Second {
		t.Errorf("error = %v, want 30s RetryAfter", err)
	}
	if len(r.throttle.failedKeys) != 0 || len(r.throttle.succeeded) != 0 ||
		len(r.sessions.forCalls) != 0 || len(r.tokens.issued) != 0 {
		t.Errorf("a throttled client reached verification or failure counting")
	}
	entries := r.audit.list()
	if len(entries) != 1 || entries[0].Outcome != exchangeOutcomeThrottled ||
		entries[0].Object != audit.AccountObject("svc-a") {
		t.Errorf("audit = %+v, want one throttled row for svc-a", entries)
	}
}

// TestExchangeRefusesRevokedSessionDisabledAccountAndRevokedSecret checks refusals for revoked sessions, disabled accounts and revoked secrets.
func TestExchangeRefusesRevokedSessionDisabledAccountAndRevokedSecret(t *testing.T) {
	t.Run("revoked session", func(t *testing.T) {
		r := newExchangeRig(t)
		r.addService("svc-a", tenantA, authn.StatusActive)
		_, secret, _ := r.p.CreateServiceSecret(context.Background(), "svc-a", "", "k", nil)
		r.sessions.forErr = authn.ErrSessionRevoked
		_, err := r.p.handleClientCredentials(context.Background(), grant.Request{ClientID: "svc-a", ClientSecret: secret})
		if !errors.Is(err, authn.ErrSessionRevoked) {
			t.Fatalf("error = %v, want ErrSessionRevoked", err)
		}
		if len(r.tokens.issued) != 0 {
			t.Errorf("a revoked session still issued a token")
		}
		entries := r.audit.list()
		if len(entries) != 1 || entries[0].Outcome != exchangeOutcomeRevoked ||
			entries[0].Object != audit.AccountObject("svc-a") {
			t.Errorf("audit = %+v, want one revoked row", entries)
		}
	})
	t.Run("disabled account", func(t *testing.T) {
		r := newExchangeRig(t)
		r.addService("svc-a", tenantA, authn.StatusDisabled)
		_, secret, _ := r.p.CreateServiceSecret(context.Background(), "svc-a", "", "k", nil)
		_, err := r.p.handleClientCredentials(context.Background(), grant.Request{ClientID: "svc-a", ClientSecret: secret})
		if !errors.Is(err, grant.ErrInvalidClient) {
			t.Fatalf("error = %v, want invalid client", err)
		}
		if len(r.throttle.failedKeys) != 1 || len(r.sessions.forCalls) != 0 || len(r.tokens.issued) != 0 {
			t.Errorf("a disabled account reached session or token issue")
		}
		entries := r.audit.list()
		if len(entries) != 1 || entries[0].Outcome != exchangeOutcomeInvalid {
			t.Errorf("audit = %+v, want invalid", entries)
		}
	})
	t.Run("revoked secret", func(t *testing.T) {
		r := newExchangeRig(t)
		r.addService("svc-a", tenantA, authn.StatusActive)
		secretID, secret, _ := r.p.CreateServiceSecret(context.Background(), "svc-a", "", "k", nil)
		if err := r.p.RevokeServiceSecret(context.Background(), "svc-a", secretID); err != nil {
			t.Fatalf("revoking secret: %v", err)
		}
		r.sessions.revokes = nil
		_, err := r.p.handleClientCredentials(context.Background(), grant.Request{ClientID: "svc-a", ClientSecret: secret})
		if !errors.Is(err, grant.ErrInvalidClient) {
			t.Fatalf("error = %v, want invalid client", err)
		}
		if len(r.sessions.forCalls) != 0 || len(r.tokens.issued) != 0 {
			t.Errorf("a revoked secret made a session or token")
		}
		entries := r.audit.list()
		if len(entries) != 1 || entries[0].Outcome != exchangeOutcomeInvalid {
			t.Errorf("audit = %+v, want invalid", entries)
		}
	})
}

// TestExchangeRevocationRacingTheFirstExchangeLeavesNoLiveSession checks that a revocation racing the first exchange revokes its own session.
func TestExchangeRevocationRacingTheFirstExchangeLeavesNoLiveSession(t *testing.T) {
	r := newExchangeRig(t)
	r.addService("svc-a", tenantA, authn.StatusActive)
	secretID, secret, _ := r.p.CreateServiceSecret(context.Background(), "svc-a", "", "k", nil)
	r.sessions.forHook = func() {
		if err := r.handle.Exec("UPDATE "+tableSecrets+" SET revoked_at = ? WHERE account_id = ?",
			r.clock.read(), "svc-a").Error; err != nil {
			t.Errorf("revoking during ForCredential: %v", err)
		}
	}
	_, err := r.p.handleClientCredentials(context.Background(), grant.Request{ClientID: "svc-a", ClientSecret: secret})
	if !errors.Is(err, grant.ErrInvalidClient) {
		t.Fatalf("error = %v, want invalid client", err)
	}
	if len(r.sessions.revokes) != 1 || r.sessions.revokes[0].credentialID != secretID ||
		r.sessions.revokes[0].reason != authn.ReasonAdmin {
		t.Errorf("RevokeCredential calls = %+v, want the secret %s revoked as admin", r.sessions.revokes, secretID)
	}
	if len(r.tokens.issued) != 0 {
		t.Errorf("a token was issued after the secret was revoked")
	}
}

// TestExchangeAuditFailureDoesNotFailAValidExchange checks that a failed best-effort audit leaves a valid exchange successful.
func TestExchangeAuditFailureDoesNotFailAValidExchange(t *testing.T) {
	r := newExchangeRig(t)
	reader := installPresentationMeter(t, r.p)
	r.addService("svc-a", tenantA, authn.StatusActive)
	_, secret, _ := r.p.CreateServiceSecret(context.Background(), "svc-a", "", "k", nil)
	r.audit.failErr = errors.New("audit store down")
	response, err := r.p.handleClientCredentials(context.Background(), grant.Request{ClientID: "svc-a", ClientSecret: secret})
	if err != nil || response.Access.Value == "" {
		t.Fatalf("exchange with failed audit = %+v, %v; want the access token", response, err)
	}
	if !strings.Contains(r.logs.String(), "could not be written") {
		t.Errorf("the failed exchange audit was not logged: %s", r.logs.String())
	}
	points := auditFailurePointsForTest(t, reader)
	if points[false] != 1 || points[true] != 0 {
		t.Errorf("audit write-failure points = %v, want one best-effort failure and no mandatory failure", points)
	}
}

// TestExchangeTouchesLastUsedAtMostOncePerMinute checks that last-used updates at most once per minute.
func TestExchangeTouchesLastUsedAtMostOncePerMinute(t *testing.T) {
	r := newExchangeRig(t)
	ctx := context.Background()
	r.addService("svc-a", tenantA, authn.StatusActive)
	secretID, secret, _ := r.p.CreateServiceSecret(ctx, "svc-a", "", "k", nil)
	first := r.clock.read()
	if _, err := r.p.handleClientCredentials(ctx, grant.Request{ClientID: "svc-a", ClientSecret: secret}); err != nil {
		t.Fatalf("first exchange: %v", err)
	}
	var row secretRow
	if err := r.handle.Where("id = ?", secretID).Take(&row).Error; err != nil {
		t.Fatalf("reading row: %v", err)
	}
	if row.LastUsedAt == nil || !row.LastUsedAt.Equal(first) {
		t.Fatalf("first last_used_at = %v, want %v", row.LastUsedAt, first)
	}
	r.clock.advance(30 * time.Second)
	if _, err := r.p.handleClientCredentials(ctx, grant.Request{ClientID: "svc-a", ClientSecret: secret}); err != nil {
		t.Fatalf("second exchange: %v", err)
	}
	row = secretRow{}
	if err := r.handle.Where("id = ?", secretID).Take(&row).Error; err != nil {
		t.Fatalf("reading row: %v", err)
	}
	if row.LastUsedAt == nil || !row.LastUsedAt.Equal(first) {
		t.Errorf("last_used_at within a minute = %v, want unchanged %v", row.LastUsedAt, first)
	}
	r.clock.advance(40 * time.Second)
	if _, err := r.p.handleClientCredentials(ctx, grant.Request{ClientID: "svc-a", ClientSecret: secret}); err != nil {
		t.Fatalf("third exchange: %v", err)
	}
	row = secretRow{}
	if err := r.handle.Where("id = ?", secretID).Take(&row).Error; err != nil {
		t.Fatalf("reading row: %v", err)
	}
	if row.LastUsedAt == nil || !row.LastUsedAt.Equal(first.Add(70*time.Second)) {
		t.Errorf("last_used_at after the minute = %v, want %v", row.LastUsedAt, first.Add(70*time.Second))
	}
}

// TestExchangeThrottleAndSecretStoreFailuresAreUnavailable checks the
// dependency-failure directions of the exchange.
func TestExchangeThrottleAndSecretStoreFailuresAreUnavailable(t *testing.T) {
	t.Run("back-off check failure", func(t *testing.T) {
		r := newExchangeRig(t)
		r.addService("svc-a", tenantA, authn.StatusActive)
		_, secret, _ := r.p.CreateServiceSecret(context.Background(), "svc-a", "", "k", nil)
		r.throttle.checkErr = errors.New("back-off store down")
		_, err := r.p.handleClientCredentials(context.Background(), grant.Request{ClientID: "svc-a", ClientSecret: secret})
		if !errors.Is(err, authn.ErrUnavailable) {
			t.Fatalf("error = %v, want ErrUnavailable", err)
		}
		if len(r.throttle.checkKeys) != 1 || len(r.throttle.failedKeys) != 0 || len(r.throttle.succeeded) != 0 {
			t.Errorf("throttle checks=%v fails=%v succeeds=%v, want one check and no writes",
				r.throttle.checkKeys, r.throttle.failedKeys, r.throttle.succeeded)
		}
		if len(r.sessions.forCalls) != 0 || len(r.tokens.issued) != 0 || r.audit.calls != 0 {
			t.Errorf("a failed back-off check reached session, token or audit")
		}
	})
	t.Run("secret lookup failure", func(t *testing.T) {
		r := newExchangeRig(t)
		r.addService("svc-a", tenantA, authn.StatusActive)
		if err := r.handle.Exec("DROP TABLE " + tableSecrets).Error; err != nil {
			t.Fatalf("dropping the table: %v", err)
		}
		_, err := r.p.handleClientCredentials(context.Background(), grant.Request{ClientID: "svc-a", ClientSecret: "spd_cs_whatever"})
		if !errors.Is(err, authn.ErrUnavailable) {
			t.Fatalf("error = %v, want ErrUnavailable", err)
		}
		if len(r.throttle.failedKeys) != 0 || len(r.throttle.succeeded) != 0 {
			t.Errorf("a lookup outage counted failures: %v / %v", r.throttle.failedKeys, r.throttle.succeeded)
		}
		if r.audit.calls != 0 || len(r.sessions.forCalls) != 0 || len(r.tokens.issued) != 0 {
			t.Errorf("a lookup outage wrote audit, made a session or issued a token")
		}
	})
}

// TestExchangeAuditObjectIsEmptyForAUserAccount checks the audit object when
// the client identifier names a user account rather than a service account.
func TestExchangeAuditObjectIsEmptyForAUserAccount(t *testing.T) {
	r := newExchangeRig(t)
	r.addUser("acct-user")
	_, err := r.p.handleClientCredentials(context.Background(), grant.Request{ClientID: "acct-user", ClientSecret: "spd_cs_unknown"})
	if !errors.Is(err, grant.ErrInvalidClient) {
		t.Fatalf("error = %v, want invalid client", err)
	}
	entries := r.audit.list()
	if len(entries) != 1 || entries[0].Outcome != exchangeOutcomeInvalid || entries[0].Object != "" {
		t.Errorf("audit = %+v, want one invalid row with an empty object", entries)
	}
}
