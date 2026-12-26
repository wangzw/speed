package session

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/db"
	"github.com/vislake/speed/pkg/event"
)

// The first external assumption: a token a client chose is no session.
func TestAPresetTokenIsNoSession(t *testing.T) {
	forEachDialect(t, func(t *testing.T, d dialectCase) {
		f := newFixture(t, d)
		f.accounts.add(alice, nil)
		const preset = "attacker-chosen-token-0123456789abcdefghijk"

		if got := outcomeOf(f.verify(preset)); got.String() != "denied" {
			t.Errorf("a preset token is %s, want denied", got)
		}

		ctx, err := f.p.sm.Load(context.Background(), preset)
		noErr(t, err)
		pl := payload{
			SID: "sid-fixation", Account: string(alice), Kind: string(authn.SessionBrowser),
			Methods: []authn.Method{authn.MethodPassword}, Assurance: authn.AssuranceSingle, AuthTime: epoch,
			Idle: epoch.Add(time.Hour), Expires: epoch.Add(2 * time.Hour),
		}
		f.p.sm.Put(ctx, payloadKey, pl)
		token, _, err := f.p.sm.Commit(ctx)
		noErr(t, err)
		if token == preset {
			t.Fatal("the session was committed under the token the client chose")
		}
		row, err := f.p.byID(context.Background(), "sid-fixation")
		noErr(t, err)
		if row.TokenHash.String != storeKey(token) {
			t.Error("the row is not stored under the token the server drew")
		}
		if got := outcomeOf(f.verify(preset)); got.String() != "denied" {
			t.Errorf("the preset token is %s after the session was made, want denied", got)
		}
		if got := outcomeOf(f.verify(token)); got.String() != "authenticated" {
			t.Errorf("the drawn token is %s, want authenticated", got)
		}
	})
}

// TestCreateRefusesWhatASessionIsNotMadeFrom checks that create refuses what
// a session is not made from.
func TestCreateRefusesWhatASessionIsNotMadeFrom(t *testing.T) {
	f := newFixture(t, dialects[0])
	f.accounts.add(alice, nil)
	bad := map[string]func(*authn.NewSession){
		"a service session":        func(in *authn.NewSession) { in.Kind = authn.SessionService },
		"no kind":                  func(in *authn.NewSession) { in.Kind = "" },
		"an unknown kind":          func(in *authn.NewSession) { in.Kind = "cookie" },
		"no account":               func(in *authn.NewSession) { in.Account = "" },
		"a malformed account":      func(in *authn.NewSession) { in.Account = "a b" },
		"a static account":         func(in *authn.NewSession) { in.Account = "static.root" },
		"no method":                func(in *authn.NewSession) { in.Methods = nil },
		"a method twice":           func(in *authn.NewSession) { in.Methods = []authn.Method{authn.MethodSMS, authn.MethodSMS} },
		"a method outside the set": func(in *authn.NewSession) { in.Methods = []authn.Method{"telepathy"} },
		"the workload method on a browser session": func(in *authn.NewSession) {
			in.Methods = []authn.Method{authn.MethodWorkload}
		},
		"the workload method on a token session": func(in *authn.NewSession) {
			in.Kind, in.Methods = authn.SessionToken, []authn.Method{authn.MethodWorkload}
		},
		"the client-secret method on a browser session": func(in *authn.NewSession) {
			in.Methods = []authn.Method{authn.MethodClientSecret}
		},
		"the client-secret method on a token session": func(in *authn.NewSession) {
			in.Kind, in.Methods = authn.SessionToken, []authn.Method{authn.MethodClientSecret}
		},
		"too many methods": func(in *authn.NewSession) {
			in.Methods = []authn.Method{
				authn.MethodPassword, authn.MethodSMS, authn.MethodTOTP, authn.MethodWebAuthn,
				authn.MethodOAuth, authn.MethodOIDC, authn.MethodSAML, authn.MethodStatic, authn.MethodClientSecret,
			}
		},
		"an unstated level":        func(in *authn.NewSession) { in.Assurance = authn.AssuranceNone },
		"a malformed provider":     func(in *authn.NewSession) { in.Provider = "not-a-uuid" },
		"an IdP level without one": func(in *authn.NewSession) { in.IDPAssured, in.Assurance = true, authn.AssuranceMulti },
		"an IdP level that is not multi-factor": func(in *authn.NewSession) {
			in.IDPAssured, in.Provider = true, provider
		},
		"no authentication time": func(in *authn.NewSession) { in.AuthTime = time.Time{} },
		"a negative period":      func(in *authn.NewSession) { in.AbsoluteTTL = -time.Second },
		"a period past the setting": func(in *authn.NewSession) {
			in.AbsoluteTTL = defaults.AbsoluteTimeout + time.Second
		},
		"a bound browser session": func(in *authn.NewSession) { in.BoundTenant = "tenant-a" },
		"an OAuth client on a browser session": func(in *authn.NewSession) {
			in.OAuthClient = authn.OAuthClient{ID: "client-1", Name: "Acme App"}
		},
		"a workload session without a bound tenant": func(in *authn.NewSession) {
			in.Kind, in.Methods = authn.SessionWorkload, []authn.Method{authn.MethodWorkload}
			in.AbsoluteTTL = time.Hour
		},
		"an OAuth client on a workload session": func(in *authn.NewSession) {
			in.Kind, in.Methods = authn.SessionWorkload, []authn.Method{authn.MethodWorkload}
			in.BoundTenant = "tenant-a"
			in.AbsoluteTTL = time.Hour
			in.OAuthClient = authn.OAuthClient{ID: "client-1", Name: "Acme App"}
		},
		"an OAuth client without an identifier": func(in *authn.NewSession) {
			in.Kind, in.OAuthClient = authn.SessionToken, authn.OAuthClient{Name: "Acme App"}
		},
		"a malformed bound tenant on a token session": func(in *authn.NewSession) {
			in.Kind, in.BoundTenant = authn.SessionToken, "a b"
		},
		"a control character in the bound tenant": func(in *authn.NewSession) {
			in.Kind, in.BoundTenant = authn.SessionToken, "a\tb"
		},
		"a client-secret session with a bound tenant": func(in *authn.NewSession) {
			in.Kind, in.Methods, in.BoundTenant = authn.SessionToken, []authn.Method{authn.MethodClientSecret}, "tenant-a"
		},
	}
	for name, mutate := range bad {
		t.Run(name, func(t *testing.T) {
			in := newBrowser(alice)
			mutate(&in)
			_, err := f.p.Create(context.Background(), in)
			if !errors.Is(err, authn.ErrInvalidArgument) {
				t.Errorf("Create = %v, want ErrInvalidArgument", err)
			}
			if n := f.count(alice) + f.count("static.root"); n != 0 {
				t.Errorf("a refused session left %d rows", n)
			}
		})
	}
}

// TestATokenSessionCarriesItsBoundTenant checks that a token session created
// with a bound tenant returns it from Status and StatusFresh, and that an
// inactive status carries it empty.
func TestATokenSessionCarriesItsBoundTenant(t *testing.T) {
	forEachDialect(t, func(t *testing.T, d dialectCase) {
		f := newFixture(t, d)
		f.accounts.add(alice, nil)
		in := newToken1(alice)
		in.BoundTenant = "tenant-a"
		issued := f.create(in)

		if st := f.status(issued.ID); st.BoundTenant != "tenant-a" {
			t.Errorf("Status carries the bound tenant %q, want tenant-a", st.BoundTenant)
		}
		st, err := f.p.StatusFresh(context.Background(), issued.ID)
		noErr(t, err)
		if st.BoundTenant != "tenant-a" {
			t.Errorf("StatusFresh carries the bound tenant %q, want tenant-a", st.BoundTenant)
		}

		f.disable(alice)
		st, err = f.p.StatusFresh(context.Background(), issued.ID)
		noErr(t, err)
		if st.Active || st.BoundTenant != "" {
			t.Errorf("an inactive status carries %+v, want no bound tenant", st)
		}
	})
}

// TestATokenSessionCarriesItsOAuthClient checks that a token session created for
// an OAuth client returns it from Get, List, Status and StatusFresh, and that an
// inactive status carries no client.
func TestATokenSessionCarriesItsOAuthClient(t *testing.T) {
	forEachDialect(t, func(t *testing.T, d dialectCase) {
		f := newFixture(t, d)
		f.accounts.add(alice, nil)
		in := newToken1(alice)
		in.OAuthClient = authn.OAuthClient{ID: "client-1", Name: "Acme App"}
		issued := f.create(in)

		info, err := f.p.Get(context.Background(), issued.ID)
		noErr(t, err)
		want := authn.OAuthClient{ID: "client-1", Name: "Acme App"}
		if info.OAuthClient != want {
			t.Errorf("Get carries the OAuth client %+v, want %+v", info.OAuthClient, want)
		}
		list, err := f.p.List(context.Background(), alice)
		noErr(t, err)
		var found bool
		for _, it := range list {
			if it.ID == issued.ID {
				found = true
				if it.OAuthClient != want {
					t.Errorf("List carries the OAuth client %+v, want %+v", it.OAuthClient, want)
				}
			}
		}
		if !found {
			t.Fatalf("List does not hold the token session %s", issued.ID)
		}
		if st := f.status(issued.ID); st.OAuthClientID != "client-1" {
			t.Errorf("Status carries the OAuth client %q, want client-1", st.OAuthClientID)
		}
		st, err := f.p.StatusFresh(context.Background(), issued.ID)
		noErr(t, err)
		if st.OAuthClientID != "client-1" {
			t.Errorf("StatusFresh carries the OAuth client %q, want client-1", st.OAuthClientID)
		}

		f.disable(alice)
		st, err = f.p.StatusFresh(context.Background(), issued.ID)
		noErr(t, err)
		if st.Active || st.OAuthClientID != "" {
			t.Errorf("an inactive status carries %+v, want no OAuth client", st)
		}
	})
}

