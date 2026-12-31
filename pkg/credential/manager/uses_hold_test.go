package manager

import (
	"context"
	"errors"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/tenant"
)

const holdCaseTenant = "t-hold"

var (
	holdCaseHolder = credential.Holder{Kind: "agent", ID: "h1"}
	holdCaseOther  = credential.Holder{Kind: "agent", ID: "h2"}
)

// holdCaseFields is the original every credential of these cases carries, the
// state a withdrawn value is revoked with.
const holdCaseFields = `{"root":"cm9vdA=="}`

// newHoldCaseManager builds a test manager with the kinds of
// holdValidationKinds and the real changes seam, and returns it with a context
// in holdCaseTenant.
func newHoldCaseManager(t *testing.T, e engine, opts ...testOption) (*testManager, context.Context) {
	t.Helper()
	opts = append([]testOption{
		withRealConstructors("newChanges"),
		withKinds(holdValidationKinds(newTestSigner())...),
	}, opts...)
	tm := newTestManager(t, e, opts...)
	return tm, tm.enter(t, holdCaseTenant)
}

// holdCaseCredential builds a credential row of holdCaseTenant of that kind,
// form and version, carrying holdCaseFields.
func holdCaseCredential(id, kind string, form credential.Form, version int64) *credentialRow {
	row := useCredentialRow(holdCaseTenant, id, kind, form)
	row.Version = version
	row.Fields = holdCaseFields
	return row
}

// holdCaseHolderRow builds the holder row of h in holdCaseTenant.
func holdCaseHolderRow(h credential.Holder, sequence int64, onBehalfOf string) *holderRow {
	return &holderRow{TenantID: holdCaseTenant, Kind: h.Kind, ID: h.ID, Sequence: sequence, OnBehalfOf: onBehalfOf}
}

// holdCaseHeldUse builds a use row of h in holdCaseTenant that holds a value,
// a lease and a failure, as a renewal would leave it.
func holdCaseHeldUse(t *testing.T, tm *testManager, h credential.Holder, alias, credentialID string, params map[string]string) *useRow {
	t.Helper()
	text, digest, err := tm.m.holdParams(params)
	if err != nil {
		t.Fatalf("encoding params: %v", err)
	}
	row := useUseRow(holdCaseTenant, h, alias, credentialID)
	row.Params, row.ParamsDigest, row.RenewBefore = text, digest, 0.4
	row.HandedOut = true
	row.RequestedAt, row.RenewedAt = new(tablesNow-5000), new(tablesNow-4000)
	row.Value = `{"token":"dmFsdWU="}`
	row.ValueIssuedAt, row.ValueExpiresAt = new(tablesNow-4000), new(tablesNow+60000)
	row.LeaseHolder, row.LeaseUntil = "lease-1", new(tablesNow+30000)
	row.Attempts, row.NextAttemptAt = 2, new(tablesNow+10000)
	row.LastError, row.FailureNotified = "upstream", true
	return row
}

// holdCaseRevocation builds a revocation row of holdCaseTenant for alias of h
// that only waits for its value to expire.
func holdCaseRevocation(id string, h credential.Holder, alias, credentialID string) *revocationRow {
	return &revocationRow{
		TenantID: holdCaseTenant, ID: id, CredentialID: credentialID, HolderKind: h.Kind, HolderID: h.ID,
		Alias: alias, Kind: "per-holder", Value: `{"token":"b2xk"}`, ValueExpiresAt: new(tablesNow + 1000),
	}
}

// holdCaseReadHolder reads the holder row of h in holdCaseTenant.
func holdCaseReadHolder(t *testing.T, tm *testManager, h credential.Holder) (holderRow, bool) {
	t.Helper()
	var rows []holderRow
	err := tm.m.db.WithContext(tm.seeded(t)).
		Where("tenant_id = ? AND kind = ? AND id = ?", holdCaseTenant, h.Kind, h.ID).Find(&rows).Error
	if err != nil {
		t.Fatalf("reading holder %s/%s: %v", h.Kind, h.ID, err)
	}
	if len(rows) == 0 {
		return holderRow{}, false
	}
	return rows[0], true
}

// holdCaseReadUses reads the use rows of h in holdCaseTenant by alias.
func holdCaseReadUses(t *testing.T, tm *testManager, h credential.Holder) map[string]useRow {
	t.Helper()
	var rows []useRow
	err := tm.m.db.WithContext(tm.seeded(t)).
		Where("tenant_id = ? AND holder_kind = ? AND holder_id = ?", holdCaseTenant, h.Kind, h.ID).Find(&rows).Error
	if err != nil {
		t.Fatalf("reading the uses of %s/%s: %v", h.Kind, h.ID, err)
	}
	uses := make(map[string]useRow, len(rows))
	for _, r := range rows {
		uses[r.Alias] = r
	}
	return uses
}

