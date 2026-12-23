package memory_test

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/observability"
	"github.com/vislake/speed/pkg/observability/memory"
)

func metricExport(name string, value int64) *metricdata.ResourceMetrics {
	return &metricdata.ResourceMetrics{ScopeMetrics: []metricdata.ScopeMetrics{{
		Metrics: []metricdata.Metrics{{
			Name: name,
			Data: metricdata.Sum[int64]{DataPoints: []metricdata.DataPoint[int64]{{Value: value}}},
		}},
	}}}
}

func sumValue(t *testing.T, rm metricdata.ResourceMetrics, name string) int64 {
	t.Helper()
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != name {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("metric %q has data %T, want metricdata.Sum[int64]", name, m.Data)
			}
			if len(sum.DataPoints) != 1 {
				t.Fatalf("metric %q has %d data points, want 1", name, len(sum.DataPoints))
			}
			return sum.DataPoints[0].Value
		}
	}
	t.Fatalf("metric %q not found", name)
	return 0
}

func sampleSumPoints() []metricdata.DataPoint[int64] {
	return []metricdata.DataPoint[int64]{{
		Value: 7,
		Exemplars: []metricdata.Exemplar[int64]{{
			FilteredAttributes: []attribute.KeyValue{attribute.Int("k", 1)},
			Time:               time.Unix(1, 0),
			Value:              7,
			SpanID:             []byte{1, 2},
			TraceID:            []byte{3, 4},
		}},
	}}
}

func sampleHistogramPoints() []metricdata.HistogramDataPoint[float64] {
	return []metricdata.HistogramDataPoint[float64]{{
		Count:        2,
		Bounds:       []float64{1, 5},
		BucketCounts: []uint64{1, 1, 0},
		Min:          metricdata.NewExtrema(1.5),
		Max:          metricdata.NewExtrema(4.5),
		Sum:          7,
		Exemplars: []metricdata.Exemplar[float64]{{
			FilteredAttributes: []attribute.KeyValue{attribute.String("h", "ex")},
			Time:               time.Unix(2, 0),
			Value:              2.5,
			SpanID:             []byte{5, 6},
			TraceID:            []byte{7, 8},
		}},
	}}
}

func sampleExponentialPoints() []metricdata.ExponentialHistogramDataPoint[int64] {
	return []metricdata.ExponentialHistogramDataPoint[int64]{{
		Count:          3,
		Min:            metricdata.NewExtrema[int64](1),
		Max:            metricdata.NewExtrema[int64](9),
		Sum:            12,
		Scale:          1,
		ZeroCount:      1,
		PositiveBucket: metricdata.ExponentialBucket{Offset: 1, Counts: []uint64{1, 2}},
		NegativeBucket: metricdata.ExponentialBucket{Offset: -1, Counts: []uint64{3, 4}},
		ZeroThreshold:  0.5,
		Exemplars: []metricdata.Exemplar[int64]{{
			FilteredAttributes: []attribute.KeyValue{attribute.Int("e", 2)},
			Time:               time.Unix(3, 0),
			Value:              9,
			SpanID:             []byte{9, 10},
			TraceID:            []byte{11, 12},
		}},
	}}
}

func sampleSummaryPoints() []metricdata.SummaryDataPoint {
	return []metricdata.SummaryDataPoint{{
		Count:          2,
		Sum:            3,
		QuantileValues: []metricdata.QuantileValue{{Quantile: 0.5, Value: 1.5}},
	}}
}

func sampleGaugePoints() []metricdata.DataPoint[float64] {
	return []metricdata.DataPoint[float64]{{
		Value: 1.25,
		Exemplars: []metricdata.Exemplar[float64]{{
			Time:    time.Unix(4, 0),
			Value:   1.25,
			SpanID:  []byte{13, 14},
			TraceID: []byte{15, 16},
		}},
	}}
}

func sampleSumFloatPoints() []metricdata.DataPoint[float64] {
	return []metricdata.DataPoint[float64]{{
		Value: 2.5,
		Exemplars: []metricdata.Exemplar[float64]{{
			FilteredAttributes: []attribute.KeyValue{attribute.String("sf", "ex")},
			Time:               time.Unix(5, 0),
			Value:              2.5,
			SpanID:             []byte{17, 18},
			TraceID:            []byte{19, 20},
		}},
	}}
}

func sampleGaugeIntPoints() []metricdata.DataPoint[int64] {
	return []metricdata.DataPoint[int64]{{
		Value: 11,
		Exemplars: []metricdata.Exemplar[int64]{{
			FilteredAttributes: []attribute.KeyValue{attribute.String("gi", "ex")},
			Time:               time.Unix(6, 0),
			Value:              11,
			SpanID:             []byte{21, 22},
			TraceID:            []byte{23, 24},
		}},
	}}
}