// TestASessionPayloadWithoutTheClientKeyDecodesWithNoClient checks that a token
// session created with no client stores no key and reads back as the zero client.
func TestASessionPayloadWithoutTheClientKeyDecodesWithNoClient(t *testing.T) {
	forEachDialect(t, func(t *testing.T, d dialectCase) {
		f := newFixture(t, d)
		f.accounts.add(alice, nil)
		issued := f.create(newToken1(alice))
		if data := f.row(issued.ID).Data; strings.Contains(data, "oauth_client") {
			t.Fatalf("a session created with no client stores the key: %s", data)
		}
		info, err := f.p.Get(context.Background(), issued.ID)
		noErr(t, err)
		if info.OAuthClient != (authn.OAuthClient{}) {
			t.Errorf("Get carries the OAuth client %+v, want the zero value", info.OAuthClient)
		}
		if st := f.status(issued.ID); !st.Active || st.OAuthClientID != "" {
			t.Errorf("Status = %+v, want an active status with no client", st)
		}
	})
}

// the period of a session follows its kind, the caller's request and the SSO
// setting, and is written to the row.
func TestThePeriodOfASessionFollowsItsKind(t *testing.T) {
	forEachDialect(t, func(t *testing.T, d dialectCase) {
		f := newFixture(t, d)
		f.accounts.add(alice, nil)
		start := f.clock.Now()

		cases := []struct {
			name     string
			mutate   func(*authn.NewSession)
			settings map[string]time.Duration
			want     time.Duration
			idle     bool
		}{
			{"browser", func(*authn.NewSession) {}, nil, 12 * time.Hour, true},
			{"token", func(in *authn.NewSession) { in.Kind = authn.SessionToken }, nil, 720 * time.Hour, false},
			{"browser from SSO", func(in *authn.NewSession) { in.Provider = provider }, nil, 8 * time.Hour, true},
			{"token from SSO", func(in *authn.NewSession) { in.Kind, in.Provider = authn.SessionToken, provider }, nil, 8 * time.Hour, false},
			{
				"browser from SSO with a longer SSO period", func(in *authn.NewSession) { in.Provider = provider },
				map[string]time.Duration{ssoAbsolutePath: 30 * 24 * time.Hour},
				12 * time.Hour, true,
			},
			{"a shorter period asked for", func(in *authn.NewSession) { in.AbsoluteTTL = time.Hour }, nil, time.Hour, true},
			{"a shorter period asked for from SSO", func(in *authn.NewSession) { in.AbsoluteTTL, in.Provider = 4*time.Hour, provider }, nil, 4 * time.Hour, true},
			{"the SSO period under a longer one asked for", func(in *authn.NewSession) { in.AbsoluteTTL, in.Provider = 10*time.Hour, provider }, nil, 8 * time.Hour, true},
			{"a configured browser period", func(*authn.NewSession) {}, map[string]time.Duration{absoluteTimeoutPath: 2 * time.Hour}, 2 * time.Hour, true},
		}
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				for k, v := range c.settings {
					f.settings.set(k, v)
					defer f.settings.set(k, declaredDefault(k))
				}
				in := newBrowser(alice)
				c.mutate(&in)
				issued := f.create(in)
				row := f.row(issued.ID)
				if !row.ExpiresAt.Time.Equal(start.Add(c.want)) || !issued.ExpiresAt.Equal(start.Add(c.want)) {
					t.Errorf("expires_at = %s and Issued.ExpiresAt = %s, want %s from the start",
						row.ExpiresAt.Time, issued.ExpiresAt, c.want)
				}
				if c.idle != row.IdleExpiresAt.Valid {
					t.Errorf("idle_expires_at valid = %v, want %v", row.IdleExpiresAt.Valid, c.idle)
				}
				if c.idle && !row.IdleExpiresAt.Time.Equal(start.Add(defaults.IdleTimeout)) {
					t.Errorf("idle_expires_at = %s, want the idle timeout from the start", row.IdleExpiresAt.Time)
				}
			})
		}
	})
}

// TestATokenSessionOutlivesTheIdleTimeout checks that a token session
// outlives the idle timeout.
func TestATokenSessionOutlivesTheIdleTimeout(t *testing.T) {
	forEachDialect(t, func(t *testing.T, d dialectCase) {
		f := newFixture(t, d)
		f.accounts.add(alice, nil)
		issued := f.create(newToken1(alice))
		if issued.Token != "" {
			t.Error("a token session was issued a cookie value")
		}
		f.clock.Advance(24 * time.Hour)
		if !f.status(issued.ID).Active {
			t.Error("a token session ended with the idle timeout of a browser session")
		}
		f.clock.Advance(696*time.Hour - time.Second)
		if !f.status(issued.ID).Active {
			t.Error("a token session ended before its absolute period")
		}
		f.clock.Advance(2 * time.Second)
		if f.status(issued.ID).Active {
			t.Error("a token session outlived its absolute period")
		}
	})
}

// TestAServiceSessionLastsAsLongAsItsSecret checks that a service session
// lasts as long as its secret.
func TestAServiceSessionLastsAsLongAsItsSecret(t *testing.T) {
	forEachDialect(t, func(t *testing.T, d dialectCase) {
		f := newFixture(t, d)
		f.accounts.add(alice, nil)
		ctx := context.Background()
		start := f.clock.Now()
		expires := start.Add(90 * 24 * time.Hour)

		id, err := f.p.ForCredential(ctx, alice, "cred-a", &expires, "acme")
		noErr(t, err)
		for _, advance := range []time.Duration{time.Hour, 24 * time.Hour, 60 * 24 * time.Hour} {
			f.clock.Advance(advance)
			if !f.status(id).Active {
				t.Fatalf("the session of a secret that has not expired is not active at %s", f.clock.Now().Sub(start))
			}
		}
		f.clock.Advance(30 * 24 * time.Hour)
		if f.status(id).Active {
			t.Error("the session outlived its secret")
		}

		renewed := f.clock.Now().Add(30 * 24 * time.Hour)
		again, err := f.p.ForCredential(ctx, alice, "cred-a", &renewed, "acme")
		noErr(t, err)
		if again != id {
			t.Errorf("ForCredential returned %s for the secret that has %s", again, id)
		}
		if !f.row(id).ExpiresAt.Time.Equal(renewed) || !f.status(id).Active {
			t.Error("the session is not renewed to the secret's new expiry")
		}

		forever, err := f.p.ForCredential(ctx, alice, "cred-b", nil, "acme")
		noErr(t, err)
		if f.row(forever).ExpiresAt.Valid {
			t.Error("the session of a secret without an expiry has one")
		}
		f.clock.Advance(1000 * 24 * time.Hour)
		if !f.status(forever).Active {
			t.Error("the session of a secret without an expiry ended")
		}
	})
}

// TestABrowserSessionEndsAtEitherPeriod checks that a browser session ends at
// either period.
func TestABrowserSessionEndsAtEitherPeriod(t *testing.T) {
	forEachDialect(t, func(t *testing.T, d dialectCase) {
		f := newFixture(t, d)
		f.accounts.add(alice, nil)

		idle := f.create(newBrowser(alice))
		f.clock.Advance(20 * time.Second)
		if got := outcomeOf(f.verify(idle.Token)); got.String() != "authenticated" {
			t.Fatalf("a request inside the idle timeout is %s", got)
		}
		f.clock.Advance(defaults.IdleTimeout)
		if got := outcomeOf(f.verify(idle.Token)); got.String() != "denied" {
			t.Errorf("past the idle timeout the verdict is %s, want denied", got)
		}

		used := f.create(newBrowser(alice))
		start := f.clock.Now()
		for f.clock.Now().Before(start.Add(defaults.AbsoluteTimeout)) {
			f.clock.Advance(20 * time.Minute)
			got := outcomeOf(f.verify(used.Token))
			if f.clock.Now().Before(start.Add(defaults.AbsoluteTimeout)) && got.String() != "authenticated" {
				t.Fatalf("%s into the session the verdict is %s", f.clock.Now().Sub(start), got)
			}
			if !f.clock.Now().Before(start.Add(defaults.AbsoluteTimeout)) && got.String() != "denied" {
				t.Fatalf("at the absolute period the verdict is %s, want denied", got)
			}
		}
	})
}

// checks that ForCredential makes one row under concurrent first calls.
func TestForCredentialIsOneRowUnderConcurrentFirstCalls(t *testing.T) {
	forEachDialect(t, func(t *testing.T, d dialectCase) {
		f := newFixture(t, d)
		f.accounts.add(alice, nil)
		const callers = 8
		ids := make([]authn.SessionID, callers)
		errs := make([]error, callers)
		var wg sync.WaitGroup
		start := make(chan struct{})
		for i := range callers {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				ids[i], errs[i] = f.p.ForCredential(context.Background(), alice, "cred-race", nil, "acme")
			}()
		}
		close(start)
		wg.Wait()
		for i := range callers {
			if errs[i] != nil {
				t.Fatalf("caller %d: %v", i, errs[i])
			}
			if ids[i] != ids[0] {
				t.Errorf("caller %d got %s and caller 0 got %s: one secret has two sessions", i, ids[i], ids[0])
			}
		}
		if n := f.count(alice); n != 1 {
			t.Errorf("the table holds %d rows for the secret, want 1", n)
		}
	})
}

// checks that ForCredential refuses a revoked row and does not revive it.
func TestForCredentialRefusesARevokedRowAndDoesNotRevive(t *testing.T) {
	forEachDialect(t, func(t *testing.T, d dialectCase) {
		f := newFixture(t, d)
		f.accounts.add(alice, nil)
		ctx := context.Background()
		id, err := f.p.ForCredential(ctx, alice, "cred-r", nil, "acme")
		noErr(t, err)
		noErr(t, f.p.RevokeCredential(ctx, "cred-r", authn.ReasonAdmin))
		noErr(t, f.p.RevokeCredential(ctx, "cred-r", authn.ReasonAdmin))
		noErr(t, f.p.RevokeCredential(ctx, "never-made", authn.ReasonAdmin))

		if _, err := f.p.ForCredential(ctx, alice, "cred-r", nil, "acme"); !errors.Is(err, authn.ErrSessionRevoked) {
			t.Fatalf("ForCredential on a revoked row = %v, want ErrSessionRevoked", err)
		}
		row := f.row(id)
		if !row.RevokedAt.Valid || row.RevokeReason.String != authn.ReasonAdmin {
			t.Errorf("the row is no longer revoked: %+v", row)
		}
		if f.status(id).Active {
			t.Error("a revoked service session is active")
		}
		if got := len(f.bus.published(authn.EventSessionRevoked)); got != 1 {
			t.Errorf("%d revocation events for one revocation, want 1", got)
		}
	})
}

