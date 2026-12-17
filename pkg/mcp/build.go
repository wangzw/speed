package mcp

import (
	"errors"
	"fmt"
	"maps"
	"slices"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/vislake/speed/pkg/core"
	speedhttp "github.com/vislake/speed/pkg/http"
	"github.com/vislake/speed/pkg/mcp/manifest"
	"github.com/vislake/speed/pkg/tenant"
)

// buildTools fills each configured server's tools from the x-speed-mcp
// extensions of the enabled set's Spec fragments. An operation that cannot be a
// tool fails with ErrUnsupportedOperation, two tools of one name on one server
// fail with ErrToolConflict, and a Spec naming an endpoint the Router does not
// accept fails with the error Router.Endpoint returns, which wraps
// http.ErrUnknownEndpoint for the built-in Router.
func buildTools(reg *core.Registry, servers map[string]*server) error {
	router, err := core.Resolve[speedhttp.Router](reg)
	if err != nil {
		return fmt.Errorf("mcp: taking up the entry point's router to check the endpoints "+
			"the tools' Specs name: %w", err)
	}
	dispatcher, err := core.Resolve[speedhttp.Dispatcher](reg)
	if err != nil {
		return fmt.Errorf("mcp: taking up the in-process dispatcher tool calls replay "+
			"through: %w", err)
	}
	addresser, err := optionalAddresser(reg)
	if err != nil {
		return err
	}
	names, err := optionalNameResolver(reg)
	if err != nil {
		return err
	}
	catalog, err := optionalCatalog(reg)
	if err != nil {
		return err
	}
	endpointTenancy, err := optionalEndpointTenancy(reg)
	if err != nil {
		return err
	}
	cfg, err := readConfig(reg)
	if err != nil {
		return err
	}
	_, resolvedLimits, err := cfg.resolve()
	if err != nil {
		return err
	}
	logger, err := moduleLogger(reg)
	if err != nil {
		return err
	}
	specs, declared, tenantResolving := enabledSpecsAndEndpoints(reg, router, endpointTenancy)
	built, err := manifest.Build(specs, manifest.Options{
		DeclaredEndpoints:        declared,
		TenantResolvingEndpoints: tenantResolving,
		Servers:                  slices.Sorted(maps.Keys(servers)),
		CheckEndpoint: func(endpoint string) error {
			_, endpointErr := router.Endpoint(endpoint)
			return endpointErr
		},
		OnUnknownServer: func(module, operation, server string) {
			logger.Info("mcp: an operation exports a tool to a server the configuration "+
				"does not define", "module", module, "operation", operation, "server", server)
		},
	})
	if err != nil {
		return err
	}
	for _, builtServer := range built {
		s := servers[builtServer.Name]
		if s == nil {
			continue
		}
		for _, manifestTool := range builtServer.Tools {
			builtTool := runtimeTool(manifestTool)
			builtTool.catalog = catalog
			builtTool.call = builtTool.makeCall(dispatcher, addresser, names, resolvedLimits)
			s.tools = append(s.tools, builtTool)
		}
	}
	return nil
}

// enabledSpecsAndEndpoints returns the enabled Spec fragments, the declared
// endpoints, and the endpoints that resolve a tenant.
func enabledSpecsAndEndpoints(reg *core.Registry, router speedhttp.Router,
	endpointTenancy tenant.EndpointTenancy,
) (specs []core.Resource[speedhttp.Spec], declared, tenantResolving []string) {
	declared = slices.Sorted(slices.Values(router.Endpoints()))
	endpointSet := make(map[string]bool, len(declared))
	for _, endpoint := range declared {
		endpointSet[endpoint] = true
	}
	for _, resource := range core.Resources[speedhttp.Spec](reg) {
		if !enabledDeclarer(reg, resource.Module) {
			continue
		}
		specs = append(specs, resource)
		endpointSet[resource.Value.Endpoint] = true
	}
	if endpointTenancy != nil {
		for _, endpoint := range slices.Sorted(maps.Keys(endpointSet)) {
			if endpointTenancy.ResolvesTenant(endpoint) {
				tenantResolving = append(tenantResolving, endpoint)
			}
		}
	}
	return specs, declared, tenantResolving
}

