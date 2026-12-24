package ownership_test

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/core"
	i18naccount "github.com/vislake/speed/pkg/i18n/account"
	i18ncatalog "github.com/vislake/speed/pkg/i18n/catalog"
	"github.com/vislake/speed/pkg/tenant"
)

type accountRowRecord struct {
	ID          string
	Kind        string
	Status      int
	DisplayName string
	Attributes  string
	ValidAfter  time.Time
	DeletedAt   *time.Time
}

func (a *assembly) accountRecord(t *testing.T, id authn.AccountID) accountRowRecord {
	t.Helper()
	var row accountRowRecord
	if err := a.handle.Table("authn_accounts").
		Select("id", "kind", "status", "display_name", "attributes", "valid_after", "deleted_at").
		Where("id = ?", id.String()).Take(&row).Error; err != nil {
		t.Fatalf("reading account %s from the table: %v", id, err)
	}
	return row
}

func (a *assembly) serviceAccount(t *testing.T, id, tenantID string, status authn.AccountStatus) authn.AccountID {
	t.Helper()
	accountID := authn.AccountID(id)
	now := time.Now().UTC()
	if err := a.handle.Exec(
		"INSERT INTO authn_accounts (id, kind, status, display_name, attributes, mfa_required, protected, "+
			"valid_after, created_at, updated_at) VALUES (?, ?, ?, ?, '{}', false, false, ?, ?, ?)",
		accountID.String(), string(authn.KindService), int(status), id, now, now, now).Error; err != nil {
		t.Fatalf("inserting service account %s: %v", id, err)
	}
	if err := a.handle.Exec(
		"INSERT INTO authn_memberships (tenant_id, account_id, status, source, sso_exempt, created_at, updated_at) "+
			"VALUES (?, ?, 1, ?, false, ?, ?)",
		tenantID, accountID.String(), authn.ReasonAdmin, now, now).Error; err != nil {
		t.Fatalf("inserting the membership of service account %s: %v", id, err)
	}
	return accountID
}

type recordingAccountLifecycle struct {
	mu               sync.Mutex
	handle           *gorm.DB
	tenant           string
	deleted          []authn.AccountID
	sawDeletedTenant map[authn.AccountID]bool
	fail             map[authn.AccountID]error
}

func (r *recordingAccountLifecycle) AccountCreated(context.Context, authn.AccountID) error {
	return nil
}

func (r *recordingAccountLifecycle) AccountDisabled(context.Context, authn.AccountID) error {
	return nil
}

func (r *recordingAccountLifecycle) AccountEnabled(context.Context, authn.AccountID) error {
	return nil
}

func (r *recordingAccountLifecycle) AccountDeleted(_ context.Context, id authn.AccountID) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.deleted = append(r.deleted, id)
	if r.sawDeletedTenant == nil {
		r.sawDeletedTenant = map[authn.AccountID]bool{}
	}
	if r.handle != nil && r.tenant != "" {
		var status int
		if err := r.handle.Table("tenants").Select("status").Where("id = ?", r.tenant).Scan(&status).Error; err != nil {
			return err
		}
		r.sawDeletedTenant[id] = tenant.Status(status) == tenant.StatusDeleted
	}
	return r.fail[id]
}

func (r *recordingAccountLifecycle) ServiceSecretRevoked(context.Context, authn.AccountID, string) error {
	return nil
}

func lifecycleModule(hook *recordingAccountLifecycle) core.Module {
	return core.Module{
		Name:     "stand-in.account-lifecycle",
		Provides: []core.Provision{{Token: (*authn.AccountLifecycle)(nil)}},
		New:      func(context.Context, *core.Registry) (any, error) { return hook, nil },
	}
}

func withLifecycleHook(t *testing.T, hook *recordingAccountLifecycle, body func(t *testing.T, a *assembly)) {
	t.Helper()
	withI18n(t, []core.Module{i18ncatalog.Module(), i18naccount.Module()}, testDefaultLocale, body, lifecycleModule(hook))
}

