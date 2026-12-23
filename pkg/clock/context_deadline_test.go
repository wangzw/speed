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
