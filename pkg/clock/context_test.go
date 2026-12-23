package clock

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/core/coretest"
)

type stubClock struct {
	mu     sync.Mutex
	now    time.Time
	timers []*stubTimer
}

func (c *stubClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *stubClock) NewTimer(d time.Duration) Timer { return c.AfterFunc(d, nil) }

func (c *stubClock) NewTicker(time.Duration) Ticker { return stubTicker{} }

func (c *stubClock) AfterFunc(d time.Duration, f func()) Timer {
	timer := &stubTimer{duration: d, fn: f}
	c.mu.Lock()
	c.timers = append(c.timers, timer)
	c.mu.Unlock()
	return timer
}

func (c *stubClock) armedTimers() []*stubTimer {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.timers)
}

type stubTimer struct {
	mu        sync.Mutex
	duration  time.Duration
	fn        func()
	fired     bool
	stopped   bool
	stopCalls int
}

func (t *stubTimer) C() <-chan time.Time { return nil }

func (t *stubTimer) Stop() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	wasActive := !t.fired && !t.stopped
	t.stopped = true
	t.stopCalls++
	return wasActive
}

func (t *stubTimer) Reset(d time.Duration) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	wasActive := !t.fired && !t.stopped
	t.duration = d
	t.fired = false
	t.stopped = false
	return wasActive
}

func (t *stubTimer) fire() {
	t.mu.Lock()
	if t.fired || t.stopped || t.fn == nil {
		t.mu.Unlock()
		return
	}
	t.fired = true
	fn := t.fn
	t.mu.Unlock()
	fn()
}

func (t *stubTimer) stopCount() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.stopCalls
}

type stubTicker struct{}

func (stubTicker) C() <-chan time.Time { return nil }

func (stubTicker) Stop() {}

func (stubTicker) Reset(time.Duration) {}

type stubParent struct {
	mu   sync.Mutex
	done chan struct{}
	err  error
}

func newStubParent() *stubParent {
	return &stubParent{done: make(chan struct{})}
}

func (p *stubParent) Deadline() (time.Time, bool) { return time.Time{}, false }

func (p *stubParent) Done() <-chan struct{} { return p.done }

func (p *stubParent) Err() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.err
}

func (p *stubParent) Value(any) any { return nil }

func (p *stubParent) end(err error) {
	p.mu.Lock()
	p.err = err
	close(p.done)
	p.mu.Unlock()
}

// TestWithDeadlineEndsOnlyWhenClockFires checks that a deadline waits for the clock and ends with DeadlineExceeded.
func TestWithDeadlineEndsOnlyWhenClockFires(t *testing.T) {
	t0 := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	stub := &stubClock{now: t0}
	deadline := t0.Add(90 * time.Minute)
	parent, cancelParent := context.WithCancel(context.Background())
	defer cancelParent()

	ctx, cancel := WithDeadline(parent, stub, deadline)
	defer cancel()

	if err := ctx.Err(); err != nil {
		t.Fatalf("Err() before the clock reached the deadline = %v, want nil", err)
	}
	select {
	case <-ctx.Done():
		t.Fatal("Done() closed before the clock reached the deadline")
	default:
	}
	if gotDeadline, ok := ctx.Deadline(); ok {
		t.Fatalf("Deadline() = %v, %v, want no deadline on a clock context", gotDeadline, ok)
	}
	armed := stub.armedTimers()
	if len(armed) != 1 {
		t.Fatalf("armed %d timers, want 1", len(armed))
	}
	if armed[0].duration != 90*time.Minute {
		t.Fatalf("armed timer duration = %v, want %v", armed[0].duration, 90*time.Minute)
	}

	armed[0].fire()
	waitForDone(t, ctx)
	if err := ctx.Err(); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Err() = %v, want context.DeadlineExceeded", err)
	}
	if cause := context.Cause(ctx); !errors.Is(cause, context.DeadlineExceeded) {
		t.Fatalf("Cause() = %v, want context.DeadlineExceeded", cause)
	}
}

