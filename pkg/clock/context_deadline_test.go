package clock_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/clock"
	"github.com/vislake/speed/pkg/clock/clocktest"
	"github.com/vislake/speed/pkg/core/coretest"
)

// TestManualClockDeadlineReportsOnlyTheParent checks that a context whose
// deadline runs on a manual clock reports only its parent's deadline, while
// the real deadline of a child context.WithTimeout stays about two seconds
// ahead. The combos vary the manual clock's position and the parent's real
// deadline.
func TestManualClockDeadlineReportsOnlyTheParent(t *testing.T) {
	starts := []struct {
		name  string
		start time.Time
	}{
		{name: "manual clock far in the past", start: time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)},
		{name: "manual clock far in the future", start: time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC)},
	}
	parents := []struct {
		name     string
		deadline time.Duration // zero means no parent deadline
	}{
		{name: "no parent deadline"},
		{name: "parent carries a real one-hour deadline", deadline: time.Hour},
	}
	for _, sc := range starts {
		for _, pc := range parents {
			t.Run(sc.name+"/"+pc.name, func(t *testing.T) {
				manual := clocktest.New(sc.start)
				parent := context.Background()
				var parentDeadline time.Time
				if pc.deadline > 0 {
					var cancelParent context.CancelFunc
					parentDeadline = time.Now().Add(pc.deadline)
					parent, cancelParent = context.WithDeadline(parent, parentDeadline)
					defer cancelParent()
				}

				derived, cancel := clock.WithDeadline(parent, manual,
					manual.Now().Add(time.Minute))
				defer cancel()

				got, ok := derived.Deadline()
				if pc.deadline == 0 {
					if ok {
						t.Fatalf("Deadline() = %v, %v, want no deadline when the parent has none", got, ok)
					}
				} else if !ok || !got.Equal(parentDeadline) {
					t.Fatalf("Deadline() = %v, %v, want the parent's %v, true", got, ok, parentDeadline)
				}
				if err := derived.Err(); err != nil {
					t.Fatalf("Err() = %v, want nil before the clock reaches the deadline", err)
				}

				before := time.Now()
				child, cancelChild := context.WithTimeout(derived, 2*time.Second)
				defer cancelChild()
				childDeadline, ok := child.Deadline()
				if !ok {
					t.Fatal("the child Deadline() is not set")
				}
				if childDeadline.Before(before.Add(2*time.Second)) ||
					childDeadline.After(time.Now().Add(2*time.Second)) {
					t.Fatalf("the child Deadline() = %v, want about two seconds ahead of %v",
						childDeadline, before)
				}
				if err := child.Err(); err != nil {
					t.Fatalf("Err() = %v, want nil: a real deadline on the child keeps it live", err)
				}
			})
		}
	}
}

// TestManualClockDeadlineEndsThroughDone checks that the clock deadline still
// ends the context when the manual clock passes it.
func TestManualClockDeadlineEndsThroughDone(t *testing.T) {
	for _, start := range []time.Time{
		time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC),
		time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC),
	} {
		manual := clocktest.New(start)
		ctx, cancel := clock.WithDeadline(context.Background(), manual, start.Add(time.Minute))
		defer cancel()
		manual.Advance(time.Minute - time.Nanosecond)
		if err := ctx.Err(); err != nil {
			t.Fatalf("Err() at %v = %v, want nil before the deadline", start, err)
		}
		manual.Advance(time.Nanosecond)
		select {
		case <-ctx.Done():
		case <-time.After(coretest.Scale(5 * time.Second)):
			t.Fatalf("Done() did not close after the manual clock passed the deadline starting at %v", start)
		}
		if err := ctx.Err(); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("Err() = %v, want context.DeadlineExceeded", err)
		}
	}
}

// TestRealClockReportsTheDeadline checks that on Real the deadline is still
// the instant passed to WithDeadline or computed by WithTimeout.
func TestRealClockReportsTheDeadline(t *testing.T) {
	deadline := time.Now().Add(time.Hour)
	ctx, cancel := clock.WithDeadline(context.Background(), clock.Real(), deadline)
	defer cancel()
	got, ok := ctx.Deadline()
	if !ok || !got.Equal(deadline) {
		t.Fatalf("Deadline() = %v, %v, want %v, true", got, ok, deadline)
	}

	before := time.Now()
	timeout, cancelTimeout := clock.WithTimeout(context.Background(), clock.Real(), time.Minute)
	defer cancelTimeout()
	got, ok = timeout.Deadline()
	if !ok {
		t.Fatal("the WithTimeout Deadline() is not set")
	}
	if got.Before(before.Add(time.Minute)) || got.After(time.Now().Add(time.Minute)) {
		t.Fatalf("the WithTimeout Deadline() = %v, want about a minute ahead of %v", got, before)
	}
}

