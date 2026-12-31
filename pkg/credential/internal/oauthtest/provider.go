package oauthtest

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"log"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	authPath     = "/authorize"
	tokenPath    = "/token"
	devicePath   = "/device"
	revokePath   = "/revoke"
	userinfoPath = "/userinfo"
	activatePath = "/activate"

	deviceGrantType = "urn:ietf:params:oauth:grant-type:device_code"

	defaultAccessTTL      = time.Hour
	defaultDeviceInterval = 5 * time.Second
	slowDownStep          = 5 * time.Second
	deviceLifetime        = 10 * time.Minute
	maxRequestBody        = 1 << 20
)

// Options tunes a Provider. The zero value is a provider that issues
// one-hour access tokens, keeps refresh tokens as they are and serves no
// revocation endpoint.
type Options struct {
	// AccessTTL is the lifetime of an access token, and the source of the
	// expires_in a token response carries: whole seconds, rounded up. Zero
	// means one hour.
	AccessTTL time.Duration
	// RotateRefresh makes a refresh grant return a new refresh token and retire
	// the one it was given. When false a refresh response carries no refresh
	// token, so the caller keeps using the old one.
	RotateRefresh bool
	// Revocation serves the RFC 7009 revocation endpoint and puts its address in
	// Endpoints and Entry.
	Revocation bool
	// NoRefreshToken makes the authorization code and device code grants
	// return no refresh token.
	NoRefreshToken bool
	// BeforeToken, when set, is called with the grant_type of every token
	// request before the provider handles it, without any provider lock held.
	// It may change the code under test's state, and a panic with
	// http.ErrAbortHandler drops the connection without an answer.
	BeforeToken func(grant string)
}

// Endpoints holds the absolute addresses a Provider serves. The paths are
// /authorize, /token, /device, /revoke and /userinfo. Nothing serves
// /authorize: the user's consent is simulated by Provider.Consent and
// Provider.ConsentURL.
type Endpoints struct {
	AuthURL     string
	TokenURL    string
	DeviceURL   string
	RevokeURL   string // empty unless Options.Revocation is set
	UserinfoURL string
}

// Provider is a fake OAuth 2.0 provider. It serves https on 127.0.0.1 with a
// certificate its CA signed, and closes when the test ends. Every method is
// safe for concurrent use.
type Provider struct {
	t    testing.TB
	opts Options
	base string

	deviceInterval time.Duration

	mu         sync.Mutex
	redirects  map[string]bool
	generation map[string]int
	codes      map[string]*codeGrant
	tokens     map[string]*tokenGrant
	devices    map[string]*deviceGrant
	userCodes  map[string]*deviceGrant
	calls      map[string]int
	revoked    []string
}

type codeGrant struct {
	account    string
	generation int
	challenge  string
	redirect   string
}

type tokenGrant struct {
	account    string
	generation int
	refresh    bool
	expires    time.Time
	retired    bool
}

type deviceState int

const (
	devicePending deviceState = iota
	deviceApproved
	deviceDenied
)

type deviceGrant struct {
	deviceCode string
	userCode   string
	expires    time.Time
	interval   time.Duration
	lastPoll   time.Time
	state      deviceState
	account    string
	generation int
}

type tokenResponse struct {
	AccessToken  string `json:"access_token"`
	TokenType    string `json:"token_type"`
	ExpiresIn    int    `json:"expires_in"`
	RefreshToken string `json:"refresh_token,omitempty"`
}

type deviceResponse struct {
	DeviceCode      string `json:"device_code"`
	UserCode        string `json:"user_code"`
	VerificationURI string `json:"verification_uri"`
	ExpiresIn       int    `json:"expires_in"`
	Interval        int    `json:"interval"`
}