// TestWithDeadlinePropagatesParentCancellation checks that parent cancellation propagates and stops the clock timer.
func TestWithDeadlinePropagatesParentCancellation(t *testing.T) {
	t0 := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	stub := &stubClock{now: t0}
	parent, cancelParent := context.WithCancel(context.Background())

	ctx, cancel := WithDeadline(parent, stub, t0.Add(time.Hour))
	defer cancel()
	cancelParent()
	waitForDone(t, ctx)

	if err := ctx.Err(); !errors.Is(err, context.Canceled) {
		t.Fatalf("Err() = %v, want context.Canceled", err)
	}
	if cause := context.Cause(ctx); !errors.Is(cause, context.Canceled) {
		t.Fatalf("Cause() = %v, want context.Canceled", cause)
	}
	armed := stub.armedTimers()
	if len(armed) != 1 || armed[0].stopCount() == 0 {
		t.Fatal("the clock timer was not stopped when the parent ended")
	}
}

// TestWithDeadlinePropagatesParentDeadlineExceeded checks that a parent ending with DeadlineExceeded propagates that error and cause.
func TestWithDeadlinePropagatesParentDeadlineExceeded(t *testing.T) {
	t0 := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)

	t.Run("already expired", func(t *testing.T) {
		parent, cancelParent := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
		defer cancelParent()
		stub := &stubClock{now: t0}

		ctx, cancel := WithDeadline(parent, stub, t0.Add(time.Hour))
		defer cancel()
		waitForDone(t, ctx)

		if err := ctx.Err(); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("Err() = %v, want context.DeadlineExceeded", err)
		}
		if cause := context.Cause(ctx); !errors.Is(cause, context.DeadlineExceeded) {
			t.Fatalf("Cause() = %v, want context.DeadlineExceeded", cause)
		}
		if armed := stub.armedTimers(); len(armed) != 0 {
			t.Fatalf("armed %d timers for an already expired parent, want 0", len(armed))
		}
	})

	t.Run("expires after creation", func(t *testing.T) {
		stub := &stubClock{now: t0}
		parent := newStubParent()
		ctx, cancel := WithDeadline(parent, stub, t0.Add(time.Hour))
		defer cancel()
		parent.end(context.DeadlineExceeded)
		waitForDone(t, ctx)

		if err := ctx.Err(); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("Err() = %v, want context.DeadlineExceeded", err)
		}
		if cause := context.Cause(ctx); !errors.Is(cause, context.DeadlineExceeded) {
			t.Fatalf("Cause() = %v, want context.DeadlineExceeded", cause)
		}
		armed := stub.armedTimers()
		if len(armed) != 1 || armed[0].stopCount() == 0 {
			t.Fatal("the clock timer was not stopped when the parent expired")
		}
	})
}

// TestWithDeadlinePropagatesParentCause checks that context.Cause follows a custom parent cancellation cause.
func TestWithDeadlinePropagatesParentCause(t *testing.T) {
	t0 := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	stub := &stubClock{now: t0}
	parent, cancelParent := context.WithCancelCause(context.Background())

	ctx, cancel := WithDeadline(parent, stub, t0.Add(time.Hour))
	defer cancel()
	want := errors.New("parent stopped")
	cancelParent(want)
	waitForDone(t, ctx)

	if err := ctx.Err(); !errors.Is(err, context.Canceled) {
		t.Fatalf("Err() = %v, want context.Canceled", err)
	}
	if cause := context.Cause(ctx); !errors.Is(cause, want) {
		t.Fatalf("Cause() = %v, want %v", cause, want)
	}
}

// TestWithDeadlineAlreadyCanceledParent checks the done context and absent timer for a canceled parent.
func TestWithDeadlineAlreadyCanceledParent(t *testing.T) {
	parent, cancelParent := context.WithCancel(context.Background())
	cancelParent()
	stub := &stubClock{now: time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)}

	ctx, cancel := WithDeadline(parent, stub, stub.Now().Add(time.Hour))
	defer cancel()
	select {
	case <-ctx.Done():
	default:
		t.Fatal("Done() is not closed for an already-canceled parent")
	}
	if err := ctx.Err(); !errors.Is(err, context.Canceled) {
		t.Fatalf("Err() = %v, want context.Canceled", err)
	}
	if armed := stub.armedTimers(); len(armed) != 0 {
		t.Fatalf("armed %d timers for an already-canceled parent, want 0", len(armed))
	}
}

