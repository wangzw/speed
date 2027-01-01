package manager

import (
	"context"
	"errors"
	"log/slog"

	"github.com/vislake/speed/pkg/sandbox"
	"github.com/vislake/speed/pkg/tenant"
)

const (
	reconcileDeletedTenantMessage = "sandbox.manager: destroyed a sandbox of a deleted tenant"
	reconcileTombstoneMessage     = "sandbox.manager: a tombstone's compute instance keeps failing to be removed"
)

// deletedTenants returns the identifiers of the tenants, among those that own
// a live row in rows, that have been deleted. Each tenant is asked once. A
// tenant the roster does not know, or whose lookup fails, is not deleted; a
// failed lookup is reported once per live sandbox of the tenant that nobody
// holds.
func (r *reconcileRound) deletedTenants(ctx context.Context, rows []reconcileRow) map[string]bool {
	if r.m.catalog == nil {
		return nil
	}
	var order []string
	byTenant := make(map[string][]reconcileRow)
	for _, row := range rows {
		if row.State == rowStateDestroyed {
			continue
		}
		if _, ok := byTenant[row.TenantID]; !ok {
			order = append(order, row.TenantID)
		}
		byTenant[row.TenantID] = append(byTenant[row.TenantID], row)
	}
	deleted := make(map[string]bool)
	for _, id := range order {
		t, found, err := r.m.catalog.Get(ctx, tenant.ID(id))
		if err != nil {
			for _, row := range byTenant[id] {
				if !row.Held {
					r.failed(ctx, row.ID, reconcileStepDestroyTenantDelete, err)
				}
			}
			continue
		}
		if found && t.Status == tenant.StatusDeleted {
			deleted[id] = true
		}
	}
	return deleted
}

// destroyDeletedTenantSandbox is step 7: a live sandbox of a deleted tenant is
// destroyed.
func (r *reconcileRound) destroyDeletedTenantSandbox(ctx context.Context, row reconcileRow) error {
	if err := r.m.destroyer.destroy(ctx, row.ref()); err != nil {
		return err
	}
	r.m.logger.InfoContext(ctx, reconcileDeletedTenantMessage,
		slog.String("sandbox_id", row.ID),
		slog.String("tenant_id", row.TenantID))
	r.did(ctx, reconcileStepDestroyTenantDelete, 1)
	return nil
}

// removeTombstone is step 8: a tombstone's compute instance is removed and the
// row deleted. It reports its own failure and returns nil.
func (r *reconcileRound) removeTombstone(ctx context.Context, row reconcileRow) error {
	m := r.m
	ref := row.ref()
	err := m.destroyer.destroy(ctx, ref)
	if err == nil {
		m.recon.clearTombstoneFailure(ref)
		r.did(ctx, reconcileStepRemoveTombstone, 1)
		return nil
	}
	if errors.Is(ctx.Err(), context.Canceled) || errors.Is(err, sandbox.ErrSandboxBusy) || errors.Is(err, sandbox.ErrSandboxNotFound) ||
		errors.Is(err, errReconcileRowChanged) {
		r.failed(ctx, row.ID, reconcileStepRemoveTombstone, err)
		return nil
	}
	m.logger.WarnContext(ctx, reconcileTombstoneMessage,
		slog.String("sandbox_id", row.ID),
		slog.Int("attempts", m.recon.addTombstoneFailure(ref)),
		slog.String("cause", err.Error()))
	return nil
}
