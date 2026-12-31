package manager

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"strings"
	"testing"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/tenant"
)

// reconcileInstall puts an accounts double and a memberships double on tm.m
// and returns them. members maps "tenant/user" to whether that membership is
// active, and a pair it does not hold has no membership; statuses maps an
// account to its status, and an account it does not hold is not found. The
// maps are read on every call, so a case may change them between rounds.
func reconcileInstall(
	tm *testManager, members map[string]bool, statuses map[authn.AccountID]authn.AccountStatus,
) (*memberFakeAccounts, *memberFakeMemberships) {
	accounts := &memberFakeAccounts{
		getFn: func(_ context.Context, id authn.AccountID) (authn.Account, error) {
			status, ok := statuses[id]
			if !ok {
				return authn.Account{}, authn.ErrAccountNotFound
			}
			return authn.Account{ID: id, Status: status}, nil
		},
	}
	memberships := &memberFakeMemberships{
		membershipFn: func(_ context.Context, tenantID string, id authn.AccountID) (authn.Membership, bool, error) {
			active, ok := members[tenantID+"/"+string(id)]
			if !ok {
				return authn.Membership{}, false, nil
			}
			return authn.Membership{Account: id, Tenant: tenantID, Active: active}, true, nil
		},
	}
	tm.m.accounts, tm.m.memberships = accounts, memberships
	return accounts, memberships
}

func reconcileRun(t *testing.T, tm *testManager) {
	t.Helper()
	if err := tm.m.reconcileMembers(t.Context()); err != nil {
		t.Fatalf("reconcileMembers = %v, want nil", err)
	}
}

var reconcileActive = map[authn.AccountID]authn.AccountStatus{
	memberAlice: authn.StatusActive,
	memberBob:   authn.StatusActive,
}

// TestReconcilePurgesWhenMembershipIsGone checks that a round purges the
// credentials and pending sessions of a user who has no membership in the
// tenant, through the deleter in deleteHook mode, and leaves the credentials
// of members, of the tenant and of the same user elsewhere.
func TestReconcilePurgesWhenMembershipIsGone(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm := newTestManager(t, e)
		memberRegister(t, tm, memberOrgA, memberOrgA, tenant.StatusActive)
		memberRegister(t, tm, memberOrgB, memberOrgB, tenant.StatusActive)
		memberSeedCredential(t, tm, memberOrgA, "a1", string(memberAlice))
		memberSeedCredential(t, tm, memberOrgA, "a2", string(memberAlice))
		memberSeedCredential(t, tm, memberOrgA, "a3", string(memberBob))
		memberSeedCredential(t, tm, memberOrgA, "a4", "")
		memberSeedCredential(t, tm, memberOrgB, "b1", string(memberAlice))
		memberSeedSession(t, tm, memberOrgA, "s1", string(memberAlice), credential.AuthPending)
		memberSeedSession(t, tm, memberOrgA, "s2", string(memberBob), credential.AuthPending)
		reconcileInstall(tm, map[string]bool{"org-a/bob": true, "org-b/alice": true}, reconcileActive)
		memberDeleterRemovesRows(t, tm, nil)

		reconcileRun(t, tm)
		memberCheckDeletes(t, tm,
			fakeDeleteCall{Tenant: memberOrgA, ID: "a1", Mode: deleteHook},
			fakeDeleteCall{Tenant: memberOrgA, ID: "a2", Mode: deleteHook},
		)
		memberCheckLeft(t, "the credentials", memberCredentialsLeft(t, tm), "org-a/a3", "org-a/a4", "org-b/b1")
		memberCheckLeft(t, "the sessions", memberSessionsLeft(t, tm), "org-a/s2")
	})
}

