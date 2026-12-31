package manager

import (
	"context"
	"errors"
	"fmt"

	"gorm.io/gorm"
)

// reconcileStepRefreshCommands is the operation field of a failed command
// refresh.
const reconcileStepRefreshCommands = "refresh-commands"

// refreshAndPublish is step 10: a running row whose compute instance runs has
// its running commands refreshed and, when published is NULL or a resume is
// pending, its addresses written. cmds are the running commands the round
// read. The two parts run in turn and the write does not wait on the refresh
// succeeding.
func (r *reconcileRound) refreshAndPublish(ctx context.Context, row reconcileRow, cmds []commandRow) error {
	if len(cmds) > 0 {
		if _, err := r.m.refresher.refresh(ctx, row.sandbox(), cmds); err != nil {
			r.failed(ctx, row.ID, reconcileStepRefreshCommands, err)
		}
	}
	if row.Published != nil && !row.ResumePending {
		return nil
	}
	return r.ensurePublished(ctx, row)
}

// ensurePublished leases the row exclusively, asks the backend for the
// instance's addresses and writes what it reported, completing a pending
// resume. A row that is no longer the one the round read is left alone; a
// failed Ensure hands the lease back as it was and leaves the pending mark
// for the next round.
func (r *reconcileRound) ensurePublished(ctx context.Context, row reconcileRow) error {
	m := r.m
	held, err := m.leases.acquire(ctx, row.ref(), leaseExclusive, reconcileStepEnsurePublished,
		func(_ *gorm.DB, locked *sandboxRow) error {
			unchanged := locked.Published == nil || locked.ResumePending
			if locked.Generation != row.Generation || locked.State != rowStateRunning || !unchanged {
				return errReconcileRowChanged
			}
			return nil
		})
	if err != nil {
		return err
	}
	instance, err := held.Row().instance(held.Generation(), m.cfg.Supervisors)
	if err != nil {
		return errors.Join(err, held.Release(ctx, nil))
	}
	start := m.clock.Now()
	ensured, err := m.runtime.Ensure(held.Context(), instance)
	m.recordRuntime(ctx, "ensure", start, err)
	if err != nil {
		return errors.Join(runtimeErr(ctx, err), held.Release(ctx, nil))
	}
	err = held.Release(ctx, func(tx *gorm.DB, locked *sandboxRow) error {
		return m.writeEnsured(tx, locked, ensured)
	})
	if err != nil {
		return fmt.Errorf("writing what Ensure reported: %w", err)
	}
	r.did(ctx, reconcileStepEnsurePublished, 1)
	return nil
}
