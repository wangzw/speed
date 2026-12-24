package account

import (
	"context"
	"fmt"
	"testing"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/authn/provisioning"
	"github.com/vislake/speed/pkg/authn/provisioning/provisioningtest"
	"github.com/vislake/speed/pkg/db"
)

func TestRemoveTenantMembershipsFailsClosedWhenALockFails(t *testing.T) {
	h := newHarness(t, db.SQLite)
	id := h.serviceMember("robot", "acme")
	trigger := fmt.Sprintf(`CREATE TRIGGER refuse_account_lock BEFORE UPDATE ON authn_accounts
		WHEN OLD.id = '%s' BEGIN SELECT RAISE(ABORT, 'induced failure'); END`, id.String())
	if err := h.handle.Exec(trigger).Error; err != nil {
		t.Fatalf("creating the trigger that refuses the account lock: %v", err)
	}

	_, err := removeTenantInTransaction(t, h, "acme")
	if err == nil {
		t.Fatal("the tenant deletion committed although a service account could not be locked")
	}
	if got := h.accountRow(t, id).Status; got != statusActive {
		t.Errorf("the service account status is %d, want active", got)
	}
	if n := h.count(tableMemberships, "account_id = ?", id.String()); n != 1 {
		t.Errorf("the service account is live with membership row count %d, want 1", n)
	}
}

func TestRemoveTenantMembershipsRunsProvisioningAfterCommit(t *testing.T) {
	forEachDialect(t, func(t *testing.T, h *harness) {
		ctx := context.Background()
		h.serviceMember("robot", "acme")
		seam := provisioningtest.New()
		ran := false
		seam.OnDelete = func(seamCtx context.Context, _ *gorm.DB, facts provisioning.AccountFacts) error {
			after := provisioning.AfterCommitOf(seamCtx)
			if after == nil {
				t.Errorf("the provisioning deletion seam ran without an after-commit collector")
				return nil
			}
			after.Add(func(context.Context) error {
				ran = true
				if n := h.count(tableAccounts, "id = ? AND status = ?", facts.ID, statusDeleted); n != 1 {
					t.Errorf("the after-commit work for %s saw %d committed tombstone(s), want one", facts.ID, n)
				}
				return nil
			})
			return nil
		}
		h.p.provisioning = seam

		after, err := removeTenantInTransaction(t, h, "acme")
		if err != nil {
			t.Fatalf("RemoveTenantMembershipsTx: %v", err)
		}
		if after == nil {
			t.Fatal("RemoveTenantMembershipsTx returned no after closure")
		}
		if ran {
			t.Error("the provisioning after-commit work ran before the after closure")
		}
		if err := after(ctx); err != nil {
			t.Fatalf("running the after closure: %v", err)
		}
		if !ran {
			t.Fatal("the after-commit work scheduled by the provisioning seam did not run")
		}
	})
}
