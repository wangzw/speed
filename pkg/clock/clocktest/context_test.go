package clocktest

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/clock"
	"github.com/vislake/speed/pkg/core/coretest"
)

// advanceOnReadClock embeds Manual and advances it from inside Now, returning
// the reading from before the advance for the first callsToAdvance calls.
type advanceOnReadClock struct {
	*Manual
	step           time.Duration
	callsToAdvance int
	calls          int
}

func (c *advanceOnReadClock) Now() time.Time {
	now := c.Manual.Now()
	c.calls++
	if c.calls <= c.callsToAdvance {
		c.Advance(c.step)
	}
	return now
}

// TestWithDeadlineHoldsAgainstAdvanceShortOfDeadline checks that an advance
// between WithDeadline's read and its arming does not move the deadline.
func TestWithDeadlineHoldsAgainstAdvanceShortOfDeadline(t *testing.T) {
	start := testStart()
	c := &advanceOnReadClock{
		Manual:         New(start),
		step:           5 * time.Second,
		callsToAdvance: 1,
	}
	t0 := start.Add(10 * time.Second)

	ctx, cancel := clock.WithDeadline(context.Background(), c, t0)
	defer cancel()

	deadline, ok := c.NextDeadline()
	if !ok || !deadline.Equal(t0) {
		t.Fatalf("NextDeadline() = (%v, %v), want (%v, true)", deadline, ok, t0)
	}
	if c.Waiters() != 1 {
		t.Fatalf("Waiters() = %d, want 1", c.Waiters())
	}

	c.Advance(t0.Sub(c.Manual.Now()))
	select {
	case <-ctx.Done():
	case <-time.After(coretest.Scale(5 * time.Second)):
		t.Fatal("Done() did not close after the clock reached the deadline")
	}
	if err := ctx.Err(); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Err() = %v, want context.DeadlineExceeded", err)
	}
}

// TestWithDeadlineEndsAtOnceWhenAdvancePassesDeadline checks that an advance
// past the deadline during WithDeadline ends the context before it returns.
func TestWithDeadlineEndsAtOnceWhenAdvancePassesDeadline(t *testing.T) {
	start := testStart()
	c := &advanceOnReadClock{
		Manual:         New(start),
		step:           15 * time.Second,
		callsToAdvance: 1,
	}
	t0 := start.Add(10 * time.Second)

	ctx, cancel := clock.WithDeadline(context.Background(), c, t0)
	defer cancel()

	if err := ctx.Err(); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Err() = %v, waiters %d, want context.DeadlineExceeded and 0 waiters", err, c.Waiters())
	}
	if cause := context.Cause(ctx); !errors.Is(cause, context.DeadlineExceeded) {
		t.Fatalf("Cause() = %v, want context.DeadlineExceeded", cause)
	}
	select {
	case <-ctx.Done():
	default:
		t.Fatal("Done() is not closed although the clock passed the deadline during the call")
	}
	if c.Waiters() != 0 {
		t.Fatalf("Waiters() = %d, want 0", c.Waiters())
	}
}

// TestWithDeadlineHoldsWhenRearmItselfIsRaced checks that a second advance
// during the re-arm still arms the timer at the deadline.
func TestWithDeadlineHoldsWhenRearmItselfIsRaced(t *testing.T) {
	start := testStart()
	c := &advanceOnReadClock{
		Manual:         New(start),
		step:           time.Second,
		callsToAdvance: 2,
	}
	t0 := start.Add(10 * time.Second)

	ctx, cancel := clock.WithDeadline(context.Background(), c, t0)
	defer cancel()

	if err := ctx.Err(); err != nil {
		t.Fatalf("Err() = %v, want nil", err)
	}
	deadline, ok := c.NextDeadline()
	if !ok || !deadline.Equal(t0) {
		t.Fatalf("NextDeadline() = (%v, %v), want (%v, true)", deadline, ok, t0)
	}
	if c.Waiters() != 1 {
		t.Fatalf("Waiters() = %d, want 1", c.Waiters())
	}
}

// TestWithDeadlineCancelStopsRearmedTimer checks that cancel removes the timer
// re-armed after an advance.
func TestWithDeadlineCancelStopsRearmedTimer(t *testing.T) {
	start := testStart()
	c := &advanceOnReadClock{
		Manual:         New(start),
		step:           5 * time.Second,
		callsToAdvance: 1,
	}
	t0 := start.Add(10 * time.Second)

	ctx, cancel := clock.WithDeadline(context.Background(), c, t0)
	deadline, ok := c.NextDeadline()
	if !ok || !deadline.Equal(t0) {
		t.Fatalf("NextDeadline() = (%v, %v), want (%v, true)", deadline, ok, t0)
	}
	cancel()
	<-ctx.Done()
	if c.Waiters() != 0 {
		t.Fatalf("Waiters() = %d after cancel, want 0", c.Waiters())
	}
}

