//go:build unix

package local

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/credential/delivery"
	"github.com/vislake/speed/pkg/loop"
	"github.com/vislake/speed/pkg/tenant"
)

// staleRecord writes the record of environment id of tenant ten as it stands
// when it was last opened at openedAt on host.
func staleRecord(t *testing.T, tc *testCarrier, ten, id, host string, openedAt time.Time, root string) {
	t.Helper()
	tc.database.insertEnvironment(t, environmentRow{
		TenantID: tenant.ID(ten),
		ID:       id,
		Root:     root,
		Host:     host,
		OpenedAt: openedAt.UnixMilli(),
	})
}

// staleCaptureLogs makes tc log into the returned collector.
func staleCaptureLogs(tc *testCarrier) *signingLog {
	logs := &signingLog{}
	tc.logger = slog.New(slog.NewTextHandler(logs, nil))
	return logs
}

// staleLoopOf returns the stale loop c runs, nil when it runs none.
func staleLoopOf(c *carrier) *loop.Loop {
	c.staleMu.Lock()
	defer c.staleMu.Unlock()
	return c.staleLoop
}

// staleHookCatalog runs onEnter after each EnterRegistered, standing for what
// happens to an environment between the scan that found it and its close.
type staleHookCatalog struct {
	tenant.Catalog
	onEnter func(id tenant.ID)
}

func (c staleHookCatalog) EnterRegistered(ctx context.Context, id tenant.ID) (context.Context, error) {
	entered, err := c.Catalog.EnterRegistered(ctx, id)
	if c.onEnter != nil {
		c.onEnter(id)
	}
	return entered, err
}

// staleRowCount counts the records of all tenants.
func staleRowCount(t *testing.T, tc *testCarrier) int64 {
	t.Helper()
	var n int64
	if err := tc.database.session(t).Model(&environmentRow{}).Count(&n).Error; err != nil {
		t.Fatalf("counting the records: %v", err)
	}
	return n
}

// TestStaleClosesOldEnvironment checks that a round closes an environment of
// this host that was last opened more than stale-after ago and this process
// does not hold, within its tenant, and leaves the ones opened at or after the
// cutoff.
func TestStaleClosesOldEnvironment(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tc := newTestCarrier(t, e, testCarrierOptions{staleAfter: 10 * time.Minute})
		logs := staleCaptureLogs(tc)
		tc.database.enter(t, "ten-one")
		_, root := lifecycleRoot(t)
		staleRecord(t, tc, "ten-one", "old", testHost, testNow, root)
		staleRecord(t, tc, "ten-one", "edge", testHost, testNow.Add(5*time.Minute), root)
		staleRecord(t, tc, "ten-one", "fresh", testHost, testNow.Add(8*time.Minute), root)
		tc.clock.Advance(15 * time.Minute)

		if err := tc.staleRound(t.Context()); err != nil {
			t.Fatalf("staleRound = %v", err)
		}
		want := deliveriesCall{Method: "Withdraw", Env: delivery.Environment{Kind: Kind, ID: "old"}, Tenant: "ten-one"}
		if got := tc.deliveries.CallsTo("Withdraw"); len(got) != 1 || got[0] != want {
			t.Errorf("Withdraw calls = %+v, want only %+v", got, want)
		}
		if got := tc.deliveries.CallsTo("Forget"); len(got) != 1 || got[0].Env.ID != "old" || got[0].Tenant != "ten-one" {
			t.Errorf("Forget calls = %+v, want only the one of old in ten-one", got)
		}
		if _, found := lifecycleRow(t, tc, "ten-one", "old"); found {
			t.Error("the record of the stale environment is still there")
		}
		for _, id := range []string{"edge", "fresh"} {
			if _, found := lifecycleRow(t, tc, "ten-one", id); !found {
				t.Errorf("the record of %s, not stale, is gone", id)
			}
		}
		if got := logs.String(); !strings.Contains(got, "level=INFO") || !strings.Contains(got, "environment_id=old") ||
			strings.Contains(got, "environment_id=fresh") || strings.Contains(got, "level=WARN") {
			t.Errorf("the log of the round = %q, want one Info line naming old and no Warn", got)
		}
	})
}

