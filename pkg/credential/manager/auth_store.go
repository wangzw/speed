package manager

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/credential"
)

// authStateDigest returns what the session table keeps of a callback state:
// the hex SHA-256 digest, never the state.
func authStateDigest(state string) string {
	sum := sha256.Sum256([]byte(state))
	return hex.EncodeToString(sum[:])
}

// authDatabaseNow reads the database's current instant in epoch milliseconds.
func (m *manager) authDatabaseNow(ctx context.Context) (int64, error) {
	var now int64
	if err := m.db.WithContext(ctx).Raw("SELECT " + m.stmts.Now).Row().Scan(&now); err != nil {
		return 0, fmt.Errorf("credential.manager: reading the database clock: %w", err)
	}
	return now, nil
}

// authInsertSession writes a new session row in one statement.
func (m *manager) authInsertSession(ctx context.Context, row *authSessionRow) error {
	if err := m.db.WithContext(ctx).Create(row).Error; err != nil {
		return fmt.Errorf("credential.manager: writing authorization session %s: %w", row.ID, err)
	}
	return nil
}

// authLiveSession reads the session id of the tenant ctx carries. A session
// that does not exist or has expired answers an error wrapping
// credential.ErrNotFound.
func (m *manager) authLiveSession(ctx context.Context, id string) (authSessionRow, error) {
	var row authSessionRow
	err := m.db.WithContext(ctx).Where("id = ? AND expires_at > "+m.stmts.Now, id).Take(&row).Error
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound):
		return authSessionRow{}, fmt.Errorf("%w: no authorization session %s", credential.ErrNotFound, id)
	case err != nil:
		return authSessionRow{}, fmt.Errorf("credential.manager: reading authorization session %s: %w", id, err)
	}
	return row, nil
}

// authDeleteUnclaimed deletes the session when it is pending, has not expired
// and holds no unexpired claim, all judged by the same statement, and reports
// whether it did.
func (m *manager) authDeleteUnclaimed(ctx context.Context, tenantID, id string) (bool, error) {
	now := m.stmts.Now
	res := m.db.WithContext(ctx).Exec("DELETE FROM "+authSessionsTable+
		" WHERE tenant_id = ? AND id = ? AND status = ? AND expires_at > "+now+
		" AND (claim_until IS NULL OR claim_until <= "+now+")",
		tenantID, id, string(credential.AuthPending))
	if res.Error != nil {
		return false, fmt.Errorf("credential.manager: deleting authorization session %s: %w", id, res.Error)
	}
	return res.RowsAffected > 0, nil
}

// authCountCredentials counts the credentials of one owner in the tenant, the
// rows being deleted included; ownerUser is empty for the tenant itself.
func (m *manager) authCountCredentials(ctx context.Context, tenantID, ownerUser string) (int64, error) {
	var n int64
	err := m.db.WithContext(ctx).Raw("SELECT COUNT(*) FROM "+credentialsTable+
		" WHERE tenant_id = ? AND owner_user = ?", tenantID, ownerUser).Row().Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("credential.manager: counting credentials: %w", err)
	}
	return n, nil
}

// authIDInUse reports whether id is the ID of a credential of the tenant, of
// one still in the reclaims table, or of one a use still points at.
func (m *manager) authIDInUse(ctx context.Context, tenantID, id string) (bool, error) {
	var n int64
	err := m.db.WithContext(ctx).Raw("SELECT"+
		" (SELECT COUNT(*) FROM "+credentialsTable+" WHERE tenant_id = ? AND id = ?) +"+
		" (SELECT COUNT(*) FROM "+reclaimsTable+" WHERE tenant_id = ? AND credential_id = ?) +"+
		" (SELECT COUNT(*) FROM "+usesTable+" WHERE tenant_id = ? AND credential_id = ?)",
		tenantID, id, tenantID, id, tenantID, id).Row().Scan(&n)
	if err != nil {
		return false, fmt.Errorf("credential.manager: looking up credential ID %s: %w", id, err)
	}
	return n > 0, nil
}

// authTarget reads the plain columns a reauthorization judges of the
// credential id in the tenant ctx carries; found is false when there is none.
func (m *manager) authTarget(ctx context.Context, id string) (row credentialRow, found bool, err error) {
	err = m.db.WithContext(ctx).Select("id", "owner_user", "kind", "provider", "deleting").
		Where("id = ?", id).Take(&row).Error
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound):
		return credentialRow{}, false, nil
	case err != nil:
		return credentialRow{}, false, fmt.Errorf("credential.manager: reading credential %s: %w", id, err)
	}
	return row, true, nil
}
