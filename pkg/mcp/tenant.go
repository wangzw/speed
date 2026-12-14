package mcp

import (
	"errors"
	"fmt"
	"log/slog"
	"maps"
	nethttp "net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/mcp/manifest"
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

// filterServerTools removes the tools the offering cannot provide, replacing
// each server's tools with the kept ones and warning about each dropped group.
// Servers are visited in sorted-name order.
func filterServerTools(servers map[string]*server, logger *slog.Logger, offering manifest.Offering) {
	names := slices.Sorted(maps.Keys(servers))
	current := make([]manifest.Server, 0, len(names))
	originals := make(map[string]map[string]*tool, len(names))
	for _, name := range names {
		s := servers[name]
		byName := make(map[string]*tool, len(s.tools))
		tools := make([]manifest.Tool, len(s.tools))
		for i, t := range s.tools {
			tools[i] = manifestTool(t)
			if t.def != nil {
				byName[t.def.Name] = t
			}
		}
		originals[name] = byName
		current = append(current, manifest.Server{Name: name, Tools: tools})
	}
	kept, dropped := manifest.FilterForOffering(current, offering)
	for _, keptServer := range kept {
		s := servers[keptServer.Name]
		if s == nil {
			continue
		}
		byName := originals[keptServer.Name]
		var next []*tool
		for _, keptTool := range keptServer.Tools {
			if original := byName[keptTool.Definition.Name]; original != nil {
				next = append(next, original)
			}
		}
		s.tools = next
	}
	for _, group := range dropped {
		logger.Warn("mcp: tenanted tools are not offered", "tools", group.Tools,
			"reason", group.Reason)
	}
}

// manifestTool exposes a runtime tool's facts to the offering filter.
func manifestTool(t *tool) manifest.Tool {
	return manifest.Tool{
		Definition:       t.def,
		Module:           t.target.module,
		Endpoint:         t.target.endpoint,
		Method:           t.target.method,
		Path:             t.target.path,
		PathParams:       t.target.pathParams,
		Query:            t.target.query,
		Body:             t.target.body,
		SuccessMediaType: t.successMediaType,
		Stream:           t.target.stream,
		Tenanted:         t.tenanted,
	}
}

// pathReason adapts the addresser's path probe to an offering callback.
func pathReason(addresser tenant.Addresser) func(method, path string, pathParams []string) string {
	return func(method, path string, pathParams []string) string {
		return pathAddressingReason(addresser, method, path, pathParams)
	}
}

// pathAddressingReason reports why the addresser cannot write a tenant name
// into the replay of a tool without changing the path the operation names, or
// "" when it can. The probe fills the path template with a name and a
// placeholder and checks that Address leaves the path as it was: the header
// and subdomain extractions do, and the path extraction does only when its
// configured index is the tenant path segment.
func pathAddressingReason(addresser tenant.Addresser, method, template string,
	pathParams []string,
) string {
	const placeholder = "mcp-probe-value"
	name := "mcp-probe-tenant"
	segments := strings.Split(strings.Trim(template, "/"), "/")
	for slices.Contains(segments, name) || name == placeholder {
		name += "x"
	}
	path, escaped := template, template
	for _, param := range pathParams {
		value := placeholder
		if param == "tenant" {
			value = name
		}
		path = strings.ReplaceAll(path, "{"+param+"}", value)
		escaped = strings.ReplaceAll(escaped, "{"+param+"}", url.PathEscape(value))
	}
	var lastErr error
	for _, host := range probeHosts() {
		probe := &nethttp.Request{
			Method: method,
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
