package manager

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/core/coretest"
)

// callsMarkManager builds a test manager with one running sandbox that serves
// calls and whose mark is free.
func callsMarkManager(t *testing.T, e engine, id string) (*testManager, sandboxRef) {
	t.Helper()
	tm := newTestManager(t, e)
	seedSandbox(t, tm, id)
	leaseUpdate(t, tm, id, map[string]any{"calls": true})
	return tm, leaseRef(id)
}

// callsMarkSlack is how far a stored expiry may differ from the database clock
// read around the statement.
func callsMarkSlack() int64 { return coretest.Scale(10 * time.Second).Milliseconds() }

func checkCallsMarkExpiry(t *testing.T, tm *testManager, got int64, before time.Time) {
	t.Helper()
	want := before.UnixMilli() + tm.tunables.LeaseDuration.Milliseconds()
	if slack := callsMarkSlack(); got < want-slack || got > want+slack {
		t.Errorf("calls_lease_until = %d, want about %d (now plus the lease duration)", got, want)
	}
}

// TestCallsLeaseAcquire checks that the mark is taken only on a running
// sandbox that serves calls and whose mark has expired on the database clock,
// that every other case is "not taken" and not an error, and that of several
// concurrent takers exactly one wins.
func TestCallsLeaseAcquire(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		t.Run("expired mark is taken", func(t *testing.T) {
			tm, ref := callsMarkManager(t, e, "sbx-1")
			before := time.Now()
			holder, ok, err := tm.m.acquireCallsMark(t.Context(), ref)
			if err != nil || !ok || holder == "" {
				t.Fatalf("acquireCallsMark = %q, %v, %v; want a holder and ok", holder, ok, err)
			}
			stored := leaseStored(t, tm, "sbx-1")
			if stored.CallsHolder != holder {
				t.Errorf("calls_holder = %q, want %q", stored.CallsHolder, holder)
			}
			checkCallsMarkExpiry(t, tm, stored.CallsLeaseUntil, before)
		})
		t.Run("a lapsed mark of another holder is taken over", func(t *testing.T) {
			tm, ref := callsMarkManager(t, e, "sbx-1")
			leaseUpdate(t, tm, "sbx-1", map[string]any{"calls_holder": "old", "calls_lease_until": 1})
			holder, ok, err := tm.m.acquireCallsMark(t.Context(), ref)
			if err != nil || !ok {
				t.Fatalf("acquireCallsMark = %q, %v, %v; want ok", holder, ok, err)
			}
			if got := leaseStored(t, tm, "sbx-1").CallsHolder; got != holder {
				t.Errorf("calls_holder = %q, want %q", got, holder)
			}
		})
		t.Run("sandbox without calls is not taken", func(t *testing.T) {
			tm, ref := callsMarkManager(t, e, "sbx-1")
			leaseUpdate(t, tm, "sbx-1", map[string]any{"calls": false})
			assertCallsMarkNotTaken(t, tm, ref, "sbx-1")
		})
		t.Run("suspended sandbox is not taken", func(t *testing.T) {
			tm, ref := callsMarkManager(t, e, "sbx-1")
			leaseUpdate(t, tm, "sbx-1", map[string]any{"state": rowStateSuspended})
			assertCallsMarkNotTaken(t, tm, ref, "sbx-1")
		})
		t.Run("a mark that has not expired is not taken", func(t *testing.T) {
			tm, ref := callsMarkManager(t, e, "sbx-1")
			until := time.Now().Add(time.Hour).UnixMilli()
			leaseUpdate(t, tm, "sbx-1", map[string]any{"calls_holder": "other", "calls_lease_until": until})
			assertCallsMarkNotTaken(t, tm, ref, "sbx-1")
			stored := leaseStored(t, tm, "sbx-1")
			if stored.CallsHolder != "other" || stored.CallsLeaseUntil != until {
				t.Errorf("the other holder's mark changed to %q until %d", stored.CallsHolder, stored.CallsLeaseUntil)
			}
		})
		t.Run("a missing row is not taken", func(t *testing.T) {
			tm, _ := callsMarkManager(t, e, "sbx-1")
			holder, ok, err := tm.m.acquireCallsMark(t.Context(), leaseRef("sbx-missing"))
			if err != nil || ok || holder != "" {
				t.Errorf("acquireCallsMark = %q, %v, %v; want nothing taken and no error", holder, ok, err)
			}
		})
		t.Run("a row of another tenant is not taken", func(t *testing.T) {
			tm, _ := callsMarkManager(t, e, "sbx-1")
			ref := sandboxRef{TenantID: "other-tenant", ID: "sbx-1"}
			if _, ok, err := tm.m.acquireCallsMark(t.Context(), ref); err != nil || ok {
				t.Errorf("acquireCallsMark = %v, %v; want nothing taken and no error", ok, err)
			}
		})
		t.Run("expiry is judged on the database clock", func(t *testing.T) {
			tm, ref := callsMarkManager(t, e, "sbx-1")
			leaseUpdate(t, tm, "sbx-1", map[string]any{
				"calls_holder": "other", "calls_lease_until": time.Now().Add(time.Hour).UnixMilli(),
			})
			tm.manual.Advance(48 * time.Hour)
			assertCallsMarkNotTaken(t, tm, ref, "sbx-1")
		})
		t.Run("a database failure is an error", func(t *testing.T) {
			tm, ref := callsMarkManager(t, e, "sbx-1")
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			if _, ok, err := tm.m.acquireCallsMark(ctx, ref); err == nil || ok {
				t.Errorf("acquireCallsMark under a cancelled context = %v, %v; want an error", ok, err)
			}
		})
		t.Run("only one of several takers wins", func(t *testing.T) {
			tm, ref := callsMarkManager(t, e, "sbx-1")
			const takers = 8
			var (
				wg      sync.WaitGroup
				mu      sync.Mutex
				winners []string
				start   = make(chan struct{})
			)
			for range takers {
				wg.Go(func() {
					<-start
					holder, ok, err := tm.m.acquireCallsMark(t.Context(), ref)
					if err != nil {
						t.Errorf("acquireCallsMark: %v", err)
						return
					}
					if ok {
						mu.Lock()
						winners = append(winners, holder)
						mu.Unlock()
					}
				})
			}
			close(start)
			wg.Wait()
			if len(winners) != 1 {
				t.Fatalf("%d takers won, want exactly one", len(winners))
			}
			if got := leaseStored(t, tm, "sbx-1").CallsHolder; got != winners[0] {
				t.Errorf("calls_holder = %q, want the winner %q", got, winners[0])
			}
		})
	})
}

