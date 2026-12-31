package manager

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"

	"golang.org/x/oauth2"

	"github.com/vislake/speed/pkg/clock/clocktest"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/credential/internal/oauthtest"
)

// oauthTestTenant is the tenant the renewer's Support names.
const oauthTestTenant = "t-oauth"

// oauthKindResource declares the built-in oauth kind without an
// implementation, as the module declares it.
func oauthKindResource() core.Resource[credential.Kind] {
	return core.Resource[credential.Kind]{
		Module: testKindsModule,
		Value:  credential.Kind{Name: kindOAuth, Form: credential.FormValue},
	}
}

// oauthFixture is a manager without a database whose configuration holds
// authTestProvider, which points at a fake provider and allows private
// addresses, with the real oauth renewer and the real provider clients.
type oauthFixture struct {
	m     *manager
	fake  *oauthtest.Provider
	clock *clocktest.Manual
}

// newOAuthFixture starts a fake provider with o and builds the manager. extra
// builds more providers from the fake and may be nil; trusted are the
// certificates the clients trust besides the fake's authority.
func newOAuthFixture(t *testing.T, o oauthtest.Options, extra func(fake *oauthtest.Provider) []provider,
	trusted ...*x509.Certificate,
) *oauthFixture {
	t.Helper()
	_, ca, err := oauthtest.WriteCA(t.TempDir())
	if err != nil {
		t.Fatalf("writing the test authority: %v", err)
	}
	fake := oauthtest.New(t, ca, o)
	providers := map[string]provider{authTestProvider: authProviderOf(t, authTestProvider, fake, true)}
	if extra != nil {
		for _, p := range extra(fake) {
			providers[p.name] = p
		}
	}
	pool := ca.Pool().Clone()
	for _, c := range trusted {
		pool.AddCert(c)
	}
	manual := clocktest.New(testEpoch)
	m := kindsTestManager(t, deps{
		Config: config{providers: providers, rootCAs: pool},
		Clock:  manual,
		Kinds:  []core.Resource[credential.Kind]{oauthKindResource()},
	})
	return &oauthFixture{m: m, fake: fake, clock: manual}
}

// support returns the Support the manager builds for an oauth credential of
// the provider name.
func (f *oauthFixture) support(name string) credential.Support {
	return f.m.kinds.support(context.Background(), kindOAuth, oauthTestTenant, name)
}

// grant has the fake approve account and exchanges the code through the
// client of authTestProvider, returning the original state and the shared
// value an authorization would store.
func (f *oauthFixture) grant(t *testing.T, account string) (state, value map[string][]byte) {
	t.Helper()
	code := f.fake.Consent("oauth-test-state", account)
	ctx := context.WithValue(t.Context(), oauth2.HTTPClient, f.m.kinds.providerClient(authTestProvider))
	tok, err := f.m.cfg.providers[authTestProvider].authConfig(nil).Exchange(ctx, code)
	if err != nil {
		t.Fatalf("exchanging the code: %v", err)
	}
	if tok.RefreshToken == "" {
		t.Fatal("the fake issued no refresh token")
	}
	return map[string][]byte{"provider": []byte(authTestProvider), "refresh_token": []byte(tok.RefreshToken)},
		map[string][]byte{"access_token": []byte(tok.AccessToken), "token_type": []byte(tok.TokenType)}
}

// renew calls the renewer with the Support of the provider state names.
func (f *oauthFixture) renew(t *testing.T, state map[string][]byte) (credential.Renewed, error) {
	t.Helper()
	return f.m.oauth.Renew(t.Context(), f.support(string(state["provider"])), state, nil)
}

// oauthCalls returns how many requests fake received at all its endpoints.
func oauthCalls(fake *oauthtest.Provider) int {
	n := 0
	for _, path := range []string{"/authorize", "/token", "/device", "/revoke", "/userinfo"} {
		n += fake.Calls(path)
	}
	return n
}

// oauthFlaky is a provider whose token endpoint answers 503 and whose
// revocation endpoint answers 503 for the token type hint in failHint and
// records every request.
type oauthFlaky struct {
	server *httptest.Server

	mu       sync.Mutex
	failHint string
	revoked  []string
}

