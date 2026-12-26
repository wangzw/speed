package workload

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/vislake/speed/pkg/audit"
	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/internal/grant"
	"github.com/vislake/speed/pkg/authn/internal/tokenaddr"
	pkgclock "github.com/vislake/speed/pkg/clock"
	"github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/log"
	"github.com/vislake/speed/pkg/settings"
)

const diagnosticPrefix = "authn: "

// accessTTLPath is the token module's setting the exchange reads by path, so a
// workload session and its access token take one period. The declared default
// and domain are the token module's, restated here because the setting is not
// this module's to declare.
const accessTTLPath = "authn.token.access-ttl"

const (
	accessTTLDefault = 10 * time.Minute
	accessTTLMin     = time.Minute
	accessTTLMax     = time.Hour
)

func init() { core.ProcessRegistry.Register(Module()) }

// Module is the descriptor a host registers. It requires the grant registration
// point, the host's resolver, the service account reads and the session and
// token stores; it takes the settings store, the audit capability and logging as
// optional. An empty issuer list stands the module down, so the token endpoint
// answers unsupported_grant_type for the token exchange in that run.
func Module() core.Module {
	return core.Module{
		Name: ModuleName,
		Requires: []core.Requirement{
			{Token: (*grant.Registrar)(nil)},
			{Token: (*authn.WorkloadResolver)(nil)},
			{Token: (*authn.ServiceAccounts)(nil)},
			{Token: (*authn.Sessions)(nil)},
			{Token: (*authn.Tokens)(nil)},
			{Token: (*settings.Store)(nil), Optional: true},
			{Token: (*audit.Audit)(nil), Optional: true},
			{Token: (*log.Logger)(nil), Optional: true},
			{Token: (*pkgclock.Clock)(nil), Optional: true},
		},
		Resources: []any{schema(), vocabulary(), messageCatalog},

		Prepare: func(_ context.Context, reg *core.Registry) (core.Enablement, error) {
			reader, err := readerOf(reg)
			if err != nil {
				return core.Enablement{}, err
			}
			return prepare(reader)
		},

		New: func(_ context.Context, reg *core.Registry) (any, error) {
			return newProduct(reg)
		},

		Init: func(_ context.Context, reg *core.Registry, instance any) error {
			p, ok := productOf(instance)
			if !ok {
				return nil
			}
			return p.wire(reg)
		},
	}
}

func prepare(reader config.Reader) (core.Enablement, error) {
	var cfg moduleConfig
	if err := reader.Decode(ModuleName, &cfg); err != nil {
		return core.Enablement{}, err
	}
	if len(cfg.Issuers) == 0 {
		return core.Enablement{
			State:  core.StateDisabled,
			Reason: ModuleName + " declares no issuer, so this run offers no workload token exchange",
		}, nil
	}
	if _, err := readConfig(reader); err != nil {
		return core.Enablement{}, err
	}
	return core.Enablement{State: core.StateEnabled}, nil
}

func productOf(instance any) (*product, bool) {
	p, ok := instance.(*product)
	return p, ok && p != nil
}

func readerOf(reg *core.Registry) (config.Reader, error) {
	reader, err := core.Resolve[config.Reader](reg)
	if err != nil {
		return nil, fmt.Errorf("%s%s: the issuer configuration is read from configuration, and no reader "+
			"was handed to the registry before the assembly began: %w", diagnosticPrefix, ModuleName, err)
	}
	return reader, nil
}

// product is the exchange handler and the state it shares between exchanges: the
// per-issuer verifier, the host's resolver, the service account reads, the three
// stores, the addresses an exchange may target, and the optional audit and
// settings capabilities.
type product struct {
	verifier        *verifier
	resolver        authn.WorkloadResolver
	serviceAccounts authn.ServiceAccounts
	sessions        authn.Sessions
	tokens          authn.Tokens
	addresses       tokenaddr.Addresses

	settings settings.Store
	audit    audit.Audit
	logger   *slog.Logger
	now      func() time.Time
	clk      pkgclock.Clock
}

