package mcp

import (
	"fmt"
	"log/slog"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/vislake/speed/pkg/core"
	speedhttp "github.com/vislake/speed/pkg/http"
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
				built, err := buildTool(op, resource.Value, resource.Module, components, extension)
				if err != nil {
					return err
				}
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
