package manager

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/clock/clocktest"
	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/credential/internal/oauthtest"
	"github.com/vislake/speed/pkg/log"
	"github.com/vislake/speed/pkg/tenant"
)

// authTokenHook is a BeforeToken a case can set and clear while the fake
// provider runs.
type authTokenHook struct {
	fn atomic.Pointer[func(grant string)]
}

func (h *authTokenHook) set(fn func(grant string)) {
	if fn == nil {
		h.fn.Store(nil)
		return
	}
	h.fn.Store(&fn)
}

func (h *authTokenHook) before(grant string) {
	if fn := h.fn.Load(); fn != nil {
		(*fn)(grant)
	}
}

// authDeleteSessionOn returns a hook that deletes session id across tenants
// before the provider answers a token request of grant.
func (f *authFixture) authDeleteSessionOn(t *testing.T, grant, id string) func(string) {
	t.Helper()
	database := f.tm.database.DB().WithContext(tenant.CrossTenant(context.Background()))
	return func(g string) {
		if g != grant {
			return
		}
		if err := database.Exec("DELETE FROM "+authSessionsTable+" WHERE id = ?", id).Error; err != nil {
			t.Errorf("deleting session %s: %v", id, err)
		}
	}
}

// consent begins a code flow for r and has the fake approve it for account,
// returning the session and the authorization code.
func (f *authFixture) consent(t *testing.T, r credential.AuthRequest, account string) (credential.AuthSession, string) {
	t.Helper()
	s, err := f.tm.m.Begin(f.ctx, r)
	if err != nil {
		t.Fatalf("Begin: %v", err)
	}
	return s, f.fake.ConsentURL(s.URL, account)
}

// authorize runs a whole code flow for r and returns the credential.
func (f *authFixture) authorize(t *testing.T, r credential.AuthRequest, account string) credential.Credential {
	t.Helper()
	s, code := f.consent(t, r, account)
	c, err := f.tm.m.Complete(f.ctx, r.Owner, s.State, code)
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}
	return c
}

// credentials returns every credential row of every tenant, decrypted.
func (f *authFixture) credentials(t *testing.T) []credentialRow {
	t.Helper()
	var rows []credentialRow
	if err := f.tm.database.session(t).Order("id").Find(&rows).Error; err != nil {
		t.Fatalf("reading the credential rows: %v", err)
	}
	return rows
}

// credential returns credential row id of any tenant, decrypted.
func (f *authFixture) credential(t *testing.T, id string) credentialRow {
	t.Helper()
	var row credentialRow
	if err := f.tm.database.session(t).Where("id = ?", id).Take(&row).Error; err != nil {
		t.Fatalf("reading credential %s: %v", id, err)
	}
	return row
}

// authColumns decodes the original state and the shared value of row.
func authColumns(t *testing.T, row credentialRow) (state, value map[string][]byte) {
	t.Helper()
	state, err := decodeObject[[]byte](row.ID, "fields", row.Fields)
	if err != nil {
		t.Fatal(err)
	}
	if value, err = decodeObject[[]byte](row.ID, "value", row.Value); err != nil {
		t.Fatal(err)
	}
	return state, value
}

// authCheckNoMarker fails the case when err repeats a provider's answer.
func authCheckNoMarker(t *testing.T, what string, err error) {
	t.Helper()
	if err != nil && strings.Contains(err.Error(), oauthtest.BodyMarker) {
		t.Errorf("%s: the error repeats the provider's answer: %v", what, err)
	}
}

// authCheckFailed fails the case unless session id has failed for reason.
func (f *authFixture) authCheckFailed(t *testing.T, id, reason string) {
	t.Helper()
	row := f.session(t, id)
	if row.Status != string(credential.AuthFailed) || row.Reason != reason || row.ClaimHolder != "" || row.ClaimUntil != nil {
		t.Errorf("session %s is %s for %q with claim %q, want failed for %q and unclaimed",
			id, row.Status, row.Reason, row.ClaimHolder, reason)
	}
}

// authCheckPending fails the case unless session id is pending and unclaimed.
func (f *authFixture) authCheckPending(t *testing.T, id string) {
	t.Helper()
	row := f.session(t, id)
	if row.Status != string(credential.AuthPending) || row.ClaimHolder != "" || row.ClaimUntil != nil {
		t.Errorf("session %s is %s with claim %q, want pending and unclaimed", id, row.Status, row.ClaimHolder)
	}
}

