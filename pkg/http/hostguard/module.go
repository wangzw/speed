package hostguard

import (
	"context"
	"fmt"

	"github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/core"
	speedhttp "github.com/vislake/speed/pkg/http"
)

func init() { core.ProcessRegistry.Register(Module()) }

// Module returns the descriptor a host registers. It delivers no capability and requires
// none.
func Module() core.Module {
	return core.Module{
		Name:      ModuleName,
		Resources: []any{schema()},

		Prepare: func(_ context.Context, reg *core.Registry) (core.Enablement, error) {
			cfg, err := configOf(reg)
			if err != nil {
				return core.Enablement{}, err
			}
			if err := cfg.validate(); err != nil {
				return core.Enablement{}, err
			}
			return core.Enablement{State: core.StateEnabled}, nil
		},

		New: func(_ context.Context, reg *core.Registry) (any, error) {
			cfg, err := configOf(reg)
			if err != nil {
				return nil, err
			}
			layers, err := cfg.build()
			if err != nil {
				return nil, err
			}
			return &bridge{layers: layers}, nil
		},

		Init: func(_ context.Context, reg *core.Registry, instance any) error {
			b, ok := instance.(*bridge)
			if !ok {
				return nil
			}
			return b.wire(reg)
		},
	}
}

func configOf(reg *core.Registry) (Config, error) {
	reader, err := core.Resolve[config.Reader](reg)
	if err != nil {
		return Config{}, fmt.Errorf("%s: taking up the configuration reader: %w", ModuleName, err)
	}
	cfg, err := readConfig(reader)
	if err != nil {
		return Config{}, fmt.Errorf("%s: reading the configuration: %w", ModuleName, err)
	}
	return cfg, nil
}

type bridge struct {
	layers []endpointLayer
}

func (b *bridge) wire(reg *core.Registry) error {
	router, err := core.Resolve[speedhttp.Router](reg)
	if err != nil {
		return fmt.Errorf("%s: taking up the entry point: %w", ModuleName, err)
	}
	for _, l := range b.layers {
		endpoint, err := router.Endpoint(l.name)
		if err != nil {
			return fmt.Errorf("%s: endpoint %q: %w", ModuleName, l.name, err)
		}
		endpoint.Use(speedhttp.Middleware{
			Name:    ModuleName,
			Stage:   speedhttp.StageGuard,
			Order:   speedhttp.OrderOutermost + 1,
			Handler: l.handler,
		})
	}
	return nil
}
