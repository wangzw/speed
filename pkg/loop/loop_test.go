package loop

import (
	"context"
	"errors"
	"log/slog"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/clock/clocktest"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/log"
	"github.com/vislake/speed/pkg/quiesce"
	"github.com/vislake/speed/pkg/quiesce/quiescetest"
)

// TestStartRunAtStartRunsWithoutAdvancingTheClock checks that RunAtStart runs once as soon as Start is called.
func TestStartRunAtStartRunsWithoutAdvancingTheClock(t *testing.T) {
	starts := make(chan struct{}, 4)
	l, m := newManualLoop(t, func(context.Context) error {
		starts <- struct{}{}
		return nil
	}, Options{RunAtStart: true})
	l.Start(context.Background())
	waitValue(t, starts, "the run at start")
	settleLoop(t, l)
	assertNoValue(t, starts, "a second run")
	if err := l.Stop(context.Background()); err != nil {
		t.Fatalf("Stop returned %v, want nil", err)
	}
	if got := m.Waiters(); got != 0 {
		t.Fatalf("Waiters() = %d, want 0 after Stop", got)
	}
}

// TestStartWithoutRunAtStartWaitsForInterval checks that a loop without RunAtStart runs only when the interval elapses.
func TestStartWithoutRunAtStartWaitsForInterval(t *testing.T) {
	starts := make(chan struct{}, 4)
	l, m := newManualLoop(t, func(context.Context) error {
		starts <- struct{}{}
		return nil
	}, Options{Interval: 10 * time.Second})
	l.Start(context.Background())
	t.Cleanup(func() { _ = l.Stop(context.Background()) })
	settleLoop(t, l)
	m.Advance(10*time.Second - time.Nanosecond)
	settleLoop(t, l)
	assertNoValue(t, starts, "a run before the interval elapses")
	m.Advance(time.Nanosecond)
	waitValue(t, starts, "the run at the interval")
	settleLoop(t, l)
}

// TestIntervalDeadlineIsMeasuredFromTheRunStart checks that the next interval deadline is the previous run's start plus Interval.
func TestIntervalDeadlineIsMeasuredFromTheRunStart(t *testing.T) {
	starts := make(chan struct{}, 4)
	release := make(chan struct{})
	l, m := newManualLoop(t, func(context.Context) error {
		starts <- struct{}{}
		<-release
		return nil
	}, Options{Interval: 30 * time.Second})
	l.Start(context.Background())
	t.Cleanup(func() { _ = l.Stop(context.Background()) })
	m.Advance(30 * time.Second)
	waitValue(t, starts, "the first run")
	m.Advance(2 * time.Second)
	close(release)
	settleLoop(t, l)
	want := testStart().Add(60 * time.Second)
	requireDeadline(t, m, want)
	m.Advance(want.Sub(m.Now()))
	waitValue(t, starts, "the run at the next interval deadline")
	settleLoop(t, l)
}

// TestRunOverrunningTheIntervalIsFollowedByOneImmediateRun checks that a run held past several intervals causes one immediate run.
func TestRunOverrunningTheIntervalIsFollowedByOneImmediateRun(t *testing.T) {
	var runs atomic.Int64
	starts := make(chan struct{}, 8)
	release := make(chan struct{})
	l, m := newManualLoop(t, func(context.Context) error {
		n := runs.Add(1)
		starts <- struct{}{}
		if n == 1 {
			<-release
		}
		return nil
	}, Options{Interval: 10 * time.Second})
	l.Start(context.Background())
	t.Cleanup(func() { _ = l.Stop(context.Background()) })
	m.Advance(10 * time.Second)
	waitValue(t, starts, "the first run")
	m.Advance(35 * time.Second)
	close(release)
	waitValue(t, starts, "the immediate second run")
	settleLoop(t, l)
	assertNoValue(t, starts, "a catch-up run")
	if got := runs.Load(); got != 2 {
		t.Fatalf("runs = %d, want 2", got)
	}
	requireDeadline(t, m, testStart().Add(55*time.Second))
}

// secondRunQuietWindow is how long TestAtMostOneRunAtATime watches for a second run, not a wait for an event.
const secondRunQuietWindow = 100 * time.Millisecond

// TestAtMostOneRunAtATime checks that a wake arriving while a run is held does not start a second run before the first returns.
func TestAtMostOneRunAtATime(t *testing.T) {
	starts := make(chan struct{}, 8)
	release := make(chan struct{})
	var inFlight atomic.Int64
	var overlapped atomic.Bool
	l, _ := newManualLoop(t, func(context.Context) error {
		if inFlight.Add(1) > 1 {
			overlapped.Store(true)
		}
		starts <- struct{}{}
		if inFlight.Load() == 1 {
			<-release
		}
		inFlight.Add(-1)
		return nil
	}, Options{})
	l.Start(context.Background())
	t.Cleanup(func() { _ = l.Stop(context.Background()) })
	l.Wake()
	waitValue(t, starts, "the first run")
	l.Wake()
	select {
	case <-starts:
		close(release)
		t.Fatal("a second run started while the first was still in flight")
	case <-time.After(secondRunQuietWindow):
	}
	if overlapped.Load() {
		close(release)
		t.Fatal("two runs were in flight at once")
	}
	close(release)
	waitValue(t, starts, "the following run")
	settleLoop(t, l)
	if overlapped.Load() {
		t.Fatal("two runs were in flight at once")
	}
}

