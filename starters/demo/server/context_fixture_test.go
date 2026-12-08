package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vislake/speed/pkg/authz"
)

// TestContextFixtureAnswersAndAudits holds that a business tenant's
// tenant-administrator reads the fixture's answer through the seeded governed
// grant, that the answer names the tenant and the account, that one audit row
// lands per successful call, and that a personal tenant holds no such grant.
func TestContextFixtureAnswersAndAudits(t *testing.T) {
	t.Parallel()
	binary := e2eBinary(t)
	var secret string
	_, ports := startServing(t, func(ports []int) *process {
		configPath := e2eConfig(t, fmt.Sprintf("127.0.0.1:%d", ports[backendListener]))
		config := "file://" + configPath
		seedE2E(t, binary, config)
		secret = seedE2EOperatorFactors(t, configPath)
		return startE2E(t, binary, config)
	})

	base := fmt.Sprintf("http://127.0.0.1:%d", ports[backendListener])
	client := &http.Client{Timeout: probeTimeout()}
	operator := map[string]string{"Authorization": "Bearer " +
		signInWithTOTP(t, base, e2eOperatorUsername, e2eOperatorPassword, secret)}
	member := map[string]string{"Authorization": "Bearer " +
		signIn(t, base, e2eTargetIdentifier, e2eTargetPassword)}

	answer := send(t, client, http.MethodGet, base+"/api/v1/tenants/"+e2eTargetTenant+"/demo/context",
		nil, withTenant(member, e2eTargetTenant))
	if answer.status != http.StatusOK {
		t.Fatalf("the tenant administrator was refused the context with %d:\n%s", answer.status, answer.body)
	}
	var contextBody struct {
		Tenant     string            `json:"tenant"`
		AccountID  string            `json:"account_id"`
		Attributes map[string]string `json:"attributes"`
	}
	if err := json.Unmarshal(answer.body, &contextBody); err != nil {
		t.Fatalf("the context answer is not JSON: %v\n%s", err, answer.body)
	}
	if contextBody.Tenant != e2eTargetTenant {
		t.Errorf("the answer names tenant %q, want %q", contextBody.Tenant, e2eTargetTenant)
	}
	memberID := e2eAccountID(t, base, operator, "username", e2eTargetIdentifier)
	if contextBody.AccountID != memberID {
		t.Errorf("the answer names account %q, want the caller's %q", contextBody.AccountID, memberID)
	}
	if contextBody.Attributes == nil {
		t.Error("the answer carries a null attribute set, want an empty object")
	} else if len(contextBody.Attributes) != 0 {
		t.Errorf("a human identity answered attributes %v, want none", contextBody.Attributes)
	}

	assertContextAuditRows(t, base, operator, 1)

	// The operator is tenant-admin of its own personal tenant, whose allowlist
	// does not carry demo.context.read; the name a personal tenant is addressed
	// by is the account's username.
	personal := send(t, client, http.MethodGet, base+"/api/v1/tenants/"+e2eOperatorUsername+"/demo/context",
		nil, withTenant(operator, e2eOperatorUsername))
	if personal.status != http.StatusForbidden {
		t.Errorf("a personal tenant's administrator read the context with %d, want 403:\n%s",
			personal.status, personal.body)
	}

	assertContextAuditRows(t, base, operator, 1)
}

func assertContextAuditRows(t *testing.T, base string, operator map[string]string, want int) {
	t.Helper()
	read := send(t, &http.Client{Timeout: probeTimeout()}, http.MethodGet,
		base+"/api/v1/system/audit/records?action="+demoContextAuditAction, nil, operator)
	if read.status != http.StatusOK {
		t.Fatalf("reading the audit rows answered %d:\n%s", read.status, read.body)
	}
	var page struct {
		Entries []struct {
			Action  string `json:"action"`
			Outcome string `json:"outcome"`
		} `json:"entries"`
	}
	if err := json.Unmarshal(read.body, &page); err != nil {
		t.Fatalf("the audit page is not JSON: %v\n%s", err, read.body)
	}
	if len(page.Entries) != want {
		t.Fatalf("the audit page holds %d row(s) for %q, want %d:\n%s", len(page.Entries),
			demoContextAuditAction, want, read.body)
	}
	for _, entry := range page.Entries {
		if entry.Outcome != "success" {
			t.Errorf("an audit row's outcome is %q, want success", entry.Outcome)
		}
	}
}

