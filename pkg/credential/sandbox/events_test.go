package sandbox

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/vislake/speed/pkg/credential/delivery"
	"github.com/vislake/speed/pkg/event"
	sbx "github.com/vislake/speed/pkg/sandbox"
	"github.com/vislake/speed/pkg/tenant"
)

// eventsSubscribed returns the handler subscribed to eventType after
// subscribing p to a fresh bus.
func eventsSubscribed(t *testing.T, p *product, eventType string) event.Handler {
	t.Helper()
	bus := &fakeBus{}
	p.subscribe(bus)
	handlers := bus.handlers(eventType)
	if len(handlers) != 1 {
		t.Fatalf("%d handlers subscribed to %s, want 1", len(handlers), eventType)
	}
	return handlers[0]
}

func eventsStateEvent(eventType, tenantID, sandboxID string) event.Event {
	return event.Event{
		Type:     eventType,
		TenantID: tenantID,
		Payload:  sbx.StateChanged{SandboxID: sandboxID},
	}
}

// eventsNoDeliveryCalls fails the test when the delivery layer or the tenant
// roster saw a call.
func eventsNoDeliveryCalls(t *testing.T, r *testRig) {
	t.Helper()
	if n := r.deliveries.syncCalls.count() + r.deliveries.forgetCalls.count() + r.deliveries.otherCalls.count(); n != 0 {
		t.Errorf("the delivery layer saw %d calls, want none", n)
	}
	if n := r.catalog.enterCalls.count() + r.catalog.enterRegisteredCalls.count(); n != 0 {
		t.Errorf("the tenant roster was entered %d times, want never", n)
	}
}

// TestSubscribeRegistersBothEvents checks that subscribe registers one handler
// for the resumed and one for the destroyed event under the module name, and
// none for the suspended event.
func TestSubscribeRegistersBothEvents(t *testing.T) {
	r := newTestProduct(t)
	bus := &fakeBus{}
	r.p.subscribe(bus)

	calls := bus.subscribeCalls.all()
	if len(calls) != 2 {
		t.Fatalf("%d subscriptions, want 2: %+v", len(calls), calls)
	}
	seen := map[string]int{}
	for _, c := range calls {
		seen[c.EventType]++
		if c.Name != ModuleName {
			t.Errorf("%s subscribed as %q, want %q", c.EventType, c.Name, ModuleName)
		}
		if c.Handler == nil {
			t.Errorf("%s has a nil handler", c.EventType)
		}
	}
	if seen[sbx.EventStateResumed] != 1 || seen[sbx.EventStateDestroyed] != 1 {
		t.Errorf("subscriptions = %v, want one resumed and one destroyed", seen)
	}
	if got := bus.handlers(sbx.EventStateSuspended); len(got) != 0 {
		t.Errorf("%d handlers for %s, want none", len(got), sbx.EventStateSuspended)
	}
	if n := bus.publishCalls.count(); n != 0 {
		t.Errorf("subscribe published %d events", n)
	}
}

// TestResumedSyncsInTenant checks that a resumed event enters the event's
// tenant through Enter, not EnterRegistered, and that Sync receives the
// sandbox as a sandbox-kind environment in that tenant.
func TestResumedSyncsInTenant(t *testing.T) {
	r := newTestProduct(t)
	handle := eventsSubscribed(t, r.p, sbx.EventStateResumed)

	if err := handle(t.Context(), eventsStateEvent(sbx.EventStateResumed, "t1", "sb-1")); err != nil {
		t.Fatalf("handler = %v, want nil", err)
	}

	enters := r.catalog.enterCalls.all()
	if len(enters) != 1 || enters[0].ID != "t1" {
		t.Errorf("Enter calls = %+v, want one for t1", enters)
	}
	if n := r.catalog.enterRegisteredCalls.count(); n != 0 {
		t.Errorf("EnterRegistered called %d times, want never", n)
	}
	syncs := r.deliveries.syncCalls.all()
	if len(syncs) != 1 {
		t.Fatalf("%d Sync calls, want 1", len(syncs))
	}
	if want := (delivery.Environment{Kind: "sandbox", ID: "sb-1"}); syncs[0].Env != want {
		t.Errorf("Sync environment = %+v, want %+v", syncs[0].Env, want)
	}
	if syncs[0].Tenant != "t1" {
		t.Errorf("Sync ran in tenant %q, want t1", syncs[0].Tenant)
	}
	if n := r.deliveries.forgetCalls.count(); n != 0 {
		t.Errorf("Forget called %d times on a resumed event", n)
	}
}

