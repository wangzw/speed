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

// replaceSecret is the text of the original a Replace case gives.
const replaceSecret = "replace-new-original"

// replaceStaticFields is a valid new original of the static kind.
func replaceStaticFields() map[string][]byte {
	return map[string][]byte{"token": []byte(replaceSecret), "user": []byte("release")}
}

// replaceFreeFields is a new original of the free-form renewer kinds.
func replaceFreeFields() map[string][]byte {
	return map[string][]byte{"token": []byte(replaceSecret)}
}

// replaceDecodedFields returns the original stored on row.
func replaceDecodedFields(t *testing.T, row credentialRow) map[string][]byte {
	t.Helper()
	fields, err := decodeObject[[]byte](row.ID, "fields", row.Fields)
	if err != nil {
		t.Fatal(err)
	}
	return fields
}

// replaceSeamCalls counts the calls that reached bump, stage and revokeMarked.
func replaceSeamCalls(tm *testManager) int {
	return tm.changes.bumpCalls.count() + tm.changes.stageCalls.count() + tm.revoker.revokeMarkedCalls.count()
}

// replaceChanged decodes the last event the case staged, which must be the
// n-th.
func replaceChanged(t *testing.T, tm *testManager, n int) (event.Event, credential.CredentialChanged) {
	t.Helper()
	staged := tm.changes.stageCalls.all()
	if len(staged) != n {
		t.Fatalf("%d events were staged, want %d: %+v", len(staged), n, staged)
	}
	var payload credential.CredentialChanged
	if err := event.DecodePayload(staged[n-1].Payload, &payload); err != nil {
		t.Fatalf("decoding the staged payload %+v: %v", staged[n-1].Payload, err)
	}
	return staged[n-1], payload
}

// TestReplaceBumpsVersionAndRevalidates checks that a replaced credential
// keeps its ID, takes the new original at the next version, becomes valid
// again with no invalid reason, and carries no account, deadline or expiry
// notice of the old original.
func TestReplaceBumpsVersionAndRevalidates(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx := withdrawManager(t, e)
		created := withdrawCreate(t, tm, ctx, createKindStatic, "replaced")
		queryExec(t, tm, created.ID, "state = ?, invalid_reason = ?, account = ?, expires_at = ?, expiry_notified = ?",
			string(credential.StateInvalid), "rejected", "octocat", tablesNow+5000, tablesNow+5000)
		before := withdrawRow(t, tm, created.ID)
		tm.manual.Advance(time.Minute)

		got, err := tm.m.Replace(ctx, created.ID, replaceStaticFields())
		if err != nil {
			t.Fatalf("Replace: %v", err)
		}

		if got.ID != created.ID || got.Version != before.Version+1 || got.State != credential.StateValid ||
			got.InvalidReason != "" || got.Account != "" || got.ExpiresAt != nil || got.Name != created.Name ||
			!got.UpdatedAt.Equal(tm.clock.Now()) {
			t.Errorf("the view is %+v, want the same ID at version %d, valid, with no account or deadline",
				got, before.Version+1)
		}
		row := withdrawRow(t, tm, created.ID)
		if row.Version != before.Version+1 || row.State != string(credential.StateValid) || row.InvalidReason != "" ||
			row.Account != "" || row.ExpiresAt != nil || row.ExpiryNotified != nil ||
			row.UpdatedAt != tm.clock.Now().UnixMilli() || row.CreatedAt != before.CreatedAt {
			t.Errorf("the row is %+v, want the next version, valid, and no account, deadline or notice", row)
		}
		if fields := replaceDecodedFields(t, row); !reflect.DeepEqual(fields, replaceStaticFields()) {
			t.Errorf("the stored original is %q, want the new one", fields)
		}
		if reflect.DeepEqual(got, tm.m.credentialView(ctx, before)) {
			t.Errorf("the view did not change")
		}
	})
}

