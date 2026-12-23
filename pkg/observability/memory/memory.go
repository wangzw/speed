// Package memory exports telemetry to an in-process store for tests to read
// from a real assembly. Stored data survives Shutdown.
package memory

import (
	"context"

	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/observability"
)

// ModuleName is this module's name in the registry.
const ModuleName = "observability.memory"

func init() { core.ProcessRegistry.Register(Module()) }

// Module is this module's descriptor, exported for the registries that do not
// inherit the process-level registrations.
func Module() core.Module {
	return core.Module{
		Name: ModuleName,
		Provides: []core.Provision{
			{Token: (*observability.SpanExporter)(nil)},
			{Token: (*observability.MetricExporter)(nil)},
		},
		Prepare: prepare,
		New:     newExporters,
		// No Close: the assembler releases every exporter it collected once both
		// providers have flushed.
	}
}

func prepare(_ context.Context, _ *core.Registry) (core.Enablement, error) {
	return core.Enablement{State: core.StateEnabled}, nil
}