// holdCaseReadRevocations reads every revocation row, ordered by holder,
// alias, credential and then the encrypted value's plaintext.
func holdCaseReadRevocations(t *testing.T, tm *testManager) []revocationRow {
	t.Helper()
	var rows []revocationRow
	if err := tm.m.db.WithContext(tm.seeded(t)).Find(&rows).Error; err != nil {
		t.Fatalf("reading the revocations: %v", err)
	}
	slices.SortFunc(rows, func(a, b revocationRow) int {
		return strings.Compare(a.HolderID+"/"+a.Alias+"/"+a.CredentialID+"/"+a.Value,
			b.HolderID+"/"+b.Alias+"/"+b.CredentialID+"/"+b.Value)
	})
	return rows
}

// holdCaseReadCredential reads one credential row of holdCaseTenant.
func holdCaseReadCredential(t *testing.T, tm *testManager, id string) credentialRow {
	t.Helper()
	var row credentialRow
	if err := tm.m.db.WithContext(tm.seeded(t)).Where("tenant_id = ? AND id = ?", holdCaseTenant, id).Take(&row).Error; err != nil {
		t.Fatalf("reading credential %q: %v", id, err)
	}
	return row
}

// holdCaseHold runs Hold and fails the case on an error.
func holdCaseHold(t *testing.T, tm *testManager, ctx context.Context, h credential.Holder, o credential.HoldOptions,
	uses map[string]credential.Use,
) {
	t.Helper()
	if err := tm.m.Hold(ctx, h, o, uses); err != nil {
		t.Fatalf("Hold(%s/%s) = %v, want nil", h.Kind, h.ID, err)
	}
}

// holdCaseResetOf is what a reset leaves of before when the alias now points
// at credentialID of version with params: the value, its instants, its lease
// and its failures are gone and requested_at stays.
func holdCaseResetOf(t *testing.T, tm *testManager, before useRow, credentialID string, version int64, params map[string]string,
	renewBefore float64,
) useRow {
	t.Helper()
	text, digest, err := tm.m.holdParams(params)
	if err != nil {
		t.Fatalf("encoding params: %v", err)
	}
	return useRow{
		TenantID: before.TenantID, HolderKind: before.HolderKind, HolderID: before.HolderID, Alias: before.Alias,
		CredentialID: credentialID, Version: version, Params: text, ParamsDigest: digest, RenewBefore: renewBefore,
		RequestedAt: before.RequestedAt,
	}
}

// holdCaseWantRevocations fails the case unless the revocation rows, without
// their IDs, are want in the order of holdCaseReadRevocations.
func holdCaseWantRevocations(t *testing.T, tm *testManager, want []revocationRow) {
	t.Helper()
	got := holdCaseReadRevocations(t, tm)
	if len(got) == 0 && len(want) == 0 {
		return
	}
	for i := range got {
		got[i].ID = ""
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("revocations = %+v, want %+v", got, want)
	}
}

// holdCaseWithdrawn is the revocation row a withdrawn use moves its value
// into.
func holdCaseWithdrawn(use *useRow) revocationRow {
	return revocationRow{
		TenantID: holdCaseTenant, CredentialID: use.CredentialID, HolderKind: use.HolderKind, HolderID: use.HolderID,
		Alias: use.Alias, Kind: "per-holder", State: holdCaseFields, Value: use.Value,
		ValueExpiresAt: use.ValueExpiresAt, MustRevoke: true,
	}
}

// holdCaseMarked is rev without its ID and marked to revoke.
func holdCaseMarked(rev *revocationRow) revocationRow {
	out := *rev
	out.ID = ""
	out.MustRevoke = true
	return out
}

// holdCaseRevokedHolder fails the case unless the revoker was called exactly
// once, for h in holdCaseTenant.
func holdCaseRevokedHolder(t *testing.T, tm *testManager, h credential.Holder) {
	t.Helper()
	want := []fakeRevokeCall{{Tenant: holdCaseTenant, Selector: revokeSelector{holder: h}}}
	if got := tm.revoker.revokeMarkedCalls.all(); !reflect.DeepEqual(got, want) {
		t.Fatalf("revokeMarked calls = %+v, want %+v", got, want)
	}
}

// holdCaseOnStatement registers fn to run on Hold's connection once, just
// before the first statement whose SQL contains fragment, so that a case can
// land a concurrent change between the steps of Hold's transaction.
func holdCaseOnStatement(t *testing.T, tm *testManager, fragment string, fn func(tx *gorm.DB) error) {
	t.Helper()
	var fired atomic.Bool
	run := func(tx *gorm.DB) {
		if !strings.Contains(tx.Statement.SQL.String(), fragment) || !fired.CompareAndSwap(false, true) {
			return
		}
		if err := fn(tx.Session(&gorm.Session{NewDB: true})); err != nil {
			_ = tx.AddError(err)
		}
	}
	callbacks := tm.m.db.Callback()
	if err := callbacks.Row().Before("gorm:row").Register("test:hold-case-row", run); err != nil {
		t.Fatalf("registering the row callback: %v", err)
	}
	if err := callbacks.Raw().Before("gorm:raw").Register("test:hold-case-raw", run); err != nil {
		t.Fatalf("registering the raw callback: %v", err)
	}
}