// TestReplaceRefusesDirectoryAndAuth checks that a directory credential, one
// of an authorization-only kind and one an authorization produced answer
// ErrInvalidSpec and stay as they were.
func TestReplaceRefusesDirectoryAndAuth(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx := withdrawManager(t, e)
		dir, err := tm.m.Create(ctx, credential.Spec{Name: "dir", Kind: createKindDir})
		if err != nil {
			t.Fatalf("Create of the directory credential: %v", err)
		}
		fields, err := credentialEncodeFields(map[string][]byte{"token": []byte(withdrawSecretState)})
		if err != nil {
			t.Fatal(err)
		}
		authKind := tablesBareCredentialRow("acme", "auth-kind", "", "auth-kind")
		authKind.Kind, authKind.State, authKind.Fields = createKindAuth, string(credential.StateValid), fields
		tablesMustCreate(t, tm.database, "the credential of an authorization-only kind", &authKind)
		authorized := tablesBareCredentialRow("acme", "authorized", "", "authorized")
		authorized.Kind, authorized.Provider = createKindFree, "github"
		authorized.State, authorized.Fields = string(credential.StateValid), fields
		tablesMustCreate(t, tm.database, "the credential an authorization produced", &authorized)

		for _, id := range []string{dir.ID, authKind.ID, authorized.ID} {
			before := withdrawRow(t, tm, id)
			_, err = tm.m.Replace(ctx, id, replaceFreeFields())
			createExpect(t, "Replace of "+id, err, credential.ErrInvalidSpec)
			if after := withdrawRow(t, tm, id); !reflect.DeepEqual(after, before) {
				t.Errorf("the refused Replace changed %s from %+v to %+v", id, before, after)
			}
		}
		if n := replaceSeamCalls(tm); n != 0 {
			t.Errorf("%d calls reached the seams, want none", n)
		}
	})
}

// TestReplaceChecksFields checks that the new original is checked as Create
// checks one: a missing or undeclared field and an empty free-form set answer
// ErrInvalidSpec without the field's value in the error and leave the
// credential as it was, while an optional field is taken.
func TestReplaceChecksFields(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx := withdrawManager(t, e)
		static := withdrawCreate(t, tm, ctx, createKindStatic, "static")
		free := withdrawCreate(t, tm, ctx, withdrawKindShared, "free")
		staticBefore, freeBefore := withdrawRow(t, tm, static.ID), withdrawRow(t, tm, free.ID)

		for _, c := range []struct {
			what   string
			id     string
			fields map[string][]byte
		}{
			{"a missing field", static.ID, map[string][]byte{"token": []byte(replaceSecret)}},
			{"an undeclared field", static.ID, map[string][]byte{
				"token": []byte(replaceSecret), "user": []byte("release"), "nope": []byte(replaceSecret),
			}},
			{"no field of a free-form kind", free.ID, map[string][]byte{}},
		} {
			_, err := tm.m.Replace(ctx, c.id, c.fields)
			createExpect(t, "Replace with "+c.what, err, credential.ErrInvalidSpec)
			if err != nil && strings.Contains(err.Error(), replaceSecret) {
				t.Errorf("the refusal of %s carries a field's value: %v", c.what, err)
			}
		}
		if after := withdrawRow(t, tm, static.ID); !reflect.DeepEqual(after, staticBefore) {
			t.Errorf("the refused Replace changed the static credential from %+v to %+v", staticBefore, after)
		}
		if after := withdrawRow(t, tm, free.ID); !reflect.DeepEqual(after, freeBefore) {
			t.Errorf("the refused Replace changed the free-form credential from %+v to %+v", freeBefore, after)
		}
		if n := replaceSeamCalls(tm); n != 0 {
			t.Errorf("%d calls reached the seams, want none", n)
		}

		optional := replaceStaticFields()
		optional["endpoint"] = []byte(createOptionalText)
		if _, err := tm.m.Replace(ctx, static.ID, optional); err != nil {
			t.Fatalf("Replace with an optional field: %v", err)
		}
		if fields := replaceDecodedFields(t, withdrawRow(t, tm, static.ID)); !reflect.DeepEqual(fields, optional) {
			t.Errorf("the stored original is %q, want the one with the optional field", fields)
		}
	})
}

