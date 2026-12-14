package mcp

import (
	"errors"
	"fmt"
	"log/slog"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/vislake/speed/pkg/core"
	speedhttp "github.com/vislake/speed/pkg/http"
	"github.com/vislake/speed/pkg/tenant"
)

// buildTools fills each configured server's tools from the x-speed-mcp
// extensions of the enabled set's Spec fragments. An operation that cannot be a
// tool fails with ErrUnsupportedOperation, two tools of one name on one server
// fail with ErrToolConflict, and a Spec naming an endpoint this assembly does
// not declare fails with an error wrapping http.ErrUnknownEndpoint.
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
	sources := make(map[string]map[string]string, len(servers))
	for _, resource := range core.Resources[speedhttp.Spec](reg) {
		if !enabledDeclarer(reg, resource.Module) {
			continue
		}
		operations, components, err := parseFragment(resource.Value.Document)
		if err != nil {
			return fmt.Errorf("mcp: reading the fragment of module %q: %w",
				resource.Module, err)
		}
		for _, op := range operations {
			if op.Extension == nil {
				continue
			}
			extension, reason := decodeToolExtension(op.Extension)
			if reason != "" {
				return fmt.Errorf("%w: the operation %q of module %q: %s",
					ErrUnsupportedOperation, op.OperationID, resource.Module, reason)
			}
			for _, name := range extension.Servers {
				s, configured := servers[name]
				if !configured {
					logger.Info("mcp: an operation exports a tool to a server the configuration "+
						"does not define", "module", resource.Module, "operation", op.OperationID,
						"server", name)
					continue
				}
				tenanted := resource.Value.Scope == speedhttp.ScopeTenants ||
					endpointTenancy != nil && endpointTenancy.ResolvesTenant(resource.Value.Endpoint)
				built, err := buildToolFor(op, resource.Value, resource.Module, components,
					extension, tenanted)
				if err != nil {
					return err
				}
				built.catalog = catalog
				built.call = built.makeCall(dispatcher, addresser, names, resolvedLimits)
				if err := checkToolRegisters(built); err != nil {
					return fmt.Errorf("%w: the operation %q of module %q: %w",
						ErrUnsupportedOperation, op.OperationID, resource.Module, err)
				}
				if _, err := router.Endpoint(resource.Value.Endpoint); err != nil {
					return fmt.Errorf("mcp: the operation %q of module %q declares a tool on "+
						"the endpoint %q of its Spec: %w", op.OperationID, resource.Module,
						resource.Value.Endpoint, err)
				}
				if sources[name] == nil {
					sources[name] = make(map[string]string, len(s.tools)+1)
				}
				if first, taken := sources[name][built.def.Name]; taken {
					return fmt.Errorf("%w: on the server %q the tool %q comes from both the "+
						"module %q and the module %q", ErrToolConflict, name, built.def.Name,
						first, resource.Module)
				}
				sources[name][built.def.Name] = resource.Module
				s.tools = append(s.tools, built)
			}
		}
	}
	return nil
}

// checkToolRegisters registers one built tool on a throwaway SDK server. The
// SDK panics on a schema it refuses, and a fresh server is built for every
// request, so the fault has to fail Init here.
func checkToolRegisters(built *tool) (failure error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			failure = fmt.Errorf("the SDK refuses the tool: %v", recovered)
		}
	}()
	server := mcpsdk.NewServer(
		&mcpsdk.Implementation{Name: "check", Version: "0"},
		&mcpsdk.ServerOptions{Logger: slog.New(slog.DiscardHandler)},
	)
	server.AddTool(built.def, built.handlerFor(nil))
	return nil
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
