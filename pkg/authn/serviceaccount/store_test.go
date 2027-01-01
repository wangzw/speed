package serviceaccount

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/authntest"
	"github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/event"
	"github.com/vislake/speed/pkg/internal/dbtest"
)

func applyMigrationsError(handle *gorm.DB, dialect string) error {
	entries, err := fs.ReadDir(migrationsFS, dialect)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		text, err := fs.ReadFile(migrationsFS, dialect+"/"+entry.Name())
		if err != nil {
			return err
		}
		for statement := range strings.SplitSeq(string(text), ";") {
			if strings.TrimSpace(statement) == "" {
				continue
			}
			if err := handle.Exec(statement).Error; err != nil {
				return err
			}
		}
	}
	return nil
}

// TestSecretUsesConfiguration checks the absent, explicit empty and invalid
// secret-uses configurations.
func TestSecretUsesConfiguration(t *testing.T) {
	cases := []struct {
		name string
		body string
		want uses
	}{
		{"absent accepts both", `{}`, uses{exchange: true, direct: true}},
		{"empty list accepts neither", `{"authn":{"serviceaccount":{"secret-uses":[]}}}`, uses{}},
		{"exchange alone", `{"authn":{"serviceaccount":{"secret-uses":["exchange"]}}}`, uses{exchange: true}},
		{"direct alone", `{"authn":{"serviceaccount":{"secret-uses":["direct"]}}}`, uses{direct: true}},
		{"a value outside the set", `{"authn":{"serviceaccount":{"secret-uses":["exchange","magic"]}}}`, uses{}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			reader := authntest.ConfigReader(t, Module(), c.body)
			got, err := readConfig(reader)
			if strings.Contains(c.name, "outside") {
				if !errors.Is(err, authn.ErrInvalidConfig) {
					t.Fatalf("readConfig gave %v, want ErrInvalidConfig", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("readConfig: %v", err)
			}
			if got != c.want {
				t.Errorf("readConfig gave %+v, want %+v", got, c.want)
			}
		})
	}
}

// TestPrepareRefusesAnInvalidSecretUsesValue checks that Prepare rejects an unknown secret-uses setting.
func TestPrepareRefusesAnInvalidSecretUsesValue(t *testing.T) {
	for _, c := range []struct {
		name string
		body string
		ok   bool
	}{
		{"nothing configured", `{}`, true},
		{"explicit empty", `{"authn":{"serviceaccount":{"secret-uses":[]}}}`, true},
		{"invalid value", `{"authn":{"serviceaccount":{"secret-uses":["other"]}}}`, false},
	} {
		reader := authntest.ConfigReader(t, Module(), c.body)
		reg := core.New()
		reg.Register(config.Module())
		reg.Supply(reader, config.ModuleName)
		got, err := Module().Prepare(t.Context(), reg)
		if c.ok {
			if err != nil || got.State != core.StateEnabled {
				t.Errorf("%s: Prepare = (%v, %v), want enabled", c.name, got.State, err)
			}
			continue
		}
		if !errors.Is(err, authn.ErrInvalidConfig) {
			t.Errorf("%s: Prepare gave %v, want ErrInvalidConfig", c.name, err)
		}
	}
}

// TestSettingsSchemaAndDomains checks the settings schema and each setting domain boundary.
func TestSettingsSchemaAndDomains(t *testing.T) {
	s := settingsSchema()
	if s.Namespace != ModuleName {
		t.Errorf("settings namespace %q, want %q", s.Namespace, ModuleName)
	}
	if len(s.Items) != 2 {
		t.Fatalf("settings schema declares %d items, want secret-max-ttl and secret-retention", len(s.Items))
	}
	for _, key := range []string{secretMaxTTLItem, secretRetentionItem} {
		if _, ok := s.Items[key]; !ok {
			t.Errorf("setting %s is not declared", key)
		}
		if s.Items[key].TenantAccess != "" {
			t.Errorf("setting %s accepts tenant access, want global only", key)
		}
	}
	for _, d := range []time.Duration{0, time.Hour, 87600 * time.Hour} {
		if !secretMaxTTLInDomain(d) {
			t.Errorf("%s is outside the secret-max-ttl domain", d)
		}
	}
	for _, d := range []time.Duration{-time.Second, 59 * time.Minute, 87600*time.Hour + time.Hour} {
		if secretMaxTTLInDomain(d) {
			t.Errorf("%s is inside the secret-max-ttl domain", d)
		}
	}
	for _, d := range []time.Duration{time.Hour, 720 * time.Hour, 8760 * time.Hour} {
		if !secretRetentionInDomain(d) {
			t.Errorf("%s is outside the secret-retention domain", d)
		}
	}
	for _, d := range []time.Duration{0, 59 * time.Minute, 8761 * time.Hour} {
		if secretRetentionInDomain(d) {
			t.Errorf("%s is inside the secret-retention domain", d)
		}
	}
}

// TestBothMigrationsCreateTheSecretTableWithIssuedBy checks that both migrations create the table with its issued_by column.
func TestBothMigrationsCreateTheSecretTableWithIssuedBy(t *testing.T) {
	h := newHarness(t)
	var columns []struct {
		Name string `gorm:"column:name"`
	}
	if err := h.handle.Raw("PRAGMA table_info(authn_service_secrets)").Scan(&columns).Error; err != nil {
		t.Fatalf("reading SQLite columns: %v", err)
	}
	want := map[string]bool{
		"id": true, "account_id": true, "secret_hash": true, "label": true, "issued_by": true,
		"created_at": true, "expires_at": true, "revoked_at": true, "last_used_at": true,
	}
	for _, column := range columns {
		delete(want, column.Name)
	}
	if len(want) != 0 {
		t.Errorf("SQLite authn_service_secrets is missing columns %v", want)
	}
	if n := h.rowCount(tableSecrets, ""); n != 0 {
		t.Errorf("the migrated table holds %d rows, want none", n)
	}
	postgres, err := fs.ReadFile(migrationsFS, "postgres/0001_authn_service_secrets.sql")
	if err != nil {
		t.Fatalf("reading the postgres migration: %v", err)
	}
	text := string(postgres)
	for _, fragment := range []string{
		"CREATE TABLE authn_service_secrets", "issued_by    TEXT        NOT NULL DEFAULT ''",
		"secret_hash  TEXT        NOT NULL UNIQUE", "CREATE INDEX authn_service_secrets_account",
		"TIMESTAMPTZ",
	} {
		if !strings.Contains(text, fragment) {
			t.Errorf("the postgres migration does not contain %q", fragment)
		}
	}
}

// TestTheMigrationRefusesAnOldSecretTable checks that a database carrying the
// old account-store secret table fails this module's migration instead of
// adopting it.
func TestTheMigrationRefusesAnOldSecretTable(t *testing.T) {
	handle := dbtest.SQLite(t, sqliteLocator(filepath.Join(t.TempDir(), "old.db")), nil).DB()
	oldDDL := `CREATE TABLE authn_service_secrets (
		id TEXT NOT NULL PRIMARY KEY,
		account_id TEXT NOT NULL,
		secret_hash TEXT NOT NULL UNIQUE,
		label TEXT NOT NULL DEFAULT '',
		created_at TIMESTAMP NOT NULL,
		expires_at TIMESTAMP NULL,
		revoked_at TIMESTAMP NULL,
		last_used_at TIMESTAMP NULL
	)`
	if err := handle.Exec(oldDDL).Error; err != nil {
		t.Fatalf("creating the old table: %v", err)
	}
	if err := applyMigrationsError(handle, "sqlite"); err == nil {
		t.Fatal("the migration adopted an old authn_service_secrets table, want it to fail")
	}
	var count int
	if err := handle.Raw("SELECT COUNT(*) FROM pragma_table_info('authn_service_secrets') WHERE name = 'issued_by'").Scan(&count).Error; err != nil || count != 0 {
		t.Errorf("the refused migration changed the old table: issued_by count=%d err=%v", count, err)
	}
}

// TestCreateServiceSecretStoresOnlyTheDigestAndShowsIssuer checks that secret creation stores only a digest and returns its issuer name.
func TestCreateServiceSecretStoresOnlyTheDigestAndShowsIssuer(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	id := authn.AccountID("svc-one")
	issuer := authn.AccountID("user-issuer")
	h.addService(id, "acme", authn.StatusActive)
	h.addUser(issuer)

	secretID, secret, err := h.p.CreateServiceSecret(ctx, id, issuer, "deploy key", nil)
	if err != nil {
		t.Fatalf("CreateServiceSecret: %v", err)
	}
	if !strings.HasPrefix(secret, "spd_cs_") || len(secret) != secretLength {
		t.Fatalf("secret has unexpected shape (length %d), want spd_cs_ plus 43 characters", len(secret))
	}
	body, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(secret, "spd_cs_"))
	if err != nil || len(body) != 32 {
		t.Fatalf("secret body decodes to %d bytes (%v), want 32", len(body), err)
	}
	var row secretRow
	if err = h.handle.Where("id = ?", secretID).Take(&row).Error; err != nil {
		t.Fatalf("reading the secret row: %v", err)
	}
	sum := sha256.Sum256([]byte(secret))
	if row.SecretHash != hex.EncodeToString(sum[:]) {
		t.Errorf("stored hash = %s, want SHA-256 of the secret", row.SecretHash)
	}
	rowText := fmt.Sprintf("%+v", row)
	if strings.Contains(rowText, secret) {
		t.Error("the stored secret row carries the plaintext secret")
	}
	if row.IssuedBy != issuer.String() || row.AccountID != id.String() || row.Label != "deploy key" {
		t.Errorf("row = %+v, want account %s issuer %s label deploy key", row, id, issuer)
	}
	listed, err := h.p.ListServiceSecrets(ctx, id)
	if err != nil {
		t.Fatalf("ListServiceSecrets: %v", err)
	}
	if len(listed) != 1 || listed[0].ID != secretID || listed[0].IssuedBy != issuer ||
		listed[0].Label != "deploy key" || !listed[0].ExpiresAt.IsZero() || !listed[0].RevokedAt.IsZero() {
		t.Errorf("listed = %+v, want the one secret with issuer %s", listed, issuer)
	}
	if strings.Contains(fmt.Sprintf("%+v", listed), secret) {
		t.Error("the listing carries the plaintext secret")
	}
	if strings.Contains(h.logs.String(), secret) {
		t.Error("the logs carry the plaintext secret")
	}

	noIssuerID, _, err := h.p.CreateServiceSecret(ctx, id, "", "ci", nil)
	if err != nil {
		t.Fatalf("CreateServiceSecret without issuer: %v", err)
	}
	listed, err = h.p.ListServiceSecrets(ctx, id)
	if err != nil {
		t.Fatalf("ListServiceSecrets: %v", err)
	}
	var found bool
	for _, item := range listed {
		if item.ID == noIssuerID {
			found = true
			if item.IssuedBy != "" {
				t.Errorf("secret issued with no issuer has IssuedBy %q, want empty", item.IssuedBy)
			}
		}
	}
	if !found {
		t.Errorf("the secret without an issuer is missing from %+v", listed)
	}
}