// TestReplaceCallsSignerCheck checks that replacing a signing credential calls
// Signer.Check once with the row's owner, the new fields and the tenant's
// public client, and that a refusal of it answers ErrInvalidSpec and leaves
// the credential as it was.
func TestReplaceCallsSignerCheck(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, kinds := createManager(t, e)
		ctx := tm.enter(t, "acme")
		created, err := tm.m.Create(ctx, credential.Spec{
			Name: "sign", Kind: createKindSigning, Owner: credential.Owner{User: "alice"},
			Fields: map[string][]byte{"private_key": []byte(createSecret)},
		})
		if err != nil {
			t.Fatalf("Create: %v", err)
		}
		fields := map[string][]byte{"private_key": []byte(replaceSecret)}

		if _, err = tm.m.Replace(ctx, created.ID, fields); err != nil {
			t.Fatalf("Replace: %v", err)
		}
		calls := kinds.signer.checkCalls.all()
		if len(calls) != 2 {
			t.Fatalf("Check was called %d times, want once for Create and once for Replace", len(calls))
		}
		if got := calls[1]; got.Owner != (credential.Owner{User: "alice"}) || !reflect.DeepEqual(got.Fields, fields) ||
			got.Support.Tenant != "acme" || got.Support.HTTP != tm.m.kinds.providerClient("") {
			t.Errorf("Check got owner %+v and tenant %q, want alice and acme with the public client and the new fields",
				got.Owner, got.Support.Tenant)
		}

		before := withdrawRow(t, tm, created.ID)
		plain := errors.New("not a private key")
		kinds.signer.checkFn = func(context.Context, credential.Support, credential.Owner, map[string][]byte) error {
			return plain
		}
		_, err = tm.m.Replace(ctx, created.ID, map[string][]byte{"private_key": []byte("refused")})
		createExpect(t, "Replace refused by Check", err, credential.ErrInvalidSpec)
		if !errors.Is(err, plain) {
			t.Errorf("the refusal %v does not carry the kind's error", err)
		}
		if after := withdrawRow(t, tm, created.ID); !reflect.DeepEqual(after, before) {
			t.Errorf("the refused Replace changed the row from %+v to %+v", before, after)
		}
	})
}

// TestReplaceKindMissing checks that a credential whose kind no enabled module
// declares answers ErrUnknownKind and stays as it was.
func TestReplaceKindMissing(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx := withdrawManager(t, e)
		withdrawGoneRow(t, tm, "gone", "gone")
		before := withdrawRow(t, tm, "gone")

		_, err := tm.m.Replace(ctx, "gone", replaceFreeFields())
		createExpect(t, "Replace of a credential of a missing kind", err, credential.ErrUnknownKind)
		if after := withdrawRow(t, tm, "gone"); !reflect.DeepEqual(after, before) {
			t.Errorf("the refused Replace changed the row from %+v to %+v", before, after)
		}
		if n := replaceSeamCalls(tm); n != 0 {
			t.Errorf("%d calls reached the seams, want none", n)
		}
	})
}

