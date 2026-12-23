package http

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/clock"
	"github.com/vislake/speed/pkg/clock/clocktest"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/core/coretest"
)

// TestTheDrainTimeoutFollowsTheSuppliedClock checks that Stop arms the
// drain-timeout on the supplied clock at the clock's reading plus the
// drain-timeout, waits until the clock reaches it, and then reports
// ErrDrainTimeout and cuts the connection.
func TestTheDrainTimeoutFollowsTheSuppliedClock(t *testing.T) {
	start := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	manual := clocktest.New(start)
	drain := time.Hour
	gate := newGateHandler(t)

	reg := core.New()
	reg.Register(clock.Module())
	reg.Supply(manual, clock.ModuleName)
	supplyConfig(reg, endpointsAt(drain, "public"))
	reg.Register(Module())

	serving := make(chan struct{}, 1)
	hold := &stageProbe{
		name:     "probe.holds-a-request",
		requires: requiresRouter(),
		onInit:   routeOn("public", "GET", "/things", gate.gin),
		onServe: func(*core.Registry) error {
			serving <- struct{}{}
			return nil
		},
	}
	reg.Register(hold.module())

	a := runAssembly(t, reg)
	waitFor(t, serving, "the endpoint to bind")

	r, err := routerFrom(a.reg)
	if err != nil {
		t.Fatalf("taking this module's product out of the registry: %v", err)
	}
	addr, err := boundAddr(r, "public")
	if err != nil {
		t.Fatalf("finding the address the endpoint bound: %v", err)
	}

	inFlight := make(chan error, 1)
	go func() {
		_, err := getStatus(context.Background(), addr, "/things")
		inFlight <- err
	}()
	waitFor(t, gate.entered, "the request to reach the handler")

	a.cancel()
	wantDeadline := start.Add(drain)
	if !waitForManualDeadline(manual, wantDeadline, coretest.Scale(5*time.Second)) {
		gate.letGo()
		got, ok := manual.NextDeadline()
		t.Fatalf("Stop armed no drain deadline on the supplied manual clock at %s: "+
			"Waiters=%d, NextDeadline=(%s, %v)", wantDeadline, manual.Waiters(), got, ok)
	}
	if got := manual.Waiters(); got != 1 {
		t.Errorf("the drain armed %d waiters on the manual clock, want 1", got)
	}
	if got, ok := manual.NextDeadline(); !ok || !got.Equal(wantDeadline) {
		t.Errorf("NextDeadline = (%s, %v), want (%s, true)", got, ok, wantDeadline)
	}

	select {
	case err := <-a.result:
		a.mu.Lock()
		a.finished, a.err = true, err
		a.mu.Unlock()
		t.Fatalf("the drain ended before the manual clock reached the drain-timeout: %v", err)
	case <-time.After(coretest.Scale(200 * time.Millisecond)):
	}

	manual.Advance(drain)
	runErr := a.wait(t)
	if !errors.Is(runErr, ErrDrainTimeout) {
		t.Fatalf("a drain cut at the manual clock's deadline came back with %v, not ErrDrainTimeout", runErr)
	}
	mustContain(t, runErr.Error(), `"public"`, "the listener that did not drain")
	mustContain(t, runErr.Error(), drain.String(), "the timeout that expired")

	select {
	case clientErr := <-inFlight:
		if clientErr == nil {
			t.Error("the client got a complete response, so the connection was not cut")
		}
	case <-time.After(waitDeadline()):
		t.Fatal("the client was left hanging, so the connection was not cut")
	}
}

func waitForManualDeadline(manual *clocktest.Manual, want time.Time, limit time.Duration) bool {
	deadline := time.Now().Add(limit)
	for {
		if got, ok := manual.NextDeadline(); ok && got.Equal(want) {
			return true
		}
		if !time.Now().Before(deadline) {
			return false
		}
		time.Sleep(time.Millisecond)
	}
}
