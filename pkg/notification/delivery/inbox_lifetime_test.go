package delivery

import (
	"testing"
	"time"

	"github.com/vislake/speed/pkg/notification"
)

// TestTheInAppMessageCarriesItsTypeLifetime checks that a positive InboxTTL
// makes the delivered in-app message expire one lifetime after the send.
func TestTheInAppMessageCarriesItsTypeLifetime(t *testing.T) {
	const lifetime = time.Hour
	spec := defaultSpec()
	spec.InboxTTL = lifetime
	r := newRig(t, func(h *host) {
		h.specs = map[string]notification.TypeSpec{"test.declarer": spec}
	})
	ctx := r.tenantCtx("t1")
	r.setChannels(notification.ChannelInApp)

	before := time.Now().UTC()
	if _, err := r.p.Handle(ctx, jobOf(t, dispatch("u1", "occ-1", validParams())), nil); err != nil {
		t.Fatalf("the delivery failed: %v", err)
	}
	after := time.Now().UTC()

	msg := r.inbox.last()
	if msg.ExpiresAt == nil {
		t.Fatal("the delivered message has no expiry, want the send instant plus InboxTTL")
	}
	earliest := before.Add(lifetime)
	latest := after.Add(lifetime)
	if msg.ExpiresAt.Before(earliest) || msg.ExpiresAt.After(latest) {
		t.Errorf("the message expires at %s, want within [%s, %s]", msg.ExpiresAt, earliest, latest)
	}
}

// TestTheInAppMessageWithoutALifetimeNeverExpires checks that a zero InboxTTL
// leaves the delivered in-app message without an expiry.
func TestTheInAppMessageWithoutALifetimeNeverExpires(t *testing.T) {
	r := newRig(t, nil)
	ctx := r.tenantCtx("t1")
	r.setChannels(notification.ChannelInApp)

	if _, err := r.p.Handle(ctx, jobOf(t, dispatch("u1", "occ-1", validParams())), nil); err != nil {
		t.Fatalf("the delivery failed: %v", err)
	}
	if msg := r.inbox.last(); msg.ExpiresAt != nil {
		t.Errorf("the message expires at %s, want nil for a type with zero InboxTTL", msg.ExpiresAt)
	}
}
