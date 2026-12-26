// Package serviceaccount implements the optional authn.serviceaccount module:
// service accounts, their secrets, the two ways a secret is presented, and the
// management routes of the platform and tenant scopes.
package serviceaccount

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/audit"
	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/internal/acctcache"
	"github.com/vislake/speed/pkg/authn/internal/bearer"
	"github.com/vislake/speed/pkg/authn/internal/clock"
	"github.com/vislake/speed/pkg/authn/internal/grant"
	"github.com/vislake/speed/pkg/authn/internal/mount"
	pkgclock "github.com/vislake/speed/pkg/clock"
	"github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/db"
	"github.com/vislake/speed/pkg/event"
	"github.com/vislake/speed/pkg/feature"
	speedhttp "github.com/vislake/speed/pkg/http"
	"github.com/vislake/speed/pkg/log"
	"github.com/vislake/speed/pkg/observability"
	"github.com/vislake/speed/pkg/settings"
)

// ModuleName is this module's name in the registry, its configuration
// namespace and its static feature name.
const ModuleName = "authn.serviceaccount"

const (
	fragmentTitle   = "authn serviceaccount"
	fragmentVersion = "1.0.0"
)

//go:embed openapi/serviceaccount.json
var platformFragment []byte

//go:embed openapi/serviceaccount.tenants.json
var tenantsFragment []byte

//go:embed migrations
var migrationRoot embed.FS

var migrationsFS = func() fs.FS {
	sub, err := fs.Sub(migrationRoot, "migrations")
	if err != nil {
		panic(ModuleName + ": the embedded migration tree: " + err.Error())
	}
	return sub
}()

var (
	platformSpec = speedhttp.Spec{
		Endpoint: "admin", Prefix: "api", Version: "v1",
		Scope: speedhttp.ScopeSystem, Document: platformFragment,
	}
	tenantsSpec = speedhttp.Spec{
		Endpoint: "api", Prefix: "api", Version: "v1",
		Scope: speedhttp.ScopeTenants, Document: tenantsFragment,
	}
)

func init() { core.ProcessRegistry.Register(Module()) }

