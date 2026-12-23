package memory

import (
	"context"
	"slices"
	"sync"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/observability"
)

var (
	_ observability.SpanExporter   = (*Exporters)(nil)
	_ observability.MetricExporter = (*Exporters)(nil)
)

// Exporters stores the spans and metrics it receives in the process for a test
// to read. It implements both exporter capabilities and is safe for concurrent
// use.
type Exporters struct {
	mu      sync.Mutex
	spans   tracetest.SpanStubs
	metrics []metricdata.ResourceMetrics
	stopped bool
}

// New returns an empty Exporters ready to receive signals.
func New() *Exporters { return &Exporters{} }

func newExporters(_ context.Context, _ *core.Registry) (any, error) {
	return New(), nil
}

// ExportSpans implements SpanExporter, storing spans in export order. It stores
// nothing and returns the context's error when ctx has ended, or
// sdkmetric.ErrExporterShutdown after Shutdown.
func (e *Exporters) ExportSpans(ctx context.Context, spans []sdktrace.ReadOnlySpan) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if e.stopped {
		return sdkmetric.ErrExporterShutdown
	}
	e.spans = append(e.spans, tracetest.SpanStubsFromReadOnlySpans(spans)...)
	return nil
}

// Spans returns every stored span stub in export order, each copied so the
// caller shares no slice with the exporter.
func (e *Exporters) Spans() tracetest.SpanStubs {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make(tracetest.SpanStubs, len(e.spans))
	for i, stub := range e.spans {
		out[i] = cloneSpanStub(stub)
	}
	return out
}

// Export implements MetricExporter, storing a deep copy of rm in export order.
// It stores nothing and returns the context's error when ctx has ended, or
// sdkmetric.ErrExporterShutdown after Shutdown.
func (e *Exporters) Export(ctx context.Context, rm *metricdata.ResourceMetrics) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if e.stopped {
		return sdkmetric.ErrExporterShutdown
	}
	// The periodic reader reuses rm and the slices under it once Export returns.
	e.metrics = append(e.metrics, cloneResourceMetrics(rm))
	return nil
}

// Metrics returns the stored metric exports in export order, each deep copied
// so the caller shares no slice with the exporter.
func (e *Exporters) Metrics() []metricdata.ResourceMetrics {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]metricdata.ResourceMetrics, len(e.metrics))
	for i := range e.metrics {
		out[i] = cloneResourceMetrics(&e.metrics[i])
	}
	return out
}

// Temporality implements MetricExporter, returning cumulative temporality for
// every instrument kind.
func (*Exporters) Temporality(sdkmetric.InstrumentKind) metricdata.Temporality {
	return metricdata.CumulativeTemporality
}

// Aggregation implements MetricExporter, returning the upstream default for
// kind.
func (*Exporters) Aggregation(kind sdkmetric.InstrumentKind) sdkmetric.Aggregation {
	return sdkmetric.DefaultAggregationSelector(kind)
}

// ForceFlush implements MetricExporter and returns nil: the exporter holds
// nothing to flush.
func (*Exporters) ForceFlush(context.Context) error { return nil }

// Shutdown implements both exporter interfaces, refusing later exports without
// clearing stored data. It may be called any number of times and always returns
// nil.
func (e *Exporters) Shutdown(context.Context) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.stopped = true
	return nil
}

// Reset drops every stored span and metric export. It does not reopen an
// instance that was shut down.
func (e *Exporters) Reset() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.spans = nil
	e.metrics = nil
}

func cloneSpanStub(stub tracetest.SpanStub) tracetest.SpanStub {
	stub.Attributes = slices.Clone(stub.Attributes)
	stub.Events = slices.Clone(stub.Events)
	for i := range stub.Events {
		stub.Events[i].Attributes = slices.Clone(stub.Events[i].Attributes)
	}
	stub.Links = slices.Clone(stub.Links)
	for i := range stub.Links {
		stub.Links[i].Attributes = slices.Clone(stub.Links[i].Attributes)
	}
	return stub
}

