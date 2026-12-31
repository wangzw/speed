package sandbox

import (
	"context"
	"errors"
	"fmt"

	"github.com/vislake/speed/pkg/credential/delivery"
	"github.com/vislake/speed/pkg/event"
	sbx "github.com/vislake/speed/pkg/sandbox"
	"github.com/vislake/speed/pkg/tenant"
)

// subscribe registers the product for the sandbox events it reacts to: a
// resumed sandbox is synchronised and a destroyed one is forgotten. A failure
// is not retried; the callers' own Sync and the delivery layer's liveness
// check cover a lost or failed event.
func (p *product) subscribe(bus event.Bus) {
	bus.Subscribe(sbx.EventStateResumed, ModuleName, p.eventsOnResumed)
	bus.Subscribe(sbx.EventStateDestroyed, ModuleName, p.eventsOnDestroyed)
}

// eventsOnResumed rewrites what the sandbox's compute instance lost. A tenant
// the roster does not serve is skipped.
func (p *product) eventsOnResumed(ctx context.Context, evt event.Event) error {
	state, err := eventsDecode(evt)
	if err != nil {
		return err
	}
	tenantCtx, err := p.catalog.Enter(ctx, tenant.ID(evt.TenantID))
	if err != nil {
		if errors.Is(err, tenant.ErrTenantDisabled) || errors.Is(err, tenant.ErrTenantDeleted) {
			p.logger.DebugContext(ctx, "credential.sandbox: skipped the sync of a sandbox of an unserved tenant",
				"tenant_id", evt.TenantID, "sandbox_id", state.SandboxID)
			return nil
		}
		return fmt.Errorf("credential.sandbox: enter tenant %q for the resumed sandbox %q: %w", evt.TenantID, state.SandboxID, err)
	}
	err = p.deliveries.Sync(tenantCtx, delivery.Environment{Kind: Kind, ID: state.SandboxID})
	if err != nil && !errors.Is(err, delivery.ErrNotFound) {
		return fmt.Errorf("credential.sandbox: sync the resumed sandbox %q of tenant %q: %w", state.SandboxID, evt.TenantID, err)
	}
	return nil
}

// eventsOnDestroyed drops the delivery state of a destroyed sandbox, also
// for a tenant the roster no longer serves.
func (p *product) eventsOnDestroyed(ctx context.Context, evt event.Event) error {
	state, err := eventsDecode(evt)
	if err != nil {
		return err
	}
	tenantCtx, err := p.catalog.EnterRegistered(ctx, tenant.ID(evt.TenantID))
	if err != nil {
		return fmt.Errorf("credential.sandbox: enter tenant %q for the destroyed sandbox %q: %w", evt.TenantID, state.SandboxID, err)
	}
	err = p.deliveries.Forget(tenantCtx, delivery.Environment{Kind: Kind, ID: state.SandboxID})
	if err != nil && !errors.Is(err, delivery.ErrNotFound) {
		return fmt.Errorf("credential.sandbox: forget the destroyed sandbox %q of tenant %q: %w", state.SandboxID, evt.TenantID, err)
	}
	return nil
}

// eventsDecode reads the sandbox state payload of evt and checks that the
// event names a sandbox and a tenant. Its errors carry no payload content.
func eventsDecode(evt event.Event) (sbx.StateChanged, error) {
	var state sbx.StateChanged
	if err := event.DecodePayload(evt.Payload, &state); err != nil {
		return sbx.StateChanged{}, fmt.Errorf("credential.sandbox: the payload of event %q is not a sandbox state change: %w", evt.Type, err)
	}
	if state.SandboxID == "" {
		return sbx.StateChanged{}, fmt.Errorf("credential.sandbox: the payload of event %q names no sandbox", evt.Type)
	}
	if evt.TenantID == "" {
		return sbx.StateChanged{}, fmt.Errorf("credential.sandbox: event %q of sandbox %q names no tenant", evt.Type, state.SandboxID)
	}
	return state, nil
}