// TestAServiceClientIsRestoredAfterTheAccountIsDisabledAndEnabled checks that
// a service client is restored after the account is disabled and enabled.
func TestAServiceClientIsRestoredAfterTheAccountIsDisabledAndEnabled(t *testing.T) {
	forEachDialect(t, func(t *testing.T, d dialectCase) {
		f := newFixture(t, d)
		f.accounts.add(alice, nil)
		ctx := context.Background()
		id, err := f.p.ForCredential(ctx, alice, "cred-d", nil, "acme")
		noErr(t, err)
		created := f.row(id).CreatedAt

		f.clock.Advance(time.Hour)
		f.disable(alice)
		noErr(t, f.p.AccountDisabled(ctx, alice))
		if f.status(id).Active {
			t.Fatal("a service session of a disabled account is active")
		}
		f.clock.Advance(time.Hour)
		f.enable(alice)
		if f.status(id).Active {
			t.Fatal("the session is active again before the client exchanged its secret: it is older than valid_after")
		}
		if f.row(id).RevokedAt.Valid {
			t.Fatal("disabling the account revoked a service session, which only the secret ends")
		}

		again, err := f.p.ForCredential(ctx, alice, "cred-d", nil, "acme")
		noErr(t, err)
		if again != id {
			t.Errorf("ForCredential returned %s, want the row %s", again, id)
		}
		row := f.row(id)
		if !row.CreatedAt.Equal(f.clock.Now()) || row.CreatedAt.Equal(created) {
			t.Errorf("created_at = %s, want now (%s) and not %s", row.CreatedAt, f.clock.Now(), created)
		}
		if !f.status(id).Active {
			t.Error("the service session is not restored")
		}
	})
}

// checks that ForCredential refuses what it cannot answer for.
func TestForCredentialRefusesWhatItCannotAnswerFor(t *testing.T) {
	f := newFixture(t, dialects[0])
	f.accounts.add(alice, nil)
	f.accounts.add(bob, nil)
	ctx := context.Background()
	if _, err := f.p.ForCredential(ctx, alice, "cred-x", nil, "acme"); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		account authn.AccountID
		cred    string
		want    error
	}{
		"another account's secret": {bob, "cred-x", authn.ErrInvalidArgument},
		"an empty identifier":      {alice, "", authn.ErrInvalidArgument},
		"a static account":         {"static.root", "cred-y", authn.ErrInvalidArgument},
		"an account that is gone":  {"acct-gone", "cred-z", authn.ErrAccountNotFound},
	} {
		if _, err := f.p.ForCredential(ctx, c.account, c.cred, nil, "acme"); !errors.Is(err, c.want) {
			t.Errorf("%s: ForCredential = %v, want %v", name, err, c.want)
		}
	}
	f.accounts.failWith(errors.New("account store down"))
	if _, err := f.p.ForCredential(ctx, alice, "cred-x", nil, "acme"); !errors.Is(err, authn.ErrUnavailable) {
		t.Errorf("ForCredential with the account store down = %v, want ErrUnavailable", err)
	}
}

// TestForCredentialRequiresAndCarriesTheBoundTenant checks the bound tenant of a
// service session: required, stored in the row, checked against an existing row,
// and read without a write when nothing changes.
func TestForCredentialRequiresAndCarriesTheBoundTenant(t *testing.T) {
	forEachDialect(t, func(t *testing.T, d dialectCase) {
		f := newFixture(t, d)
		f.accounts.add(alice, nil)
		ctx := context.Background()

		if _, err := f.p.ForCredential(ctx, alice, "cred-t", nil, ""); !errors.Is(err, authn.ErrInvalidArgument) {
			t.Fatalf("ForCredential with an empty bound tenant = %v, want ErrInvalidArgument", err)
		}
		if n := f.count(alice); n != 0 {
			t.Fatalf("the refused call left %d row(s), want none", n)
		}

		id, err := f.p.ForCredential(ctx, alice, "cred-t", nil, "acme")
		noErr(t, err)
		if got := f.status(id).BoundTenant; got != "acme" {
			t.Errorf("the new session's bound tenant = %q, want acme", got)
		}

		if _, err = f.p.ForCredential(ctx, alice, "cred-t", nil, "beta"); !errors.Is(err, authn.ErrInvalidArgument) {
			t.Errorf("ForCredential with another bound tenant = %v, want ErrInvalidArgument", err)
		}
		if got := f.status(id).BoundTenant; got != "acme" {
			t.Errorf("the refused call changed the bound tenant to %q", got)
		}

		f.sql.reset()
		again, err := f.p.ForCredential(ctx, alice, "cred-t", nil, "acme")
		noErr(t, err)
		if again != id {
			t.Errorf("ForCredential returned %s, want the existing row %s", again, id)
		}
		if n := f.sql.count("INSERT"); n != 0 {
			t.Errorf("an unchanged ForCredential wrote %d INSERT statement(s)", n)
		}
		if n := f.sql.count("UPDATE"); n != 0 {
			t.Errorf("an unchanged ForCredential wrote %d UPDATE statement(s)", n)
		}

		noErr(t, f.p.RevokeCredential(ctx, "cred-t", authn.ReasonAdmin))
		if _, err := f.p.ForCredential(ctx, alice, "cred-t", nil, "acme"); !errors.Is(err, authn.ErrSessionRevoked) {
			t.Errorf("ForCredential on a revoked row = %v, want ErrSessionRevoked", err)
		}
	})
}

// TestForCredentialWithAnExpiryWritesNothingWhenNothingChanges checks that a
// repeated ForCredential with the same non-nil expiry only reads, and that the
// expiry compares at microsecond precision.
func TestForCredentialWithAnExpiryWritesNothingWhenNothingChanges(t *testing.T) {
	forEachDialect(t, func(t *testing.T, d dialectCase) {
		f := newFixture(t, d)
		f.accounts.add(alice, nil)
		ctx := context.Background()
		expires := f.clock.Now().Add(time.Hour).Add(500 * time.Nanosecond)

		id, err := f.p.ForCredential(ctx, alice, "cred-exp", &expires, "acme")
		noErr(t, err)

		f.sql.reset()
		again, err := f.p.ForCredential(ctx, alice, "cred-exp", &expires, "acme")
		noErr(t, err)
		if again != id {
			t.Errorf("ForCredential returned %s, want the existing row %s", again, id)
		}
		if n := f.sql.count("INSERT"); n != 0 {
			t.Errorf("an unchanged ForCredential wrote %d INSERT statement(s)", n)
		}
		if n := f.sql.count("UPDATE"); n != 0 {
			t.Errorf("an unchanged ForCredential wrote %d UPDATE statement(s)", n)
		}

		sameMicro := expires.Add(400 * time.Nanosecond)
		f.sql.reset()
		again, err = f.p.ForCredential(ctx, alice, "cred-exp", &sameMicro, "acme")
		noErr(t, err)
		if again != id {
			t.Errorf("ForCredential returned %s, want the existing row %s", again, id)
		}
		if n := f.sql.count("UPDATE"); n != 0 {
			t.Errorf("an expiry differing below a microsecond wrote %d UPDATE statement(s)", n)
		}
	})
}

// TestRevokeAccountKeepsTheExceptionAndLeavesServiceSessions checks that
// revoke account keeps the exception and leaves service sessions.
func TestRevokeAccountKeepsTheExceptionAndLeavesServiceSessions(t *testing.T) {
	forEachDialect(t, func(t *testing.T, d dialectCase) {
		f := newFixture(t, d)
		f.accounts.add(alice, nil)
		f.accounts.add(bob, nil)
		ctx := context.Background()
		keep := f.create(newBrowser(alice))
		other := f.create(newBrowser(alice))
		tok := f.create(newToken1(alice))
		svc, err := f.p.ForCredential(ctx, alice, "cred-ra", nil, "acme")
		noErr(t, err)
		bobs := f.create(newBrowser(bob))

		want := []authn.SessionID{other.ID, tok.ID}
		slices.Sort(want)
		revoked, err := f.p.RevokeAccount(ctx, alice, keep.ID, authn.ReasonPasswordChange)
		noErr(t, err)
		slices.Sort(revoked)
		if !slices.Equal(revoked, want) {
			t.Errorf("RevokeAccount revoked %v, want %v (one browser and one token session)", revoked, want)
		}
		for id, wantRevoked := range map[authn.SessionID]bool{keep.ID: false, other.ID: true, tok.ID: true, svc: false, bobs.ID: false} {
			if got := f.row(id).RevokedAt.Valid; got != wantRevoked {
				t.Errorf("session %s revoked = %v, want %v", f.row(id).Kind, got, wantRevoked)
			}
		}
		if got := f.row(other.ID).RevokeReason.String; got != authn.ReasonPasswordChange {
			t.Errorf("revoke_reason = %q, want %q", got, authn.ReasonPasswordChange)
		}
		events := f.bus.published(authn.EventSessionRevoked)
		if len(events) != 1 {
			t.Fatalf("%d events, want 1", len(events))
		}
		var payload authn.SessionRevoked
		noErr(t, event.DecodePayload(events[0].Payload, &payload))
		if payload != (authn.SessionRevoked{AccountID: string(alice), Scope: "all", ReasonClass: authn.ReasonPasswordChange}) {
			t.Errorf("payload = %+v", payload)
		}

		revoked, err = f.p.RevokeAccount(ctx, alice, "", authn.ReasonAdmin)
		noErr(t, err)
		if !slices.Equal(revoked, []authn.SessionID{keep.ID}) {
			t.Errorf("revoking all the rest revoked %v, want the one session %v", revoked, keep.ID)
		}
		revoked, err = f.p.RevokeAccount(ctx, alice, "", authn.ReasonAdmin)
		noErr(t, err)
		if len(revoked) != 0 {
			t.Errorf("revoking again revoked %v, want nothing", revoked)
		}
		if _, err := f.p.RevokeAccount(ctx, alice, "", authn.ReasonThrottled); !errors.Is(err, authn.ErrInvalidArgument) {
			t.Errorf("a reason that is only for a log line was accepted: %v", err)
		}
	})
}

