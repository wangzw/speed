package serviceaccount

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/audit"
	"github.com/vislake/speed/pkg/authn"
	account "github.com/vislake/speed/pkg/authn/account"
	"github.com/vislake/speed/pkg/authn/authntest"
	"github.com/vislake/speed/pkg/authn/gate"
	"github.com/vislake/speed/pkg/authn/internal/mount"
	"github.com/vislake/speed/pkg/authn/internal/mount/mounttest"
	"github.com/vislake/speed/pkg/authn/internal/verdict"
	"github.com/vislake/speed/pkg/authn/provisioning/provisioningtest"
	"github.com/vislake/speed/pkg/authn/session"
	"github.com/vislake/speed/pkg/authn/token"
	"github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/db"
	"github.com/vislake/speed/pkg/internal/dbtest"
)

const (
	asmDB          = "asm.db"
	asmMounter     = "asm.mount"
	asmAudit       = "asm.audit"
	asmDeciderName = "asm.decider"
	asmPolicy      = "asm.policy"
	asmTenantA     = "tenant-a"
	asmTenantB     = "tenant-b"
	asmTokenPath   = "/api/v1/auth/token"
	asmTenantsURL  = "/api/v1/tenants/"
)

type asmDecider struct {
	mu        sync.Mutex
	allow     bool
	decisions []authn.Decision
}

func (d *asmDecider) Decide(_ context.Context, decision authn.Decision) (bool, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.decisions = append(d.decisions, decision)
	return d.allow, nil
}

func (d *asmDecider) count() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.decisions)
}

func (d *asmDecider) reset() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.decisions = nil
}

type asmSetup struct {
	reg          *core.Registry
	participants []string
	audit        *recordingAudit
	decider      *asmDecider
	policy       *fakePolicy
	mounter      *mounttest.Mounter
}

func applyModuleMigrations(t testing.TB, handle *gorm.DB, modules ...core.Module) {
	t.Helper()
	for _, module := range modules {
		for _, resource := range module.Resources {
			declared, ok := resource.(db.Migrations)
			if !ok {
				continue
			}
			files, err := fs.Glob(declared.FS, string(db.SQLite)+"/*.sql")
			if err != nil {
				t.Fatalf("finding %s's SQLite migrations: %v", module.Name, err)
			}
			for _, name := range files {
				body, err := fs.ReadFile(declared.FS, name)
				if err != nil {
					t.Fatalf("reading %s: %v", name, err)
				}
				for statement := range strings.SplitSeq(string(body), ";") {
					if strings.TrimSpace(statement) == "" {
						continue
					}
					if err := handle.Exec(statement).Error; err != nil {
						t.Fatalf("applying %s: %v", name, err)
					}
				}
			}
		}
	}
}

func asmKey(t *testing.T) string {
	t.Helper()
	pem, err := token.GenerateKey("ES256")
	if err != nil {
		t.Fatalf("generating the token signing key: %v", err)
	}
	path := filepath.Join(t.TempDir(), "signing-key.pem")
	if err := os.WriteFile(path, pem, 0o600); err != nil {
		t.Fatalf("writing the signing key: %v", err)
	}
	return path
}

func asmConfigBody(keyPath, secretUses string) string {
	serviceSection := ""
	if secretUses != "" {
		serviceSection = fmt.Sprintf(`,"serviceaccount":{"secret-uses":%s}`, secretUses)
	}
	return fmt.Sprintf(
		`{"authn":{"gate":{"mount":{"public-url":"https://app.example.com"}},`+
			`"token":{"issuer":"https://auth.example.com","algorithm":"ES256","signing-key-file":%q}%s}}`,
		keyPath, serviceSection)
}

