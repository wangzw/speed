package gate

import (
	"context"
	"errors"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/authn"
	pkgclock "github.com/vislake/speed/pkg/clock"
	"github.com/vislake/speed/pkg/clock/clocktest"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/core/coretest"
)

func waitForCallEnd(t *testing.T, c call) {
	t.Helper()
	stop := time.NewTimer(coretest.Scale(5 * time.Second))
	defer stop.Stop()
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	for c.ctx.Err() == nil {
		select {
		case <-stop.C:
			t.Fatal("the call did not end when the budget passed")
		case <-tick.C:
		}
	}
}

// TestTheGatewayModuleTakesItsClockFromTheRegistry checks that the gateway
// built by its descriptor uses the clock the registry supplies.
func TestTheGatewayModuleTakesItsClockFromTheRegistry(t *testing.T) {
	starts := []struct {
		name  string
		start time.Time
	}{
		{name: "manual clock far in the past", start: time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)},
		{name: "manual clock far in the future", start: time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC)},
	}
	for _, sc := range starts {
		t.Run(sc.name, func(t *testing.T) {
			manual := clocktest.New(sc.start)
			var got *gateway
			err := assembly{
				body:     guarding("public"),
				router:   routerWith("public"),
				backends: []authn.Verifier{basicBackend("static", "static.")},
				supplied: []supply{{
					module:   pkgclock.ModuleName,
					token:    (*pkgclock.Clock)(nil),
					instance: manual,
				}},
			}.drive(t, func(_ context.Context, reg *core.Registry) error {
				delivered, err := core.Resolve[authn.Gate](reg)
				if err != nil {
					return err
				}
				g, ok := delivered.(*gateway)
				if !ok {
					return errors.New("the delivered instance is not the gateway")
				}
				got = g
				return nil
			})
			if err != nil {
				t.Fatalf("the drive failed: %v", err)
			}
			if got == nil {
				t.Fatal("the registry delivered no gateway")
			}
			if got.clk != manual {
				t.Error("the gateway did not take its clock from the registry")
			}
			if now := got.clock.Now(); !now.Equal(sc.start) {
				t.Errorf("the gateway reads %v, want the manual clock's %v", now, sc.start)
			}
		})
	}
}

// TestTheCallBudgetRunsOnTheInjectedClock checks that the gateway's per-call
// budget expires when the supplied clock reaches it and not before.
func TestTheCallBudgetRunsOnTheInjectedClock(t *testing.T) {
	start := time.Date(2027, time.May, 6, 7, 8, 9, 0, time.UTC)
	manual := clocktest.New(start)
	g, err := newGateway(settings{endpoints: []string{"public"}, budget: time.Second, inFlight: 1})
	if err != nil {
		t.Fatalf("newGateway: %v", err)
	}
	g.clk = manual
	c, err := g.enter(context.Background())
	if err != nil {
		t.Fatalf("enter: %v", err)
	}
	defer c.release()
	if at, ok := c.ctx.Deadline(); ok {
		t.Fatalf("the call Deadline() is %v, %v, want none on a clock context", at, ok)
	}
	if at, ok := manual.NextDeadline(); !ok || !at.Equal(start.Add(time.Second)) {
		t.Fatalf("the call budget is armed at %v (present %v), want %v", at, ok, start.Add(time.Second))
	}
	manual.Advance(time.Second - time.Nanosecond)
	if at, ok := manual.NextDeadline(); !ok || !at.Equal(start.Add(time.Second)) {
		t.Fatalf("the call deadline moved before the budget passed: %v (present %v)", at, ok)
	}
	if err := c.ctx.Err(); err != nil {
		t.Fatalf("the call ended before the budget passed: %v", err)
	}
	manual.Advance(time.Nanosecond)
	waitForCallEnd(t, c)
	if !errors.Is(c.ctx.Err(), context.DeadlineExceeded) {
		t.Errorf("the call ended with %v, want context.DeadlineExceeded", c.ctx.Err())
	}
	if !c.overran() {
		t.Error("the call that ran out the budget is not counted as the gateway's")
	}
}

