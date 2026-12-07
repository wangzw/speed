package authorize

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/internal/grant"
	"github.com/vislake/speed/pkg/kv"
)

const (
	grantCode       = "the-code"
	grantVerifier   = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQ"
	grantRedirect   = "https://example.com/cb"
	grantResource   = "https://api.example.com/mcp"
	grantNewSession = authn.SessionID("session-new")
)

func challengeFor(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func grantForm() url.Values {
	return url.Values{
		"code":          {grantCode},
		"redirect_uri":  {grantRedirect},
		"client_id":     {"example-cli"},
		"code_verifier": {grantVerifier},
		"resource":      {grantResource},
	}
}

type grantSessions struct {
	authn.Sessions
	issued    authn.Issued
	createErr error
	revokeErr error
	onCreate  func()

	mu               sync.Mutex
	created          []authn.NewSession
	revoked          []revocation
	revokedCancelled []bool
}

type revocation struct {
	id     authn.SessionID
	reason string
}

func (f *grantSessions) Create(_ context.Context, in authn.NewSession) (authn.Issued, error) {
	f.mu.Lock()
	f.created = append(f.created, in)
	hook := f.onCreate
	f.mu.Unlock()
	if hook != nil {
		hook()
	}
	return f.issued, f.createErr
}

func (f *grantSessions) Revoke(ctx context.Context, id authn.SessionID, reason string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.revokedCancelled = append(f.revokedCancelled, ctx.Err() != nil)
	f.revoked = append(f.revoked, revocation{id: id, reason: reason})
	return f.revokeErr
}

func (f *grantSessions) revocationContexts() []bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]bool(nil), f.revokedCancelled...)
}

func (f *grantSessions) createdSessions() []authn.NewSession {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]authn.NewSession(nil), f.created...)
}

func (f *grantSessions) revocations() []revocation {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]revocation(nil), f.revoked...)
}

type grantTokens struct {
	authn.Tokens
	access        authn.AccessToken
	refresh       authn.RefreshToken
	newRefreshErr error
	issueErr      error

	mu        sync.Mutex
	issued    []authn.IssueToken
	refreshed []authn.SessionID
}

func (f *grantTokens) NewRefresh(_ context.Context, session authn.SessionID) (authn.RefreshToken, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.refreshed = append(f.refreshed, session)
	return f.refresh, f.newRefreshErr
}

func (f *grantTokens) Issue(_ context.Context, in authn.IssueToken) (authn.AccessToken, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.issued = append(f.issued, in)
	return f.access, f.issueErr
}

func (f *grantTokens) issuedTokens() []authn.IssueToken {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]authn.IssueToken(nil), f.issued...)
}

type grantAccounts struct {
	authn.Accounts
	account authn.Account
	err     error
}

func (f *grantAccounts) Get(context.Context, authn.AccountID) (authn.Account, error) {
	return f.account, f.err
}

type grantRig struct {
	p        *product
	sessions *grantSessions
	tokens   *grantTokens
	accounts *grantAccounts
	audit    *recordingAudit
}

func newGrantRig(t *testing.T) *grantRig {
	t.Helper()
	r := &grantRig{
		sessions: &grantSessions{issued: authn.Issued{ID: grantNewSession}},
		tokens: &grantTokens{
			access:  authn.AccessToken{Value: "access-1"},
			refresh: authn.RefreshToken{Value: "refresh-1"},
		},
		accounts: &grantAccounts{account: authn.Account{
			ID: "acct-1", Kind: authn.KindUser, Status: authn.StatusActive,
		}},
		audit: &recordingAudit{},
	}
	r.p = newEndpointRig(t, func(p *product) {
		p.sessions = r.sessions
		p.tokens = r.tokens
		p.accounts = r.accounts
		p.audit = r.audit
	})
	return r
}

