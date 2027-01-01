package manager

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/credential/internal/oauthtest"
)

// TestBeginCodeFlow checks that a code flow hands out an address carrying the
// state, an S256 challenge, the redirect address, the client and the scopes,
// keeps only the state's digest, an encrypted verifier and no address, and
// expires after the session lifetime.
func TestBeginCodeFlow(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newAuthFixture(t, e, oauthtest.Options{}, nil)
		before := f.dbNow(t)
		s, err := f.tm.m.Begin(f.ctx, authRequest(credential.FlowCode, "alice"))
		after := f.dbNow(t)
		if err != nil {
			t.Fatalf("Begin: %v", err)
		}
		if s.State == "" || s.URL == "" || s.Status != credential.AuthPending || s.Flow != credential.FlowCode ||
			s.Owner.User != "alice" || s.UserCode != "" || s.Interval != 0 {
			t.Fatalf("Begin = %+v, want a pending code session of alice with a state and an address", s)
		}
		address, err := url.Parse(s.URL)
		if err != nil {
			t.Fatalf("parsing the address: %v", err)
		}
		q := address.Query()
		for key, want := range map[string]string{
			"response_type":         "code",
			"state":                 s.State,
			"code_challenge_method": "S256",
			"redirect_uri":          authTestRedirect,
			"client_id":             oauthtest.ClientID,
			"scope":                 "read",
		} {
			if got := q.Get(key); got != want {
				t.Errorf("the address carries %s=%q, want %q", key, got, want)
			}
		}
		f.fake.ConsentURL(s.URL, "octocat")

		row := f.session(t, s.ID)
		if row.StateDigest == nil || *row.StateDigest != authStateDigest(s.State) {
			t.Errorf("state_digest = %v, want the digest of the state", row.StateDigest)
		}
		challenge := sha256.Sum256([]byte(row.Verifier))
		if row.Verifier == "" || base64.RawURLEncoding.EncodeToString(challenge[:]) != q.Get("code_challenge") {
			t.Error("the stored verifier does not answer the address's challenge")
		}
		if stored := f.stored(t, "verifier", s.ID); stored == "" || strings.Contains(stored, row.Verifier) {
			t.Error("the verifier column holds the verifier in the clear")
		}
		for _, column := range []string{"state_digest", "verifier", "verification_url", "scopes", "name", "description"} {
			if stored := f.stored(t, column, s.ID); strings.Contains(stored, s.State) || strings.Contains(stored, s.URL) {
				t.Errorf("column %s holds the state or the address", column)
			}
		}
		if row.VerificationURL != "" || row.DeviceCode != "" || row.UserCode != "" {
			t.Errorf("a code session stores device columns: %+v", row)
		}
		ttl := f.tm.tunables.AuthSessionTTL.Milliseconds()
		if row.ExpiresAt < before+ttl || row.ExpiresAt > after+ttl {
			t.Errorf("expires_at = %d, want the session lifetime after [%d, %d]", row.ExpiresAt, before, after)
		}
		if !s.ExpiresAt.Equal(time.UnixMilli(row.ExpiresAt)) {
			t.Errorf("ExpiresAt = %v, want the row's %d", s.ExpiresAt, row.ExpiresAt)
		}

		read, err := f.tm.m.Session(f.ctx, s.ID)
		if err != nil {
			t.Fatalf("Session: %v", err)
		}
		if read.State != "" || read.URL != "" {
			t.Errorf("Session hands out state %q and address %q, want both empty", read.State, read.URL)
		}

		r := authRequest(credential.FlowCode, "alice")
		r.Scopes = []string{"repo", "user"}
		other, err := f.tm.m.Begin(f.ctx, r)
		if err != nil {
			t.Fatalf("Begin with scopes: %v", err)
		}
		otherURL, err := url.Parse(other.URL)
		if err != nil {
			t.Fatalf("parsing the address: %v", err)
		}
		if got := otherURL.Query().Get("scope"); got != "repo user" {
			t.Errorf("the address carries scope=%q, want the requested scopes", got)
		}
		if other.State == s.State {
			t.Error("two sessions share a state")
		}
	})
}

