package main

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
)

const (
	e2eAuthorizeClientID    = "e2e-cli"
	e2eAuthorizeClientName  = "E2E CLI"
	e2eAuthorizeRedirectURI = "http://127.0.0.1/callback"
)

// e2eAuthorizeRun starts a seeded run whose public URL is its own listener, so
// the issuer and the metadata addresses name the run rather than the template's
// placeholder origin.
func e2eAuthorizeRun(t *testing.T) string {
	t.Helper()
	binary := e2eBinary(t)
	_, ports := startServing(t, func(ports []int) *process {
		backend := fmt.Sprintf("127.0.0.1:%d", ports[backendListener])
		root := t.TempDir()
		body := e2eConfigBody(t, root, backend, filepath.Join(root, "e2e.db"))
		config := writeConfigFile(t, body)
		seedE2E(t, binary, config)
		return startE2E(t, binary, config)
	})
	return fmt.Sprintf("http://127.0.0.1:%d", ports[backendListener])
}

func e2ePKCEPair(t *testing.T) (verifier, challenge string) {
	t.Helper()
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		t.Fatalf("drawing the PKCE verifier: %v", err)
	}
	verifier = base64.RawURLEncoding.EncodeToString(raw)
	sum := sha256.Sum256([]byte(verifier))
	return verifier, base64.RawURLEncoding.EncodeToString(sum[:])
}

// e2eBrowserSession signs in with a password and answers the client holding the
// browser session cookie, which the consent API requires.
func e2eBrowserSession(t *testing.T, base, identifier, password string) *http.Client {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatalf("building a cookie jar: %v", err)
	}
	client := &http.Client{Timeout: probeTimeout(), Jar: jar}
	start := send(t, client, http.MethodPost, base+"/api/v1/auth/flows", map[string]any{
		"method":   "password",
		"delivery": "session",
		"binding":  "cookie",
		"input":    map[string]string{"identifier": identifier, "password": password},
	}, nil)
	if start.status != http.StatusOK {
		t.Fatalf("starting the password login answered %d:\n%s", start.status, start.body)
	}
	answer := send(t, client, http.MethodPost, base+"/api/v1/auth/flows/answer",
		map[string]string{"step": "complete"}, nil)
	if answer.status != http.StatusOK {
		t.Fatalf("completing the password login answered %d:\n%s", answer.status, answer.body)
	}
	return client
}

// e2eAuthorizePending starts an authorization request and answers the pending
// request identifier the consent page reads.
func e2eAuthorizePending(t *testing.T, base, challenge, state string) string {
	t.Helper()
	query := url.Values{
		"response_type":         {"code"},
		"client_id":             {e2eAuthorizeClientID},
		"redirect_uri":          {e2eAuthorizeRedirectURI},
		"code_challenge":        {challenge},
		"code_challenge_method": {"S256"},
		"state":                 {state},
	}
	client := &http.Client{
		Timeout: probeTimeout(),
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	res, err := client.Get(base + "/api/v1/auth/authorize?" + query.Encode())
	if err != nil {
		t.Fatalf("GET the authorize endpoint: %v", err)
	}
	defer func() { _ = res.Body.Close() }()
	body, _ := io.ReadAll(res.Body)
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("the authorize endpoint answered %d, want 303:\n%s", res.StatusCode, body)
	}
	location, err := url.Parse(res.Header.Get("Location"))
	if err != nil {
		t.Fatalf("the authorize endpoint's Location is not a URL: %v", err)
	}
	request := location.Query().Get("request")
	if request == "" {
		t.Fatalf("the authorize endpoint sent the browser to %q without a pending request",
			res.Header.Get("Location"))
	}
	return request
}

// e2eApprove reads and approves a pending request and answers the client's
// redirect address.
func e2eApprove(t *testing.T, client *http.Client, base, request, tenant string) string {
	t.Helper()
	path := base + "/api/v1/auth/authorize/requests/" + request
	read := send(t, client, http.MethodGet, path, nil, nil)
	if read.status != http.StatusOK {
		t.Fatalf("reading the pending request answered %d:\n%s", read.status, read.body)
	}
	decision := map[string]any{"decision": "approve"}
	if tenant != "" {
		decision["tenant"] = tenant
	}
	answer := send(t, client, http.MethodPost, path, decision, nil)
	if answer.status != http.StatusOK {
		t.Fatalf("approving the pending request answered %d:\n%s", answer.status, answer.body)
	}
	var redirect struct {
		RedirectTo string `json:"redirect_to"`
	}
	if err := json.Unmarshal(answer.body, &redirect); err != nil {
		t.Fatalf("the approval answer is not JSON: %v\n%s", err, answer.body)
	}
	if redirect.RedirectTo == "" {
		t.Fatalf("the approval answer carries no redirect address:\n%s", answer.body)
	}
	return redirect.RedirectTo
}

