package manager

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/tenant"
)

// holdResetColumns are the columns a reset writes on a use row: the new
// credential, version and params, and every column of the value it held, its
// lease and its failures cleared. requested_at stays.
var holdResetColumns = []string{
	"credential_id", "credential_deleted", "version", "params", "params_digest", "renew_before",
	"handed_out", "renewed_at", "value", "value_issued_at", "value_expires_at",
	"lease_holder", "lease_until", "attempts", "next_attempt_at", "last_error", "failure_notified",
}

// Hold validates uses against what h has, then in one transaction makes the
// holder row and the use rows match them and raises the holder's sequence.
// After the commit it asks the revoker to revoke the values the transaction
// marked; a failure there is logged and left to the renewal loop.
func (m *manager) Hold(ctx context.Context, h credential.Holder, o credential.HoldOptions, uses map[string]credential.Use) error {
	tenantID, err := tenantOf(ctx)
	if err != nil {
		return err
	}
	if err = m.holdCheckTenant(ctx, tenantID); err != nil {
		return err
	}
	idleAfter, err := holdIdleAfter(o.IdleAfter)
	if err != nil {
		return err
	}
	cur, err := holdLoad(m.db.WithContext(ctx), tenantID, h)
	if err != nil {
		return err
	}
	if _, err = m.holdValidate(ctx, tenantID, cur, o, uses); err != nil {
		return err
	}
	var retired bool
	err = m.transact(ctx, func(tx *gorm.DB) error {
		var txErr error
		retired, txErr = m.holdTransaction(tx, tenantID, h, o, idleAfter, uses)
		return txErr
	})
	if err != nil {
		return err
	}
	if !retired {
		return nil
	}
	if err := m.revoker.revokeMarked(ctx, tenantID, revokeSelector{holder: h}); err != nil {
		m.logger.Warn("credential.manager: the values a Hold withdrew were not revoked; the renewal loop retries them",
			slog.String("tenant_id", tenantID), slog.String("holder_kind", h.Kind), slog.String("holder_id", h.ID),
			slog.String("cause", err.Error()))
	}
	return nil
}

// holdCheckTenant answers an error wrapping credential.ErrNotFound when the
// catalog reports tenantID deleted. A disabled tenant passes; any other error
// of the catalog is an internal error.
func (m *manager) holdCheckTenant(ctx context.Context, tenantID string) error {
	_, err := m.catalog.Enter(ctx, tenant.ID(tenantID))
	switch {
	case err == nil, errors.Is(err, tenant.ErrTenantDisabled):
		return nil
	case errors.Is(err, tenant.ErrTenantDeleted):
		return fmt.Errorf("%w: tenant %q has been deleted", credential.ErrNotFound, tenantID)
	}
	return fmt.Errorf("credential.manager: reading the state of tenant %q: %w", tenantID, err)
}

// holdIdleAfter converts HoldOptions.IdleAfter into the stored milliseconds:
// zero and NeverIdle are kept as 0 and -1, and a positive duration is rounded
// up so that it never reads as zero. Any other negative duration answers an
// error wrapping credential.ErrInvalidUse.
func holdIdleAfter(d time.Duration) (int64, error) {
	switch {
	case d == credential.NeverIdle:
		return -1, nil
	case d < 0:
		return 0, fmt.Errorf("%w: idle-after %v is negative and not NeverIdle", credential.ErrInvalidUse, d)
	}
	ms := d.Milliseconds()
	if time.Duration(ms)*time.Millisecond < d {
		ms++
	}
	return ms, nil
}

// holdParams encodes params for the params column and returns the database's
// blind index of the encoding as its digest. No params, nil or empty, is the
// empty string with the empty digest.
func (m *manager) holdParams(params map[string]string) (text, digest string, err error) {
	if len(params) == 0 {
		return "", "", nil
	}
	if text, err = encodeObject("params", params); err != nil {
		return "", "", err
	}
	return text, m.blindIndex(text), nil
}

