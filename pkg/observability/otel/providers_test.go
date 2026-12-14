package otel

import (
	"context"
	"log/slog"
	"slices"
	"strconv"
	"sync"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/log"
	"github.com/vislake/speed/pkg/observability"
)

const batchProbeMetric = "batch.probe"

type batchRecorder struct {
	mu      sync.Mutex
	batches []int
}

func (*batchRecorder) Temporality(kind sdkmetric.InstrumentKind) metricdata.Temporality {
	return sdkmetric.DefaultTemporalitySelector(kind)
}

func (*batchRecorder) Aggregation(kind sdkmetric.InstrumentKind) sdkmetric.Aggregation {
	return sdkmetric.DefaultAggregationSelector(kind)
}

func (b *batchRecorder) Export(_ context.Context, rm *metricdata.ResourceMetrics) error {
	count := 0
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != batchProbeMetric {
				continue
			}
			if sum, ok := m.Data.(metricdata.Sum[int64]); ok {
				count += len(sum.DataPoints)
			}
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.batches = append(b.batches, count)
	return nil
}

func (*batchRecorder) ForceFlush(context.Context) error { return nil }
func (*batchRecorder) Shutdown(context.Context) error   { return nil }

func (b *batchRecorder) recorded() []int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]int(nil), b.batches...)
}

// TestTheMetricExportBatchLimitIsLeftToTheUpstream pins that the module does
// not override OTEL_METRIC_EXPORT_MAX_BATCH_SIZE.
func TestTheMetricExportBatchLimitIsLeftToTheUpstream(t *testing.T) {
	t.Setenv("OTEL_METRIC_EXPORT_MAX_BATCH_SIZE", "2")

	recorder := &batchRecorder{}
	reg := core.New()
	reg.Register(config.Module())
	reg.Register(log.Module())
	reg.Supply(jsonConfig(`{}`), config.ModuleName)
	reg.Supply(entryLogger{lg: slog.New(slog.DiscardHandler)}, log.ModuleName)
	reg.Register(Module())
	reg.Register(core.Module{
		Name: "test.metric-batch",
		Provides: []core.Provision{
			{Token: (*observability.SpanExporter)(nil)},
			{Token: (*observability.MetricExporter)(nil)},
		},
		Prepare: func(context.Context, *core.Registry) (core.Enablement, error) {
			return core.Enablement{State: core.StateEnabled}, nil
		},
		New: func(context.Context, *core.Registry) (any, error) {
			return &observability.Exporters{Span: &recordingSpanExporter{}, Metric: recorder}, nil
		},
	})

	err := reg.Drive(t.Context(), core.Drive{
		Depth:        core.StageInit,
		Participants: []string{ModuleName, "test.metric-batch"},
		Action: func(ctx context.Context, reg *core.Registry) error {
			mp, err := core.Resolve[observability.MeterProvider](reg)
			if err != nil {
				return err
			}
			counter, err := mp.Meter("test").Int64Counter(batchProbeMetric)
			if err != nil {
				return err
			}
			for i := range 5 {
				counter.Add(ctx, 1, metric.WithAttributes(attribute.String("series", strconv.Itoa(i))))
			}
			return nil
		},
	})
	if err != nil {
		t.Fatalf("drive: %v", err)
	}

	got := recorder.recorded()
	if want := []int{2, 2, 1}; !slices.Equal(got, want) {
		t.Errorf("with OTEL_METRIC_EXPORT_MAX_BATCH_SIZE=2 the exports carried %v data points, want %v: "+
			"the module overrode the upstream batch limit", got, want)
	}
}