// TestWakeCoalescesWhileARunIsHeld checks that wakes during a held run produce exactly one following run.
func TestWakeCoalescesWhileARunIsHeld(t *testing.T) {
	starts := make(chan struct{}, 8)
	release := make(chan struct{})
	l, _ := newManualLoop(t, func(context.Context) error {
		starts <- struct{}{}
		<-release
		return nil
	}, Options{})
	l.Start(context.Background())
	t.Cleanup(func() { _ = l.Stop(context.Background()) })
	l.Wake()
	waitValue(t, starts, "the first run")
	l.Wake()
	l.Wake()
	l.Wake()
	if l.Quiescent() {
		t.Error("Quiescent() = true while a run is held and a wake is pending")
	}
	close(release)
	waitValue(t, starts, "the single following run")
	settleLoop(t, l)
	assertNoValue(t, starts, "a second following run")
}

// TestWakeFromInsideRunTriggersAnotherRun checks that a wake issued by the running function schedules one following run.
func TestWakeFromInsideRunTriggersAnotherRun(t *testing.T) {
	starts := make(chan struct{}, 8)
	var l *Loop
	var runs atomic.Int64
	l, _ = newManualLoop(t, func(context.Context) error {
		starts <- struct{}{}
		if runs.Add(1) == 1 {
			l.Wake()
		}
		return nil
	}, Options{})
	l.Start(context.Background())
	t.Cleanup(func() { _ = l.Stop(context.Background()) })
	l.Wake()
	waitValue(t, starts, "the first run")
	waitValue(t, starts, "the run triggered from inside the first")
	settleLoop(t, l)
	assertNoValue(t, starts, "a third run")
	if got := runs.Load(); got != 2 {
		t.Fatalf("runs = %d, want 2", got)
	}
}

// TestWakeBeforeStartAndAfterStopDoNothing checks that wakes outside a loop's lifetime produce no run.
func TestWakeBeforeStartAndAfterStopDoNothing(t *testing.T) {
	starts := make(chan struct{}, 4)
	l, m := newManualLoop(t, func(context.Context) error {
		starts <- struct{}{}
		return nil
	}, Options{})
	l.Wake()
	l.Start(context.Background())
	t.Cleanup(func() { _ = l.Stop(context.Background()) })
	settleLoop(t, l)
	assertNoValue(t, starts, "a run from a wake before Start")
	if err := l.Stop(context.Background()); err != nil {
		t.Fatalf("Stop returned %v, want nil", err)
	}
	l.Wake()
	assertNoValue(t, starts, "a run from a wake after Stop")
	if got := m.Waiters(); got != 0 {
		t.Fatalf("Waiters() = %d, want 0", got)
	}
}

// TestIntervalZeroRunsOnlyOnWakesAndRunAtStart checks that a zero interval leaves wakes and RunAtStart as the only triggers.
func TestIntervalZeroRunsOnlyOnWakesAndRunAtStart(t *testing.T) {
	starts := make(chan struct{}, 4)
	l, m := newManualLoop(t, func(context.Context) error {
		starts <- struct{}{}
		return nil
	}, Options{RunAtStart: true})
	l.Start(context.Background())
	t.Cleanup(func() { _ = l.Stop(context.Background()) })
	waitValue(t, starts, "the run at start")
	settleLoop(t, l)
	m.Advance(time.Hour)
	assertNoValue(t, starts, "a run on an interval with Interval zero")
	l.Wake()
	waitValue(t, starts, "the run from a wake")
	settleLoop(t, l)
	assertNoValue(t, starts, "a further run")
	if got := m.Waiters(); got != 0 {
		t.Fatalf("Waiters() = %d, want 0 with Interval zero", got)
	}
}

// TestBackoffDoublesAndCaps checks that consecutive failures back off exponentially up to MaxBackoff and a success returns to the interval.
func TestBackoffDoublesAndCaps(t *testing.T) {
	var calls atomic.Int64
	errBoom := errors.New("boom")
	l, m := newManualLoop(t, func(context.Context) error {
		if calls.Add(1) <= 4 {
			return errBoom
		}
		return nil
	}, Options{Interval: 60 * time.Second, MinBackoff: 5 * time.Second, MaxBackoff: 12 * time.Second})
	l.Start(context.Background())
	t.Cleanup(func() { _ = l.Stop(context.Background()) })

	m.Advance(60 * time.Second)
	settleLoop(t, l)
	requireDeadline(t, m, testStart().Add(65*time.Second))

	m.Advance(5 * time.Second)
	settleLoop(t, l)
	requireDeadline(t, m, testStart().Add(75*time.Second))

	m.Advance(10 * time.Second)
	settleLoop(t, l)
	requireDeadline(t, m, testStart().Add(87*time.Second))

	m.Advance(12 * time.Second)
	settleLoop(t, l)
	requireDeadline(t, m, testStart().Add(99*time.Second))

	m.Advance(12 * time.Second)
	settleLoop(t, l)
	if got := calls.Load(); got != 5 {
		t.Fatalf("calls = %d, want 5", got)
	}
	requireDeadline(t, m, testStart().Add(159*time.Second))
}

