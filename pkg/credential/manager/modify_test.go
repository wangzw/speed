package manager

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/event"
)

// modifyHolders is the holders the Disable and Enable cases give uses to.
var modifyHolders = []credential.Holder{withdrawHolderA, withdrawHolderB}

// modifyUsed stores a per-holder credential with a use by each of the two
// holders, the first of which holds an issued value.
func modifyUsed(t *testing.T, tm *testManager, ctx context.Context, name string) credential.Credential {
	t.Helper()
	got := withdrawCreate(t, tm, ctx, withdrawKindPerHolder, name)
	withdrawUse(t, tm, withdrawHolderA, "git", got.ID, withdrawSecretValue)
	withdrawUse(t, tm, withdrawHolderB, "git", got.ID, "")
	return got
}

// TestUpdateChangesNameDescriptionAndPermission checks that each field of a
// patch changes its own column and the update time, that the view shows the
// result, and that a patch of nothing leaves every column as it was.
func TestUpdateChangesNameDescriptionAndPermission(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx := withdrawManager(t, e)
		created := withdrawCreate(t, tm, ctx, createKindStatic, "old-name")
		before := withdrawRow(t, tm, created.ID)

		got, err := tm.m.Update(ctx, created.ID, credential.Patch{})
		if err != nil {
			t.Fatalf("Update with an empty patch: %v", err)
		}
		if after := withdrawRow(t, tm, created.ID); !reflect.DeepEqual(after, before) {
			t.Errorf("an empty patch changed the row from %+v to %+v", before, after)
		}
		if !reflect.DeepEqual(got, created) {
			t.Errorf("an empty patch returned %+v, want %+v", got, created)
		}

		tm.manual.Advance(time.Minute)
		name, description, unattended := "new-name", "the new description", true
		got, err = tm.m.Update(ctx, created.ID, credential.Patch{Name: &name, Description: &description, Unattended: &unattended})
		if err != nil {
			t.Fatalf("Update: %v", err)
		}
		row := withdrawRow(t, tm, created.ID)
		if row.Name != name || row.Description != description || !row.Unattended ||
			row.UpdatedAt != tm.clock.Now().UnixMilli() || row.CreatedAt != before.CreatedAt {
			t.Errorf("the row is %+v, want the three fields set and the update time at the clock", row)
		}
		if got.Name != name || got.Description != description || !got.Unattended ||
			!got.UpdatedAt.Equal(tm.clock.Now()) || got.Version != created.Version {
			t.Errorf("the view is %+v, want the same changes", got)
		}

		tm.manual.Advance(time.Minute)
		off := false
		got, err = tm.m.Update(ctx, created.ID, credential.Patch{Unattended: &off})
		if err != nil {
			t.Fatalf("Update of the permission alone: %v", err)
		}
		if got.Name != name || got.Description != description || got.Unattended {
			t.Errorf("the view is %+v, want the permission off and the name and description kept", got)
		}
		if row = withdrawRow(t, tm, created.ID); row.Unattended || row.Name != name || row.Description != description {
			t.Errorf("the row is %+v, want only the permission changed", row)
		}

		empty, tooLong := "", strings.Repeat("n", credentialMaxNameLength+1)
		for _, bad := range []credential.Patch{{Name: &empty}, {Name: &tooLong}, {Description: new(strings.Repeat("d", credentialMaxDescriptionLength+1))}} {
			_, err = tm.m.Update(ctx, created.ID, bad)
			createExpect(t, "Update with a patch that is not valid", err, credential.ErrInvalidSpec)
		}
		if after := withdrawRow(t, tm, created.ID); !reflect.DeepEqual(after, row) {
			t.Errorf("the refused patches changed the row from %+v to %+v", row, after)
		}
	})
}

