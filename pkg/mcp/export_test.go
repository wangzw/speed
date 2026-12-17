package mcp

import (
	"context"
	"time"

	"github.com/vislake/speed/pkg/core"
)

// ModuleWithGuardEvery returns Module with every server's guard interval set to d.
func ModuleWithGuardEvery(d time.Duration) core.Module {
	m := Module()
	newInstance := m.New
	m.New = func(ctx context.Context, reg *core.Registry) (any, error) {
		instance, err := newInstance(ctx, reg)
		if err != nil {
			return nil, err
		}
		if p, ok := instance.(*product); ok && p != nil {
			for _, s := range p.servers {
				s.guardEvery = d
			}
		}
		return instance, nil
	}
	return m
}
