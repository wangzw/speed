package delivery

import (
	"context"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/metric/noop"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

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
		for _, m := range scope.Metrics {
			if m.Name == name {
				return m
			}
		}
	}
	t.Fatalf("no metric named %s was collected", name)
	return metricdata.Metrics{}
}

// sumPoints returns the data points of an int64 counter.
func sumPoints(t *testing.T, m metricdata.Metrics) []metricdata.DataPoint[int64] {
	t.Helper()
	sum, ok := m.Data.(metricdata.Sum[int64])
	if !ok {
		t.Fatalf("%s is a %T, want an int64 sum", m.Name, m.Data)
	}
	return sum.DataPoints
}

// labelsOf returns the attributes of a data point as a map.
func labelsOf(set attribute.Set) map[string]string {
	labels := map[string]string{}
	for _, kv := range set.ToSlice() {
		labels[string(kv.Key)] = kv.Value.AsString()
	}
	return labels
}

// TestInstrumentsWithoutMeter checks that a delivery built without a meter can
// still record both counters without panicking, and that a no-op meter yields
// the full set of instruments.
func TestInstrumentsWithoutMeter(t *testing.T) {
	d, err := newDelivery(deps{Dialect: db.SQLite})
	if err != nil {
		t.Fatalf("newDelivery: %v", err)
	}
	ctx := context.Background()
	d.recordDelivery(ctx, "sandbox", "file", "ok")
	d.recordHelperRequest(ctx, "git-credential", "ok")

	in, err := newInstruments(noop.NewMeterProvider().Meter(meterName))
	if err != nil {
		t.Fatalf("newInstruments with a no-op meter: %v", err)
	}
	if in.deliveries == nil || in.helperRequests == nil {
		t.Errorf("instruments are not all built: %+v", in)
	}
}

// TestInstrumentNames checks the published metric names, units and kinds: two
// monotonic counters, and the name of the gauge another unit registers.
func TestInstrumentNames(t *testing.T) {
	reader, meter := readerFor(t)
	in, err := newInstruments(meter)
	if err != nil {
		t.Fatalf("newInstruments: %v", err)
	}
	ctx := context.Background()
	in.deliveries.Add(ctx, 1)
	in.helperRequests.Add(ctx, 1)

	counters := []struct{ name, unit string }{
		{"credential.deliveries", "{delivery}"},
		{"credential.helper.requests", "{request}"},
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
	if deliveriesPendingGauge != "credential.deliveries.pending" {
		t.Errorf("the pending gauge is named %q", deliveriesPendingGauge)
	}
}

// TestRecordDelivery checks that recordDelivery adds one to the counter under
// the carrier, form and outcome it is given, and to nothing else.
func TestRecordDelivery(t *testing.T) {
	reader, meter := readerFor(t)
	d, err := newDelivery(deps{Dialect: db.SQLite, Meter: meter})
	if err != nil {
		t.Fatalf("newDelivery: %v", err)
	}
	ctx := context.Background()
	d.recordDelivery(ctx, "sandbox", "file", "ok")
	d.recordDelivery(ctx, "sandbox", "file", "ok")
	d.recordDelivery(ctx, "local", "helper", "failed")

	got := map[string]int64{}
	for _, p := range sumPoints(t, collected(t, reader, deliveriesInstrument)) {
		l := labelsOf(p.Attributes)
		if len(l) != 3 {
			t.Errorf("a data point has the labels %v, want carrier, form and outcome", l)
		}
		got[l["carrier"]+"/"+l["form"]+"/"+l["outcome"]] = p.Value
	}
	want := map[string]int64{"sandbox/file/ok": 2, "local/helper/failed": 1}
	if len(got) != len(want) {
		t.Errorf("counted %v, want %v", got, want)
	}
	for key, n := range want {
		if got[key] != n {
			t.Errorf("%s counted %d, want %d", key, got[key], n)
		}
	}
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("collecting metrics: %v", err)
	}
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name == helperRequestsInstrument && len(sumPoints(t, m)) != 0 {
				t.Errorf("recording a delivery counted %s", m.Name)
			}
		}
	}
}

// TestRecordHelperRequest checks that recordHelperRequest adds one to the
// counter under the protocol and outcome it is given.
func TestRecordHelperRequest(t *testing.T) {
	reader, meter := readerFor(t)
	d, err := newDelivery(deps{Dialect: db.SQLite, Meter: meter})
	if err != nil {
		t.Fatalf("newDelivery: %v", err)
	}
	ctx := context.Background()
	d.recordHelperRequest(ctx, "git-credential", "given")
	d.recordHelperRequest(ctx, "git-credential", "given")
	d.recordHelperRequest(ctx, "ssh-agent", "none")

	got := map[string]int64{}
	for _, p := range sumPoints(t, collected(t, reader, helperRequestsInstrument)) {
		l := labelsOf(p.Attributes)
		if len(l) != 2 {
			t.Errorf("a data point has the labels %v, want protocol and outcome", l)
		}
		got[l["protocol"]+"/"+l["outcome"]] = p.Value
	}
	want := map[string]int64{"git-credential/given": 2, "ssh-agent/none": 1}
	if len(got) != len(want) {
		t.Errorf("counted %v, want %v", got, want)
	}
	for key, n := range want {
		if got[key] != n {
			t.Errorf("%s counted %d, want %d", key, got[key], n)
		}
	}
}
