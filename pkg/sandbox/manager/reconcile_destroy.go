package manager

import "context"

// deletedTenants returns the identifiers of the tenants, among those that own
// a live row in rows, that have been deleted.
func (r *reconcileRound) deletedTenants(context.Context, []reconcileRow) map[string]bool {
	return nil
}

// destroyDeletedTenantSandbox is step 7: a live sandbox of a deleted tenant is
// destroyed.
func (r *reconcileRound) destroyDeletedTenantSandbox(context.Context, reconcileRow) error {
	return nil
}

// removeTombstone is step 8: a tombstone's compute instance is removed and the
// row deleted. It reports its own failure and returns nil.
func (r *reconcileRound) removeTombstone(context.Context, reconcileRow) error {
	return nil
}
