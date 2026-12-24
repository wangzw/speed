package serviceaccount

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/vislake/speed/pkg/audit"
	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/internal/mount"
	speedhttp "github.com/vislake/speed/pkg/http"
)

func (p *product) listSecrets(ctx context.Context, group group, rawID string) (speedhttp.Reply, error) {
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
	accountID := string(sa.Account.ID)
	if err = p.asks(ctx, authn.Decision{
		Action: group.readAction(), Actor: who, Tenant: group.tenant,
		Target: accountID, TargetAccount: accountID,
	}); err != nil {
		return nil, err
	}
	secrets, err := p.ListServiceSecrets(ctx, sa.Account.ID)
	if err != nil {
		return p.replyFailure("listing a service account's secrets", err)
	}
	return speedhttp.JSONReply(http.StatusOK, p.secretList(ctx, secrets)), nil
}

func (p *product) createSecret(ctx context.Context, group group, rawID, label string, expires *time.Time) (speedhttp.Reply, error) {
	who, err := p.caller(ctx)
	if err != nil {
		return nil, err
	}
	if err = p.admit(group, who, true); err != nil {
		return nil, err
	}
	if errors.Is(p.checkGroup(group), errNotFound) {
		return speedhttp.EmptyReply(http.StatusNotFound), nil
	}
	if err = checkSecretLabel(label); err != nil {
		return nil, p.answer("issuing a service secret", err)
	}
	sa, err := p.ownedAccount(ctx, group, rawID)
	if errors.Is(err, errNotFound) {
		return speedhttp.EmptyReply(http.StatusNotFound), nil
	}
	if err != nil {
		return nil, p.answer("reading a service account", err)
	}
	accountID := sa.Account.ID
	if err = p.gateSignup(ctx, who); err != nil {
		return nil, err
	}
	if err = p.asks(ctx, authn.Decision{
		Action: group.writeAction(), Actor: who, Tenant: group.tenant,
		Target: string(accountID), TargetAccount: string(accountID),
	}); err != nil {
		return nil, err
	}
	if err = p.require(who, p.freshLocalMulti()); err != nil {
		return nil, err
	}
	if _, err = p.secretExpiry(expires, p.now.Now()); err != nil {
		return nil, p.answer("issuing a service secret", err)
	}
	if p.policy == nil {
		return nil, authnFailure(http.StatusForbidden, mount.CodeSecretEscalation)
	}
	if err = p.policy.Issuable(ctx, group.tenant, who.Account(), accountID); err != nil {
		return nil, p.answer("judging a service secret issuance", err)
	}
	row, plaintext, err := p.prepareSecret(accountID, who.Account(), label, expires)
	if err != nil {
		return nil, p.answer("issuing a service secret", err)
	}
	actionID := newActionID()
	detail := group.withTenant(map[string]string{detailActionID: actionID, detailSecretID: row.ID})
	if err = p.auditRequired(ctx, mandatory(actionSecretCreate, audit.AccountObject(string(accountID)), detail)); err != nil {
		return nil, err
	}
	if err = p.insertSecret(ctx, row); err != nil {
		failed := failedAudit(actionSecretCreate, audit.AccountObject(string(accountID)), actionID)
		failed.Detail = group.withTenant(failed.Detail)
		p.auditBestEffort(ctx, failed)
		return nil, p.answer("issuing a service secret", err)
	}
	info := secretInfoOf(row)
	return speedhttp.JSONReply(http.StatusCreated, p.issuedView(ctx, info, plaintext)), nil
}

func (p *product) revokeSecret(ctx context.Context, group group, rawID, rawSecret string) (speedhttp.Reply, error) {
	who, err := p.caller(ctx)
	if err != nil {
		return nil, err
	}
	if err = p.admit(group, who, true); err != nil {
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
	accountID := sa.Account.ID
	if err = p.ownedSecret(ctx, string(accountID), rawSecret); err != nil {
		if errors.Is(err, errNotFound) {
			return speedhttp.EmptyReply(http.StatusNotFound), nil
		}
		return nil, p.answer("reading a service secret", err)
	}
	if err = p.gateSignup(ctx, who); err != nil {
		return nil, err
	}
	if err = p.asks(ctx, authn.Decision{
		Action: group.writeAction(), Actor: who, Tenant: group.tenant,
		Target: rawSecret, TargetAccount: string(accountID),
	}); err != nil {
		return nil, err
	}
	if err = p.require(who, p.freshLocalMulti()); err != nil {
		return nil, err
	}
	actionID := newActionID()
	detail := group.withTenant(map[string]string{detailActionID: actionID, detailSecretID: rawSecret})
	if err = p.auditRequired(ctx, mandatory(actionSecretRevoke, audit.AccountObject(string(accountID)), detail)); err != nil {
		return nil, err
	}
	if err = p.RevokeServiceSecret(ctx, accountID, rawSecret); err != nil {
		failed := failedAudit(actionSecretRevoke, audit.AccountObject(string(accountID)), actionID)
		failed.Detail = group.withTenant(failed.Detail)
		p.auditBestEffort(ctx, failed)
		return p.replyFailure("revoking a service secret", err)
	}
	return speedhttp.EmptyReply(http.StatusNoContent), nil
}

func (p *product) handleSecretList(ctx context.Context, in serviceAccountIDInput, _ *speedhttp.Meta) (speedhttp.Reply, error) {
	return p.listSecrets(ctx, platformGroup(), in.ID)
}

func (p *product) handleTenantSecretList(ctx context.Context, in tenantServiceAccountIDInput, _ *speedhttp.Meta) (speedhttp.Reply, error) {
	return p.listSecrets(ctx, tenantGroup(in.Tenant), in.ID)
}

func (p *product) handleSecretCreate(ctx context.Context, in AuthnServiceAccountSecretCreate, _ *speedhttp.Meta) (speedhttp.Reply, error) {
	return p.createSecret(ctx, platformGroup(), in.ID, in.Label, in.ExpiresAt)
}

func (p *product) handleTenantSecretCreate(ctx context.Context, in tenantAuthnServiceAccountSecretCreate, _ *speedhttp.Meta) (speedhttp.Reply, error) {
	return p.createSecret(ctx, tenantGroup(in.Tenant), in.ID, in.Label, in.ExpiresAt)
}

func (p *product) handleSecretRevoke(ctx context.Context, in serviceAccountSecretInput, _ *speedhttp.Meta) (speedhttp.Reply, error) {
	return p.revokeSecret(ctx, platformGroup(), in.ID, in.Secret)
}

func (p *product) handleTenantSecretRevoke(ctx context.Context, in tenantServiceAccountSecretInput, _ *speedhttp.Meta) (speedhttp.Reply, error) {
	return p.revokeSecret(ctx, tenantGroup(in.Tenant), in.ID, in.Secret)
}
