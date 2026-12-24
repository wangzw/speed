package workload

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/authntest"
	"github.com/vislake/speed/pkg/authn/gate"
	"github.com/vislake/speed/pkg/authn/internal/grant"
	"github.com/vislake/speed/pkg/authn/internal/mount"
	"github.com/vislake/speed/pkg/authn/internal/mount/mounttest"
	"github.com/vislake/speed/pkg/authn/internal/verdict"
	"github.com/vislake/speed/pkg/authn/token"
	"github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/db"
	"github.com/vislake/speed/pkg/internal/dbtest"
)

const (
	e2eDBStandIn              = "e2e.db"
	e2eMounterStandIn         = "e2e.mounter"
	e2eAccountsStandIn        = "e2e.accounts"
	e2eServiceAccountsStandIn = "e2e.service-accounts"
	e2eSessionsStandIn        = "e2e.sessions"
	e2ePasswordsStandIn       = "e2e.passwords"
	e2eThrottleStandIn        = "e2e.throttle"
	e2eResolverStandIn        = "e2e.resolver"

	e2eAccount = authn.AccountID("acct-e2e")
)

// e2eAccounts serves the token module's account snapshot for the one account
// an exchange acts as.
type e2eAccounts struct {
	authn.Accounts
}

func (e2eAccounts) Get(_ context.Context, id authn.AccountID) (authn.Account, error) {
	if id != e2eAccount {
		return authn.Account{}, authn.ErrAccountNotFound
	}
	return authn.Account{
		ID:         e2eAccount,
		Kind:       authn.KindService,
		Status:     authn.StatusActive,
		Attributes: map[string]string{"tier": "service"},
	}, nil
}

type e2ePasswords struct {
	authn.Passwords
}

type e2eThrottle struct {
	authn.Throttle
}

// e2eSessions keeps the session an exchange created and answers its status the
// way the session store would, so the real token module verifies against it.
type e2eSessions struct {
	authn.Sessions
	mu      sync.Mutex
	created []authn.NewSession
}

func (s *e2eSessions) Create(_ context.Context, in authn.NewSession) (authn.Issued, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.created = append(s.created, in)
	return authn.Issued{ID: "sess-e2e", ExpiresAt: in.AuthTime.Add(in.AbsoluteTTL)}, nil
}

func (s *e2eSessions) Status(context.Context, authn.SessionID) (authn.SessionStatus, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.created) == 0 {
		return authn.SessionStatus{}, authn.ErrSessionNotFound
	}
	in := s.created[0]
	return authn.SessionStatus{
		Active:      true,
		Account:     in.Account,
		Kind:        in.Kind,
		Methods:     in.Methods,
		Assurance:   in.Assurance,
		AuthTime:    in.AuthTime,
		Attributes:  in.Attributes,
		BoundTenant: in.BoundTenant,
	}, nil
}

// e2eAssembly is the driven token and workload modules, the mounter they mounted
// on, and the session fake the verification reads.
type e2eAssembly struct {
	mounter  *mounttest.Mounter
	sessions *e2eSessions
	issuer   *localIssuer
}

