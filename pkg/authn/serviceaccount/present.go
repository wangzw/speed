package serviceaccount

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/internal/acctcache"
	"github.com/vislake/speed/pkg/authn/internal/bearer"
)

const (
	presentationsInstrument = "authn.serviceaccount.presentations"
	auditFailuresInstrument = "authn.audit.write-failures"
	meterName               = "authn"
	outcomeAttribute        = "outcome"
	mandatoryAttribute      = "mandatory"

	presentCacheCapacity = 10_000
	touchCacheCapacity   = 10_000

	presentationOK          = "ok"
	presentationInvalid     = "invalid"
	presentationUnavailable = "unavailable"
)

type presentedEntry struct {
	account authn.AccountID
	session authn.SessionID
	tenant  string
}

// handlePresentedSecret checks a bearer credential that starts with the
// registered prefix. It reads the secret row on every request, so a revoked or
// expired secret is refused whatever the cache holds.
func (p *product) handlePresentedSecret(ctx context.Context, credential string, _ authn.ClientInfo) (bearer.Presented, error) {
	if !secretShapeOK(credential) {
		p.recordPresentation(ctx, presentationInvalid)
		return bearer.Presented{}, authn.ErrTokenInvalid
	}
	row, found, err := p.lookupActiveSecret(ctx, credential, p.now.Now())
	if err != nil {
		p.recordPresentation(ctx, presentationUnavailable)
		return bearer.Presented{}, err
	}
	if !found {
		p.recordPresentation(ctx, presentationInvalid)
		return bearer.Presented{}, authn.ErrTokenInvalid
	}
	if cached, ok := p.presentCacheGet(row.ID); ok {
		p.touchLastUsed(ctx, row.ID)
		p.recordPresentation(ctx, presentationOK)
		return bearer.Presented{Account: cached.account, Session: cached.session, BoundTenant: cached.tenant}, nil
	}

	sa, err := p.ServiceAccount(ctx, authn.AccountID(row.AccountID))
	switch {
	case errors.Is(err, authn.ErrAccountNotFound):
		p.recordPresentation(ctx, presentationInvalid)
		return bearer.Presented{}, authn.ErrTokenInvalid
	case err != nil:
		p.recordPresentation(ctx, presentationUnavailable)
		return bearer.Presented{}, err
	}
	if sa.Account.Status != authn.StatusActive {
		p.recordPresentation(ctx, presentationInvalid)
		return bearer.Presented{}, authn.ErrTokenInvalid
	}
	session, err := p.sessions.ForCredential(ctx, sa.Account.ID, row.ID, row.ExpiresAt, sa.Tenant)
	if err != nil {
		switch {
		case errors.Is(err, authn.ErrSessionRevoked):
			p.recordPresentation(ctx, presentationInvalid)
			return bearer.Presented{}, authn.ErrTokenInvalid
		case errors.Is(err, authn.ErrUnavailable):
			p.recordPresentation(ctx, presentationUnavailable)
			return bearer.Presented{}, err
		default:
			p.recordPresentation(ctx, presentationUnavailable)
			return bearer.Presented{}, fmt.Errorf("%w: making the service session: %w", authn.ErrUnavailable, err)
		}
	}
	// A revocation racing the first presentation may have committed after the
	// row was read; re-reading it revokes the session just made so no live
	// session is left behind.
	current, found, err := p.secretRowByID(ctx, sa.Account.ID, row.ID)
	if err != nil {
		p.recordPresentation(ctx, presentationUnavailable)
		return bearer.Presented{}, err
	}
	if !found || current.RevokedAt != nil {
		if revokeErr := p.sessions.RevokeCredential(ctx, row.ID, authn.ReasonAdmin); revokeErr != nil {
			p.logger.Warn("authn: "+ModuleName+": revoking the session of a secret revoked during presentation failed",
				slog.String("secret", row.ID), slog.String("cause", revokeErr.Error()))
		}
		p.recordPresentation(ctx, presentationInvalid)
		return bearer.Presented{}, authn.ErrTokenInvalid
	}
	p.presentCachePut(row.ID, presentedEntry{
		account: sa.Account.ID,
		session: session,
		tenant:  sa.Tenant,
	})
	p.touchLastUsed(ctx, row.ID)
	p.recordPresentation(ctx, presentationOK)
	return bearer.Presented{Account: sa.Account.ID, Session: session, BoundTenant: sa.Tenant}, nil
}

func (p *product) presentCacheGet(secretID string) (presentedEntry, bool) {
	p.presentMu.Lock()
	defer p.presentMu.Unlock()
	cache := p.presentCache()
	if cache == nil {
		return presentedEntry{}, false
	}
	return cache.Get(secretID)
}

func (p *product) presentCachePut(secretID string, value presentedEntry) {
	p.presentMu.Lock()
	defer p.presentMu.Unlock()
	if cache := p.presentCache(); cache != nil {
		cache.Put(secretID, value)
	}
}

// presentCache returns the cache for the current check-ttl, rebuilding it when
// the setting changes. The caller holds presentMu.
func (p *product) presentCache() *acctcache.Cache[presentedEntry] {
	ttl := p.settings.checkTTL()
	if p.present == nil || p.presentTTL != ttl {
		p.present = acctcache.New[presentedEntry](presentCacheCapacity, ttl, p.now.Raw())
		p.presentTTL = ttl
	}
	return p.present
}
