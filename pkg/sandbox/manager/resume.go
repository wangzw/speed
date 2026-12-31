package manager

import (
	"context"
	"errors"
	"fmt"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/sandbox"
)

// Resume makes a suspended sandbox run again and refreshes the addresses of a
// running one.
func (m *manager) Resume(ctx context.Context, id string) error {
	err := m.resumeStored(ctx, id)
	m.recordOperation(ctx, "Resume", err)
	return err
}

// resumeStored is Resume without the sandbox.operations record, for callers
// that record their own operation.
func (m *manager) resumeStored(ctx context.Context, id string) error {
	tenantID, err := tenantOf(ctx)
	if err != nil {
		return err
	}
	transitioned := false
	lease, err := m.leases.acquire(ctx, sandboxRef{TenantID: tenantID, ID: id}, leaseExclusive, "Resume",
		func(tx *gorm.DB, row *sandboxRow) error {
			var inTxErr error
			transitioned, inTxErr = m.resumeInTx(ctx, tx, tenantID, row)
			return inTxErr
		})
	if err != nil {
		return err
	}

	ensured, ensureErr := m.ensureResumed(ctx, lease)

	cleanup, cancel := m.cleanupContext(ctx)
	defer cancel()
	releaseErr := lease.Release(cleanup, func(tx *gorm.DB, row *sandboxRow) error {
		if ensureErr != nil {
			if !transitioned {
				return nil
			}
			return m.undoResume(tx, tenantID, row)
		}
		return m.writeEnsured(tx, row, ensured)
	})
	switch {
	case errors.Is(releaseErr, sandbox.ErrSandboxBusy):
		return fmt.Errorf("%w: sandbox %s was taken over while it resumed", sandbox.ErrSandboxBusy, id)
	case releaseErr != nil && ensureErr != nil:
		return errors.Join(ensureErr, releaseErr)
	case releaseErr != nil:
		return fmt.Errorf("sandbox %s: handing back the lease after resuming: %w", id, releaseErr)
	}
	if ensureErr == nil {
		m.calls.start(tenantID, id)
	}
	return ensureErr
}

// resumeInTx runs on the locked row and marks the resume pending. It reports
// whether this call moved the row from suspended to running.
func (m *manager) resumeInTx(ctx context.Context, tx *gorm.DB, tenantID string, row *sandboxRow) (bool, error) {
	switch row.State {
	case rowStateRunning:
		return false, m.updateSandbox(tx, tenantID, row.ID, map[string]any{"resume_pending": true})
	case rowStateSuspended:
	default:
		return false, fmt.Errorf("%w: %s", sandbox.ErrSandboxNotFound, row.ID)
	}
	if err := revalidateStoredDeclaration(*row, m.cfg, m.runtime.Capabilities()); err != nil {
		return false, err
	}
	if err := m.slots.occupy(ctx, tx, tenantID); err != nil {
		return false, err
	}
	err := m.updateSandbox(tx, tenantID, row.ID, map[string]any{
		"state":          rowStateRunning,
		"resume_pending": true,
		"updated_at":     m.clock.Now().UnixMilli(),
	})
	return err == nil, err
}

// ensureResumed asks the backend to run the instance under the lease and
// returns what the backend reports about it.
func (m *manager) ensureResumed(ctx context.Context, lease heldLease) (sandbox.EnsureResult, error) {
	inst, err := lease.Row().instance(lease.Generation(), m.cfg.Supervisors)
	if err != nil {
		return sandbox.EnsureResult{}, err
	}
	start := m.clock.Now()
	ensured, err := m.runtime.Ensure(lease.Context(), inst)
	err = runtimeErr(ctx, err)
	m.recordRuntime(ctx, "ensure", start, err)
	return ensured, err
}

// undoResume puts a row this call resumed back to suspended, clears its pending
// resume and returns its slot; the suspend reason and time stay as they were.
func (m *manager) undoResume(tx *gorm.DB, tenantID string, row *sandboxRow) error {
	err := m.updateSandbox(tx, tenantID, row.ID, map[string]any{
		"state":          rowStateSuspended,
		"published":      nil,
		"resume_pending": false,
		"updated_at":     m.clock.Now().UnixMilli(),
	})
	if err != nil {
		return err
	}
	return m.slots.vacate(tx, tenantID)
}

// writeEnsured stores what a successful Ensure reported on row, the row as the
// hand-back transaction read it. The addresses are written as given, an empty
// list as an empty list, not left NULL. The architecture is written only while
// the row has none and the backend named one. A row with a pending resume has
// the resumed event staged in the same transaction and the mark cleared.
func (m *manager) writeEnsured(tx *gorm.DB, row *sandboxRow, ensured sandbox.EnsureResult) error {
	text, err := encodeColumnList("published", ensured.Ports)
	if err != nil {
		return err
	}
	columns := map[string]any{
		"published":  text,
		"updated_at": m.clock.Now().UnixMilli(),
	}
	if row.Arch == "" && ensured.Arch != "" {
		columns["arch"] = ensured.Arch
	}
	if row.ResumePending {
		columns["resume_pending"] = false
	}
	tenantID := string(row.TenantID)
	if err = m.updateSandbox(tx, tenantID, row.ID, columns); err != nil {
		return err
	}
	if !row.ResumePending {
		return nil
	}
	return m.stageStateEvent(tx, tenantID, sandbox.EventStateResumed, row.ID, "")
}

// updateSandbox writes columns of one sandbox row inside a lease transaction,
// naming the tenant itself because that transaction is not tenant-filtered.
func (m *manager) updateSandbox(tx *gorm.DB, tenantID, id string, columns map[string]any) error {
	err := tx.Model(&sandboxRow{}).Where("tenant_id = ? AND id = ?", tenantID, id).Updates(columns).Error
	if err != nil {
		return fmt.Errorf("sandbox %s: updating the row: %w", id, err)
	}
	return nil
}