// TestBeginDeviceFlow checks that a device flow hands out the user code, the
// verification address and the interval, stores the device and user codes
// encrypted, expires at the earlier of the session lifetime and the code's,
// and that a failed device request leaves no session and repeats nothing the
// provider answered.
func TestBeginDeviceFlow(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newAuthFixture(t, e, oauthtest.Options{}, func(fake *oauthtest.Provider) []provider {
			wrong := authProviderOf(t, "wrong-client", fake, true)
			wrong.clientID = "someone-else"
			return []provider{wrong}
		})
		before := f.dbNow(t)
		s, err := f.tm.m.Begin(f.ctx, authRequest(credential.FlowDevice, ""))
		after := f.dbNow(t)
		if err != nil {
			t.Fatalf("Begin: %v", err)
		}
		if s.UserCode == "" || !strings.HasSuffix(s.VerificationURL, "/activate") || s.Interval != 5*time.Second ||
			s.State != "" || s.URL != "" || s.Flow != credential.FlowDevice {
			t.Fatalf("Begin = %+v, want a device session with a user code, a verification address and 5s", s)
		}
		if got := f.fake.Calls("/device"); got != 1 {
			t.Errorf("the device endpoint received %d requests, want 1", got)
		}
		row := f.session(t, s.ID)
		if row.DeviceCode == "" || row.UserCode != s.UserCode || row.StateDigest != nil || row.Verifier != "" {
			t.Errorf("the session row = %+v, want the codes and no state or verifier", row)
		}
		for column, secret := range map[string]string{"device_code": row.DeviceCode, "user_code": s.UserCode} {
			if stored := f.stored(t, column, s.ID); stored == "" || strings.Contains(stored, secret) {
				t.Errorf("column %s holds its code in the clear", column)
			}
		}
		ttl := f.tm.tunables.AuthSessionTTL.Milliseconds()
		if row.ExpiresAt < before+ttl || row.ExpiresAt > after+ttl {
			t.Errorf("expires_at = %d, want the session lifetime after [%d, %d]", row.ExpiresAt, before, after)
		}

		f.tm.tunables.AuthSessionTTL = time.Hour
		before = f.dbNow(t)
		longer, err := f.tm.m.Begin(f.ctx, authRequest(credential.FlowDevice, ""))
		after = f.dbNow(t)
		if err != nil {
			t.Fatalf("Begin with a long session lifetime: %v", err)
		}
		lifetime := (10 * time.Minute).Milliseconds()
		slack := coretest.Scale(30 * time.Second).Milliseconds()
		if at := f.session(t, longer.ID).ExpiresAt; at < before+lifetime-slack || at > after+lifetime {
			t.Errorf("expires_at = %d, want the device code's lifetime after [%d, %d]", at, before, after)
		}

		r := authRequest(credential.FlowDevice, "")
		r.Provider = "wrong-client"
		_, err = f.tm.m.Begin(f.ctx, r)
		if !errors.Is(err, credential.ErrUpstream) {
			t.Errorf("Begin with a refused client = %v, want ErrUpstream", err)
		}
		if err != nil && strings.Contains(err.Error(), oauthtest.BodyMarker) {
			t.Errorf("the error repeats the provider's answer: %v", err)
		}
		if got := len(f.sessions(t)); got != 2 {
			t.Errorf("%d sessions are stored, want the 2 that began", got)
		}
	})
}