// New starts a provider whose certificate ca signed and registers its
// shutdown with t. It fails t when ca is nil.
func New(t testing.TB, ca *CA, o Options) *Provider {
	t.Helper()
	if ca == nil {
		t.Fatal("oauthtest: New needs a CA from WriteCA")
	}
	if o.AccessTTL <= 0 {
		o.AccessTTL = defaultAccessTTL
	}
	cert, err := ca.issue()
	if err != nil {
		t.Fatal(err)
	}
	p := &Provider{
		t:              t,
		opts:           o,
		deviceInterval: defaultDeviceInterval,
		redirects:      map[string]bool{},
		generation:     map[string]int{},
		codes:          map[string]*codeGrant{},
		tokens:         map[string]*tokenGrant{},
		devices:        map[string]*deviceGrant{},
		userCodes:      map[string]*deviceGrant{},
		calls:          map[string]int{},
	}
	server := httptest.NewUnstartedServer(p.handler())
	server.TLS = &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}
	sink := &testLog{t: t}
	server.Config.ErrorLog = log.New(sink, "", 0)
	server.StartTLS()
	t.Cleanup(func() {
		server.Close()
		sink.stop()
	})
	p.base = server.URL
	return p
}

// testLog is the writer behind the server's ErrorLog. It logs what net/http
// reports, such as a handler panic or a second WriteHeader, to the test, and
// drops anything that arrives after stop so that it never logs once the test
// has finished.
type testLog struct {
	mu      sync.Mutex
	t       testing.TB
	stopped bool
}

func (l *testLog) Write(b []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.stopped {
		l.t.Log(strings.TrimRight(string(b), "\n"))
	}
	return len(b), nil
}

func (l *testLog) stop() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.stopped = true
}

// Endpoints returns the addresses the provider serves.
func (p *Provider) Endpoints() Endpoints {
	e := Endpoints{
		AuthURL:     p.base + authPath,
		TokenURL:    p.base + tokenPath,
		DeviceURL:   p.base + devicePath,
		UserinfoURL: p.base + userinfoPath,
	}
	if p.opts.Revocation {
		e.RevokeURL = p.base + revokePath
	}
	return e
}

// Entry returns one item of the credential.manager providers setting that
// points at this provider with ClientID and ClientSecret and has allow-private
// set. It carries no revoke-url unless Options.Revocation is set. redirect is
// the item's redirect-url, and ConsentURL accepts it as a redirect_uri.
func (p *Provider) Entry(name, redirect string) map[string]any {
	if redirect != "" {
		p.mu.Lock()
		p.redirects[redirect] = true
		p.mu.Unlock()
	}
	e := p.Endpoints()
	entry := map[string]any{
		"name":          name,
		"auth-url":      e.AuthURL,
		"token-url":     e.TokenURL,
		"device-url":    e.DeviceURL,
		"userinfo-url":  e.UserinfoURL,
		"client-id":     ClientID,
		"client-secret": ClientSecret,
		"redirect-url":  redirect,
		"scopes":        []any{"read"},
		"allow-private": true,
	}
	if e.RevokeURL != "" {
		entry["revoke-url"] = e.RevokeURL
	}
	return entry
}

// Consent simulates the user approving an authorization request carrying
// state for account, and returns the authorization code the redirect would
// carry. The code is not bound to a PKCE challenge: use ConsentURL when the
// request carries one. It fails the test when state or account is empty.
func (p *Provider) Consent(state, account string) (code string) {
	p.t.Helper()
	if state == "" || account == "" {
		p.t.Fatal("oauthtest: Consent needs a non-empty state and account")
	}
	return p.issueCode(account, "", "")
}

