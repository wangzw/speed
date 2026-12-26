package ownership

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authz"
	"github.com/vislake/speed/pkg/clock"
	"github.com/vislake/speed/pkg/tenant"
)

// RequestTransfer implements tenant.OrganizationWriter: it records a pending request and changes
// nothing else. The target must be an active account and member, the organization must have an
// owner, and an existing pending request is refused.
func (p *product) RequestTransfer(ctx context.Context, id tenant.ID, target, expectedOwner string) (tenant.TransferRequest, error) {
	if err := checkTenant(id); err != nil {
		return tenant.TransferRequest{}, err
	}
	if err := checkAccount(target); err != nil {
		return tenant.TransferRequest{}, err
	}
	now := clock.NowUTC(p.clock)
	release, err := p.lock.Lock(ctx, string(id))
	if err != nil {
		return tenant.TransferRequest{}, fmt.Errorf("%s: taking the tenant lock: %w", ModuleName, err)
	}
	defer release()

	if checkErr := p.requireActiveAccount(ctx, target); checkErr != nil {
		return tenant.TransferRequest{}, checkErr
	}
	if checkErr := p.settleExpiredForTenant(ctx, id, now); checkErr != nil {
		return tenant.TransferRequest{}, checkErr
	}

	request := tenant.TransferRequest{
		ID:          uuid.NewString(),
		Tenant:      id,
		To:          target,
		RequestedAt: now,
		ExpiresAt:   now.Add(transferRequestTTL),
		Status:      tenant.TransferPending,
	}
	var rosterRow *tenant.Tenant
	err = p.begin(ctx, func(tx *gorm.DB) error {
		held, found, readErr := p.txRoster.GetTx(ctx, tx, id)
		if readErr != nil {
			return readErr
		}
		if !found {
			return fmt.Errorf("%w: no tenant has identifier %q", tenant.ErrInvalidTenant, id)
		}
		if held.Status == tenant.StatusDeleted {
			return fmt.Errorf("%w: identifier %q", tenant.ErrTenantDeleted, id)
		}
		if expectedOwner != "" && held.OwnerAccount != expectedOwner {
			return fmt.Errorf("%w: identifier %q", tenant.ErrOwnerChanged, id)
		}
		if held.OwnerAccount == "" {
			return fmt.Errorf("%w: identifier %q", tenant.ErrNoOwner, id)
		}
		if held.OwnerAccount == target {
			return fmt.Errorf("%w: identifier %q", tenant.ErrTransferTargetIsOwner, id)
		}
		request.From = held.OwnerAccount
		rosterRow = &held

		member, found, readErr := p.membershipWriter.MembershipTx(ctx, tx, string(id), authn.AccountID(target))
		if readErr != nil {
			return fmt.Errorf("%s: reading the target's membership: %w", ModuleName, readErr)
		}
		if !found || !member.Active {
			return fmt.Errorf("%w: account %q is not an active member of tenant %q",
				tenant.ErrOwnerNotMember, target, id)
		}

		row := transferRow{
			ID:          request.ID,
			TenantID:    string(id),
			FromAccount: request.From,
			ToAccount:   target,
			Status:      statusPending,
			RequestedAt: request.RequestedAt,
			ExpiresAt:   request.ExpiresAt,
		}
		if writeErr := tx.WithContext(ctx).Create(&row).Error; writeErr != nil {
			if isUniqueViolation(writeErr) {
				return fmt.Errorf("%w: identifier %q", tenant.ErrTransferAlreadyPending, id)
			}
			return writeErr
		}
		return nil
	})
	if err != nil {
		if isTransferRefusal(err) {
			return tenant.TransferRequest{}, err
		}
		return tenant.TransferRequest{}, fmt.Errorf("%s: requesting the owner transfer of tenant %q: %w", ModuleName, id, err)
	}
	p.notify(ctx, id, notificationTransferRequested, target, map[string]any{
		"tenant":       string(id),
		"organization": p.organizationNameOf(ctx, id, rosterRow),
		"owner":        p.personNameOf(ctx, request.From, notificationTransferRequested, id),
		"request":      request.ID,
		"expires_at":   request.ExpiresAt,
	}, request.ID)
	return request, nil
}