// TestReconcileKeepsSuspendedMemberAndMarksIt checks that a suspended member's
// credentials are kept and get membership_suspended, which a later round
// clears once the membership is active again.
func TestReconcileKeepsSuspendedMemberAndMarksIt(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm := newTestManager(t, e)
		memberRegister(t, tm, memberOrgA, memberOrgA, tenant.StatusActive)
		markerSeed(t, tm, memberOrgA, "a1", string(memberAlice), nil)
		markerSeed(t, tm, memberOrgA, "a2", "", nil)
		markerSeedUse(t, tm, memberOrgA, "a1", "sandbox", "s1", "token")
		members := map[string]bool{"org-a/alice": false}
		_, memberships := reconcileInstall(tm, members, reconcileActive)

		reconcileRun(t, tm)
		memberCheckDeletes(t, tm)
		markerCheck(t, tm, "membership_suspended", "org-a/a1")
		markerCheck(t, tm, "account_disabled")
		want := []fakeBumpCall{{Tenant: memberOrgA, Holders: []credential.Holder{{Kind: "sandbox", ID: "s1"}}}}
		if got := tm.changes.bumpCalls.all(); !reflect.DeepEqual(got, want) {
			t.Errorf("bump was called with %v, want %v", got, want)
		}

		members["org-a/alice"] = true
		reconcileRun(t, tm)
		markerCheck(t, tm, "membership_suspended")
		if n := tm.changes.bumpCalls.count(); n != 2 {
			t.Errorf("bump was called %d times after the member resumed, want 2", n)
		}
		if n := memberships.isMemberCalls.count(); n != 0 {
			t.Errorf("IsMember was called %d times, want none", n)
		}
	})
}

// TestReconcileCorrectsStaleMarkersOnly checks that a round rewrites only the
// markers that differ from the account's status, bumps only the holders of the
// rows it changed, leaves a marker alone when the account is not found, and
// bumps nothing in a second round.
func TestReconcileCorrectsStaleMarkersOnly(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm := newTestManager(t, e)
		memberRegister(t, tm, memberOrgA, memberOrgA, tenant.StatusActive)
		markerSeed(t, tm, memberOrgA, "a1", string(memberAlice), nil)
		markerSeed(t, tm, memberOrgA, "a2", string(memberAlice), markerDisabled)
		markerSeed(t, tm, memberOrgA, "a3", string(memberBob), markerDisabled)
		markerSeed(t, tm, memberOrgA, "a4", string(memberBob), nil)
		markerSeed(t, tm, memberOrgA, "a5", "carol", markerSuspended)
		markerSeed(t, tm, memberOrgA, "a6", "", markerDisabled)
		markerSeed(t, tm, memberOrgA, "a7", "dave", markerDisabled)
		for i, id := range []string{"a1", "a2", "a3", "a4", "a5"} {
			markerSeedUse(t, tm, memberOrgA, id, "sandbox", fmt.Sprintf("s%d", i+1), "token")
		}
		statuses := map[authn.AccountID]authn.AccountStatus{
			memberAlice: authn.StatusDisabled, memberBob: authn.StatusActive, "carol": authn.StatusActive,
		}
		reconcileInstall(tm, map[string]bool{
			"org-a/alice": true, "org-a/bob": true, "org-a/carol": true, "org-a/dave": true,
		}, statuses)

		reconcileRun(t, tm)
		markerCheck(t, tm, "account_disabled", "org-a/a1", "org-a/a2", "org-a/a6", "org-a/a7")
		markerCheck(t, tm, "membership_suspended")
		want := []fakeBumpCall{
			{Tenant: memberOrgA, Holders: []credential.Holder{{Kind: "sandbox", ID: "s1"}}},
			{Tenant: memberOrgA, Holders: []credential.Holder{{Kind: "sandbox", ID: "s3"}}},
			{Tenant: memberOrgA, Holders: []credential.Holder{{Kind: "sandbox", ID: "s5"}}},
		}
		if got := tm.changes.bumpCalls.all(); !reflect.DeepEqual(got, want) {
			t.Errorf("bump was called with %v, want %v", got, want)
		}

		reconcileRun(t, tm)
		if n := tm.changes.bumpCalls.count(); n != len(want) {
			t.Errorf("bump was called %d times after the second round, want %d", n, len(want))
		}
	})
}