// TestContextFixtureStandsDownWithTheSwitchOff holds that the switch removes the
// route from a run while the operation stays in the served document.
func TestContextFixtureStandsDownWithTheSwitchOff(t *testing.T) {
	t.Parallel()
	binary := e2eBinary(t)
	const enabledBlock = "  context:\n    enabled: true"
	_, ports := startServing(t, func(ports []int) *process {
		root := t.TempDir()
		body := e2eConfigBody(t, root, fmt.Sprintf("127.0.0.1:%d", ports[backendListener]),
			filepath.Join(root, "e2e.db"))
		if !strings.Contains(body, enabledBlock) {
			t.Fatalf("the e2e configuration holds no %q", enabledBlock)
		}
		body = strings.Replace(body, enabledBlock, "  context:\n    enabled: false", 1)
		config := writeConfigFile(t, body)
		seedE2E(t, binary, config)
		return startE2E(t, binary, config)
	})

	base := fmt.Sprintf("http://127.0.0.1:%d", ports[backendListener])
	member := map[string]string{"Authorization": "Bearer " +
		signIn(t, base, e2eTargetIdentifier, e2eTargetPassword)}
	answer := send(t, &http.Client{Timeout: probeTimeout()}, http.MethodGet,
		base+"/api/v1/tenants/"+e2eTargetTenant+"/demo/context", nil, withTenant(member, e2eTargetTenant))
	if answer.status != http.StatusNotFound {
		t.Errorf("the context route answered %d with the switch off, want the endpoint's 404:\n%s",
			answer.status, answer.body)
	}

	document := get(t, base+"/openapi.json")
	if document.status != http.StatusOK {
		t.Fatalf("GET /openapi.json answered %d:\n%s", document.status, document.body)
	}
	if !strings.Contains(string(document.body), `"demo.context.get"`) {
		t.Error("the merged document lost the fixture's operation while the fixture was switched off")
	}
}

// TestContextFixtureKeepsOnlyWorkloadAttributes holds that the answer carries
// the workload facts and none of the account snapshot.
func TestContextFixtureKeepsOnlyWorkloadAttributes(t *testing.T) {
	t.Parallel()
	got := workloadAttributes(map[string]string{
		"kind":                      "service",
		"idp.subject":               "a",
		"authn.workload.repository": "example/owner/repo",
		"authn.workload.ref":        "refs/heads/main",
	})
	want := map[string]string{
		"authn.workload.repository": "example/owner/repo",
		"authn.workload.ref":        "refs/heads/main",
	}
	if len(got) != len(want) {
		t.Fatalf("workloadAttributes answered %v, want %v", got, want)
	}
	for key, value := range want {
		if got[key] != value {
			t.Errorf("attribute %q = %q, want %q", key, got[key], value)
		}
	}
	if workloadAttributes(nil) == nil {
		t.Error("workloadAttributes(nil) is nil, want an empty object")
	}
}

