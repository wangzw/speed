package policy

import (
	"context"
	"fmt"
	"slices"
	"sync"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authz"
	"github.com/vislake/speed/pkg/tenant"
)

func (p *product) SoleTenantAdminTenant(ctx context.Context, account string) (string, bool, error) {
	if account == "" {
		return "", false, nil
	}
	rows, err := p.adminBindings(ctx, account)
	if err != nil {
		return "", false, err
	}
	if len(rows) == 0 {
		return "", false, nil
	}
	if p.roster == nil {
		return "", false, fmt.Errorf("authz/policy: the tenant roster is not assembled, so no tenant " +
			"administrator binding can be judged in service")
	}

	inService, err := p.serviceableTenants(ctx)
	if err != nil {
		return "", false, err
	}
	// The answer is the first tenant by identifier, so it is stable across replicas and runs.
	ids := make([]string, 0, len(rows))
	for id := range rows {
		ids = append(ids, id)
	}
	slices.Sort(ids)

	for _, id := range ids {
		tally := rows[id]
		if !tally.holds || id == string(authz.PlatformDomain) {
			continue
		}
		if !inService[id] {
			continue
		}
		sole, err := p.soleUserTenantAdmin(ctx, account, tally)
		if err != nil {
			return "", false, err
		}
		if !sole {
			continue
		}
		if p.writeGuard != nil {
			denied, guardErr := p.writeGuard.Denied(ctx, id, authz.WriteBinding)
			if guardErr != nil {
				return "", false, fmt.Errorf("authz/policy: asking the write guard about tenant %q: %w", id, guardErr)
			}
			if denied {
				continue
			}
		}
		return id, true, nil
	}
	return "", false, nil
}

func (p *product) soleUserTenantAdmin(ctx context.Context, account string, tally adminTally) (bool, error) {
	if p.accounts == nil {
		return tally.total == 1, nil
	}
	kinds, err := p.accountKinds(ctx, tally.accounts...)
	if err != nil {
		return false, err
	}
	users := 0
	target := false
	for _, holder := range tally.accounts {
		if kinds[holder] != authn.KindUser {
			continue
		}
		users++
		if holder == account {
			target = true
		}
	}
	return target && users == 1, nil
}

func (p *product) OwnsActiveBusinessTenant(ctx context.Context, account string) (string, bool, error) {
	if account == "" {
		return "", false, nil
	}
	if p.roster == nil {
		return "", false, fmt.Errorf("authz/policy: the tenant roster is not assembled, so no organization " +
			"owner can be judged")
	}
	tenants, err := p.roster.List(ctx)
	if err != nil {
		return "", false, fmt.Errorf("authz/policy: reading the roster: %w", err)
	}
	ids := make([]string, 0, 1)
	for _, t := range tenants {
		if t.Status != tenant.StatusActive || t.OwnerAccount != account {
			continue
		}
		id := string(t.ID)
		if id == string(authz.PlatformDomain) {
			continue
		}
		if p.writeGuard != nil {
			denied, guardErr := p.writeGuard.Denied(ctx, id, authz.WriteBinding)
			if guardErr != nil {
				return "", false, fmt.Errorf("authz/policy: asking the write guard about tenant %q: %w", id, guardErr)
			}
			if denied {
				continue
			}
		}
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return "", false, nil
	}
	slices.Sort(ids)
	return ids[0], true, nil
}

func (p *product) LockAccountAdministration(ctx context.Context, account string) (func(), error) {
	if account == "" {
		return func() {}, nil
	}
	rows, err := p.adminBindings(ctx, account)
	if err != nil {
		return nil, err
	}
	locked := make(map[string]bool, len(rows))
	for id, tally := range rows {
		if tally.holds {
			locked[id] = true
		}
	}
	if p.membershipReads != nil {
		memberOf, err := p.activeMembershipTenants(ctx, account)
		if err != nil {
			return nil, err
		}
		for id := range memberOf {
			locked[id] = true
		}
	}
	tenants := make([]string, 0, len(locked))
	for id := range locked {
		tenants = append(tenants, id)
	}
	slices.Sort(tenants)

	held := make([]func(), 0, len(tenants))
	var once sync.Once
	release := func() {
		once.Do(func() {
			// Locks are released in reverse order, the way they were taken.
			for i := len(held) - 1; i >= 0; i-- {
				held[i]()
			}
		})
	}
	for _, id := range tenants {
		lease, lockErr := p.tenantLock.Lock(ctx, id)
		if lockErr != nil {
			release()
			return nil, fmt.Errorf("authz/policy: taking the tenant lock of %q for account %q: %w",
				id, account, lockErr)
		}
		held = append(held, lease)
	}
	return release, nil
}

func (p *product) activeMembershipTenants(ctx context.Context, account string) (map[string]bool, error) {
	memberships, err := p.membershipReads.Tenants(ctx, authn.AccountID(account))
	if err != nil {
		return nil, fmt.Errorf("authz/policy: reading the memberships of account %q: %w", account, err)
	}
	if len(memberships) == 0 {
		return nil, nil
	}
	var inService map[string]bool
	if p.roster != nil {
		inService, err = p.serviceableTenants(ctx)
		if err != nil {
			return nil, err
		}
	}
	out := make(map[string]bool, len(memberships))
	for _, member := range memberships {
		if !member.Active {
			continue
		}
		id := member.Tenant
		if id == string(authz.PlatformDomain) {
			continue
		}
		if inService != nil && !inService[id] {
			continue
		}
		if p.writeGuard != nil {
			denied, guardErr := p.writeGuard.Denied(ctx, id, authz.WriteBinding)
			if guardErr != nil {
				return nil, fmt.Errorf("authz/policy: asking the write guard about tenant %q: %w", id, guardErr)
			}
			if denied {
				continue
			}
		}
		out[id] = true
	}
	return out, nil
}

type adminTally struct {
	total    int
	holds    bool
	accounts []string
}

func (p *product) adminBindings(ctx context.Context, account string) (map[string]adminTally, error) {
	var rows []struct {
		TenantID  string `gorm:"column:tenant_id"`
		AccountID string `gorm:"column:account_id"`
	}
	query := p.crossing(ctx).Model(&bindingRow{}).
		Select("tenant_id, account_id").
		Where("role = ?", string(authz.TenantAdminRole)).
		Order("tenant_id, account_id")
	if err := query.Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("authz/policy: reading the tenant administrators: %w", err)
	}
	tally := make(map[string]adminTally, len(rows))
	for _, row := range rows {
		entry := tally[row.TenantID]
		entry.total++
		entry.accounts = append(entry.accounts, row.AccountID)
		if row.AccountID == account {
			entry.holds = true
		}
		tally[row.TenantID] = entry
	}
	return tally, nil
}

func (p *product) serviceableTenants(ctx context.Context) (map[string]bool, error) {
	tenants, err := p.roster.List(ctx)
	if err != nil {
		return nil, fmt.Errorf("authz/policy: reading the roster: %w", err)
	}
	active := make(map[string]bool, len(tenants))
	for _, t := range tenants {
		if t.Status == tenant.StatusActive {
			active[string(t.ID)] = true
		}
	}
	return active, nil
}
