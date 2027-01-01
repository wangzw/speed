package memory

import (
	"context"
	"errors"
	"testing"

	"github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/event"
)

type oneReplica struct{}

func (oneReplica) Decode(_ string, target any) error {
	if cfg, ok := target.(*Config); ok {
		cfg.Replicas = 1
	}
	return nil
}

// A module that the registry stops after the bus has what it publishes during
// its own stop stage handed to the subscribers.
func TestAModuleStoppingAfterTheBusHasItsPublishDelivered(t *testing.T) {
	var (
		bus          event.Bus
		startedFirst bool
		stopped      bool
		publishErr   error
		received     int
	)
	publisher := core.Module{
		// A name sorting before the bus's and no Requires make the registry
		// construct this module first, so it stops after the bus.
		Name: "aa.publisher",
		Init: func(_ context.Context, reg *core.Registry, _ any) error {
			var err error
			bus, err = core.Resolve[event.Bus](reg)
			return err
		},
		Start: func(ctx context.Context, _ *core.Registry, _ any) error {
			startedFirst = errors.Is(bus.Publish(ctx, event.Event{Type: "starting"}), event.ErrNotStarted)
			return nil
		},
		Stop: func(ctx context.Context, _ *core.Registry, _ any) error {
			stopped = true
			publishErr = bus.Publish(ctx, event.Event{Type: "draining"})
			return nil
		},
	}
	subscriber := core.Module{
		Name: "zz.subscriber",
		Init: func(_ context.Context, reg *core.Registry, _ any) error {
			b, err := core.Resolve[event.Bus](reg)
			if err != nil {
				return err
			}
			b.Subscribe("draining", "zz.subscriber", func(context.Context, event.Event) error {
				received++
				return nil
			})
			return nil
		},
	}
	reg := core.New()
	reg.Register(config.Module())
	reg.Supply(oneReplica{}, config.ModuleName)
	reg.Register(Module())
	reg.Register(publisher)
	reg.Register(subscriber)
	if err := reg.Drive(context.Background(), core.Drive{
		Depth:        core.StageStart,
		Participants: []string{ModuleName, publisher.Name, subscriber.Name},
	}); err != nil {
		t.Fatalf("Drive: %v", err)
	}
	if !startedFirst {
		t.Fatal("the bus accepted a publish in the publisher's Start, so the publisher neither starts " +
			"before the bus nor stops after it, and the case no longer exercises that order")
	}
	if !stopped {
		t.Fatal("the registry never ran the publisher's stop stage")
	}
	if publishErr != nil {
		t.Errorf("Publish during a later module's stop stage gave %v, want it accepted", publishErr)
	}
	if received != 1 {
		t.Errorf("the subscriber received the event published during the stop stage %d time(s), want 1", received)
	}
}
