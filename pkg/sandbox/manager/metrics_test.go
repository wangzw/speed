package manager

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/metric/noop"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/vislake/speed/pkg/clock/clocktest"
	"github.com/vislake/speed/pkg/db"
	"github.com/vislake/speed/pkg/sandbox"
)

// readerFor returns a manual reader and the meter of a provider that reads it.
func readerFor(t *testing.T) (*sdkmetric.ManualReader, metric.Meter) {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() {
		if err := provider.Shutdown(context.Background()); err != nil {
			t.Errorf("shutting the meter provider down: %v", err)
		}
	})
	return reader, provider.Meter(meterName)
}

// collected returns the metric the reader holds under name.
func collected(t *testing.T, reader *sdkmetric.ManualReader, name string) metricdata.Metrics {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("collecting metrics: %v", err)
	}
	for _, scope := range rm.ScopeMetrics {
		if scope.Scope.Name != meterName {
			t.Errorf("instrument scope = %q, want %q", scope.Scope.Name, meterName)
		}
		for _, m := range scope.Metrics {
			if m.Name == name {
				return m
			}
		}
	}
	t.Fatalf("no metric named %s was collected", name)
	return metricdata.Metrics{}
}

// TestInstrumentsWithoutMeter checks that a manager built without a meter can
// still record every metric without panicking, and that a no-op meter yields
// the full set of instruments.
func TestInstrumentsWithoutMeter(t *testing.T) {
	m, err := newManager(deps{Dialect: db.SQLite})
	if err != nil {
		t.Fatalf("newManager: %v", err)
	}
	ctx := context.Background()
	// A manager without a Meter still records without panicking.
	m.recordOperation(ctx, "Get", nil)
	m.recordRuntime(ctx, "ensure", m.clock.Now(), sandbox.ErrRuntimeUnavailable)
	m.inst.commandsFinished.Add(ctx, 1)
	m.inst.reconcileDuration.Record(ctx, 1)
	m.inst.reconcileActions.Add(ctx, 1)

	in, err := newInstruments(noop.NewMeterProvider().Meter(meterName))
	if err != nil {
		t.Fatalf("newInstruments with a no-op meter: %v", err)
	}
	if in.operations == nil || in.commandsFinished == nil || in.runtimeDuration == nil ||
		in.reconcileDuration == nil || in.reconcileActions == nil {
		t.Errorf("instruments are not all built: %+v", in)
	}
}

// TestInstrumentNames checks the published metric names, units and kinds: three
// monotonic counters and two histograms measured in seconds.
func TestInstrumentNames(t *testing.T) {
	reader, meter := readerFor(t)
	in, err := newInstruments(meter)
	if err != nil {
		t.Fatalf("newInstruments: %v", err)
	}
	ctx := context.Background()
	in.operations.Add(ctx, 1)
	in.commandsFinished.Add(ctx, 1)
	in.runtimeDuration.Record(ctx, 1)
	in.reconcileDuration.Record(ctx, 1)
	in.reconcileActions.Add(ctx, 1)

	counters := []struct{ name, unit string }{
		{"sandbox.operations", "{operation}"},
		{"sandbox.commands.finished", "{command}"},
		{"sandbox.reconcile.actions", "{action}"},
	}
	for _, c := range counters {
		got := collected(t, reader, c.name)
		if got.Unit != c.unit {
			t.Errorf("%s unit = %q, want %q", c.name, got.Unit, c.unit)
		}
		sum, ok := got.Data.(metricdata.Sum[int64])
		if !ok {
			t.Errorf("%s is a %T, want an int64 sum", c.name, got.Data)
			continue
		}
		if !sum.IsMonotonic {
			t.Errorf("%s is not monotonic, so it is not a counter", c.name)
		}
	}
	for _, name := range []string{"sandbox.runtime.duration", "sandbox.reconcile.duration"} {
		got := collected(t, reader, name)
		if got.Unit != "s" {
			t.Errorf("%s unit = %q, want %q", name, got.Unit, "s")
		}
		if _, ok := got.Data.(metricdata.Histogram[float64]); !ok {
			t.Errorf("%s is a %T, want a float64 histogram", name, got.Data)
		}
	}
}