// TestBackoffReachesFourTimesMinBackoff checks that consecutive failures wait 5s, 10s, 20s, 40s and then stay at the 40s cap.
func TestBackoffReachesFourTimesMinBackoff(t *testing.T) {
	l, m := newManualLoop(t, func(context.Context) error {
		return errors.New("boom")
	}, Options{Interval: 100 * time.Second, MinBackoff: 5 * time.Second, MaxBackoff: 40 * time.Second})
	l.Start(context.Background())
	t.Cleanup(func() { _ = l.Stop(context.Background()) })
	m.Advance(100 * time.Second)
	settleLoop(t, l)
	requireDeadline(t, m, testStart().Add(105*time.Second))
	m.Advance(5 * time.Second)
	settleLoop(t, l)
	requireDeadline(t, m, testStart().Add(115*time.Second))
	m.Advance(10 * time.Second)
	settleLoop(t, l)
	requireDeadline(t, m, testStart().Add(135*time.Second))
	m.Advance(20 * time.Second)
	settleLoop(t, l)
	requireDeadline(t, m, testStart().Add(175*time.Second))
	m.Advance(40 * time.Second)
	settleLoop(t, l)
	requireDeadline(t, m, testStart().Add(215*time.Second))
}

// TestSuccessResetsFailureCount checks that a successful run resets the failure count so the next failure retries at MinBackoff.
func TestSuccessResetsFailureCount(t *testing.T) {
	var calls atomic.Int64
	errBoom := errors.New("boom")
	l, m := newManualLoop(t, func(context.Context) error {
		if calls.Add(1) == 2 {
			return nil
		}
		return errBoom
	}, Options{Interval: 100 * time.Second, MinBackoff: 5 * time.Second, MaxBackoff: 40 * time.Second})
	l.Start(context.Background())
	t.Cleanup(func() { _ = l.Stop(context.Background()) })
	m.Advance(100 * time.Second)
	settleLoop(t, l)
	requireDeadline(t, m, testStart().Add(105*time.Second))
	m.Advance(5 * time.Second)
	settleLoop(t, l)
	requireDeadline(t, m, testStart().Add(205*time.Second))
	m.Advance(100 * time.Second)
	settleLoop(t, l)
	requireDeadline(t, m, testStart().Add(210*time.Second))
	if got := calls.Load(); got != 3 {
		t.Fatalf("calls = %d, want 3", got)
	}
}

// TestBackoffDelayIsMeasuredFromTheFailedRunsReturn checks that a retry wait begins when the failed run returned.
func TestBackoffDelayIsMeasuredFromTheFailedRunsReturn(t *testing.T) {
	starts := make(chan struct{}, 4)
	release := make(chan struct{})
	var calls atomic.Int64
	l, m := newManualLoop(t, func(context.Context) error {
		starts <- struct{}{}
		if calls.Add(1) == 1 {
			<-release
		}
		return errors.New("boom")
	}, Options{Interval: 10 * time.Second, MinBackoff: 5 * time.Second, MaxBackoff: 20 * time.Second})
	l.Start(context.Background())
	t.Cleanup(func() { _ = l.Stop(context.Background()) })
	m.Advance(10 * time.Second)
	waitValue(t, starts, "the first run")
	m.Advance(3 * time.Second)
	close(release)
	settleLoop(t, l)
	requireDeadline(t, m, testStart().Add(18*time.Second))
}

// TestBackoffCapsWhenMinBackoffExceedsMaxBackoff checks that MinBackoff above MaxBackoff uses MaxBackoff as both the first delay and the cap.
func TestBackoffCapsWhenMinBackoffExceedsMaxBackoff(t *testing.T) {
	l, m := newManualLoop(t, func(context.Context) error {
		return errors.New("boom")
	}, Options{Interval: 10 * time.Second, MinBackoff: 20 * time.Second, MaxBackoff: 5 * time.Second})
	l.Start(context.Background())
	t.Cleanup(func() { _ = l.Stop(context.Background()) })
	m.Advance(10 * time.Second)
	settleLoop(t, l)
	requireDeadline(t, m, testStart().Add(15*time.Second))
	m.Advance(5 * time.Second)
	settleLoop(t, l)
	requireDeadline(t, m, testStart().Add(20*time.Second))
}

// TestBackoffOffWaitsForInterval checks that without backoff a failure keeps the interval schedule.
func TestBackoffOffWaitsForInterval(t *testing.T) {
	cases := []struct {
		name string
		opts Options
	}{
		{name: "both zero", opts: Options{Interval: 10 * time.Second}},
		{name: "only MinBackoff positive", opts: Options{Interval: 10 * time.Second, MinBackoff: 5 * time.Second}},
		{name: "only MaxBackoff positive", opts: Options{Interval: 10 * time.Second, MaxBackoff: 5 * time.Second}},
		{name: "negative MinBackoff", opts: Options{Interval: 10 * time.Second, MinBackoff: -time.Second, MaxBackoff: 5 * time.Second}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int64
			l, m := newManualLoop(t, func(context.Context) error {
				if calls.Add(1) == 1 {
					return errors.New("boom")
				}
				return nil
			}, tc.opts)
			l.Start(context.Background())
			t.Cleanup(func() { _ = l.Stop(context.Background()) })
			m.Advance(10 * time.Second)
			settleLoop(t, l)
			requireDeadline(t, m, testStart().Add(20*time.Second))
			m.Advance(10 * time.Second)
			settleLoop(t, l)
			if got := calls.Load(); got != 2 {
				t.Fatalf("calls = %d, want 2", got)
			}
			requireDeadline(t, m, testStart().Add(30*time.Second))
		})
	}
}

