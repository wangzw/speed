//go:build integration

package local

import (
	"bytes"
	"context"
	"errors"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/credential"
)

const (
	// directHolderKind is the backend module's own holder kind; the carriers' kinds sandbox and
	// local are reserved.
	directHolderKind = "journey.repositories"
	directAlias      = "codehost"
	// directHalfAt is how long after its token was issued a use with a renewal ratio of one half has a
	// new token while a use at the default ratio of a third does not.
	directHalfAt = 35 * time.Minute
	// directRenewAt is just past forty minutes: at forty minutes exactly a third of the hour remains,
	// which is not below the default ratio.
	directRenewAt = 40*time.Minute + time.Second
	// directSettle is how long a case leaves the background renewal loop to act on an advanced
	// clock before it checks that the loop called no third party.
	directSettle = 2 * time.Second
)

// TestBackendDirectUse checks that a backend module uses a member's authorized credential without
// any execution environment: the value is renewed without Refresh at the default and at a given
// ratio, the module is among the credential's holders, a holder without an initiator is refused,
// and Disable and Enable stop and resume the same holder's use.
func TestBackendDirectUse(t *testing.T) {
	t.Parallel()
	forEachJourneyEngine(t, func(t *testing.T, e journeyEngine) {
		bed := newJourneyBed(t, e)
		reg := bed.open(t)
		ctx := journeyTenant(t, reg, journeyTenantID)
		ownerA := credential.Owner{User: journeyUserA}

		const account = "alice"
		cred := reg.Authorize(t, ctx, journeyGrant{Owner: ownerA, Name: "codehost", Account: account})
		if cred.State != credential.StateValid || cred.Account != account || cred.Owner != ownerA || cred.Unattended {
			t.Fatalf("the authorization gave a credential in state %q with account %q, owner %q and unattended %v; "+
				"want %q, %q, %q and false", cred.State, cred.Account, cred.Owner.User, cred.Unattended,
				credential.StateValid, account, journeyUserA)
		}

		holder := credential.Holder{Kind: directHolderKind, ID: journeyUserA}
		directHold(t, ctx, reg, holder, journeyUserA, map[string]credential.Use{directAlias: {Credential: cred.ID}})
		first := directValue(t, ctx, reg, holder)
		if names := directFieldNames(first.Fields); !slices.Equal(names, []string{"access_token", "token_type"}) {
			t.Errorf("the value carries the fields %q, want access_token and token_type only", names)
		}
		if !bed.Provider.TokenValid(directToken(first)) {
			t.Error("the code hosting service refuses the access token of the first value")
		}

		later := checkDirectRenewal(t, ctx, bed, reg, holder, first)
		half := reg.Authorize(t, ctx, journeyGrant{Owner: ownerA, Name: "codehost-half", Account: account})
		checkDirectRatio(t, ctx, bed, reg, half.ID, holder, later)

		holders, err := reg.Credentials.Holders(journeyBound(t, ctx), cred.ID)
		if err != nil {
			t.Fatalf("listing the holders of the credential: %v", err)
		}
		if !slices.Contains(holders, holder) {
			t.Errorf("the holders of the credential are %v, want %v among them", holders, holder)
		}

		scheduled := credential.Holder{Kind: directHolderKind, ID: "scheduled-job"}
		err = reg.Uses.Hold(journeyBound(t, ctx), scheduled, credential.HoldOptions{},
			map[string]credential.Use{directAlias: {Credential: cred.ID}})
		if !errors.Is(err, credential.ErrNotPermitted) {
			t.Errorf("holding the member's credential without an initiator answered %v, want %v", err, credential.ErrNotPermitted)
		}

		checkDirectDisableEnable(t, ctx, bed, reg, cred.ID, holder)
	})
}

