package manager

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/tenant"
)

// releaseCaseState is every row of the tables Release reads or writes.
type releaseCaseState struct {
	credentials []credentialRow
	holders     []holderRow
	uses        []useRow
	revocations []revocationRow
}

// releaseCaseReadState reads every row of the credential, holder, use and
// revocation tables, each in a stable order.
func releaseCaseReadState(t *testing.T, tm *testManager) releaseCaseState {
	t.Helper()
	var s releaseCaseState
	session := tm.m.db.WithContext(tm.seeded(t))
	if err := session.Order("tenant_id, id").Find(&s.credentials).Error; err != nil {
		t.Fatalf("reading the credentials: %v", err)
	}
	if err := session.Order("tenant_id, kind, id").Find(&s.holders).Error; err != nil {
		t.Fatalf("reading the holders: %v", err)
	}
	if err := session.Order("tenant_id, holder_kind, holder_id, alias").Find(&s.uses).Error; err != nil {
		t.Fatalf("reading the uses: %v", err)
	}
	s.revocations = holdCaseReadRevocations(t, tm)
	return s
}

// releaseCaseRelease runs Release and fails the case on an error.
func releaseCaseRelease(t *testing.T, tm *testManager, ctx context.Context, h credential.Holder) {
	t.Helper()
	if err := tm.m.Release(ctx, h); err != nil {
		t.Fatalf("Release(%s/%s) = %v, want nil", h.Kind, h.ID, err)
	}
}

// releaseCaseGone fails the case unless h has neither a holder row nor a use
// row left.
func releaseCaseGone(t *testing.T, tm *testManager, h credential.Holder) {
	t.Helper()
	if got, ok := holdCaseReadHolder(t, tm, h); ok {
		t.Errorf("holder row of %s/%s after Release = %+v, want none", h.Kind, h.ID, got)
	}
	if got := holdCaseReadUses(t, tm, h); len(got) != 0 {
		t.Errorf("use rows of %s/%s after Release = %+v, want none", h.Kind, h.ID, got)
	}
}

// TestReleaseUnknownHolderIsNil checks that releasing a holder without a row
// answers nil, writes nothing and revokes nothing, and that a context without
// a tenant answers ErrNotFound.
func TestReleaseUnknownHolderIsNil(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx := newHoldCaseManager(t, e)
		useSeed(t, tm,
			holdCaseCredential("c1", "per-holder", credential.FormValue, 1),
			holdCaseHolderRow(holdCaseOther, 3, ""),
			holdCaseHeldUse(t, tm, holdCaseOther, "a", "c1", nil),
			holdCaseRevocation("r1", holdCaseHolder, "a", "c1"),
		)
		before := releaseCaseReadState(t, tm)
		releaseCaseRelease(t, tm, ctx, holdCaseHolder)
		releaseCaseRelease(t, tm, ctx, holdCaseHolder)
		if got := releaseCaseReadState(t, tm); !reflect.DeepEqual(got, before) {
			t.Errorf("rows after releasing an unknown holder = %+v, want %+v", got, before)
		}
		if n := tm.revoker.revokeMarkedCalls.count(); n != 0 {
			t.Errorf("revokeMarked called %d times for an unknown holder, want none", n)
		}
		if err := tm.m.Release(t.Context(), holdCaseOther); !errors.Is(err, credential.ErrNotFound) {
			t.Errorf("Release without a tenant = %v, want ErrNotFound", err)
		}
	})
}

