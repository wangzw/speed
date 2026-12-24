package serviceaccount

import (
	"context"
	"errors"
	"net/http"

	"github.com/vislake/speed/pkg/audit"
	"github.com/vislake/speed/pkg/authn"
	speedhttp "github.com/vislake/speed/pkg/http"
)

func accountStatusOf(value string) (authn.AccountStatus, bool) {
	switch value {
	case "active":
		return authn.StatusActive, true
	case "disabled":
		return authn.StatusDisabled, true
	}
	return 0, false
}

func (p *product) listAccounts(ctx context.Context, group group, after string, limit int) (AuthnServiceAccountPage, error) {
	who, err := p.caller(ctx)
	if err != nil {
		return AuthnServiceAccountPage{}, err
	}
	if err = p.admit(group, who, false); err != nil {
		return AuthnServiceAccountPage{}, err
	}
	if err = p.checkGroup(group); err != nil {
		return AuthnServiceAccountPage{}, errNotFound
	}
	if limit < 0 {
		return AuthnServiceAccountPage{}, p.bad()
	}
	if err = p.asks(ctx, authn.Decision{Action: group.readAction(), Actor: who, Tenant: group.tenant}); err != nil {
		return AuthnServiceAccountPage{}, err
	}
	list, next, err := p.TenantServiceAccounts(ctx, group.tenant, authn.ServiceAccountQuery{Cursor: after, Limit: limit})
	if err != nil {
		return AuthnServiceAccountPage{}, p.answer("listing service accounts", err)
	}
	name := p.tenantName(ctx, group.tenant)
	entries := make([]AuthnServiceAccount, 0, len(list))
	for _, sa := range list {
		entries = append(entries, accountView(sa.Account, name))
	}
	return AuthnServiceAccountPage{Entries: entries, NextCursor: next}, nil
}

func (p *product) createAccount(ctx context.Context, group group, rawName string) (AuthnServiceAccount, error) {
	who, err := p.caller(ctx)
	if err != nil {
		return AuthnServiceAccount{}, err
	}
	if err = p.admit(group, who, false); err != nil {
		return AuthnServiceAccount{}, err
	}
	if err = p.checkGroup(group); err != nil {
		return AuthnServiceAccount{}, errNotFound
	}
	clean, err := displayName(rawName)
	if err != nil {
		return AuthnServiceAccount{}, p.bad()
	}
	if err = p.gateSignup(ctx, who); err != nil {
		return AuthnServiceAccount{}, err
	}
	if err = p.asks(ctx, authn.Decision{Action: group.writeAction(), Actor: who, Tenant: group.tenant}); err != nil {
		return AuthnServiceAccount{}, err
	}
	accountID, err := newID()
	if err != nil {
		return AuthnServiceAccount{}, p.faultUnavailable("generating a service account identifier", err)
	}
	actionID := newActionID()
	detail := group.withTenant(map[string]string{
		detailActionID: actionID,
		detailKind:     string(authn.KindService),
		detailSource:   authn.ReasonAdmin,
	})
	if err = p.auditRequired(ctx, mandatory(actionAccountCreate, audit.AccountObject(accountID), detail)); err != nil {
		return AuthnServiceAccount{}, err
	}
	sa, err := p.createWithID(ctx, authn.AccountID(accountID), group.tenant, clean)
	if err != nil {
		failed := failedAudit(actionAccountCreate, audit.AccountObject(accountID), actionID)
		failed.Detail = group.withTenant(failed.Detail)
		p.auditBestEffort(ctx, failed)
		return AuthnServiceAccount{}, p.answer("creating a service account", err)
	}
	return p.serviceAccountView(ctx, sa), nil
}

func (p *product) getAccount(ctx context.Context, group group, rawID string) (speedhttp.Reply, error) {
	who, err := p.caller(ctx)
	if err != nil {
		return nil, err
	}
	if err = p.admit(group, who, false); err != nil {
		return nil, err
	}
	if errors.Is(p.checkGroup(group), errNotFound) {
		return speedhttp.EmptyReply(http.StatusNotFound), nil
	}
	sa, err := p.ownedAccount(ctx, group, rawID)
	if errors.Is(err, errNotFound) {
		return speedhttp.EmptyReply(http.StatusNotFound), nil
	}
	if err != nil {
		return nil, p.answer("reading a service account", err)
	}
	if err = p.asks(ctx, authn.Decision{
		Action: group.readAction(), Actor: who, Tenant: group.tenant,
		Target: rawID, TargetAccount: rawID,
	}); err != nil {
		return nil, err
	}
	return speedhttp.JSONReply(http.StatusOK, p.serviceAccountView(ctx, sa)), nil
}

