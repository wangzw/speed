package mcp

import (
	"errors"
	"fmt"
	"log/slog"
	nethttp "net/http"
	"net/url"
	"slices"
	"strings"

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

// tenantedTools reports the addresser that writes a tenant name together with
// why the tenant-addressed tools have to be dropped, or the empty string when
// the assembly can write and resolve a tenant name.
func tenantedTools(reg *core.Registry) (tenant.Addresser, string, error) {
	addresser, err := core.Resolve[tenant.Addresser](reg)
	if err != nil {
		if errors.Is(err, core.ErrMissingProvider) {
			return nil, "no tenant addresser is assembled", nil
		}
		return nil, "", fmt.Errorf("mcp: taking up the tenant addresser for the tenant-addressed "+
			"tools: %w", err)
	}
	if !addresser.Addressable() {
		return addresser, "the tenant addresser cannot write", nil
	}
	if _, err := core.Resolve[tenant.NameResolver](reg); err != nil {
		if errors.Is(err, core.ErrMissingProvider) {
			return addresser, "no tenant name resolver is assembled", nil
		}
		return nil, "", fmt.Errorf("mcp: taking up the tenant name resolver for the tenant-addressed "+
			"tools: %w", err)
	}
	return addresser, "", nil
}

// dropTenantedTools removes the tenant-addressed tools from every server and
// writes one warning naming them, sorted.
func dropTenantedTools(servers map[string]*server, logger *slog.Logger, reason string) {
	dropped := dropTools(servers, func(t *tool) (string, bool) {
		if t.tenanted {
			return reason, true
		}
		return "", false
	})
	if len(dropped) == 0 {
		return
	}
	slices.Sort(dropped)
	logger.Warn("mcp: tenanted tools are not offered", "tools", dropped, "reason", reason)
}

// dropPathUnaddressableTenantedTools removes every tenant-addressed tool whose
// replay path the addresser cannot carry the tenant name in. With the path
// extraction, a tool whose path names no tenant segment would have another
// segment rewritten, so it is not offered.
func dropPathUnaddressableTenantedTools(servers map[string]*server, logger *slog.Logger,
	addresser tenant.Addresser,
) {
	reasons := make(map[string][]string)
	dropTools(servers, func(t *tool) (string, bool) {
		if !t.tenanted || addresser == nil {
			return "", false
		}
		reason := pathAddressingReason(addresser, t)
		if reason == "" {
			return "", false
		}
		reasons[reason] = append(reasons[reason], t.def.Name)
		return reason, true
	})
	grouped := make([]string, 0, len(reasons))
	for reason := range reasons {
		grouped = append(grouped, reason)
	}
	slices.Sort(grouped)
	for _, reason := range grouped {
		names := reasons[reason]
		slices.Sort(names)
		logger.Warn("mcp: tenanted tools are not offered", "tools", names, "reason", reason)
	}
}

// dropTools removes the tools for which drop answers true and returns their
// names.
func dropTools(servers map[string]*server, drop func(*tool) (string, bool)) []string {
	var dropped []string
	for _, s := range servers {
		var kept []*tool
		for _, t := range s.tools {
			if _, remove := drop(t); remove {
				dropped = append(dropped, t.def.Name)
				continue
			}
			kept = append(kept, t)
		}
		s.tools = kept
	}
	return dropped
}

// pathAddressingReason reports why the addresser cannot write a tenant name
// into the replay of t without changing the path the operation names, or ""
// when it can. The probe fills the path template with a name and a placeholder
// and checks that Address leaves the path as it was: the header and subdomain
// extractions do, and the path extraction does only when its configured index
// is the tenant path segment.
func pathAddressingReason(addresser tenant.Addresser, t *tool) string {
	const placeholder = "mcp-probe-value"
	name := "mcp-probe-tenant"
	segments := strings.Split(strings.Trim(t.target.path, "/"), "/")
	for slices.Contains(segments, name) || name == placeholder {
		name += "x"
	}
	path, escaped := t.target.path, t.target.path
	for _, param := range t.target.pathParams {
		value := placeholder
		if t.tenanted && param == "tenant" {
			value = name
		}
		path = strings.ReplaceAll(path, "{"+param+"}", value)
		escaped = strings.ReplaceAll(escaped, "{"+param+"}", url.PathEscape(value))
	}
	var lastErr error
	for _, host := range probeHosts() {
		probe := &nethttp.Request{
			Method: t.target.method,
			URL:    &url.URL{Path: path, RawPath: escaped},
			Header: make(nethttp.Header),
			Host:   host,
		}
		if err := addresser.Address(probe, name); err != nil {
			lastErr = err
			continue
		}
		if probe.URL.Path != path {
			return "the tenant addresser changes the path of a tenant-addressed tool that " +
				"carries no tenant path segment"
		}
		return ""
	}
	return fmt.Sprintf("the tenant addresser cannot write a tenant name into the tool's path: %v",
		lastErr)
}

// probeHosts returns hosts with increasing label counts, so a subdomain
// extraction configured for a deeper label finds one it can write.
func probeHosts() []string {
	hosts := make([]string, 0, 8)
	for _, labels := range []int{1, 2, 3, 4, 8, 16, 32, 64} {
		parts := make([]string, labels)
		for i := range parts {
			if i == 0 {
				parts[i] = "mcp-probe-tenant"
			} else {
				parts[i] = "probe"
			}
		}
		hosts = append(hosts, strings.Join(parts, "."))
	}
	return hosts
}