func newProduct(reg *core.Registry) (*product, error) {
	reader, err := readerOf(reg)
	if err != nil {
		return nil, err
	}
	cfg, err := readConfig(reader)
	if err != nil {
		return nil, fmt.Errorf("%s%s: %w", diagnosticPrefix, ModuleName, err)
	}
	addresses, err := tokenaddr.Resolve(reader)
	if err != nil {
		return nil, fmt.Errorf("%s%s: %w", diagnosticPrefix, ModuleName, err)
	}

	resolver, err := core.Resolve[authn.WorkloadResolver](reg)
	if err != nil {
		return nil, fmt.Errorf("%s%s: taking up the host's workload resolver: %w", diagnosticPrefix, ModuleName, err)
	}
	serviceAccounts, err := core.Resolve[authn.ServiceAccounts](reg)
	if err != nil {
		return nil, fmt.Errorf("%s%s: taking up the service account reads: %w", diagnosticPrefix, ModuleName, err)
	}
	sessions, err := core.Resolve[authn.Sessions](reg)
	if err != nil {
		return nil, fmt.Errorf("%s%s: taking up the session store: %w", diagnosticPrefix, ModuleName, err)
	}
	tokens, err := core.Resolve[authn.Tokens](reg)
	if err != nil {
		return nil, fmt.Errorf("%s%s: taking up the token capability: %w", diagnosticPrefix, ModuleName, err)
	}

	p := &product{
		verifier:        newVerifier(cfg),
		resolver:        resolver,
		serviceAccounts: serviceAccounts,
		sessions:        sessions,
		tokens:          tokens,
		addresses:       addresses,
		logger:          log.Default(),
		now:             pkgclock.Real().Now,
	}
	p.clk = pkgclock.Of(reg)
	p.now = p.clk.Now
	p.verifier.now = p.clk.Now
	if delivered, resolveErr := core.Resolve[log.Logger](reg); resolveErr == nil {
		p.logger = delivered.Named(ModuleName)
	}
	if p.settings, err = optional[settings.Store](reg, "the settings store"); err != nil {
		return nil, err
	}
	if p.audit, err = optional[audit.Audit](reg, "the audit capability"); err != nil {
		return nil, err
	}
	if cfg.allowLoopback {
		p.logger.Warn(diagnosticPrefix + ModuleName + ": authn.workload.allow-loopback is on, so discovery " +
			"and key sets may reach loopback addresses; production leaves it off")
	}
	return p, nil
}

// optional reads a capability whose absence is legal; any failure other than
// ErrMissingProvider is returned, because a capability that is there and cannot
// be read is not an absence.
func optional[T any](reg *core.Registry, what string) (T, error) {
	var zero T
	v, err := core.Resolve[T](reg)
	switch {
	case err == nil:
		return v, nil
	case errors.Is(err, core.ErrMissingProvider):
		return zero, nil
	default:
		return zero, fmt.Errorf("%s%s: taking up %s: %w", diagnosticPrefix, ModuleName, what, err)
	}
}

// wire registers the token exchange at the grant point. The token module opens
// the registration window in Migrate and seals it in Start, and Init runs
// between the two in dependency order.
func (p *product) wire(reg *core.Registry) error {
	registrar, err := core.Resolve[grant.Registrar](reg)
	if err != nil {
		return fmt.Errorf("%s%s: taking up the grant registration point: %w", diagnosticPrefix, ModuleName, err)
	}
	registrar.Handle(grant.TokenExchange, p.exchange)
	return nil
}

// accessTTL reads the token module's access-ttl setting by path, falling back to
// its declared default when the store is absent or the value is outside the
// domain.
func (p *product) accessTTL() time.Duration {
	if p.settings == nil {
		return accessTTLDefault
	}
	ttl, err := settings.Get[time.Duration](p.settings, settings.Global(), accessTTLPath)
	if err != nil {
		p.logger.Warn(diagnosticPrefix+ModuleName+": the access-ttl setting cannot be read, so its declared "+
			"default is used", slog.String("setting", accessTTLPath))
		return accessTTLDefault
	}
	if ttl < accessTTLMin || ttl > accessTTLMax {
		p.logger.Warn(diagnosticPrefix+ModuleName+": the access-ttl setting holds a value outside its domain, "+
			"so its declared default is used", slog.String("setting", accessTTLPath))
		return accessTTLDefault
	}
	return ttl
}