// TestReconcileDoesNothingWhenStateIsUnreadable checks that a pair whose
// membership or account cannot be read is neither purged nor marked, is
// logged with its identifiers only, and does not stop the other pairs.
func TestReconcileDoesNothingWhenStateIsUnreadable(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		readFailure := errors.New("the directory cannot be read")
		for _, c := range []string{"membership", "account"} {
			t.Run(c, func(t *testing.T) {
				tm := newTestManager(t, e)
				var logs bytes.Buffer
				tm.m.logger = slog.New(slog.NewTextHandler(&logs, nil))
				memberRegister(t, tm, memberOrgA, memberOrgA, tenant.StatusActive)
				markerSeed(t, tm, memberOrgA, "a1", string(memberAlice), nil)
				markerSeed(t, tm, memberOrgA, "b1", string(memberBob), nil)
				accounts, memberships := reconcileInstall(tm, map[string]bool{"org-a/alice": false},
					map[authn.AccountID]authn.AccountStatus{memberAlice: authn.StatusDisabled})
				memberDeleterRemovesRows(t, tm, nil)
				if c == "membership" {
					inner := memberships.membershipFn
					memberships.membershipFn = func(
						ctx context.Context, tenantID string, id authn.AccountID,
					) (authn.Membership, bool, error) {
						if id == memberAlice {
							return authn.Membership{}, false, readFailure
						}
						return inner(ctx, tenantID, id)
					}
				} else {
					accounts.getFn = func(context.Context, authn.AccountID) (authn.Account, error) {
						return authn.Account{}, readFailure
					}
				}

				reconcileRun(t, tm)
				memberCheckDeletes(t, tm, fakeDeleteCall{Tenant: memberOrgA, ID: "b1", Mode: deleteHook})
				memberCheckLeft(t, "the credentials", memberCredentialsLeft(t, tm), "org-a/a1")
				markerCheck(t, tm, "membership_suspended")
				markerCheck(t, tm, "account_disabled")
				out := logs.String()
				for _, want := range []string{"level=WARN", "tenant_id=org-a", "user=alice"} {
					if !strings.Contains(out, want) {
						t.Errorf("the log lacks %q: %s", want, out)
					}
				}
				if strings.Contains(out, readFailure.Error()) {
					t.Errorf("the log carries the cause of the failed read: %s", out)
				}
			})
		}
	})
}

// TestReconcileSkipsStaticSubjects checks that a credential owned by a subject
// of the static table is left alone and its state is never read.
func TestReconcileSkipsStaticSubjects(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm := newTestManager(t, e)
		memberRegister(t, tm, memberOrgA, memberOrgA, tenant.StatusActive)
		memberSeedCredential(t, tm, memberOrgA, "a1", authn.StaticPrefix+"ci")
		accounts, memberships := reconcileInstall(tm, nil, nil)

		reconcileRun(t, tm)
		memberCheckDeletes(t, tm)
		memberCheckLeft(t, "the credentials", memberCredentialsLeft(t, tm), "org-a/a1")
		if n := accounts.getCalls.count() + memberships.membershipCalls.count(); n != 0 {
			t.Errorf("the state of a static subject was read %d times, want none", n)
		}
	})
}

