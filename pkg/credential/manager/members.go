package manager

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/tenant"
	"github.com/vislake/speed/pkg/tenant/personal"
)

// MembershipRemoved implements authn.MembershipLifecycle.
func (m *manager) MembershipRemoved(ctx context.Context, id authn.AccountID, tenantID string) error {
	return m.memberPurge(ctx, tenantID, id)
}

// AccountCreated implements authn.AccountLifecycle and does nothing.
func (m *manager) AccountCreated(context.Context, authn.AccountID) error { return nil }

// AccountDeleted implements authn.AccountLifecycle: it purges the account in
// every other tenant as memberPurge does, then clears its personal tenant.
func (m *manager) AccountDeleted(ctx context.Context, id authn.AccountID) error {
	var errs []error
	tenants, err := m.memberTenantsOf(ctx, id)
	if err != nil {
		errs = append(errs, err)
	}
	for _, tenantID := range tenants {
		if err := m.memberPurge(ctx, tenantID, id); err != nil {
			errs = append(errs, err)
		}
	}
	if err := m.memberPurgePersonal(ctx, string(personal.TenantID(id))); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// memberPurge removes the unfinished authorization sessions and the
// credentials user owns in tenantID, each credential through the deleter in
// deleteHook mode under the context of the entered tenant. A tenant the table
// does not hold, or holds as deleted, is left alone; a disabled one is purged.
// A credential whose deletion fails does not stop the others, and the joined
// errors are returned so that a repeated call carries on with what is left.
func (m *manager) memberPurge(ctx context.Context, tenantID string, user authn.AccountID) error {
	entered, live, err := m.memberEnterTenant(ctx, tenantID)
	if err != nil || !live {
		return err
	}
	// Sessions go first, so that an authorization in flight cannot land a new
	// credential after the purge.
	err = m.db.WithContext(entered).
		Where("owner_user = ? AND status = ?", string(user), string(credential.AuthPending)).
		Delete(&authSessionRow{}).Error
	if err != nil {
		return fmt.Errorf("credential.manager: deleting the authorization sessions of %q in tenant %q: %w",
			user, tenantID, err)
	}
	var ids []string
	err = m.db.WithContext(entered).Model(&credentialRow{}).
		Where("owner_user = ?", string(user)).Order("id").Pluck("id", &ids).Error
	if err != nil {
		return fmt.Errorf("credential.manager: listing the credentials of %q in tenant %q: %w", user, tenantID, err)
	}
	return m.memberDeleteEach(entered, tenantID, ids, deleteHook)
}

// memberEnterTenant reads the tenant's status from the roster table and enters
// it. It answers false, and no context, for a tenant the table does not hold or
// holds as deleted, which the caller leaves alone; a disabled tenant is
// entered. The status is read from the table, not through tenant.Catalog.Enter,
// whose view of the roster may predate a deletion.
func (m *manager) memberEnterTenant(ctx context.Context, tenantID string) (context.Context, bool, error) {
	held, found, err := m.txCatalog.GetTx(ctx, m.db.WithContext(ctx), tenant.ID(tenantID))
	if err != nil {
		return nil, false, fmt.Errorf("credential.manager: reading tenant %q: %w", tenantID, err)
	}
	if !found {
		return nil, false, nil
	}
	if held.Status == tenant.StatusDeleted {
		m.logger.Debug("credential.manager: a deleted tenant is skipped", slog.String("tenant_id", tenantID))
		return nil, false, nil
	}
	entered, err := m.catalog.EnterRegistered(ctx, tenant.ID(tenantID))
	if err != nil {
		return nil, false, fmt.Errorf("credential.manager: entering tenant %q: %w", tenantID, err)
	}
	return entered, true, nil
}

// memberPurgePersonal clears the personal tenant tenantID whatever its status:
// every unfinished authorization session, every credential through the deleter
// in deletePersonal mode under the context of the entered tenant, the uses of
// the credentials no longer there, and every reclaim row together with its
// directory. A tenant the roster does not know is no work. Failures do not stop
// the rest and are returned joined.
func (m *manager) memberPurgePersonal(ctx context.Context, tenantID string) error {
	entered, err := m.catalog.EnterRegistered(ctx, tenant.ID(tenantID))
	if errors.Is(err, tenant.ErrInvalidTenant) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("credential.manager: entering tenant %q: %w", tenantID, err)
	}
	err = m.db.WithContext(entered).Where("status = ?", string(credential.AuthPending)).Delete(&authSessionRow{}).Error
	if err != nil {
		return fmt.Errorf("credential.manager: deleting the authorization sessions of tenant %q: %w", tenantID, err)
	}
	var ids []string
	if err = m.db.WithContext(entered).Model(&credentialRow{}).Order("id").Pluck("id", &ids).Error; err != nil {
		return fmt.Errorf("credential.manager: listing the credentials of tenant %q: %w", tenantID, err)
	}
	errs := []error{m.memberDeleteEach(entered, tenantID, ids, deletePersonal), m.memberDropUses(entered, tenantID)}
	var reclaims []string
	err = m.db.WithContext(entered).Model(&reclaimRow{}).Order("credential_id").Pluck("credential_id", &reclaims).Error
	if err != nil {
		return errors.Join(append(errs,
			fmt.Errorf("credential.manager: listing the reclaim rows of tenant %q: %w", tenantID, err))...)
	}
	for _, id := range reclaims {
		if err := m.dirs.remove(entered, tenantID, id); err != nil {
			errs = append(errs, fmt.Errorf("credential.manager: removing the directory of %q in tenant %q: %w",
				id, tenantID, err))
			continue
		}
		err := m.db.WithContext(entered).Where("credential_id = ?", id).Delete(&reclaimRow{}).Error
		if err != nil {
			errs = append(errs, fmt.Errorf("credential.manager: deleting the reclaim row of %q in tenant %q: %w",
				id, tenantID, err))
		}
	}
	return errors.Join(errs...)
}