func (p *product) patchAccount(ctx context.Context, group group, rawID, rawName string) (speedhttp.Reply, error) {
	who, err := p.caller(ctx)
	if err != nil {
		return nil, err
	}
	if err = p.admit(group, who, false); err != nil {
		return nil, err
	}
	if errors.Is(p.checkGroup(group), errNotFound) {
		return speedhttp.EmptyReply(http.StatusNotFound), nil
	}
	clean, err := displayName(rawName)
	if err != nil {
		return nil, p.bad()
	}
	sa, err := p.ownedAccount(ctx, group, rawID)
	if errors.Is(err, errNotFound) {
		return speedhttp.EmptyReply(http.StatusNotFound), nil
	}
	if err != nil {
		return nil, p.answer("reading a service account", err)
	}
	if err = p.gateSignup(ctx, who); err != nil {
		return nil, err
	}
	if err = p.asks(ctx, authn.Decision{
		Action: group.writeAction(), Actor: who, Tenant: group.tenant,
		Target: rawID, TargetAccount: rawID,
	}); err != nil {
		return nil, err
	}
	actionID := newActionID()
	detail := group.withTenant(map[string]string{detailActionID: actionID, detailChange: "update"})
	if err = p.auditRequired(ctx, mandatory(actionAccountUpdate, audit.AccountObject(rawID), detail)); err != nil {
		return nil, err
	}
	if err = p.accountAdmin.SetDisplayName(ctx, authn.AccountID(rawID), clean); err != nil {
		failed := failedAudit(actionAccountUpdate, audit.AccountObject(rawID), actionID)
		failed.Detail = group.withTenant(failed.Detail)
		p.auditBestEffort(ctx, failed)
		return p.replyFailure("updating a service account", err)
	}
	sa.Account.DisplayName = clean
	return speedhttp.JSONReply(http.StatusOK, p.serviceAccountView(ctx, sa)), nil
}

func (p *product) deleteAccount(ctx context.Context, group group, rawID string) (speedhttp.Reply, error) {
	who, err := p.caller(ctx)
	if err != nil {
		return nil, err
	}
	if err = p.admit(group, who, false); err != nil {
		return nil, err
	}
	if errors.Is(p.checkGroup(group), errNotFound) {
		return speedhttp.EmptyReply(http.StatusNotFound), nil
	}
	if _, err = p.ownedAccount(ctx, group, rawID); errors.Is(err, errNotFound) {
		return speedhttp.EmptyReply(http.StatusNotFound), nil
	} else if err != nil {
		return nil, p.answer("reading a service account", err)
	}
	if err = p.gateSignup(ctx, who); err != nil {
		return nil, err
	}
	if err = p.asks(ctx, authn.Decision{
		Action: group.writeAction(), Actor: who, Tenant: group.tenant,
		Target: rawID, TargetAccount: rawID,
	}); err != nil {
		return nil, err
	}
	if err = p.require(who, p.freshLocalMulti()); err != nil {
		return nil, err
	}
	actionID := newActionID()
	detail := group.withTenant(map[string]string{detailActionID: actionID})
	if err = p.auditRequired(ctx, mandatory(actionAccountDelete, audit.AccountObject(rawID), detail)); err != nil {
		return nil, err
	}
	if err = p.accountAdmin.Delete(ctx, authn.AccountID(rawID), authn.ReasonAdmin); err != nil {
		failed := failedAudit(actionAccountDelete, audit.AccountObject(rawID), actionID)
		failed.Detail = group.withTenant(failed.Detail)
		p.auditBestEffort(ctx, failed)
		return p.replyFailure("deleting a service account", err)
	}
	return speedhttp.EmptyReply(http.StatusNoContent), nil
}