func sampleHistogramIntPoints() []metricdata.HistogramDataPoint[int64] {
	return []metricdata.HistogramDataPoint[int64]{{
		Count:        4,
		Bounds:       []float64{2, 6},
		BucketCounts: []uint64{2, 1, 1},
		Min:          metricdata.NewExtrema[int64](1),
		Max:          metricdata.NewExtrema[int64](5),
		Sum:          11,
		Exemplars: []metricdata.Exemplar[int64]{{
			FilteredAttributes: []attribute.KeyValue{attribute.String("hi", "ex")},
			Time:               time.Unix(7, 0),
			Value:              5,
			SpanID:             []byte{25, 26},
			TraceID:            []byte{27, 28},
		}},
	}}
}

func sampleExponentialFloatPoints() []metricdata.ExponentialHistogramDataPoint[float64] {
	return []metricdata.ExponentialHistogramDataPoint[float64]{{
		Count:          2,
		Min:            metricdata.NewExtrema(0.5),
		Max:            metricdata.NewExtrema(3.5),
		Sum:            4,
		Scale:          2,
		PositiveBucket: metricdata.ExponentialBucket{Offset: 2, Counts: []uint64{1, 1}},
		NegativeBucket: metricdata.ExponentialBucket{Offset: -2, Counts: []uint64{0, 1}},
		ZeroThreshold:  0.25,
		Exemplars: []metricdata.Exemplar[float64]{{
			FilteredAttributes: []attribute.KeyValue{attribute.String("ef", "ex")},
			Time:               time.Unix(8, 0),
			Value:              3.5,
			SpanID:             []byte{29, 30},
			TraceID:            []byte{31, 32},
		}},
	}}
}

// TestTheModuleDeliversBothExportersFromOneProduct checks the descriptor and
// that one instance provides both exporter capabilities non-exclusively with
// no configuration reader present.
func TestTheModuleDeliversBothExportersFromOneProduct(t *testing.T) {
	mod := memory.Module()
	if mod.Name != memory.ModuleName {
		t.Errorf("module name = %q, want %q", mod.Name, memory.ModuleName)
	}
	if len(mod.Requires) != 0 {
		t.Errorf("module requires %d capability(ies), want none", len(mod.Requires))
	}
	if len(mod.Resources) != 0 {
		t.Errorf("module declares %d resource(s), want none", len(mod.Resources))
	}
	if len(mod.Provides) != 2 {
		t.Fatalf("module provides %d capability(ies), want 2", len(mod.Provides))
	}
	var span, metric bool
	for _, p := range mod.Provides {
		if p.Exclusive {
			t.Errorf("capability %T is exclusive, want non-exclusive", p.Token)
		}
		switch p.Token {
		case (*observability.SpanExporter)(nil):
			span = true
		case (*observability.MetricExporter)(nil):
			metric = true
		default:
			t.Errorf("unexpected capability %T", p.Token)
		}
	}
	if !span || !metric {
		t.Fatalf("module provides span=%t metric=%t, want both", span, metric)
	}

	reg := core.New()
	reg.Register(memory.Module())
	err := reg.Drive(context.Background(), core.Drive{
		Depth:        core.StageInit,
		Participants: []string{memory.ModuleName},
		Action: func(_ context.Context, reg *core.Registry) error {
			got, ok := reg.Enablement(memory.ModuleName)
			if !ok || got.State != core.StateEnabled {
				t.Fatalf("%s is %v, want enabled", memory.ModuleName, got.State)
			}
			spanExporter, err := core.Resolve[observability.SpanExporter](reg)
			if err != nil {
				t.Fatalf("resolving the span exporter: %v", err)
			}
			metricExporter, err := core.Resolve[observability.MetricExporter](reg)
			if err != nil {
				t.Fatalf("resolving the metric exporter: %v", err)
			}
			spanProduct, ok := spanExporter.(*memory.Exporters)
			if !ok {
				t.Fatalf("the span exporter is %T, want *memory.Exporters", spanExporter)
			}
			metricProduct, ok := metricExporter.(*memory.Exporters)
			if !ok {
				t.Fatalf("the metric exporter is %T, want *memory.Exporters", metricExporter)
			}
			if spanProduct != metricProduct {
				t.Error("the two capabilities came from different products")
			}
			if len(spanProduct.Spans()) != 0 || len(spanProduct.Metrics()) != 0 {
				t.Errorf("a fresh product holds %d span(s) and %d metric export(s), want none",
					len(spanProduct.Spans()), len(spanProduct.Metrics()))
			}
			return nil
		},
	})
	if err != nil {
		t.Fatalf("drive: %v", err)
	}
}