// TestHoldFirstCallCreatesHolderAndUses checks that the first Hold writes the
// holder row with sequence 1 and one use row per alias, whose params digest is
// the database's blind index of the encoded params, issuing nothing.
func TestHoldFirstCallCreatesHolderAndUses(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx := newHoldCaseManager(t, e)
		useSeed(t, tm,
			holdCaseCredential("c-ph", "per-holder", credential.FormValue, 3),
			holdCaseCredential("c-st", "static", credential.FormValue, 1),
		)
		params := map[string]string{"scope": "repo"}
		holdCaseHold(t, tm, ctx, holdCaseHolder, credential.HoldOptions{}, map[string]credential.Use{
			"gh": {Credential: "c-ph", Params: params, RenewBefore: 0.5},
			"st": {Credential: "c-st"},
		})

		holder, ok := holdCaseReadHolder(t, tm, holdCaseHolder)
		if !ok {
			t.Fatal("Hold wrote no holder row")
		}
		want := holderRow{TenantID: holdCaseTenant, Kind: holdCaseHolder.Kind, ID: holdCaseHolder.ID, Sequence: 1}
		if !reflect.DeepEqual(holder, want) {
			t.Errorf("holder row = %+v, want %+v", holder, want)
		}
		text, err := encodeObject("params", params)
		if err != nil {
			t.Fatalf("encoding params: %v", err)
		}
		digest := tm.database.BlindIndex(text)
		wantUses := map[string]useRow{
			"gh": {
				TenantID: holdCaseTenant, HolderKind: holdCaseHolder.Kind, HolderID: holdCaseHolder.ID, Alias: "gh",
				CredentialID: "c-ph", Version: 3, Params: text, ParamsDigest: digest, RenewBefore: 0.5,
			},
			"st": {
				TenantID: holdCaseTenant, HolderKind: holdCaseHolder.Kind, HolderID: holdCaseHolder.ID, Alias: "st",
				CredentialID: "c-st", Version: 1,
			},
		}
		if got := holdCaseReadUses(t, tm, holdCaseHolder); !reflect.DeepEqual(got, wantUses) {
			t.Errorf("use rows = %+v, want %+v", got, wantUses)
		}
		if n := tm.renewer.renewCalls.count(); n != 0 {
			t.Errorf("Hold called renew %d times, want none", n)
		}
		if n := tm.revoker.revokeMarkedCalls.count(); n != 0 {
			t.Errorf("Hold called revokeMarked %d times, want none", n)
		}
		holdCaseWantRevocations(t, tm, nil)
	})
}

// TestHoldDeletedTenantNotFound checks that Hold in a disabled tenant lands as
// usual and that Hold in a deleted tenant answers ErrNotFound and writes no row,
// for a holder that exists and for one that does not.
func TestHoldDeletedTenantNotFound(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx := newHoldCaseManager(t, e)
		roster := tm.database.roster
		useSeed(t, tm,
			holdCaseCredential("c1", "static", credential.FormValue, 1),
			holdCaseCredential("c2", "static", credential.FormValue, 1),
		)
		if err := roster.SetStatus(t.Context(), holdCaseTenant, tenant.StatusDisabled); err != nil {
			t.Fatalf("disabling the tenant: %v", err)
		}
		holdCaseHold(t, tm, ctx, holdCaseHolder, credential.HoldOptions{}, map[string]credential.Use{
			"a": {Credential: "c1"},
		})
		holder, ok := holdCaseReadHolder(t, tm, holdCaseHolder)
		if !ok || holder.Sequence != 1 {
			t.Fatalf("holder row in the disabled tenant = %+v (present %v), want sequence 1", holder, ok)
		}
		uses := holdCaseReadUses(t, tm, holdCaseHolder)

		if err := roster.Delete(t.Context(), holdCaseTenant); err != nil {
			t.Fatalf("deleting the tenant: %v", err)
		}
		changed := map[string]credential.Use{"a": {Credential: "c2"}, "b": {Credential: "c1"}}
		for _, h := range []credential.Holder{holdCaseHolder, holdCaseOther} {
			if err := tm.m.Hold(ctx, h, credential.HoldOptions{OnBehalfOf: "alice"}, changed); !errors.Is(err, credential.ErrNotFound) {
				t.Errorf("Hold(%s/%s) in a deleted tenant = %v, want ErrNotFound", h.Kind, h.ID, err)
			}
		}
		if got, _ := holdCaseReadHolder(t, tm, holdCaseHolder); !reflect.DeepEqual(got, holder) {
			t.Errorf("holder row after Hold in a deleted tenant = %+v, want %+v", got, holder)
		}
		if got := holdCaseReadUses(t, tm, holdCaseHolder); !reflect.DeepEqual(got, uses) {
			t.Errorf("use rows after Hold in a deleted tenant = %+v, want %+v", got, uses)
		}
		if got, ok := holdCaseReadHolder(t, tm, holdCaseOther); ok {
			t.Errorf("Hold in a deleted tenant wrote holder row %+v", got)
		}
		if got := holdCaseReadUses(t, tm, holdCaseOther); len(got) != 0 {
			t.Errorf("Hold in a deleted tenant wrote use rows %+v", got)
		}
		holdCaseWantRevocations(t, tm, nil)
	})
}

