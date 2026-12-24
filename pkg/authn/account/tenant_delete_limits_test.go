package account

import (
	"context"
	"fmt"
	"testing"

	"github.com/vislake/speed/pkg/authn"
)

func TestRemoveTenantMembershipsExceedsTheBindLimit(t *testing.T) {
	forEachDialect(t, func(t *testing.T, h *harness) {
		const tenantID = "big"
		const members = 33000
		now := h.clock.read()
		rows := make([]membershipRow, 0, members)
		for i := range members {
			rows = append(rows, membershipRow{
				TenantID: tenantID, AccountID: fmt.Sprintf("big-%05d", i), Status: membershipActive,
				Source: authn.ReasonAdmin, CreatedAt: now, UpdatedAt: now,
			})
		}
		if err := h.handle.CreateInBatches(rows, 500).Error; err != nil {
			t.Fatalf("seeding %d memberships: %v", members, err)
		}

		after, err := removeTenantInTransaction(t, h, tenantID)
		if err != nil {
			t.Fatalf("RemoveTenantMembershipsTx over %d memberships: %v", members, err)
		}
		if n := h.count(tableMemberships, "tenant_id = ?", tenantID); n != 0 {
			t.Errorf("the tenant holds %d membership row(s), want none", n)
		}
		if after != nil {
			if err := after(context.Background()); err != nil {
				t.Fatalf("running the after closure: %v", err)
			}
		}
	})
}