// TestRevocableSessionsIsTheSetRevokeAccountEnds checks that the sessions
// RevocableSessions names and the ones RevokeAccount reports ending are one set.
func TestRevocableSessionsIsTheSetRevokeAccountEnds(t *testing.T) {
	forEachDialect(t, func(t *testing.T, d dialectCase) {
		f := newFixture(t, d)
		f.accounts.add(alice, nil)
		f.accounts.add(bob, nil)
		ctx := context.Background()

		live := f.create(newBrowser(alice))
		expired := f.create(newBrowser(alice))
		f.exec("UPDATE "+tableName+" SET expires_at = ? WHERE id = ?",
			f.clock.Now().Add(-time.Second).UTC(), string(expired.ID))
		alreadyRevoked := f.create(newBrowser(alice))
		noErr(t, f.p.Revoke(ctx, alreadyRevoked.ID, authn.ReasonSelf))
		svc, err := f.p.ForCredential(ctx, alice, "cred-ra", nil, "acme")
		noErr(t, err)
		bobs := f.create(newBrowser(bob))

		want := []authn.SessionID{live.ID, expired.ID}
		slices.Sort(want)

		read, err := f.p.RevocableSessions(ctx, alice)
		noErr(t, err)
		slices.Sort(read)
		if !slices.Equal(read, want) {
			t.Errorf("RevocableSessions named %v, want %v: the unrevoked browser rows, "+
				"the one past its deadline among them", read, want)
		}

		ended, err := f.p.RevokeAccount(ctx, alice, "", authn.ReasonAdmin)
		noErr(t, err)
		slices.Sort(ended)
		if !slices.Equal(ended, read) {
			t.Errorf("RevokeAccount reported ending %v and the set read was %v: one set, not two", ended, read)
		}
		for _, id := range want {
			if !f.row(id).RevokedAt.Valid {
				t.Errorf("session %s was named as ended and is not revoked", id)
			}
		}
		for _, id := range []authn.SessionID{svc, bobs.ID} {
			if f.row(id).RevokedAt.Valid {
				t.Errorf("session %s was revoked by another account's bulk revocation, or though it is a service session", id)
			}
		}
	})
}

// TestRevokeIsIdempotentAndSaysWhy checks that revoke is idempotent and says
// why.
func TestRevokeIsIdempotentAndSaysWhy(t *testing.T) {
	forEachDialect(t, func(t *testing.T, d dialectCase) {
		f := newFixture(t, d)
		f.accounts.add(alice, nil)
		ctx := context.Background()
		issued := f.create(newBrowser(alice))

		noErr(t, f.p.Revoke(ctx, issued.ID, authn.ReasonSelf))
		first := f.row(issued.ID)
		f.clock.Advance(time.Minute)
		noErr(t, f.p.Revoke(ctx, issued.ID, authn.ReasonAdmin))
		second := f.row(issued.ID)
		if !second.RevokedAt.Time.Equal(first.RevokedAt.Time) || second.RevokeReason.String != authn.ReasonSelf {
			t.Errorf("a second revocation changed the first: %+v then %+v", first, second)
		}
		noErr(t, f.p.Revoke(ctx, "never-made", authn.ReasonSelf))

		events := f.bus.published(authn.EventSessionRevoked)
		if len(events) != 1 {
			t.Fatalf("%d events for one revocation, want 1", len(events))
		}
		var payload authn.SessionRevoked
		noErr(t, event.DecodePayload(events[0].Payload, &payload))
		want := authn.SessionRevoked{SessionID: string(issued.ID), AccountID: string(alice), Scope: "one", ReasonClass: authn.ReasonSelf}
		if payload != want {
			t.Errorf("payload = %+v, want %+v", payload, want)
		}
		for _, reason := range []string{"", "because", authn.ReasonThrottled} {
			if err := f.p.Revoke(ctx, issued.ID, reason); !errors.Is(err, authn.ErrInvalidArgument) {
				t.Errorf("reason %q: Revoke = %v, want ErrInvalidArgument", reason, err)
			}
		}
		if got := outcomeOf(f.verify(issued.Token)); got.String() != "denied" {
			t.Errorf("a revoked session's token is %s", got)
		}
	})
}

// TestAFailedPublishDoesNotFailARevocation checks that a failed publish does
// not fail a revocation.
func TestAFailedPublishDoesNotFailARevocation(t *testing.T) {
	f := newFixture(t, dialects[0])
	f.accounts.add(alice, nil)
	issued := f.create(newBrowser(alice))
	f.bus.failWith(errors.New("bus closed"))
	noErr(t, f.p.Revoke(context.Background(), issued.ID, authn.ReasonSelf))
	if !f.row(issued.ID).RevokedAt.Valid {
		t.Error("the session is not revoked")
	}
	if !strings.Contains(f.logs.String(), "level=WARN") {
		t.Errorf("a failed publish was not written at Warn:\n%s", f.logs.String())
	}
}

// TestEvictionRevokesTheLeastRecentlyUsed checks that eviction revokes the
// least recently used.
func TestEvictionRevokesTheLeastRecentlyUsed(t *testing.T) {
	forEachDialect(t, func(t *testing.T, d dialectCase) {
		f := newFixture(t, d)
		f.accounts.add(alice, nil)
		f.accounts.add(bob, nil)
		f.settings.set(maxPerAccountPath, 2)
		ctx := context.Background()

		first := f.create(newBrowser(alice))
		f.clock.Advance(time.Second)
		second := f.create(newBrowser(alice))
		f.clock.Advance(time.Second)
		bobs := f.create(newBrowser(bob))
		f.exec("UPDATE "+tableName+" SET last_seen_at = ? WHERE id = ?", f.clock.Now().UTC(), string(first.ID))
		f.clock.Advance(time.Second)

		third := f.create(newBrowser(alice))
		for id, wantRevoked := range map[authn.SessionID]bool{first.ID: false, second.ID: true, third.ID: false, bobs.ID: false} {
			if got := f.row(id).RevokedAt.Valid; got != wantRevoked {
				t.Errorf("session %s revoked = %v, want %v", id, got, wantRevoked)
			}
		}
		if got := f.row(second.ID).RevokeReason.String; got != authn.ReasonEvicted {
			t.Errorf("revoke_reason = %q, want %q", got, authn.ReasonEvicted)
		}
		events := f.bus.published(authn.EventSessionRevoked)
		if len(events) != 1 {
			t.Fatalf("%d events, want 1", len(events))
		}
		var payload authn.SessionRevoked
		noErr(t, event.DecodePayload(events[0].Payload, &payload))
		if payload.ReasonClass != authn.ReasonEvicted || payload.SessionID != string(second.ID) {
			t.Errorf("payload = %+v", payload)
		}

		_, err := f.p.ForCredential(ctx, alice, "cred-e", nil, "acme")
		noErr(t, err)
		f.create(newToken1(alice))
		if live, err := f.p.List(ctx, alice); err != nil || len(live) != 2 {
			t.Errorf("the account holds %d live sessions (%v), want the limit, 2", len(live), err)
		}
	})
}

// checks that Rotate gives a new token and keeps the session.
func TestRotateGivesANewTokenAndKeepsTheSession(t *testing.T) {
	forEachDialect(t, func(t *testing.T, d dialectCase) {
		f := newFixture(t, d)
		f.accounts.add(alice, nil)
		ctx := context.Background()
		issued := f.create(newBrowser(alice))
		before := f.row(issued.ID)
		if outcomeOf(f.verify(issued.Token)).String() != "authenticated" {
			t.Fatal("the new session does not authenticate")
		}

		rotated, err := f.p.Rotate(ctx, issued.ID)
		noErr(t, err)
		if rotated.ID != issued.ID || rotated.Token == "" || rotated.Token == issued.Token || !rotated.ExpiresAt.Equal(issued.ExpiresAt) {
			t.Errorf("Rotate returned %+v for %+v", rotated, issued)
		}
		after := f.row(issued.ID)
		if !after.ExpiresAt.Time.Equal(before.ExpiresAt.Time) || after.Data != before.Data || !after.CreatedAt.Equal(before.CreatedAt) {
			t.Error("rotation changed more than the token")
		}
		if got := outcomeOf(f.verify(issued.Token)); got.String() != "denied" {
			t.Errorf("the old token is %s after rotation, want denied", got)
		}
		if got := outcomeOf(f.verify(rotated.Token)); got.String() != "authenticated" {
			t.Errorf("the new token is %s", got)
		}

		noErr(t, f.p.Revoke(ctx, issued.ID, authn.ReasonSelf))
		if _, err := f.p.Rotate(ctx, issued.ID); !errors.Is(err, authn.ErrSessionRevoked) {
			t.Errorf("Rotate of a revoked session = %v, want ErrSessionRevoked", err)
		}
		if _, err := f.p.Rotate(ctx, "never-made"); !errors.Is(err, authn.ErrSessionNotFound) {
			t.Errorf("Rotate of an unknown session = %v, want ErrSessionNotFound", err)
		}
	})
}

// checks that Rotate does nothing for the other kinds.
func TestRotateHasNothingToDoForTheOtherKinds(t *testing.T) {
	f := newFixture(t, dialects[0])
	f.accounts.add(alice, nil)
	ctx := context.Background()
	tok := f.create(newToken1(alice))
	svc, err := f.p.ForCredential(ctx, alice, "cred-rot", nil, "acme")
	noErr(t, err)
	for _, id := range []authn.SessionID{tok.ID, svc} {
		before := f.row(id)
		issued, err := f.p.Rotate(ctx, id)
		noErr(t, err)
		if issued.ID != id || issued.Token != "" {
			t.Errorf("Rotate of a %s session = %+v", before.Kind, issued)
		}
		after := f.row(id)
		if after.TokenHash != before.TokenHash || after.Data != before.Data {
			t.Errorf("Rotate changed a %s session", before.Kind)
		}
	}
}