// TestCreateServiceSecretValidatesLabelExpiryAndMaximumLifetime checks the label, expiry and maximum-lifetime refusals of issuance.
func TestCreateServiceSecretValidatesLabelExpiryAndMaximumLifetime(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	id := authn.AccountID("svc-one")
	h.addService(id, "acme", authn.StatusActive)
	now := h.clock.read()

	if _, _, err := h.p.CreateServiceSecret(ctx, id, "", strings.Repeat("x", 101), nil); !errors.Is(err, authn.ErrInvalidArgument) {
		t.Errorf("a 101-byte label gave %v, want ErrInvalidArgument", err)
	}
	if _, _, err := h.p.CreateServiceSecret(ctx, id, "", "ok", new(now)); !errors.Is(err, authn.ErrInvalidArgument) {
		t.Errorf("an expiry equal to now gave %v, want ErrInvalidArgument", err)
	}
	if _, _, err := h.p.CreateServiceSecret(ctx, authn.AccountID("missing"), "", "x", nil); !errors.Is(err, authn.ErrAccountNotFound) {
		t.Errorf("an absent account gave %v, want ErrAccountNotFound", err)
	}
	h.addUser(authn.AccountID("user-one"))
	if _, _, err := h.p.CreateServiceSecret(ctx, authn.AccountID("user-one"), "", "x", nil); !errors.Is(err, authn.ErrAccountNotFound) {
		t.Errorf("a user account gave %v, want ErrAccountNotFound", err)
	}
	if n := h.rowCount(tableSecrets, ""); n != 0 {
		t.Fatalf("refused issuance left %d rows", n)
	}

	h.settings.set(secretMaxTTLPath, 2*time.Hour)
	if _, _, err := h.p.CreateServiceSecret(ctx, id, "", "x", nil); !errors.Is(err, authn.ErrSecretExpiryRequired) {
		t.Errorf("no expiry under secret-max-ttl gave %v, want ErrSecretExpiryRequired", err)
	}
	if _, _, err := h.p.CreateServiceSecret(ctx, id, "", "x", new(now.Add(2*time.Hour+time.Second))); !errors.Is(err, authn.ErrSecretExpiryTooLong) {
		t.Errorf("an expiry past the maximum gave %v, want ErrSecretExpiryTooLong", err)
	}
	if n := h.rowCount(tableSecrets, ""); n != 0 {
		t.Fatalf("refused expiry left %d rows", n)
	}
	expires := now.Add(2 * time.Hour)
	secretID, _, err := h.p.CreateServiceSecret(ctx, id, "", "max", &expires)
	if err != nil {
		t.Fatalf("an expiry at the maximum was refused: %v", err)
	}
	h.settings.set(secretMaxTTLPath, time.Hour)
	listed, err := h.p.ListServiceSecrets(ctx, id)
	if err != nil {
		t.Fatalf("ListServiceSecrets: %v", err)
	}
	if len(listed) != 1 || listed[0].ID != secretID || !listed[0].ExpiresAt.Equal(expires) {
		t.Errorf("the issued secret changed when secret-max-ttl was lowered: %+v", listed)
	}
}