// TestUpdateNameTaken checks that a name is unique per owner when it is
// changed: taking another credential's name of the same owner is refused and
// changes nothing, keeping one's own name and taking a name another owner
// has are allowed.
func TestUpdateNameTaken(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx := withdrawManager(t, e)
		first := queryCreate(t, tm, ctx, "first", "")
		second := queryCreate(t, tm, ctx, "second", "")
		personal := queryCreate(t, tm, ctx, "first", "alice")
		before := withdrawRow(t, tm, second.ID)

		taken := first.Name
		_, err := tm.m.Update(ctx, second.ID, credential.Patch{Name: &taken, Description: new("changed")})
		createExpect(t, "Update to a name the owner has", err, credential.ErrNameTaken)
		if after := withdrawRow(t, tm, second.ID); !reflect.DeepEqual(after, before) {
			t.Errorf("the refused update changed the row from %+v to %+v", before, after)
		}
		own := second.Name
		if _, err = tm.m.Update(ctx, second.ID, credential.Patch{Name: &own}); err != nil {
			t.Errorf("Update to its own name: %v", err)
		}
		if _, err = tm.m.Update(ctx, personal.ID, credential.Patch{Name: new("second")}); err != nil {
			t.Errorf("Update to a name only another owner has: %v", err)
		}
		_, err = tm.m.Update(ctx, personal.ID, credential.Patch{Name: new("first")})
		if err != nil {
			t.Errorf("Update of a user's credential to its own name: %v", err)
		}
		_, err = tm.m.Update(ctx, first.ID, credential.Patch{Name: new("second")})
		createExpect(t, "Update to the name the tenant-level credential just took", err, credential.ErrNameTaken)
	})
}

// TestUpdateKeepsUsesAndSequence checks that an update touches neither the
// uses, the values, the original, the version nor the change sequences, and
// publishes nothing.
func TestUpdateKeepsUsesAndSequence(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx := withdrawManager(t, e)
		got := modifyUsed(t, tm, ctx, "kept")
		withdrawPriorRevocation(t, tm, "prior", got.ID, withdrawHolderA, "git")
		uses, revocations, row := withdrawUses(t, tm), withdrawRevocations(t, tm), withdrawRow(t, tm, got.ID)

		if _, err := tm.m.Update(ctx, got.ID, credential.Patch{
			Name: new("renamed"), Description: new("described"), Unattended: new(true),
		}); err != nil {
			t.Fatalf("Update: %v", err)
		}

		if after := withdrawUses(t, tm); !reflect.DeepEqual(after, uses) {
			t.Errorf("the use rows went from %+v to %+v", uses, after)
		}
		if after := withdrawRevocations(t, tm); !reflect.DeepEqual(after, revocations) {
			t.Errorf("the revocation rows went from %+v to %+v", revocations, after)
		}
		after := withdrawRow(t, tm, got.ID)
		if after.Version != row.Version || after.Fields != row.Fields || after.Value != row.Value ||
			after.State != row.State || after.Disabled != row.Disabled || after.LeaseHolder != row.LeaseHolder {
			t.Errorf("the row went from %+v to %+v, want the original, version and state kept", row, after)
		}
		if n := tm.changes.bumpCalls.count(); n != 0 {
			t.Errorf("bump was called %d times, want none", n)
		}
		if n := tm.changes.stageCalls.count(); n != 0 {
			t.Errorf("stage was called %d times, want none", n)
		}
		if n := tm.revoker.revokeMarkedCalls.count(); n != 0 {
			t.Errorf("revokeMarked was called %d times, want none", n)
		}
	})
}

// modifyWithdrawn decodes the last event the case staged, which must be the
// n-th.
func modifyWithdrawn(t *testing.T, tm *testManager, n int) (event.Event, credential.CredentialWithdrawn) {
	t.Helper()
	staged := tm.changes.stageCalls.all()
	if len(staged) != n {
		t.Fatalf("%d events were staged, want %d: %+v", len(staged), n, staged)
	}
	var payload credential.CredentialWithdrawn
	if err := event.DecodePayload(staged[n-1].Payload, &payload); err != nil {
		t.Fatalf("decoding the staged payload %+v: %v", staged[n-1].Payload, err)
	}
	return staged[n-1], payload
}

