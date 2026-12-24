package account

import (
	"context"
	"errors"
	"testing"

	"github.com/vislake/speed/pkg/authn"
)

// TestServiceAccountCreationRefusesUserOnlyFields checks that creating a service account with an
// email address, phone number, mfa_required, password or password hash is refused as invalid and
// writes no account, identifier or contact row.
func TestServiceAccountCreationRefusesUserOnlyFields(t *testing.T) {
	cases := []struct {
		name string
		in   authn.CreateAccount
	}{
		{"email", authn.CreateAccount{Kind: authn.KindService, Email: "svc@example.com", EmailVerifiedVia: admin, Via: "admin"}},
		{"phone", authn.CreateAccount{Kind: authn.KindService, Phone: "+8613812345678", PhoneVerifiedVia: admin, Via: "admin"}},
		{"mfa_required", authn.CreateAccount{Kind: authn.KindService, MFARequired: true, Via: "admin"}},
		{"password", authn.CreateAccount{Kind: authn.KindService, Password: "correct horse battery", Via: "admin"}},
		{"password_hash", authn.CreateAccount{Kind: authn.KindService, PasswordHash: "$argon2id$x", Via: "admin"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			forEachDialect(t, func(t *testing.T, h *harness) {
				_, err := h.p.Create(context.Background(), c.in)
				if !errors.Is(err, authn.ErrInvalidArgument) {
					t.Errorf("creating a service account with %s gave %v, want ErrInvalidArgument", c.name, err)
				}
				for _, table := range []string{tableAccounts, tableIdentifiers, tablePending} {
					if n := h.count(table, ""); n != 0 {
						t.Errorf("the refused account left %d row(s) in %s", n, table)
					}
				}
			})
		})
	}
}

// TestServiceAccountCreationWritesNoIdentifier checks that an accepted service account writes its account
// and membership rows only, with no identifier or contact row.
func TestServiceAccountCreationWritesNoIdentifier(t *testing.T) {
	forEachDialect(t, func(t *testing.T, h *harness) {
		ctx := context.Background()
		created, err := h.p.Create(ctx, authn.CreateAccount{
			Kind: authn.KindService, Via: "admin",
			Membership: &authn.Membership{Tenant: "acme", Active: true, Source: "admin"},
		})
		if err != nil {
			t.Fatalf("creating a service account: %v", err)
		}
		if created.Kind != authn.KindService {
			t.Errorf("the created account is %+v, want a service account", created)
		}
		if n := h.count(tableAccounts, ""); n != 1 {
			t.Errorf("the created account left %d account row(s), want 1", n)
		}
		if n := h.count(tableIdentifiers, ""); n != 0 {
			t.Errorf("the created account left %d identifier row(s), want none", n)
		}
		if n := h.count(tablePending, ""); n != 0 {
			t.Errorf("the created account left %d contact row(s), want none", n)
		}
		if n := h.count(tableMemberships, ""); n != 1 {
			t.Errorf("the created account left %d membership row(s), want 1", n)
		}
	})
}

// TestUserAccountCreationWritesItsIdentifiersAndMFARequired checks that a user account created with
// a username, email address, phone number and mfa_required writes all of them.
func TestUserAccountCreationWritesItsIdentifiersAndMFARequired(t *testing.T) {
	forEachDialect(t, func(t *testing.T, h *harness) {
		created, err := h.p.Create(context.Background(), authn.CreateAccount{
			Kind: authn.KindUser, Username: "alice", Email: "alice@example.com", EmailVerifiedVia: admin,
			Phone: "+8613812345678", PhoneVerifiedVia: admin, MFARequired: true, Via: "admin",
		})
		if err != nil {
			t.Fatalf("creating a user account: %v", err)
		}
		if !created.MFARequired || created.Kind != authn.KindUser {
			t.Errorf("the created account is %+v, want a user account requiring multi-factor authentication", created)
		}
		if n := h.count(tableAccounts, ""); n != 1 {
			t.Errorf("the created account left %d account row(s), want 1", n)
		}
		if n := h.count(tableIdentifiers, ""); n != 3 {
			t.Errorf("the created account left %d identifier row(s), want 3", n)
		}
		if n := h.count(tablePending, ""); n != 1 {
			t.Errorf("the created account left %d contact row(s), want 1", n)
		}
	})
}