// parentEndOnReadClock embeds Manual and cancels the parent from inside its
// second Now call, then advances the clock so the reading moves and returns
// the new reading once the context's timer is stopped.
type parentEndOnReadClock struct {
	*Manual
	cancelParent context.CancelFunc
	step         time.Duration
	reads        int
	parentEnded  bool
}

func (c *parentEndOnReadClock) Now() time.Time {
	c.reads++
	if c.reads != 2 {
		return c.Manual.Now()
	}
	c.cancelParent()
	for deadline := time.Now().Add(coretest.Scale(5 * time.Second)); c.Waiters() != 0 && time.Now().Before(deadline); {
		time.Sleep(time.Millisecond)
	}
	c.parentEnded = c.Waiters() == 0
	c.Advance(c.step)
	return c.Manual.Now()
}

// TestWithDeadlineDoesNotRearmAfterParentEndsInCall checks that a parent ending
// inside the second Now call leaves the context ended with no timer pending and
// no re-arm.
func TestWithDeadlineDoesNotRearmAfterParentEndsInCall(t *testing.T) {
	start := testStart()
	parent, cancelParent := context.WithCancel(context.Background())
	defer cancelParent()
	c := &parentEndOnReadClock{
		Manual:       New(start),
		cancelParent: cancelParent,
		step:         5 * time.Second,
	}
	t0 := start.Add(10 * time.Second)

	ctx, cancel := clock.WithDeadline(parent, c, t0)
	defer cancel()

	if !c.parentEnded {
		t.Fatal("the parent did not end inside the second Now call")
	}
	if err := ctx.Err(); !errors.Is(err, context.Canceled) {
		t.Fatalf("Err() = %v, waiters %d, want context.Canceled", err, c.Waiters())
	}
	select {
	case <-ctx.Done():
	default:
		t.Fatal("Done() is not closed although the parent ended during the call")
	}
	if c.Waiters() != 0 {
		t.Fatalf("Waiters() = %d, want 0: the ended context re-armed its timer", c.Waiters())
	}
	if c.reads != 2 {
		t.Fatalf("Now called %d times, want 2: the ended context kept re-arming", c.reads)
	}
}

// TestWithDeadlineBoundsRearmsForAlwaysMovingClock checks that a clock whose
// reading moves on every read returns and ends no earlier than the deadline.
func TestWithDeadlineBoundsRearmsForAlwaysMovingClock(t *testing.T) {
	start := testStart()
	const step = time.Millisecond
	c := &advanceOnReadClock{
		Manual:         New(start),
		step:           step,
		callsToAdvance: 1 << 30,
	}
	t0 := start.Add(time.Hour)

	ctx, cancel := clock.WithDeadline(context.Background(), c, t0)
	defer cancel()

	if err := ctx.Err(); err != nil {
		t.Fatalf("Err() = %v, want nil", err)
	}
	deadline, ok := c.NextDeadline()
	if !ok {
		t.Fatal("NextDeadline() reports no waiter")
	}
	if deadline.Before(t0) {
		t.Fatalf("NextDeadline() = %v, want no earlier than %v", deadline, t0)
	}
	if lateness := deadline.Sub(t0); lateness > step {
		t.Fatalf("NextDeadline() is %v late, want at most the %v step", lateness, step)
	}

	c.Advance(deadline.Sub(c.Manual.Now()) - time.Nanosecond)
	if err := ctx.Err(); err != nil {
		t.Fatalf("Err() = %v before the armed deadline", err)
	}
	c.Advance(time.Nanosecond)
	select {
	case <-ctx.Done():
	case <-time.After(coretest.Scale(5 * time.Second)):
		t.Fatal("Done() did not close after the clock reached the armed deadline")
	}
	if err := ctx.Err(); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Err() = %v, want context.DeadlineExceeded", err)
	}
}

// TestWithDeadlineConcurrentAdvanceKeepsDeadline checks the deadline under a
// concurrent Advance across many iterations.
func TestWithDeadlineConcurrentAdvanceKeepsDeadline(t *testing.T) {
	start := testStart()
	t0 := start.Add(10 * time.Second)
	const iterations = 2000
	for i := 0; i < iterations; i++ {
		m := New(start)
		advance := 5 * time.Second
		if i%2 == 1 {
			advance = 15 * time.Second
		}
		advanced := make(chan struct{})
		go func() {
			m.Advance(advance)
			close(advanced)
		}()
		ctx, cancel := clock.WithDeadline(context.Background(), m, t0)
		<-advanced

		if m.Now().Before(t0) {
			deadline, ok := m.NextDeadline()
			if !ok || !deadline.Equal(t0) {
				cancel()
				t.Fatalf("iteration %d: NextDeadline() = (%v, %v), want (%v, true)", i, deadline, ok, t0)
			}
		} else {
			select {
			case <-ctx.Done():
			case <-time.After(coretest.Scale(5 * time.Second)):
				cancel()
				t.Fatalf("iteration %d: Done() did not close after the clock reached %v", i, t0)
			}
		}
		cancel()
	}
}
