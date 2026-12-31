package manager

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/sandbox"
)

const (
	reconcileSuspendLostMessage   = "sandbox.manager: the compute instance is gone, the sandbox is now suspended"
	reconcileCommandLostMessage   = "sandbox.manager: a command was judged lost"
	reconcileCauseInstanceLost    = string(sandbox.SuspendInstanceLost)
	reconcileCauseForcedSuspended = "forced-suspend"
)

// suspendLostInstance is step 4: a running row whose compute instance is gone
// becomes suspended, its slot is given back, its running commands are
// finished as lost and the suspended event is staged, all in one
// transaction. A row that changed since the round read it is left alone.
func (r *reconcileRound) suspendLostInstance(ctx context.Context, row reconcileRow) error {
	m := r.m
	var ids []string
	var finished int64
	err := m.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		result := tx.Exec(`UPDATE `+sandboxesTable+` SET state = ?, suspend_reason = ?, suspended_at = `+m.stmts.Now+
			`, published = NULL, resume_pending = ?, generation = generation + 1, updated_at = `+m.stmts.Now+
			` WHERE tenant_id = ? AND id = ? AND generation = ? AND state = ?`,
			rowStateSuspended, reconcileCauseInstanceLost, false, row.TenantID, row.ID, row.Generation, rowStateRunning)
		if result.Error != nil {
			return fmt.Errorf("suspending the row: %w", result.Error)
		}
		if result.RowsAffected == 0 {
			return errReconcileRowChanged
		}
		if err := m.stageStateEvent(tx, row.TenantID, sandbox.EventStateSuspended, row.ID, sandbox.SuspendInstanceLost); err != nil {
			return err
		}
		if err := m.slots.vacate(tx, row.TenantID); err != nil {
			return fmt.Errorf("giving the slot back: %w", err)
		}
		var err error
		if ids, err = r.lockRunningCommands(tx, row, nil); err != nil {
			return err
		}
		if len(ids) == 0 {
			return nil
		}
		finished, err = m.stmts.finishCommands(tx, row.TenantID, row.ID, sandbox.ReasonLost, ids)
		return err
	})
	if err != nil {
		return err
	}
	r.logLostCommands(ctx, row.ID, ids, finished, reconcileCauseInstanceLost)
	m.logger.WarnContext(ctx, reconcileSuspendLostMessage,
		slog.String("sandbox_id", row.ID),
		slog.String("tenant_id", row.TenantID))
	r.did(ctx, reconcileStepSuspendLost, 1)
	return nil
}

// releaseSuspendedInstance is step 5: a suspended row whose compute instance
// still runs gets the instance released. The lease is taken only while the row
// is still the one the round read, and is handed back unchanged whether or not
// the release worked.
func (r *reconcileRound) releaseSuspendedInstance(ctx context.Context, row reconcileRow) error {
	m := r.m
	held, err := m.leases.acquire(ctx, row.ref(), leaseExclusive, reconcileStepRelease,
		func(_ *gorm.DB, current *sandboxRow) error {
			if current.Generation != row.Generation || current.State != rowStateSuspended {
				return errReconcileRowChanged
			}
			return nil
		})
	if err != nil {
		return err
	}
	start := m.clock.Now()
	releaseErr := m.runtime.Release(held.Context(), row.ID)
	m.recordRuntime(ctx, "release", start, releaseErr)
	if releaseErr != nil {
		releaseErr = runtimeErr(ctx, releaseErr)
	}
	handBackErr := held.Release(ctx, func(*gorm.DB, *sandboxRow) error { return nil })
	if releaseErr != nil {
		if handBackErr != nil && !errors.Is(handBackErr, sandbox.ErrSandboxBusy) {
			return errors.Join(releaseErr, handBackErr)
		}
		return releaseErr
	}
	if handBackErr != nil {
		return handBackErr
	}
	r.did(ctx, reconcileStepRelease, 1)
	return nil
}

// closeForcedSuspendCommands is step 6: a suspended row whose compute instance
// is gone has its running commands finished as lost. cmds are the running
// commands the round read; a command that appeared later is left for the next
// round, and the row itself is not changed.
func (r *reconcileRound) closeForcedSuspendCommands(ctx context.Context, row reconcileRow, cmds []commandRow) error {
	m := r.m
	read := make([]string, len(cmds))
	for i, c := range cmds {
		read[i] = c.ID
	}
	var ids []string
	var finished int64
	err := m.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var locked []string
		query := `SELECT id FROM ` + sandboxesTable +
			` WHERE tenant_id = ? AND id = ? AND generation = ? AND state = ?` + m.stmts.Lock
		if err := tx.Raw(query, row.TenantID, row.ID, row.Generation, rowStateSuspended).Scan(&locked).Error; err != nil {
			return fmt.Errorf("locking the row: %w", err)
		}
		if len(locked) == 0 {
			return errReconcileRowChanged
		}
		var err error
		if ids, err = r.lockRunningCommands(tx, row, read); err != nil {
			return err
		}
		if len(ids) == 0 {
			return nil
		}
		finished, err = m.stmts.finishCommands(tx, row.TenantID, row.ID, sandbox.ReasonLost, ids)
		return err
	})
	if err != nil {
		return err
	}
	r.logLostCommands(ctx, row.ID, ids, finished, reconcileCauseForcedSuspended)
	if finished > 0 {
		r.did(ctx, reconcileStepCommandsLost, 1)
	}
	return nil
}

// lockRunningCommands returns the ids of the running commands of one sandbox,
// locking them, restricted to within when that is not empty. A nil within
// means every running command; a non-nil empty one means none.
func (r *reconcileRound) lockRunningCommands(tx *gorm.DB, row reconcileRow, within []string) ([]string, error) {
	if within != nil && len(within) == 0 {
		return nil, nil
	}
	query := `SELECT id FROM ` + commandsTable + ` WHERE tenant_id = ? AND sandbox_id = ? AND state = ?`
	args := []any{row.TenantID, row.ID, rowCommandRunning}
	if len(within) > 0 {
		query += ` AND id IN ?`
		args = append(args, within)
	}
	var ids []string
	if err := tx.Raw(query+r.m.stmts.Lock, args...).Scan(&ids).Error; err != nil {
		return nil, fmt.Errorf("reading the running commands: %w", err)
	}
	return ids, nil
}

// logLostCommands records the commands one committed transaction finished as
// lost: one Warn per command and the finished-commands counter.
func (r *reconcileRound) logLostCommands(ctx context.Context, sandboxID string, ids []string, finished int64, cause string) {
	if finished <= 0 {
		return
	}
	for _, id := range ids {
		r.m.logger.WarnContext(ctx, reconcileCommandLostMessage,
			slog.String("sandbox_id", sandboxID),
			slog.String("command_id", id),
			slog.String("cause", cause))
	}
	r.m.recordCommandsFinished(ctx, sandbox.ReasonLost, finished)
}
