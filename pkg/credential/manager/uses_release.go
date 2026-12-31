package manager

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/tenant"
)

// Release removes the holder row of h and its use rows in one transaction,
// moving the values issued to h into the revocations table, and then asks the
// revoker to revoke every revocation row of h; a failure there is logged and
// left to the renewal loop. It answers nil when there is no such holder and
// when the tenant has been deleted, in which case it changes nothing.
func (m *manager) Release(ctx context.Context, h credential.Holder) error {
	tenantID, err := tenantOf(ctx)
	if err != nil {
		return err
	}
	switch err = m.holdCheckTenant(ctx, tenantID); {
	case errors.Is(err, credential.ErrNotFound):
		return nil
	case err != nil:
		return err
	}
	var found bool
	err = m.transact(ctx, func(tx *gorm.DB) error {
		var txErr error
		found, txErr = m.releaseTransaction(tx, tenantID, h)
		return txErr
	})
	if err != nil || !found {
		return err
	}
	if err := m.revoker.revokeMarked(ctx, tenantID, revokeSelector{holder: h}); err != nil {
		m.logger.Warn("credential.manager: the values of a released holder were not revoked; the renewal loop retries them",
			slog.String("tenant_id", tenantID), slog.String("holder_kind", h.Kind), slog.String("holder_id", h.ID),
			slog.String("cause", err.Error()))
	}
	return nil
}

// releaseTransaction is the body of Release's transaction. It locks the holder
// row and then its use rows, clears their leases, moves their values into the
// revocations table, marks every revocation row of h to revoke and deletes the
// use rows and the holder row. The credential rows are read, never locked or
// written. It reports whether the holder existed.
func (m *manager) releaseTransaction(tx *gorm.DB, tenantID string, h credential.Holder) (bool, error) {
	var holders []holderRow
	if err := tx.Raw(holdSelectHolder+m.stmts.Lock, tenantID, h.Kind, h.ID).Scan(&holders).Error; err != nil {
		return false, fmt.Errorf("credential.manager: locking holder %s/%s: %w", h.Kind, h.ID, err)
	}
	if len(holders) == 0 {
		return false, nil
	}
	var uses []useRow
	if err := tx.Raw(holdSelectUses+m.stmts.Lock, tenantID, h.Kind, h.ID).Scan(&uses).Error; err != nil {
		return false, fmt.Errorf("credential.manager: locking the uses of holder %s/%s: %w", h.Kind, h.ID, err)
	}
	if err := tx.Exec(releaseClearLeases, tenantID, h.Kind, h.ID).Error; err != nil {
		return false, fmt.Errorf("credential.manager: clearing the leases of holder %s/%s: %w", h.Kind, h.ID, err)
	}
	if err := releaseMoveValues(tx, tenantID, uses); err != nil {
		return false, err
	}
	if err := tx.Exec(releaseMarkRevocations, true, tenantID, h.Kind, h.ID, false).Error; err != nil {
		return false, fmt.Errorf("credential.manager: marking the values of holder %s/%s to revoke: %w", h.Kind, h.ID, err)
	}
	if err := tx.Exec(releaseDeleteUses, tenantID, h.Kind, h.ID).Error; err != nil {
		return false, fmt.Errorf("credential.manager: deleting the uses of holder %s/%s: %w", h.Kind, h.ID, err)
	}
	if err := tx.Exec(releaseDeleteHolder, tenantID, h.Kind, h.ID).Error; err != nil {
		return false, fmt.Errorf("credential.manager: deleting holder %s/%s: %w", h.Kind, h.ID, err)
	}
	return true, nil
}

// releaseMoveValues writes one revocation row, not yet marked to revoke, for
// each use that holds a value of its own, with the kind and the state of the
// credential it was issued from. A use without a value writes nothing.
func releaseMoveValues(tx *gorm.DB, tenantID string, uses []useRow) error {
	var ids []string
	for _, u := range uses {
		if u.Value != "" && !slices.Contains(ids, u.CredentialID) {
			ids = append(ids, u.CredentialID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	var rows []credentialRow
	if err := tx.Raw(holdSelectCredentials, tenantID, ids).Scan(&rows).Error; err != nil {
		return fmt.Errorf("credential.manager: reading the credentials of the released uses: %w", err)
	}
	owners := make(map[string]credentialRow, len(rows))
	for _, r := range rows {
		owners[r.ID] = r
	}
	for _, u := range uses {
		if u.Value == "" {
			continue
		}
		owner := owners[u.CredentialID]
		rev := revocationRow{
			TenantID: tenant.ID(tenantID), ID: uuid.NewString(), CredentialID: u.CredentialID,
			HolderKind: u.HolderKind, HolderID: u.HolderID, Alias: u.Alias, Kind: owner.Kind,
			State: owner.Fields, Value: u.Value, ValueExpiresAt: u.ValueExpiresAt,
		}
		if err := tx.Create(&rev).Error; err != nil {
			return fmt.Errorf("credential.manager: moving the value of alias %q of holder %s/%s to revoke: %w",
				u.Alias, u.HolderKind, u.HolderID, err)
		}
	}
	return nil
}
