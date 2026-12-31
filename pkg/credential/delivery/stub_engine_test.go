package delivery

import (
	"testing"

	"github.com/vislake/speed/pkg/credential"
)

// TestEnginePlaceholders checks that converge, in either mode, and Sync answer
// errNotImplemented.
func TestEnginePlaceholders(t *testing.T) {
	d := placeholderDelivery(t)
	ctx := t.Context()
	env := credential.Holder{Kind: "sandbox", ID: "env-1"}

	expectNotImplemented(t, "converge(foreground)", d.converger.converge(ctx, env, true))
	expectNotImplemented(t, "converge(background)", d.converger.converge(ctx, env, false))
	var api Deliveries = d
	expectNotImplemented(t, "Sync", api.Sync(ctx, env))
}
