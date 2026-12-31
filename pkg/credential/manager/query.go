package manager

import (
	"context"
	"fmt"
	"slices"

	"github.com/vislake/speed/pkg/credential"
)

// queryListColumns are the columns credentialRow.view and kinds.unavailable
// read. List leaves out the encrypted value and snapshot, which no view
// needs and a snapshot can be large.
const queryListColumns = `tenant_id, id, owner_user, name, kind, form, provider, version, state, invalid_reason, ` +
	`account, expires_at, unattended, description, created_by, created_at, updated_at, disabled, ` +
	`account_disabled, membership_suspended, deleting, fields, renewed_at, last_error`

// Get returns the credential of that ID in the tenant of ctx, with the reason
// it cannot be handed out now if there is one. It answers an error wrapping
// credential.ErrNotFound when ctx carries no tenant, when the tenant has no
// such credential and when the credential is being deleted. Any other error
// is internal and wraps no sentinel.
func (m *manager) Get(ctx context.Context, id string) (credential.Credential, error) {
	tenantID, err := tenantOf(ctx)
	if err != nil {
		return credential.Credential{}, err
	}
	row, err := m.queryRow(ctx, tenantID, id)
	if err != nil {
		return credential.Credential{}, err
	}
	return m.credentialView(ctx, row), nil
}

// List returns the credentials of the tenant of ctx that q selects, ordered by
// owner and then name, those being deleted left out. It answers an error
// wrapping credential.ErrNotFound when ctx carries no tenant. Any other error
// is internal and wraps no sentinel.
func (m *manager) List(ctx context.Context, q credential.ListQuery) ([]credential.Credential, error) {
	tenantID, err := tenantOf(ctx)
	if err != nil {
		return nil, err
	}
	statement := `SELECT ` + queryListColumns + ` FROM ` + credentialsTable + ` WHERE tenant_id = ? AND deleting = ?`
	args := []any{tenantID, false}
	if q.Owner != nil {
		statement += ` AND owner_user = ?`
		args = append(args, q.Owner.User)
	}
	if q.Kind != "" {
		statement += ` AND kind = ?`
		args = append(args, q.Kind)
	}
	statement += ` ORDER BY owner_user, name`
	var rows []credentialRow
	if err = m.db.WithContext(ctx).Raw(statement, args...).Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("credential.manager: listing the credentials of tenant %s: %w", tenantID, err)
	}
	out := make([]credential.Credential, 0, len(rows))
	for _, row := range rows {
		out = append(out, m.credentialView(ctx, row))
	}
	return out, nil
}

// Kinds returns the kinds the enabled modules declare, ordered by name. The
// result shares nothing with the registry. It answers an error wrapping
// credential.ErrNotFound when ctx carries no tenant.
func (m *manager) Kinds(ctx context.Context) ([]credential.KindInfo, error) {
	if _, err := tenantOf(ctx); err != nil {
		return nil, err
	}
	declared := m.kinds.list()
	out := make([]credential.KindInfo, 0, len(declared))
	for _, k := range declared {
		out = append(out, credential.KindInfo{
			Name:           k.Name,
			Form:           k.Form,
			Auth:           k.Auth,
			FreeForm:       k.FreeForm,
			Inputs:         slices.Clone(k.Inputs),
			OptionalInputs: slices.Clone(k.OptionalInputs),
			Outputs:        slices.Clone(k.Outputs),
		})
	}
	return out, nil
}

// Holders returns the parties that use the credential, each once, ordered by
// kind and then ID; none is an empty list. A use of a credential already
// deleted does not count. It answers an error wrapping credential.ErrNotFound
// as Get does. Any other error is internal and wraps no sentinel.
func (m *manager) Holders(ctx context.Context, id string) ([]credential.Holder, error) {
	tenantID, err := tenantOf(ctx)
	if err != nil {
		return nil, err
	}
	if _, err = m.queryRow(ctx, tenantID, id); err != nil {
		return nil, err
	}
	var rows []struct {
		HolderKind string `gorm:"column:holder_kind"`
		HolderID   string `gorm:"column:holder_id"`
	}
	err = m.db.WithContext(ctx).Raw(`SELECT DISTINCT holder_kind, holder_id FROM `+usesTable+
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

// queryRow reads the credential row of tenantID and id for a reader: a row
// being deleted is not found.
func (m *manager) queryRow(ctx context.Context, tenantID, id string) (credentialRow, error) {
	row, err := m.credentialReadRow(m.db.WithContext(ctx), tenantID, id, false)
	if err != nil {
		return credentialRow{}, err
	}
	if row.Deleting {
		return credentialRow{}, fmt.Errorf("%w: credential %s", credential.ErrNotFound, id)
	}
	return row, nil
}
