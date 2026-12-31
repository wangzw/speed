package delivery

import (
	"context"
	"fmt"

	"github.com/vislake/speed/pkg/tenant"
)

// Sync asks for a rewrite on env's plan row without taking the lease, so that
// whichever convergence comes next rewrites every row, then converges env in
// the foreground. A rewrite this call does not get to make is left to the
// convergence loop.
func (d *deliverer) Sync(ctx context.Context, env Environment) error {
	tenantID, err := tenantOf(ctx)
	if err != nil {
		return err
	}
	result := d.db.WithContext(tenant.CrossTenant(ctx)).Model(&planRow{}).
		Where("tenant_id = ? AND kind = ? AND id = ? AND plan_version > 0", tenantID, env.Kind, env.ID).
		Update("rewrite", true)
	if result.Error != nil {
		return fmt.Errorf("credential.delivery: asking for a rewrite of %s:%s: %w", env.Kind, env.ID, result.Error)
	}
	if result.RowsAffected == 0 {
		return nil
	}
	return d.converger.converge(ctx, env, true)
}
