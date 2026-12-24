package main

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/authz"
	"github.com/vislake/speed/pkg/core/coretest"
)

const (
	e2eTokenExchangeGrant    = "urn:ietf:params:oauth:grant-type:token-exchange"
	e2eSubjectTokenJWT       = "urn:ietf:params:oauth:token-type:jwt"
	e2eIssuedAccessTokenType = "urn:ietf:params:oauth:token-type:access_token"
	e2eWorkloadAudience      = "speed"

	e2eWorkloadServiceDisplayName = "workload-service"
	e2eSecondTenant               = "globex"
)

// The template blocks the workload cases replace with their own values.
const (
	e2eWorkloadSeamsBlock = `  workload:
    allow-loopback: false
    root-ca-file: ""
    issuers: []`

	e2eWorkloadBindingsBlock = `  workload:
    bindings: []`

	e2eWorkloadAcmeSeedBlock = `    - name: acme
      admins:
        - member`
)

// TestE2EWorkloadExchangeTrustsOnlyTheDeclaredIssuer holds REQ-programmatic-access-008: a token from a
// declared issuer with a declared audience is exchanged, while a token from an undeclared issuer, with
// a disjoint audience, expired or signed by a key outside the key set is refused, and the audit rows
// name the rejection class.
func TestE2EWorkloadExchangeTrustsOnlyTheDeclaredIssuer(t *testing.T) {
	t.Parallel()
	declared := newLocalWorkloadIssuer(t)
	undeclared := newLocalWorkloadIssuer(t)

	binary := e2eBinary(t)
	var operatorToken string
	serve, ports := startServing(t, func(ports []int) *process {
		root := t.TempDir()
		configPath := filepath.Join(root, "e2e.yaml")
		config := "file://" + configPath
		base := fmt.Sprintf("http://127.0.0.1:%d", ports[backendListener])
		writeConfig := func(bindings string) {
			body := e2eConfigBody(t, root, fmt.Sprintf("127.0.0.1:%d", ports[backendListener]),
				filepath.Join(root, "e2e.db"))
			body = replaceWorkloadBlock(t, body, e2eWorkloadSeamsBlock, workloadSeams(t, declared))
			body = replaceWorkloadBlock(t, body, e2eWorkloadBindingsBlock, bindings)
			if err := os.WriteFile(configPath, []byte(body), 0o600); err != nil {
				t.Fatalf("writing the case's configuration: %v", err)
			}
		}
		writeConfig("  workload:\n    bindings: []")
		seedE2E(t, binary, config)
		secret := seedE2EOperatorFactors(t, configPath)
		first := startE2E(t, binary, config)
		if err := first.waitReadyErr(startLimit()); err != nil {
			if first.bindFailure() {
				return first
			}
			first.stop(t)
			t.Fatalf("starting the first process: %v\n%s\n%s", err, first.output(), first.stderr())
		}
		operatorToken = signInWithTOTP(t, base, e2eOperatorUsername, e2eOperatorPassword, secret)
		serviceID := e2eCreatePlatformServiceAccount(t, base,
			map[string]string{"Authorization": "Bearer " + operatorToken}, e2eWorkloadServiceDisplayName)
		first.stop(t)
		writeConfig(fmt.Sprintf(`  workload:
    bindings:
      - issuer: %q
        claims:
          role: worker
        account: %q`, declared.issuer, serviceID))
		return startE2E(t, binary, config)
	})

	base := fmt.Sprintf("http://127.0.0.1:%d", ports[backendListener])
	operator := map[string]string{"Authorization": "Bearer " + operatorToken}

	expiry := time.Now().Add(time.Hour)
	subject := "repo:example/owner/repo:ref:refs/heads/main"
	for _, c := range []struct {
		name string
		mint func() string
	}{
		{"an RS256 token", func() string {
			return declared.mint(t, workloadToken{
				Algorithm: workloadIssuerRS256, KeyID: workloadIssuerRSAKeyID, Subject: subject,
				Audience: []string{e2eWorkloadAudience}, ExpiresAt: expiry,
				Claims: map[string]any{"role": "worker"},
			})
		}},
		{"an ES256 token", func() string {
			return declared.mint(t, workloadToken{
				Algorithm: workloadIssuerES256, KeyID: workloadIssuerECKeyID, Subject: subject,
				Audience: []string{e2eWorkloadAudience}, ExpiresAt: expiry,
				Claims: map[string]any{"role": "worker"},
			})
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			answer := e2eWorkloadExchange(t, base, c.mint())
			if answer.status != http.StatusOK {
				t.Fatalf("the exchange answered %d, want 200:\n%s", answer.status, answer.body)
			}
			reply := decodeWorkloadReply(t, answer.body)
			if reply["access_token"] == "" {
				t.Errorf("the exchange answered no access token: %s", answer.body)
			}
			if reply["issued_token_type"] != e2eIssuedAccessTokenType {
				t.Errorf("issued_token_type = %v, want %q", reply["issued_token_type"], e2eIssuedAccessTokenType)
			}
		})
	}

	refusals := []struct {
		name string
		mint func() string
	}{
		{"an undeclared issuer", func() string {
			return undeclared.mint(t, workloadToken{
				Algorithm: workloadIssuerRS256, KeyID: workloadIssuerRSAKeyID, Subject: subject,
				Audience: []string{e2eWorkloadAudience}, ExpiresAt: expiry,
				Claims: map[string]any{"role": "worker"},
			})
		}},
		{"a disjoint audience", func() string {
			return declared.mint(t, workloadToken{
				Algorithm: workloadIssuerRS256, KeyID: workloadIssuerRSAKeyID, Subject: subject,
				Audience: []string{"another-audience"}, ExpiresAt: expiry,
				Claims: map[string]any{"role": "worker"},
			})
		}},
		{"an expired token", func() string {
			return declared.mint(t, workloadToken{
				Algorithm: workloadIssuerRS256, KeyID: workloadIssuerRSAKeyID, Subject: subject,
				Audience: []string{e2eWorkloadAudience}, ExpiresAt: time.Now().Add(-time.Hour),
				Claims: map[string]any{"role": "worker"},
			})
		}},
		{"a key outside the key set", func() string {
			return declared.mintFromAnUnpublishedKey(t, workloadToken{
				Algorithm: workloadIssuerRS256, Subject: subject,
				Audience: []string{e2eWorkloadAudience}, ExpiresAt: expiry,
				Claims: map[string]any{"role": "worker"},
			})
		}},
	}
	for _, c := range refusals {
		t.Run(c.name, func(t *testing.T) {
			assertExchangeRefused(t, e2eWorkloadExchange(t, base, c.mint()))
		})
	}

	assertWorkloadDiagnostic(t, serve, "authn.workload.allow-loopback is on")
	assertWorkloadAudit(t, base, operator, map[string]int{"success": 2, "issuer": 1, "token": 3},
		declared.issuer, subject)
}

