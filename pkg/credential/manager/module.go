package manager

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"

	"go.opentelemetry.io/otel/metric"

	"github.com/vislake/speed/pkg/audit"
	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/clock"
	hostconfig "github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/db"
	"github.com/vislake/speed/pkg/event"
	"github.com/vislake/speed/pkg/event/outbox"
	"github.com/vislake/speed/pkg/internal/literal"
	"github.com/vislake/speed/pkg/log"
	"github.com/vislake/speed/pkg/loop"
	"github.com/vislake/speed/pkg/observability"
	"github.com/vislake/speed/pkg/settings"
	"github.com/vislake/speed/pkg/tenant"
	"github.com/vislake/speed/pkg/tenant/catalog"
)

func init() { core.ProcessRegistry.Register(Module()) }

var (
	_ credential.Credentials    = (*product)(nil)
	_ credential.Uses           = (*product)(nil)
	_ credential.Authorizer     = (*product)(nil)
	_ authn.MembershipLifecycle = (*product)(nil)
	_ authn.AccountLifecycle    = (*product)(nil)
)

// Module is the descriptor a host registers. The database and the two tenant
// catalogs are required; settings, clock, metrics, logging, the authn account
// and membership capabilities, the event bus, the outbox and audit are
// optional. The credential Runner and Listeners are not requirements: Init
// takes up whatever is delivered. The module provides Credentials, Uses and
// Authorizer exclusively and the two authn lifecycle hooks beside other
// providers.
func Module() core.Module {
	resources := []any{
		schema(),
		settingsSchema(),
		messageCatalog,
		db.Migrations{FS: migrations},
		vocabulary(),
	}
	for _, k := range builtinKinds() {
		resources = append(resources, k)
	}
	return core.Module{
		Name: ModuleName,
		Requires: []core.Requirement{
			{Token: (*db.Database)(nil)},
			{Token: (*tenant.Catalog)(nil)},
			{Token: (*catalog.TxCatalog)(nil)},
			{Token: (*settings.Store)(nil), Optional: true},
			{Token: (*clock.Clock)(nil), Optional: true},
			{Token: (*observability.MeterProvider)(nil), Optional: true},
			{Token: (*log.Logger)(nil), Optional: true},
			{Token: (*authn.Accounts)(nil), Optional: true},
			{Token: (*authn.Memberships)(nil), Optional: true},
			{Token: (*event.Bus)(nil), Optional: true},
			{Token: (*outbox.Outbox)(nil), Optional: true},
			{Token: (*audit.Audit)(nil), Optional: true},
		},
		Provides: []core.Provision{
			{Token: (*credential.Credentials)(nil), Exclusive: true},
			{Token: (*credential.Uses)(nil), Exclusive: true},
			{Token: (*credential.Authorizer)(nil), Exclusive: true},
			{Token: (*authn.MembershipLifecycle)(nil)},
			{Token: (*authn.AccountLifecycle)(nil)},
		},
		Resources: resources,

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
			return p.init(reg)
		},

		Start: func(ctx context.Context, _ *core.Registry, instance any) error {
			p, ok := instance.(*product)
			if !ok || p == nil {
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

// product is the instance the module delivers: the manager, whose methods it
// promotes, plus what the module's callbacks need.
type product struct {
	*manager

	// meter is nil when the assembly has no MeterProvider.
	meter metric.Meter

	// These are the manager's subscribeMembers, registerGauges, renewRound,
	// scanRound and reconcileMembers unless a case replaces them.
	subscribe      func(event.Bus) error
	gaugeRegistrar func(metric.Meter) (metric.Registration, error)
	renewRun       func(context.Context) error
	scanRun        func(context.Context) error
	reconcileRun   func(context.Context) error

	mu      sync.Mutex
	gauges  metric.Registration
	loops   []*loop.Loop
	running bool
}

// wrapManager returns the product of m, whose meter is nil without a
// MeterProvider.
func wrapManager(m *manager, meter metric.Meter) *product {
	return &product{
		manager:        m,
		meter:          meter,
		subscribe:      m.subscribeMembers,
		gaugeRegistrar: m.registerGauges,
		renewRun:       m.renewRound,
		scanRun:        m.scanRound,
		reconcileRun:   m.reconcileMembers,
	}
}

func configReaderOf(reg *core.Registry) (hostconfig.Reader, error) {
	reader, err := core.Resolve[hostconfig.Reader](reg)
	if err != nil {
		return nil, fmt.Errorf("%s: taking up the configuration reader: %w", ModuleName, err)
	}
	return reader, nil
}

func requiredProvider[T any](reg *core.Registry, what string) (T, error) {
	value, err := core.Resolve[T](reg)
	if err != nil {
		var zero T
		return zero, fmt.Errorf("%s: taking up %s: %w", ModuleName, what, err)
	}
	return value, nil
}

// optionalProvider answers found false, and no error, when nothing delivers T.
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

// registerSecrets registers each client secret of cfg as a literal redaction
// rule. It must run before any logger is bound, because a rule governs only
// the loggers bound after it.
func registerSecrets(delivered log.Logger, cfg config) {
	for _, s := range configSecrets(cfg) {
		literal.Register(delivered.Redaction(),
			ModuleName+"."+configProvidersItem+"."+s.provider+".client-secret", s.secret)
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
	delivered, hasLogger, err := optionalProvider[log.Logger](reg, "the logger")
	if err != nil {
		return nil, err
	}
	if hasLogger {
		registerSecrets(delivered, cfg)
	}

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
	store, _, err := optionalProvider[settings.Store](reg, "the settings store")
	if err != nil {
		return nil, err
	}
	meterProvider, hasMeterProvider, err := optionalProvider[observability.MeterProvider](reg, "the meter provider")
	if err != nil {
		return nil, err
	}
	accounts, _, err := optionalProvider[authn.Accounts](reg, "the accounts")
	if err != nil {
		return nil, err
	}
	memberships, _, err := optionalProvider[authn.Memberships](reg, "the memberships")
	if err != nil {
		return nil, err
	}
	bus, _, err := optionalProvider[event.Bus](reg, "the event bus")
	if err != nil {
		return nil, err
	}
	staging, _, err := optionalProvider[outbox.Outbox](reg, "the outbox")
	if err != nil {
		return nil, err
	}
	journal, _, err := optionalProvider[audit.Audit](reg, "the audit capability")
	if err != nil {
		return nil, err
	}

	var logger *slog.Logger
	var kindLog log.Logger
	tunableLogger := log.Default()
	if hasLogger {
		logger = delivered.Named(ModuleName)
		kindLog = delivered
		tunableLogger = logger
	}
	var meter metric.Meter
	if hasMeterProvider {
		meter = meterProvider.Meter(meterName)
	}

	m, err := newManager(deps{
		DB:          database.DB(),
		Dialect:     database.Dialect(),
		BlindIndex:  database.BlindIndex,
		Tunables:    newSettingsTunables(store, tunableLogger),
		Config:      cfg,
		Clock:       clock.Of(reg),
		Logger:      logger,
		Log:         kindLog,
		Meter:       meter,
		Catalog:     roster,
		TxCatalog:   txRoster,
		Accounts:    accounts,
		Memberships: memberships,
		Bus:         bus,
		Outbox:      staging,
		Audit:       journal,
		Kinds:       enabledKinds(core.Resources[credential.Kind](reg), kindModuleDisabled(reg)),
	})
	if err != nil {
		return nil, err
	}
	return wrapManager(m, meter), nil
}

// kindModuleDisabled reports whether reg stood the module down, so the kinds
// it declares are not available.
func kindModuleDisabled(reg *core.Registry) func(module string) bool {
	return func(module string) bool {
		state, known := reg.Enablement(module)
		return known && state.State == core.StateDisabled
	}
}

// init takes up the Runner and the Listeners, then subscribes to the
// membership events when there is an event bus. The first error is returned.
func (p *product) init(reg *core.Registry) error {
	runner, _, err := optionalProvider[credential.Runner](reg, "the credential runner")
	if err != nil {
		return err
	}
	p.runner = runner
	p.listeners = core.ResolveAll[credential.Listener](reg)
	if p.bus == nil {
		return nil
	}
	if err := p.subscribe(p.bus); err != nil {
		return fmt.Errorf("%s: subscribing to the membership events: %w", ModuleName, err)
	}
	return nil
}