// TestWakeDuringBackoffWaitRunsImmediately checks that a wake ignores the backoff wait and runs at once.
func TestWakeDuringBackoffWaitRunsImmediately(t *testing.T) {
	var calls atomic.Int64
	l, m := newManualLoop(t, func(context.Context) error {
		if calls.Add(1) == 1 {
			return errors.New("boom")
		}
		return nil
	}, Options{Interval: 10 * time.Second, MinBackoff: 30 * time.Second, MaxBackoff: 60 * time.Second})
	l.Start(context.Background())
	t.Cleanup(func() { _ = l.Stop(context.Background()) })
	m.Advance(10 * time.Second)
	settleLoop(t, l)
	requireDeadline(t, m, testStart().Add(40*time.Second))
	l.Wake()
	settleLoop(t, l)
	if got := calls.Load(); got != 2 {
		t.Fatalf("calls = %d, want 2", got)
	}
	requireDeadline(t, m, testStart().Add(20*time.Second))
}

func panickingRun() {
	panic("boom")
}

// TestPanicIsRecoveredLoggedAndBacksOff checks that a panicking run is logged at Error with its stack, backs off and leaves the loop running.
func TestPanicIsRecoveredLoggedAndBacksOff(t *testing.T) {
	handler := &recordHandler{}
	var calls atomic.Int64
	starts := make(chan struct{}, 4)
	l, m := newManualLoop(t, func(context.Context) error {
		starts <- struct{}{}
		if calls.Add(1) == 1 {
			panickingRun()
		}
		return nil
	}, Options{Interval: 10 * time.Second, MinBackoff: 2 * time.Second, MaxBackoff: 8 * time.Second})
	l.Start(log.WithLogger(context.Background(), slog.New(handler)))
	t.Cleanup(func() { _ = l.Stop(context.Background()) })
	m.Advance(10 * time.Second)
	waitValue(t, starts, "the panicking run")
	settleLoop(t, l)
	requireDeadline(t, m, testStart().Add(12*time.Second))

	records := handler.snapshot()
	if len(records) != 1 {
		t.Fatalf("records = %v, want one record", records)
	}
	rec := records[0]
	if rec.level != slog.LevelError || rec.message != "loop: a run panicked" {
		t.Errorf("record = %s %q, want ERROR \"loop: a run panicked\"", rec.level, rec.message)
	}
	if got := rec.attrs["loop"].String(); got != "test-loop" {
		t.Errorf("loop attr = %q, want %q", got, "test-loop")
	}
	if got := rec.attrs["panic"].String(); got != "boom" {
		t.Errorf("panic attr = %q, want %q", got, "boom")
	}
	stack := rec.attrs["stack"].String()
	if stack == "" || !strings.Contains(stack, "panickingRun") {
		t.Errorf("stack attr = %q, want a stack naming panickingRun", stack)
	}
	if got := rec.attrs["failures"].Int64(); got != 1 {
		t.Errorf("failures attr = %d, want 1", got)
	}
	if got := rec.attrs["retry_in"].Duration(); got != 2*time.Second {
		t.Errorf("retry_in attr = %v, want 2s", got)
	}

	m.Advance(2 * time.Second)
	waitValue(t, starts, "the retry run")
	settleLoop(t, l)
	if got := calls.Load(); got != 2 {
		t.Fatalf("calls = %d, want 2: the loop must keep running after a panic", got)
	}
	requireDeadline(t, m, testStart().Add(22*time.Second))
}

// TestPanicWhileStoppingIsLoggedWithoutRetry checks that a panic during Stop is logged at Error with no retry scheduled.
func TestPanicWhileStoppingIsLoggedWithoutRetry(t *testing.T) {
	handler := &recordHandler{}
	starts := make(chan struct{}, 4)
	l, _ := newManualLoop(t, func(ctx context.Context) error {
		starts <- struct{}{}
		<-ctx.Done()
		panickingRun()
		return nil
	}, Options{Interval: 10 * time.Second, MinBackoff: time.Second, MaxBackoff: 5 * time.Second})
	l.Start(log.WithLogger(context.Background(), slog.New(handler)))
	l.Wake()
	waitValue(t, starts, "the running run")
	if err := l.Stop(context.Background()); err != nil {
		t.Fatalf("Stop returned %v, want nil", err)
	}
	records := handler.snapshot()
	if len(records) != 1 {
		t.Fatalf("records = %v, want one panic record", records)
	}
	rec := records[0]
	if rec.level != slog.LevelError || rec.message != "loop: a run panicked" {
		t.Errorf("record = %s %q, want ERROR \"loop: a run panicked\"", rec.level, rec.message)
	}
	if stack := rec.attrs["stack"].String(); stack == "" {
		t.Error("stack attr is empty")
	}
	if _, ok := rec.attrs["retry_in"]; ok {
		t.Errorf("retry_in attr present while stopping, want none")
	}
	if !l.Quiescent() {
		t.Error("Quiescent() = false after Stop")
	}
}