// TestHoldRepeatBumpsSequenceOnly checks that repeating the same set raises the
// sequence each time and leaves the use rows as they were.
func TestHoldRepeatBumpsSequenceOnly(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx := newHoldCaseManager(t, e)
		useSeed(t, tm, holdCaseCredential("c-ph", "per-holder", credential.FormValue, 1))
		uses := map[string]credential.Use{"gh": {Credential: "c-ph", Params: map[string]string{"scope": "repo"}}}
		holdCaseHold(t, tm, ctx, holdCaseHolder, credential.HoldOptions{}, uses)
		first := holdCaseReadUses(t, tm, holdCaseHolder)
		for want := int64(2); want <= 3; want++ {
			holdCaseHold(t, tm, ctx, holdCaseHolder, credential.HoldOptions{}, uses)
			holder, _ := holdCaseReadHolder(t, tm, holdCaseHolder)
			if holder.Sequence != want {
				t.Errorf("sequence = %d, want %d", holder.Sequence, want)
			}
			if got := holdCaseReadUses(t, tm, holdCaseHolder); !reflect.DeepEqual(got, first) {
				t.Errorf("use rows after repeating = %+v, want %+v", got, first)
			}
		}
		if n := tm.revoker.revokeMarkedCalls.count(); n != 0 {
			t.Errorf("repeating the set called revokeMarked %d times, want none", n)
		}
	})
}

// TestHoldHolderRowFollowsEachCall checks that the idle period and the run
// identity on the holder row are those of the latest call, stored as declared,
// and that a negative idle period other than NeverIdle is invalid.
func TestHoldHolderRowFollowsEachCall(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx := newHoldCaseManager(t, e)
		user := holdValidationUser()
		for _, c := range []struct {
			name string
			o    credential.HoldOptions
			want holderRow
		}{
			{"default", credential.HoldOptions{}, holderRow{IdleAfter: 0}},
			{"never", credential.HoldOptions{IdleAfter: credential.NeverIdle}, holderRow{IdleAfter: -1}},
			{
				"seconds",
				credential.HoldOptions{IdleAfter: 90 * time.Second, User: user},
				holderRow{IdleAfter: 90000, RunUID: new(int64(user.UID)), RunGID: new(int64(user.GID))},
			},
			{"sub-millisecond", credential.HoldOptions{IdleAfter: 1500 * time.Microsecond}, holderRow{IdleAfter: 2}},
		} {
			t.Run(c.name, func(t *testing.T) {
				holdCaseHold(t, tm, ctx, holdCaseHolder, c.o, nil)
				got, _ := holdCaseReadHolder(t, tm, holdCaseHolder)
				if got.IdleAfter != c.want.IdleAfter || !reflect.DeepEqual(got.RunUID, c.want.RunUID) ||
					!reflect.DeepEqual(got.RunGID, c.want.RunGID) {
					t.Errorf("holder row = %+v, want idle %d, run %v:%v", got, c.want.IdleAfter, c.want.RunUID, c.want.RunGID)
				}
			})
		}
		before, _ := holdCaseReadHolder(t, tm, holdCaseHolder)
		err := tm.m.Hold(ctx, holdCaseHolder, credential.HoldOptions{IdleAfter: -2 * time.Second}, nil)
		if !errors.Is(err, credential.ErrInvalidUse) {
			t.Fatalf("Hold with idle-after -2s = %v, want ErrInvalidUse", err)
		}
		if after, _ := holdCaseReadHolder(t, tm, holdCaseHolder); !reflect.DeepEqual(after, before) {
			t.Errorf("a rejected Hold changed the holder row from %+v to %+v", before, after)
		}
	})
}