// advancingClock embeds Manual and advances it by step on its first Now call,
// returning the reading from before the advance.
type advancingClock struct {
	*clocktest.Manual
	step  time.Duration
	calls int
}

func (c *advancingClock) Now() time.Time {
	now := c.Manual.Now()
	c.calls++
	if c.calls == 1 {
		c.Advance(c.step)
	}
	return now
}

func waitForContextDone(t *testing.T, ctx context.Context) {
	t.Helper()
	select {
	case <-ctx.Done():
	case <-time.After(coretest.Scale(5 * time.Second)):
		t.Fatal("timed out waiting for context cancellation")
	}
}

// TestWithDeadlineCauseReportsCauseOnManualClock checks that reaching the
// deadline on a Manual clock reports the given cause with DeadlineExceeded.
func TestWithDeadlineCauseReportsCauseOnManualClock(t *testing.T) {
	start := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	m := clocktest.New(start)
	sentinel := errors.New("deadline cause")
	t0 := start.Add(time.Minute)

	ctx, cancel := clock.WithDeadlineCause(context.Background(), m, t0, sentinel)
	defer cancel()
	if err := ctx.Err(); err != nil {
		t.Fatalf("Err() = %v, want nil before the deadline", err)
	}
	if deadline, ok := m.NextDeadline(); !ok || !deadline.Equal(t0) {
		t.Fatalf("NextDeadline() = (%v, %v), want (%v, true)", deadline, ok, t0)
	}

	m.Advance(time.Minute - time.Nanosecond)
	if err := ctx.Err(); err != nil {
		t.Fatalf("Err() = %v, want nil before the deadline", err)
	}
	m.Advance(time.Nanosecond)
	waitForContextDone(t, ctx)
	if err := ctx.Err(); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Err() = %v, want context.DeadlineExceeded", err)
	}
	if cause := context.Cause(ctx); !errors.Is(cause, sentinel) {
		t.Fatalf("Cause() = %v, want %v", cause, sentinel)
	}
}

// TestWithDeadlineCauseAlreadyElapsed checks that an elapsed deadline on a
// Manual clock ends at once with the given cause.
func TestWithDeadlineCauseAlreadyElapsed(t *testing.T) {
	start := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name     string
		deadline time.Time
	}{
		{name: "equal to now", deadline: start},
		{name: "before now", deadline: start.Add(-time.Second)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := clocktest.New(start)
			sentinel := errors.New("elapsed cause")
			ctx, cancel := clock.WithDeadlineCause(context.Background(), m, tc.deadline, sentinel)
			defer cancel()

			if err := ctx.Err(); !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("Err() = %v, want context.DeadlineExceeded", err)
			}
			select {
			case <-ctx.Done():
			default:
				t.Fatal("Done() is not closed for an elapsed deadline")
			}
			if cause := context.Cause(ctx); !errors.Is(cause, sentinel) {
				t.Fatalf("Cause() = %v, want %v", cause, sentinel)
			}
			if m.Waiters() != 0 {
				t.Fatalf("Waiters() = %d, want 0", m.Waiters())
			}
		})
	}
}

// TestWithDeadlineCauseNilReportsDeadlineExceeded checks that a nil cause
// reports DeadlineExceeded rather than Canceled.
func TestWithDeadlineCauseNilReportsDeadlineExceeded(t *testing.T) {
	start := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	m := clocktest.New(start)
	ctx, cancel := clock.WithDeadlineCause(context.Background(), m, start.Add(time.Minute), nil)
	defer cancel()

	m.Advance(time.Minute)
	waitForContextDone(t, ctx)
	if err := ctx.Err(); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Err() = %v, want context.DeadlineExceeded", err)
	}
	if cause := context.Cause(ctx); !errors.Is(cause, context.DeadlineExceeded) {
		t.Fatalf("Cause() = %v, want context.DeadlineExceeded", cause)
	}
}