// TestBeginBoundsTheDeviceRequest checks that a device endpoint that does not
// answer holds Begin no longer than renew-timeout, or than the caller's
// context, and that Begin then stores no session.
func TestBeginBoundsTheDeviceRequest(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		setup := func(t *testing.T) (f *authFixture, arrived <-chan struct{}, begin func(ctx context.Context, bound time.Duration) error) {
			t.Helper()
			reached := make(chan struct{}, 1)
			release := make(chan struct{})
			stalled := httptest.NewTLSServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				select {
				case reached <- struct{}{}:
				default:
				}
				select {
				case <-r.Context().Done():
				case <-release:
				}
			}))
			t.Cleanup(stalled.Close)
			unblock := sync.OnceFunc(func() { close(release) })
			t.Cleanup(unblock)
			f = newAuthFixture(t, e, oauthtest.Options{}, func(*oauthtest.Provider) []provider {
				return []provider{{
					name:         "stalled",
					tokenURL:     providerMustURL(t, stalled.URL+"/token"),
					deviceURL:    providerMustURL(t, stalled.URL+"/device"),
					clientID:     oauthtest.ClientID,
					clientSecret: oauthtest.ClientSecret,
					allowPrivate: true,
				}}
			}, withTrusted(stalled.Certificate()))
			r := authRequest(credential.FlowDevice, "alice")
			r.Provider = "stalled"
			begin = func(ctx context.Context, bound time.Duration) error {
				t.Helper()
				done := make(chan error, 1)
				go func() {
					_, err := f.tm.m.Begin(ctx, r)
					done <- err
				}()
				select {
				case err := <-done:
					return err
				case <-time.After(bound):
					unblock()
					<-done
					t.Fatalf("Begin did not return within %v", bound)
					return nil
				}
			}
			return f, reached, begin
		}

		t.Run("renew-timeout", func(t *testing.T) {
			f, _, begin := setup(t)
			f.tm.tunables.RenewTimeout = coretest.Scale(200 * time.Millisecond)
			err := begin(f.ctx, f.tm.tunables.RenewTimeout+coretest.Scale(5*time.Second))
			if !errors.Is(err, credential.ErrUpstream) {
				t.Errorf("Begin against a device endpoint that does not answer = %v, want ErrUpstream", err)
			}
			if got := len(f.sessions(t)); got != 0 {
				t.Errorf("%d sessions are stored, want none", got)
			}
		})
		t.Run("context", func(t *testing.T) {
			f, arrived, begin := setup(t)
			f.tm.tunables.RenewTimeout = time.Hour
			ctx, cancel := context.WithCancel(f.ctx)
			defer cancel()
			go func() {
				select {
				case <-arrived:
				case <-ctx.Done():
				}
				cancel()
			}()
			err := begin(ctx, coretest.Scale(5*time.Second))
			if !errors.Is(err, context.Canceled) {
				t.Errorf("Begin whose context ends during the device request = %v, want context.Canceled", err)
			}
			if got := len(f.sessions(t)); got != 0 {
				t.Errorf("%d sessions are stored, want none", got)
			}
		})
	})
}

// TestBeginRejectsInvalidRequests checks that a request naming an undeclared
// provider, an unknown flow, a device flow the provider cannot serve or an
// empty name answers ErrInvalidSpec, that a context without a tenant answers
// ErrNotFound, and that none of them stores a session or asks the provider.
func TestBeginRejectsInvalidRequests(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newAuthFixture(t, e, oauthtest.Options{}, func(fake *oauthtest.Provider) []provider {
			noDevice := authProviderOf(t, "no-device", fake, true)
			noDevice.deviceURL = nil
			return []provider{noDevice}
		})
		cases := []struct {
			name   string
			change func(r *credential.AuthRequest)
		}{
			{"undeclared provider", func(r *credential.AuthRequest) { r.Provider = "gitlab" }},
			{"unknown flow", func(r *credential.AuthRequest) { r.Flow = "implicit" }},
			{"empty flow", func(r *credential.AuthRequest) { r.Flow = "" }},
			{"device flow without a device address", func(r *credential.AuthRequest) {
				r.Flow = credential.FlowDevice
				r.Provider = "no-device"
			}},
			{"empty name", func(r *credential.AuthRequest) { r.Name = "" }},
		}
		for _, c := range cases {
			r := authRequest(credential.FlowCode, "alice")
			c.change(&r)
			if _, err := f.tm.m.Begin(f.ctx, r); !errors.Is(err, credential.ErrInvalidSpec) {
				t.Errorf("%s: Begin = %v, want ErrInvalidSpec", c.name, err)
			}
		}
		if _, err := f.tm.m.Begin(t.Context(), authRequest(credential.FlowCode, "alice")); !errors.Is(err, credential.ErrNotFound) {
			t.Errorf("Begin without a tenant = %v, want ErrNotFound", err)
		}
		if got := len(f.sessions(t)); got != 0 {
			t.Errorf("%d sessions are stored, want none", got)
		}
		if got := f.providerCalls(); got != 0 {
			t.Errorf("the provider received %d requests, want none", got)
		}
	})
}