// TestStaleSkipsOpen checks that a round leaves alone an environment this
// process holds open, however old its record, while closing another that it
// does not hold.
func TestStaleSkipsOpen(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tc := newTestCarrier(t, e, testCarrierOptions{staleAfter: 10 * time.Minute})
		ctx := tc.database.enter(t, "ten-one")
		root, resolved := lifecycleRoot(t)
		lifecycleOpen(t, tc, ctx, "open", root)
		staleRecord(t, tc, "ten-one", "idle", testHost, testNow, resolved)
		tc.clock.Advance(time.Hour)

		if err := tc.staleRound(t.Context()); err != nil {
			t.Fatalf("staleRound = %v", err)
		}
		for _, call := range tc.deliveries.CallsTo("Withdraw") {
			if call.Env.ID != "idle" {
				t.Errorf("Withdraw was called for %s, want only idle", call.Env.ID)
			}
		}
		if got := len(tc.deliveries.CallsTo("Withdraw")); got != 1 {
			t.Errorf("Withdraw was called %d times, want once for idle", got)
		}
		if info, err := tc.Stat(ctx, "open"); err != nil || !info.Running {
			t.Errorf("Stat of the open environment = %+v, %v, want running", info, err)
		}
		if _, found := lifecycleRow(t, tc, "ten-one", "open"); !found {
			t.Error("the record of the open environment is gone")
		}
		if _, found := lifecycleRow(t, tc, "ten-one", "idle"); found {
			t.Error("the record of the idle environment is still there")
		}
	})
}

// TestStaleSkipsOtherHost checks that a round leaves alone an old record that
// names another host and closes one that names this host.
func TestStaleSkipsOtherHost(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tc := newTestCarrier(t, e, testCarrierOptions{staleAfter: 10 * time.Minute})
		tc.database.enter(t, "ten-one")
		_, root := lifecycleRoot(t)
		staleRecord(t, tc, "ten-one", "mine", testHost, testNow, root)
		staleRecord(t, tc, "ten-one", "theirs", "host-b", testNow, root)
		tc.clock.Advance(time.Hour)

		if err := tc.staleRound(t.Context()); err != nil {
			t.Fatalf("staleRound = %v", err)
		}
		if len(tc.deliveries.CallsTo("Withdraw")) != 1 {
			t.Errorf("Withdraw was called %d times, want once for mine", len(tc.deliveries.CallsTo("Withdraw")))
		}
		for _, call := range tc.deliveries.Calls() {
			if call.Env.ID != "mine" {
				t.Errorf("the delivery layer was called for %s: %+v", call.Env.ID, call)
			}
		}
		if _, found := lifecycleRow(t, tc, "ten-one", "mine"); found {
			t.Error("the record of the environment of this host is still there")
		}
		if row, found := lifecycleRow(t, tc, "ten-one", "theirs"); !found || row.Host != "host-b" {
			t.Errorf("the record of the other host's environment = %+v, %v, want it untouched", row, found)
		}
	})
}