func (r *grantRig) writeRecord(t *testing.T, mutate func(*codeRecord)) {
	t.Helper()
	record := codeRecord{
		Phase:         phaseIssued,
		ClientID:      "example-cli",
		ClientName:    "Example CLI",
		RedirectURI:   grantRedirect,
		CodeChallenge: challengeFor(grantVerifier),
		Resource:      grantResource,
		BoundTenant:   "t-acme",
		Account:       "acct-1",
		Methods:       []authn.Method{authn.MethodPassword},
		Assurance:     authn.AssuranceSingle,
		AuthTime:      time.Unix(1700000000, 0).UTC(),
		Provider:      "password",
		Attributes:    map[string]string{"idp.email": "a@example.com"},
	}
	if mutate != nil {
		mutate(&record)
	}
	if err := r.p.store.writeCode(context.Background(), grantCode, record); err != nil {
		t.Fatalf("writeCode: %v", err)
	}
}

func (r *grantRig) exchange(t *testing.T, form url.Values) (grant.Response, error) {
	t.Helper()
	return r.p.handleCodeGrant(context.Background(), grant.Request{
		Form:   form,
		Client: authn.ClientInfo{IP: "127.0.0.1", UserAgent: "test"},
	})
}

// A valid exchange issues a token pair and records the session facts.
func TestAValidExchangeIssuesATokenPair(t *testing.T) {
	r := newGrantRig(t)
	r.writeRecord(t, func(c *codeRecord) { c.IDPAssured = true })

	response, err := r.exchange(t, grantForm())
	if err != nil {
		t.Fatalf("handleCodeGrant: %v", err)
	}
	if response.Access.Value != "access-1" || response.Refresh == nil || response.Refresh.Value != "refresh-1" {
		t.Fatalf("response = %+v, want the access token and a refresh token", response)
	}
	if response.IssuedType != "" {
		t.Errorf("IssuedType = %q, want empty for an authorization code exchange", response.IssuedType)
	}

	created := r.sessions.createdSessions()
	if len(created) != 1 {
		t.Fatalf("%d sessions created, want 1", len(created))
	}
	session := created[0]
	if session.Kind != authn.SessionToken || session.Account != "acct-1" {
		t.Errorf("the session is %q for %q, want a token session for the account", session.Kind, session.Account)
	}
	if session.OAuthClient.ID != "example-cli" || session.OAuthClient.Name != "Example CLI" {
		t.Errorf("OAuthClient = %+v, want the approved client", session.OAuthClient)
	}
	if session.BoundTenant != "t-acme" {
		t.Errorf("BoundTenant = %q, want t-acme", session.BoundTenant)
	}
	if session.Client.IP != "127.0.0.1" || session.Client.UserAgent != "test" {
		t.Errorf("Client = %+v, want the token request's origin", session.Client)
	}
	if len(session.Methods) != 1 || session.Methods[0] != authn.MethodPassword ||
		session.Assurance != authn.AssuranceSingle || !session.IDPAssured ||
		session.Provider != "password" || session.Attributes["idp.email"] != "a@example.com" ||
		!session.AuthTime.Equal(time.Unix(1700000000, 0)) {
		t.Errorf("the session authentication facts = %+v, want the code record's", session)
	}

	issued := r.tokens.issuedTokens()
	if len(issued) != 1 {
		t.Fatalf("%d tokens issued, want 1", len(issued))
	}
	if issued[0].Account != "acct-1" {
		t.Errorf("IssueToken.Account = %q, want the code record's account acct-1", issued[0].Account)
	}
	if issued[0].ClientID != "example-cli" || issued[0].BoundTenant != "t-acme" || issued[0].Session != grantNewSession {
		t.Errorf("IssueToken = %+v, want the client, the bound tenant and the new session", issued[0])
	}
	if len(issued[0].Methods) != 1 || issued[0].Methods[0] != authn.MethodPassword ||
		issued[0].Assurance != authn.AssuranceSingle || !issued[0].AuthTime.Equal(time.Unix(1700000000, 0)) {
		t.Errorf("the issued token facts = %+v, want the code record's", issued[0])
	}

	record, _, err := r.p.store.loadCode(context.Background(), grantCode)
	if err != nil {
		t.Fatalf("loadCode: %v", err)
	}
	if record.Phase != phaseRedeemed || record.Session != grantNewSession {
		t.Errorf("the record is %q with session %q, want redeemed with the new session", record.Phase, record.Session)
	}
}