// TestBeginRefusesDisallowedAddresses checks that a provider whose addresses
// lead to loopback answers ErrAddressNotAllowed unless it allows private
// addresses, and that a cloud metadata address is refused even then, without
// a session or a request.
func TestBeginRefusesDisallowedAddresses(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newAuthFixture(t, e, oauthtest.Options{}, func(fake *oauthtest.Provider) []provider {
			closed := authProviderOf(t, "closed", fake, false)
			metadata := authProviderOf(t, "metadata", fake, true)
			metadata.userinfoURL = providerMustURL(t, "https://100.100.100.200/userinfo")
			return []provider{closed, metadata}
		})
		for _, name := range []string{"closed", "metadata"} {
			for _, flow := range []credential.Flow{credential.FlowCode, credential.FlowDevice} {
				r := authRequest(flow, "alice")
				r.Provider = name
				if _, err := f.tm.m.Begin(f.ctx, r); !errors.Is(err, credential.ErrAddressNotAllowed) {
					t.Errorf("%s, %s flow: Begin = %v, want ErrAddressNotAllowed", name, flow, err)
				}
			}
		}
		if got := len(f.sessions(t)); got != 0 {
			t.Errorf("%d sessions are stored, want none", got)
		}
		if got := f.providerCalls(); got != 0 {
			t.Errorf("the provider received %d requests, want none", got)
		}
		for _, flow := range []credential.Flow{credential.FlowCode, credential.FlowDevice} {
			if _, err := f.tm.m.Begin(f.ctx, authRequest(flow, "alice")); err != nil {
				t.Errorf("the provider that allows private addresses, %s flow: Begin = %v", flow, err)
			}
		}
	})
}

// TestBeginQuota checks the credential limits of a new authorization: the
// tenant's and a user's are each refused at the limit without touching
// another user or tenant, zero is no limit, a deleted credential frees its
// place and a reauthorization is not counted.
func TestBeginQuota(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newAuthFixture(t, e, oauthtest.Options{}, nil)
		f.tm.tunables.TenantMaxCredentials = 2
		f.tm.tunables.UserMaxCredentials = 1
		f.seedCredential(t, authTestTenant, "c-t1", "", kindOAuth, authTestProvider)
		f.seedCredential(t, authTestTenant, "c-t2", "", kindOAuth, authTestProvider)
		f.seedCredential(t, authTestTenant, "c-alice", "alice", kindOAuth, authTestProvider)
		other := f.tm.enter(t, "t-other")

		if _, err := f.tm.m.Begin(f.ctx, authRequest(credential.FlowCode, "")); !errors.Is(err, credential.ErrQuotaExceeded) {
			t.Errorf("the tenant at its limit: Begin = %v, want ErrQuotaExceeded", err)
		}
		if _, err := f.tm.m.Begin(f.ctx, authRequest(credential.FlowCode, "alice")); !errors.Is(err, credential.ErrQuotaExceeded) {
			t.Errorf("alice at her limit: Begin = %v, want ErrQuotaExceeded", err)
		}
		if got := len(f.sessions(t)); got != 0 {
			t.Fatalf("%d sessions are stored after the refusals, want none", got)
		}
		if !slices.Contains(f.tm.tunables.tenants.all(), authTestTenant) {
			t.Errorf("the tenant limit was asked for %v, want %s among them", f.tm.tunables.tenants.all(), authTestTenant)
		}
		for name, begin := range map[string]func() error{
			"bob": func() error {
				_, err := f.tm.m.Begin(f.ctx, authRequest(credential.FlowCode, "bob"))
				return err
			},
			"another tenant": func() error {
				_, err := f.tm.m.Begin(other, authRequest(credential.FlowCode, ""))
				return err
			},
			"alice in another tenant": func() error {
				_, err := f.tm.m.Begin(other, authRequest(credential.FlowCode, "alice"))
				return err
			},
			"alice reauthorizing": func() error {
				r := authRequest(credential.FlowCode, "alice")
				r.Credential = "c-alice"
				_, err := f.tm.m.Begin(f.ctx, r)
				return err
			},
		} {
			if err := begin(); err != nil {
				t.Errorf("%s: Begin = %v, want success", name, err)
			}
		}

		f.exec(t, "DELETE FROM "+credentialsTable+" WHERE id = ?", "c-t2")
		if _, err := f.tm.m.Begin(f.ctx, authRequest(credential.FlowCode, "")); err != nil {
			t.Errorf("the tenant below its limit after a deletion: Begin = %v", err)
		}
		f.tm.tunables.TenantMaxCredentials = 0
		f.tm.tunables.UserMaxCredentials = 0
		for _, user := range []string{"", "alice"} {
			if _, err := f.tm.m.Begin(f.ctx, authRequest(credential.FlowCode, user)); err != nil {
				t.Errorf("owner %q with no limit: Begin = %v", user, err)
			}
		}
	})
}