// ConsentURL simulates the user approving the authorization request at authURL
// for account, and returns the authorization code. It fails the test unless
// the request is a code request to this provider's authorization endpoint
// with ClientID, a state, a redirect_uri and an S256 code_challenge. When Entry
// registered redirects, the redirect_uri must be one of them. The code can be
// redeemed only with the verifier of the challenge and the same redirect_uri.
func (p *Provider) ConsentURL(authURL, account string) (code string) {
	p.t.Helper()
	u, err := url.Parse(authURL)
	if err != nil {
		p.t.Fatalf("oauthtest: parsing the authorization address: %v", err)
	}
	q := u.Query()
	redirect := q.Get("redirect_uri")
	p.mu.Lock()
	known := len(p.redirects) == 0 || p.redirects[redirect]
	p.mu.Unlock()
	switch {
	case account == "":
		p.t.Fatal("oauthtest: ConsentURL needs a non-empty account")
	case u.Scheme+"://"+u.Host+u.Path != p.base+authPath:
		p.t.Fatalf("oauthtest: the authorization address %s%s is not this provider's endpoint", u.Host, u.Path)
	case q.Get("response_type") != "code":
		p.t.Fatalf("oauthtest: response_type is %q, want code", q.Get("response_type"))
	case q.Get("client_id") != ClientID:
		p.t.Fatalf("oauthtest: client_id is %q, want %q", q.Get("client_id"), ClientID)
	case q.Get("state") == "":
		p.t.Fatal("oauthtest: the authorization request carries no state")
	case redirect == "" || !known:
		p.t.Fatalf("oauthtest: redirect_uri %q is empty or not a registered redirect", redirect)
	case q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "":
		p.t.Fatal("oauthtest: the authorization request carries no S256 code_challenge")
	}
	return p.issueCode(account, q.Get("code_challenge"), redirect)
}

// ConsentDevice simulates the user entering userCode at the verification
// address and approving it for account. It fails the test when userCode is
// unknown.
func (p *Provider) ConsentDevice(userCode, account string) {
	p.t.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	dg := p.deviceLocked(userCode)
	dg.state = deviceApproved
	dg.account = account
	dg.generation = p.generation[account]
}

// DenyDevice simulates the user refusing userCode at the verification address.
// It fails the test when userCode is unknown.
func (p *Provider) DenyDevice(userCode string) {
	p.t.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	p.deviceLocked(userCode).state = deviceDenied
}

// ExpireDevice makes the device code of userCode expired. It fails the test
// when userCode is unknown.
func (p *Provider) ExpireDevice(userCode string) {
	p.t.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	p.deviceLocked(userCode).expires = time.Now().Add(-time.Second)
}

// RevokeGrant simulates the user withdrawing account's authorization at the
// provider. Every code, refresh token, access token and approved device code
// issued to the account before the call stops working. A consent given after
// the call yields a new grant that works.
func (p *Provider) RevokeGrant(account string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.generation[account]++
}

// TokenValid reports whether token, an access token or a refresh token this
// provider issued, is still usable: not expired, not revoked at the
// revocation endpoint, not retired by refresh rotation and not withdrawn by
// RevokeGrant.
func (p *Provider) TokenValid(token string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	tg, ok := p.tokens[token]
	return ok && p.usableLocked(tg, time.Now())
}

// Calls returns how many requests the provider has received at path, counting
// every method and every outcome. path is a URL path such as "/token" or an
// address from Endpoints.
func (p *Provider) Calls(path string) int {
	if u, err := url.Parse(path); err == nil && u.Path != "" {
		path = u.Path
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.calls[path]
}

// Revoked returns the tokens presented to the revocation endpoint by an
// authenticated client, in order.
func (p *Provider) Revoked() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.revoked...)
}

// handler routes the endpoints. A path the provider does not serve answers 404
// and a method an endpoint does not accept 405, both as error responses that
// carry BodyMarker.
func (p *Provider) handler() http.Handler {
	methods := map[string]string{tokenPath: http.MethodPost, devicePath: http.MethodPost, userinfoPath: http.MethodGet}
	mux := http.NewServeMux()
	mux.HandleFunc("POST "+tokenPath, p.serveToken)
	mux.HandleFunc("POST "+devicePath, p.serveDevice)
	mux.HandleFunc("GET "+userinfoPath, p.serveUserinfo)
	if p.opts.Revocation {
		methods[revokePath] = http.MethodPost
		mux.HandleFunc("POST "+revokePath, p.serveRevoke)
	}
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if method, ok := methods[r.URL.Path]; ok {
			w.Header().Set("Allow", method)
			writeError(w, http.StatusMethodNotAllowed, "invalid_request")
			return
		}
		writeError(w, http.StatusNotFound, "invalid_request")
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		p.calls[r.URL.Path]++
		p.mu.Unlock()
		mux.ServeHTTP(w, r)
	})
}

