package manager

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/tenant"
)

// Delete deletes a credential of the tenant of ctx through the deleter. With
// o.Force false a credential that a holder uses is refused; a credential
// already being deleted is carried on to the end whatever o says. It answers
// an error wrapping credential.ErrNotFound when ctx carries no tenant or the
// credential does not exist, and ErrInUse when a holder uses it and o.Force
// is false. Any other error is internal and wraps no sentinel.
func (m *manager) Delete(ctx context.Context, id string, o credential.DeleteOptions) error {
	tenantID, err := tenantOf(ctx)
	if err != nil {
		return err
	}
	mode := deleteRequested
	if o.Force {
		mode = deleteRequestedForce
	}
	return m.deleter.deleteCredential(ctx, tenantID, id, mode)
}

// credentialDeleter is the deleter of the module.
type credentialDeleter struct{ m *manager }

func newDeleter(m *manager) deleter { return credentialDeleter{m: m} }

// deleteCredential deletes the credential id of tenantID in four steps, each
// of which a later call repeats without repeating its effects once done:
//
//  1. In one transaction it marks the credential as being deleted, clears the
//     leases of its uses, withdraws the values issued to the holders, raises
//     each holder's change sequence, deletes the authorization sessions that
//     target it and, when a holder is affected, stages
//     credential.EventCredentialWithdrawn. deleteHook and deletePersonal
//     register the removed audit row. A credential already being deleted
//     skips this step, so the sequences, the event and the audit row come
//     only once, from the mode that marked it.
//  2. Once that has committed it asks the revoker to revoke the marked values
//     and hands the original and the shared value to the kind's
//     Renewer.Discard, each tried once.
//  3. A directory credential is recorded for reclaim and its directory
//     cleared; deletePersonal also removes the directory and drops the
//     record.
//  4. In one transaction it deletes the credential row, its revocation rows
//     and the sessions that target it, and marks its uses deleted with their
//     values cleared.
//
// It works on tenantID whatever tenant ctx carries, and enters no tenant. A
// missing credential answers an error wrapping credential.ErrNotFound in the
// two requested modes and nil in the others; deleteRequested answers ErrInUse
// when a holder uses a credential not yet being deleted. A failure of steps 2
// and 3 is logged and does not stop the deletion; any other error is internal,
// wraps no sentinel and leaves the rest for a later call.
func (d credentialDeleter) deleteCredential(ctx context.Context, tenantID, id string, mode deleteMode) error {
	m := d.m
	crossed := tenant.CrossTenant(ctx)
	row, found, err := m.credentialDeleteMark(ctx, crossed, tenantID, id, mode)
	if err != nil {
		return credentialFail(id, "marking it deleted", err)
	}
	if !found {
		if mode == deleteHook || mode == deletePersonal {
			return nil
		}
		return fmt.Errorf("%w: credential %s", credential.ErrNotFound, id)
	}
	m.credentialRevokeMarked(ctx, tenantID, id)
	m.credentialDeleteDiscard(ctx, tenantID, row)
	removed, err := m.credentialDeleteDirectory(ctx, crossed, tenantID, row, mode)
	if err != nil {
		return credentialFail(id, "recording its directory for reclaim", err)
	}
	if err = m.credentialDeleteRows(crossed, tenantID, id, removed); err != nil {
		return credentialFail(id, "deleting its rows", err)
	}
	return nil
}