// checks that Elevate records the step-up and rotates the token.
func TestElevateRecordsTheStepUpAndRotates(t *testing.T) {
	forEachDialect(t, func(t *testing.T, d dialectCase) {
		f := newFixture(t, d)
		f.accounts.add(alice, nil)
		ctx := context.Background()
		issued := f.create(newBrowser(alice))
		before := f.row(issued.ID)
		f.clock.Advance(time.Minute)

		stepUp := authn.Elevation{
			Methods: []authn.Method{authn.MethodPassword, authn.MethodTOTP}, Assurance: authn.AssuranceMulti,
			AuthTime: f.clock.Now(),
		}
		elevated, err := f.p.Elevate(ctx, issued.ID, stepUp)
		noErr(t, err)
		if elevated.ID != issued.ID || elevated.Token == "" || elevated.Token == issued.Token {
			t.Fatalf("Elevate returned %+v", elevated)
		}
		after := f.row(issued.ID)
		if !after.ExpiresAt.Time.Equal(before.ExpiresAt.Time) {
			t.Error("the absolute period moved")
		}
		p := principalOf(f.verify(elevated.Token))
		if p.Assurance != authn.AssuranceMulti || len(p.Methods) != 2 || !p.AuthTime.Equal(stepUp.AuthTime) || p.Session != issued.ID {
			t.Errorf("the principal after the step-up is %+v", p)
		}
		if got := outcomeOf(f.verify(issued.Token)); got.String() != "denied" {
			t.Errorf("the token from before the step-up is %s", got)
		}

		for name, e := range map[string]authn.Elevation{
			"an IdP level on a local session": {Methods: stepUp.Methods, Assurance: authn.AssuranceMulti, IDPAssured: true, AuthTime: f.clock.Now()},
			"no methods":                      {Assurance: authn.AssuranceMulti, AuthTime: f.clock.Now()},
			"an unstated level":               {Methods: stepUp.Methods, AuthTime: f.clock.Now()},
			"no time":                         {Methods: stepUp.Methods, Assurance: authn.AssuranceMulti},
		} {
			if _, err := f.p.Elevate(ctx, issued.ID, e); !errors.Is(err, authn.ErrInvalidArgument) {
				t.Errorf("%s: Elevate = %v, want ErrInvalidArgument", name, err)
			}
		}
		if _, err := f.p.Elevate(ctx, "never-made", stepUp); !errors.Is(err, authn.ErrSessionNotFound) {
			t.Errorf("Elevate of an unknown session = %v", err)
		}
	})
}

// checks that Elevate on a token session issues no token.
func TestElevateOnATokenSessionKeepsNoToken(t *testing.T) {
	f := newFixture(t, dialects[0])
	f.accounts.add(alice, nil)
	ctx := context.Background()
	tok := f.create(newToken1(alice))
	elevated, err := f.p.Elevate(ctx, tok.ID, authn.Elevation{
		Methods: []authn.Method{authn.MethodPassword, authn.MethodTOTP}, Assurance: authn.AssuranceMulti, AuthTime: epoch,
	})
	noErr(t, err)
	if elevated.Token != "" || elevated.ID != tok.ID {
		t.Errorf("Elevate on a token session returned %+v", elevated)
	}
	if st := f.status(tok.ID); st.Assurance != authn.AssuranceMulti {
		t.Errorf("the level after the step-up is %v", st.Assurance)
	}
	svc, err := f.p.ForCredential(ctx, alice, "cred-el", nil, "acme")
	noErr(t, err)
	if _, err := f.p.Elevate(ctx, svc, authn.Elevation{
		Methods: []authn.Method{authn.MethodPassword}, Assurance: authn.AssuranceSingle, AuthTime: epoch,
	}); !errors.Is(err, authn.ErrInvalidArgument) {
		t.Errorf("Elevate on a service session = %v, want ErrInvalidArgument", err)
	}
}

// checks that SetImpersonation attaches and ends a record.
func TestSetImpersonationAttachesAndEndsARecord(t *testing.T) {
	forEachDialect(t, func(t *testing.T, d dialectCase) {
		f := newFixture(t, d)
		f.accounts.add(alice, nil)
		ctx := context.Background()
		issued := f.create(newBrowser(alice))

		attached, err := f.p.SetImpersonation(ctx, issued.ID, "grant-1")
		noErr(t, err)
		if attached.Token == "" || attached.Token == issued.Token {
			t.Errorf("SetImpersonation returned %+v", attached)
		}
		if got := f.row(issued.ID).ImpersonationID.String; got != "grant-1" {
			t.Errorf("impersonation_id = %q", got)
		}
		if info, getErr := f.p.Get(ctx, issued.ID); getErr != nil || info.ImpersonationID != "grant-1" {
			t.Errorf("Get = %+v, %v", info, getErr)
		}

		ended, err := f.p.SetImpersonation(ctx, issued.ID, "")
		noErr(t, err)
		if ended.Token != "" {
			t.Errorf("ending an impersonation rotated the token: %+v", ended)
		}
		if got := f.row(issued.ID).TokenHash.String; got == "" {
			t.Error("ending an impersonation cleared the token hash")
		}
		if got := outcomeOf(f.verify(attached.Token)).String(); got != "authenticated" {
			t.Errorf("the token in force before the end verifies as %s, want authenticated", got)
		}
		if f.row(issued.ID).ImpersonationID.Valid {
			t.Error("impersonation_id is not NULL after the record was ended")
		}
		for _, bad := range []string{strings.Repeat("g", maxGrantIDLen+1), "a\nb"} {
			if _, err := f.p.SetImpersonation(ctx, issued.ID, bad); !errors.Is(err, authn.ErrInvalidArgument) {
				t.Errorf("SetImpersonation(%q) = %v, want ErrInvalidArgument", bad, err)
			}
		}
		noErr(t, f.p.Revoke(ctx, issued.ID, authn.ReasonSelf))
		if _, err := f.p.SetImpersonation(ctx, issued.ID, "grant-2"); !errors.Is(err, authn.ErrSessionRevoked) {
			t.Errorf("SetImpersonation on a revoked session = %v, want ErrSessionRevoked", err)
		}
	})
}

// TestGetAndListCarryTheClientTheSessionWasOpenedFrom checks that get and list
// return the client recorded when the session was created, with the user agent
// cut to its stored bound.
func TestGetAndListCarryTheClientTheSessionWasOpenedFrom(t *testing.T) {
	forEachDialect(t, func(t *testing.T, d dialectCase) {
		f := newFixture(t, d)
		f.accounts.add(alice, nil)
		ctx := context.Background()

		in := newBrowser(alice)
		in.Client = authn.ClientInfo{IP: "198.51.100.4", UserAgent: "Mozilla/5.0 Chrome/120.0.0.0"}
		issued := f.create(in)
		long := newBrowser(alice)
		long.Client = authn.ClientInfo{IP: "2001:db8::1", UserAgent: strings.Repeat("a", maxUserAgent+5)}
		other := f.create(long)

		want := map[authn.SessionID]authn.ClientInfo{
			issued.ID: in.Client,
			other.ID:  {IP: long.Client.IP, UserAgent: strings.Repeat("a", maxUserAgent)},
		}
		for id, client := range want {
			info, err := f.p.Get(ctx, id)
			noErr(t, err)
			if info.Client != client {
				t.Errorf("Get carries the client %+v, want %+v", info.Client, client)
			}
		}
		list, err := f.p.List(ctx, alice)
		noErr(t, err)
		if len(list) != len(want) {
			t.Fatalf("List holds %d sessions, want %d", len(list), len(want))
		}
		for _, it := range list {
			if it.Client != want[it.ID] {
				t.Errorf("List carries the client %+v for %s, want %+v", it.Client, it.ID, want[it.ID])
			}
		}
	})
}

// TestGetAndListSayWhichSessionsAreThere checks that get and list say which
// sessions are there.
func TestGetAndListSayWhichSessionsAreThere(t *testing.T) {
	forEachDialect(t, func(t *testing.T, d dialectCase) {
		f := newFixture(t, d)
		f.accounts.add(alice, nil)
		f.accounts.add(bob, nil)
		ctx := context.Background()

		live := f.create(newBrowser(alice))
		f.clock.Advance(time.Second)
		tok := f.create(newToken1(alice))
		revoked := f.create(newBrowser(alice))
		noErr(t, f.p.Revoke(ctx, revoked.ID, authn.ReasonSelf))
		_, err := f.p.ForCredential(ctx, alice, "cred-l", nil, "acme")
		noErr(t, err)
		f.create(newBrowser(bob))
		f.exec("UPDATE "+tableName+" SET expires_at = ? WHERE id = ?", f.clock.Now().Add(-time.Second).UTC(), string(live.ID))
		other := f.create(newBrowser(alice))

		got, err := f.p.List(ctx, alice)
		noErr(t, err)
		var ids []authn.SessionID
		for _, info := range got {
			ids = append(ids, info.ID)
			if info.Account != alice || info.Revoked || info.Kind == authn.SessionService {
				t.Errorf("a listing holds %+v", info)
			}
		}
		if len(ids) != 2 || ids[0] != other.ID || ids[1] != tok.ID {
			t.Errorf("List = %v, want the live browser and token sessions, the newest first: %v", ids, []authn.SessionID{other.ID, tok.ID})
		}

		info, err := f.p.Get(ctx, revoked.ID)
		noErr(t, err)
		if !info.Revoked || info.Kind != authn.SessionBrowser || info.Assurance != authn.AssuranceSingle || info.ExpiresAt.IsZero() {
			t.Errorf("Get of a revoked session = %+v", info)
		}
		if info, err := f.p.Get(ctx, live.ID); err != nil || info.Revoked {
			t.Errorf("Get of an expired session = %+v, %v", info, err)
		}
		if _, err := f.p.Get(ctx, "never-made"); !errors.Is(err, authn.ErrSessionNotFound) {
			t.Errorf("Get of an unknown session = %v, want ErrSessionNotFound", err)
		}
	})
}