// TestDisableWithdrawsFromHolders checks what Disable does in its
// transaction: it sets the flag, clears the lease of each use row and leaves
// the credential row's lease, moves the per-holder values to the revocations
// table, bumps each holder and stages the withdrawn event naming them.
func TestDisableWithdrawsFromHolders(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx := withdrawManager(t, e)
		got := modifyUsed(t, tm, ctx, "disabled")
		queryExec(t, tm, got.ID, "lease_holder = ?, lease_until = ?", "renew-1", tablesNow+9000)
		withdrawPriorRevocation(t, tm, "prior", got.ID, withdrawHolderA, "git")

		if err := tm.m.Disable(ctx, got.ID); err != nil {
			t.Fatalf("Disable: %v", err)
		}

		row := withdrawRow(t, tm, got.ID)
		if !row.Disabled || row.LeaseHolder != "renew-1" || row.LeaseUntil == nil || *row.LeaseUntil != tablesNow+9000 {
			t.Errorf("the row is %+v, want it disabled with its own lease kept", row)
		}
		for _, use := range withdrawUses(t, tm) {
			if use.LeaseHolder != "" || use.LeaseUntil != nil || use.Value != "" {
				t.Errorf("the use row %s is %+v, want its lease and value cleared", use.HolderID, use)
			}
		}
		revocations := withdrawRevocations(t, tm)
		if len(revocations) != 2 {
			t.Fatalf("the revocation rows are %+v, want the moved value and the earlier one", revocations)
		}
		for _, r := range revocations {
			if !r.MustRevoke {
				t.Errorf("the revocation row %s is %+v, want it marked to be revoked", r.ID, r)
			}
		}
		bumps := tm.changes.bumpCalls.all()
		if len(bumps) != 1 || bumps[0].Tenant != "acme" || !slices.Equal(bumps[0].Holders, modifyHolders) {
			t.Errorf("bump was called %+v, want once for both holders of tenant acme", bumps)
		}
		evt, payload := modifyWithdrawn(t, tm, 1)
		if evt.Type != credential.EventCredentialWithdrawn || evt.TenantID != "acme" || payload.CredentialID != got.ID ||
			payload.Reason != "disabled" || !slices.Equal(payload.Holders, modifyHolders) {
			t.Errorf("the staged event is %+v with payload %+v, want withdrawn, disabled, both holders", evt, payload)
		}

		bare := withdrawCreate(t, tm, ctx, createKindStatic, "unused")
		if err := tm.m.Disable(ctx, bare.ID); err != nil {
			t.Fatalf("Disable of a credential nobody uses: %v", err)
		}
		_, payload = modifyWithdrawn(t, tm, 2)
		if payload.Holders == nil || len(payload.Holders) != 0 || payload.CredentialID != bare.ID {
			t.Errorf("the payload is %+v, want an event with no holders, as an empty list", payload)
		}
	})
}

// TestDisableIsIdempotent checks that disabling again changes nothing and
// raises no sequence, event or revocation.
func TestDisableIsIdempotent(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx := withdrawManager(t, e)
		got := modifyUsed(t, tm, ctx, "twice")
		if err := tm.m.Disable(ctx, got.ID); err != nil {
			t.Fatalf("Disable: %v", err)
		}
		row, uses, revocations := withdrawRow(t, tm, got.ID), withdrawUses(t, tm), withdrawRevocations(t, tm)
		bumps, staged, revoked := tm.changes.bumpCalls.count(), tm.changes.stageCalls.count(), tm.revoker.revokeMarkedCalls.count()

		if err := tm.m.Disable(ctx, got.ID); err != nil {
			t.Fatalf("Disable again: %v", err)
		}
		if !reflect.DeepEqual(withdrawRow(t, tm, got.ID), row) || !reflect.DeepEqual(withdrawUses(t, tm), uses) ||
			!reflect.DeepEqual(withdrawRevocations(t, tm), revocations) {
			t.Errorf("the second Disable changed the rows")
		}
		if tm.changes.bumpCalls.count() != bumps || tm.changes.stageCalls.count() != staged ||
			tm.revoker.revokeMarkedCalls.count() != revoked {
			t.Errorf("the second Disable called bump, stage or revokeMarked")
		}
	})
}

// TestDisableDoesNotRevokeSharedValue checks that the value the uses share
// stays on the credential row and goes to no revocation row.
func TestDisableDoesNotRevokeSharedValue(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx := withdrawManager(t, e)
		row := tablesCredentialRow(t, "acme", "shared-1", "", "shared")
		row.Kind, row.Provider, row.Disabled, row.AccountDisabled = withdrawKindShared, "", false, false
		row.MembershipSuspended, row.Deleting, row.LeaseHolder, row.LeaseUntil = false, false, "", nil
		tablesMustCreate(t, tm.database, "the credential with a shared value", &row)
		got := credential.Credential{ID: row.ID}
		withdrawUse(t, tm, withdrawHolderA, "git", got.ID, "")
		before := withdrawRow(t, tm, got.ID)

		if err := tm.m.Disable(ctx, got.ID); err != nil {
			t.Fatalf("Disable: %v", err)
		}

		after := withdrawRow(t, tm, got.ID)
		if after.Value != before.Value || after.Value == "" || !withdrawEqualInstants(after.ValueIssuedAt, before.ValueIssuedAt) ||
			!withdrawEqualInstants(after.ValueExpiresAt, before.ValueExpiresAt) || !after.Disabled {
			t.Errorf("the row is %+v, want the shared value kept and the credential disabled", after)
		}
		if revocations := withdrawRevocations(t, tm); len(revocations) != 0 {
			t.Errorf("the revocation rows are %+v, want none: the shared value is not revoked", revocations)
		}
		if n := tm.changes.bumpCalls.count(); n != 1 {
			t.Errorf("bump was called %d times, want once", n)
		}
	})
}