// TestResumedSkipsUnservedTenant checks that a disabled or deleted tenant is
// not synchronised, the handler answers nil and one debug line names the
// tenant and the sandbox.
func TestResumedSkipsUnservedTenant(t *testing.T) {
	for _, refused := range []error{tenant.ErrTenantDisabled, tenant.ErrTenantDeleted} {
		t.Run(refused.Error(), func(t *testing.T) {
			r := newTestProduct(t)
			r.catalog.enterFn = func(context.Context, tenant.ID) error {
				return fmt.Errorf("roster: %w", refused)
			}
			handle := eventsSubscribed(t, r.p, sbx.EventStateResumed)

			if err := handle(t.Context(), eventsStateEvent(sbx.EventStateResumed, "t1", "sb-1")); err != nil {
				t.Fatalf("handler = %v, want nil", err)
			}

			if n := r.deliveries.syncCalls.count(); n != 0 {
				t.Errorf("Sync called %d times for an unserved tenant", n)
			}
			logs := r.logs.String()
			for _, want := range []string{"level=DEBUG", "tenant_id=t1", "sandbox_id=sb-1"} {
				if !strings.Contains(logs, want) {
					t.Errorf("log %q lacks %q", logs, want)
				}
			}
			if strings.Contains(logs, "level=WARN") || strings.Contains(logs, "level=ERROR") {
				t.Errorf("log %q has a warning or an error", logs)
			}
		})
	}
}

// TestResumedWithoutPlan checks that a sandbox without a plan, whose Sync
// answers ErrNotFound, is a success.
func TestResumedWithoutPlan(t *testing.T) {
	r := newTestProduct(t)
	r.deliveries.syncFn = func(context.Context, delivery.Environment) error {
		return fmt.Errorf("sync: %w", delivery.ErrNotFound)
	}
	handle := eventsSubscribed(t, r.p, sbx.EventStateResumed)

	if err := handle(t.Context(), eventsStateEvent(sbx.EventStateResumed, "t1", "sb-1")); err != nil {
		t.Errorf("handler = %v, want nil", err)
	}
	if n := r.deliveries.syncCalls.count(); n != 1 {
		t.Errorf("Sync called %d times, want 1", n)
	}
}

// TestResumedPassesSyncError checks that a Sync failure other than ErrNotFound
// and an Enter failure other than a refused tenant reach the bus, keeping the
// cause and naming the sandbox and the tenant, and that nothing is retried.
func TestResumedPassesSyncError(t *testing.T) {
	t.Run("sync", func(t *testing.T) {
		r := newTestProduct(t)
		r.deliveries.syncFn = func(context.Context, delivery.Environment) error { return errScripted }
		handle := eventsSubscribed(t, r.p, sbx.EventStateResumed)

		err := handle(t.Context(), eventsStateEvent(sbx.EventStateResumed, "t1", "sb-1"))
		if !errors.Is(err, errScripted) {
			t.Fatalf("handler = %v, want the Sync error", err)
		}
		if !strings.Contains(err.Error(), `"sb-1"`) || !strings.Contains(err.Error(), `"t1"`) {
			t.Errorf("handler = %q, want it to name the sandbox and the tenant", err)
		}
		if errors.Is(err, delivery.ErrNotFound) {
			t.Errorf("handler = %v wraps ErrNotFound", err)
		}
		if n := r.deliveries.syncCalls.count(); n != 1 {
			t.Errorf("Sync called %d times, want 1", n)
		}
	})
	t.Run("enter", func(t *testing.T) {
		r := newTestProduct(t)
		r.catalog.enterFn = func(context.Context, tenant.ID) error { return errScripted }
		handle := eventsSubscribed(t, r.p, sbx.EventStateResumed)

		err := handle(t.Context(), eventsStateEvent(sbx.EventStateResumed, "t1", "sb-1"))
		if !errors.Is(err, errScripted) {
			t.Fatalf("handler = %v, want the Enter error", err)
		}
		if n := r.deliveries.syncCalls.count(); n != 0 {
			t.Errorf("Sync called %d times after a failed Enter", n)
		}
		if n := r.catalog.enterCalls.count(); n != 1 {
			t.Errorf("Enter called %d times, want 1", n)
		}
	})
}

// TestDestroyedForgetsThroughEnterRegistered checks that a destroyed event
// enters the event's tenant through EnterRegistered, not Enter, and that
// Forget receives the sandbox as a sandbox-kind environment in that tenant.
func TestDestroyedForgetsThroughEnterRegistered(t *testing.T) {
	r := newTestProduct(t)
	r.catalog.enterFn = func(context.Context, tenant.ID) error { return tenant.ErrTenantDisabled }
	handle := eventsSubscribed(t, r.p, sbx.EventStateDestroyed)

	if err := handle(t.Context(), eventsStateEvent(sbx.EventStateDestroyed, "t1", "sb-1")); err != nil {
		t.Fatalf("handler = %v, want nil", err)
	}

	if n := r.catalog.enterCalls.count(); n != 0 {
		t.Errorf("Enter called %d times, want never", n)
	}
	enters := r.catalog.enterRegisteredCalls.all()
	if len(enters) != 1 || enters[0].ID != "t1" {
		t.Errorf("EnterRegistered calls = %+v, want one for t1", enters)
	}
	forgets := r.deliveries.forgetCalls.all()
	if len(forgets) != 1 {
		t.Fatalf("%d Forget calls, want 1", len(forgets))
	}
	if want := (delivery.Environment{Kind: "sandbox", ID: "sb-1"}); forgets[0].Env != want {
		t.Errorf("Forget environment = %+v, want %+v", forgets[0].Env, want)
	}
	if forgets[0].Tenant != "t1" {
		t.Errorf("Forget ran in tenant %q, want t1", forgets[0].Tenant)
	}
	if n := r.deliveries.syncCalls.count(); n != 0 {
		t.Errorf("Sync called %d times on a destroyed event", n)
	}
}