// TestE2ERunWithoutIssuersRefusesTheExchange holds that a run over the unmodified
// end-to-end template answers unsupported_grant_type and reports the exchange disabled.
func TestE2ERunWithoutIssuersRefusesTheExchange(t *testing.T) {
	t.Parallel()
	binary := e2eBinary(t)
	serve, ports := startServing(t, func(ports []int) *process {
		config := "file://" + e2eConfig(t, fmt.Sprintf("127.0.0.1:%d", ports[backendListener]))
		seedE2E(t, binary, config)
		return startE2E(t, binary, config)
	})

	base := fmt.Sprintf("http://127.0.0.1:%d", ports[backendListener])
	assertExchangeRefusedWith(t, e2eWorkloadExchange(t, base, "header.payload.signature"), "unsupported_grant_type")
	assertWorkloadDiagnostic(t, serve, `module "authn.workload" is not enabled`)
	assertWorkloadDiagnostic(t, serve, "declares no issuer")
}

// TestE2EWorkloadTokenCarriesTheHostsDecision holds REQ-programmatic-access-009: the token names
// the host's service account and carries the bound facts, reads a tenant-scoped route in the bound
// tenant even where multi-factor is required, is refused in another tenant, and the host's
// rejections land as audit rows.
func TestE2EWorkloadTokenCarriesTheHostsDecision(t *testing.T) {
	t.Parallel()
	declared := newLocalWorkloadIssuer(t)

	binary := e2eBinary(t)
	var operatorToken, serviceID string
	_, ports := startServing(t, func(ports []int) *process {
		root := t.TempDir()
		configPath := filepath.Join(root, "e2e.yaml")
		config := "file://" + configPath
		base := fmt.Sprintf("http://127.0.0.1:%d", ports[backendListener])
		writeConfig := func(bindings string) {
			body := e2eConfigBody(t, root, fmt.Sprintf("127.0.0.1:%d", ports[backendListener]),
				filepath.Join(root, "e2e.db"))
			body = replaceWorkloadBlock(t, body, e2eWorkloadSeamsBlock, workloadSeams(t, declared))
			body = replaceWorkloadBlock(t, body, e2eWorkloadBindingsBlock, bindings)
			body = replaceWorkloadBlock(t, body, e2eWorkloadAcmeSeedBlock, `    - name: acme
      admins:
        - member
    - name: globex
      admins:
        - operator@demo.test
      settings:
        - key: "tenant.admission.require-mfa"
          value: "true"`)
			if err := os.WriteFile(configPath, []byte(body), 0o600); err != nil {
				t.Fatalf("writing the case's configuration: %v", err)
			}
		}
		writeConfig("  workload:\n    bindings: []")
		seedE2E(t, binary, config)
		secret := seedE2EOperatorFactors(t, configPath)
		first := startE2E(t, binary, config)
		if err := first.waitReadyErr(startLimit()); err != nil {
			if first.bindFailure() {
				return first
			}
			first.stop(t)
			t.Fatalf("starting the first process: %v\n%s\n%s", err, first.output(), first.stderr())
		}
		operatorToken = signInWithTOTP(t, base, e2eOperatorUsername, e2eOperatorPassword, secret)
		operatorHeaders := map[string]string{"Authorization": "Bearer " + operatorToken}
		memberID := e2eAccountID(t, base, operatorHeaders, "username", e2eTargetIdentifier)
		serviceID = e2eCreateTenantServiceAccount(t, base, withTenant(operatorHeaders, e2eSecondTenant),
			e2eSecondTenant, e2eWorkloadServiceDisplayName)
		first.stop(t)
		writeConfig(fmt.Sprintf(`  workload:
    bindings:
      - issuer: %q
        claims:
          role: worker
        account: %q
        attributes:
          repository: repository
      - issuer: %q
        claims:
          role: human
        account: %q`, declared.issuer, serviceID,
			declared.issuer, memberID))
		return startE2E(t, binary, config)
	})

	base := fmt.Sprintf("http://127.0.0.1:%d", ports[backendListener])
	client := &http.Client{Timeout: probeTimeout()}
	operator := map[string]string{"Authorization": "Bearer " + operatorToken}
	e2eBindTenantAdmin(t, base, operator, e2eSecondTenant, serviceID)

	const repository = "example/owner/repo"
	valid := declared.mint(t, workloadToken{
		Algorithm: workloadIssuerES256, KeyID: workloadIssuerECKeyID,
		Subject:  "repo:example/owner/repo:ref:refs/heads/main",
		Audience: []string{e2eWorkloadAudience}, ExpiresAt: time.Now().Add(time.Hour),
		Claims: map[string]any{"role": "worker", "repository": repository},
	})
	answer := e2eWorkloadExchange(t, base, valid)
	if answer.status != http.StatusOK {
		t.Fatalf("the exchange answered %d, want 200:\n%s", answer.status, answer.body)
	}
	reply := decodeWorkloadReply(t, answer.body)
	access, _ := reply["access_token"].(string)
	if access == "" {
		t.Fatalf("the exchange answered no access token: %s", answer.body)
	}
	if reply["issued_token_type"] != e2eIssuedAccessTokenType {
		t.Errorf("issued_token_type = %v, want %q", reply["issued_token_type"], e2eIssuedAccessTokenType)
	}
	expires, ok := reply["expires_in"].(float64)
	if !ok || expires <= 0 || expires > 3600 {
		t.Errorf("expires_in = %v, want a positive value of at most 3600", reply["expires_in"])
	}
	if _, present := reply["refresh_token"]; present {
		t.Errorf("the exchange issued a refresh token, which a workload access must not carry: %s", answer.body)
	}
	if got := accessTokenTenant(t, access); got != e2eSecondTenant {
		t.Errorf("the access token's tenant claim is %q, want the service account's owning tenant %q",
			got, e2eSecondTenant)
	}

	auth := map[string]string{"Authorization": "Bearer " + access}
	me := send(t, client, http.MethodGet, base+"/api/v1/auth/me", nil, auth)
	if me.status != http.StatusOK {
		t.Fatalf("GET /api/v1/auth/me with the workload token answered %d:\n%s", me.status, me.body)
	}
	var profile struct {
		AccountID string `json:"account_id"`
		Kind      string `json:"kind"`
	}
	if err := json.Unmarshal(me.body, &profile); err != nil {
		t.Fatalf("the profile is not JSON: %v\n%s", err, me.body)
	}
	if profile.AccountID != serviceID || profile.Kind != "service" {
		t.Errorf("the workload token acts as %q (%s), want the service account %q", profile.AccountID, profile.Kind, serviceID)
	}

	contextAnswer := send(t, client, http.MethodGet,
		base+"/api/v1/tenants/"+e2eSecondTenant+"/demo/context", nil, withTenant(auth, e2eSecondTenant))
	if contextAnswer.status != http.StatusOK {
		t.Fatalf("the workload token was refused the context in its bound tenant with %d:\n%s",
			contextAnswer.status, contextAnswer.body)
	}
	var contextBody struct {
		Tenant     string            `json:"tenant"`
		AccountID  string            `json:"account_id"`
		Attributes map[string]string `json:"attributes"`
	}
	if err := json.Unmarshal(contextAnswer.body, &contextBody); err != nil {
		t.Fatalf("the context answer is not JSON: %v\n%s", err, contextAnswer.body)
	}
	if contextBody.Tenant != e2eSecondTenant || contextBody.AccountID != serviceID {
		t.Errorf("the context answer names tenant %q and account %q, want %q and %q",
			contextBody.Tenant, contextBody.AccountID, e2eSecondTenant, serviceID)
	}
	if got := contextBody.Attributes["authn.workload.repository"]; got != repository {
		t.Errorf("the bound fact reads back as %q, want %q (all: %v)", got, repository, contextBody.Attributes)
	}

	// The bound tenant carries require-mfa; a workload identity is spared the
	// strength requirement, so the profile route answers.
	profileInTenant := send(t, client, http.MethodGet, base+"/api/v1/tenants/"+e2eSecondTenant+"/profile",
		nil, withTenant(auth, e2eSecondTenant))
	if profileInTenant.status != http.StatusOK {
		t.Errorf("the workload token was refused the bound tenant's profile with %d:\n%s",
			profileInTenant.status, profileInTenant.body)
	}
	// The account belongs only to its owning tenant, so another tenant is a 404.
	otherTenant := send(t, client, http.MethodGet, base+"/api/v1/tenants/"+e2eTargetTenant+"/profile",
		nil, withTenant(auth, e2eTargetTenant))
	if otherTenant.status != http.StatusNotFound {
		t.Errorf("the workload token entered the other tenant with %d, want a 404:\n%s",
			otherTenant.status, otherTenant.body)
	}

	unmatched := declared.mint(t, workloadToken{
		Algorithm: workloadIssuerRS256, KeyID: workloadIssuerRSAKeyID,
		Subject:  "repo:example/owner/repo:ref:refs/heads/main",
		Audience: []string{e2eWorkloadAudience}, ExpiresAt: time.Now().Add(time.Hour),
		Claims: map[string]any{"role": "nobody"},
	})
	assertExchangeRefused(t, e2eWorkloadExchange(t, base, unmatched))

	asUser := declared.mint(t, workloadToken{
		Algorithm: workloadIssuerRS256, KeyID: workloadIssuerRSAKeyID,
		Subject:  "repo:example/owner/repo:ref:refs/heads/main",
		Audience: []string{e2eWorkloadAudience}, ExpiresAt: time.Now().Add(time.Hour),
		Claims: map[string]any{"role": "human"},
	})
	assertExchangeRefused(t, e2eWorkloadExchange(t, base, asUser))

	disabled := send(t, client, http.MethodPost, base+"/api/v1/system/auth/accounts/"+serviceID+"/status",
		map[string]any{"status": "disabled"}, operator)
	if disabled.status != http.StatusNoContent && disabled.status != http.StatusOK {
		t.Fatalf("disabling the service account answered %d:\n%s", disabled.status, disabled.body)
	}
	afterDisable := declared.mint(t, workloadToken{
		Algorithm: workloadIssuerRS256, KeyID: workloadIssuerRSAKeyID,
		Subject:  "repo:example/owner/repo:ref:refs/heads/main",
		Audience: []string{e2eWorkloadAudience}, ExpiresAt: time.Now().Add(time.Hour),
		Claims: map[string]any{"role": "worker", "repository": repository},
	})
	assertExchangeRefused(t, e2eWorkloadExchange(t, base, afterDisable))

	assertWorkloadAudit(t, base, operator, map[string]int{"success": 1, "rejected": 1, "account": 2},
		declared.issuer, "repo:example/owner/repo:ref:refs/heads/main")
}

