package manager

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/tenant"
)

// markerSeed inserts a credential owned by owner, empty for a tenant-level
// one, after edit changed the row.
func markerSeed(t *testing.T, tm *testManager, tenantID, id, owner string, edit func(*credentialRow)) {
	t.Helper()
	row := tablesBareCredentialRow(tenant.ID(tenantID), id, owner, id)
	if edit != nil {
		edit(&row)
	}
	tablesMustCreate(t, tm.database, "credential "+tenantID+"/"+id, &row)
}

// markerSeedUse inserts a use of the credential by the holder under alias.
func markerSeedUse(t *testing.T, tm *testManager, tenantID, credentialID, holderKind, holderID, alias string) {
	t.Helper()
	row := tablesUseRow(t)
	row.TenantID = tenant.ID(tenantID)
	row.HolderKind, row.HolderID, row.Alias, row.CredentialID = holderKind, holderID, alias, credentialID
	tablesMustCreate(t, tm.database, "use "+tenantID+"/"+holderKind+"/"+holderID+"/"+alias, &row)
}

// markerSet lists "tenant/id", ordered, of the credentials whose boolean
// column is true.
func markerSet(t *testing.T, tm *testManager, column string) []string {
	t.Helper()
	var rows []struct{ TenantID, ID string }
	err := tm.database.session(t).Model(&credentialRow{}).Select("tenant_id, id").Where(column+" = ?", true).
		Order("tenant_id").Order("id").Scan(&rows).Error
	if err != nil {
		t.Fatalf("reading the credentials with %s set: %v", column, err)
	}
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.TenantID+"/"+r.ID)
	}
	return out
}

func markerCheck(t *testing.T, tm *testManager, column string, want ...string) {
	t.Helper()
	if got := markerSet(t, tm, column); !slices.Equal(got, want) {
		t.Errorf("the credentials with %s set are %v, want %v", column, got, want)
	}
}

func markerDisabled(row *credentialRow)  { row.AccountDisabled = true }
func markerSuspended(row *credentialRow) { row.MembershipSuspended = true }

// TestAccountDisabledMarksUserCredentialsInEveryTenant checks that disabling an
// account sets account_disabled on the user-level credentials the account owns
// in every tenant, its personal one included, and on nobody else's.
func TestAccountDisabledMarksUserCredentialsInEveryTenant(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm := newTestManager(t, e)
		for _, id := range []string{memberOrgA, memberOrgB, memberPersonal} {
			memberRegister(t, tm, id, id, tenant.StatusActive)
		}
		markerSeed(t, tm, memberOrgA, "a1", string(memberAlice), nil)
		markerSeed(t, tm, memberOrgA, "a2", string(memberAlice), nil)
		markerSeed(t, tm, memberOrgA, "a3", string(memberBob), nil)
		markerSeed(t, tm, memberOrgA, "a4", "", nil)
		markerSeed(t, tm, memberOrgB, "b1", string(memberAlice), nil)
		markerSeed(t, tm, memberPersonal, "p1", string(memberAlice), nil)

		if err := tm.m.AccountDisabled(t.Context(), memberAlice); err != nil {
			t.Fatalf("AccountDisabled = %v, want nil", err)
		}
		markerCheck(t, tm, "account_disabled", "org-a/a1", "org-a/a2", "org-b/b1", memberPersonal+"/p1")
		markerCheck(t, tm, "membership_suspended")
	})
}

// TestAccountEnabledClearsTheMarker checks that enabling an account clears
// account_disabled on its user-level credentials in every tenant and leaves
// every other row and the other marker as they were.
func TestAccountEnabledClearsTheMarker(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm := newTestManager(t, e)
		memberRegister(t, tm, memberOrgA, memberOrgA, tenant.StatusActive)
		memberRegister(t, tm, memberOrgB, memberOrgB, tenant.StatusActive)
		both := func(row *credentialRow) { markerDisabled(row); markerSuspended(row) }
		markerSeed(t, tm, memberOrgA, "a1", string(memberAlice), both)
		markerSeed(t, tm, memberOrgA, "a2", string(memberBob), markerDisabled)
		markerSeed(t, tm, memberOrgA, "a3", "", markerDisabled)
		markerSeed(t, tm, memberOrgB, "b1", string(memberAlice), markerDisabled)

		if err := tm.m.AccountEnabled(t.Context(), memberAlice); err != nil {
			t.Fatalf("AccountEnabled = %v, want nil", err)
		}
		markerCheck(t, tm, "account_disabled", "org-a/a2", "org-a/a3")
		markerCheck(t, tm, "membership_suspended", "org-a/a1")
	})
}

