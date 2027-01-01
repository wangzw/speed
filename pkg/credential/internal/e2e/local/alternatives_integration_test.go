//go:build integration

package local

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/credential/delivery"
	credlocal "github.com/vislake/speed/pkg/credential/local"
)

// alternativesHolderKind is the holder kind the backend module of these journeys chooses for
// itself.
const alternativesHolderKind = "journey-repos"

// TestTenantCredentialAnyone checks that a credential authorized for the tenant is held and read
// by holders that one member, another member and no one initiated.
func TestTenantCredentialAnyone(t *testing.T) {
	t.Parallel()
	forEachJourneyEngine(t, func(t *testing.T, e journeyEngine) {
		bed := newJourneyBed(t, e)
		reg := bed.open(t)
		ctx := journeyTenant(t, reg, journeyTenantID)

		cred := reg.Authorize(t, ctx, journeyGrant{Name: "org-codehost", Account: "acme-bot"})
		if cred.Owner.User != "" || cred.State != credential.StateValid {
			t.Fatalf("the tenant's authorization gave a credential owned by %q in state %q, want the tenant and %q",
				cred.Owner.User, cred.State, credential.StateValid)
		}

		initiators := []struct{ id, onBehalfOf string }{
			{id: "org-" + journeyUserA, onBehalfOf: journeyUserA},
			{id: "org-" + journeyUserB, onBehalfOf: journeyUserB},
			{id: "org-scheduled", onBehalfOf: ""},
		}
		var holders []credential.Holder
		for _, in := range initiators {
			h := credential.Holder{Kind: alternativesHolderKind, ID: in.id}
			if err := alternativesHold(t, ctx, reg, h, in.onBehalfOf, cred.ID); err != nil {
				t.Fatalf("holding the tenant's credential as %s on behalf of %q: %v", h.ID, in.onBehalfOf, err)
			}
			v, err := reg.Uses.Value(journeyBound(t, ctx), h, "gh")
			if err != nil {
				t.Fatalf("reading the tenant's credential as %s: %v", h.ID, err)
			}
			if !bed.Provider.TokenValid(alternativesToken(t, v)) {
				t.Errorf("the access token %s read is not valid at the provider", h.ID)
			}
			holders = append(holders, h)
		}

		got, err := reg.Credentials.Holders(journeyBound(t, ctx), cred.ID)
		if err != nil {
			t.Fatalf("listing the holders of the tenant's credential: %v", err)
		}
		for _, h := range holders {
			if !slices.Contains(got, h) {
				t.Errorf("the holders of the tenant's credential are %v, want %v among them", got, h)
			}
		}
	})
}

