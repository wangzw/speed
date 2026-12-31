package delivery

import (
	"testing"

	"github.com/vislake/speed/pkg/credential"
)

// TestConvergeSeamsArePlaceholders checks that the convergence seams and
// methods answer errNotImplemented, except the ones that have no error to
// answer with: HolderChanged and a queue's push do nothing, drain finds an
// empty queue, and registerGauges registers nothing.
func TestConvergeSeamsArePlaceholders(t *testing.T) {
	d := placeholderDelivery(t)
	ctx := t.Context()
	env := credential.Holder{Kind: "sandbox", ID: "env-1"}

	expectNotImplemented(t, "converge(foreground)", d.converger.converge(ctx, env, true))
	expectNotImplemented(t, "converge(background)", d.converger.converge(ctx, env, false))
	lease, err := d.leases.acquire(ctx, env, true)
	expectNotImplemented(t, "acquire", err)
	if lease != nil {
		t.Errorf("acquire returned the lease %v together with an error", lease)
	}

	d.queue.push("acme", env)
	if drainErr := d.queue.drain(ctx); drainErr != nil {
		t.Errorf("drain = %v, want nil", drainErr)
	}

	var api Deliveries = d
	expectNotImplemented(t, "Sync", api.Sync(ctx, env))
	var listener credential.Listener = d
	listener.HolderChanged(ctx, "acme", env)

	expectNotImplemented(t, "convergeRound", d.convergeRound(ctx))
	expectNotImplemented(t, "livenessRound", d.livenessRound(ctx))

	_, meter := readerFor(t)
	registration, err := d.registerGauges(meter)
	if err != nil || registration != nil {
		t.Errorf("registerGauges = %v, %v, want nil, nil", registration, err)
	}
}
