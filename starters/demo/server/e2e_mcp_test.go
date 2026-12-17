package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const (
	e2eMCPPath             = "/mcp/agent"
	e2eMCPTool             = "demo.context.get"
	e2eMCPListTool         = "notification.inbox.listMessages"
	e2eMCPUnreadTool       = "notification.inbox.getUnreadCount"
	e2eMCPAuditAction      = "demo.context.read"
	e2eMCPAdminIdentifier  = "context-admin"
	e2eMCPAdminPassword    = "context-admin-dev-secret"
	e2eMCPMemberIdentifier = "participant"
	e2eMCPMemberPassword   = "participant-dev-secret"
	e2eMCPTenant           = "acme"

	e2eMCPNoticeUser     = "push-notice"
	e2eMCPNoticeEmail    = "push-notice@example.test"
	e2eMCPNoticePassword = "push-notice-dev-secret"
)

const e2eMCPTenantLost = "no-such-organization"

// e2eMCPRun starts a seeded run over the e2e template. edit changes the
// rendered document before it is written, and afterSeed runs after seed and
// before serve; each case therefore owns its accounts and its database.
func e2eMCPRun(
	t *testing.T,
	edit func(*testing.T, string) string,
	afterSeed func(*testing.T, string),
) (string, *process) {
	t.Helper()
	binary := e2eBinary(t)
	child, ports := startServing(t, func(ports []int) *process {
		backend := fmt.Sprintf("127.0.0.1:%d", ports[backendListener])
		root := t.TempDir()
		body := e2eConfigBody(t, root, backend, filepath.Join(root, "e2e.db"))
		if edit != nil {
			body = edit(t, body)
		}
		path := filepath.Join(root, "e2e.yaml")
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatalf("writing the e2e configuration: %v", err)
		}
		config := "file://" + path
		seedE2E(t, binary, config)
		if afterSeed != nil {
			afterSeed(t, path)
		}
		return startE2E(t, binary, config)
	})
	return fmt.Sprintf("http://127.0.0.1:%d", ports[backendListener]), child
}

// e2eMCPNoWarning holds the template's start to the no-warning promise: with
// the server and the fixture both on, the mcp module warns about nothing.
func e2eMCPNoWarning(t *testing.T, child *process) {
	t.Helper()
	for _, line := range strings.Split(child.output(), "\n") {
		if !strings.HasPrefix(line, "time=") || !strings.Contains(line, "level=WARN") {
			continue
		}
		if strings.Contains(line, "module=mcp") {
			t.Errorf("the mcp module warned on the e2e template:\n%s", line)
		}
	}
}

// withMCPTestAccounts adds a second acme administrator, so the run can suspend
// another account, and a plain member whose membership it can end.
func withMCPTestAccounts(t *testing.T, body string) string {
	t.Helper()
	const memberName = "      display-name: Demo Member\n"
	if got := strings.Count(body, memberName); got != 1 {
		t.Fatalf("the e2e template holds %d Demo Member display names, want one", got)
	}
	accounts := memberName +
		"    - identifier: " + e2eMCPAdminIdentifier + "\n" +
		"      password: " + e2eMCPAdminPassword + "\n" +
		"      display-name: Demo Context Admin\n" +
		"    - identifier: " + e2eMCPMemberIdentifier + "\n" +
		"      password: " + e2eMCPMemberPassword + "\n" +
		"      display-name: Demo Participant\n"
	body = strings.Replace(body, memberName, accounts, 1)

	const admins = "      admins:\n        - member\n"
	if got := strings.Count(body, admins); got != 1 {
		t.Fatalf("the e2e template holds %d acme administrator lists, want one", got)
	}
	body = strings.Replace(body, admins,
		"      admins:\n        - member\n        - "+e2eMCPAdminIdentifier+"\n", 1)

	const members = "  members:\n    - tenant: acme\n      account: member\n"
	if got := strings.Count(body, members); got != 1 {
		t.Fatalf("the e2e template holds %d acme member lists, want one", got)
	}
	body = strings.Replace(body, members,
		members+"    - tenant: acme\n      account: "+e2eMCPMemberIdentifier+"\n", 1)
	return body
}