func workloadSeams(t *testing.T, issuer *localWorkloadIssuer) string {
	t.Helper()
	return fmt.Sprintf(`  workload:
    allow-loopback: true
    root-ca-file: %q
    issuers:
      - issuer: %q
        audiences: [%q]
        algorithms: ["RS256", "ES256"]`, issuer.rootCAFile(t), issuer.issuer, e2eWorkloadAudience)
}

func replaceWorkloadBlock(t *testing.T, body, old, new string) string {
	t.Helper()
	if !strings.Contains(body, old) {
		t.Fatalf("the e2e configuration holds no %q to replace", old)
	}
	return strings.Replace(body, old, new, 1)
}

// e2eWorkloadExchange posts the token-exchange form to the token endpoint.
func e2eWorkloadExchange(t *testing.T, base, identityToken string) response {
	t.Helper()
	form := url.Values{
		"grant_type":           {e2eTokenExchangeGrant},
		"subject_token":        {identityToken},
		"subject_token_type":   {e2eSubjectTokenJWT},
		"requested_token_type": {e2eIssuedAccessTokenType},
	}
	req, err := http.NewRequest(http.MethodPost, base+"/api/v1/auth/token", strings.NewReader(form.Encode()))
	if err != nil {
		t.Fatalf("building the token-exchange request: %v", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := (&http.Client{Timeout: probeTimeout()}).Do(req)
	if err != nil {
		t.Fatalf("posting the token-exchange form: %v", err)
	}
	defer func() { _ = res.Body.Close() }()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatalf("reading the token endpoint's answer: %v", err)
	}
	return response{status: res.StatusCode, body: body}
}

func accessTokenTenant(t *testing.T, token string) string {
	t.Helper()
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		t.Fatalf("the access token has %d parts, want 3", len(parts))
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		t.Fatalf("decoding the access token's payload: %v", err)
	}
	var claims struct {
		Tenant string `json:"tenant"`
	}
	if err := json.Unmarshal(payload, &claims); err != nil {
		t.Fatalf("reading the access token's claims: %v", err)
	}
	return claims.Tenant
}

