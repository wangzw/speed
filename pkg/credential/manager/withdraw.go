package manager

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/event"
)

// credentialHolders returns the holders that use the credential, each once,
// ordered by kind and then ID; none is an empty list. A use of a credential
// already deleted does not count. It takes no lock: a caller that changes the
// holders' sequences calls it before it locks the use rows.
func (m *manager) credentialHolders(tx *gorm.DB, tenantID, id string) ([]credential.Holder, error) {
	var rows []struct {
		HolderKind string `gorm:"column:holder_kind"`
		HolderID   string `gorm:"column:holder_id"`
	}
	err := tx.Raw(`SELECT DISTINCT holder_kind, holder_id FROM `+usesTable+
		` WHERE tenant_id = ? AND credential_id = ? AND credential_deleted = ? ORDER BY holder_kind, holder_id`,
		tenantID, id, false).Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("credential %s: reading its holders: %w", id, err)
	}
	out := make([]credential.Holder, 0, len(rows))
	for _, r := range rows {
		out = append(out, credential.Holder{Kind: r.HolderKind, ID: r.HolderID})
	}
	return out, nil
}

// credentialClearUseLeases clears the lease of each use row of the credential.
// The credential row's own lease is not touched.
func (m *manager) credentialClearUseLeases(tx *gorm.DB, tenantID, id string) error {
	err := tx.Exec(`UPDATE `+usesTable+` SET lease_holder = ?, lease_until = NULL WHERE tenant_id = ? AND credential_id = ?`,
		"", tenantID, id).Error
	if err != nil {
		return fmt.Errorf("credential %s: clearing the leases of its uses: %w", id, err)
	}
	return nil
}

// credentialWithdraw takes back what the credential has handed out. It moves
// the value issued to each holder, with the original's state of row, into the
// revocations table and clears the three value columns of that use row, then
// marks every revocation row of the credential, those earlier renewals left
// behind included, to be revoked. A kind without a renewer has no value to
// revoke, so nothing moves; a kind no enabled module declares is judged by
// whether the use row holds a value. The value the uses share stays on the
// credential row. The caller holds row's lock and has locked the holders it
// bumps, as the use rows are locked here.
func (m *manager) credentialWithdraw(tx *gorm.DB, row credentialRow) error {
	tenantID := string(row.TenantID)
	if kind, found := m.kinds.lookup(row.Kind); !found || kind.Renewer != nil {
		var uses []useRow
		err := tx.Raw(`SELECT * FROM `+usesTable+` WHERE tenant_id = ? AND credential_id = ? ORDER BY holder_kind, holder_id, alias`+
			m.stmts.Lock, tenantID, row.ID).Scan(&uses).Error
		if err != nil {
			return fmt.Errorf("credential %s: reading its uses: %w", row.ID, err)
		}
		for _, use := range uses {
			if use.Value == "" {
				continue
			}
			if err = m.credentialMoveValue(tx, row, use); err != nil {
				return err
			}
		}
	}
	err := tx.Exec(`UPDATE `+revocationsTable+` SET must_revoke = ? WHERE tenant_id = ? AND credential_id = ?`,
		true, tenantID, row.ID).Error
	if err != nil {
		return fmt.Errorf("credential %s: marking its revocations: %w", row.ID, err)
	}
	return nil
}

// credentialMoveValue writes the value of use into the revocations table and
// clears it from the use row.
func (m *manager) credentialMoveValue(tx *gorm.DB, row credentialRow, use useRow) error {
	id, err := uuid.NewV7()
	if err != nil {
		return fmt.Errorf("credential %s: generating a revocation ID: %w", row.ID, err)
	}
	moved := revocationRow{
		Model: row.Model, ID: id.String(), CredentialID: row.ID, HolderKind: use.HolderKind, HolderID: use.HolderID,
		Alias: use.Alias, Kind: row.Kind, State: row.Fields, Value: use.Value,
		ValueExpiresAt: use.ValueExpiresAt, MustRevoke: true,
	}
	if err = tx.Create(&moved).Error; err != nil {
		return fmt.Errorf("credential %s: moving a value to the revocations: %w", row.ID, err)
	}
	// The value column is sealed, so it is written through the model, which
	// seals it, and not through raw SQL.
	err = tx.Model(&useRow{}).
		Where("tenant_id = ? AND holder_kind = ? AND holder_id = ? AND alias = ?",
			row.TenantID, use.HolderKind, use.HolderID, use.Alias).
		Updates(map[string]any{"value": "", "value_issued_at": nil, "value_expires_at": nil}).Error
	if err != nil {
		return fmt.Errorf("credential %s: clearing a moved value: %w", row.ID, err)
	}
	return nil
}

// credentialWithdrawnEvent is the event that says holders lost the credential
// for reason, disabled or deleted.
func credentialWithdrawnEvent(tenantID, id, reason string, holders []credential.Holder) event.Event {
	return event.Event{
		Type:     credential.EventCredentialWithdrawn,
		TenantID: tenantID,
		Payload:  credential.CredentialWithdrawn{CredentialID: id, Reason: reason, Holders: holders},
	}
}

// credentialRevokeMarked asks the revoker to revoke what the credential's
// revocation rows mark. It runs once the transaction that marked them has
// committed. A failure is logged and left to the revocation loop.
func (m *manager) credentialRevokeMarked(ctx context.Context, tenantID, id string) {
	err := m.revoker.revokeMarked(context.WithoutCancel(ctx), tenantID, revokeSelector{credentialID: id})
	if err != nil {
		m.logger.Warn("credential.manager: marked values could not be revoked; the revocation loop retries them",
			slog.String("tenant", tenantID), slog.String("credential_id", id), slog.String("cause", err.Error()))
	}
}