// Module returns the descriptor a host registers.
func Module() core.Module {
	return core.Module{
		Name: ModuleName,
		Requires: []core.Requirement{
			{Token: (*db.Database)(nil)},
			{Token: (*mount.Mounter)(nil)},
			{Token: (*authn.Accounts)(nil)},
			{Token: (*authn.AccountAdmin)(nil)},
			{Token: (*authn.Memberships)(nil)},
			{Token: (*authn.Sessions)(nil)},
			{Token: (*authn.Tokens)(nil)},
			{Token: (*authn.Throttle)(nil)},
			{Token: (*authn.SignupVerification)(nil)},
			{Token: (*audit.Audit)(nil)},
			{Token: (*grant.Registrar)(nil)},
			{Token: (*bearer.Registrar)(nil)},
			{Token: (*settings.Store)(nil), Optional: true},
			{Token: (*event.Bus)(nil), Optional: true},
			{Token: (*log.Logger)(nil), Optional: true},
			{Token: (*pkgclock.Clock)(nil), Optional: true},
		},
		Provides: []core.Provision{
			{Token: (*authn.ServiceAccounts)(nil), Exclusive: true},
			{Token: (*authn.AccountLifecycle)(nil)},
		},
		Resources: []any{
			platformSpec,
			tenantsSpec,
			feature.Spec{Name: ModuleName},
			schema(),
			settingsSchema(),
			vocabulary(),
			messageCatalog,
			db.Migrations{FS: migrationsFS},
		},
		Prepare: func(_ context.Context, reg *core.Registry) (core.Enablement, error) {
			reader, err := readerOf(reg)
			if err != nil {
				return core.Enablement{}, err
			}
			if _, err = readConfig(reader); err != nil {
				return core.Enablement{}, err
			}
			return core.Enablement{State: core.StateEnabled}, nil
		},
		New: func(_ context.Context, reg *core.Registry) (any, error) {
			reader, err := readerOf(reg)
			if err != nil {
				return nil, err
			}
			cfg, err := readConfig(reader)
			if err != nil {
				return nil, err
			}
			database, err := core.Resolve[db.Database](reg)
			if err != nil {
				return nil, err
			}
			mounter, err := core.Resolve[mount.Mounter](reg)
			if err != nil {
				return nil, err
			}
			accounts, err := core.Resolve[authn.Accounts](reg)
			if err != nil {
				return nil, err
			}
			accountAdmin, err := core.Resolve[authn.AccountAdmin](reg)
			if err != nil {
				return nil, err
			}
			memberships, err := core.Resolve[authn.Memberships](reg)
			if err != nil {
				return nil, err
			}
			sessions, err := core.Resolve[authn.Sessions](reg)
			if err != nil {
				return nil, err
			}
			tokens, err := core.Resolve[authn.Tokens](reg)
			if err != nil {
				return nil, err
			}
			throttle, err := core.Resolve[authn.Throttle](reg)
			if err != nil {
				return nil, err
			}
			verification, err := core.Resolve[authn.SignupVerification](reg)
			if err != nil {
				return nil, err
			}
			auditor, err := core.Resolve[audit.Audit](reg)
			if err != nil {
				return nil, err
			}
			grants, err := core.Resolve[grant.Registrar](reg)
			if err != nil {
				return nil, err
			}
			bearerReg, err := core.Resolve[bearer.Registrar](reg)
			if err != nil {
				return nil, err
			}
			p := newProduct(database, cfg)
			p.mounter = mounter
			p.accounts = accounts
			p.accountAdmin = accountAdmin
			p.memberships = memberships
			p.sessions = sessions
			p.tokens = tokens
			p.throttle = throttle
			p.verification = verification
			p.audit = auditor
			p.grants = grants
			p.bearerReg = bearerReg
			p.clk = pkgclock.Of(reg)
			p.now = clock.From(p.clk)
			return p, nil
		},
		Init: func(_ context.Context, reg *core.Registry, instance any) error {
			p, ok := productOf(instance)
			if !ok {
				return nil
			}
			return p.wire(reg)
		},
		Start: func(ctx context.Context, _ *core.Registry, instance any) error {
			p, ok := productOf(instance)
			if !ok {
				return nil
			}
			return p.start(ctx)
		},
		Stop: func(ctx context.Context, _ *core.Registry, instance any) error {
			if p, ok := productOf(instance); ok {
				p.stop(ctx)
			}
			return nil
		},
	}
}

func readerOf(reg *core.Registry) (config.Reader, error) {
	reader, err := core.Resolve[config.Reader](reg)
	if err != nil {
		return nil, fmt.Errorf("%s: taking up the configuration reader: %w", ModuleName, err)
	}
	return reader, nil
}

func readConfig(reader config.Reader) (uses, error) {
	var cfg moduleConfig
	if err := reader.Decode(ModuleName, &cfg); err != nil {
		return uses{}, err
	}
	return cfg.resolve()
}

func productOf(instance any) (*product, bool) {
	p, ok := instance.(*product)
	return p, ok && p != nil
}

type product struct {
	handle  *gorm.DB
	dialect db.Dialect
	uses    uses

	mounter      mount.Mounter
	accounts     authn.Accounts
	accountAdmin authn.AccountAdmin
	memberships  authn.Memberships
	sessions     authn.Sessions
	tokens       authn.Tokens
	throttle     authn.Throttle
	verification authn.SignupVerification
	audit        audit.Audit
	grants       grant.Registrar
	bearerReg    bearer.Registrar

	decider authn.Decider
	policy  authn.ServiceSecretPolicy
	store   settings.Store
	bus     event.Bus
	names   authn.TenantNameResolver
	logger  *slog.Logger

	clk      pkgclock.Clock
	now      clock.Source
	settings *settingReader

	touchMu sync.Mutex
	touched *acctcache.Cache[time.Time]

	presentMu  sync.Mutex
	present    *acctcache.Cache[presentedEntry]
	presentTTL time.Duration

	presentations metric.Int64Counter
	auditFailures metric.Int64Counter

	sweepMu sync.Mutex
	sweep   *sweeper
}

