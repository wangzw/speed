package mfa

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/internal/routefixture"
	"github.com/vislake/speed/pkg/internal/routecontract"
)

// TestTheFactorWritesDeclareTheServiceAccountRefusal holds that PATCH and DELETE on a factor
// declare the 403 account-unavailable they answer.
func TestTheFactorWritesDeclareTheServiceAccountRefusal(t *testing.T) {
	var doc struct {
		Paths map[string]map[string]struct {
			Responses map[string]struct {
				Description string `json:"description"`
			} `json:"responses"`
		} `json:"paths"`
	}
	if err := json.Unmarshal(mfaFragment, &doc); err != nil {
		t.Fatalf("the fragment is not JSON: %v", err)
	}
	for _, method := range []string{http.MethodPatch, http.MethodDelete} {
		op, ok := doc.Paths["/auth/factors/{id}"][strings.ToLower(method)]
		if !ok {
			t.Errorf("the fragment declares no %s /auth/factors/{id}", method)
			continue
		}
		refusal, ok := op.Responses["403"]
		if !ok {
			t.Errorf("%s /auth/factors/{id} declares no 403", method)
			continue
		}
		if !strings.Contains(refusal.Description, "account-unavailable") {
			t.Errorf("the 403 of %s /auth/factors/{id} reads %q, want it to name account-unavailable", method, refusal.Description)
		}
	}
}

// TestTheFactorWritesDeclareTheImpersonationRefusal holds that PATCH and DELETE on a factor
// declare the 403 impersonation-restricted they answer.
func TestTheFactorWritesDeclareTheImpersonationRefusal(t *testing.T) {
	var doc struct {
		Paths map[string]map[string]struct {
			Responses map[string]struct {
				Description string `json:"description"`
			} `json:"responses"`
		} `json:"paths"`
	}
	if err := json.Unmarshal(mfaFragment, &doc); err != nil {
		t.Fatalf("the fragment is not JSON: %v", err)
	}
	for _, method := range []string{http.MethodPatch, http.MethodDelete} {
		op, ok := doc.Paths["/auth/factors/{id}"][strings.ToLower(method)]
		if !ok {
			t.Errorf("the fragment declares no %s /auth/factors/{id}", method)
			continue
		}
		refusal, ok := op.Responses["403"]
		if !ok {
			t.Errorf("%s /auth/factors/{id} declares no 403", method)
			continue
		}
		if !strings.Contains(refusal.Description, "impersonation-restricted") {
			t.Errorf("the 403 of %s /auth/factors/{id} reads %q, want it to name impersonation-restricted", method, refusal.Description)
		}
	}
}

// TestTheDeclaredOperationsAreTheRoutesTheModuleRegisters checks that the declared operations match the routes the module registers.
func TestTheDeclaredOperationsAreTheRoutesTheModuleRegisters(t *testing.T) {
	stubs, config := routefixture.Assembly(t, Module())
	stubs = append(stubs, routefixture.Seams(
		(*authn.Accounts)(nil),
		(*authn.AccountAdmin)(nil),
		(*authn.Throttle)(nil),
	)...)
	routecontract.Check(t, routecontract.Case{
		Module: Module(),
		Stubs:  stubs,
		Config: config,
	})
}