func newAsmSetup(t *testing.T, database db.Database, mounter *mounttest.Mounter, body string,
	withServiceAccount bool,
) *asmSetup {
	t.Helper()
	s := &asmSetup{
		reg:     core.New(),
		audit:   &recordingAudit{},
		decider: &asmDecider{allow: true},
		policy:  &fakePolicy{},
		mounter: mounter,
	}
	configModules := []core.Module{account.Module(), session.Module(), token.Module(), gate.Module()}
	if withServiceAccount {
		configModules = append(configModules, Module())
	}
	reader := authntest.ConfigReaderAll(t, body, configModules...)
	register := func(module core.Module) {
		s.reg.Register(module)
		s.participants = append(s.participants, module.Name)
	}
	provide := func(name string, capability core.Token, instance any) {
		s.reg.Register(core.Module{
			Name:     name,
			Provides: []core.Provision{{Token: capability, Exclusive: true}},
		})
		s.reg.Supply(instance, name)
		s.participants = append(s.participants, name)
	}
	register(config.Module())
	register(account.Module())
	register(provisioningtest.Module())
	register(session.Module())
	register(token.Module())
	if withServiceAccount {
		register(Module())
	}
	provide(asmDB, (*db.Database)(nil), database)
	provide(asmMounter, (*mount.Mounter)(nil), mounter)
	provide(asmAudit, (*audit.Audit)(nil), s.audit)
	provide(asmDeciderName, (*authn.Decider)(nil), s.decider)
	provide(asmPolicy, (*authn.ServiceSecretPolicy)(nil), s.policy)
	s.reg.Supply(reader, config.ModuleName)
	return s
}

func (s *asmSetup) drive(t *testing.T, action func(context.Context, *core.Registry) error) {
	t.Helper()
	err := s.reg.Drive(t.Context(), core.Drive{
		Depth:        core.StageStart,
		Participants: s.participants,
		Action:       action,
	})
	if err != nil {
		t.Fatalf("driving the assembly: %v", err)
	}
}

type asmTokenReply struct {
	AccessToken  string `json:"access_token"`
	TokenType    string `json:"token_type"`
	ExpiresIn    int    `json:"expires_in"`
	RefreshToken string `json:"refresh_token"`
	Error        string `json:"error"`
}

