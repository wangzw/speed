package authorize

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/vislake/speed/pkg/audit"
	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/internal/grant"
	"github.com/vislake/speed/pkg/authn/internal/tokenaddr"
)

// The audit row a second redemption writes, and how long a revocation or an
// audit write may take once the response is on its way.
const (
	actionCodeReuse = "authn.authorize.code-reuse"
	outcomeDetected = "detected"
	reuseTimeout    = 5 * time.Second
)

const (
	verifierMin = 43
	verifierMax = 128
)

// registerCodeGrant registers the authorization_code handler on the token
// endpoint's registration point. It runs in Init, inside the window the token
// module opens in Migrate and seals in Start.
func (p *product) registerCodeGrant() {
	p.registrar.Handle(grant.AuthorizationCode, p.handleCodeGrant)
}

func (p *product) handleCodeGrant(ctx context.Context, r grant.Request) (grant.Response, error) {
	code := r.Form.Get("code")
	redirectURI := r.Form.Get("redirect_uri")
	clientID := r.Form.Get("client_id")
	verifier := r.Form.Get("code_verifier")
	resource := r.Form.Get("resource")
	if code == "" || redirectURI == "" || clientID == "" || !validVerifier(verifier) {
		return grant.Response{}, grant.ErrInvalidRequest
	}

	record, raw, state, err := p.store.beginExchange(ctx, code)
	if err != nil {
		return grant.Response{}, err
	}
	switch state {
	case exchangeGone:
		return grant.Response{}, authn.ErrInvalidGrant
	case exchangeRedeemed:
		p.revokeSession(ctx, record.Session, authn.ReasonCodeReuse)
		p.auditCodeReuse(ctx, record.ClientID, record.Session)
		return grant.Response{}, authn.ErrInvalidGrant
	case exchangeReused, exchangeSpent:
		return grant.Response{}, authn.ErrInvalidGrant
	}

	if failure := checkGrantRecord(record, clientID, redirectURI, verifier, resource, p.addresses); failure != nil {
		p.markSpent(ctx, code, raw, record)
		return grant.Response{}, failure
	}

	account, err := p.accounts.Get(ctx, record.Account)
	if err != nil {
		if errors.Is(err, authn.ErrAccountNotFound) {
			p.markSpent(ctx, code, raw, record)
			return grant.Response{}, authn.ErrInvalidGrant
		}
		return grant.Response{}, fmt.Errorf("%w: reading the account: %w", authn.ErrUnavailable, err)
	}
	if account.Status != authn.StatusActive || account.Kind != authn.KindUser {
		p.markSpent(ctx, code, raw, record)
		return grant.Response{}, authn.ErrInvalidGrant
	}

	issued, err := p.sessions.Create(ctx, authn.NewSession{
		Account:     record.Account,
		Kind:        authn.SessionToken,
		Methods:     record.Methods,
		Assurance:   record.Assurance,
		IDPAssured:  record.IDPAssured,
		AuthTime:    record.AuthTime,
		Provider:    record.Provider,
		Attributes:  record.Attributes,
		Client:      r.Client,
		OAuthClient: authn.OAuthClient{ID: record.ClientID, Name: record.ClientName},
		BoundTenant: record.BoundTenant,
	})
	if err != nil {
		return grant.Response{}, fmt.Errorf("%w: creating the token session: %w", authn.ErrUnavailable, err)
	}

	refresh, err := p.tokens.NewRefresh(ctx, issued.ID)
	if err != nil {
		p.revokeSession(ctx, issued.ID, authn.ReasonIssueFailed)
		return grant.Response{}, issuedTokenFailure(err)
	}
	access, err := p.tokens.Issue(ctx, authn.IssueToken{
		Account:     record.Account,
		Session:     issued.ID,
		Methods:     record.Methods,
		Assurance:   record.Assurance,
		AuthTime:    record.AuthTime,
		BoundTenant: record.BoundTenant,
		ClientID:    record.ClientID,
	})
	if err != nil {
		p.revokeSession(ctx, issued.ID, authn.ReasonIssueFailed)
		return grant.Response{}, issuedTokenFailure(err)
	}

	redeemed, err := p.store.finishExchange(ctx, code, raw, record, issued.ID)
	if err != nil {
		p.revokeSession(ctx, issued.ID, authn.ReasonIssueFailed)
		return grant.Response{}, fmt.Errorf("%w: recording the exchange: %w", authn.ErrUnavailable, err)
	}
	if !redeemed {
		p.revokeSession(ctx, issued.ID, authn.ReasonCodeReuse)
		p.auditCodeReuse(ctx, record.ClientID, issued.ID)
		return grant.Response{}, authn.ErrInvalidGrant
	}
	return grant.Response{Access: access, Refresh: &refresh}, nil
}

