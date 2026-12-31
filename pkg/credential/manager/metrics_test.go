package manager

import (
	"context"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/metric/noop"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/vislake/speed/pkg/clock/clocktest"
	"github.com/vislake/speed/pkg/db"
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
		for _, got := range scope.Metrics {
			if got.Name == name {
				return got
			}
		}
	}
	t.Fatalf("no metric named %s was collected", name)
	return metricdata.Metrics{}
}

// TestInstrumentsWithoutMeter checks that a manager built without a meter can
// record every metric without panicking, and that a no-op meter yields the full
// set of instruments.
func TestInstrumentsWithoutMeter(t *testing.T) {
	m, err := newManager(deps{Dialect: db.SQLite, BlindIndex: testBlindIndex})
	if err != nil {
		t.Fatalf("newManager: %v", err)
	}
	ctx := context.Background()
	m.recordRenewal(ctx, "oauth", renewalOK, m.clock.Now())
	m.recordRefresh(ctx, "claude", "ok")
	m.recordSignature(ctx, "ssh-key", "ok")

	in, err := newInstruments(noop.NewMeterProvider().Meter(meterName))
	if err != nil {
		t.Fatalf("newInstruments with a no-op meter: %v", err)
	}
	if in.renewals == nil || in.refreshes == nil || in.signatures == nil || in.renewalDuration == nil {
		t.Errorf("instruments are not all built: %+v", in)
	}
}

