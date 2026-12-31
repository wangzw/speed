package delivery

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"runtime"
	"sync"
	"weak"

	"go.opentelemetry.io/otel/metric"

	"github.com/vislake/speed/pkg/audit"
	"github.com/vislake/speed/pkg/clock"
	hostconfig "github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/db"
	"github.com/vislake/speed/pkg/event"
	"github.com/vislake/speed/pkg/event/outbox"
	"github.com/vislake/speed/pkg/log"
	"github.com/vislake/speed/pkg/observability"
	"github.com/vislake/speed/pkg/quiesce"
	"github.com/vislake/speed/pkg/settings"
	"github.com/vislake/speed/pkg/tenant"
	"github.com/vislake/speed/pkg/tenant/catalog"
)

// ModuleName is the registered name of the delivery module, and the namespace
// of its configuration and settings.
const ModuleName = "credential.delivery"

func init() { core.ProcessRegistry.Register(Module()) }

var (
	_ Deliveries          = (*product)(nil)
	_ Helpers             = (*product)(nil)
	_ credential.Listener = (*product)(nil)
	_ quiesce.Quiescer    = (*product)(nil)
)

// Module is the descriptor a host registers. The database, the tenant
// catalogs and the credential capabilities are required; the settings store,
// clock, metrics, logging, event bus, outbox and audit are optional. The
// carriers are not requirements: Init takes every one that is delivered.
func Module() core.Module {
	prepared := &preparedConfigs{}
	return core.Module{
		Name: ModuleName,
		Requires: []core.Requirement{
			{Token: (*db.Database)(nil)},
			{Token: (*tenant.Catalog)(nil)},
			{Token: (*catalog.TxCatalog)(nil)},
			{Token: (*credential.Uses)(nil)},
			{Token: (*credential.Credentials)(nil)},
			{Token: (*credential.Authorizer)(nil)},
			{Token: (*settings.Store)(nil), Optional: true},
			{Token: (*clock.Clock)(nil), Optional: true},
			{Token: (*observability.MeterProvider)(nil), Optional: true},
			{Token: (*log.Logger)(nil), Optional: true},
			{Token: (*event.Bus)(nil), Optional: true},
			{Token: (*outbox.Outbox)(nil), Optional: true},
			{Token: (*audit.Audit)(nil), Optional: true},
		},
		Provides: []core.Provision{
			{Token: (*Deliveries)(nil), Exclusive: true},
			{Token: (*Helpers)(nil), Exclusive: true},
			{Token: (*credential.Listener)(nil)},
			{Token: (*quiesce.Quiescer)(nil)},
		},
		Resources: []any{
			schema(),
			settingsSchema(),
			messageCatalog,
			db.Migrations{FS: migrations},
			vocabulary(),
		},

		Prepare: func(_ context.Context, reg *core.Registry) (core.Enablement, error) {
			reader, err := configReaderOf(reg)
			if err != nil {
				return core.Enablement{}, err
			}
			cfg, err := readConfig(reader)
			if err != nil {
				return core.Enablement{}, err
			}
			prepared.put(reg, cfg)
			return core.Enablement{State: core.StateEnabled}, nil
		},

		New: func(_ context.Context, reg *core.Registry) (any, error) {
			cfg, ok := prepared.take(reg)
			if !ok {
				return nil, fmt.Errorf("%s: New ran without the configuration Prepare reads", ModuleName)
			}
			return newProduct(reg, cfg)
		},

		Init: func(_ context.Context, reg *core.Registry, instance any) error {
			p, ok := instance.(*product)
			if !ok || p == nil {
				return nil
			}
			table, err := newCarrierTable(core.ResolveAll[Carrier](reg))
			if err != nil {
				return err
			}
			p.carriers = table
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

// product is the instance the module delivers: the deliverer plus the three
// loops whose state the module reports as quiescence.
type product struct {
	*deliverer

	// meter is nil when the command has no meter provider.
	meter metric.Meter
	// gaugeRegistrar, convergeRun, livenessRun and queueRun replace the
	// deliverer's own methods when set.
	gaugeRegistrar func(metric.Meter) (metric.Registration, error)
	convergeRun    func(context.Context) error
	livenessRun    func(context.Context) error
	queueRun       func(context.Context) error

	mu sync.Mutex
	// loops is empty while the loops are not running.
	loops []*pacedLoop
	// gauges is nil until the metric callbacks are registered and after they
	// are withdrawn.
	gauges metric.Registration
}

// Quiescent reports whether the module has no work in flight: no round is
// running, woken or due, and no loop's timer is due without its round having
// been woken yet. With no loop running it always does.
func (p *product) Quiescent() bool {
	p.mu.Lock()
	running := p.loops
	p.mu.Unlock()
	for _, l := range running {
		if l.due() || !l.loop.Quiescent() {
			return false
		}
	}
	return true
}

// preparedConfigs hands the configuration Prepare read to New of the same
// registry, so the helper files are read once per assembly. An entry whose
// registry never reaches New is dropped when the registry is collected.
type preparedConfigs struct {
	mu      sync.Mutex
	entries map[weak.Pointer[core.Registry]]config
}

func (c *preparedConfigs) put(reg *core.Registry, cfg config) {
	key := weak.Make(reg)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = map[weak.Pointer[core.Registry]]config{}
	}
	if _, held := c.entries[key]; !held {
		runtime.AddCleanup(reg, c.drop, key)
	}
	c.entries[key] = cfg
}

func (c *preparedConfigs) take(reg *core.Registry) (config, bool) {
	key := weak.Make(reg)
	c.mu.Lock()
	defer c.mu.Unlock()
	cfg, ok := c.entries[key]
	delete(c.entries, key)
	return cfg, ok
}

func (c *preparedConfigs) drop(key weak.Pointer[core.Registry]) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.entries, key)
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

func newProduct(reg *core.Registry, cfg config) (*product, error) {
	database, err := requiredProvider[db.Database](reg, "the database")
	if err != nil {
		return nil, err
	}
	roster, err := requiredProvider[tenant.Catalog](reg, "the tenant catalog")
	if err != nil {
		return nil, err
	}
	txRoster, err := requiredProvider[catalog.TxCatalog](reg, "the transactional tenant catalog")
	if err != nil {
		return nil, err
	}
	uses, err := requiredProvider[credential.Uses](reg, "the credential uses")
	if err != nil {
		return nil, err
	}
	creds, err := requiredProvider[credential.Credentials](reg, "the credential kinds")
	if err != nil {
		return nil, err
	}
	authorizer, err := requiredProvider[credential.Authorizer](reg, "the credential authorizer")
	if err != nil {
		return nil, err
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
	bus, _, err := optionalProvider[event.Bus](reg, "the event bus")
	if err != nil {
		return nil, err
	}
	relay, _, err := optionalProvider[outbox.Outbox](reg, "the outbox")
	if err != nil {
		return nil, err
	}
	journal, _, err := optionalProvider[audit.Audit](reg, "the audit capability")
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

	d, err := newDelivery(deps{
		DB:          database.DB(),
		Dialect:     database.Dialect(),
		Tunables:    newSettingsTunables(store, tunableLogger),
		Config:      cfg,
		Clock:       clk,
		Logger:      logger,
		Meter:       meter,
		Catalog:     roster,
		TxCatalog:   txRoster,
		Uses:        uses,
		Credentials: creds,
		Authorizer:  authorizer,
		Bus:         bus,
		Outbox:      relay,
		Audit:       journal,
	})
	if err != nil {
		return nil, err
	}
	return &product{deliverer: d, meter: meter}, nil
}