func (p *Provider) serveToken(w http.ResponseWriter, r *http.Request) {
	form, ok := readForm(w, r)
	if !ok {
		return
	}
	if hook := p.opts.BeforeToken; hook != nil {
		hook(form.Get("grant_type"))
	}
	if !clientAuthenticated(r, form, false) {
		writeError(w, http.StatusUnauthorized, "invalid_client")
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	switch form.Get("grant_type") {
	case "authorization_code":
		p.exchangeCodeLocked(w, form)
	case "refresh_token":
		p.refreshLocked(w, form)
	case deviceGrantType:
		p.pollDeviceLocked(w, form)
	default:
		writeError(w, http.StatusBadRequest, "unsupported_grant_type")
	}
}

func (p *Provider) exchangeCodeLocked(w http.ResponseWriter, form url.Values) {
	cg, ok := p.codes[form.Get("code")]
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid_grant")
		return
	}
	delete(p.codes, form.Get("code"))
	if cg.generation != p.generation[cg.account] || (cg.redirect != "" && cg.redirect != form.Get("redirect_uri")) {
		writeError(w, http.StatusBadRequest, "invalid_grant")
		return
	}
	if cg.challenge != "" {
		sum := sha256.Sum256([]byte(form.Get("code_verifier")))
		if base64.RawURLEncoding.EncodeToString(sum[:]) != cg.challenge {
			writeError(w, http.StatusBadRequest, "invalid_grant")
			return
		}
	}
	p.writeTokensLocked(w, cg.account, !p.opts.NoRefreshToken)
}

func (p *Provider) refreshLocked(w http.ResponseWriter, form url.Values) {
	tg, ok := p.tokens[form.Get("refresh_token")]
	if !ok || !tg.refresh || !p.usableLocked(tg, time.Now()) {
		writeError(w, http.StatusBadRequest, "invalid_grant")
		return
	}
	if p.opts.RotateRefresh {
		tg.retired = true
	}
	p.writeTokensLocked(w, tg.account, p.opts.RotateRefresh)
}

func (p *Provider) pollDeviceLocked(w http.ResponseWriter, form url.Values) {
	dg, ok := p.devices[form.Get("device_code")]
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid_grant")
		return
	}
	now := time.Now()
	switch {
	case !now.Before(dg.expires):
		writeError(w, http.StatusBadRequest, "expired_token")
	case dg.state == deviceDenied:
		writeError(w, http.StatusBadRequest, "access_denied")
	case dg.state == deviceApproved:
		delete(p.devices, dg.deviceCode)
		delete(p.userCodes, dg.userCode)
		if dg.generation != p.generation[dg.account] {
			writeError(w, http.StatusBadRequest, "invalid_grant")
			return
		}
		p.writeTokensLocked(w, dg.account, !p.opts.NoRefreshToken)
	case !dg.lastPoll.IsZero() && now.Sub(dg.lastPoll) < dg.interval:
		dg.lastPoll = now
		dg.interval += slowDownStep
		writeError(w, http.StatusBadRequest, "slow_down")
	default:
		dg.lastPoll = now
		writeError(w, http.StatusBadRequest, "authorization_pending")
	}
}

func (p *Provider) serveDevice(w http.ResponseWriter, r *http.Request) {
	form, ok := readForm(w, r)
	if !ok {
		return
	}
	if !clientAuthenticated(r, form, true) {
		writeError(w, http.StatusUnauthorized, "invalid_client")
		return
	}
	dg := &deviceGrant{
		deviceCode: rand.Text(),
		userCode:   strings.ToUpper(rand.Text()[:8]),
		expires:    time.Now().Add(deviceLifetime),
	}
	p.mu.Lock()
	dg.interval = p.deviceInterval
	p.devices[dg.deviceCode] = dg
	p.userCodes[dg.userCode] = dg
	p.mu.Unlock()
	writeJSON(w, http.StatusOK, deviceResponse{
		DeviceCode:      dg.deviceCode,
		UserCode:        dg.userCode[:4] + "-" + dg.userCode[4:],
		VerificationURI: p.base + activatePath,
		ExpiresIn:       int(deviceLifetime / time.Second),
		Interval:        int(dg.interval / time.Second),
	})
}

