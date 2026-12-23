package otel_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"

	"github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/log"
	"github.com/vislake/speed/pkg/observability"
	"github.com/vislake/speed/pkg/observability/otel"
)

const (
	// The module sorts after observability.otel. By name alone otel would
	// construct first, but the optional reader dependency orders this module
	// before it; drive sorts ready modules by name, so both registration orders
	// give the same execution order.
	readerModuleName  = "test.metric-reader"
	readerProbeMetric = "reader.probe"
)

const traceExporterModuleName = "test.trace-exporter"

type traceExporter struct{}

func (traceExporter) ExportSpans(context.Context, []sdktrace.ReadOnlySpan) error { return nil }
func (traceExporter) Shutdown(context.Context) error                             { return nil }

type traceExporterModule struct{}

func (traceExporterModule) Module() core.Module {
	return core.Module{
		Name: traceExporterModuleName,
		Provides: []core.Provision{
			{Token: (*observability.SpanExporter)(nil)},
		},
		Prepare: func(context.Context, *core.Registry) (core.Enablement, error) {
			return core.Enablement{State: core.StateEnabled}, nil
		},
		New: func(context.Context, *core.Registry) (any, error) { return traceExporter{}, nil },
	}
}

type blockingShutdownReader struct {
	sdkmetric.Reader
	shutdowns atomic.Int32
}

func (r *blockingShutdownReader) Shutdown(ctx context.Context) error {
	r.shutdowns.Add(1)
	<-ctx.Done()
	return ctx.Err()
}

type readerDeliveringModule struct{ reader sdkmetric.Reader }

func (m readerDeliveringModule) Module() core.Module {
	return core.Module{
		Name: readerModuleName,
		Provides: []core.Provision{
			{Token: (*observability.MetricReader)(nil)},
		},
		Prepare: func(context.Context, *core.Registry) (core.Enablement, error) {
			return core.Enablement{State: core.StateEnabled}, nil
		},
		New: func(context.Context, *core.Registry) (any, error) { return m.reader, nil },
	}
}

func driveReader(
	t *testing.T,
	reader sdkmetric.Reader,
	otelFirst bool,
	logged *bytes.Buffer,
	action func(context.Context, *core.Registry) error,
) error {
	t.Helper()
	if logged == nil {
		logged = &bytes.Buffer{}
	}
	reg := core.New()
	reg.Register(config.Module())
	reg.Register(log.Module())
	reg.Supply(fixedConfig{serviceName: "orders"}, config.ModuleName)
	reg.Supply(stubLogger{lg: slog.New(slog.NewTextHandler(logged, nil))}, log.ModuleName)
	if otelFirst {
		reg.Register(otel.Module())
		reg.Register(readerDeliveringModule{reader: reader}.Module())
	} else {
		reg.Register(readerDeliveringModule{reader: reader}.Module())
		reg.Register(otel.Module())
	}
	return reg.Drive(context.Background(), core.Drive{
		Depth:        core.StageInit,
		Participants: []string{otel.ModuleName, readerModuleName},
		Action:       action,
	})
}

func recordAndCollect(ctx context.Context, reg *core.Registry, reader sdkmetric.Reader) error {
	mp, err := core.Resolve[observability.MeterProvider](reg)
	if err != nil {
		return err
	}
	counter, err := mp.Meter("test").Int64Counter(readerProbeMetric)
	if err != nil {
		return err
	}
	counter.Add(ctx, 3)

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		return fmt.Errorf("collecting the delivered reader: %w", err)
	}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != readerProbeMetric {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				return fmt.Errorf("the %s data is %T, want an int64 sum", readerProbeMetric, m.Data)
			}
			for _, dp := range sum.DataPoints {
				if dp.Value == 3 {
					return nil
				}
			}
			return fmt.Errorf("the %s data points are %v, want a value of 3", readerProbeMetric, sum.DataPoints)
		}
	}
	return fmt.Errorf("the reader collected no %s metric", readerProbeMetric)
}

// TestAMetricReaderDeliveredByAModuleReceivesTheRecordedMetrics checks that a
// reader delivered through the capability is attached to the meter provider
// and shut down with it, whatever the registration order.
func TestAMetricReaderDeliveredByAModuleReceivesTheRecordedMetrics(t *testing.T) {
	for _, order := range []struct {
		name      string
		otelFirst bool
	}{
		{name: "otel registered first", otelFirst: true},
		{name: "reader module registered first", otelFirst: false},
	} {
		t.Run(order.name, func(t *testing.T) {
			manual := sdkmetric.NewManualReader()
			err := driveReader(t, manual, order.otelFirst, nil,
				func(ctx context.Context, reg *core.Registry) error {
					return recordAndCollect(ctx, reg, manual)
				})
			if err != nil {
				t.Fatalf("driving the assembly: %v", err)
			}
			var rm metricdata.ResourceMetrics
			if err := manual.Collect(t.Context(), &rm); !errors.Is(err, sdkmetric.ErrReaderShutdown) {
				t.Errorf("collecting the reader after the drive closed returned %v, want %v",
					err, sdkmetric.ErrReaderShutdown)
			}
		})
	}
}