// TestCompleteCodeFlow checks that completing a code flow stores a valid oauth
// credential whose original holds the provider and the refresh token and
// whose shared value holds the access token issued on the manager's clock,
// completes the session, and that completing it again returns the same
// credential without another token request.
func TestCompleteCodeFlow(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newAuthFixture(t, e, oauthtest.Options{AccessTTL: 30 * time.Minute}, nil)
		r := authRequest(credential.FlowCode, "alice")
		r.Description = "work account"
		r.Unattended = true
		s, code := f.consent(t, r, "octocat")
		got, err := f.tm.m.Complete(f.ctx, credential.Owner{User: "alice"}, s.State, code)
		if err != nil {
			t.Fatalf("Complete: %v", err)
		}
		if got.ID == "" || got.Owner.User != "alice" || got.Name != "login" || got.Kind != kindOAuth ||
			got.Form != credential.FormValue || got.Provider != authTestProvider || got.Version != 1 ||
			got.State != credential.StateValid || got.Account != "octocat" || got.Description != "work account" ||
			!got.Unattended || got.CreatedBy != "alice" || got.ExpiresAt != nil {
			t.Errorf("Complete = %+v, want alice's valid oauth credential login of octocat without a deadline", got)
		}

		row := f.credential(t, got.ID)
		state, value := authColumns(t, row)
		if string(state["provider"]) != authTestProvider || len(state["refresh_token"]) == 0 || len(state) != 2 {
			t.Errorf("the original holds the keys %v, want provider and refresh_token", slices.Sorted(maps.Keys(state)))
		}
		access := string(value["access_token"])
		if access == "" || string(value["token_type"]) != "Bearer" || len(value) != 2 || !f.fake.TokenValid(access) {
			t.Errorf("the shared value holds the keys %v, want a valid access_token and token_type Bearer",
				slices.Sorted(maps.Keys(value)))
		}
		issued := testEpoch.UnixMilli()
		expires := testEpoch.Add(30 * time.Minute).UnixMilli()
		if row.ValueIssuedAt == nil || *row.ValueIssuedAt != issued || row.ValueExpiresAt == nil || *row.ValueExpiresAt != expires {
			t.Errorf("the value is issued at %v and expires at %v, want %d and %d",
				row.ValueIssuedAt, row.ValueExpiresAt, issued, expires)
		}
		view := fmt.Sprintf("%+v", got)
		for _, secret := range []string{access, string(state["refresh_token"]), code, s.State} {
			if strings.Contains(view, secret) {
				t.Errorf("the view carries a secret: %s", view)
			}
		}

		session := f.session(t, s.ID)
		if session.Status != string(credential.AuthCompleted) || session.CredentialID != got.ID || session.ClaimHolder != "" {
			t.Errorf("the session is %s with credential %q and claim %q, want completed with %s and unclaimed",
				session.Status, session.CredentialID, session.ClaimHolder, got.ID)
		}
		if n := f.fake.Calls("/token"); n != 1 {
			t.Errorf("the token endpoint received %d requests, want 1", n)
		}
		again, err := f.tm.m.Complete(f.ctx, credential.Owner{User: "alice"}, s.State, code)
		if err != nil || !reflect.DeepEqual(again, got) {
			t.Errorf("Complete again = %+v, %v; want the same credential", again, err)
		}
		if n := f.fake.Calls("/token"); n != 1 {
			t.Errorf("after the second Complete the token endpoint received %d requests, want 1", n)
		}
		if read, err := f.tm.m.Session(f.ctx, s.ID); err != nil || read.Status != credential.AuthCompleted || read.Credential != got.ID {
			t.Errorf("Session = %+v, %v; want completed with %s", read, err, got.ID)
		}
	})
}

// TestCompleteWithoutRefreshToken checks that an answer without a refresh
// token stores no refresh token and makes the access token's expiry the
// credential's deadline.
func TestCompleteWithoutRefreshToken(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newAuthFixture(t, e, oauthtest.Options{AccessTTL: 20 * time.Minute, NoRefreshToken: true}, nil)
		got := f.authorize(t, authRequest(credential.FlowCode, ""), "octocat")
		row := f.credential(t, got.ID)
		state, _ := authColumns(t, row)
		if _, ok := state["refresh_token"]; ok || string(state["provider"]) != authTestProvider {
			t.Errorf("the original holds the keys %v, want provider alone", slices.Sorted(maps.Keys(state)))
		}
		want := testEpoch.Add(20 * time.Minute).UnixMilli()
		if row.ExpiresAt == nil || *row.ExpiresAt != want || row.ValueExpiresAt == nil || *row.ValueExpiresAt != want {
			t.Errorf("expires_at = %v and value_expires_at = %v, want both %d", row.ExpiresAt, row.ValueExpiresAt, want)
		}
		if got.ExpiresAt == nil || got.ExpiresAt.UnixMilli() != want {
			t.Errorf("the view's ExpiresAt = %v, want %d", got.ExpiresAt, want)
		}
	})
}

// authCappedLifetime is the longest lifetime an expires_in gives a token.
const authCappedLifetime = math.MaxInt32 * time.Second

// newAuthFormServer starts an httptest TLS server that answers every request
// with a form-encoded token answer carrying both tokens and expires_in.
func newAuthFormServer(t *testing.T, expiresIn string) *httptest.Server {
	t.Helper()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/x-www-form-urlencoded")
		_, _ = io.WriteString(w, url.Values{
			"access_token": {"at-form"}, "token_type": {"bearer"}, "refresh_token": {"rt-form"}, "expires_in": {expiresIn},
		}.Encode())
	}))
	t.Cleanup(srv.Close)
	return srv
}

// authFormProvider returns a provider entry named name whose addresses lead to
// srv.
func authFormProvider(t *testing.T, name string, srv *httptest.Server) provider {
	t.Helper()
	return provider{
		name:         name,
		authURL:      providerMustURL(t, srv.URL+"/authorize"),
		tokenURL:     providerMustURL(t, srv.URL+"/token"),
		clientID:     oauthtest.ClientID,
		clientSecret: oauthtest.ClientSecret,
		redirectURL:  providerMustURL(t, authTestRedirect),
		scopes:       []string{"read"},
		allowPrivate: true,
	}
}

// TestCompleteReadsAFormEncodedAnswer checks that a token answer in form
// encoding gives the shared value its expiry on the manager's clock.
func TestCompleteReadsAFormEncodedAnswer(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		srv := newAuthFormServer(t, "3600")
		f := newAuthFixture(t, e, oauthtest.Options{}, func(*oauthtest.Provider) []provider {
			return []provider{authFormProvider(t, "form", srv)}
		}, withTrusted(srv.Certificate()))
		r := authRequest(credential.FlowCode, "alice")
		r.Provider = "form"
		s, err := f.tm.m.Begin(f.ctx, r)
		if err != nil {
			t.Fatalf("Begin: %v", err)
		}
		got, err := f.tm.m.Complete(f.ctx, r.Owner, s.State, "form-code")
		if err != nil {
			t.Fatalf("Complete: %v", err)
		}
		row := f.credential(t, got.ID)
		if want := testEpoch.Add(time.Hour).UnixMilli(); row.ValueExpiresAt == nil || *row.ValueExpiresAt != want {
			t.Errorf("value_expires_at = %v, want %d", row.ValueExpiresAt, want)
		}
	})
}