// withMCPNoticeAccount adds an acme member with a proved email address. The demo
// notification fixture skips a member with neither a proved phone nor an email,
// so this is the narrowest account that makes the fixture address a recipient.
func withMCPNoticeAccount(t *testing.T, body string) string {
	t.Helper()
	const memberName = "      display-name: Demo Member\n"
	if got := strings.Count(body, memberName); got != 1 {
		t.Fatalf("the e2e template holds %d Demo Member display names, want one", got)
	}
	account := memberName +
		"    - identifier: " + e2eMCPNoticeEmail + "\n" +
		"      username: " + e2eMCPNoticeUser + "\n" +
		"      password: " + e2eMCPNoticePassword + "\n" +
		"      display-name: Demo Push Notice\n"
	body = strings.Replace(body, memberName, account, 1)

	const members = "  members:\n    - tenant: acme\n      account: member\n"
	if got := strings.Count(body, members); got != 1 {
		t.Fatalf("the e2e template holds %d acme member lists, want one", got)
	}
	body = strings.Replace(body, members,
		members+
			"    - tenant: acme\n      account: "+e2eMCPNoticeEmail+"\n"+
			"    - tenant: globex\n      account: "+e2eMCPNoticeEmail+"\n", 1)

	const admins = "      admins:\n        - member\n"
	if got := strings.Count(body, admins); got != 1 {
		t.Fatalf("the e2e template holds %d acme administrator lists, want one", got)
	}
	body = strings.Replace(body, admins,
		admins+"        - "+e2eMCPNoticeEmail+"\n"+
			"    - name: globex\n      admins:\n        - operator@demo.test\n", 1)
	return body
}

// e2eMCPPublicURL is the run's public origin: the template's localhost host
// with the run's port, so the audience and the metadata addresses match.
func e2eMCPPublicURL(base string) string {
	return strings.Replace(base, "127.0.0.1", "localhost", 1)
}

// e2eMCPResource is the run's MCP server URL, within the token's audience.
func e2eMCPResource(base string) string {
	return e2eMCPPublicURL(base) + e2eMCPPath
}

// e2eMCPToken runs the browser session, the authorize endpoint, the consent API
// and the token endpoint, binding tenant when it is not empty, and answers the
// access token. The resource is the run's MCP server URL, within the audience.
func e2eMCPToken(t *testing.T, base, identifier, password, tenant string) string {
	t.Helper()
	resource := e2eMCPResource(base)
	session := e2eBrowserSession(t, base, identifier, password)
	verifier, challenge := e2ePKCEPair(t)
	request := e2eMCPAuthorizePending(t, base, challenge, "state-"+tenant, resource)
	code := e2eRedirectCode(t, e2eApprove(t, session, base, request, tenant))

	status, body := e2eRedeem(t, base, url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {e2eAuthorizeRedirectURI},
		"client_id":     {e2eAuthorizeClientID},
		"code_verifier": {verifier},
		"resource":      {resource},
	})
	if status != http.StatusOK {
		t.Fatalf("redeeming the code answered %d:\n%s", status, body)
	}
	var issued struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.Unmarshal(body, &issued); err != nil {
		t.Fatalf("the token answer is not JSON: %v\n%s", err, body)
	}
	if issued.AccessToken == "" {
		t.Fatalf("the redemption issued no access token:\n%s", body)
	}
	return issued.AccessToken
}

