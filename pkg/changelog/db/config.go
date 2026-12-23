package db

import (
	"fmt"
	"time"

	"github.com/vislake/speed/pkg/config"
)

const (
	pollIntervalItem = "poll-interval"
	retireEveryItem  = "retire-every"
)

var configDefaults = moduleConfig{
	PollInterval: time.Second,
	RetireEvery:  time.Hour,
}

type moduleConfig struct {
	PollInterval time.Duration `config:"poll-interval"`
	RetireEvery  time.Duration `config:"retire-every"`
}

type construction struct {
	pollInterval time.Duration
	retireEvery  time.Duration
}

func (c moduleConfig) resolve() (construction, error) {
	switch {
	case c.PollInterval <= 0:
		return construction{}, fmt.Errorf("%s.%s is %s, and the poll behind Changed has to be a positive "+
			"duration", ConfigNamespace, pollIntervalItem, c.PollInterval)
	case c.RetireEvery <= 0:
		return construction{}, fmt.Errorf("%s.%s is %s, and the interval between retention sweeps has to "+
			"be a positive duration", ConfigNamespace, retireEveryItem, c.RetireEvery)
	}
	return construction{
		pollInterval: c.PollInterval,
		retireEvery:  c.RetireEvery,
	}, nil
}

func schema() config.Schema {
	item := func(description string) config.Item {
		return config.Item{Origins: config.OriginPrimary, Description: description}
	}
	return config.Schema{
		Namespace: ConfigNamespace,
		Mounts:    []config.Mount{{Value: &configDefaults}},
		Items: map[string]config.Item{
			pollIntervalItem: item("how often each replica reads the stream counters when no notification " +
				"arrives, written as a positive duration such as 1s"),
			retireEveryItem: item("how often each replica deletes entries past their stream's retention, " +
				"the first sweep running at the start stage, written as a positive duration such as 1h"),
		},
	}
}

func readSettings(reader config.Reader) (construction, error) {
	cfg := configDefaults
	if err := reader.Decode(ConfigNamespace, &cfg); err != nil {
		return construction{}, err
	}
	return cfg.resolve()
}