func TestDeleteOrganizationTombstonesTheOrganizationsServiceAccounts(t *testing.T) {
	hook := &recordingAccountLifecycle{tenant: "acme"}
	withLifecycleHook(t, hook, func(t *testing.T, a *assembly) {
		hook.handle = a.handle
		owner := a.user(t, "alice")
		target := a.user(t, "bob")
		a.organization(t, "acme", "acme-org", owner)
		a.join(t, "acme", target)
		svcOne := a.serviceAccount(t, "svc-alpha", "acme", authn.StatusActive)
		svcTwo := a.serviceAccount(t, "svc-beta", "acme", authn.StatusActive)
		if _, err := a.writer.RequestTransfer(t.Context(), "acme", target.ID.String(), ""); err != nil {
			t.Fatalf("requesting the transfer: %v", err)
		}
		if n := a.count(t, "tenant_owner_transfers", "tenant_id = ? AND status = ?", "acme", 0); n != 1 {
			t.Fatalf("the tenant holds %d pending transfer request(s) before the deletion, want one", n)
		}
		beforeOwner := a.accountRecord(t, owner.ID)
		beforeOne := a.accountRecord(t, svcOne)
		beforeTwo := a.accountRecord(t, svcTwo)

		if err := a.writer.DeleteOrganization(t.Context(), "acme", ""); err != nil {
			t.Fatalf("deleting the organization: %v", err)
		}
		if status, deletedAt := a.rosterRow(t, "acme"); status != tenant.StatusDeleted || deletedAt == nil {
			t.Errorf("the tenant is %q (deleted_at %v), want a tombstone", status, deletedAt)
		}
		for _, id := range []authn.AccountID{svcOne, svcTwo} {
			before := beforeOne
			if id == svcTwo {
				before = beforeTwo
			}
			got := a.accountRecord(t, id)
			if got.Status != int(authn.StatusDeleted) || got.DisplayName != "" || got.Attributes != "{}" ||
				got.DeletedAt == nil || !got.ValidAfter.After(before.ValidAfter) {
				t.Errorf("service account %s = %+v, want a tombstone with data erased and valid_after moved", id, got)
			}
			if n := a.count(t, "authn_memberships", "account_id = ?", id.String()); n != 0 {
				t.Errorf("service account %s holds %d membership row(s), want none", id, n)
			}
		}
		if got := a.accountRecord(t, owner.ID); got.Status != beforeOwner.Status || got.DisplayName != beforeOwner.DisplayName ||
			!got.ValidAfter.Equal(beforeOwner.ValidAfter) {
			t.Errorf("the user account changed from %+v to %+v, want it untouched", beforeOwner, got)
		}
		if n := a.count(t, "authn_memberships", "tenant_id = ?", "acme"); n != 0 {
			t.Errorf("the deleted tenant holds %d membership row(s), want none", n)
		}
		if n := a.count(t, "tenant_owner_transfers", "tenant_id = ? AND status = ?", "acme", 0); n != 0 {
			t.Errorf("the deleted tenant holds %d pending transfer request(s), want none", n)
		}

		hook.mu.Lock()
		deleted := append([]authn.AccountID(nil), hook.deleted...)
		sawDeleted := map[authn.AccountID]bool{}
		for k, v := range hook.sawDeletedTenant {
			sawDeleted[k] = v
		}
		hook.mu.Unlock()
		if len(deleted) != 2 {
			t.Fatalf("the AccountDeleted hooks ran for %v, want both service accounts once each", deleted)
		}
		for _, id := range []authn.AccountID{svcOne, svcTwo} {
			n := 0
			for _, call := range deleted {
				if call == id {
					n++
				}
			}
			if n != 1 {
				t.Errorf("the AccountDeleted hook ran %d time(s) for %s, want once", n, id)
			}
			if !sawDeleted[id] {
				t.Errorf("the AccountDeleted hook for %s did not see the tenant already deleted", id)
			}
		}
		for _, call := range deleted {
			if call == owner.ID || call == target.ID {
				t.Errorf("the AccountDeleted hook ran for the user account %s, want service accounts only", call)
			}
		}
	})
}

