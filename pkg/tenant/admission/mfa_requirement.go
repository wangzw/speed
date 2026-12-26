package admission

import (
	"context"
	"fmt"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/settings"
)

// RequiresMFA implements authn.TenantMFARequirement: whether any tenant the account is an active
// member of requires multi-factor, using the same platform OR tenant floor as the request-time
// judgement. With no store nothing requires it; a failed read is an error, never absent.
func (l *layer) RequiresMFA(ctx context.Context, id authn.AccountID) (bool, error) {
	tenants, err := l.TenantsRequiringMFA(ctx, id)
	if err != nil {
		return false, err
	}
	return len(tenants) > 0, nil
}

// TenantsRequiringMFA implements authn.TenantMFARequirement: the tenants of the account's active
// memberships where multi-factor is required, in membership read order. The platform floor, when
// in force, lists every active membership; otherwise each membership's own tenant row decides.
// With no store nothing requires it; a failed read is an error, never an empty list.
func (l *layer) TenantsRequiringMFA(ctx context.Context, id authn.AccountID) ([]string, error) {
	if l.store == nil {
		return nil, nil
	}
	platform, err := settings.Get[bool](l.store, settings.Global(), requireMFAKey)
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", requireMFAKey, err)
	}
	memberships, err := l.memberships.Tenants(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("listing the memberships of an account: %w", err)
	}
	var requiring []string
	for _, m := range memberships {
		if !m.Active {
			continue
		}
		if platform {
			requiring = append(requiring, m.Tenant)
			continue
		}
		if !nameableLayer(m.Tenant) {
			return nil, fmt.Errorf("reading %s: %w", requireMFAKey, errSettingLayer)
		}
		value, err := settings.Get[bool](l.store, settings.ForTenant(m.Tenant), requireMFAKey)
		if err != nil {
			return nil, fmt.Errorf("reading %s: %w", requireMFAKey, err)
		}
		if value {
			requiring = append(requiring, m.Tenant)
		}
	}
	return requiring, nil
}
