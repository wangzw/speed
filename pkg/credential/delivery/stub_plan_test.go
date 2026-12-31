package delivery

import (
	"testing"

	"github.com/vislake/speed/pkg/credential"
)

// TestPlanMethodsArePlaceholders checks that the five methods that apply a plan
// and are not implemented yet answer errNotImplemented and nothing else.
func TestPlanMethodsArePlaceholders(t *testing.T) {
	var api Deliveries = placeholderDelivery(t)
	ctx := t.Context()
	env := credential.Holder{Kind: "sandbox", ID: "env-1"}

	expectNotImplemented(t, "Apply", api.Apply(ctx, env, Plan{}))
	_, err := api.Env(ctx, env)
	expectNotImplemented(t, "Env", err)
	_, err = api.Status(ctx, env)
	expectNotImplemented(t, "Status", err)
	expectNotImplemented(t, "Withdraw", api.Withdraw(ctx, env))
	expectNotImplemented(t, "Forget", api.Forget(ctx, env))
}