// checkGrantRecord holds the redemption to the record. A mismatch the record's
// own facts decide is invalid_grant; a resource the request may not ask for is
// invalid_target.
func checkGrantRecord(record codeRecord, clientID, redirectURI, verifier, resource string, addresses tokenaddr.Addresses) error {
	if record.ClientID != clientID || record.RedirectURI != redirectURI {
		return authn.ErrInvalidGrant
	}
	if !pkceMatches(verifier, record.CodeChallenge) {
		return authn.ErrInvalidGrant
	}
	if record.Resource != "" {
		if resource != record.Resource {
			return authn.ErrInvalidTarget
		}
		return nil
	}
	if resource != "" && !addresses.Within(resource) {
		return authn.ErrInvalidTarget
	}
	return nil
}

func validVerifier(verifier string) bool {
	if len(verifier) < verifierMin || len(verifier) > verifierMax {
		return false
	}
	for i := 0; i < len(verifier); i++ {
		ch := verifier[i]
		switch {
		case ch >= 'A' && ch <= 'Z', ch >= 'a' && ch <= 'z', ch >= '0' && ch <= '9':
		case ch == '-' || ch == '.' || ch == '_' || ch == '~':
		default:
			return false
		}
	}
	return true
}

func pkceMatches(verifier, challenge string) bool {
	sum := sha256.Sum256([]byte(verifier))
	computed := base64.RawURLEncoding.EncodeToString(sum[:])
	if len(computed) != len(challenge) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(computed), []byte(challenge)) == 1
}

func issuedTokenFailure(err error) error {
	if errors.Is(err, authn.ErrNoSigningKey) {
		return err
	}
	return fmt.Errorf("%w: issuing the token pair: %w", authn.ErrUnavailable, err)
}

func (p *product) markSpent(ctx context.Context, code string, raw []byte, record codeRecord) {
	if err := p.store.markSpent(ctx, code, raw, record); err != nil {
		p.logger.Warn(diagnosticPrefix+ModuleName+": a code record could not be marked spent",
			slog.String("cause", err.Error()))
	}
}

// revokeSession revokes on a context detached from the request, so a client
// that has already been answered does not cancel the revocation.
func (p *product) revokeSession(ctx context.Context, id authn.SessionID, reason string) {
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), reuseTimeout)
	defer cancel()
	if err := p.sessions.Revoke(writeCtx, id, reason); err != nil {
		p.logger.Warn(diagnosticPrefix+ModuleName+": a session could not be revoked with "+reason,
			slog.String("cause", err.Error()))
	}
}

func (p *product) auditCodeReuse(ctx context.Context, clientID string, session authn.SessionID) {
	if p.audit == nil {
		return
	}
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), reuseTimeout)
	defer cancel()
	if err := p.audit.Record(writeCtx, audit.Entry{
		Action:  actionCodeReuse,
		Object:  string(session),
		Outcome: outcomeDetected,
		Detail:  map[string]string{"client_id": clientID},
	}); err != nil {
		p.meters.auditFailed(writeCtx)
		p.logger.Error(diagnosticPrefix+ModuleName+": the code-reuse audit row could not be written",
			slog.String("cause", err.Error()))
	}
}