func TestAFailingServiceAccountDeleteHookLeavesTheOrganizationDeleted(t *testing.T) {
	hook := &recordingAccountLifecycle{tenant: "acme"}
	failing := authn.AccountID("svc-failing")
	hook.fail = map[authn.AccountID]error{failing: errors.New("the session store is down")}
	withLifecycleHook(t, hook, func(t *testing.T, a *assembly) {
		hook.handle = a.handle
		owner := a.user(t, "alice")
		a.organization(t, "acme", "acme-org", owner)
		first := a.serviceAccount(t, failing.String(), "acme", authn.StatusActive)
		second := a.serviceAccount(t, "svc-other", "acme", authn.StatusActive)

		if err := a.writer.DeleteOrganization(t.Context(), "acme", ""); err != nil {
			t.Fatalf("deleting the organization with a failing hook: %v", err)
		}
		if status, deletedAt := a.rosterRow(t, "acme"); status != tenant.StatusDeleted || deletedAt == nil {
			t.Errorf("the tenant is %q (deleted_at %v), want it deleted despite the hook", status, deletedAt)
		}
		for _, id := range []authn.AccountID{first, second} {
			if got := a.accountRecord(t, id).Status; got != int(authn.StatusDeleted) {
				t.Errorf("service account %s has status %d, want deleted", id, got)
			}
		}
		hook.mu.Lock()
		deleted := append([]authn.AccountID(nil), hook.deleted...)
		hook.mu.Unlock()
		for _, id := range []authn.AccountID{first, second} {
			found := false
			for _, call := range deleted {
				if call == id {
					found = true
				}
			}
			if !found {
				t.Errorf("the AccountDeleted hook did not run for %s: %v", id, deleted)
			}
		}
		warns := a.logs.atLevel(slog.LevelWarn)
		matched := false
		for _, rec := range warns {
			if strings.Contains(rec.Message, "after the commit failed") ||
				strings.Contains(rec.Message, "lifecycle hook failed") {
				matched = true
			}
		}
		if !matched {
			t.Errorf("the failing hook wrote no Warn line: %v", warns)
		}
	})
}

func TestDeleteOrganizationRollsBackServiceAccountTombstones(t *testing.T) {
	withAssembly(t, func(t *testing.T, a *assembly) {
		owner := a.user(t, "alice")
		target := a.user(t, "bob")
		a.organization(t, "acme", "acme-org", owner)
		a.join(t, "acme", target)
		svcOne := a.serviceAccount(t, "svc-alpha", "acme", authn.StatusActive)
		svcTwo := a.serviceAccount(t, "svc-beta", "acme", authn.StatusActive)
		if _, err := a.writer.RequestTransfer(t.Context(), "acme", target.ID.String(), ""); err != nil {
			t.Fatalf("requesting the transfer: %v", err)
		}
		if err := a.handle.Exec(`CREATE TRIGGER refuse_transfer_cancel BEFORE UPDATE ON tenant_owner_transfers
			BEGIN SELECT RAISE(ABORT, 'induced failure'); END`).Error; err != nil {
			t.Fatalf("creating the refusal trigger: %v", err)
		}
		beforeOne := a.accountRecord(t, svcOne)
		beforeTwo := a.accountRecord(t, svcTwo)

		if err := a.writer.DeleteOrganization(t.Context(), "acme", ""); err == nil {
			t.Fatal("the deletion succeeded though a later step failed")
		}
		if status, deletedAt := a.rosterRow(t, "acme"); status != tenant.StatusActive || deletedAt != nil {
			t.Errorf("the rollback left tenant status %q (deleted_at %v), want active", status, deletedAt)
		}
		for _, id := range []authn.AccountID{svcOne, svcTwo} {
			before := beforeOne
			if id == svcTwo {
				before = beforeTwo
			}
			got := a.accountRecord(t, id)
			if got.Status != int(authn.StatusActive) || got.DisplayName != before.DisplayName ||
				got.DeletedAt != nil || !got.ValidAfter.Equal(before.ValidAfter) {
				t.Errorf("service account %s = %+v after the rollback, want it untouched", id, got)
			}
			if n := a.count(t, "authn_memberships", "account_id = ? AND tenant_id = ?", id.String(), "acme"); n != 1 {
				t.Errorf("service account %s holds %d membership row(s) after the rollback, want one", id, n)
			}
		}
	})
}
