package authorize

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/vislake/speed/pkg/authn/internal/mount/mounttest"
	"github.com/vislake/speed/pkg/authn/internal/tokenaddr"
	"github.com/vislake/speed/pkg/settings"
)

const validChallenge = "0123456789012345678901234567890123456789012"

func newEndpointRig(t *testing.T, mutate func(*product)) *product {
	t.Helper()
	mounter := mounttest.New(t)
	clients, err := registeredClientsOf([]clientConfig{{
		ID:           "example-cli",
		Name:         "Example CLI",
		RedirectURIs: []string{"http://127.0.0.1:7777/callback", "https://example.com/cb"},
	}})
	if err != nil {
		t.Fatalf("registeredClientsOf: %v", err)
	}
	p := &product{
		clients: clients,
		addresses: tokenaddr.Addresses{
			PublicURL: "https://app.example.com",
			Issuer:    "https://issuer.example.com",
			Audience:  []string{"https://api.example.com"},
		},
		store:   newStore(memoryKV(t)),
		mounter: mounter,
		setting: newSettingReader(nil, discardLogger()),
		logger:  discardLogger(),
	}
	if mutate != nil {
		mutate(p)
	}
	p.mountRoutes()
	return p
}

// An unknown client lands on the consent page with client-unknown.
func TestAnUnknownClientLandsOnTheConsentPage(t *testing.T) {
	p := newEndpointRig(t, nil)
	rec := doAuthorize(t, p, url.Values{
		"response_type": {"code"},
		"client_id":     {"unknown"},
		"redirect_uri":  {"https://attacker.example/cb"},
	})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303", rec.Code)
	}
	u := parseLocation(t, rec)
	if u.Host != "app.example.com" || u.Path != "/oauth/consent" {
		t.Fatalf("landed on %s, want the consent page", u)
	}
	if u.Fragment != "authn_error=client-unknown" {
		t.Fatalf("fragment = %q, want authn_error=client-unknown", u.Fragment)
	}
}

// A missing or mismatched redirect URI lands on the consent page.
func TestARedirectMismatchLandsOnTheConsentPage(t *testing.T) {
	for _, redirect := range []string{"", "https://attacker.example/cb", "http://127.0.0.1:7777/other"} {
		t.Run(redirect, func(t *testing.T) {
			p := newEndpointRig(t, nil)
			values := url.Values{"response_type": {"code"}, "client_id": {"example-cli"}}
			if redirect != "" {
				values.Set("redirect_uri", redirect)
			}
			rec := doAuthorize(t, p, values)
			if rec.Code != http.StatusSeeOther {
				t.Fatalf("status = %d, want 303", rec.Code)
			}
			u := parseLocation(t, rec)
			if u.Host != "app.example.com" || u.Fragment != "authn_error=redirect-uri-mismatch" {
				t.Fatalf("landed on %s with fragment %q, want the consent page with the mismatch code", u, u.Fragment)
			}
		})
	}
}