// TestStaleGivesUpWhenReopened checks that a close gives up, calling nothing
// and logging no failure, when between the scan and the close this process
// opens the environment again, another replica opens it again, another host
// takes it over, or its record is deleted.
func TestStaleGivesUpWhenReopened(t *testing.T) {
	changes := []struct {
		name   string
		change func(t *testing.T, tc *testCarrier, ctx context.Context, root string)
		check  func(t *testing.T, tc *testCarrier, ctx context.Context)
	}{
		{
			name: "opened again here",
			change: func(t *testing.T, tc *testCarrier, ctx context.Context, root string) {
				lifecycleOpen(t, tc, ctx, "env", root)
			},
			check: func(t *testing.T, tc *testCarrier, ctx context.Context) {
				if info, err := tc.Stat(ctx, "env"); err != nil || !info.Running {
					t.Errorf("Stat = %+v, %v, want running", info, err)
				}
			},
		},
		{
			name: "opened again elsewhere",
			change: func(t *testing.T, tc *testCarrier, _ context.Context, _ string) {
				err := tc.database.session(t).Model(&environmentRow{}).Where("tenant_id = ? AND id = ?", "ten-one", "env").
					Update("opened_at", tc.clock.Now().UnixMilli()).Error
				if err != nil {
					t.Fatalf("touching the record: %v", err)
				}
			},
			check: func(t *testing.T, tc *testCarrier, _ context.Context) {
				row, found := lifecycleRow(t, tc, "ten-one", "env")
				if !found || row.OpenedAt != tc.clock.Now().UnixMilli() {
					t.Errorf("the record = %+v, %v, want it kept as the other replica wrote it", row, found)
				}
			},
		},
		{
			name: "taken over by another host",
			change: func(t *testing.T, tc *testCarrier, _ context.Context, _ string) {
				err := tc.database.session(t).Model(&environmentRow{}).Where("tenant_id = ? AND id = ?", "ten-one", "env").
					Update("host", "host-b").Error
				if err != nil {
					t.Fatalf("handing the record over: %v", err)
				}
			},
			check: func(t *testing.T, tc *testCarrier, _ context.Context) {
				if row, found := lifecycleRow(t, tc, "ten-one", "env"); !found || row.Host != "host-b" {
					t.Errorf("the record = %+v, %v, want it kept for host-b", row, found)
				}
			},
		},
		{
			name: "closed meanwhile",
			change: func(t *testing.T, tc *testCarrier, _ context.Context, _ string) {
				err := tc.database.session(t).Where("tenant_id = ? AND id = ?", "ten-one", "env").Delete(&environmentRow{}).Error
				if err != nil {
					t.Fatalf("deleting the record: %v", err)
				}
			},
			check: func(t *testing.T, tc *testCarrier, _ context.Context) {
				if _, found := lifecycleRow(t, tc, "ten-one", "env"); found {
					t.Error("the record came back")
				}
			},
		},
	}
	forEachEngine(t, func(t *testing.T, e engine) {
		for _, c := range changes {
			t.Run(c.name, func(t *testing.T) {
				tc := newTestCarrier(t, e, testCarrierOptions{staleAfter: 10 * time.Minute})
				logs := staleCaptureLogs(tc)
				ctx := tc.database.enter(t, "ten-one")
				_, root := lifecycleRoot(t)
				staleRecord(t, tc, "ten-one", "env", testHost, testNow, root)
				tc.clock.Advance(time.Hour)
				var changed atomic.Int32
				tc.catalog = staleHookCatalog{Catalog: tc.catalog, onEnter: func(tenant.ID) {
					changed.Add(1)
					c.change(t, tc, ctx, root)
				}}

				if err := tc.staleRound(t.Context()); err != nil {
					t.Fatalf("staleRound = %v", err)
				}
				if changed.Load() != 1 {
					t.Fatalf("the environment changed %d times between the scan and the close, want once", changed.Load())
				}
				for _, method := range []string{"Withdraw", "Status", "Forget"} {
					if calls := tc.deliveries.CallsTo(method); len(calls) != 0 {
						t.Errorf("%s was called after the close gave up: %+v", method, calls)
					}
				}
				if got := logs.String(); strings.Contains(got, "level=WARN") || strings.Contains(got, "closed a stale environment") {
					t.Errorf("the log of the round = %q, want neither a failure nor a close", got)
				}
				c.check(t, tc, ctx)
			})
		}
	})
}