// TestMetricExportsAreDeepCopied checks that overwriting the ResourceMetrics
// passed to Export leaves the stored copy unchanged for every aggregation type.
func TestMetricExportsAreDeepCopied(t *testing.T) {
	e := memory.New()

	sumPoints := sampleSumPoints()
	histogramPoints := sampleHistogramPoints()
	exponentialPoints := sampleExponentialPoints()
	summaryPoints := sampleSummaryPoints()
	gaugePoints := sampleGaugePoints()
	sumFloatPoints := sampleSumFloatPoints()
	gaugeIntPoints := sampleGaugeIntPoints()
	histogramIntPoints := sampleHistogramIntPoints()
	exponentialFloatPoints := sampleExponentialFloatPoints()
	rm := &metricdata.ResourceMetrics{ScopeMetrics: []metricdata.ScopeMetrics{{
		Metrics: []metricdata.Metrics{
			{
				Name:        "sum",
				Description: "sum description",
				Unit:        "1",
				Data: metricdata.Sum[int64]{
					DataPoints:  sumPoints,
					Temporality: metricdata.CumulativeTemporality,
					IsMonotonic: true,
				},
			},
			{
				Name: "histogram",
				Data: metricdata.Histogram[float64]{
					DataPoints:  histogramPoints,
					Temporality: metricdata.CumulativeTemporality,
				},
			},
			{
				Name: "exponential",
				Data: metricdata.ExponentialHistogram[int64]{
					DataPoints:  exponentialPoints,
					Temporality: metricdata.CumulativeTemporality,
				},
			},
			{Name: "summary", Data: metricdata.Summary{DataPoints: summaryPoints}},
			{Name: "gauge", Data: metricdata.Gauge[float64]{DataPoints: gaugePoints}},
			{
				Name: "sum_float",
				Data: metricdata.Sum[float64]{
					DataPoints:  sumFloatPoints,
					Temporality: metricdata.CumulativeTemporality,
					IsMonotonic: true,
				},
			},
			{Name: "gauge_int", Data: metricdata.Gauge[int64]{DataPoints: gaugeIntPoints}},
			{
				Name: "histogram_int",
				Data: metricdata.Histogram[int64]{
					DataPoints:  histogramIntPoints,
					Temporality: metricdata.CumulativeTemporality,
				},
			},
			{
				Name: "exponential_float",
				Data: metricdata.ExponentialHistogram[float64]{
					DataPoints:  exponentialFloatPoints,
					Temporality: metricdata.CumulativeTemporality,
				},
			},
		},
	}}}
	if err := e.Export(context.Background(), rm); err != nil {
		t.Fatalf("export: %v", err)
	}

	sumPoints[0].Value = 99
	sumPoints[0].Exemplars[0].Value = 99
	sumPoints[0].Exemplars[0].FilteredAttributes[0] = attribute.Int("k", 99)
	sumPoints[0].Exemplars[0].SpanID[0] = 99
	sumPoints[0].Exemplars[0].TraceID[0] = 99

	histogramPoints[0].Count = 99
	histogramPoints[0].Sum = 99
	histogramPoints[0].Bounds[0] = 99
	histogramPoints[0].BucketCounts[0] = 99
	histogramPoints[0].Exemplars[0].Value = 99
	histogramPoints[0].Exemplars[0].SpanID[0] = 99

	exponentialPoints[0].Count = 99
	exponentialPoints[0].Sum = 99
	exponentialPoints[0].PositiveBucket.Counts[0] = 99
	exponentialPoints[0].NegativeBucket.Counts[0] = 99
	exponentialPoints[0].Exemplars[0].TraceID[0] = 99

	summaryPoints[0].Count = 99
	summaryPoints[0].Sum = 99
	summaryPoints[0].QuantileValues[0].Value = 99

	gaugePoints[0].Value = 99
	gaugePoints[0].Exemplars[0].Value = 99
	gaugePoints[0].Exemplars[0].TraceID[0] = 99

	sumFloatPoints[0].Value = 99
	sumFloatPoints[0].Exemplars[0].Value = 99
	sumFloatPoints[0].Exemplars[0].FilteredAttributes[0] = attribute.String("sf", "changed")
	sumFloatPoints[0].Exemplars[0].SpanID[0] = 99
	sumFloatPoints[0].Exemplars[0].TraceID[0] = 99

	gaugeIntPoints[0].Value = 99
	gaugeIntPoints[0].Exemplars[0].Value = 99
	gaugeIntPoints[0].Exemplars[0].FilteredAttributes[0] = attribute.String("gi", "changed")
	gaugeIntPoints[0].Exemplars[0].SpanID[0] = 99
	gaugeIntPoints[0].Exemplars[0].TraceID[0] = 99

	histogramIntPoints[0].Count = 99
	histogramIntPoints[0].Sum = 99
	histogramIntPoints[0].Bounds[0] = 99
	histogramIntPoints[0].BucketCounts[0] = 99
	histogramIntPoints[0].Exemplars[0].Value = 99
	histogramIntPoints[0].Exemplars[0].FilteredAttributes[0] = attribute.String("hi", "changed")
	histogramIntPoints[0].Exemplars[0].SpanID[0] = 99
	histogramIntPoints[0].Exemplars[0].TraceID[0] = 99

	exponentialFloatPoints[0].Count = 99
	exponentialFloatPoints[0].Sum = 99
	exponentialFloatPoints[0].PositiveBucket.Counts[0] = 99
	exponentialFloatPoints[0].NegativeBucket.Counts[0] = 99
	exponentialFloatPoints[0].Exemplars[0].Value = 99
	exponentialFloatPoints[0].Exemplars[0].FilteredAttributes[0] = attribute.String("ef", "changed")
	exponentialFloatPoints[0].Exemplars[0].SpanID[0] = 99
	exponentialFloatPoints[0].Exemplars[0].TraceID[0] = 99

	rm.ScopeMetrics[0].Metrics[0].Name = "changed"
	rm.ScopeMetrics[0].Metrics[0].Description = "changed"
	rm.ScopeMetrics[0].Metrics[0].Unit = "changed"

	got := e.Metrics()
	if len(got) != 1 {
		t.Fatalf("stored %d metric export(s), want 1", len(got))
	}
	if len(got[0].ScopeMetrics) != 1 {
		t.Fatalf("stored %d scope(s), want 1", len(got[0].ScopeMetrics))
	}
	byName := make(map[string]metricdata.Metrics, len(got[0].ScopeMetrics[0].Metrics))
	for _, m := range got[0].ScopeMetrics[0].Metrics {
		byName[m.Name] = m
	}
	want := map[string]metricdata.Aggregation{
		"sum": metricdata.Sum[int64]{
			DataPoints:  sampleSumPoints(),
			Temporality: metricdata.CumulativeTemporality,
			IsMonotonic: true,
		},
		"histogram": metricdata.Histogram[float64]{
			DataPoints:  sampleHistogramPoints(),
			Temporality: metricdata.CumulativeTemporality,
		},
		"exponential": metricdata.ExponentialHistogram[int64]{
			DataPoints:  sampleExponentialPoints(),
			Temporality: metricdata.CumulativeTemporality,
		},
		"summary": metricdata.Summary{DataPoints: sampleSummaryPoints()},
		"gauge":   metricdata.Gauge[float64]{DataPoints: sampleGaugePoints()},
		"sum_float": metricdata.Sum[float64]{
			DataPoints:  sampleSumFloatPoints(),
			Temporality: metricdata.CumulativeTemporality,
			IsMonotonic: true,
		},
		"gauge_int": metricdata.Gauge[int64]{DataPoints: sampleGaugeIntPoints()},
		"histogram_int": metricdata.Histogram[int64]{
			DataPoints:  sampleHistogramIntPoints(),
			Temporality: metricdata.CumulativeTemporality,
		},
		"exponential_float": metricdata.ExponentialHistogram[float64]{
			DataPoints:  sampleExponentialFloatPoints(),
			Temporality: metricdata.CumulativeTemporality,
		},
	}
	for name, wantData := range want {
		m, ok := byName[name]
		if !ok {
			t.Errorf("stored metrics do not include %q (got %d metrics)", name, len(byName))
			continue
		}
		if !reflect.DeepEqual(m.Data, wantData) {
			t.Errorf("stored %s = %#v, want %#v", name, m.Data, wantData)
		}
	}
	if sumMetric, ok := byName["sum"]; ok {
		if sumMetric.Description != "sum description" || sumMetric.Unit != "1" {
			t.Errorf("stored sum metadata = (%q, %q), want (%q, %q)",
				sumMetric.Description, sumMetric.Unit, "sum description", "1")
		}
	}
}