// TestDestroyedWithoutPlan checks that a sandbox without a plan, whose Forget
// answers ErrNotFound, is a success.
func TestDestroyedWithoutPlan(t *testing.T) {
	r := newTestProduct(t)
	r.deliveries.forgetFn = func(context.Context, delivery.Environment) error {
		return fmt.Errorf("forget: %w", delivery.ErrNotFound)
	}
	handle := eventsSubscribed(t, r.p, sbx.EventStateDestroyed)

	if err := handle(t.Context(), eventsStateEvent(sbx.EventStateDestroyed, "t1", "sb-1")); err != nil {
		t.Errorf("handler = %v, want nil", err)
	}
	if n := r.deliveries.forgetCalls.count(); n != 1 {
		t.Errorf("Forget called %d times, want 1", n)
	}
}

// TestDestroyedPassesForgetError checks that a Forget failure other than
// ErrNotFound and an EnterRegistered failure reach the bus, keeping the cause
// and naming the sandbox and the tenant, and that nothing is retried.
func TestDestroyedPassesForgetError(t *testing.T) {
	t.Run("forget", func(t *testing.T) {
		r := newTestProduct(t)
		r.deliveries.forgetFn = func(context.Context, delivery.Environment) error { return errScripted }
		handle := eventsSubscribed(t, r.p, sbx.EventStateDestroyed)

		err := handle(t.Context(), eventsStateEvent(sbx.EventStateDestroyed, "t1", "sb-1"))
		if !errors.Is(err, errScripted) {
			t.Fatalf("handler = %v, want the Forget error", err)
		}
		if !strings.Contains(err.Error(), `"sb-1"`) || !strings.Contains(err.Error(), `"t1"`) {
			t.Errorf("handler = %q, want it to name the sandbox and the tenant", err)
		}
		if n := r.deliveries.forgetCalls.count(); n != 1 {
			t.Errorf("Forget called %d times, want 1", n)
		}
	})
	t.Run("enter registered", func(t *testing.T) {
		r := newTestProduct(t)
		r.catalog.enterRegisteredFn = func(context.Context, tenant.ID) error { return errScripted }
		handle := eventsSubscribed(t, r.p, sbx.EventStateDestroyed)

		err := handle(t.Context(), eventsStateEvent(sbx.EventStateDestroyed, "t1", "sb-1"))
		if !errors.Is(err, errScripted) {
			t.Fatalf("handler = %v, want the EnterRegistered error", err)
		}
		if n := r.deliveries.forgetCalls.count(); n != 0 {
			t.Errorf("Forget called %d times after a failed EnterRegistered", n)
		}
	})
}

// TestStateEventRejectsBadPayload checks that, for both subscribed events, a
// payload that is not a StateChanged, one without sandbox_id and an event
// without a tenant answer an error and reach neither the roster nor the
// delivery layer.
func TestStateEventRejectsBadPayload(t *testing.T) {
	const secret = "payload-marker-7f3a"
	cases := []struct {
		name     string
		tenantID string
		payload  any
		wantIs   error
	}{
		{"no payload", "t1", nil, event.ErrNoPayload},
		{"not an object", "t1", secret, nil},
		{"wrong field type", "t1", map[string]any{"sandbox_id": 7, "note": secret}, nil},
		{"missing sandbox id", "t1", map[string]any{"note": secret}, nil},
		{"empty sandbox id", "t1", sbx.StateChanged{}, nil},
		{"missing tenant", "", sbx.StateChanged{SandboxID: "sb-1"}, nil},
	}
	for _, eventType := range []string{sbx.EventStateResumed, sbx.EventStateDestroyed} {
		for _, c := range cases {
			t.Run(eventType+"/"+c.name, func(t *testing.T) {
				r := newTestProduct(t)
				handle := eventsSubscribed(t, r.p, eventType)

				err := handle(t.Context(), event.Event{Type: eventType, TenantID: c.tenantID, Payload: c.payload})

				if err == nil {
					t.Fatal("handler = nil, want an error")
				}
				if c.wantIs != nil && !errors.Is(err, c.wantIs) {
					t.Errorf("handler = %v, want it to wrap %v", err, c.wantIs)
				}
				if strings.Contains(err.Error(), secret) {
					t.Errorf("handler = %q carries the payload's content", err)
				}
				if errors.Is(err, delivery.ErrNotFound) {
					t.Errorf("handler = %v wraps ErrNotFound, which would pass for success", err)
				}
				eventsNoDeliveryCalls(t, r)
			})
		}
	}
}