// TestWithDeadlineCauseParentAndCancelKeepTheirCauses checks that a parent
// ending with its own cause and cancel() behave as WithDeadline does.
func TestWithDeadlineCauseParentAndCancelKeepTheirCauses(t *testing.T) {
	start := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	sentinel := errors.New("deadline cause")

	t.Run("parent cause", func(t *testing.T) {
		parent, cancelParent := context.WithCancelCause(context.Background())
		m := clocktest.New(start)
		ctx, cancel := clock.WithDeadlineCause(parent, m, start.Add(time.Hour), sentinel)
		defer cancel()

		parentCause := errors.New("parent stopped")
		cancelParent(parentCause)
		waitForContextDone(t, ctx)
		if err := ctx.Err(); !errors.Is(err, context.Canceled) {
			t.Fatalf("Err() = %v, want context.Canceled", err)
		}
		if cause := context.Cause(ctx); !errors.Is(cause, parentCause) {
			t.Fatalf("Cause() = %v, want %v", cause, parentCause)
		}
		if m.Waiters() != 0 {
			t.Fatalf("Waiters() = %d, want 0", m.Waiters())
		}
	})

	t.Run("cancel", func(t *testing.T) {
		m := clocktest.New(start)
		ctx, cancel := clock.WithDeadlineCause(context.Background(), m, start.Add(time.Hour), sentinel)
		cancel()
		waitForContextDone(t, ctx)
		if err := ctx.Err(); !errors.Is(err, context.Canceled) {
			t.Fatalf("Err() = %v, want context.Canceled", err)
		}
		if cause := context.Cause(ctx); !errors.Is(cause, context.Canceled) {
			t.Fatalf("Cause() = %v, want context.Canceled", cause)
		}
		if m.Waiters() != 0 {
			t.Fatalf("Waiters() = %d, want 0", m.Waiters())
		}
	})
}

// TestWithTimeoutCauseArmsAtNowPlusDuration checks that WithTimeoutCause arms
// the manual clock at Now()+d and reports its cause.
func TestWithTimeoutCauseArmsAtNowPlusDuration(t *testing.T) {
	start := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	m := clocktest.New(start)
	sentinel := errors.New("timeout cause")
	ctx, cancel := clock.WithTimeoutCause(context.Background(), m, 5*time.Second, sentinel)
	defer cancel()

	if deadline, ok := m.NextDeadline(); !ok || !deadline.Equal(start.Add(5*time.Second)) {
		t.Fatalf("NextDeadline() = (%v, %v), want (%v, true)", deadline, ok, start.Add(5*time.Second))
	}
	if err := ctx.Err(); err != nil {
		t.Fatalf("Err() = %v, want nil", err)
	}
	m.Advance(5 * time.Second)
	waitForContextDone(t, ctx)
	if err := ctx.Err(); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Err() = %v, want context.DeadlineExceeded", err)
	}
	if cause := context.Cause(ctx); !errors.Is(cause, sentinel) {
		t.Fatalf("Cause() = %v, want %v", cause, sentinel)
	}
}

// TestWithDeadlineCauseRaceClockKeepsCause checks that the immediate end after
// an advance past t reports the given cause rather than DeadlineExceeded.
func TestWithDeadlineCauseRaceClockKeepsCause(t *testing.T) {
	start := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	c := &advancingClock{
		Manual: clocktest.New(start),
		step:   15 * time.Second,
	}
	sentinel := errors.New("race cause")
	ctx, cancel := clock.WithDeadlineCause(context.Background(), c, start.Add(10*time.Second), sentinel)
	defer cancel()

	if err := ctx.Err(); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Err() = %v, want context.DeadlineExceeded", err)
	}
	if cause := context.Cause(ctx); !errors.Is(cause, sentinel) {
		t.Fatalf("Cause() = %v, want %v", cause, sentinel)
	}
	if c.Waiters() != 0 {
		t.Fatalf("Waiters() = %d, want 0", c.Waiters())
	}
}

// TestWithDeadlineCauseRealAndNilClock checks the cause variants on Real and a
// nil clock.
func TestWithDeadlineCauseRealAndNilClock(t *testing.T) {
	for _, tc := range []struct {
		name string
		c    clock.Clock
	}{
		{name: "Real", c: clock.Real()},
		{name: "nil", c: nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Run("already past", func(t *testing.T) {
				past := time.Now().Add(-time.Second)
				sentinel := errors.New("past cause")
				ctx, cancel := clock.WithDeadlineCause(context.Background(), tc.c, past, sentinel)
				defer cancel()

				if err := ctx.Err(); !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("Err() = %v, want context.DeadlineExceeded", err)
				}
				if cause := context.Cause(ctx); !errors.Is(cause, sentinel) {
					t.Fatalf("Cause() = %v, want %v", cause, sentinel)
				}
				got, ok := ctx.Deadline()
				if !ok || !got.Equal(past) {
					t.Fatalf("Deadline() = (%v, %v), want (%v, true)", got, ok, past)
				}
			})

			t.Run("short timeout cause", func(t *testing.T) {
				sentinel := errors.New("timeout cause")
				ctx, cancel := clock.WithTimeoutCause(context.Background(), tc.c, 5*time.Millisecond, sentinel)
				defer cancel()

				waitForContextDone(t, ctx)
				if err := ctx.Err(); !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("Err() = %v, want context.DeadlineExceeded", err)
				}
				if cause := context.Cause(ctx); !errors.Is(cause, sentinel) {
					t.Fatalf("Cause() = %v, want %v", cause, sentinel)
				}
			})
		})
	}
}