// CancelTransfer implements tenant.OrganizationWriter. The request must belong
// to the tenant in id and still be pending; a caller with an expectation must
// still match the roster row. No result notification is sent.
func (p *product) CancelTransfer(ctx context.Context, id tenant.ID, requestID, expectedOwner string) error {
	if err := checkTenant(id); err != nil {
		return err
	}
	now := clock.NowUTC(p.clock)
	if err := p.settleExpiredRequest(ctx, requestID, now); err != nil {
		return err
	}
	row, found, err := p.getRequest(ctx, p.database.DB(), requestID)
	if err != nil {
		return err
	}
	if !found || tenant.ID(row.TenantID) != id {
		return fmt.Errorf("%w: request %q", tenant.ErrTransferNotFound, requestID)
	}
	if checkErr := refusalOf(row, now); checkErr != nil {
		return checkErr
	}

	release, err := p.lock.Lock(ctx, string(id))
	if err != nil {
		return fmt.Errorf("%s: taking the tenant lock: %w", ModuleName, err)
	}
	defer release()

	err = p.begin(ctx, func(tx *gorm.DB) error {
		if expectedOwner != "" {
			held, found, readErr := p.txRoster.GetTx(ctx, tx, id)
			if readErr != nil {
				return readErr
			}
			if !found {
				return fmt.Errorf("%w: no tenant has identifier %q", tenant.ErrInvalidTenant, id)
			}
			if held.Status == tenant.StatusDeleted {
				return fmt.Errorf("%w: identifier %q", tenant.ErrTenantDeleted, id)
			}
			if held.OwnerAccount != expectedOwner {
				return fmt.Errorf("%w: identifier %q", tenant.ErrOwnerChanged, id)
			}
		}
		resolved, writeErr := resolveRequest(ctx, tx, requestID, statusCancelled, now)
		if writeErr != nil {
			return writeErr
		}
		if !resolved {
			return fmt.Errorf("%w: request %q", tenant.ErrTransferNotPending, requestID)
		}
		return nil
	})
	if err != nil {
		if isTransferRefusal(err) {
			return err
		}
		return fmt.Errorf("%s: cancelling the owner-transfer request %q: %w", ModuleName, requestID, err)
	}
	return nil
}

// PendingTransfer implements tenant.OrganizationWriter. Expired rows are
// settled first, so the answer never names a request whose window has passed.
func (p *product) PendingTransfer(ctx context.Context, id tenant.ID) (tenant.TransferRequest, bool, error) {
	if err := checkTenant(id); err != nil {
		return tenant.TransferRequest{}, false, err
	}
	if err := p.settleExpiredForTenant(ctx, id, clock.NowUTC(p.clock)); err != nil {
		return tenant.TransferRequest{}, false, err
	}
	row, found, err := p.pendingRowForTenant(ctx, p.database.DB(), id)
	if err != nil || !found {
		return tenant.TransferRequest{}, false, err
	}
	return requestOf(row), true, nil
}

// ConfirmTransfer implements tenant.OwnershipTarget and is the only path that writes the roster's
// owner column from a request. Under the tenant lock it re-checks the request, the target and the
// requester, then writes the owner, the binding and the confirmed state in one transaction.
func (p *product) ConfirmTransfer(ctx context.Context, requestID, target string) error {
	now := clock.NowUTC(p.clock)
	if err := p.settleExpiredRequest(ctx, requestID, now); err != nil {
		return err
	}
	row, _, err := p.targetRow(ctx, requestID, target)
	if err != nil {
		return err
	}
	if checkErr := refusalOf(row, now); checkErr != nil {
		return checkErr
	}
	tenantID := tenant.ID(row.TenantID)
	release, err := p.lock.Lock(ctx, string(tenantID))
	if err != nil {
		return fmt.Errorf("%s: taking the tenant lock: %w", ModuleName, err)
	}
	defer release()

	// Re-read under the lock: another writer may have resolved the request
	// between the read above and the lock.
	row, _, err = p.getRequest(ctx, p.database.DB(), requestID)
	if err != nil {
		return err
	}
	if checkErr := refusalOf(row, now); checkErr != nil {
		return checkErr
	}
	if checkErr := p.requireActiveAccount(ctx, target); checkErr != nil {
		return checkErr
	}

	var after []func(context.Context) error
	var rosterRow tenant.Tenant
	err = p.begin(ctx, func(tx *gorm.DB) error {
		held, written, writeErr := p.confirmOwnerTx(ctx, tx, tenantID, target, row.FromAccount)
		if writeErr != nil {
			return writeErr
		}
		rosterRow = held
		after = append(after, written...)
		resolved, writeErr := resolveRequest(ctx, tx, requestID, statusConfirmed, now)
		if writeErr != nil {
			return writeErr
		}
		if !resolved {
			return fmt.Errorf("%w: request %q", tenant.ErrTransferNotPending, requestID)
		}
		return nil
	})
	if err != nil {
		if isTransferRefusal(err) {
			return err
		}
		return fmt.Errorf("%s: confirming the owner-transfer request %q: %w", ModuleName, requestID, err)
	}
	p.runAfter(ctx, after)
	p.notify(ctx, tenantID, notificationTransferConfirmed, row.FromAccount, map[string]any{
		"tenant":       string(tenantID),
		"organization": p.organizationNameOf(ctx, tenantID, &rosterRow),
		"responder":    p.personNameOf(ctx, row.ToAccount, notificationTransferConfirmed, tenantID),
	}, requestID+":confirmed")
	return nil
}

