package login

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/internal/routefixture"
	"github.com/vislake/speed/pkg/internal/routecontract"
	kvmemory "github.com/vislake/speed/pkg/kv/memory"
)

// TestTheDeclaredOperationsAreTheRoutesTheModuleRegisters holds that the declared operations and the registered routes agree.
func TestTheDeclaredOperationsAreTheRoutesTheModuleRegisters(t *testing.T) {
	stubs, config := routefixture.Assembly(t, Module())
	stubs = append(stubs, kvmemory.Module())
	stubs = append(stubs, routefixture.Seams(
		(*authn.Accounts)(nil),
		(*authn.AccountAdmin)(nil),
		(*authn.Signups)(nil),
		(*authn.SignupVerification)(nil),
		(*authn.Passwords)(nil),
		(*authn.Memberships)(nil),
		(*authn.Throttle)(nil),
		(*authn.Sessions)(nil),
		(*authn.MFA)(nil),
		(*authn.LoginMethod)(nil),
		(*authn.SMSCodes)(nil),
		(*authn.EmailCodeSender)(nil),
		(*authn.HumanVerifier)(nil),
	)...)
	routecontract.Check(t, routecontract.Case{
		Module: Module(),
		Stubs:  stubs,
		Config: config,
	})
}

// TestTheSelfServiceRoutesAndSignedInStartDeclareTheServiceAccountRefusal holds that the eight
// self-service routes and the signed-in start declare the 403 account-unavailable they answer.
func TestTheSelfServiceRoutesAndSignedInStartDeclareTheServiceAccountRefusal(t *testing.T) {
	var doc struct {
		Paths map[string]map[string]struct {
			Responses map[string]struct {
				Description string `json:"description"`
			} `json:"responses"`
		} `json:"paths"`
	}
	if err := json.Unmarshal(loginFragment, &doc); err != nil {
		t.Fatalf("the fragment is not JSON: %v", err)
	}
	for _, c := range []struct {
		method string
		path   string
	}{
		{http.MethodPut, "/auth/password"},
		{http.MethodPost, "/auth/phone"},
		{http.MethodPost, "/auth/phone/verify"},
		{http.MethodPost, "/auth/identifiers"},
		{http.MethodPost, "/auth/identifiers/verify"},
		{http.MethodPut, "/auth/identifiers/{id}"},
		{http.MethodDelete, "/auth/identifiers/{id}"},
		{http.MethodDelete, "/auth/links/{id}"},
		{http.MethodPost, pathFlowsAuth},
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
		if !strings.Contains(refusal.Description, "account-unavailable") {
			t.Errorf("the 403 of %s %s reads %q, want it to name account-unavailable", c.method, c.path, refusal.Description)
		}
	}
}

// TestTheSelfServiceRoutesAndSignedInStartDeclareTheImpersonationRefusal holds that the eight
// self-service routes and the signed-in start declare the 403 impersonation-restricted they answer.
func TestTheSelfServiceRoutesAndSignedInStartDeclareTheImpersonationRefusal(t *testing.T) {
	var doc struct {
		Paths map[string]map[string]struct {
			Responses map[string]struct {
				Description string `json:"description"`
			} `json:"responses"`
		} `json:"paths"`
	}
	if err := json.Unmarshal(loginFragment, &doc); err != nil {
		t.Fatalf("the fragment is not JSON: %v", err)
	}
	for _, c := range []struct {
		method string
		path   string
	}{
		{http.MethodPut, "/auth/password"},
		{http.MethodPost, "/auth/phone"},
		{http.MethodPost, "/auth/phone/verify"},
		{http.MethodPost, "/auth/identifiers"},
		{http.MethodPost, "/auth/identifiers/verify"},
		{http.MethodPut, "/auth/identifiers/{id}"},
		{http.MethodDelete, "/auth/identifiers/{id}"},
		{http.MethodDelete, "/auth/links/{id}"},
		{http.MethodPost, pathFlowsAuth},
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

// TestTheSignedInStartDeclaresTheContactRequiredRefusal holds that the signed-in start declares the contact-required 403 beside its shared refusal.
func TestTheSignedInStartDeclaresTheContactRequiredRefusal(t *testing.T) {
	var doc struct {
		Paths map[string]map[string]struct {
			Responses map[string]struct {
				Description string `json:"description"`
			} `json:"responses"`
		} `json:"paths"`
	}
	if err := json.Unmarshal(loginFragment, &doc); err != nil {
		t.Fatalf("the fragment is not JSON: %v", err)
	}
	op, ok := doc.Paths[pathFlowsAuth]["post"]
	if !ok {
		t.Fatalf("the fragment declares no POST %s", pathFlowsAuth)
	}
	refusal, ok := op.Responses["403"]
	if !ok {
		t.Fatalf("POST %s declares no 403", pathFlowsAuth)
	}
	if !strings.Contains(refusal.Description, "contact-required") {
		t.Errorf("the 403 reads %q, want it to name contact-required", refusal.Description)
	}
}