// TestReleaseDeletedTenantIsNil checks that Release in a deleted tenant answers
// nil and leaves the holder's rows where they are, revoking nothing, while
// Release in a disabled tenant goes ahead.
func TestReleaseDeletedTenantIsNil(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx := newHoldCaseManager(t, e)
		roster := tm.database.roster
		useSeed(t, tm,
			holdCaseCredential("c1", "per-holder", credential.FormValue, 1),
			holdCaseHolderRow(holdCaseHolder, 1, ""),
			holdCaseHeldUse(t, tm, holdCaseHolder, "a", "c1", nil),
			holdCaseHolderRow(holdCaseOther, 1, ""),
			holdCaseHeldUse(t, tm, holdCaseOther, "a", "c1", nil),
		)
		if err := roster.SetStatus(t.Context(), holdCaseTenant, tenant.StatusDisabled); err != nil {
			t.Fatalf("disabling the tenant: %v", err)
		}
		releaseCaseRelease(t, tm, ctx, holdCaseHolder)
		releaseCaseGone(t, tm, holdCaseHolder)
		holdCaseRevokedHolder(t, tm, holdCaseHolder)

		if err := roster.Delete(t.Context(), holdCaseTenant); err != nil {
			t.Fatalf("deleting the tenant: %v", err)
		}
		before := releaseCaseReadState(t, tm)
		releaseCaseRelease(t, tm, ctx, holdCaseOther)
		if got := releaseCaseReadState(t, tm); !reflect.DeepEqual(got, before) {
			t.Errorf("rows after Release in a deleted tenant = %+v, want %+v", got, before)
		}
		holdCaseRevokedHolder(t, tm, holdCaseHolder)
	})
}

// TestReleaseDeletesRowsAndMarksRevocations checks that Release deletes the
// holder row and its use rows, moves each value issued to the holder into the
// revocations table with the original's state, marks the rows the table
// already kept for the holder to revoke, leaves other holders' rows alone and
// then calls the revoker once for the holder.
func TestReleaseDeletesRowsAndMarksRevocations(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx := newHoldCaseManager(t, e)
		useA := holdCaseHeldUse(t, tm, holdCaseHolder, "a", "c1", map[string]string{"scope": "read"})
		useB := holdCaseHeldUse(t, tm, holdCaseHolder, "b", "c2", nil)
		useB.Value = `{"token":"YmVl"}`
		kept := holdCaseRevocation("r1", holdCaseHolder, "a", "c1")
		otherAlias := holdCaseRevocation("r2", holdCaseHolder, "z", "c2")
		otherHolder := holdCaseRevocation("r3", holdCaseOther, "a", "c1")
		otherUse := holdCaseHeldUse(t, tm, holdCaseOther, "a", "c1", nil)
		useSeed(t, tm,
			holdCaseCredential("c1", "per-holder", credential.FormValue, 1),
			holdCaseCredential("c2", "per-holder", credential.FormValue, 2),
			holdCaseHolderRow(holdCaseHolder, 4, "alice"),
			useA, useB,
			holdCaseHolderRow(holdCaseOther, 2, ""),
			otherUse,
			kept, otherAlias, otherHolder,
		)
		otherBefore, _ := holdCaseReadHolder(t, tm, holdCaseOther)
		otherUsesBefore := holdCaseReadUses(t, tm, holdCaseOther)

		releaseCaseRelease(t, tm, ctx, holdCaseHolder)

		releaseCaseGone(t, tm, holdCaseHolder)
		if got, _ := holdCaseReadHolder(t, tm, holdCaseOther); !reflect.DeepEqual(got, otherBefore) {
			t.Errorf("holder row of another holder = %+v, want %+v", got, otherBefore)
		}
		if got := holdCaseReadUses(t, tm, holdCaseOther); !reflect.DeepEqual(got, otherUsesBefore) {
			t.Errorf("use rows of another holder = %+v, want %+v", got, otherUsesBefore)
		}
		otherHolderRow := *otherHolder
		otherHolderRow.ID = ""
		holdCaseWantRevocations(t, tm, []revocationRow{
			holdCaseMarked(kept),
			holdCaseWithdrawn(useA),
			holdCaseWithdrawn(useB),
			holdCaseMarked(otherAlias),
			otherHolderRow,
		})
		holdCaseRevokedHolder(t, tm, holdCaseHolder)
	})
}

// TestReleaseSkipsSharedValueAndEmptyUses checks that a use whose value is
// shared by the credential and a use that holds no value yet put nothing into
// the revocations table, and that the shared value stays on the credential.
func TestReleaseSkipsSharedValueAndEmptyUses(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx := newHoldCaseManager(t, e)
		shared := holdCaseCredential("c1", "shared", credential.FormValue, 1)
		shared.Value = `{"token":"c2hhcmVk"}`
		shared.ValueIssuedAt, shared.ValueExpiresAt = new(tablesNow-1000), new(tablesNow+60000)
		useSeed(t, tm,
			shared,
			holdCaseCredential("c2", "per-holder", credential.FormValue, 1),
			holdCaseHolderRow(holdCaseHolder, 1, ""),
			useUseRow(holdCaseTenant, holdCaseHolder, "a", "c1"),
			useUseRow(holdCaseTenant, holdCaseHolder, "b", "c2"),
		)
		credentialsBefore := releaseCaseReadState(t, tm).credentials

		releaseCaseRelease(t, tm, ctx, holdCaseHolder)

		releaseCaseGone(t, tm, holdCaseHolder)
		holdCaseWantRevocations(t, tm, nil)
		if got := releaseCaseReadState(t, tm).credentials; !reflect.DeepEqual(got, credentialsBefore) {
			t.Errorf("credential rows after Release = %+v, want %+v", got, credentialsBefore)
		}
		holdCaseRevokedHolder(t, tm, holdCaseHolder)
	})
}

