// Package mcp mounts configured MCP servers on the entry point's endpoints and
// answers the MCP protocol over them.
package mcp

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	nethttp "net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/vislake/speed/pkg/authz"
	"github.com/vislake/speed/pkg/clock"
	"github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/http"
	"github.com/vislake/speed/pkg/log"
	"github.com/vislake/speed/pkg/mcp/events"
	"github.com/vislake/speed/pkg/mcp/manifest"
	"github.com/vislake/speed/pkg/tenant"
)

// ModuleName is this module's name in the registry, and the name a host writes
// to take this module into a command of its tree.
const ModuleName = "mcp"

func init() { core.ProcessRegistry.Register(Module()) }

// Module is this module's descriptor, exported for the registries that do not
// inherit the process-level registrations.
func Module() core.Module {
	return core.Module{
		Name: ModuleName,
		Requires: []core.Requirement{
			{Token: (*http.Router)(nil)},
			{Token: (*http.Dispatcher)(nil)},
			{Token: (*clock.Clock)(nil), Optional: true},
			{Token: (*tenant.Addresser)(nil), Optional: true},
			{Token: (*tenant.EndpointTenancy)(nil), Optional: true},
			{Token: (*tenant.NameResolver)(nil), Optional: true},
			{Token: (*tenant.Catalog)(nil), Optional: true},
			{Token: (*log.Logger)(nil), Optional: true},
		},
		Provides: []core.Provision{
			{Token: (*events.Registry)(nil), Exclusive: true},
		},
		Resources: []any{schema()},
		Prepare:   prepare,
		New:       newModule,
		Init:      initModule,
		Start:     startModule,
	}
}

// product is this module's state: the configured servers, the event type
// declarations and sources, and the logger its diagnostics go to.
type product struct {
	servers  map[string]*server
	logger   *slog.Logger
	registry eventRegistry
	clock    clock.Clock
}

func prepare(_ context.Context, reg *core.Registry) (core.Enablement, error) {
	cfg, err := readConfig(reg)
	if err != nil {
		return core.Enablement{}, err
	}
	servers, _, err := cfg.resolve()
	if err != nil {
		return core.Enablement{}, err
	}
	if len(servers) == 0 {
		return core.Enablement{
			State:  core.StateDisabled,
			Reason: "no MCP server is configured: " + configPath + "." + serversItem + " is empty",
		}, nil
	}
	return core.Enablement{State: core.StateEnabled}, nil
}

func newModule(_ context.Context, reg *core.Registry) (any, error) {
	c := clock.Of(reg)
	cfg, err := readConfig(reg)
	if err != nil {
		return nil, err
	}
	servers, _, err := cfg.resolve()
	if err != nil {
		return nil, err
	}
	logger, err := moduleLogger(reg)
	if err != nil {
		return nil, err
	}
	return &product{servers: servers, logger: logger, clock: c}, nil
}

func readConfig(reg *core.Registry) (moduleConfig, error) {
	reader, err := core.Resolve[config.Reader](reg)
	if err != nil {
		return moduleConfig{}, fmt.Errorf("mcp: the servers are read from configuration, and "+
			"no reader was handed to the registry before the assembly began: %w", err)
	}
	var cfg moduleConfig
	if err := reader.Decode(configPath, &cfg); err != nil {
		return moduleConfig{}, err
	}
	return cfg, nil
}

func moduleLogger(reg *core.Registry) (*slog.Logger, error) {
	delivered, err := core.Resolve[log.Logger](reg)
	if err != nil {
		if errors.Is(err, core.ErrMissingProvider) {
			return log.Default(), nil
		}
		return nil, fmt.Errorf("mcp: taking up the logger this module's diagnostics "+
			"write to: %w", err)
	}
	return delivered.Named(ModuleName), nil
}

