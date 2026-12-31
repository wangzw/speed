package delivery

import (
	"testing"

	"github.com/vislake/speed/pkg/credential"
)

// TestPlanMethodsArePlaceholders checks that the six methods that apply a plan
// answer errNotImplemented and nothing else.
func TestPlanMethodsArePlaceholders(t *testing.T) {
	var api Deliveries = placeholderDelivery(t)
	ctx := t.Context()
	env := credential.Holder{Kind: "sandbox", ID: "env-1"}

	_, err := api.Prepare(ctx, "sandbox", Plan{})
	expectNotImplemented(t, "Prepare", err)
	expectNotImplemented(t, "Apply", api.Apply(ctx, env, Plan{}))
	_, err = api.Env(ctx, env)
	expectNotImplemented(t, "Env", err)
	_, err = api.Status(ctx, env)
	expectNotImplemented(t, "Status", err)
	expectNotImplemented(t, "Withdraw", api.Withdraw(ctx, env))
	expectNotImplemented(t, "Forget", api.Forget(ctx, env))
}