// TestHoldAddRemoveRepointAliases checks that a new alias is inserted, a
// dropped one deleted and a repointed one reset, and that every value of the
// dropped and repointed aliases is marked to revoke before one revocation
// call for the holder.
func TestHoldAddRemoveRepointAliases(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx := newHoldCaseManager(t, e)
		repointed := holdCaseHeldUse(t, tm, holdCaseHolder, "a", "c1", nil)
		dropped := holdCaseHeldUse(t, tm, holdCaseHolder, "b", "c2", nil)
		earlierA := holdCaseRevocation("r-a", holdCaseHolder, "a", "c1")
		earlierB := holdCaseRevocation("r-b", holdCaseHolder, "b", "c2")
		otherHolder := holdCaseRevocation("r-other", holdCaseOther, "a", "c1")
		useSeed(t, tm,
			holdCaseCredential("c1", "per-holder", credential.FormValue, 1),
			holdCaseCredential("c2", "per-holder", credential.FormValue, 1),
			holdCaseCredential("c3", "per-holder", credential.FormValue, 4),
			holdCaseHolderRow(holdCaseHolder, 1, ""),
			repointed, dropped, earlierA, earlierB, otherHolder,
		)

		holdCaseHold(t, tm, ctx, holdCaseHolder, credential.HoldOptions{}, map[string]credential.Use{
			"a": {Credential: "c3", RenewBefore: 0.4},
			"c": {Credential: "c1"},
		})

		want := map[string]useRow{
			"a": holdCaseResetOf(t, tm, *repointed, "c3", 4, nil, 0.4),
			"c": *useUseRow(holdCaseTenant, holdCaseHolder, "c", "c1"),
		}
		if got := holdCaseReadUses(t, tm, holdCaseHolder); !reflect.DeepEqual(got, want) {
			t.Errorf("use rows = %+v, want %+v", got, want)
		}
		holdCaseWantRevocations(t, tm, []revocationRow{
			holdCaseMarked(earlierA), holdCaseWithdrawn(repointed),
			holdCaseMarked(earlierB), holdCaseWithdrawn(dropped),
			{
				TenantID: holdCaseTenant, CredentialID: "c1", HolderKind: holdCaseOther.Kind, HolderID: holdCaseOther.ID,
				Alias: "a", Kind: "per-holder", Value: otherHolder.Value, ValueExpiresAt: otherHolder.ValueExpiresAt,
			},
		})
		holdCaseRevokedHolder(t, tm, holdCaseHolder)
	})
}

// TestHoldChangedParamsResetsUseAndMarksRevocations checks that changing an
// alias's params resets its row and marks its values to revoke.
func TestHoldChangedParamsResetsUseAndMarksRevocations(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx := newHoldCaseManager(t, e)
		held := holdCaseHeldUse(t, tm, holdCaseHolder, "a", "c1", map[string]string{"scope": "repo"})
		earlier := holdCaseRevocation("r-a", holdCaseHolder, "a", "c1")
		useSeed(t, tm,
			holdCaseCredential("c1", "per-holder", credential.FormValue, 2),
			holdCaseHolderRow(holdCaseHolder, 1, ""),
			held, earlier,
		)
		params := map[string]string{"scope": "admin"}
		holdCaseHold(t, tm, ctx, holdCaseHolder, credential.HoldOptions{}, map[string]credential.Use{
			"a": {Credential: "c1", Params: params, RenewBefore: 0.4},
		})

		want := map[string]useRow{"a": holdCaseResetOf(t, tm, *held, "c1", 2, params, 0.4)}
		if got := holdCaseReadUses(t, tm, holdCaseHolder); !reflect.DeepEqual(got, want) {
			t.Errorf("use rows = %+v, want %+v", got, want)
		}
		holdCaseWantRevocations(t, tm, []revocationRow{holdCaseMarked(earlier), holdCaseWithdrawn(held)})
		holdCaseRevokedHolder(t, tm, holdCaseHolder)
	})
}

// TestHoldRenewBeforeOnlyUpdatesColumn checks that changing only an alias's
// renew-before updates that column and revokes nothing.
func TestHoldRenewBeforeOnlyUpdatesColumn(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx := newHoldCaseManager(t, e)
		params := map[string]string{"scope": "repo"}
		held := holdCaseHeldUse(t, tm, holdCaseHolder, "a", "c1", params)
		earlier := holdCaseRevocation("r-a", holdCaseHolder, "a", "c1")
		useSeed(t, tm,
			holdCaseCredential("c1", "per-holder", credential.FormValue, 1),
			holdCaseHolderRow(holdCaseHolder, 1, ""),
			held, earlier,
		)
		holdCaseHold(t, tm, ctx, holdCaseHolder, credential.HoldOptions{}, map[string]credential.Use{
			"a": {Credential: "c1", Params: params, RenewBefore: 0.75},
		})

		want := *held
		want.RenewBefore = 0.75
		if got := holdCaseReadUses(t, tm, holdCaseHolder); !reflect.DeepEqual(got, map[string]useRow{"a": want}) {
			t.Errorf("use rows = %+v, want only renew_before changed: %+v", got, want)
		}
		unmarked := *earlier
		unmarked.ID = ""
		holdCaseWantRevocations(t, tm, []revocationRow{unmarked})
		if n := tm.revoker.revokeMarkedCalls.count(); n != 0 {
			t.Errorf("changing renew-before called revokeMarked %d times, want none", n)
		}
	})
}