// TestDisableStaticKindWritesNoRevocation checks that a kind without a
// renewer has no value to revoke, so Disable writes no revocation row, while
// the holders are still bumped and told.
func TestDisableStaticKindWritesNoRevocation(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx := withdrawManager(t, e)
		got := withdrawCreate(t, tm, ctx, createKindStatic, "static")
		withdrawUse(t, tm, withdrawHolderA, "git", got.ID, "")

		if err := tm.m.Disable(ctx, got.ID); err != nil {
			t.Fatalf("Disable: %v", err)
		}

		if revocations := withdrawRevocations(t, tm); len(revocations) != 0 {
			t.Errorf("the revocation rows are %+v, want none for a kind without a renewer", revocations)
		}
		if !withdrawRow(t, tm, got.ID).Disabled {
			t.Errorf("the credential is not disabled")
		}
		if bumps := tm.changes.bumpCalls.all(); len(bumps) != 1 || !slices.Equal(bumps[0].Holders, []credential.Holder{withdrawHolderA}) {
			t.Errorf("bump was called %+v, want once for the holder", bumps)
		}
		_, payload := modifyWithdrawn(t, tm, 1)
		if payload.Reason != "disabled" || !slices.Equal(payload.Holders, []credential.Holder{withdrawHolderA}) {
			t.Errorf("the payload is %+v", payload)
		}
	})
}

// TestDisableRevokesAfterCommit checks that revokeMarked runs once, after the
// transaction committed, selecting the credential, and that a failure of it
// is only logged.
func TestDisableRevokesAfterCommit(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx := withdrawManager(t, e)
		got := modifyUsed(t, tm, ctx, "revoked")
		var seen struct {
			disabled    bool
			revocations int
		}
		tm.changes.stageFn = func(*gorm.DB, event.Event) error {
			if n := tm.revoker.revokeMarkedCalls.count(); n != 0 {
				t.Errorf("revokeMarked ran %d times before the transaction ended", n)
			}
			return nil
		}
		tm.revoker.revokeMarkedFn = func(context.Context, string, revokeSelector) error {
			seen.disabled = withdrawRow(t, tm, got.ID).Disabled
			seen.revocations = len(withdrawRevocations(t, tm))
			return errors.New("the third party is down")
		}

		if err := tm.m.Disable(ctx, got.ID); err != nil {
			t.Fatalf("Disable: %v", err)
		}

		calls := tm.revoker.revokeMarkedCalls.all()
		want := []fakeRevokeCall{{Tenant: "acme", Selector: revokeSelector{credentialID: got.ID}}}
		if !slices.Equal(calls, want) {
			t.Errorf("revokeMarked was called %+v, want %+v", calls, want)
		}
		if !seen.disabled || seen.revocations != 1 {
			t.Errorf("revokeMarked saw disabled=%v and %d revocation rows, want the committed state", seen.disabled, seen.revocations)
		}
	})
}

// TestDisableRollsBackEventAndSequence checks that when the event or the
// sequence cannot be written the whole transaction is undone: nothing is
// disabled, moved or revoked, and the error is returned.
func TestDisableRollsBackEventAndSequence(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx := withdrawManager(t, e)
		got := modifyUsed(t, tm, ctx, "rolled-back")
		row, uses := withdrawRow(t, tm, got.ID), withdrawUses(t, tm)
		boom := errors.New("the outbox is full")

		tm.changes.stageFn = func(*gorm.DB, event.Event) error { return boom }
		err := tm.m.Disable(ctx, got.ID)
		if !errors.Is(err, boom) {
			t.Errorf("Disable with a failing stage answered %v, want %v", err, boom)
		}
		tm.changes.stageFn = nil
		tm.changes.bumpFn = func(*gorm.DB, string, []credential.Holder) error { return boom }
		err = tm.m.Disable(ctx, got.ID)
		if !errors.Is(err, boom) {
			t.Errorf("Disable with a failing bump answered %v, want %v", err, boom)
		}

		if !reflect.DeepEqual(withdrawRow(t, tm, got.ID), row) || !reflect.DeepEqual(withdrawUses(t, tm), uses) {
			t.Errorf("a failed Disable left the credential or its uses changed")
		}
		if revocations := withdrawRevocations(t, tm); len(revocations) != 0 {
			t.Errorf("the revocation rows are %+v, want none after the rollback", revocations)
		}
		if n := tm.revoker.revokeMarkedCalls.count(); n != 0 {
			t.Errorf("revokeMarked was called %d times after a rollback, want none", n)
		}
	})
}