// TestRevokeServiceSecretIsIdempotentAndRetriesCleanup checks that revocation is idempotent and retries incomplete session cleanup.
func TestRevokeServiceSecretIsIdempotentAndRetriesCleanup(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	id := authn.AccountID("svc-one")
	other := authn.AccountID("svc-two")
	h.addService(id, "acme", authn.StatusActive)
	h.addService(other, "acme", authn.StatusActive)
	secretID, _, err := h.p.CreateServiceSecret(ctx, id, "", "key", nil)
	if err != nil {
		t.Fatalf("CreateServiceSecret: %v", err)
	}
	if err := h.p.RevokeServiceSecret(ctx, id, secretID); err != nil {
		t.Fatalf("RevokeServiceSecret: %v", err)
	}
	if len(h.sessions.revokes) != 1 || h.sessions.revokes[0].credentialID != secretID {
		t.Fatalf("session revocations = %+v, want one for %s", h.sessions.revokes, secretID)
	}
	var first secretRow
	if err := h.handle.Where("id = ?", secretID).Take(&first).Error; err != nil {
		t.Fatalf("reading revoked row: %v", err)
	}
	if first.RevokedAt == nil {
		t.Fatal("RevokeServiceSecret left revoked_at empty")
	}
	hoursLater := h.clock.read().Add(time.Hour)
	h.clock.advance(time.Hour)
	if err := h.p.RevokeServiceSecret(ctx, id, secretID); err != nil {
		t.Fatalf("repeating RevokeServiceSecret: %v", err)
	}
	if len(h.sessions.revokes) != 2 {
		t.Errorf("repeating revocation called RevokeCredential %d times, want 2", len(h.sessions.revokes))
	}
	var second secretRow
	if err := h.handle.Where("id = ?", secretID).Take(&second).Error; err != nil {
		t.Fatalf("reading revoked row: %v", err)
	}
	if second.RevokedAt == nil || !second.RevokedAt.Equal(*first.RevokedAt) {
		t.Errorf("repeating revocation changed revoked_at from %v to %v", first.RevokedAt, second.RevokedAt)
	}
	h.sessions.revokeErr = errors.New("session store down")
	if err := h.p.RevokeServiceSecret(ctx, id, secretID); !errors.Is(err, authn.ErrCleanupIncomplete) {
		t.Errorf("a failed session revocation gave %v, want ErrCleanupIncomplete", err)
	}
	if err := h.p.RevokeServiceSecret(ctx, other, secretID); !errors.Is(err, authn.ErrSecretNotFound) {
		t.Errorf("revoking another account's secret gave %v, want ErrSecretNotFound", err)
	}
	if err := h.p.RevokeServiceSecret(ctx, id, "missing"); !errors.Is(err, authn.ErrSecretNotFound) {
		t.Errorf("revoking an absent secret gave %v, want ErrSecretNotFound", err)
	}
	var third secretRow
	if err := h.handle.Where("id = ?", secretID).Take(&third).Error; err != nil {
		t.Fatalf("reading revoked row: %v", err)
	}
	if third.RevokedAt == nil || !third.RevokedAt.Equal(*first.RevokedAt) || !hoursLater.After(*first.RevokedAt) {
		t.Errorf("unrelated calls changed the revoked row: %+v", third)
	}
}

