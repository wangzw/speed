package manager

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/db"
)

// gaugeOtherTenant is the second tenant the gauge cases count across.
const gaugeOtherTenant = "beta"

// gaugeNames are the published names of the three gauges.
var gaugeNames = []string{"credential.credentials", "credential.holders", "credential.revocations.pending"}

// gaugeRig returns a renewRig whose gauges are registered on a meter that a
// manual reader reads, the reader and the registration.
func gaugeRig(t *testing.T, e engine) (*renewRig, *sdkmetric.ManualReader, metric.Meter, metric.Registration) {
	t.Helper()
	r := newRenewRig(t, e)
	reader, meter := readerFor(t)
	registration, err := r.m.registerGauges(meter)
	if err != nil || registration == nil {
		t.Fatalf("registerGauges = %v, %v; want a registration and nil", registration, err)
	}
	return r, reader, meter, registration
}

// gaugePoints collects reader and returns the points of each gauge it holds,
// keyed by the encoded attributes. A gauge that observed nothing is absent.
// It fails the case when a gauge is not an int64 gauge.
func gaugePoints(t *testing.T, reader *sdkmetric.ManualReader) map[string]map[string]int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("collecting metrics: %v", err)
	}
	out := map[string]map[string]int64{}
	for _, scope := range rm.ScopeMetrics {
		for _, got := range scope.Metrics {
			if !slices.Contains(gaugeNames, got.Name) {
				continue
			}
			gauge, ok := got.Data.(metricdata.Gauge[int64])
			if !ok {
				t.Errorf("%s is a %T, want an int64 gauge", got.Name, got.Data)
				continue
			}
			points := map[string]int64{}
			for _, dp := range gauge.DataPoints {
				points[dp.Attributes.Encoded(attribute.DefaultEncoder())] = dp.Value
			}
			out[got.Name] = points
		}
	}
	return out
}

// TestRegisterGaugesWithoutMeter checks that a nil meter registers nothing.
func TestRegisterGaugesWithoutMeter(t *testing.T) {
	m, err := newManager(deps{Dialect: db.SQLite, BlindIndex: testBlindIndex})
	if err != nil {
		t.Fatalf("newManager: %v", err)
	}
	registration, err := m.registerGauges(nil)
	if registration != nil || err != nil {
		t.Errorf("registerGauges(nil) = %v, %v; want nil, nil", registration, err)
	}
}

// TestRegisterGaugesReportCounts checks the three gauges' names, kinds and
// attributes, and that they count the rows of both tenants: credentials by
// form, state and each unavailable reason, a signing credential whose Signer
// cannot sign as provider-missing, holders by kind, and only the revocations
// marked must-revoke. A later collection reads the rows again.
func TestRegisterGaugesReportCounts(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		r, reader, _, _ := gaugeRig(t, e)
		r.enter(t, gaugeOtherTenant)
		r.signer.availableFn = func(_ context.Context, _ credential.Support, state map[string][]byte) (credential.Reason, bool) {
			return "", string(state["refresh"]) != "sign-off"
		}
		seeds := map[string]struct {
			tenant string
			kind   string
			change func(*credentialRow)
		}{
			"ok-1":     {renewTenant, renewSharedKind, nil},
			"ok-2":     {renewTenant, renewPerHolderKind, nil},
			"ok-3":     {gaugeOtherTenant, renewSharedKind, nil},
			"empty":    {renewTenant, renewSharedKind, func(c *credentialRow) { c.State = string(credential.StateEmpty) }},
			"invalid":  {renewTenant, renewSharedKind, func(c *credentialRow) { c.State = string(credential.StateInvalid) }},
			"off":      {renewTenant, renewSharedKind, func(c *credentialRow) { c.Disabled = true }},
			"off-acct": {gaugeOtherTenant, renewStaticKind, func(c *credentialRow) { c.Disabled, c.AccountDisabled = true, true }},
			"acct":     {renewTenant, renewSharedKind, func(c *credentialRow) { c.AccountDisabled = true }},
			"susp":     {renewTenant, renewSharedKind, func(c *credentialRow) { c.MembershipSuspended = true }},
			"gone":     {renewTenant, "gauge-gone-kind", nil},
			"noprov":   {renewTenant, renewSharedKind, func(c *credentialRow) { c.Provider = "gauge-unconfigured" }},
			"dir":      {renewTenant, renewDirKind, nil},
			"dir-b":    {gaugeOtherTenant, renewDirKind, nil},
			"sign-on":  {renewTenant, renewSigningKind, nil},
			"sign-off": {gaugeOtherTenant, renewSigningKind, nil},
		}
		for id, s := range seeds {
			r.seedCredential(t, s.tenant, id, s.kind, s.change)
		}
		roundSeedHolder(t, r, renewTenant, renewHolder, 0)
		roundSeedHolder(t, r, renewTenant, revokeOtherHolder, 0)
		roundSeedHolder(t, r, renewTenant, credential.Holder{Kind: "local", ID: "l-1"}, 0)
		roundSeedHolder(t, r, gaugeOtherTenant, renewHolder, 0)
		revokeSeed(t, r, renewTenant, "r1", "ok-1", renewHolder, nil)
		revokeSeed(t, r, renewTenant, "r2", "ok-1", revokeOtherHolder, nil)
		revokeSeed(t, r, renewTenant, "r3", "ok-1", roundIdleHolder, func(row *revocationRow) { row.MustRevoke = false })
		revokeSeed(t, r, gaugeOtherTenant, "r4", "ok-3", renewHolder, nil)

		got := gaugePoints(t, reader)
		want := map[string]map[string]int64{
			"credential.credentials": {
				"form=value,state=valid,unavailable=none":                 2 + 1,
				"form=value,state=empty,unavailable=none":                 1,
				"form=value,state=invalid,unavailable=none":               1,
				"form=value,state=valid,unavailable=disabled":             2,
				"form=value,state=valid,unavailable=account-disabled":     1,
				"form=value,state=valid,unavailable=membership-suspended": 1,
				"form=value,state=valid,unavailable=kind-missing":         1,
				"form=value,state=valid,unavailable=provider-missing":     1,
				"form=directory,state=valid,unavailable=none":             2,
				"form=signing,state=valid,unavailable=none":               1,
				"form=signing,state=valid,unavailable=provider-missing":   1,
			},
			"credential.holders":             {"kind=sandbox": 3, "kind=local": 1},
			"credential.revocations.pending": {"": 3},
		}
		for _, name := range gaugeNames {
			if !maps.Equal(got[name], want[name]) {
				t.Errorf("%s = %v, want %v", name, got[name], want[name])
			}
		}

		roundSeedHolder(t, r, gaugeOtherTenant, credential.Holder{Kind: "local", ID: "l-2"}, 0)
		if got := gaugePoints(t, reader)["credential.holders"]["kind=local"]; got != 2 {
			t.Errorf("credential.holders{kind=local} = %d after another holder, want 2", got)
		}
	})
}