// TestDataSurvivesShutdown checks that stored spans and metrics outlive both
// Shutdown calls, and that exports after Shutdown store nothing and are refused.
func TestDataSurvivesShutdown(t *testing.T) {
	e := memory.New()
	if err := e.ExportSpans(context.Background(),
		tracetest.SpanStubs{{Name: "first"}, {Name: "second"}}.Snapshots()); err != nil {
		t.Fatalf("export spans: %v", err)
	}
	if err := e.Export(context.Background(), metricExport("requests", 7)); err != nil {
		t.Fatalf("export metrics: %v", err)
	}

	if err := e.Shutdown(context.Background()); err != nil {
		t.Errorf("first Shutdown returned %v, want nil", err)
	}
	if err := e.Shutdown(context.Background()); err != nil {
		t.Errorf("second Shutdown returned %v, want nil", err)
	}

	spans := e.Spans()
	if len(spans) != 2 || spans[0].Name != "first" || spans[1].Name != "second" {
		t.Errorf("spans after Shutdown = %v, want first and second", spanNames(spans))
	}
	metrics := e.Metrics()
	if len(metrics) != 1 {
		t.Fatalf("metric exports after Shutdown = %d, want 1", len(metrics))
	}
	if got := sumValue(t, metrics[0], "requests"); got != 7 {
		t.Errorf("stored metric value after Shutdown = %d, want 7", got)
	}

	err := e.ExportSpans(context.Background(), tracetest.SpanStubs{{Name: "late"}}.Snapshots())
	if !errors.Is(err, sdkmetric.ErrExporterShutdown) {
		t.Errorf("span export after Shutdown returned %v, want %v", err, sdkmetric.ErrExporterShutdown)
	}
	err = e.Export(context.Background(), metricExport("late", 9))
	if !errors.Is(err, sdkmetric.ErrExporterShutdown) {
		t.Errorf("metric export after Shutdown returned %v, want %v", err, sdkmetric.ErrExporterShutdown)
	}
	if got := len(e.Spans()); got != 2 {
		t.Errorf("stored %d span(s) after a refused export, want 2", got)
	}
	if got := len(e.Metrics()); got != 1 {
		t.Errorf("stored %d metric export(s) after a refused export, want 1", got)
	}
}