func e2eRedirectCode(t *testing.T, redirectTo string) string {
	t.Helper()
	u, err := url.Parse(redirectTo)
	if err != nil {
		t.Fatalf("the redirect address is not a URL: %v", err)
	}
	params := u.Query()
	if refused := params.Get("error"); refused != "" {
		t.Fatalf("the client was refused with %q at %s", refused, redirectTo)
	}
	code := params.Get("code")
	if code == "" {
		t.Fatalf("the redirect address carries no code: %s", redirectTo)
	}
	return code
}

// e2eRedeem posts a token-endpoint form and answers its status and body.
func e2eRedeem(t *testing.T, base string, form url.Values) (int, []byte) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, base+"/api/v1/auth/token",
		strings.NewReader(form.Encode()))
	if err != nil {
		t.Fatalf("building the token request: %v", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := (&http.Client{Timeout: probeTimeout()}).Do(req)
	if err != nil {
		t.Fatalf("POST the token endpoint: %v", err)
	}
	defer func() { _ = res.Body.Close() }()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatalf("reading the token answer: %v", err)
	}
	return res.StatusCode, body
}

func e2eTokenError(t *testing.T, status int, body []byte) string {
	t.Helper()
	if status != http.StatusBadRequest {
		t.Fatalf("the token endpoint answered %d, want 400:\n%s", status, body)
	}
	var answer struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal(body, &answer); err != nil {
		t.Fatalf("the token failure is not JSON: %v\n%s", err, body)
	}
	return answer.Error
}

func e2eCodeForm(code, verifier string) url.Values {
	return url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {e2eAuthorizeRedirectURI},
		"client_id":     {e2eAuthorizeClientID},
		"code_verifier": {verifier},
	}
}

// TestE2EAnImpersonatedSessionCannotDecide holds that the consent API refuses an
// impersonating identity, so the client receives no code and no token.
func TestE2EAnImpersonatedSessionCannotDecide(t *testing.T) {
	t.Parallel()
	base, operator := e2eRecordsServer(t)
	operatorAuth := map[string]string{"Authorization": "Bearer " + operator}
	member := e2eAccountID(t, base, operatorAuth, "username", e2eTargetIdentifier)

	_, challenge := e2ePKCEPair(t)
	request := e2eAuthorizePending(t, base, challenge, "state-impersonated")

	started := send(t, &http.Client{Timeout: probeTimeout()}, http.MethodPost,
		base+"/api/v1/auth/impersonation", map[string]any{
			"account": member, "tenant": e2eTargetTenant, "reason": "a support case",
		}, operatorAuth)
	if started.status != http.StatusOK {
		t.Fatalf("starting the impersonation answered %d:\n%s", started.status, started.body)
	}
	var answer struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.Unmarshal(started.body, &answer); err != nil || answer.AccessToken == "" {
		t.Fatalf("the impersonation start answered no access token: %v\n%s", err, started.body)
	}
	impersonating := map[string]string{"Authorization": "Bearer " + answer.AccessToken}
	me := send(t, &http.Client{Timeout: probeTimeout()}, http.MethodGet, base+"/api/v1/auth/me",
		nil, impersonating)
	if me.status != http.StatusOK {
		t.Fatalf("the impersonation token did not work on /me with %d:\n%s", me.status, me.body)
	}
	path := base + "/api/v1/auth/authorize/requests/" + request

	read := send(t, &http.Client{Timeout: probeTimeout()}, http.MethodGet, path, nil, impersonating)
	if read.status != http.StatusUnauthorized {
		t.Errorf("an impersonating identity read the pending request with %d, want 401:\n%s",
			read.status, read.body)
	}
	decided := send(t, &http.Client{Timeout: probeTimeout()}, http.MethodPost, path,
		map[string]any{"decision": "approve"}, impersonating)
	if decided.status != http.StatusUnauthorized {
		t.Errorf("an impersonating identity decided the request with %d, want 401:\n%s",
			decided.status, decided.body)
	}
	if containsJSON(decided.body, "redirect_to") {
		t.Errorf("the refused decision still answered a redirect address:\n%s", decided.body)
	}
}