// driveE2E assembles the real token module beside this module and drives the pair
// to the stage the token endpoint answers at. With issuers false the workload
// section declares none, so the exchange grant is not registered.
func driveE2E(t *testing.T, issuers bool, action func(context.Context, *core.Registry, *e2eAssembly) error) {
	t.Helper()
	d := newLocalIssuer(t)
	d.addRSAKey("rsa")
	useClient(t, d.server.Client())

	keyPath := filepath.Join(t.TempDir(), "signing-key.pem")
	pemBytes, err := token.GenerateKey("ES256")
	if err != nil {
		t.Fatalf("generating the token signing key: %v", err)
	}
	if writeErr := os.WriteFile(keyPath, pemBytes, 0o600); writeErr != nil {
		t.Fatalf("writing the token signing key: %v", writeErr)
	}

	workloadSection := `{}`
	if issuers {
		workloadSection = fmt.Sprintf(`{"issuers":[{"issuer":%q,"audiences":["speed"]}]}`, d.issuerURL())
	}
	body := fmt.Sprintf(
		`{"authn":{"gate":{"mount":{"public-url":"https://speed.example"}},`+
			`"token":{"issuer":"https://speed.example","signing-key-file":%q},"workload":%s}}`,
		keyPath, workloadSection)

	database := dbtest.SQLite(t, filepath.Join(t.TempDir(), "e2e.db")+"?_pragma=busy_timeout(5000)", nil)
	applyE2EMigrations(t, database.DB(), token.Module())

	mounter := mounttest.New(t)
	sessions := &e2eSessions{}
	serviceAccounts := &fakeServiceAccounts{services: map[authn.AccountID]authn.ServiceAccount{
		e2eAccount: {Account: authn.Account{
			ID:         e2eAccount,
			Kind:       authn.KindService,
			Status:     authn.StatusActive,
			Attributes: map[string]string{"tier": "service"},
		}, Tenant: "tenant-1"},
	}}
	resolver := resolverFunc(func(context.Context, authn.Workload) (authn.WorkloadGrant, error) {
		return authn.WorkloadGrant{
			Account:    e2eAccount,
			Attributes: map[string]string{"job": "42"},
		}, nil
	})

	reg := core.New()
	reg.Register(config.Module())
	reg.Register(token.Module())
	reg.Register(Module())
	reg.Register(standInModule(e2eDBStandIn, (*db.Database)(nil)))
	reg.Register(standInModule(e2eMounterStandIn, (*mount.Mounter)(nil)))
	reg.Register(standInModule(e2eAccountsStandIn, (*authn.Accounts)(nil)))
	reg.Register(standInModule(e2eServiceAccountsStandIn, (*authn.ServiceAccounts)(nil)))
	reg.Register(standInModule(e2eSessionsStandIn, (*authn.Sessions)(nil)))
	reg.Register(standInModule(e2ePasswordsStandIn, (*authn.Passwords)(nil)))
	reg.Register(standInModule(e2eThrottleStandIn, (*authn.Throttle)(nil)))
	reg.Register(standInModule(e2eResolverStandIn, (*authn.WorkloadResolver)(nil)))
	reg.Supply(authntest.ConfigReaderAll(t, body, token.Module(), Module(), gate.Module()), config.ModuleName)
	reg.Supply(database, e2eDBStandIn)
	reg.Supply(mounter, e2eMounterStandIn)
	reg.Supply(&e2eAccounts{}, e2eAccountsStandIn)
	reg.Supply(serviceAccounts, e2eServiceAccountsStandIn)
	reg.Supply(sessions, e2eSessionsStandIn)
	reg.Supply(&e2ePasswords{}, e2ePasswordsStandIn)
	reg.Supply(&e2eThrottle{}, e2eThrottleStandIn)
	reg.Supply(resolver, e2eResolverStandIn)

	assembly := &e2eAssembly{mounter: mounter, sessions: sessions, issuer: d}
	err = reg.Drive(t.Context(), core.Drive{
		Depth: core.StageStart,
		Participants: []string{
			token.ModuleName, ModuleName, config.ModuleName,
			e2eDBStandIn, e2eMounterStandIn, e2eAccountsStandIn, e2eServiceAccountsStandIn, e2eSessionsStandIn,
			e2ePasswordsStandIn, e2eThrottleStandIn, e2eResolverStandIn,
		},
		Action: func(ctx context.Context, reg *core.Registry) error {
			return action(ctx, reg, assembly)
		},
	})
	if err != nil {
		t.Fatalf("driving the token and workload assembly: %v", err)
	}
}

func postExchangeForm(m *mounttest.Mounter, values url.Values) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, m.BaseIn("")+"/token", strings.NewReader(values.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return m.Do(req)
}

func (a *e2eAssembly) exchangeForm(t *testing.T) url.Values {
	t.Helper()
	return url.Values{
		"grant_type":         {grant.TokenExchange},
		"subject_token":      {mustSign(t, a.issuer, a.issuer.claims(), "rsa")},
		"subject_token_type": {subjectTokenTypeJWT},
	}
}

