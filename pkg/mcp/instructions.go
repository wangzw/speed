package mcp

import (
	"fmt"
	"log/slog"
	"strings"

	"github.com/vislake/speed/pkg/core"
)

// Instructions is a module's instructions for one MCP server, declared in the
// module's Resources. Several modules may declare instructions for one server;
// this module merges them for the initialize answer.
type Instructions struct {
	Server string // the server name
	Text   string // what to tell the model
}

// collectInstructions validates every declaration from the enabled set and
// merges the usable ones into their servers, in ascending module-name order,
// with a blank line between segments. A declaration naming a server the
// configuration does not define is logged at info and skipped.
func collectInstructions(reg *core.Registry, servers map[string]*server, logger *slog.Logger) error {
	parts := make(map[string][]string, len(servers))
	for _, resource := range core.Resources[Instructions](reg) {
		if verdict, known := reg.Enablement(resource.Module); known &&
			verdict.State == core.StateDisabled {
			continue
		}
		if err := validateInstructions(resource.Module, resource.Value); err != nil {
			return err
		}
		if _, configured := servers[resource.Value.Server]; !configured {
			logger.Info("mcp: an instructions declaration names a server the configuration "+
				"does not define", "module", resource.Module, "server", resource.Value.Server)
			continue
		}
		parts[resource.Value.Server] = append(parts[resource.Value.Server], resource.Value.Text)
	}
	for name, texts := range parts {
		servers[name].instructions = strings.Join(texts, "\n\n")
	}
	return nil
}

func validateInstructions(module string, in Instructions) error {
	if !validServerName(in.Server) {
		return fmt.Errorf("%w: module %q declares instructions for the server %q, and a "+
			"server name is lowercase letters, digits and \"-\", starting with a letter",
			ErrInvalidInstructions, module, in.Server)
	}
	if strings.TrimSpace(in.Text) == "" {
		return fmt.Errorf("%w: module %q declares instructions for the server %q with no "+
			"text to give the model", ErrInvalidInstructions, module, in.Server)
	}
	return nil
}