// TestE2EACodeIsRedeemedOnceAndOnlyWithItsVerifier holds the code grant's
// one-time rule: a wrong verifier spends the code, a second redemption is
// refused, and the first redemption's tokens stop being accepted.
func TestE2EACodeIsRedeemedOnceAndOnlyWithItsVerifier(t *testing.T) {
	t.Parallel()
	base := e2eAuthorizeRun(t)
	session := e2eBrowserSession(t, base, e2eTargetIdentifier, e2eTargetPassword)

	verifier, challenge := e2ePKCEPair(t)
	spent := e2eRedirectCode(t, e2eApprove(t, session, base,
		e2eAuthorizePending(t, base, challenge, "state-spent"), e2eTargetTenant))
	_, wrong := e2ePKCEPair(t)
	wrongStatus, wrongBody := e2eRedeem(t, base, e2eCodeForm(spent, wrong))
	if got := e2eTokenError(t, wrongStatus, wrongBody); got != "invalid_grant" {
		t.Errorf("redeeming with the wrong verifier failed with %q, want invalid_grant", got)
	}
	spentStatus, spentBody := e2eRedeem(t, base, e2eCodeForm(spent, verifier))
	if got := e2eTokenError(t, spentStatus, spentBody); got != "invalid_grant" {
		t.Errorf("redeeming a code whose wrong verifier spent it failed with %q, want invalid_grant", got)
	}

	verifier, challenge = e2ePKCEPair(t)
	code := e2eRedirectCode(t, e2eApprove(t, session, base,
		e2eAuthorizePending(t, base, challenge, "state-reused"), e2eTargetTenant))
	status, body := e2eRedeem(t, base, e2eCodeForm(code, verifier))
	if status != http.StatusOK {
		t.Fatalf("redeeming the code answered %d:\n%s", status, body)
	}
	var issued struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
	}
	if err := json.Unmarshal(body, &issued); err != nil {
		t.Fatalf("the token answer is not JSON: %v\n%s", err, body)
	}
	if issued.AccessToken == "" || issued.RefreshToken == "" {
		t.Fatalf("the redemption issued no token pair:\n%s", body)
	}
	before := send(t, &http.Client{Timeout: probeTimeout()}, http.MethodGet, base+"/api/v1/auth/me",
		nil, map[string]string{"Authorization": "Bearer " + issued.AccessToken})
	if before.status != http.StatusOK {
		t.Fatalf("the first redemption's access token did not work before the reuse with %d:\n%s",
			before.status, before.body)
	}

	reusedStatus, reusedBody := e2eRedeem(t, base, e2eCodeForm(code, verifier))
	if got := e2eTokenError(t, reusedStatus, reusedBody); got != "invalid_grant" {
		t.Errorf("redeeming the code a second time failed with %q, want invalid_grant", got)
	}

	me := send(t, &http.Client{Timeout: probeTimeout()}, http.MethodGet, base+"/api/v1/auth/me",
		nil, map[string]string{"Authorization": "Bearer " + issued.AccessToken})
	if me.status != http.StatusUnauthorized {
		t.Errorf("the first redemption's access token was still accepted with %d, want 401:\n%s",
			me.status, me.body)
	}
	refresh := url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {issued.RefreshToken},
		"client_id":     {e2eAuthorizeClientID},
	}
	refreshStatus, refreshBody := e2eRedeem(t, base, refresh)
	if got := e2eTokenError(t, refreshStatus, refreshBody); got != "invalid_grant" {
		t.Errorf("the first redemption's refresh token was accepted with %q, want invalid_grant", got)
	}
}