// TestBeginReauthorizationChecks checks that reauthorizing a credential that
// is missing, in another tenant, owned by someone else, of another provider,
// not of the oauth kind or being deleted answers ErrNotFound without a
// session, and that a matching one starts a session that names it.
func TestBeginReauthorizationChecks(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newAuthFixture(t, e, oauthtest.Options{}, func(fake *oauthtest.Provider) []provider {
			return []provider{authProviderOf(t, "other", fake, true)}
		})
		f.seedCredential(t, authTestTenant, "c-own", "alice", kindOAuth, authTestProvider)
		f.seedCredential(t, authTestTenant, "c-bob", "bob", kindOAuth, authTestProvider)
		f.seedCredential(t, authTestTenant, "c-tenant", "", kindOAuth, authTestProvider)
		f.seedCredential(t, authTestTenant, "c-other", "alice", kindOAuth, "other")
		f.seedCredential(t, authTestTenant, "c-static", "alice", "static", authTestProvider)
		f.seedCredential(t, authTestTenant, "c-deleting", "alice", kindOAuth, authTestProvider)
		f.exec(t, "UPDATE "+credentialsTable+" SET deleting = ? WHERE id = ?", true, "c-deleting")
		f.tm.enter(t, "t-other")
		f.seedCredential(t, "t-other", "c-elsewhere", "alice", kindOAuth, authTestProvider)

		for _, id := range []string{"c-none", "c-elsewhere", "c-bob", "c-tenant", "c-other", "c-static", "c-deleting"} {
			for _, flow := range []credential.Flow{credential.FlowCode, credential.FlowDevice} {
				r := authRequest(flow, "alice")
				r.Credential = id
				if _, err := f.tm.m.Begin(f.ctx, r); !errors.Is(err, credential.ErrNotFound) {
					t.Errorf("%s, %s flow: Begin = %v, want ErrNotFound", id, flow, err)
				}
			}
		}
		if got := len(f.sessions(t)); got != 0 {
			t.Errorf("%d sessions are stored after the refusals, want none", got)
		}
		if got := f.fake.Calls("/device"); got != 0 {
			t.Errorf("the device endpoint received %d requests, want none", got)
		}

		r := authRequest(credential.FlowCode, "alice")
		r.Credential = "c-own"
		s, err := f.tm.m.Begin(f.ctx, r)
		if err != nil {
			t.Fatalf("reauthorizing alice's own credential: %v", err)
		}
		if got := f.session(t, s.ID).TargetCredential; got != "c-own" {
			t.Errorf("target_credential = %q, want c-own", got)
		}
	})
}

// TestBeginNewIDConflict checks that a NewID naming a credential, a reclaimed
// credential or one a use points at answers ErrIDTaken (also an ErrInvalidSpec) without a session,
// and that a free one is kept on the session.
func TestBeginNewIDConflict(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newAuthFixture(t, e, oauthtest.Options{}, nil)
		f.seedCredential(t, authTestTenant, "c-taken", "alice", "static", "")
		database := f.tm.database.session(t)
		if err := database.Create(&reclaimRow{TenantID: authTestTenant, CredentialID: "c-reclaimed", RecordedAt: tablesNow}).Error; err != nil {
			t.Fatalf("seeding the reclaim row: %v", err)
		}
		if err := database.Create(&holderRow{TenantID: authTestTenant, Kind: "sandbox", ID: "sbx-1"}).Error; err != nil {
			t.Fatalf("seeding the holder row: %v", err)
		}
		use := useRow{TenantID: authTestTenant, HolderKind: "sandbox", HolderID: "sbx-1", Alias: "git", CredentialID: "c-used", Version: 1}
		if err := database.Create(&use).Error; err != nil {
			t.Fatalf("seeding the use row: %v", err)
		}
		other := f.tm.enter(t, "t-other")

		for _, id := range []string{"c-taken", "c-reclaimed", "c-used"} {
			r := authRequest(credential.FlowCode, "alice")
			r.NewID = id
			_, err := f.tm.m.Begin(f.ctx, r)
			if !errors.Is(err, credential.ErrIDTaken) || !errors.Is(err, credential.ErrInvalidSpec) {
				t.Errorf("NewID %s: Begin = %v, want ErrIDTaken and ErrInvalidSpec", id, err)
			}
		}
		if got := len(f.sessions(t)); got != 0 {
			t.Errorf("%d sessions are stored after the refusals, want none", got)
		}
		for where, id := range map[string]string{"this tenant": "c-free", "another tenant": "c-taken"} {
			r := authRequest(credential.FlowCode, "alice")
			r.NewID = id
			in := f.ctx
			if where == "another tenant" {
				in = other
			}
			s, err := f.tm.m.Begin(in, r)
			if err != nil {
				t.Errorf("NewID %s in %s: Begin = %v", id, where, err)
				continue
			}
			if got := f.session(t, s.ID).NewID; got != id {
				t.Errorf("new_id = %q, want %q", got, id)
			}
		}
	})
}