// TestReconcileClearsDeletedPersonalTenants checks that a round clears every
// deleted personal tenant that holds a credential or only a reclaim row:
// credentials of the user and of the tenant through the deleter in
// deletePersonal mode, the uses of those credentials, pending sessions,
// reclaim rows and their directories.
func TestReconcileClearsDeletedPersonalTenants(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm := newTestManager(t, e)
		memberRegister(t, tm, memberPersonal, "alice-home", tenant.StatusDeleted)
		memberRegister(t, tm, "personal-carol", "carol-home", tenant.StatusDeleted)
		memberSeedCredential(t, tm, memberPersonal, "p1", string(memberAlice))
		memberSeedCredential(t, tm, memberPersonal, "p2", "")
		markerSeedUse(t, tm, memberPersonal, "p1", "sandbox", "s1", "token")
		markerSeedUse(t, tm, memberPersonal, "p2", "task", "t1", "token")
		memberSeedSession(t, tm, memberPersonal, "s1", string(memberAlice), credential.AuthPending)
		memberSeedReclaim(t, tm, memberPersonal, "r1")
		memberSeedReclaim(t, tm, "personal-carol", "r2")
		reconcileInstall(tm, nil, nil)
		memberDeleterRemovesRows(t, tm, nil)

		reconcileRun(t, tm)
		memberCheckDeletes(t, tm,
			fakeDeleteCall{Tenant: memberPersonal, ID: "p1", Mode: deletePersonal},
			fakeDeleteCall{Tenant: memberPersonal, ID: "p2", Mode: deletePersonal},
		)
		wantRemoved := []fakeDirCall{{Tenant: memberPersonal, ID: "r1"}, {Tenant: "personal-carol", ID: "r2"}}
		if got := tm.dirs.removeCalls.all(); !reflect.DeepEqual(got, wantRemoved) {
			t.Errorf("the directories removed are %v, want %v", got, wantRemoved)
		}
		memberCheckLeft(t, "the credentials", memberCredentialsLeft(t, tm))
		memberCheckLeft(t, "the sessions", memberSessionsLeft(t, tm))
		memberCheckLeft(t, "the reclaim rows", memberReclaimsLeft(t, tm))
		memberCheckLeft(t, "the uses", memberUsesLeft(t, tm))
	})
}

// TestReconcileLeavesLivePersonalAndDeletedOrganizationTenants checks that a
// round touches neither a live personal tenant, a personal tenant the roster
// does not hold, nor a deleted tenant that is not personal, and that a
// personal tenant whose status cannot be read is left alone and answers the
// error.
func TestReconcileLeavesLivePersonalAndDeletedOrganizationTenants(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		setup := func(t *testing.T) *testManager {
			tm := newTestManager(t, e)
			memberRegister(t, tm, memberPersonal, "alice-home", tenant.StatusActive)
			memberRegister(t, tm, memberOrgA, memberOrgA, tenant.StatusDeleted)
			memberRegister(t, tm, "personal-bob", "bob-home", tenant.StatusDeleted)
			memberSeedCredential(t, tm, memberPersonal, "p1", string(memberAlice))
			memberSeedCredential(t, tm, memberPersonal, "p2", "")
			memberSeedReclaim(t, tm, memberPersonal, "r1")
			memberSeedCredential(t, tm, memberOrgA, "a1", string(memberAlice))
			memberSeedReclaim(t, tm, memberOrgA, "r2")
			memberSeedSession(t, tm, memberOrgA, "s1", string(memberAlice), credential.AuthPending)
			memberSeedCredential(t, tm, "personal-ghost", "g1", "ghost")
			memberSeedReclaim(t, tm, "personal-ghost", "r3")
			reconcileInstall(tm, map[string]bool{"personal-alice/alice": true}, reconcileActive)
			return tm
		}
		left := func(t *testing.T, tm *testManager) {
			t.Helper()
			memberCheckDeletes(t, tm)
			if n := tm.dirs.removeCalls.count(); n != 0 {
				t.Errorf("%d directories were removed, want none", n)
			}
			memberCheckLeft(t, "the credentials", memberCredentialsLeft(t, tm),
				"org-a/a1", "personal-alice/p1", "personal-alice/p2", "personal-ghost/g1")
			memberCheckLeft(t, "the reclaim rows", memberReclaimsLeft(t, tm),
				"org-a/r2", "personal-alice/r1", "personal-ghost/r3")
			memberCheckLeft(t, "the sessions", memberSessionsLeft(t, tm), "org-a/s1")
		}

		t.Run("untouched", func(t *testing.T) {
			tm := setup(t)
			reconcileRun(t, tm)
			left(t, tm)
		})
		t.Run("unreadable", func(t *testing.T) {
			tm := setup(t)
			memberSeedCredential(t, tm, "personal-bob", "b1", "bob")
			readFailure := errors.New("the tenant table cannot be read")
			inner := tm.m.txCatalog
			tm.m.txCatalog = &memberFakeTxCatalog{
				TxCatalog: inner,
				getTxFn: func(ctx context.Context, tx *gorm.DB, id tenant.ID) (tenant.Tenant, bool, error) {
					if id == "personal-bob" {
						return tenant.Tenant{}, false, readFailure
					}
					return inner.GetTx(ctx, tx, id)
				},
			}

			if err := tm.m.reconcileMembers(t.Context()); !errors.Is(err, readFailure) {
				t.Errorf("reconcileMembers = %v, want it to carry %v", err, readFailure)
			}
			memberCheckDeletes(t, tm)
		})
	})
}

