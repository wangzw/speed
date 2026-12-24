package account

import (
	"context"
	"errors"
	"io/fs"
	"strings"
	"testing"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/provisioning"
	"github.com/vislake/speed/pkg/authn/provisioning/provisioningtest"
)

// Neither dialect's 0001 migration creates the service-secret table, and the
// schema and settings keep no trace of service secrets.
func TestTheAccountSurfaceKeepsNoServiceSecrets(t *testing.T) {
	for _, dialect := range []string{"postgres", "sqlite"} {
		text, err := fs.ReadFile(migrationsFS, dialect+"/0001_authn_account.sql")
		if err != nil {
			t.Fatalf("reading the %s migration: %v", dialect, err)
		}
		if strings.Contains(string(text), "authn_service_secrets") {
			t.Errorf("the %s 0001 migration still creates authn_service_secrets", dialect)
		}
	}
	forEachDialect(t, func(t *testing.T, h *harness) {
		if h.handle.Migrator().HasTable("authn_service_secrets") {
			t.Error("the migrated database holds an authn_service_secrets table")
		}
		for _, name := range tables {
			if name == "authn_service_secrets" {
				t.Error("the table list still names authn_service_secrets")
			}
		}
	})
	if _, ok := settingsSchema().Items["secret-retention"]; ok {
		t.Error("the settings schema still declares secret-retention")
	}
}

// Deleting an account touches no service-secret table.
func TestDeleteTouchesNoServiceSecretTable(t *testing.T) {
	forEachDialect(t, func(t *testing.T, h *harness) {
		ctx := context.Background()
		id := h.user("gone", "correct horse battery")
		rec := h.recordSQL()
		if err := h.p.Delete(ctx, id, authn.ReasonAdmin); err != nil {
			t.Fatalf("deleting: %v", err)
		}
		for _, statement := range rec.take() {
			if strings.Contains(statement, "authn_service_secrets") {
				t.Errorf("a statement names the removed service-secret table: %s", statement)
			}
		}
	})
}

// A service account requires its membership, an admin Via and no login identifiers, credential or MFA requirement.
func TestCreateServiceAccountRefusesWhatItAdmitsNot(t *testing.T) {
	membership := func() *authn.Membership {
		return &authn.Membership{Tenant: "acme", Active: true, Source: "admin"}
	}
	cases := []struct {
		name string
		in   authn.CreateAccount
	}{
		{"a missing membership", authn.CreateAccount{Kind: authn.KindService, Via: "admin"}},
		{"an inactive membership", authn.CreateAccount{
			Kind: authn.KindService, Via: "admin",
			Membership: &authn.Membership{Tenant: "acme", Active: false, Source: "admin"},
		}},
		{"a username", authn.CreateAccount{Kind: authn.KindService, Via: "admin", Membership: membership(), Username: "svc"}},
		{"an email address", authn.CreateAccount{
			Kind: authn.KindService, Via: "admin", Membership: membership(),
			Email: "svc@example.com", EmailVerifiedVia: admin,
		}},
		{"a phone number", authn.CreateAccount{
			Kind: authn.KindService, Via: "admin", Membership: membership(),
			Phone: "+8613812345678", PhoneVerifiedVia: admin,
		}},
		{"a required MFA flag", authn.CreateAccount{Kind: authn.KindService, Via: "admin", Membership: membership(), MFARequired: true}},
		{"a password", authn.CreateAccount{
			Kind: authn.KindService, Via: "admin", Membership: membership(),
			Password: "correct horse battery",
		}},
		{"a password hash", authn.CreateAccount{
			Kind: authn.KindService, Via: "admin", Membership: membership(),
			PasswordHash: "$argon2id$v=19$m=1,t=1,p=1$AAAA$AAAA",
		}},
		{"an external binding", authn.CreateAccount{
			Kind: authn.KindService, Via: "admin", Membership: membership(),
			External: &authn.ExternalLink{Provider: "google", Subject: "sub-1"},
		}},
		{"a Via other than admin", authn.CreateAccount{Kind: authn.KindService, Via: "import", Membership: membership()}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			forEachDialect(t, func(t *testing.T, h *harness) {
				if _, err := h.p.Create(context.Background(), c.in); !errors.Is(err, authn.ErrInvalidArgument) {
					t.Errorf("%s gave %v, want ErrInvalidArgument", c.name, err)
				}
				if n := h.count(tableAccounts, ""); n != 0 {
					t.Errorf("%s left %d account row(s)", c.name, n)
				}
				if n := h.count(tableMemberships, ""); n != 0 {
					t.Errorf("%s left %d membership row(s)", c.name, n)
				}
			})
		})
	}
}

// Creating a service account with a given id commits the account and its one membership together, and a later failure rolls both back.
func TestCreateServiceAccountCommitsAndRollsBackTheAccountAndMembershipTogether(t *testing.T) {
	forEachDialect(t, func(t *testing.T, h *harness) {
		ctx := context.Background()
		const id = authn.AccountID("svc-robot-account")
		created, err := h.p.Create(ctx, authn.CreateAccount{
			ID: id, Kind: authn.KindService, DisplayName: "Robot", Via: "admin",
			Membership: &authn.Membership{Tenant: "acme", Active: true, Source: "admin"},
		})
		if err != nil {
			t.Fatalf("creating the service account: %v", err)
		}
		if created.ID != id || created.Kind != authn.KindService || created.DisplayName != "Robot" {
			t.Errorf("created = %+v, want the given id, service kind and display name", created)
		}
		var row membershipRow
		if err := h.handle.Where("tenant_id = ? AND account_id = ?", "acme", id.String()).Take(&row).Error; err != nil {
			t.Fatalf("reading the membership: %v", err)
		}
		if row.Status != membershipActive || row.Source != "admin" {
			t.Errorf("the membership is %+v, want an active admin membership", row)
		}

		seam := provisioningtest.New()
		seam.OnCreate = func(_ context.Context, tx *gorm.DB, facts provisioning.AccountFacts) error {
			requireInTransaction(t, tx)
			if n := countIn(t, tx, tableAccounts, "id = ?", facts.ID); n != 1 {
				t.Errorf("the account row is not in the transaction when the seam runs")
			}
			if n := countIn(t, tx, tableMemberships, "account_id = ?", facts.ID); n != 1 {
				t.Errorf("the membership row is not in the transaction when the seam runs")
			}
			return nil
		}
		seam.CreateErr = errors.New("the provisioning seam failed")
		h.p.provisioning = seam
		const failingID = authn.AccountID("svc-rolled-back")
		if _, err := h.p.Create(ctx, authn.CreateAccount{
			ID: failingID, Kind: authn.KindService, Via: "admin",
			Membership: &authn.Membership{Tenant: "acme", Active: true, Source: "admin"},
		}); err == nil {
			t.Fatal("creating with a failing seam succeeded, want an error")
		}
		if n := h.count(tableAccounts, "id = ?", failingID.String()); n != 0 {
			t.Errorf("the rolled-back account left %d row(s)", n)
		}
		if n := h.count(tableMemberships, "account_id = ?", failingID.String()); n != 0 {
			t.Errorf("the rolled-back membership left %d row(s)", n)
		}
	})
}