// TestFailedRunLogsWarnWithBackoff checks that a failed run logs a Warn record with the loop, error, failures and retry_in.
func TestFailedRunLogsWarnWithBackoff(t *testing.T) {
	handler := &recordHandler{}
	errBoom := errors.New("boom")
	l, m := newManualLoop(t, func(context.Context) error {
		return errBoom
	}, Options{Interval: 10 * time.Second, MinBackoff: 3 * time.Second, MaxBackoff: 12 * time.Second})
	l.Start(log.WithLogger(context.Background(), slog.New(handler)))
	t.Cleanup(func() { _ = l.Stop(context.Background()) })
	m.Advance(10 * time.Second)
	settleLoop(t, l)

	records := handler.snapshot()
	if len(records) != 1 {
		t.Fatalf("records = %v, want one record", records)
	}
	rec := records[0]
	if rec.level != slog.LevelWarn || rec.message != "loop: a run failed" {
		t.Errorf("record = %s %q, want WARN \"loop: a run failed\"", rec.level, rec.message)
	}
	if got := rec.attrs["loop"].String(); got != "test-loop" {
		t.Errorf("loop attr = %q, want %q", got, "test-loop")
	}
	err, ok := rec.attrs["error"].Any().(error)
	if !ok || !errors.Is(err, errBoom) {
		t.Errorf("error attr = %v, want %v", rec.attrs["error"], errBoom)
	}
	if got := rec.attrs["failures"].Int64(); got != 1 {
		t.Errorf("failures attr = %d, want 1", got)
	}
	if got := rec.attrs["retry_in"].Duration(); got != 3*time.Second {
		t.Errorf("retry_in attr = %v, want 3s", got)
	}

	m.Advance(3 * time.Second)
	settleLoop(t, l)
	records = handler.snapshot()
	if len(records) != 2 {
		t.Fatalf("records = %v, want two records", records)
	}
	rec = records[1]
	if got := rec.attrs["failures"].Int64(); got != 2 {
		t.Errorf("second failures attr = %d, want 2", got)
	}
	if got := rec.attrs["retry_in"].Duration(); got != 6*time.Second {
		t.Errorf("second retry_in attr = %v, want 6s", got)
	}
}

// TestFailedRunWithoutBackoffOmitsRetryIn checks that a failed run without backoff logs no retry_in attribute.
func TestFailedRunWithoutBackoffOmitsRetryIn(t *testing.T) {
	handler := &recordHandler{}
	l, m := newManualLoop(t, func(context.Context) error {
		return errors.New("boom")
	}, Options{Interval: 10 * time.Second})
	l.Start(log.WithLogger(context.Background(), slog.New(handler)))
	t.Cleanup(func() { _ = l.Stop(context.Background()) })
	m.Advance(10 * time.Second)
	settleLoop(t, l)
	records := handler.snapshot()
	if len(records) != 1 {
		t.Fatalf("records = %v, want one record", records)
	}
	if _, ok := records[0].attrs["retry_in"]; ok {
		t.Errorf("retry_in attr present without backoff, want none")
	}
	if got := records[0].attrs["failures"].Int64(); got != 1 {
		t.Errorf("failures attr = %d, want 1", got)
	}
}

// TestErrorAfterStopIsNotLogged checks that an error returned after Stop cancelled the run context is not logged.
func TestErrorAfterStopIsNotLogged(t *testing.T) {
	handler := &recordHandler{}
	starts := make(chan struct{}, 4)
	l, _ := newManualLoop(t, func(ctx context.Context) error {
		starts <- struct{}{}
		<-ctx.Done()
		return ctx.Err()
	}, Options{Interval: 10 * time.Second, MinBackoff: time.Second, MaxBackoff: 5 * time.Second})
	l.Start(log.WithLogger(context.Background(), slog.New(handler)))
	l.Wake()
	waitValue(t, starts, "the running run")
	if err := l.Stop(context.Background()); err != nil {
		t.Fatalf("Stop returned %v, want nil", err)
	}
	if got := handler.snapshot(); len(got) != 0 {
		t.Fatalf("records = %v, want none for an error after Stop cancelled the run", got)
	}
}

type ctxKey struct{}

// TestRunContextCarriesValuesAndIgnoresStartCancellation checks that the run context carries Start's values and survives Start's cancellation.
func TestRunContextCarriesValuesAndIgnoresStartCancellation(t *testing.T) {
	entered := make(chan context.Context, 4)
	release := make(chan struct{})
	var l *Loop
	var m *clocktest.Manual
	l, m = newManualLoop(t, func(ctx context.Context) error {
		entered <- ctx
		<-release
		return nil
	}, Options{RunAtStart: true, Interval: 10 * time.Second})
	startCtx, cancelStart := context.WithCancel(context.WithValue(context.Background(), ctxKey{}, "value"))
	l.Start(startCtx)
	t.Cleanup(func() { _ = l.Stop(context.Background()) })
	first := waitValue(t, entered, "the first run context")
	if got := first.Value(ctxKey{}); got != "value" {
		t.Errorf("run context value = %v, want %q", got, "value")
	}
	cancelStart()
	if err := first.Err(); err != nil {
		t.Errorf("run context error = %v after cancelling Start's context, want nil", err)
	}
	close(release)
	settleLoop(t, l)
	m.Advance(10 * time.Second)
	second := waitValue(t, entered, "the second run context")
	if err := second.Err(); err != nil {
		t.Errorf("second run context error = %v want nil", err)
	}
	if got := second.Value(ctxKey{}); got != "value" {
		t.Errorf("second run context value = %v, want %q", got, "value")
	}
	settleLoop(t, l)
}