// TestReleaseClearsLeasesKeepsCredential checks that Release clears the lease
// of each use row before it deletes them, so that a renewal in flight cannot
// commit onto them, and leaves the credential row, its lease and its value as
// they were.
func TestReleaseClearsLeasesKeepsCredential(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx := newHoldCaseManager(t, e)
		cred := holdCaseCredential("c1", "per-holder", credential.FormValue, 1)
		cred.Value = `{"token":"b3JpZ2luYWw="}`
		cred.LeaseHolder, cred.LeaseUntil = "lease-credential", new(tablesNow+30000)
		useSeed(t, tm,
			cred,
			holdCaseHolderRow(holdCaseHolder, 1, ""),
			holdCaseHeldUse(t, tm, holdCaseHolder, "a", "c1", nil),
			holdCaseHeldUse(t, tm, holdCaseHolder, "b", "c1", map[string]string{"scope": "write"}),
		)
		credentialsBefore := releaseCaseReadState(t, tm).credentials
		var leases []string
		holdCaseOnStatement(t, tm, "DELETE FROM "+usesTable, func(tx *gorm.DB) error {
			var rows []useRow
			err := tx.Where("tenant_id = ? AND holder_kind = ? AND holder_id = ?",
				holdCaseTenant, holdCaseHolder.Kind, holdCaseHolder.ID).Order("alias").Find(&rows).Error
			for _, r := range rows {
				leases = append(leases, fmt.Sprintf("%s:%q:%v", r.Alias, r.LeaseHolder, r.LeaseUntil))
			}
			return err
		})

		releaseCaseRelease(t, tm, ctx, holdCaseHolder)

		if want := []string{`a:"":<nil>`, `b:"":<nil>`}; !reflect.DeepEqual(leases, want) {
			t.Errorf("leases of the use rows just before their deletion = %v, want %v", leases, want)
		}
		releaseCaseGone(t, tm, holdCaseHolder)
		if got := releaseCaseReadState(t, tm).credentials; !reflect.DeepEqual(got, credentialsBefore) {
			t.Errorf("credential rows after Release = %+v, want %+v", got, credentialsBefore)
		}
	})
}

// TestReleaseIgnoresRevokerError checks that a failing revoker does not change
// what Release answers or what it committed, and that the warning it logs
// carries no value.
func TestReleaseIgnoresRevokerError(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx := newHoldCaseManager(t, e)
		logs := changesLogs(tm)
		tm.revoker.revokeMarkedFn = func(context.Context, string, revokeSelector) error {
			return errors.New("the third party is down")
		}
		use := holdCaseHeldUse(t, tm, holdCaseHolder, "a", "c1", map[string]string{"scope": "secret-scope"})
		useSeed(t, tm,
			holdCaseCredential("c1", "per-holder", credential.FormValue, 1),
			holdCaseHolderRow(holdCaseHolder, 1, ""),
			use,
		)

		releaseCaseRelease(t, tm, ctx, holdCaseHolder)

		holdCaseRevokedHolder(t, tm, holdCaseHolder)
		releaseCaseGone(t, tm, holdCaseHolder)
		holdCaseWantRevocations(t, tm, []revocationRow{holdCaseWithdrawn(use)})
		text := logs.String()
		if !strings.Contains(text, "level=WARN") || strings.Contains(text, "level=ERROR") {
			t.Errorf("logs = %q, want one warning and no error", text)
		}
		if strings.Contains(text, "secret-scope") || strings.Contains(text, "dmFsdWU") || strings.Contains(text, "cm9vdA") {
			t.Errorf("logs = %q, carry the content of params, of a value or of the original", text)
		}
	})
}