// TestE2ETheMetadataIsServedFromTheBackendListener holds that anonymous reads of
// both discovery documents answer the account endpoint's JSON, never the bundle.
func TestE2ETheMetadataIsServedFromTheBackendListener(t *testing.T) {
	t.Parallel()
	base := e2eAuthorizeRun(t)
	// The template's public URL keeps the localhost host its WebAuthn relying
	// party is bound to, and follows the run's port.
	publicURL := strings.Replace(base, "127.0.0.1", "localhost", 1)

	server := getRaw(t, base+"/.well-known/oauth-authorization-server")
	if server.status != http.StatusOK {
		t.Fatalf("the authorization server metadata answered %d:\n%s", server.status, server.body)
	}
	if contentType := server.header.Get("Content-Type"); !strings.Contains(contentType, "application/json") {
		t.Errorf("the authorization server metadata's Content-Type is %q, want JSON", contentType)
	}
	if cache := server.header.Get("Cache-Control"); cache != "public, max-age=300" {
		t.Errorf("the authorization server metadata's Cache-Control is %q, want public, max-age=300", cache)
	}
	var metadata struct {
		Issuer                            string   `json:"issuer"`
		AuthorizationEndpoint             string   `json:"authorization_endpoint"`
		TokenEndpoint                     string   `json:"token_endpoint"`
		GrantTypesSupported               []string `json:"grant_types_supported"`
		ClientIDMetadataDocumentSupported bool     `json:"client_id_metadata_document_supported"`
	}
	if err := json.Unmarshal(server.body, &metadata); err != nil {
		t.Fatalf("the authorization server metadata is not JSON: %v\n%s", err, server.body)
	}
	if metadata.Issuer != publicURL {
		t.Errorf("issuer = %q, want the run's public URL %q", metadata.Issuer, publicURL)
	}
	if want := publicURL + "/api/v1/auth/authorize"; metadata.AuthorizationEndpoint != want {
		t.Errorf("authorization_endpoint = %q, want %q", metadata.AuthorizationEndpoint, want)
	}
	if want := publicURL + "/api/v1/auth/token"; metadata.TokenEndpoint != want {
		t.Errorf("token_endpoint = %q, want %q", metadata.TokenEndpoint, want)
	}
	if !containsString(metadata.GrantTypesSupported, "authorization_code") {
		t.Errorf("grant_types_supported = %v, want authorization_code among them",
			metadata.GrantTypesSupported)
	}
	if metadata.ClientIDMetadataDocumentSupported {
		t.Error("client_id_metadata_document_supported is true, and the template leaves the setting off")
	}

	resource := getRaw(t, base+"/.well-known/oauth-protected-resource")
	if resource.status != http.StatusOK {
		t.Fatalf("the protected resource metadata answered %d:\n%s", resource.status, resource.body)
	}
	var protected struct {
		Resource             string   `json:"resource"`
		AuthorizationServers []string `json:"authorization_servers"`
		BearerMethods        []string `json:"bearer_methods_supported"`
	}
	if err := json.Unmarshal(resource.body, &protected); err != nil {
		t.Fatalf("the protected resource metadata is not JSON: %v\n%s", err, resource.body)
	}
	if protected.Resource != publicURL {
		t.Errorf("resource = %q, want the audience origin %q", protected.Resource, publicURL)
	}
	if len(protected.AuthorizationServers) != 1 || protected.AuthorizationServers[0] != publicURL {
		t.Errorf("authorization_servers = %v, want [%q]", protected.AuthorizationServers, publicURL)
	}
	if len(protected.BearerMethods) != 1 || protected.BearerMethods[0] != "header" {
		t.Errorf("bearer_methods_supported = %v, want [header]", protected.BearerMethods)
	}

	nested := getRaw(t, base+"/.well-known/oauth-protected-resource/some/path")
	if nested.status != http.StatusOK {
		t.Fatalf("a nested protected resource path answered %d:\n%s", nested.status, nested.body)
	}
	var nestedDocument struct {
		Resource string `json:"resource"`
	}
	if err := json.Unmarshal(nested.body, &nestedDocument); err != nil {
		t.Fatalf("the nested protected resource document is not JSON: %v\n%s", err, nested.body)
	}
	if want := publicURL + "/some/path"; nestedDocument.Resource != want {
		t.Errorf("the nested document's resource = %q, want %q", nestedDocument.Resource, want)
	}

	if other := getRaw(t, base+"/.well-known/another-document"); other.status != http.StatusNotFound {
		t.Errorf("another well-known path answered %d, want 404", other.status)
	}
}

// TestE2ETheAuthorizeTemplateRegistersTheClient holds the e2e template's
// effective authn.authorize values: the one registered client and the two
// outbound switches off.
func TestE2ETheAuthorizeTemplateRegistersTheClient(t *testing.T) {
	t.Parallel()
	var authorize struct {
		Clients []struct {
			ID           string   `config:"id"`
			Name         string   `config:"name"`
			RedirectURIs []string `config:"redirect-uris"`
		} `config:"clients"`
		AllowLoopback bool   `config:"allow-loopback"`
		RootCAFile    string `config:"root-ca-file"`
	}
	readEffective(t, "e2e/config.yaml", "file:e2e/config.yaml", "authn.authorize", &authorize)
	if len(authorize.Clients) != 1 {
		t.Fatalf("the template registers %d clients, want one: %+v", len(authorize.Clients), authorize.Clients)
	}
	client := authorize.Clients[0]
	if client.ID != e2eAuthorizeClientID || client.Name != e2eAuthorizeClientName {
		t.Errorf("the template's client is %+v, want %s / %s",
			client, e2eAuthorizeClientID, e2eAuthorizeClientName)
	}
	if len(client.RedirectURIs) != 1 || client.RedirectURIs[0] != e2eAuthorizeRedirectURI {
		t.Errorf("the template's redirect URIs are %v, want [%s]",
			client.RedirectURIs, e2eAuthorizeRedirectURI)
	}
	if authorize.AllowLoopback {
		t.Error("the template turns the loopback switch on, and a deployment keeps it off")
	}
	if authorize.RootCAFile != "" {
		t.Errorf("the template names the root CA file %q, and a deployment leaves it empty",
			authorize.RootCAFile)
	}
}