// credentialDeleteMark runs the first step of a deletion in crossed and
// returns the row as it was read. found is false when there is no such
// credential. The removed audit row takes the identity of ctx.
func (m *manager) credentialDeleteMark(ctx, crossed context.Context, tenantID, id string, mode deleteMode,
) (credentialRow, bool, error) {
	var row credentialRow
	found := true
	err := m.transact(crossed, func(tx *gorm.DB) error {
		var txErr error
		row, txErr = m.credentialReadRow(tx, tenantID, id, true)
		if errors.Is(txErr, credential.ErrNotFound) {
			found = false
			return nil
		}
		if txErr != nil || row.Deleting {
			return txErr
		}
		holders, txErr := m.credentialHolders(tx, tenantID, id)
		if txErr != nil {
			return txErr
		}
		if mode == deleteRequested && len(holders) > 0 {
			return fmt.Errorf("%w: credential %s is used by %d holders", credential.ErrInUse, id, len(holders))
		}
		if txErr = m.changes.bump(tx, tenantID, holders); txErr != nil {
			return txErr
		}
		txErr = tx.Exec(`UPDATE `+credentialsTable+` SET deleting = ? WHERE tenant_id = ? AND id = ?`,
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
		if txErr = m.credentialDeleteSessions(tx, tenantID, id); txErr != nil {
			return txErr
		}
		if mode == deleteHook || mode == deletePersonal {
			if txErr = m.writeAudit(ctx, tx, auditEntry{Action: auditRemoved, CredentialID: id}); txErr != nil {
				return txErr
			}
		}
		if len(holders) == 0 {
			return nil
		}
		return m.changes.stage(tx, credentialWithdrawnEvent(tenantID, id, "deleted", holders))
	})
	return row, found, err
}

// credentialDeleteSessions deletes the authorization sessions that would
// authorize the credential again.
func (m *manager) credentialDeleteSessions(tx *gorm.DB, tenantID, id string) error {
	err := tx.Exec(`DELETE FROM `+authSessionsTable+` WHERE tenant_id = ? AND target_credential = ?`, tenantID, id).Error
	if err != nil {
		return fmt.Errorf("credential %s: deleting the authorization sessions that target it: %w", id, err)
	}
	return nil
}

// credentialDeleteDiscard hands the original and the shared value of row to
// its kind's Renewer.Discard, once. A kind without a renewer has nothing to
// discard; a kind no enabled module declares and a failure are logged.
func (m *manager) credentialDeleteDiscard(ctx context.Context, tenantID string, row credentialRow) {
	warn := func(msg string, attrs ...any) {
		m.logger.Warn("credential.manager: "+msg, append([]any{
			slog.String("tenant", tenantID), slog.String("credential_id", row.ID), slog.String("kind", row.Kind),
		}, attrs...)...)
	}
	kind, found := m.kinds.lookup(row.Kind)
	if !found {
		warn("no enabled module declares the kind of a deleted credential; its original was not discarded")
		return
	}
	if kind.Renewer == nil {
		return
	}
	state, err := decodeObject[[]byte](row.ID, "fields", row.Fields)
	var value map[string][]byte
	if err == nil {
		value, err = decodeObject[[]byte](row.ID, "value", row.Value)
	}
	if err == nil {
		err = kind.Renewer.Discard(context.WithoutCancel(ctx), m.kinds.support(ctx, kind.Name, tenantID, row.Provider),
			state, value)
	}
	if err != nil {
		warn("the original of a deleted credential could not be discarded", slog.String("cause", err.Error()))
	}
}

// credentialDeleteDirectory records a directory credential for reclaim and
// clears its directory; in deletePersonal it also removes the directory and
// reports whether that succeeded. A directory that cannot be cleared or
// removed is logged and left to the directory scan. Only failing to record
// the reclaim is an error.
func (m *manager) credentialDeleteDirectory(ctx, crossed context.Context, tenantID string, row credentialRow,
	mode deleteMode,
) (bool, error) {
	if row.Form != string(credential.FormDirectory) {
		return false, nil
	}
	err := m.db.WithContext(crossed).Exec(`INSERT INTO `+reclaimsTable+
		` (tenant_id, credential_id, recorded_at) VALUES (?, ?, ?) ON CONFLICT DO NOTHING`,
		tenantID, row.ID, m.clock.Now().UnixMilli()).Error
	if err != nil {
		return false, err
	}
	warn := func(msg string, err error) {
		m.logger.Log(ctx, stopLevel(ctx, slog.LevelWarn), "credential.manager: "+msg,
			slog.String("tenant", tenantID), slog.String("credential_id", row.ID), slog.String("cause", err.Error()))
	}
	if err = m.dirs.clear(ctx, tenantID, row.ID); err != nil {
		warn("the directory of a deleted credential could not be cleared; the directory scan clears it again", err)
	}
	if mode != deletePersonal {
		return false, nil
	}
	if err = m.dirs.remove(ctx, tenantID, row.ID); err != nil {
		warn("the directory of a deleted credential could not be removed; the directory scan reclaims it", err)
		return false, nil
	}
	return true, nil
}

// credentialDeleteRows runs the last step of a deletion. A credential whose
// row is already gone has nothing left to do. dirRemoved drops the reclaim
// record of a directory already removed.
func (m *manager) credentialDeleteRows(crossed context.Context, tenantID, id string, dirRemoved bool) error {
	return m.transact(crossed, func(tx *gorm.DB) error {
		if _, err := m.credentialReadRow(tx, tenantID, id, true); err != nil {
			if errors.Is(err, credential.ErrNotFound) {
				return nil
			}
			return err
		}
		// The value column is sealed, so it is written through the model,
		// which seals it, and not through raw SQL.
		err := tx.Model(&useRow{}).Where("tenant_id = ? AND credential_id = ?", tenantID, id).
			Updates(map[string]any{
				"credential_deleted": true, "value": "", "value_issued_at": nil, "value_expires_at": nil,
			}).Error
		if err != nil {
			return fmt.Errorf("credential %s: marking its uses deleted: %w", id, err)
		}
		deletes := []string{
			`DELETE FROM ` + revocationsTable + ` WHERE tenant_id = ? AND credential_id = ?`,
			`DELETE FROM ` + authSessionsTable + ` WHERE tenant_id = ? AND target_credential = ?`,
		}
		if dirRemoved {
			deletes = append(deletes, `DELETE FROM `+reclaimsTable+` WHERE tenant_id = ? AND credential_id = ?`)
		}
		deletes = append(deletes, `DELETE FROM `+credentialsTable+` WHERE tenant_id = ? AND id = ?`)
		for _, statement := range deletes {
			if err = tx.Exec(statement, tenantID, id).Error; err != nil {
				return fmt.Errorf("credential %s: deleting its rows: %w", id, err)
			}
		}
		return nil
	})
}