// TestSpansAndMetricsKeepExportOrder checks that two span and two metric
// exports are returned in the order they were exported.
func TestSpansAndMetricsKeepExportOrder(t *testing.T) {
	e := memory.New()
	ctx := context.Background()
	if err := e.ExportSpans(ctx, tracetest.SpanStubs{{Name: "first"}}.Snapshots()); err != nil {
		t.Fatalf("export first span batch: %v", err)
	}
	if err := e.Export(ctx, metricExport("first", 1)); err != nil {
		t.Fatalf("export first metric batch: %v", err)
	}
	if err := e.ExportSpans(ctx, tracetest.SpanStubs{{Name: "second"}}.Snapshots()); err != nil {
		t.Fatalf("export second span batch: %v", err)
	}
	if err := e.Export(ctx, metricExport("second", 2)); err != nil {
		t.Fatalf("export second metric batch: %v", err)
	}

	names := spanNames(e.Spans())
	if len(names) != 2 || names[0] != "first" || names[1] != "second" {
		t.Errorf("Spans() order = %v, want [first second]", names)
	}
	metrics := e.Metrics()
	if len(metrics) != 2 {
		t.Fatalf("Metrics() returned %d export(s), want 2", len(metrics))
	}
	if got := sumValue(t, metrics[0], "first"); got != 1 {
		t.Errorf("Metrics()[0] first value = %d, want 1", got)
	}
	if got := sumValue(t, metrics[1], "second"); got != 2 {
		t.Errorf("Metrics()[1] second value = %d, want 2", got)
	}
}

func spanNames(stubs tracetest.SpanStubs) []string {
	names := make([]string, len(stubs))
	for i, stub := range stubs {
		names[i] = stub.Name
	}
	return names
}

// TestAnEndedContextStoresNothing checks that exporting with an already-ended
// context is refused with the context's error and stores nothing.
func TestAnEndedContextStoresNothing(t *testing.T) {
	cases := []struct {
		name    string
		makeCtx func(*testing.T) context.Context
		want    error
	}{
		{
			name: "canceled",
			makeCtx: func(*testing.T) context.Context {
				ctx, cancel := context.WithCancel(context.Background())
				cancel()
				return ctx
			},
			want: context.Canceled,
		},
		{
			name: "deadline",
			makeCtx: func(t *testing.T) context.Context {
				ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
				t.Cleanup(cancel)
				<-ctx.Done()
				return ctx
			},
			want: context.DeadlineExceeded,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := tc.makeCtx(t)
			if err := ctx.Err(); !errors.Is(err, tc.want) {
				t.Fatalf("test context error is %v, want %v", err, tc.want)
			}
			e := memory.New()
			err := e.ExportSpans(ctx, tracetest.SpanStubs{{Name: "late"}}.Snapshots())
			if !errors.Is(err, tc.want) {
				t.Errorf("ExportSpans on an ended context returned %v, want %v", err, tc.want)
			}
			err = e.Export(ctx, metricExport("late", 1))
			if !errors.Is(err, tc.want) {
				t.Errorf("Export on an ended context returned %v, want %v", err, tc.want)
			}
			if got := len(e.Spans()); got != 0 {
				t.Errorf("ExportSpans stored %d span(s) on an ended context, want none", got)
			}
			if got := len(e.Metrics()); got != 0 {
				t.Errorf("Export stored %d metric export(s) on an ended context, want none", got)
			}
		})
	}
}

