package manager

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"

	"go.opentelemetry.io/otel/metric"

	"github.com/vislake/speed/pkg/clock"
	hostconfig "github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/db"
	"github.com/vislake/speed/pkg/event/outbox"
	"github.com/vislake/speed/pkg/log"
	"github.com/vislake/speed/pkg/loop"
	"github.com/vislake/speed/pkg/observability"
	"github.com/vislake/speed/pkg/quiesce"
	"github.com/vislake/speed/pkg/sandbox"
	"github.com/vislake/speed/pkg/sandbox/internal/wire"
	"github.com/vislake/speed/pkg/settings"
	"github.com/vislake/speed/pkg/tenant"
)

func init() { core.ProcessRegistry.Register(Module()) }

var (
	_ sandbox.Sandboxes = (*product)(nil)
	_ sandbox.Pinger    = (*product)(nil)
	_ quiesce.Quiescer  = (*product)(nil)
)

// Module is the descriptor a host registers. The runtime, the database and
// the tenant roster are required; settings, clock, metrics, logging and the
// transactional outbox are optional.
func Module() core.Module {
	return core.Module{
		Name: ModuleName,
		Requires: []core.Requirement{
			{Token: (*sandbox.Runtime)(nil)},
			{Token: (*db.Database)(nil)},
			{Token: (*tenant.Catalog)(nil)},
			{Token: (*settings.Store)(nil), Optional: true},
			{Token: (*clock.Clock)(nil), Optional: true},
			{Token: (*observability.MeterProvider)(nil), Optional: true},
			{Token: (*log.Logger)(nil), Optional: true},
			{Token: (*outbox.Outbox)(nil), Optional: true},
		},
		Provides: []core.Provision{
			{Token: (*sandbox.Sandboxes)(nil), Exclusive: true},
			{Token: (*sandbox.Pinger)(nil), Exclusive: true},
			{Token: (*quiesce.Quiescer)(nil)},
		},
		Resources: []any{
			schema(),
			settingsSchema(),
			messageCatalog,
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
			return newProduct(reg)
		},

		Init: func(_ context.Context, reg *core.Registry, instance any) error {
			p, ok := instance.(*product)
			if !ok || p == nil {
				return nil
			}
			handlers, err := callHandlerTable(core.ResolveAll[sandbox.CallHandler](reg))
			if err != nil {
				return err
			}
			p.callHandlers = handlers
			return nil
		},

		Start: func(ctx context.Context, _ *core.Registry, instance any) error {
			p, ok := instance.(*product)
			if !ok {
				return fmt.Errorf("%s: the instance is %T, not the module's product", ModuleName, instance)
			}
			return p.start(ctx)
		},

		Stop: func(ctx context.Context, _ *core.Registry, instance any) error {
			p, ok := instance.(*product)
			if !ok || p == nil {
				return nil
			}
			return p.stop(ctx)
		},
	}
}

// product is the instance the module delivers: the manager plus the
// reconciliation loop whose state the module reports as quiescence.
type product struct {
	*manager

	// meter is nil when the command has no meter provider.
	meter metric.Meter
	// gaugeRegistrar and reconcileRound replace the manager's own methods when
	// set.
	gaugeRegistrar func(metric.Meter) (metric.Registration, error)
	reconcileRound func(context.Context) error

	mu sync.Mutex
	// reconcile is nil while the loop is not running, including when
	// reconciliation is turned off.
	reconcile *loop.Loop
	// gauges is nil until the metric callbacks are registered and after they
	// are withdrawn.
	gauges metric.Registration
}

// Quiescent reports whether the module has no work in flight; with no
// reconciliation loop running it always does.
func (p *product) Quiescent() bool {
	p.mu.Lock()
	running := p.reconcile
	p.mu.Unlock()
	if running == nil {
		return true
	}
	return running.Quiescent()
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

func newProduct(reg *core.Registry) (*product, error) {
	reader, err := configReaderOf(reg)
	if err != nil {
		return nil, err
	}
	cfg, err := readConfig(reader)
	if err != nil {
		return nil, err
	}
	runtime, err := core.Resolve[sandbox.Runtime](reg)
	if err != nil {
		return nil, fmt.Errorf("%s: taking up the runtime: %w", ModuleName, err)
	}
	database, err := core.Resolve[db.Database](reg)
	if err != nil {
		return nil, fmt.Errorf("%s: taking up the database: %w", ModuleName, err)
	}
	roster, err := core.Resolve[tenant.Catalog](reg)
	if err != nil {
		return nil, fmt.Errorf("%s: taking up the tenant catalog: %w", ModuleName, err)
	}
	store, _, err := optionalProvider[settings.Store](reg, "the settings store")
	if err != nil {
		return nil, err
	}
	clk, _, err := optionalProvider[clock.Clock](reg, "the clock")
	if err != nil {
		return nil, err
	}
	provider, hasProvider, err := optionalProvider[observability.MeterProvider](reg, "the meter provider")
	if err != nil {
		return nil, err
	}
	delivered, hasLogger, err := optionalProvider[log.Logger](reg, "the logger")
	if err != nil {
		return nil, err
	}
	staging, _, err := optionalProvider[outbox.Outbox](reg, "the outbox")
	if err != nil {
		return nil, err
	}

	var logger *slog.Logger
	tunableLogger := log.Default()
	if hasLogger {
		logger = delivered.Named(ModuleName)
		tunableLogger = logger
	}
	var meter metric.Meter
	if hasProvider {
		meter = provider.Meter(meterName)
	}

	m, err := newManager(deps{
		DB:       database.DB(),
		Dialect:  database.Dialect(),
		Runtime:  runtime,
		Tunables: newSettingsTunables(store, tunableLogger),
		Config:   cfg,
		Clock:    clk,
		Logger:   logger,
		Meter:    meter,
		Catalog:  roster,
		Outbox:   staging,
	})
	if err != nil {
		return nil, err
	}
	return &product{manager: m, meter: meter}, nil
}

// callHandlerTable indexes the handlers by service name. A name that is not a
// valid service name, or that two handlers report, fails the assembly.
func callHandlerTable(handlers []sandbox.CallHandler) (map[string]sandbox.CallHandler, error) {
	table := make(map[string]sandbox.CallHandler, len(handlers))
	for _, h := range handlers {
		name := h.Service()
		if err := wire.ValidService(name); err != nil {
			return nil, fmt.Errorf("%w: %s: the call handler %T reports the service name %q, which is not usable: %w",
				sandbox.ErrInvalidConfig, ModuleName, h, name, err)
		}
		if _, taken := table[name]; taken {
			return nil, fmt.Errorf("%w: %s: more than one call handler reports the service name %q",
				sandbox.ErrInvalidConfig, ModuleName, name)
		}
		table[name] = h
	}
	return table, nil
}
