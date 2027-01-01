package delivery

import (
	"context"
	"errors"
	"testing"

	"go.opentelemetry.io/otel/metric/noop"

	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/event/memory"
	"github.com/vislake/speed/pkg/log"
	"github.com/vislake/speed/pkg/observability"
	"github.com/vislake/speed/pkg/settings"
)

// TestSettingsSchemaBuildsTheKeyTable assembles the settings module with this
// package's module, so the key table the settings module builds at startup
// probes the five declared domains against their predicates.
func TestSettingsSchemaBuildsTheKeyTable(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		extra := []core.Module{
			log.Module(),
			memory.Module(),
			moduleStandIn("stand-in.meter", noop.NewMeterProvider(), (*observability.MeterProvider)(nil)),
			settings.Module(),
		}
		err := driveModule(t, e, moduleAssembly{extra: extra}, func(_ context.Context, reg *core.Registry) error {
			store, err := core.Resolve[settings.Store](reg)
			if err != nil {
				return err
			}
			declared := 0
			for _, item := range store.Declared() {
				if item.Key == convergeIntervalPath {
					declared++
				}
			}
			if declared != 1 {
				t.Errorf("the settings store declares %s %d times, want once", convergeIntervalPath, declared)
			}
			return nil
		})
		if errors.Is(err, settings.ErrInvalidDeclaration) {
			t.Fatalf("building the key table: %v", err)
		}
		if err != nil {
			t.Fatalf("assembling the settings module with the delivery module: %v", err)
		}
	})
}
