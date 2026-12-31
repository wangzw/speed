package manager

import (
	"context"
	"errors"
	"slices"
	"testing"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/authntest"
	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/tenant"
)

const (
	memberAlice    authn.AccountID = "alice"
	memberBob      authn.AccountID = "bob"
	memberOperator authn.AccountID = "operator"
	memberOrgA                     = "org-a"
	memberOrgB                     = "org-b"
	memberOrgC                     = "org-c"
	memberPersonal                 = "personal-alice"
	memberCallerOf                 = "org-caller"
)

// memberRegister registers a tenant in the roster with the given status; a
// deleted tenant is registered active and then deleted.
func memberRegister(t *testing.T, tm *testManager, id, name string, status tenant.Status) {
	t.Helper()
	ctx := t.Context()
	roster := tm.database.roster
	if err := roster.Put(ctx, tenant.Tenant{ID: tenant.ID(id), Name: name, Status: tenant.StatusActive}); err != nil {
		t.Fatalf("registering tenant %q: %v", id, err)
	}
	var err error
	switch status {
	case tenant.StatusActive:
	case tenant.StatusDisabled:
		err = roster.SetStatus(ctx, tenant.ID(id), tenant.StatusDisabled)
	case tenant.StatusDeleted:
		err = roster.Delete(ctx, tenant.ID(id))
	default:
		t.Fatalf("memberRegister: status %v is not handled", status)
	}
	if err != nil {
		t.Fatalf("moving tenant %q to %v: %v", id, status, err)
	}
}

// memberSeedCredential inserts a credential owned by owner, empty for a
// tenant-level one.
func memberSeedCredential(t *testing.T, tm *testManager, tenantID, id, owner string) {
	t.Helper()
	row := tablesBareCredentialRow(tenant.ID(tenantID), id, owner, id)
	tablesMustCreate(t, tm.database, "credential "+tenantID+"/"+id, &row)
}

// memberSeedDeclared is memberSeedCredential for a credential of a kind the
// manager declares, which the real deleter deletes without warning that no
// module declares its kind.
func memberSeedDeclared(t *testing.T, tm *testManager, tenantID, id, owner string) {
	t.Helper()
	row := tablesBareCredentialRow(tenant.ID(tenantID), id, owner, id)
	row.Kind = createKindStatic
	tablesMustCreate(t, tm.database, "credential "+tenantID+"/"+id, &row)
}

func memberSeedSession(t *testing.T, tm *testManager, tenantID, id, owner string, status credential.AuthStatus) {
	t.Helper()
	row := tablesAuthSessionRow(t, tenant.ID(tenantID), id, nil)
	row.OwnerUser = owner
	row.Status = string(status)
	tablesMustCreate(t, tm.database, "authorization session "+tenantID+"/"+id, &row)
}

func memberSeedReclaim(t *testing.T, tm *testManager, tenantID, credentialID string) {
	t.Helper()
	row := reclaimRow{TenantID: tenant.ID(tenantID), CredentialID: credentialID, RecordedAt: tablesNow}
	tablesMustCreate(t, tm.database, "reclaim row "+tenantID+"/"+credentialID, &row)
}

// memberLeft lists "tenant/key" for every row of model, ordered, where key is
// the column named.
func memberLeft(t *testing.T, tm *testManager, model any, column string) []string {
	t.Helper()
	var rows []struct {
		TenantID string
		Item     string
	}
	err := tm.database.session(t).Model(model).Select("tenant_id, " + column + " AS item").
		Order("tenant_id").Order(column).Scan(&rows).Error
	if err != nil {
		t.Fatalf("reading what is left of %T: %v", model, err)
	}
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.TenantID+"/"+r.Item)
	}
	return out
}

func memberCredentialsLeft(t *testing.T, tm *testManager) []string {
	t.Helper()
	return memberLeft(t, tm, &credentialRow{}, "id")
}

