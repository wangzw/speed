package admin

import (
	"testing"

	"github.com/vislake/speed/pkg/audit"
	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authz/guard"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/internal/routecontract"
	"github.com/vislake/speed/pkg/tenant"
)

// TestRouteContract checks that the routes the module registers are the operations its two fragments declare.
func TestRouteContract(t *testing.T) {
	routecontract.Check(t, routecontract.Case{
		Module:    Module(),
		Endpoints: []string{"api"},
		Stubs: []core.Module{
			routecontract.StandIn("stand-in.credentials", &stubCredentials{}, (*credential.Credentials)(nil)),
			routecontract.StandIn("stand-in.authorizer", &stubAuthorizer{}, (*credential.Authorizer)(nil)),
			routecontract.StandIn("stand-in.guard", &stubGuard{allow: true}, (*guard.Guard)(nil)),
			routecontract.StandIn("stand-in.verification", &stubVerification{}, (*authn.SignupVerification)(nil)),
			routecontract.StandIn("stand-in.scope", &stubScope{covered: map[string]bool{"api": true}}, (*authn.ScopeGuard)(nil)),
			routecontract.StandIn("stand-in.memberships", &stubMemberships{}, (*authn.Memberships)(nil)),
			routecontract.StandIn("stand-in.tenancy", &stubTenancy{resolving: map[string]bool{"api": true}}, (*tenant.EndpointTenancy)(nil)),
			routecontract.StandIn("stand-in.audit", &recordingAudit{}, (*audit.Audit)(nil)),
		},
		Config: routecontract.Config(map[string]any{
			ConfigNamespace: map[string]any{"endpoints": []string{"api"}},
		}),
	})
}
