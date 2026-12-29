package manager

import (
	"slices"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"gorm.io/gorm"
)

// gaugeValues returns the sandbox.sandboxes data points by state, and false
// when the gauge reported none.
func gaugeValues(t *testing.T, reader *sdkmetric.ManualReader) (map[string]int64, bool) {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(t.Context(), &rm); err != nil {
		t.Fatalf("collecting metrics: %v", err)
	}
	for _, scope := range rm.ScopeMetrics {
		for _, metric := range scope.Metrics {
			if metric.Name != sandboxesInstrument {
				continue
			}
			gauge, ok := metric.Data.(metricdata.Gauge[int64])
			if !ok {
				t.Fatalf("%s data is %T, want an int64 gauge", sandboxesInstrument, metric.Data)
			}
			if len(gauge.DataPoints) == 0 {
				return nil, false
			}
			values := make(map[string]int64)
			for _, point := range gauge.DataPoints {
				state, _ := point.Attributes.Value(attribute.Key(stateAttribute))
				values[state.AsString()] = point.Value
			}
			return values, true
		}
	}
	return nil, false
}

func wantGauge(t *testing.T, reader *sdkmetric.ManualReader, running, suspended, destroying int64) {
	t.Helper()
	got, ok := gaugeValues(t, reader)
	want := map[string]int64{gaugeStateRunning: running, gaugeStateSuspended: suspended, gaugeStateDestroying: destroying}
	if !ok || len(got) != len(want) {
		t.Fatalf("%s = %v (reported %v), want %v", sandboxesInstrument, got, ok, want)
	}
	for state, v := range want {
		if got[state] != v {
			t.Errorf("%s{state=%s} = %d, want %d", sandboxesInstrument, state, got[state], v)
		}
	}
}

// TestRegisterGaugesReportsLatestRound checks that the sandbox gauge reports
// nothing before the first round and then the running, suspended and destroying
// counts of the latest successful round, keeping them when a round fails.
func TestRegisterGaugesReportsLatestRound(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		h := newReconcileHarness(t, e)
		reader, meter := readerFor(t)
		if _, err := h.m.registerGauges(meter); err != nil {
			t.Fatalf("registerGauges: %v", err)
		}
		if values, ok := gaugeValues(t, reader); ok {
			t.Fatalf("before any round the gauge reported %v", values)
		}

		seedReconcileSandbox(t, h.testManager, tablesTestTenant, "run-a", rowStateRunning)
		seedReconcileSandbox(t, h.testManager, tablesTestTenant, "run-held", rowStateRunning)
		seedReconcileSandbox(t, h.testManager, tablesTestTenant, "sus-a", rowStateSuspended)
		seedReconcileSandbox(t, h.testManager, reconcileOtherTenant, "run-b", rowStateRunning)
		seedReconcileSandbox(t, h.testManager, reconcileOtherTenant, "dead-b", rowStateDestroyed)
		reconcileLeaseSandbox(t, h.testManager, tablesTestTenant, "run-held", time.Hour)
		reconcileObserving(h.testManager, []string{"run-a", "run-held", "run-b"}, "dead-b")

		if err := h.round(t); err != nil {
			t.Fatalf("first round: %v", err)
		}
		wantGauge(t, reader, 3, 1, 1)

		seedReconcileSandbox(t, h.testManager, reconcileOtherTenant, "sus-b", rowStateSuspended)
		seedReconcileSandbox(t, h.testManager, reconcileOtherTenant, "dead-c", rowStateDestroyed)
		reconcileObserving(h.testManager, []string{"run-a", "run-held", "run-b"}, "dead-b", "dead-c")
		if err := h.round(t); err != nil {
			t.Fatalf("second round: %v", err)
		}
		wantGauge(t, reader, 3, 2, 2)

		if err := h.seeded(t).Exec(`DROP TABLE ` + commandsTable).Error; err != nil {
			t.Fatalf("dropping the commands table: %v", err)
		}
		rejected := &reconcileSQLErrors{}
		h.m.db = h.m.db.Session(&gorm.Session{Logger: rejected})
		if err := h.round(t); err == nil {
			t.Fatal("a round that could not read the rows succeeded")
		}
		if got := rejected.failures(); len(got) != 1 {
			t.Errorf("the round failed %d statements, want 1, the read of the commands: %v", len(got), got)
		}
		wantGauge(t, reader, 3, 2, 2)
	})
}

// TestRegisterGaugesInstrument checks that the sandbox gauge carries the
// sandbox unit and one point per state: running, suspended and destroying.
func TestRegisterGaugesInstrument(t *testing.T) {
	m := &manager{}
	reader, meter := readerFor(t)
	if _, err := m.registerGauges(meter); err != nil {
		t.Fatalf("registerGauges: %v", err)
	}
	m.recon.setCounts(reconcileCounts{Running: 1})
	got := collected(t, reader, sandboxesInstrument)
	if got.Unit != "{sandbox}" {
		t.Errorf("unit = %q, want {sandbox}", got.Unit)
	}
	gauge, ok := got.Data.(metricdata.Gauge[int64])
	if !ok {
		t.Fatalf("data is %T, want an int64 gauge", got.Data)
	}
	var states []string
	for _, point := range gauge.DataPoints {
		state, _ := point.Attributes.Value(attribute.Key(stateAttribute))
		states = append(states, state.AsString())
	}
	slices.Sort(states)
	if want := []string{"destroying", "running", "suspended"}; !slices.Equal(states, want) {
		t.Errorf("state values = %v, want %v", states, want)
	}
}

// TestRegisterGaugesUnregister checks that unregistering the gauges stops the
// sandbox gauge from reporting.
func TestRegisterGaugesUnregister(t *testing.T) {
	m := &manager{}
	reader, meter := readerFor(t)
	registration, err := m.registerGauges(meter)
	if err != nil || registration == nil {
		t.Fatalf("registerGauges = %v, %v", registration, err)
	}
	m.recon.setCounts(reconcileCounts{Running: 2})
	wantGauge(t, reader, 2, 0, 0)
	if err = registration.Unregister(); err != nil {
		t.Fatalf("Unregister: %v", err)
	}
	if values, ok := gaugeValues(t, reader); ok {
		t.Errorf("after Unregister the gauge reported %v", values)
	}
}

// TestRegisterGaugesWithoutMeter checks that registering gauges without a meter
// does nothing and returns neither a registration nor an error.
func TestRegisterGaugesWithoutMeter(t *testing.T) {
	m := &manager{}
	registration, err := m.registerGauges(nil)
	if registration != nil || err != nil {
		t.Errorf("registerGauges(nil) = %v, %v, want nil, nil", registration, err)
	}
}