// TestExpiresInIsCappedOnACodeFlow checks that a form-encoded answer whose
// expires_in lies far beyond math.MaxInt32, as an integer and as a float,
// gives the shared value an expiry math.MaxInt32 seconds out.
func TestExpiresInIsCappedOnACodeFlow(t *testing.T) {
	for _, expiresIn := range []string{"9999999999999", "1.5e30"} {
		t.Run(expiresIn, func(t *testing.T) {
			forEachEngine(t, func(t *testing.T, e engine) {
				srv := newAuthFormServer(t, expiresIn)
				f := newAuthFixture(t, e, oauthtest.Options{}, func(*oauthtest.Provider) []provider {
					return []provider{authFormProvider(t, "form", srv)}
				}, withTrusted(srv.Certificate()))
				r := authRequest(credential.FlowCode, "alice")
				r.Provider = "form"
				s, err := f.tm.m.Begin(f.ctx, r)
				if err != nil {
					t.Fatalf("Begin: %v", err)
				}
				got, err := f.tm.m.Complete(f.ctx, r.Owner, s.State, "form-code")
				if err != nil {
					t.Fatalf("Complete: %v", err)
				}
				row := f.credential(t, got.ID)
				if want := testEpoch.Add(authCappedLifetime).UnixMilli(); row.ValueExpiresAt == nil || *row.ValueExpiresAt != want {
					t.Errorf("value_expires_at = %v, want %d", row.ValueExpiresAt, want)
				}
			})
		})
	}
}