func newOAuthFlaky(t *testing.T) *oauthFlaky {
	t.Helper()
	f := &oauthFlaky{}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, _ *http.Request) {
		oauthWriteUnavailable(w)
	})
	mux.HandleFunc("POST /revoke", func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			http.Error(w, "bad form", http.StatusBadRequest)
			return
		}
		f.mu.Lock()
		f.revoked = append(f.revoked, r.PostForm.Get("token_type_hint")+":"+r.PostForm.Get("token"))
		fail := r.PostForm.Get("token_type_hint") == f.failHint
		f.mu.Unlock()
		if fail {
			oauthWriteUnavailable(w)
		}
	})
	f.server = httptest.NewTLSServer(mux)
	t.Cleanup(f.server.Close)
	return f
}

func oauthWriteUnavailable(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusServiceUnavailable)
	_ = json.NewEncoder(w).Encode(map[string]string{
		"error": "temporarily_unavailable", "error_description": oauthtest.BodyMarker,
	})
}

// provider returns a provider entry named name that points at the flaky
// server.
func (f *oauthFlaky) provider(t *testing.T, name string) provider {
	t.Helper()
	return provider{
		name:         name,
		tokenURL:     providerMustURL(t, f.server.URL+"/token"),
		revokeURL:    providerMustURL(t, f.server.URL+"/revoke"),
		clientID:     oauthtest.ClientID,
		clientSecret: oauthtest.ClientSecret,
		allowPrivate: true,
	}
}

func (f *oauthFlaky) failOn(hint string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failHint = hint
	f.revoked = nil
}

func (f *oauthFlaky) requests() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.revoked)
}

// TestOAuthRenewReturnsOnlyTheAccessToken checks that a refresh hands out the
// access token and its type alone, expiring expires_in after the Support's
// clock, and that the provider accepts the new access token.
func TestOAuthRenewReturnsOnlyTheAccessToken(t *testing.T) {
	f := newOAuthFixture(t, oauthtest.Options{AccessTTL: 30 * time.Minute}, nil)
	state, value := f.grant(t, "octocat")
	f.clock.Advance(10 * time.Minute)

	got, err := f.renew(t, state)
	if err != nil {
		t.Fatalf("Renew: %v", err)
	}
	if keys := slices.Sorted(maps.Keys(got.Fields)); !slices.Equal(keys, []string{"access_token", "token_type"}) {
		t.Errorf("Renew handed out the fields %v, want access_token and token_type", keys)
	}
	access := string(got.Fields["access_token"])
	if access == "" || access == string(value["access_token"]) || string(got.Fields["token_type"]) != "Bearer" {
		t.Errorf("Renew handed out access token %q of type %q, want a new Bearer token", access, got.Fields["token_type"])
	}
	for name, field := range got.Fields {
		if string(field) == string(state["refresh_token"]) {
			t.Errorf("the field %s carries the refresh token", name)
		}
	}
	if want := f.clock.Now().Add(30 * time.Minute); !got.ExpiresAt.Equal(want) {
		t.Errorf("ExpiresAt = %v, want %v", got.ExpiresAt, want)
	}
	if !got.IssuedAt.IsZero() || got.Account != "" || got.Deadline != nil {
		t.Errorf("Renew returned IssuedAt %v, Account %q, Deadline %v; want none of them", got.IssuedAt, got.Account, got.Deadline)
	}
	if !f.fake.TokenValid(access) {
		t.Error("the provider does not accept the renewed access token")
	}
}

// TestOAuthRenewReadsAFormEncodedAnswer checks that a refresh answered in form
// encoding expires expires_in after the Support's clock.
func TestOAuthRenewReadsAFormEncodedAnswer(t *testing.T) {
	srv := newAuthFormServer(t, "3600")
	f := newOAuthFixture(t, oauthtest.Options{}, func(*oauthtest.Provider) []provider {
		return []provider{authFormProvider(t, "form", srv)}
	}, srv.Certificate())
	f.clock.Advance(10 * time.Minute)
	got, err := f.renew(t, map[string][]byte{"provider": []byte("form"), "refresh_token": []byte("rt-old")})
	if err != nil {
		t.Fatalf("Renew: %v", err)
	}
	if want := f.clock.Now().Add(time.Hour); !got.ExpiresAt.Equal(want) {
		t.Errorf("ExpiresAt = %v, want %v", got.ExpiresAt, want)
	}
}