// TestContextFixtureDeclaresItsPermission holds that the permission is governed
// by a tenant administrator, translated, grouped and described in both locales.
func TestContextFixtureDeclaresItsPermission(t *testing.T) {
	t.Parallel()
	spec := demoContextPermissionSpec()
	if !containsPermission(spec.Permissions, demoContextPermission) {
		t.Fatalf("the module does not declare %q", demoContextPermission)
	}
	if !containsPermission(spec.TenantGoverned, demoContextPermission) {
		t.Errorf("%q is not in the tenant-governed set", demoContextPermission)
	}
	if spec.DescriptionKeys[demoContextPermission] != demoContextDescriptionKey {
		t.Errorf("the description key is %q, want %q",
			spec.DescriptionKeys[demoContextPermission], demoContextDescriptionKey)
	}
	if meta := spec.Metadata[demoContextPermission]; meta.Group != demoContextGroup || meta.Dangerous {
		t.Errorf("the permission metadata is %+v, want group %q and not dangerous", meta, demoContextGroup)
	}
	if rows := demoContextTranslationSpec().Rows; rows[demoContextPermission].Object != demoContextObject ||
		rows[demoContextPermission].Action != "read" {
		t.Errorf("the translation row is %+v, want %s/read",
			rows[demoContextPermission], demoContextObject)
	}
	for _, locale := range []string{"en-US", "zh-CN"} {
		raw, err := demoContextLocales.ReadFile("demo_context_locales/" + locale + ".json")
		if err != nil {
			t.Fatalf("reading the %s messages: %v", locale, err)
		}
		var messages map[string]string
		if err := json.Unmarshal(raw, &messages); err != nil {
			t.Fatalf("the %s messages are not JSON: %v", locale, err)
		}
		if strings.TrimSpace(messages[demoContextDescriptionKey]) == "" {
			t.Errorf("the %s messages carry no %q", locale, demoContextDescriptionKey)
		}
	}
	if !containsModule(capabilityModules, demoContextModuleName) {
		t.Errorf("capabilityModules does not name %q", demoContextModuleName)
	}
}

// TestContextFixtureFragmentExportsTheTool holds the generated fragment to the
// operation's shape and its x-speed-mcp export to the agent server.
func TestContextFixtureFragmentExportsTheTool(t *testing.T) {
	t.Parallel()
	var doc struct {
		Paths map[string]struct {
			Get struct {
				OperationID string `json:"operationId"`
				Extension   *struct {
					Servers     []string `json:"servers"`
					ReadOnly    bool     `json:"read_only"`
					Destructive bool     `json:"destructive"`
					Idempotent  bool     `json:"idempotent"`
				} `json:"x-speed-mcp"`
			} `json:"get"`
		} `json:"paths"`
	}
	if err := json.Unmarshal(demoContextFragment, &doc); err != nil {
		t.Fatalf("the embedded fragment is not JSON: %v", err)
	}
	path, found := doc.Paths["/{tenant}/demo/context"]
	if !found {
		t.Fatalf("the fragment carries no /{tenant}/demo/context path: %v", doc.Paths)
	}
	if path.Get.OperationID != "demo.context.get" {
		t.Errorf("the operation id is %q, want demo.context.get", path.Get.OperationID)
	}
	if path.Get.Extension == nil {
		t.Fatal("the operation carries no x-speed-mcp extension")
	}
	if len(path.Get.Extension.Servers) != 1 || path.Get.Extension.Servers[0] != demoContextToolServer {
		t.Errorf("the export names servers %v, want [%q]", path.Get.Extension.Servers, demoContextToolServer)
	}
	if !path.Get.Extension.ReadOnly {
		t.Error("the export is not read-only, want the GET default")
	}
	if path.Get.Extension.Destructive {
		t.Error("the export is destructive, want the GET default of false")
	}
	if !path.Get.Extension.Idempotent {
		t.Error("the export is not idempotent, want the GET default")
	}
	if demoContextGet.Tool == nil {
		t.Fatal("the operation's descriptor carries no tool")
	}
}

func containsPermission(list []authz.Permission, want authz.Permission) bool {
	for _, permission := range list {
		if permission == want {
			return true
		}
	}
	return false
}

func containsModule(list []string, want string) bool {
	for _, name := range list {
		if name == want {
			return true
		}
	}
	return false
}