func asmTokenRequest(m *mounttest.Mounter, values url.Values) (*httptest.ResponseRecorder, asmTokenReply) {
	req := httptest.NewRequest(http.MethodPost, m.BaseIn("")+"/token", strings.NewReader(values.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := m.Do(req)
	var reply asmTokenReply
	_ = json.Unmarshal(rec.Body.Bytes(), &reply)
	return rec, reply
}

func asmExchangeValues(accountID, secret string) url.Values {
	return url.Values{
		"grant_type":    {"client_credentials"},
		"client_id":     {accountID},
		"client_secret": {secret},
	}
}

func asmClaims(t *testing.T, raw string) map[string]any {
	t.Helper()
	parts := strings.Split(raw, ".")
	if len(parts) != 3 {
		t.Fatalf("the access token is not three segments: %q", raw)
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		t.Fatalf("decoding the token payload: %v", err)
	}
	var claims map[string]any
	if err := json.Unmarshal(payload, &claims); err != nil {
		t.Fatalf("decoding the token claims: %v", err)
	}
	return claims
}

func asmPrincipal(t *testing.T, v authn.Verdict) authn.Principal {
	t.Helper()
	if verdict.OutcomeOf(v) != verdict.Authenticated {
		t.Fatalf("the credential did not verify: %s (%v)", verdict.OutcomeOf(v), verdict.CauseOf(v))
	}
	return verdict.PrincipalOf(v)
}

func asmIdentityOptions(p authn.Principal) []authntest.Option {
	opts := []authntest.Option{
		authntest.WithAccount(p.Account),
		authntest.WithMethods(p.Methods...),
		authntest.WithAssurance(p.Assurance),
		authntest.WithAuthTime(p.AuthTime),
	}
	if p.Session != "" {
		opts = append(opts, authntest.WithSession(p.Session))
	}
	if p.BoundTenant != "" {
		opts = append(opts, authntest.WithBoundTenant(p.BoundTenant))
	}
	if p.Actor != "" {
		opts = append(opts, authntest.WithActor(p.Actor), authntest.WithScope(p.Scope))
	}
	if p.Provider != "" {
		opts = append(opts, authntest.WithProvider(p.Provider))
	}
	if p.IDPAssured {
		opts = append(opts, authntest.WithIDPAssured(true))
	}
	if len(p.Attributes) > 0 {
		opts = append(opts, authntest.WithAttributes(p.Attributes))
	}
	return opts
}

func asmVerifier(reg *core.Registry) (authn.Verifier, error) {
	tokens, err := core.Resolve[authn.Tokens](reg)
	if err != nil {
		return nil, err
	}
	verifier, ok := tokens.(authn.Verifier)
	if !ok {
		return nil, errors.New("the token product is not a verifier")
	}
	return verifier, nil
}

// TestAssemblyUsesShareIdentityAndRevocationEndsEveryUse checks that the real modules share identity and that revocation ends both uses.
func TestAssemblyUsesShareIdentityAndRevocationEndsEveryUse(t *testing.T) {
	keyPath := asmKey(t)
	database := dbtest.SQLite(t, filepath.Join(t.TempDir(), asmDB)+"?_pragma=busy_timeout(5000)", nil)
	applyModuleMigrations(t, database.DB(), account.Module(), session.Module(), token.Module(), Module())
	mounter := mounttest.New(t)
	setup := newAsmSetup(t, database, mounter, asmConfigBody(keyPath, ""), true)

	var accountID authn.AccountID
	var firstID, secondID, firstSecret, secondSecret, exchangedToken string
	setup.drive(t, func(ctx context.Context, reg *core.Registry) error {
		sa, err := core.Resolve[authn.ServiceAccounts](reg)
		if err != nil {
			return err
		}
		verifier, err := asmVerifier(reg)
		if err != nil {
			return err
		}
		sessions, err := core.Resolve[authn.Sessions](reg)
		if err != nil {
			return err
		}

		created, err := sa.CreateServiceAccount(ctx, asmTenantA, "Deploy Bot")
		if err != nil {
			return fmt.Errorf("creating the service account: %w", err)
		}
		accountID = created.Account.ID
		if accountID == "" || created.Tenant != asmTenantA {
			return fmt.Errorf("created service account = %+v", created)
		}
		if firstID, firstSecret, err = sa.CreateServiceSecret(ctx, accountID, "", "first", nil); err != nil {
			return fmt.Errorf("creating the first secret: %w", err)
		}
		if secondID, secondSecret, err = sa.CreateServiceSecret(ctx, accountID, "", "second", nil); err != nil {
			return fmt.Errorf("creating the second secret: %w", err)
		}

		rec, reply := asmTokenRequest(mounter, asmExchangeValues(string(accountID), firstSecret))
		if rec.Code != http.StatusOK {
			return fmt.Errorf("exchange status = %d: %s", rec.Code, rec.Body.String())
		}
		if reply.AccessToken == "" || reply.TokenType != "Bearer" || reply.RefreshToken != "" || reply.ExpiresIn <= 0 {
			return fmt.Errorf("exchange reply = %+v", reply)
		}
		exchangedToken = reply.AccessToken
		claims := asmClaims(t, exchangedToken)
		exp, _ := claims["exp"].(float64)
		iat, _ := claims["iat"].(float64)
		if exp-iat <= 0 || exp-iat > 3600 {
			return fmt.Errorf("exchanged token lifetime = %v seconds, want at most one hour", exp-iat)
		}
		if claims["tenant"] != asmTenantA {
			return fmt.Errorf("exchanged token tenant = %v, want %s", claims["tenant"], asmTenantA)
		}

		exchangePrincipal := asmPrincipal(t, verifier.Verify(ctx, authn.Credential{Scheme: "bearer", Value: exchangedToken}))
		directPrincipal := asmPrincipal(t, verifier.Verify(ctx, authn.Credential{Scheme: "bearer", Value: firstSecret}))
		for _, p := range []authn.Principal{exchangePrincipal, directPrincipal} {
			if p.Account != accountID || p.Assurance != authn.AssuranceSingle ||
				len(p.Methods) != 1 || p.Methods[0] != authn.MethodClientSecret ||
				p.BoundTenant != asmTenantA || p.Session == "" {
				return fmt.Errorf("principal = %+v, want service account in %s with client-secret single", p, asmTenantA)
			}
		}
		if exchangePrincipal.Session != directPrincipal.Session {
			return fmt.Errorf("exchange session %s differs from direct session %s",
				exchangePrincipal.Session, directPrincipal.Session)
		}

		// This tenant B route names the account, so its 404 is the ownership
		// check; the demo end-to-end case holds the bound-tenant 404 on a route
		// that does not name the account.
		tenantBPath := asmTenantsURL + asmTenantB + "/service-accounts/" + string(accountID)
		for _, p := range []authn.Principal{directPrincipal, exchangePrincipal} {
			setup.decider.reset()
			mounter.As(asmIdentityOptions(p)...)
			routeRec := mounter.Do(httptest.NewRequest(http.MethodGet, tenantBPath, nil))
			if routeRec.Code != http.StatusNotFound || routeRec.Body.Len() != 0 {
				return fmt.Errorf("tenant B account route = %d %q, want empty 404", routeRec.Code, routeRec.Body.String())
			}
			if setup.decider.count() != 0 {
				return fmt.Errorf("tenant B account route asked the Decider %d times", setup.decider.count())
			}
		}

		if err := sa.RevokeServiceSecret(ctx, accountID, firstID); err != nil {
			return fmt.Errorf("revoking the first secret: %w", err)
		}
		if v := verifier.Verify(ctx, authn.Credential{Scheme: "bearer", Value: firstSecret}); verdict.OutcomeOf(v) != verdict.Denied {
			return fmt.Errorf("the revoked secret outcome = %s, want denied", verdict.OutcomeOf(v))
		}
		rec, reply = asmTokenRequest(mounter, asmExchangeValues(string(accountID), firstSecret))
		if rec.Code != http.StatusUnauthorized || reply.Error != "invalid_client" {
			return fmt.Errorf("exchange of the revoked secret = %d %q, want 401 invalid_client", rec.Code, rec.Body.String())
		}
		if v := verifier.Verify(ctx, authn.Credential{Scheme: "bearer", Value: exchangedToken}); verdict.OutcomeOf(v) != verdict.Denied {
			return fmt.Errorf("the previously exchanged token outcome = %s, want denied", verdict.OutcomeOf(v))
		}

		secondDirect := asmPrincipal(t, verifier.Verify(ctx, authn.Credential{Scheme: "bearer", Value: secondSecret}))
		rec, reply = asmTokenRequest(mounter, asmExchangeValues(string(accountID), secondSecret))
		if rec.Code != http.StatusOK || reply.AccessToken == "" {
			return fmt.Errorf("exchange of the second secret = %d %q", rec.Code, rec.Body.String())
		}
		secondExchange := asmPrincipal(t, verifier.Verify(ctx, authn.Credential{Scheme: "bearer", Value: reply.AccessToken}))
		if secondDirect.Account != accountID || secondExchange.Account != accountID ||
			secondDirect.BoundTenant != asmTenantA || secondExchange.BoundTenant != asmTenantA {
			return fmt.Errorf("the second secret's uses = %+v / %+v", secondDirect, secondExchange)
		}

		if err := sessions.RevokeCredential(ctx, secondID, authn.ReasonAdmin); err != nil {
			return fmt.Errorf("revoking the second session: %w", err)
		}
		rec, reply = asmTokenRequest(mounter, asmExchangeValues(string(accountID), secondSecret))
		if rec.Code != http.StatusBadRequest || reply.Error != "invalid_grant" {
			return fmt.Errorf("exchange of a revoked session = %d %q, want 400 invalid_grant", rec.Code, rec.Body.String())
		}
		if v := verifier.Verify(ctx, authn.Credential{Scheme: "bearer", Value: secondSecret}); verdict.OutcomeOf(v) != verdict.Denied {
			return fmt.Errorf("a secret whose session was revoked outcome = %s, want denied", verdict.OutcomeOf(v))
		}
		return nil
	})
}

// TestAssemblyWithoutTheModuleRefusesItsGrantPrefixAndRoutes checks that an assembly without the module refuses its grant, prefix and routes.
func TestAssemblyWithoutTheModuleRefusesItsGrantPrefixAndRoutes(t *testing.T) {
	keyPath := asmKey(t)
	database := dbtest.SQLite(t, filepath.Join(t.TempDir(), asmDB)+"?_pragma=busy_timeout(5000)", nil)
	applyModuleMigrations(t, database.DB(), account.Module(), session.Module(), token.Module())
	mounter := mounttest.New(t)
	setup := newAsmSetup(t, database, mounter, asmConfigBody(keyPath, ""), false)
	setup.drive(t, func(ctx context.Context, reg *core.Registry) error {
		verifier, err := asmVerifier(reg)
		if err != nil {
			return err
		}
		rec, reply := asmTokenRequest(mounter, asmExchangeValues("svc-absent", "spd_cs_"+strings.Repeat("A", 43)))
		if rec.Code != http.StatusBadRequest || reply.Error != "unsupported_grant_type" {
			return fmt.Errorf("client_credentials without the module = %d %q, want unsupported_grant_type", rec.Code, rec.Body.String())
		}
		credential := "spd_cs_" + strings.Repeat("A", 43)
		if v := verifier.Verify(ctx, authn.Credential{Scheme: "bearer", Value: credential}); verdict.OutcomeOf(v) != verdict.Denied {
			return fmt.Errorf("a service-secret bearer credential outcome = %s, want denied", verdict.OutcomeOf(v))
		}
		if _, ok := mounter.Registered(http.MethodGet, "/api/v1/tenants/:tenant/service-accounts"); ok {
			return fmt.Errorf("a service-account route is mounted without the module")
		}
		rec = mounter.Do(httptest.NewRequest(http.MethodGet, asmTenantsURL+asmTenantA+"/service-accounts", nil))
		if rec.Code != http.StatusNotFound {
			return fmt.Errorf("the missing service-account route answered %d, want 404", rec.Code)
		}
		return nil
	})
}

// TestAssemblyWithSecretUsesEmptyRefusesEveryUseAndEarlierTokens checks that empty secret uses refuse both uses and earlier tokens.
func TestAssemblyWithSecretUsesEmptyRefusesEveryUseAndEarlierTokens(t *testing.T) {
	keyPath := asmKey(t)
	database := dbtest.SQLite(t, filepath.Join(t.TempDir(), asmDB)+"?_pragma=busy_timeout(5000)", nil)
	applyModuleMigrations(t, database.DB(), account.Module(), session.Module(), token.Module(), Module())
	mounter := mounttest.New(t)
	setup := newAsmSetup(t, database, mounter, asmConfigBody(keyPath, ""), true)

	var accountID authn.AccountID
	var secret, earlierToken string
	setup.drive(t, func(ctx context.Context, reg *core.Registry) error {
		sa, err := core.Resolve[authn.ServiceAccounts](reg)
		if err != nil {
			return err
		}
		created, err := sa.CreateServiceAccount(ctx, asmTenantA, "Deploy Bot")
		if err != nil {
			return err
		}
		accountID = created.Account.ID
		if _, secret, err = sa.CreateServiceSecret(ctx, accountID, "", "first", nil); err != nil {
			return err
		}
		rec, reply := asmTokenRequest(mounter, asmExchangeValues(string(accountID), secret))
		if rec.Code != http.StatusOK || reply.AccessToken == "" {
			return fmt.Errorf("first exchange = %d %q", rec.Code, rec.Body.String())
		}
		earlierToken = reply.AccessToken
		return nil
	})

	mounter2 := mounttest.New(t)
	setup2 := newAsmSetup(t, database, mounter2, asmConfigBody(keyPath, "[]"), true)
	setup2.drive(t, func(ctx context.Context, reg *core.Registry) error {
		verifier, err := asmVerifier(reg)
		if err != nil {
			return err
		}
		rec, reply := asmTokenRequest(mounter2, asmExchangeValues(string(accountID), secret))
		if rec.Code != http.StatusBadRequest || reply.Error != "unsupported_grant_type" {
			return fmt.Errorf("exchange with secret-uses [] = %d %q, want unsupported_grant_type", rec.Code, rec.Body.String())
		}
		if v := verifier.Verify(ctx, authn.Credential{Scheme: "bearer", Value: secret}); verdict.OutcomeOf(v) != verdict.Denied {
			return fmt.Errorf("a service secret with secret-uses [] outcome = %s, want denied", verdict.OutcomeOf(v))
		}
		if v := verifier.Verify(ctx, authn.Credential{Scheme: "bearer", Value: earlierToken}); verdict.OutcomeOf(v) != verdict.Denied {
			return fmt.Errorf("an earlier service token with secret-uses [] outcome = %s, want denied", verdict.OutcomeOf(v))
		}
		return nil
	})
}