// TestHoldEmptySetKeepsHolder checks that an empty set withdraws every use and
// keeps the holder row.
func TestHoldEmptySetKeepsHolder(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx := newHoldCaseManager(t, e)
		held := holdCaseHeldUse(t, tm, holdCaseHolder, "a", "c1", nil)
		useSeed(t, tm,
			holdCaseCredential("c1", "per-holder", credential.FormValue, 1),
			holdCaseCredential("c2", "static", credential.FormValue, 1),
			holdCaseHolderRow(holdCaseHolder, 3, ""),
			held, useUseRow(holdCaseTenant, holdCaseHolder, "b", "c2"),
		)
		holdCaseHold(t, tm, ctx, holdCaseHolder, credential.HoldOptions{}, map[string]credential.Use{})

		holder, ok := holdCaseReadHolder(t, tm, holdCaseHolder)
		if !ok || holder.Sequence != 4 {
			t.Errorf("holder row = %+v (present %v), want it kept with sequence 4", holder, ok)
		}
		if got := holdCaseReadUses(t, tm, holdCaseHolder); len(got) != 0 {
			t.Errorf("use rows = %+v, want none", got)
		}
		holdCaseWantRevocations(t, tm, []revocationRow{holdCaseWithdrawn(held)})
		holdCaseRevokedHolder(t, tm, holdCaseHolder)
	})
}

// TestHoldKeepsAliasOfDeletedCredential checks that an alias whose credential
// was deleted stays as it is while the set keeps it, and goes once the set
// drops it.
func TestHoldKeepsAliasOfDeletedCredential(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx := newHoldCaseManager(t, e)
		orphan := useUseRow(holdCaseTenant, holdCaseHolder, "a", "c-gone")
		orphan.CredentialDeleted = true
		useSeed(t, tm,
			holdCaseCredential("c1", "static", credential.FormValue, 1),
			holdCaseHolderRow(holdCaseHolder, 1, ""),
			orphan,
		)
		holdCaseHold(t, tm, ctx, holdCaseHolder, credential.HoldOptions{}, map[string]credential.Use{
			"a": {Credential: "c-gone"},
			"b": {Credential: "c1"},
		})
		want := map[string]useRow{"a": *orphan, "b": *useUseRow(holdCaseTenant, holdCaseHolder, "b", "c1")}
		if got := holdCaseReadUses(t, tm, holdCaseHolder); !reflect.DeepEqual(got, want) {
			t.Errorf("use rows = %+v, want %+v", got, want)
		}

		holdCaseHold(t, tm, ctx, holdCaseHolder, credential.HoldOptions{}, map[string]credential.Use{
			"b": {Credential: "c1"},
		})
		if got := holdCaseReadUses(t, tm, holdCaseHolder); !reflect.DeepEqual(got, map[string]useRow{"b": want["b"]}) {
			t.Errorf("use rows after dropping the alias = %+v, want only b", got)
		}
	})
}

// TestHoldRejectsNewAliasOnDeletingCredential checks that a new alias of a
// credential being deleted is invalid, whether the deletion began before the
// call or inside its transaction, and that nothing of the call is kept; an
// alias that already pointed there stays.
func TestHoldRejectsNewAliasOnDeletingCredential(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		for _, c := range []struct {
			name string
			// inside marks the credential deleting inside Hold's transaction,
			// once validation has passed.
			inside bool
		}{
			{"before the call", false},
			{"inside the transaction", true},
		} {
			t.Run(c.name, func(t *testing.T) {
				tm, ctx := newHoldCaseManager(t, e)
				deleting := holdCaseCredential("c-del", "static", credential.FormValue, 1)
				deleting.Deleting = !c.inside
				kept := useUseRow(holdCaseTenant, holdCaseHolder, "k", "c-del")
				useSeed(t, tm,
					deleting,
					holdCaseCredential("c2", "static", credential.FormValue, 1),
					holdCaseHolderRow(holdCaseHolder, 1, ""),
					kept,
				)
				if !c.inside {
					holdCaseHold(t, tm, ctx, holdCaseHolder, credential.HoldOptions{}, map[string]credential.Use{
						"k": {Credential: "c-del"},
						"n": {Credential: "c2"},
					})
				} else {
					holdCaseOnStatement(t, tm, "FROM "+credentialsTable, func(tx *gorm.DB) error {
						return tx.Exec("UPDATE "+credentialsTable+" SET deleting = ? WHERE id = ?", true, "c-del").Error
					})
				}
				before := holdCaseReadUses(t, tm, holdCaseHolder)
				beforeHolder, _ := holdCaseReadHolder(t, tm, holdCaseHolder)

				err := tm.m.Hold(ctx, holdCaseHolder, credential.HoldOptions{IdleAfter: time.Minute}, map[string]credential.Use{
					"k": {Credential: "c-del"},
					"n": {Credential: "c2"},
					"x": {Credential: "c-del"},
					"y": {Credential: "c2"},
				})
				if !errors.Is(err, credential.ErrInvalidUse) {
					t.Fatalf("Hold with a new alias of a deleting credential = %v, want ErrInvalidUse", err)
				}
				if got := holdCaseReadUses(t, tm, holdCaseHolder); !reflect.DeepEqual(got, before) {
					t.Errorf("use rows after the rejected Hold = %+v, want %+v", got, before)
				}
				if got, _ := holdCaseReadHolder(t, tm, holdCaseHolder); !reflect.DeepEqual(got, beforeHolder) {
					t.Errorf("holder row after the rejected Hold = %+v, want %+v", got, beforeHolder)
				}
			})
		}
	})
}

