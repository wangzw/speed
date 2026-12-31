package manager

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/tenant"
	"github.com/vislake/speed/pkg/tenant/personal"
)

// reconcilePageSize is how many tenants or (tenant, user) pairs one read of
// reconcileMembers takes.
const reconcilePageSize = 200

// reconcilePair is a tenant and a user that owns a credential in it.
type reconcilePair struct {
	TenantID  string
	OwnerUser string
}

// reconcileMembers is the body of the membership loop. It clears the personal
// tenants the roster holds as deleted, then brings every (tenant, user) pair
// that owns a credential in line with the current membership and account:
// a pair without a membership is purged, the markers of the others are
// corrected. It does nothing without both authn.Accounts and
// authn.Memberships. A failing tenant or pair does not stop the others; the
// failures are returned joined, and the next call picks them up again. A state
// that cannot be read is logged, leaves its pair as it is and is not returned.
func (m *manager) reconcileMembers(ctx context.Context) error {
	if m.accounts == nil || m.memberships == nil {
		return nil
	}
	err := m.reconcilePersonalTenants(ctx, reconcilePageSize)
	if ctx.Err() != nil {
		return err
	}
	return errors.Join(err, m.reconcilePairs(ctx, reconcilePageSize))
}

// reconcilePersonalTenants clears the deleted personal tenants that still hold
// a credential or a reclaim row. The two tables are swept one after the other,
// so a tenant that has both is cleared by the first sweep.
func (m *manager) reconcilePersonalTenants(ctx context.Context, pageSize int) error {
	return errors.Join(
		m.reconcilePersonalTenantsIn(ctx, &credentialRow{}, pageSize),
		m.reconcilePersonalTenantsIn(ctx, &reclaimRow{}, pageSize),
	)
}

// reconcilePersonalTenantsIn walks the personal tenants model's table holds,
// page by page in tenant order, and clears those that are deleted.
func (m *manager) reconcilePersonalTenantsIn(ctx context.Context, model any, pageSize int) error {
	var errs []error
	after := ""
	for {
		if err := ctx.Err(); err != nil {
			return errors.Join(append(errs, err)...)
		}
		var page []string
		err := m.db.WithContext(tenant.CrossTenant(ctx)).Model(model).
			Where("tenant_id LIKE ? AND tenant_id > ?", personal.IDPrefix+"%", after).
			Distinct().Order("tenant_id").Limit(pageSize).Pluck("tenant_id", &page).Error
		if err != nil {
			return errors.Join(append(errs,
				fmt.Errorf("credential.manager: listing the personal tenants holding rows: %w", err))...)
		}
		for _, tenantID := range page {
			// LIKE is case-insensitive on SQLite.
			if !personal.IsPersonalTenantID(tenantID) {
				continue
			}
			if err := m.reconcilePersonalTenant(ctx, tenantID); err != nil {
				errs = append(errs, err)
			}
		}
		if len(page) < pageSize {
			return errors.Join(errs...)
		}
		after = page[len(page)-1]
	}
}

// reconcilePersonalTenant clears tenantID when the roster table holds it as
// deleted, and leaves it alone when the table does not hold it or holds it
// otherwise.
func (m *manager) reconcilePersonalTenant(ctx context.Context, tenantID string) error {
	held, found, err := m.txCatalog.GetTx(ctx, m.db.WithContext(ctx), tenant.ID(tenantID))
	if err != nil {
		return fmt.Errorf("credential.manager: reading tenant %q: %w", tenantID, err)
	}
	if !found || held.Status != tenant.StatusDeleted {
		return nil
	}
	return m.memberPurgePersonal(ctx, tenantID)
}

// reconcilePairs walks every (tenant, user) pair that owns a credential, page
// by page in key order, and reconciles each in a tenant the table holds as
// live. The walk is keyed on the last pair of a page, so what a page purges
// does not shift the next one.
func (m *manager) reconcilePairs(ctx context.Context, pageSize int) error {
	var errs []error
	var after reconcilePair
	var scoped string
	var live bool
	for {
		if err := ctx.Err(); err != nil {
			return errors.Join(append(errs, err)...)
		}
		query := m.db.WithContext(tenant.CrossTenant(ctx)).Model(&credentialRow{}).
			Distinct("tenant_id", "owner_user").Where("owner_user <> ''")
		if after != (reconcilePair{}) {
			query = query.Where("(tenant_id > ? OR (tenant_id = ? AND owner_user > ?))",
				after.TenantID, after.TenantID, after.OwnerUser)
		}
		var page []reconcilePair
		if err := query.Order("tenant_id").Order("owner_user").Limit(pageSize).Scan(&page).Error; err != nil {
			return errors.Join(append(errs,
				fmt.Errorf("credential.manager: listing the users that own credentials: %w", err))...)
		}
		for _, pair := range page {
			user := authn.AccountID(pair.OwnerUser)
			if user.IsStatic() {
				continue
			}
			if pair.TenantID != scoped {
				var err error
				scoped = pair.TenantID
				if _, live, err = m.memberEnterTenant(ctx, scoped); err != nil {
					errs = append(errs, err)
				}
			}
			if !live {
				continue
			}
			if err := m.reconcileUser(ctx, pair.TenantID, user); err != nil {
				errs = append(errs, err)
			}
		}
		if len(page) < pageSize {
			return errors.Join(errs...)
		}
		after = page[len(page)-1]
	}
}

// reconcileUser reads the membership of user in tenantID and the account, then
// purges the user's credentials when there is no membership and otherwise sets
// both markers to what the two say. The membership is read with Membership,
// never IsMember, which answers false for a suspended member too.
func (m *manager) reconcileUser(ctx context.Context, tenantID string, user authn.AccountID) error {
	member, found, err := m.memberships.Membership(ctx, tenantID, user)
	if err != nil {
		m.reconcileUnreadable(ctx, tenantID, user)
		return nil
	}
	if !found {
		return m.memberPurge(ctx, tenantID, user)
	}
	marks := memberMarks{membershipSuspended: new(!member.Active)}
	account, err := m.accounts.Get(ctx, user)
	switch {
	case errors.Is(err, authn.ErrAccountNotFound):
	case err != nil:
		m.reconcileUnreadable(ctx, tenantID, user)
		return nil
	case account.Status == authn.StatusDisabled:
		marks.accountDisabled = new(true)
	case account.Status == authn.StatusActive:
		marks.accountDisabled = new(false)
	}
	_, err = m.memberMark(ctx, tenantID, user, marks)
	return err
}

// reconcileUnreadable logs that the state of a pair could not be read. It names
// the identifiers only.
func (m *manager) reconcileUnreadable(ctx context.Context, tenantID string, user authn.AccountID) {
	m.logger.Log(ctx, stopLevel(ctx, slog.LevelWarn),
		"credential.manager: the membership or account of a user could not be read; it is left as it is",
		slog.String("tenant_id", tenantID), slog.String("user", string(user)))
}