// TestExpiresInIsCappedOnADevicePoll checks that a device access token answer
// whose expires_in lies beyond math.MaxInt32, within and beyond int64 and in
// exponent form, gives both the value and the original, which has no refresh
// token, an expiry math.MaxInt32 seconds out.
func TestExpiresInIsCappedOnADevicePoll(t *testing.T) {
	for _, expiresIn := range []string{"9999999999999", "99999999999999999999", "1e30"} {
		t.Run(expiresIn, func(t *testing.T) {
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"access_token":"at-device","token_type":"bearer","expires_in":`+expiresIn+`}`)
			}))
			t.Cleanup(srv.Close)
			p := authFormProvider(t, "device", srv)
			tokens, err := authPollDevice(t.Context(), srv.Client(), p, "device-code")
			if err != nil {
				t.Fatalf("authPollDevice: %v", err)
			}
			m := &manager{clock: clocktest.New(testEpoch)}
			original, err := m.authOriginal("session", p, tokens)
			if err != nil {
				t.Fatalf("authOriginal: %v", err)
			}
			want := testEpoch.Add(authCappedLifetime).UnixMilli()
			if original.valueExpiresAt == nil || *original.valueExpiresAt != want ||
				original.expiresAt == nil || *original.expiresAt != want {
				t.Errorf("the value expires at %v and the original at %v, want both %d",
					original.valueExpiresAt, original.expiresAt, want)
			}
		})
	}
}

// TestCompleteHidesACredentialBeingDeleted checks that a completed session no
// longer hands out its credential once the credential is being deleted.
func TestCompleteHidesACredentialBeingDeleted(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newAuthFixture(t, e, oauthtest.Options{}, nil)
		alice := credential.Owner{User: "alice"}
		s, code := f.consent(t, authRequest(credential.FlowCode, "alice"), "octocat")
		c, err := f.tm.m.Complete(f.ctx, alice, s.State, code)
		if err != nil {
			t.Fatalf("Complete: %v", err)
		}
		f.exec(t, "UPDATE "+credentialsTable+" SET deleting = ? WHERE id = ?", true, c.ID)
		if _, err = f.tm.m.Complete(f.ctx, alice, s.State, code); !errors.Is(err, credential.ErrNotFound) {
			t.Errorf("Complete of a session whose credential is being deleted = %v, want ErrNotFound", err)
		}
	})
}

// TestCompleteChecksTheSessionOwner checks that a state matching no live
// session of the caller, in its tenant, answers ErrNotFound before any token
// request, a cancelled session included, and that a tenant session is
// completed by any tenant-level call.
func TestCompleteChecksTheSessionOwner(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newAuthFixture(t, e, oauthtest.Options{}, nil)
		s, code := f.consent(t, authRequest(credential.FlowCode, "alice"), "octocat")
		other := f.tm.enter(t, "t-other")
		cases := []struct {
			name  string
			ctx   context.Context
			owner string
			state string
		}{
			{"another user", f.ctx, "bob", s.State},
			{"the tenant", f.ctx, "", s.State},
			{"an unknown state", f.ctx, "alice", "no-such-state"},
			{"another tenant", other, "alice", s.State},
			{"no tenant", t.Context(), "alice", s.State},
		}
		for _, c := range cases {
			_, err := f.tm.m.Complete(c.ctx, credential.Owner{User: c.owner}, c.state, code)
			if !errors.Is(err, credential.ErrNotFound) {
				t.Errorf("%s: Complete = %v, want ErrNotFound", c.name, err)
			}
		}
		f.authCheckPending(t, s.ID)

		cancelled, cancelledCode := f.consent(t, authRequest(credential.FlowCode, "alice"), "octocat")
		if err := f.tm.m.Cancel(f.ctx, cancelled.ID); err != nil {
			t.Fatalf("Cancel: %v", err)
		}
		if _, err := f.tm.m.Complete(f.ctx, credential.Owner{User: "alice"}, cancelled.State, cancelledCode); !errors.Is(err, credential.ErrNotFound) {
			t.Errorf("Complete after Cancel = %v, want ErrNotFound", err)
		}

		f.exec(t, "UPDATE "+authSessionsTable+" SET expires_at = NOW - 1 WHERE id = ?", s.ID)
		if _, err := f.tm.m.Complete(f.ctx, credential.Owner{User: "alice"}, s.State, code); !errors.Is(err, credential.ErrNotFound) {
			t.Errorf("Complete of an expired session = %v, want ErrNotFound", err)
		}
		if n := f.fake.Calls("/token"); n != 0 {
			t.Errorf("the token endpoint received %d requests, want none", n)
		}

		tenantSession, tenantCode := f.consent(t, authRequest(credential.FlowCode, ""), "octocat")
		got, err := f.tm.m.Complete(f.ctx, credential.Owner{}, tenantSession.State, tenantCode)
		if err != nil || got.Owner.User != "" || got.CreatedBy != "alice" {
			t.Errorf("a tenant-level call completing a tenant session = %+v, %v; want the tenant's credential", got, err)
		}
	})
}

// TestCompleteConcurrentExchangesOnce checks that concurrent completions of
// one session exchange the code once and all return the same credential.
func TestCompleteConcurrentExchangesOnce(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newAuthFixture(t, e, oauthtest.Options{}, nil)
		s, code := f.consent(t, authRequest(credential.FlowCode, "alice"), "octocat")
		const callers = 8
		results := make([]credential.Credential, callers)
		errs := make([]error, callers)
		start := make(chan struct{})
		var wg sync.WaitGroup
		for i := range callers {
			wg.Go(func() {
				<-start
				results[i], errs[i] = f.tm.m.Complete(f.ctx, credential.Owner{User: "alice"}, s.State, code)
			})
		}
		close(start)
		wg.Wait()
		for i := range callers {
			if errs[i] != nil {
				t.Errorf("caller %d: Complete = %v", i, errs[i])
				continue
			}
			if !reflect.DeepEqual(results[i], results[0]) {
				t.Errorf("caller %d got %+v, caller 0 got %+v", i, results[i], results[0])
			}
		}
		if n := f.fake.Calls("/token"); n != 1 {
			t.Errorf("the token endpoint received %d requests, want 1", n)
		}
		if n := len(f.credentials(t)); n != 1 {
			t.Errorf("%d credentials are stored, want 1", n)
		}
	})
}

// TestCompleteFailureClassification checks that a provider's refusal and the
// user's denial fail the session, that a transient failure and a refused
// destination release the claim and keep the session pending, and that no
// error or reason repeats the provider's answer.
func TestCompleteFailureClassification(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		hook := &authTokenHook{}
		f := newAuthFixture(t, e, oauthtest.Options{BeforeToken: hook.before}, func(fake *oauthtest.Provider) []provider {
			return []provider{authProviderOf(t, "closed", fake, false)}
		})
		alice := credential.Owner{User: "alice"}

		revoked, revokedCode := f.consent(t, authRequest(credential.FlowCode, "alice"), "octocat")
		f.fake.RevokeGrant("octocat")
		_, err := f.tm.m.Complete(f.ctx, alice, revoked.State, revokedCode)
		if !errors.Is(err, credential.ErrAuthFailed) || err.Error() != "credential: authorization failed: rejected" {
			t.Errorf("Complete of a withdrawn grant = %v, want ErrAuthFailed for rejected alone", err)
		}
		f.authCheckFailed(t, revoked.ID, authReasonRejected)
		calls := f.fake.Calls("/token")
		if _, err = f.tm.m.Complete(f.ctx, alice, revoked.State, revokedCode); !errors.Is(err, credential.ErrAuthFailed) {
			t.Errorf("Complete of a failed session = %v, want ErrAuthFailed", err)
		}
		if _, err = f.tm.m.Poll(f.ctx, revoked.ID); !errors.Is(err, credential.ErrAuthFailed) {
			t.Errorf("Poll of a failed session = %v, want ErrAuthFailed", err)
		}
		if f.fake.Calls("/token") != calls {
			t.Error("a failed session asked the provider again")
		}
		if reason := f.session(t, revoked.ID).Reason; strings.Contains(reason, oauthtest.BodyMarker) {
			t.Errorf("the reason %q repeats the provider's answer", reason)
		}

		badCode, _ := f.consent(t, authRequest(credential.FlowCode, "alice"), "octocat")
		_, err = f.tm.m.Complete(f.ctx, alice, badCode.State, "no-such-code")
		if !errors.Is(err, credential.ErrAuthFailed) {
			t.Errorf("Complete with a code the provider does not know = %v, want ErrAuthFailed", err)
		}
		authCheckNoMarker(t, "invalid_grant", err)
		f.authCheckFailed(t, badCode.ID, authReasonRejected)

		denied, _ := f.consent(t, authRequest(credential.FlowCode, "alice"), "octocat")
		calls = f.fake.Calls("/token")
		if _, err = f.tm.m.Complete(f.ctx, alice, denied.State, ""); !errors.Is(err, credential.ErrAuthFailed) {
			t.Errorf("Complete with an empty code = %v, want ErrAuthFailed", err)
		}
		f.authCheckFailed(t, denied.ID, authReasonDenied)
		if f.fake.Calls("/token") != calls {
			t.Error("a denial asked the provider")
		}

		dropped, droppedCode := f.consent(t, authRequest(credential.FlowCode, "alice"), "octocat")
		hook.set(func(string) { panic(http.ErrAbortHandler) })
		_, err = f.tm.m.Complete(f.ctx, alice, dropped.State, droppedCode)
		hook.set(nil)
		if !errors.Is(err, credential.ErrUpstream) {
			t.Errorf("Complete over a dropped connection = %v, want ErrUpstream", err)
		}
		authCheckNoMarker(t, "a dropped connection", err)
		f.authCheckPending(t, dropped.ID)
		if got, retryErr := f.tm.m.Complete(f.ctx, alice, dropped.State, droppedCode); retryErr != nil || got.State != credential.StateValid {
			t.Errorf("retrying after a transient failure = %+v, %v; want a valid credential", got, retryErr)
		}

		refused, refusedCode := f.consent(t, authRequest(credential.FlowCode, "alice"), "octocat")
		f.exec(t, "UPDATE "+authSessionsTable+" SET provider = ? WHERE id = ?", "closed", refused.ID)
		calls = f.fake.Calls("/token")
		_, err = f.tm.m.Complete(f.ctx, alice, refused.State, refusedCode)
		if !errors.Is(err, credential.ErrAddressNotAllowed) {
			t.Errorf("Complete through a client that refuses the address = %v, want ErrAddressNotAllowed", err)
		}
		f.authCheckPending(t, refused.ID)
		if f.fake.Calls("/token") != calls {
			t.Error("a refused destination reached the provider")
		}
	})
}

// TestCompleteFailsOnNameQuotaAndNewID checks that a name taken, a limit
// reached or a requested ID taken between Begin and Complete fails the
// session with the matching sentinel and stores nothing, without revoking the
// tokens.
func TestCompleteFailsOnNameQuotaAndNewID(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newAuthFixture(t, e, oauthtest.Options{Revocation: true}, nil)
		seed := func(id, owner, name string) {
			t.Helper()
			row := tablesBareCredentialRow(authTestTenant, id, owner, name)
			if err := f.tm.database.session(t).Create(&row).Error; err != nil {
				t.Fatalf("seeding credential %s: %v", id, err)
			}
		}
		named, namedCode := f.consent(t, authRequest(credential.FlowCode, "alice"), "octocat")
		seed("c-alice", "alice", "login")
		_, err := f.tm.m.Complete(f.ctx, credential.Owner{User: "alice"}, named.State, namedCode)
		if !errors.Is(err, credential.ErrNameTaken) {
			t.Errorf("a name taken meanwhile: Complete = %v, want ErrNameTaken", err)
		}
		f.authCheckFailed(t, named.ID, authReasonNameTaken)

		f.tm.tunables.UserMaxCredentials = 1
		full, fullCode := f.consent(t, authRequest(credential.FlowCode, "bob"), "octocat")
		seed("c-bob", "bob", "other")
		_, err = f.tm.m.Complete(f.ctx, credential.Owner{User: "bob"}, full.State, fullCode)
		if !errors.Is(err, credential.ErrQuotaExceeded) {
			t.Errorf("a limit reached meanwhile: Complete = %v, want ErrQuotaExceeded", err)
		}
		f.authCheckFailed(t, full.ID, authReasonQuotaExceeded)

		r := authRequest(credential.FlowCode, "carol")
		r.NewID = "c-wanted"
		wanted, wantedCode := f.consent(t, r, "octocat")
		seed("c-wanted", "dave", "c-wanted")
		_, err = f.tm.m.Complete(f.ctx, credential.Owner{User: "carol"}, wanted.State, wantedCode)
		if !errors.Is(err, credential.ErrInvalidSpec) {
			t.Errorf("a requested ID taken meanwhile: Complete = %v, want ErrInvalidSpec", err)
		}
		f.authCheckFailed(t, wanted.ID, authReasonConflict)

		if n := f.fake.Calls("/revoke"); n != 0 || len(f.fake.Revoked()) != 0 {
			t.Errorf("the revocation endpoint received %d requests, want none", n)
		}
		var ids []string
		for _, row := range f.credentials(t) {
			ids = append(ids, row.ID)
		}
		if !slices.Equal(ids, []string{"c-alice", "c-bob", "c-wanted"}) {
			t.Errorf("the stored credentials are %v, want the three seeded", ids)
		}
	})
}

// TestCompleteDiscardsTokensWhenTheSessionIsGone checks that a session removed
// while its tokens are being obtained stores no credential, answers
// ErrNotFound and revokes nothing.
func TestCompleteDiscardsTokensWhenTheSessionIsGone(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		hook := &authTokenHook{}
		f := newAuthFixture(t, e, oauthtest.Options{Revocation: true, BeforeToken: hook.before}, nil)
		s, code := f.consent(t, authRequest(credential.FlowCode, "alice"), "octocat")
		hook.set(f.authDeleteSessionOn(t, "authorization_code", s.ID))
		_, err := f.tm.m.Complete(f.ctx, credential.Owner{User: "alice"}, s.State, code)
		hook.set(nil)
		if !errors.Is(err, credential.ErrNotFound) {
			t.Errorf("Complete of a session removed meanwhile = %v, want ErrNotFound", err)
		}
		if n := f.fake.Calls("/token"); n != 1 {
			t.Errorf("the token endpoint received %d requests, want 1", n)
		}
		if n := len(f.credentials(t)); n != 0 {
			t.Errorf("%d credentials are stored, want none", n)
		}
		if n := f.fake.Calls("/revoke"); n != 0 {
			t.Errorf("the revocation endpoint received %d requests, want none", n)
		}
	})
}

// TestPollDeviceFlow checks Poll: pending until the user approves, no request
// before the interval has passed, a slow_down that widens the interval, a
// credential once approved, the same session afterwards, failure for an
// expired or denied code, ErrInvalidSpec for a code flow, and ErrPending
// while another call holds the claim.
func TestPollDeviceFlow(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newAuthFixture(t, e, oauthtest.Options{AccessTTL: 30 * time.Minute}, nil)
		begin := func() credential.AuthSession {
			t.Helper()
			s, err := f.tm.m.Begin(f.ctx, authRequest(credential.FlowDevice, "alice"))
			if err != nil {
				t.Fatalf("Begin: %v", err)
			}
			return s
		}
		rewind := func(id string) {
			t.Helper()
			f.exec(t, "UPDATE "+authSessionsTable+" SET last_polled_at = NOW - poll_interval WHERE id = ?", id)
		}
		s := begin()
		if _, err := f.tm.m.Poll(t.Context(), s.ID); !errors.Is(err, credential.ErrNotFound) {
			t.Errorf("Poll without a tenant = %v, want ErrNotFound", err)
		}
		if _, err := f.tm.m.Poll(f.ctx, "no-such-session"); !errors.Is(err, credential.ErrNotFound) {
			t.Errorf("Poll of a missing session = %v, want ErrNotFound", err)
		}

		if _, err := f.tm.m.Poll(f.ctx, s.ID); !errors.Is(err, credential.ErrPending) {
			t.Errorf("Poll before approval = %v, want ErrPending", err)
		}
		if n := f.fake.Calls("/token"); n != 1 {
			t.Errorf("the token endpoint received %d requests, want 1", n)
		}
		f.authCheckPending(t, s.ID)
		if _, err := f.tm.m.Poll(f.ctx, s.ID); !errors.Is(err, credential.ErrPending) {
			t.Errorf("Poll within the interval = %v, want ErrPending", err)
		}
		if n := f.fake.Calls("/token"); n != 1 {
			t.Errorf("Poll within the interval asked the provider: %d requests, want 1", n)
		}

		rewind(s.ID)
		if _, err := f.tm.m.Poll(f.ctx, s.ID); !errors.Is(err, credential.ErrPending) {
			t.Errorf("Poll answered slow_down = %v, want ErrPending", err)
		}
		if read, err := f.tm.m.Session(f.ctx, s.ID); err != nil || read.Interval != 10*time.Second {
			t.Errorf("after slow_down Session = %+v, %v; want the interval widened to 10s", read, err)
		}

		rewind(s.ID)
		f.fake.ConsentDevice(s.UserCode, "octocat")
		done, err := f.tm.m.Poll(f.ctx, s.ID)
		if err != nil || done.Status != credential.AuthCompleted || done.Credential == "" || done.ID != s.ID {
			t.Fatalf("Poll after approval = %+v, %v; want the completed session", done, err)
		}
		row := f.credential(t, done.Credential)
		state, value := authColumns(t, row)
		if row.Account != "octocat" || row.OwnerUser != "alice" || row.State != string(credential.StateValid) ||
			string(state["provider"]) != authTestProvider || len(state["refresh_token"]) == 0 ||
			!f.fake.TokenValid(string(value["access_token"])) {
			t.Errorf("the device credential is %+v, want alice's valid credential of octocat with both tokens", row)
		}
		calls := f.fake.Calls("/token")
		if again, againErr := f.tm.m.Poll(f.ctx, s.ID); againErr != nil || again != done {
			t.Errorf("Poll of a completed session = %+v, %v; want %+v", again, againErr, done)
		}
		if f.fake.Calls("/token") != calls {
			t.Error("Poll of a completed session asked the provider")
		}

		expired := begin()
		f.fake.ExpireDevice(expired.UserCode)
		if _, err = f.tm.m.Poll(f.ctx, expired.ID); !errors.Is(err, credential.ErrAuthFailed) {
			t.Errorf("Poll of an expired device code = %v, want ErrAuthFailed", err)
		}
		f.authCheckFailed(t, expired.ID, authReasonExpired)
		denied := begin()
		f.fake.DenyDevice(denied.UserCode)
		if _, err = f.tm.m.Poll(f.ctx, denied.ID); !errors.Is(err, credential.ErrAuthFailed) {
			t.Errorf("Poll of a denied device code = %v, want ErrAuthFailed", err)
		}
		f.authCheckFailed(t, denied.ID, authReasonDenied)

		code, err := f.tm.m.Begin(f.ctx, authRequest(credential.FlowCode, "alice"))
		if err != nil {
			t.Fatalf("Begin a code flow: %v", err)
		}
		if _, err = f.tm.m.Poll(f.ctx, code.ID); !errors.Is(err, credential.ErrInvalidSpec) {
			t.Errorf("Poll of a code flow = %v, want ErrInvalidSpec", err)
		}

		claimed := begin()
		f.exec(t, "UPDATE "+authSessionsTable+" SET claim_holder = ?, claim_until = NOW + 60000 WHERE id = ?", "other-call", claimed.ID)
		f.tm.tunables.RenewTimeout = coretest.Scale(200 * time.Millisecond)
		calls = f.fake.Calls("/token")
		if _, err = f.tm.m.Poll(f.ctx, claimed.ID); !errors.Is(err, credential.ErrPending) {
			t.Errorf("Poll of a session another call holds = %v, want ErrPending", err)
		}
		if f.fake.Calls("/token") != calls {
			t.Error("Poll of a session another call holds asked the provider")
		}
	})
}

// TestCompleteReauthorization checks that a reauthorization of the same
// account writes the new tokens back into the credential as a changed
// original, clears the failure notices, raises its holders' sequences through
// bump and stages the change without telling the listeners itself, and that a
// different or unreadable account, a target gone meanwhile or a lost session
// leave the credential as it was.
func TestCompleteReauthorization(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		hook := &authTokenHook{}
		listener := &fakeListener{}
		f := newAuthFixture(t, e, oauthtest.Options{Revocation: true, BeforeToken: hook.before},
			func(fake *oauthtest.Provider) []provider {
				blind := authProviderOf(t, "blind", fake, true)
				blind.userinfoURL = nil
				return []provider{blind}
			}, withListener(listener))
		alice := credential.Owner{User: "alice"}
		orig := f.authorize(t, authRequest(credential.FlowCode, "alice"), "octocat")
		oldState, oldValue := authColumns(t, f.credential(t, orig.ID))

		database := f.tm.database.session(t)
		holders := []credential.Holder{{Kind: "sandbox", ID: "sbx-1"}, {Kind: "sandbox", ID: "sbx-2"}}
		for i, h := range append(slices.Clone(holders), credential.Holder{Kind: "sandbox", ID: "sbx-3"}) {
			if err := database.Create(&holderRow{TenantID: authTestTenant, Kind: h.Kind, ID: h.ID}).Error; err != nil {
				t.Fatalf("seeding holder %s: %v", h.ID, err)
			}
			target := orig.ID
			if h.ID == "sbx-3" {
				target = "c-elsewhere"
			}
			use := useRow{
				TenantID: authTestTenant, HolderKind: h.Kind, HolderID: h.ID, Alias: "git", CredentialID: target,
				Version: int64(i + 1), LeaseHolder: "renewer", LeaseUntil: new(tablesNow), Attempts: 2,
				NextAttemptAt: new(tablesNow), LastError: "upstream", FailureNotified: true,
			}
			if err := database.Create(&use).Error; err != nil {
				t.Fatalf("seeding the use of %s: %v", h.ID, err)
			}
		}
		f.exec(t, "UPDATE "+credentialsTable+" SET state = ?, invalid_reason = ?, lease_holder = ?, lease_until = NOW,"+
			" attempts = 3, next_attempt_at = NOW, last_error = ?, expiry_notified = 5, failure_notified = ? WHERE id = ?",
			string(credential.StateInvalid), "rejected", "renewer", "upstream", true, orig.ID)
		f.tm.manual.Advance(time.Hour)

		r := authRequest(credential.FlowCode, "alice")
		r.Credential = orig.ID
		got := f.authorize(t, r, "octocat")
		if got.ID != orig.ID || got.Version != 2 || got.State != credential.StateValid || got.InvalidReason != "" ||
			got.Account != "octocat" || got.LastError != "" {
			t.Errorf("the reauthorized credential = %+v, want %s valid at version 2", got, orig.ID)
		}
		row := f.credential(t, orig.ID)
		state, value := authColumns(t, row)
		if string(state["refresh_token"]) == string(oldState["refresh_token"]) ||
			string(value["access_token"]) == string(oldValue["access_token"]) || !f.fake.TokenValid(string(value["access_token"])) {
			t.Error("the original and the shared value were not replaced by the new tokens")
		}
		if row.ValueIssuedAt == nil || *row.ValueIssuedAt != testEpoch.Add(time.Hour).UnixMilli() ||
			row.LeaseHolder != "" || row.LeaseUntil != nil || row.Attempts != 0 || row.NextAttemptAt != nil ||
			row.ExpiryNotified != nil || row.InvalidReason != "" || row.FailureNotified {
			t.Errorf("the credential row = %+v, want the value issued now and the lease, retries and notices cleared", row)
		}
		var uses []useRow
		if err := database.Order("holder_id").Find(&uses).Error; err != nil {
			t.Fatalf("reading the uses: %v", err)
		}
		for i, u := range uses {
			cleared := u.LeaseHolder == "" && u.LeaseUntil == nil && u.Attempts == 0 && u.NextAttemptAt == nil &&
				u.LastError == "" && !u.FailureNotified
			kept := u.Version == int64(i+1) && u.Alias == "git"
			if u.HolderID == "sbx-3" {
				cleared = u.LeaseHolder == "renewer" && u.Attempts == 2 && u.FailureNotified
			}
			if !cleared || !kept {
				t.Errorf("the use of %s = %+v, want it kept, with its lease, retries and notice cleared only when it uses %s",
					u.HolderID, u, orig.ID)
			}
		}
		bumps := f.tm.changes.bumpCalls.all()
		if len(bumps) != 1 || bumps[0].Tenant != authTestTenant || !slices.Equal(bumps[0].Holders, holders) {
			t.Errorf("bump calls = %+v, want one for %v", bumps, holders)
		}
		staged := f.tm.changes.stageCalls.all()
		wantPayload := credential.CredentialChanged{CredentialID: orig.ID, Version: 2, Holders: holders}
		if len(staged) != 1 || staged[0].Type != credential.EventCredentialChanged || staged[0].TenantID != authTestTenant ||
			!reflect.DeepEqual(staged[0].Payload, wantPayload) {
			t.Errorf("staged events = %+v, want one %s carrying %+v", staged, credential.EventCredentialChanged, wantPayload)
		}
		if n := f.tm.changes.afterCommitCalls.count(); n != 0 {
			t.Errorf("the reauthorization registered %d actions after the commit, want none: bump tells the holders", n)
		}
		f.tm.changes.runPending()
		if n := listener.holderChangedCalls.count(); n != 0 {
			t.Errorf("the reauthorization told the listener %d times, want none: bump tells the holders", n)
		}
		if n := f.fake.Calls("/revoke"); n != 0 {
			t.Errorf("the revocation endpoint received %d requests, want none", n)
		}

		unchanged := func(what string) {
			t.Helper()
			now := f.credential(t, orig.ID)
			if now.Version != row.Version || now.Fields != row.Fields || now.Value != row.Value || now.Account != row.Account {
				t.Errorf("%s: the credential changed to version %d, account %q", what, now.Version, now.Account)
			}
			if n := listener.holderChangedCalls.count(); n != 0 {
				t.Errorf("%s: the listener was told %d times, want none", what, n)
			}
		}
		reauthorize := func(what, providerName, account string, want error, reason string) {
			t.Helper()
			req := r
			req.Provider = providerName
			s, code := f.consent(t, req, account)
			_, err := f.tm.m.Complete(f.ctx, alice, s.State, code)
			if !errors.Is(err, want) {
				t.Errorf("%s: Complete = %v, want %v", what, err, want)
			}
			if reason != "" {
				f.authCheckFailed(t, s.ID, reason)
			}
			unchanged(what)
		}
		reauthorize("another account", authTestProvider, "someone-else", credential.ErrAccountChange, authReasonAccountChange)
		f.exec(t, "UPDATE "+credentialsTable+" SET account = '' WHERE id = ?", orig.ID)
		row.Account = ""
		reauthorize("an unreadable old account", authTestProvider, "octocat", credential.ErrAccountChange, authReasonAccountChange)
		f.exec(t, "UPDATE "+credentialsTable+" SET account = ?, provider = ? WHERE id = ?", "octocat", "blind", orig.ID)
		row.Account = "octocat"
		reauthorize("an unreadable new account", "blind", "octocat", credential.ErrAccountChange, authReasonAccountChange)
		f.exec(t, "UPDATE "+credentialsTable+" SET provider = ? WHERE id = ?", authTestProvider, orig.ID)

		gone, goneCode := f.consent(t, r, "octocat")
		f.exec(t, "UPDATE "+credentialsTable+" SET deleting = ? WHERE id = ?", true, orig.ID)
		if _, err := f.tm.m.Complete(f.ctx, alice, gone.State, goneCode); !errors.Is(err, credential.ErrNotFound) {
			t.Errorf("a target being deleted meanwhile: Complete = %v, want ErrNotFound", err)
		}
		f.authCheckFailed(t, gone.ID, authReasonNotFound)
		f.exec(t, "UPDATE "+credentialsTable+" SET deleting = ? WHERE id = ?", false, orig.ID)
		unchanged("a target being deleted")

		lost, lostCode := f.consent(t, r, "octocat")
		hook.set(f.authDeleteSessionOn(t, "authorization_code", lost.ID))
		_, err := f.tm.m.Complete(f.ctx, alice, lost.State, lostCode)
		hook.set(nil)
		if !errors.Is(err, credential.ErrNotFound) {
			t.Errorf("a session removed meanwhile: Complete = %v, want ErrNotFound", err)
		}
		unchanged("a session removed meanwhile")
	})
}

// authLogBuffer is a writer safe for concurrent use.
type authLogBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *authLogBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *authLogBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// authKindLog is a log.Logger whose every named logger writes to one logger.
type authKindLog struct{ logger *slog.Logger }

func (l authKindLog) Named(string) *slog.Logger { return l.logger }

func (authKindLog) Redaction() log.Redaction { return nil }

// TestAuthorizationLogsNoSecrets checks that nothing the manager or its kinds
// log, and no error a flow answers, carries a state, a code, a device or user
// code, a token or a provider's answer.
func TestAuthorizationLogsNoSecrets(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newAuthFixture(t, e, oauthtest.Options{}, nil)
		logs := &authLogBuffer{}
		logger := slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
		f.tm.m.logger = logger
		f.tm.m.kindLog = authKindLog{logger: logger}
		var secrets []string
		var errs []error
		alice := credential.Owner{User: "alice"}

		s, code := f.consent(t, authRequest(credential.FlowCode, "alice"), "octocat")
		c, err := f.tm.m.Complete(f.ctx, alice, s.State, code)
		if err != nil {
			t.Fatalf("Complete: %v", err)
		}
		secrets = append(secrets, s.State, code)

		failed, failedCode := f.consent(t, authRequest(credential.FlowCode, "alice"), "octocat")
		f.fake.RevokeGrant("octocat")
		_, err = f.tm.m.Complete(f.ctx, alice, failed.State, failedCode)
		errs = append(errs, err)
		secrets = append(secrets, failed.State, failedCode)

		device := authRequest(credential.FlowDevice, "alice")
		device.Name = "device-login"
		d, err := f.tm.m.Begin(f.ctx, device)
		if err != nil {
			t.Fatalf("Begin a device flow: %v", err)
		}
		_, err = f.tm.m.Poll(f.ctx, d.ID)
		errs = append(errs, err)
		secrets = append(secrets, d.UserCode, strings.ReplaceAll(d.UserCode, "-", ""), f.session(t, d.ID).DeviceCode)
		f.exec(t, "UPDATE "+authSessionsTable+" SET last_polled_at = NOW - poll_interval WHERE id = ?", d.ID)
		f.fake.ConsentDevice(d.UserCode, "octocat")
		done, err := f.tm.m.Poll(f.ctx, d.ID)
		if err != nil {
			t.Fatalf("Poll after approval: %v", err)
		}
		for _, id := range []string{c.ID, done.Credential} {
			state, value := authColumns(t, f.credential(t, id))
			secrets = append(secrets, string(state["refresh_token"]), string(value["access_token"]))
		}

		written := logs.String()
		for _, secret := range secrets {
			if secret == "" {
				t.Fatal("a secret of the flow is empty")
			}
			if strings.Contains(written, secret) {
				t.Errorf("the logs carry a secret of the flow:\n%s", written)
			}
			for _, err := range errs {
				if err != nil && strings.Contains(err.Error(), secret) {
					t.Errorf("an error carries a secret of the flow: %v", err)
				}
			}
		}
		if strings.Contains(written, oauthtest.BodyMarker) {
			t.Errorf("the logs repeat the provider's answer:\n%s", written)
		}
		for _, err := range errs {
			authCheckNoMarker(t, "a flow", err)
		}
	})
}
