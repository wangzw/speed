package memory_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"slices"
	"testing"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/log"
	"github.com/vislake/speed/pkg/observability"
	"github.com/vislake/speed/pkg/observability/memory"
	"github.com/vislake/speed/pkg/observability/otel"
)

type fixedConfig struct{}

func (fixedConfig) Decode(namespace string, target any) error {
	if namespace == otel.ModuleName {
		if cfg, ok := target.(*otel.Config); ok {
			cfg.ServiceName = "orders"
		}
	}
	return nil
}

type stubLogger struct{ lg *slog.Logger }

func (s stubLogger) Named(string) *slog.Logger { return s.lg }
func (s stubLogger) Redaction() log.Redaction  { return nil }

// TestTheRealAssemblyDeliversSpansAndMetricsToTheSuppliedInstance checks that
// the assembler delivers a span and a counter to the supplied memory backend and
// that the readings survive the stop.
func TestTheRealAssemblyDeliversSpansAndMetricsToTheSuppliedInstance(t *testing.T) {
	backend := memory.New()

	reg := core.New()
	reg.Register(config.Module())
	reg.Register(log.Module())
	reg.Supply(fixedConfig{}, config.ModuleName)
	reg.Supply(stubLogger{lg: slog.New(slog.NewTextHandler(io.Discard, nil))}, log.ModuleName)
	reg.Register(otel.Module())
	reg.Register(memory.Module())
	reg.Supply(backend, memory.ModuleName)

	const (
		spanName     = "memory-assembly-span"
		counterName  = "memory-assembly-counter"
		counterValue = 7
	)

	err := reg.Drive(context.Background(), core.Drive{
		Depth:        core.StageInit,
		Participants: []string{otel.ModuleName},
		Action: func(ctx context.Context, reg *core.Registry) error {
			tp, err := core.Resolve[observability.TracerProvider](reg)
			if err != nil {
				return err
			}
			mp, err := core.Resolve[observability.MeterProvider](reg)
			if err != nil {
				return err
			}
			_, span := tp.Tracer("memory-test").Start(ctx, spanName)
			span.End()
			counter, err := mp.Meter("memory-test").Int64Counter(counterName)
			if err != nil {
				return err
			}
			counter.Add(ctx, counterValue)
			return nil
		},
	})
	if err != nil {
		t.Fatalf("drive: %v", err)
	}
	if err := backend.Export(context.Background(), &metricdata.ResourceMetrics{}); !errors.Is(err, sdkmetric.ErrExporterShutdown) {
		t.Errorf("exporting to the supplied backend after the drive returned %v, want %v",
			err, sdkmetric.ErrExporterShutdown)
	}

	var names []string
	for _, span := range backend.Spans() {
		names = append(names, span.Name)
	}
	if !slices.Contains(names, spanName) {
		t.Errorf("the backend holds spans %v, want %q among them", names, spanName)
	}

	found := false
	for _, rm := range backend.Metrics() {
		for _, sm := range rm.ScopeMetrics {
			for _, m := range sm.Metrics {
				if m.Name != counterName {
					continue
				}
				sum, ok := m.Data.(metricdata.Sum[int64])
				if !ok {
					t.Errorf("metric %q has data %T, want metricdata.Sum[int64]", counterName, m.Data)
					continue
				}
				found = true
				if len(sum.DataPoints) != 1 {
					t.Errorf("metric %q has %d data points, want 1", counterName, len(sum.DataPoints))
					continue
				}
				if got := sum.DataPoints[0].Value; got != counterValue {
					t.Errorf("metric %q has value %d, want %d", counterName, got, counterValue)
				}
			}
		}
	}
	if !found {
		t.Error("the backend holds no metric export with the counter")
	}
}
