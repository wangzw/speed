package delivery

import (
	"context"
	"errors"
	"maps"
	"slices"
	"testing"

	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/metric/noop"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/db"
)

// bareDelivery builds a delivery with nothing but a dialect, so every seam is
// its default.
func bareDelivery(t *testing.T) *deliverer {
	t.Helper()
	d, err := newDelivery(deps{Dialect: db.SQLite})
	if err != nil {
		t.Fatalf("newDelivery: %v", err)
	}
	return d
}

// pendingPoints returns what the credential.deliveries.pending gauge reports,
// by carrier; the map is empty when the reader holds no point of it.
func pendingPoints(t *testing.T, reader *sdkmetric.ManualReader) map[string]int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("collecting metrics: %v", err)
	}
	points := map[string]int64{}
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != deliveriesPendingGauge {
				continue
			}
			gauge, ok := m.Data.(metricdata.Gauge[int64])
			if !ok {
				t.Fatalf("%s is a %T, want an int64 gauge", m.Name, m.Data)
			}
			for _, p := range gauge.DataPoints {
				points[labelsOf(p.Attributes)[carrierAttribute]] = p.Value
			}
		}
	}
	return points
}

// registered registers the gauge of f's delivery on a manual reader's meter
// and withdraws it when the case ends.
func (f *roundFixture) registered(t *testing.T) *sdkmetric.ManualReader {
	t.Helper()
	reader, meter := readerFor(t)
	registration, err := f.td.d.registerGauges(meter)
	if err != nil {
		t.Fatalf("registerGauges: %v", err)
	}
	if registration == nil {
		t.Fatal("registerGauges returned no registration for a meter")
	}
	t.Cleanup(func() {
		if err := registration.Unregister(); err != nil {
			t.Errorf("unregistering the gauge: %v", err)
		}
	})
	return reader
}

// TestPendingGaugeReportsPerCarrier checks that after a round the gauge
// reports, for each carrier, the environments the round found to need a
// convergence, a carrier with none included, through the real engine.
func TestPendingGaugeReportsPerCarrier(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newLivenessFixture(t, e, withCarriers(newFakeCarrier("alpha"), newFakeCarrier("beta")))
		f.register(t, tablesTestTenant)
		current := f.upToDate(t, 5)
		for _, tc := range []struct {
			kind, id string
			edit     func(*planRow)
		}{
			{"alpha", "a1", nil},
			{"alpha", "a2", nil},
			{"alpha", "a3", current},
			{"beta", "b1", current},
		} {
			f.seedPlan(t, tablesTestTenant, Environment{Kind: tc.kind, ID: tc.id}, tc.edit)
			f.serve(holder(tablesTestTenant, tc.kind, tc.id, 5))
		}
		reader := f.registered(t)

		if err := f.td.d.convergeRound(t.Context()); err != nil {
			t.Fatalf("convergeRound = %v, want nil", err)
		}
		want := map[string]int64{"alpha": 2, "beta": 0}
		if got := pendingPoints(t, reader); !maps.Equal(got, want) {
			t.Errorf("pending = %v, want %v", got, want)
		}
	})
}

// TestPendingGaugeDropsAfterConverge checks that once the environments have
// converged the next round reports zero for them.
func TestPendingGaugeDropsAfterConverge(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newRoundFixture(t, e)
		f.register(t, tablesTestTenant)
		f.tallying()
		for _, id := range []string{"e1", "e2"} {
			f.seedPlan(t, tablesTestTenant, Environment{Kind: fakeCarrierKind, ID: id}, nil)
			f.serve(holder(tablesTestTenant, fakeCarrierKind, id, 1))
		}
		reader := f.registered(t)

		if err := f.td.d.convergeRound(t.Context()); err != nil {
			t.Fatalf("convergeRound = %v, want nil", err)
		}
		if got, want := pendingPoints(t, reader), map[string]int64{fakeCarrierKind: 2}; !maps.Equal(got, want) {
			t.Fatalf("pending = %v, want %v", got, want)
		}

		converged := f.upToDate(t, 1)
		for _, id := range []string{"e1", "e2"} {
			row := f.planOf(t, tablesTestTenant, Environment{Kind: fakeCarrierKind, ID: id})
			converged(&row)
			if err := f.td.database.session(t).Model(&planRow{}).
				Where("tenant_id = ? AND kind = ? AND id = ?", tablesTestTenant, fakeCarrierKind, id).
				Updates(map[string]any{"converged": row.Converged, "config_digest": row.ConfigDigest}).Error; err != nil {
				t.Fatalf("recording the convergence of %s: %v", id, err)
			}
		}
		if err := f.td.d.convergeRound(t.Context()); err != nil {
			t.Fatalf("convergeRound = %v, want nil", err)
		}
		if got, want := pendingPoints(t, reader), map[string]int64{fakeCarrierKind: 0}; !maps.Equal(got, want) {
			t.Errorf("pending after the convergence = %v, want %v", got, want)
		}
	})
}

