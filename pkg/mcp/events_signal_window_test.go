package mcp

import (
	"context"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/vislake/speed/pkg/clock"
	"github.com/vislake/speed/pkg/clock/clocktest"
	"github.com/vislake/speed/pkg/mcp/events"
)

type windowClock struct {
	*clocktest.Manual

	mu      sync.Mutex
	waitFor time.Duration
	hook    func()
}

func (c *windowClock) armOnNewTimer(wait time.Duration, hook func()) {
	c.mu.Lock()
	c.waitFor = wait
	c.hook = hook
	c.mu.Unlock()
}

func (c *windowClock) NewTimer(d time.Duration) clock.Timer {
	c.mu.Lock()
	hook := c.hook
	if hook == nil || d != c.waitFor {
		hook = nil
	} else {
		c.hook = nil
	}
	c.mu.Unlock()
	if hook != nil {
		hook()
	}
	return c.Manual.NewTimer(d)
}

// waitGuardRunReturned waits for the opening guard run's returned channel to
// close so its select case cannot wake the loop after the signal is closed.
func waitGuardRunReturned(sub *subscription) {
	sub.guardMu.Lock()
	returned := sub.guardReturned
	sub.guardMu.Unlock()
	if returned != nil {
		<-returned
	}
}

func countSourceReads(fake *fakeSource) func() int {
	var mu sync.Mutex
	reads := 0
	fake.setReadFunc(func(_ context.Context, after string, _ time.Time) (events.Page, error) {
		mu.Lock()
		reads++
		mu.Unlock()
		return events.Page{Cursor: after}, nil
	})
	return func() int {
		mu.Lock()
		defer mu.Unlock()
		return reads
	}
}

// TestRecheckClosedBetweenCheckAndSelectRunsGuardAtOnce checks that a recheck
// channel closed after the loop's top-of-iteration check and before its select
// is built runs the guard without waiting for a timed wake-up.
func TestRecheckClosedBetweenCheckAndSelectRunsGuardAtOnce(t *testing.T) {
	const guardEvery = time.Hour
	synctest.Test(t, func(t *testing.T) {
		start := time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)
		manual := clocktest.New(start)
		clk := &windowClock{Manual: manual}
		cursor := "0"
		req := subscriptionRequest(t, &cursor)
		req.heartbeat = guardEvery
		fake, _, sub, _ := newSubscriptionFixture(t, nil, req)
		recheck := make(chan struct{})
		stream := newRecheckStream(fake, recheck)
		attachRecheckStream(fake, stream)
		sub.guardEvery = guardEvery

		var mu sync.Mutex
		guardCalls := 0
		sub.guard = func(context.Context) (verdict, error) {
			mu.Lock()
			guardCalls++
			mu.Unlock()
			return verdict{}, nil
		}
		guardCount := func() int {
			mu.Lock()
			defer mu.Unlock()
			return guardCalls
		}
		clk.armOnNewTimer(guardEvery, func() {
			waitGuardRunReturned(sub)
			close(recheck)
		})

		ctx, cancel := context.WithCancel(withClock(context.Background(), clk))
		defer cancel()
		outcome := startSubscriptionRun(sub, ctx)
		synctest.Wait()
		if got := guardCount(); got != 2 {
			t.Fatalf("the guard ran %d times after a recheck closed between the loop's check and its select, want 2 before the clock advanced", got)
		}
		manual.Advance(time.Second)
		synctest.Wait()
		if got := guardCount(); got != 2 {
			t.Errorf("the guard ran %d times after the recheck was cleared, want 2", got)
		}
		if got := stream.recheckCount(); got != 1 {
			t.Errorf("Recheck was called %d times, want 1", got)
		}
		cancel()
		result := waitRecheckOutcome(t, outcome, "the subscription to end")
		if result.refused != nil || result.cause != nil {
			t.Fatalf("run returned (%v, %v)", result.refused, result.cause)
		}
		if got := fake.closeCount(); got != 1 {
			t.Errorf("Close was called %d times, want 1", got)
		}
	})
}

