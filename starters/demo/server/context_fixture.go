package main

import (
	"context"
	"embed"
	"fmt"
	"log/slog"
	"net/http"
	"reflect"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/vislake/speed/pkg/audit"
	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authz"
	"github.com/vislake/speed/pkg/authz/guard"
	"github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/core"
	speedhttp "github.com/vislake/speed/pkg/http"
	"github.com/vislake/speed/pkg/i18n"
	"github.com/vislake/speed/pkg/log"
	"github.com/vislake/speed/pkg/tenant"
)

const demoContextModuleName = "demo.context"

const demoContextEnabledItem = "enabled"

const demoContextEndpoint = "api"

// demoContextPermission is the tenant-domain permission the context route takes.
const demoContextPermission authz.Permission = "demo.context.read"

const demoContextAuditAction = "demo.context.read"

const demoContextGroup = "demo"

const demoContextDescriptionKey = "demo.context.read"

const demoContextObject = "demo_context"

// demoContextToolServer is the MCP server the fixture exports its operation to.
const demoContextToolServer = "agent"

//go:embed openapi/demo.context.json
var demoContextFragment []byte

//go:embed demo_context_locales/*.json
var demoContextLocales embed.FS

var demoContextCatalog = i18n.Catalog{
	FS:      demoContextLocales,
	Pattern: "demo_context_locales/*.json",
}

// demoContextVocabulary declares the action name and title key the fixture writes.
func demoContextVocabulary() audit.Vocabulary {
	return audit.Vocabulary{Actions: []audit.ActionTerm{
		{Name: demoContextAuditAction, TitleKey: demoContextAuditAction + ".title"},
	}}
}

var demoContextSpec = speedhttp.Spec{
	Endpoint: demoContextEndpoint,
	Prefix:   "api",
	Version:  "v1",
	Scope:    speedhttp.ScopeTenants,
	Document: demoContextFragment,
}

type demoContextConfig struct {
	Enabled bool `config:"enabled"`
}

func demoContextSchema() config.Schema {
	return config.Schema{
		Namespace: demoContextModuleName,
		Mounts:    []config.Mount{{Value: &demoContextConfig{}}},
		Items: map[string]config.Item{
			demoContextEnabledItem: {
				Description: "whether this run mounts the demo context fixture's route; off, the route is " +
					"absent while its fragment stays in the merged document, as a management surface's does",
			},
		},
	}
}

func demoContextPermissionSpec() authz.PermissionSpec {
	return authz.PermissionSpec{
		Permissions:    []authz.Permission{demoContextPermission},
		TenantGoverned: []authz.Permission{demoContextPermission},
		DescriptionKeys: map[authz.Permission]string{
			demoContextPermission: demoContextDescriptionKey,
		},
		Metadata: map[authz.Permission]authz.PermissionMeta{
			demoContextPermission: {Group: demoContextGroup},
		},
	}
}

func demoContextTranslationSpec() authz.TranslationSpec {
	return authz.TranslationSpec{Rows: map[authz.Permission]authz.Translation{
		demoContextPermission: {Object: demoContextObject, Action: "read"},
	}}
}

type demoContextInput struct {
	Tenant string `path:"tenant" description:"The tenant's name the caller reads its context in. The path-tenant layer holds it to the tenant the request resolved to and answers the bare 404 when the two differ."`
}

type demoContextBody struct {
	_ struct{} `description:"The caller's context for one tenant: the tenant it resolved to, the account the identity acts as, and the workload facts bound to the access."`

	Tenant     string            `json:"tenant" required:"true" description:"The tenant's name the request resolved to."`
	AccountID  string            `json:"account_id" required:"true" description:"The identifier of the account the identity acts as."`
	Attributes map[string]string `json:"attributes" required:"true" description:"The identity's authn.workload.* attributes, keyed by their full names; an empty object when it carries none."`
}

