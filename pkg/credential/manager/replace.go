package manager

import (
	"context"
	"fmt"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/event"
)

// Replace swaps the original of a value or signing credential in the tenant of
// ctx for fields and returns its view. In one transaction it stores the new
// original at the next version, makes the credential valid again, drops the
// old original's account, deadline and expiry notice, clears the shared value,
// the leases, the failure count, the next attempt, the last error and the
// failure notice of the credential row and of each use row, moves the values
// issued to the holders with the old original's state to the revocations
// table, marks all the credential's revocation rows to be revoked, raises the
// change sequence of each holder and stages credential.EventCredentialChanged;
// the revoker runs once the transaction has committed. The shared value is
// not revoked. A disabled credential stays disabled. It answers an error
// wrapping credential.ErrNotFound when ctx carries no tenant or the credential
// does not exist or is being deleted, ErrUnknownKind when no enabled module
// declares its kind, and ErrInvalidSpec for a directory credential, a
// credential of an authorization or fields its kind does not accept; a
// refusal of the kind's Signer.Check that wraps a sentinel is returned as it
// is. Any other error is internal and wraps no sentinel.
func (m *manager) Replace(ctx context.Context, id string, fields map[string][]byte) (credential.Credential, error) {
	tenantID, err := tenantOf(ctx)
	if err != nil {
		return credential.Credential{}, err
	}
	if err = m.replaceCheck(ctx, tenantID, id, fields); err != nil {
		return credential.Credential{}, err
	}
	encoded, err := credentialEncodeFields(fields)
	if err != nil {
		return credential.Credential{}, err
	}
	var row credentialRow
	err = m.transact(ctx, func(tx *gorm.DB) error {
		var txErr error
		if row, txErr = m.credentialLockLive(tx, tenantID, id); txErr != nil {
			return txErr
		}
		holders, txErr := m.credentialHolders(tx, tenantID, id)
		if txErr != nil {
			return txErr
		}
		if txErr = m.changes.bump(tx, tenantID, holders); txErr != nil {
			return txErr
		}
		if txErr = m.credentialWithdraw(tx, row); txErr != nil {
			return txErr
		}
		if txErr = m.replaceResetUses(tx, tenantID, id); txErr != nil {
			return txErr
		}
		if txErr = m.replaceStore(tx, &row, encoded); txErr != nil {
			return txErr
		}
		return m.changes.stage(tx, replaceChangedEvent(tenantID, id, row.Version, holders))
	})
	if err != nil {
		return credential.Credential{}, credentialFail(id, "replacing its original", err)
	}
	m.credentialRevokeMarked(ctx, tenantID, id)
	return m.credentialView(ctx, row), nil
}

// replaceCheck answers the error Replace refuses fields with for the
// credential of tenantID and id, nil when the replacement may go ahead. It
// reads the row without a lock: the kind, the form, the provider and the owner
// it judges by never change.
func (m *manager) replaceCheck(ctx context.Context, tenantID, id string, fields map[string][]byte) error {
	row, err := m.queryRow(ctx, tenantID, id)
	if err != nil {
		return err
	}
	kind, found := m.kinds.lookup(row.Kind)
	if !found {
		return fmt.Errorf("%w: credential %s is of kind %q", credential.ErrUnknownKind, id, row.Kind)
	}
	if kind.Form != credential.FormValue && kind.Form != credential.FormSigning {
		return fmt.Errorf("%w: credential %s of kind %s has no original to replace", credential.ErrInvalidSpec,
			id, kind.Name)
	}
	if kind.Auth || row.Provider != "" {
		return fmt.Errorf("%w: credential %s came from an authorization and is replaced only by authorizing again",
			credential.ErrInvalidSpec, id)
	}
	return m.credentialCheckOriginal(ctx, kind, tenantID, credential.Owner{User: row.OwnerUser}, fields)
}

// replaceResetUses clears the lease, the failure count, the next attempt, the
// last error and the failure notice of each use row of the credential.
func (m *manager) replaceResetUses(tx *gorm.DB, tenantID, id string) error {
	err := tx.Exec(`UPDATE `+usesTable+` SET lease_holder = ?, lease_until = NULL, attempts = ?, next_attempt_at = NULL, `+
		`last_error = ?, failure_notified = ? WHERE tenant_id = ? AND credential_id = ?`,
		"", 0, "", false, tenantID, id).Error
	if err != nil {
		return fmt.Errorf("credential %s: resetting its uses: %w", id, err)
	}
	return nil
}

// replaceStore writes the encoded new original into row, which tx has locked,
// with the columns a new original resets, and into row's copy in memory.
func (m *manager) replaceStore(tx *gorm.DB, row *credentialRow, fields string) error {
	row.Fields, row.Version, row.State, row.InvalidReason = fields, row.Version+1, string(credential.StateValid), ""
	row.Account, row.ExpiresAt, row.ExpiryNotified = "", nil, nil
	row.Value, row.ValueIssuedAt, row.ValueExpiresAt = "", nil, nil
	row.LeaseHolder, row.LeaseUntil = "", nil
	row.Attempts, row.NextAttemptAt, row.LastError, row.FailureNotified = 0, nil, "", false
	row.UpdatedAt = m.clock.Now().UnixMilli()
	// The fields and value columns are sealed, so they are written through the
	// model, which seals them, and not through raw SQL.
	err := tx.Model(&credentialRow{}).
		Where("tenant_id = ? AND id = ?", row.TenantID, row.ID).
		Updates(map[string]any{
			"fields": row.Fields, "version": row.Version, "state": row.State, "invalid_reason": "",
			"account": "", "expires_at": nil, "expiry_notified": nil,
			"value": "", "value_issued_at": nil, "value_expires_at": nil,
			"lease_holder": "", "lease_until": nil,
			"attempts": 0, "next_attempt_at": nil, "last_error": "", "failure_notified": false,
			"updated_at": row.UpdatedAt,
		}).Error
	if err != nil {
		return fmt.Errorf("credential %s: storing the new original: %w", row.ID, err)
	}
	return nil
}

// replaceChangedEvent is the event that says the original of the credential
// changed to version, which holders use.
func replaceChangedEvent(tenantID, id string, version int64, holders []credential.Holder) event.Event {
	return event.Event{
		Type:     credential.EventCredentialChanged,
		TenantID: tenantID,
		Payload:  credential.CredentialChanged{CredentialID: id, Version: version, Holders: holders},
	}
}