// holdTransaction is the body of Hold's transaction. It locks the credentials
// uses point at, the holder row and its use rows, in that order, and checks
// uses again against what it locked. It reports whether it marked values to
// revoke.
func (m *manager) holdTransaction(tx *gorm.DB, tenantID string, h credential.Holder, o credential.HoldOptions,
	idleAfter int64, uses map[string]credential.Use,
) (bool, error) {
	locked, err := m.holdLockCredentials(tx, tenantID, uses)
	if err != nil {
		return false, err
	}
	holder, err := m.holdLockHolder(tx, tenantID, h)
	if err != nil {
		return false, err
	}
	cur, err := m.holdLockUses(tx, tenantID, holder)
	if err != nil {
		return false, err
	}
	for _, alias := range slices.Sorted(maps.Keys(uses)) {
		if err = m.holdCheckUse(cur, o, alias, uses[alias], locked); err != nil {
			return false, err
		}
	}
	if err = holdCheckPermission(cur, o, uses, locked); err != nil {
		return false, err
	}
	if err = holdUpdateHolder(tx, holder, o, idleAfter); err != nil {
		return false, err
	}
	if err = holdClaimOnBehalfOf(tx, holder, o.OnBehalfOf); err != nil {
		return false, err
	}
	retired, err := m.holdSyncUses(tx, tenantID, h, cur, uses, locked)
	if err != nil {
		return false, err
	}
	if err = holdRecordRunUsers(tx, tenantID, locked, o.User); err != nil {
		return false, err
	}
	if err = m.changes.bump(tx, tenantID, []credential.Holder{h}); err != nil {
		return false, err
	}
	return retired, nil
}

// holdLockCredentials reads and locks, in ID order, the credential rows of
// tenantID that uses point at, and returns them by ID.
func (m *manager) holdLockCredentials(tx *gorm.DB, tenantID string, uses map[string]credential.Use) (map[string]credentialRow, error) {
	var ids []string
	for _, u := range uses {
		if u.Credential != "" && !slices.Contains(ids, u.Credential) {
			ids = append(ids, u.Credential)
		}
	}
	locked := make(map[string]credentialRow, len(ids))
	if len(ids) == 0 {
		return locked, nil
	}
	var rows []credentialRow
	if err := tx.Raw(holdSelectCredentials+m.stmts.Lock, tenantID, ids).Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("credential.manager: locking the credentials of the uses: %w", err)
	}
	for _, r := range rows {
		locked[r.ID] = r
	}
	return locked, nil
}

// holdLockHolderAttempts is how many times holdLockHolder inserts and locks
// the holder row before it gives up.
const holdLockHolderAttempts = 3

// holdLockHolder inserts the holder row of h unless it exists, then reads and
// locks it. Of two calls inserting it at once, the later reads the row the
// earlier inserted. On PostgreSQL the insert does nothing on a row another
// transaction holds locked, and the lock then waits for that transaction; when
// it was a Release that deleted the row, the lock reads nothing and
// holdLockHolder inserts again.
func (m *manager) holdLockHolder(tx *gorm.DB, tenantID string, h credential.Holder) (holderRow, error) {
	for range holdLockHolderAttempts {
		row := holderRow{TenantID: tenant.ID(tenantID), Kind: h.Kind, ID: h.ID}
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&row).Error; err != nil {
			return holderRow{}, fmt.Errorf("credential.manager: inserting holder %s/%s: %w", h.Kind, h.ID, err)
		}
		var rows []holderRow
		if err := tx.Raw(holdSelectHolder+m.stmts.Lock, tenantID, h.Kind, h.ID).Scan(&rows).Error; err != nil {
			return holderRow{}, fmt.Errorf("credential.manager: locking holder %s/%s: %w", h.Kind, h.ID, err)
		}
		if len(rows) > 0 {
			return rows[0], nil
		}
	}
	return holderRow{}, fmt.Errorf("credential.manager: holder %s/%s was deleted after each of %d inserts",
		h.Kind, h.ID, holdLockHolderAttempts)
}

