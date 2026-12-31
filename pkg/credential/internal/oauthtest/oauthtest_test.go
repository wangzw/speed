package oauthtest

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/oauth2"

	"github.com/vislake/speed/pkg/core/coretest"
)

const (
	testRedirect = "https://app.example/callback"
	testVerifier = "0123456789012345678901234567890123456789012"
)

type fixture struct {
	t      *testing.T
	p      *Provider
	client *http.Client
}

func trustingClient(t *testing.T, pool *x509.CertPool) *http.Client {
	t.Helper()
	transport := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}}
	t.Cleanup(transport.CloseIdleConnections)
	return &http.Client{Transport: transport, Timeout: coretest.Scale(10 * time.Second)}
}

func newFixture(t *testing.T, o Options) *fixture {
	t.Helper()
	_, ca, err := WriteCA(t.TempDir())
	if err != nil {
		t.Fatalf("WriteCA: %v", err)
	}
	return &fixture{t: t, p: New(t, ca, o), client: trustingClient(t, ca.Pool())}
}

func (f *fixture) do(req *http.Request) (int, map[string]any) {
	f.t.Helper()
	resp, err := f.client.Do(req)
	if err != nil {
		f.t.Fatalf("%s %s: %v", req.Method, req.URL.Path, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		f.t.Fatalf("reading the response: %v", err)
	}
	var body map[string]any
	if len(data) > 0 && json.Unmarshal(data, &body) != nil {
		body = map[string]any{"text": string(data)}
	}
	return resp.StatusCode, body
}

func (f *fixture) post(address string, form url.Values, basic bool) (int, map[string]any) {
	f.t.Helper()
	req, err := http.NewRequest(http.MethodPost, address, strings.NewReader(form.Encode()))
	if err != nil {
		f.t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if basic {
		req.SetBasicAuth(url.QueryEscape(ClientID), url.QueryEscape(ClientSecret))
	}
	return f.do(req)
}

func (f *fixture) token(form url.Values) (int, map[string]any) {
	f.t.Helper()
	return f.post(f.p.Endpoints().TokenURL, form, true)
}

func (f *fixture) userinfo(bearer string) (int, map[string]any) {
	f.t.Helper()
	req, err := http.NewRequest(http.MethodGet, f.p.Endpoints().UserinfoURL, nil)
	if err != nil {
		f.t.Fatal(err)
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	return f.do(req)
}

func (f *fixture) authURL(challenge string) string {
	q := url.Values{
		"response_type":         {"code"},
		"client_id":             {ClientID},
		"redirect_uri":          {testRedirect},
		"state":                 {"state-1"},
		"scope":                 {"read"},
		"code_challenge":        {challenge},
		"code_challenge_method": {"S256"},
	}
	return f.p.Endpoints().AuthURL + "?" + q.Encode()
}

func (f *fixture) redeem(code, verifier string) (int, map[string]any) {
	f.t.Helper()
	return f.token(url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {testRedirect},
		"code_verifier": {verifier},
	})
}

func (f *fixture) refresh(refreshToken string) (int, map[string]any) {
	f.t.Helper()
	return f.token(url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refreshToken}})
}

func (f *fixture) login(account string) (access, refresh string) {
	f.t.Helper()
	code := f.p.ConsentURL(f.authURL(challengeOf(testVerifier)), account)
	status, body := f.redeem(code, testVerifier)
	if status != http.StatusOK {
		f.t.Fatalf("redeeming a fresh code: status %d, body %v", status, body)
	}
	return str(body, "access_token"), str(body, "refresh_token")
}

func (f *fixture) startDevice() (deviceCode, userCode string, body map[string]any) {
	f.t.Helper()
	status, body := f.post(f.p.Endpoints().DeviceURL, url.Values{"client_id": {ClientID}}, false)
	if status != http.StatusOK {
		f.t.Fatalf("starting a device grant: status %d, body %v", status, body)
	}
	return str(body, "device_code"), str(body, "user_code"), body
}

func (f *fixture) pollDevice(deviceCode string) (int, map[string]any) {
	f.t.Helper()
	return f.token(url.Values{"grant_type": {deviceGrantType}, "device_code": {deviceCode}})
}