// A request failure redirects to the client with the error, state and iss.
func TestARequestFailureRedirectsToTheClientWithStateAndIss(t *testing.T) {
	for _, tc := range []struct {
		name  string
		query url.Values
		want  string
	}{
		{
			name: "unsupported response type",
			query: url.Values{
				"client_id": {"example-cli"}, "redirect_uri": {"https://example.com/cb"},
				"response_type": {"token"},
			},
			want: "unsupported_response_type",
		},
		{
			name: "missing challenge",
			query: url.Values{
				"client_id": {"example-cli"}, "redirect_uri": {"https://example.com/cb"},
				"response_type": {"code"}, "code_challenge_method": {"S256"},
			},
			want: "invalid_request",
		},
		{
			name: "a missing challenge method",
			query: url.Values{
				"client_id": {"example-cli"}, "redirect_uri": {"https://example.com/cb"},
				"response_type": {"code"}, "code_challenge": {validChallenge},
			},
			want: "invalid_request",
		},
		{
			name: "a plain challenge method",
			query: url.Values{
				"client_id": {"example-cli"}, "redirect_uri": {"https://example.com/cb"},
				"response_type": {"code"}, "code_challenge": {validChallenge}, "code_challenge_method": {"plain"},
			},
			want: "invalid_request",
		},
		{
			name: "a short challenge",
			query: url.Values{
				"client_id": {"example-cli"}, "redirect_uri": {"https://example.com/cb"},
				"response_type": {"code"}, "code_challenge": {validChallenge[:42]}, "code_challenge_method": {"S256"},
			},
			want: "invalid_request",
		},
		{
			name: "a challenge with padding",
			query: url.Values{
				"client_id": {"example-cli"}, "redirect_uri": {"https://example.com/cb"},
				"response_type": {"code"}, "code_challenge": {validChallenge[:42] + "="}, "code_challenge_method": {"S256"},
			},
			want: "invalid_request",
		},
		{
			name: "a challenge with a plus",
			query: url.Values{
				"client_id": {"example-cli"}, "redirect_uri": {"https://example.com/cb"},
				"response_type": {"code"}, "code_challenge": {validChallenge[:42] + "+"}, "code_challenge_method": {"S256"},
			},
			want: "invalid_request",
		},
		{
			name: "a challenge with a slash",
			query: url.Values{
				"client_id": {"example-cli"}, "redirect_uri": {"https://example.com/cb"},
				"response_type": {"code"}, "code_challenge": {validChallenge[:42] + "/"}, "code_challenge_method": {"S256"},
			},
			want: "invalid_request",
		},
		{
			name: "a long challenge",
			query: url.Values{
				"client_id": {"example-cli"}, "redirect_uri": {"https://example.com/cb"},
				"response_type": {"code"}, "code_challenge": {validChallenge + "A"}, "code_challenge_method": {"S256"},
			},
			want: "invalid_request",
		},
		{
			name: "a resource outside the audience",
			query: url.Values{
				"client_id": {"example-cli"}, "redirect_uri": {"https://example.com/cb"},
				"response_type": {"code"}, "code_challenge": {validChallenge}, "code_challenge_method": {"S256"},
				"resource": {"https://elsewhere.example/api"},
			},
			want: "invalid_target",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newEndpointRig(t, nil)
			tc.query.Set("state", "state-1")
			rec := doAuthorize(t, p, tc.query)
			if rec.Code != http.StatusSeeOther {
				t.Fatalf("status = %d, want 303", rec.Code)
			}
			u := parseLocation(t, rec)
			if u.Host != "example.com" || u.Path != "/cb" {
				t.Fatalf("redirected to %s, want the client's redirect URI", u)
			}
			q := u.Query()
			if q.Get("error") != tc.want {
				t.Errorf("error = %q, want %q", q.Get("error"), tc.want)
			}
			if q.Get("state") != "state-1" {
				t.Errorf("state = %q, want state-1", q.Get("state"))
			}
			if q.Get("iss") != "https://issuer.example.com" {
				t.Errorf("iss = %q, want the issuer", q.Get("iss"))
			}
		})
	}
}

// A successful request writes the pending request and lands on the consent page.
func TestASuccessfulRequestSendsTheUserAgentToTheConsentPage(t *testing.T) {
	p := newEndpointRig(t, nil)
	rec := doAuthorize(t, p, url.Values{
		"response_type":         {"code"},
		"client_id":             {"example-cli"},
		"redirect_uri":          {"http://127.0.0.1:9999/callback"},
		"code_challenge":        {validChallenge},
		"code_challenge_method": {"S256"},
		"state":                 {"state-1"},
		"resource":              {"https://api.example.com/mcp"},
		"scope":                 {"ignored"},
	})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303", rec.Code)
	}
	u := parseLocation(t, rec)
	if u.Host != "app.example.com" || u.Path != "/oauth/consent" {
		t.Fatalf("landed on %s, want the consent page", u)
	}
	id := u.Query().Get("request")
	if id == "" {
		t.Fatalf("the consent page carries no request identifier: %s", u)
	}
	pending, err := p.store.readPending(context.Background(), id)
	if err != nil {
		t.Fatalf("reading the pending request: %v", err)
	}
	want := pendingRequest{
		ClientID:      "example-cli",
		ClientName:    "Example CLI",
		RedirectURI:   "http://127.0.0.1:9999/callback",
		CodeChallenge: validChallenge,
		State:         "state-1",
		Resource:      "https://api.example.com/mcp",
	}
	if pending != want {
		t.Fatalf("the pending request is %+v, want %+v", pending, want)
	}
}

