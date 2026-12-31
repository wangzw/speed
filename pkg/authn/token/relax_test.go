package token

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/vislake/speed/pkg/audit"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/event"
	"github.com/vislake/speed/pkg/settings"
)

// watched are the settings this module watches, with the direction each relaxes in,
// named here rather than read from the table.
var watched = []struct {
	key    string
	before string
	after  string
}{
	{accessTTLPath, "10m0s", "20m0s"},
	{leewayPath, "30s", "60s"},
	{refreshIdleTTLPath, "168h0m0s", "200h0m0s"},
	{refreshGracePath, "0s", "30s"},
}

func feedChange(r *rig, change settings.Change) {
	feedChangeAt(r, "", change)
}

func feedChangeAt(r *rig, tenant string, change settings.Change) {
	_ = r.p.onSettingsChanged(context.Background(), event.Event{
		Type:     settings.ChangedEventType,
		TenantID: tenant,
		Payload:  change,
	})
}

// assertRelaxed holds the whole observable of one relaxing change: exactly one Warn
// naming the key and the direction, and exactly one audit row with the relaxed action.
func assertRelaxed(t *testing.T, r *rig, key string) {
	t.Helper()
	logs := r.logs.String()
	if n := strings.Count(logs, "level=WARN"); n != 1 {
		t.Fatalf("the log holds %d Warn lines, want 1:\n%s", n, logs)
	}
	if !strings.Contains(logs, "setting="+key) {
		t.Errorf("the Warn line does not name the setting %s:\n%s", key, logs)
	}
	if !strings.Contains(logs, "direction="+dirIncrease) {
		t.Errorf("the Warn line does not carry the direction %s:\n%s", dirIncrease, logs)
	}
	if len(r.audit.entries) != 1 {
		t.Fatalf("the audit holds %d rows, want 1", len(r.audit.entries))
	}
	entry := r.audit.entries[0]
	if entry.Action != relaxedAction || entry.Object != key || entry.Outcome != relaxedOutcome {
		t.Errorf("audit row = %+v, want the relaxed action on %s", entry, key)
	}
	if entry.Detail["change"] != dirIncrease {
		t.Errorf("the audit detail = %v, want change=%s", entry.Detail, dirIncrease)
	}
}

// TestEachWatchedSettingThatRelaxesWritesAWarnAndAnAuditRow holds that a relaxing
// move on every watched key writes one Warn and one audit row, and nothing else.
func TestEachWatchedSettingThatRelaxesWritesAWarnAndAnAuditRow(t *testing.T) {
	for _, c := range watched {
		t.Run(c.key, func(t *testing.T) {
			r := newRig(t)
			feedChange(r, settings.Change{Key: c.key, Old: c.before, New: c.after, Actor: "op"})
			assertRelaxed(t, r, c.key)
		})
	}
}

// TestATighteningOrUnwatchedChangeWritesNothing holds that a tightening, an unchanged
// value and an unwatched key all write nothing.
func TestATighteningOrUnwatchedChangeWritesNothing(t *testing.T) {
	r := newRig(t)
	for _, c := range watched {
		feedChange(r, settings.Change{Key: c.key, Old: c.after, New: c.before})
	}
	feedChange(r, settings.Change{Key: leewayPath, Old: "30s", New: "30s"})
	feedChange(r, settings.Change{Key: "authn.session.touch-interval", Old: "1m0s", New: "10m0s"})
	if len(r.audit.entries) != 0 {
		t.Errorf("a tightening, equal or unwatched change wrote audit rows: %+v", r.audit.entries)
	}
	if logs := r.logs.String(); strings.Contains(logs, "level=WARN") {
		t.Errorf("a tightening, equal or unwatched change wrote a Warn:\n%s", logs)
	}
}

// TestASensitiveChangeIsSkippedEntirely holds that a change with withheld values
// writes no Warn and no audit row even when it would relax.
func TestASensitiveChangeIsSkippedEntirely(t *testing.T) {
	r := newRig(t)
	feedChange(r, settings.Change{Key: accessTTLPath, Old: "10m0s", New: "20m0s", Sensitive: true})
	if len(r.audit.entries) != 0 {
		t.Errorf("a sensitive change wrote audit rows: %+v", r.audit.entries)
	}
	if logs := r.logs.String(); strings.Contains(logs, "level=WARN") {
		t.Errorf("a sensitive change wrote a Warn:\n%s", logs)
	}
}

// TestADeleteThatFallsBackToAMorePermissiveDefaultIsReported holds that a delete
// reversing to a default that checks less than the value it replaced is a relaxation.
func TestADeleteThatFallsBackToAMorePermissiveDefaultIsReported(t *testing.T) {
	r := newRig(t)
	feedChange(r, settings.Change{Key: leewayPath, Old: "0s", Deleted: true})
	assertRelaxed(t, r, leewayPath)
}

