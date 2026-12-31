package sandbox

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/vislake/speed/pkg/clock"
	hostconfig "github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/credential/delivery"
	"github.com/vislake/speed/pkg/event"
	"github.com/vislake/speed/pkg/log"
	sbx "github.com/vislake/speed/pkg/sandbox"
	"github.com/vislake/speed/pkg/tenant"
)

func init() { core.ProcessRegistry.Register(Module()) }

// Module is the descriptor a host registers. The sandboxes, the delivery layer,
// the helper answerer and the tenant roster are required; the clock, the logger
// and the event bus are optional. Without a bus the module subscribes to
// nothing.
func Module() core.Module {
	return core.Module{
		Name: ModuleName,
		Requires: []core.Requirement{
			{Token: (*sbx.Sandboxes)(nil)},
			{Token: (*delivery.Deliveries)(nil)},
			{Token: (*delivery.Helpers)(nil)},
			{Token: (*tenant.Catalog)(nil)},
			{Token: (*clock.Clock)(nil), Optional: true},
			{Token: (*log.Logger)(nil), Optional: true},
			{Token: (*event.Bus)(nil), Optional: true},
		},
		Provides: []core.Provision{
			{Token: (*delivery.Carrier)(nil)},
			{Token: (*sbx.CallHandler)(nil)},
			{Token: (*credential.Runner)(nil), Exclusive: true},
		},
		Resources: []any{moduleSchema()},

		Prepare: func(_ context.Context, reg *core.Registry) (core.Enablement, error) {
			reader, err := moduleReaderOf(reg)
			if err != nil {
				return core.Enablement{}, err
			}
			if _, err := moduleReadConfig(reader); err != nil {
				return core.Enablement{}, err
			}
			return core.Enablement{State: core.StateEnabled}, nil
		},

		New: func(_ context.Context, reg *core.Registry) (any, error) {
			return moduleNew(reg)
		},

		Init: func(_ context.Context, reg *core.Registry, instance any) error {
			return moduleInit(reg, instance)
		},

		Stop: func(_ context.Context, _ *core.Registry, instance any) error {
			if p, ok := instance.(*product); ok && p != nil {
				p.stopping.Store(true)
			}
			return nil
		},
	}
}

func moduleReaderOf(reg *core.Registry) (hostconfig.Reader, error) {
	reader, err := core.Resolve[hostconfig.Reader](reg)
	if err != nil {
		return nil, fmt.Errorf("%s: taking up the configuration reader: %w", ModuleName, err)
	}
	return reader, nil
}

func moduleRequired[T any](reg *core.Registry, what string) (T, error) {
	value, err := core.Resolve[T](reg)
	if err != nil {
		var zero T
		return zero, fmt.Errorf("%s: taking up %s: %w", ModuleName, what, err)
	}
	return value, nil
}

func moduleOptional[T any](reg *core.Registry, what string) (value T, found bool, err error) {
	value, err = core.Resolve[T](reg)
	switch {
	case err == nil:
		return value, true, nil
	case errors.Is(err, core.ErrMissingProvider):
		var zero T
		return zero, false, nil
	default:
		var zero T
		return zero, false, fmt.Errorf("%s: taking up %s: %w", ModuleName, what, err)
	}
}

func moduleNew(reg *core.Registry) (*product, error) {
	reader, err := moduleReaderOf(reg)
	if err != nil {
		return nil, err
	}
	cfg, err := moduleReadConfig(reader)
	if err != nil {
		return nil, err
	}
	sandboxes, err := moduleRequired[sbx.Sandboxes](reg, "the sandboxes")
	if err != nil {
		return nil, err
	}
	deliveries, err := moduleRequired[delivery.Deliveries](reg, "the delivery layer")
	if err != nil {
		return nil, err
	}
	helpers, err := moduleRequired[delivery.Helpers](reg, "the helper answerer")
	if err != nil {
		return nil, err
	}
	roster, err := moduleRequired[tenant.Catalog](reg, "the tenant catalog")
	if err != nil {
		return nil, err
	}
	clk, _, err := moduleOptional[clock.Clock](reg, "the clock")
	if err != nil {
		return nil, err
	}
	delivered, hasLogger, err := moduleOptional[log.Logger](reg, "the logger")
	if err != nil {
		return nil, err
	}
	var logger *slog.Logger
	if hasLogger {
		logger = delivered.Named(ModuleName)
	}
	return newProduct(deps{
		Sandboxes:   sandboxes,
		Deliveries:  deliveries,
		Helpers:     helpers,
		Catalog:     roster,
		Clock:       clk,
		Logger:      logger,
		MountSource: cfg.MountSource,
	}), nil
}

// moduleInit subscribes the instance to the sandbox events when the assembly
// has an event bus. An instance that is not the module's product, such as one
// the host supplied in its place, is left alone.
func moduleInit(reg *core.Registry, instance any) error {
	p, ok := instance.(*product)
	if !ok || p == nil {
		return nil
	}
	bus, found, err := moduleOptional[event.Bus](reg, "the event bus")
	if err != nil {
		return err
	}
	if found {
		p.subscribe(bus)
	}
	return nil
}
