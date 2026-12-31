package manager

import (
	"context"
	"crypto/x509"
	"strings"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/credential/internal/oauthtest"
	"github.com/vislake/speed/pkg/tenant"
)

const (
	authTestTenant   = "t-auth"
	authTestProvider = "fake"
	authTestRedirect = "https://app.example.test/callback"
)

// authFixture is a test manager whose configuration points at a fake
// provider, with a context in authTestTenant.
type authFixture struct {
	tm   *testManager
	fake *oauthtest.Provider
	ctx  context.Context
}

// authProviderOf returns a provider entry named name that points at fake with
// the fake's client credentials, scope "read" and authTestRedirect.
func authProviderOf(t *testing.T, name string, fake *oauthtest.Provider, allowPrivate bool) provider {
	t.Helper()
	e := fake.Endpoints()
	p := provider{
		name:         name,
		authURL:      providerMustURL(t, e.AuthURL),
		tokenURL:     providerMustURL(t, e.TokenURL),
		deviceURL:    providerMustURL(t, e.DeviceURL),
		userinfoURL:  providerMustURL(t, e.UserinfoURL),
		clientID:     oauthtest.ClientID,
		clientSecret: oauthtest.ClientSecret,
		redirectURL:  providerMustURL(t, authTestRedirect),
		scopes:       []string{"read"},
		allowPrivate: allowPrivate,
	}
	if e.RevokeURL != "" {
		p.revokeURL = providerMustURL(t, e.RevokeURL)
	}
	return p
}

// newAuthFixture starts a fake provider with o and builds a test manager on e
// whose configuration holds authTestProvider, which points at the fake and
// allows private addresses, and the extra providers, and trusts the fake's
// authority. extra builds those from the fake; it may be nil. renew-timeout,
// which also bounds how long a call waits for another call's claim, is ten
// seconds through coretest.Scale.
func newAuthFixture(t *testing.T, e engine, o oauthtest.Options,
	extra func(fake *oauthtest.Provider) []provider, opts ...testOption,
) *authFixture {
	t.Helper()
	_, ca, err := oauthtest.WriteCA(t.TempDir())
	if err != nil {
		t.Fatalf("writing the test authority: %v", err)
	}
	fake := oauthtest.New(t, ca, o)
	providers := map[string]provider{authTestProvider: authProviderOf(t, authTestProvider, fake, true)}
	if extra != nil {
		for _, p := range extra(fake) {
			providers[p.name] = p
		}
	}
	cfg := config{providers: providers, rootCAs: ca.Pool()}
	tm := newTestManager(t, e, append([]testOption{withConfig(cfg)}, opts...)...)
	tm.tunables.RenewTimeout = coretest.Scale(10 * time.Second)
	return &authFixture{tm: tm, fake: fake, ctx: tm.enter(t, authTestTenant)}
}

// withTrusted adds certs to the root pool of the configuration an earlier
// withConfig set, for a provider an httptest TLS server plays.
func withTrusted(certs ...*x509.Certificate) testOption {
	return func(s *testManagerSetup) {
		pool := x509.NewCertPool()
		if s.cfg.rootCAs != nil {
			pool = s.cfg.rootCAs.Clone()
		}
		for _, c := range certs {
			pool.AddCert(c)
		}
		s.cfg.rootCAs = pool
	}
}

// authRequest returns a request for a new credential named "login" of
// authTestProvider owned by user ("" for the tenant).
func authRequest(flow credential.Flow, user string) credential.AuthRequest {
	return credential.AuthRequest{
		Provider:  authTestProvider,
		Flow:      flow,
		Name:      "login",
		CreatedBy: "alice",
		Owner:     credential.Owner{User: user},
	}
}

// sessions returns every session row of every tenant.
func (f *authFixture) sessions(t *testing.T) []authSessionRow {
	t.Helper()
	var rows []authSessionRow
	if err := f.tm.database.session(t).Order("id").Find(&rows).Error; err != nil {
		t.Fatalf("reading the session rows: %v", err)
	}
	return rows
}

// session returns the session row id of any tenant.
func (f *authFixture) session(t *testing.T, id string) authSessionRow {
	t.Helper()
	var row authSessionRow
	if err := f.tm.database.session(t).Where("id = ?", id).Take(&row).Error; err != nil {
		t.Fatalf("reading session %s: %v", id, err)
	}
	return row
}

// stored returns a column of session id as the database holds it, before any
// decryption.
func (f *authFixture) stored(t *testing.T, column, id string) string {
	t.Helper()
	var text *string
	err := f.tm.database.session(t).Raw("SELECT "+column+" FROM "+authSessionsTable+" WHERE id = ?", id).
		Row().Scan(&text)
	if err != nil {
		t.Fatalf("reading column %s of session %s: %v", column, id, err)
	}
	if text == nil {
		return ""
	}
	return *text
}

// exec runs a raw statement across tenants; the database's current instant is
// written as NOW.
func (f *authFixture) exec(t *testing.T, statement string, args ...any) {
	t.Helper()
	statement = strings.ReplaceAll(statement, "NOW", f.tm.m.stmts.Now)
	if err := f.tm.database.session(t).Exec(statement, args...).Error; err != nil {
		t.Fatalf("running %q: %v", statement, err)
	}
}

// dbNow reads the database's current instant in epoch milliseconds.
func (f *authFixture) dbNow(t *testing.T) int64 {
	t.Helper()
	var now int64
	if err := f.tm.database.session(t).Raw("SELECT " + f.tm.m.stmts.Now).Row().Scan(&now); err != nil {
		t.Fatalf("reading the database clock: %v", err)
	}
	return now
}

// seedCredential writes a credential row of the kind and provider into the
// tenant and returns it.
func (f *authFixture) seedCredential(t *testing.T, tenantID, id, owner, kind, providerName string) credentialRow {
	t.Helper()
	row := tablesBareCredentialRow(tenant.ID(tenantID), id, owner, id)
	row.Kind = kind
	row.Provider = providerName
	if err := f.tm.database.session(t).Create(&row).Error; err != nil {
		t.Fatalf("seeding credential %s: %v", id, err)
	}
	return row
}

// providerCalls returns how many requests the fake received at each of its
// endpoints together.
func (f *authFixture) providerCalls() int {
	n := 0
	for _, path := range []string{"/authorize", "/token", "/device", "/revoke", "/userinfo"} {
		n += f.fake.Calls(path)
	}
	return n
}