// TestAMetricReaderSilencesOnlyTheMetricSideWarning checks that a delivered
// reader counts as a metric destination when the assembler decides which
// no-backend warning to write.
func TestAMetricReaderSilencesOnlyTheMetricSideWarning(t *testing.T) {
	manual := sdkmetric.NewManualReader()
	var logged bytes.Buffer
	err := driveReader(t, manual, true, &logged, nil)
	if err != nil {
		t.Fatalf("driving the assembly: %v", err)
	}
	if !strings.Contains(logged.String(), "no span export backend is configured") {
		t.Errorf("the log is %q, want the span-side no-backend warning", logged.String())
	}
	if strings.Contains(logged.String(), "no metric export backend is configured") {
		t.Errorf("the log is %q, want no metric-side no-backend warning while a reader is present", logged.String())
	}
	if strings.Contains(logged.String(), "no export backend is configured") {
		t.Errorf("the log is %q, want no combined no-backend warning while a reader is present", logged.String())
	}
}

// TestAMetricReaderWithATraceExporterSilencesTheMetricSideWarning checks that
// the metric-side warning stays silent when a trace exporter and a reader are
// present but no metric exporter is.
func TestAMetricReaderWithATraceExporterSilencesTheMetricSideWarning(t *testing.T) {
	manual := sdkmetric.NewManualReader()
	var logged bytes.Buffer
	reg := core.New()
	reg.Register(config.Module())
	reg.Register(log.Module())
	reg.Supply(fixedConfig{serviceName: "orders"}, config.ModuleName)
	reg.Supply(stubLogger{lg: slog.New(slog.NewTextHandler(&logged, nil))}, log.ModuleName)
	reg.Register(otel.Module())
	reg.Register(readerDeliveringModule{reader: manual}.Module())
	reg.Register(traceExporterModule{}.Module())

	err := reg.Drive(context.Background(), core.Drive{
		Depth:        core.StageInit,
		Participants: []string{otel.ModuleName, readerModuleName, traceExporterModuleName},
	})
	if err != nil {
		t.Fatalf("driving the assembly: %v", err)
	}
	for _, warning := range []string{
		"no export backend is configured",
		"no span export backend is configured",
		"no metric export backend is configured",
	} {
		if strings.Contains(logged.String(), warning) {
			t.Errorf("the log is %q, want no %q warning while a trace exporter and a reader are present",
				logged.String(), warning)
		}
	}
}

// TestADeliveredReaderShutdownDoesNotStarveThePeriodicReader checks that a
// delivered reader's shutdown running to its context's end does not keep a
// metric backend from receiving the periodic reader's final export.
func TestADeliveredReaderShutdownDoesNotStarveThePeriodicReader(t *testing.T) {
	d := &destination{}
	reader := &blockingShutdownReader{Reader: sdkmetric.NewManualReader()}
	const backendName = "observability.test-backend"
	logged := &bytes.Buffer{}
	reg := core.New()
	reg.Register(config.Module())
	reg.Register(log.Module())
	reg.Supply(boundedConfig{bound: coretest.Scale(250 * time.Millisecond)}, config.ModuleName)
	reg.Supply(stubLogger{lg: slog.New(slog.NewTextHandler(logged, nil))}, log.ModuleName)
	reg.Register(otel.Module())
	reg.Register(readerDeliveringModule{reader: reader}.Module())
	reg.Register(backendModule(backendName, d))

	err := reg.Drive(context.Background(), core.Drive{
		Depth:        core.StageInit,
		Participants: []string{otel.ModuleName, readerModuleName, backendName},
		Action:       recordOneOfEach,
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("the drive ended with %v, want the shutdown bound's deadline: the delivered reader holds it until then", err)
	}
	if got := reader.shutdowns.Load(); got != 1 {
		t.Errorf("the delivered reader was shut down %d time(s), want 1", got)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if !contains(d.metrics, "orders.placed") {
		t.Errorf("the backend received metrics %v, want orders.placed: the periodic reader's final export "+
			"must run before the delivered reader holds up the shutdown", d.metrics)
	}
}

// TestAMetricReaderIsNotAttachedWhenTheAssemblerIsSupplied checks that a
// reader delivered beside an assembler instance the host supplied is never
// registered with a meter provider.
func TestAMetricReaderIsNotAttachedWhenTheAssemblerIsSupplied(t *testing.T) {
	manual := sdkmetric.NewManualReader()
	shutdowns := 0
	reg := core.New()
	reg.Register(config.Module())
	reg.Register(log.Module())
	reg.Supply(fixedConfig{serviceName: "orders"}, config.ModuleName)
	reg.Supply(stubLogger{lg: slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))}, log.ModuleName)
	reg.Register(readerDeliveringModule{reader: manual}.Module())
	reg.Register(otel.Module())
	reg.Supply(suppliedProviders{shutdowns: &shutdowns}, otel.ModuleName)

	var collected error
	err := reg.Drive(context.Background(), core.Drive{
		Depth:        core.StageInit,
		Participants: []string{otel.ModuleName, readerModuleName},
		Action: func(ctx context.Context, _ *core.Registry) error {
			var rm metricdata.ResourceMetrics
			collected = manual.Collect(ctx, &rm)
			return nil
		},
	})
	if err != nil {
		t.Fatalf("driving the assembly: %v", err)
	}
	if !errors.Is(collected, sdkmetric.ErrReaderNotRegistered) {
		t.Errorf("collecting a reader delivered beside a supplied assembler returned %v, want %v",
			collected, sdkmetric.ErrReaderNotRegistered)
	}
}