func initModule(_ context.Context, reg *core.Registry, instance any) error {
	p, ok := instance.(*product)
	if !ok || p == nil {
		return nil
	}
	router, err := core.Resolve[http.Router](reg)
	if err != nil {
		return fmt.Errorf("mcp: taking up the entry point's router to mount the servers: %w", err)
	}
	dispatcher, dispatcherErr := core.Resolve[http.Dispatcher](reg)
	if dispatcherErr != nil {
		return fmt.Errorf("mcp: taking up the in-process dispatcher tool calls replay "+
			"through: %w", dispatcherErr)
	}
	if buildErr := buildTools(reg, p.servers); buildErr != nil {
		return buildErr
	}
	addresser, err := optionalAddresser(reg)
	if err != nil {
		return err
	}
	names, err := optionalNameResolver(reg)
	if err != nil {
		return err
	}
	if instructionErr := collectInstructions(reg, p.servers, p.logger); instructionErr != nil {
		return instructionErr
	}
	if eventErr := p.collectEventTypes(reg, router, dispatcher, addresser, names); eventErr != nil {
		return eventErr
	}
	gate, err := resolveGate(reg)
	if err != nil {
		return err
	}
	opened := make(map[string]bool, len(p.servers))
	for _, name := range slices.Sorted(maps.Keys(p.servers)) {
		s := p.servers[name]
		endpoint, err := router.Endpoint(s.endpoint)
		if err != nil {
			return fmt.Errorf("mcp: server %q names the endpoint %q, which this assembly does "+
				"not declare; the declared endpoints are %s: %w",
				name, s.endpoint, quotedList(router.Endpoints()), err)
		}
		if gate != nil && !opened[s.path] && gate.Covered(nethttp.MethodPost, s.path) {
			return fmt.Errorf("%w: mcp: server %q on endpoint %q mounts POST %s, and another "+
				"declaration already covers that method and path; registering it open would "+
				"drop that declaration. Change the server path",
				ErrInvalidConfig, name, s.endpoint, s.path)
		}
		endpoint.Route(nethttp.MethodPost, s.path, withRequestClock(p.clock, s.mount()))
		if gate != nil {
			gate.Open(nethttp.MethodPost, s.path)
			opened[s.path] = true
		}
	}
	return nil
}

func withRequestClock(c clock.Clock, next gin.HandlerFunc) gin.HandlerFunc {
	return func(gc *gin.Context) {
		gc.Request = gc.Request.WithContext(withClock(gc.Request.Context(), c))
		next(gc)
	}
}

func resolveGate(reg *core.Registry) (authz.Gate, error) {
	gate, err := core.Resolve[authz.Gate](reg)
	if err != nil {
		if errors.Is(err, core.ErrMissingProvider) {
			return nil, nil
		}
		return nil, fmt.Errorf("mcp: taking up the authorization gate to register the "+
			"servers' routes as open: %w", err)
	}
	return gate, nil
}

func startModule(_ context.Context, reg *core.Registry, instance any) error {
	p, ok := instance.(*product)
	if !ok || p == nil {
		return nil
	}
	p.registry.stopRegistration()
	addresser, reason, err := tenantedTools(reg)
	if err != nil {
		return err
	}
	if err := matchEventSources(p); err != nil {
		return err
	}
	attachServerEvents(p)
	offering := manifest.Offering{TenantedReason: reason}
	if reason == "" && addresser != nil {
		offering.PathReason = pathReason(addresser)
	}
	filterServerEvents(p.servers, p.logger, offering)
	filterServerTools(p.servers, p.logger, offering)
	for _, name := range slices.Sorted(maps.Keys(p.servers)) {
		s := p.servers[name]
		names := make([]string, len(s.tools))
		for i, t := range s.tools {
			names[i] = t.def.Name
		}
		eventNames := make([]string, len(s.events))
		for i, ev := range s.events {
			eventNames[i] = ev.declared.Name
		}
		p.logger.Info("mcp: a server is mounted",
			"server", name, "endpoint", s.endpoint, "path", s.path, "tools", names,
			"events", eventNames)
		if len(s.tools) == 0 && len(s.events) == 0 {
			p.logger.Warn("mcp: a server is mounted without tools", "server", name,
				"endpoint", s.endpoint, "path", s.path)
		}
	}
	return nil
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
