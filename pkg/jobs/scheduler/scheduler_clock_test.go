package scheduler

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/clock"
	"github.com/vislake/speed/pkg/clock/clocktest"
	"github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/jobs"
)

// TestTheDescriptorRequiresTheClockOptionally checks that the module declares
// the clock as an optional dependency.
func TestTheDescriptorRequiresTheClockOptionally(t *testing.T) {
	var found bool
	for _, req := range Module().Requires {
		if req.Token != (*clock.Clock)(nil) {
			continue
		}
		found = true
		if !req.Optional {
			t.Error("the clock requirement is required, want optional")
		}
	}
	if !found {
		t.Errorf("Requires = %+v, want the clock capability among them", Module().Requires)
	}
}

// TestTheTickerFollowsTheManualClock checks that the scheduler arms its tick
// deadline on the injected clock and derives each tick's windows from the
// clock's reading.
func TestTheTickerFollowsTheManualClock(t *testing.T) {
	const (
		tick     = 30 * time.Second
		interval = 20 * time.Second
	)
	start := epochAligned.Add(30 * time.Second)
	manual := clocktest.New(start)

	err := driveSchedulerWithClock(t, manual, tick, interval, func(_ context.Context, q *fakeQueue) error {
		if err := waitBounded("the startup tick", func() bool { return q.tried() >= 1 }); err != nil {
			return err
		}
		if err := waitBounded("the ticker armed on the manual clock", func() bool {
			return manual.Waiters() == 1
		}); err != nil {
			return err
		}
		deadline, ok := manual.NextDeadline()
		if !ok || !deadline.Equal(start.Add(tick)) {
			t.Errorf("the tick is due at %s (armed %t), want %s", deadline, ok, start.Add(tick))
		}

		manual.Advance(tick - time.Second)
		if got := q.tried(); got != 1 {
			t.Errorf("advancing the clock short of the tick made %d enqueue attempts, want 1", got)
		}

		manual.Advance(time.Second)
		if err := waitBounded("the next tick", func() bool { return q.tried() >= 3 }); err != nil {
			return err
		}

		accepted := q.acceptedJobs()
		if len(accepted) != 3 {
			t.Fatalf("two ticks enqueued %d jobs, want 3: one from startup and two from the next tick", len(accepted))
		}
		got := make([]string, 0, len(accepted))
		for _, j := range accepted {
			got = append(got, j.task.IdempotencyKey)
		}
		want := []string{
			windowKey("orders.reconcile", epochAligned.Add(20*time.Second)),
			windowKey("orders.reconcile", epochAligned.Add(40*time.Second)),
			windowKey("orders.reconcile", epochAligned.Add(60*time.Second)),
		}
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Errorf("the enqueued keys are %v, want %v", got, want)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("driving the scheduler: %v", err)
	}
}

// TestStopReturnsWithoutAdvancingTheClock checks that stopping the scheduler
// returns while the manual clock is never advanced past the tick.
func TestStopReturnsWithoutAdvancingTheClock(t *testing.T) {
	manual := clocktest.New(epochAligned)
	err := driveSchedulerWithClock(t, manual, time.Hour, 20*time.Second, func(_ context.Context, q *fakeQueue) error {
		if err := waitBounded("the startup tick", func() bool { return q.tried() >= 1 }); err != nil {
			return err
		}
		return waitBounded("the ticker armed on the manual clock", func() bool { return manual.Waiters() == 1 })
	})
	if err != nil {
		t.Fatalf("driving the scheduler: %v", err)
	}
}

func driveSchedulerWithClock(t *testing.T, manual *clocktest.Manual, tick, interval time.Duration,
	action func(context.Context, *fakeQueue) error,
) error {
	t.Helper()
	q := newQueue()
	reg := core.New()
	reg.Register(config.Module())
	reg.Supply(configWith{tick: tick}, config.ModuleName)
	reg.Register(clock.Module())
	reg.Supply(manual, clock.ModuleName)
	reg.Register(providingQueue(q))
	reg.Register(providingHandlers(handlersFor("orders.reconcile")))
	reg.Register(providingCatalog(newCatalog(active("acme"))))
	reg.Register(declaringSchedules("test.shop",
		jobs.Schedule{Key: "orders.reconcile", Type: "orders.reconcile", Interval: interval}))
	reg.Register(Module())

	return reg.Drive(context.Background(), core.Drive{
		Depth:        core.StageStart,
		Participants: []string{"test.queue", "test.handlers", "test.catalog", "test.shop", ModuleName},
		Action: func(ctx context.Context, _ *core.Registry) error {
			return action(ctx, q)
		},
	})
}

func waitBounded(what string, cond func() bool) error {
	deadline := time.Now().Add(coretest.Scale(time.Second))
	for !cond() {
		if time.Now().After(deadline) {
			return fmt.Errorf("timed out waiting for %s", what)
		}
		time.Sleep(time.Millisecond)
	}
	return nil
}
