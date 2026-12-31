package manager

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/credential"
)

// Update changes the name, description and unattended permission of a
// credential in the tenant of ctx that the patch gives, and returns its view.
// A field the patch leaves nil stays as it is, and a patch that gives none
// changes no column. The uses, the values, the original and the change
// sequences are not touched. It answers an error wrapping
// credential.ErrNotFound when ctx carries no tenant or the credential does not
// exist or is being deleted, ErrInvalidSpec for a name that is empty or too
// long or a description that is too long, and ErrNameTaken when the owner has
// another credential of that name. Any other error is internal and wraps no
// sentinel.
func (m *manager) Update(ctx context.Context, id string, p credential.Patch) (credential.Credential, error) {
	tenantID, err := tenantOf(ctx)
	if err != nil {
		return credential.Credential{}, err
	}
	if p.Name != nil {
		if err = credentialCheckName(*p.Name); err != nil {
			return credential.Credential{}, err
		}
	}
	if p.Description != nil {
		if err = credentialCheckDescription(*p.Description); err != nil {
			return credential.Credential{}, err
		}
	}
	var row credentialRow
	err = m.transact(ctx, func(tx *gorm.DB) error {
		var txErr error
		if row, txErr = m.credentialLockLive(tx, tenantID, id); txErr != nil {
			return txErr
		}
		return m.credentialApplyPatch(tx, &row, p)
	})
	if err != nil {
		return credential.Credential{}, credentialFail(id, "updating the row", err)
	}
	return m.credentialView(ctx, row), nil
}

// credentialApplyPatch writes the fields p gives into row, which tx has
// locked, and into row's copy in memory.
func (m *manager) credentialApplyPatch(tx *gorm.DB, row *credentialRow, p credential.Patch) error {
	if p.Name == nil && p.Description == nil && p.Unattended == nil {
		return nil
	}
	now := m.clock.Now().UnixMilli()
	assignments := []string{"updated_at = ?"}
	args := []any{now}
	if p.Name != nil {
		if *p.Name != row.Name {
			var n int64
			err := tx.Raw(`SELECT COUNT(*) FROM `+credentialsTable+
				` WHERE tenant_id = ? AND owner_user = ? AND name = ? AND id <> ?`,
				row.TenantID, row.OwnerUser, *p.Name, row.ID).Scan(&n).Error
			if err != nil {
				return fmt.Errorf("credential %s: reading the names of its owner: %w", row.ID, err)
			}
			if n > 0 {
				return fmt.Errorf("%w: the owner already has a credential named %q", credential.ErrNameTaken, *p.Name)
			}
		}
		assignments, args = append(assignments, "name = ?"), append(args, *p.Name)
		row.Name = *p.Name
	}
	if p.Description != nil {
		assignments, args = append(assignments, "description = ?"), append(args, *p.Description)
		row.Description = *p.Description
	}
	if p.Unattended != nil {
		assignments, args = append(assignments, "unattended = ?"), append(args, *p.Unattended)
		row.Unattended = *p.Unattended
	}
	row.UpdatedAt = now
	err := tx.Exec(`UPDATE `+credentialsTable+` SET `+strings.Join(assignments, ", ")+` WHERE tenant_id = ? AND id = ?`,
		append(args, row.TenantID, row.ID)...).Error
	if errors.Is(err, gorm.ErrDuplicatedKey) {
		return fmt.Errorf("%w: another credential of the owner took the name", credential.ErrNameTaken)
	}
	return err
}

// Disable stops handing a credential out. In one transaction it sets the
// disabled flag, clears the lease of each use row, moves the values issued to
// the holders to the revocations table, marks all the credential's revocation
// rows to be revoked, raises the change sequence of each holder and stages
// credential.EventCredentialWithdrawn; the revoker runs once the transaction
// has committed. The value the uses share stays and is not revoked. A
// credential that is already disabled is left as it is. It answers an error
// wrapping credential.ErrNotFound as Update does. Any other error is internal
// and wraps no sentinel.
func (m *manager) Disable(ctx context.Context, id string) error {
	tenantID, err := tenantOf(ctx)
	if err != nil {
		return err
	}
	changed := false
	err = m.transact(ctx, func(tx *gorm.DB) error {
		row, txErr := m.credentialLockLive(tx, tenantID, id)
		if txErr != nil || row.Disabled {
			return txErr
		}
		changed = true
		holders, txErr := m.credentialHolders(tx, tenantID, id)
		if txErr != nil {
			return txErr
		}
		if txErr = m.changes.bump(tx, tenantID, holders); txErr != nil {
			return txErr
		}
		txErr = tx.Exec(`UPDATE `+credentialsTable+` SET disabled = ? WHERE tenant_id = ? AND id = ?`,
			true, tenantID, id).Error
		if txErr != nil {
			return txErr
		}
		if txErr = m.credentialClearUseLeases(tx, tenantID, id); txErr != nil {
			return txErr
		}
		if txErr = m.credentialWithdraw(tx, row); txErr != nil {
			return txErr
		}
		return m.changes.stage(tx, credentialWithdrawnEvent(tenantID, id, "disabled", holders))
	})
	if err != nil {
		return credentialFail(id, "disabling it", err)
	}
	if changed {
		m.credentialRevokeMarked(ctx, tenantID, id)
	}
	return nil
}

// Enable hands a disabled credential out again and raises the change sequence
// of each holder. A credential that is not disabled is left as it is. It
// answers an error wrapping credential.ErrNotFound as Update does. Any other
// error is internal and wraps no sentinel.
func (m *manager) Enable(ctx context.Context, id string) error {
	tenantID, err := tenantOf(ctx)
	if err != nil {
		return err
	}
	err = m.transact(ctx, func(tx *gorm.DB) error {
		row, txErr := m.credentialLockLive(tx, tenantID, id)
		if txErr != nil || !row.Disabled {
			return txErr
		}
		holders, txErr := m.credentialHolders(tx, tenantID, id)
		if txErr != nil {
			return txErr
		}
		if txErr = m.changes.bump(tx, tenantID, holders); txErr != nil {
			return txErr
		}
		return tx.Exec(`UPDATE `+credentialsTable+` SET disabled = ? WHERE tenant_id = ? AND id = ?`,
			false, tenantID, id).Error
	})
	if err != nil {
		return credentialFail(id, "enabling it", err)
	}
	return nil
}

// credentialLockLive reads and locks the credential row of tenantID and id in
// tx. A row being deleted is not found, as it is for a reader.
func (m *manager) credentialLockLive(tx *gorm.DB, tenantID, id string) (credentialRow, error) {
	row, err := m.credentialReadRow(tx, tenantID, id, true)
	if err != nil {
		return credentialRow{}, err
	}
	if row.Deleting {
		return credentialRow{}, fmt.Errorf("%w: credential %s", credential.ErrNotFound, id)
	}
	return row, nil
}

// credentialFail is err as a method returns it: unchanged when it wraps a
// sentinel of the root package, otherwise wrapped with what the method was
// doing to credential id.
func credentialFail(id, doing string, err error) error {
	if credentialWrapsSentinel(err) {
		return err
	}
	return fmt.Errorf("credential %s: %s: %w", id, doing, err)
}