// DeclineTransfer implements tenant.OwnershipTarget. Ownership does not change;
// the requester is told the request ended.
func (p *product) DeclineTransfer(ctx context.Context, requestID, target string) error {
	now := clock.NowUTC(p.clock)
	if err := p.settleExpiredRequest(ctx, requestID, now); err != nil {
		return err
	}
	row, _, err := p.targetRow(ctx, requestID, target)
	if err != nil {
		return err
	}
	if checkErr := refusalOf(row, now); checkErr != nil {
		return checkErr
	}
	tenantID := tenant.ID(row.TenantID)
	release, err := p.lock.Lock(ctx, string(tenantID))
	if err != nil {
		return fmt.Errorf("%s: taking the tenant lock: %w", ModuleName, err)
	}
	defer release()

	tenantDB := p.database.DB()
	row, _, err = p.getRequest(ctx, tenantDB, requestID)
	if err != nil {
		return err
	}
	if checkErr := refusalOf(row, now); checkErr != nil {
		return checkErr
	}
	resolved, err := resolveRequest(ctx, tenantDB, requestID, statusDeclined, now)
	if err != nil {
		return fmt.Errorf("%s: declining the owner-transfer request %q: %w", ModuleName, requestID, err)
	}
	if !resolved {
		return fmt.Errorf("%w: request %q", tenant.ErrTransferNotPending, requestID)
	}
	p.notify(ctx, tenantID, notificationTransferDeclined, row.FromAccount, map[string]any{
		"tenant":       string(tenantID),
		"organization": p.organizationNameOf(ctx, tenantID, nil),
		"responder":    p.personNameOf(ctx, row.ToAccount, notificationTransferDeclined, tenantID),
	}, requestID+":declined")
	return nil
}

// PendingTransfersFor implements tenant.OwnershipTarget.
func (p *product) PendingTransfersFor(ctx context.Context, target string) ([]tenant.TransferRequest, error) {
	if err := checkAccount(target); err != nil {
		return nil, err
	}
	if err := p.settleExpiredForTarget(ctx, target, clock.NowUTC(p.clock)); err != nil {
		return nil, err
	}
	rows, err := p.pendingRowsForTarget(ctx, target)
	if err != nil {
		return nil, err
	}
	out := make([]tenant.TransferRequest, len(rows))
	for i, row := range rows {
		out[i] = requestOf(row)
	}
	return out, nil
}

// TransferFor implements tenant.OwnershipTarget.
func (p *product) TransferFor(ctx context.Context, requestID, target string) (tenant.TransferRequest, error) {
	if err := checkAccount(target); err != nil {
		return tenant.TransferRequest{}, err
	}
	if err := p.settleExpiredRequest(ctx, requestID, clock.NowUTC(p.clock)); err != nil {
		return tenant.TransferRequest{}, err
	}
	row, _, err := p.targetRow(ctx, requestID, target)
	if err != nil {
		return tenant.TransferRequest{}, err
	}
	return requestOf(row), nil
}

func (p *product) targetRow(ctx context.Context, requestID, target string) (transferRow, bool, error) {
	row, found, err := p.getRequest(ctx, p.database.DB(), requestID)
	if err != nil {
		return transferRow{}, false, err
	}
	if !found {
		return transferRow{}, false, fmt.Errorf("%w: request %q", tenant.ErrTransferNotFound, requestID)
	}
	if row.ToAccount != target {
		return transferRow{}, false, fmt.Errorf("%w: request %q", tenant.ErrTransferNotTarget, requestID)
	}
	return row, true, nil
}