// TestReplacePerHolderValuesMarkedForRevocation checks that, for a kind whose
// renewer issues per holder, the value each holder holds moves to the
// revocations table with the old original's state, every revocation row of
// the credential is marked to be revoked, the use rows lose their values, and
// revokeMarked runs once after the commit.
func TestReplacePerHolderValuesMarkedForRevocation(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx := withdrawManager(t, e)
		got := modifyUsed(t, tm, ctx, "per-holder")
		withdrawPriorRevocation(t, tm, "prior", got.ID, withdrawHolderA, "git")
		tm.changes.stageFn = func(*gorm.DB, event.Event) error {
			if n := tm.revoker.revokeMarkedCalls.count(); n != 0 {
				t.Errorf("revokeMarked ran %d times before the transaction ended", n)
			}
			return nil
		}
		var seen int
		tm.revoker.revokeMarkedFn = func(context.Context, string, revokeSelector) error {
			seen = len(withdrawRevocations(t, tm))
			return errors.New("the third party is down")
		}

		if _, err := tm.m.Replace(ctx, got.ID, replaceFreeFields()); err != nil {
			t.Fatalf("Replace: %v", err)
		}

		revocations := withdrawRevocations(t, tm)
		if len(revocations) != 2 {
			t.Fatalf("the revocation rows are %+v, want the moved value and the earlier one", revocations)
		}
		for _, r := range revocations {
			if !r.MustRevoke {
				t.Errorf("the revocation row %s is %+v, want it marked to be revoked", r.ID, r)
			}
			if r.ID == "prior" {
				continue
			}
			if r.HolderID != withdrawHolderA.ID || r.Alias != "git" || r.Kind != withdrawKindPerHolder ||
				!strings.Contains(r.Value, "access_token") {
				t.Errorf("the moved row is %+v, want holder A's value", r)
			}
			if !strings.Contains(r.State, "token") || strings.Contains(r.State, replaceSecret) {
				t.Errorf("the moved row carries the state %q, want the old original", r.State)
			}
		}
		for _, use := range withdrawUses(t, tm) {
			if use.Value != "" || use.ValueIssuedAt != nil || use.ValueExpiresAt != nil {
				t.Errorf("the use row %s is %+v, want its value cleared", use.HolderID, use)
			}
		}
		calls := tm.revoker.revokeMarkedCalls.all()
		if want := []fakeRevokeCall{{Tenant: "acme", Selector: revokeSelector{credentialID: got.ID}}}; !slices.Equal(calls, want) {
			t.Errorf("revokeMarked was called %+v, want %+v", calls, want)
		}
		if seen != 2 {
			t.Errorf("revokeMarked saw %d revocation rows, want the committed two", seen)
		}
	})
}

// TestReplaceSharedValueClearedNotRevoked checks that the value the uses share
// is cleared from the credential row and goes to no revocation row.
func TestReplaceSharedValueClearedNotRevoked(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx := withdrawManager(t, e)
		row := tablesCredentialRow(t, "acme", "shared-1", "", "shared")
		row.Kind, row.Provider, row.Disabled, row.AccountDisabled = withdrawKindShared, "", false, false
		row.MembershipSuspended, row.Deleting = false, false
		tablesMustCreate(t, tm.database, "the credential with a shared value", &row)
		withdrawUse(t, tm, withdrawHolderA, "git", row.ID, "")
		if withdrawRow(t, tm, row.ID).Value == "" {
			t.Fatal("the shared value was not stored")
		}

		if _, err := tm.m.Replace(ctx, row.ID, replaceFreeFields()); err != nil {
			t.Fatalf("Replace: %v", err)
		}

		after := withdrawRow(t, tm, row.ID)
		if after.Value != "" || after.ValueIssuedAt != nil || after.ValueExpiresAt != nil {
			t.Errorf("the row is %+v, want the shared value cleared", after)
		}
		if revocations := withdrawRevocations(t, tm); len(revocations) != 0 {
			t.Errorf("the revocation rows are %+v, want none: the shared value is not revoked", revocations)
		}
		if bumps := tm.changes.bumpCalls.all(); len(bumps) != 1 || !slices.Equal(bumps[0].Holders, []credential.Holder{withdrawHolderA}) {
			t.Errorf("bump was called %+v, want once for the holder", bumps)
		}
	})
}

// TestReplaceStaticKindWritesNoRevocation checks that a kind without a renewer
// writes no revocation row, while the new original takes the old one's place
// and the holders are still bumped and told.
func TestReplaceStaticKindWritesNoRevocation(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx := withdrawManager(t, e)
		got := withdrawCreate(t, tm, ctx, createKindStatic, "static")
		withdrawUse(t, tm, withdrawHolderA, "git", got.ID, "")

		if _, err := tm.m.Replace(ctx, got.ID, replaceStaticFields()); err != nil {
			t.Fatalf("Replace: %v", err)
		}

		if revocations := withdrawRevocations(t, tm); len(revocations) != 0 {
			t.Errorf("the revocation rows are %+v, want none for a kind without a renewer", revocations)
		}
		if fields := replaceDecodedFields(t, withdrawRow(t, tm, got.ID)); !reflect.DeepEqual(fields, replaceStaticFields()) {
			t.Errorf("the stored original is %q, want the new one", fields)
		}
		if bumps := tm.changes.bumpCalls.all(); len(bumps) != 1 || !slices.Equal(bumps[0].Holders, []credential.Holder{withdrawHolderA}) {
			t.Errorf("bump was called %+v, want once for the holder", bumps)
		}
		_, payload := replaceChanged(t, tm, 1)
		if payload.CredentialID != got.ID || !slices.Equal(payload.Holders, []credential.Holder{withdrawHolderA}) {
			t.Errorf("the payload is %+v, want the credential and its holder", payload)
		}
	})
}