func memberSessionsLeft(t *testing.T, tm *testManager) []string {
	t.Helper()
	return memberLeft(t, tm, &authSessionRow{}, "id")
}

func memberReclaimsLeft(t *testing.T, tm *testManager) []string {
	t.Helper()
	return memberLeft(t, tm, &reclaimRow{}, "credential_id")
}

// memberUsesLeft lists "tenant/credential" for every use row, ordered.
func memberUsesLeft(t *testing.T, tm *testManager) []string {
	t.Helper()
	return memberLeft(t, tm, &useRow{}, "credential_id")
}

// memberDeleterRemovesRows makes the deleter double delete the credential row
// it is handed, as the real deleter's last step does, failing instead for the
// credentials fail answers an error for.
func memberDeleterRemovesRows(t *testing.T, tm *testManager, fail func(tenantID, id string) error) {
	t.Helper()
	session := tm.database.session(t)
	tm.deleter.deleteCredentialFn = func(_ context.Context, tenantID, id string, _ deleteMode) error {
		if fail != nil {
			if err := fail(tenantID, id); err != nil {
				return err
			}
		}
		return session.Where("tenant_id = ? AND id = ?", tenantID, id).Delete(&credentialRow{}).Error
	}
}

func memberCheckDeletes(t *testing.T, tm *testManager, want ...fakeDeleteCall) {
	t.Helper()
	if got := tm.deleter.deleteCredentialCalls.all(); !slices.Equal(got, want) {
		t.Errorf("the deleter was called with %v, want %v", got, want)
	}
}

func memberCheckLeft(t *testing.T, what string, got []string, want ...string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("%s left are %v, want %v", what, got, want)
	}
}

// memberCaller names a context a hook may be called under and builds it.
type memberCaller struct {
	name string
	ctx  func(t *testing.T, tm *testManager) context.Context
}

// memberCallerContexts lists the contexts a hook may be called under, each
// with the operator's identity: one that carries no tenant, as the account
// deletion and the periodic reconcile run, and one that carries a tenant other
// than the one the hook works in.
func memberCallerContexts() []memberCaller {
	return []memberCaller{
		{"without a tenant", func(t *testing.T, _ *testManager) context.Context {
			return authntest.Context(t, t.Context(), authntest.WithAccount(memberOperator))
		}},
		{"in another tenant", func(t *testing.T, tm *testManager) context.Context {
			return authntest.Context(t, tm.enter(t, memberCallerOf), authntest.WithAccount(memberOperator))
		}},
	}
}

// memberCheckRemovedAudit checks that the removed rows in trail are exactly
// want, in order, each with the actor of caller, once the audit rows staged for
// after the commits have been written.
func memberCheckRemovedAudit(
	t *testing.T, tm *testManager, trail *memberAuditTrail, caller context.Context, want ...memberAuditRow,
) {
	t.Helper()
	tm.changes.runPending()
	id, ok := authn.FromContext(caller)
	if !ok {
		t.Fatal("the calling context carries no identity")
	}
	for i := range want {
		want[i].Action, want[i].Actor = auditRemoved, id.Key()
	}
	got := slices.DeleteFunc(trail.rows.all(), func(r memberAuditRow) bool { return r.Action != auditRemoved })
	if !slices.Equal(got, want) {
		t.Errorf("the removed audit rows are %+v, want %+v", got, want)
	}
}