// TestAnAuditWriteFailureOfARelaxedChangeIsCounted holds that a failed audit write is
// counted on the audit-write-failures instrument and the change is still reported.
func TestAnAuditWriteFailureOfARelaxedChangeIsCounted(t *testing.T) {
	r := newRig(t)
	collected := r.tokenMeter()
	r.audit.err = errors.New("the audit is down")
	feedChange(r, settings.Change{Key: accessTTLPath, Old: "10m0s", New: "20m0s"})

	var rm metricdata.ResourceMetrics
	if err := collected.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("collecting: %v", err)
	}
	if got := auditFailurePoints(t, rm); got[false] != 1 {
		t.Errorf("the audit-failure counter reported %v, want one point with mandatory=false", got)
	}
}

type ctxAudit struct{ err error }

func (a ctxAudit) Record(ctx context.Context, _ audit.Entry) error { return cmp.Or(a.err, ctx.Err()) }

type countingCounter struct {
	metric.Int64Counter
	added int
}

func (c *countingCounter) Add(context.Context, int64, ...metric.AddOption) { c.added++ }

// TestACancelledRelaxationAuditWriteIsNoFailure checks that an audit write failed
// by a cancelled handler context is logged at Debug and not counted, while a
// deadline, a failing store and a cancellation error under a live context are
// still logged at Error and counted.
func TestACancelledRelaxationAuditWriteIsNoFailure(t *testing.T) {
	check := func(ctx context.Context, fail error, level string, counted int) {
		t.Helper()
		var logs strings.Builder
		counter := &countingCounter{}
		logger := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
		p := &product{logger: logger, audit: ctxAudit{fail}, meters: meters{auditFailures: counter}}
		change := settings.Change{Key: checkSessionPath, Old: "true", New: "false"}
		if err := p.onSettingsChanged(ctx, event.Event{Payload: change}); err != nil {
			t.Fatalf("onSettingsChanged: %v", err)
		}
		if out := logs.String(); strings.Count(out, "\n") != 2 || !strings.Contains(out, "level="+level) {
			t.Errorf("with %v and %v the log is not a Warn and one %s record:\n%s", ctx.Err(), fail, level, out)
		}
		if counter.added != counted {
			t.Errorf("with %v and %v the failure was counted %d times, want %d", ctx.Err(), fail, counter.added, counted)
		}
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	expired, stop := context.WithDeadline(context.Background(), time.Unix(0, 0))
	defer stop()
	check(cancelled, nil, "DEBUG", 0)
	check(expired, nil, "ERROR", 1)
	check(context.Background(), errors.New("the audit store is down"), "ERROR", 1)
	check(context.Background(), fmt.Errorf("a store call: %w", context.Canceled), "ERROR", 1)
}

// TestNoSettingsWatchWithoutAStore holds that without a settings store the bus
// carries the cache-clearing subscriptions alone and never the settings watch.
func TestNoSettingsWatchWithoutAStore(t *testing.T) {
	r := newRig(t)
	r.p.settings.store = nil
	if err := r.p.wire(core.New()); err != nil {
		t.Fatalf("wire: %v", err)
	}
	for _, typ := range r.bus.subscribedTypes() {
		if typ == settings.ChangedEventType {
			t.Errorf("the settings watch was subscribed without a settings store")
		}
	}
}

// TestNoSettingsWatchWithoutABus holds the other half of the guard: with no bus
// the module registers nothing at all.
func TestNoSettingsWatchWithoutABus(t *testing.T) {
	r := newRig(t)
	r.p.bus = nil
	if err := r.p.wire(core.New()); err != nil {
		t.Fatalf("wire: %v", err)
	}
	if got := r.bus.subscribedTypes(); len(got) != 0 {
		t.Errorf("surviving a wire with no bus, the bus carries %v, want none", got)
	}
}

// TestTheHandlerDoesNotPanicWithoutABusOrStore holds that the handler with neither
// a bus nor a store returns without panicking.
func TestTheHandlerDoesNotPanicWithoutABusOrStore(t *testing.T) {
	p := &product{logger: (&logBuffer{}).logger()}
	if err := p.onSettingsChanged(context.Background(), event.Event{
		Type:    settings.ChangedEventType,
		Payload: settings.Change{Key: accessTTLPath, Old: "10m0s", New: "20m0s"},
	}); err != nil {
		t.Errorf("onSettingsChanged without a bus or store = %v, want nil", err)
	}
}