func cloneResourceMetrics(rm *metricdata.ResourceMetrics) metricdata.ResourceMetrics {
	return metricdata.ResourceMetrics{
		Resource:     rm.Resource,
		ScopeMetrics: cloneScopeMetrics(rm.ScopeMetrics),
	}
}

func cloneScopeMetrics(scopeMetrics []metricdata.ScopeMetrics) []metricdata.ScopeMetrics {
	out := slices.Clone(scopeMetrics)
	for i, sm := range scopeMetrics {
		out[i].Metrics = cloneMetrics(sm.Metrics)
	}
	return out
}

func cloneMetrics(metrics []metricdata.Metrics) []metricdata.Metrics {
	out := slices.Clone(metrics)
	for i, m := range metrics {
		out[i].Data = cloneAggregation(m.Data)
	}
	return out
}

func cloneAggregation(a metricdata.Aggregation) metricdata.Aggregation {
	switch v := a.(type) {
	case metricdata.Gauge[int64]:
		v.DataPoints = cloneDataPoints(v.DataPoints)
		return v
	case metricdata.Gauge[float64]:
		v.DataPoints = cloneDataPoints(v.DataPoints)
		return v
	case metricdata.Sum[int64]:
		v.DataPoints = cloneDataPoints(v.DataPoints)
		return v
	case metricdata.Sum[float64]:
		v.DataPoints = cloneDataPoints(v.DataPoints)
		return v
	case metricdata.Histogram[int64]:
		v.DataPoints = cloneHistogramDataPoints(v.DataPoints)
		return v
	case metricdata.Histogram[float64]:
		v.DataPoints = cloneHistogramDataPoints(v.DataPoints)
		return v
	case metricdata.ExponentialHistogram[int64]:
		v.DataPoints = cloneExponentialHistogramDataPoints(v.DataPoints)
		return v
	case metricdata.ExponentialHistogram[float64]:
		v.DataPoints = cloneExponentialHistogramDataPoints(v.DataPoints)
		return v
	case metricdata.Summary:
		v.DataPoints = cloneSummaryDataPoints(v.DataPoints)
		return v
	default:
		return a
	}
}

func cloneDataPoints[N int64 | float64](points []metricdata.DataPoint[N]) []metricdata.DataPoint[N] {
	out := slices.Clone(points)
	for i, p := range points {
		out[i].Exemplars = cloneExemplars(p.Exemplars)
	}
	return out
}

func cloneHistogramDataPoints[N int64 | float64](
	points []metricdata.HistogramDataPoint[N],
) []metricdata.HistogramDataPoint[N] {
	out := slices.Clone(points)
	for i, p := range points {
		out[i].Bounds = slices.Clone(p.Bounds)
		out[i].BucketCounts = slices.Clone(p.BucketCounts)
		out[i].Exemplars = cloneExemplars(p.Exemplars)
	}
	return out
}

func cloneExponentialHistogramDataPoints[N int64 | float64](
	points []metricdata.ExponentialHistogramDataPoint[N],
) []metricdata.ExponentialHistogramDataPoint[N] {
	out := slices.Clone(points)
	for i, p := range points {
		out[i].PositiveBucket.Counts = slices.Clone(p.PositiveBucket.Counts)
		out[i].NegativeBucket.Counts = slices.Clone(p.NegativeBucket.Counts)
		out[i].Exemplars = cloneExemplars(p.Exemplars)
	}
	return out
}

func cloneSummaryDataPoints(points []metricdata.SummaryDataPoint) []metricdata.SummaryDataPoint {
	out := slices.Clone(points)
	for i, p := range points {
		out[i].QuantileValues = slices.Clone(p.QuantileValues)
	}
	return out
}

func cloneExemplars[N int64 | float64](exemplars []metricdata.Exemplar[N]) []metricdata.Exemplar[N] {
	out := slices.Clone(exemplars)
	for i, exemplar := range exemplars {
		out[i].FilteredAttributes = slices.Clone(exemplar.FilteredAttributes)
		out[i].SpanID = slices.Clone(exemplar.SpanID)
		out[i].TraceID = slices.Clone(exemplar.TraceID)
	}
	return out
}
