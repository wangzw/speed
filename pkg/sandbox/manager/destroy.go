package manager

import (
	"context"
	"errors"
	"fmt"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/sandbox"
)

// dbDestroyer is the destroyer over the sandboxes tables. It runs under the
// lease it takes over, so the revoking and the removal complete even when the
// caller's ctx ends.
type dbDestroyer struct{ m *manager }

func newDestroyer(m *manager) destroyer { return dbDestroyer{m: m} }

var _ destroyer = dbDestroyer{}

// destroy takes the lease over, turns the row into a tombstone, returns the
// slot of a running sandbox, stages the destroyed event, ends the running
// commands and removes the sandbox from the runtime. A row that already is a
// tombstone stages no event. Once Remove succeeds the row and its labels and
// commands are deleted; when it fails the tombstone stays for reconciliation to
// retry. A missing sandbox, and one whose lease another destroy took over,
// answer nil.
func (d dbDestroyer) destroy(ctx context.Context, ref sandboxRef) error {
	var finished int64
	held, err := d.m.leases.acquire(ctx, ref, leaseTakeover, "Destroy",
		func(tx *gorm.DB, row *sandboxRow) error {
			if row.State != rowStateDestroyed {
				if err := tx.Exec(`UPDATE `+sandboxesTable+` SET state = ?, published = NULL, resume_pending = ? `+
					`WHERE tenant_id = ? AND id = ?`, rowStateDestroyed, false, ref.TenantID, ref.ID).Error; err != nil {
					return fmt.Errorf("sandbox %s: marking the tombstone: %w", ref.ID, err)
				}
				if row.State == rowStateRunning {
					if err := d.m.slots.vacate(tx, ref.TenantID); err != nil {
						return err
					}
				}
				if err := d.m.stageStateEvent(tx, ref.TenantID, sandbox.EventStateDestroyed, ref.ID, ""); err != nil {
					return err
				}
			}
			n, err := d.m.stmts.finishCommands(tx, ref.TenantID, ref.ID, sandbox.ReasonDestroyed, nil)
			finished = n
			return err
		})
	if errors.Is(err, sandbox.ErrSandboxNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	d.m.recordCommandsFinished(ctx, sandbox.ReasonDestroyed, finished)

	start := d.m.clock.Now()
	removeErr := runtimeErr(ctx, d.m.runtime.Remove(held.Context(), ref.ID))
	d.m.recordRuntime(ctx, "remove", start, removeErr)

	var inTx func(tx *gorm.DB, row *sandboxRow) error
	if removeErr == nil {
		inTx = func(tx *gorm.DB, _ *sandboxRow) error { return d.deleteRows(tx, ref) }
	}
	releaseErr := held.Release(ctx, inTx)
	if removeErr != nil {
		if errors.Is(releaseErr, sandbox.ErrSandboxBusy) {
			return nil
		}
		return removeErr
	}
	if errors.Is(releaseErr, sandbox.ErrSandboxBusy) {
		return nil
	}
	return releaseErr
}

// deleteRows removes a sandbox row with its label and command rows.
func (d dbDestroyer) deleteRows(tx *gorm.DB, ref sandboxRef) error {
	for _, table := range []string{labelsTable, commandsTable} {
		if err := tx.Exec(`DELETE FROM `+table+` WHERE tenant_id = ? AND sandbox_id = ?`,
			ref.TenantID, ref.ID).Error; err != nil {
			return fmt.Errorf("sandbox %s: deleting rows of %s: %w", ref.ID, table, err)
		}
	}
	if err := tx.Exec(`DELETE FROM `+sandboxesTable+` WHERE tenant_id = ? AND id = ?`,
		ref.TenantID, ref.ID).Error; err != nil {
		return fmt.Errorf("sandbox %s: deleting the row: %w", ref.ID, err)
	}
	return nil
}

// Destroy removes the sandbox. A sandbox the caller cannot see, one that does
// not exist and one already removed all answer nil.
func (m *manager) Destroy(ctx context.Context, id string) (err error) {
	defer func() { m.recordOperation(ctx, "Destroy", err) }()
	tenantID, err := tenantOf(ctx)
	if err != nil {
		return err
	}
	return m.destroyer.destroy(ctx, sandboxRef{TenantID: tenantID, ID: id})
}
