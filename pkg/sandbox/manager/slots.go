package manager

import (
	"context"
	"fmt"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/sandbox"
)

// dbSlots is the slotKeeper over the sandbox_slots table. The table is not
// tenant scoped, so its statements carry no tenant column and run the same
// under tenant.CrossTenant. Limits are read on every occupation and never
// cached.
type dbSlots struct{ m *manager }

func newSlotKeeper(m *manager) slotKeeper { return dbSlots{m: m} }

// occupy takes one slot of the deployment and then one of the tenant inside
// tx. It neither commits nor rolls back: on any error the caller rolls the
// whole transaction back, which returns a slot already taken.
func (s dbSlots) occupy(ctx context.Context, tx *gorm.DB, tenantID string) error {
	deploymentLimit, err := s.m.tunables.maxSandboxes(ctx)
	if err != nil {
		return fmt.Errorf("sandbox.manager: reading the deployment sandbox limit: %w: %w",
			sandbox.ErrRuntimeUnavailable, err)
	}
	tenantLimit, err := s.m.tunables.tenantMaxSandboxes(ctx, tenantID)
	if err != nil {
		return fmt.Errorf("sandbox.manager: reading the sandbox limit of tenant %s: %w: %w",
			tenantID, sandbox.ErrRuntimeUnavailable, err)
	}
	if err = s.take(tx, deploymentScope, deploymentLimit, sandbox.ErrCapacityExceeded); err != nil {
		return err
	}
	return s.take(tx, tenantID, tenantLimit, sandbox.ErrQuotaExceeded)
}

// take adds one to the count of scope, creating the row on first use. A limit
// of zero is no limit; a count already at the limit answers full.
func (s dbSlots) take(tx *gorm.DB, scope string, limit int64, full error) error {
	create := tx.Exec(`INSERT INTO `+slotsTable+` (scope, running) VALUES (?, 0) ON CONFLICT (scope) DO NOTHING`, scope)
	if create.Error != nil {
		return fmt.Errorf("sandbox.manager: creating the slot row of scope %q: %w", scope, create.Error)
	}
	query := `UPDATE ` + slotsTable + ` SET running = running + 1 WHERE scope = ?`
	args := []any{scope}
	if limit != 0 {
		query += ` AND running < ?`
		args = append(args, limit)
	}
	result := tx.Exec(query, args...)
	if result.Error != nil {
		return fmt.Errorf("sandbox.manager: taking a slot of scope %q: %w", scope, result.Error)
	}
	if result.RowsAffected == 0 {
		return full
	}
	return nil
}

// vacate gives back one slot of the deployment and then one of the tenant. A
// missing row or a count already at zero is not an error and creates nothing;
// reconciliation corrects any drift.
func (s dbSlots) vacate(tx *gorm.DB, tenantID string) error {
	for _, scope := range []string{deploymentScope, tenantID} {
		result := tx.Exec(`UPDATE `+slotsTable+` SET running = running - 1 WHERE scope = ? AND running > 0`, scope)
		if result.Error != nil {
			return fmt.Errorf("sandbox.manager: giving back a slot of scope %q: %w", scope, result.Error)
		}
	}
	return nil
}