// TestMarkerChangeBumpsEachAffectedHolderOnce checks that a change advances
// the sequence of every holder that uses a changed credential, once per
// tenant, with a holder that uses several of them or under several aliases
// listed once, and of no other holder.
func TestMarkerChangeBumpsEachAffectedHolderOnce(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm := newTestManager(t, e)
		memberRegister(t, tm, memberOrgA, memberOrgA, tenant.StatusActive)
		memberRegister(t, tm, memberOrgB, memberOrgB, tenant.StatusActive)
		markerSeed(t, tm, memberOrgA, "a1", string(memberAlice), nil)
		markerSeed(t, tm, memberOrgA, "a2", string(memberAlice), nil)
		markerSeed(t, tm, memberOrgA, "a3", string(memberBob), nil)
		markerSeed(t, tm, memberOrgB, "b1", string(memberAlice), nil)
		markerSeedUse(t, tm, memberOrgA, "a1", "sandbox", "s2", "token")
		markerSeedUse(t, tm, memberOrgA, "a1", "sandbox", "s1", "token")
		markerSeedUse(t, tm, memberOrgA, "a2", "sandbox", "s1", "other")
		markerSeedUse(t, tm, memberOrgA, "a1", "sandbox", "s1", "again")
		markerSeedUse(t, tm, memberOrgA, "a3", "task", "t1", "token")
		markerSeedUse(t, tm, memberOrgB, "b1", "task", "t2", "token")

		if err := tm.m.AccountDisabled(t.Context(), memberAlice); err != nil {
			t.Fatalf("AccountDisabled = %v, want nil", err)
		}
		want := []fakeBumpCall{
			{Tenant: memberOrgA, Holders: []credential.Holder{{Kind: "sandbox", ID: "s1"}, {Kind: "sandbox", ID: "s2"}}},
			{Tenant: memberOrgB, Holders: []credential.Holder{{Kind: "task", ID: "t2"}}},
		}
		if got := tm.changes.bumpCalls.all(); !reflect.DeepEqual(got, want) {
			t.Errorf("bump was called with %v, want %v", got, want)
		}
	})
}

// TestMarkerUnchangedDoesNotBump checks that a call that changes no row
// neither bumps nor reports a change, and that a repeated call after a change
// does not bump again.
func TestMarkerUnchangedDoesNotBump(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm := newTestManager(t, e)
		memberRegister(t, tm, memberOrgA, memberOrgA, tenant.StatusActive)
		markerSeed(t, tm, memberOrgA, "a1", string(memberAlice), markerDisabled)
		markerSeed(t, tm, memberOrgA, "a2", string(memberAlice), nil)
		markerSeedUse(t, tm, memberOrgA, "a1", "sandbox", "s1", "token")
		markerSeedUse(t, tm, memberOrgA, "a2", "sandbox", "s2", "token")

		// a1 is already marked, so only a2's holder is bumped.
		if err := tm.m.AccountDisabled(t.Context(), memberAlice); err != nil {
			t.Fatalf("AccountDisabled = %v, want nil", err)
		}
		want := []fakeBumpCall{{Tenant: memberOrgA, Holders: []credential.Holder{{Kind: "sandbox", ID: "s2"}}}}
		if got := tm.changes.bumpCalls.all(); !reflect.DeepEqual(got, want) {
			t.Fatalf("bump was called with %v after the first call, want %v", got, want)
		}

		if err := tm.m.AccountDisabled(t.Context(), memberAlice); err != nil {
			t.Fatalf("the repeated AccountDisabled = %v, want nil", err)
		}
		if n := tm.changes.bumpCalls.count(); n != 1 {
			t.Errorf("bump was called %d times after the repeated call, want 1", n)
		}
		changed, err := tm.m.memberMark(t.Context(), memberOrgA, memberAlice, memberMarks{accountDisabled: new(true)})
		if err != nil || changed {
			t.Errorf("memberMark of a set marker = %v, %v, want false, nil", changed, err)
		}
		changed, err = tm.m.memberMark(t.Context(), memberOrgA, memberAlice, memberMarks{})
		if err != nil || changed {
			t.Errorf("memberMark of no marker = %v, %v, want false, nil", changed, err)
		}

		// Enabling an account whose credentials carry no marker is no change.
		if err := tm.m.AccountEnabled(t.Context(), memberBob); err != nil {
			t.Fatalf("AccountEnabled of an account without credentials = %v, want nil", err)
		}
		if n := tm.changes.bumpCalls.count(); n != 1 {
			t.Errorf("bump was called %d times in the end, want 1", n)
		}
		markerCheck(t, tm, "account_disabled", "org-a/a1", "org-a/a2")
	})
}