// TestTheIssuedTokenVerifiesThroughTheTokenModule checks the exchange over the
// real token endpoint and its access token against the real verifying backend.
func TestTheIssuedTokenVerifiesThroughTheTokenModule(t *testing.T) {
	driveE2E(t, true, func(ctx context.Context, reg *core.Registry, a *e2eAssembly) error {
		rec := postExchangeForm(a.mounter, a.exchangeForm(t))
		if rec.Code != http.StatusOK {
			t.Fatalf("POST /token answered %d: %s", rec.Code, rec.Body.String())
		}
		var reply struct {
			AccessToken string `json:"access_token"`
			TokenType   string `json:"token_type"`
			IssuedType  string `json:"issued_token_type"`
			Refresh     string `json:"refresh_token"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil {
			t.Fatalf("the reply is not a token response: %v\n%s", err, rec.Body.String())
		}
		if reply.AccessToken == "" || reply.TokenType != "Bearer" {
			t.Errorf("the reply is %+v, want a bearer access token", reply)
		}
		if reply.IssuedType != issuedAccessTokenType {
			t.Errorf("issued_token_type = %q, want %q", reply.IssuedType, issuedAccessTokenType)
		}
		if reply.Refresh != "" {
			t.Errorf("the exchange answered a refresh token %q", reply.Refresh)
		}

		verifier, err := core.Resolve[authn.Verifier](reg)
		if err != nil {
			return err
		}
		v := verifier.Verify(ctx, authn.Credential{Scheme: "bearer", Value: reply.AccessToken})
		if verdict.OutcomeOf(v) != verdict.Authenticated {
			t.Fatalf("the issued token did not verify: %v", verdict.CauseOf(v))
		}
		p := verdict.PrincipalOf(v)
		if p.Account != e2eAccount {
			t.Errorf("the identity's account is %q, want %q", p.Account, e2eAccount)
		}
		if !slices.Equal(p.Methods, []authn.Method{authn.MethodWorkload}) {
			t.Errorf("the identity's methods are %q, want the workload method alone", p.Methods)
		}
		if p.BoundTenant != "tenant-1" {
			t.Errorf("the identity's bound tenant is %q, want the service account's owning tenant", p.BoundTenant)
		}
		if got := p.Attributes[authn.ReservedPrefixWorkload+"job"]; got != "42" {
			t.Errorf("the identity carries %q=%q, want the session's prefixed attribute",
				authn.ReservedPrefixWorkload+"job", got)
		}
		if got := p.Attributes["tier"]; got != "service" {
			t.Errorf("the identity carries tier=%q, want the account's attribute", got)
		}
		if len(a.sessions.created) != 1 {
			t.Fatalf("the exchange created %d sessions, want one", len(a.sessions.created))
		}
		if a.sessions.created[0].BoundTenant != "tenant-1" {
			t.Errorf("the session's bound tenant is %q, want the service account's owning tenant", a.sessions.created[0].BoundTenant)
		}
		return nil
	})
}

// TestAnEmptyIssuerListAnswersUnsupportedGrantType checks that a disabled module
// leaves the token exchange unregistered and the token endpoint says so.
func TestAnEmptyIssuerListAnswersUnsupportedGrantType(t *testing.T) {
	driveE2E(t, false, func(_ context.Context, _ *core.Registry, a *e2eAssembly) error {
		rec := postExchangeForm(a.mounter, a.exchangeForm(t))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("POST /token answered %d, want 400: %s", rec.Code, rec.Body.String())
		}
		var body struct {
			Error string `json:"error"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("the refusal is not JSON: %v\n%s", err, rec.Body.String())
		}
		if body.Error != "unsupported_grant_type" {
			t.Errorf("the error is %q, want unsupported_grant_type", body.Error)
		}
		return nil
	})
}

// applyE2EMigrations applies every SQLite migration a module declares.
func applyE2EMigrations(t *testing.T, handle *gorm.DB, modules ...core.Module) {
	t.Helper()
	for _, module := range modules {
		for _, resource := range module.Resources {
			declared, ok := resource.(db.Migrations)
			if !ok {
				continue
			}
			files, err := fs.Glob(declared.FS, "sqlite/*.sql")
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