// TestMemberRemovedAuditInCredentialTenant checks that removing a member
// through the real deleter writes the removed audit row under the tenant the
// credential is in and the operator who called the hook, whether the calling
// context carries no tenant or another one.
func TestMemberRemovedAuditInCredentialTenant(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		for _, c := range memberCallerContexts() {
			t.Run(c.name, func(t *testing.T) {
				trail := &memberAuditTrail{}
				tm, _ := createManager(t, e, withRealConstructors("newDeleter"), withAudit(trail))
				memberRegister(t, tm, memberOrgA, memberOrgA, tenant.StatusActive)
				memberRegister(t, tm, memberOrgB, memberOrgB, tenant.StatusActive)
				memberSeedDeclared(t, tm, memberOrgA, "c1", string(memberAlice))
				memberSeedDeclared(t, tm, memberOrgB, "c2", string(memberAlice))
				caller := c.ctx(t, tm)

				if err := tm.m.MembershipRemoved(caller, memberAlice, memberOrgA); err != nil {
					t.Fatalf("MembershipRemoved = %v, want nil", err)
				}
				memberCheckLeft(t, "the credentials", memberCredentialsLeft(t, tm), "org-b/c2")
				memberCheckRemovedAudit(t, tm, trail, caller, memberAuditRow{Tenant: memberOrgA, CredentialID: "c1"})
			})
		}
	})
}

// TestAccountDeletedAuditInPersonalTenant checks that deleting an account
// through the real deleter writes each removed audit row under the tenant the
// credential is in, an organization's and the deleted personal tenant's alike,
// and the operator who called the hook, whether the calling context carries no
// tenant or another one.
func TestAccountDeletedAuditInPersonalTenant(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		for _, c := range memberCallerContexts() {
			t.Run(c.name, func(t *testing.T) {
				trail := &memberAuditTrail{}
				tm, _ := createManager(t, e, withRealConstructors("newDeleter"), withAudit(trail))
				memberRegister(t, tm, memberOrgA, memberOrgA, tenant.StatusActive)
				memberRegister(t, tm, memberPersonal, "alice-home", tenant.StatusDeleted)
				memberSeedDeclared(t, tm, memberOrgA, "a1", string(memberAlice))
				memberSeedDeclared(t, tm, memberPersonal, "p1", string(memberAlice))
				memberSeedDeclared(t, tm, memberPersonal, "p2", "")
				caller := c.ctx(t, tm)

				if err := tm.m.AccountDeleted(caller, memberAlice); err != nil {
					t.Fatalf("AccountDeleted = %v, want nil", err)
				}
				memberCheckLeft(t, "the credentials", memberCredentialsLeft(t, tm))
				memberCheckRemovedAudit(t, tm, trail, caller,
					memberAuditRow{Tenant: memberOrgA, CredentialID: "a1"},
					memberAuditRow{Tenant: memberPersonal, CredentialID: "p1"},
					memberAuditRow{Tenant: memberPersonal, CredentialID: "p2"},
				)
			})
		}
	})
}

// TestMembershipRemovedDeletesOnlyThatUsersCredentials checks that removing a
// member hands exactly that user's credentials in that tenant, a half-deleted
// one included, to the deleter in deleteHook mode, and nobody else's.
func TestMembershipRemovedDeletesOnlyThatUsersCredentials(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm := newTestManager(t, e)
		memberRegister(t, tm, memberOrgA, memberOrgA, tenant.StatusActive)
		memberRegister(t, tm, memberOrgB, memberOrgB, tenant.StatusActive)
		memberSeedCredential(t, tm, memberOrgA, "c1", string(memberAlice))
		memberSeedCredential(t, tm, memberOrgA, "c2", string(memberAlice))
		memberSeedCredential(t, tm, memberOrgA, "c3", string(memberBob))
		memberSeedCredential(t, tm, memberOrgA, "c4", "")
		memberSeedCredential(t, tm, memberOrgB, "c5", string(memberAlice))
		half := tablesBareCredentialRow(memberOrgA, "c6", string(memberAlice), "c6")
		half.Deleting = true
		tablesMustCreate(t, tm.database, "a credential being deleted", &half)

		if err := tm.m.MembershipRemoved(t.Context(), memberAlice, memberOrgA); err != nil {
			t.Fatalf("MembershipRemoved = %v, want nil", err)
		}
		memberCheckDeletes(t, tm,
			fakeDeleteCall{Tenant: memberOrgA, ID: "c1", Mode: deleteHook},
			fakeDeleteCall{Tenant: memberOrgA, ID: "c2", Mode: deleteHook},
			fakeDeleteCall{Tenant: memberOrgA, ID: "c6", Mode: deleteHook},
		)
		if n := tm.dirs.removeCalls.count(); n != 0 {
			t.Errorf("MembershipRemoved removed %d directories, want none", n)
		}
	})
}