// TestStaleRetriesNextRound checks that a failed close is logged with the
// environment and its cause, does not stop the round from closing the others,
// and is tried again by the next round.
func TestStaleRetriesNextRound(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tc := newTestCarrier(t, e, testCarrierOptions{staleAfter: 10 * time.Minute})
		logs := staleCaptureLogs(tc)
		tc.database.enter(t, "ten-one")
		_, root := lifecycleRoot(t)
		staleRecord(t, tc, "ten-one", "a", testHost, testNow, root)
		staleRecord(t, tc, "ten-one", "b", testHost, testNow, root)
		tc.clock.Advance(time.Hour)
		var failing atomic.Bool
		failing.Store(true)
		tc.deliveries.WithdrawFunc = func(_ context.Context, env delivery.Environment) error {
			if env.ID == "a" && failing.Load() {
				return errLifecycleBoom
			}
			return nil
		}

		if err := tc.staleRound(t.Context()); err != nil {
			t.Fatalf("the round with a failing close = %v, want nil", err)
		}
		if _, found := lifecycleRow(t, tc, "ten-one", "a"); !found {
			t.Error("the record of the environment that failed to close is gone")
		}
		if _, found := lifecycleRow(t, tc, "ten-one", "b"); found {
			t.Error("the failure of a kept b from closing")
		}
		got := logs.String()
		if !strings.Contains(got, "level=WARN") || !strings.Contains(got, "environment_id=a") ||
			!strings.Contains(got, errLifecycleBoom.Error()) {
			t.Errorf("the log of the round = %q, want a Warn naming a and its cause", got)
		}

		failing.Store(false)
		if err := tc.staleRound(t.Context()); err != nil {
			t.Fatalf("the next round = %v", err)
		}
		if _, found := lifecycleRow(t, tc, "ten-one", "a"); found {
			t.Error("the next round did not close a")
		}
		withdrawsOfA := 0
		for _, call := range tc.deliveries.CallsTo("Withdraw") {
			if call.Env.ID == "a" {
				withdrawsOfA++
			}
		}
		if withdrawsOfA != 2 {
			t.Errorf("Withdraw of a was called %d times, want 2", withdrawsOfA)
		}
	})
}

// TestStaleAcrossTenants checks that a round closes stale environments of
// active, disabled and deleted tenants alike, each within its own tenant, and
// that it reads past one page of records with one close failing.
func TestStaleAcrossTenants(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		t.Run("tenants", func(t *testing.T) {
			tc := newTestCarrier(t, e, testCarrierOptions{staleAfter: 10 * time.Minute})
			staleCaptureLogs(tc)
			tc.database.enter(t, "ten-one")
			tc.database.enterDisabled(t, "ten-two")
			tc.database.putTenant(t, "ten-three", tenant.StatusActive)
			if err := tc.database.roster.Delete(t.Context(), "ten-three"); err != nil {
				t.Fatalf("deleting tenant ten-three: %v", err)
			}
			_, root := lifecycleRoot(t)
			for _, ten := range []string{"ten-one", "ten-two", "ten-three"} {
				staleRecord(t, tc, ten, "env", testHost, testNow, root)
			}
			tc.clock.Advance(time.Hour)

			if err := tc.staleRound(t.Context()); err != nil {
				t.Fatalf("staleRound = %v", err)
			}
			closed := map[string]bool{}
			for _, call := range tc.deliveries.CallsTo("Forget") {
				if call.Env.ID != "env" {
					t.Errorf("Forget was called for %s, want env", call.Env.ID)
				}
				closed[call.Tenant] = true
			}
			for _, ten := range []string{"ten-one", "ten-two", "ten-three"} {
				if !closed[ten] {
					t.Errorf("the environment of %s was not closed within its tenant: %v", ten, closed)
				}
				if _, found := lifecycleRow(t, tc, ten, "env"); found {
					t.Errorf("the record of %s is still there", ten)
				}
			}
		})

		t.Run("pages", func(t *testing.T) {
			tc := newTestCarrier(t, e, testCarrierOptions{staleAfter: 10 * time.Minute})
			staleCaptureLogs(tc)
			tc.database.enter(t, "ten-one")
			tc.database.enter(t, "ten-two")
			_, root := lifecycleRoot(t)
			n := 2*stalePageSize + 3
			for i := range n {
				ten := "ten-one"
				if i%2 == 1 {
					ten = "ten-two"
				}
				staleRecord(t, tc, ten, fmt.Sprintf("e%03d", i), testHost, testNow, root)
			}
			tc.clock.Advance(time.Hour)
			tc.deliveries.WithdrawFunc = func(ctx context.Context, env delivery.Environment) error {
				if env.ID == "e000" {
					return errLifecycleBoom
				}
				return nil
			}

			if err := tc.staleRound(t.Context()); err != nil {
				t.Fatalf("staleRound = %v", err)
			}
			if got := len(tc.deliveries.CallsTo("Withdraw")); got != n {
				t.Errorf("Withdraw was called %d times, want %d, one for each record", got, n)
			}
			if got := staleRowCount(t, tc); got != 1 {
				t.Errorf("%d records are left, want only the one that failed", got)
			}
			if _, found := lifecycleRow(t, tc, "ten-one", "e000"); !found {
				t.Error("the record of the environment that failed to close is gone")
			}
		})
	})
}

