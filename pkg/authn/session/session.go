// Package session carries the login sessions of the identity system: the browser
// session, the token session and the service-account secret, in one table. No
// token, cookie value or password is written to a log line, error or metric.
package session

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/alexedwards/scs/v2"
	"go.opentelemetry.io/otel/metric"
	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/audit"
	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/internal/clock"
	"github.com/vislake/speed/pkg/authn/internal/mount"
	pkgclock "github.com/vislake/speed/pkg/clock"
	"github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/db"
	"github.com/vislake/speed/pkg/event"
	speedhttp "github.com/vislake/speed/pkg/http"
	"github.com/vislake/speed/pkg/log"
	"github.com/vislake/speed/pkg/observability"
	"github.com/vislake/speed/pkg/settings"
)

// ModuleName is this module's name in the registry. A host writes it into the
// commands whose users log in.
const ModuleName = "authn.session"

// defaultEndpoint is the endpoint this module's own OpenAPI fragment declares its
// routes for; the actual endpoint is resolved by the mounter.
const defaultEndpoint = "account"

//go:embed openapi/session.json
var sessionFragment []byte

// sessionSpec is the API root this module's fragment and routes hang off.
var sessionSpec = speedhttp.Spec{
	Endpoint: defaultEndpoint,
	Prefix:   "api",
	Version:  "v1",
	Document: sessionFragment,
}

// ConfigNamespace is where this module's input items and settings are mounted.
const ConfigNamespace = ModuleName

const backendName = "session"

const diagnosticPrefix = "authn: "

//go:embed migrations
var migrationRoot embed.FS

var migrationsFS = func() fs.FS {
	sub, err := fs.Sub(migrationRoot, "migrations")
	if err != nil {
		// The embed directive above makes this unreachable: the directory is
		// part of the source tree or the build fails first.
		panic(ModuleName + ": the embedded migration tree: " + err.Error())
	}
	return sub
}()

type product struct {
	cookie   cookieSpec
	handle   *gorm.DB
	accounts authn.Accounts
	mounter  mount.Mounter
	sm       *scs.SessionManager
	clock    clock.Source
	clk      pkgclock.Clock
	logger   *slog.Logger
	settings *settingReader

	// impersonation, bus, audit and operations are taken up in Init and nil when
	// the assembly has none of them.
	impersonation authn.Impersonation
	bus           event.Bus
	audit         audit.Audit
	operations    metric.Int64Counter

	// cookieCtx is a context carrying an empty library session, which the
	// library's cookie writer reads a flag from.
	cookieCtx context.Context

	cacheSlot atomic.Pointer[cacheSet]
	seen      *recentEvents

	sweepMu sync.Mutex
	sweep   *sweeper
	// sweepEvery is how often the sweep runs.
	sweepEvery sweepPace
}

var (
	_ authn.Sessions         = (*product)(nil)
	_ authn.Verifier         = (*product)(nil)
	_ authn.CookieClearer    = (*product)(nil)
	_ authn.AccountLifecycle = (*product)(nil)
)

func init() { core.ProcessRegistry.Register(Module()) }

