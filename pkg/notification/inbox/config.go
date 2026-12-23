package inbox

import (
	"fmt"
	"time"

	"github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/notification"
)

const (
	endpointsItem     = "endpoints"
	purgeAfterItem    = "purge-after"
	purgeIntervalItem = "purge-interval"

	endpointsKey     = ConfigNamespace + "." + endpointsItem
	purgeAfterKey    = ConfigNamespace + "." + purgeAfterItem
	purgeIntervalKey = ConfigNamespace + "." + purgeIntervalItem
)

// allEndpoints is the name that stands for every endpoint in an endpoint list.
// This module's list refuses it: mounting the inbox routes on every endpoint,
// the public ones included, would put them where no gateway guards them.
const allEndpoints = "*"

var configDefaults = moduleConfig{PurgeInterval: time.Hour}

type moduleConfig struct {
	// Endpoints names the listening endpoints the inbox routes are mounted on,
	// by the entry point's own names. The list is a set of concrete names: the
	// name that stands for every endpoint is not accepted.
	Endpoints     []string      `config:"endpoints"`
	PurgeAfter    time.Duration `config:"purge-after"`
	PurgeInterval time.Duration `config:"purge-interval"`
}

type resolved struct {
	endpoints     []string
	purgeAfter    time.Duration
	purgeInterval time.Duration
}

func (c moduleConfig) resolve() (resolved, error) {
	if c.PurgeAfter < 0 {
		return resolved{}, fmt.Errorf("%w: %s is %s, and the purge grace period cannot be negative",
			notification.ErrInvalidConfig, purgeAfterKey, c.PurgeAfter)
	}
	if c.PurgeInterval <= 0 {
		return resolved{}, fmt.Errorf("%w: %s is %s, and the interval between purge passes must be greater than zero",
			notification.ErrInvalidConfig, purgeIntervalKey, c.PurgeInterval)
	}
	return resolved{
		endpoints:     c.Endpoints,
		purgeAfter:    c.PurgeAfter,
		purgeInterval: c.PurgeInterval,
	}, nil
}

func validateEndpoints(endpoints []string) error {
	seen := make(map[string]struct{}, len(endpoints))
	for i, name := range endpoints {
		switch name {
		case "":
			return fmt.Errorf("%w: %s holds an empty name at position %d",
				notification.ErrInvalidConfig, endpointsKey, i)
		case allEndpoints:
			return fmt.Errorf("%w: %s holds %q at position %d. This module takes concrete endpoint names "+
				"only: mounting the routes on every endpoint would put them on the public ones, where no "+
				"gateway guards them", notification.ErrInvalidConfig, endpointsKey, allEndpoints, i)
		}
		// The list is a set. The entry point holds one endpoint per name, so a
		// name written twice would register every route on that endpoint twice,
		// which the route engine refuses as a conflict.
		if _, twice := seen[name]; twice {
			return fmt.Errorf("%w: %s names the endpoint %q twice, which would register every route on "+
				"it twice", notification.ErrInvalidConfig, endpointsKey, name)
		}
		seen[name] = struct{}{}
	}
	return nil
}

func schema() config.Schema {
	return config.Schema{
		Namespace: ConfigNamespace,
		Mounts:    []config.Mount{{Value: &configDefaults}},
		Items: map[string]config.Item{
			endpointsItem: {
				Origins: config.OriginPrimary,
				Description: "the listening endpoints the inbox routes are mounted on, by the names the " +
					"entry point's own configuration gives them; concrete names only, never *. It is " +
					"read only when the HTTP entry point is present, and then it is required",
			},
			purgeAfterItem: {
				Origins: config.OriginPrimary,
				Description: "how long a row is kept after it expires before the purge deletes it; zero turns " +
					"the purge off and leaves expired rows in the table",
			},
			purgeIntervalItem: {
				Origins: config.OriginPrimary,
				Description: "how often the background purge runs; it must be greater than zero even when the " +
					"purge is off",
			},
		},
	}
}

func readConfig(reader config.Reader) (resolved, error) {
	var cfg moduleConfig
	if err := reader.Decode(ConfigNamespace, &cfg); err != nil {
		return resolved{}, err
	}
	return cfg.resolve()
}
