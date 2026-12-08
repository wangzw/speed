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

const (
	missingBoundTenant = "this call carries no bound tenant; authorize again and choose a tenant"
	goneBoundTenant    = "the bound tenant does not exist; authorize again and choose a tenant"
)

// tenantLookupFailure is a transient failure to resolve the bound tenant, from
// the name lookup or the catalog read. It is not a missing tenant: the call
// makes no replay and answers with the 503 problem document an undispatched
// call carries.
type tenantLookupFailure struct{ err error }

func (e *tenantLookupFailure) Error() string { return e.err.Error() }
func (e *tenantLookupFailure) Unwrap() error { return e.err }

// tenantName returns the name a tenant-addressed call replays into. The tenant
// comes from the MCP request's identity and is resolved from its identifier; an
// ordinary tool asks for none. A deleted bound tenant is refused when a catalog
// is assembled, before any replay.
func (t *tool) tenantName(r *nethttp.Request, names tenant.NameResolver) (string, error) {
	if !t.tenanted {
		return "", nil
	}
	identity, ok := authn.FromContext(r.Context())
	if !ok {
		return "", refuse("%s", missingBoundTenant)
	}
	bound, ok := identity.BoundTenant()
	if !ok {
		return "", refuse("%s", missingBoundTenant)
	}
	if names == nil {
		return "", refuse("%s", goneBoundTenant)
	}
	name, err := names.NameOf(r.Context(), tenant.ID(bound))
	if err != nil {
		return "", &tenantLookupFailure{err: err}
	}
	if name == "" {
		return "", refuse("%s", goneBoundTenant)
	}
	if t.catalog != nil {
		found, present, err := t.catalog.Get(r.Context(), tenant.ID(bound))
		if err != nil {
			return "", &tenantLookupFailure{err: err}
		}
		if !present || found.Status == tenant.StatusDeleted {
			return "", refuse("%s", goneBoundTenant)
		}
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