// TestEnableRestoresAndBumps checks that Enable clears the flag and raises
// the sequence of each holder, and that it moves no value.
func TestEnableRestoresAndBumps(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx := withdrawManager(t, e)
		got := modifyUsed(t, tm, ctx, "back")
		if err := tm.m.Disable(ctx, got.ID); err != nil {
			t.Fatalf("Disable: %v", err)
		}
		revocations := withdrawRevocations(t, tm)
		bumped, staged := tm.changes.bumpCalls.count(), tm.changes.stageCalls.count()

		if err := tm.m.Enable(ctx, got.ID); err != nil {
			t.Fatalf("Enable: %v", err)
		}

		if withdrawRow(t, tm, got.ID).Disabled {
			t.Errorf("the credential is still disabled")
		}
		bumps := tm.changes.bumpCalls.all()
		if len(bumps) != bumped+1 || bumps[bumped].Tenant != "acme" || !slices.Equal(bumps[bumped].Holders, modifyHolders) {
			t.Errorf("bump was called %+v, want one more call for both holders", bumps)
		}
		if n := tm.changes.stageCalls.count(); n != staged {
			t.Errorf("Enable staged %d events, want none", n-staged)
		}
		if !reflect.DeepEqual(withdrawRevocations(t, tm), revocations) {
			t.Errorf("Enable changed the revocation rows")
		}
		if n := tm.revoker.revokeMarkedCalls.count(); n != 1 {
			t.Errorf("revokeMarked was called %d times, want only the one of Disable", n)
		}
	})
}

// TestEnableIsIdempotent checks that enabling a credential that is not
// disabled changes nothing and raises no sequence.
func TestEnableIsIdempotent(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx := withdrawManager(t, e)
		got := modifyUsed(t, tm, ctx, "never-disabled")
		row := withdrawRow(t, tm, got.ID)

		for range 2 {
			if err := tm.m.Enable(ctx, got.ID); err != nil {
				t.Fatalf("Enable: %v", err)
			}
		}

		if !reflect.DeepEqual(withdrawRow(t, tm, got.ID), row) {
			t.Errorf("Enable changed the row of a credential that was not disabled")
		}
		if n := tm.changes.bumpCalls.count(); n != 0 {
			t.Errorf("bump was called %d times, want none", n)
		}
	})
}

// TestDisableEnableNotFound checks that a missing credential, another
// tenant's credential, a credential being deleted and a context without a
// tenant answer ErrNotFound from Update, Disable and Enable.
func TestDisableEnableNotFound(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx := withdrawManager(t, e)
		globex := tm.enter(t, "globex")
		got := withdrawCreate(t, tm, ctx, createKindStatic, "mine")
		deleting := withdrawCreate(t, tm, ctx, createKindStatic, "going")
		queryExec(t, tm, deleting.ID, "deleting = ?", true)

		cases := []struct {
			what string
			ctx  context.Context
			id   string
		}{
			{"a credential nobody has", ctx, "no-such-credential"},
			{"another tenant's credential", globex, got.ID},
			{"a credential being deleted", ctx, deleting.ID},
			{"a context without a tenant", context.Background(), got.ID},
		}
		for _, c := range cases {
			_, err := tm.m.Update(c.ctx, c.id, credential.Patch{Description: new("x")})
			createExpect(t, "Update of "+c.what, err, credential.ErrNotFound)
			createExpect(t, "Disable of "+c.what, tm.m.Disable(c.ctx, c.id), credential.ErrNotFound)
			createExpect(t, "Enable of "+c.what, tm.m.Enable(c.ctx, c.id), credential.ErrNotFound)
		}
		if row := withdrawRow(t, tm, deleting.ID); row.Disabled || row.Description != "" {
			t.Errorf("the row being deleted is %+v, want it untouched", row)
		}
		if n := tm.changes.bumpCalls.count() + tm.changes.stageCalls.count() + tm.revoker.revokeMarkedCalls.count(); n != 0 {
			t.Errorf("%d calls reached the seams, want none", n)
		}
	})
}