// A malformed redemption is invalid_request and touches no record.
func TestAMalformedRequestIsInvalidRequest(t *testing.T) {
	for _, tc := range []struct {
		name string
		form func() url.Values
	}{
		{"missing code", func() url.Values { f := grantForm(); f.Del("code"); return f }},
		{"missing redirect", func() url.Values { f := grantForm(); f.Del("redirect_uri"); return f }},
		{"missing client", func() url.Values { f := grantForm(); f.Del("client_id"); return f }},
		{"missing verifier", func() url.Values { f := grantForm(); f.Del("code_verifier"); return f }},
		{"a short verifier", func() url.Values { f := grantForm(); f.Set("code_verifier", grantVerifier[:42]); return f }},
		{"a long verifier", func() url.Values {
			f := grantForm()
			f.Set("code_verifier", grantVerifier+grantVerifier+grantVerifier+grantVerifier)
			return f
		}},
		{"an illegal verifier character", func() url.Values {
			f := grantForm()
			f.Set("code_verifier", grantVerifier[:42]+"!")
			return f
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newGrantRig(t)
			r.writeRecord(t, nil)
			if _, err := r.exchange(t, tc.form()); !errors.Is(err, grant.ErrInvalidRequest) {
				t.Fatalf("error = %v, want grant.ErrInvalidRequest", err)
			}
			record, _, err := r.p.store.loadCode(context.Background(), grantCode)
			if err != nil || record.Phase != phaseIssued {
				t.Errorf("a malformed request touched the record: phase %q, err %v", record.Phase, err)
			}
		})
	}
}

// A record mismatch spends the code and creates no session.
func TestARecordMismatchSpendsTheCode(t *testing.T) {
	for _, tc := range []struct {
		name    string
		form    func() url.Values
		record  func(*codeRecord)
		account func(*grantAccounts)
	}{
		{name: "another client", form: func() url.Values { f := grantForm(); f.Set("client_id", "other"); return f }},
		{name: "another redirect", form: func() url.Values { f := grantForm(); f.Set("redirect_uri", "https://example.com/other"); return f }},
		{name: "another verifier", form: func() url.Values {
			f := grantForm()
			f.Set("code_verifier", "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopq")
			return f
		}},
		{name: "the challenge as the verifier", form: func() url.Values {
			f := grantForm()
			f.Set("code_verifier", challengeFor(grantVerifier))
			return f
		}},
		{
			name:    "an unknown account",
			account: func(a *grantAccounts) { a.err = authn.ErrAccountNotFound },
		},
		{
			name:    "a disabled account",
			account: func(a *grantAccounts) { a.account.Status = authn.StatusDisabled },
		},
		{
			name:    "a service account",
			account: func(a *grantAccounts) { a.account.Kind = authn.KindService },
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newGrantRig(t)
			r.writeRecord(t, tc.record)
			if tc.account != nil {
				tc.account(r.accounts)
			}
			form := grantForm()
			if tc.form != nil {
				form = tc.form()
			}
			if _, err := r.exchange(t, form); !errors.Is(err, authn.ErrInvalidGrant) {
				t.Fatalf("error = %v, want ErrInvalidGrant", err)
			}
			record, _, err := r.p.store.loadCode(context.Background(), grantCode)
			if err != nil || record.Phase != phaseSpent {
				t.Errorf("the record is %q (err %v), want spent", record.Phase, err)
			}
			if len(r.sessions.createdSessions()) != 0 {
				t.Error("a mismatched redemption created a session")
			}
		})
	}
}