// TestStopCancelsRunningRunsContext checks that Stop cancels the context of a run in progress and waits for it to return.
func TestStopCancelsRunningRunsContext(t *testing.T) {
	starts := make(chan struct{}, 4)
	cancelled := make(chan error, 1)
	l, _ := newManualLoop(t, func(ctx context.Context) error {
		starts <- struct{}{}
		<-ctx.Done()
		cancelled <- ctx.Err()
		return ctx.Err()
	}, Options{Interval: 10 * time.Second})
	l.Start(context.Background())
	l.Wake()
	waitValue(t, starts, "the running run")
	if err := l.Stop(context.Background()); err != nil {
		t.Fatalf("Stop returned %v, want nil", err)
	}
	if got := waitValue(t, cancelled, "the run context cancellation"); !errors.Is(got, context.Canceled) {
		t.Fatalf("run context error = %v, want context.Canceled", got)
	}
	if err := l.Stop(context.Background()); err != nil {
		t.Fatalf("second Stop returned %v, want nil", err)
	}
	if !l.Quiescent() {
		t.Error("Quiescent() = false after Stop")
	}
}

// TestStopWithCanceledContextReturnsErrorAndSecondStopWaits checks a stop timeout, its error text, and a later Stop that succeeds.
func TestStopWithCanceledContextReturnsErrorAndSecondStopWaits(t *testing.T) {
	starts := make(chan struct{}, 4)
	release := make(chan struct{})
	l, _ := newManualLoop(t, func(context.Context) error {
		starts <- struct{}{}
		<-release
		return nil
	}, Options{Name: "sweeper", Interval: 10 * time.Second})
	l.Start(context.Background())
	l.Wake()
	waitValue(t, starts, "the running run")
	stopCtx, cancelStop := context.WithCancel(context.Background())
	cancelStop()
	err := l.Stop(stopCtx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Stop returned %v, want an error matching context.Canceled", err)
	}
	if text := err.Error(); !strings.Contains(text, "sweeper") {
		t.Errorf("Stop error %q does not name the loop", text)
	}
	close(release)
	if err := l.Stop(context.Background()); err != nil {
		t.Fatalf("second Stop returned %v, want nil", err)
	}
	if !l.Quiescent() {
		t.Error("Quiescent() = false after the second Stop")
	}
}