// TestMarkerSkipsDeletedTenantAndEntersDisabledTenant checks that a tenant the
// table holds as deleted, or does not hold, keeps its credentials as they are,
// that a disabled tenant is marked, and that a roster read that fails marks
// nothing in that tenant and answers the error.
func TestMarkerSkipsDeletedTenantAndEntersDisabledTenant(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		t.Run("statuses", func(t *testing.T) {
			tm := newTestManager(t, e)
			memberRegister(t, tm, memberOrgA, memberOrgA, tenant.StatusDeleted)
			memberRegister(t, tm, memberOrgB, memberOrgB, tenant.StatusDisabled)
			memberRegister(t, tm, memberOrgC, memberOrgC, tenant.StatusActive)
			for _, id := range []string{memberOrgA, memberOrgB, memberOrgC, "org-unknown"} {
				markerSeed(t, tm, id, "c1", string(memberAlice), nil)
				markerSeedUse(t, tm, id, "c1", "sandbox", "s-"+id, "token")
			}

			if err := tm.m.AccountDisabled(t.Context(), memberAlice); err != nil {
				t.Fatalf("AccountDisabled = %v, want nil", err)
			}
			markerCheck(t, tm, "account_disabled", "org-b/c1", "org-c/c1")
			bumped := []string{}
			for _, call := range tm.changes.bumpCalls.all() {
				bumped = append(bumped, call.Tenant)
			}
			if !slices.Equal(bumped, []string{memberOrgB, memberOrgC}) {
				t.Errorf("bump was called for tenants %v, want [%s %s]", bumped, memberOrgB, memberOrgC)
			}
		})
		t.Run("unreadable", func(t *testing.T) {
			tm := newTestManager(t, e)
			memberRegister(t, tm, memberOrgA, memberOrgA, tenant.StatusActive)
			memberRegister(t, tm, memberOrgB, memberOrgB, tenant.StatusActive)
			markerSeed(t, tm, memberOrgA, "a1", string(memberAlice), nil)
			markerSeed(t, tm, memberOrgB, "b1", string(memberAlice), nil)
			readFailure := errors.New("the tenant table cannot be read")
			inner := tm.m.txCatalog
			tm.m.txCatalog = &memberFakeTxCatalog{
				TxCatalog: inner,
				getTxFn: func(ctx context.Context, tx *gorm.DB, id tenant.ID) (tenant.Tenant, bool, error) {
					if id == memberOrgA {
						return tenant.Tenant{}, false, readFailure
					}
					return inner.GetTx(ctx, tx, id)
				},
			}

			if err := tm.m.AccountDisabled(t.Context(), memberAlice); !errors.Is(err, readFailure) {
				t.Fatalf("AccountDisabled = %v, want it to carry %v", err, readFailure)
			}
			markerCheck(t, tm, "account_disabled", "org-b/b1")
		})
	})
}