// Module is the descriptor a host registers: database, mounter and account store
// are required, the rest are taken up in Init; audit is an optional requirement
// only to order it first, and Sessions is delivered exclusively as StateEnabled.
func Module() core.Module {
	return core.Module{
		Name: ModuleName,
		Requires: []core.Requirement{
			{Token: (*db.Database)(nil)},
			{Token: (*mount.Mounter)(nil)},
			{Token: (*authn.Accounts)(nil)},
			{Token: (*audit.Audit)(nil), Optional: true},
			{Token: (*log.Logger)(nil), Optional: true},
			{Token: (*pkgclock.Clock)(nil), Optional: true},
		},
		Provides: []core.Provision{
			{Token: (*authn.Sessions)(nil), Exclusive: true},
			{Token: (*authn.Verifier)(nil)},
			{Token: (*authn.AccountLifecycle)(nil)},
		},
		Resources: []any{
			schema(), settingsSchema(), vocabulary(), messageCatalog,
			db.Migrations{FS: migrationsFS},
			sessionSpec,
			operations,
		},

		Prepare: func(_ context.Context, reg *core.Registry) (core.Enablement, error) {
			reader, err := readerOf(reg)
			if err != nil {
				return core.Enablement{}, err
			}
			if _, err := readConfig(reader); err != nil {
				return core.Enablement{}, err
			}
			return core.Enablement{State: core.StateEnabled}, nil
		},

		New: func(_ context.Context, reg *core.Registry) (any, error) {
			reader, err := readerOf(reg)
			if err != nil {
				return nil, err
			}
			cookie, err := readConfig(reader)
			if err != nil {
				return nil, err
			}
			database, err := core.Resolve[db.Database](reg)
			if err != nil {
				return nil, err
			}
			accounts, err := core.Resolve[authn.Accounts](reg)
			if err != nil {
				return nil, err
			}
			mounter, err := core.Resolve[mount.Mounter](reg)
			if err != nil {
				return nil, err
			}
			p := newProduct(cookie, database.DB(), accounts, mounter)
			p.clk = pkgclock.Of(reg)
			p.clock = clock.From(p.clk)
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

// productOf recovers this module's product from what the registry hands back. A
// nil instance or one of another type is tolerated: the host may have supplied an
// instance of its own, and every callback leaves it alone.
func productOf(instance any) (*product, bool) {
	p, ok := instance.(*product)
	return p, ok && p != nil
}

func readerOf(reg *core.Registry) (config.Reader, error) {
	reader, err := core.Resolve[config.Reader](reg)
	if err != nil {
		return nil, fmt.Errorf("%s%s: the cookie is read from configuration, and no reader was handed "+
			"to the registry before the assembly began: %w", diagnosticPrefix, ModuleName, err)
	}
	return reader, nil
}

func newProduct(cookie cookieSpec, handle *gorm.DB, accounts authn.Accounts, mounter mount.Mounter) *product {
	p := &product{
		cookie:     cookie,
		handle:     handle,
		accounts:   accounts,
		mounter:    mounter,
		clk:        pkgclock.Real(),
		logger:     log.Default(),
		seen:       newRecentEvents(recentEventsCapacity),
		sweepEvery: sweepPace{interval: sweepInterval},
	}
	p.settings = newSettingReader(p.logger)
	p.sm = newManager(p, cookie)
	// The library's cookie writer asks the context whether the session was
	// marked to persist, and needs a library session in it to answer. Loading an
	// empty token makes one without touching the store.
	ctx, err := p.sm.Load(context.Background(), "")
	if err != nil {
		// An empty token is not looked up, so this cannot fail; a failure would
		// leave every cookie write without a context to read.
		panic(ModuleName + ": loading an empty session: " + err.Error())
	}
	p.cookieCtx = ctx
	return p
}

func newManager(p *product, cookie cookieSpec) *scs.SessionManager {
	// Built directly so the unused default memory store and its cleanup goroutine are not created;
	// every field the library's New sets that this module uses is set here or below.
	sm := &scs.SessionManager{
		Lifetime:         lifetimeUpperBound,
		IdleTimeout:      0,
		HashTokenInStore: true,
		Codec:            jsonCodec{},
		Store:            storeAdapter{p: p},
	}
	// The library writes the session cookie from its own description of it,
	// which takes every attribute from the cookie cookiename.Cookie builds.
	c := cookie.cookie("", 0)
	sm.Cookie = scs.SessionCookie{
		Name:        c.Name,
		Domain:      c.Domain,
		HttpOnly:    c.HttpOnly,
		Path:        c.Path,
		SameSite:    c.SameSite,
		Secure:      c.Secure,
		Partitioned: false,
		Persist:     false,
	}
	return sm
}

func (p *product) now() time.Time { return p.clock.Now() }

func (p *product) wire(reg *core.Registry) error {
	if delivered, err := core.Resolve[log.Logger](reg); err == nil {
		p.logger = delivered.Named(ModuleName)
		p.settings.logger = p.logger
	}

	if imp, err := core.Resolve[authn.Impersonation](reg); err == nil {
		p.impersonation = imp
	} else if !errors.Is(err, core.ErrMissingProvider) {
		return fmt.Errorf("%s%s: taking up the impersonation capability: %w", diagnosticPrefix, ModuleName, err)
	}
	if store, err := core.Resolve[settings.Store](reg); err == nil {
		p.settings.store = store
	} else if !errors.Is(err, core.ErrMissingProvider) {
		return fmt.Errorf("%s%s: taking up the settings store: %w", diagnosticPrefix, ModuleName, err)
	}
	if bus, err := core.Resolve[event.Bus](reg); err == nil {
		p.bus = bus
	} else if !errors.Is(err, core.ErrMissingProvider) {
		return fmt.Errorf("%s%s: taking up the event bus: %w", diagnosticPrefix, ModuleName, err)
	}
	if auditor, err := core.Resolve[audit.Audit](reg); err == nil {
		p.audit = auditor
	} else if !errors.Is(err, core.ErrMissingProvider) {
		return fmt.Errorf("%s%s: taking up the audit capability: %w", diagnosticPrefix, ModuleName, err)
	}
	if err := p.takeMeter(reg); err != nil {
		return err
	}

	p.diagnose()
	p.subscribe()
	p.mountRoutes()
	return nil
}

func (p *product) diagnose() {
	if p.cookie.domain != "" {
		p.logger.Warn(diagnosticPrefix+ModuleName+": the session cookie carries a Domain, so it is named "+
			"__Secure-authn-sid and any subdomain can set it; the host-only guarantee of the __Host- prefix is given up",
			slog.String("setting", ConfigNamespace+"."+cookieDomainItem))
	}
	if p.impersonation == nil {
		p.logger.Info(diagnosticPrefix + ModuleName + ": no impersonation capability in this command, so a " +
			"session that names an impersonation record is refused")
	}
	if p.settings.store == nil {
		p.logger.Info(diagnosticPrefix + ModuleName + ": no settings store in this command, so every session " +
			"setting reads as its declared default")
	}
	if p.bus == nil {
		p.logger.Info(diagnosticPrefix + ModuleName + ": no event bus in this command, so a revocation reaches " +
			"another replica only when its cache entry runs out, within check-ttl")
	}
}

// takeMeter registers the operations counter, when the assembly carries a meter
// provider. A failure other than the provider's absence stops the startup rather
// than leaving the counts unreported without a word.
func (p *product) takeMeter(reg *core.Registry) error {
	provider, err := core.Resolve[observability.MeterProvider](reg)
	if err != nil {
		if errors.Is(err, core.ErrMissingProvider) {
			return nil
		}
		return fmt.Errorf("%s%s: taking up the metric capability: %w", diagnosticPrefix, ModuleName, err)
	}
	counter, err := provider.Meter(meterName).Int64Counter(operationsInstrument,
		metric.WithUnit("{operation}"),
		metric.WithDescription("Session operations, by the operation"))
	if err != nil {
		return fmt.Errorf("%s%s: registering the %s counter: %w", diagnosticPrefix, ModuleName,
			operationsInstrument, err)
	}
	p.operations = counter
	return nil
}

// caches is the cache set for the current check-ttl, replaced when the setting
// changes so a lowered lifetime takes effect at once.
func (p *product) caches() *cacheSet {
	ttl := p.settings.checkTTL()
	for {
		cs := p.cacheSlot.Load()
		if cs != nil && cs.ttl == ttl {
			return cs
		}
		fresh := newCacheSet(ttl, p.clock.Raw())
		if p.cacheSlot.CompareAndSwap(cs, fresh) {
			return fresh
		}
	}
}
