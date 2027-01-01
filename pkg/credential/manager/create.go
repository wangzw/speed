package manager

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/tenant"
)

// Create registers a credential in the tenant of ctx and returns its view. It
// answers an error wrapping credential.ErrNotFound when ctx carries no tenant,
// ErrUnknownKind for a kind no enabled module declares, ErrUnsupported for a
// directory kind without a directory root, ErrNameTaken when the owner already
// has a credential of that name, ErrIDTaken when a given ID is still
// referenced (the error satisfies ErrInvalidSpec too), ErrQuotaExceeded when
// the owner is at its limit and ErrInvalidSpec for any other spec it refuses;
// when the directory of a directory credential cannot be made it removes the
// row again and
// answers the directory store's error. Any other error is internal and wraps
// no sentinel.
func (m *manager) Create(ctx context.Context, s credential.Spec) (credential.Credential, error) {
	tenantID, err := tenantOf(ctx)
	if err != nil {
		return credential.Credential{}, err
	}
	if err = credentialCheckName(s.Name); err != nil {
		return credential.Credential{}, err
	}
	if err = credentialCheckDescription(s.Description); err != nil {
		return credential.Credential{}, err
	}
	if s.ID != "" && !credentialValidID(s.ID) {
		return credential.Credential{}, fmt.Errorf("%w: an ID is 1 to %d letters, digits, '-', '_' and '.', "+
			"not starting with '.'", credential.ErrInvalidSpec, credentialMaxIDLength)
	}
	kind, found := m.kinds.lookup(s.Kind)
	if !found {
		return credential.Credential{}, fmt.Errorf("%w: %q", credential.ErrUnknownKind, s.Kind)
	}
	if kind.Auth {
		return credential.Credential{}, fmt.Errorf("%w: kind %s is created only through an authorization",
			credential.ErrInvalidSpec, kind.Name)
	}
	state := credential.StateValid
	switch kind.Form {
	case credential.FormDirectory:
		if m.cfg.directoryRoot == "" {
			return credential.Credential{}, fmt.Errorf("%w: no directory-root is configured for directory kind %s",
				credential.ErrUnsupported, kind.Name)
		}
		if len(s.Fields) != 0 {
			return credential.Credential{}, fmt.Errorf("%w: directory kind %s takes no fields",
				credential.ErrInvalidSpec, kind.Name)
		}
		state = credential.StateEmpty
	case credential.FormValue, credential.FormSigning:
		if err = m.credentialCheckOriginal(ctx, kind, tenantID, s.Owner, s.Fields); err != nil {
			return credential.Credential{}, err
		}
	default:
		return credential.Credential{}, fmt.Errorf("credential.manager: kind %s declares the unknown form %q",
			kind.Name, kind.Form)
	}

	suspended, accountDisabled, err := m.createOwnerState(ctx, tenantID, s.Owner)
	if err != nil {
		return credential.Credential{}, err
	}
	id := s.ID
	if id == "" {
		generated, genErr := uuid.NewV7()
		if genErr != nil {
			return credential.Credential{}, fmt.Errorf("credential.manager: generating a credential ID: %w", genErr)
		}
		id = generated.String()
	} else if err = m.createCheckIDUnused(ctx, tenantID, id); err != nil {
		return credential.Credential{}, err
	}
	if err = m.createCheckQuota(ctx, tenantID, s.Owner); err != nil {
		return credential.Credential{}, err
	}
	fields, err := credentialEncodeFields(s.Fields)
	if err != nil {
		return credential.Credential{}, err
	}
	now := m.clock.Now().UnixMilli()
	row := credentialRow{
		TenantID:            tenant.ID(tenantID),
		ID:                  id,
		OwnerUser:           s.Owner.User,
		Name:                s.Name,
		Kind:                kind.Name,
		Form:                string(kind.Form),
		Version:             1,
		State:               string(state),
		Unattended:          s.Unattended,
		Description:         s.Description,
		CreatedBy:           s.CreatedBy,
		CreatedAt:           now,
		UpdatedAt:           now,
		AccountDisabled:     accountDisabled,
		MembershipSuspended: suspended,
		Fields:              fields,
	}
	if err = m.createInsert(ctx, &row); err != nil {
		return credential.Credential{}, err
	}
	// The row goes in before the directory: a row left without one has it
	// rebuilt, a directory left without a row is never found again.
	if kind.Form == credential.FormDirectory {
		if err = m.dirs.create(ctx, tenantID, id); err != nil {
			m.createUndo(ctx, tenantID, id)
			return credential.Credential{}, err
		}
	}
	return m.credentialView(ctx, row), nil
}