// TestExpiresInIsCappedOnARenewal checks that a form-encoded refresh answer
// whose expires_in lies far beyond math.MaxInt32, as an integer and as a
// float, expires math.MaxInt32 seconds after the Support's clock.
func TestExpiresInIsCappedOnARenewal(t *testing.T) {
	for _, expiresIn := range []string{"9999999999999", "1.5e30"} {
		t.Run(expiresIn, func(t *testing.T) {
			srv := newAuthFormServer(t, expiresIn)
			f := newOAuthFixture(t, oauthtest.Options{}, func(*oauthtest.Provider) []provider {
				return []provider{authFormProvider(t, "form", srv)}
			}, srv.Certificate())
			got, err := f.renew(t, map[string][]byte{"provider": []byte("form"), "refresh_token": []byte("rt-old")})
			if err != nil {
				t.Fatalf("Renew: %v", err)
			}
			if want := f.clock.Now().Add(authCappedLifetime); !got.ExpiresAt.Equal(want) {
				t.Errorf("ExpiresAt = %v, want %v", got.ExpiresAt, want)
			}
		})
	}
}

// TestOAuthRenewRefreshTokenRotation checks that a refresh that brings no new
// refresh token keeps the original, and one that rotates it returns the new
// original with the provider and retires the old token.
func TestOAuthRenewRefreshTokenRotation(t *testing.T) {
	t.Run("kept", func(t *testing.T) {
		f := newOAuthFixture(t, oauthtest.Options{}, nil)
		state, _ := f.grant(t, "octocat")
		got, err := f.renew(t, state)
		if err != nil || got.State != nil {
			t.Fatalf("Renew = state %v, %v; want no new state", got.State, err)
		}
		if _, err = f.renew(t, state); err != nil {
			t.Errorf("renewing again with the kept refresh token: %v", err)
		}
	})
	t.Run("rotated", func(t *testing.T) {
		f := newOAuthFixture(t, oauthtest.Options{RotateRefresh: true}, nil)
		state, _ := f.grant(t, "octocat")
		got, err := f.renew(t, state)
		if err != nil {
			t.Fatalf("Renew: %v", err)
		}
		refresh := string(got.State["refresh_token"])
		if keys := slices.Sorted(maps.Keys(got.State)); !slices.Equal(keys, []string{"provider", "refresh_token"}) ||
			string(got.State["provider"]) != authTestProvider || refresh == "" || refresh == string(state["refresh_token"]) {
			t.Fatalf("Renew returned the state %v, want the provider and a new refresh token", keys)
		}
		if _, err = f.renew(t, state); !errors.Is(err, credential.ErrRejected) {
			t.Errorf("renewing with the retired refresh token = %v, want ErrRejected", err)
		}
		if _, err = f.renew(t, got.State); err != nil {
			t.Errorf("renewing with the rotated refresh token: %v", err)
		}
	})
}

// TestOAuthRenewClassifiesFailures checks that only a refresh token the
// provider refuses, or an original without one, answers ErrRejected; a client
// the provider does not accept, an unavailable provider and a provider no
// longer configured are transient, a refused destination answers
// ErrAddressNotAllowed, and no error repeats the provider's answer.
func TestOAuthRenewClassifiesFailures(t *testing.T) {
	flaky := newOAuthFlaky(t)
	f := newOAuthFixture(t, oauthtest.Options{}, func(fake *oauthtest.Provider) []provider {
		wrong := authProviderOf(t, "wrong-secret", fake, true)
		wrong.clientSecret = "not-the-secret"
		return []provider{wrong, authProviderOf(t, "closed", fake, false), flaky.provider(t, "flaky")}
	}, flaky.server.Certificate())
	state, _ := f.grant(t, "octocat")
	withProvider := func(name string) map[string][]byte {
		return map[string][]byte{"provider": []byte(name), "refresh_token": state["refresh_token"]}
	}

	cases := []struct {
		name     string
		state    map[string][]byte
		want     error
		rejected bool
		silent   bool
	}{
		{"wrong client secret", withProvider("wrong-secret"), credential.ErrUpstream, false, false},
		{"provider unavailable", withProvider("flaky"), credential.ErrUpstream, false, false},
		{"provider not configured", withProvider("gone"), nil, false, true},
		{"no refresh token", map[string][]byte{"provider": []byte(authTestProvider)}, credential.ErrRejected, true, true},
		{"destination refused", withProvider("closed"), credential.ErrAddressNotAllowed, false, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			calls := oauthCalls(f.fake)
			_, err := f.renew(t, c.state)
			if err == nil {
				t.Fatal("Renew succeeded")
			}
			if c.want != nil && !errors.Is(err, c.want) {
				t.Errorf("Renew = %v, want %v", err, c.want)
			}
			if errors.Is(err, credential.ErrRejected) != c.rejected {
				t.Errorf("Renew = %v; ErrRejected should be %v", err, c.rejected)
			}
			authCheckNoMarker(t, "Renew", err)
			if c.silent && oauthCalls(f.fake) != calls {
				t.Error("Renew reached the provider")
			}
		})
	}

	t.Run("grant withdrawn", func(t *testing.T) {
		f.fake.RevokeGrant("octocat")
		_, err := f.renew(t, state)
		if !errors.Is(err, credential.ErrRejected) {
			t.Errorf("Renew after the grant was withdrawn = %v, want ErrRejected", err)
		}
		authCheckNoMarker(t, "Renew", err)
	})
}