// TestOutcomeOf checks that an error maps to the outcome label ok, canceled,
// internal or its sentinel's name, wrapped or not, with a fixed precedence when
// it matches several.
func TestOutcomeOf(t *testing.T) {
	sentinels := map[string]error{
		"ErrSandboxNotFound":       sandbox.ErrSandboxNotFound,
		"ErrCommandNotFound":       sandbox.ErrCommandNotFound,
		"ErrStateConflict":         sandbox.ErrStateConflict,
		"ErrCommandsRunning":       sandbox.ErrCommandsRunning,
		"ErrSandboxBusy":           sandbox.ErrSandboxBusy,
		"ErrIdempotencyConflict":   sandbox.ErrIdempotencyConflict,
		"ErrQuotaExceeded":         sandbox.ErrQuotaExceeded,
		"ErrCapacityExceeded":      sandbox.ErrCapacityExceeded,
		"ErrImageNotAllowed":       sandbox.ErrImageNotAllowed,
		"ErrImageUnusable":         sandbox.ErrImageUnusable,
		"ErrMountNotAllowed":       sandbox.ErrMountNotAllowed,
		"ErrInvalidRequest":        sandbox.ErrInvalidRequest,
		"ErrFileNotFound":          sandbox.ErrFileNotFound,
		"ErrSupervisorUnavailable": sandbox.ErrSupervisorUnavailable,
		"ErrRuntimeUnavailable":    sandbox.ErrRuntimeUnavailable,
		"ErrInvalidConfig":         sandbox.ErrInvalidConfig,
	}
	if len(sentinels) != len(sentinelOutcomes) {
		t.Fatalf("the test lists %d sentinels, outcomeOf knows %d", len(sentinels), len(sentinelOutcomes))
	}
	for name, err := range sentinels {
		if got := outcomeOf(err); got != name {
			t.Errorf("outcomeOf(%s) = %q, want %q", name, got, name)
		}
		wrapped := fmt.Errorf("while doing x: %w", err)
		if got := outcomeOf(wrapped); got != name {
			t.Errorf("outcomeOf(wrapped %s) = %q, want %q", name, got, name)
		}
	}

	cases := []struct {
		name string
		err  error
		want string
	}{
		{"nil", nil, "ok"},
		{"canceled", context.Canceled, "canceled"},
		{"wrapped canceled", fmt.Errorf("x: %w", context.Canceled), "canceled"},
		{"deadline", context.DeadlineExceeded, "canceled"},
		{"wrapped deadline", fmt.Errorf("x: %w", context.DeadlineExceeded), "canceled"},
		{"other", errors.New("boom"), "internal"},
		// An error that matches several takes the first in the fixed order: an
		// ended context, then the sentinels in the root package's order.
		{"canceled and sentinel", fmt.Errorf("%w: %w", sandbox.ErrRuntimeUnavailable, context.Canceled), "canceled"},
		{"two sentinels", fmt.Errorf("%w: %w", sandbox.ErrRuntimeUnavailable, sandbox.ErrSandboxBusy), "ErrSandboxBusy"},
		{"two sentinels, reversed", fmt.Errorf("%w: %w", sandbox.ErrSandboxBusy, sandbox.ErrRuntimeUnavailable), "ErrSandboxBusy"},
	}
	for _, c := range cases {
		if got := outcomeOf(c.err); got != c.want {
			t.Errorf("%s: outcomeOf = %q, want %q", c.name, got, c.want)
		}
	}
}

// managerWithMeter returns a manager that records to a manual reader and reads
// time from a manual clock.
func managerWithMeter(t *testing.T) (*manager, *sdkmetric.ManualReader, *clocktest.Manual) {
	t.Helper()
	reader, meter := readerFor(t)
	clk := clocktest.New(time.Unix(1_700_000_000, 0))
	m, err := newManager(deps{Dialect: db.SQLite, Clock: clk, Meter: meter})
	if err != nil {
		t.Fatalf("newManager: %v", err)
	}
	return m, reader, clk
}

func wantAttributes(t *testing.T, got attribute.Set, want ...attribute.KeyValue) {
	t.Helper()
	if got.Len() != len(want) {
		t.Errorf("attributes = %v, want exactly %v", got.ToSlice(), want)
	}
	for _, kv := range want {
		if v, ok := got.Value(kv.Key); !ok || v != kv.Value {
			t.Errorf("attribute %s = %v (present %v), want %v", kv.Key, v, ok, kv.Value)
		}
	}
}