func (p *product) statusAccount(ctx context.Context, group group, rawID, rawStatus string) (speedhttp.Reply, error) {
	who, err := p.caller(ctx)
	if err != nil {
		return nil, err
	}
	if err = p.admit(group, who, false); err != nil {
		return nil, err
	}
	if errors.Is(p.checkGroup(group), errNotFound) {
		return speedhttp.EmptyReply(http.StatusNotFound), nil
	}
	status, ok := accountStatusOf(rawStatus)
	if !ok {
		return nil, p.bad()
	}
	sa, err := p.ownedAccount(ctx, group, rawID)
	if errors.Is(err, errNotFound) {
		return speedhttp.EmptyReply(http.StatusNotFound), nil
	}
	if err != nil {
		return nil, p.answer("reading a service account", err)
	}
	if err = p.gateSignup(ctx, who); err != nil {
		return nil, err
	}
	if err = p.asks(ctx, authn.Decision{
		Action: group.writeAction(), Actor: who, Tenant: group.tenant,
		Target: rawID, TargetAccount: rawID,
	}); err != nil {
		return nil, err
	}
	if err = p.require(who, p.freshLocalMulti()); err != nil {
		return nil, err
	}
	actionID := newActionID()
	detail := group.withTenant(map[string]string{detailActionID: actionID, detailChange: rawStatus})
	if err = p.auditRequired(ctx, mandatory(actionAccountDisable, audit.AccountObject(rawID), detail)); err != nil {
		return nil, err
	}
	if err = p.accountAdmin.SetStatus(ctx, authn.AccountID(rawID), status, authn.ReasonAdmin); err != nil {
		failed := failedAudit(actionAccountDisable, audit.AccountObject(rawID), actionID)
		failed.Detail = group.withTenant(failed.Detail)
		p.auditBestEffort(ctx, failed)
		return p.replyFailure("changing a service account's status", err)
	}
	sa.Account.Status = status
	return speedhttp.JSONReply(http.StatusOK, p.serviceAccountView(ctx, sa)), nil
}

func (p *product) handleAccountList(ctx context.Context, in serviceAccountListInput) (AuthnServiceAccountPage, error) {
	return p.listAccounts(ctx, platformGroup(), in.After, in.Limit)
}

func (p *product) handleTenantAccountList(ctx context.Context, in tenantServiceAccountListInput, _ *speedhttp.Meta) (speedhttp.Reply, error) {
	page, err := p.listAccounts(ctx, tenantGroup(in.Tenant), in.After, in.Limit)
	if errors.Is(err, errNotFound) {
		return speedhttp.EmptyReply(http.StatusNotFound), nil
	}
	if err != nil {
		return nil, err
	}
	return speedhttp.JSONReply(http.StatusOK, page), nil
}

func (p *product) handleAccountCreate(ctx context.Context, in AuthnServiceAccountCreate) (AuthnServiceAccount, error) {
	return p.createAccount(ctx, platformGroup(), in.DisplayName)
}

func (p *product) handleTenantAccountCreate(ctx context.Context, in tenantAuthnServiceAccountCreate, _ *speedhttp.Meta) (speedhttp.Reply, error) {
	view, err := p.createAccount(ctx, tenantGroup(in.Tenant), in.DisplayName)
	if errors.Is(err, errNotFound) {
		return speedhttp.EmptyReply(http.StatusNotFound), nil
	}
	if err != nil {
		return nil, err
	}
	return speedhttp.JSONReply(http.StatusCreated, view), nil
}

func (p *product) handleAccountGet(ctx context.Context, in serviceAccountIDInput, _ *speedhttp.Meta) (speedhttp.Reply, error) {
	return p.getAccount(ctx, platformGroup(), in.ID)
}

func (p *product) handleTenantAccountGet(ctx context.Context, in tenantServiceAccountIDInput, _ *speedhttp.Meta) (speedhttp.Reply, error) {
	return p.getAccount(ctx, tenantGroup(in.Tenant), in.ID)
}

func (p *product) handleAccountPatch(ctx context.Context, in AuthnServiceAccountPatch, _ *speedhttp.Meta) (speedhttp.Reply, error) {
	return p.patchAccount(ctx, platformGroup(), in.ID, in.DisplayName)
}

func (p *product) handleTenantAccountPatch(ctx context.Context, in tenantAuthnServiceAccountPatch, _ *speedhttp.Meta) (speedhttp.Reply, error) {
	return p.patchAccount(ctx, tenantGroup(in.Tenant), in.ID, in.DisplayName)
}

func (p *product) handleAccountDelete(ctx context.Context, in serviceAccountIDInput, _ *speedhttp.Meta) (speedhttp.Reply, error) {
	return p.deleteAccount(ctx, platformGroup(), in.ID)
}

func (p *product) handleTenantAccountDelete(ctx context.Context, in tenantServiceAccountIDInput, _ *speedhttp.Meta) (speedhttp.Reply, error) {
	return p.deleteAccount(ctx, tenantGroup(in.Tenant), in.ID)
}

func (p *product) handleAccountStatus(ctx context.Context, in AuthnServiceAccountStatus, _ *speedhttp.Meta) (speedhttp.Reply, error) {
	return p.statusAccount(ctx, platformGroup(), in.ID, in.Status)
}

func (p *product) handleTenantAccountStatus(ctx context.Context, in tenantAuthnServiceAccountStatus, _ *speedhttp.Meta) (speedhttp.Reply, error) {
	return p.statusAccount(ctx, tenantGroup(in.Tenant), in.ID, in.Status)
}