// A store outage redirects with temporarily_unavailable.
func TestAStoreOutageRedirectsWithTemporarilyUnavailable(t *testing.T) {
	p := newEndpointRig(t, func(p *product) { p.store = newStore(brokenKV{}) })
	rec := doAuthorize(t, p, url.Values{
		"response_type":         {"code"},
		"client_id":             {"example-cli"},
		"redirect_uri":          {"https://example.com/cb"},
		"code_challenge":        {validChallenge},
		"code_challenge_method": {"S256"},
	})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303", rec.Code)
	}
	if q := parseLocation(t, rec).Query(); q.Get("error") != "temporarily_unavailable" {
		t.Fatalf("error = %q, want temporarily_unavailable", q.Get("error"))
	}
}

// An unusable consent path answers a problem document.
func TestAnUnusableConsentPathAnswersAProblem(t *testing.T) {
	p := newEndpointRig(t, func(p *product) {
		p.setting = newSettingReader(stubSettings{values: map[string]any{
			ConfigNamespace + "." + consentPathKey: "not a relative path",
		}}, discardLogger())
	})
	if got, ok := p.setting.consentPath(); ok {
		t.Fatalf("the stub consent path was read as %q, want unusable", got)
	}
	rec := doAuthorize(t, p, url.Values{
		"response_type":         {"code"},
		"client_id":             {"example-cli"},
		"redirect_uri":          {"https://example.com/cb"},
		"code_challenge":        {validChallenge},
		"code_challenge_method": {"S256"},
	})
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "urn:speed:authn:unavailable") {
		t.Fatalf("the problem document does not carry the unavailable code: %s", rec.Body.String())
	}
}

// TestARepeatedAuthorizeParameterIsAnInvalidValue holds a repeated query
// parameter to an invalid value: a repeat of the client or redirect lands on
// the consent page, and any other repeat redirects invalid_request.
func TestARepeatedAuthorizeParameterIsAnInvalidValue(t *testing.T) {
	base := func() url.Values {
		return url.Values{
			"response_type":         {"code"},
			"client_id":             {"example-cli"},
			"redirect_uri":          {"https://example.com/cb"},
			"code_challenge":        {validChallenge},
			"code_challenge_method": {"S256"},
		}
	}
	t.Run("a repeated client_id lands as an unknown client", func(t *testing.T) {
		p := newEndpointRig(t, nil)
		query := base()
		query["client_id"] = []string{"example-cli", "example-cli"}
		rec := doAuthorize(t, p, query)
		u := parseLocation(t, rec)
		if u.Host != "app.example.com" || u.Fragment != "authn_error=client-unknown" {
			t.Fatalf("landed on %s, want the consent page with client-unknown", u)
		}
	})
	t.Run("a repeated redirect_uri lands as a mismatch", func(t *testing.T) {
		p := newEndpointRig(t, nil)
		query := base()
		query["redirect_uri"] = []string{"https://example.com/cb", "https://example.com/cb"}
		rec := doAuthorize(t, p, query)
		u := parseLocation(t, rec)
		if u.Host != "app.example.com" || u.Fragment != "authn_error=redirect-uri-mismatch" {
			t.Fatalf("landed on %s, want the consent page with redirect-uri-mismatch", u)
		}
	})
	for name, value := range map[string]string{
		"response_type":         "code",
		"code_challenge":        validChallenge,
		"code_challenge_method": "S256",
		"state":                 "state-1",
		"resource":              "https://api.example.com/mcp",
		"scope":                 "read",
	} {
		t.Run("a repeated "+name, func(t *testing.T) {
			p := newEndpointRig(t, nil)
			query := base()
			query[name] = []string{value, value}
			rec := doAuthorize(t, p, query)
			if rec.Code != http.StatusSeeOther {
				t.Fatalf("status = %d, want 303", rec.Code)
			}
			u := parseLocation(t, rec)
			if u.Host != "example.com" || u.Path != "/cb" {
				t.Fatalf("redirected to %s, want the client's redirect URI", u)
			}
			if got := u.Query().Get("error"); got != "invalid_request" {
				t.Fatalf("error = %q, want invalid_request", got)
			}
		})
	}
}