// TestOAuthDiscardRevokesBothTokens checks that Discard revokes the refresh
// token and the access token once each when the provider has a revocation
// address, that a failure of one still revokes the other, that without the
// address nothing is sent, that an original without a refresh token has the
// access token alone revoked, and that a refused destination answers
// ErrAddressNotAllowed.
func TestOAuthDiscardRevokesBothTokens(t *testing.T) {
	t.Run("both revoked", func(t *testing.T) {
		f := newOAuthFixture(t, oauthtest.Options{Revocation: true}, nil)
		state, value := f.grant(t, "octocat")
		if err := f.m.oauth.Discard(t.Context(), f.support(authTestProvider), state, value); err != nil {
			t.Fatalf("Discard: %v", err)
		}
		refresh, access := string(state["refresh_token"]), string(value["access_token"])
		if got := slices.Sorted(slices.Values(f.fake.Revoked())); !slices.Equal(got, slices.Sorted(slices.Values([]string{refresh, access}))) {
			t.Errorf("the provider revoked %v, want the refresh and the access token once each", got)
		}
		if f.fake.TokenValid(refresh) || f.fake.TokenValid(access) {
			t.Error("a discarded token is still valid")
		}
	})

	t.Run("one fails", func(t *testing.T) {
		flaky := newOAuthFlaky(t)
		f := newOAuthFixture(t, oauthtest.Options{}, func(*oauthtest.Provider) []provider {
			return []provider{flaky.provider(t, "flaky")}
		}, flaky.server.Certificate())
		state := map[string][]byte{"provider": []byte("flaky"), "refresh_token": []byte("rt-1")}
		value := map[string][]byte{"access_token": []byte("at-1"), "token_type": []byte("Bearer")}
		for _, hint := range []string{"refresh_token", "access_token"} {
			flaky.failOn(hint)
			err := f.m.oauth.Discard(t.Context(), f.support("flaky"), state, value)
			if !errors.Is(err, credential.ErrUpstream) {
				t.Errorf("Discard with the %s revocation failing = %v, want ErrUpstream", hint, err)
			}
			authCheckNoMarker(t, "Discard", err)
			if got := flaky.requests(); !slices.Equal(got, []string{"refresh_token:rt-1", "access_token:at-1"}) {
				t.Errorf("with the %s revocation failing the provider received %v, want both tokens", hint, got)
			}
		}
	})

	t.Run("no revocation address", func(t *testing.T) {
		f := newOAuthFixture(t, oauthtest.Options{}, nil)
		state, value := f.grant(t, "octocat")
		calls := oauthCalls(f.fake)
		if err := f.m.oauth.Discard(t.Context(), f.support(authTestProvider), state, value); err != nil {
			t.Errorf("Discard without a revocation address: %v", err)
		}
		if oauthCalls(f.fake) != calls {
			t.Error("Discard without a revocation address sent a request")
		}
	})

	t.Run("no refresh token", func(t *testing.T) {
		f := newOAuthFixture(t, oauthtest.Options{Revocation: true}, nil)
		_, value := f.grant(t, "octocat")
		state := map[string][]byte{"provider": []byte(authTestProvider)}
		if err := f.m.oauth.Discard(t.Context(), f.support(authTestProvider), state, value); err != nil {
			t.Fatalf("Discard: %v", err)
		}
		if got := f.fake.Revoked(); !slices.Equal(got, []string{string(value["access_token"])}) {
			t.Errorf("the provider revoked %d tokens, want the access token alone", len(got))
		}
	})

	t.Run("destination refused", func(t *testing.T) {
		f := newOAuthFixture(t, oauthtest.Options{Revocation: true}, func(fake *oauthtest.Provider) []provider {
			return []provider{authProviderOf(t, "closed", fake, false)}
		})
		state, value := f.grant(t, "octocat")
		state["provider"] = []byte("closed")
		err := f.m.oauth.Discard(t.Context(), f.support("closed"), state, value)
		if !errors.Is(err, credential.ErrAddressNotAllowed) {
			t.Errorf("Discard through a client that refuses the address = %v, want ErrAddressNotAllowed", err)
		}
		if n := f.fake.Calls("/revoke"); n != 0 {
			t.Errorf("the revocation endpoint received %d requests, want none", n)
		}
	})
}