// A resource outside the record or the audience is invalid_target.
func TestAResourceMismatchIsInvalidTarget(t *testing.T) {
	t.Run("the record's resource differs", func(t *testing.T) {
		r := newGrantRig(t)
		r.writeRecord(t, nil)
		form := grantForm()
		form.Set("resource", "https://api.example.com/other")
		if _, err := r.exchange(t, form); !errors.Is(err, authn.ErrInvalidTarget) {
			t.Fatalf("error = %v, want ErrInvalidTarget", err)
		}
		record, _, _ := r.p.store.loadCode(context.Background(), grantCode)
		if record.Phase != phaseSpent {
			t.Errorf("phase = %q, want spent", record.Phase)
		}
	})
	t.Run("the request names a resource outside the audience", func(t *testing.T) {
		r := newGrantRig(t)
		r.writeRecord(t, func(rec *codeRecord) { rec.Resource = "" })
		form := grantForm()
		form.Set("resource", "https://elsewhere.example/api")
		if _, err := r.exchange(t, form); !errors.Is(err, authn.ErrInvalidTarget) {
			t.Fatalf("error = %v, want ErrInvalidTarget", err)
		}
	})
	t.Run("the request names a resource within the audience", func(t *testing.T) {
		r := newGrantRig(t)
		r.writeRecord(t, func(rec *codeRecord) { rec.Resource = "" })
		if _, err := r.exchange(t, grantForm()); err != nil {
			t.Fatalf("handleCodeGrant: %v", err)
		}
	})
	t.Run("the request names no resource", func(t *testing.T) {
		r := newGrantRig(t)
		r.writeRecord(t, func(rec *codeRecord) { rec.Resource = "" })
		form := grantForm()
		form.Del("resource")
		if _, err := r.exchange(t, form); err != nil {
			t.Fatalf("handleCodeGrant: %v", err)
		}
	})
}

// A second redemption of a redeemed code revokes the first session and audits it.
func TestASecondRedemptionRevokesTheFirstSession(t *testing.T) {
	r := newGrantRig(t)
	r.writeRecord(t, nil)
	if _, err := r.exchange(t, grantForm()); err != nil {
		t.Fatalf("the first exchange: %v", err)
	}
	if _, err := r.exchange(t, grantForm()); !errors.Is(err, authn.ErrInvalidGrant) {
		t.Fatalf("the second exchange: %v, want ErrInvalidGrant", err)
	}
	revoked := r.sessions.revocations()
	if len(revoked) != 1 || revoked[0].id != grantNewSession || revoked[0].reason != authn.ReasonCodeReuse {
		t.Fatalf("revocations = %+v, want the first session revoked with code-reuse", revoked)
	}
	entries := r.audit.recorded()
	if len(entries) != 1 {
		t.Fatalf("%d audit entries, want 1", len(entries))
	}
	if entries[0].Action != actionCodeReuse || entries[0].Object != string(grantNewSession) ||
		entries[0].Outcome != outcomeDetected || entries[0].Detail["client_id"] != "example-cli" {
		t.Errorf("audit entry = %+v, want the code-reuse row naming the first session and the client", entries[0])
	}
}

// A redemption during an exchange is invalid_grant and marks the record reused.
func TestAReuseDuringExchangingIsInvalidGrant(t *testing.T) {
	r := newGrantRig(t)
	r.writeRecord(t, nil)
	if _, _, state, err := r.p.store.beginExchange(context.Background(), grantCode); err != nil || state != exchangeWon {
		t.Fatalf("beginExchange = (%v, %v), want won", state, err)
	}
	if _, err := r.exchange(t, grantForm()); !errors.Is(err, authn.ErrInvalidGrant) {
		t.Fatalf("the exchange: %v, want ErrInvalidGrant", err)
	}
	record, _, _ := r.p.store.loadCode(context.Background(), grantCode)
	if record.Phase != phaseReused {
		t.Errorf("phase = %q, want reused", record.Phase)
	}
	if len(r.sessions.createdSessions()) != 0 {
		t.Error("a redemption during an exchange created a session")
	}
}