// TestReleaseRollbackChangesNothing checks that a Release whose transaction
// does not commit leaves every row as it was and revokes nothing: the caller
// gives up right after the holder row's deletion, so the commit fails.
func TestReleaseRollbackChangesNothing(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx := newHoldCaseManager(t, e)
		useSeed(t, tm,
			holdCaseCredential("c1", "per-holder", credential.FormValue, 1),
			holdCaseHolderRow(holdCaseHolder, 2, ""),
			holdCaseHeldUse(t, tm, holdCaseHolder, "a", "c1", nil),
			holdCaseRevocation("r1", holdCaseHolder, "b", "c1"),
		)
		before := releaseCaseReadState(t, tm)
		caller, giveUp := context.WithCancel(ctx)
		defer giveUp()
		err := tm.m.db.Callback().Raw().After("gorm:raw").Register("test:release-give-up-after-delete", func(tx *gorm.DB) {
			if strings.Contains(tx.Statement.SQL.String(), "DELETE FROM "+holdersTable) {
				giveUp()
			}
		})
		if err != nil {
			t.Fatalf("registering the raw callback: %v", err)
		}

		if err := tm.m.Release(caller, holdCaseHolder); err == nil {
			t.Fatal("Release whose caller gave up before the commit = nil, want an error")
		}
		if got := releaseCaseReadState(t, tm); !reflect.DeepEqual(got, before) {
			t.Errorf("rows after the rollback = %+v, want %+v", got, before)
		}
		if n := tm.revoker.revokeMarkedCalls.count(); n != 0 {
			t.Errorf("revokeMarked called %d times after a rollback, want none", n)
		}
	})
}

// releaseConcurrentRounds is how many times each side of
// TestReleaseConcurrentWithHold runs.
const releaseConcurrentRounds = 10

// TestReleaseConcurrentWithHold checks that Releases and Holds of the same
// holders, run again and again at once, all succeed without a deadlock and
// leave no use row without its holder row and no revocation row unmarked.
func TestReleaseConcurrentWithHold(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx := newHoldCaseManager(t, e)
		bounded, cancel := context.WithTimeout(ctx, coretest.Scale(30*time.Second))
		defer cancel()
		holders := []credential.Holder{holdCaseHolder, holdCaseOther}
		useSeed(t, tm,
			holdCaseCredential("c1", "per-holder", credential.FormValue, 1),
			holdCaseCredential("c2", "per-holder", credential.FormValue, 1),
		)
		for i, h := range holders {
			useSeed(t, tm,
				holdCaseHolderRow(h, 1, ""),
				holdCaseHeldUse(t, tm, h, "x", "c1", nil),
				holdCaseHeldUse(t, tm, h, "y", "c2", nil),
				holdCaseRevocation(fmt.Sprintf("r%d", i), h, "x", "c1"),
			)
		}
		sets := [2]map[string]credential.Use{
			{"x": {Credential: "c1"}, "y": {Credential: "c2"}},
			{"x": {Credential: "c2"}, "y": {Credential: "c1"}},
		}
		errs := make([]error, 2*len(holders))
		concurrently(len(errs), func(i int) {
			h := holders[i%len(holders)]
			for round := range releaseConcurrentRounds {
				var err error
				if i < len(holders) {
					err = tm.m.Hold(bounded, h, credential.HoldOptions{}, sets[(i+round)%len(sets)])
				} else {
					err = tm.m.Release(bounded, h)
				}
				if err != nil {
					errs[i] = fmt.Errorf("round %d: %w", round, err)
					return
				}
			}
		})
		for i, err := range errs {
			if err != nil {
				t.Errorf("caller %d: %v", i, err)
			}
		}
		for _, h := range holders {
			if _, ok := holdCaseReadHolder(t, tm, h); !ok {
				if uses := holdCaseReadUses(t, tm, h); len(uses) != 0 {
					t.Errorf("use rows of %s without a holder row = %+v, want none", h.ID, uses)
				}
			}
		}
		for _, rev := range holdCaseReadRevocations(t, tm) {
			if !rev.MustRevoke {
				t.Errorf("revocation row %+v is not marked to revoke", rev)
			}
		}
	})
}