// TestServiceAccountReadsAndMembershipDefect checks service-account reads and the refusal of a malformed membership.
func TestServiceAccountReadsAndMembershipDefect(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	if _, err := h.p.ServiceAccount(ctx, authn.AccountID("absent")); !errors.Is(err, authn.ErrAccountNotFound) {
		t.Errorf("absent account gave %v, want ErrAccountNotFound", err)
	}
	h.accounts.put(authn.Account{ID: "gone", Kind: authn.KindService, Status: authn.StatusDeleted})
	if _, err := h.p.ServiceAccount(ctx, authn.AccountID("gone")); !errors.Is(err, authn.ErrAccountNotFound) {
		t.Errorf("tombstone account gave %v, want ErrAccountNotFound", err)
	}
	h.addUser(authn.AccountID("usr"))
	if _, err := h.p.ServiceAccount(ctx, authn.AccountID("usr")); !errors.Is(err, authn.ErrAccountNotFound) {
		t.Errorf("user account gave %v, want ErrAccountNotFound", err)
	}
	if _, err := h.p.ServiceAccount(ctx, authn.AccountID("bad id")); !errors.Is(err, authn.ErrAccountNotFound) {
		t.Errorf("invalid account id gave %v, want ErrAccountNotFound", err)
	}
	h.accounts.put(authn.Account{ID: "orphan", Kind: authn.KindService, Status: authn.StatusActive})
	if _, err := h.p.ServiceAccount(ctx, authn.AccountID("orphan")); !errors.Is(err, authn.ErrUnavailable) {
		t.Errorf("service account with zero memberships gave %v, want ErrUnavailable", err)
	}
	if !strings.Contains(h.logs.String(), "does not have exactly one membership") {
		t.Errorf("no Error line names the membership defect: %s", h.logs.String())
	}
	h.members.add(authn.Membership{Account: "orphan", Tenant: "acme", Active: true, Source: authn.ReasonAdmin})
	h.members.add(authn.Membership{Account: "orphan", Tenant: "other", Active: true, Source: authn.ReasonAdmin})
	if _, err := h.p.ServiceAccount(ctx, authn.AccountID("orphan")); !errors.Is(err, authn.ErrUnavailable) {
		t.Errorf("service account with two memberships gave %v, want ErrUnavailable", err)
	}
	h.addService(authn.AccountID("good"), "tenant-a", authn.StatusDisabled)
	got, err := h.p.ServiceAccount(ctx, authn.AccountID("good"))
	if err != nil {
		t.Fatalf("ServiceAccount: %v", err)
	}
	if got.Account.ID != "good" || got.Tenant != "tenant-a" || got.Account.Status != authn.StatusDisabled {
		t.Errorf("ServiceAccount = %+v, want disabled good in tenant-a", got)
	}
}

