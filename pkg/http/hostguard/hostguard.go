// Package hostguard carries the inbound host and Origin guard: it registers one layer
// per configured endpoint, allows requests whose Host matches that endpoint's list, and
// refuses requests that carry an Origin header where the endpoint rejects them.
package hostguard

import (
	"fmt"
	"maps"
	"os"
	"slices"

	"github.com/gin-gonic/gin"

	"github.com/vislake/speed/pkg/config"
)

// ModuleName is this module's name in the registry, the name a host writes to take it
// into a command, and the name its layer appears under on the assembled chain.
const ModuleName = "http.hostguard"

// ConfigNamespace is where this module's input items are mounted, and the complete path
// Decode is given.
const ConfigNamespace = ModuleName

const (
	endpointsKey  = "endpoints"
	endpointsPath = ConfigNamespace + "." + endpointsKey
)

// Config is the set of input items this module accepts: one guard policy per listening
// endpoint, keyed by the endpoint name the entry point's configuration gives it.
type Config struct {
	// Endpoints holds one policy per listening endpoint, keyed by the
	// endpoint's name.
	Endpoints map[string]Policy `config:"endpoints"`
}

// Policy is one endpoint's guard policy: the hosts a request may name and whether the
// endpoint refuses requests that carry an Origin header.
type Policy struct {
	// AllowHosts lists the hosts a request's Host may name: hostnames, IP literals,
	// or the reserved entries any-ip and local-hostname. Empty skips the host check.
	AllowHosts []string `config:"allow-hosts"`
	// RejectOrigin refuses every request that carries an Origin header, whatever
	// its value.
	RejectOrigin bool `config:"reject-origin"`

	// Unknown collects the keys of the entry that name none of the fields above.
	Unknown map[string]any `config:",remain"`
}

func schema() config.Schema {
	return config.Schema{
		Namespace: ConfigNamespace,
		Mounts:    []config.Mount{{Value: &Config{}}},
		Items: map[string]config.Item{
			endpointsKey: {
				Origins: config.OriginPrimary,
				Description: "the listening endpoints the guard layer protects, each keyed by the " +
					"name the entry point's configuration gives it and carrying that endpoint's " +
					"guard policy; at least one is required",
			},
		},
	}
}

func readConfig(reader config.Reader) (Config, error) {
	var cfg Config
	if err := reader.Decode(ConfigNamespace, &cfg); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

type endpointLayer struct {
	name    string
	handler gin.HandlerFunc
}

type compiledEndpoint struct {
	name    string
	matcher policyMatcher
}

type hostnameLookup func() (string, error)

func cachedHostname(lookup hostnameLookup) hostnameLookup {
	var (
		resolved bool
		name     string
		err      error
	)
	return func() (string, error) {
		if !resolved {
			name, err = lookup()
			resolved = true
		}
		return name, err
	}
}

func (c Config) validate() error {
	return c.validateWithHostname(os.Hostname)
}

func (c Config) validateWithHostname(lookup hostnameLookup) error {
	_, err := c.compile(lookup)
	return err
}

func (c Config) build() ([]endpointLayer, error) {
	return c.buildWithHostname(os.Hostname)
}

func (c Config) buildWithHostname(lookup hostnameLookup) ([]endpointLayer, error) {
	compiled, err := c.compile(lookup)
	if err != nil {
		return nil, err
	}
	layers := make([]endpointLayer, 0, len(compiled))
	for _, e := range compiled {
		layers = append(layers, endpointLayer{name: e.name, handler: newLayer(e.matcher)})
	}
	return layers, nil
}

func (c Config) compile(lookup hostnameLookup) ([]compiledEndpoint, error) {
	if len(c.Endpoints) == 0 {
		return nil, fmt.Errorf("%s: no listening endpoint is guarded: %s is empty. List the endpoints "+
			"the guard layer is registered on, each keyed by the name the entry point's configuration "+
			"gives it: %w", ModuleName, endpointsPath, config.ErrMissingRequired)
	}
	names := slices.Sorted(maps.Keys(c.Endpoints))
	hostname := cachedHostname(lookup)
	out := make([]compiledEndpoint, 0, len(names))
	for _, name := range names {
		matcher, err := compilePolicy(c.Endpoints[name], hostname)
		if err != nil {
			return nil, fmt.Errorf("%s: endpoint %q: %w", ModuleName, name, err)
		}
		out = append(out, compiledEndpoint{name: name, matcher: matcher})
	}
	return out, nil
}