func challengeOf(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func str(body map[string]any, key string) string {
	s, _ := body[key].(string)
	return s
}

// TestWriteCAIsTrustedByTheServer checks that the certificate WriteCA writes
// and the pool the CA returns both make a client trust a provider, and that a
// client without them does not.
func TestWriteCAIsTrustedByTheServer(t *testing.T) {
	dir := t.TempDir()
	certFile, ca, err := WriteCA(dir)
	if err != nil {
		t.Fatalf("WriteCA: %v", err)
	}
	if filepath.Dir(certFile) != dir || !filepath.IsAbs(certFile) {
		t.Fatalf("the certificate file %q is not an absolute path under %q", certFile, dir)
	}
	pemBytes, err := os.ReadFile(certFile)
	if err != nil {
		t.Fatalf("reading the certificate file: %v", err)
	}
	fromFile := x509.NewCertPool()
	if !fromFile.AppendCertsFromPEM(pemBytes) {
		t.Fatal("the certificate file holds no PEM certificate")
	}
	if !fromFile.Equal(ca.Pool()) {
		t.Error("the certificate file and the CA's pool hold different certificates")
	}

	p := New(t, ca, Options{})
	for name, pool := range map[string]*x509.CertPool{"the file": fromFile, "the pool": ca.Pool()} {
		client := trustingClient(t, pool)
		resp, getErr := client.Get(p.Endpoints().UserinfoURL)
		if getErr != nil {
			t.Fatalf("a client trusting %s: %v", name, getErr)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("a client trusting %s: status %d, want 401", name, resp.StatusCode)
		}
	}

	// The empty pool makes the handshake fail, and net/http reports the failure
	// as a TLS handshake error in the test log. That line is expected.
	distrustful := trustingClient(t, x509.NewCertPool())
	_, err = distrustful.Get(p.Endpoints().UserinfoURL)
	if _, ok := errors.AsType[x509.UnknownAuthorityError](err); !ok {
		t.Errorf("a client without the CA: error %v, want an unknown authority error", err)
	}
}

// TestAuthorizationCodeChecksPKCEAndIsSingleUse checks that a code redeems only
// with the verifier of the challenge it was approved with and the same
// redirect, and only once.
func TestAuthorizationCodeChecksPKCEAndIsSingleUse(t *testing.T) {
	f := newFixture(t, Options{})
	challenge := challengeOf(testVerifier)

	code := f.p.ConsentURL(f.authURL(challenge), "alice")
	if status, body := f.redeem(code, "a-different-verifier"); status != http.StatusBadRequest || str(body, "error") != "invalid_grant" {
		t.Errorf("a wrong verifier: status %d, body %v, want 400 invalid_grant", status, body)
	}
	if status, body := f.redeem(code, testVerifier); status != http.StatusBadRequest || str(body, "error") != "invalid_grant" {
		t.Errorf("redeeming a code after a failed attempt: status %d, body %v, want 400 invalid_grant", status, body)
	}

	code = f.p.ConsentURL(f.authURL(challenge), "alice")
	status, body := f.token(url.Values{
		"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {"https://elsewhere.example/"},
		"code_verifier": {testVerifier},
	})
	if status != http.StatusBadRequest || str(body, "error") != "invalid_grant" {
		t.Errorf("a different redirect_uri: status %d, body %v, want 400 invalid_grant", status, body)
	}

	code = f.p.ConsentURL(f.authURL(challenge), "alice")
	status, body = f.redeem(code, testVerifier)
	if status != http.StatusOK || str(body, "token_type") != "Bearer" || str(body, "access_token") == "" || str(body, "refresh_token") == "" {
		t.Fatalf("redeeming with the right verifier: status %d, body %v", status, body)
	}
	status, body = f.redeem(code, testVerifier)
	if status != http.StatusBadRequest || str(body, "error") != "invalid_grant" {
		t.Errorf("redeeming a used code: status %d, body %v, want 400 invalid_grant", status, body)
	}

	code = f.p.Consent("state-2", "alice")
	status, body = f.token(url.Values{"grant_type": {"authorization_code"}, "code": {code}})
	if status != http.StatusOK {
		t.Errorf("a code from Consent needs no verifier: status %d, body %v", status, body)
	}

	code = f.p.Consent("state-3", "alice")
	status, body = f.post(f.p.Endpoints().TokenURL, url.Values{
		"grant_type": {"authorization_code"}, "code": {code}, "client_id": {ClientID}, "client_secret": {"wrong"},
	}, false)
	if status != http.StatusUnauthorized || str(body, "error") != "invalid_client" {
		t.Errorf("a wrong client secret: status %d, body %v, want 401 invalid_client", status, body)
	}
	status, _ = f.post(f.p.Endpoints().TokenURL, url.Values{
		"grant_type": {"authorization_code"}, "code": {code}, "client_id": {ClientID}, "client_secret": {ClientSecret},
	}, false)
	if status != http.StatusOK {
		t.Errorf("client credentials in the form, after a refused attempt: status %d, want 200", status)
	}
}

// TestDeviceGrantSequence checks the device grant: pending, slow_down,
// approval, expiry and refusal, and that a poll after the interval is pending
// rather than slow_down.
func TestDeviceGrantSequence(t *testing.T) {
	f := newFixture(t, Options{})

	deviceCode, userCode, started := f.startDevice()
	if userCode == "" || str(started, "verification_uri") == "" || started["interval"] != float64(5) || started["expires_in"] != float64(600) {
		t.Fatalf("the device response is incomplete: %v", started)
	}
	status, body := f.post(f.p.Endpoints().DeviceURL, url.Values{"client_id": {"unknown"}}, false)
	if status != http.StatusUnauthorized {
		t.Errorf("an unknown client at the device endpoint: status %d, body %v, want 401", status, body)
	}

	for i, want := range []string{"authorization_pending", "slow_down", "slow_down"} {
		status, body = f.pollDevice(deviceCode)
		if status != http.StatusBadRequest || str(body, "error") != want {
			t.Fatalf("poll %d: status %d, body %v, want 400 %s", i+1, status, body, want)
		}
	}
	f.p.ConsentDevice(userCode, "alice")
	status, body = f.pollDevice(deviceCode)
	if status != http.StatusOK || str(body, "access_token") == "" || str(body, "refresh_token") == "" {
		t.Fatalf("polling after approval: status %d, body %v", status, body)
	}
	if !f.p.TokenValid(str(body, "access_token")) {
		t.Error("the access token the device grant issued is not valid")
	}
	status, body = f.pollDevice(deviceCode)
	if status != http.StatusBadRequest || str(body, "error") != "invalid_grant" {
		t.Errorf("polling a redeemed device code: status %d, body %v, want 400 invalid_grant", status, body)
	}

	deviceCode, userCode, _ = f.startDevice()
	f.p.ExpireDevice(userCode)
	status, body = f.pollDevice(deviceCode)
	if status != http.StatusBadRequest || str(body, "error") != "expired_token" {
		t.Errorf("an expired device code: status %d, body %v, want 400 expired_token", status, body)
	}

	deviceCode, userCode, _ = f.startDevice()
	f.p.DenyDevice(userCode)
	status, body = f.pollDevice(deviceCode)
	if status != http.StatusBadRequest || str(body, "error") != "access_denied" {
		t.Errorf("a refused device code: status %d, body %v, want 400 access_denied", status, body)
	}

	f.p.mu.Lock()
	f.p.deviceInterval = 20 * time.Millisecond
	f.p.mu.Unlock()
	deviceCode, _, _ = f.startDevice()
	if _, body = f.pollDevice(deviceCode); str(body, "error") != "authorization_pending" {
		t.Fatalf("the first poll: %v, want authorization_pending", body)
	}
	time.Sleep(60 * time.Millisecond)
	if _, body = f.pollDevice(deviceCode); str(body, "error") != "authorization_pending" {
		t.Errorf("a poll after the interval: %v, want authorization_pending", body)
	}
}

// TestRefreshRotationAndKeep checks that a refresh grant returns a new refresh
// token and retires the old one when RotateRefresh is set, and returns none
// otherwise.
func TestRefreshRotationAndKeep(t *testing.T) {
	t.Run("rotating", func(t *testing.T) {
		f := newFixture(t, Options{RotateRefresh: true})
		access, refresh := f.login("alice")
		status, body := f.refresh(refresh)
		newRefresh := str(body, "refresh_token")
		if status != http.StatusOK || newRefresh == "" || newRefresh == refresh || str(body, "access_token") == access {
			t.Fatalf("refreshing: status %d, body %v", status, body)
		}
		if status, body := f.refresh(refresh); status != http.StatusBadRequest || str(body, "error") != "invalid_grant" {
			t.Errorf("refreshing with the retired token: status %d, body %v, want 400 invalid_grant", status, body)
		}
		if status, _ := f.refresh(newRefresh); status != http.StatusOK {
			t.Errorf("refreshing with the new token: status %d, want 200", status)
		}
	})
	t.Run("keeping", func(t *testing.T) {
		f := newFixture(t, Options{})
		access, refresh := f.login("alice")
		for i := range 2 {
			status, body := f.refresh(refresh)
			if status != http.StatusOK || str(body, "access_token") == "" || str(body, "access_token") == access {
				t.Fatalf("refresh %d: status %d, body %v", i+1, status, body)
			}
			if _, has := body["refresh_token"]; has {
				t.Fatalf("refresh %d returned a refresh token: %v", i+1, body)
			}
			if !f.p.TokenValid(str(body, "access_token")) {
				t.Errorf("refresh %d: the new access token is not valid", i+1)
			}
		}
	})
}

// TestRevokeGrantFailsRefresh checks that withdrawing an account's grant makes
// its refresh fail and its tokens invalid without touching another account.
func TestRevokeGrantFailsRefresh(t *testing.T) {
	f := newFixture(t, Options{})
	access, refresh := f.login("alice")
	bobAccess, bobRefresh := f.login("bob")
	pending := f.p.ConsentURL(f.authURL(challengeOf(testVerifier)), "alice")

	f.p.RevokeGrant("alice")

	if status, body := f.refresh(refresh); status != http.StatusBadRequest || str(body, "error") != "invalid_grant" {
		t.Errorf("refreshing after RevokeGrant: status %d, body %v, want 400 invalid_grant", status, body)
	}
	if f.p.TokenValid(access) || f.p.TokenValid(refresh) {
		t.Error("a token issued before RevokeGrant is still valid")
	}
	if status, _ := f.userinfo(access); status != http.StatusUnauthorized {
		t.Errorf("userinfo with a withdrawn token: status %d, want 401", status)
	}
	if status, body := f.redeem(pending, testVerifier); status != http.StatusBadRequest || str(body, "error") != "invalid_grant" {
		t.Errorf("redeeming a code approved before RevokeGrant: status %d, body %v, want 400 invalid_grant", status, body)
	}
	if !f.p.TokenValid(bobAccess) {
		t.Error("RevokeGrant for alice invalidated bob's access token")
	}
	if status, _ := f.refresh(bobRefresh); status != http.StatusOK {
		t.Errorf("bob refreshing after alice's RevokeGrant: status %d, want 200", status)
	}
}

// TestRevokeGrantThenConsentAgain checks that an account that consents again
// after RevokeGrant gets a working grant on each of the three consent paths,
// while the tokens from before stay invalid.
func TestRevokeGrantThenConsentAgain(t *testing.T) {
	f := newFixture(t, Options{})
	oldAccess, oldRefresh := f.login("alice")
	f.p.RevokeGrant("alice")

	newAccess, newRefresh := f.login("alice")
	if !f.p.TokenValid(newAccess) || !f.p.TokenValid(newRefresh) {
		t.Fatal("the tokens of a consent given after RevokeGrant are not valid")
	}
	if status, body := f.refresh(newRefresh); status != http.StatusOK || !f.p.TokenValid(str(body, "access_token")) {
		t.Errorf("refreshing the new grant: status %d, body %v", status, body)
	}
	if f.p.TokenValid(oldAccess) || f.p.TokenValid(oldRefresh) {
		t.Error("a token from before RevokeGrant became valid again")
	}
	if status, _ := f.refresh(oldRefresh); status != http.StatusBadRequest {
		t.Errorf("refreshing the old grant: status %d, want 400", status)
	}

	code := f.p.Consent("state-9", "alice")
	if status, _ := f.token(url.Values{"grant_type": {"authorization_code"}, "code": {code}}); status != http.StatusOK {
		t.Errorf("redeeming a Consent code given after RevokeGrant: status %d, want 200", status)
	}

	f.p.RevokeGrant("alice")
	deviceCode, userCode, _ := f.startDevice()
	f.p.ConsentDevice(userCode, "alice")
	if status, body := f.pollDevice(deviceCode); status != http.StatusOK || !f.p.TokenValid(str(body, "access_token")) {
		t.Errorf("a device grant approved after RevokeGrant: status %d, body %v", status, body)
	}
}

// TestRevocationEndpointIsOptional checks that the revocation endpoint and its
// address exist only when Options.Revocation is set, and that it records and
// applies the tokens it is given.
func TestRevocationEndpointIsOptional(t *testing.T) {
	t.Run("absent", func(t *testing.T) {
		f := newFixture(t, Options{})
		if got := f.p.Endpoints().RevokeURL; got != "" {
			t.Errorf("Endpoints.RevokeURL = %q, want empty", got)
		}
		if _, has := f.p.Entry("acme", testRedirect)["revoke-url"]; has {
			t.Error("Entry has a revoke-url")
		}
		if status, _ := f.post(f.p.base+revokePath, url.Values{"token": {"x"}}, true); status != http.StatusNotFound {
			t.Errorf("POST %s: status %d, want 404", revokePath, status)
		}
	})
	t.Run("present", func(t *testing.T) {
		f := newFixture(t, Options{Revocation: true})
		revokeURL := f.p.Endpoints().RevokeURL
		if got, _ := f.p.Entry("acme", testRedirect)["revoke-url"].(string); got != revokeURL || revokeURL == "" {
			t.Fatalf("Entry revoke-url = %q, Endpoints.RevokeURL = %q", got, revokeURL)
		}
		access, refresh := f.login("alice")

		if status, _ := f.post(revokeURL, url.Values{"token": {access}, "token_type_hint": {"access_token"}}, true); status != http.StatusOK {
			t.Fatalf("revoking the access token: status %d, want 200", status)
		}
		if f.p.TokenValid(access) {
			t.Error("a revoked access token is still valid")
		}
		if !f.p.TokenValid(refresh) {
			t.Error("revoking the access token invalidated the refresh token")
		}
		if status, _ := f.post(revokeURL, url.Values{"token": {refresh}, "token_type_hint": {"refresh_token"}}, true); status != http.StatusOK {
			t.Fatalf("revoking the refresh token: status %d, want 200", status)
		}
		if status, body := f.refresh(refresh); status != http.StatusBadRequest || str(body, "error") != "invalid_grant" {
			t.Errorf("refreshing with a revoked token: status %d, body %v, want 400 invalid_grant", status, body)
		}
		if status, _ := f.post(revokeURL, url.Values{"token": {"never-issued"}}, true); status != http.StatusOK {
			t.Errorf("revoking an unknown token: status %d, want 200", status)
		}
		if status, body := f.post(revokeURL, url.Values{"token": {"ignored"}}, false); status != http.StatusUnauthorized || str(body, "error") != "invalid_client" {
			t.Errorf("revoking without client credentials: status %d, body %v, want 401 invalid_client", status, body)
		}
		want := []string{access, refresh, "never-issued"}
		if got := f.p.Revoked(); strings.Join(got, ",") != strings.Join(want, ",") {
			t.Errorf("Revoked() = %v, want %v", got, want)
		}
	})
}

// TestUserinfoReturnsTheAccount checks that the userinfo endpoint names the
// account of a live access token and refuses every other bearer.
func TestUserinfoReturnsTheAccount(t *testing.T) {
	f := newFixture(t, Options{})
	access, refresh := f.login("alice@example.com")

	status, body := f.userinfo(access)
	if status != http.StatusOK || str(body, "sub") != "alice@example.com" {
		t.Errorf("userinfo with a live token: status %d, body %v, want 200 and the account in sub", status, body)
	}
	for name, bearer := range map[string]string{"no token": "", "an unknown token": "at-unknown", "a refresh token": refresh} {
		if status, body := f.userinfo(bearer); status != http.StatusUnauthorized || str(body, "error") != "invalid_token" {
			t.Errorf("userinfo with %s: status %d, body %v, want 401 invalid_token", name, status, body)
		}
	}

	short := newFixture(t, Options{AccessTTL: 50 * time.Millisecond})
	expiring, _ := short.login("alice")
	deadline := time.Now().Add(coretest.Scale(5 * time.Second))
	for short.p.TokenValid(expiring) {
		if time.Now().After(deadline) {
			t.Fatal("an access token with a 50ms lifetime never expired")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if status, _ := short.userinfo(expiring); status != http.StatusUnauthorized {
		t.Errorf("userinfo with an expired token: status %d, want 401", status)
	}
}

// TestAccessTTLSetsExpiresIn checks that expires_in is AccessTTL in whole
// seconds, rounded up, with one hour for the zero value.
func TestAccessTTLSetsExpiresIn(t *testing.T) {
	for _, tc := range []struct {
		ttl  time.Duration
		want float64
	}{
		{ttl: 90 * time.Minute, want: 5400},
		{ttl: 1500 * time.Millisecond, want: 2},
		{ttl: 0, want: 3600},
	} {
		f := newFixture(t, Options{AccessTTL: tc.ttl})
		code := f.p.Consent("state-1", "alice")
		status, body := f.token(url.Values{"grant_type": {"authorization_code"}, "code": {code}})
		if status != http.StatusOK || body["expires_in"] != tc.want {
			t.Errorf("AccessTTL %v: status %d, expires_in %v, want %v", tc.ttl, status, body["expires_in"], tc.want)
		}
		if !f.p.TokenValid(str(body, "access_token")) {
			t.Errorf("AccessTTL %v: the issued token is not valid", tc.ttl)
		}
	}
}

// TestErrorBodiesCarryTheMarker checks that every error response names an
// error code and carries BodyMarker as its description, a path the provider
// does not serve and a method it does not accept included.
func TestErrorBodiesCarryTheMarker(t *testing.T) {
	f := newFixture(t, Options{Revocation: true})
	plain := newFixture(t, Options{})
	e := f.p.Endpoints()
	for name, call := range map[string]func() (int, map[string]any){
		"an unknown client": func() (int, map[string]any) {
			return f.post(e.TokenURL, url.Values{"grant_type": {"refresh_token"}, "client_id": {"x"}}, false)
		},
		"an unknown grant type": func() (int, map[string]any) { return f.token(url.Values{"grant_type": {"password"}}) },
		"an unknown code": func() (int, map[string]any) {
			return f.token(url.Values{"grant_type": {"authorization_code"}, "code": {"nope"}})
		},
		"an unknown refresh token": func() (int, map[string]any) { return f.refresh("nope") },
		"an unknown device code":   func() (int, map[string]any) { return f.pollDevice("nope") },
		"a device client":          func() (int, map[string]any) { return f.post(e.DeviceURL, url.Values{"client_id": {"x"}}, false) },
		"a revocation client":      func() (int, map[string]any) { return f.post(e.RevokeURL, url.Values{"token": {"x"}}, false) },
		"an empty revocation":      func() (int, map[string]any) { return f.post(e.RevokeURL, url.Values{}, true) },
		"userinfo":                 func() (int, map[string]any) { return f.userinfo("nope") },
		"a revocation without the endpoint": func() (int, map[string]any) {
			return plain.post(plain.p.base+revokePath, url.Values{"token": {"x"}}, true)
		},
		"a GET of the token endpoint": func() (int, map[string]any) {
			req, err := http.NewRequest(http.MethodGet, plain.p.Endpoints().TokenURL, http.NoBody)
			if err != nil {
				t.Fatal(err)
			}
			return plain.do(req)
		},
	} {
		status, body := call()
		if status < 400 || str(body, "error") == "" || str(body, "error_description") != BodyMarker {
			t.Errorf("%s: status %d, body %v, want an error carrying %q", name, status, body, BodyMarker)
		}
	}
}

// TestEntryDescribesTheProvider checks the keys and values of the providers
// setting item Entry returns.
func TestEntryDescribesTheProvider(t *testing.T) {
	f := newFixture(t, Options{Revocation: true})
	e := f.p.Endpoints()
	entry := f.p.Entry("acme", testRedirect)
	want := map[string]any{
		"name": "acme", "auth-url": e.AuthURL, "token-url": e.TokenURL, "device-url": e.DeviceURL,
		"revoke-url": e.RevokeURL, "userinfo-url": e.UserinfoURL, "client-id": ClientID,
		"client-secret": ClientSecret, "redirect-url": testRedirect, "allow-private": true,
	}
	for key, value := range want {
		if entry[key] != value {
			t.Errorf("Entry[%q] = %v, want %v", key, entry[key], value)
		}
	}
	if scopes, ok := entry["scopes"].([]any); !ok || len(scopes) == 0 {
		t.Errorf("Entry[\"scopes\"] = %v, want a non-empty list", entry["scopes"])
	}
	if len(entry) != len(want)+1 {
		t.Errorf("Entry has keys %v beyond the documented ones", entry)
	}
	for name, address := range map[string]string{"auth": e.AuthURL, "token": e.TokenURL, "device": e.DeviceURL, "userinfo": e.UserinfoURL} {
		if !strings.HasPrefix(address, "https://127.0.0.1:") {
			t.Errorf("the %s address %q is not an https loopback address", name, address)
		}
	}
}

type fatalRecorder struct {
	testing.TB
}

func (fatalRecorder) Fatal(...any)          { panic("fatal") }
func (fatalRecorder) Fatalf(string, ...any) { panic("fatal") }

// TestConsentRefusesMalformedRequests checks that ConsentURL fails the test
// for an authorization request the code under test should not have sent.
func TestConsentRefusesMalformedRequests(t *testing.T) {
	f := newFixture(t, Options{})
	f.p.Entry("acme", testRedirect)
	f.p.t = fatalRecorder{t}
	good := f.authURL(challengeOf(testVerifier))
	replace := func(key, value string) string {
		u, _ := url.Parse(good)
		q := u.Query()
		if value == "" {
			q.Del(key)
		} else {
			q.Set(key, value)
		}
		u.RawQuery = q.Encode()
		return u.String()
	}
	for name, address := range map[string]string{
		"another client":         replace("client_id", "other"),
		"no state":               replace("state", ""),
		"another redirect":       replace("redirect_uri", "https://other.example/"),
		"no challenge":           replace("code_challenge", ""),
		"a plain challenge":      replace("code_challenge_method", "plain"),
		"a token response type":  replace("response_type", "token"),
		"another provider":       strings.Replace(good, f.p.base, "https://127.0.0.1:1", 1),
		"another endpoint path":  strings.Replace(good, authPath, tokenPath, 1),
		"an unparseable address": "%zz",
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("ConsentURL accepted %s", name)
				}
			}()
			f.p.ConsentURL(address, "alice")
		}()
	}
	f.p.t = t
	if code := f.p.ConsentURL(good, "alice"); code == "" {
		t.Error("ConsentURL refused a well-formed request")
	}
}