func assertCallsMarkNotTaken(t *testing.T, tm *testManager, ref sandboxRef, id string) {
	t.Helper()
	before := leaseStored(t, tm, id)
	holder, ok, err := tm.m.acquireCallsMark(t.Context(), ref)
	if err != nil || ok || holder != "" {
		t.Errorf("acquireCallsMark = %q, %v, %v; want nothing taken and no error", holder, ok, err)
	}
	after := leaseStored(t, tm, id)
	if after.CallsHolder != before.CallsHolder || after.CallsLeaseUntil != before.CallsLeaseUntil {
		t.Errorf("the mark changed from %q until %d to %q until %d", before.CallsHolder,
			before.CallsLeaseUntil, after.CallsHolder, after.CallsLeaseUntil)
	}
}

// TestCallsLeaseRenew checks that a renewal pushes the expiry only while the
// mark is still the caller's and the sandbox still runs, and otherwise reports
// the mark lost and leaves the expiry alone.
func TestCallsLeaseRenew(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		t.Run("own mark is extended", func(t *testing.T) {
			tm, ref := callsMarkManager(t, e, "sbx-1")
			holder, ok, err := tm.m.acquireCallsMark(t.Context(), ref)
			if err != nil || !ok {
				t.Fatalf("acquireCallsMark = %v, %v", ok, err)
			}
			leaseUpdate(t, tm, "sbx-1", map[string]any{"calls_lease_until": time.Now().Add(time.Second).UnixMilli()})
			before := time.Now()
			lost, err := tm.m.renewCallsMark(t.Context(), ref, holder)
			if err != nil || lost {
				t.Fatalf("renewCallsMark = %v, %v; want kept", lost, err)
			}
			stored := leaseStored(t, tm, "sbx-1")
			checkCallsMarkExpiry(t, tm, stored.CallsLeaseUntil, before)
			if stored.CallsHolder != holder {
				t.Errorf("calls_holder = %q, want %q", stored.CallsHolder, holder)
			}
		})
		t.Run("a mark that changed hands is lost", func(t *testing.T) {
			tm, ref := callsMarkManager(t, e, "sbx-1")
			holder, _, err := tm.m.acquireCallsMark(t.Context(), ref)
			if err != nil {
				t.Fatalf("acquireCallsMark: %v", err)
			}
			leaseUpdate(t, tm, "sbx-1", map[string]any{"calls_holder": "other", "calls_lease_until": 12345})
			lost, err := tm.m.renewCallsMark(t.Context(), ref, holder)
			if err != nil || !lost {
				t.Fatalf("renewCallsMark = %v, %v; want lost", lost, err)
			}
			if got := leaseStored(t, tm, "sbx-1").CallsLeaseUntil; got != 12345 {
				t.Errorf("calls_lease_until = %d, want it unchanged at 12345", got)
			}
		})
		t.Run("a sandbox that left running is lost", func(t *testing.T) {
			tm, ref := callsMarkManager(t, e, "sbx-1")
			holder, _, err := tm.m.acquireCallsMark(t.Context(), ref)
			if err != nil {
				t.Fatalf("acquireCallsMark: %v", err)
			}
			leaseUpdate(t, tm, "sbx-1", map[string]any{"state": rowStateSuspended, "calls_lease_until": 12345})
			lost, err := tm.m.renewCallsMark(t.Context(), ref, holder)
			if err != nil || !lost {
				t.Fatalf("renewCallsMark = %v, %v; want lost", lost, err)
			}
			if got := leaseStored(t, tm, "sbx-1").CallsLeaseUntil; got != 12345 {
				t.Errorf("calls_lease_until = %d, want it unchanged at 12345", got)
			}
		})
		t.Run("a database failure is an error and not a loss", func(t *testing.T) {
			tm, ref := callsMarkManager(t, e, "sbx-1")
			holder, _, err := tm.m.acquireCallsMark(t.Context(), ref)
			if err != nil {
				t.Fatalf("acquireCallsMark: %v", err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			lost, err := tm.m.renewCallsMark(ctx, ref, holder)
			if err == nil || lost {
				t.Errorf("renewCallsMark under a cancelled context = %v, %v; want an error and not lost", lost, err)
			}
		})
	})
}

