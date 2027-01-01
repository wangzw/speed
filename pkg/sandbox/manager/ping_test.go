package manager

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/vislake/speed/pkg/clock/clocktest"
	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/db"
	"github.com/vislake/speed/pkg/sandbox"
)

// pingFixture is a manager with neither a database nor a tenant catalog, so a Ping that read
// either would fail, over a fake runtime and a manual clock, logging at debug level and above.
type pingFixture struct {
	m        *manager
	runtime  *fakeRuntime
	tunables *fakeTunables
	manual   *clocktest.Manual
	logs     *bytes.Buffer
	reader   *sdkmetric.ManualReader
}

func newPingFixture(t *testing.T) *pingFixture {
	t.Helper()
	reader, meter := readerFor(t)
	f := &pingFixture{
		runtime: &fakeRuntime{}, tunables: newFakeTunables(), manual: clocktest.New(testEpoch),
		logs: &bytes.Buffer{}, reader: reader,
	}
	handler := slog.NewJSONHandler(&lockedWriter{w: f.logs}, &slog.HandlerOptions{Level: slog.LevelDebug})
	m, err := newManager(deps{
		Dialect: db.SQLite, Runtime: f.runtime, Tunables: f.tunables, Clock: f.manual, Meter: meter,
		Logger: slog.New(handler),
	})
	if err != nil {
		t.Fatalf("building the manager: %v", err)
	}
	f.m = m
	return f
}

// levels returns the level of each record written, in order.
func (f *pingFixture) levels(t *testing.T) []string {
	t.Helper()
	var out []string
	for line := range strings.Lines(f.logs.String()) {
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("a record is not JSON: %q", line)
		}
		out = append(out, fmt.Sprint(rec["level"]))
	}
	return out
}

// TestPingAnswersNilWhenTheBackendAnswers checks that Ping asks the backend once, answers nil,
// writes no record and counts the call under Ping and the backend call under ping.
func TestPingAnswersNilWhenTheBackendAnswers(t *testing.T) {
	f := newPingFixture(t)
	if err := f.m.Ping(t.Context()); err != nil {
		t.Fatalf("Ping = %v", err)
	}
	if n := len(f.runtime.pingCalls.all()); n != 1 {
		t.Errorf("the backend was pinged %d times, want once", n)
	}
	if f.logs.Len() != 0 {
		t.Errorf("a successful ping wrote %s", f.logs.String())
	}
	ops := collected(t, f.reader, "sandbox.operations").Data.(metricdata.Sum[int64])
	runtime := collected(t, f.reader, "sandbox.runtime.duration").Data.(metricdata.Histogram[float64])
	if len(ops.DataPoints) != 1 || len(runtime.DataPoints) != 1 {
		t.Fatalf("operations %+v, backend calls %+v; want one of each", ops.DataPoints, runtime.DataPoints)
	}
	for name, set := range map[string]attribute.Set{"Ping": ops.DataPoints[0].Attributes, "ping": runtime.DataPoints[0].Attributes} {
		op, _ := set.Value(operationAttribute)
		outcome, _ := set.Value(outcomeAttribute)
		if op.AsString() != name || outcome.AsString() != outcomeOK {
			t.Errorf("the point carries %v, want operation %s and outcome ok", set.ToSlice(), name)
		}
	}
}

// TestPingWrapsRuntimeUnavailable checks that a failed backend ping answers an error wrapping
// ErrRuntimeUnavailable and the backend's error, without a retry, and is logged at debug level only.
func TestPingWrapsRuntimeUnavailable(t *testing.T) {
	plain := errors.New("the daemon hung up")
	for _, fail := range []error{plain, fmt.Errorf("%w: ping: %w", sandbox.ErrRuntimeUnavailable, plain)} {
		f := newPingFixture(t)
		f.runtime.pingFn = func(context.Context) error { return fail }
		err := f.m.Ping(t.Context())
		if !errors.Is(err, sandbox.ErrRuntimeUnavailable) || !errors.Is(err, plain) {
			t.Errorf("%v: Ping = %v, want ErrRuntimeUnavailable with the backend's error", fail, err)
		}
		if n := len(f.runtime.pingCalls.all()); n != 1 {
			t.Errorf("%v: the backend was pinged %d times, want once", fail, n)
		}
		if got := f.levels(t); len(got) != 1 || got[0] != "DEBUG" {
			t.Errorf("%v: the records are at %v, want one at DEBUG: %s", fail, got, f.logs.String())
		}
	}
}

// TestPingEndsAtExecTimeout checks that a backend that does not answer ends the ping at the
// exec-timeout setting, not before, with ErrRuntimeUnavailable and no deadline of the caller's.
func TestPingEndsAtExecTimeout(t *testing.T) {
	f := newPingFixture(t)
	f.runtime.pingFn = func(ctx context.Context) error {
		<-ctx.Done()
		return fmt.Errorf("%w: ping: %w", sandbox.ErrRuntimeUnavailable, ctx.Err())
	}
	done := make(chan error, 1)
	go func() { done <- f.m.Ping(t.Context()) }()
	waitUntil(t, "the exec-timeout deadline", func() bool { return f.manual.Waiters() > 0 })
	f.manual.Advance(f.tunables.ExecTimeout - time.Millisecond)
	select {
	case err := <-done:
		t.Fatalf("Ping ended before exec-timeout: %v", err)
	default:
	}
	f.manual.Advance(time.Millisecond)
	var err error
	select {
	case err = <-done:
	case <-time.After(coretest.Scale(20 * time.Second)):
		t.Fatal("the ping did not end at exec-timeout")
	}
	if !errors.Is(err, sandbox.ErrRuntimeUnavailable) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		t.Errorf("Ping = %v, want ErrRuntimeUnavailable and neither a deadline nor a cancellation", err)
	}
}

// TestPingNeedsNoTenant checks that Ping succeeds under a context that carries no tenant.
func TestPingNeedsNoTenant(t *testing.T) {
	f := newPingFixture(t)
	if err := f.m.Ping(context.Background()); err != nil {
		t.Fatalf("Ping without a tenant = %v", err)
	}
	if n := len(f.runtime.pingCalls.all()); n != 1 {
		t.Errorf("the backend was pinged %d times, want once", n)
	}
}

// TestPingWrapsTheEndedContext checks that a ping whose context ended answers an error wrapping
// both the context's error and ErrRuntimeUnavailable, even when the backend returned the context's
// error alone.
func TestPingWrapsTheEndedContext(t *testing.T) {
	f := newPingFixture(t)
	f.runtime.pingFn = func(ctx context.Context) error { return fmt.Errorf("ping: %w", ctx.Err()) }
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := f.m.Ping(ctx); !errors.Is(err, context.Canceled) || !errors.Is(err, sandbox.ErrRuntimeUnavailable) {
		t.Errorf("Ping = %v, want context.Canceled and ErrRuntimeUnavailable", err)
	}
}