// TestBeforeTokenRunsBeforeTheGrant checks that BeforeToken sees the grant type
// of each token request before it is handled, and that a panic with
// http.ErrAbortHandler drops the connection and leaves the code unused.
func TestBeforeTokenRunsBeforeTheGrant(t *testing.T) {
	var abort atomic.Bool
	var seen atomic.Value
	f := newFixture(t, Options{BeforeToken: func(grant string) {
		seen.Store(grant)
		if abort.Load() {
			panic(http.ErrAbortHandler)
		}
	}})

	code := f.p.Consent("state-1", "alice")
	abort.Store(true)
	req, err := http.NewRequest(http.MethodPost, f.p.Endpoints().TokenURL, strings.NewReader(url.Values{
		"grant_type": {"authorization_code"}, "code": {code},
	}.Encode()))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.SetBasicAuth(ClientID, ClientSecret)
	if resp, err := f.client.Do(req); err == nil {
		resp.Body.Close()
		t.Fatalf("an aborted request got the status %d", resp.StatusCode)
	}
	abort.Store(false)
	if status, body := f.token(url.Values{"grant_type": {"authorization_code"}, "code": {code}}); status != http.StatusOK {
		t.Errorf("redeeming the code after the abort: status %d, body %v", status, body)
	}
	if seen.Load() != "authorization_code" {
		t.Errorf("BeforeToken saw the grant %v, want authorization_code", seen.Load())
	}
	if got := f.p.Calls("/token"); got != 2 {
		t.Errorf("Calls(/token) = %d, want 2", got)
	}
}