// TestStopAfterExitReturnsNilWithCanceledContext checks that Stop returns nil once the goroutine has exited, whatever the context.
func TestStopAfterExitReturnsNilWithCanceledContext(t *testing.T) {
	l, _ := newManualLoop(t, func(context.Context) error { return nil }, Options{})
	l.Start(context.Background())
	if err := l.Stop(context.Background()); err != nil {
		t.Fatalf("Stop returned %v, want nil", err)
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	for i := range 1000 {
		if err := l.Stop(canceled); err != nil {
			t.Fatalf("Stop with a canceled context after exit returned %v on call %d, want nil", err, i)
		}
	}
}

// TestStopBeforeStartAndTwiceDoesNothing checks that Stop is idempotent, may run before Start, and leaves no timer.
func TestStopBeforeStartAndTwiceDoesNothing(t *testing.T) {
	starts := make(chan struct{}, 4)
	l, m := newManualLoop(t, func(context.Context) error {
		starts <- struct{}{}
		return nil
	}, Options{RunAtStart: true, Interval: 10 * time.Second})
	if err := l.Stop(context.Background()); err != nil {
		t.Fatalf("Stop before Start returned %v, want nil", err)
	}
	l.Start(context.Background())
	if err := l.Stop(context.Background()); err != nil {
		t.Fatalf("second Stop returned %v, want nil", err)
	}
	if got := m.Waiters(); got != 0 {
		t.Fatalf("Waiters() = %d, want 0", got)
	}
	m.Advance(time.Hour)
	assertNoValue(t, starts, "a run after Stop preceded Start")
	if !l.Quiescent() {
		t.Error("Quiescent() = false after Stop")
	}
}

// TestStopBeforeStartThenStartThenWakeStaysQuiescent checks that a Stop before Start makes a later Start do nothing, even when Wake follows.
func TestStopBeforeStartThenStartThenWakeStaysQuiescent(t *testing.T) {
	starts := make(chan struct{}, 4)
	l, m := newManualLoop(t, func(context.Context) error {
		starts <- struct{}{}
		return nil
	}, Options{RunAtStart: true, Interval: 10 * time.Second})
	if err := l.Stop(context.Background()); err != nil {
		t.Fatalf("Stop before Start returned %v, want nil", err)
	}
	l.Start(context.Background())
	l.Wake()
	if !l.Quiescent() {
		t.Error("Quiescent() = false after Stop, Start and Wake")
	}
	assertNoValue(t, starts, "a run after Stop preceded Start")
	if got := m.Waiters(); got != 0 {
		t.Fatalf("Waiters() = %d, want 0", got)
	}
	m.Advance(time.Hour)
	if !l.Quiescent() {
		t.Error("Quiescent() = false after advancing the clock")
	}
	assertNoValue(t, starts, "a run on the interval")
	if err := l.Stop(context.Background()); err != nil {
		t.Fatalf("Stop returned %v, want nil", err)
	}
}

// TestNilClockRunsOnRealClock checks that a nil Clock runs once at start and once on a wake on the real clock.
func TestNilClockRunsOnRealClock(t *testing.T) {
	starts := make(chan struct{}, 4)
	l := New(func(context.Context) error {
		starts <- struct{}{}
		return nil
	}, Options{Name: "real-clock-loop", RunAtStart: true})
	l.Start(context.Background())
	waitValue(t, starts, "the RunAtStart run on the real clock")
	l.Wake()
	waitValue(t, starts, "the woken run on the real clock")
	if err := l.Stop(context.Background()); err != nil {
		t.Fatalf("Stop returned %v, want nil", err)
	}
	assertNoValue(t, starts, "a third run")
}

// TestSecondStartPanics checks that calling Start a second time panics.
func TestSecondStartPanics(t *testing.T) {
	l, _ := newManualLoop(t, func(context.Context) error { return nil }, Options{})
	l.Start(context.Background())
	t.Cleanup(func() { _ = l.Stop(context.Background()) })
	assertPanics(t, func() { l.Start(context.Background()) })
}

// TestStartAfterStopPanics checks that a second Start panics even when Stop was called in between.
func TestStartAfterStopPanics(t *testing.T) {
	l, _ := newManualLoop(t, func(context.Context) error { return nil }, Options{})
	l.Start(context.Background())
	if err := l.Stop(context.Background()); err != nil {
		t.Fatalf("Stop returned %v, want nil", err)
	}
	assertPanics(t, func() { l.Start(context.Background()) })
}

// TestNewPanicsOnInvalidArguments checks that New rejects a nil run function and an empty Name.
func TestNewPanicsOnInvalidArguments(t *testing.T) {
	assertPanics(t, func() { New(nil, Options{Name: "test-loop"}) })
	assertPanics(t, func() {
		New(func(context.Context) error { return nil }, Options{})
	})
}

// TestNewAcceptsOtherOptionValues checks that only a nil run function and an empty Name panic.
func TestNewAcceptsOtherOptionValues(t *testing.T) {
	run := func(context.Context) error { return nil }
	New(run, Options{Name: "zero-interval", Interval: 0})
	New(run, Options{Name: "negative-interval", Interval: -time.Second})
	New(run, Options{Name: "partial-backoff", MinBackoff: 5 * time.Second})
	New(run, Options{Name: "nil-clock"})
}

// TestRuntimeGoexitEndsTheLoop checks that Goexit inside the run function marks the loop exited so Stop returns.
func TestRuntimeGoexitEndsTheLoop(t *testing.T) {
	l, _ := newManualLoop(t, func(context.Context) error {
		runtime.Goexit()
		return nil
	}, Options{})
	l.Start(context.Background())
	l.Wake()
	settleLoop(t, l)
	if !l.Quiescent() {
		t.Error("Quiescent() = false after the loop goroutine exited")
	}
	if err := l.Stop(context.Background()); err != nil {
		t.Fatalf("Stop returned %v, want nil", err)
	}
}

// TestQuiescentFalseWhileWakePending checks that a wake waiting for the loop to pick it up is not quiescent.
func TestQuiescentFalseWhileWakePending(t *testing.T) {
	starts := make(chan struct{}, 4)
	release := make(chan struct{})
	l, _ := newManualLoop(t, func(context.Context) error {
		starts <- struct{}{}
		<-release
		return nil
	}, Options{Interval: 10 * time.Second})
	l.Start(context.Background())
	t.Cleanup(func() { _ = l.Stop(context.Background()) })
	settleLoop(t, l)
	l.Wake()
	if l.Quiescent() {
		t.Error("Quiescent() = true with a wake pending")
	}
	waitValue(t, starts, "the woken run")
	if l.Quiescent() {
		t.Error("Quiescent() = true while the woken run is held")
	}
	close(release)
	settleLoop(t, l)
	if !l.Quiescent() {
		t.Error("Quiescent() = false after the woken run returned")
	}
}

// TestQuiescentBeforeStartAndAfterStop checks that a non-started loop and a stopped loop are quiescent.
func TestQuiescentBeforeStartAndAfterStop(t *testing.T) {
	l, m := newManualLoop(t, func(context.Context) error { return nil }, Options{Interval: 10 * time.Second})
	if !l.Quiescent() {
		t.Error("Quiescent() = false before Start")
	}
	l.Start(context.Background())
	t.Cleanup(func() { _ = l.Stop(context.Background()) })
	settleLoop(t, l)
	if !l.Quiescent() {
		t.Error("Quiescent() = false while waiting for a future deadline")
	}
	if err := l.Stop(context.Background()); err != nil {
		t.Fatalf("Stop returned %v, want nil", err)
	}
	if !l.Quiescent() {
		t.Error("Quiescent() = false after Stop")
	}
	if got := m.Waiters(); got != 0 {
		t.Fatalf("Waiters() = %d, want 0 after Stop", got)
	}
}

// TestQuiescentIsFalseFromRunAtStartUntilRunReturns checks Quiescent around a held RunAtStart run.
func TestQuiescentIsFalseFromRunAtStartUntilRunReturns(t *testing.T) {
	starts := make(chan struct{}, 4)
	release := make(chan struct{})
	l, _ := newManualLoop(t, func(context.Context) error {
		starts <- struct{}{}
		<-release
		return nil
	}, Options{RunAtStart: true})
	l.Start(context.Background())
	t.Cleanup(func() { _ = l.Stop(context.Background()) })
	if l.Quiescent() {
		t.Error("Quiescent() = true between Start and the RunAtStart run's return")
	}
	waitValue(t, starts, "the RunAtStart run")
	if l.Quiescent() {
		t.Error("Quiescent() = true while the run is held")
	}
	close(release)
	settleLoop(t, l)
	if !l.Quiescent() {
		t.Error("Quiescent() = false after the run returned")
	}
}

// TestQuiescentIsFalseRightAfterAdvanceReachesDeadline checks Quiescent before and during a run caused by reaching a deadline.
func TestQuiescentIsFalseRightAfterAdvanceReachesDeadline(t *testing.T) {
	starts := make(chan struct{}, 4)
	release := make(chan struct{})
	l, m := newManualLoop(t, func(context.Context) error {
		starts <- struct{}{}
		<-release
		return nil
	}, Options{Interval: 10 * time.Second})
	l.Start(context.Background())
	t.Cleanup(func() { _ = l.Stop(context.Background()) })
	settleLoop(t, l)
	m.Advance(10 * time.Second)
	if l.Quiescent() {
		t.Error("Quiescent() = true right after Advance reached the deadline")
	}
	waitValue(t, starts, "the run at the deadline")
	if l.Quiescent() {
		t.Error("Quiescent() = true while the run is held")
	}
	close(release)
	settleLoop(t, l)
	if !l.Quiescent() {
		t.Error("Quiescent() = false after the run returned")
	}
}

type forwardingQuiescer struct {
	loop   *Loop
	mu     sync.Mutex
	calls  int
	values []bool
	second chan struct{}
	once   sync.Once
}

func (f *forwardingQuiescer) Quiescent() bool {
	value := f.loop.Quiescent()
	f.mu.Lock()
	f.calls++
	f.values = append(f.values, value)
	if f.calls == 2 {
		f.once.Do(func() { close(f.second) })
	}
	f.mu.Unlock()
	return value
}

func (f *forwardingQuiescer) snapshot() []bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.values)
}

