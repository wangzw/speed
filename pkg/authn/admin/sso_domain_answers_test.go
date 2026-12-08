package admin

import (
	"context"
	"encoding/json"
	"io/fs"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/authntest"
	"github.com/vislake/speed/pkg/authn/internal/mount"
	"github.com/vislake/speed/pkg/authn/internal/mount/mounttest"
	"github.com/vislake/speed/pkg/authn/sso"
	"github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/db"
	"github.com/vislake/speed/pkg/internal/dbtest"
)

const realProviderConfig = `{"idp_entity_id":"https://idp.example.com/entity","idp_sso_url":"https://idp.example.com/sso","idp_certs":["cert"]}`

// realDomainRegister builds the real authn.sso register over a migrated SQLite
// database, so a route case meets the module's own answers rather than a
// stand-in that answers them.
func realDomainRegister(t *testing.T) authn.SSOProviders {
	t.Helper()
	database := dbtest.SQLite(t, filepath.Join(t.TempDir(), "sso.db"),
		dbtest.Items{"encryption-key": "admin-domain-tests-root-key-0123456789ab"})
	applySSOMigrations(t, database)
	reader := authntest.ConfigReaderAll(t, "{}", sso.Module())

	reg := core.New()
	reg.Register(config.Module())
	reg.Supply(reader, config.ModuleName)
	reg.Register(supplying("stand-in.db", core.Token((*db.Database)(nil))))
	reg.Supply(database, "stand-in.db")
	reg.Register(supplying("stand-in.mounter", core.Token((*mount.Mounter)(nil))))
	reg.Supply(mounttest.New(t), "stand-in.mounter")

	instance, err := sso.Module().New(t.Context(), reg)
	if err != nil {
		t.Fatalf("building the real authn.sso: %v", err)
	}
	providers, ok := instance.(authn.SSOProviders)
	if !ok {
		t.Fatalf("the sso module built %T, want an authn.SSOProviders", instance)
	}
	return providers
}

func supplying(name string, token core.Token) core.Module {
	return core.Module{
		Name:     name,
		Provides: []core.Provision{{Token: token}},
	}
}

func applySSOMigrations(t *testing.T, database db.Database) {
	t.Helper()
	dialect := string(database.Dialect())
	for _, resource := range sso.Module().Resources {
		migrations, ok := resource.(db.Migrations)
		if !ok {
			continue
		}
		entries, err := fs.ReadDir(migrations.FS, dialect)
		if err != nil {
			t.Fatalf("listing the sso migrations: %v", err)
		}
		for _, entry := range entries {
			body, err := fs.ReadFile(migrations.FS, dialect+"/"+entry.Name())
			if err != nil {
				t.Fatalf("reading %s: %v", entry.Name(), err)
			}
			for _, statement := range domainTestStatements(string(body)) {
				if err := database.DB().Exec(statement).Error; err != nil {
					t.Fatalf("applying %s: %v", entry.Name(), err)
				}
			}
		}
		return
	}
	t.Fatal("the sso module declares no migrations")
}

// domainTestStatements drops whole-line comments before splitting on
// semicolons, so a semicolon inside a comment does not end a statement early.
func domainTestStatements(sql string) []string {
	var body strings.Builder
	for line := range strings.SplitSeq(sql, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "--") {
			continue
		}
		body.WriteString(line)
		body.WriteByte('\n')
	}
	var out []string
	for part := range strings.SplitSeq(body.String(), ";") {
		if strings.TrimSpace(part) == "" {
			continue
		}
		out = append(out, part)
	}
	return out
}

// realDomainRig wires the real register into the admin rig and creates one
// provider on the tenant the routes address.
func realDomainRig(t *testing.T) (*rig, authn.SSOProvider) {
	t.Helper()
	register := realDomainRegister(t)
	r := newRig(t)
	r.p.ssoProviders = register
	r.p.domainClaims = register.(domainClaims)
	provider, err := register.Put(context.Background(), authn.SSOProvider{
		Tenant:           tenantA,
		Protocol:         authn.SSOProtocolSAML,
		Name:             "real",
		Enabled:          true,
		Provisioning:     authn.ProvisioningJIT,
		Config:           json.RawMessage(realProviderConfig),
		UsernameStrategy: "user-confirm",
	}, nil)
	if err != nil {
		t.Fatalf("creating the provider: %v", err)
	}
	return r, provider
}

// TestVerifyingADomainTheProviderHasNotClaimedAnswersNotFound checks that a claim the provider does not hold is a bare 404 and writes no Error record.
func TestVerifyingADomainTheProviderHasNotClaimedAnswersNotFound(t *testing.T) {
	r, provider := realDomainRig(t)

	rec := r.do(http.MethodPost,
		"/api/v1/tenants/"+tenantA+"/sso/providers/"+provider.ID+"/domains/unclaimed.example/verify",
		nil, fresh()...)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("verify of an unclaimed domain: status = %d, want 404; body %s", rec.Code, rec.Body.String())
	}
	if rec.Body.Len() != 0 {
		t.Errorf("the bare 404 carries a body: %s", rec.Body.String())
	}
	if strings.Contains(r.logs.String(), "level=ERROR") {
		t.Errorf("the 404 wrote an Error record: %s", r.logs.String())
	}
}

// TestClaimingAMalformedDomainAnswersBadRequest checks that a domain that does not normalize is the 400 bad-request answer.
func TestClaimingAMalformedDomainAnswersBadRequest(t *testing.T) {
	r, provider := realDomainRig(t)

	rec := r.do(http.MethodPost,
		"/api/v1/tenants/"+tenantA+"/sso/providers/"+provider.ID+"/domains",
		map[string]any{"domain": "a b"}, fresh()...)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("claim of a malformed domain: status = %d, want 400; body %s", rec.Code, rec.Body.String())
	}
	if got := problemType(t, rec.Body.String()); got != "urn:speed:authn:"+mount.CodeBadRequest {
		t.Errorf("problem type = %q, want %q", got, "urn:speed:authn:"+mount.CodeBadRequest)
	}
}

// TestVerifyingWithoutAMatchingRecordAnswersDomainVerificationFailed checks that the verification-failed failure is a 409 with its own code and writes no Error record.
func TestVerifyingWithoutAMatchingRecordAnswersDomainVerificationFailed(t *testing.T) {
	r := newRig(t)
	r.providers.put(authn.SSOProvider{
		ID: idpA, Tenant: tenantA, Protocol: authn.SSOProtocolSAML, Provisioning: authn.ProvisioningJIT,
	})
	r.providers.verifyErr = authn.ErrDomainVerificationFailed

	rec := r.do(http.MethodPost,
		"/api/v1/tenants/"+tenantA+"/sso/providers/"+idpA+"/domains/d.example/verify",
		nil, fresh()...)
	if rec.Code != http.StatusConflict {
		t.Fatalf("verify without a matching record: status = %d, want 409; body %s", rec.Code, rec.Body.String())
	}
	if got := problemType(t, rec.Body.String()); got != "urn:speed:authn:"+mount.CodeDomainVerificationFailed {
		t.Errorf("problem type = %q, want %q", got, "urn:speed:authn:"+mount.CodeDomainVerificationFailed)
	}
	if strings.Contains(r.logs.String(), "level=ERROR") {
		t.Errorf("the 409 wrote an Error record: %s", r.logs.String())
	}
}
