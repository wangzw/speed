package account

import (
	"context"
	"fmt"
	"testing"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/db"
)

func TestRemoveFailsClosedWhenTheKindReadFails(t *testing.T) {
	h := newHarness(t, db.SQLite)
	ctx := context.Background()
	id := h.serviceMember("robot", "acme")
	trigger := fmt.Sprintf(`CREATE TRIGGER refuse_account_lock BEFORE UPDATE ON authn_accounts
		WHEN OLD.id = '%s' BEGIN SELECT RAISE(ABORT, 'induced failure'); END`, id.String())
	if err := h.handle.Exec(trigger).Error; err != nil {
		t.Fatalf("creating the trigger that refuses the account lock: %v", err)
	}

	err := h.p.Remove(ctx, id, "acme")
	if err == nil {
		t.Fatal("Remove succeeded although the kind read failed")
	}
	if n := h.count(tableMemberships, "account_id = ? AND tenant_id = ?", id.String(), "acme"); n != 1 {
		t.Errorf("the membership row count is %d, want the row kept", n)
	}
	if n := h.count(tableAccounts, "id = ? AND status = ?", id.String(), statusActive); n != 1 {
		t.Errorf("the service account active row count is %d, want 1", n)
	}
	if events := h.bus.of(authn.EventMembershipChanged); len(events) != 0 {
		t.Errorf("the failed removal published %d membership event(s), want none", len(events))
	}
}

func TestRemoveAcceptsAnInvalidAccountIDAsUnknown(t *testing.T) {
	forEachDialect(t, func(t *testing.T, h *harness) {
		ctx := context.Background()
		keeper := h.user("keeper", "")
		if err := h.p.Put(ctx, authn.Membership{Account: keeper, Tenant: "acme", Active: true, Source: "admin"}); err != nil {
			t.Fatalf("joining the keeper: %v", err)
		}
		before := membershipRowOf(t, h, keeper, "acme")
		invalid := authn.AccountID("not an account id")

		if err := h.p.Remove(ctx, invalid, "acme"); err != nil {
			t.Errorf("Remove on an invalid account id gave %v, want nil", err)
		}
		if err := h.handle.Transaction(func(tx *gorm.DB) error {
			after, err := h.p.RemoveMembershipTx(ctx, tx, invalid, "acme")
			if err != nil {
				return err
			}
			if after != nil {
				t.Errorf("RemoveMembershipTx on an invalid account id returned an after closure, want nil")
			}
			return nil
		}); err != nil {
			t.Errorf("RemoveMembershipTx on an invalid account id gave %v, want nil", err)
		}
		membershipRowUnchanged(t, before, membershipRowOf(t, h, keeper, "acme"))
		if n := h.count(tableMemberships, "tenant_id = ?", "acme"); n != 1 {
			t.Errorf("the tenant holds %d membership row(s), want the keeper's one row unchanged", n)
		}
	})
}