// createOwnerState reads the owner of a user-level credential: it answers an
// error wrapping credential.ErrInvalidSpec when the assembly has memberships
// and the user has none in tenant, or has accounts and the user has none, and
// reports whether the membership is suspended and the account not enabled. A
// tenant-level owner and an assembly without memberships or accounts skip the
// corresponding read. A failed read is an internal error.
func (m *manager) createOwnerState(ctx context.Context, tenantID string, owner credential.Owner) (suspended, accountDisabled bool, err error) {
	if owner.User == "" {
		return false, false, nil
	}
	account := authn.AccountID(owner.User)
	if m.memberships != nil {
		membership, member, readErr := m.memberships.Membership(ctx, tenantID, account)
		if readErr != nil {
			return false, false, fmt.Errorf("credential.manager: reading the membership of %s in tenant %s: %w",
				owner.User, tenantID, readErr)
		}
		if !member {
			return false, false, fmt.Errorf("%w: user %s is not a member of tenant %s",
				credential.ErrInvalidSpec, owner.User, tenantID)
		}
		suspended = !membership.Active
	}
	if m.accounts != nil {
		a, readErr := m.accounts.Get(ctx, account)
		if errors.Is(readErr, authn.ErrAccountNotFound) {
			return false, false, fmt.Errorf("%w: user %s has no account", credential.ErrInvalidSpec, owner.User)
		}
		if readErr != nil {
			return false, false, fmt.Errorf("credential.manager: reading the account %s: %w", owner.User, readErr)
		}
		accountDisabled = a.Status != authn.StatusActive
	}
	return suspended, accountDisabled, nil
}

// createIDTaken returns the error for an ID the tenant still references. It
// wraps credential.ErrIDTaken and, for callers that predate that sentinel,
// credential.ErrInvalidSpec.
func createIDTaken(id string) error {
	return fmt.Errorf("%w: the ID %s is still referenced in the tenant: %w", credential.ErrIDTaken, id, credential.ErrInvalidSpec)
}

// createCheckIDUnused answers an error wrapping credential.ErrIDTaken and
// credential.ErrInvalidSpec when id names a credential or a reclaim row of the
// tenant, or a use points at it.
func (m *manager) createCheckIDUnused(ctx context.Context, tenantID, id string) error {
	for _, probe := range []struct{ table, column string }{
		{credentialsTable, "id"},
		{reclaimsTable, "credential_id"},
		{usesTable, "credential_id"},
	} {
		var n int64
		err := m.db.WithContext(ctx).Raw(`SELECT COUNT(*) FROM `+probe.table+` WHERE tenant_id = ? AND `+
			probe.column+` = ?`, tenantID, id).Scan(&n).Error
		if err != nil {
			return fmt.Errorf("credential %s: reading %s: %w", id, probe.table, err)
		}
		if n > 0 {
			return createIDTaken(id)
		}
	}
	return nil
}

// createCheckQuota answers an error wrapping credential.ErrQuotaExceeded when
// the owner already holds as many credentials as its limit allows, rows being
// deleted included. A limit of zero is no limit.
func (m *manager) createCheckQuota(ctx context.Context, tenantID string, owner credential.Owner) error {
	var limit int
	if owner.User == "" {
		limit = m.tunables.tenantMaxCredentials(ctx, tenantID)
	} else {
		limit = m.tunables.userMaxCredentials(ctx)
	}
	if limit <= 0 {
		return nil
	}
	var n int64
	err := m.db.WithContext(ctx).Raw(`SELECT COUNT(*) FROM `+credentialsTable+
		` WHERE tenant_id = ? AND owner_user = ?`, tenantID, owner.User).Scan(&n).Error
	if err != nil {
		return fmt.Errorf("credential.manager: counting the credentials of tenant %s: %w", tenantID, err)
	}
	if n >= int64(limit) {
		return fmt.Errorf("%w: the owner holds %d credentials, the limit is %d", credential.ErrQuotaExceeded, n, limit)
	}
	return nil
}

// createInsert stores row. A unique key it would violate answers an error
// wrapping credential.ErrIDTaken (and ErrInvalidSpec) when the ID is taken and
// credential.ErrNameTaken otherwise.
func (m *manager) createInsert(ctx context.Context, row *credentialRow) error {
	var inserted int64
	err := m.transact(ctx, func(tx *gorm.DB) error {
		result := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(row)
		inserted = result.RowsAffected
		return result.Error
	})
	if err != nil {
		return fmt.Errorf("credential %s: inserting the row: %w", row.ID, err)
	}
	if inserted > 0 {
		return nil
	}
	var n int64
	readErr := m.db.WithContext(ctx).Raw(`SELECT COUNT(*) FROM `+credentialsTable+` WHERE tenant_id = ? AND id = ?`,
		row.TenantID, row.ID).Scan(&n).Error
	if readErr != nil {
		return fmt.Errorf("credential %s: reading the row after a duplicate key: %w", row.ID, readErr)
	}
	if n > 0 {
		return createIDTaken(row.ID)
	}
	return fmt.Errorf("%w: the owner already has a credential named %q", credential.ErrNameTaken, row.Name)
}

// createUndo deletes the row of a credential whose creation failed after it
// was stored. A failure is logged, and the row stays as one whose directory
// is missing.
func (m *manager) createUndo(ctx context.Context, tenantID, id string) {
	err := m.db.WithContext(context.WithoutCancel(ctx)).Exec(`DELETE FROM `+credentialsTable+
		` WHERE tenant_id = ? AND id = ?`, tenantID, id).Error
	if err != nil {
		m.logger.Error("credential.manager: the row of a credential whose directory failed could not be removed",
			slog.String("tenant", tenantID), slog.String("credential_id", id), slog.String("cause", err.Error()))
	}
}
