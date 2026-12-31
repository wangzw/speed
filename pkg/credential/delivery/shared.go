package delivery

import (
	"context"
	"fmt"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/tenant"
)

// tenantOf returns the tenant the context carries. A context without one
// answers an error that wraps ErrNotFound.
func tenantOf(ctx context.Context) (string, error) {
	id, ok := tenant.FromContext(ctx)
	if !ok {
		return "", fmt.Errorf("%w: the context carries no tenant", ErrNotFound)
	}
	return string(id), nil
}

// readPlan reads the plan row of env in tenantID, filtering by tenant_id
// itself, and decodes the plan. found is false when the environment has no row
// or its row has never held a plan, that is its plan_version is zero; row is
// then the row that was read, the zero row when there is none. A plan that
// does not decode is an internal error and wraps no sentinel.
func (d *deliverer) readPlan(tx *gorm.DB, tenantID string, env Environment) (row planRow, p Plan, found bool, err error) {
	var rows []planRow
	if err = tx.Where("tenant_id = ? AND kind = ? AND id = ?", tenantID, env.Kind, env.ID).
		Limit(1).Find(&rows).Error; err != nil {
		return planRow{}, Plan{}, false, fmt.Errorf("credential.delivery: reading the plan of %s:%s: %w", env.Kind, env.ID, err)
	}
	if len(rows) == 0 {
		return planRow{}, Plan{}, false, nil
	}
	row = rows[0]
	if row.PlanVersion == 0 {
		return row, Plan{}, false, nil
	}
	if p, err = decodePlan(row.Plan); err != nil {
		return planRow{}, Plan{}, false, fmt.Errorf("credential.delivery: the plan of %s:%s: %w", env.Kind, env.ID, err)
	}
	return row, p, true, nil
}