// TestInstrumentNames checks the published names, units and kinds: three
// monotonic counters and one histogram in seconds. The three gauges are only
// named here; registerGauges registers them.
func TestInstrumentNames(t *testing.T) {
	reader, meter := readerFor(t)
	in, err := newInstruments(meter)
	if err != nil {
		t.Fatalf("newInstruments: %v", err)
	}
	ctx := context.Background()
	in.renewals.Add(ctx, 1)
	in.refreshes.Add(ctx, 1)
	in.signatures.Add(ctx, 1)
	in.renewalDuration.Record(ctx, 1)

	counters := []struct{ name, unit string }{
		{"credential.renewals", "{renewal}"},
		{"credential.refreshes", "{refresh}"},
		{"credential.signatures", "{signature}"},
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
	duration := collected(t, reader, "credential.renewal.duration")
	if duration.Unit != "s" {
		t.Errorf("credential.renewal.duration unit = %q, want %q", duration.Unit, "s")
	}
	if _, ok := duration.Data.(metricdata.Histogram[float64]); !ok {
		t.Errorf("credential.renewal.duration is a %T, want a float64 histogram", duration.Data)
	}

	gauges := map[string]string{
		credentialsGauge:        "credential.credentials",
		holdersGauge:            "credential.holders",
		revocationsPendingGauge: "credential.revocations.pending",
	}
	for got, want := range gauges {
		if got != want {
			t.Errorf("gauge name = %q, want %q", got, want)
		}
	}
	outcomes := map[string]string{
		renewalOK: "ok", renewalRetry: "retry", renewalRejected: "rejected", renewalBadParams: "bad-params",
	}
	for got, want := range outcomes {
		if got != want {
			t.Errorf("renewal outcome = %q, want %q", got, want)
		}
	}
}

// managerWithMeter returns a manager that records to a manual reader and reads
// time from a manual clock.
func managerWithMeter(t *testing.T) (*manager, *sdkmetric.ManualReader, *clocktest.Manual) {
	t.Helper()
	reader, meter := readerFor(t)
	clk := clocktest.New(time.Unix(1_700_000_000, 0))
	m, err := newManager(deps{Dialect: db.SQLite, BlindIndex: testBlindIndex, Clock: clk, Meter: meter})
	if err != nil {
		t.Fatalf("newManager: %v", err)
	}
	return m, reader, clk
}

func wantAttributes(t *testing.T, got attribute.Set, want ...attribute.KeyValue) {
	t.Helper()
	if got.Len() != len(want) {
		t.Errorf("attributes = %v, want %v", got.ToSlice(), want)
		return
	}
	for _, kv := range want {
		value, ok := got.Value(kv.Key)
		if !ok || value != kv.Value {
			t.Errorf("attribute %s = %v (present %v), want %v", kv.Key, value, ok, kv.Value)
		}
	}
}

// counterPoints returns the data points of the int64 counter name.
func counterPoints(t *testing.T, reader *sdkmetric.ManualReader, name string) []metricdata.DataPoint[int64] {
	t.Helper()
	sum, ok := collected(t, reader, name).Data.(metricdata.Sum[int64])
	if !ok {
		t.Fatalf("%s is not an int64 sum", name)
	}
	return sum.DataPoints
}

func TestRecordRenewal(t *testing.T) {
	m, reader, clk := managerWithMeter(t)
	ctx := context.Background()
	start := clk.Now()
	clk.Advance(1500 * time.Millisecond)
	m.recordRenewal(ctx, "oauth", renewalOK, start)
	m.recordRenewal(ctx, "oauth", renewalRetry, clk.Now())

	points := counterPoints(t, reader, "credential.renewals")
	if len(points) != 2 {
		t.Fatalf("credential.renewals has %d data points, want 2: %+v", len(points), points)
	}
	byOutcome := map[string]int64{}
	for _, p := range points {
		outcome, _ := p.Attributes.Value(outcomeAttribute)
		byOutcome[outcome.AsString()] = p.Value
		if kind, _ := p.Attributes.Value(kindAttribute); kind.AsString() != "oauth" {
			t.Errorf("kind attribute = %q, want oauth", kind.AsString())
		}
		if p.Attributes.Len() != 2 {
			t.Errorf("attributes = %v, want kind and outcome only", p.Attributes.ToSlice())
		}
	}
	if byOutcome[renewalOK] != 1 || byOutcome[renewalRetry] != 1 {
		t.Errorf("counts by outcome = %v, want one ok and one retry", byOutcome)
	}

	hist, ok := collected(t, reader, "credential.renewal.duration").Data.(metricdata.Histogram[float64])
	if !ok {
		t.Fatal("credential.renewal.duration is not a float64 histogram")
	}
	if len(hist.DataPoints) != 1 {
		t.Fatalf("duration has %d data points, want 1", len(hist.DataPoints))
	}
	point := hist.DataPoints[0]
	wantAttributes(t, point.Attributes, attribute.String(kindAttribute, "oauth"))
	if point.Count != 2 || point.Sum != 1.5 {
		t.Errorf("duration count = %d, sum = %v; want 2 and 1.5 (1.5 s and 0 s on the fake clock)", point.Count, point.Sum)
	}
}

func TestRecordRefresh(t *testing.T) {
	m, reader, _ := managerWithMeter(t)
	m.recordRefresh(context.Background(), "claude-code", "ok")
	m.recordRefresh(context.Background(), "claude-code", "ok")

	points := counterPoints(t, reader, "credential.refreshes")
	if len(points) != 1 {
		t.Fatalf("credential.refreshes has %d data points, want 1", len(points))
	}
	wantAttributes(t, points[0].Attributes, attribute.String(kindAttribute, "claude-code"), attribute.String(outcomeAttribute, "ok"))
	if points[0].Value != 2 {
		t.Errorf("count = %d, want 2", points[0].Value)
	}
}

func TestRecordSignature(t *testing.T) {
	m, reader, _ := managerWithMeter(t)
	m.recordSignature(context.Background(), "ssh-key", "ok")
	m.recordSignature(context.Background(), "ssh-agent", "failed")

	points := counterPoints(t, reader, "credential.signatures")
	if len(points) != 2 {
		t.Fatalf("credential.signatures has %d data points, want 2", len(points))
	}
	seen := map[string]string{}
	for _, p := range points {
		kind, _ := p.Attributes.Value(kindAttribute)
		outcome, _ := p.Attributes.Value(outcomeAttribute)
		seen[kind.AsString()] = outcome.AsString()
		if p.Value != 1 {
			t.Errorf("count of %s = %d, want 1", kind.AsString(), p.Value)
		}
	}
	if seen["ssh-key"] != "ok" || seen["ssh-agent"] != "failed" {
		t.Errorf("outcomes by kind = %v", seen)
	}
}
