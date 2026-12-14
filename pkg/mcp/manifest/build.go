package manifest

import (
	"context"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strconv"
	"strings"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/vislake/speed/pkg/core"
	speedhttp "github.com/vislake/speed/pkg/http"
)

// Build turns exported operations in specs into the tools of every configured
// server. It returns one Server per distinct name in opts.Servers, sorted by
// name, with tools in encounter order. An operation that cannot be a tool
// fails with ErrUnsupportedOperation, two tools of one name on one server fail
// with ErrToolConflict, and a Spec naming an endpoint opts.CheckEndpoint
// refuses fails with that error wrapped in the unknown-endpoint text; when
// opts.CheckEndpoint is nil, the check is membership in opts.DeclaredEndpoints
// and the error wraps http.ErrUnknownEndpoint. Build does not filter specs by
// enablement; callers pass only the specs to include.
func Build(specs []core.Resource[speedhttp.Spec], opts Options) ([]Server, error) {
	configured := make(map[string]bool, len(opts.Servers))
	for _, name := range opts.Servers {
		configured[name] = true
	}
	tools := make(map[string][]Tool, len(configured))
	sources := make(map[string]map[string]string, len(configured))

	declared := slices.Sorted(slices.Values(opts.DeclaredEndpoints))
	declaredSet := make(map[string]bool, len(declared))
	for _, endpoint := range declared {
		declaredSet[endpoint] = true
	}
	tenantResolving := make(map[string]bool, len(opts.TenantResolvingEndpoints))
	for _, endpoint := range opts.TenantResolvingEndpoints {
		tenantResolving[endpoint] = true
	}

	for _, resource := range specs {
		operations, components, err := parseFragment(resource.Value.Document)
		if err != nil {
			return nil, fmt.Errorf("mcp: reading the fragment of module %q: %w",
				resource.Module, err)
		}
		for _, op := range operations {
			if op.Extension == nil {
				continue
			}
			extension, reason := decodeToolExtension(op.Extension)
			if reason != "" {
				return nil, fmt.Errorf("%w: the operation %q of module %q: %s",
					ErrUnsupportedOperation, op.OperationID, resource.Module, reason)
			}
			for _, name := range extension.Servers {
				if !configured[name] {
					if opts.OnUnknownServer != nil {
						opts.OnUnknownServer(resource.Module, op.OperationID, name)
					}
					continue
				}
				tenanted := resource.Value.Scope == speedhttp.ScopeTenants ||
					tenantResolving[resource.Value.Endpoint]
				built, err := buildToolFor(op, resource.Value, resource.Module, components,
					extension, tenanted)
				if err != nil {
					return nil, err
				}
				if err := checkToolRegisters(built.Definition); err != nil {
					return nil, fmt.Errorf("%w: the operation %q of module %q: %w",
						ErrUnsupportedOperation, op.OperationID, resource.Module, err)
				}
				var endpointErr error
				if opts.CheckEndpoint != nil {
					endpointErr = opts.CheckEndpoint(resource.Value.Endpoint)
				} else if !declaredSet[resource.Value.Endpoint] {
					endpointErr = unknownEndpointError(resource.Value.Endpoint, declared)
				}
				if endpointErr != nil {
					return nil, fmt.Errorf("mcp: the operation %q of module %q declares a tool on "+
						"the endpoint %q of its Spec: %w", op.OperationID, resource.Module,
						resource.Value.Endpoint, endpointErr)
				}
				if sources[name] == nil {
					sources[name] = make(map[string]string, len(tools[name])+1)
				}
				if first, taken := sources[name][built.Definition.Name]; taken {
					return nil, fmt.Errorf("%w: on the server %q the tool %q comes from both the "+
						"module %q and the module %q", ErrToolConflict, name,
						built.Definition.Name, first, resource.Module)
				}
				sources[name][built.Definition.Name] = resource.Module
				tools[name] = append(tools[name], built)
			}
		}
	}

	names := slices.Sorted(maps.Keys(configured))
	servers := make([]Server, 0, len(names))
	for _, name := range names {
		servers = append(servers, Server{Name: name, Tools: tools[name]})
	}
	return servers, nil
}

// checkToolRegisters registers one built tool on a throwaway SDK server. The
// SDK panics on a schema it refuses, and a fresh server is built for every
// request, so the fault has to fail Init here.
func checkToolRegisters(def *mcpsdk.Tool) (failure error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			failure = fmt.Errorf("the SDK refuses the tool: %v", recovered)
		}
	}()
	server := mcpsdk.NewServer(
		&mcpsdk.Implementation{Name: "check", Version: "0"},
		&mcpsdk.ServerOptions{Logger: slog.New(slog.DiscardHandler)},
	)
	server.AddTool(def, placeholderHandler)
	return nil
}

func placeholderHandler(context.Context, *mcpsdk.CallToolRequest) (*mcpsdk.CallToolResult, error) {
	return nil, nil
}

// unknownEndpointError matches the router's unknown-endpoint refusal for an
// endpoint the assembly does not declare.
func unknownEndpointError(name string, declared []string) error {
	names := "none: the configuration declares no endpoint at all"
	if len(declared) > 0 {
		names = quotedList(declared)
	}
	return fmt.Errorf("%w: %q. The endpoints this assembly declares are %s. "+
		"Either register on one of them or add %q to %s.%s in the configuration",
		speedhttp.ErrUnknownEndpoint, name, names, name, "http", "endpoints")
}

func quotedList(names []string) string {
	if len(names) == 0 {
		return "none"
	}
	quoted := make([]string, len(names))
	for i, name := range names {
		quoted[i] = strconv.Quote(name)
	}
	return strings.Join(quoted, ", ")
}

func pluralVerb(n int) string {
	if n == 1 {
		return "is"
	}
	return "are"
}
