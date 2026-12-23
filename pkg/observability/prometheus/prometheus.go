// Package prometheus serves the metrics the observability assembler records in
// the Prometheus text format on a configured route.
package prometheus

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode"

	"github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/http"
	"github.com/vislake/speed/pkg/observability"
)

// ModuleName is this module's name in the registry, and the namespace its
// input items are mounted under.
const ModuleName = "observability.prometheus"

const (
	endpointsItem = "endpoints"
	pathItem      = "path"
	defaultPath   = "/metrics"
)

// ErrInvalidPath reports a configured path that does not begin with "/" or
// contains ":", "*", "?" or whitespace.
var ErrInvalidPath = errors.New("observability.prometheus: invalid path")

func init() { core.ProcessRegistry.Register(Module()) }

// Config is what this module accepts from configuration.
type Config struct {
	// Endpoints names the endpoints the route is mounted on. Configuration must
	// give it and it must name at least one endpoint; duplicate names are
	// mounted once. An undeclared endpoint name fails startup with an error
	// wrapping http.ErrUnknownEndpoint.
	Endpoints []string `config:"endpoints"`
	// Path is the GET path the route is served on, "/metrics" when unset.
	Path string `config:"path"`
}

// Module is this module's descriptor, exported for the registries that do not
// inherit the process-level registrations.
func Module() core.Module {
	return core.Module{
		Name: ModuleName,
		Requires: []core.Requirement{
			{Token: (*http.Router)(nil)},
		},
		Provides: []core.Provision{
			{Token: (*observability.MetricReader)(nil)},
		},
		Resources: []any{schema()},
		Prepare:   prepare,
		New:       newProduct,
		Init:      initProduct,
	}
}

func schema() config.Schema {
	return config.Schema{
		Namespace: ModuleName,
		Mounts:    []config.Mount{{Value: &Config{Path: defaultPath}}},
		Items: map[string]config.Item{
			endpointsItem: {
				Origins:  config.OriginPrimary | config.OriginEnv,
				Required: true,
				Description: "the endpoints the Prometheus route is mounted on, by the names the " +
					"entry point's configuration gives them; it is required and must name at least one endpoint",
			},
			pathItem: {
				Origins: config.OriginPrimary | config.OriginEnv,
				Description: "the GET path the Prometheus route answers on; it must begin with \"/\" " +
					"and contain no \":\", \"*\", \"?\" or whitespace",
			},
		},
	}
}

func prepare(_ context.Context, reg *core.Registry) (core.Enablement, error) {
	cfg, err := read(reg)
	if err != nil {
		return core.Enablement{}, err
	}
	if err := cfg.validate(); err != nil {
		return core.Enablement{}, err
	}
	return core.Enablement{State: core.StateEnabled}, nil
}

func read(reg *core.Registry) (*Config, error) {
	reader, err := core.Resolve[config.Reader](reg)
	if err != nil {
		return nil, err
	}
	cfg := &Config{Path: defaultPath}
	if err := reader.Decode(ModuleName, cfg); err != nil {
		return nil, err
	}
	return cfg, nil
}

func (c *Config) validate() error {
	if len(c.Endpoints) == 0 {
		return fmt.Errorf("%w: %s.%s is required and must name at least one endpoint",
			config.ErrMissingRequired, ModuleName, endpointsItem)
	}
	if !strings.HasPrefix(c.Path, "/") {
		return fmt.Errorf("%w: %s.%s is %q; it must begin with \"/\"",
			ErrInvalidPath, ModuleName, pathItem, c.Path)
	}
	for _, r := range c.Path {
		if r == ':' || r == '*' || r == '?' || unicode.IsSpace(r) {
			return fmt.Errorf("%w: %s.%s is %q; it must not contain \":\", \"*\", \"?\" or "+
				"whitespace (found %q)", ErrInvalidPath, ModuleName, pathItem, c.Path, r)
		}
	}
	return nil
}