// TestRevokedBecomesInvalid checks that a member's credential whose grant was withdrawn at the
// provider becomes invalid at the next renewal, keeps handing out the unexpired token until it
// expires, and is valid again after the member authorizes the same account anew.
func TestRevokedBecomesInvalid(t *testing.T) {
	t.Parallel()
	forEachJourneyEngine(t, func(t *testing.T, e journeyEngine) {
		bed := newJourneyBed(t, e)
		reg := bed.open(t)
		ctx := journeyTenant(t, reg, journeyTenantID)

		const account = "alice"
		cred := reg.Authorize(t, ctx, journeyGrant{
			Owner: credential.Owner{User: journeyUserA}, Name: "alice-codehost", Account: account,
		})
		// The withdrawn grant makes the renewal rejected, and a credential becoming invalid is a Warn
		// in the log table of docs/design/modules/credential/design-credential.md.
		bed.ExpectedLogs = []journeyLogExpect{{
			Message: "credential.manager: a credential became invalid",
			Fields:  map[string]any{"credential_id": cred.ID, "tenant_id": journeyTenantID, "reason": "rejected"},
		}}
		h := credential.Holder{Kind: alternativesHolderKind, ID: "revoked-" + journeyUserA}
		if err := alternativesHold(t, ctx, reg, h, journeyUserA, cred.ID); err != nil {
			t.Fatalf("holding the credential on behalf of its owner: %v", err)
		}
		before, err := reg.Uses.Value(journeyBound(t, ctx), h, "gh")
		if err != nil {
			t.Fatalf("reading the credential before the grant is withdrawn: %v", err)
		}
		old := alternativesToken(t, before)
		if !bed.Provider.TokenValid(old) || before.ExpiresAt == nil {
			t.Fatalf("the first access token is valid at the provider: %v; it carries an expiry: %v; want both",
				bed.Provider.TokenValid(old), before.ExpiresAt != nil)
		}

		bed.Provider.RevokeGrant(account)
		// Past the default renewal ratio of a one-hour token and short of its expiry.
		bed.Clock.Advance(45 * time.Minute)
		during, err := reg.Uses.Value(journeyBound(t, ctx), h, "gh")
		if err != nil {
			t.Fatalf("reading the invalid credential before its token expires: %v", err)
		}
		if alternativesToken(t, during) != old || during.ExpiresAt == nil || !during.ExpiresAt.After(bed.Clock.Now()) {
			t.Errorf("the invalid credential gave the earlier token: %v; with an expiry after now: %v; want both",
				alternativesToken(t, during) == old, during.ExpiresAt != nil && during.ExpiresAt.After(bed.Clock.Now()))
		}

		forCred := func(got journeyEvent) bool {
			return journeyPayload[credential.CredentialInvalidated](t, got).CredentialID == cred.ID
		}
		invalidated := bed.Events.Wait(t, credential.EventCredentialInvalidated, time.Minute, forCred)
		if payload := journeyPayload[credential.CredentialInvalidated](t, invalidated); invalidated.TenantID != journeyTenantID ||
			payload.Reason != "rejected" {
			t.Errorf("the invalidated event is in tenant %q with reason %q, want %q and rejected",
				invalidated.TenantID, payload.Reason, journeyTenantID)
		}
		invalid, err := reg.Credentials.Get(journeyBound(t, ctx), cred.ID)
		if err != nil {
			t.Fatalf("reading the credential after the rejected renewal: %v", err)
		}
		if invalid.State != credential.StateInvalid {
			t.Errorf("the credential is in state %q after the rejected renewal, want %q", invalid.State, credential.StateInvalid)
		}

		bed.Clock.Advance(before.ExpiresAt.Sub(bed.Clock.Now()) + time.Minute)
		if _, err = reg.Uses.Value(journeyBound(t, ctx), h, "gh"); !errors.Is(err, credential.ErrUnavailable) {
			t.Errorf("reading the invalid credential after its token expired answered %v, want %v", err, credential.ErrUnavailable)
		}

		again := reg.Authorize(t, ctx, journeyGrant{
			Owner: credential.Owner{User: journeyUserA}, Name: cred.Name, Account: account, Credential: cred.ID,
		})
		if again.ID != cred.ID || again.State != credential.StateValid || again.Version <= invalid.Version {
			t.Errorf("reauthorizing gave credential %s in state %q at version %d; want %s, %q and a version after %d",
				again.ID, again.State, again.Version, cred.ID, credential.StateValid, invalid.Version)
		}
		after, err := reg.Uses.Value(journeyBound(t, ctx), h, "gh")
		if err != nil {
			t.Fatalf("reading the reauthorized credential: %v", err)
		}
		renewed := alternativesToken(t, after)
		if renewed == old || !bed.Provider.TokenValid(renewed) || after.Version != again.Version {
			t.Errorf("the reauthorized credential gave a token other than the earlier one: %v; valid at the provider: %v; "+
				"from version %d, want %d", renewed != old, bed.Provider.TokenValid(renewed), after.Version, again.Version)
		}
		if got, err := reg.Credentials.Get(journeyBound(t, ctx), cred.ID); err != nil || got.State != credential.StateValid {
			t.Errorf("the reauthorized credential is in state %q (error %v), want %q", got.State, err, credential.StateValid)
		}
	})
}

