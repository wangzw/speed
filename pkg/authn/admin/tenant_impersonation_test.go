package admin

import (
	"net/http"
	"testing"

	"github.com/vislake/speed/pkg/authn"
)

const impersonationRestrictedProblemType = "urn:speed:authn:impersonation-restricted"

// TestTenantGrantingWritesRefuseAnImpersonatingActor checks that the six tenant management writes whose effect can grant login or membership after an impersonation ends answer an impersonating identity 403 impersonation-restricted before reading, deciding, auditing or writing.
func TestTenantGrantingWritesRefuseAnImpersonatingActor(t *testing.T) {
	cases := []struct {
		name   string
		method string
		path   string
		body   any
	}{
		{
			"member put",
			http.MethodPut,
			"/api/v1/tenants/" + tenantA + "/members/" + string(userID),
			map[string]any{"active": true},
		},
		{
			"member sso exempt",
			http.MethodPut,
			"/api/v1/tenants/" + tenantA + "/members/" + string(userID) + "/sso-exempt",
			map[string]any{"sso_exempt": true},
		},
		{
			"provider create",
			http.MethodPost,
			"/api/v1/tenants/" + tenantA + "/sso/providers",
			map[string]any{"protocol": "saml", "name": "x", "provisioning": "jit"},
		},
		{
			"provider update",
			http.MethodPut,
			"/api/v1/tenants/" + tenantA + "/sso/providers/" + idpA,
			map[string]any{"protocol": "saml", "name": "x", "provisioning": "jit"},
		},
		{
			"domain claim",
			http.MethodPost,
			"/api/v1/tenants/" + tenantA + "/sso/providers/" + idpA + "/domains",
			map[string]any{"domain": "d.example"},
		},
		{
			"domain verify",
			http.MethodPost,
			"/api/v1/tenants/" + tenantA + "/sso/providers/" + idpA + "/domains/d.example/verify",
			nil,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t)
			r.providers.put(authn.SSOProvider{ID: idpA, Tenant: tenantA, Protocol: authn.SSOProtocolSAML, Provisioning: authn.ProvisioningJIT})
			rec := r.do(tc.method, tc.path, tc.body, impersonating()...)
			if rec.Code != http.StatusForbidden {
				t.Fatalf("status = %d, want 403; body %s", rec.Code, rec.Body.String())
			}
			if got := problemType(t, rec.Body.String()); got != impersonationRestrictedProblemType {
				t.Errorf("problem type = %q, want %q", got, impersonationRestrictedProblemType)
			}
			if n := r.decider.count(); n != 0 {
				t.Errorf("the Decider was asked %d times, want none", n)
			}
			if n := r.verification.readCount(); n != 0 {
				t.Errorf("the signup state was read %d times, want none", n)
			}
			if n := r.accounts.getCalls; n != 0 {
				t.Errorf("accounts were read %d times, want none", n)
			}
			if n := r.members.membershipReads + r.members.listCalls + r.members.tenantsCalls; n != 0 {
				t.Errorf("memberships were read %d times, want none", n)
			}
			if n := len(r.members.puts) + r.members.rmd; n != 0 {
				t.Errorf("memberships were written %d times, want none", n)
			}
			if n := r.providers.getCalls + r.providers.listCalls + r.providers.domainReads; n != 0 {
				t.Errorf("providers or domains were read %d times, want none", n)
			}
			if n := len(r.providers.puts) + r.providers.deletes + len(r.providers.domains) + r.providers.reverify; n != 0 {
				t.Errorf("providers or domains were written %d times, want none", n)
			}
			if n := len(r.audit.entries()); n != 0 {
				t.Errorf("%d audit rows were written, want none", n)
			}
		})
	}
}