// TestReconcileNeedsBothAccountsAndMemberships checks that a round reads and
// changes nothing while either authn.Accounts or authn.Memberships is missing,
// and acts once both are there.
func TestReconcileNeedsBothAccountsAndMemberships(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		for _, c := range []struct {
			name                          string
			withAccounts, withMemberships bool
		}{
			{"no accounts", false, true},
			{"no memberships", true, false},
			{"neither", false, false},
			{"both", true, true},
		} {
			t.Run(c.name, func(t *testing.T) {
				tm := newTestManager(t, e)
				memberRegister(t, tm, memberOrgA, memberOrgA, tenant.StatusActive)
				memberRegister(t, tm, "personal-bob", "bob-home", tenant.StatusDeleted)
				memberSeedCredential(t, tm, memberOrgA, "a1", string(memberAlice))
				memberSeedCredential(t, tm, "personal-bob", "p1", string(memberBob))
				accounts, memberships := reconcileInstall(tm, nil, nil)
				if !c.withAccounts {
					tm.m.accounts = nil
				}
				if !c.withMemberships {
					tm.m.memberships = nil
				}

				reconcileRun(t, tm)
				if !c.withAccounts || !c.withMemberships {
					memberCheckDeletes(t, tm)
					if n := accounts.getCalls.count() + memberships.membershipCalls.count(); n != 0 {
						t.Errorf("the state was read %d times, want none", n)
					}
					return
				}
				memberCheckDeletes(t, tm,
					fakeDeleteCall{Tenant: "personal-bob", ID: "p1", Mode: deletePersonal},
					fakeDeleteCall{Tenant: memberOrgA, ID: "a1", Mode: deleteHook},
				)
			})
		}
	})
}

// TestReconcilePagesThroughManyPairs checks that the walk over the pairs and
// over the personal tenants covers every one across pages, also while the
// rows it has handled are deleted, and that it stops between pages once the
// context is cancelled.
func TestReconcilePagesThroughManyPairs(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		seedPairs := func(t *testing.T) *testManager {
			tm := newTestManager(t, e)
			memberRegister(t, tm, memberOrgA, memberOrgA, tenant.StatusActive)
			memberRegister(t, tm, memberOrgB, memberOrgB, tenant.StatusActive)
			for _, id := range []string{"a-u1", "a-u2", "a-u3", "a-u4"} {
				memberSeedCredential(t, tm, memberOrgA, id, strings.TrimPrefix(id, "a-"))
			}
			for _, id := range []string{"b-u1", "b-u2", "b-u3"} {
				memberSeedCredential(t, tm, memberOrgB, id, strings.TrimPrefix(id, "b-"))
			}
			reconcileInstall(tm, map[string]bool{"org-a/u2": true, "org-b/u1": true},
				map[authn.AccountID]authn.AccountStatus{"u1": authn.StatusActive, "u2": authn.StatusActive})
			memberDeleterRemovesRows(t, tm, nil)
			return tm
		}

		t.Run("pairs", func(t *testing.T) {
			tm := seedPairs(t)
			if err := tm.m.reconcilePairs(t.Context(), 3); err != nil {
				t.Fatalf("reconcilePairs = %v, want nil", err)
			}
			memberCheckDeletes(t, tm,
				fakeDeleteCall{Tenant: memberOrgA, ID: "a-u1", Mode: deleteHook},
				fakeDeleteCall{Tenant: memberOrgA, ID: "a-u3", Mode: deleteHook},
				fakeDeleteCall{Tenant: memberOrgA, ID: "a-u4", Mode: deleteHook},
				fakeDeleteCall{Tenant: memberOrgB, ID: "b-u2", Mode: deleteHook},
				fakeDeleteCall{Tenant: memberOrgB, ID: "b-u3", Mode: deleteHook},
			)
			memberCheckLeft(t, "the credentials", memberCredentialsLeft(t, tm), "org-a/a-u2", "org-b/b-u1")
		})
		t.Run("cancelled", func(t *testing.T) {
			tm := seedPairs(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			tm.deleter.deleteCredentialFn = func(context.Context, string, string, deleteMode) error {
				cancel()
				return nil
			}

			err := tm.m.reconcilePairs(ctx, 3)
			if !errors.Is(err, context.Canceled) {
				t.Errorf("reconcilePairs = %v, want it to carry %v", err, context.Canceled)
			}
			if n := tm.deleter.deleteCredentialCalls.count(); n != 1 {
				t.Errorf("the deleter was called %d times, want 1", n)
			}
			if err != nil && strings.Contains(err.Error(), "listing the users that own credentials") {
				t.Errorf("reconcilePairs asked for another page after the cancellation: %v", err)
			}
		})
		t.Run("personal tenants", func(t *testing.T) {
			tm := newTestManager(t, e)
			for i := range 5 {
				id := fmt.Sprintf("personal-u%d", i)
				memberRegister(t, tm, id, id, tenant.StatusDeleted)
				memberSeedCredential(t, tm, id, "c1", "u")
				memberSeedReclaim(t, tm, id, "r1")
			}
			memberDeleterRemovesRows(t, tm, nil)

			if err := tm.m.reconcilePersonalTenants(t.Context(), 2); err != nil {
				t.Fatalf("reconcilePersonalTenants = %v, want nil", err)
			}
			if n := tm.deleter.deleteCredentialCalls.count(); n != 5 {
				t.Errorf("the deleter was called %d times, want 5", n)
			}
			memberCheckLeft(t, "the credentials", memberCredentialsLeft(t, tm))
			memberCheckLeft(t, "the reclaim rows", memberReclaimsLeft(t, tm))
		})
	})
}