// TestStaleDisabledWhenZero checks that with stale-after zero no loop starts
// and no record is closed however old.
func TestStaleDisabledWhenZero(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tc := newTestCarrier(t, e, testCarrierOptions{})
		tc.database.enter(t, "ten-one")
		_, root := lifecycleRoot(t)
		staleRecord(t, tc, "ten-one", "env", testHost, testNow, root)

		tc.startStale(t.Context())
		t.Cleanup(func() { _ = tc.stopStale(context.Background()) })
		if staleLoopOf(tc.carrier) != nil {
			t.Error("a loop started although stale-after is zero")
		}
		tc.clock.Advance(24 * time.Hour)
		if !tc.Quiescent() {
			t.Error("the carrier is not quiescent without a loop")
		}
		if calls := tc.deliveries.Calls(); len(calls) != 0 {
			t.Errorf("the delivery layer was called: %+v", calls)
		}
		if _, found := lifecycleRow(t, tc, "ten-one", "env"); !found {
			t.Error("the record was closed with stale-after zero")
		}
	})
}

// TestStaleInterval checks that the rounds are spaced by the smaller of
// stale-after and a minute: a record that turns stale half a second before the
// first minute is closed by the round at the minute and not by an earlier one,
// although stale-after is half an hour.
func TestStaleInterval(t *testing.T) {
	for _, c := range []struct{ staleAfter, want time.Duration }{
		{0, 0},
		{-time.Second, 0},
		{10 * time.Second, 10 * time.Second},
		{time.Minute, time.Minute},
		{90 * time.Minute, time.Minute},
	} {
		if got := staleInterval(c.staleAfter); got != c.want {
			t.Errorf("staleInterval(%v) = %v, want %v", c.staleAfter, got, c.want)
		}
	}

	forEachEngine(t, func(t *testing.T, e engine) {
		tc := newTestCarrier(t, e, testCarrierOptions{staleAfter: 30 * time.Minute})
		staleCaptureLogs(tc)
		tc.database.enter(t, "ten-one")
		_, root := lifecycleRoot(t)
		staleRecord(t, tc, "ten-one", "env", testHost, testNow.Add(-30*time.Minute+59500*time.Millisecond), root)
		tc.startStale(t.Context())
		t.Cleanup(func() { _ = tc.stopStale(context.Background()) })

		tc.clock.Advance(59 * time.Second)
		waitUntil(t, "the loop has nothing due before the first minute", tc.Quiescent)
		if _, found := lifecycleRow(t, tc, "ten-one", "env"); !found {
			t.Fatal("the record was closed before the first interval ended")
		}
		tc.clock.Advance(time.Second)
		waitUntil(t, "the round at the first minute closed the record", func() bool {
			_, found := lifecycleRow(t, tc, "ten-one", "env")
			return !found
		})
	})
}