// TestHoldRecordsRunUserOnce checks that the first Hold of a directory
// credential records the run identity on its row and that a later one does not
// overwrite an identity recorded meanwhile.
func TestHoldRecordsRunUserOnce(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx := newHoldCaseManager(t, e)
		useSeed(t, tm,
			holdCaseCredential("d1", "dir", credential.FormDirectory, 1),
			holdCaseCredential("d2", "dir", credential.FormDirectory, 1),
		)
		user := holdValidationUser()
		holdCaseHold(t, tm, ctx, holdCaseHolder, credential.HoldOptions{User: user}, map[string]credential.Use{
			"d": {Credential: "d1"},
		})
		row := holdCaseReadCredential(t, tm, "d1")
		if !reflect.DeepEqual(row.RunUID, new(int64(user.UID))) || !reflect.DeepEqual(row.RunGID, new(int64(user.GID))) {
			t.Errorf("run identity of d1 = %v:%v, want %d:%d", row.RunUID, row.RunGID, user.UID, user.GID)
		}

		const recordedGID = 4242
		holdCaseOnStatement(t, tm, "SET run_uid", func(tx *gorm.DB) error {
			return tx.Exec("UPDATE "+credentialsTable+" SET run_uid = ?, run_gid = ? WHERE id = ?",
				os.Getuid(), recordedGID, "d2").Error
		})
		holdCaseHold(t, tm, ctx, holdCaseOther, credential.HoldOptions{User: user}, map[string]credential.Use{
			"d": {Credential: "d2"},
		})
		row = holdCaseReadCredential(t, tm, "d2")
		if row.RunGID == nil || *row.RunGID != recordedGID {
			t.Errorf("run gid of d2 = %v, want the %d recorded before Hold's update", row.RunGID, recordedGID)
		}
	})
}

// TestHoldOnBehalfOfConditionalFill checks that the first user a holder acts
// for is recorded, an empty OnBehalfOf keeps it, and another user is refused
// with the rest of the call rolled back, also when that user was recorded
// inside the transaction.
func TestHoldOnBehalfOfConditionalFill(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx := newHoldCaseManager(t, e)
		useSeed(t, tm,
			holdCaseCredential("c1", "static", credential.FormValue, 1),
			holdCaseHolderRow(holdCaseOther, 1, ""),
		)
		uses := map[string]credential.Use{"a": {Credential: "c1"}}
		holdCaseHold(t, tm, ctx, holdCaseHolder, credential.HoldOptions{OnBehalfOf: "alice"}, uses)
		holdCaseHold(t, tm, ctx, holdCaseHolder, credential.HoldOptions{}, uses)
		if got, _ := holdCaseReadHolder(t, tm, holdCaseHolder); got.OnBehalfOf != "alice" {
			t.Errorf("on_behalf_of = %q, want alice kept through an empty OnBehalfOf", got.OnBehalfOf)
		}
		err := tm.m.Hold(ctx, holdCaseHolder, credential.HoldOptions{OnBehalfOf: "bob"}, uses)
		if !errors.Is(err, credential.ErrNotPermitted) {
			t.Errorf("Hold on behalf of another user = %v, want ErrNotPermitted", err)
		}

		holdCaseOnStatement(t, tm, "SET on_behalf_of", func(tx *gorm.DB) error {
			return tx.Exec("UPDATE "+holdersTable+" SET on_behalf_of = ? WHERE kind = ? AND id = ?",
				"carol", holdCaseOther.Kind, holdCaseOther.ID).Error
		})
		err = tm.m.Hold(ctx, holdCaseOther, credential.HoldOptions{OnBehalfOf: "dave", IdleAfter: time.Minute}, uses)
		if !errors.Is(err, credential.ErrNotPermitted) {
			t.Fatalf("Hold after another user was recorded inside the transaction = %v, want ErrNotPermitted", err)
		}
		want := holdCaseHolderRow(holdCaseOther, 1, "")
		if got, _ := holdCaseReadHolder(t, tm, holdCaseOther); !reflect.DeepEqual(got, *want) {
			t.Errorf("holder row after the rolled-back Hold = %+v, want %+v", got, *want)
		}
		if got := holdCaseReadUses(t, tm, holdCaseOther); len(got) != 0 {
			t.Errorf("use rows after the rolled-back Hold = %+v, want none", got)
		}
	})
}