// TestResetEmptiesBothReadings checks that Reset drops every stored span and
// metric export.
func TestResetEmptiesBothReadings(t *testing.T) {
	e := memory.New()
	if err := e.ExportSpans(context.Background(), tracetest.SpanStubs{{Name: "span"}}.Snapshots()); err != nil {
		t.Fatalf("export spans: %v", err)
	}
	if err := e.Export(context.Background(), metricExport("requests", 7)); err != nil {
		t.Fatalf("export metrics: %v", err)
	}
	if len(e.Spans()) != 1 || len(e.Metrics()) != 1 {
		t.Fatalf("before Reset the exporter holds %d span(s) and %d metric export(s), want 1 each",
			len(e.Spans()), len(e.Metrics()))
	}

	e.Reset()

	if got := len(e.Spans()); got != 0 {
		t.Errorf("after Reset the exporter holds %d span(s), want none", got)
	}
	if got := len(e.Metrics()); got != 0 {
		t.Errorf("after Reset the exporter holds %d metric export(s), want none", got)
	}
}

// TestResetDoesNotReopenAShutDownExporter checks that Reset leaves a shut-down
// exporter refusing exports.
func TestResetDoesNotReopenAShutDownExporter(t *testing.T) {
	e := memory.New()
	if err := e.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown returned %v, want nil", err)
	}
	e.Reset()

	err := e.ExportSpans(context.Background(), tracetest.SpanStubs{{Name: "late"}}.Snapshots())
	if !errors.Is(err, sdkmetric.ErrExporterShutdown) {
		t.Errorf("span export after Reset of a shut-down exporter returned %v, want %v",
			err, sdkmetric.ErrExporterShutdown)
	}
	err = e.Export(context.Background(), metricExport("late", 1))
	if !errors.Is(err, sdkmetric.ErrExporterShutdown) {
		t.Errorf("metric export after Reset of a shut-down exporter returned %v, want %v",
			err, sdkmetric.ErrExporterShutdown)
	}
}

// TestTheShapingMethodsFollowTheUpstream checks cumulative temporality for every
// instrument kind, the upstream default aggregation, and that ForceFlush
// returns nil.
func TestTheShapingMethodsFollowTheUpstream(t *testing.T) {
	e := memory.New()
	kinds := []sdkmetric.InstrumentKind{
		sdkmetric.InstrumentKindCounter,
		sdkmetric.InstrumentKindUpDownCounter,
		sdkmetric.InstrumentKindHistogram,
		sdkmetric.InstrumentKindObservableCounter,
		sdkmetric.InstrumentKindObservableUpDownCounter,
		sdkmetric.InstrumentKindObservableGauge,
		sdkmetric.InstrumentKindGauge,
	}
	for _, kind := range kinds {
		if got := e.Temporality(kind); got != metricdata.CumulativeTemporality {
			t.Errorf("Temporality(%v) = %v, want cumulative", kind, got)
		}
		got := e.Aggregation(kind)
		want := sdkmetric.DefaultAggregationSelector(kind)
		if !reflect.DeepEqual(got, want) {
			t.Errorf("Aggregation(%v) = %#v, want %#v", kind, got, want)
		}
	}
	if err := e.ForceFlush(context.Background()); err != nil {
		t.Errorf("ForceFlush returned %v, want nil", err)
	}
}

