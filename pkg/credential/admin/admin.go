// Package admin is the credential capability's management module: it mounts
// the credential routes of the tenant group and the self-service group and
// delivers no capability of its own.
package admin

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/vislake/speed/pkg/audit"
	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authz"
	"github.com/vislake/speed/pkg/authz/guard"
	"github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/event"
	"github.com/vislake/speed/pkg/feature"
	speedhttp "github.com/vislake/speed/pkg/http"
	"github.com/vislake/speed/pkg/i18n"
	"github.com/vislake/speed/pkg/log"
	"github.com/vislake/speed/pkg/notification"
	"github.com/vislake/speed/pkg/tenant"
)

// ModuleName is this module's name in the registry. A host writes it into the
// command that mounts the credential routes.
const ModuleName = "credential.admin"

// ConfigNamespace is where this module's input items are mounted.
const ConfigNamespace = ModuleName

func init() { core.ProcessRegistry.Register(Module()) }

// Module is the descriptor a host registers. It delivers no capability and
// prepares as StateEnabled, never StateAuto.
func Module() core.Module {
	return core.Module{
		Name: ModuleName,
		Requires: []core.Requirement{
			{Token: (*credential.Credentials)(nil)},
			{Token: (*credential.Authorizer)(nil)},
			{Token: (*guard.Guard)(nil)},
			{Token: (*authn.SignupVerification)(nil)},
			{Token: (*authn.ScopeGuard)(nil)},
			{Token: (*authn.Memberships)(nil)},
			{Token: (*tenant.EndpointTenancy)(nil)},
			{Token: (*audit.Audit)(nil)},
			{Token: (*config.Reader)(nil)},
			{Token: (*log.Logger)(nil), Optional: true},
			{Token: (*event.Bus)(nil), Optional: true},
			{Token: (*notification.Dispatcher)(nil), Optional: true},
			{Token: (*tenant.Catalog)(nil), Optional: true},
			{Token: (*i18n.Resolver)(nil), Optional: true},
			{Token: (*i18n.Localizer)(nil), Optional: true},
		},
		Resources: []any{
			schema(),
			permissionSpec(),
			translationSpec(),
			vocabulary(),
			messageCatalog,
			invalidatedSpec(),
			expiringSpec(),
			tenantSpec,
			selfSpec,
			tenantOperations,
			selfOperations,
			feature.Spec{Name: "credential.admin"},
		},

		Prepare: func(_ context.Context, reg *core.Registry) (core.Enablement, error) {
			reader, err := core.Resolve[config.Reader](reg)
			if err != nil {
				return core.Enablement{}, fmt.Errorf("%s: taking up the configuration reader: %w", ModuleName, err)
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
			p, ok := productOf(instance)
			if !ok {
				return nil
			}
			return p.wire(reg)
		},

		Start: func(context.Context, *core.Registry, any) error { return nil },
		Stop:  func(context.Context, *core.Registry, any) error { return nil },
		Close: func(context.Context, *core.Registry, any) error { return nil },
	}
}

func productOf(instance any) (*product, bool) {
	p, ok := instance.(*product)
	return p, ok && p != nil
}

type product struct {
	credentials  credential.Credentials
	authorizer   credential.Authorizer
	guard        guard.Guard
	verification authn.SignupVerification
	scope        authn.ScopeGuard
	memberships  authn.Memberships
	tenancy      tenant.EndpointTenancy
	audit        audit.Audit

	gate       authz.Gate
	routeGuard speedhttp.TenantAdminRouteGuard
	logger     *slog.Logger

	cfg resolved
}

func newProduct(reg *core.Registry) (*product, error) {
	credentials, err := core.Resolve[credential.Credentials](reg)
	if err != nil {
		return nil, fmt.Errorf("%s: taking up the credential management surface: %w", ModuleName, err)
	}
	authorizer, err := core.Resolve[credential.Authorizer](reg)
	if err != nil {
		return nil, fmt.Errorf("%s: taking up the credential authorizer: %w", ModuleName, err)
	}
	guardAPI, err := core.Resolve[guard.Guard](reg)
	if err != nil {
		return nil, fmt.Errorf("%s: taking up the handler-internal guard: %w", ModuleName, err)
	}
	verification, err := core.Resolve[authn.SignupVerification](reg)
	if err != nil {
		return nil, fmt.Errorf("%s: taking up the signup-verification read: %w", ModuleName, err)
	}
	scope, err := core.Resolve[authn.ScopeGuard](reg)
	if err != nil {
		return nil, fmt.Errorf("%s: taking up the tenant admission scope: %w", ModuleName, err)
	}
	memberships, err := core.Resolve[authn.Memberships](reg)
	if err != nil {
		return nil, fmt.Errorf("%s: taking up the membership reader: %w", ModuleName, err)
	}
	tenancy, err := core.Resolve[tenant.EndpointTenancy](reg)
	if err != nil {
		return nil, fmt.Errorf("%s: taking up the endpoint tenancy: %w", ModuleName, err)
	}
	auditor, err := core.Resolve[audit.Audit](reg)
	if err != nil {
		return nil, fmt.Errorf("%s: taking up the audit capability: %w", ModuleName, err)
	}
	reader, err := core.Resolve[config.Reader](reg)
	if err != nil {
		return nil, fmt.Errorf("%s: taking up the configuration reader: %w", ModuleName, err)
	}
	cfg, err := readConfig(reader)
	if err != nil {
		return nil, err
	}
	return &product{
		credentials:  credentials,
		authorizer:   authorizer,
		guard:        guardAPI,
		verification: verification,
		scope:        scope,
		memberships:  memberships,
		tenancy:      tenancy,
		audit:        auditor,
		logger:       log.Default(),
		cfg:          cfg,
	}, nil
}

func optional[T any](reg *core.Registry, what string) (T, bool, error) {
	var zero T
	v, err := core.Resolve[T](reg)
	switch {
	case err == nil:
		return v, true, nil
	case errors.Is(err, core.ErrMissingProvider):
		return zero, false, nil
	default:
		return zero, false, fmt.Errorf("%s: taking up %s: %w", ModuleName, what, err)
	}
}

func (p *product) wire(reg *core.Registry) error {
	if delivered, err := core.Resolve[log.Logger](reg); err == nil {
		p.logger = delivered.Named(ModuleName)
	}
	if gate, found, err := optional[authz.Gate](reg, "the route-declaration surface"); err != nil {
		return err
	} else if found {
		p.gate = gate
	}
	if routeGuard, found, err := optional[speedhttp.TenantAdminRouteGuard](reg, "the tenant administration guard"); err != nil {
		return err
	} else if found {
		p.routeGuard = routeGuard
	}

	router, found, err := optional[speedhttp.Router](reg, "the HTTP entry point")
	if err != nil {
		return err
	}
	if !found {
		return fmt.Errorf("%s: %w", ModuleName, authz.ErrNoRouter)
	}
	if p.routeGuard == nil {
		return fmt.Errorf("%s: the tenant-scoped routes need the tenant administration guard, and no "+
			"module delivers it. Write the tenant resolving module's name into this command", ModuleName)
	}
	if err := p.checkEndpoints(router); err != nil {
		return err
	}
	if err := p.mount(router); err != nil {
		return err
	}
	p.declareOpen()
	if err := p.subscribeNotifications(reg); err != nil {
		return err
	}
	p.diagnose()
	return nil
}

func (p *product) checkEndpoints(router speedhttp.Router) error {
	for _, name := range p.cfg.endpoints {
		if _, err := router.Endpoint(name); err != nil {
			return fmt.Errorf("%s: %w: %q: %w", ModuleName, authz.ErrUnknownEndpoint, name, err)
		}
		if !p.tenancy.ResolvesTenant(name) {
			return fmt.Errorf("%w: the endpoint %q of %s is not guarded by the tenant resolution layer, "+
				"so a request on it names no tenant. Mount the credential routes on an endpoint the "+
				"tenant resolving module guards", authn.ErrInvalidConfig, name, endpointsKey)
		}
		if !p.scope.Covers(name) {
			return fmt.Errorf("%w: the endpoint %q of %s is not guarded by the tenant admission layer. "+
				"Without it any signed-in user could create credentials in any tenant on this endpoint; "+
				"mount the credential routes on an endpoint the admission layer covers",
				authn.ErrInvalidConfig, name, endpointsKey)
		}
	}
	return nil
}

func (p *product) diagnose() {
	p.logger.Info(ModuleName+": the credential routes are mounted",
		"endpoints", p.cfg.endpoints)
}