// holdLockUses reads and locks the use rows of holder.
func (m *manager) holdLockUses(tx *gorm.DB, tenantID string, holder holderRow) (holdCurrent, error) {
	var rows []useRow
	if err := tx.Raw(holdSelectUses+m.stmts.Lock, tenantID, holder.Kind, holder.ID).Scan(&rows).Error; err != nil {
		return holdCurrent{}, fmt.Errorf("credential.manager: locking the uses of holder %s/%s: %w", holder.Kind, holder.ID, err)
	}
	cur := holdCurrent{holder: &holder, uses: make(map[string]useRow, len(rows))}
	for _, r := range rows {
		cur.uses[r.Alias] = r
	}
	return cur, nil
}

// holdUpdateHolder writes the idle period and the run identity this call
// declares onto holder's row; a call without HoldOptions.User clears the run
// identity.
func holdUpdateHolder(tx *gorm.DB, holder holderRow, o credential.HoldOptions, idleAfter int64) error {
	next := holder
	next.IdleAfter = idleAfter
	next.RunUID, next.RunGID = nil, nil
	if o.User != nil {
		next.RunUID, next.RunGID = new(int64(o.User.UID)), new(int64(o.User.GID))
	}
	if err := tx.Model(&next).Select("idle_after", "run_uid", "run_gid").Updates(&next).Error; err != nil {
		return fmt.Errorf("credential.manager: updating holder %s/%s: %w", holder.Kind, holder.ID, err)
	}
	return nil
}

// holdClaimOnBehalfOf records onBehalfOf on holder's row while the row records
// no user. It answers an error wrapping credential.ErrNotPermitted when the row
// records another user. An empty onBehalfOf changes nothing.
func holdClaimOnBehalfOf(tx *gorm.DB, holder holderRow, onBehalfOf string) error {
	if onBehalfOf == "" || holder.OnBehalfOf == onBehalfOf {
		return nil
	}
	recorded := holder.OnBehalfOf
	if recorded == "" {
		res := tx.Exec(holdFillOnBehalfOf, onBehalfOf, string(holder.TenantID), holder.Kind, holder.ID)
		if res.Error != nil {
			return fmt.Errorf("credential.manager: recording whom holder %s/%s acts for: %w", holder.Kind, holder.ID, res.Error)
		}
		if res.RowsAffected > 0 {
			return nil
		}
		var rows []holderRow
		if err := tx.Raw(holdSelectHolder, string(holder.TenantID), holder.Kind, holder.ID).Scan(&rows).Error; err != nil {
			return fmt.Errorf("credential.manager: rereading holder %s/%s: %w", holder.Kind, holder.ID, err)
		}
		if len(rows) == 0 {
			return fmt.Errorf("credential.manager: holder %s/%s vanished while locked", holder.Kind, holder.ID)
		}
		if recorded = rows[0].OnBehalfOf; recorded == onBehalfOf {
			return nil
		}
	}
	return fmt.Errorf("%w: holder %s/%s acts on behalf of %q, not %q",
		credential.ErrNotPermitted, holder.Kind, holder.ID, recorded, onBehalfOf)
}