// TestCallsLeaseReleaseConditional checks that releasing clears the mark only
// while it is still the caller's, and that a mark that changed hands is left
// alone without an error.
func TestCallsLeaseReleaseConditional(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		t.Run("own mark is cleared", func(t *testing.T) {
			tm, ref := callsMarkManager(t, e, "sbx-1")
			holder, _, err := tm.m.acquireCallsMark(t.Context(), ref)
			if err != nil {
				t.Fatalf("acquireCallsMark: %v", err)
			}
			if err = tm.m.releaseCallsMark(t.Context(), ref, holder); err != nil {
				t.Fatalf("releaseCallsMark: %v", err)
			}
			stored := leaseStored(t, tm, "sbx-1")
			if stored.CallsHolder != "" || stored.CallsLeaseUntil != 0 {
				t.Errorf("mark is %q until %d, want it cleared", stored.CallsHolder, stored.CallsLeaseUntil)
			}
			if _, ok, takeErr := tm.m.acquireCallsMark(t.Context(), ref); takeErr != nil || !ok {
				t.Errorf("acquireCallsMark after the release = %v, %v; want it taken", ok, takeErr)
			}
		})
		t.Run("a mark that changed hands is not touched", func(t *testing.T) {
			tm, ref := callsMarkManager(t, e, "sbx-1")
			holder, _, err := tm.m.acquireCallsMark(t.Context(), ref)
			if err != nil {
				t.Fatalf("acquireCallsMark: %v", err)
			}
			leaseUpdate(t, tm, "sbx-1", map[string]any{"calls_holder": "other", "calls_lease_until": 12345})
			if err = tm.m.releaseCallsMark(t.Context(), ref, holder); err != nil {
				t.Fatalf("releaseCallsMark: %v", err)
			}
			stored := leaseStored(t, tm, "sbx-1")
			if stored.CallsHolder != "other" || stored.CallsLeaseUntil != 12345 {
				t.Errorf("mark is %q until %d, want the other holder's mark unchanged", stored.CallsHolder, stored.CallsLeaseUntil)
			}
		})
		t.Run("a missing row is not an error", func(t *testing.T) {
			tm, _ := callsMarkManager(t, e, "sbx-1")
			if err := tm.m.releaseCallsMark(t.Context(), leaseRef("sbx-missing"), "holder"); err != nil {
				t.Errorf("releaseCallsMark of a missing row: %v", err)
			}
		})
	})
}

// TestCallsLeaseLeavesGeneration checks that taking, renewing and releasing
// the calls mark change neither generation nor the lease columns.
func TestCallsLeaseLeavesGeneration(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ref := callsMarkManager(t, e, "sbx-1")
		leaseUpdate(t, tm, "sbx-1", map[string]any{"lease_holder": "occupant", "lease_until": 777})
		before := leaseStored(t, tm, "sbx-1")
		check := func(step string) {
			t.Helper()
			after := leaseStored(t, tm, "sbx-1")
			if after.Generation != before.Generation || after.LeaseHolder != before.LeaseHolder ||
				after.LeaseUntil != before.LeaseUntil {
				t.Errorf("after %s: generation %d, lease %q until %d; want %d, %q until %d", step,
					after.Generation, after.LeaseHolder, after.LeaseUntil,
					before.Generation, before.LeaseHolder, before.LeaseUntil)
			}
		}
		holder, ok, err := tm.m.acquireCallsMark(t.Context(), ref)
		if err != nil || !ok {
			t.Fatalf("acquireCallsMark = %v, %v", ok, err)
		}
		check("acquiring")
		if _, err = tm.m.renewCallsMark(t.Context(), ref, holder); err != nil {
			t.Fatalf("renewCallsMark: %v", err)
		}
		check("renewing")
		if err = tm.m.releaseCallsMark(t.Context(), ref, holder); err != nil {
			t.Fatalf("releaseCallsMark: %v", err)
		}
		check("releasing")
	})
}