func newProduct(database db.Database, cfg uses) *product {
	c := pkgclock.Real()
	p := &product{
		handle:  database.DB(),
		dialect: database.Dialect(),
		uses:    cfg,
		clk:     c,
		now:     clock.From(c),
		logger:  log.Default(),
	}
	p.settings = newSettingReader(nil, p.logger)
	return p
}

func (p *product) wire(reg *core.Registry) error {
	if delivered, err := core.Resolve[log.Logger](reg); err == nil {
		p.logger = delivered.Named(ModuleName)
		p.settings = newSettingReader(p.settings.store, p.logger)
	}
	var err error
	if p.store, err = optional[settings.Store](reg, "the settings store"); err != nil {
		return err
	}
	if p.store != nil {
		p.settings = newSettingReader(p.store, p.logger)
	}
	if p.bus, err = optional[event.Bus](reg, "the event bus"); err != nil {
		return err
	}
	if p.decider, err = optional[authn.Decider](reg, "the authorization decider"); err != nil {
		return err
	}
	if p.policy, err = optional[authn.ServiceSecretPolicy](reg, "the service-secret policy"); err != nil {
		return err
	}
	if p.names, err = optional[authn.TenantNameResolver](reg, "the tenant name resolver"); err != nil {
		return err
	}
	if err = p.takeMeter(reg); err != nil {
		return err
	}
	p.registerHandlers()
	if p.bus != nil {
		p.bus.Subscribe(authn.EventAccountDeleted, ModuleName, p.onAccountDeleted)
	}
	p.mountRoutes()
	return nil
}

func (p *product) registerHandlers() {
	if p.uses.exchange && p.grants != nil {
		p.grants.Handle(grant.ClientCredentials, p.handleClientCredentials)
	}
	if p.uses.direct && p.bearerReg != nil {
		p.bearerReg.HandlePrefix(secretPrefix, p.handlePresentedSecret)
	}
}

func (p *product) takeMeter(reg *core.Registry) error {
	provider, err := optional[observability.MeterProvider](reg, "the metric capability")
	if err != nil {
		return err
	}
	if provider == nil {
		return nil
	}
	counter, err := provider.Meter(meterName).Int64Counter(presentationsInstrument,
		metric.WithUnit("{presentation}"),
		metric.WithDescription("Direct service-secret presentations, by outcome"))
	if err != nil {
		return fmt.Errorf("%s: registering the %s counter: %w", ModuleName, presentationsInstrument, err)
	}
	failures, err := provider.Meter(meterName).Int64Counter(auditFailuresInstrument,
		metric.WithUnit("{failure}"),
		metric.WithDescription("Audit rows that could not be written, by whether the write was mandatory"))
	if err != nil {
		return fmt.Errorf("%s: registering the %s counter: %w", ModuleName, auditFailuresInstrument, err)
	}
	p.presentations = counter
	p.auditFailures = failures
	return nil
}

func (p *product) recordAuditFailure(ctx context.Context, mandatory bool) {
	if p.auditFailures == nil {
		return
	}
	p.auditFailures.Add(context.WithoutCancel(ctx), 1,
		metric.WithAttributes(attribute.Bool(mandatoryAttribute, mandatory)))
}

func (p *product) recordPresentation(ctx context.Context, outcome string) {
	if p.presentations == nil {
		return
	}
	p.presentations.Add(ctx, 1, metric.WithAttributes(attribute.String(outcomeAttribute, outcome)))
}

func optional[T any](reg *core.Registry, what string) (T, error) {
	value, err := core.Resolve[T](reg)
	switch {
	case err == nil:
		return value, nil
	case errors.Is(err, core.ErrMissingProvider):
		var zero T
		return zero, nil
	default:
		var zero T
		return zero, fmt.Errorf("%s: taking up %s: %w", ModuleName, what, err)
	}
}