// TestTenantServiceAccountsPagesByAccountID checks tenant service-account pagination ordered by account id.
func TestTenantServiceAccountsPagesByAccountID(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	for _, id := range []authn.AccountID{"svc-c", "svc-a", "svc-b"} {
		h.addService(id, "acme", authn.StatusActive)
	}
	h.accounts.put(authn.Account{ID: "svc-b", Kind: authn.KindService, Status: authn.StatusDisabled})
	h.members.removeAccount("svc-b")
	h.members.add(authn.Membership{Account: "svc-b", Tenant: "acme", Active: true, Source: authn.ReasonAdmin})
	h.addService("svc-z", "other", authn.StatusActive)
	h.addUser("usr-a")
	h.members.add(authn.Membership{Account: "usr-a", Tenant: "acme", Active: true, Source: authn.ReasonAdmin})
	h.accounts.put(authn.Account{ID: "svc-tomb", Kind: authn.KindService, Status: authn.StatusDeleted})
	h.members.add(authn.Membership{Account: "svc-tomb", Tenant: "acme", Active: true, Source: authn.ReasonAdmin})

	first, next, err := h.p.TenantServiceAccounts(ctx, "acme", authn.ServiceAccountQuery{Limit: 2})
	if err != nil {
		t.Fatalf("first page: %v", err)
	}
	if len(first) != 2 || first[0].Account.ID != "svc-a" || first[1].Account.ID != "svc-b" || next != "svc-b" {
		t.Errorf("first page = %+v next %q, want svc-a, svc-b and next svc-b", first, next)
	}
	if first[1].Account.Status != authn.StatusDisabled {
		t.Errorf("disabled service account is %v, want included as disabled", first[1].Account.Status)
	}
	second, next, err := h.p.TenantServiceAccounts(ctx, "acme", authn.ServiceAccountQuery{Cursor: next, Limit: 2})
	if err != nil {
		t.Fatalf("second page: %v", err)
	}
	if len(second) != 1 || second[0].Account.ID != "svc-c" || next != "" {
		t.Errorf("second page = %+v next %q, want svc-c alone and no next", second, next)
	}
	all, next, err := h.p.TenantServiceAccounts(ctx, "acme", authn.ServiceAccountQuery{})
	if err != nil || len(all) != 3 || next != "" {
		t.Errorf("default page = %+v next %q (%v), want all three and no next", all, next, err)
	}
	for _, call := range h.members.calls {
		if call.Kind != authn.KindService {
			t.Errorf("Members was asked with Kind %q, want KindService", call.Kind)
		}
	}
	if got := h.members.calls[0].Limit; got != 3 {
		t.Errorf("first Members query limit = %d, want the limit-plus-one probe of 3", got)
	}
}

// TestTenantServiceAccountsCapsThePageAtOneThousand checks that tenant service-account pages cap at one thousand entries.
func TestTenantServiceAccountsCapsThePageAtOneThousand(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	for i := range 1001 {
		id := authn.AccountID(fmt.Sprintf("svc-%04d", i))
		h.accounts.put(authn.Account{ID: id, Kind: authn.KindService, Status: authn.StatusActive})
		h.members.add(authn.Membership{Account: id, Tenant: "acme", Active: true, Source: authn.ReasonAdmin})
	}
	page, next, err := h.p.TenantServiceAccounts(ctx, "acme", authn.ServiceAccountQuery{Limit: 5000})
	if err != nil {
		t.Fatalf("TenantServiceAccounts: %v", err)
	}
	if len(page) != authn.MaxPageLimit || next == "" {
		t.Errorf("a limit of 5000 gave %d entries and next %q, want 1000 and a cursor", len(page), next)
	}
	if len(page) > 0 && page[0].Account.ID != "svc-0000" {
		t.Errorf("first entry is %s, want svc-0000", page[0].Account.ID)
	}
}

