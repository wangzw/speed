package account

import (
	"context"
	"errors"
	"testing"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/provisioning"
	"github.com/vislake/speed/pkg/authn/provisioning/provisioningtest"
)

// TestCreateBindsTheExternalIdentityWithTheAccount holds that an External given
// with signup writes the (provider, subject) binding in the account's transaction.
func TestCreateBindsTheExternalIdentityWithTheAccount(t *testing.T) {
	forEachDialect(t, func(t *testing.T, h *harness) {
		link := authn.ExternalLink{Provider: "google", Subject: "g1", Email: "ann@x.org", EmailVerified: true}
		acct, err := h.p.Create(t.Context(), authn.CreateAccount{
			Kind: authn.KindUser, Username: "bound", PasswordHash: cheapHash(t, "password123"),
			Via: "signup", External: &link,
		})
		if err != nil {
			t.Fatalf("creating a bound account: %v", err)
		}
		id, err := h.p.ByExternal(t.Context(), "google", "g1")
		if err != nil || id != acct.ID {
			t.Fatalf("ByExternal = %q, %v, want the new account %s", id, err, acct.ID)
		}
		bound, err := h.p.Externals(t.Context(), acct.ID)
		if err != nil || len(bound) != 1 {
			t.Fatalf("bindings = %+v, %v, want one", bound, err)
		}
		if bound[0].Provider != "google" || bound[0].Subject != "g1" || bound[0].Email != "ann@x.org" || !bound[0].EmailVerified {
			t.Errorf("binding = %+v, want the given identity with its address", bound[0])
		}
	})
}

// TestCreateWritesTheJITMembershipInOneTransaction holds that External and
// Membership with jit write both in the account's transaction, the membership
// active with its source and the new account, and publish it only after the
// commit.
func TestCreateWritesTheJITMembershipInOneTransaction(t *testing.T) {
	forEachDialect(t, func(t *testing.T, h *harness) {
		seam := provisioningtest.New()
		seam.OnCreate = func(_ context.Context, tx *gorm.DB, facts provisioning.AccountFacts) error {
			requireInTransaction(t, tx)
			if n := countIn(t, tx, tableExternals, "account_id = ?", facts.ID); n != 1 {
				t.Errorf("the binding is not in the transaction when the seam runs")
			}
			if n := countIn(t, tx, tableMemberships, "account_id = ? AND tenant_id = ?", facts.ID, "acme"); n != 1 {
				t.Errorf("the membership is not in the transaction when the seam runs")
			}
			if published := h.bus.of(authn.EventMembershipChanged); len(published) != 0 {
				t.Errorf("the membership was published %d time(s) before the commit", len(published))
			}
			return nil
		}
		h.p.provisioning = seam

		link := authn.ExternalLink{Provider: "oidc:idp", Subject: "u1"}
		acct, err := h.p.Create(t.Context(), authn.CreateAccount{
			Kind: authn.KindUser, Username: "jitbound", Via: "jit", External: &link,
			Membership: &authn.Membership{Tenant: "acme", Active: true, Source: "jit:idp"},
		})
		if err != nil {
			t.Fatalf("creating a just-in-time account: %v", err)
		}
		m, ok, err := h.p.Membership(t.Context(), "acme", acct.ID)
		if err != nil || !ok || !m.Active || m.Source != "jit:idp" || m.Account != acct.ID {
			t.Errorf("membership = %+v, %v, %v, want an active one sourced jit:idp on %s", m, ok, err, acct.ID)
		}
		if published := h.bus.of(authn.EventMembershipChanged); len(published) != 1 {
			t.Errorf("the membership was published %d time(s) after the commit, want once", len(published))
		}
	})
}

// TestCreateRefusesABindingAnotherAccountHolds holds that a (provider, subject)
// already bound to another account is ErrAccountExists, and nothing of the new
// account is left.
func TestCreateRefusesABindingAnotherAccountHolds(t *testing.T) {
	forEachDialect(t, func(t *testing.T, h *harness) {
		holderLink := authn.ExternalLink{Provider: "google", Subject: "g1"}
		holder, err := h.p.Create(t.Context(), authn.CreateAccount{
			Kind: authn.KindUser, Username: "holder", Via: "jit", External: &holderLink,
			Membership: &authn.Membership{Tenant: "acme", Active: true, Source: "jit:google"},
		})
		if err != nil {
			t.Fatalf("creating the holder: %v", err)
		}

		newcomerLink := authn.ExternalLink{Provider: "google", Subject: "g1"}
		_, err = h.p.Create(t.Context(), authn.CreateAccount{
			Kind: authn.KindUser, Username: "newcomer", PasswordHash: cheapHash(t, "password123"),
			Email: "newcomer@example.com", EmailVerifiedVia: authn.Verification{Via: authn.VerifiedViaAdmin},
			Via: "signup", External: &newcomerLink,
		})
		if !errors.Is(err, authn.ErrAccountExists) {
			t.Fatalf("Create = %v, want ErrAccountExists", err)
		}
		for _, c := range []struct {
			table, where string
			args         []any
			want         int64
		}{
			{tableAccounts, "", nil, 1},
			{tableIdentifiers, "value = ?", []any{"newcomer"}, 0},
			{tablePending, "value = ?", []any{"newcomer@example.com"}, 0},
			{tableExternals, "", nil, 1},
			{tableMemberships, "", nil, 1},
		} {
			if n := h.count(c.table, c.where, c.args...); n != c.want {
				t.Errorf("%s holds %d row(s), want %d: the whole creation rolls back", c.table, n, c.want)
			}
		}
		if id, err := h.p.ByExternal(t.Context(), "google", "g1"); err != nil || id != holder.ID {
			t.Errorf("the identity is bound to %q (%v), want the holder %s", id, err, holder.ID)
		}
	})
}