// TestTheGateOwnsABudgetThatFiredBeforeTheRequestEnded checks that a budget
// that fired before the request context ended stays the gateway's, even when
// the request is cancelled before the budget's callback runs.
func TestTheGateOwnsABudgetThatFiredBeforeTheRequestEnded(t *testing.T) {
	const runs = 200
	t.Run("manual clock", func(t *testing.T) {
		misattributed := 0
		for i := 0; i < runs; i++ {
			manual := clocktest.New(time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC))
			g, err := newGateway(settings{endpoints: []string{"public"}, budget: time.Second, inFlight: 1})
			if err != nil {
				t.Fatal(err)
			}
			g.clk = manual
			req, cancelReq := context.WithCancel(context.Background())
			c, err := g.enter(req)
			if err != nil {
				t.Fatal(err)
			}
			manual.Advance(time.Second)
			<-c.ctx.Done()
			cancelReq()
			if !c.overran() {
				misattributed++
			}
			c.release()
		}
		t.Logf("manual clock: misattributed %d of %d", misattributed, runs)
		if misattributed > 0 {
			t.Errorf("manual clock: a budget that fired first was not counted as the gateway's in %d of %d runs",
				misattributed, runs)
		}
	})
	t.Run("real clock", func(t *testing.T) {
		misattributed := 0
		for i := 0; i < runs; i++ {
			g, err := newGateway(settings{endpoints: []string{"public"}, budget: time.Millisecond, inFlight: 1})
			if err != nil {
				t.Fatal(err)
			}
			req, cancelReq := context.WithCancel(context.Background())
			c, err := g.enter(req)
			if err != nil {
				t.Fatal(err)
			}
			<-c.ctx.Done()
			cancelReq()
			if !c.overran() {
				misattributed++
			}
			c.release()
		}
		t.Logf("real clock: misattributed %d of %d", misattributed, runs)
		if misattributed > 0 {
			t.Errorf("real clock: a budget that fired first was not counted as the gateway's in %d of %d runs",
				misattributed, runs)
		}
	})
}

// TestTheCallBudgetArrivesAsTheContextDeadlineOnTheRealClock checks that the
// budget arrives as the call context's deadline on the real clock, as
// authn.Verifier promises.
func TestTheCallBudgetArrivesAsTheContextDeadlineOnTheRealClock(t *testing.T) {
	g, err := newGateway(settings{endpoints: []string{"public"}, budget: time.Hour, inFlight: 1})
	if err != nil {
		t.Fatalf("newGateway: %v", err)
	}
	before := time.Now()
	c, err := g.enter(context.Background())
	if err != nil {
		t.Fatalf("enter: %v", err)
	}
	defer c.release()
	dl, ok := c.ctx.Deadline()
	if !ok || dl.Before(before.Add(time.Hour)) || dl.After(time.Now().Add(time.Hour)) {
		t.Errorf("the call budget does not arrive as ctx's deadline: %v, %v", dl, ok)
	}
}

// TestABackendDerivedContextEndsWithDeadlineExceededOnTheRealClock checks that
// a context a backend derives from the call context ends with
// DeadlineExceeded once the budget runs out on the real clock.
func TestABackendDerivedContextEndsWithDeadlineExceededOnTheRealClock(t *testing.T) {
	g, err := newGateway(settings{endpoints: []string{"public"}, budget: 5 * time.Millisecond, inFlight: 1})
	if err != nil {
		t.Fatalf("newGateway: %v", err)
	}
	c, err := g.enter(context.Background())
	if err != nil {
		t.Fatalf("enter: %v", err)
	}
	defer c.release()
	child, cancel := context.WithCancel(c.ctx)
	defer cancel()
	timed, cancelTimed := context.WithTimeout(c.ctx, time.Hour)
	defer cancelTimed()
	<-child.Done()
	<-timed.Done()
	if !errors.Is(child.Err(), context.DeadlineExceeded) {
		t.Errorf("a derived WithCancel ended with %v, want DeadlineExceeded", child.Err())
	}
	if !errors.Is(timed.Err(), context.DeadlineExceeded) {
		t.Errorf("a derived WithTimeout ended with %v, want DeadlineExceeded", timed.Err())
	}
}

// TestABackendDerivedContextEndsWithDeadlineExceededOnTheManualClock checks
// that a context a backend derives from the call context ends with
// DeadlineExceeded once the manual clock passes the budget.
func TestABackendDerivedContextEndsWithDeadlineExceededOnTheManualClock(t *testing.T) {
	manual := clocktest.New(time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC))
	g, err := newGateway(settings{endpoints: []string{"public"}, budget: time.Second, inFlight: 1})
	if err != nil {
		t.Fatalf("newGateway: %v", err)
	}
	g.clk = manual
	c, err := g.enter(context.Background())
	if err != nil {
		t.Fatalf("enter: %v", err)
	}
	defer c.release()
	child, cancel := context.WithCancel(c.ctx)
	defer cancel()
	manual.Advance(time.Second)
	<-child.Done()
	if !errors.Is(child.Err(), context.DeadlineExceeded) {
		t.Errorf("a derived WithCancel ended with %v, want DeadlineExceeded", child.Err())
	}
}