// TestWithDeadlineCancelStopsClockTimer checks that cancel stops the timer and wins over a late firing.
func TestWithDeadlineCancelStopsClockTimer(t *testing.T) {
	t0 := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	stub := &stubClock{now: t0}

	ctx, cancel := WithDeadline(context.Background(), stub, t0.Add(time.Hour))
	armed := stub.armedTimers()
	if len(armed) != 1 {
		t.Fatalf("armed %d timers, want 1", len(armed))
	}
	cancel()
	waitForDone(t, ctx)

	if err := ctx.Err(); !errors.Is(err, context.Canceled) {
		t.Fatalf("Err() = %v, want context.Canceled", err)
	}
	if cause := context.Cause(ctx); !errors.Is(cause, context.Canceled) {
		t.Fatalf("Cause() = %v, want context.Canceled", cause)
	}
	if armed[0].stopCount() == 0 {
		t.Fatal("cancel did not stop the clock timer")
	}
	armed[0].fn()
	if err := ctx.Err(); !errors.Is(err, context.Canceled) {
		t.Fatalf("Err() after a late firing = %v, want context.Canceled", err)
	}
	if cause := context.Cause(ctx); !errors.Is(cause, context.Canceled) {
		t.Fatalf("Cause() after a late firing = %v, want context.Canceled", cause)
	}
}

// TestWithDeadlineAlreadyElapsed checks the done context and absent timer for an elapsed deadline.
func TestWithDeadlineAlreadyElapsed(t *testing.T) {
	t0 := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name     string
		deadline time.Time
	}{
		{name: "equal to now", deadline: t0},
		{name: "before now", deadline: t0.Add(-time.Nanosecond)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stub := &stubClock{now: t0}
			ctx, cancel := WithDeadline(context.Background(), stub, tc.deadline)
			defer cancel()
			select {
			case <-ctx.Done():
			default:
				t.Fatal("Done() is not closed for an elapsed deadline")
			}
			if err := ctx.Err(); !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("Err() = %v, want context.DeadlineExceeded", err)
			}
			if cause := context.Cause(ctx); !errors.Is(cause, context.DeadlineExceeded) {
				t.Fatalf("Cause() = %v, want context.DeadlineExceeded", cause)
			}
			if got, ok := ctx.Deadline(); ok {
				t.Fatalf("Deadline() = %v, %v, want no deadline on a clock context", got, ok)
			}
			if armed := stub.armedTimers(); len(armed) != 0 {
				t.Fatalf("armed %d timers for an elapsed deadline, want 0", len(armed))
			}
		})
	}
}

// TestWithDeadlineReportsOnlyTheParentDeadline checks that on a non-real clock
// Deadline reports the parent's deadline even when the clock deadline is earlier.
func TestWithDeadlineReportsOnlyTheParentDeadline(t *testing.T) {
	parentDeadline := time.Now().Add(time.Hour)
	parent, cancelParent := context.WithDeadline(context.Background(), parentDeadline)
	defer cancelParent()
	stub := &stubClock{now: parentDeadline.Add(-time.Minute)}

	ctx, cancel := WithDeadline(parent, stub, parentDeadline.Add(time.Minute))
	defer cancel()
	got, ok := ctx.Deadline()
	if !ok || !got.Equal(parentDeadline) {
		t.Fatalf("Deadline() = %v, %v, want %v, true", got, ok, parentDeadline)
	}
	if err := ctx.Err(); err != nil {
		t.Fatalf("Err() = %v, want nil", err)
	}
}