// TestReadingsAreFreshSlices checks that mutating any nested field of a
// returned span or metric copy does not change what the exporter stores.
func TestReadingsAreFreshSlices(t *testing.T) {
	e := memory.New()
	stubs := tracetest.SpanStubs{{
		Name:       "first",
		Attributes: []attribute.KeyValue{attribute.String("span.attr", "original")},
		Events: []sdktrace.Event{{
			Name:       "event",
			Attributes: []attribute.KeyValue{attribute.String("event.attr", "original")},
		}},
		Links: []sdktrace.Link{{
			Attributes: []attribute.KeyValue{attribute.String("link.attr", "original")},
		}},
	}}
	if err := e.ExportSpans(context.Background(), stubs.Snapshots()); err != nil {
		t.Fatalf("export spans: %v", err)
	}
	rm := &metricdata.ResourceMetrics{ScopeMetrics: []metricdata.ScopeMetrics{{
		Metrics: []metricdata.Metrics{{
			Name: "requests",
			Data: metricdata.Sum[int64]{DataPoints: []metricdata.DataPoint[int64]{{
				Value: 7,
				Exemplars: []metricdata.Exemplar[int64]{{
					FilteredAttributes: []attribute.KeyValue{attribute.String("ex.attr", "original")},
					Value:              7,
					SpanID:             []byte{1, 2},
					TraceID:            []byte{3, 4},
				}},
			}}},
		}},
	}}}
	if err := e.Export(context.Background(), rm); err != nil {
		t.Fatalf("export metrics: %v", err)
	}

	spans := e.Spans()
	spans[0].Name = "changed"
	spans[0].Attributes[0] = attribute.String("span.attr", "changed")
	spans[0].Events[0].Name = "changed"
	spans[0].Events[0].Attributes[0] = attribute.String("event.attr", "changed")
	spans[0].Links[0].Attributes[0] = attribute.String("link.attr", "changed")

	gotSpans := e.Spans()
	if len(gotSpans) != 1 {
		t.Fatalf("stored %d span(s) after mutating a returned copy, want 1", len(gotSpans))
	}
	if got := gotSpans[0].Name; got != "first" {
		t.Errorf("stored span name = %q after mutating a returned copy, want %q", got, "first")
	}
	if got := gotSpans[0].Attributes[0].Value.AsString(); got != "original" {
		t.Errorf("stored span attribute = %q after mutating a returned copy, want %q", got, "original")
	}
	if got := gotSpans[0].Events[0].Name; got != "event" {
		t.Errorf("stored event name = %q after mutating a returned copy, want %q", got, "event")
	}
	if got := gotSpans[0].Events[0].Attributes[0].Value.AsString(); got != "original" {
		t.Errorf("stored event attribute = %q after mutating a returned copy, want %q", got, "original")
	}
	if got := gotSpans[0].Links[0].Attributes[0].Value.AsString(); got != "original" {
		t.Errorf("stored link attribute = %q after mutating a returned copy, want %q", got, "original")
	}

	metrics := e.Metrics()
	metrics[0].ScopeMetrics[0].Metrics[0].Name = "changed"
	sum := metrics[0].ScopeMetrics[0].Metrics[0].Data.(metricdata.Sum[int64])
	sum.DataPoints[0].Value = 99
	sum.DataPoints[0].Exemplars[0].Value = 99
	sum.DataPoints[0].Exemplars[0].FilteredAttributes[0] = attribute.String("ex.attr", "changed")
	sum.DataPoints[0].Exemplars[0].SpanID[0] = 99
	sum.DataPoints[0].Exemplars[0].TraceID[0] = 99

	got := e.Metrics()
	if len(got) != 1 {
		t.Fatalf("stored %d metric export(s) after mutating a returned copy, want 1", len(got))
	}
	if name := got[0].ScopeMetrics[0].Metrics[0].Name; name != "requests" {
		t.Errorf("stored metric name = %q after mutating a returned copy, want %q", name, "requests")
	}
	if value := sumValue(t, got[0], "requests"); value != 7 {
		t.Errorf("stored metric value = %d after mutating a returned copy, want 7", value)
	}
	storedSum, ok := got[0].ScopeMetrics[0].Metrics[0].Data.(metricdata.Sum[int64])
	if !ok {
		t.Fatalf("stored metric has data %T, want metricdata.Sum[int64]", got[0].ScopeMetrics[0].Metrics[0].Data)
	}
	if len(storedSum.DataPoints) != 1 || len(storedSum.DataPoints[0].Exemplars) != 1 {
		t.Fatalf("stored sum does not hold one data point with one exemplar")
	}
	exemplar := storedSum.DataPoints[0].Exemplars[0]
	if len(exemplar.FilteredAttributes) != 1 || len(exemplar.SpanID) != 2 || len(exemplar.TraceID) != 2 {
		t.Fatalf("stored exemplar has %d attribute(s), %d span byte(s) and %d trace byte(s), want 1, 2 and 2",
			len(exemplar.FilteredAttributes), len(exemplar.SpanID), len(exemplar.TraceID))
	}
	if exemplar.Value != 7 {
		t.Errorf("stored exemplar value = %v after mutating a returned copy, want 7", exemplar.Value)
	}
	if got := exemplar.FilteredAttributes[0].Value.AsString(); got != "original" {
		t.Errorf("stored exemplar attribute = %q after mutating a returned copy, want %q", got, "original")
	}
	if exemplar.SpanID[0] != 1 || exemplar.SpanID[1] != 2 || exemplar.TraceID[0] != 3 || exemplar.TraceID[1] != 4 {
		t.Errorf("stored exemplar IDs = (%v, %v) after mutating a returned copy, want ([1 2], [3 4])",
			exemplar.SpanID, exemplar.TraceID)
	}
}