// TestSessionReadsWithoutTheProvider checks that Session reads a session
// without asking the provider, shows the credential of a completed session
// and the reason of a failed one, and answers ErrNotFound for a session that
// has expired, does not exist or belongs to another tenant.
func TestSessionReadsWithoutTheProvider(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newAuthFixture(t, e, oauthtest.Options{}, nil)
		begun, err := f.tm.m.Begin(f.ctx, authRequest(credential.FlowDevice, "alice"))
		if err != nil {
			t.Fatalf("Begin: %v", err)
		}
		calls := f.providerCalls()
		got, err := f.tm.m.Session(f.ctx, begun.ID)
		if err != nil {
			t.Fatalf("Session: %v", err)
		}
		if got != begun {
			t.Errorf("Session = %+v, want what Begin returned, %+v", got, begun)
		}
		if f.providerCalls() != calls {
			t.Errorf("Session asked the provider: %d requests, want %d", f.providerCalls(), calls)
		}

		f.exec(t, "UPDATE "+authSessionsTable+" SET status = ?, credential_id = ? WHERE id = ?",
			string(credential.AuthCompleted), "c-new", begun.ID)
		if got, err = f.tm.m.Session(f.ctx, begun.ID); err != nil || got.Status != credential.AuthCompleted || got.Credential != "c-new" {
			t.Errorf("a completed session: Session = %+v, %v; want completed with c-new", got, err)
		}
		f.exec(t, "UPDATE "+authSessionsTable+" SET status = ?, credential_id = '', reason = ? WHERE id = ?",
			string(credential.AuthFailed), "denied", begun.ID)
		if got, err = f.tm.m.Session(f.ctx, begun.ID); err != nil || got.Status != credential.AuthFailed || got.Reason != "denied" {
			t.Errorf("a failed session: Session = %+v, %v; want failed for denied", got, err)
		}

		if _, err = f.tm.m.Session(f.tm.enter(t, "t-other"), begun.ID); !errors.Is(err, credential.ErrNotFound) {
			t.Errorf("Session from another tenant = %v, want ErrNotFound", err)
		}
		if _, err = f.tm.m.Session(t.Context(), begun.ID); !errors.Is(err, credential.ErrNotFound) {
			t.Errorf("Session without a tenant = %v, want ErrNotFound", err)
		}
		if _, err = f.tm.m.Session(f.ctx, "no-such-session"); !errors.Is(err, credential.ErrNotFound) {
			t.Errorf("Session of a missing session = %v, want ErrNotFound", err)
		}
		f.exec(t, "UPDATE "+authSessionsTable+" SET expires_at = NOW - 1 WHERE id = ?", begun.ID)
		if _, err = f.tm.m.Session(f.ctx, begun.ID); !errors.Is(err, credential.ErrNotFound) {
			t.Errorf("Session of an expired session = %v, want ErrNotFound", err)
		}
		if f.providerCalls() != calls {
			t.Errorf("Session asked the provider: %d requests, want %d", f.providerCalls(), calls)
		}
	})
}