// TestReplaceClearsLeasesAndBackoff checks that the leases, the failure count,
// the next attempt, the last error and the failure notice are cleared on the
// credential row and on each of its use rows, and that a use of another
// credential is left alone.
func TestReplaceClearsLeasesAndBackoff(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx := withdrawManager(t, e)
		got := modifyUsed(t, tm, ctx, "backed-off")
		other := withdrawCreate(t, tm, ctx, withdrawKindPerHolder, "other")
		withdrawUse(t, tm, withdrawHolderB, "pull", other.ID, "")
		queryExec(t, tm, got.ID, "lease_holder = ?, lease_until = ?, attempts = ?, next_attempt_at = ?, last_error = ?, failure_notified = ?",
			"renew-1", tablesNow+9000, 4, tablesNow+100, "upstream", true)
		if err := tm.database.session(t).Exec("UPDATE "+usesTable+" SET failure_notified = ? WHERE tenant_id = ?",
			true, "acme").Error; err != nil {
			t.Fatal(err)
		}

		if _, err := tm.m.Replace(ctx, got.ID, replaceFreeFields()); err != nil {
			t.Fatalf("Replace: %v", err)
		}

		row := withdrawRow(t, tm, got.ID)
		if row.LeaseHolder != "" || row.LeaseUntil != nil || row.Attempts != 0 || row.NextAttemptAt != nil ||
			row.LastError != "" || row.FailureNotified {
			t.Errorf("the row is %+v, want its lease, backoff and failure cleared", row)
		}
		for _, use := range withdrawUses(t, tm) {
			cleared := use.LeaseHolder == "" && use.LeaseUntil == nil && use.Attempts == 0 && use.NextAttemptAt == nil &&
				use.LastError == "" && !use.FailureNotified
			if use.CredentialID == got.ID && !cleared {
				t.Errorf("the use row %s/%s is %+v, want its lease, backoff and failure cleared", use.HolderID, use.Alias, use)
			}
			if use.CredentialID == other.ID && cleared {
				t.Errorf("the use row %s/%s of another credential was cleared", use.HolderID, use.Alias)
			}
		}
	})
}

