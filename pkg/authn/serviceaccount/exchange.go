package serviceaccount

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/vislake/speed/pkg/audit"
	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/internal/grant"
)

const (
	actionSecretExchange = "authn.secret.exchange" //nolint:gosec // G101: an audit action name, not a credential.
	writeTimeout         = 5 * time.Second

	exchangeOutcomeSuccess   = audit.OutcomeSuccess
	exchangeOutcomeInvalid   = "invalid"
	exchangeOutcomeThrottled = "throttled"
	exchangeOutcomeRevoked   = "revoked"
)

// handleClientCredentials serves the client_credentials grant: it authenticates
// the client by the presented service secret, gets or makes the secret's service
// session, and issues an access token bound to the account's tenant.
func (p *product) handleClientCredentials(ctx context.Context, req grant.Request) (grant.Response, error) {
	clientID, secret := req.ClientID, req.ClientSecret
	if clientID == "" || secret == "" {
		p.recordExchange(ctx, exchangeOutcomeInvalid, p.exchangeAuditObject(ctx, clientID))
		return grant.Response{}, fmt.Errorf("%w: no client authentication was presented", grant.ErrInvalidClient)
	}
	retry, err := p.throttle.Check(ctx, authn.ScopeClient, clientID)
	if err != nil {
		p.logger.Warn("authn: "+ModuleName+": checking the client back-off failed",
			slog.String("cause", err.Error()))
		return grant.Response{}, fmt.Errorf("%w: reading the client back-off: %w", authn.ErrUnavailable, err)
	}
	if retry > 0 {
		p.recordExchange(ctx, exchangeOutcomeThrottled, p.exchangeAuditObject(ctx, clientID))
		return grant.Response{}, &authn.ThrottledError{RetryAfter: retry}
	}

	row, found, err := p.lookupActiveSecret(ctx, secret, p.now.Now())
	if err != nil {
		return grant.Response{}, err
	}
	if !found {
		p.countClientFailure(ctx, clientID)
		p.recordExchange(ctx, exchangeOutcomeInvalid, p.exchangeAuditObject(ctx, clientID))
		return grant.Response{}, fmt.Errorf("%w: the client credential did not verify", grant.ErrInvalidClient)
	}
	if subtle.ConstantTimeCompare([]byte(row.AccountID), []byte(clientID)) != 1 {
		p.countClientFailure(ctx, clientID)
		p.recordExchange(ctx, exchangeOutcomeInvalid, p.exchangeAuditObject(ctx, clientID))
		return grant.Response{}, fmt.Errorf("%w: the client credential did not verify", grant.ErrInvalidClient)
	}

	accountID := authn.AccountID(row.AccountID)
	sa, err := p.ServiceAccount(ctx, accountID)
	switch {
	case errors.Is(err, authn.ErrAccountNotFound):
		p.countClientFailure(ctx, clientID)
		p.recordExchange(ctx, exchangeOutcomeInvalid, p.exchangeAuditObject(ctx, clientID))
		return grant.Response{}, fmt.Errorf("%w: the client credential names no service account", grant.ErrInvalidClient)
	case err != nil:
		return grant.Response{}, err
	}
	if sa.Account.Status != authn.StatusActive {
		p.countClientFailure(ctx, clientID)
		p.recordExchange(ctx, exchangeOutcomeInvalid, accountID)
		return grant.Response{}, fmt.Errorf("%w: the service account is not enabled", grant.ErrInvalidClient)
	}
	p.clearClientFailures(ctx, clientID)

	session, err := p.sessions.ForCredential(ctx, accountID, row.ID, row.ExpiresAt, sa.Tenant)
	if err != nil {
		if errors.Is(err, authn.ErrSessionRevoked) {
			p.recordExchange(ctx, exchangeOutcomeRevoked, accountID)
			return grant.Response{}, err
		}
		return grant.Response{}, err
	}

	// A revocation racing the first exchange may have committed after the row
	// was read; re-reading it revokes the session just made so no live session
	// is left behind.
	current, found, err := p.secretRowByID(ctx, accountID, row.ID)
	if err != nil {
		return grant.Response{}, err
	}
	if !found || current.RevokedAt != nil {
		if err = p.sessions.RevokeCredential(ctx, row.ID, authn.ReasonAdmin); err != nil {
			p.logger.Warn("authn: "+ModuleName+": revoking the session of a secret revoked during exchange failed",
				slog.String("secret", row.ID), slog.String("cause", err.Error()))
		}
		p.recordExchange(ctx, exchangeOutcomeInvalid, accountID)
		return grant.Response{}, fmt.Errorf("%w: the secret was revoked during the exchange", grant.ErrInvalidClient)
	}

	now := p.now.Now()
	access, err := p.tokens.Issue(ctx, authn.IssueToken{
		Account:     accountID,
		Session:     session,
		Methods:     []authn.Method{authn.MethodClientSecret},
		Assurance:   authn.AssuranceSingle,
		AuthTime:    now,
		ClientID:    accountID.String(),
		BoundTenant: sa.Tenant,
	})
	if err != nil {
		return grant.Response{}, err
	}
	p.recordExchange(ctx, exchangeOutcomeSuccess, accountID)
	p.touchLastUsed(ctx, row.ID)
	return grant.Response{Access: access}, nil
}

// exchangeAuditObject answers the service account the presented client
// identifier names, or the empty string when it names none.
func (p *product) exchangeAuditObject(ctx context.Context, clientID string) authn.AccountID {
	if clientID == "" {
		return ""
	}
	account, err := p.accounts.Get(ctx, authn.AccountID(clientID))
	if err != nil || account.Kind != authn.KindService {
		return ""
	}
	return account.ID
}

func (p *product) countClientFailure(ctx context.Context, clientID string) {
	if _, err := p.throttle.Fail(ctx, authn.ScopeClient, clientID); err != nil {
		p.logger.Warn("authn: "+ModuleName+": a failed client credential could not be counted",
			slog.String("cause", err.Error()))
	}
}

func (p *product) clearClientFailures(ctx context.Context, clientID string) {
	if err := p.throttle.Succeed(ctx, authn.ScopeClient, clientID); err != nil {
		p.logger.Warn("authn: "+ModuleName+": a client's failures could not be cleared",
			slog.String("cause", err.Error()))
	}
}

// recordExchange writes the best-effort exchange audit row on a context detached
// from the request, so the row still lands if the request context ends first.
func (p *product) recordExchange(ctx context.Context, outcome string, account authn.AccountID) {
	if p.audit == nil {
		return
	}
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), writeTimeout)
	defer cancel()
	entry := audit.Entry{
		Action:  actionSecretExchange,
		Object:  audit.AccountObject(string(account)),
		Outcome: outcome,
	}
	if err := p.audit.Record(writeCtx, entry); err != nil {
		p.logger.Error("authn: "+ModuleName+": the audit row of a service-secret exchange could not be written",
			slog.String("outcome", outcome), slog.String("cause", err.Error()))
		p.recordAuditFailure(writeCtx, false)
	}
}
