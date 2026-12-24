package policy

import (
	"context"
	"fmt"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authz"
)

func (p *product) Issuable(ctx context.Context, tenant string, issuer, target authn.AccountID) error {
	if tenant == "" || issuer == "" || target == "" {
		return fmt.Errorf("%w: issuing a service secret needs a tenant, an issuer and a target account",
			authn.ErrInvalidArgument)
	}
	domain := authz.Domain(tenant)
	issuerHeld, err := p.Held(ctx, domain, string(issuer))
	if err != nil {
		return fmt.Errorf("%w: reading the issuer's permissions: %w", authn.ErrUnavailable, err)
	}
	targetHeld, err := p.Held(ctx, domain, string(target))
	if err != nil {
		return fmt.Errorf("%w: reading the target's permissions: %w", authn.ErrUnavailable, err)
	}
	held := make(map[authz.Permission]bool, len(issuerHeld))
	for _, permission := range issuerHeld {
		held[permission] = true
	}
	for _, permission := range targetHeld {
		if !held[permission] {
			return fmt.Errorf("%w: the target account %q holds a permission in tenant %q that the issuer %q does not",
				authn.ErrSecretEscalation, target, tenant, issuer)
		}
	}
	return nil
}