// TestCancelPendingSession checks that Cancel deletes an unfinished session
// whose claim is absent or expired, answers ErrPending for a claimed one and
// keeps it, leaves a completed or failed one as it is, and answers
// ErrNotFound for a session that is missing, expired or in another tenant.
func TestCancelPendingSession(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newAuthFixture(t, e, oauthtest.Options{}, nil)
		begin := func() string {
			t.Helper()
			s, err := f.tm.m.Begin(f.ctx, authRequest(credential.FlowCode, "alice"))
			if err != nil {
				t.Fatalf("Begin: %v", err)
			}
			return s.ID
		}
		exists := func(id string) bool {
			t.Helper()
			return slices.ContainsFunc(f.sessions(t), func(r authSessionRow) bool { return r.ID == id })
		}

		pending := begin()
		if err := f.tm.m.Cancel(f.ctx, pending); err != nil {
			t.Errorf("Cancel of a pending session = %v, want nil", err)
		}
		if exists(pending) {
			t.Error("the cancelled session is still stored")
		}
		if _, err := f.tm.m.Session(f.ctx, pending); !errors.Is(err, credential.ErrNotFound) {
			t.Errorf("Session after Cancel = %v, want ErrNotFound", err)
		}
		if err := f.tm.m.Cancel(f.ctx, pending); !errors.Is(err, credential.ErrNotFound) {
			t.Errorf("a second Cancel = %v, want ErrNotFound", err)
		}

		claimed := begin()
		f.exec(t, "UPDATE "+authSessionsTable+" SET claim_holder = ?, claim_until = NOW + 60000 WHERE id = ?", "other-call", claimed)
		if err := f.tm.m.Cancel(f.ctx, claimed); !errors.Is(err, credential.ErrPending) {
			t.Errorf("Cancel of a claimed session = %v, want ErrPending", err)
		}
		if !exists(claimed) || f.session(t, claimed).Status != string(credential.AuthPending) {
			t.Error("the claimed session was changed by Cancel")
		}
		f.exec(t, "UPDATE "+authSessionsTable+" SET claim_until = NOW - 1 WHERE id = ?", claimed)
		if err := f.tm.m.Cancel(f.ctx, claimed); err != nil || exists(claimed) {
			t.Errorf("Cancel of a session whose claim expired = %v, still stored %v; want nil and deleted", err, exists(claimed))
		}

		for status, reason := range map[credential.AuthStatus]string{credential.AuthCompleted: "", credential.AuthFailed: "rejected"} {
			id := begin()
			f.exec(t, "UPDATE "+authSessionsTable+" SET status = ?, reason = ? WHERE id = ?", string(status), reason, id)
			before := f.session(t, id)
			if err := f.tm.m.Cancel(f.ctx, id); err != nil {
				t.Errorf("Cancel of a %s session = %v, want nil", status, err)
			}
			if !exists(id) || !reflect.DeepEqual(f.session(t, id), before) {
				t.Errorf("Cancel changed the %s session", status)
			}
		}

		elsewhere := begin()
		if err := f.tm.m.Cancel(f.tm.enter(t, "t-other"), elsewhere); !errors.Is(err, credential.ErrNotFound) || !exists(elsewhere) {
			t.Errorf("Cancel from another tenant = %v, want ErrNotFound and the session kept", err)
		}
		if err := f.tm.m.Cancel(t.Context(), elsewhere); !errors.Is(err, credential.ErrNotFound) {
			t.Errorf("Cancel without a tenant = %v, want ErrNotFound", err)
		}
		if err := f.tm.m.Cancel(f.ctx, "no-such-session"); !errors.Is(err, credential.ErrNotFound) {
			t.Errorf("Cancel of a missing session = %v, want ErrNotFound", err)
		}
		f.exec(t, "UPDATE "+authSessionsTable+" SET expires_at = NOW - 1 WHERE id = ?", elsewhere)
		if err := f.tm.m.Cancel(f.ctx, elsewhere); !errors.Is(err, credential.ErrNotFound) {
			t.Errorf("Cancel of an expired session = %v, want ErrNotFound", err)
		}
	})
}

// TestProvidersAreSorted checks that Providers lists the configured provider
// names in alphabetical order, an empty non-nil slice without any, and
// answers ErrNotFound without a tenant.
func TestProvidersAreSorted(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		configured := newTestManager(t, e, withConfig(config{providers: map[string]provider{
			"zeta": {name: "zeta"}, "alpha": {name: "alpha"}, "mid": {name: "mid"},
		}}))
		names, err := configured.m.Providers(configured.enter(t, authTestTenant))
		if err != nil || !slices.Equal(names, []string{"alpha", "mid", "zeta"}) {
			t.Errorf("Providers = %v, %v; want [alpha mid zeta]", names, err)
		}
		if _, err = configured.m.Providers(t.Context()); !errors.Is(err, credential.ErrNotFound) {
			t.Errorf("Providers without a tenant = %v, want ErrNotFound", err)
		}

		bare := newTestManager(t, e)
		names, err = bare.m.Providers(bare.enter(t, authTestTenant))
		if err != nil || names == nil || len(names) != 0 {
			t.Errorf("Providers without providers = %#v, %v; want an empty non-nil slice", names, err)
		}
	})
}