// TestStaleLoopStopsAndQuiescent checks that the carrier is not quiescent while
// a round runs, that stopping the loop ends the round in progress without a
// failure line and the rounds altogether, and that the module starts the loop
// when stale-after is set and stops it with the module.
func TestStaleLoopStopsAndQuiescent(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		t.Run("rounds", func(t *testing.T) {
			tc := newTestCarrier(t, e, testCarrierOptions{staleAfter: 10 * time.Minute})
			staleCaptureLogs(tc)
			tc.database.enter(t, "ten-one")
			_, root := lifecycleRoot(t)
			staleRecord(t, tc, "ten-one", "first", testHost, testNow.Add(-20*time.Minute), root)
			started, release := make(chan struct{}, 1), make(chan struct{})
			tc.deliveries.WithdrawFunc = func(context.Context, delivery.Environment) error {
				started <- struct{}{}
				<-release
				return nil
			}
			tc.startStale(t.Context())
			t.Cleanup(func() { _ = tc.stopStale(context.Background()) })
			if !tc.Quiescent() {
				t.Fatal("the carrier is not quiescent before a round is due")
			}

			tc.clock.Advance(time.Minute)
			lifecycleResultSignal(t, "the round to reach Withdraw", started)
			if tc.Quiescent() {
				t.Error("the carrier is quiescent while a round runs")
			}
			close(release)
			waitUntil(t, "the round ended", tc.Quiescent)
			if _, found := lifecycleRow(t, tc, "ten-one", "first"); found {
				t.Error("the round did not close the stale environment")
			}

			staleRecord(t, tc, "ten-one", "second", testHost, testNow.Add(-20*time.Minute), root)
			if err := tc.stopStale(t.Context()); err != nil {
				t.Fatalf("stopStale = %v", err)
			}
			tc.clock.Advance(10 * time.Minute)
			if got := len(tc.deliveries.CallsTo("Withdraw")); got != 1 {
				t.Errorf("Withdraw was called %d times, want 1: a round ran after the stop", got)
			}
			if !tc.Quiescent() || staleLoopOf(tc.carrier) != nil {
				t.Error("the carrier is not quiescent or still holds the loop after the stop")
			}
			if err := tc.stopStale(t.Context()); err != nil {
				t.Errorf("a second stopStale = %v", err)
			}
		})

		t.Run("stop ends a round in progress", func(t *testing.T) {
			tc := newTestCarrier(t, e, testCarrierOptions{staleAfter: 10 * time.Minute})
			logs := staleCaptureLogs(tc)
			tc.database.enter(t, "ten-one")
			_, root := lifecycleRoot(t)
			staleRecord(t, tc, "ten-one", "env", testHost, testNow.Add(-20*time.Minute), root)
			started := make(chan struct{}, 1)
			tc.deliveries.WithdrawFunc = func(ctx context.Context, _ delivery.Environment) error {
				started <- struct{}{}
				<-ctx.Done()
				return ctx.Err()
			}
			tc.startStale(t.Context())
			t.Cleanup(func() { _ = tc.stopStale(context.Background()) })
			tc.clock.Advance(time.Minute)
			lifecycleResultSignal(t, "the round to reach Withdraw", started)

			stopCtx, cancel := context.WithTimeout(context.Background(), coretest.Scale(10*time.Second))
			defer cancel()
			if err := tc.stopStale(stopCtx); err != nil {
				t.Fatalf("stopStale during a round = %v", err)
			}
			if got := logs.String(); strings.Contains(got, "level=WARN") || strings.Contains(got, "level=ERROR") {
				t.Errorf("stopping logged a failure: %q", got)
			}
			if _, found := lifecycleRow(t, tc, "ten-one", "env"); !found {
				t.Error("the interrupted close removed the record")
			}
		})

		t.Run("module", func(t *testing.T) {
			for _, tc := range []struct {
				staleAfter string
				runs       bool
			}{{"30m", true}, {"0", false}} {
				var (
					held    *carrier
					started *loop.Loop
				)
				err := driveModule(t, e, map[string]any{"stale-after": tc.staleAfter}, core.StageStart,
					func(_ context.Context, reg *core.Registry, _ moduleStandIns) error {
						carriers := core.ResolveAll[delivery.Carrier](reg)
						if len(carriers) != 1 {
							t.Fatalf("Carriers = %d, want 1", len(carriers))
						}
						held, _ = carriers[0].(*carrier)
						if held == nil {
							t.Fatalf("the Carrier is %T, want *carrier", carriers[0])
						}
						started = staleLoopOf(held)
						return nil
					})
				if err != nil {
					t.Fatalf("assembling the module with stale-after %s: %v", tc.staleAfter, err)
				}
				if (started != nil) != tc.runs {
					t.Errorf("stale-after %s: the loop ran = %v, want %v", tc.staleAfter, started != nil, tc.runs)
				}
				if staleLoopOf(held) != nil || !held.Quiescent() {
					t.Errorf("stale-after %s: the module's Stop left the loop in place or the carrier busy", tc.staleAfter)
				}
			}
		})
	})
}