// enabledDeclarer reports whether a module whose resource is read belongs to
// the enabled set.
func enabledDeclarer(reg *core.Registry, module string) bool {
	verdict, known := reg.Enablement(module)
	if !known {
		return true
	}
	return verdict.State != core.StateDisabled
}

// makeCall binds the tool to the endpoint chain: it checks the arguments, takes
// the tenant of a tenant-addressed call, builds the replay, addresses it, and
// dispatches it. The recorded answer becomes the tool result. A push tool call
// dispatches into a stream recorder instead.
func (t *tool) makeCall(dispatcher speedhttp.Dispatcher, addresser tenant.Addresser,
	names tenant.NameResolver, resolvedLimits limits,
) func(call) (*mcpsdk.CallToolResult, error) {
	return func(c call) (*mcpsdk.CallToolResult, error) {
		r := c.request
		values, err := t.argumentValues(c.args)
		if err != nil {
			return errorResult(err.Error()), nil
		}
		tenantName, err := t.tenantName(r, names)
		if err != nil {
			var unavailable *tenantLookupFailure
			if errors.As(err, &unavailable) {
				return dispatchRefusalResult(unavailable), nil
			}
			return errorResult(err.Error()), nil
		}
		replay, cancel, err := t.buildReplay(r, values, tenantName, t.target.stream)
		if err != nil {
			return errorResult(err.Error()), nil
		}
		defer cancel()
		if err := t.addressReplay(addresser, replay, tenantName); err != nil {
			return errorResult(err.Error()), nil
		}
		if t.target.stream {
			return t.streamCall(c, replay, cancel, dispatcher, resolvedLimits), nil
		}
		recorder := newResultRecorder(resolvedLimits.resultBytes)
		if err := dispatcher.Dispatch(r.Context(), t.target.endpoint, recorder, replay); err != nil {
			return dispatchRefusalResult(err), nil
		}
		return t.callResult(recorder), nil
	}
}

// optionalAddresser returns the assembled tenant addresser, or nil when the
// assembly delivers none.
func optionalAddresser(reg *core.Registry) (tenant.Addresser, error) {
	addresser, err := core.Resolve[tenant.Addresser](reg)
	if err != nil {
		if errors.Is(err, core.ErrMissingProvider) {
			return nil, nil
		}
		return nil, fmt.Errorf("mcp: taking up the tenant addresser for tenant-addressed tool "+
			"calls: %w", err)
	}
	return addresser, nil
}

// optionalNameResolver returns the assembled tenant name resolver, or nil when
// the assembly delivers none.
func optionalNameResolver(reg *core.Registry) (tenant.NameResolver, error) {
	names, err := core.Resolve[tenant.NameResolver](reg)
	if err != nil {
		if errors.Is(err, core.ErrMissingProvider) {
			return nil, nil
		}
		return nil, fmt.Errorf("mcp: taking up the tenant name resolver for tenant-addressed "+
			"tool calls: %w", err)
	}
	return names, nil
}

// optionalEndpointTenancy returns the assembled endpoint-tenancy capability, or
// nil when the assembly delivers none. When it is present, an operation whose
// target endpoint resolves a tenant is tenant-addressed even outside the
// tenants scope.
func optionalEndpointTenancy(reg *core.Registry) (tenant.EndpointTenancy, error) {
	tenancy, err := core.Resolve[tenant.EndpointTenancy](reg)
	if err != nil {
		if errors.Is(err, core.ErrMissingProvider) {
			return nil, nil
		}
		return nil, fmt.Errorf("mcp: taking up the endpoint tenancy that marks operations "+
			"whose target endpoint resolves a tenant: %w", err)
	}
	return tenancy, nil
}

// optionalCatalog returns the assembled tenant catalog, or nil when the
// assembly delivers none.
func optionalCatalog(reg *core.Registry) (tenant.Catalog, error) {
	catalog, err := core.Resolve[tenant.Catalog](reg)
	if err != nil {
		if errors.Is(err, core.ErrMissingProvider) {
			return nil, nil
		}
		return nil, fmt.Errorf("mcp: taking up the tenant catalog to read the bound tenant's "+
			"state on tenant-addressed tool calls: %w", err)
	}
	return catalog, nil
}