// TestConcurrentExportsReadsResetAndShutdownAreSafe checks that every method is
// safe for concurrent use under the race detector.
func TestConcurrentExportsReadsResetAndShutdownAreSafe(t *testing.T) {
	e := memory.New()
	spans := tracetest.SpanStubs{{Name: "span"}}.Snapshots()
	rm := metricExport("requests", 7)
	const (
		workers = 4
		rounds  = 50
	)
	var wg sync.WaitGroup
	for range workers {
		wg.Add(5)
		go func() {
			defer wg.Done()
			for range rounds {
				if err := e.ExportSpans(context.Background(), spans); err != nil &&
					!errors.Is(err, sdkmetric.ErrExporterShutdown) {
					t.Errorf("ExportSpans returned %v, want nil or %v", err, sdkmetric.ErrExporterShutdown)
				}
			}
		}()
		go func() {
			defer wg.Done()
			for range rounds {
				if err := e.Export(context.Background(), rm); err != nil &&
					!errors.Is(err, sdkmetric.ErrExporterShutdown) {
					t.Errorf("Export returned %v, want nil or %v", err, sdkmetric.ErrExporterShutdown)
				}
			}
		}()
		go func() {
			defer wg.Done()
			for range rounds {
				_ = e.Spans()
				_ = e.Metrics()
			}
		}()
		go func() {
			defer wg.Done()
			for range rounds {
				e.Reset()
			}
		}()
		go func() {
			defer wg.Done()
			for range rounds {
				if err := e.Shutdown(context.Background()); err != nil {
					t.Errorf("Shutdown returned %v, want nil", err)
				}
			}
		}()
	}
	wg.Wait()
}

// TestConcurrentReadsDoNotShareStorage checks that concurrent readers mutating
// their returned span and metric copies do not race or alter stored data.
func TestConcurrentReadsDoNotShareStorage(t *testing.T) {
	e := memory.New()
	if err := e.ExportSpans(context.Background(), tracetest.SpanStubs{{
		Name:       "span",
		Attributes: []attribute.KeyValue{attribute.String("span.attr", "original")},
		Events: []sdktrace.Event{{
			Name:       "event",
			Attributes: []attribute.KeyValue{attribute.String("event.attr", "original")},
		}},
		Links: []sdktrace.Link{{
			Attributes: []attribute.KeyValue{attribute.String("link.attr", "original")},
		}},
	}}.Snapshots()); err != nil {
		t.Fatalf("export spans: %v", err)
	}
	if err := e.Export(context.Background(), metricExport("requests", 7)); err != nil {
		t.Fatalf("export metrics: %v", err)
	}

	start := make(chan struct{})
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			for range 50 {
				spans := e.Spans()
				spans[0].Name = "changed"
				spans[0].Attributes[0] = attribute.String("span.attr", "changed")
				spans[0].Events[0].Name = "changed"
				spans[0].Events[0].Attributes[0] = attribute.String("event.attr", "changed")
				spans[0].Links[0].Attributes[0] = attribute.String("link.attr", "changed")

				metrics := e.Metrics()
				metrics[0].ScopeMetrics[0].Metrics[0].Name = "changed"
				sum := metrics[0].ScopeMetrics[0].Metrics[0].Data.(metricdata.Sum[int64])
				sum.DataPoints[0].Value = 99
			}
		}()
	}
	close(start)
	wg.Wait()

	gotSpans := e.Spans()
	if len(gotSpans) != 1 || gotSpans[0].Name != "span" ||
		gotSpans[0].Attributes[0].Value.AsString() != "original" ||
		gotSpans[0].Events[0].Name != "event" ||
		gotSpans[0].Events[0].Attributes[0].Value.AsString() != "original" ||
		gotSpans[0].Links[0].Attributes[0].Value.AsString() != "original" {
		t.Errorf("stored spans changed after concurrent readers mutated their copies: %#v", gotSpans)
	}
	metrics := e.Metrics()
	if len(metrics) != 1 || metrics[0].ScopeMetrics[0].Metrics[0].Name != "requests" ||
		sumValue(t, metrics[0], "requests") != 7 {
		t.Errorf("stored metrics changed after concurrent readers mutated their copies: %#v", metrics)
	}
}
