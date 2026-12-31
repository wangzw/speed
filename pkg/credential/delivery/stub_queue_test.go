package delivery

import (
	"testing"

	"github.com/vislake/speed/pkg/credential"
)

// TestQueuePlaceholders checks that the queue's push and HolderChanged do
// nothing and that drain finds an empty queue.
func TestQueuePlaceholders(t *testing.T) {
	d := placeholderDelivery(t)
	ctx := t.Context()
	env := credential.Holder{Kind: "sandbox", ID: "env-1"}

	d.queue.push("acme", env)
	if err := d.queue.drain(ctx); err != nil {
		t.Errorf("drain = %v, want nil", err)
	}
	var listener credential.Listener = d
	listener.HolderChanged(ctx, "acme", env)
}