// TestRecordOperation checks that operation counts are grouped by operation and
// outcome label.
func TestRecordOperation(t *testing.T) {
	m, reader, _ := managerWithMeter(t)
	ctx := context.Background()
	m.recordOperation(ctx, "Create", nil)
	m.recordOperation(ctx, "Create", nil)
	m.recordOperation(ctx, "Destroy", fmt.Errorf("x: %w", sandbox.ErrSandboxBusy))

	got := collected(t, reader, "sandbox.operations")
	sum, ok := got.Data.(metricdata.Sum[int64])
	if !ok {
		t.Fatalf("sandbox.operations is a %T, want an int64 sum", got.Data)
	}
	if len(sum.DataPoints) != 2 {
		t.Fatalf("got %d data points, want 2: %+v", len(sum.DataPoints), sum.DataPoints)
	}
	for _, p := range sum.DataPoints {
		op, _ := p.Attributes.Value("operation")
		switch op.AsString() {
		case "Create":
			if p.Value != 2 {
				t.Errorf("Create count = %d, want 2", p.Value)
			}
			wantAttributes(t, p.Attributes, attribute.String("operation", "Create"), attribute.String("outcome", "ok"))
		case "Destroy":
			if p.Value != 1 {
				t.Errorf("Destroy count = %d, want 1", p.Value)
			}
			wantAttributes(t, p.Attributes, attribute.String("operation", "Destroy"),
				attribute.String("outcome", "ErrSandboxBusy"))
		default:
			t.Errorf("unexpected operation %q", op.AsString())
		}
	}
}

// TestRecordRuntime checks that the elapsed time of a runtime call is recorded
// in seconds under its operation and outcome.
func TestRecordRuntime(t *testing.T) {
	m, reader, clk := managerWithMeter(t)
	ctx := context.Background()
	start := clk.Now()
	clk.Advance(1500 * time.Millisecond)
	m.recordRuntime(ctx, "ensure", start, fmt.Errorf("x: %w", sandbox.ErrRuntimeUnavailable))

	got := collected(t, reader, "sandbox.runtime.duration")
	hist, ok := got.Data.(metricdata.Histogram[float64])
	if !ok {
		t.Fatalf("sandbox.runtime.duration is a %T, want a float64 histogram", got.Data)
	}
	if got.Unit != "s" {
		t.Errorf("unit = %q, want s", got.Unit)
	}
	if len(hist.DataPoints) != 1 {
		t.Fatalf("got %d data points, want 1", len(hist.DataPoints))
	}
	p := hist.DataPoints[0]
	if p.Count != 1 || p.Sum != 1.5 {
		t.Errorf("count = %d, sum = %v, want one observation of 1.5 seconds", p.Count, p.Sum)
	}
	wantAttributes(t, p.Attributes, attribute.String("operation", "ensure"),
		attribute.String("outcome", "ErrRuntimeUnavailable"))
}

// TestRecordCommandsFinished checks that finished commands are counted per
// reason and summed across calls, and that a zero count records nothing.
func TestRecordCommandsFinished(t *testing.T) {
	m, reader, _ := managerWithMeter(t)
	ctx := context.Background()
	m.recordCommandsFinished(ctx, sandbox.ReasonDestroyed, 3)
	m.recordCommandsFinished(ctx, sandbox.ReasonDestroyed, 2)
	m.recordCommandsFinished(ctx, sandbox.ReasonLost, 1)
	m.recordCommandsFinished(ctx, sandbox.ReasonExited, 0)

	got := collected(t, reader, "sandbox.commands.finished")
	sum, ok := got.Data.(metricdata.Sum[int64])
	if !ok {
		t.Fatalf("sandbox.commands.finished is a %T, want an int64 sum", got.Data)
	}
	if got.Unit != "{command}" {
		t.Errorf("unit = %q, want {command}", got.Unit)
	}
	if len(sum.DataPoints) != 2 {
		t.Fatalf("got %d data points, want 2 (a zero count records none): %+v", len(sum.DataPoints), sum.DataPoints)
	}
	for _, p := range sum.DataPoints {
		reason, _ := p.Attributes.Value("reason")
		switch reason.AsString() {
		case "destroyed":
			if p.Value != 5 {
				t.Errorf("destroyed count = %d, want 5", p.Value)
			}
		case "lost":
			if p.Value != 1 {
				t.Errorf("lost count = %d, want 1", p.Value)
			}
		default:
			t.Errorf("unexpected reason %q", reason.AsString())
		}
		wantAttributes(t, p.Attributes, attribute.String("reason", reason.AsString()))
	}
}