// checkDirectRatio checks that a use of the credential half, authorized with the clock where it
// stands, with a renewal ratio of one half gets a new token thirty-five minutes later, while holder's
// use at the default ratio keeps current, issued at the same moment. It moves the clock by
// directHalfAt and releases the half-ratio holder, so that nothing renews half any more.
func checkDirectRatio(t *testing.T, ctx context.Context, bed *journeyBed, reg *journeyRegistry,
	half string, holder credential.Holder, current credential.Value,
) {
	t.Helper()
	halfHolder := credential.Holder{Kind: directHolderKind, ID: journeyUserA + "-half"}
	directHold(t, ctx, reg, halfHolder, journeyUserA,
		map[string]credential.Use{directAlias: {Credential: half, RenewBefore: 0.5}})
	before := directValue(t, ctx, reg, halfHolder)

	bed.Clock.Advance(directHalfAt)
	if after := directValue(t, ctx, reg, halfHolder); directToken(after) == directToken(before) {
		t.Error("thirty-five minutes into the token's hour the use with a ratio of one half still has its first token")
	}
	if now := directValue(t, ctx, reg, holder); directToken(now) != directToken(current) {
		t.Error("thirty-five minutes into the token's hour the use at the default ratio got a new token")
	}

	if err := reg.Uses.Release(journeyBound(t, ctx), halfHolder); err != nil {
		t.Fatalf("releasing the holder of the half-ratio use: %v", err)
	}
}

// checkDirectRenewal checks that first is replaced forty minutes after authorization and that two
// hours after it the holder gets an unexpired value the service accepts, with the case never calling
// Refresh. It returns that value, issued with the clock at two hours.
func checkDirectRenewal(t *testing.T, ctx context.Context, bed *journeyBed, reg *journeyRegistry,
	holder credential.Holder, first credential.Value,
) credential.Value {
	t.Helper()
	bed.Clock.Advance(directRenewAt)
	renewed := directValue(t, ctx, reg, holder)
	if directToken(renewed) == directToken(first) {
		t.Error("forty minutes into the token's hour the value still carries the token issued at authorization")
	}

	bed.Clock.Advance(2*time.Hour - directRenewAt)
	later := directValue(t, ctx, reg, holder)
	if later.ExpiresAt == nil || !later.ExpiresAt.After(bed.Clock.Now()) {
		t.Errorf("two hours on the value expires at %v, want a moment after the clock's %v", later.ExpiresAt, bed.Clock.Now())
	}
	if !bed.Provider.TokenValid(directToken(later)) {
		t.Error("two hours on the code hosting service refuses the access token of the value")
	}
	return later
}

// checkDirectDisableEnable checks that disabling the credential id makes holder's value
// unavailable, withdraws it with an event naming holder and stops renewal at the provider, and that
// enabling it lets the same holder get a value of the credential's current version without holding
// again.
func checkDirectDisableEnable(t *testing.T, ctx context.Context, bed *journeyBed, reg *journeyRegistry,
	id string, holder credential.Holder,
) {
	t.Helper()
	tokenURL := bed.Provider.Endpoints().TokenURL
	calls := bed.Provider.Calls(tokenURL)
	if err := reg.Credentials.Disable(journeyBound(t, ctx), id); err != nil {
		t.Fatalf("disabling the credential: %v", err)
	}
	if _, err := reg.Uses.Value(journeyBound(t, ctx), holder, directAlias); !errors.Is(err, credential.ErrUnavailable) {
		t.Errorf("the value of the disabled credential answered %v, want %v", err, credential.ErrUnavailable)
	}

	forCredential := func(e journeyEvent) bool {
		return journeyPayload[credential.CredentialWithdrawn](t, e).CredentialID == id
	}
	withdrawn := bed.Events.Wait(t, credential.EventCredentialWithdrawn, time.Minute, forCredential)
	payload := journeyPayload[credential.CredentialWithdrawn](t, withdrawn)
	if withdrawn.TenantID != journeyTenantID || payload.Reason != "disabled" || !slices.Contains(payload.Holders, holder) {
		t.Errorf("the withdrawn event is in tenant %q with reason %q and holders %v; want %q, disabled and %v among them",
			withdrawn.TenantID, payload.Reason, payload.Holders, journeyTenantID, holder)
	}
	disabled, err := reg.Credentials.Get(journeyBound(t, ctx), id)
	if err != nil {
		t.Fatalf("reading the disabled credential: %v", err)
	}
	if disabled.Unavailable != credential.UnavailableDisabled {
		t.Errorf("the disabled credential is unavailable for %q, want %q", disabled.Unavailable, credential.UnavailableDisabled)
	}

	// The value was issued at two hours and the clock stands directHalfAt past it: moving the clock to
	// forty-five minutes past it passes the value's renewal moment, not its expiry.
	bed.Clock.Advance(45*time.Minute - directHalfAt)
	if _, err = reg.Uses.Value(journeyBound(t, ctx), holder, directAlias); !errors.Is(err, credential.ErrUnavailable) {
		t.Errorf("past the renewal moment the value of the disabled credential answered %v, want %v", err, credential.ErrUnavailable)
	}
	time.Sleep(coretest.Scale(directSettle))
	if now := bed.Provider.Calls(tokenURL); now != calls {
		t.Errorf("the provider's token endpoint was called %d times while the credential was disabled, want none", now-calls)
	}

	if err = reg.Credentials.Enable(journeyBound(t, ctx), id); err != nil {
		t.Fatalf("enabling the credential: %v", err)
	}
	value := directValue(t, ctx, reg, holder)
	enabled, err := reg.Credentials.Get(journeyBound(t, ctx), id)
	if err != nil {
		t.Fatalf("reading the enabled credential: %v", err)
	}
	if enabled.Unavailable != "" || value.Version != enabled.Version {
		t.Errorf("after Enable the credential is unavailable for %q and the value derives from version %d; want available and version %d",
			enabled.Unavailable, value.Version, enabled.Version)
	}
	if !bed.Provider.TokenValid(directToken(value)) {
		t.Error("after Enable the code hosting service refuses the access token of the value")
	}
}