// TestChangedClosedBetweenCheckAndSelectReadsAtSpacing checks that a changed
// channel closed after the loop decided it open and before binding the select
// is read by the spacing deadline, not at the heartbeat.
func TestChangedClosedBetweenCheckAndSelectReadsAtSpacing(t *testing.T) {
	const heartbeat = time.Hour
	synctest.Test(t, func(t *testing.T) {
		start := time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)
		manual := clocktest.New(start)
		clk := &windowClock{Manual: manual}
		cursor := "0"
		req := subscriptionRequest(t, &cursor)
		req.heartbeat = heartbeat
		fake, _, sub, _ := newSubscriptionFixture(t, nil, req)
		sub.guardEvery = heartbeat
		reads := countSourceReads(fake)
		fake.mu.Lock()
		changed := fake.changed
		fake.mu.Unlock()
		clk.armOnNewTimer(heartbeat, func() {
			waitGuardRunReturned(sub)
			close(changed)
		})

		ctx, cancel := context.WithCancel(withClock(context.Background(), clk))
		defer cancel()
		outcome := startSubscriptionRun(sub, ctx)
		synctest.Wait()
		if got := reads(); got != 1 {
			t.Fatalf("the source was read %d times before the spacing elapsed, want 1", got)
		}
		manual.Advance(changedReadMinSpacing)
		synctest.Wait()
		if got := reads(); got != 2 {
			t.Fatalf("the change closed between the loop's check and its select read the source %d times by the %v spacing deadline, want 2", got, changedReadMinSpacing)
		}
		cancel()
		result := waitSubscription(t, outcome)
		if result.refused != nil || result.cause != nil {
			t.Fatalf("run returned (%v, %v)", result.refused, result.cause)
		}
	})
}

// TestChangedClosedWaitingForSpacingStaysBlockedUntilDeadline checks that a
// closed changed channel with its spacing not reached leaves the loop durably
// blocked until the clock reaches the deadline, then reads at once.
func TestChangedClosedWaitingForSpacingStaysBlockedUntilDeadline(t *testing.T) {
	const heartbeat = time.Hour
	synctest.Test(t, func(t *testing.T) {
		start := time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)
		manual := clocktest.New(start)
		clk := &windowClock{Manual: manual}
		cursor := "0"
		req := subscriptionRequest(t, &cursor)
		req.heartbeat = heartbeat
		fake, _, sub, _ := newSubscriptionFixture(t, nil, req)
		sub.guardEvery = heartbeat
		reads := countSourceReads(fake)
		fake.mu.Lock()
		changed := fake.changed
		fake.mu.Unlock()
		clk.armOnNewTimer(heartbeat, func() {
			waitGuardRunReturned(sub)
			close(changed)
		})

		ctx, cancel := context.WithCancel(withClock(context.Background(), clk))
		defer cancel()
		outcome := startSubscriptionRun(sub, ctx)
		synctest.Wait()
		if got := reads(); got != 1 {
			t.Fatalf("the source was read %d times while the changed signal waited for its spacing, want 1", got)
		}
		manual.Advance(changedReadMinSpacing - time.Nanosecond)
		synctest.Wait()
		if got := reads(); got != 1 {
			t.Fatalf("the source was read %d times before the spacing deadline, want 1", got)
		}
		manual.Advance(time.Nanosecond)
		synctest.Wait()
		if got := reads(); got != 2 {
			t.Fatalf("the source was read %d times at the spacing deadline %v, want 2; the clock is at %v",
				got, changedReadMinSpacing, manual.Now().Sub(start))
		}
		cancel()
		result := waitSubscription(t, outcome)
		if result.refused != nil || result.cause != nil {
			t.Fatalf("run returned (%v, %v)", result.refused, result.cause)
		}
	})
}