// TestRegisterGaugesUnregister checks that a gauge observes nothing once its
// registration is undone.
func TestRegisterGaugesUnregister(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		r, reader, _, registration := gaugeRig(t, e)
		r.seedCredential(t, renewTenant, "ok-1", renewSharedKind, nil)
		roundSeedHolder(t, r, renewTenant, renewHolder, 0)
		before := gaugePoints(t, reader)
		for _, name := range gaugeNames {
			if _, ok := before[name]; !ok {
				t.Errorf("%s observed nothing while registered", name)
			}
		}
		if err := registration.Unregister(); err != nil {
			t.Fatalf("Unregister: %v", err)
		}
		after := gaugePoints(t, reader)
		for _, name := range gaugeNames {
			if points, ok := after[name]; ok {
				t.Errorf("%s observed %v after Unregister", name, points)
			}
		}
	})
}

// TestRegisterGaugesQueryFailure checks that a collection whose last read
// fails observes none of the three gauges, although the earlier reads
// succeeded, does not fail the collection, logs a Debug line with the cause
// and leaves the other instruments of the meter alone.
func TestRegisterGaugesQueryFailure(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		r, reader, meter, _ := gaugeRig(t, e)
		r.seedCredential(t, renewTenant, "ok-1", renewSharedKind, nil)
		roundSeedHolder(t, r, renewTenant, renewHolder, 0)
		counter, err := meter.Int64Counter("gauge-test.other")
		if err != nil {
			t.Fatalf("creating another instrument: %v", err)
		}
		counter.Add(t.Context(), 1)
		const cause = "gauge-test: the revocations cannot be read"
		err = r.m.db.Callback().Query().Before("gorm:query").Register("gauge-test:fail-revocations", func(tx *gorm.DB) {
			if tx.Statement.Table == revocationsTable {
				_ = tx.AddError(errors.New(cause))
			}
		})
		if err != nil {
			t.Fatalf("registering the failing read: %v", err)
		}

		var rm metricdata.ResourceMetrics
		if err = reader.Collect(context.Background(), &rm); err != nil {
			t.Fatalf("collecting metrics = %v, want nil", err)
		}
		other := false
		for _, scope := range rm.ScopeMetrics {
			for _, got := range scope.Metrics {
				if slices.Contains(gaugeNames, got.Name) {
					t.Errorf("%s was observed although the reads failed", got.Name)
				}
				other = other || got.Name == "gauge-test.other"
			}
		}
		if !other {
			t.Error("the other instrument of the meter was not collected")
		}
		if lines := r.logs.lines(slog.LevelDebug, "the gauges could not be read"); len(lines) != 1 || !strings.Contains(lines[0], cause) {
			t.Errorf("want one Debug line for the failed read, the log reads:\n%s", r.logs.buf.String())
		}
	})
}