// checks that Current finds the session the request's cookie names.
func TestCurrentFindsTheSessionOfTheCookie(t *testing.T) {
	forEachDialect(t, func(t *testing.T, d dialectCase) {
		f := newFixture(t, d)
		f.accounts.add(alice, nil)
		issued := f.create(newBrowser(alice))
		revoked := f.create(newBrowser(alice))
		noErr(t, f.p.Revoke(context.Background(), revoked.ID, authn.ReasonSelf))

		request := func(token string) *testRequest { return newRequest(f.p.cookie.name(), token) }
		id, ok, err := f.p.Current(request(issued.Token).r)
		noErr(t, err)
		if !ok || id != issued.ID {
			t.Errorf("Current = %s, %v, want %s", id, ok, issued.ID)
		}
		for name, token := range map[string]string{
			"no cookie": "", "an unknown token": "unknown-token", "a revoked session": revoked.Token,
			"a value that is too long": strings.Repeat("x", maxTokenLen+1),
		} {
			var r *testRequest
			if name == "no cookie" {
				r = newRequest("", "")
			} else {
				r = request(token)
			}
			if id, ok, err := f.p.Current(r.r); ok || err != nil || id != "" {
				t.Errorf("%s: Current = %s, %v, %v, want nothing", name, id, ok, err)
			}
		}
		if _, ok, _ := f.p.Current(newRequest("another-cookie", issued.Token).r); ok {
			t.Error("a cookie of another name was read as the session cookie")
		}
	})
}

// TestStatusIsCachedAndStatusFreshIsNot checks that status is cached and
// status fresh is not.
func TestStatusIsCachedAndStatusFreshIsNot(t *testing.T) {
	forEachDialect(t, func(t *testing.T, d dialectCase) {
		f := newFixture(t, d)
		f.accounts.add(alice, nil)
		ctx := context.Background()
		issued := f.create(newBrowser(alice))
		f.sql.reset()

		for range 3 {
			if !f.status(issued.ID).Active {
				t.Fatal("the session is not active")
			}
		}
		if got := f.sql.count("SELECT"); got != 1 {
			t.Errorf("three Status calls read the table %d times, want 1", got)
		}
		f.sql.reset()
		for range 3 {
			st, err := f.p.StatusFresh(ctx, issued.ID)
			noErr(t, err)
			if !st.Active {
				t.Fatal("the session is not active")
			}
		}
		if got := f.sql.count("SELECT"); got != 3 {
			t.Errorf("three StatusFresh calls read the table %d times, want 3", got)
		}

		f.disable(alice)
		if !f.status(issued.ID).Active {
			t.Error("Status did not serve the cached answer inside check-ttl")
		}
		if st, err := f.p.StatusFresh(ctx, issued.ID); err != nil || st.Active {
			t.Errorf("StatusFresh = %+v, %v, want an inactive status", st, err)
		}
		f.clock.Advance(defaults.CheckTTL + time.Second)
		if f.status(issued.ID).Active {
			t.Error("Status still served the answer after check-ttl")
		}
		if _, err := f.p.Status(ctx, "never-made"); !errors.Is(err, authn.ErrSessionNotFound) {
			t.Errorf("Status of an unknown session = %v, want ErrSessionNotFound", err)
		}
		if _, err := f.p.StatusFresh(ctx, "never-made"); !errors.Is(err, authn.ErrSessionNotFound) {
			t.Errorf("StatusFresh of an unknown session = %v, want ErrSessionNotFound", err)
		}
	})
}

// TestAnInactiveStatusCarriesNothingToBuildAnIdentityFrom checks that an
// inactive status carries nothing to build an identity from.
func TestAnInactiveStatusCarriesNothingToBuildAnIdentityFrom(t *testing.T) {
	f := newFixture(t, dialects[0])
	f.accounts.add(alice, map[string]string{"dept": "eng"})
	in := newBrowser(alice)
	in.Provider, in.Attributes = provider, map[string]string{"idp.group": "staff"}
	issued := f.create(in)
	f.disable(alice)
	st, err := f.p.StatusFresh(context.Background(), issued.ID)
	noErr(t, err)
	if st.Active || len(st.Methods) != 0 || st.Assurance != authn.AssuranceNone || st.Provider != "" || len(st.Attributes) != 0 || !st.AuthTime.IsZero() {
		t.Errorf("an inactive status carries %+v", st)
	}
	if st.Account != alice || st.Kind != authn.SessionBrowser {
		t.Errorf("an inactive status does not say whose it is: %+v", st)
	}
}

// TestAnAccountThatIsGoneMakesTheSessionInactive checks that an account that
// is gone makes the session inactive.
func TestAnAccountThatIsGoneMakesTheSessionInactive(t *testing.T) {
	f := newFixture(t, dialects[0])
	f.accounts.add(alice, nil)
	issued := f.create(newBrowser(alice))
	f.accounts.remove(alice)
	if st, err := f.p.StatusFresh(context.Background(), issued.ID); err != nil || st.Active {
		t.Errorf("StatusFresh = %+v, %v, want an inactive status", st, err)
	}
	f.accounts.failWith(errors.New("account store down"))
	if _, err := f.p.StatusFresh(context.Background(), issued.ID); !errors.Is(err, authn.ErrUnavailable) {
		t.Errorf("StatusFresh with the account store down = %v, want ErrUnavailable", err)
	}
}

// TestAnAttributeSetBeyondTheBoundsIsRefused checks that an attribute set
// beyond the bounds is refused.
func TestAnAttributeSetBeyondTheBoundsIsRefused(t *testing.T) {
	f := newFixture(t, dialects[0])
	f.accounts.add(alice, nil)
	many := map[string]string{}
	for i := range authn.SessionIDPAttributesMax + 1 {
		many["idp.k"+string(rune('a'+i))] = "v"
	}
	for name, attrs := range map[string]map[string]string{
		"more entries than the bound":   many,
		"a key past the bound":          {"idp." + strings.Repeat("k", authn.SessionIDPKeyMax): "v"},
		"a value past the bound":        {"idp.k": strings.Repeat("v", authn.SessionIDPValueMax+1)},
		"a key outside the prefix":      {"dept": "eng"},
		"a key under the other prefix":  {"authn.flag": "yes"},
		"a control character":           {"idp.k": "a\x00b"},
		"a value that is not UTF-8":     {"idp.k": "\xff\xfe"},
		"a key that is only the prefix": {"idp.": "v"},
	} {
		in := newBrowser(alice)
		in.Attributes = attrs
		if _, err := f.p.Create(context.Background(), in); !errors.Is(err, authn.ErrInvalidArgument) {
			t.Errorf("%s: Create = %v, want ErrInvalidArgument", name, err)
		}
	}
	if f.count(alice) != 0 {
		t.Error("a refused session left a row")
	}

	full := map[string]string{}
	for i := range authn.SessionIDPAttributesMax {
		full["idp."+strings.Repeat(string(rune('a'+i)), authn.SessionIDPKeyMax-len(authn.ReservedPrefixIDP))] = strings.Repeat("v", authn.SessionIDPValueMax)
	}
	in := newBrowser(alice)
	in.Attributes = full
	issued := f.create(in)
	if st := f.status(issued.ID); len(st.Attributes) != authn.SessionIDPAttributesMax {
		t.Errorf("the status carries %d attributes, want %d", len(st.Attributes), authn.SessionIDPAttributesMax)
	}
}

// the table refuses a payload over 8 KiB whatever wrote it, and the two checks
// in code refuse it first.
func TestAPayloadOverTheBoundIsRefused(t *testing.T) {
	forEachDialect(t, func(t *testing.T, d dialectCase) {
		f := newFixture(t, d)
		f.accounts.add(alice, nil)
		now := f.clock.Now().UTC()
		insert := func(data string) error {
			return f.p.handle.Exec("INSERT INTO "+tableName+" (id, account_id, kind, data, created_at, last_seen_at, "+
				"idle_expires_at, expires_at) VALUES (?, ?, 'browser', ?, ?, ?, ?, ?)",
				"sid-"+data[:1], string(alice), data, now, now, now.Add(time.Hour), now.Add(time.Hour)).Error
		}
		if err := insert("a" + strings.Repeat("x", maxDataBytes-1)); err != nil {
			t.Errorf("a payload of exactly %d bytes was refused: %v", maxDataBytes, err)
		}
		if err := insert("b" + strings.Repeat("x", maxDataBytes)); err == nil {
			t.Errorf("the table took a payload of %d bytes", maxDataBytes+1)
		}
		if err := storeAdapterCommit(f, strings.Repeat("x", maxDataBytes+1)); !errors.Is(err, authn.ErrInvalidArgument) {
			t.Errorf("the adapter's commit = %v, want ErrInvalidArgument", err)
		}
		in := newBrowser(alice)
		in.Methods = []authn.Method{
			authn.MethodPassword, authn.MethodSMS, authn.MethodTOTP, authn.MethodWebAuthn,
			authn.MethodOAuth, authn.MethodOIDC, authn.MethodSAML, authn.MethodStatic,
		}
		in.Provider = provider
		in.Attributes = map[string]string{}
		for i := range authn.SessionIDPAttributesMax {
			in.Attributes["idp."+strings.Repeat(string(rune('a'+i)), 28)] = strings.Repeat("v", authn.SessionIDPValueMax)
		}
		issued := f.create(in)
		if n := len(f.row(issued.ID).Data); n >= maxDataBytes {
			t.Errorf("the largest payload the bounds allow is %d bytes, which is not under %d", n, maxDataBytes)
		}
	})
}

func storeAdapterCommit(f *fixture, blob string) error {
	return storeAdapter{p: f.p}.CommitCtx(context.Background(), "key", []byte(blob), f.clock.Now())
}

// TestEvictionNeverRevokesTheSessionJustMade keeps the session just created even
// when it is the least recently used.
func TestEvictionNeverRevokesTheSessionJustMade(t *testing.T) {
	f := newFixture(t, dialects[0])
	f.accounts.add(alice, nil)
	first := f.create(newBrowser(alice))
	f.clock.Advance(time.Second)
	second := f.create(newBrowser(alice))
	f.clock.Advance(time.Second)
	third := f.create(newBrowser(alice))

	ahead := f.clock.Now().Add(time.Hour).UTC()
	for _, id := range []authn.SessionID{first.ID, second.ID, third.ID} {
		f.exec("UPDATE "+tableName+" SET last_seen_at = ? WHERE id = ?", ahead, string(id))
	}
	f.settings.set(maxPerAccountPath, 1)

	fresh := f.create(newBrowser(alice))
	if f.row(fresh.ID).RevokedAt.Valid {
		t.Error("eviction revoked the session just made")
	}
	for _, id := range []authn.SessionID{first.ID, second.ID, third.ID} {
		if !f.row(id).RevokedAt.Valid {
			t.Errorf("session %s was not evicted to make room", id)
		}
	}
}

