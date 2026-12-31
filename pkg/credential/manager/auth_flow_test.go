package manager

import (
	"errors"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/credential/internal/oauthtest"
)

// journeyAccessTTL is the lifetime of the access tokens the fake provider of
// the journeys issues.
const journeyAccessTTL = 30 * time.Minute

// newJourneyFixture builds an authorization fixture against a fake provider
// with a revocation endpoint, whose oauth kind is declared and served by the
// real oauth renewer.
func newJourneyFixture(t *testing.T, e engine) *authFixture {
	t.Helper()
	return newAuthFixture(t, e, oauthtest.Options{AccessTTL: journeyAccessTTL, Revocation: true}, nil,
		withRealConstructors("newOAuthRenewer"), withKinds(oauthKindResource()))
}

// journeyRenewer returns the renewer the registry holds for oauth and the
// Support the registry builds for an oauth credential of authTestProvider.
func (f *authFixture) journeyRenewer(t *testing.T) (credential.Renewer, credential.Support) {
	t.Helper()
	k, ok := f.tm.m.kinds.lookup(kindOAuth)
	if _, real := k.Renewer.(oauthRenewer); !ok || !real {
		t.Fatalf("lookup(oauth) = %T, %v; want the real oauth renewer", k.Renewer, ok)
	}
	return k.Renewer, f.tm.m.kinds.support(f.ctx, kindOAuth, authTestTenant, authTestProvider)
}

// journeyRenewAndDiscard renews credential id from the original the database
// holds and checks the new access token, then discards the stored original and
// value and checks that the provider honours neither stored token any more.
func (f *authFixture) journeyRenewAndDiscard(t *testing.T, id string) {
	t.Helper()
	state, value := authColumns(t, f.credential(t, id))
	renewer, s := f.journeyRenewer(t)
	renewed, err := renewer.Renew(f.ctx, s, state, nil)
	if err != nil {
		t.Fatalf("Renew: %v", err)
	}
	access := string(renewed.Fields[oauthValueAccess])
	if len(renewed.Fields) != 2 || access == "" || access == string(value[oauthValueAccess]) || !f.fake.TokenValid(access) {
		t.Errorf("Renew handed out the keys of %d fields, want a new valid access_token and token_type", len(renewed.Fields))
	}
	if want := f.tm.manual.Now().Add(journeyAccessTTL); !renewed.ExpiresAt.Equal(want) || renewed.State != nil {
		t.Errorf("Renew expires at %v with state %v, want %v and the original kept", renewed.ExpiresAt, renewed.State != nil, want)
	}

	if err := renewer.Discard(f.ctx, s, state, value); err != nil {
		t.Fatalf("Discard: %v", err)
	}
	if f.fake.TokenValid(string(state[oauthStateRefresh])) || f.fake.TokenValid(string(value[oauthValueAccess])) {
		t.Error("the provider still honours a stored token after Discard")
	}
	if _, err := renewer.Renew(f.ctx, s, state, nil); !errors.Is(err, credential.ErrRejected) {
		t.Errorf("Renew after Discard = %v, want ErrRejected", err)
	}
}

// TestAuthorizationCodeJourneyAtTheManager checks that a credential a code
// flow stored renews through the registered oauth renewer and its Support,
// and that discarding it retires both stored tokens at the provider.
func TestAuthorizationCodeJourneyAtTheManager(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newJourneyFixture(t, e)
		r := authRequest(credential.FlowCode, "alice")
		s, err := f.tm.m.Begin(f.ctx, r)
		if err != nil {
			t.Fatalf("Begin: %v", err)
		}
		code := f.fake.ConsentURL(s.URL, "octocat")
		c, err := f.tm.m.Complete(f.ctx, r.Owner, s.State, code)
		if err != nil || c.Kind != kindOAuth || c.State != credential.StateValid || c.Account != "octocat" {
			t.Fatalf("Complete = %+v, %v; want a valid oauth credential of octocat", c, err)
		}
		f.tm.manual.Advance(20 * time.Minute)
		f.journeyRenewAndDiscard(t, c.ID)
	})
}

// TestDeviceJourneyAtTheManager checks that a credential a device flow stored
// renews through the registered oauth renewer and its Support, and that
// discarding it retires both stored tokens at the provider.
func TestDeviceJourneyAtTheManager(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newJourneyFixture(t, e)
		s, err := f.tm.m.Begin(f.ctx, authRequest(credential.FlowDevice, "alice"))
		if err != nil {
			t.Fatalf("Begin: %v", err)
		}
		if _, err = f.tm.m.Poll(f.ctx, s.ID); !errors.Is(err, credential.ErrPending) {
			t.Fatalf("Poll before approval = %v, want ErrPending", err)
		}
		f.exec(t, "UPDATE "+authSessionsTable+" SET last_polled_at = NOW - poll_interval WHERE id = ?", s.ID)
		f.fake.ConsentDevice(s.UserCode, "octocat")
		done, err := f.tm.m.Poll(f.ctx, s.ID)
		if err != nil || done.Status != credential.AuthCompleted || done.Credential == "" {
			t.Fatalf("Poll after approval = %+v, %v; want the completed session", done, err)
		}
		f.tm.manual.Advance(20 * time.Minute)
		f.journeyRenewAndDiscard(t, done.Credential)
	})
}

// TestReauthorizationThenRenew checks that after the provider withdrew a
// grant and the credential was reauthorized for the same account, renewing
// reads the new original from the database and succeeds.
func TestReauthorizationThenRenew(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newJourneyFixture(t, e)
		f.tm.changes.afterCommitFn = registerCommitAction
		orig := f.authorize(t, authRequest(credential.FlowCode, "alice"), "octocat")
		oldState, _ := authColumns(t, f.credential(t, orig.ID))
		renewer, s := f.journeyRenewer(t)
		f.fake.RevokeGrant("octocat")
		if _, err := renewer.Renew(f.ctx, s, oldState, nil); !errors.Is(err, credential.ErrRejected) {
			t.Fatalf("Renew of a withdrawn grant = %v, want ErrRejected", err)
		}

		r := authRequest(credential.FlowCode, "alice")
		r.Credential = orig.ID
		if got := f.authorize(t, r, "octocat"); got.ID != orig.ID || got.Version != 2 {
			t.Fatalf("the reauthorized credential = %+v, want %s at version 2", got, orig.ID)
		}
		newState, _ := authColumns(t, f.credential(t, orig.ID))
		if string(newState[oauthStateRefresh]) == string(oldState[oauthStateRefresh]) {
			t.Fatal("the reauthorization kept the withdrawn refresh token")
		}
		f.tm.manual.Advance(time.Hour)
		f.journeyRenewAndDiscard(t, orig.ID)
	})
}