// TestReplaceStagesChangedAndBumps checks that Replace bumps each holder and
// stages the changed event with the new version and the holders, an empty list
// when there are none, and that a failing bump or stage undoes the whole
// transaction.
func TestReplaceStagesChangedAndBumps(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx := withdrawManager(t, e)
		got := modifyUsed(t, tm, ctx, "changed")

		if _, err := tm.m.Replace(ctx, got.ID, replaceFreeFields()); err != nil {
			t.Fatalf("Replace: %v", err)
		}
		bumps := tm.changes.bumpCalls.all()
		if len(bumps) != 1 || bumps[0].Tenant != "acme" || !slices.Equal(bumps[0].Holders, modifyHolders) {
			t.Errorf("bump was called %+v, want once for both holders of tenant acme", bumps)
		}
		evt, payload := replaceChanged(t, tm, 1)
		if evt.Type != credential.EventCredentialChanged || evt.TenantID != "acme" || payload.CredentialID != got.ID ||
			payload.Version != got.Version+1 || !slices.Equal(payload.Holders, modifyHolders) {
			t.Errorf("the staged event is %+v with payload %+v, want changed at version %d for both holders",
				evt, payload, got.Version+1)
		}

		bare := withdrawCreate(t, tm, ctx, createKindStatic, "unused")
		if _, err := tm.m.Replace(ctx, bare.ID, replaceStaticFields()); err != nil {
			t.Fatalf("Replace of a credential nobody uses: %v", err)
		}
		_, payload = replaceChanged(t, tm, 2)
		if payload.Holders == nil || len(payload.Holders) != 0 || payload.CredentialID != bare.ID {
			t.Errorf("the payload is %+v, want an event with no holders, as an empty list", payload)
		}

		rolled := withdrawCreate(t, tm, ctx, withdrawKindPerHolder, "rolled-back")
		withdrawUse(t, tm, withdrawHolderA, "pull", rolled.ID, withdrawSecretValue)
		row, uses, revocations := withdrawRow(t, tm, rolled.ID), withdrawUses(t, tm), withdrawRevocations(t, tm)
		revoked := tm.revoker.revokeMarkedCalls.count()
		boom := errors.New("the outbox is full")
		tm.changes.stageFn = func(*gorm.DB, event.Event) error { return boom }
		_, err := tm.m.Replace(ctx, rolled.ID, replaceFreeFields())
		if !errors.Is(err, boom) {
			t.Errorf("Replace with a failing stage answered %v, want %v", err, boom)
		}
		tm.changes.stageFn = nil
		tm.changes.bumpFn = func(*gorm.DB, string, []credential.Holder) error { return boom }
		_, err = tm.m.Replace(ctx, rolled.ID, replaceFreeFields())
		if !errors.Is(err, boom) {
			t.Errorf("Replace with a failing bump answered %v, want %v", err, boom)
		}
		if !reflect.DeepEqual(withdrawRow(t, tm, rolled.ID), row) || !reflect.DeepEqual(withdrawUses(t, tm), uses) ||
			!reflect.DeepEqual(withdrawRevocations(t, tm), revocations) {
			t.Errorf("a failed Replace left the credential, its uses or the revocations changed")
		}
		if n := tm.revoker.revokeMarkedCalls.count(); n != revoked {
			t.Errorf("revokeMarked was called %d more times after a rollback, want none", n-revoked)
		}
	})
}

// TestReplaceKeepsDisabled checks that a disabled credential can be replaced
// and stays disabled.
func TestReplaceKeepsDisabled(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx := withdrawManager(t, e)
		got := withdrawCreate(t, tm, ctx, createKindStatic, "disabled")
		if err := tm.m.Disable(ctx, got.ID); err != nil {
			t.Fatalf("Disable: %v", err)
		}

		replaced, err := tm.m.Replace(ctx, got.ID, replaceStaticFields())
		if err != nil {
			t.Fatalf("Replace of a disabled credential: %v", err)
		}
		row := withdrawRow(t, tm, got.ID)
		if !row.Disabled || row.Version != got.Version+1 || replaced.Version != got.Version+1 {
			t.Errorf("the row is %+v, want it disabled at version %d", row, got.Version+1)
		}
		if replaced.Unavailable != credential.UnavailableDisabled {
			t.Errorf("the view says %q, want the credential disabled", replaced.Unavailable)
		}
	})
}

// TestReplaceNotFound checks that a missing credential, another tenant's
// credential, a credential being deleted and a context without a tenant
// answer ErrNotFound and reach no seam.
func TestReplaceNotFound(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx := withdrawManager(t, e)
		globex := tm.enter(t, "globex")
		got := withdrawCreate(t, tm, ctx, createKindStatic, "mine")
		deleting := withdrawCreate(t, tm, ctx, createKindStatic, "going")
		queryExec(t, tm, deleting.ID, "deleting = ?", true)
		before := withdrawRow(t, tm, deleting.ID)

		for _, c := range []struct {
			what string
			ctx  context.Context
			id   string
		}{
			{"a credential nobody has", ctx, "no-such-credential"},
			{"another tenant's credential", globex, got.ID},
			{"a credential being deleted", ctx, deleting.ID},
			{"a context without a tenant", context.Background(), got.ID},
		} {
			_, err := tm.m.Replace(c.ctx, c.id, replaceStaticFields())
			createExpect(t, "Replace of "+c.what, err, credential.ErrNotFound)
		}
		if after := withdrawRow(t, tm, deleting.ID); !reflect.DeepEqual(after, before) {
			t.Errorf("the row being deleted went from %+v to %+v", before, after)
		}
		if n := replaceSeamCalls(tm); n != 0 {
			t.Errorf("%d calls reached the seams, want none", n)
		}
	})
}