// TestPendingGaugeSilentBeforeFirstRound checks that the gauge reports nothing
// before a round has ended, after a round that failed, and when the converger
// keeps no tally.
func TestPendingGaugeSilentBeforeFirstRound(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newRoundFixture(t, e)
		f.register(t, tablesTestTenant)
		f.seedPlan(t, tablesTestTenant, Environment{Kind: fakeCarrierKind, ID: "e1"}, nil)
		f.serve(holder(tablesTestTenant, fakeCarrierKind, "e1", 1))
		reader := f.registered(t)

		if got := pendingPoints(t, reader); len(got) != 0 {
			t.Errorf("pending before any round = %v, want nothing", got)
		}
		if err := f.td.d.convergeRound(t.Context()); err != nil {
			t.Fatalf("convergeRound = %v, want nil", err)
		}
		if got := pendingPoints(t, reader); len(got) != 0 {
			t.Errorf("pending with a converger that keeps no tally = %v, want nothing", got)
		}

		f.tallying()
		serve := f.td.uses.sequencesFn
		f.td.uses.sequencesFn = func(context.Context, string, credential.Cursor, int) ([]credential.HolderSequence, credential.Cursor, error) {
			return nil, "", errors.New("the core is unavailable")
		}
		if err := f.td.d.convergeRound(t.Context()); err == nil {
			t.Fatal("convergeRound with failing sequences succeeded")
		}
		if got := pendingPoints(t, reader); len(got) != 0 {
			t.Errorf("pending after a failed round = %v, want nothing", got)
		}

		f.td.uses.sequencesFn = serve
		if err := f.td.d.convergeRound(t.Context()); err != nil {
			t.Fatalf("convergeRound = %v, want nil", err)
		}
		if got, want := pendingPoints(t, reader), map[string]int64{fakeCarrierKind: 1}; !maps.Equal(got, want) {
			t.Errorf("pending after a round = %v, want %v", got, want)
		}
	})
}

// TestRegisterGaugesNilMeter checks that without a meter nothing is registered.
func TestRegisterGaugesNilMeter(t *testing.T) {
	d := bareDelivery(t)
	registration, err := d.registerGauges(nil)
	if registration != nil || err != nil {
		t.Errorf("registerGauges(nil) = %v, %v, want nil, nil", registration, err)
	}
}

// failingMeter is a meter whose gauge or callback registration is refused.
type failingMeter struct {
	noop.Meter
	gaugeErr    error
	callbackErr error
}

func (m failingMeter) Int64ObservableGauge(name string, opts ...metric.Int64ObservableGaugeOption) (metric.Int64ObservableGauge, error) {
	if m.gaugeErr != nil {
		return nil, m.gaugeErr
	}
	return m.Meter.Int64ObservableGauge(name, opts...)
}

func (m failingMeter) RegisterCallback(f metric.Callback, instruments ...metric.Observable) (metric.Registration, error) {
	if m.callbackErr != nil {
		return nil, m.callbackErr
	}
	return m.Meter.RegisterCallback(f, instruments...)
}

