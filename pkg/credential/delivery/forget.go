package delivery

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"gorm.io/gorm"
)

// Forget releases env from the core and then deletes its delivery rows and its
// plan row. A kind with no registered carrier is refused before the core is
// asked. The core is asked before anything is deleted and its error is
// returned as it is, with the rows untouched. An environment with no plan is
// released all the same. It does not reach the carrier: the environment no
// longer exists.
func (d *deliverer) Forget(ctx context.Context, env Environment) error {
	tenantID, err := tenantOf(ctx)
	if err != nil {
		return err
	}
	if _, ok := d.carriers.carrier(env.Kind); !ok {
		return fmt.Errorf("%w: no carrier of kind %q is registered", ErrUnsupported, env.Kind)
	}
	if err = d.uses.Release(ctx, env); err != nil {
		return err
	}
	row, _, found, err := d.readPlan(d.db.WithContext(ctx), tenantID, env)
	if err != nil {
		return err
	}
	if !found && row.Kind == "" {
		return nil
	}

	lease, err := d.leases.acquire(ctx, env, true)
	switch {
	case errors.Is(err, ErrNotFound):
		return nil
	case err != nil:
		return fmt.Errorf("credential.delivery: taking the lease of %s:%s: %w", env.Kind, env.ID, err)
	}
	err = d.forgetInLease(lease, tenantID, env)
	if releaseErr := lease.release(ctx); releaseErr != nil {
		d.logger.WarnContext(ctx, "credential.delivery: the environment lease could not be released",
			slog.String("kind", env.Kind), slog.String("environment_id", env.ID), slog.String("cause", releaseErr.Error()))
	}
	return err
}

// forgetInLease deletes the delivery rows and the plan row of env in one
// transaction that checks the lease first.
func (d *deliverer) forgetInLease(lease heldLease, tenantID string, env Environment) error {
	ctx := lease.leaseContext()
	owner := env.Kind + ":" + env.ID
	match := "tenant_id = ? AND kind = ? AND id = ?"
	err := d.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if checkErr := lease.check(tx); checkErr != nil {
			return fmt.Errorf("credential.delivery: forgetting %s: %w", owner, checkErr)
		}
		if deleted := tx.Where(match, tenantID, env.Kind, env.ID).Delete(&deliveryRow{}); deleted.Error != nil {
			return fmt.Errorf("credential.delivery: deleting the deliveries of %s: %w", owner, deleted.Error)
		}
		if deleted := tx.Where(match, tenantID, env.Kind, env.ID).Delete(&planRow{}); deleted.Error != nil {
			return fmt.Errorf("credential.delivery: deleting the plan of %s: %w", owner, deleted.Error)
		}
		return nil
	})
	if err != nil && !errors.Is(err, errLeaseLost) && ctx.Err() != nil {
		return fmt.Errorf("%w: %w", errLeaseLost, err)
	}
	return err
}
