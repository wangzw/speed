package mcp

import (
	"errors"
	"fmt"
	"log/slog"
	nethttp "net/http"
	"slices"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/tenant"
)

// tenantName returns the name a tenant-addressed call replays into. The tenant
// comes from the MCP request's identity, is resolved from its identifier, and an
// ordinary tool asks for none.
func (t *tool) tenantName(r *nethttp.Request, names tenant.NameResolver) (string, error) {
	if !t.tenanted {
		return "", nil
	}
	missing := "this call carries no bound tenant; authorize again and choose a tenant"
	identity, ok := authn.FromContext(r.Context())
	if !ok {
		return "", refuse("%s", missing)
	}
	bound, ok := identity.BoundTenant()
	if !ok {
		return "", refuse("%s", missing)
	}
	if names == nil {
		return "", refuse("the bound tenant does not exist")
	}
	name, err := names.NameOf(r.Context(), tenant.ID(bound))
	if err != nil || name == "" {
		return "", refuse("the bound tenant does not exist")
	}
	return name, nil
}

// addressReplay writes the tenant name into the replay's request.
func (t *tool) addressReplay(addresser tenant.Addresser, replay *nethttp.Request,
	name string,
) error {
	if !t.tenanted {
		return nil
	}
	if addresser == nil {
		return refuse("the tenant name could not be written into the replay: no addresser is " +
			"available")
	}
	if err := addresser.Address(replay, name); err != nil {
		return refuse("the tenant name could not be written into the replay: %v", err)
	}
	return nil
}

// tenantedTools reports why the tenant-addressed tools have to be dropped, or
// the empty string when the assembly can write and resolve a tenant name.
func tenantedTools(reg *core.Registry) (string, error) {
	addresser, err := core.Resolve[tenant.Addresser](reg)
	if err != nil {
		if errors.Is(err, core.ErrMissingProvider) {
			return "no tenant addresser is assembled", nil
		}
		return "", fmt.Errorf("mcp: taking up the tenant addresser for the tenant-addressed "+
			"tools: %w", err)
	}
	if !addresser.Addressable() {
		return "the tenant addresser cannot write", nil
	}
	if _, err := core.Resolve[tenant.NameResolver](reg); err != nil {
		if errors.Is(err, core.ErrMissingProvider) {
			return "no tenant name resolver is assembled", nil
		}
		return "", fmt.Errorf("mcp: taking up the tenant name resolver for the tenant-addressed "+
			"tools: %w", err)
	}
	return "", nil
}

// dropTenantedTools removes the tenant-addressed tools from every server and
// writes one warning naming them, sorted.
func dropTenantedTools(servers map[string]*server, logger *slog.Logger, reason string) {
	var dropped []string
	for _, s := range servers {
		var kept []*tool
		for _, t := range s.tools {
			if t.tenanted {
				dropped = append(dropped, t.def.Name)
				continue
			}
			kept = append(kept, t)
		}
		s.tools = kept
	}
	if len(dropped) == 0 {
		return
	}
	slices.Sort(dropped)
	logger.Warn("mcp: tenanted tools are not offered", "tools", dropped, "reason", reason)
}