// A finish that loses the swap revokes the session it created.
func TestAReuseDuringExchangingRevokesTheNewSession(t *testing.T) {
	r := newGrantRig(t)
	r.writeRecord(t, nil)
	r.sessions.onCreate = func() {
		// A second redemption arrives while this exchange is between creating
		// its session and recording the outcome.
		if _, _, _, err := r.p.store.beginExchange(context.Background(), grantCode); err != nil {
			t.Errorf("the concurrent exchange: %v", err)
		}
	}
	if _, err := r.exchange(t, grantForm()); !errors.Is(err, authn.ErrInvalidGrant) {
		t.Fatalf("error = %v, want ErrInvalidGrant", err)
	}
	revoked := r.sessions.revocations()
	if len(revoked) != 1 || revoked[0].id != grantNewSession || revoked[0].reason != authn.ReasonCodeReuse {
		t.Fatalf("revocations = %+v, want the new session revoked with code-reuse", revoked)
	}
	entries := r.audit.recorded()
	if len(entries) != 1 || entries[0].Action != actionCodeReuse || entries[0].Object != string(grantNewSession) {
		t.Fatalf("audit entries = %+v, want the code-reuse row naming the new session", entries)
	}
}

// A token issue failure revokes the session it created.
func TestAnIssueFailureRevokesTheSession(t *testing.T) {
	t.Run("no signing key", func(t *testing.T) {
		r := newGrantRig(t)
		r.tokens.issueErr = authn.ErrNoSigningKey
		r.writeRecord(t, nil)
		if _, err := r.exchange(t, grantForm()); !errors.Is(err, authn.ErrNoSigningKey) {
			t.Fatalf("error = %v, want ErrNoSigningKey", err)
		}
		revoked := r.sessions.revocations()
		if len(revoked) != 1 || revoked[0].reason != authn.ReasonIssueFailed {
			t.Fatalf("revocations = %+v, want the new session revoked with issue-failed", revoked)
		}
	})
	t.Run("no refresh token", func(t *testing.T) {
		r := newGrantRig(t)
		r.tokens.newRefreshErr = authn.ErrInvalidGrant
		r.writeRecord(t, nil)
		if _, err := r.exchange(t, grantForm()); !errors.Is(err, authn.ErrUnavailable) {
			t.Fatalf("error = %v, want ErrUnavailable", err)
		}
		if revoked := r.sessions.revocations(); len(revoked) != 1 || revoked[0].reason != authn.ReasonIssueFailed {
			t.Fatalf("revocations = %+v, want issue-failed", revoked)
		}
	})
	t.Run("no session", func(t *testing.T) {
		r := newGrantRig(t)
		r.sessions.createErr = errors.New("db is down")
		r.writeRecord(t, nil)
		if _, err := r.exchange(t, grantForm()); !errors.Is(err, authn.ErrUnavailable) {
			t.Fatalf("error = %v, want ErrUnavailable", err)
		}
		if len(r.sessions.revocations()) != 0 {
			t.Error("a failed Create revoked a session that was never made")
		}
	})
}

// A finish outage revokes the session it created.
func TestAFinishOutageRevokesTheSession(t *testing.T) {
	r := newGrantRig(t)
	r.writeRecord(t, nil)
	r.p.store = newStore(&secondCASFails{KV: r.p.store.kv})
	if _, err := r.exchange(t, grantForm()); !errors.Is(err, authn.ErrUnavailable) {
		t.Fatalf("error = %v, want ErrUnavailable", err)
	}
	if revoked := r.sessions.revocations(); len(revoked) != 1 || revoked[0].reason != authn.ReasonIssueFailed {
		t.Fatalf("revocations = %+v, want issue-failed", revoked)
	}
}

// exchangeHookKey tags the context whose compare-and-swap calls run the hooks.
type exchangeHookKey struct{}

// exchangeHookKV runs the n-th hook before the n-th compare-and-swap made under
// a context tagged exchangeHookKey.
type exchangeHookKV struct {
	kv.KV
	mu    sync.Mutex
	n     int
	hooks map[int]func()
}

func (h *exchangeHookKV) CompareAndSwap(ctx context.Context, key string, old, next []byte) (bool, error) {
	if ctx.Value(exchangeHookKey{}) == "A" {
		h.mu.Lock()
		h.n++
		hook := h.hooks[h.n]
		h.mu.Unlock()
		if hook != nil {
			hook()
		}
	}
	return h.KV.CompareAndSwap(ctx, key, old, next)
}