func decodeWorkloadReply(t *testing.T, body []byte) map[string]any {
	t.Helper()
	var reply map[string]any
	if err := json.Unmarshal(body, &reply); err != nil {
		t.Fatalf("the token endpoint's answer is not JSON: %v\n%s", err, body)
	}
	return reply
}

// assertExchangeRefused holds a refusal's status, its machine-readable code and
// the absence of a description.
func assertExchangeRefused(t *testing.T, answer response) {
	t.Helper()
	assertExchangeRefusedWith(t, answer, "invalid_request")
}

func assertExchangeRefusedWith(t *testing.T, answer response, want string) {
	t.Helper()
	if answer.status != http.StatusBadRequest {
		t.Fatalf("the exchange answered %d, want 400:\n%s", answer.status, answer.body)
	}
	reply := decodeWorkloadReply(t, answer.body)
	if reply["error"] != want {
		t.Errorf("the exchange answered error %v, want %q:\n%s", reply["error"], want, answer.body)
	}
	if _, present := reply["error_description"]; present {
		t.Errorf("the refusal carries an error_description:\n%s", answer.body)
	}
}

func assertWorkloadDiagnostic(t *testing.T, serve *process, want string) {
	t.Helper()
	if combined := serve.output() + "\n" + serve.stderr(); !strings.Contains(combined, want) {
		t.Errorf("the run reports no %q:\n%s", want, combined)
	}
}