// A period exactly the kind's limit is the longest allowed and not past it: it
// is accepted and the session gets that period.
func TestAPeriodExactlyTheKindsLimitIsAccepted(t *testing.T) {
	f := newFixture(t, dialects[0])
	f.accounts.add(alice, nil)
	start := f.clock.Now()
	in := newBrowser(alice)
	in.AbsoluteTTL = defaults.AbsoluteTimeout
	issued := f.create(in)
	want := start.Add(defaults.AbsoluteTimeout)
	if !issued.ExpiresAt.Equal(want) || !f.row(issued.ID).ExpiresAt.Time.Equal(want) {
		t.Errorf("a period equal to the kind's limit gave expires_at %s, want %s", issued.ExpiresAt, want)
	}
}

// The store's own listing selects a live row alone: one whose absolute period
// ends exactly at the instant asked about is not listed.
func TestALiveRowWhoseAbsolutePeriodEndsExactlyNowIsNotListed(t *testing.T) {
	f := newFixture(t, dialects[0])
	f.accounts.add(alice, nil)
	issued := f.create(newBrowser(alice))
	f.exec("UPDATE "+tableName+" SET expires_at = ? WHERE id = ?", f.clock.Now().UTC(), string(issued.ID))

	live, err := f.p.List(context.Background(), alice)
	noErr(t, err)
	if len(live) != 0 {
		t.Errorf("a row whose absolute period ends exactly now is listed: %+v", live)
	}
}

// applyMigrationFile runs one of the module's migration files for the fixture's
// dialect, statement by statement.
func applyMigrationFile(t testing.TB, handle *gorm.DB, dialect db.Dialect, name string) {
	t.Helper()
	body, err := fs.ReadFile(migrationsFS, string(dialect)+"/"+name)
	if err != nil {
		t.Fatalf("reading %s: %v", name, err)
	}
	for statement := range strings.SplitSeq(string(body), ";") {
		if strings.TrimSpace(statement) == "" {
			continue
		}
		if err := handle.Exec(statement).Error; err != nil {
			t.Fatalf("applying %s: %v", name, err)
		}
	}
}

// applyWorkloadKindMigration widens the fixture's table to admit the workload
// kind, the way the module's second migration does.
func applyWorkloadKindMigration(t *testing.T, f *fixture) {
	t.Helper()
	applyMigrationFile(t, f.p.handle, f.d.dialect, "0002_workload_kind.sql")
}

// hasIndex reports whether the fixture's table still carries the named index.
func (f *fixture) hasIndex(name string) bool {
	f.t.Helper()
	var n int64
	var err error
	switch f.d.dialect {
	case db.Postgres:
		err = f.p.handle.Raw("SELECT COUNT(*) FROM pg_indexes WHERE tablename = 'authn_sessions' AND indexname = ?",
			name).Scan(&n).Error
	default:
		err = f.p.handle.Raw("SELECT COUNT(*) FROM sqlite_master WHERE type = 'index' AND name = ?",
			name).Scan(&n).Error
	}
	if err != nil {
		f.t.Fatalf("looking up the index %s: %v", name, err)
	}
	return n > 0
}

// rewritePayload changes a session's stored payload through the test's own
// encoding, as a store that wrote something else would.
func rewritePayload(t *testing.T, f *fixture, id authn.SessionID, mutate func(*payload)) {
	t.Helper()
	row := f.row(id)
	pl, ok, err := decodePayload([]byte(row.Data))
	if err != nil || !ok {
		t.Fatalf("reading the payload of %s: read %v, error %v", id, ok, err)
	}
	mutate(&pl)
	blob, err := encodePayload(pl)
	if err != nil {
		t.Fatalf("encoding the payload of %s: %v", id, err)
	}
	f.exec("UPDATE "+tableName+" SET data = ? WHERE id = ?", string(blob), string(id))
}

func newWorkload(account authn.AccountID) authn.NewSession {
	return authn.NewSession{
		Account:     account,
		Kind:        authn.SessionWorkload,
		Methods:     []authn.Method{authn.MethodWorkload},
		Assurance:   authn.AssuranceSingle,
		AuthTime:    epoch,
		Attributes:  map[string]string{"authn.workload.job": "42"},
		BoundTenant: "tenant-a",
		Client:      authn.ClientInfo{IP: "192.0.2.7", UserAgent: "test-agent"},
		AbsoluteTTL: time.Hour,
	}
}

// TestAWorkloadSessionCarriesItsFacts creates a workload session and reads its
// methods, assurance, authentication time, attributes, bound tenant and period
// back from the store.
func TestAWorkloadSessionCarriesItsFacts(t *testing.T) {
	forEachDialect(t, func(t *testing.T, d dialectCase) {
		f := newFixture(t, d)
		applyWorkloadKindMigration(t, f)
		f.accounts.add(alice, nil)

		issued := f.create(newWorkload(alice))
		if issued.Token != "" {
			t.Errorf("a workload session handed over the token %q, want none", issued.Token)
		}
		if !issued.ExpiresAt.Equal(epoch.Add(time.Hour)) {
			t.Errorf("the workload session expires at %v, want %v", issued.ExpiresAt, epoch.Add(time.Hour))
		}
		row := f.row(issued.ID)
		if row.Kind != string(authn.SessionWorkload) {
			t.Errorf("the row kind is %q, want workload", row.Kind)
		}
		if row.IdleExpiresAt.Valid {
			t.Error("a workload row carries an idle period")
		}

		st := f.status(issued.ID)
		if !st.Active {
			t.Fatal("a fresh workload session is inactive")
		}
		if st.Kind != authn.SessionWorkload {
			t.Errorf("the status kind is %q, want workload", st.Kind)
		}
		if len(st.Methods) != 1 || st.Methods[0] != authn.MethodWorkload {
			t.Errorf("the methods are %v, want [workload]", st.Methods)
		}
		if st.Assurance != authn.AssuranceSingle {
			t.Errorf("the assurance is %v, want single", st.Assurance)
		}
		if !st.AuthTime.Equal(epoch) {
			t.Errorf("the authentication time is %v, want %v", st.AuthTime, epoch)
		}
		if st.BoundTenant != "tenant-a" {
			t.Errorf("the bound tenant is %q, want tenant-a", st.BoundTenant)
		}
		if st.Attributes["authn.workload.job"] != "42" {
			t.Errorf("the attributes are %v, want the workload job 42", st.Attributes)
		}
		if !st.ExpiresAt.Equal(epoch.Add(time.Hour)) {
			t.Errorf("the status expiry is %v, want %v", st.ExpiresAt, epoch.Add(time.Hour))
		}
	})
}

// TestCreateRefusesWhatAWorkloadSessionIsNotMadeFrom holds Create to the rules
// of the workload kind: the workload method alone, a single factor, a positive
// period of at most an hour, workload attributes within the bounds and a
// well-formed bound tenant.
func TestCreateRefusesWhatAWorkloadSessionIsNotMadeFrom(t *testing.T) {
	f := newFixture(t, dialects[0])
	applyWorkloadKindMigration(t, f)
	f.accounts.add(alice, nil)
	bad := map[string]func(*authn.NewSession){
		"no period":             func(in *authn.NewSession) { in.AbsoluteTTL = 0 },
		"a period over an hour": func(in *authn.NewSession) { in.AbsoluteTTL = time.Hour + time.Second },
		"a negative period":     func(in *authn.NewSession) { in.AbsoluteTTL = -time.Second },
		"another method":        func(in *authn.NewSession) { in.Methods = []authn.Method{authn.MethodPassword} },
		"the workload method beside another": func(in *authn.NewSession) {
			in.Methods = []authn.Method{authn.MethodWorkload, authn.MethodPassword}
		},
		"a multi-factor level": func(in *authn.NewSession) { in.Assurance = authn.AssuranceMulti },
		"an idp attribute on a workload session": func(in *authn.NewSession) {
			in.Attributes = map[string]string{"idp.dept": "eng"}
		},
		"a workload attribute without its prefix": func(in *authn.NewSession) {
			in.Attributes = map[string]string{"job": "42"}
		},
		"too many workload attributes": func(in *authn.NewSession) {
			m := make(map[string]string, authn.SessionWorkloadAttributesMax+1)
			for i := 0; i <= authn.SessionWorkloadAttributesMax; i++ {
				m[fmt.Sprintf("authn.workload.k%d", i)] = "v"
			}
			in.Attributes = m
		},
		"a workload attribute value over the bound": func(in *authn.NewSession) {
			in.Attributes = map[string]string{"authn.workload.job": strings.Repeat("x", authn.SessionWorkloadValueMax+1)}
		},
		"no bound tenant":          func(in *authn.NewSession) { in.BoundTenant = "" },
		"a malformed bound tenant": func(in *authn.NewSession) { in.BoundTenant = "a b" },
	}
	for name, mutate := range bad {
		t.Run(name, func(t *testing.T) {
			in := newWorkload(alice)
			mutate(&in)
			if _, err := f.p.Create(context.Background(), in); !errors.Is(err, authn.ErrInvalidArgument) {
				t.Errorf("Create = %v, want ErrInvalidArgument", err)
			}
			if n := f.count(alice); n != 0 {
				t.Errorf("a refused workload session left %d rows", n)
			}
		})
	}
}