func (p *Provider) serveRevoke(w http.ResponseWriter, r *http.Request) {
	form, ok := readForm(w, r)
	if !ok {
		return
	}
	if !clientAuthenticated(r, form, false) {
		writeError(w, http.StatusUnauthorized, "invalid_client")
		return
	}
	token := form.Get("token")
	if token == "" {
		writeError(w, http.StatusBadRequest, "invalid_request")
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.revoked = append(p.revoked, token)
	if tg, ok := p.tokens[token]; ok {
		tg.retired = true
	}
	w.WriteHeader(http.StatusOK)
}

func (p *Provider) serveUserinfo(w http.ResponseWriter, r *http.Request) {
	token, found := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	p.mu.Lock()
	tg, ok := p.tokens[token]
	valid := found && ok && !tg.refresh && p.usableLocked(tg, time.Now())
	var account string
	if valid {
		account = tg.account
	}
	p.mu.Unlock()
	if !valid {
		w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
		writeError(w, http.StatusUnauthorized, "invalid_token")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"sub": account})
}

func (p *Provider) issueCode(account, challenge, redirect string) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	code := "code-" + rand.Text()
	p.codes[code] = &codeGrant{
		account:    account,
		generation: p.generation[account],
		challenge:  challenge,
		redirect:   redirect,
	}
	return code
}

func (p *Provider) deviceLocked(userCode string) *deviceGrant {
	p.t.Helper()
	key := strings.ToUpper(strings.ReplaceAll(userCode, "-", ""))
	dg, ok := p.userCodes[key]
	if !ok {
		p.t.Fatalf("oauthtest: unknown user code %q", userCode)
	}
	return dg
}

func (p *Provider) usableLocked(tg *tokenGrant, now time.Time) bool {
	return !tg.retired && tg.generation == p.generation[tg.account] &&
		(tg.expires.IsZero() || now.Before(tg.expires))
}

func (p *Provider) mintLocked(account string, refresh bool, expires time.Time) string {
	prefix := "at-"
	if refresh {
		prefix = "rt-"
	}
	token := prefix + rand.Text()
	p.tokens[token] = &tokenGrant{
		account:    account,
		generation: p.generation[account],
		refresh:    refresh,
		expires:    expires,
	}
	return token
}

func (p *Provider) writeTokensLocked(w http.ResponseWriter, account string, withRefresh bool) {
	resp := tokenResponse{
		TokenType: "Bearer",
		ExpiresIn: int(math.Ceil(p.opts.AccessTTL.Seconds())),
	}
	resp.AccessToken = p.mintLocked(account, false, time.Now().Add(p.opts.AccessTTL))
	if withRefresh {
		resp.RefreshToken = p.mintLocked(account, true, time.Time{})
	}
	writeJSON(w, http.StatusOK, resp)
}

func readForm(w http.ResponseWriter, r *http.Request) (url.Values, bool) {
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBody)
	if err := r.ParseForm(); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request")
		return nil, false
	}
	return r.PostForm, true
}

// clientAuthenticated accepts the client credentials in an HTTP Basic header,
// as RFC 6749 2.3.1 form-encodes them, or in the form. A client that presents
// no secret passes only where public is true.
func clientAuthenticated(r *http.Request, form url.Values, public bool) bool {
	id, secret := form.Get("client_id"), form.Get("client_secret")
	if user, pass, ok := r.BasicAuth(); ok {
		id, _ = url.QueryUnescape(user)
		secret, _ = url.QueryUnescape(pass)
	}
	if id != ClientID {
		return false
	}
	return secret == ClientSecret || secret == "" && public
}

func writeError(w http.ResponseWriter, status int, code string) {
	writeJSON(w, status, map[string]string{"error": code, "error_description": BodyMarker})
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}