// logRecorder is a testing.TB that keeps what is logged to it instead of
// passing it on.
type logRecorder struct {
	testing.TB
	mu    sync.Mutex
	lines []string
}

func (r *logRecorder) Log(args ...any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.lines = append(r.lines, fmt.Sprint(args...))
}

func (r *logRecorder) logged() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return strings.Join(r.lines, "\n")
}

// TestServerErrorsReachTheTestLog checks that what net/http reports about a
// handler goes to the test log. BeforeToken panics on purpose with a value
// other than http.ErrAbortHandler, so net/http logs the panic and drops the
// connection; no other case provokes a server error.
func TestServerErrorsReachTheTestLog(t *testing.T) {
	_, ca, err := WriteCA(t.TempDir())
	if err != nil {
		t.Fatalf("WriteCA: %v", err)
	}
	rec := &logRecorder{TB: t}
	p := New(rec, ca, Options{BeforeToken: func(string) { panic("hook-failure-932") }})
	client := trustingClient(t, ca.Pool())

	resp, err := client.Post(p.Endpoints().TokenURL, "application/x-www-form-urlencoded", strings.NewReader("grant_type=refresh_token"))
	if err == nil {
		resp.Body.Close()
		t.Fatalf("a request whose handler panicked got the status %d", resp.StatusCode)
	}
	got := rec.logged()
	for _, want := range []string{"http: panic serving", "hook-failure-932"} {
		if !strings.Contains(got, want) {
			t.Errorf("the test log lacks %q; it holds %q", want, got)
		}
	}
}