// TestMembershipRemovedDropsUnfinishedAuthSessions checks that removing a
// member deletes that user's pending authorization sessions in that tenant,
// before any credential is deleted, and keeps finished ones and everyone
// else's.
func TestMembershipRemovedDropsUnfinishedAuthSessions(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm := newTestManager(t, e)
		memberRegister(t, tm, memberOrgA, memberOrgA, tenant.StatusActive)
		memberRegister(t, tm, memberOrgB, memberOrgB, tenant.StatusActive)
		memberSeedCredential(t, tm, memberOrgA, "c1", string(memberAlice))
		memberSeedSession(t, tm, memberOrgA, "s1", string(memberAlice), credential.AuthPending)
		memberSeedSession(t, tm, memberOrgA, "s2", string(memberAlice), credential.AuthCompleted)
		memberSeedSession(t, tm, memberOrgA, "s3", string(memberAlice), credential.AuthFailed)
		memberSeedSession(t, tm, memberOrgA, "s4", string(memberBob), credential.AuthPending)
		memberSeedSession(t, tm, memberOrgB, "s5", string(memberAlice), credential.AuthPending)
		var atFirstDelete []string
		tm.deleter.deleteCredentialFn = func(context.Context, string, string, deleteMode) error {
			if atFirstDelete == nil {
				atFirstDelete = memberSessionsLeft(t, tm)
			}
			return nil
		}

		if err := tm.m.MembershipRemoved(t.Context(), memberAlice, memberOrgA); err != nil {
			t.Fatalf("MembershipRemoved = %v, want nil", err)
		}
		want := []string{"org-a/s2", "org-a/s3", "org-a/s4", "org-b/s5"}
		memberCheckLeft(t, "the sessions", memberSessionsLeft(t, tm), want...)
		memberCheckLeft(t, "the sessions when the first credential was deleted", atFirstDelete, want...)
	})
}

// TestMembershipRemovedSkipsDeletedTenant checks that nothing is deleted in a
// tenant the table holds as deleted or does not hold, and that a roster read
// that fails deletes nothing and answers an error.
func TestMembershipRemovedSkipsDeletedTenant(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		readFailure := errors.New("the tenant table cannot be read")
		for _, c := range []struct {
			name     string
			register bool
			status   tenant.Status
			readErr  error
		}{
			{name: "deleted", register: true, status: tenant.StatusDeleted},
			{name: "unknown"},
			{name: "unreadable", register: true, status: tenant.StatusActive, readErr: readFailure},
		} {
			t.Run(c.name, func(t *testing.T) {
				tm := newTestManager(t, e)
				if c.register {
					memberRegister(t, tm, memberOrgA, memberOrgA, c.status)
				}
				memberSeedCredential(t, tm, memberOrgA, "c1", string(memberAlice))
				memberSeedSession(t, tm, memberOrgA, "s1", string(memberAlice), credential.AuthPending)
				if c.readErr != nil {
					tm.m.txCatalog = &memberFakeTxCatalog{
						TxCatalog: tm.m.txCatalog,
						getTxFn: func(context.Context, *gorm.DB, tenant.ID) (tenant.Tenant, bool, error) {
							return tenant.Tenant{}, false, c.readErr
						},
					}
				}

				err := tm.m.MembershipRemoved(t.Context(), memberAlice, memberOrgA)
				if !errors.Is(err, c.readErr) {
					t.Errorf("MembershipRemoved = %v, want %v", err, c.readErr)
				}
				memberCheckDeletes(t, tm)
				memberCheckLeft(t, "the sessions", memberSessionsLeft(t, tm), "org-a/s1")
			})
		}
	})
}