// TestTheGateOwnsABudgetWhoseContextDeadlineFiredFirst checks that a budget
// whose context ended with its own DeadlineExceeded while the request was
// live counts as the gateway's.
func TestTheGateOwnsABudgetWhoseContextDeadlineFiredFirst(t *testing.T) {
	manual := clocktest.New(time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC))
	g, err := newGateway(settings{endpoints: []string{"public"}, budget: time.Second, inFlight: 1})
	if err != nil {
		t.Fatalf("newGateway: %v", err)
	}
	g.clk = manual
	c, err := g.enter(context.Background())
	if err != nil {
		t.Fatalf("enter: %v", err)
	}
	defer c.release()
	manual.Advance(time.Second)
	waitForCallEnd(t, c)
	if err := c.request.Err(); err != nil {
		t.Fatalf("the request's context ended with %v; want it live for the ownership check", err)
	}
	if !c.overran() {
		t.Error("the budget context ending with DeadlineExceeded while the request was live is not counted as the gateway's")
	}
}

// TestTheGateBudgetOwnershipUnderARealRequestDeadline checks that a one-second
// budget under a one-hour real request deadline is counted as the gateway's
// with the manual clock far in the past and far in the future.
func TestTheGateBudgetOwnershipUnderARealRequestDeadline(t *testing.T) {
	starts := []struct {
		name  string
		start time.Time
	}{
		{name: "manual clock far in the past", start: time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)},
		{name: "manual clock far in the future", start: time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC)},
	}
	for _, sc := range starts {
		t.Run(sc.name, func(t *testing.T) {
			manual := clocktest.New(sc.start)
			g, err := newGateway(settings{endpoints: []string{"public"}, budget: time.Second, inFlight: 1})
			if err != nil {
				t.Fatalf("newGateway: %v", err)
			}
			g.clk = manual
			requestCtx, cancelRequest := context.WithTimeout(context.Background(), time.Hour)
			defer cancelRequest()
			wantRequestDeadline, _ := requestCtx.Deadline()

			c, err := g.enter(requestCtx)
			if err != nil {
				t.Fatalf("enter: %v", err)
			}
			defer c.release()
			got, ok := c.ctx.Deadline()
			if !ok || !got.Equal(wantRequestDeadline) {
				t.Fatalf("the call Deadline() = %v, %v, want the request's %v, true", got, ok, wantRequestDeadline)
			}
			if at, ok := manual.NextDeadline(); !ok || !at.Equal(sc.start.Add(time.Second)) {
				t.Fatalf("the call budget is armed at %v (present %v), want %v", at, ok, sc.start.Add(time.Second))
			}

			manual.Advance(time.Second)
			waitForCallEnd(t, c)
			if err := c.ctx.Err(); !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("the call ended with %v, want context.DeadlineExceeded", err)
			}
			if err := c.request.Err(); err != nil {
				t.Fatalf("the request's context ended with %v; want it live for the ownership check", err)
			}
			if !c.overran() {
				t.Error("the budget that fired is not counted as the gateway's")
			}
			if err := c.abandoned(); err != nil {
				t.Errorf("the gate's own budget is reported as abandoned: %v", err)
			}
		})
	}
}

// TestTheGateOwnsABudgetThatFiredFirstUnderLoad checks that a budget that
// fired first stays the gateway's when busy goroutines delay the delivery of
// the budget timer and the request's own end.
func TestTheGateOwnsABudgetThatFiredFirstUnderLoad(t *testing.T) {
	const runs = 1000
	const budget = time.Millisecond
	for _, load := range []struct {
		name    string
		burners int
	}{
		{name: "two busy goroutines", burners: 2},
		{name: "eight busy goroutines", burners: 8},
	} {
		t.Run(load.name, func(t *testing.T) {
			stop := make(chan struct{})
			var wg sync.WaitGroup
			for b := 0; b < load.burners; b++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					for {
						select {
						case <-stop:
							return
						default:
							runtime.Gosched()
						}
					}
				}()
			}
			defer func() {
				close(stop)
				wg.Wait()
			}()

			bound := time.NewTimer(coretest.Scale(30 * time.Second))
			defer bound.Stop()
			misattributed := 0
			for i := 0; i < runs; i++ {
				g, err := newGateway(settings{endpoints: []string{"public"}, budget: budget, inFlight: 1})
				if err != nil {
					t.Fatal(err)
				}
				req, cancelReq := context.WithCancel(context.Background())
				c, err := g.enter(req)
				if err != nil {
					t.Fatal(err)
				}
				select {
				case <-c.ctx.Done():
				case <-bound.C:
					cancelReq()
					c.release()
					t.Fatalf("round %d of %d did not reach the budget within the bound", i, runs)
				}
				cancelReq()
				if !c.overran() {
					misattributed++
				}
				c.release()
			}
			t.Logf("%s: the budget fired first and the request left after; misattributed %d of %d",
				load.name, misattributed, runs)
			if misattributed > 0 {
				t.Errorf("%s: a budget that fired first was not counted as the gateway's in %d of %d runs",
					load.name, misattributed, runs)
			}
		})
	}
}