// TestCallsCountRequestsByPath checks that Calls counts requests at a path
// whether it is given as a path or as an address, whatever the outcome.
func TestCallsCountRequestsByPath(t *testing.T) {
	f := newFixture(t, Options{})
	f.userinfo("nope")
	f.userinfo("nope")
	f.refresh("nope")
	e := f.p.Endpoints()
	for name, tc := range map[string]struct {
		path string
		want int
	}{
		"userinfo as a path":     {userinfoPath, 2},
		"userinfo as an address": {e.UserinfoURL, 2},
		"token":                  {tokenPath, 1},
		"an untouched path":      {devicePath, 0},
	} {
		if got := f.p.Calls(tc.path); got != tc.want {
			t.Errorf("%s: Calls = %d, want %d", name, got, tc.want)
		}
	}
}

// TestNoRefreshToken checks that NoRefreshToken leaves the refresh token out
// of the authorization code and device responses.
func TestNoRefreshToken(t *testing.T) {
	f := newFixture(t, Options{NoRefreshToken: true})
	status, body := f.token(url.Values{"grant_type": {"authorization_code"}, "code": {f.p.Consent("state-1", "alice")}})
	if _, has := body["refresh_token"]; status != http.StatusOK || has || str(body, "access_token") == "" {
		t.Errorf("the code grant: status %d, body %v, want an access token only", status, body)
	}
	deviceCode, userCode, _ := f.startDevice()
	f.p.ConsentDevice(userCode, "alice")
	status, body = f.pollDevice(deviceCode)
	if _, has := body["refresh_token"]; status != http.StatusOK || has || str(body, "access_token") == "" {
		t.Errorf("the device grant: status %d, body %v, want an access token only", status, body)
	}
}