// e2eMCPAuthorizePending starts an authorization request naming the MCP server
// as its resource and answers the pending request identifier.
func e2eMCPAuthorizePending(t *testing.T, base, challenge, state, resource string) string {
	t.Helper()
	query := url.Values{
		"response_type":         {"code"},
		"client_id":             {e2eAuthorizeClientID},
		"redirect_uri":          {e2eAuthorizeRedirectURI},
		"code_challenge":        {challenge},
		"code_challenge_method": {"S256"},
		"state":                 {state},
		"resource":              {resource},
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

// e2eMCPPost sends one JSON-RPC message and answers its status and body.
func e2eMCPPost(t *testing.T, mcpURL, token string, message any) (int, []byte) {
	t.Helper()
	encoded, err := json.Marshal(message)
	if err != nil {
		t.Fatalf("encoding the MCP message: %v", err)
	}
	req, err := http.NewRequest(http.MethodPost, mcpURL, bytes.NewReader(encoded))
	if err != nil {
		t.Fatalf("building the MCP request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := (&http.Client{Timeout: probeTimeout()}).Do(req)
	if err != nil {
		t.Fatalf("POST the MCP endpoint: %v", err)
	}
	defer func() { _ = res.Body.Close() }()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatalf("reading the MCP answer: %v", err)
	}
	return res.StatusCode, body
}

type e2eMCPEnvelope struct {
	JSONRPC string          `json:"jsonrpc"`
	Result  json.RawMessage `json:"result"`
	Error   *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// e2eMCPEnvelopeOf requires a successful JSON-RPC answer and decodes it.
func e2eMCPEnvelopeOf(t *testing.T, status int, body []byte) e2eMCPEnvelope {
	t.Helper()
	if status != http.StatusOK {
		t.Fatalf("the MCP request answered %d:\n%s", status, body)
	}
	var envelope e2eMCPEnvelope
	if err := json.Unmarshal(body, &envelope); err != nil {
		t.Fatalf("the MCP answer is not JSON: %v\n%s", err, body)
	}
	if envelope.JSONRPC != "2.0" {
		t.Errorf("the MCP answer names JSON-RPC %q, want 2.0:\n%s", envelope.JSONRPC, body)
	}
	if envelope.Error != nil {
		t.Fatalf("the MCP request was refused: %d %s\n%s",
			envelope.Error.Code, envelope.Error.Message, body)
	}
	return envelope
}

func e2eMCPInitialize(t *testing.T, mcpURL, token string) {
	t.Helper()
	status, body := e2eMCPPost(t, mcpURL, token, map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "initialize",
		"params": map[string]any{
			"protocolVersion": "2025-06-18",
			"capabilities":    map[string]any{},
			"clientInfo":      map[string]string{"name": "e2e-mcp-client", "version": "1"},
		},
	})
	e2eMCPEnvelopeOf(t, status, body)
}

func e2eMCPListTools(t *testing.T, mcpURL, token string) []string {
	t.Helper()
	status, body := e2eMCPPost(t, mcpURL, token, map[string]any{
		"jsonrpc": "2.0",
		"id":      2,
		"method":  "tools/list",
		"params":  map[string]any{},
	})
	envelope := e2eMCPEnvelopeOf(t, status, body)
	var result struct {
		Tools []struct {
			Name string `json:"name"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(envelope.Result, &result); err != nil {
		t.Fatalf("the tools/list result is not JSON: %v\n%s", err, envelope.Result)
	}
	names := make([]string, 0, len(result.Tools))
	for _, tool := range result.Tools {
		names = append(names, tool.Name)
	}
	return names
}

type e2eMCPToolResult struct {
	IsError    bool
	Text       string
	Structured map[string]any
}

func e2eMCPCallTool(t *testing.T, mcpURL, token, name string,
	arguments map[string]any,
) e2eMCPToolResult {
	t.Helper()
	if arguments == nil {
		arguments = map[string]any{}
	}
	status, body := e2eMCPPost(t, mcpURL, token, map[string]any{
		"jsonrpc": "2.0",
		"id":      3,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      name,
			"arguments": arguments,
		},
	})
	envelope := e2eMCPEnvelopeOf(t, status, body)
	var result struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		StructuredContent map[string]any `json:"structuredContent"`
		IsError           bool           `json:"isError"`
	}
	if err := json.Unmarshal(envelope.Result, &result); err != nil {
		t.Fatalf("the tools/call result is not JSON: %v\n%s", err, envelope.Result)
	}
	text := ""
	for _, content := range result.Content {
		if content.Type == "text" {
			text = content.Text
			break
		}
	}
	return e2eMCPToolResult{
		IsError:    result.IsError,
		Text:       text,
		Structured: result.StructuredContent,
	}
}

// e2eMCPHTTPCall calls the exported operation directly, announcing the tenant
// the same way the frontend does.
func e2eMCPHTTPCall(t *testing.T, base, token, tenant string) (int, []byte) {
	t.Helper()
	res := send(t, &http.Client{Timeout: probeTimeout()}, http.MethodGet,
		base+"/api/v1/tenants/"+tenant+"/demo/context", nil,
		map[string]string{"Authorization": "Bearer " + token, "X-Tenant": tenant})
	return res.status, res.body
}

type e2eMCPAuditRecord struct {
	Actor   string `json:"actor"`
	Action  string `json:"action"`
	Object  string `json:"object"`
	Outcome string `json:"outcome"`
}

// e2eMCPWaitForAdmissionRefusal waits for the admission layer to stop admitting
// the account into the tenant. A membership change reaches it through the
// outbox, and its answer is cached for tenant.admission.check-ttl, so the read
// repeats until the endpoint answers the layer's own 404.
func e2eMCPWaitForAdmissionRefusal(t *testing.T, base, token, tenant string) {
	t.Helper()
	deadline := time.Now().Add(probeTimeout())
	for {
		res := send(t, &http.Client{Timeout: probeTimeout()}, http.MethodGet,
			base+"/api/v1/authz/me/permissions", nil,
			map[string]string{"Authorization": "Bearer " + token, "X-Tenant": tenant})
		if res.status == http.StatusNotFound {
			return
		}
		if res.status != http.StatusOK {
			t.Fatalf("the admission probe answered %d:\n%s", res.status, res.body)
		}
		if time.Now().After(deadline) {
			t.Fatalf("the admission layer still admitted the account after %s", probeTimeout())
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func e2eMCPAuditRecords(
	t *testing.T,
	client *http.Client,
	base, action string,
) []e2eMCPAuditRecord {
	t.Helper()
	res := send(t, client, http.MethodGet,
		base+"/api/v1/system/audit/records?action="+action, nil, nil)
	if res.status != http.StatusOK {
		t.Fatalf("reading the audit records answered %d:\n%s", res.status, res.body)
	}
	var page struct {
		Entries []e2eMCPAuditRecord `json:"entries"`
	}
	if err := json.Unmarshal(res.body, &page); err != nil {
		t.Fatalf("the audit page is not JSON: %v\n%s", err, res.body)
	}
	return page.Entries
}

// TestE2EAToolCallAnswersAndAuditsLikeTheHTTPCall holds that the same identity
// calling the exported operation over HTTP and through tools/call gets the same
// answer and one equal audit row each, and that a call the grant cannot reach
// is an error result indistinguishable from a missing tenant.
func TestE2EAToolCallAnswersAndAuditsLikeTheHTTPCall(t *testing.T) {
	t.Parallel()
	base, child := e2eMCPRun(t, withMCPTestAccounts, nil)
	e2eMCPNoWarning(t, child)
	mcpURL := base + e2eMCPPath
	operator := e2eBrowserSession(t, base, e2eOperatorUsername, e2eOperatorPassword)
	token := e2eMCPToken(t, base, "member", "member-dev-secret", e2eMCPTenant)

	metadata := getRaw(t, base+"/.well-known/oauth-protected-resource"+e2eMCPPath)
	if metadata.status != http.StatusOK {
		t.Fatalf("the protected resource metadata answered %d:\n%s",
			metadata.status, metadata.body)
	}
	var protected struct {
		Resource             string   `json:"resource"`
		AuthorizationServers []string `json:"authorization_servers"`
	}
	if err := json.Unmarshal(metadata.body, &protected); err != nil {
		t.Fatalf("the protected resource metadata is not JSON: %v\n%s", err, metadata.body)
	}
	if want := e2eMCPResource(base); protected.Resource != want {
		t.Errorf("the protected resource metadata names %q, want the server URL %q",
			protected.Resource, want)
	}
	if want := []string{e2eMCPPublicURL(base)}; !slices.Equal(protected.AuthorizationServers, want) {
		t.Errorf("authorization_servers = %v, want %v", protected.AuthorizationServers, want)
	}

	e2eMCPInitialize(t, mcpURL, token)
	// The template enables the context fixture and the notification modules, so
	// the server offers the context tool beside the two inbox reads exported to
	// the agent server. Compare the set, not the registration order.
	wantTools := []string{e2eMCPTool, e2eMCPListTool, e2eMCPUnreadTool}
	names := e2eMCPListTools(t, mcpURL, token)
	slices.Sort(names)
	slices.Sort(wantTools)
	if !slices.Equal(names, wantTools) {
		t.Errorf("agent lists %v, want exactly the exported operations %v", names, wantTools)
	}

	httpStatus, httpBody := e2eMCPHTTPCall(t, base, token, e2eMCPTenant)
	if httpStatus != http.StatusOK {
		t.Fatalf("the HTTP call answered %d:\n%s", httpStatus, httpBody)
	}
	if rows := e2eMCPAuditRecords(t, operator, base, e2eMCPAuditAction); len(rows) != 1 {
		t.Fatalf("the journal holds %d %s rows after the HTTP call, want exactly 1:\n%+v",
			len(rows), e2eMCPAuditAction, rows)
	}
	tool := e2eMCPCallTool(t, mcpURL, token, e2eMCPTool, nil)
	if tool.IsError {
		t.Fatalf("the tool call answered an error result: %s", tool.Text)
	}
	if tool.Text != string(httpBody) {
		t.Errorf("the tool answer differs from the HTTP answer:\n tool: %s\n HTTP: %s",
			tool.Text, httpBody)
	}
	var contextBody struct {
		Tenant     string            `json:"tenant"`
		AccountID  string            `json:"account_id"`
		Attributes map[string]string `json:"attributes"`
	}
	if err := json.Unmarshal(httpBody, &contextBody); err != nil {
		t.Fatalf("the operation's answer is not JSON: %v\n%s", err, httpBody)
	}
	if contextBody.Tenant != e2eMCPTenant {
		t.Errorf("the answer names tenant %q, want %q", contextBody.Tenant, e2eMCPTenant)
	}
	if contextBody.AccountID == "" {
		t.Error("the answer names no account")
	}
	if len(contextBody.Attributes) != 0 {
		t.Errorf("the answer carries workload attributes %v, want none", contextBody.Attributes)
	}
	if got := tool.Structured["tenant"]; got != e2eMCPTenant {
		t.Errorf("the structured content names tenant %v, want %q", got, e2eMCPTenant)
	}

	rows := e2eMCPAuditRecords(t, operator, base, e2eMCPAuditAction)
	if len(rows) != 2 {
		t.Fatalf("the journal holds %d %s rows, want one per call (2):\n%+v",
			len(rows), e2eMCPAuditAction, rows)
	}
	first := rows[0]
	if first.Actor == "" || first.Action != e2eMCPAuditAction || first.Outcome != "success" {
		t.Errorf("the audit row is %+v, want an actor, the action and a success", first)
	}
	for _, row := range rows[1:] {
		if row.Actor != first.Actor || row.Action != first.Action ||
			row.Object != first.Object || row.Outcome != first.Outcome {
			t.Errorf("the tool call's audit row %+v differs from the HTTP call's %+v", row, first)
		}
	}

	noTenant := e2eMCPToken(t, base, "member", "member-dev-secret", "")
	tool = e2eMCPCallTool(t, mcpURL, noTenant, e2eMCPTool, nil)
	if !tool.IsError || !strings.Contains(tool.Text, "no bound tenant") {
		t.Errorf("a grant without a tenant answered %+v, want an error result naming the missing "+
			"bound tenant", tool)
	}

	lostToken := e2eMCPToken(t, base, e2eMCPMemberIdentifier, e2eMCPMemberPassword, e2eMCPTenant)
	operatorBearer := signIn(t, base, e2eOperatorUsername, e2eOperatorPassword)
	memberID := e2eAccountID(t, base,
		map[string]string{"Authorization": "Bearer " + operatorBearer},
		"username", e2eMCPMemberIdentifier)
	adminToken := signIn(t, base, e2eMCPAdminIdentifier, e2eMCPAdminPassword)
	suspended := send(t, &http.Client{Timeout: probeTimeout()}, http.MethodPut,
		base+"/api/v1/tenants/"+e2eMCPTenant+"/members/"+memberID,
		map[string]any{"active": false},
		map[string]string{"Authorization": "Bearer " + adminToken, "X-Tenant": e2eMCPTenant})
	if suspended.status != http.StatusNoContent {
		t.Fatalf("suspending the member answered %d:\n%s", suspended.status, suspended.body)
	}
	e2eMCPWaitForAdmissionRefusal(t, base, lostToken, e2eMCPTenant)

	tool = e2eMCPCallTool(t, mcpURL, lostToken, e2eMCPTool, nil)
	if !tool.IsError {
		t.Fatalf("a tool call after the membership was suspended answered %+v, want an error "+
			"result", tool)
	}
	lostStatus, lostBody := e2eMCPHTTPCall(t, base, lostToken, e2eMCPTenant)
	if lostStatus != http.StatusNotFound {
		t.Fatalf("the HTTP call after the suspension answered %d, want 404:\n%s",
			lostStatus, lostBody)
	}
	absentStatus, absentBody := e2eMCPHTTPCall(t, base, lostToken, e2eMCPTenantLost)
	if absentStatus != http.StatusNotFound {
		t.Fatalf("the call naming a missing tenant answered %d, want 404:\n%s",
			absentStatus, absentBody)
	}
	if !bytes.Equal(lostBody, absentBody) {
		t.Errorf("a bound tenant the account left answers\n%s\nand a missing tenant answers\n%s\n"+
			"want the same refusal", lostBody, absentBody)
	}
	if tool.Text != string(lostBody) {
		t.Errorf("the tool result %q is not the refusal the HTTP call answers %q",
			tool.Text, lostBody)
	}
	if got := e2eMCPAuditRecords(t, operator, base, e2eMCPAuditAction); len(got) != 2 {
		t.Errorf("a refused tool call wrote an audit row: the journal holds %d rows, want 2", len(got))
	}

	// The notification tool is tenant-addressed through its target endpoint and
	// shares the same admission refusal: after the membership ends, the inbox
	// listing answers the same 404 body as the direct call, making no replay.
	inbox := e2eMCPCallTool(t, mcpURL, lostToken, e2eMCPListTool, nil)
	if !inbox.IsError || inbox.Text != string(lostBody) {
		t.Errorf("the inbox tool after the membership ended answered isError=%v text=%q, "+
			"want isError=true and the 404 body %q", inbox.IsError, inbox.Text, lostBody)
	}
}

// TestE2EInboxToolsReadOnlyTheBoundTenantsInbox holds that the inbox tools read
// only the bound organization's messages of the account, answering what the
// HTTP listing and unread-count routes answer, refuse an undeclared tenant
// argument, and refuse a token without a bound organization.
func TestE2EInboxToolsReadOnlyTheBoundTenantsInbox(t *testing.T) {
	t.Parallel()
	server := e2eEventStart(t, withMCPNoticeAccountNoFixture)
	e2eMCPNoWarning(t, server.child)
	mcpURL := server.base + e2eMCPPath

	baseTime := time.Now().Add(-90 * time.Second)
	at := func(second int) time.Time {
		return baseTime.Add(time.Duration(second) * time.Second)
	}
	insert := func(tenant, title string, second int) string {
		return e2eEventInsertRow(t, server.dbPath, e2eEventRow{
			Tenant: tenant, Recipient: e2eMCPNoticeUser, Group: "alpha",
			Title: title, Body: title, CreatedAt: at(second),
		})
	}
	acmeOne := insert("acme", "acme message one", 0)
	acmeTwo := insert("acme", "acme message two", 1)
	globexOne := insert("globex", "globex message one", 2)

	httpClient := &http.Client{Timeout: probeTimeout()}
	for _, tc := range []struct {
		tenant  string
		wantIDs []string
	}{
		{tenant: "acme", wantIDs: []string{acmeOne, acmeTwo}},
		{tenant: "globex", wantIDs: []string{globexOne}},
	} {
		t.Run(tc.tenant, func(t *testing.T) {
			token := e2eMCPToken(t, server.base, e2eMCPNoticeUser, e2eMCPNoticePassword, tc.tenant)
			headers := map[string]string{
				"Authorization": "Bearer " + token,
				"X-Tenant":      tc.tenant,
			}

			httpListing := send(t, httpClient, http.MethodGet,
				server.base+"/api/v1/notifications/messages", nil, headers)
			if httpListing.status != http.StatusOK {
				t.Fatalf("the HTTP listing answered %d:\n%s", httpListing.status, httpListing.body)
			}
			listed := e2eMCPCallTool(t, mcpURL, token, e2eMCPListTool, nil)
			if listed.IsError {
				t.Fatalf("the %s tool answered an error result: %s", e2eMCPListTool, listed.Text)
			}
			if listed.Text != string(httpListing.body) {
				t.Errorf("the %s result differs from the HTTP listing:\n tool: %s\n HTTP: %s",
					e2eMCPListTool, listed.Text, httpListing.body)
			}
			var page struct {
				Messages []struct {
					ID string `json:"id"`
				} `json:"messages"`
				Total int `json:"total"`
			}
			if err := json.Unmarshal([]byte(listed.Text), &page); err != nil {
				t.Fatalf("the %s result is not JSON: %v\n%s", e2eMCPListTool, err, listed.Text)
			}
			gotIDs := make([]string, 0, len(page.Messages))
			for _, message := range page.Messages {
				gotIDs = append(gotIDs, message.ID)
			}
			wantIDs := append([]string(nil), tc.wantIDs...)
			slices.Sort(gotIDs)
			slices.Sort(wantIDs)
			if !slices.Equal(gotIDs, wantIDs) {
				t.Errorf("the %s tool lists message ids %v, want exactly the %s messages %v",
					e2eMCPListTool, gotIDs, tc.tenant, wantIDs)
			}
			if page.Total != len(tc.wantIDs) {
				t.Errorf("the listing total is %d, want %d", page.Total, len(tc.wantIDs))
			}

			httpUnread := send(t, httpClient, http.MethodGet,
				server.base+"/api/v1/notifications/messages/unread-count", nil, headers)
			if httpUnread.status != http.StatusOK {
				t.Fatalf("the HTTP unread count answered %d:\n%s",
					httpUnread.status, httpUnread.body)
			}
			unread := e2eMCPCallTool(t, mcpURL, token, e2eMCPUnreadTool, nil)
			if unread.IsError {
				t.Fatalf("the %s tool answered an error result: %s", e2eMCPUnreadTool, unread.Text)
			}
			if unread.Text != string(httpUnread.body) {
				t.Errorf("the %s result differs from the HTTP unread count:\n tool: %s\n HTTP: %s",
					e2eMCPUnreadTool, unread.Text, httpUnread.body)
			}
			var count struct {
				Unread int `json:"unread"`
			}
			if err := json.Unmarshal([]byte(unread.Text), &count); err != nil {
				t.Fatalf("the %s result is not JSON: %v\n%s", e2eMCPUnreadTool, err, unread.Text)
			}
			if count.Unread != len(tc.wantIDs) {
				t.Errorf("the %s tool reports %d unread, want %d",
					e2eMCPUnreadTool, count.Unread, len(tc.wantIDs))
			}

			for _, name := range []string{e2eMCPListTool, e2eMCPUnreadTool} {
				refused := e2eMCPCallTool(t, mcpURL, token, name,
					map[string]any{"tenant": tc.tenant})
				if !refused.IsError {
					t.Fatalf("calling %s with a tenant argument answered %+v, want an error result",
						name, refused)
				}
				if !strings.Contains(refused.Text, "not declared") {
					t.Errorf("the %s refusal %q does not name the undeclared tenant argument",
						name, refused.Text)
				}
			}
		})
	}

	unbound := e2eMCPToken(t, server.base, e2eMCPNoticeUser, e2eMCPNoticePassword, "")
	for _, name := range []string{e2eMCPListTool, e2eMCPUnreadTool} {
		t.Run("unbound "+name, func(t *testing.T) {
			refused := e2eMCPCallTool(t, mcpURL, unbound, name, nil)
			if !refused.IsError {
				t.Fatalf("the %s call without a bound organization answered %+v, want an error result",
					name, refused)
			}
			if !strings.Contains(refused.Text, "no bound tenant") {
				t.Errorf("the %s refusal %q does not name the missing bound tenant", name, refused.Text)
			}
		})
	}
}

// TestE2EToolCallsCountAgainstTheMCPEndpoint holds that endpoint-limits written
// through the settings surface make the MCP endpoint its own counting unit: a
// tool call replays into the api endpoint without charging its quota.
func TestE2EToolCallsCountAgainstTheMCPEndpoint(t *testing.T) {
	t.Parallel()
	var operatorSecret string
	base, _ := e2eMCPRun(t, nil, func(t *testing.T, path string) {
		operatorSecret = seedE2EOperatorFactors(t, path)
	})
	mcpURL := base + e2eMCPPath
	operatorToken := signInWithTOTP(t, base, e2eOperatorUsername, e2eOperatorPassword, operatorSecret)
	token := e2eMCPToken(t, base, "member", "member-dev-secret", e2eMCPTenant)

	written := send(t, &http.Client{Timeout: probeTimeout()}, http.MethodPut,
		base+"/api/v1/system/settings/ratelimit/endpoint-limits?layer=global",
		map[string]any{"value": `{"mcp":{"limit":2},"api":{"limit":1}}`},
		map[string]string{"Authorization": "Bearer " + operatorToken})
	if written.status != http.StatusNoContent {
		t.Fatalf("writing the endpoint limits answered %d:\n%s", written.status, written.body)
	}

	for i := 0; i < 2; i++ {
		tool := e2eMCPCallTool(t, mcpURL, token, e2eMCPTool, nil)
		if tool.IsError {
			t.Fatalf("tool call %d answered an error result, want a success within the mcp "+
				"limit: %s", i+1, tool.Text)
		}
	}

	status, body := e2eMCPPost(t, mcpURL, token, map[string]any{
		"jsonrpc": "2.0",
		"id":      4,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      e2eMCPTool,
			"arguments": map[string]any{},
		},
	})
	if status != http.StatusTooManyRequests {
		t.Errorf("the MCP request past the mcp limit answered %d, want 429:\n%s", status, body)
	}

	if got, body := e2eMCPHTTPCall(t, base, token, e2eMCPTenant); got != http.StatusOK {
		t.Errorf("the direct HTTP call answered %d, want 200: a tool call must not charge the "+
			"api endpoint's quota\n%s", got, body)
	}
	if got, body := e2eMCPHTTPCall(t, base, token, e2eMCPTenant); got != http.StatusTooManyRequests {
		t.Errorf("the second direct HTTP call answered %d, want 429: the api limit of 1 must "+
			"apply to the HTTP endpoint too\n%s", got, body)
	}
}
