package password

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/clock/clocktest"
	"github.com/vislake/speed/pkg/core/coretest"
)

// TestGovernorWaitFollowsTheClock checks that a capacity wait ends when the
// supplied clock passes the wait, with the manual clock far in the past and
// far in the future and with and without a real request deadline.
func TestGovernorWaitFollowsTheClock(t *testing.T) {
	starts := []struct {
		name  string
		start time.Time
	}{
		{name: "manual clock far in the past", start: time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)},
		{name: "manual clock far in the future", start: time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC)},
	}
	parents := []struct {
		name     string
		deadline time.Duration
	}{
		{name: "no request deadline"},
		{name: "request carries a real one-hour deadline", deadline: time.Hour},
	}
	const wait = time.Second
	for _, sc := range starts {
		for _, pc := range parents {
			t.Run(sc.name+"/"+pc.name, func(t *testing.T) {
				manual := clocktest.New(sc.start)
				g := NewGovernor(1, 1<<20, manual)
				e := parsed(t, cheapPBKDF2, "secret")
				release, err := g.acquire(context.Background(), 0, 0)
				if err != nil {
					t.Fatalf("taking the only slot: %v", err)
				}
				defer release()

				ctx := context.Background()
				if pc.deadline > 0 {
					var cancel context.CancelFunc
					ctx, cancel = context.WithTimeout(ctx, pc.deadline)
					defer cancel()
				}
				done := make(chan error, 1)
				go func() {
					_, err := g.Verify(ctx, e, "secret", wait)
					done <- err
				}()

				stop := time.NewTimer(coretest.Scale(5 * time.Second))
				defer stop.Stop()
				poll := time.NewTicker(time.Millisecond)
				defer poll.Stop()
				for {
					if at, ok := manual.NextDeadline(); ok && at.Equal(sc.start.Add(wait)) {
						break
					}
					select {
					case <-stop.C:
						t.Fatal("the governor's capacity wait is not armed on the manual clock")
					case <-poll.C:
					}
				}
				select {
				case err := <-done:
					t.Fatalf("the capacity wait returned before the manual clock advanced: %v", err)
				default:
				}
				manual.Advance(wait)
				select {
				case err := <-done:
					if !errors.Is(err, authn.ErrBusy) {
						t.Fatalf("the capacity wait returned %v, want one wrapping %v", err, authn.ErrBusy)
					}
				case <-time.After(coretest.Scale(5 * time.Second)):
					t.Fatal("the capacity wait did not end when the manual clock passed it")
				}
			})
		}
	}
}