// TestCreateRefusesAnAddressAnotherAccountHolds holds that an address another
// account reserved is ErrContactTaken for an identity that is unbound, and no
// binding is written.
func TestCreateRefusesAnAddressAnotherAccountHolds(t *testing.T) {
	forEachDialect(t, func(t *testing.T, h *harness) {
		if _, err := h.p.Create(t.Context(), authn.CreateAccount{
			Kind: authn.KindUser, Username: "holder",
			Email: "ann@x.org", EmailVerifiedVia: authn.Verification{Via: authn.VerifiedViaAdmin}, Via: "admin",
		}); err != nil {
			t.Fatalf("creating the address holder: %v", err)
		}

		link := authn.ExternalLink{Provider: "google", Subject: "g1"}
		_, err := h.p.Create(t.Context(), authn.CreateAccount{
			Kind: authn.KindUser, Username: "newcomer", PasswordHash: cheapHash(t, "password123"),
			Email: "ann@x.org", EmailVerifiedVia: authn.Verification{Via: authn.VerifiedViaIDPPrefix + "google"},
			Via: "signup", External: &link,
		})
		if !errors.Is(err, authn.ErrContactTaken) {
			t.Fatalf("Create = %v, want ErrContactTaken", err)
		}
		if id, err := h.p.ByExternal(t.Context(), "google", "g1"); !errors.Is(err, authn.ErrAccountNotFound) {
			t.Errorf("ByExternal = %q, %v, want no binding: the transaction rolled back", id, err)
		}
		if n := h.count(tableAccounts, ""); n != 1 {
			t.Errorf("accounts = %d, want only the address holder", n)
		}
	})
}

// TestAProvisioningFailureLeavesNoBindingOrMembership holds that a failing
// provisioning seam rolls back the account, the binding and the membership, and
// publishes neither the account nor the membership.
func TestAProvisioningFailureLeavesNoBindingOrMembership(t *testing.T) {
	forEachDialect(t, func(t *testing.T, h *harness) {
		seam := provisioningtest.New()
		seam.CreateErr = errors.New("provisioning refused")
		h.p.provisioning = seam

		link := authn.ExternalLink{Provider: "oidc:idp", Subject: "u1"}
		_, err := h.p.Create(t.Context(), authn.CreateAccount{
			Kind: authn.KindUser, Username: "jitbound", Via: "jit", External: &link,
			Membership: &authn.Membership{Tenant: "acme", Active: true, Source: "jit:idp"},
		})
		if err == nil {
			t.Fatal("a creation the seam refused succeeded")
		}
		for _, table := range []string{tableAccounts, tableIdentifiers, tablePending, tableExternals, tableMemberships} {
			if n := h.count(table, ""); n != 0 {
				t.Errorf("%s holds %d row(s) after the refused creation, want the transaction rolled back", table, n)
			}
		}
		if published := h.bus.of(authn.EventMembershipChanged); len(published) != 0 {
			t.Errorf("the membership was published %d time(s), want none", len(published))
		}
		if published := h.bus.of(authn.EventAccountCreated); len(published) != 0 {
			t.Errorf("the account was published %d time(s), want none", len(published))
		}
	})
}

// TestCreateRefusesFieldsOutsideTheFirstLoginRule holds that each field the rule
// does not allow is ErrInvalidArgument and writes nothing.
func TestCreateRefusesFieldsOutsideTheFirstLoginRule(t *testing.T) {
	forEachDialect(t, func(t *testing.T, h *harness) {
		link := authn.ExternalLink{Provider: "p", Subject: "s"}
		badLink := authn.ExternalLink{Provider: "", Subject: "s"}
		for _, c := range []struct {
			name string
			in   authn.CreateAccount
		}{
			{"an external identity on an admin account", authn.CreateAccount{
				Kind: authn.KindUser, Username: "user-a", Via: "admin", External: &link,
			}},
			{"an external identity on an import", authn.CreateAccount{
				Kind: authn.KindUser, Username: "user-b", Via: "import", External: &link,
			}},
			{"a membership on a signup", authn.CreateAccount{
				Kind: authn.KindUser, Username: "user-c", Via: "signup", External: &link,
				Membership: &authn.Membership{Tenant: "acme", Active: true, Source: "jit:p"},
			}},
			{"a membership without an external identity", authn.CreateAccount{
				Kind: authn.KindUser, Username: "user-d", Via: "jit",
				Membership: &authn.Membership{Tenant: "acme", Active: true, Source: "jit:p"},
			}},
			{"a membership that names an account", authn.CreateAccount{
				Kind: authn.KindUser, Username: "user-e", Via: "jit", External: &link,
				Membership: &authn.Membership{Account: "other", Tenant: "acme", Active: true, Source: "jit:p"},
			}},
			{"a link the store refuses", authn.CreateAccount{
				Kind: authn.KindUser, Username: "user-f", Via: "jit", External: &badLink,
			}},
			{"a membership the store refuses", authn.CreateAccount{
				Kind: authn.KindUser, Username: "user-g", Via: "jit", External: &link,
				Membership: &authn.Membership{Active: true, Source: "jit:p"},
			}},
		} {
			t.Run(c.name, func(t *testing.T) {
				_, err := h.p.Create(t.Context(), c.in)
				if !errors.Is(err, authn.ErrInvalidArgument) {
					t.Fatalf("Create = %v, want ErrInvalidArgument", err)
				}
				for _, table := range []string{tableAccounts, tableIdentifiers, tablePending, tableExternals, tableMemberships} {
					if n := h.count(table, ""); n != 0 {
						t.Errorf("%s holds %d row(s) after the refusal, want none", table, n)
					}
				}
			})
		}
	})
}