// lifecycleResultSignal waits for a signal that a goroutine sends on ch.
func lifecycleResultSignal(t *testing.T, what string, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(coretest.Scale(10 * time.Second)):
		t.Fatalf("timed out waiting for %s", what)
	}
}

// TestSeparateCarriersDoNotWaitOnEachOther checks that carriers, standing for
// replicas, keep their own locks: while the signing placement lock and the
// lifecycle lock of one environment of one carrier are held, and calls of that
// carrier wait on them, another carrier places and removes a signing socket of
// the same environment, closes the locked environment, which answers
// ErrElsewhere, and opens and closes its own within the time limit.
func TestSeparateCarriersDoNotWaitOnEachOther(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		dirA, dirB := shortSocketDir(t), shortSocketDir(t)
		a := newTestCarrier(t, e, testCarrierOptions{socketDir: dirA})
		b := newTestCarrierOn(t, a.database, testCarrierOptions{socketDir: dirB, host: "host-b"})
		ctx := a.database.enter(t, signingTenant)
		fa := signingFixtureOn(t, a, dirA, ctx)
		fb := signingFixtureOn(t, b, dirB, ctx)
		rootA, _ := lifecycleRoot(t)
		rootB, _ := lifecycleRoot(t)
		lifecycleOpen(t, a, ctx, "open-a", rootA)
		lifecycleOpen(t, b, ctx, "open-b", rootB)

		keyA, err := keyOf(ctx, "open-a")
		if err != nil {
			t.Fatal(err)
		}
		unlockA, err := a.lockEnv(ctx, keyA)
		if err != nil {
			t.Fatalf("taking the lock of open-a: %v", err)
		}
		a.signingPlace.Lock()
		held := true
		release := func() {
			if held {
				held = false
				unlockA()
				a.signingPlace.Unlock()
			}
		}
		defer release()

		blocked := make(chan error, 2)
		go func() { blocked <- a.PlaceSocket(ctx, signingEnvID, fa.helper) }()
		go func() { blocked <- a.Close(ctx, "open-a") }()

		done := make(chan error, 1)
		go func() {
			if err := b.PlaceSocket(ctx, signingEnvID, fb.helper); err != nil {
				done <- fmt.Errorf("PlaceSocket: %w", err)
				return
			}
			if err := b.RemoveSocket(ctx, signingEnvID, fb.helper); err != nil {
				done <- fmt.Errorf("RemoveSocket: %w", err)
				return
			}
			switch err := b.Close(ctx, "open-a"); {
			case err == nil:
				done <- errors.New("Close of the first carrier's environment succeeded, want ErrElsewhere")
				return
			case !errors.Is(err, ErrElsewhere):
				done <- fmt.Errorf("Close of the first carrier's environment = %w, want ErrElsewhere", err)
				return
			}
			if err := b.Close(ctx, "open-b"); err != nil {
				done <- fmt.Errorf("Close: %w", err)
				return
			}
			if err := b.Open(ctx, "open-b", LocalSpec{Root: rootB}); err != nil {
				done <- fmt.Errorf("Open: %w", err)
				return
			}
			done <- nil
		}()
		if err := lifecycleResult(t, "the other carrier's calls, which wait on no lock of the first", done); err != nil {
			t.Fatalf("the other carrier's calls: %v", err)
		}
		select {
		case err := <-blocked:
			t.Fatalf("a call of the first carrier returned (%v) while its locks were held", err)
		default:
		}

		release()
		for range 2 {
			if err := lifecycleResult(t, "the first carrier's calls after its locks were released", blocked); err != nil {
				t.Errorf("a call of the first carrier = %v", err)
			}
		}
	})
}