// TestCreateServiceAccountValidatesBeforeCreateAndTrimsName checks creation validation and display-name trimming.
func TestCreateServiceAccountValidatesBeforeCreateAndTrimsName(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	if _, err := h.p.CreateServiceAccount(ctx, "", "Robot"); !errors.Is(err, authn.ErrInvalidArgument) {
		t.Errorf("empty tenant gave %v, want ErrInvalidArgument", err)
	}
	if _, err := h.p.CreateServiceAccount(ctx, "acme", "   "); !errors.Is(err, authn.ErrInvalidArgument) {
		t.Errorf("blank display name gave %v, want ErrInvalidArgument", err)
	}
	if _, err := h.p.CreateServiceAccount(ctx, "acme", strings.Repeat("名", 101)); !errors.Is(err, authn.ErrInvalidArgument) {
		t.Errorf("long display name gave %v, want ErrInvalidArgument", err)
	}
	if len(h.admin.creates) != 0 {
		t.Fatalf("refused creations called AccountAdmin.Create %d times", len(h.admin.creates))
	}
	created, err := h.p.CreateServiceAccount(ctx, "acme", "  Robot  ")
	if err != nil {
		t.Fatalf("CreateServiceAccount: %v", err)
	}
	if created.Tenant != "acme" || created.Account.Kind != authn.KindService || created.Account.DisplayName != "Robot" {
		t.Errorf("created = %+v, want Robot service account in acme", created)
	}
	if len(h.admin.creates) != 1 {
		t.Fatalf("AccountAdmin.Create was called %d times, want 1", len(h.admin.creates))
	}
	in := h.admin.creates[0]
	if in.ID != created.Account.ID || in.Kind != authn.KindService || in.Via != authn.ReasonAdmin ||
		in.DisplayName != "Robot" || in.Membership == nil || in.Membership.Tenant != "acme" ||
		!in.Membership.Active || in.Membership.Source != authn.ReasonAdmin || in.Membership.Account != "" {
		t.Errorf("AccountAdmin.Create input = %+v, want pre-generated id, admin service account and active acme membership", in)
	}
	h.admin.createErr = authn.ErrAccountExists
	if _, err := h.p.CreateServiceAccount(ctx, "acme", "Other"); !errors.Is(err, authn.ErrAccountExists) {
		t.Errorf("a colliding id gave %v, want ErrAccountExists", err)
	}
}

// TestAccountDeletedCleansEverySecretAndEventRetries checks cleanup through the hook and retry through authn.account.deleted.
func TestAccountDeletedCleansEverySecretAndEventRetries(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	h.addService("svc-a", "acme", authn.StatusActive)
	h.addService("svc-b", "acme", authn.StatusActive)
	for _, id := range []authn.AccountID{"svc-a", "svc-a", "svc-b"} {
		if _, _, err := h.p.CreateServiceSecret(ctx, id, "", "k", nil); err != nil {
			t.Fatalf("creating secret: %v", err)
		}
	}
	if err := h.p.AccountDeleted(ctx, "svc-a"); err != nil {
		t.Fatalf("AccountDeleted: %v", err)
	}
	if err := h.p.AccountDeleted(ctx, "svc-a"); err != nil {
		t.Fatalf("repeating AccountDeleted: %v", err)
	}
	if n := h.rowCount(tableSecrets, "account_id = ?", "svc-a"); n != 0 {
		t.Errorf("svc-a still has %d secrets", n)
	}
	if n := h.rowCount(tableSecrets, "account_id = ?", "svc-b"); n != 1 {
		t.Errorf("svc-b has %d secrets, want 1", n)
	}
	if err := h.p.AccountCreated(ctx, "svc-a"); err != nil {
		t.Errorf("AccountCreated = %v, want nil", err)
	}
	if err := h.p.AccountDisabled(ctx, "svc-a"); err != nil {
		t.Errorf("AccountDisabled = %v, want nil", err)
	}
	if err := h.p.AccountEnabled(ctx, "svc-a"); err != nil {
		t.Errorf("AccountEnabled = %v, want nil", err)
	}
	bus := &recordingBus{}
	reg := core.New()
	reg.Register(core.Module{
		Name:     "test.event-bus",
		Provides: []core.Provision{{Token: (*event.Bus)(nil), Exclusive: true}},
	})
	reg.Supply(bus, "test.event-bus")
	if err := h.p.wire(reg); err != nil {
		t.Fatalf("wiring the product with a bus: %v", err)
	}
	errs := bus.deliver(ctx, eventOf(authn.EventAccountDeleted, authn.AccountDeleted{AccountID: "svc-b"}))
	if len(errs) != 1 || errs[0] != nil {
		t.Fatalf("account.deleted subscription gave %v, want nil", errs)
	}
	if n := h.rowCount(tableSecrets, "account_id = ?", "svc-b"); n != 0 {
		t.Errorf("svc-b still has %d secrets after the event", n)
	}
	if errs := bus.deliver(ctx, eventOf(authn.EventAccountDeleted, map[string]any{})); len(errs) != 1 || errs[0] == nil {
		t.Errorf("a malformed account.deleted payload gave %v, want an error", errs)
	}
}

