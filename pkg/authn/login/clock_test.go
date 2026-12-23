package login

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/internal/clock"
	"github.com/vislake/speed/pkg/authn/internal/step"
	"github.com/vislake/speed/pkg/clock/clocktest"
	"github.com/vislake/speed/pkg/core/coretest"
)

type clockAbandoningMethod struct {
	*fakeMethod
	entered chan struct{}
	errs    chan error
}

func (m *clockAbandoningMethod) Abandon(ctx context.Context, _ authn.FlowState) error {
	close(m.entered)
	<-ctx.Done()
	err := ctx.Err()
	m.errs <- err
	return err
}

func loginClockCases() (starts []struct {
	name  string
	start time.Time
}, parents []struct {
	name     string
	deadline time.Duration
},
) {
	starts = []struct {
		name  string
		start time.Time
	}{
		{name: "manual clock far in the past", start: time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)},
		{name: "manual clock far in the future", start: time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC)},
	}
	parents = []struct {
		name     string
		deadline time.Duration
	}{
		{name: "no request deadline"},
		{name: "request carries a real one-hour deadline", deadline: time.Hour},
	}
	return starts, parents
}

func loginClockProduct(manual *clocktest.Manual) *product {
	return &product{
		settings: readerWith(map[string]string{ModuleName + "." + callBudgetKey: "1s"}),
		logger:   slog.New(slog.DiscardHandler),
		clock:    clock.From(manual),
		clk:      manual,
	}
}

func loginClockContext(deadline time.Duration) (context.Context, context.CancelFunc) {
	if deadline > 0 {
		return context.WithTimeout(context.Background(), deadline)
	}
	return context.WithCancel(context.Background())
}

// TestLoginCallBudgetFollowsTheClock checks that invoke's call budget runs on
// the injected clock, with the manual clock far in the past and far in the
// future and with and without a real request deadline.
func TestLoginCallBudgetFollowsTheClock(t *testing.T) {
	starts, parents := loginClockCases()
	for _, sc := range starts {
		for _, pc := range parents {
			t.Run(sc.name+"/"+pc.name, func(t *testing.T) {
				manual := clocktest.New(sc.start)
				p := loginClockProduct(manual)
				ctx, cancel := loginClockContext(pc.deadline)
				defer cancel()

				entered := make(chan struct{})
				type outcome struct {
					got authn.Step
					ok  bool
				}
				done := make(chan outcome, 1)
				go func() {
					got, ok := p.invoke(ctx, "password", func(cctx context.Context) (authn.Step, error) {
						close(entered)
						<-cctx.Done()
						return authn.StepProven(authn.Proof{
							Account: "acct1",
							Methods: []authn.Method{authn.MethodPassword},
						}), nil
					})
					done <- outcome{got: got, ok: ok}
				}()
				select {
				case <-entered:
				case <-time.After(coretest.Scale(5 * time.Second)):
					t.Fatal("the login method did not start")
				}
				if at, ok := manual.NextDeadline(); !ok || !at.Equal(sc.start.Add(time.Second)) {
					t.Fatalf("the call budget is armed at %v (present %v), want %v",
						at, ok, sc.start.Add(time.Second))
				}
				select {
				case out := <-done:
					t.Fatalf("invoke returned before the manual clock advanced: %+v", out)
				default:
				}
				manual.Advance(time.Second)
				select {
				case out := <-done:
					if !out.ok || step.KindOf(out.got) != step.KindUnavailable {
						t.Fatalf("a call past the call budget gave %s, ok=%v, want an outage",
							step.KindOf(out.got), out.ok)
					}
				case <-time.After(coretest.Scale(5 * time.Second)):
					t.Fatal("invoke did not return when the manual clock passed the call budget")
				}
			})
		}
	}
}

// TestLoginAbandonBudgetFollowsTheClock checks that releaseFlow's call budget
// runs on the injected clock.
func TestLoginAbandonBudgetFollowsTheClock(t *testing.T) {
	starts, parents := loginClockCases()
	for _, sc := range starts {
		for _, pc := range parents {
			t.Run(sc.name+"/"+pc.name, func(t *testing.T) {
				manual := clocktest.New(sc.start)
				p := loginClockProduct(manual)
				method := &clockAbandoningMethod{
					fakeMethod: &fakeMethod{name: "password"},
					entered:    make(chan struct{}),
					errs:       make(chan error, 1),
				}
				p.methods = map[string]authn.LoginMethod{"password": method}
				r := &routes{product: p}
				ctx, cancel := loginClockContext(pc.deadline)
				defer cancel()
				done := make(chan struct{})
				go func() {
					r.releaseFlow(ctx, record{State: stateFirst, Method: "password"}, "token")
					close(done)
				}()
				select {
				case <-method.entered:
				case <-time.After(coretest.Scale(5 * time.Second)):
					t.Fatal("the abandon callback did not start")
				}
				if at, ok := manual.NextDeadline(); !ok || !at.Equal(sc.start.Add(time.Second)) {
					t.Fatalf("the abandon budget is armed at %v (present %v), want %v",
						at, ok, sc.start.Add(time.Second))
				}
				select {
				case <-done:
					t.Fatal("releaseFlow returned before the manual clock advanced")
				default:
				}
				manual.Advance(time.Second)
				select {
				case <-done:
				case <-time.After(coretest.Scale(5 * time.Second)):
					t.Fatal("releaseFlow did not return when the manual clock passed the call budget")
				}
				select {
				case err := <-method.errs:
					if !errors.Is(err, context.DeadlineExceeded) {
						t.Fatalf("the abandon callback ended with %v, want %v", err, context.DeadlineExceeded)
					}
				default:
					t.Fatal("the abandon callback reported no context error")
				}
			})
		}
	}
}
