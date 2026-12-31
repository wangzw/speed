package manager

import (
	"context"
	"fmt"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/sandbox"
)

// forcedSuspendCause is the cause logged for a command a forced suspend lost.
const forcedSuspendCause = "forced-suspend"

// Suspend releases the compute instance of a running sandbox and frees its
// slot. Suspending a suspended sandbox releases the instance again and changes
// nothing stored. With Force it also records the commands still running as
// lost. Suspending a running sandbox stages the suspended event in the same
// transaction as the row; a failed release does not take it back.
func (m *manager) Suspend(ctx context.Context, id string, opts sandbox.SuspendOptions) error {
	err := m.suspend(ctx, id, opts)
	m.recordOperation(ctx, "Suspend", err)
	return err
}

func (m *manager) suspend(ctx context.Context, id string, opts sandbox.SuspendOptions) error {
	tenantID, err := tenantOf(ctx)
	if err != nil {
		return err
	}
	row, err := m.readLiveSandbox(ctx, id)
	if err != nil {
		return err
	}
	if row.State == rowStateRunning {
		if err = m.refreshRunningCommands(ctx, row); err != nil {
			return err
		}
	}

	ref := sandboxRef{TenantID: tenantID, ID: id}
	lease, err := m.leases.acquire(ctx, ref, leaseExclusive, "Suspend",
		func(tx *gorm.DB, locked *sandboxRow) error {
			return m.suspendLockedRow(tx, locked, opts.Force)
		})
	if err != nil {
		return err
	}

	start := m.clock.Now()
	err = runtimeErr(ctx, m.runtime.Release(lease.Context(), id))
	m.recordRuntime(ctx, "release", start, err)
	if err != nil {
		// The row is already suspended. A failed hand-back leaves the lease to
		// expire on its own; the backend error is the one worth returning.
		_ = m.handBack(ctx, lease, nil)
		return fmt.Errorf("sandbox %s: releasing the compute instance: %w", id, err)
	}

	var lost []string
	var changed int64
	err = m.handBack(ctx, lease, func(tx *gorm.DB, _ *sandboxRow) error {
		if !opts.Force {
			return nil
		}
		var innerErr error
		lost, changed, innerErr = m.loseRunningCommands(tx, tenantID, id)
		return innerErr
	})
	if err != nil {
		return err
	}
	for _, commandID := range lost {
		m.logger.WarnContext(ctx, "sandbox command lost",
			"sandbox_id", id, "command_id", commandID, "cause", forcedSuspendCause)
	}
	m.recordCommandsFinished(ctx, sandbox.ReasonLost, changed)
	return nil
}

// handBack gives the lease back under a context that outlives the caller's.
func (m *manager) handBack(ctx context.Context, lease heldLease, inTx func(*gorm.DB, *sandboxRow) error) error {
	cleanup, cancel := m.cleanupContext(ctx)
	defer cancel()
	return lease.Release(cleanup, inTx)
}

// refreshRunningCommands asks the supervisor about the running commands of a
// running sandbox so that finished ones are stored before Suspend counts them.
// A failed ask is not an error: Suspend then judges by the stored rows.
func (m *manager) refreshRunningCommands(ctx context.Context, row sandboxRow) error {
	var running []commandRow
	err := m.db.WithContext(ctx).Where("sandbox_id = ? AND state = ?", row.ID, rowCommandRunning).
		Order("id").Find(&running).Error
	if err != nil {
		return fmt.Errorf("sandbox %s: reading running commands: %w", row.ID, err)
	}
	if len(running) == 0 {
		return nil
	}
	_, _ = m.refresher.refresh(ctx, row, running)
	return nil
}

// suspendLockedRow is Suspend's step inside the lease transaction, on the row
// as read under the lock.
func (m *manager) suspendLockedRow(tx *gorm.DB, row *sandboxRow, force bool) error {
	switch row.State {
	case rowStateSuspended:
		return nil
	case rowStateRunning:
	default:
		return fmt.Errorf("%w: %s", sandbox.ErrSandboxNotFound, row.ID)
	}
	tenantID := string(row.TenantID)

	var running int64
	err := tx.Model(&commandRow{}).
		Where("tenant_id = ? AND sandbox_id = ? AND state = ?", tenantID, row.ID, rowCommandRunning).
		Count(&running).Error
	if err != nil {
		return fmt.Errorf("sandbox %s: counting running commands: %w", row.ID, err)
	}
	if running > 0 && !force {
		return fmt.Errorf("%w: sandbox %s has %d running", sandbox.ErrCommandsRunning, row.ID, running)
	}

	reason := sandbox.SuspendRequested
	if force {
		reason = sandbox.SuspendForced
	}
	now := m.clock.Now().UnixMilli()
	err = tx.Model(&sandboxRow{}).Where("tenant_id = ? AND id = ?", tenantID, row.ID).Updates(map[string]any{
		"state":          rowStateSuspended,
		"suspend_reason": string(reason),
		"suspended_at":   now,
		"published":      nil,
		"resume_pending": false,
		"updated_at":     now,
	}).Error
	if err != nil {
		return fmt.Errorf("sandbox %s: marking suspended: %w", row.ID, err)
	}
	if err = m.stageStateEvent(tx, tenantID, sandbox.EventStateSuspended, row.ID, reason); err != nil {
		return err
	}
	if err = m.slots.vacate(tx, tenantID); err != nil {
		return fmt.Errorf("sandbox %s: vacating the slot: %w", row.ID, err)
	}
	return nil
}

// loseRunningCommands records the commands still running in the sandbox as
// lost and returns their IDs and how many rows changed.
func (m *manager) loseRunningCommands(tx *gorm.DB, tenantID, sandboxID string) ([]string, int64, error) {
	var ids []string
	err := tx.Raw(`SELECT id FROM `+commandsTable+
		` WHERE tenant_id = ? AND sandbox_id = ? AND state = ? ORDER BY id`+m.stmts.Lock,
		tenantID, sandboxID, rowCommandRunning).Scan(&ids).Error
	if err != nil {
		return nil, 0, fmt.Errorf("sandbox %s: reading running commands: %w", sandboxID, err)
	}
	if len(ids) == 0 {
		return nil, 0, nil
	}
	changed, err := m.stmts.finishCommands(tx, tenantID, sandboxID, sandbox.ReasonLost, ids)
	if err != nil {
		return nil, 0, err
	}
	return ids, changed, nil
}