// TestHoldIgnoresRevokerError checks that a failing revocation leaves Hold
// successful and is logged as a warning.
func TestHoldIgnoresRevokerError(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx := newHoldCaseManager(t, e)
		logs := changesLogs(tm)
		tm.revoker.revokeMarkedFn = func(context.Context, string, revokeSelector) error {
			return errors.New("the third party is down")
		}
		useSeed(t, tm,
			holdCaseCredential("c1", "per-holder", credential.FormValue, 1),
			holdCaseHolderRow(holdCaseHolder, 1, ""),
			holdCaseHeldUse(t, tm, holdCaseHolder, "a", "c1", map[string]string{"scope": "secret-scope"}),
		)
		holdCaseHold(t, tm, ctx, holdCaseHolder, credential.HoldOptions{}, nil)
		holdCaseRevokedHolder(t, tm, holdCaseHolder)
		if got := holdCaseReadUses(t, tm, holdCaseHolder); len(got) != 0 {
			t.Errorf("use rows = %+v, want none", got)
		}
		text := logs.String()
		if !strings.Contains(text, "level=WARN") || strings.Contains(text, "level=ERROR") {
			t.Errorf("logs = %q, want one warning and no error", text)
		}
		if strings.Contains(text, "secret-scope") || strings.Contains(text, "dmFsdWU") {
			t.Errorf("logs = %q, carry the content of params or of a value", text)
		}
	})
}

// TestHoldRollbackLeavesSequence checks that a transaction that does not
// commit after raising the sequence keeps nothing and calls no listener: the
// caller gives up right after the sequence statement, so the commit fails.
func TestHoldRollbackLeavesSequence(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		listener := &fakeListener{}
		tm, ctx := newHoldCaseManager(t, e, withListener(listener))
		useSeed(t, tm,
			holdCaseCredential("c1", "static", credential.FormValue, 1),
			holdCaseHolderRow(holdCaseHolder, 5, ""),
			useUseRow(holdCaseTenant, holdCaseHolder, "a", "c1"),
		)
		before := holdCaseReadUses(t, tm, holdCaseHolder)
		caller, giveUp := context.WithCancel(ctx)
		defer giveUp()
		err := tm.m.db.Callback().Raw().After("gorm:raw").Register("test:hold-give-up-after-bump", func(tx *gorm.DB) {
			if strings.Contains(tx.Statement.SQL.String(), "SET sequence = sequence + 1") {
				giveUp()
			}
		})
		if err != nil {
			t.Fatalf("registering the raw callback: %v", err)
		}

		if err := tm.m.Hold(caller, holdCaseHolder, credential.HoldOptions{}, map[string]credential.Use{"b": {Credential: "c1"}}); err == nil {
			t.Fatal("Hold whose caller gave up before the commit = nil, want an error")
		}
		if holder, _ := holdCaseReadHolder(t, tm, holdCaseHolder); holder.Sequence != 5 {
			t.Errorf("sequence = %d, want 5 after the rollback", holder.Sequence)
		}
		if got := holdCaseReadUses(t, tm, holdCaseHolder); !reflect.DeepEqual(got, before) {
			t.Errorf("use rows after the rollback = %+v, want %+v", got, before)
		}
		if n := listener.holderChangedCalls.count(); n != 0 {
			t.Errorf("listener called %d times after a rollback, want none", n)
		}
		if n := tm.revoker.revokeMarkedCalls.count(); n != 0 {
			t.Errorf("revokeMarked called %d times after a rollback, want none", n)
		}
	})
}

// TestHoldCallsListenersAfterCommit checks that each listener hears of the
// holder once per Hold, after the raised sequence has committed.
func TestHoldCallsListenersAfterCommit(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		var tm *testManager
		var seen [2][]int64
		listeners := [2]*fakeListener{}
		opts := []testOption{}
		for i := range listeners {
			listeners[i] = &fakeListener{holderChangedFn: func(context.Context, string, credential.Holder) {
				holder, _ := holdCaseReadHolder(t, tm, holdCaseHolder)
				seen[i] = append(seen[i], holder.Sequence)
			}}
			opts = append(opts, withListener(listeners[i]))
		}
		tm, ctx := newHoldCaseManager(t, e, opts...)
		useSeed(t, tm, holdCaseCredential("c1", "static", credential.FormValue, 1))
		uses := map[string]credential.Use{"a": {Credential: "c1"}}
		holdCaseHold(t, tm, ctx, holdCaseHolder, credential.HoldOptions{}, uses)
		holdCaseHold(t, tm, ctx, holdCaseHolder, credential.HoldOptions{}, uses)

		wantCall := fakeHolderChange{Tenant: holdCaseTenant, Holder: holdCaseHolder}
		for i, l := range listeners {
			if got := l.holderChangedCalls.all(); !reflect.DeepEqual(got, []fakeHolderChange{wantCall, wantCall}) {
				t.Errorf("listener %d calls = %+v, want %+v twice", i, got, wantCall)
			}
			if !reflect.DeepEqual(seen[i], []int64{1, 2}) {
				t.Errorf("listener %d read sequences %v, want the committed 1 then 2", i, seen[i])
			}
		}
	})
}
