package admin

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/vislake/speed/pkg/audit"
	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/internal/routefixture"
	"github.com/vislake/speed/pkg/internal/routecontract"
)

// TestTheAccountWritesDeclareTheServiceAccountRefusal holds that the five admin account writes
// declare the 409 service-account-no-login they answer.
func TestTheAccountWritesDeclareTheServiceAccountRefusal(t *testing.T) {
	var doc struct {
		Paths map[string]map[string]struct {
			Responses map[string]struct {
				Description string `json:"description"`
			} `json:"responses"`
		} `json:"paths"`
	}
	if err := json.Unmarshal(adminFragment, &doc); err != nil {
		t.Fatalf("the fragment is not JSON: %v", err)
	}
	for _, c := range []struct {
		method string
		path   string
	}{
		{http.MethodPost, "/auth/accounts/{id}/identifiers"},
		{http.MethodDelete, "/auth/accounts/{id}/identifiers/{identifier}"},
		{http.MethodPost, "/auth/accounts/{id}/password"},
		{http.MethodPost, "/auth/accounts/{id}/mfa-required"},
		{http.MethodPost, "/auth/accounts/{id}/mfa-reset"},
	} {
		op, ok := doc.Paths[c.path][strings.ToLower(c.method)]
		if !ok {
			t.Errorf("the fragment declares no %s %s", c.method, c.path)
			continue
		}
		conflict, ok := op.Responses["409"]
		if !ok {
			t.Errorf("%s %s declares no 409", c.method, c.path)
			continue
		}
		if !strings.Contains(conflict.Description, "service-account-no-login") {
			t.Errorf("the 409 of %s %s reads %q, want it to name service-account-no-login", c.method, c.path, conflict.Description)
		}
	}
}

// TestTheResetsDeclareTheUnseasonedRefusal holds the fragment's 403 of the two reset operations.
func TestTheResetsDeclareTheUnseasonedRefusal(t *testing.T) {
	var doc struct {
		Paths map[string]map[string]struct {
			Responses map[string]struct {
				Description string `json:"description"`
			} `json:"responses"`
		} `json:"paths"`
	}
	if err := json.Unmarshal(adminFragment, &doc); err != nil {
		t.Fatalf("the fragment is not JSON: %v", err)
	}
	for _, path := range []string{
		"/auth/accounts/{id}/password",
		"/auth/accounts/{id}/mfa-reset",
	} {
		op, ok := doc.Paths[path]["post"]
		if !ok {
			t.Fatalf("the fragment declares no POST %s", path)
		}
		refusal, ok := op.Responses["403"]
		if !ok {
			t.Fatalf("POST %s declares no 403", path)
		}
		if !strings.Contains(refusal.Description, "factor-not-seasoned") {
			t.Errorf("the 403 of %s reads %q, want it to name factor-not-seasoned", path, refusal.Description)
		}
	}
}

// TestTheAccountCreateDeclaresItsIdentifierConflict holds the fragment's 409 of POST /auth/accounts: the identifier is already held.
func TestTheAccountCreateDeclaresItsIdentifierConflict(t *testing.T) {
	var doc struct {
		Paths map[string]map[string]struct {
			Responses map[string]struct {
				Description string `json:"description"`
			} `json:"responses"`
		} `json:"paths"`
	}
	if err := json.Unmarshal(adminFragment, &doc); err != nil {
		t.Fatalf("the fragment is not JSON: %v", err)
	}
	op, ok := doc.Paths["/auth/accounts"]["post"]
	if !ok {
		t.Fatal("the fragment declares no POST /auth/accounts")
	}
	conflict, ok := op.Responses["409"]
	if !ok {
		t.Fatal("POST /auth/accounts declares no 409")
	}
	if !strings.Contains(conflict.Description, "already exists") {
		t.Errorf("the 409 reads %q, want it to name the identifier that is already held", conflict.Description)
	}
}

// TestTheTenantGrantingWritesDeclareTheImpersonationRefusal holds that the six tenant writes that can grant login or membership declare the 403 they answer an impersonating identity.
func TestTheTenantGrantingWritesDeclareTheImpersonationRefusal(t *testing.T) {
	var doc struct {
		Paths map[string]map[string]struct {
			Responses map[string]struct {
				Description string `json:"description"`
			} `json:"responses"`
		} `json:"paths"`
	}
	if err := json.Unmarshal(adminTenantsFragment, &doc); err != nil {
		t.Fatalf("the tenant fragment is not JSON: %v", err)
	}
	for _, c := range []struct {
		method string
		path   string
	}{
		{http.MethodPut, "/{tenant}/members/{account}"},
		{http.MethodPut, "/{tenant}/members/{account}/sso-exempt"},
		{http.MethodPost, "/{tenant}/sso/providers"},
		{http.MethodPut, "/{tenant}/sso/providers/{id}"},
		{http.MethodPost, "/{tenant}/sso/providers/{id}/domains"},
		{http.MethodPost, "/{tenant}/sso/providers/{id}/domains/{domain}/verify"},
	} {
		op, ok := doc.Paths[c.path][strings.ToLower(c.method)]
		if !ok {
			t.Errorf("the fragment declares no %s %s", c.method, c.path)
			continue
		}
		refusal, ok := op.Responses["403"]
		if !ok {
			t.Errorf("%s %s declares no 403", c.method, c.path)
			continue
		}
		if !strings.Contains(refusal.Description, "impersonation-restricted") {
			t.Errorf("the 403 of %s %s reads %q, want it to name impersonation-restricted", c.method, c.path, refusal.Description)
		}
	}
}

// TestTheDeclaredOperationsAreTheRoutesTheModuleRegisters checks that the OpenAPI fragment and the registered routes agree.
func TestTheDeclaredOperationsAreTheRoutesTheModuleRegisters(t *testing.T) {
	stubs, config := routefixture.Assembly(t, Module())
	config = routecontract.Config(config, map[string]any{
		"authn": map[string]any{
			"admin": map[string]any{"sso": map[string]any{"enabled": true}},
		},
	})
	stubs = append(stubs, routefixture.Seams(
		(*authn.Accounts)(nil),
		(*authn.AccountAdmin)(nil),
		(*authn.Memberships)(nil),
		(*authn.SignupVerification)(nil),
		(*audit.Audit)(nil),
		(*authn.Decider)(nil),
		(*authn.Passwords)(nil),
		(*authn.Sessions)(nil),
		(*authn.MFA)(nil),
		(*authn.Tokens)(nil),
		(*authn.SSOProviders)(nil),
		(*authn.Impersonation)(nil),
		(*authn.SSOMetadataRefresher)(nil),
	)...)
	routecontract.Check(t, routecontract.Case{
		Module: Module(),
		Stubs:  stubs,
		Config: config,
		QueryParams: map[routecontract.Route]map[string]bool{
			{Method: "GET", Path: "/api/v1/system/auth/accounts"}:                  accountListParams,
			{Method: "GET", Path: "/api/v1/tenants/:tenant/members"}:               {"query": true, "role": true, "limit": true, "after": true},
			{Method: "GET", Path: "/api/v1/system/tenants/:tenant/impersonations"}: {"limit": true, "after": true},
		},
	})
}