// TestRegisterGaugesError checks that a refused gauge and a refused callback
// each answer an error that names the metric and wraps the cause.
func TestRegisterGaugesError(t *testing.T) {
	d := bareDelivery(t)
	refused := errors.New("the meter refused")
	for name, meter := range map[string]failingMeter{
		"gauge":    {gaugeErr: refused},
		"callback": {callbackErr: refused},
	} {
		t.Run(name, func(t *testing.T) {
			registration, err := d.registerGauges(meter)
			if registration != nil {
				t.Errorf("registerGauges returned the registration %v with an error", registration)
			}
			if !errors.Is(err, refused) {
				t.Fatalf("registerGauges = %v, want an error wrapping %v", err, refused)
			}
			if !containsAll(err.Error(), deliveriesPendingGauge) {
				t.Errorf("error %q does not name %s", err, deliveriesPendingGauge)
			}
		})
	}
}

// TestRoundBodiesRunUnderStart checks that the loops Start runs call the real
// round bodies through the real converger and holder queue: the convergence
// loop converges an environment that needs it at start and runs again once its
// interval has passed, the liveness loop asks the carrier once its interval has
// passed, a holder change wakes the queue loop whose drain converges another
// environment, the gauge reports what the convergence rounds counted, and Stop
// withdraws the gauge.
func TestRoundBodiesRunUnderStart(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		reader, meter := readerFor(t)
		f := newRoundFixture(t, e, withMeter(meter), withRealConstructors("newConverger", "newHolderQueue"))
		f.register(t, tablesTestTenant)
		td := f.td
		td.uses.setSequence(1)
		rounded := Environment{Kind: fakeCarrierKind, ID: "env-1"}
		queued := Environment{Kind: fakeCarrierKind, ID: "env-2"}
		for _, env := range []Environment{rounded, queued} {
			f.seedPlan(t, tablesTestTenant, env, nil)
			td.uses.setAlias(string(tablesTestTenant), env, "gh", fakeAlias{State: tokenState("t", 1)})
		}
		f.serve(holder(tablesTestTenant, fakeCarrierKind, rounded.ID, 1))
		written := func(env Environment) bool {
			return slices.ContainsFunc(td.carrier.writeFileCalls.all(), func(c fakeWriteCall) bool {
				return c.ID == env.ID && c.Path == "/f"
			})
		}

		p := &product{deliverer: td.d, meter: meter}
		t.Cleanup(func() {
			if err := p.stop(context.Background()); err != nil {
				t.Errorf("stopping the product: %v", err)
			}
		})
		if err := p.start(t.Context()); err != nil {
			t.Fatalf("start: %v", err)
		}

		startWaitFor(t, "the convergence round at start to write env-1", func() bool { return written(rounded) })
		startWaitFor(t, "the gauge to report the round", func() bool {
			return maps.Equal(pendingPoints(t, reader), map[string]int64{fakeCarrierKind: 1})
		})
		if n := td.carrier.statCalls.count(); n != 1 {
			t.Fatalf("the carrier was asked %d times before the liveness interval, want once, by the convergence", n)
		}

		td.manual.Advance(td.tunables.ConvergeInterval)
		startWaitFor(t, "the convergence round after its interval to find env-1 converged", func() bool {
			return maps.Equal(pendingPoints(t, reader), map[string]int64{fakeCarrierKind: 0})
		})
		asked := td.carrier.statCalls.count()
		td.manual.Advance(td.tunables.LivenessInterval - td.tunables.ConvergeInterval)
		startWaitFor(t, "the liveness round after its interval", func() bool { return td.carrier.statCalls.count() > asked })

		if written(queued) {
			t.Fatal("env-2 was written before its holder changed")
		}
		td.d.HolderChanged(t.Context(), string(tablesTestTenant), queued)
		startWaitFor(t, "the queue loop to converge env-2", func() bool { return written(queued) })

		if err := p.stop(t.Context()); err != nil {
			t.Fatalf("stop: %v", err)
		}
		if got := pendingPoints(t, reader); len(got) != 0 {
			t.Errorf("pending after Stop = %v, want nothing: the gauge is withdrawn", got)
		}
	})
}