// TestUnwritableItemReported checks that a plan with a file item whose path cannot be written
// under the environment's root takes effect with an error, reports that item as not delivered
// with reason write-failed while the other item is delivered, and publishes one delivery failure.
func TestUnwritableItemReported(t *testing.T) {
	t.Parallel()
	forEachJourneyEngine(t, func(t *testing.T, e journeyEngine) {
		bed := newJourneyBed(t, e)
		reg := bed.open(t)
		ctx := journeyTenant(t, reg, journeyTenantID)

		field := []byte("unwritable-item-field")
		static, err := reg.Credentials.Create(journeyBound(t, ctx), credential.Spec{
			Name: "tool-token", Kind: "static", CreatedBy: journeyUserA, Fields: map[string][]byte{"token": field},
		})
		if err != nil {
			t.Fatalf("creating the static credential: %v", err)
		}
		// A regular file where a directory of the item's path should be blocks the write whatever
		// the process's privileges, which a permission change would not.
		blocker := filepath.Join(bed.Root, "blocked")
		blockerContent := []byte("a regular file, not a directory\n")
		if err = os.WriteFile(blocker, blockerContent, 0o600); err != nil {
			t.Fatalf("writing the blocking file: %v", err)
		}

		const id = "unwritable"
		const blockedPath = "/blocked/token"
		const writtenPath = "/home/app/.config/tool/token"
		// Every convergence fails to write the blocked item, and an item that cannot be written is a
		// Warn in the log table of docs/design/modules/credential/design-credential-delivery.md.
		bed.ExpectedLogs = []journeyLogExpect{{
			Message: "credential.delivery: a delivery could not be written into the environment",
			Fields:  map[string]any{"kind": credlocal.Kind, "environment_id": id, "path": blockedPath},
		}, {
			// On a loaded host the round the convergence loop runs at start can scan only after Apply
			// and converge the environment again, failing on the same item; timing decides whether it does.
			Message:  "credential.delivery: converging an environment failed",
			Fields:   map[string]any{"kind": credlocal.Kind, "environment_id": id},
			Optional: true,
		}}
		env := delivery.Environment{Kind: credlocal.Kind, ID: id}
		if err = reg.Locals.Open(journeyBound(t, ctx), id, credlocal.LocalSpec{Root: bed.Root}); err != nil {
			t.Fatalf("opening the local environment: %v", err)
		}
		plan := delivery.Plan{
			OnBehalfOf: journeyUserA,
			Use:        map[string]credential.Use{"tool": {Credential: static.ID}},
			Items: []delivery.Item{
				{File: &delivery.FileTarget{Path: blockedPath}, Value: "${tool.token}"},
				{File: &delivery.FileTarget{Path: writtenPath}, Value: "${tool.token}"},
			},
		}
		if err = reg.Deliveries.Apply(journeyBound(t, ctx), env, plan); err == nil {
			t.Error("Apply answered nil for a plan with an item that cannot be written")
		}

		status, err := reg.Deliveries.Status(journeyBound(t, ctx), env)
		if err != nil {
			t.Fatalf("reading the delivery status: %v", err)
		}
		blocked, found := alternativesItem(status, blockedPath)
		if !found {
			t.Fatalf("the delivery status has no item %s, so the plan did not take effect", blockedPath)
		}
		if blocked.Delivered || blocked.Reason != "write-failed" {
			t.Errorf("the item %s is delivered: %v, with reason %q; want not delivered and write-failed",
				blockedPath, blocked.Delivered, blocked.Reason)
		}
		written, found := alternativesItem(status, writtenPath)
		if !found {
			t.Fatalf("the delivery status has no item %s", writtenPath)
		}
		if !written.Delivered || written.Versions["tool"] != static.Version {
			t.Errorf("the item %s is delivered: %v, from versions %v; want delivered from version %d of alias tool",
				writtenPath, written.Delivered, written.Versions, static.Version)
		}
		if content, readErr := os.ReadFile(filepath.Join(bed.Root, filepath.FromSlash(writtenPath))); readErr != nil ||
			!bytes.Equal(content, field) {
			t.Errorf("the delivered file %s holds the credential's field: %v (read error %v)",
				writtenPath, bytes.Equal(content, field), readErr)
		}
		if info, statErr := os.Lstat(blocker); statErr != nil || !info.Mode().IsRegular() {
			t.Errorf("the blocking file is no longer a regular file (stat error %v)", statErr)
		} else if content, readErr := os.ReadFile(blocker); readErr != nil || !bytes.Equal(content, blockerContent) {
			t.Errorf("the blocking file changed (read error %v)", readErr)
		}

		forEnv := func(got journeyEvent) bool {
			return journeyPayload[delivery.DeliveryFailed](t, got).EnvironmentID == id
		}
		failed := bed.Events.Wait(t, delivery.EventDeliveryFailed, time.Minute, forEnv)
		if payload := journeyPayload[delivery.DeliveryFailed](t, failed); failed.TenantID != journeyTenantID ||
			payload.Kind != credlocal.Kind || payload.Path != blockedPath {
			t.Errorf("the delivery failure is in tenant %q for carrier %q and path %q, want %q, %q and %q",
				failed.TenantID, payload.Kind, payload.Path, journeyTenantID, credlocal.Kind, blockedPath)
		}
		if n := bed.Events.Count(delivery.EventDeliveryFailed, forEnv); n != 1 {
			t.Errorf("%d delivery failures arrived for the environment, want 1", n)
		}
	})
}