// TestAnOversizedStateIsInvalidRequest holds the state bound and keeps a large
// but allowed state working.
func TestAnOversizedStateIsInvalidRequest(t *testing.T) {
	p := newEndpointRig(t, nil)
	rec := doAuthorize(t, p, url.Values{
		"response_type":         {"code"},
		"client_id":             {"example-cli"},
		"redirect_uri":          {"https://example.com/cb"},
		"code_challenge":        {validChallenge},
		"code_challenge_method": {"S256"},
		"state":                 {strings.Repeat("a", 1024)},
	})
	if u := parseLocation(t, rec); u.Host != "app.example.com" {
		t.Fatalf("a 1024-byte state landed on %s, want the consent page", u)
	}

	rec = doAuthorize(t, p, url.Values{
		"response_type":         {"code"},
		"client_id":             {"example-cli"},
		"redirect_uri":          {"https://example.com/cb"},
		"code_challenge":        {validChallenge},
		"code_challenge_method": {"S256"},
		"state":                 {strings.Repeat("a", 1025)},
	})
	u := parseLocation(t, rec)
	if u.Host != "example.com" || u.Query().Get("error") != "invalid_request" {
		t.Fatalf("a 1025-byte state went to %s, want the client's redirect with invalid_request", u)
	}
}

// TestAnOversizedResourceIsInvalidTargetAndWritesNothing holds a resource over
// 1024 bytes to the invalid_target redirect without a pending request, even
// when the address is otherwise within the audience.
func TestAnOversizedResourceIsInvalidTargetAndWritesNothing(t *testing.T) {
	p := newEndpointRig(t, nil)
	recorder := &recordingKV{KV: p.store.kv}
	p.store = newStore(recorder)
	oversized := "https://api.example.com/" + strings.Repeat("a", 1024)
	rec := doAuthorize(t, p, url.Values{
		"response_type":         {"code"},
		"client_id":             {"example-cli"},
		"redirect_uri":          {"https://example.com/cb"},
		"code_challenge":        {validChallenge},
		"code_challenge_method": {"S256"},
		"resource":              {oversized},
		"state":                 {"state-1"},
	})
	u := parseLocation(t, rec)
	if u.Host != "example.com" || u.Query().Get("error") != "invalid_target" {
		t.Fatalf("an oversized resource went to %s, want the client's redirect with invalid_target", u)
	}
	for _, key := range recorder.setKeys() {
		if strings.HasPrefix(key, pendingKeyPrefix) {
			t.Fatalf("an oversized resource wrote a pending request under %q", key)
		}
	}
}

// TestTheClientRedirectKeepsTheRegisteredQueryVerbatim holds the registered
// query, a semicolon included, and appends the response parameters to it.
func TestTheClientRedirectKeepsTheRegisteredQueryVerbatim(t *testing.T) {
	for _, tc := range []struct{ registered, kept string }{
		{"https://example.com/cb?x=1", "x=1"},
		{"https://example.com/cb?a=1;b=2", "a=1;b=2"},
		{"https://example.com/cb", ""},
	} {
		t.Run(tc.registered, func(t *testing.T) {
			got := clientRedirectURL(tc.registered, "state-1", "https://issuer.example.com",
				url.Values{"code": {"the-code"}})
			u, err := url.Parse(got)
			if err != nil {
				t.Fatalf("the redirect is not a URL: %v", err)
			}
			want := tc.kept
			if want != "" {
				want += "&"
			}
			want += "code=the-code&iss=https%3A%2F%2Fissuer.example.com&state=state-1"
			if u.RawQuery != want {
				t.Fatalf("the query is %q, want %q", u.RawQuery, want)
			}
			if u.Fragment != "" || u.RawFragment != "" {
				t.Fatalf("the redirect carries a fragment: %s", got)
			}
		})
	}
}

func doAuthorize(t *testing.T, p *product, query url.Values) *httptest.ResponseRecorder {
	t.Helper()
	target := p.mounter.(*mounttest.Mounter).BaseIn("") + authorizePath + "?" + query.Encode()
	return p.mounter.(*mounttest.Mounter).Do(httptest.NewRequest(http.MethodGet, target, nil))
}

func parseLocation(t *testing.T, rec *httptest.ResponseRecorder) *url.URL {
	t.Helper()
	u, err := url.Parse(rec.Header().Get("Location"))
	if err != nil {
		t.Fatalf("the Location header is not a URL: %v", err)
	}
	return u
}

// stubSettings answers the keys the setting reader asks for.
type stubSettings struct {
	settings.Store
	values map[string]any
}

func (s stubSettings) Get(_ settings.Layer, key string, target any) error {
	value, ok := s.values[key]
	if !ok {
		return errors.New("no such setting")
	}
	switch typed := target.(type) {
	case *bool:
		boolean, ok := value.(bool)
		if !ok {
			return errors.New("not a boolean")
		}
		*typed = boolean
	case *string:
		text, ok := value.(string)
		if !ok {
			return errors.New("not a string")
		}
		*typed = text
	default:
		return errors.New("unsupported target")
	}
	return nil
}
