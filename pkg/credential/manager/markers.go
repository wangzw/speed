package manager

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/tenant"
)

// AccountDisabled implements authn.AccountLifecycle: it sets account_disabled
// on the user-level credentials the account owns in every tenant. The call is
// the notification; it does not read the account.
func (m *manager) AccountDisabled(ctx context.Context, id authn.AccountID) error {
	return m.memberMarkAccount(ctx, id, true)
}

// AccountEnabled implements authn.AccountLifecycle: it clears account_disabled
// on the user-level credentials the account owns in every tenant.
func (m *manager) AccountEnabled(ctx context.Context, id authn.AccountID) error {
	return m.memberMarkAccount(ctx, id, false)
}

// memberMarks names the markers memberMark writes and the value each takes. A
// nil field is left as it is.
type memberMarks struct {
	accountDisabled     *bool
	membershipSuspended *bool
}

// differs returns the condition that holds for a credential row whose markers
// are not already as m says, with its arguments. The condition is empty when m
// names no marker.
func (k memberMarks) differs() (string, []any) {
	var terms []string
	var args []any
	if k.accountDisabled != nil {
		terms = append(terms, "account_disabled <> ?")
		args = append(args, *k.accountDisabled)
	}
	if k.membershipSuspended != nil {
		terms = append(terms, "membership_suspended <> ?")
		args = append(args, *k.membershipSuspended)
	}
	if len(terms) == 0 {
		return "", nil
	}
	return "(" + strings.Join(terms, " OR ") + ")", args
}

// values returns the columns to write.
func (k memberMarks) values() map[string]any {
	set := make(map[string]any, 2)
	if k.accountDisabled != nil {
		set["account_disabled"] = *k.accountDisabled
	}
	if k.membershipSuspended != nil {
		set["membership_suspended"] = *k.membershipSuspended
	}
	return set
}

// memberMarkAccount writes account_disabled for user in every tenant where the
// user owns a credential, one transaction per tenant. A tenant that fails does
// not stop the others; the joined errors are returned.
func (m *manager) memberMarkAccount(ctx context.Context, user authn.AccountID, disabled bool) error {
	tenants, err := m.memberCredentialTenants(ctx, user)
	if err != nil {
		return err
	}
	var errs []error
	for _, tenantID := range tenants {
		if _, err := m.memberMark(ctx, tenantID, user, memberMarks{accountDisabled: &disabled}); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// memberCredentialTenants lists, in order, every tenant where user owns a
// credential, the personal tenant included.
func (m *manager) memberCredentialTenants(ctx context.Context, user authn.AccountID) ([]string, error) {
	var tenants []string
	err := m.db.WithContext(tenant.CrossTenant(ctx)).Model(&credentialRow{}).
		Where("owner_user = ?", string(user)).Distinct().Order("tenant_id").Pluck("tenant_id", &tenants).Error
	if err != nil {
		return nil, fmt.Errorf("credential.manager: listing the tenants where %q owns credentials: %w", user, err)
	}
	return tenants, nil
}

// memberMark writes marks on the credentials user owns in tenantID, never on a
// tenant-level one, and reports whether any row changed. Only rows whose
// markers differ are updated. The change sequence of each holder that uses one
// of them goes up through changes.bump in the same transaction, so a repeated
// call changes nothing and bumps nothing. A tenant the roster table does not
// hold, or holds as deleted, is left alone; a disabled one is marked.
func (m *manager) memberMark(
	ctx context.Context, tenantID string, user authn.AccountID, marks memberMarks,
) (bool, error) {
	differs, args := marks.differs()
	if differs == "" {
		return false, nil
	}
	entered, live, err := m.memberEnterTenant(ctx, tenantID)
	if err != nil || !live {
		return false, err
	}
	changed := false
	err = m.transact(entered, func(tx *gorm.DB) error {
		changed = false
		// The credential rows are locked before their uses are read, so that a
		// holder taking one of them meanwhile is either seen here or waits.
		var ids []string
		stepErr := tx.Raw(`SELECT id FROM `+credentialsTable+` WHERE tenant_id = ? AND owner_user = ? AND `+differs+
			` ORDER BY id`+m.stmts.Lock, append([]any{tenantID, string(user)}, args...)...).Scan(&ids).Error
		if stepErr != nil {
			return fmt.Errorf("locking the credentials to mark: %w", stepErr)
		}
		if len(ids) == 0 {
			return nil
		}
		var users []struct{ HolderKind, HolderID string }
		stepErr = tx.Model(&useRow{}).Distinct("holder_kind", "holder_id").Where("credential_id IN ?", ids).
			Order("holder_kind").Order("holder_id").Scan(&users).Error
		if stepErr != nil {
			return fmt.Errorf("listing the holders of the credentials to mark: %w", stepErr)
		}
		if stepErr = tx.Model(&credentialRow{}).Where("id IN ?", ids).Updates(marks.values()).Error; stepErr != nil {
			return fmt.Errorf("writing the markers: %w", stepErr)
		}
		changed = true
		if len(users) == 0 {
			return nil
		}
		holders := make([]credential.Holder, 0, len(users))
		for _, u := range users {
			holders = append(holders, credential.Holder{Kind: u.HolderKind, ID: u.HolderID})
		}
		if stepErr = m.changes.bump(tx, tenantID, holders); stepErr != nil {
			return fmt.Errorf("advancing the change sequences: %w", stepErr)
		}
		return nil
	})
	if err != nil {
		return false, fmt.Errorf("credential.manager: marking the credentials of %q in tenant %q: %w", user, tenantID, err)
	}
	return changed, nil
}