// holdSyncUses makes the use rows of h in cur match uses: it deletes the rows
// of aliases no longer there, inserts the new ones, resets those whose
// credential or params changed and updates those whose renew-before alone
// changed. A deleted or reset row first hands its values to the revocations
// table, marked to revoke; holdSyncUses reports whether that happened.
func (m *manager) holdSyncUses(tx *gorm.DB, tenantID string, h credential.Holder, cur holdCurrent, uses map[string]credential.Use,
	locked map[string]credentialRow,
) (bool, error) {
	retired := false
	for _, alias := range slices.Sorted(maps.Keys(cur.uses)) {
		if _, kept := uses[alias]; kept {
			continue
		}
		existing := cur.uses[alias]
		if err := holdRetire(tx, tenantID, existing, locked); err != nil {
			return false, err
		}
		if err := tx.Delete(&existing).Error; err != nil {
			return false, fmt.Errorf("credential.manager: deleting alias %q of holder %s/%s: %w", alias, h.Kind, h.ID, err)
		}
		retired = true
	}
	for _, alias := range slices.Sorted(maps.Keys(uses)) {
		u := uses[alias]
		params, digest, err := m.holdParams(u.Params)
		if err != nil {
			return false, fmt.Errorf("credential.manager: alias %q of holder %s/%s: %w", alias, h.Kind, h.ID, err)
		}
		existing, held := cur.uses[alias]
		next := useRow{
			TenantID: tenant.ID(tenantID), HolderKind: h.Kind, HolderID: h.ID, Alias: alias,
			CredentialID: u.Credential, Params: params, ParamsDigest: digest, RenewBefore: u.RenewBefore,
		}
		if row, ok := locked[u.Credential]; ok {
			next.Version = row.Version
		} else {
			next.CredentialDeleted, next.Version = true, existing.Version
		}
		switch {
		case !held:
			err = tx.Create(&next).Error
		case existing.CredentialID != u.Credential || existing.ParamsDigest != digest:
			if err = holdRetire(tx, tenantID, existing, locked); err != nil {
				return false, err
			}
			err = tx.Model(&next).Select(holdResetColumns).Updates(&next).Error
			retired = true
		case existing.RenewBefore != u.RenewBefore:
			err = tx.Model(&next).Update("renew_before", u.RenewBefore).Error
		}
		if err != nil {
			return false, fmt.Errorf("credential.manager: writing alias %q of holder %s/%s: %w", alias, h.Kind, h.ID, err)
		}
	}
	return retired, nil
}

// holdRetire moves the value use holds, if any, into the revocations table with
// the state of the credential it was issued from, and marks every row the
// table keeps for that alias of that holder to revoke.
func holdRetire(tx *gorm.DB, tenantID string, use useRow, locked map[string]credentialRow) error {
	if use.Value != "" {
		owner, ok := locked[use.CredentialID]
		if !ok {
			var rows []credentialRow
			if err := tx.Where("tenant_id = ? AND id = ?", tenantID, use.CredentialID).Limit(1).Find(&rows).Error; err != nil {
				return fmt.Errorf("credential.manager: reading credential %q of a withdrawn use: %w", use.CredentialID, err)
			}
			if len(rows) > 0 {
				owner = rows[0]
			}
		}
		rev := revocationRow{
			TenantID: tenant.ID(tenantID), ID: uuid.NewString(), CredentialID: use.CredentialID,
			HolderKind: use.HolderKind, HolderID: use.HolderID, Alias: use.Alias, Kind: owner.Kind,
			State: owner.Fields, Value: use.Value, ValueExpiresAt: use.ValueExpiresAt, MustRevoke: true,
		}
		if err := tx.Create(&rev).Error; err != nil {
			return fmt.Errorf("credential.manager: moving the value of alias %q of holder %s/%s to revoke: %w",
				use.Alias, use.HolderKind, use.HolderID, err)
		}
	}
	err := tx.Model(&revocationRow{}).
		Where("tenant_id = ? AND holder_kind = ? AND holder_id = ? AND alias = ? AND must_revoke = ?",
			tenantID, use.HolderKind, use.HolderID, use.Alias, false).
		Update("must_revoke", true).Error
	if err != nil {
		return fmt.Errorf("credential.manager: marking the values of alias %q of holder %s/%s to revoke: %w",
			use.Alias, use.HolderKind, use.HolderID, err)
	}
	return nil
}

// holdRecordRunUsers records user as the run identity of each directory
// credential in locked that records none yet.
func holdRecordRunUsers(tx *gorm.DB, tenantID string, locked map[string]credentialRow, user *credential.User) error {
	if user == nil {
		return nil
	}
	for _, id := range slices.Sorted(maps.Keys(locked)) {
		row := locked[id]
		if row.Form != string(credential.FormDirectory) || row.RunUID != nil {
			continue
		}
		if err := tx.Exec(holdSetRunUser, user.UID, user.GID, tenantID, id).Error; err != nil {
			return fmt.Errorf("credential.manager: recording the run identity of credential %q: %w", id, err)
		}
	}
	return nil
}