// TestSecondMemberRefused checks that a holder registered on behalf of one member refuses another
// member and keeps reading the first member's credential, that the other member cannot hold the
// first member's credential under a holder of their own, and that they can hold their own.
func TestSecondMemberRefused(t *testing.T) {
	t.Parallel()
	forEachJourneyEngine(t, func(t *testing.T, e journeyEngine) {
		bed := newJourneyBed(t, e)
		reg := bed.open(t)
		ctx := journeyTenant(t, reg, journeyTenantID)

		credA := reg.Authorize(t, ctx, journeyGrant{
			Owner: credential.Owner{User: journeyUserA}, Name: "alice-codehost", Account: "alice",
		})
		shared := credential.Holder{Kind: alternativesHolderKind, ID: "listing"}
		if err := alternativesHold(t, ctx, reg, shared, journeyUserA, credA.ID); err != nil {
			t.Fatalf("holding the first member's credential on their behalf: %v", err)
		}
		first, err := reg.Uses.Value(journeyBound(t, ctx), shared, "gh")
		if err != nil {
			t.Fatalf("reading the first member's credential: %v", err)
		}
		firstToken := alternativesToken(t, first)
		if !bed.Provider.TokenValid(firstToken) {
			t.Error("the first member's access token is not valid at the provider")
		}
		stillFirst := func(after string) {
			t.Helper()
			v, valueErr := reg.Uses.Value(journeyBound(t, ctx), shared, "gh")
			if valueErr != nil {
				t.Fatalf("reading the holder after %s: %v", after, valueErr)
			}
			if v.Version != first.Version || alternativesToken(t, v) != firstToken {
				t.Errorf("after %s the holder read version %d and the first member's token: %v; want version %d and true",
					after, v.Version, alternativesToken(t, v) == firstToken, first.Version)
			}
		}

		if err = alternativesHold(t, ctx, reg, shared, journeyUserB, credA.ID); !errors.Is(err, credential.ErrNotPermitted) {
			t.Errorf("holding the same holder on behalf of the second member answered %v, want %v", err, credential.ErrNotPermitted)
		}
		stillFirst("the second member's refused registration")

		own := credential.Holder{Kind: alternativesHolderKind, ID: "listing-" + journeyUserB}
		if err = alternativesHold(t, ctx, reg, own, journeyUserB, credA.ID); !errors.Is(err, credential.ErrNotPermitted) {
			t.Errorf("holding the first member's credential on behalf of the second member answered %v, want %v",
				err, credential.ErrNotPermitted)
		}

		credB := reg.Authorize(t, ctx, journeyGrant{
			Owner: credential.Owner{User: journeyUserB}, Name: "bob-codehost", Account: "bob",
		})
		if err = alternativesHold(t, ctx, reg, shared, journeyUserB, credB.ID); !errors.Is(err, credential.ErrNotPermitted) {
			t.Errorf("pointing the same holder at the second member's credential on their behalf answered %v, want %v",
				err, credential.ErrNotPermitted)
		}
		stillFirst("the second member's refused switch to their own credential")

		if err = alternativesHold(t, ctx, reg, own, journeyUserB, credB.ID); err != nil {
			t.Fatalf("holding the second member's credential under their own holder: %v", err)
		}
		second, err := reg.Uses.Value(journeyBound(t, ctx), own, "gh")
		if err != nil {
			t.Fatalf("reading the second member's credential: %v", err)
		}
		secondToken := alternativesToken(t, second)
		if secondToken == firstToken || !bed.Provider.TokenValid(secondToken) {
			t.Errorf("the second member's holder read a token other than the first member's: %v; valid at the provider: %v",
				secondToken != firstToken, bed.Provider.TokenValid(secondToken))
		}

		holdersA, err := reg.Credentials.Holders(journeyBound(t, ctx), credA.ID)
		if err != nil {
			t.Fatalf("listing the holders of the first member's credential: %v", err)
		}
		holdersB, err := reg.Credentials.Holders(journeyBound(t, ctx), credB.ID)
		if err != nil {
			t.Fatalf("listing the holders of the second member's credential: %v", err)
		}
		if !slices.Equal(holdersA, []credential.Holder{shared}) || !slices.Equal(holdersB, []credential.Holder{own}) {
			t.Errorf("the first member's credential is held by %v and the second's by %v; want %v and %v",
				holdersA, holdersB, shared, own)
		}
	})
}

// alternativesHold registers h as using credentialID under the alias gh, on behalf of onBehalfOf.
func alternativesHold(t *testing.T, ctx context.Context, reg *journeyRegistry, h credential.Holder, onBehalfOf, credentialID string) error {
	t.Helper()
	return reg.Uses.Hold(journeyBound(t, ctx), h, credential.HoldOptions{OnBehalfOf: onBehalfOf},
		map[string]credential.Use{"gh": {Credential: credentialID}})
}

// alternativesToken returns the access token of v, failing the test when v carries none.
func alternativesToken(t *testing.T, v credential.Value) string {
	t.Helper()
	token := v.Fields["access_token"]
	if len(token) == 0 {
		t.Fatalf("the value of version %d carries no access token", v.Version)
	}
	return string(token)
}

// alternativesItem returns the status of the file item at path.
func alternativesItem(status delivery.PlanStatus, path string) (delivery.ItemStatus, bool) {
	for _, item := range status.Items {
		if item.Item.File != nil && item.Item.File.Path == path {
			return item, true
		}
	}
	return delivery.ItemStatus{}, false
}
