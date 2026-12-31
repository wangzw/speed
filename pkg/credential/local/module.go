package local

import (
	"context"
	"errors"
	"fmt"

	"github.com/vislake/speed/pkg/clock"
	hostconfig "github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/credential/delivery"
	"github.com/vislake/speed/pkg/db"
	"github.com/vislake/speed/pkg/log"
	"github.com/vislake/speed/pkg/quiesce"
	"github.com/vislake/speed/pkg/tenant"
)

// ModuleName is the registered name of the local carrier module, and the
// namespace of its configuration.
const ModuleName = "credential.local"

func init() { core.ProcessRegistry.Register(Module()) }

// Module is the descriptor a host registers. The database, the tenant catalog,
// Deliveries and Helpers are required; the clock and logging are optional. It
// delivers the carrier, not exclusively, and Locals, exclusively.
func Module() core.Module {
	return core.Module{
		Name: ModuleName,
		Requires: []core.Requirement{
			{Token: (*db.Database)(nil)},
			{Token: (*tenant.Catalog)(nil)},
			{Token: (*delivery.Deliveries)(nil)},
			{Token: (*delivery.Helpers)(nil)},
			{Token: (*clock.Clock)(nil), Optional: true},
			{Token: (*log.Logger)(nil), Optional: true},
		},
		Provides: []core.Provision{
			{Token: (*delivery.Carrier)(nil)},
			{Token: (*Locals)(nil), Exclusive: true},
			{Token: (*quiesce.Quiescer)(nil)},
		},
		Resources: []any{
			schema(),
			db.Migrations{FS: migrations},
		},

		Prepare: func(_ context.Context, reg *core.Registry) (core.Enablement, error) {
			reader, err := configReaderOf(reg)
			if err != nil {
				return core.Enablement{}, err
			}
			if _, err := readConfig(reader); err != nil {
				return core.Enablement{}, err
			}
			return core.Enablement{State: core.StateEnabled}, nil
		},

		New: func(_ context.Context, reg *core.Registry) (any, error) {
			return newModuleCarrier(reg)
		},

		Start: func(ctx context.Context, _ *core.Registry, instance any) error {
			c, ok := instance.(*carrier)
			if !ok {
				return fmt.Errorf("%s: the instance is %T, not the module's carrier", ModuleName, instance)
			}
			if err := c.start(ctx); err != nil {
				return err
			}
			c.startStale(ctx)
			return nil
		},

		Stop: func(ctx context.Context, _ *core.Registry, instance any) error {
			c, ok := instance.(*carrier)
			if !ok || c == nil {
				return nil
			}
			return errors.Join(c.stopStale(ctx), c.stop(ctx))
		},
	}
}

func configReaderOf(reg *core.Registry) (hostconfig.Reader, error) {
	reader, err := core.Resolve[hostconfig.Reader](reg)
	if err != nil {
		return nil, fmt.Errorf("%s: taking up the configuration reader: %w", ModuleName, err)
	}
	return reader, nil
}

func optionalProvider[T any](reg *core.Registry, what string) (value T, found bool, err error) {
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

func requiredProvider[T any](reg *core.Registry, what string) (T, error) {
	value, err := core.Resolve[T](reg)
	if err != nil {
		var zero T
		return zero, fmt.Errorf("%s: taking up %s: %w", ModuleName, what, err)
	}
	return value, nil
}

func newModuleCarrier(reg *core.Registry) (*carrier, error) {
	reader, err := configReaderOf(reg)
	if err != nil {
		return nil, err
	}
	cfg, err := readConfig(reader)
	if err != nil {
		return nil, err
	}
	database, err := requiredProvider[db.Database](reg, "the database")
	if err != nil {
		return nil, err
	}
	roster, err := requiredProvider[tenant.Catalog](reg, "the tenant catalog")
	if err != nil {
		return nil, err
	}
	deliveries, err := requiredProvider[delivery.Deliveries](reg, "the deliveries")
	if err != nil {
		return nil, err
	}
	helpers, err := requiredProvider[delivery.Helpers](reg, "the helpers")
	if err != nil {
		return nil, err
	}
	clk, _, err := optionalProvider[clock.Clock](reg, "the clock")
	if err != nil {
		return nil, err
	}
	delivered, hasLogger, err := optionalProvider[log.Logger](reg, "the logger")
	if err != nil {
		return nil, err
	}
	d := deps{
		DB:         database.DB(),
		Catalog:    roster,
		Deliveries: deliveries,
		Helpers:    helpers,
		Clock:      clk,
		Config:     cfg,
	}
	if hasLogger {
		d.Logger = delivered.Named(ModuleName)
	}
	return newCarrier(d), nil
}