// TestACancelledAccountDeletedCleanupIsNotLoggedAtError checks that a cleanup
// failed by a cancelled handler context is returned with only a Debug record,
// while a deadline, a failing store and a cancellation error under a live context
// are still logged at Error.
func TestACancelledAccountDeletedCleanupIsNotLoggedAtError(t *testing.T) {
	check := func(ctx context.Context, fail error, level string) {
		t.Helper()
		h := newHarness(t)
		failing := func(tx *gorm.DB) { _ = tx.AddError(cmp.Or(fail, tx.Statement.Context.Err())) }
		if err := h.handle.Callback().Raw().Before("gorm:raw").Register("test:fail", failing); err != nil {
			t.Fatalf("registering the failing statement: %v", err)
		}
		got := h.p.onAccountDeleted(ctx, eventOf(authn.EventAccountDeleted, authn.AccountDeleted{AccountID: "svc-a"}))
		if !errors.Is(got, cmp.Or(fail, ctx.Err())) {
			t.Errorf("onAccountDeleted returned %v, want the store's error", got)
		}
		if out := h.logs.String(); strings.Count(out, "\n") != 1 || !strings.Contains(out, "level="+level) {
			t.Errorf("with %v and %v the log is not one %s record:\n%s", ctx.Err(), fail, level, out)
		}
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	expired, stop := context.WithDeadline(context.Background(), time.Unix(0, 0))
	defer stop()
	check(cancelled, nil, "DEBUG")
	check(expired, nil, "ERROR")
	check(context.Background(), errors.New("the database is down"), "ERROR")
	check(context.Background(), fmt.Errorf("a statement: %w", context.Canceled), "ERROR")
}

func eventOf(eventType string, payload any) event.Event {
	return event.Event{Type: eventType, Payload: payload}
}

// TestSweepRevokesBeforeDeletingAndRetainsFailedRows checks sweep ordering and retention of rows whose revocation fails.
func TestSweepRevokesBeforeDeletingAndRetainsFailedRows(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	now := h.clock.read()
	old := now.Add(-2000 * time.Hour)
	recent := now.Add(-time.Minute)
	insert := func(id string, expires, revoked, lastUsed *time.Time) {
		t.Helper()
		row := secretRow{
			ID: id, AccountID: "svc", SecretHash: digestSecret("spd_cs_" + id), Label: id,
			CreatedAt: old, ExpiresAt: expires, RevokedAt: revoked, LastUsedAt: lastUsed,
		}
		if err := h.handle.Create(&row).Error; err != nil {
			t.Fatalf("inserting %s: %v", id, err)
		}
	}
	expiredRecent := now.Add(-time.Minute)
	insert("expired-old", &old, nil, nil)
	insert("expired-recent", &expiredRecent, nil, nil)
	insert("revoked-old", nil, &old, nil)
	insert("active-never", nil, nil, nil)
	insert("revoked-recent", nil, &recent, nil)
	h.sessions.revokeErrors = map[string]error{"revoked-old": errors.New("session store down")}
	seenBeforeDelete := map[string]bool{}
	h.sessions.onRevoke = func(id string) {
		var n int64
		h.handle.Table(tableSecrets).Where("id = ?", id).Count(&n)
		seenBeforeDelete[id] = n == 1
	}

	deleted, err := h.p.sweepSecrets(ctx)
	if err != nil {
		t.Fatalf("sweepSecrets: %v", err)
	}
	if deleted != 1 {
		t.Errorf("first sweep deleted %d rows, want 1 (expired-old only)", deleted)
	}
	if !seenBeforeDelete["expired-old"] {
		t.Error("the expired row was not present when its session was revoked")
	}
	if !seenBeforeDelete["revoked-old"] {
		t.Error("the retained row was not present when its session was revoked")
	}
	if n := h.rowCount(tableSecrets, "id = ?", "expired-old"); n != 0 {
		t.Errorf("expired-old still present after sweep")
	}
	if n := h.rowCount(tableSecrets, "id = ?", "revoked-old"); n != 1 {
		t.Errorf("revoked-old was deleted despite failed revocation, count=%d", n)
	}
	for _, keep := range []string{"active-never", "revoked-recent", "expired-recent"} {
		if n := h.rowCount(tableSecrets, "id = ?", keep); n != 1 {
			t.Errorf("%s was deleted by the sweep", keep)
		}
	}
	delete(h.sessions.revokeErrors, "revoked-old")
	deleted, err = h.p.sweepSecrets(ctx)
	if err != nil {
		t.Fatalf("second sweep: %v", err)
	}
	if deleted != 1 || h.rowCount(tableSecrets, "id = ?", "revoked-old") != 0 {
		t.Errorf("second sweep deleted %d rows, want revoked-old now removed", deleted)
	}
}

// lapsing reports the end of its context as a passed deadline, so a case can let
// a deadline pass in the middle of a sweep without waiting on the clock.
type lapsing struct{ context.Context }

func (l lapsing) Err() error {
	if l.Context.Err() != nil {
		return context.DeadlineExceeded
	}
	return nil
}

// TestARevocationTheStopCancelsEndsTheSweepWithoutAWarning checks that a
// revocation failed by the stop cancelling the sweep ends the sweep with the
// context's error and no Warn, while a deadline, a failing session store and a
// cancellation error under a live context are still logged at Warn and the sweep
// goes on to the next row. Every row stays for the next round.
func TestARevocationTheStopCancelsEndsTheSweepWithoutAWarning(t *testing.T) {
	cases := []struct {
		name string
		ends error // how the sweep's context ends during the first revocation; nil keeps it live
		fail error
		warn bool
	}{
		{name: "the stop cancels the revocation", ends: context.Canceled, fail: context.Canceled},
		{name: "the revocation runs past a deadline", ends: context.DeadlineExceeded, fail: context.DeadlineExceeded, warn: true},
		{name: "the revocation fails under a live context", fail: errors.New("session store down"), warn: true},
		{
			name: "the revocation fails with a cancellation under a live context",
			fail: fmt.Errorf("a statement: %w", context.Canceled), warn: true,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t)
			old := h.clock.read().Add(-2000 * time.Hour)
			for _, id := range []string{"expired-a", "expired-b"} {
				row := secretRow{ID: id, AccountID: "svc", SecretHash: digestSecret("spd_cs_" + id), CreatedAt: old, ExpiresAt: &old}
				if err := h.handle.Create(&row).Error; err != nil {
					t.Fatalf("inserting %s: %v", id, err)
				}
			}
			live, cancel := context.WithCancel(context.Background())
			defer cancel()
			ctx := live
			if errors.Is(c.ends, context.DeadlineExceeded) {
				ctx = lapsing{live}
			}
			h.sessions.revokeErr = c.fail
			h.sessions.onRevoke = func(string) {
				if c.ends != nil {
					cancel()
				}
			}

			_, err := h.p.sweepSecrets(ctx)
			warned := 0
			for line := range strings.SplitSeq(h.logs.String(), "\n") {
				if strings.Contains(line, "level=WARN") && strings.Contains(line, "revoking the session of a swept service secret failed") {
					warned++
				}
			}
			switch {
			case c.warn && (warned != 2 || len(h.sessions.revokes) != 2):
				t.Errorf("the sweep warned %d time(s) over %d revocation(s), want a Warn for each of the two rows", warned, len(h.sessions.revokes))
			case !c.warn && (warned != 0 || len(h.sessions.revokes) != 1 || !errors.Is(err, context.Canceled)):
				t.Errorf("the cancelled sweep warned %d time(s) over %d revocation(s) and returned %v, want no Warn, "+
					"one revocation and context.Canceled", warned, len(h.sessions.revokes), err)
			}
			if n := h.rowCount(tableSecrets, ""); n != 2 {
				t.Errorf("the sweep left %d row(s), want both for the next round", n)
			}
		})
	}
}

