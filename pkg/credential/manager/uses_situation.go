package manager

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/tenant"
)

// situationTenant is the state of the tenant a use is judged in.
type situationTenant int

const (
	situationTenantServed situationTenant = iota
	situationTenantDisabled
	situationTenantDeleted
)

// situationTenantOf reads the state of tenantID through the catalog. Any
// answer of Enter other than a disabled or a deleted tenant is an internal
// error.
func (m *manager) situationTenantOf(ctx context.Context, tenantID string) (situationTenant, error) {
	_, err := m.catalog.Enter(ctx, tenant.ID(tenantID))
	switch {
	case err == nil:
		return situationTenantServed, nil
	case errors.Is(err, tenant.ErrTenantDeleted):
		return situationTenantDeleted, nil
	case errors.Is(err, tenant.ErrTenantDisabled):
		return situationTenantDisabled, nil
	}
	return 0, fmt.Errorf("credential.manager: reading the state of tenant %q: %w", tenantID, err)
}

// situationKind is one row of the design's table of situations. The constants
// follow the table's order, which is the order situationOf tries them in.
type situationKind int

const (
	situationIsTenantDeleted situationKind = iota + 1
	situationIsDeleted
	situationIsDeleting
	situationIsDisabled
	// situationIsWithheld is account-disabled, membership-suspended,
	// kind-missing and provider-missing; the reason says which.
	situationIsWithheld
	situationIsTenantDisabled
	situationIsInvalid
	situationIsEmpty
	situationIsValid
)

// situation is where a use stands: its row of the table and the reason that
// row carries, which is empty for a deleted tenant, an empty credential and a
// valid one.
type situation struct {
	kind   situationKind
	reason credential.Reason
}

// situationOf judges a use of the credential row, nil when that row is gone,
// in a tenant in state t; the first row of the table that holds wins. use is
// nil for Preview, which has no use row. It writes nothing and contacts no
// third party.
func (m *manager) situationOf(ctx context.Context, t situationTenant, row *credentialRow, use *useRow) situation {
	switch {
	case t == situationTenantDeleted:
		return situation{kind: situationIsTenantDeleted}
	case row == nil || (use != nil && use.CredentialDeleted):
		return situation{kind: situationIsDeleted, reason: credential.ReasonDeleted}
	case row.Deleting:
		return situation{kind: situationIsDeleting, reason: credential.ReasonDeleted}
	}
	switch u := m.kinds.unavailable(ctx, *row); u {
	case "":
	case credential.UnavailableDisabled:
		return situation{kind: situationIsDisabled, reason: credential.ReasonDisabled}
	default:
		return situation{kind: situationIsWithheld, reason: credential.Reason(u)}
	}
	switch {
	case t == situationTenantDisabled:
		return situation{kind: situationIsTenantDisabled, reason: credential.ReasonTenantDisabled}
	case row.State == string(credential.StateInvalid):
		return situation{kind: situationIsInvalid, reason: credential.ReasonInvalid}
	case row.State == string(credential.StateEmpty):
		return situation{kind: situationIsEmpty}
	}
	return situation{kind: situationIsValid}
}

// situationHeld is the value a use of a value credential would hand out. text
// is the encoded fields, empty when there is none, and expiresAt is nil when
// the value does not expire.
type situationHeld struct {
	text      string
	version   int64
	expiresAt *int64
}

// situationHeldOf returns the value use of row would hand out: the use's own
// for a kind that issues per holder, the shared value for a kind that does not
// and the original's fields for a static kind. While the kind is missing it
// takes the use's value when there is one and otherwise the shared value,
// never the original, which may be a renewable state.
func (m *manager) situationHeldOf(row credentialRow, use useRow) situationHeld {
	perHolder := situationHeld{text: use.Value, version: use.Version, expiresAt: use.ValueExpiresAt}
	shared := situationHeld{text: row.Value, version: row.Version, expiresAt: row.ValueExpiresAt}
	kind, known := m.kinds.lookup(row.Kind)
	switch {
	case !known && use.Value != "":
		return perHolder
	case !known:
		return shared
	case kind.Renewer == nil:
		return situationHeld{text: row.Fields, version: row.Version}
	case kind.Renewer.PerHolder():
		return perHolder
	}
	return shared
}

// usable reports whether there is a value and it has not expired at now.
func (v situationHeld) usable(now time.Time) bool {
	return v.text != "" && (v.expiresAt == nil || *v.expiresAt > now.UnixMilli())
}

// yields reports whether a value use in s may hand out held at now; handedOut
// is whether the alias has handed out a value before.
func (s situation) yields(held situationHeld, handedOut bool, now time.Time) bool {
	switch s.kind {
	case situationIsWithheld:
		return handedOut && held.usable(now)
	case situationIsTenantDisabled, situationIsInvalid, situationIsValid:
		return held.usable(now)
	default:
		return false
	}
}

// unavailable answers the error, wrapping credential.ErrUnavailable, that alias
// of h gets in s. It names the reason and nothing of the value.
func (s situation) unavailable(h credential.Holder, alias string) error {
	if s.kind == situationIsTenantDeleted {
		return fmt.Errorf("%w: alias %q of holder %s/%s: the tenant has been deleted",
			credential.ErrUnavailable, alias, h.Kind, h.ID)
	}
	return fmt.Errorf("%w: alias %q of holder %s/%s: reason %q", credential.ErrUnavailable, alias, h.Kind, h.ID, s.reason)
}