var demoContextGet = speedhttp.NewReplyOperation[demoContextInput](
	"demo.context.get",
	http.MethodGet,
	"/:tenant/demo/context",
	"Read the caller's workload context",
	"Reads the caller's context in one tenant: the tenant's name, the account identifier the identity "+
		"acts as, and the identity's authn.workload.* attributes keyed by their full names. A workload "+
		"access token therefore reads back the facts the host bound to it. The caller needs "+
		"demo.context.read in the tenant's policy domain; a successful call writes one audit row with the "+
		"action demo.context.read.",
	nil,
	[]speedhttp.Response{
		{
			Status:      http.StatusOK,
			Description: "The caller's context in the tenant",
			Body:        &speedhttp.Body{MediaType: "application/json", Structure: reflect.TypeFor[demoContextBody]()},
		},
		speedhttp.ProblemResponse(http.StatusNotFound,
			"No tenant carries the path tenant, or it is not the tenant the request resolved to"),
		speedhttp.ProblemResponse(http.StatusUnauthorized, "The request carries no identity"),
		speedhttp.ProblemResponse(http.StatusForbidden,
			"The caller holds no demo.context.read in the tenant's policy domain"),
		speedhttp.ProblemResponse(http.StatusServiceUnavailable, "A dependency could not answer"),
	},
	speedhttp.ExportTool(speedhttp.Tool{Servers: []string{demoContextToolServer}}),
)

var demoContextOperations = speedhttp.Operations{demoContextGet}

func init() { core.ProcessRegistry.Register(demoContextModule()) }

func demoContextModule() core.Module {
	return core.Module{
		Name: demoContextModuleName,
		Requires: []core.Requirement{
			{Token: (*guard.Guard)(nil)},
			{Token: (*audit.Audit)(nil)},
			{Token: (*tenant.Catalog)(nil)},
			{Token: (*log.Logger)(nil), Optional: true},
		},
		Resources: []any{
			demoContextSchema(),
			demoContextSpec,
			demoContextOperations,
			demoContextPermissionSpec(),
			demoContextTranslationSpec(),
			demoContextCatalog,
			demoContextVocabulary(),
		},

		Prepare: func(_ context.Context, reg *core.Registry) (core.Enablement, error) {
			reader, err := core.Resolve[config.Reader](reg)
			if err != nil {
				return core.Enablement{}, fmt.Errorf("%s: reading the enable switch from configuration, and no "+
					"reader was handed to the registry before the assembly began: %w", demoContextModuleName, err)
			}
			var cfg demoContextConfig
			if err = reader.Decode(demoContextModuleName, &cfg); err != nil {
				return core.Enablement{}, fmt.Errorf("%s: reading %s.%s: %w", demoContextModuleName,
					demoContextModuleName, demoContextEnabledItem, err)
			}
			if !cfg.Enabled {
				return core.Enablement{
					State:  core.StateDisabled,
					Reason: demoContextModuleName + ".enabled is off, so this run mounts no context route",
				}, nil
			}
			return core.Enablement{State: core.StateEnabled}, nil
		},

		New: func(_ context.Context, reg *core.Registry) (any, error) {
			return newDemoContextProduct(reg)
		},

		Init: func(_ context.Context, reg *core.Registry, instance any) error {
			p, ok := instance.(*demoContextProduct)
			if !ok || p == nil {
				return nil
			}
			return p.wire(reg)
		},
	}
}

type demoContextProduct struct {
	guard      guard.Guard
	audit      audit.Audit
	catalog    tenant.Catalog
	gate       authz.Gate
	routeGuard speedhttp.RouteGuard
	logger     *slog.Logger
}

func newDemoContextProduct(reg *core.Registry) (*demoContextProduct, error) {
	gatekeeper, err := core.Resolve[guard.Guard](reg)
	if err != nil {
		return nil, fmt.Errorf("%s: taking up the permission guard: %w", demoContextModuleName, err)
	}
	auditor, err := core.Resolve[audit.Audit](reg)
	if err != nil {
		return nil, fmt.Errorf("%s: taking up the audit capability: %w", demoContextModuleName, err)
	}
	catalog, err := core.Resolve[tenant.Catalog](reg)
	if err != nil {
		return nil, fmt.Errorf("%s: taking up the tenant roster: %w", demoContextModuleName, err)
	}
	return &demoContextProduct{guard: gatekeeper, audit: auditor, catalog: catalog, logger: log.Default()}, nil
}