func refusalOf(row transferRow, now time.Time) error {
	switch statusOf(row.Status) {
	case tenant.TransferPending:
		if !now.Before(row.ExpiresAt) {
			return fmt.Errorf("%w: request %q", tenant.ErrTransferExpired, row.ID)
		}
		return nil
	case tenant.TransferExpired:
		return fmt.Errorf("%w: request %q", tenant.ErrTransferExpired, row.ID)
	default:
		return fmt.Errorf("%w: request %q", tenant.ErrTransferNotPending, row.ID)
	}
}

// confirmOwnerTx is the transfer's write body: it re-reads the roster under the
// transaction, checks the requester still owns it, checks the target's
// membership under the account's row lock, grants tenant-admin when missing and
// writes the owner column. It returns the roster row it read and the after-commit
// work the writes queued. The caller marks the request confirmed in the same transaction.
func (p *product) confirmOwnerTx(ctx context.Context, tx *gorm.DB, id tenant.ID, target, expectedOwner string) (tenant.Tenant, []func(context.Context) error, error) {
	var after []func(context.Context) error
	held, found, err := p.txRoster.GetTx(ctx, tx, id)
	if err != nil {
		return tenant.Tenant{}, nil, err
	}
	if !found {
		return tenant.Tenant{}, nil, fmt.Errorf("%w: no tenant has identifier %q", tenant.ErrInvalidTenant, id)
	}
	if held.Status == tenant.StatusDeleted {
		return tenant.Tenant{}, nil, fmt.Errorf("%w: identifier %q", tenant.ErrTenantDeleted, id)
	}
	if held.OwnerAccount != expectedOwner {
		return tenant.Tenant{}, nil, fmt.Errorf("%w: identifier %q", tenant.ErrOwnerChanged, id)
	}

	member, found, err := p.membershipWriter.MembershipTx(ctx, tx, string(id), authn.AccountID(target))
	if err != nil {
		return tenant.Tenant{}, nil, fmt.Errorf("%s: reading the target's membership: %w", ModuleName, err)
	}
	if !found || !member.Active {
		return tenant.Tenant{}, nil, fmt.Errorf("%w: account %q is not an active member of tenant %q",
			tenant.ErrOwnerNotMember, target, id)
	}

	if held.OwnerAccount != target {
		granted, writeErr := p.txManager.PutBindingTx(ctx, tx, authz.Binding{
			Tenant:    string(id),
			Account:   target,
			Role:      authz.Role(authz.TenantAdminRole),
			GrantedAt: clock.NowUTC(p.clock),
		})
		if writeErr != nil {
			return tenant.Tenant{}, nil, fmt.Errorf("granting the tenant-admin role to the new owner: %w", writeErr)
		}
		after = append(after, granted)
	}

	owner, writeErr := p.txRoster.SetOwnerTx(ctx, tx, id, target)
	if writeErr != nil {
		return tenant.Tenant{}, nil, writeErr
	}
	after = append(after, owner)
	return held, after, nil
}

func (p *product) requireActiveAccount(ctx context.Context, target string) error {
	account, err := p.accounts.Get(ctx, authn.AccountID(target))
	if errors.Is(err, authn.ErrAccountNotFound) || errors.Is(err, authn.ErrInvalidAccountID) {
		return fmt.Errorf("%w: account %q", tenant.ErrOwnerInactive, target)
	}
	if err != nil {
		return fmt.Errorf("%s: reading the target's account: %w", ModuleName, err)
	}
	if account.Kind != authn.KindUser {
		return fmt.Errorf("%w: account %q is a service account", tenant.ErrOwnerNotUser, target)
	}
	if account.Status != authn.StatusActive {
		return fmt.Errorf("%w: account %q is %s", tenant.ErrOwnerInactive, target, account.Status)
	}
	return nil
}

func isTransferRefusal(err error) bool {
	for _, sentinel := range []error{
		tenant.ErrInvalidTenant, tenant.ErrTenantDeleted, tenant.ErrOwnerNotMember,
		tenant.ErrOwnerNotUser, tenant.ErrOwnerInactive, tenant.ErrOwnerChanged, tenant.ErrNoOwner,
		tenant.ErrTransferNotFound, tenant.ErrTransferNotTarget, tenant.ErrTransferNotPending,
		tenant.ErrTransferExpired, tenant.ErrTransferAlreadyPending, tenant.ErrTransferTargetIsOwner,
	} {
		if errors.Is(err, sentinel) {
			return true
		}
	}
	return false
}