// TestMarkerLeavesTenantLevelCredentialsAlone checks that setting both markers
// changes only the credentials the user owns: not a tenant-level one, not
// another user's, and not the holders that use those.
func TestMarkerLeavesTenantLevelCredentialsAlone(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm := newTestManager(t, e)
		memberRegister(t, tm, memberOrgA, memberOrgA, tenant.StatusActive)
		markerSeed(t, tm, memberOrgA, "a1", string(memberAlice), nil)
		markerSeed(t, tm, memberOrgA, "a2", "", nil)
		markerSeed(t, tm, memberOrgA, "a3", string(memberBob), nil)
		markerSeedUse(t, tm, memberOrgA, "a1", "sandbox", "s1", "token")
		markerSeedUse(t, tm, memberOrgA, "a2", "sandbox", "s2", "token")
		markerSeedUse(t, tm, memberOrgA, "a3", "sandbox", "s3", "token")

		changed, err := tm.m.memberMark(t.Context(), memberOrgA, memberAlice,
			memberMarks{accountDisabled: new(true), membershipSuspended: new(true)})
		if err != nil || !changed {
			t.Fatalf("memberMark = %v, %v, want true, nil", changed, err)
		}
		markerCheck(t, tm, "account_disabled", "org-a/a1")
		markerCheck(t, tm, "membership_suspended", "org-a/a1")
		want := []fakeBumpCall{{Tenant: memberOrgA, Holders: []credential.Holder{{Kind: "sandbox", ID: "s1"}}}}
		if got := tm.changes.bumpCalls.all(); !reflect.DeepEqual(got, want) {
			t.Errorf("bump was called with %v, want %v", got, want)
		}
		if err := tm.m.AccountEnabled(t.Context(), "nobody"); err != nil {
			t.Errorf("AccountEnabled of an account without credentials = %v, want nil", err)
		}
	})
}

// TestSuspendedMarkerIsPerTenant checks that membership_suspended is written
// only in the tenant it is given, may be set and cleared on its own or with
// account_disabled, and reports whether a row changed.
func TestSuspendedMarkerIsPerTenant(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm := newTestManager(t, e)
		memberRegister(t, tm, memberOrgA, memberOrgA, tenant.StatusActive)
		memberRegister(t, tm, memberOrgB, memberOrgB, tenant.StatusActive)
		markerSeed(t, tm, memberOrgA, "a1", string(memberAlice), markerDisabled)
		markerSeed(t, tm, memberOrgB, "b1", string(memberAlice), nil)
		mark := func(tenantID string, marks memberMarks, want bool) {
			t.Helper()
			changed, err := tm.m.memberMark(t.Context(), tenantID, memberAlice, marks)
			if err != nil || changed != want {
				t.Fatalf("memberMark(%s) = %v, %v, want %v, nil", tenantID, changed, err, want)
			}
		}

		mark(memberOrgA, memberMarks{membershipSuspended: new(true)}, true)
		markerCheck(t, tm, "membership_suspended", "org-a/a1")
		markerCheck(t, tm, "account_disabled", "org-a/a1")
		mark(memberOrgA, memberMarks{membershipSuspended: new(true)}, false)

		// Only the marker that differs changes, and both are written together.
		mark(memberOrgA, memberMarks{accountDisabled: new(false), membershipSuspended: new(true)}, true)
		markerCheck(t, tm, "account_disabled")
		markerCheck(t, tm, "membership_suspended", "org-a/a1")

		mark(memberOrgB, memberMarks{accountDisabled: new(true), membershipSuspended: new(true)}, true)
		markerCheck(t, tm, "membership_suspended", "org-a/a1", "org-b/b1")
		mark(memberOrgA, memberMarks{membershipSuspended: new(false)}, true)
		markerCheck(t, tm, "membership_suspended", "org-b/b1")
		markerCheck(t, tm, "account_disabled", "org-b/b1")
	})
}

// TestMarkersSurfaceAsUnavailableReasons checks that credentials marked by the
// hooks and by memberMark read as unavailable for the reason the design
// orders: account-disabled before membership-suspended, and available once
// both are cleared.
func TestMarkersSurfaceAsUnavailableReasons(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm := newTestManager(t, e, withKinds(renewerResource("static", newSharedRenewer())))
		memberRegister(t, tm, memberOrgA, memberOrgA, tenant.StatusActive)
		markerSeed(t, tm, memberOrgA, "a1", string(memberAlice), nil)
		reason := func() credential.Unavailable {
			t.Helper()
			var row credentialRow
			err := tm.database.session(t).Where("tenant_id = ? AND id = ?", memberOrgA, "a1").Take(&row).Error
			if err != nil {
				t.Fatalf("reading the credential: %v", err)
			}
			return tm.m.kinds.unavailable(t.Context(), row)
		}
		check := func(step string, want credential.Unavailable) {
			t.Helper()
			if got := reason(); got != want {
				t.Errorf("%s: unavailable = %q, want %q", step, got, want)
			}
		}

		check("unmarked", "")
		if _, err := tm.m.memberMark(t.Context(), memberOrgA, memberAlice, memberMarks{membershipSuspended: new(true)}); err != nil {
			t.Fatalf("suspending: %v", err)
		}
		check("suspended", credential.UnavailableMembershipSuspended)
		if err := tm.m.AccountDisabled(t.Context(), memberAlice); err != nil {
			t.Fatalf("AccountDisabled = %v, want nil", err)
		}
		check("suspended and disabled", credential.UnavailableAccountDisabled)
		if err := tm.m.AccountEnabled(t.Context(), memberAlice); err != nil {
			t.Fatalf("AccountEnabled = %v, want nil", err)
		}
		check("suspended and enabled", credential.UnavailableMembershipSuspended)
		if _, err := tm.m.memberMark(t.Context(), memberOrgA, memberAlice, memberMarks{membershipSuspended: new(false)}); err != nil {
			t.Fatalf("resuming: %v", err)
		}
		check("resumed", "")
	})
}