// TestMembershipRemovedKeepsGoingAfterAFailure checks that a credential whose
// deletion fails does not stop the others, that the call answers the
// failure, and that a second call deletes only what is left.
func TestMembershipRemovedKeepsGoingAfterAFailure(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm := newTestManager(t, e)
		memberRegister(t, tm, memberOrgA, memberOrgA, tenant.StatusActive)
		for _, id := range []string{"c1", "c2", "c3"} {
			memberSeedCredential(t, tm, memberOrgA, id, string(memberAlice))
		}
		failure := errors.New("the deletion did not finish")
		failing := true
		memberDeleterRemovesRows(t, tm, func(_, id string) error {
			if id == "c2" && failing {
				return failure
			}
			return nil
		})

		if err := tm.m.MembershipRemoved(t.Context(), memberAlice, memberOrgA); !errors.Is(err, failure) {
			t.Fatalf("MembershipRemoved = %v, want it to carry %v", err, failure)
		}
		memberCheckLeft(t, "the credentials", memberCredentialsLeft(t, tm), "org-a/c2")

		failing = false
		if err := tm.m.MembershipRemoved(t.Context(), memberAlice, memberOrgA); err != nil {
			t.Fatalf("the repeated MembershipRemoved = %v, want nil", err)
		}
		memberCheckDeletes(t, tm,
			fakeDeleteCall{Tenant: memberOrgA, ID: "c1", Mode: deleteHook},
			fakeDeleteCall{Tenant: memberOrgA, ID: "c2", Mode: deleteHook},
			fakeDeleteCall{Tenant: memberOrgA, ID: "c3", Mode: deleteHook},
			fakeDeleteCall{Tenant: memberOrgA, ID: "c2", Mode: deleteHook},
		)
		memberCheckLeft(t, "the credentials", memberCredentialsLeft(t, tm))
	})
}

// TestAccountDeletedPurgesEveryTenant checks that deleting an account purges
// its user-level credentials and pending sessions in every tenant in
// deleteHook mode, and its personal tenant in deletePersonal mode.
func TestAccountDeletedPurgesEveryTenant(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm := newTestManager(t, e)
		for _, id := range []string{memberOrgA, memberOrgB, memberOrgC} {
			memberRegister(t, tm, id, id, tenant.StatusActive)
		}
		memberRegister(t, tm, memberPersonal, "alice-home", tenant.StatusDeleted)
		memberSeedCredential(t, tm, memberOrgA, "a1", string(memberAlice))
		memberSeedCredential(t, tm, memberOrgA, "a2", "")
		memberSeedCredential(t, tm, memberOrgB, "b1", string(memberAlice))
		memberSeedCredential(t, tm, memberOrgB, "b2", string(memberBob))
		memberSeedSession(t, tm, memberOrgC, "s1", string(memberAlice), credential.AuthPending)
		memberSeedCredential(t, tm, memberPersonal, "p1", string(memberAlice))

		if err := tm.m.AccountDeleted(t.Context(), memberAlice); err != nil {
			t.Fatalf("AccountDeleted = %v, want nil", err)
		}
		memberCheckDeletes(t, tm,
			fakeDeleteCall{Tenant: memberOrgA, ID: "a1", Mode: deleteHook},
			fakeDeleteCall{Tenant: memberOrgB, ID: "b1", Mode: deleteHook},
			fakeDeleteCall{Tenant: memberPersonal, ID: "p1", Mode: deletePersonal},
		)
		memberCheckLeft(t, "the sessions", memberSessionsLeft(t, tm))
	})
}