// TestOAuthRevokeAccessToken checks that Revoke revokes the access token alone,
// sends nothing when the provider has no revocation address and answers
// ErrAddressNotAllowed for a refused destination.
func TestOAuthRevokeAccessToken(t *testing.T) {
	f := newOAuthFixture(t, oauthtest.Options{Revocation: true}, nil)
	state, value := f.grant(t, "octocat")
	if err := f.m.oauth.Revoke(t.Context(), f.support(authTestProvider), state, value); err != nil {
		t.Fatalf("Revoke: %v", err)
	}
	access := string(value["access_token"])
	if got := f.fake.Revoked(); !slices.Equal(got, []string{access}) {
		t.Errorf("the provider revoked %d tokens, want the access token alone", len(got))
	}
	if f.fake.TokenValid(access) || !f.fake.TokenValid(string(state["refresh_token"])) {
		t.Error("Revoke did not revoke exactly the access token")
	}

	plain := newOAuthFixture(t, oauthtest.Options{}, nil)
	state, value = plain.grant(t, "octocat")
	calls := oauthCalls(plain.fake)
	if err := plain.m.oauth.Revoke(t.Context(), plain.support(authTestProvider), state, value); err != nil {
		t.Errorf("Revoke without a revocation address: %v", err)
	}
	if oauthCalls(plain.fake) != calls {
		t.Error("Revoke without a revocation address sent a request")
	}

	closed := newOAuthFixture(t, oauthtest.Options{Revocation: true}, func(fake *oauthtest.Provider) []provider {
		return []provider{authProviderOf(t, "closed", fake, false)}
	})
	state, value = closed.grant(t, "octocat")
	state["provider"] = []byte("closed")
	if err := closed.m.oauth.Revoke(t.Context(), closed.support("closed"), state, value); !errors.Is(err, credential.ErrAddressNotAllowed) {
		t.Errorf("Revoke through a client that refuses the address = %v, want ErrAddressNotAllowed", err)
	}
}

// TestOAuthRenewerIsRegistered checks that the oauth renewer shares one value
// across uses and that the registry hands it out under the name oauth.
func TestOAuthRenewerIsRegistered(t *testing.T) {
	tm := newTestManager(t, engines[0], withRealConstructors("newOAuthRenewer"), withKinds(oauthKindResource()))
	if tm.m.oauth.PerHolder() {
		t.Error("the oauth renewer issues per holder")
	}
	if r, ok := tm.m.oauth.(oauthRenewer); !ok || r.m != tm.m {
		t.Fatalf("the kept oauth renewer is a %T, want the manager's oauthRenewer", tm.m.oauth)
	}
	k, ok := tm.m.kinds.lookup(kindOAuth)
	if !ok || k.Renewer != tm.m.oauth {
		t.Errorf("lookup(oauth) = %T, %v; want the manager's oauth renewer", k.Renewer, ok)
	}
	listed := slices.IndexFunc(tm.m.kinds.list(), func(k credential.Kind) bool { return k.Name == kindOAuth })
	if listed < 0 || tm.m.kinds.list()[listed].Renewer != tm.m.oauth {
		t.Error("list does not hand out the manager's oauth renewer under oauth")
	}
}