// TestSweepProcessesAtMostOneThousandRowsPerBatch checks that the sweep reads at most one thousand rows per batch.
func TestSweepProcessesAtMostOneThousandRowsPerBatch(t *testing.T) {
	h := newHarness(t)
	recorder := &sweepQueryRecorder{}
	h.handle.Logger = recorder
	ctx := context.Background()
	old := h.clock.read().Add(-2000 * time.Hour)
	for i := range 1005 {
		row := secretRow{
			ID: fmt.Sprintf("secret-%04d", i), AccountID: "svc", SecretHash: digestSecret(fmt.Sprintf("spd_cs_%04d", i)),
			CreatedAt: old, ExpiresAt: &old,
		}
		if err := h.handle.Create(&row).Error; err != nil {
			t.Fatalf("inserting row %d: %v", i, err)
		}
	}
	deleted, err := h.p.sweepSecrets(ctx)
	if err != nil {
		t.Fatalf("sweepSecrets: %v", err)
	}
	if deleted != 1005 || h.rowCount(tableSecrets, "") != 0 {
		t.Errorf("sweep deleted %d rows and left %d", deleted, h.rowCount(tableSecrets, ""))
	}
	if len(h.sessions.revokes) != 1005 {
		t.Errorf("sweep called RevokeCredential %d times, want 1005", len(h.sessions.revokes))
	}
	limits := recorder.limits()
	if len(limits) < 2 || limits[0] != 1000 || limits[1] != 1000 {
		t.Errorf("sweep SELECT limits = %v, want two batches of at most 1000 rows", limits)
	}
	for _, limit := range limits {
		if limit > 1000 {
			t.Errorf("a sweep SELECT asked for %d rows, above the 1000-row batch cap", limit)
		}
	}
}

type sweepQueryRecorder struct {
	mu   sync.Mutex
	seen []int
}

func (r *sweepQueryRecorder) LogMode(logger.LogLevel) logger.Interface { return r }
func (r *sweepQueryRecorder) Info(context.Context, string, ...any)     {}
func (r *sweepQueryRecorder) Warn(context.Context, string, ...any)     {}
func (r *sweepQueryRecorder) Error(context.Context, string, ...any)    {}

func (r *sweepQueryRecorder) Trace(_ context.Context, _ time.Time, fc func() (string, int64), _ error) {
	sql, _ := fc()
	if !strings.Contains(sql, "SELECT id, expires_at, revoked_at FROM "+tableSecrets) {
		return
	}
	const marker = "LIMIT "
	_, rest, ok := strings.CutLast(sql, marker)
	if !ok {
		return
	}
	rest = strings.TrimSpace(rest)
	fields := strings.Fields(rest)
	if len(fields) == 0 {
		return
	}
	var n int
	if _, err := fmt.Sscanf(fields[0], "%d", &n); err != nil {
		return
	}
	r.mu.Lock()
	r.seen = append(r.seen, n)
	r.mu.Unlock()
}

func (r *sweepQueryRecorder) limits() []int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]int(nil), r.seen...)
}
