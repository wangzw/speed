package authorize

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/vislake/speed/pkg/audit"
	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/authntest"
	"github.com/vislake/speed/pkg/event"
	"github.com/vislake/speed/pkg/settings"
)

func captureLogger() (*slog.Logger, *bytes.Buffer) {
	buf := &bytes.Buffer{}
	return slog.New(slog.NewJSONHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug})), buf
}

type capturingAudit struct{ entries []audit.Entry }

func (a *capturingAudit) Record(_ context.Context, e audit.Entry) error {
	a.entries = append(a.entries, e)
	return nil
}

type brokenSettings struct{ settings.Store }

func (brokenSettings) Get(settings.Layer, string, any) error { return errors.New("the store is down") }

// A startup that already admits self-described clients writes a Warn.
func TestTheStartupWarnsWhenClientMetadataIsAlreadyTrue(t *testing.T) {
	logger, buf := captureLogger()
	p := &product{
		setting: newSettingReader(stubSettings{values: map[string]any{clientMetadataPath: true}}, logger),
		logger:  logger,
	}
	p.diagnose()

	output := buf.String()
	if !strings.Contains(output, "checks less than before") || !strings.Contains(output, clientMetadataPath) {
		t.Errorf("the startup wrote no relaxation Warn:\n%s", output)
	}
}

// A change to true writes a Warn and a best-effort audit row; a change to false,
// or one that was already true, writes neither.
func TestAChangeToTrueWarnsAndAudits(t *testing.T) {
	logger, buf := captureLogger()
	recorder := &capturingAudit{}
	p := &product{logger: logger, audit: recorder}

	if err := p.onSettingsChanged(context.Background(), event.Event{
		Payload: settings.Change{Key: clientMetadataPath, Old: "false", New: "true"},
	}); err != nil {
		t.Fatalf("onSettingsChanged: %v", err)
	}
	if !strings.Contains(buf.String(), "checks less than before") {
		t.Errorf("the change to true wrote no Warn:\n%s", buf.String())
	}
	if len(recorder.entries) != 1 || recorder.entries[0].Action != relaxedAction ||
		recorder.entries[0].Object != clientMetadataPath {
		t.Errorf("the audit saw %+v, want one %s row naming the key", recorder.entries, relaxedAction)
	}

	recorder.entries = nil
	buf.Reset()
	for _, change := range []settings.Change{
		{Key: clientMetadataPath, Old: "true", New: "false"},
		{Key: clientMetadataPath, Old: "true", New: "true"},
		{Key: clientMetadataPath, Old: "false", New: "true", Sensitive: true},
	} {
		if err := p.onSettingsChanged(context.Background(), event.Event{Payload: change}); err != nil {
			t.Fatalf("onSettingsChanged: %v", err)
		}
	}
	if len(recorder.entries) != 0 || buf.Len() != 0 {
		t.Errorf("a non-relaxing change was reported: audit %+v, log %s", recorder.entries, buf.String())
	}
}

// A failed read takes the declared default, false, and is reported at Error.
func TestAFailedClientMetadataReadFallsBackAndIsReported(t *testing.T) {
	logger, buf := captureLogger()
	p := &product{setting: newSettingReader(brokenSettings{}, logger)}
	if got := p.setting.clientMetadata(); got {
		t.Fatal("clientMetadata on a failed read = true, want the declared default false")
	}
	if !strings.Contains(buf.String(), "cannot be read") {
		t.Errorf("the failed read wrote no Error:\n%s", buf.String())
	}
}

type failingAudit struct{}

func (failingAudit) Record(context.Context, audit.Entry) error {
	return errors.New("the audit store is down")
}

// Every best-effort audit write that fails counts one mandatory=false failure.
func TestAFailedBestEffortAuditWriteCounts(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() {
		if err := provider.Shutdown(context.Background()); err != nil {
			t.Errorf("shutting the meter provider down: %v", err)
		}
	})
	m, err := newMeters(provider)
	if err != nil {
		t.Fatalf("creating the meters: %v", err)
	}
	logger, _ := captureLogger()
	p := &product{logger: logger, audit: failingAudit{}, meters: m}
	ctx := authntest.Context(t, context.Background(), authntest.WithSession("sess-1"))
	identity, ok := authn.FromContext(ctx)
	if !ok {
		t.Fatal("the context carries no identity")
	}

	p.reportRelaxation(ctx, clientMetadataPath, dirRelaxed)
	p.auditDecision(ctx, identity, "client-1", outcomeApproved, "")
	p.auditCodeReuse(ctx, "client-1", authn.SessionID("sess-1"))

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("collecting the metrics: %v", err)
	}
	points := map[bool]int64{}
	for _, scope := range rm.ScopeMetrics {
		for _, instrument := range scope.Metrics {
			if instrument.Name != auditFailuresInstrument {
				continue
			}
			sum, ok := instrument.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("%s is not an int64 counter", auditFailuresInstrument)
			}
			for _, point := range sum.DataPoints {
				mandatory, _ := point.Attributes.Value(attribute.Key(mandatoryAttribute))
				points[mandatory.AsBool()] += point.Value
			}
		}
	}
	if points[false] != 3 {
		t.Errorf("authn.audit.write-failures{mandatory=false} = %d, want 3", points[false])
	}
	if points[true] != 0 {
		t.Errorf("authn.audit.write-failures{mandatory=true} = %d, want none", points[true])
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
		p := &product{logger: logger, audit: ctxAudit{fail}, meters: &meters{auditFailures: counter}}
		change := settings.Change{Key: clientMetadataPath, Old: "false", New: "true"}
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

// The loopback switch, when on, is named at startup.
func TestTheLoopbackSwitchIsNamedAtStartup(t *testing.T) {
	logger, buf := captureLogger()
	p := &product{allowLoopback: true, setting: newSettingReader(nil, logger), logger: logger}
	p.diagnose()
	if !strings.Contains(buf.String(), allowLoopbackItem) {
		t.Errorf("the startup did not name the loopback switch:\n%s", buf.String())
	}
}