// TestAccountDeletedClearsPersonalTenant checks that deleting an account
// clears its deleted personal tenant: every credential in deletePersonal
// mode, every use of a credential no longer there, every pending session,
// and every reclaim row with its directory, leaving other tenants' rows alone.
func TestAccountDeletedClearsPersonalTenant(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm := newTestManager(t, e)
		memberRegister(t, tm, memberPersonal, "alice-home", tenant.StatusDeleted)
		memberRegister(t, tm, memberOrgA, memberOrgA, tenant.StatusActive)
		memberSeedCredential(t, tm, memberPersonal, "p1", string(memberAlice))
		memberSeedCredential(t, tm, memberPersonal, "p2", "")
		memberSeedCredential(t, tm, memberOrgA, "a1", string(memberBob))
		markerSeedUse(t, tm, memberPersonal, "p1", "sandbox", "s1", "token")
		markerSeedUse(t, tm, memberPersonal, "p2", "sandbox", "s1", "other")
		markerSeedUse(t, tm, memberPersonal, "p0", "task", "t1", "token")
		markerSeedUse(t, tm, memberOrgA, "a1", "sandbox", "s2", "token")
		memberSeedSession(t, tm, memberPersonal, "s1", string(memberAlice), credential.AuthPending)
		memberSeedSession(t, tm, memberPersonal, "s2", "", credential.AuthPending)
		memberSeedSession(t, tm, memberPersonal, "s3", string(memberAlice), credential.AuthCompleted)
		memberSeedReclaim(t, tm, memberPersonal, "r1")
		memberSeedReclaim(t, tm, memberPersonal, "r2")
		memberSeedReclaim(t, tm, memberOrgA, "r3")
		memberDeleterRemovesRows(t, tm, nil)

		if err := tm.m.AccountDeleted(t.Context(), memberAlice); err != nil {
			t.Fatalf("AccountDeleted = %v, want nil", err)
		}
		memberCheckDeletes(t, tm,
			fakeDeleteCall{Tenant: memberPersonal, ID: "p1", Mode: deletePersonal},
			fakeDeleteCall{Tenant: memberPersonal, ID: "p2", Mode: deletePersonal},
		)
		removed := tm.dirs.removeCalls.all()
		wantRemoved := []fakeDirCall{{Tenant: memberPersonal, ID: "r1"}, {Tenant: memberPersonal, ID: "r2"}}
		if !slices.Equal(removed, wantRemoved) {
			t.Errorf("the directories removed are %v, want %v", removed, wantRemoved)
		}
		memberCheckLeft(t, "the reclaim rows", memberReclaimsLeft(t, tm), "org-a/r3")
		memberCheckLeft(t, "the sessions", memberSessionsLeft(t, tm), memberPersonal+"/s3")
		memberCheckLeft(t, "the uses", memberUsesLeft(t, tm), "org-a/a1")
	})
}

// TestAccountDeletedKeepsTheReclaimRowOfAFailedDirectory checks that a reclaim
// row whose directory cannot be removed stays for the next call, which removes
// it, while the other reclaim rows go.
func TestAccountDeletedKeepsTheReclaimRowOfAFailedDirectory(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm := newTestManager(t, e)
		memberRegister(t, tm, memberPersonal, "alice-home", tenant.StatusDeleted)
		memberSeedReclaim(t, tm, memberPersonal, "r1")
		memberSeedReclaim(t, tm, memberPersonal, "r2")
		failure := errors.New("the directory is busy")
		tm.dirs.removeFn = func(_ context.Context, _, id string) error {
			if id == "r1" {
				return failure
			}
			return nil
		}

		if err := tm.m.AccountDeleted(t.Context(), memberAlice); !errors.Is(err, failure) {
			t.Fatalf("AccountDeleted = %v, want it to carry %v", err, failure)
		}
		memberCheckLeft(t, "the reclaim rows", memberReclaimsLeft(t, tm), memberPersonal+"/r1")

		tm.dirs.removeFn = nil
		if err := tm.m.AccountDeleted(t.Context(), memberAlice); err != nil {
			t.Fatalf("the repeated AccountDeleted = %v, want nil", err)
		}
		memberCheckLeft(t, "the reclaim rows", memberReclaimsLeft(t, tm))
	})
}

