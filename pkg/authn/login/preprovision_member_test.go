package login_test

import (
	"context"
	"errors"
	"testing"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/internal/slug"
	"github.com/vislake/speed/pkg/authn/login/internal/resolve"
)

// earlyMember answers the pre-provisioned early membership check as a member, standing in for
// the read that saw the membership before a concurrent removal committed.
type earlyMember struct {
	authn.Memberships
}

func (earlyMember) IsMember(context.Context, authn.AccountID, string) (bool, error) {
	return true, nil
}

// preprovisionedProviders is the register one pre-provisioned provider of acme.com needs.
type preprovisionedProviders struct {
	authn.SSOProviders
}

func (preprovisionedProviders) Get(context.Context, string) (authn.SSOProvider, error) {
	return authn.SSOProvider{
		ID: "idp", Tenant: "acme", Protocol: authn.SSOProtocolOIDC, Enabled: true,
		Provisioning: authn.ProvisioningPreprovisioned,
	}, nil
}

func (preprovisionedProviders) Discover(context.Context, string) ([]authn.SSOProvider, error) {
	return []authn.SSOProvider{{ID: "idp", Tenant: "acme", Enabled: true}}, nil
}

func enterpriseProof(subject, email string) authn.Proof {
	return authn.Proof{
		Provider: "idp",
		External: &authn.External{
			Provider: "oidc:idp", Subject: subject, Email: email, Tenant: "acme", DisplayName: "Ann",
		},
	}
}

// TestPreprovisionedLoginChecksTheMembershipInTheBindingTransaction checks that a stale early
// IsMember answer does not bind an account whose membership was removed before the write.
func TestPreprovisionedLoginChecksTheMembershipInTheBindingTransaction(t *testing.T) {
	assembleWith(t, nil, func(h *harness) {
		acct, err := h.admin.Create(h.ctx, authn.CreateAccount{
			Kind: authn.KindUser, Username: "ann", Email: "ann@acme.com",
			EmailVerifiedVia: authn.Verification{Via: authn.VerifiedViaAdmin}, Via: "admin",
		})
		if err != nil {
			t.Fatalf("creating the account: %v", err)
		}
		if err = h.memberships.Put(h.ctx, authn.Membership{
			Account: acct.ID, Tenant: "acme", Active: true, Source: "admin",
		}); err != nil {
			t.Fatalf("joining the tenant: %v", err)
		}
		if err = h.memberships.Remove(h.ctx, acct.ID, "acme"); err != nil {
			t.Fatalf("removing the membership: %v", err)
		}

		r, err := resolve.New(resolve.Config{
			Accounts:          h.accounts,
			Admin:             h.admin,
			Memberships:       earlyMember{h.memberships},
			SSO:               preprovisionedProviders{},
			NormalizeUsername: slug.Normalize,
		})
		if err != nil {
			t.Fatalf("building the resolver: %v", err)
		}
		_, err = r.Resolve(h.ctx, resolve.Request{
			Proof: enterpriseProof("u1", "ann@acme.com"), Purpose: authn.PurposeLogin,
		})
		if bound, berr := h.accounts.Externals(h.ctx, acct.ID); berr != nil || len(bound) != 0 {
			t.Errorf("bindings = %+v, %v, want none", bound, berr)
		}
		if !errors.Is(err, authn.ErrNotProvisioned) {
			t.Fatalf("Resolve = %v, want ErrNotProvisioned: the membership was removed before the binding", err)
		}
	})
}