// markerAwaitLockWait returns once a session of the test's database waits for
// a lock, and fails the case when done delivers first or the wait outlasts its
// budget.
func markerAwaitLockWait(t *testing.T, tm *testManager, done <-chan error) {
	t.Helper()
	budget := coretest.Scale(10 * time.Second)
	deadline := time.Now().Add(budget)
	for {
		select {
		case err := <-done:
			t.Fatalf("the marking finished (%v) without waiting for the credential's row lock", err)
		default:
		}
		var waiting int64
		err := tm.database.session(t).Raw(
			"SELECT COUNT(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'",
		).Scan(&waiting).Error
		if err != nil {
			t.Fatalf("reading the waiting sessions: %v", err)
		}
		if waiting > 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the marking was not seen waiting for a lock within %s", budget)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// TestMemberMarkSeesAHolderAddedWhileItWaits checks on PostgreSQL that a
// holder whose use of a credential commits while the marking waits for that
// credential's row lock is among the holders whose sequence goes up.
func TestMemberMarkSeesAHolderAddedWhileItWaits(t *testing.T) {
	for _, e := range engines {
		// SQLite has a single writer, so no transaction interleaves with the marking.
		if e.name != "postgres" {
			continue
		}
		t.Run(e.name, func(t *testing.T) {
			tm := newTestManager(t, e)
			memberRegister(t, tm, memberOrgA, memberOrgA, tenant.StatusActive)
			markerSeed(t, tm, memberOrgA, "a1", string(memberAlice), nil)
			markerSeedUse(t, tm, memberOrgA, "a1", "sandbox", "s1", "token")

			holding := tm.database.session(t).Begin()
			if holding.Error != nil {
				t.Fatalf("beginning the holding transaction: %v", holding.Error)
			}
			t.Cleanup(func() { _ = holding.Rollback() })
			var locked []string
			err := holding.Raw("SELECT id FROM "+credentialsTable+" WHERE tenant_id = ? AND id = ? FOR UPDATE",
				memberOrgA, "a1").Scan(&locked).Error
			if err != nil || len(locked) != 1 {
				t.Fatalf("locking the credential = %v, %v, want [a1], nil", locked, err)
			}
			use := tablesUseRow(t)
			use.TenantID = tenant.ID(memberOrgA)
			use.HolderKind, use.HolderID, use.Alias, use.CredentialID = "sandbox", "s2", "token", "a1"
			if err := holding.Create(&use).Error; err != nil {
				t.Fatalf("inserting the new use: %v", err)
			}

			done := make(chan error, 1)
			go func() { done <- tm.m.AccountDisabled(t.Context(), memberAlice) }()
			markerAwaitLockWait(t, tm, done)
			if err := holding.Commit().Error; err != nil {
				t.Fatalf("committing the holding transaction: %v", err)
			}
			select {
			case err := <-done:
				if err != nil {
					t.Fatalf("AccountDisabled = %v, want nil", err)
				}
			case <-time.After(coretest.Scale(10 * time.Second)):
				t.Fatal("AccountDisabled did not return after the holding transaction committed")
			}

			want := []fakeBumpCall{
				{Tenant: memberOrgA, Holders: []credential.Holder{{Kind: "sandbox", ID: "s1"}, {Kind: "sandbox", ID: "s2"}}},
			}
			if got := tm.changes.bumpCalls.all(); !reflect.DeepEqual(got, want) {
				t.Errorf("bump was called with %v, want %v", got, want)
			}
			markerCheck(t, tm, "account_disabled", "org-a/a1")
		})
	}
}