// memberDropUses deletes the use rows of tenantID whose credential the table
// no longer holds, keeping the uses of a credential whose deletion failed.
func (m *manager) memberDropUses(ctx context.Context, tenantID string) error {
	err := m.transact(ctx, func(tx *gorm.DB) error {
		var kept []string
		err := tx.Raw(`SELECT id FROM `+credentialsTable+` WHERE tenant_id = ? ORDER BY id`+m.stmts.Lock, tenantID).
			Scan(&kept).Error
		if err != nil {
			return err
		}
		statement, args := `DELETE FROM `+usesTable+` WHERE tenant_id = ?`, []any{tenantID}
		if len(kept) > 0 {
			statement, args = statement+` AND credential_id NOT IN ?`, append(args, kept)
		}
		return tx.Exec(statement, args...).Error
	})
	if err != nil {
		return fmt.Errorf("credential.manager: deleting the uses of purged credentials in tenant %q: %w", tenantID, err)
	}
	return nil
}

// memberDeleteEach hands every credential of ids to the deleter in mode and
// returns the joined failures.
func (m *manager) memberDeleteEach(ctx context.Context, tenantID string, ids []string, mode deleteMode) error {
	var errs []error
	for _, id := range ids {
		if err := m.deleter.deleteCredential(ctx, tenantID, id, mode); err != nil {
			errs = append(errs, fmt.Errorf("credential.manager: deleting credential %q in tenant %q: %w",
				id, tenantID, err))
		}
	}
	return errors.Join(errs...)
}

// memberTenantsOf lists, in order, the tenants other than the account's
// personal one where the account owns a credential or an unfinished
// authorization session.
func (m *manager) memberTenantsOf(ctx context.Context, id authn.AccountID) ([]string, error) {
	across := m.db.WithContext(tenant.CrossTenant(ctx))
	var withCredentials, withSessions []string
	err := across.Model(&credentialRow{}).Where("owner_user = ?", string(id)).
		Distinct().Pluck("tenant_id", &withCredentials).Error
	if err != nil {
		return nil, fmt.Errorf("credential.manager: listing the tenants where %q owns credentials: %w", id, err)
	}
	err = across.Model(&authSessionRow{}).
		Where("owner_user = ? AND status = ?", string(id), string(credential.AuthPending)).
		Distinct().Pluck("tenant_id", &withSessions).Error
	if err != nil {
		return nil, fmt.Errorf("credential.manager: listing the tenants where %q has authorization sessions: %w",
			id, err)
	}
	own := string(personal.TenantID(id))
	tenants := slices.DeleteFunc(append(withCredentials, withSessions...), func(t string) bool { return t == own })
	slices.Sort(tenants)
	return slices.Compact(tenants), nil
}