// TestAMethodTheKindCannotCarryIsRefusedOnEveryWrite holds Elevate to the same
// per-kind method rule Create applies, and refuses a workload session a step-up
// or an impersonation record the way a service session is refused. The row is
// unchanged in every case.
func TestAMethodTheKindCannotCarryIsRefusedOnEveryWrite(t *testing.T) {
	f := newFixture(t, dialects[0])
	applyWorkloadKindMigration(t, f)
	f.accounts.add(alice, nil)
	ctx := context.Background()
	stepUp := func(methods ...authn.Method) authn.Elevation {
		return authn.Elevation{Methods: methods, Assurance: authn.AssuranceSingle, AuthTime: epoch}
	}
	cases := []struct {
		name string
		make func() authn.SessionID
		run  func(authn.SessionID) error
	}{
		{
			name: "the workload method on a browser session",
			make: func() authn.SessionID { return f.create(newBrowser(alice)).ID },
			run: func(id authn.SessionID) error {
				_, err := f.p.Elevate(ctx, id, stepUp(authn.MethodPassword, authn.MethodWorkload))
				return err
			},
		},
		{
			name: "the workload method on a token session",
			make: func() authn.SessionID { return f.create(newToken1(alice)).ID },
			run: func(id authn.SessionID) error {
				_, err := f.p.Elevate(ctx, id, stepUp(authn.MethodWorkload))
				return err
			},
		},
		{
			name: "the client-secret method on a browser session",
			make: func() authn.SessionID { return f.create(newBrowser(alice)).ID },
			run: func(id authn.SessionID) error {
				_, err := f.p.Elevate(ctx, id, stepUp(authn.MethodPassword, authn.MethodClientSecret))
				return err
			},
		},
		{
			name: "the client-secret method on a token session",
			make: func() authn.SessionID { return f.create(newToken1(alice)).ID },
			run: func(id authn.SessionID) error {
				_, err := f.p.Elevate(ctx, id, stepUp(authn.MethodClientSecret))
				return err
			},
		},
		{
			name: "a step-up of a workload session",
			make: func() authn.SessionID { return f.create(newWorkload(alice)).ID },
			run: func(id authn.SessionID) error {
				step := stepUp(authn.MethodWorkload)
				step.AuthTime = epoch.Add(time.Minute)
				_, err := f.p.Elevate(ctx, id, step)
				return err
			},
		},
		{
			name: "an impersonation record on a workload session",
			make: func() authn.SessionID { return f.create(newWorkload(alice)).ID },
			run: func(id authn.SessionID) error {
				_, err := f.p.SetImpersonation(ctx, id, "grant-1")
				return err
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			id := tc.make()
			before := f.row(id)
			if err := tc.run(id); !errors.Is(err, authn.ErrInvalidArgument) {
				t.Errorf("%s = %v, want ErrInvalidArgument", tc.name, err)
			}
			after := f.row(id)
			if after.Data != before.Data || after.TokenHash != before.TokenHash ||
				after.ImpersonationID != before.ImpersonationID {
				t.Error("a refused write changed the row")
			}
		})
	}
}

// TestAWorkloadSessionExpiresAtItsDeadline checks that a workload row is live
// until its expires_at and inactive at that instant.
func TestAWorkloadSessionExpiresAtItsDeadline(t *testing.T) {
	forEachDialect(t, func(t *testing.T, d dialectCase) {
		f := newFixture(t, d)
		applyWorkloadKindMigration(t, f)
		f.accounts.add(alice, nil)
		ctx := context.Background()
		issued := f.create(newWorkload(alice))

		f.clock.Advance(time.Hour - time.Second)
		st, err := f.p.StatusFresh(ctx, issued.ID)
		noErr(t, err)
		if !st.Active {
			t.Error("a workload session one second before its deadline is inactive")
		}

		f.clock.Advance(time.Second)
		st, err = f.p.StatusFresh(ctx, issued.ID)
		noErr(t, err)
		if st.Active {
			t.Error("a workload session is active at its deadline")
		}
	})
}

// TestCreatingAWorkloadSessionEvictsNothing checks that making a workload
// session runs no eviction, even after max-per-account is lowered below the
// number of browser sessions the account already holds.
func TestCreatingAWorkloadSessionEvictsNothing(t *testing.T) {
	forEachDialect(t, func(t *testing.T, d dialectCase) {
		f := newFixture(t, d)
		applyWorkloadKindMigration(t, f)
		f.accounts.add(alice, nil)
		first := f.create(newBrowser(alice))
		second := f.create(newBrowser(alice))

		f.settings.set(maxPerAccountPath, 1)
		f.create(newWorkload(alice))

		for _, id := range []authn.SessionID{first.ID, second.ID} {
			if st := f.status(id); !st.Active {
				t.Errorf("the browser session %s was evicted by a workload create", id)
			}
		}
	})
}

// TestTheWorkloadRowCheckRefusesARowOutsideTheKindsShape checks the migration's
// per-kind CHECK: a workload row carries no idle period and a non-null expiry.
func TestTheWorkloadRowCheckRefusesARowOutsideTheKindsShape(t *testing.T) {
	forEachDialect(t, func(t *testing.T, d dialectCase) {
		f := newFixture(t, d)
		applyWorkloadKindMigration(t, f)
		f.accounts.add(alice, nil)
		ctx := context.Background()
		base := func(id string) sessionRow {
			return sessionRow{
				ID: id, AccountID: string(alice), Kind: string(authn.SessionWorkload),
				Data: "{}", CreatedAt: epoch, LastSeenAt: epoch, ExpiresAt: nullTime(epoch.Add(time.Hour)),
			}
		}

		if err := f.p.insert(ctx, base("sid-workload-ok")); err != nil {
			t.Fatalf("a workload row with an expiry and no idle period was refused: %v", err)
		}
		withIdle := base("sid-workload-idle")
		withIdle.IdleExpiresAt = nullTime(epoch.Add(time.Hour))
		if err := f.p.insert(ctx, withIdle); err == nil {
			t.Error("a workload row carrying an idle period was written")
		}
		withoutExpiry := base("sid-workload-no-expiry")
		withoutExpiry.ExpiresAt = nullTime(time.Time{})
		if err := f.p.insert(ctx, withoutExpiry); err == nil {
			t.Error("a workload row without an expiry was written")
		}
	})
}

// TestAWorkloadSessionStaysOutsideTheListingRevocationAndTheAccountLimit
// checks that a workload row is not listed, is not among the rows RevokeAccount
// ends, and takes no max-per-account slot.
func TestAWorkloadSessionStaysOutsideTheListingRevocationAndTheAccountLimit(t *testing.T) {
	forEachDialect(t, func(t *testing.T, d dialectCase) {
		f := newFixture(t, d)
		applyWorkloadKindMigration(t, f)
		f.accounts.add(alice, nil)
		f.settings.set(maxPerAccountPath, 1)

		browser := f.create(newBrowser(alice))
		workload := f.create(newWorkload(alice))

		if st := f.status(browser.ID); !st.Active {
			t.Error("a browser session was evicted by a workload session")
		}
		list, err := f.p.List(context.Background(), alice)
		noErr(t, err)
		if len(list) != 1 || list[0].ID != browser.ID {
			t.Errorf("the listing is %v, want only the browser session %s", list, browser.ID)
		}
		revocable, err := f.p.RevocableSessions(context.Background(), alice)
		noErr(t, err)
		if len(revocable) != 1 || revocable[0] != browser.ID {
			t.Errorf("the revocable set is %v, want only the browser session %s", revocable, browser.ID)
		}
		ended, err := f.p.RevokeAccount(context.Background(), alice, "", authn.ReasonAdmin)
		noErr(t, err)
		if len(ended) != 1 || ended[0] != browser.ID {
			t.Errorf("RevokeAccount ended %v, want only the browser session %s", ended, browser.ID)
		}
		if row := f.row(workload.ID); row.RevokedAt.Valid {
			t.Error("RevokeAccount revoked the workload session")
		}
		if st := f.status(workload.ID); !st.Active {
			t.Error("the workload session is no longer active after RevokeAccount")
		}
	})
}

// TestAWorkloadRowCarryingIdPAttributesAuthenticatesNobody checks that a payload
// of another origin is corrupt and takes the session out of use.
func TestAWorkloadRowCarryingIdPAttributesAuthenticatesNobody(t *testing.T) {
	f := newFixture(t, dialects[0])
	applyWorkloadKindMigration(t, f)
	f.accounts.add(alice, nil)
	issued := f.create(newWorkload(alice))
	rewritePayload(t, f, issued.ID, func(pl *payload) {
		pl.Attributes = map[string]string{"idp.dept": "eng"}
	})
	st, err := f.p.StatusFresh(context.Background(), issued.ID)
	noErr(t, err)
	if st.Active {
		t.Error("a workload row carrying idp.* attributes is active")
	}
}

// TestABrowserOrTokenRowCarryingWorkloadAttributesAuthenticatesNobody checks the
// other direction of the same rule.
func TestABrowserOrTokenRowCarryingWorkloadAttributesAuthenticatesNobody(t *testing.T) {
	f := newFixture(t, dialects[0])
	f.accounts.add(alice, nil)

	browser := f.create(newBrowser(alice))
	rewritePayload(t, f, browser.ID, func(pl *payload) {
		pl.Attributes = map[string]string{"authn.workload.job": "42"}
	})
	if got := outcomeOf(f.verify(browser.Token)); got.String() != "denied" {
		t.Errorf("a browser row carrying authn.workload.* attributes is %s, want denied", got)
	}

	token := f.create(newToken1(alice))
	rewritePayload(t, f, token.ID, func(pl *payload) {
		pl.Attributes = map[string]string{"authn.workload.job": "42"}
	})
	st, err := f.p.StatusFresh(context.Background(), token.ID)
	noErr(t, err)
	if st.Active {
		t.Error("a token row carrying authn.workload.* attributes is active")
	}
}

// TestMigration0002WidensTheKindAndKeepsTheRowsAndIndexes applies the second
// migration over an existing table and checks that the rows and the lookup
// indexes survive and that a workload session is admitted.
func TestMigration0002WidensTheKindAndKeepsTheRowsAndIndexes(t *testing.T) {
	forEachDialect(t, func(t *testing.T, d dialectCase) {
		f := newFixture(t, d)
		f.accounts.add(alice, nil)
		browser := f.create(newBrowser(alice))
		token := f.create(newToken1(alice))

		applyWorkloadKindMigration(t, f)

		for _, id := range []authn.SessionID{browser.ID, token.ID} {
			if _, err := f.p.byID(context.Background(), id); err != nil {
				t.Errorf("the row %s did not survive the migration: %v", id, err)
			}
		}
		for _, name := range []string{"authn_sessions_account", "authn_sessions_expires"} {
			if !f.hasIndex(name) {
				t.Errorf("the index %s did not survive the migration", name)
			}
		}
		f.create(newWorkload(alice))
	})
}