// TestOAuth2ClientExchangesAndRefreshes checks that golang.org/x/oauth2, with
// its client authentication detection, completes an authorization code
// exchange with PKCE and a refresh against the provider.
func TestOAuth2ClientExchangesAndRefreshes(t *testing.T) {
	f := newFixture(t, Options{RotateRefresh: true, AccessTTL: 2 * time.Hour})
	e := f.p.Endpoints()
	cfg := &oauth2.Config{
		ClientID:     ClientID,
		ClientSecret: ClientSecret,
		Endpoint:     oauth2.Endpoint{AuthURL: e.AuthURL, TokenURL: e.TokenURL, AuthStyle: oauth2.AuthStyleAutoDetect},
		RedirectURL:  testRedirect,
		Scopes:       []string{"read"},
	}
	ctx := context.WithValue(t.Context(), oauth2.HTTPClient, f.client)

	verifier := oauth2.GenerateVerifier()
	code := f.p.ConsentURL(cfg.AuthCodeURL("state-1", oauth2.S256ChallengeOption(verifier)), "alice")
	tok, err := cfg.Exchange(ctx, code, oauth2.VerifierOption(verifier))
	if err != nil {
		t.Fatalf("Exchange: %v", err)
	}
	if !f.p.TokenValid(tok.AccessToken) || tok.RefreshToken == "" || time.Until(tok.Expiry) < time.Hour {
		t.Fatalf("Exchange returned an unusable token: %+v", tok)
	}

	expired := &oauth2.Token{RefreshToken: tok.RefreshToken, Expiry: time.Now().Add(-time.Minute)}
	refreshed, err := cfg.TokenSource(ctx, expired).Token()
	if err != nil {
		t.Fatalf("refreshing: %v", err)
	}
	if !f.p.TokenValid(refreshed.AccessToken) || refreshed.RefreshToken == tok.RefreshToken {
		t.Errorf("the refreshed token is unusable or did not rotate: %+v", refreshed)
	}

	wrong := *cfg
	wrong.ClientSecret = "wrong"
	_, err = wrong.Exchange(ctx, f.p.Consent("state-2", "alice"))
	var retrieve *oauth2.RetrieveError
	if !errors.As(err, &retrieve) || retrieve.ErrorCode != "invalid_client" {
		t.Errorf("Exchange with a wrong secret: %v, want invalid_client", err)
	}
}