func (p *demoContextProduct) wire(reg *core.Registry) error {
	if delivered, err := core.Resolve[log.Logger](reg); err == nil {
		p.logger = delivered.Named(demoContextModuleName)
	}
	router, err := core.Resolve[speedhttp.Router](reg)
	if err != nil {
		return fmt.Errorf("%s: taking up the HTTP entry point: %w", demoContextModuleName, err)
	}
	routeGuard, err := core.Resolve[speedhttp.RouteGuard](reg)
	if err != nil {
		return fmt.Errorf("%s: taking up the tenant path guard: %w", demoContextModuleName, err)
	}
	p.routeGuard = routeGuard

	endpoint, err := router.Endpoint(demoContextEndpoint)
	if err != nil {
		return fmt.Errorf("%s: looking up the %q endpoint: %w", demoContextModuleName, demoContextEndpoint, err)
	}
	path := demoContextSpec.ResolvePath("/:tenant/demo/context")
	handler := p.routeGuard.Guard(p.requireRead(demoContextGet.Handle(p.handleGet)))
	endpoint.Route(http.MethodGet, path, handler)

	if p.gate, err = resolveGate(reg); err != nil {
		return err
	}
	if p.gate != nil {
		p.gate.Open(http.MethodGet, path)
	}
	p.logger.Info(demoContextModuleName+": the context route is mounted",
		"endpoint", demoContextEndpoint, "path", path)
	return nil
}

func resolveGate(reg *core.Registry) (authz.Gate, error) {
	gate, err := core.Resolve[authz.Gate](reg)
	if err != nil {
		return nil, fmt.Errorf("%s: taking up the route-declaration surface: %w", demoContextModuleName, err)
	}
	return gate, nil
}

// requireRead holds the route to demo.context.read in the tenant the request
// resolved to.
func (p *demoContextProduct) requireRead(next gin.HandlerFunc) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, ok := tenant.FromContext(c.Request.Context())
		if !ok {
			speedhttp.Fail(c, speedhttp.Problem{Status: http.StatusNotFound})
			return
		}
		if !p.guard.RequirePermissionIn(c, demoContextPermission, authz.Domain(id)) {
			return
		}
		next(c)
	}
}

func (p *demoContextProduct) handleGet(ctx context.Context, _ demoContextInput, _ *speedhttp.Meta) (speedhttp.Reply, error) {
	id, ok := tenant.FromContext(ctx)
	if !ok {
		return speedhttp.EmptyReply(http.StatusNotFound), nil
	}
	got, found, err := p.catalog.Get(ctx, id)
	if err != nil {
		p.logger.Error(demoContextModuleName+": the tenant could not be read",
			slog.String("tenant", string(id)), slog.String("cause", err.Error()))
		return nil, speedhttp.Fault{Status: http.StatusServiceUnavailable}
	}
	if !found {
		return speedhttp.EmptyReply(http.StatusNotFound), nil
	}
	identity, ok := authn.FromContext(ctx)
	if !ok {
		return speedhttp.EmptyReply(http.StatusUnauthorized), nil
	}
	if err = p.audit.Record(ctx, audit.Entry{
		Action:  demoContextAuditAction,
		Object:  string(id),
		Outcome: audit.OutcomeSuccess,
	}); err != nil {
		p.logger.Error(demoContextModuleName+": the audit row could not be written, so the answer was not given",
			slog.String("tenant", string(id)), slog.String("cause", err.Error()))
		return nil, speedhttp.Fault{Status: http.StatusServiceUnavailable}
	}
	return speedhttp.JSONReply(http.StatusOK, demoContextBody{
		Tenant:     got.Name,
		AccountID:  string(identity.Account()),
		Attributes: workloadAttributes(identity.Attributes()),
	}), nil
}

// workloadAttributes keeps the identity's workload facts, keyed by their full
// names. It always answers a map, so the reply carries {} rather than null.
func workloadAttributes(attributes map[string]string) map[string]string {
	out := make(map[string]string)
	for key, value := range attributes {
		if strings.HasPrefix(key, authn.ReservedPrefixWorkload) {
			out[key] = value
		}
	}
	return out
}
