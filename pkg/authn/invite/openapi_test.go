package invite

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/vislake/speed/pkg/audit"
	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/internal/mount"
	"github.com/vislake/speed/pkg/authn/internal/routefixture"
	"github.com/vislake/speed/pkg/internal/openapigen"
	"github.com/vislake/speed/pkg/internal/routecontract"
	"github.com/vislake/speed/pkg/kv"
)

// TestTheDeclaredOperationsAreTheRoutesTheModuleRegisters checks that the OpenAPI
// fragment and the module's registrations agree.
func TestTheDeclaredOperationsAreTheRoutesTheModuleRegisters(t *testing.T) {
	stubs, config := routefixture.Assembly(t, Module())
	stubs = append(stubs, routefixture.Seams(
		(*authn.Accounts)(nil),
		(*authn.SignupVerification)(nil),
		(*authn.Memberships)(nil),
		(*authn.TenantDescriptionResolver)(nil),
		(*audit.Audit)(nil),
		(*kv.KV)(nil),
	)...)
	routecontract.Check(t, routecontract.Case{
		Module: Module(),
		Stubs:  stubs,
		Config: config,
	})
}

// TestTheIssueOperationPublishesTheImpersonationRefusal checks that the tenants
// fragment's issue 403 answer names impersonation-restricted.
func TestTheIssueOperationPublishesTheImpersonationRefusal(t *testing.T) {
	generated, err := openapigen.Generate(fragmentTitle, fragmentVersion, tenantOperations)
	if err != nil {
		t.Fatalf("generating %s: %v", tenantsFragmentPath, err)
	}
	var document struct {
		Paths map[string]map[string]struct {
			Responses map[string]struct {
				Description string `json:"description"`
			} `json:"responses"`
		} `json:"paths"`
	}
	if err := json.Unmarshal(generated, &document); err != nil {
		t.Fatalf("parsing %s: %v", tenantsFragmentPath, err)
	}
	operation, ok := document.Paths["/{tenant}/invitations"]["post"]
	if !ok {
		t.Fatalf("%s does not declare POST /{tenant}/invitations", tenantsFragmentPath)
	}
	forbidden, ok := operation.Responses["403"]
	if !ok {
		t.Fatalf("POST /{tenant}/invitations declares no 403 answer")
	}
	if !strings.Contains(forbidden.Description, mount.CodeImpersonationRestricted) {
		t.Errorf("the 403 answer does not name %s: %s", mount.CodeImpersonationRestricted, forbidden.Description)
	}
}

// TestTheAcceptOperationPublishesEveryConflictProblemCode checks that the public
// fragment's 409 answer names every conflict code.
func TestTheAcceptOperationPublishesEveryConflictProblemCode(t *testing.T) {
	generated, err := openapigen.Generate(fragmentTitle, fragmentVersion, publicOperations)
	if err != nil {
		t.Fatalf("generating %s: %v", publicFragmentPath, err)
	}
	var document struct {
		Paths map[string]map[string]struct {
			Responses map[string]struct {
				Description string `json:"description"`
			} `json:"responses"`
		} `json:"paths"`
	}
	if err := json.Unmarshal(generated, &document); err != nil {
		t.Fatalf("parsing %s: %v", publicFragmentPath, err)
	}
	operation, ok := document.Paths["/auth/invitations/{token}"]["post"]
	if !ok {
		t.Fatalf("%s does not declare POST /auth/invitations/{token}", publicFragmentPath)
	}
	conflict, ok := operation.Responses["409"]
	if !ok {
		t.Fatalf("POST /auth/invitations/{token} declares no 409 answer")
	}
	for _, code := range []string{"invitation-terminal", "invitation-tenant-inactive", "membership-inactive"} {
		if !strings.Contains(conflict.Description, code) {
			t.Errorf("the 409 answer does not name %s: %s", code, conflict.Description)
		}
	}
}