// TestMembershipRemovedKeepsCredentialsWhenSessionsStay checks that when the
// pending authorization sessions cannot be deleted no credential is handed to
// the deleter and the error is answered.
func TestMembershipRemovedKeepsCredentialsWhenSessionsStay(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm := newTestManager(t, e)
		memberRegister(t, tm, memberOrgA, memberOrgA, tenant.StatusActive)
		memberSeedCredential(t, tm, memberOrgA, "c1", string(memberAlice))
		memberSeedSession(t, tm, memberOrgA, "s1", string(memberAlice), credential.AuthPending)
		failure := errors.New("the sessions are locked")
		err := tm.database.DB().Callback().Delete().Before("gorm:delete").Register("credential-test:fail-sessions",
			func(tx *gorm.DB) {
				if tx.Statement.Table == authSessionsTable {
					_ = tx.AddError(failure)
				}
			})
		if err != nil {
			t.Fatalf("registering the failing delete: %v", err)
		}

		if err := tm.m.MembershipRemoved(t.Context(), memberAlice, memberOrgA); !errors.Is(err, failure) {
			t.Fatalf("MembershipRemoved = %v, want it to carry %v", err, failure)
		}
		memberCheckDeletes(t, tm)
		memberCheckLeft(t, "the sessions", memberSessionsLeft(t, tm), memberOrgA+"/s1")
	})
}

// TestAccountDeletedWithoutPersonalTenantIsNoWork checks that an account the
// roster has no personal tenant for, as a service account, is purged in its
// other tenants and answers nil.
func TestAccountDeletedWithoutPersonalTenantIsNoWork(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm := newTestManager(t, e)
		memberRegister(t, tm, memberOrgA, memberOrgA, tenant.StatusActive)
		memberSeedCredential(t, tm, memberOrgA, "c1", "svc-1")

		if err := tm.m.AccountDeleted(t.Context(), "svc-1"); err != nil {
			t.Fatalf("AccountDeleted = %v, want nil", err)
		}
		memberCheckDeletes(t, tm, fakeDeleteCall{Tenant: memberOrgA, ID: "c1", Mode: deleteHook})
		if n := tm.dirs.removeCalls.count(); n != 0 {
			t.Errorf("AccountDeleted removed %d directories, want none", n)
		}
	})
}

// TestAccountDeletedSkipsOtherDeletedTenants checks that deleting an account
// leaves its credentials in a deleted organization tenant alone and still
// purges a disabled one.
func TestAccountDeletedSkipsOtherDeletedTenants(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm := newTestManager(t, e)
		memberRegister(t, tm, memberOrgA, memberOrgA, tenant.StatusDeleted)
		memberRegister(t, tm, memberOrgB, memberOrgB, tenant.StatusActive)
		memberRegister(t, tm, memberOrgC, memberOrgC, tenant.StatusDisabled)
		memberSeedCredential(t, tm, memberOrgA, "a1", string(memberAlice))
		memberSeedSession(t, tm, memberOrgA, "s1", string(memberAlice), credential.AuthPending)
		memberSeedCredential(t, tm, memberOrgB, "b1", string(memberAlice))
		memberSeedCredential(t, tm, memberOrgC, "c1", string(memberAlice))

		if err := tm.m.AccountDeleted(t.Context(), memberAlice); err != nil {
			t.Fatalf("AccountDeleted = %v, want nil", err)
		}
		memberCheckDeletes(t, tm,
			fakeDeleteCall{Tenant: memberOrgB, ID: "b1", Mode: deleteHook},
			fakeDeleteCall{Tenant: memberOrgC, ID: "c1", Mode: deleteHook},
		)
		memberCheckLeft(t, "the sessions", memberSessionsLeft(t, tm), "org-a/s1")
	})
}