// TestReconcileIsIdempotent checks that a second round after a round that
// purged, marked and cleared finds nothing to do: no deletion, no directory
// removal, no bump and no change of state.
func TestReconcileIsIdempotent(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm := newTestManager(t, e)
		memberRegister(t, tm, memberOrgA, memberOrgA, tenant.StatusActive)
		memberRegister(t, tm, "personal-carol", "carol-home", tenant.StatusDeleted)
		markerSeed(t, tm, memberOrgA, "a1", string(memberAlice), nil)
		markerSeed(t, tm, memberOrgA, "a2", string(memberBob), nil)
		markerSeedUse(t, tm, memberOrgA, "a2", "sandbox", "s2", "token")
		memberSeedCredential(t, tm, "personal-carol", "p1", "carol")
		memberSeedReclaim(t, tm, "personal-carol", "r1")
		reconcileInstall(tm, map[string]bool{"org-a/bob": false},
			map[authn.AccountID]authn.AccountStatus{memberBob: authn.StatusDisabled})
		memberDeleterRemovesRows(t, tm, nil)

		reconcileRun(t, tm)
		deletes, removes, bumps := tm.deleter.deleteCredentialCalls.count(), tm.dirs.removeCalls.count(),
			tm.changes.bumpCalls.count()
		if deletes != 2 || removes != 1 || bumps != 1 {
			t.Fatalf("the first round made %d deletions, %d directory removals and %d bumps, want 2, 1 and 1",
				deletes, removes, bumps)
		}

		reconcileRun(t, tm)
		if n := tm.deleter.deleteCredentialCalls.count(); n != deletes {
			t.Errorf("the second round made %d more deletions, want none", n-deletes)
		}
		if n := tm.dirs.removeCalls.count(); n != removes {
			t.Errorf("the second round removed %d more directories, want none", n-removes)
		}
		if n := tm.changes.bumpCalls.count(); n != bumps {
			t.Errorf("the second round made %d more bumps, want none", n-bumps)
		}
		markerCheck(t, tm, "membership_suspended", "org-a/a2")
		markerCheck(t, tm, "account_disabled", "org-a/a2")
		memberCheckLeft(t, "the credentials", memberCredentialsLeft(t, tm), "org-a/a2")
	})
}
