package guard

import (
	nethttp "net/http"
	"testing"

	"github.com/vislake/speed/pkg/authz"
)

// TestARequirementDeclaredAfterStartupIsNeverServedOpen checks that a
// requirement registered after the startup check still governs the route: a
// request without the permission is refused, not served open.
func TestARequirementDeclaredAfterStartupIsNeverServedOpen(t *testing.T) {
	r := newRig(t)
	r.enforcer.answer = func(authz.Query) (bool, error) { return false, nil }

	rp := r.orders(caller(t), func(g *gate) {
		g.Open(nethttp.MethodGet, "/orders")
		if err := g.verify(); err != nil {
			t.Fatalf("verify() = %v, want nil for the open declaration alone", err)
		}
		g.Require(nethttp.MethodGet, "/orders", authz.PermissionAccountRead)
	})

	if rp.status != nethttp.StatusForbidden {
		t.Fatalf("a route later declared to require a permission answered %d, want 403", rp.status)
	}
	if asked := r.enforcer.queries(); len(asked) != 1 {
		t.Fatalf("the engine was asked %v, want exactly one permission query: the requirement was not checked", asked)
	}
}