// TestAccountCreatedDoesNothing checks that AccountCreated answers nil and
// changes no row.
func TestAccountCreatedDoesNothing(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm := newTestManager(t, e)
		memberRegister(t, tm, memberPersonal, "alice-home", tenant.StatusActive)
		memberSeedCredential(t, tm, memberPersonal, "p1", string(memberAlice))
		memberSeedSession(t, tm, memberPersonal, "s1", string(memberAlice), credential.AuthPending)
		memberSeedReclaim(t, tm, memberPersonal, "r1")

		if err := tm.m.AccountCreated(t.Context(), memberAlice); err != nil {
			t.Fatalf("AccountCreated = %v, want nil", err)
		}
		memberCheckDeletes(t, tm)
		if n := tm.dirs.removeCalls.count(); n != 0 {
			t.Errorf("AccountCreated removed %d directories, want none", n)
		}
		memberCheckLeft(t, "the credentials", memberCredentialsLeft(t, tm), memberPersonal+"/p1")
		memberCheckLeft(t, "the sessions", memberSessionsLeft(t, tm), memberPersonal+"/s1")
		memberCheckLeft(t, "the reclaim rows", memberReclaimsLeft(t, tm), memberPersonal+"/r1")
	})
}

// TestPurgeHooksAreIdempotent checks that calling each hook twice answers nil
// both times and that the second call finds nothing left to do, without
// reading accounts or memberships.
func TestPurgeHooksAreIdempotent(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm := newTestManager(t, e)
		accounts := &memberFakeAccounts{}
		memberships := &memberFakeMemberships{}
		tm.m.accounts, tm.m.memberships = accounts, memberships
		memberRegister(t, tm, memberOrgA, memberOrgA, tenant.StatusActive)
		memberRegister(t, tm, memberOrgB, memberOrgB, tenant.StatusActive)
		memberRegister(t, tm, memberPersonal, "alice-home", tenant.StatusDeleted)
		memberSeedCredential(t, tm, memberOrgA, "a1", string(memberAlice))
		memberSeedSession(t, tm, memberOrgA, "s1", string(memberAlice), credential.AuthPending)
		memberSeedCredential(t, tm, memberOrgB, "b1", string(memberAlice))
		memberSeedCredential(t, tm, memberPersonal, "p1", "")
		memberSeedReclaim(t, tm, memberPersonal, "r1")
		memberDeleterRemovesRows(t, tm, nil)

		hooks := []struct {
			name string
			call func(ctx context.Context) error
		}{
			{"MembershipRemoved", func(ctx context.Context) error {
				return tm.m.MembershipRemoved(ctx, memberAlice, memberOrgA)
			}},
			{"AccountCreated", func(ctx context.Context) error { return tm.m.AccountCreated(ctx, memberAlice) }},
			{"AccountDeleted", func(ctx context.Context) error { return tm.m.AccountDeleted(ctx, memberAlice) }},
		}
		for _, h := range hooks {
			if err := h.call(t.Context()); err != nil {
				t.Fatalf("the first %s = %v, want nil", h.name, err)
			}
			deletes, removes := tm.deleter.deleteCredentialCalls.count(), tm.dirs.removeCalls.count()
			if err := h.call(t.Context()); err != nil {
				t.Fatalf("the second %s = %v, want nil", h.name, err)
			}
			if n := tm.deleter.deleteCredentialCalls.count() - deletes; n != 0 {
				t.Errorf("the second %s deleted %d credentials, want none", h.name, n)
			}
			if n := tm.dirs.removeCalls.count() - removes; n != 0 {
				t.Errorf("the second %s removed %d directories, want none", h.name, n)
			}
		}
		memberCheckLeft(t, "the credentials", memberCredentialsLeft(t, tm))
		memberCheckLeft(t, "the sessions", memberSessionsLeft(t, tm))
		memberCheckLeft(t, "the reclaim rows", memberReclaimsLeft(t, tm))
		if n := accounts.getCalls.count() + memberships.membershipCalls.count() + memberships.isMemberCalls.count(); n != 0 {
			t.Errorf("the hooks read accounts or memberships %d times, want none", n)
		}
	})
}