// TestWithTimeoutUsesClockDeadline checks that WithTimeout arms the clock and ends with DeadlineExceeded.
func TestWithTimeoutUsesClockDeadline(t *testing.T) {
	t0 := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	stub := &stubClock{now: t0}

	ctx, cancel := WithTimeout(context.Background(), stub, 5*time.Second)
	defer cancel()
	if got, ok := ctx.Deadline(); ok {
		t.Fatalf("Deadline() = %v, %v, want no deadline on a clock context", got, ok)
	}
	armed := stub.armedTimers()
	if len(armed) != 1 || armed[0].duration != 5*time.Second {
		t.Fatalf("armed timers = %d, want 1 with duration %v", len(armed), 5*time.Second)
	}
	armed[0].fire()
	waitForDone(t, ctx)
	if err := ctx.Err(); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Err() = %v, want context.DeadlineExceeded", err)
	}
	if cause := context.Cause(ctx); !errors.Is(cause, context.DeadlineExceeded) {
		t.Fatalf("Cause() = %v, want context.DeadlineExceeded", cause)
	}
}

// TestWithDeadlineNilClockUsesRealTime checks that a nil clock behaves as Real for the deadline.
func TestWithDeadlineNilClockUsesRealTime(t *testing.T) {
	past := time.Now().Add(-time.Second)
	elapsed, cancelElapsed := WithDeadline(context.Background(), nil, past)
	defer cancelElapsed()
	if err := elapsed.Err(); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Err() = %v, want context.DeadlineExceeded", err)
	}
	got, ok := elapsed.Deadline()
	if !ok || !got.Equal(past) {
		t.Fatalf("Deadline() = %v, %v, want %v, true", got, ok, past)
	}

	future := time.Now().Add(time.Hour)
	live, cancelLive := WithDeadline(context.Background(), nil, future)
	defer cancelLive()
	if err := live.Err(); err != nil {
		t.Fatalf("Err() = %v, want nil", err)
	}
	got, ok = live.Deadline()
	if !ok || !got.Equal(future) {
		t.Fatalf("Deadline() = %v, %v, want %v, true", got, ok, future)
	}
}

// TestWithTimeoutNilClockUsesRealTime checks that WithTimeout with a nil clock uses real time.
func TestWithTimeoutNilClockUsesRealTime(t *testing.T) {
	before := time.Now()
	ctx, cancel := WithTimeout(context.Background(), nil, time.Hour)
	defer cancel()
	after := time.Now()
	got, ok := ctx.Deadline()
	if !ok {
		t.Fatal("Deadline() is not set")
	}
	if got.Before(before.Add(time.Hour)) || got.After(after.Add(time.Hour)) {
		t.Fatalf("Deadline() = %v, want between %v and %v", got, before.Add(time.Hour), after.Add(time.Hour))
	}
	if err := ctx.Err(); err != nil {
		t.Fatalf("Err() = %v, want nil", err)
	}
	cancel()
	if err := ctx.Err(); !errors.Is(err, context.Canceled) {
		t.Fatalf("Err() after cancel = %v, want context.Canceled", err)
	}
}

// TestWithDeadlineRealClockFires checks that WithDeadline on Real ends with DeadlineExceeded.
func TestWithDeadlineRealClockFires(t *testing.T) {
	ctx, cancel := WithDeadline(context.Background(), Real(), time.Now().Add(5*time.Millisecond))
	defer cancel()
	waitForDone(t, ctx)
	if err := ctx.Err(); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Err() = %v, want context.DeadlineExceeded", err)
	}
	if cause := context.Cause(ctx); !errors.Is(cause, context.DeadlineExceeded) {
		t.Fatalf("Cause() = %v, want context.DeadlineExceeded", cause)
	}
}

// TestWithTimeoutRealClockFires checks that WithTimeout on Real ends with DeadlineExceeded.
func TestWithTimeoutRealClockFires(t *testing.T) {
	ctx, cancel := WithTimeout(context.Background(), Real(), 5*time.Millisecond)
	defer cancel()
	waitForDone(t, ctx)
	if err := ctx.Err(); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Err() = %v, want context.DeadlineExceeded", err)
	}
}

func waitForDone(t *testing.T, ctx context.Context) {
	t.Helper()
	select {
	case <-ctx.Done():
	case <-time.After(coretest.Scale(5 * time.Second)):
		t.Fatal("timed out waiting for context cancellation")
	}
}