// TestDirectUseWithoutDelivery checks that in an assembly without credential.delivery a module
// holding a tenant's static credential gets its registered fields.
func TestDirectUseWithoutDelivery(t *testing.T) {
	t.Parallel()
	forEachJourneyEngine(t, func(t *testing.T, e journeyEngine) {
		bed := newJourneyBed(t, e)
		bed.WithoutDelivery = true
		reg := bed.open(t)
		if !errors.Is(reg.DeliveriesErr, core.ErrMissingProvider) {
			t.Fatalf("resolving delivery.Deliveries answered %v, want %v", reg.DeliveriesErr, core.ErrMissingProvider)
		}
		ctx := journeyTenant(t, reg, journeyTenantID)

		fields := map[string][]byte{"username": []byte("mailer"), "password": []byte("direct-use-field")}
		static, err := reg.Credentials.Create(journeyBound(t, ctx), credential.Spec{
			Name: "smtp", Kind: "static", CreatedBy: journeyUserA, Fields: maps.Clone(fields),
		})
		if err != nil {
			t.Fatalf("creating the static credential: %v", err)
		}
		holder := credential.Holder{Kind: "journey.mail", ID: journeyTenantID}
		directHold(t, ctx, reg, holder, "", map[string]credential.Use{"smtp": {Credential: static.ID}})
		value, err := reg.Uses.Value(journeyBound(t, ctx), holder, "smtp")
		if err != nil {
			t.Fatalf("taking the value of the static credential: %v", err)
		}
		if !maps.EqualFunc(value.Fields, fields, bytes.Equal) {
			t.Errorf("the value carries the fields %q with contents equal to the registered ones: %v; want %q, equal",
				directFieldNames(value.Fields), maps.EqualFunc(value.Fields, fields, bytes.Equal), directFieldNames(fields))
		}
		if value.Version != static.Version || value.ExpiresAt != nil {
			t.Errorf("the value derives from version %d and expires at %v; want version %d and no expiry",
				value.Version, value.ExpiresAt, static.Version)
		}
	})
}

// directHold holds uses for h on behalf of the user onBehalfOf, failing the test on an error.
func directHold(t *testing.T, ctx context.Context, reg *journeyRegistry, h credential.Holder, onBehalfOf string,
	uses map[string]credential.Use,
) {
	t.Helper()
	if err := reg.Uses.Hold(journeyBound(t, ctx), h, credential.HoldOptions{OnBehalfOf: onBehalfOf}, uses); err != nil {
		t.Fatalf("holding %v for %v: %v", slices.Sorted(maps.Keys(uses)), h, err)
	}
}

// directValue returns h's value of directAlias, failing the test on an error.
func directValue(t *testing.T, ctx context.Context, reg *journeyRegistry, h credential.Holder) credential.Value {
	t.Helper()
	value, err := reg.Uses.Value(journeyBound(t, ctx), h, directAlias)
	if err != nil {
		t.Fatalf("taking the value of %s for %v: %v", directAlias, h, err)
	}
	return value
}

// directToken returns the access token of an oauth value; a case only compares it.
func directToken(v credential.Value) string {
	return string(v.Fields["access_token"])
}

func directFieldNames(fields map[string][]byte) []string {
	return slices.Sorted(maps.Keys(fields))
}
