package clock

import (
	"context"
	"errors"
	"fmt"

	"github.com/vislake/speed/pkg/core"
)

// ModuleName is this module's name in the registry.
const ModuleName = "clock"

func init() { core.ProcessRegistry.Register(Module()) }

// Module is this module's descriptor. It provides Clock exclusively and its
// New returns Real(); a host replaces the clock by supplying an instance for
// ModuleName.
func Module() core.Module {
	return core.Module{
		Name:     ModuleName,
		Provides: []core.Provision{{Token: (*Clock)(nil), Exclusive: true}},
		New: func(context.Context, *core.Registry) (any, error) {
			return Real(), nil
		},
	}
}

// Of returns the Clock capability resolved from reg. It returns Real() when
// the capability has no provider and panics on any other resolution error.
func Of(reg *core.Registry) Clock {
	c, err := core.Resolve[Clock](reg)
	if err == nil {
		return c
	}
	if errors.Is(err, core.ErrMissingProvider) {
		return Real()
	}
	panic(fmt.Sprintf("clock: resolving the clock capability failed: %v", err))
}