type e2eWorkloadAuditRow struct {
	Action  string            `json:"action"`
	Outcome string            `json:"outcome"`
	Detail  map[string]string `json:"detail"`
}

// assertWorkloadAudit waits until the exchange's audit rows carry exactly the
// outcomes the case expects, and holds each verified row's issuer and subject to
// the token's.
func assertWorkloadAudit(t *testing.T, base string, operator map[string]string, want map[string]int,
	issuer, subject string,
) {
	t.Helper()
	total := 0
	for _, count := range want {
		total += count
	}
	deadline := time.Now().Add(coretest.Scale(30 * time.Second))
	var rows []e2eWorkloadAuditRow
	for time.Now().Before(deadline) {
		read := send(t, &http.Client{Timeout: probeTimeout()}, http.MethodGet,
			base+"/api/v1/system/audit/records?action=authn.workload.exchange&limit=200", nil, operator)
		if read.status != http.StatusOK {
			t.Fatalf("reading the exchange audit rows answered %d:\n%s", read.status, read.body)
		}
		var page struct {
			Entries []e2eWorkloadAuditRow `json:"entries"`
		}
		if err := json.Unmarshal(read.body, &page); err != nil {
			t.Fatalf("the audit page is not JSON: %v\n%s", err, read.body)
		}
		rows = page.Entries
		if auditOutcomesReached(rows, want, total) {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	got := map[string]int{}
	for _, entry := range rows {
		got[entry.Outcome]++
		if !workloadVerifiedOutcome(entry.Outcome) {
			continue
		}
		if entry.Detail["issuer"] != issuer || entry.Detail["subject"] != subject {
			t.Errorf("an exchange audit row with outcome %q carries detail %v, want issuer %q and subject %q",
				entry.Outcome, entry.Detail, issuer, subject)
		}
	}
	if len(rows) != total {
		t.Errorf("the exchange audit holds %d row(s), want exactly %d (all: %v)", len(rows), total, got)
	}
	for outcome, count := range want {
		if got[outcome] != count {
			t.Errorf("the exchange audit rows hold %d %q row(s), want exactly %d (all: %v)",
				got[outcome], outcome, count, got)
		}
	}
}

// workloadVerifiedOutcome reports whether the exchange recorded this outcome
// after the identity token verified, which is when the workload module attaches
// the issuer and subject to the row. An undeclared issuer and a token refused by
// verification precede that point and carry no detail.
func workloadVerifiedOutcome(outcome string) bool {
	switch outcome {
	case "success", "rejected", "account":
		return true
	default:
		return false
	}
}

func auditOutcomesReached(rows []e2eWorkloadAuditRow, want map[string]int, total int) bool {
	if len(rows) != total {
		return false
	}
	got := map[string]int{}
	for _, entry := range rows {
		got[entry.Outcome]++
	}
	for outcome, count := range want {
		if got[outcome] != count {
			return false
		}
	}
	return true
}

func e2eCreatePlatformServiceAccount(t *testing.T, base string, headers map[string]string, displayName string) string {
	t.Helper()
	created := send(t, &http.Client{Timeout: probeTimeout()}, http.MethodPost,
		base+"/api/v1/system/auth/service-accounts", map[string]any{"display_name": displayName}, headers)
	if created.status != http.StatusCreated {
		t.Fatalf("creating the platform service account %q answered %d:\n%s", displayName, created.status, created.body)
	}
	var answer struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(created.body, &answer); err != nil {
		t.Fatalf("the create answer is not JSON: %v\n%s", err, created.body)
	}
	if answer.ID == "" {
		t.Fatalf("the create answer carries no account identifier:\n%s", created.body)
	}
	return answer.ID
}

func e2eCreateTenantServiceAccount(t *testing.T, base string, headers map[string]string, tenantName, displayName string) string {
	t.Helper()
	created := send(t, &http.Client{Timeout: probeTimeout()}, http.MethodPost,
		base+"/api/v1/tenants/"+tenantName+"/service-accounts", map[string]any{"display_name": displayName},
		withTenant(headers, tenantName))
	if created.status != http.StatusCreated {
		t.Fatalf("creating the tenant service account %q in %q answered %d:\n%s",
			displayName, tenantName, created.status, created.body)
	}
	var answer struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(created.body, &answer); err != nil {
		t.Fatalf("the create answer is not JSON: %v\n%s", err, created.body)
	}
	if answer.ID == "" {
		t.Fatalf("the create answer carries no account identifier:\n%s", created.body)
	}
	return answer.ID
}

func e2eBindTenantAdmin(t *testing.T, base string, headers map[string]string, tenantName, account string) {
	t.Helper()
	bound := send(t, &http.Client{Timeout: probeTimeout()}, http.MethodPut,
		base+"/api/v1/system/tenants/"+tenantName+"/bindings/"+account+"/"+string(authz.TenantAdminRole),
		nil, headers)
	if bound.status != http.StatusNoContent {
		t.Fatalf("binding %s to tenant-admin in %q answered %d:\n%s", account, tenantName, bound.status, bound.body)
	}
}