// TestSettleWaitsForAnAdvancedRun checks that quiescetest.Settle through a registry polls a running loop at least twice before release and returns nil only after the advanced run finishes.
func TestSettleWaitsForAnAdvancedRun(t *testing.T) {
	m := clocktest.New(testStart())
	started := make(chan struct{})
	release := make(chan struct{})
	var mu sync.Mutex
	var order []string
	record := func(event string) {
		mu.Lock()
		order = append(order, event)
		mu.Unlock()
	}
	loop := New(func(context.Context) error {
		close(started)
		<-release
		record("finished")
		return nil
	}, Options{Name: "worker-loop", Interval: 30 * time.Second, Clock: m})
	provider := &forwardingQuiescer{loop: loop, second: make(chan struct{})}
	reg := core.New()
	reg.Register(core.Module{
		Name:     "worker",
		Provides: []core.Provision{{Token: (*quiesce.Quiescer)(nil)}},
		New:      func(context.Context, *core.Registry) (any, error) { return provider, nil },
		Start: func(ctx context.Context, _ *core.Registry, _ any) error {
			loop.Start(ctx)
			return nil
		},
		Stop: func(ctx context.Context, _ *core.Registry, _ any) error {
			return loop.Stop(ctx)
		},
	})
	err := reg.Drive(context.Background(), core.Drive{
		Depth:        core.StageStart,
		Participants: []string{"worker"},
		Action: func(ctx context.Context, reg *core.Registry) error {
			m.Advance(30 * time.Second)
			waitValue(t, started, "the advanced run to start")
			settled := make(chan error, 1)
			go func() {
				settleCtx, cancel := context.WithTimeout(ctx, coretest.Scale(5*time.Second))
				defer cancel()
				settled <- quiescetest.Settle(settleCtx, reg)
			}()
			waitValue(t, provider.second, "Settle's second query while the run is held")
			for i, value := range provider.snapshot() {
				if value {
					t.Errorf("Quiescent() call %d returned true while the run was held", i+1)
				}
			}
			close(release)
			if err := waitValue(t, settled, "Settle to return"); err != nil {
				return err
			}
			record("settled")
			return nil
		},
	})
	if err != nil {
		t.Fatalf("Drive failed: %v", err)
	}
	mu.Lock()
	got := slices.Clone(order)
	mu.Unlock()
	want := []string{"finished", "settled"}
	if !slices.Equal(got, want) {
		t.Fatalf("events happened in order %v, want %v", got, want)
	}
}

// TestConcurrentWakeQuiescentAndStop checks that Wake, Quiescent and Stop are safe to call from several goroutines during runs.
func TestConcurrentWakeQuiescentAndStop(t *testing.T) {
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	var runs atomic.Int64
	var l *Loop
	l, _ = newManualLoop(t, func(ctx context.Context) error {
		if runs.Add(1) == 1 {
			entered <- struct{}{}
		}
		select {
		case <-release:
		case <-ctx.Done():
		}
		return nil
	}, Options{RunAtStart: true})
	l.Start(context.Background())
	waitValue(t, entered, "the RunAtStart run")

	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 20 {
				l.Wake()
				_ = l.Quiescent()
			}
		}()
	}
	stopErrs := make(chan error, 4)
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			stopErrs <- l.Stop(context.Background())
		}()
	}
	close(release)
	wg.Wait()
	close(stopErrs)
	for err := range stopErrs {
		if err != nil {
			t.Errorf("Stop returned %v, want nil", err)
		}
	}
	if !l.Quiescent() {
		t.Error("Quiescent() = false after every Stop returned")
	}
}