// TestALostSecondSwapStillRevokesTheRedeemedSession holds that a redemption
// which loses the issued and the exchanging swaps still re-reads to the
// redeemed record and revokes the session the winner created.
func TestALostSecondSwapStillRevokesTheRedeemedSession(t *testing.T) {
	r := newGrantRig(t)
	r.writeRecord(t, nil)
	hooked := &exchangeHookKV{KV: r.p.store.kv}
	r.p.store = newStore(hooked)
	bg := context.Background()
	var recB codeRecord
	var rawB []byte
	hooked.hooks = map[int]func(){
		1: func() {
			rec, raw, state, err := r.p.store.beginExchange(bg, grantCode)
			if err != nil || state != exchangeWon {
				t.Fatalf("the concurrent begin: %v %v", state, err)
			}
			recB, rawB = rec, raw
		},
		2: func() {
			ok, err := r.p.store.finishExchange(bg, grantCode, rawB, recB, "session-B")
			if err != nil || !ok {
				t.Fatalf("the concurrent finish: %v %v", ok, err)
			}
		},
	}
	ctx := context.WithValue(bg, exchangeHookKey{}, "A")
	if _, err := r.p.handleCodeGrant(ctx, grant.Request{
		Form:   grantForm(),
		Client: authn.ClientInfo{IP: "127.0.0.1", UserAgent: "test"},
	}); !errors.Is(err, authn.ErrInvalidGrant) {
		t.Fatalf("error = %v, want ErrInvalidGrant", err)
	}
	revoked := r.sessions.revocations()
	if len(revoked) != 1 || revoked[0].id != "session-B" || revoked[0].reason != authn.ReasonCodeReuse {
		t.Fatalf("revocations = %+v, want session-B revoked with code-reuse", revoked)
	}
	entries := r.audit.recorded()
	if len(entries) != 1 || entries[0].Action != actionCodeReuse || entries[0].Object != "session-B" {
		t.Fatalf("audit entries = %+v, want one code-reuse row naming session-B", entries)
	}
}

// TestRevocationRunsOnAContextDetachedFromTheRequest holds that a cancelled
// request context does not cancel the revocation.
func TestRevocationRunsOnAContextDetachedFromTheRequest(t *testing.T) {
	r := newGrantRig(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r.p.revokeSession(ctx, "session-x", authn.ReasonCodeReuse)
	if revoked := r.sessions.revocations(); len(revoked) != 1 || revoked[0].id != "session-x" {
		t.Fatalf("revocations = %+v, want session-x revoked", revoked)
	}
	if contexts := r.sessions.revocationContexts(); len(contexts) != 1 || contexts[0] {
		t.Fatalf("the revocation saw a cancelled context: %v", contexts)
	}
}

// TestTheCodeReuseAuditRunsOnAContextDetachedFromTheRequest holds that a
// cancelled request context does not stop the code-reuse audit row.
func TestTheCodeReuseAuditRunsOnAContextDetachedFromTheRequest(t *testing.T) {
	r := newGrantRig(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r.p.auditCodeReuse(ctx, "example-cli", grantNewSession)
	entries := r.audit.recorded()
	if len(entries) != 1 {
		t.Fatalf("%d audit entries, want the code-reuse row written on a detached context", len(entries))
	}
	if entries[0].Action != actionCodeReuse || entries[0].Object != string(grantNewSession) {
		t.Errorf("audit entry = %+v, want the code-reuse row naming the session", entries[0])
	}
}

// secondCASFails fails the second compare-and-swap the store makes, so the
// record advances to exchanging and the finishing swap fails.
type secondCASFails struct {
	kv.KV
	mu sync.Mutex
	n  int
}

func (f *secondCASFails) CompareAndSwap(ctx context.Context, key string, old, next []byte) (bool, error) {
	f.mu.Lock()
	f.n++
	call := f.n
	f.mu.Unlock()
	if call == 2 {
		return false, errors.New("the store is down")
	}
	return f.KV.CompareAndSwap(ctx, key, old, next)
}
