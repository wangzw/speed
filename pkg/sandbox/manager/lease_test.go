package manager

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/clock"
	"github.com/vislake/speed/pkg/clock/clocktest"
	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/sandbox"
	"github.com/vislake/speed/pkg/tenant"
)

// leaseLogs is a goroutine-safe buffer a test logger writes to.
type leaseLogs struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *leaseLogs) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *leaseLogs) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

// leaseManager builds a test manager that keeps the real leaser and captures
// what the manager logs.
func leaseManager(t *testing.T, e engine, opts ...testOption) (*testManager, *leaseLogs) {
	t.Helper()
	tm := newTestManager(t, e, append(opts, withRealSeam("leaser"))...)
	logs := &leaseLogs{}
	tm.m.logger = slog.New(slog.NewTextHandler(logs, nil))
	return tm, logs
}

func leaseRef(id string) sandboxRef { return sandboxRef{TenantID: string(tablesTestTenant), ID: id} }

// leaseHold acquires a lease and hands it back when the test ends.
func leaseHold(t *testing.T, tm *testManager, ref sandboxRef, mode leaseMode,
	inTx func(*gorm.DB, *sandboxRow) error,
) heldLease {
	t.Helper()
	held, err := tm.m.leases.acquire(t.Context(), ref, mode, "test", inTx)
	if err != nil {
		t.Fatalf("acquire %s: %v", ref.ID, err)
	}
	t.Cleanup(func() { _ = held.Release(context.Background(), nil) })
	return held
}

func leaseUpdate(t *testing.T, tm *testManager, id string, columns map[string]any) {
	t.Helper()
	err := tm.seeded(t).Table(sandboxesTable).
		Where("tenant_id = ? AND id = ?", string(tablesTestTenant), id).Updates(columns).Error
	if err != nil {
		t.Fatalf("updating %s: %v", id, err)
	}
}

func leaseStored(t *testing.T, tm *testManager, id string) sandboxRow {
	t.Helper()
	row, err := storedSandbox(t, tm, id)
	if err != nil {
		t.Fatalf("reading %s: %v", id, err)
	}
	return row
}

// leaseEventually polls until cond holds or the scaled bound passes.
func leaseEventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(coretest.Scale(20 * time.Second))
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func leaseDone(t *testing.T, ctx context.Context, what string) {
	t.Helper()
	select {
	case <-ctx.Done():
	case <-time.After(coretest.Scale(20 * time.Second)):
		t.Fatalf("timed out waiting for %s", what)
	}
}

func leaseWarnCount(logs *leaseLogs) int { return strings.Count(logs.String(), "level=WARN") }

// TestAcquireExclusive checks that an exclusive acquire takes a free or expired
// row, answers busy on a held one, finds no tombstone or missing row, and names
// the tenant itself.
func TestAcquireExclusive(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		t.Run("free row is taken", func(t *testing.T) {
			tm, _ := leaseManager(t, e)
			seeded := seedSandbox(t, tm, "sbx-1")
			before := time.Now().UnixMilli()
			held := leaseHold(t, tm, leaseRef("sbx-1"), leaseExclusive, nil)
			stored := leaseStored(t, tm, "sbx-1")
			if stored.LeaseHolder == "" {
				t.Error("no lease holder was written")
			}
			if want := before + tm.tunables.LeaseDuration.Milliseconds(); stored.LeaseUntil < want-int64(coretest.Scale(5*time.Second).Milliseconds()) {
				t.Errorf("lease_until = %d, want about now plus the lease duration (%d)", stored.LeaseUntil, want)
			}
			if stored.Generation != seeded.Generation+1 || held.Generation() != stored.Generation {
				t.Errorf("generation stored %d, held %d, want %d", stored.Generation, held.Generation(), seeded.Generation+1)
			}
		})
		t.Run("held row answers busy", func(t *testing.T) {
			tm, _ := leaseManager(t, e)
			seedSandbox(t, tm, "sbx-1")
			leaseHold(t, tm, leaseRef("sbx-1"), leaseExclusive, nil)
			before := leaseStored(t, tm, "sbx-1")
			var ran bool
			_, err := tm.m.leases.acquire(t.Context(), leaseRef("sbx-1"), leaseExclusive, "test",
				func(*gorm.DB, *sandboxRow) error { ran = true; return nil })
			if !errors.Is(err, sandbox.ErrSandboxBusy) {
				t.Fatalf("second acquire = %v, want ErrSandboxBusy", err)
			}
			if ran {
				t.Error("inTx ran for a busy row")
			}
			if after := leaseStored(t, tm, "sbx-1"); after.Generation != before.Generation || after.LeaseHolder != before.LeaseHolder {
				t.Errorf("a busy answer changed the row: %+v", after)
			}
		})
		t.Run("expired lease can be taken again", func(t *testing.T) {
			tm, _ := leaseManager(t, e)
			seedSandbox(t, tm, "sbx-1")
			first := leaseHold(t, tm, leaseRef("sbx-1"), leaseExclusive, nil)
			holder := leaseStored(t, tm, "sbx-1").LeaseHolder
			leaseUpdate(t, tm, "sbx-1", map[string]any{"lease_until": 1})
			second := leaseHold(t, tm, leaseRef("sbx-1"), leaseExclusive, nil)
			stored := leaseStored(t, tm, "sbx-1")
			if stored.LeaseHolder == holder || stored.LeaseHolder == "" {
				t.Errorf("holder %q after the second acquire, first was %q", stored.LeaseHolder, holder)
			}
			if second.Generation() != first.Generation()+1 {
				t.Errorf("generations %d then %d", first.Generation(), second.Generation())
			}
		})
		t.Run("missing row and tombstone", func(t *testing.T) {
			tm, _ := leaseManager(t, e)
			seedSandbox(t, tm, "sbx-1")
			leaseUpdate(t, tm, "sbx-1", map[string]any{"state": rowStateDestroyed})
			for _, id := range []string{"sbx-1", "missing"} {
				_, err := tm.m.leases.acquire(t.Context(), leaseRef(id), leaseExclusive, "test", nil)
				if !errors.Is(err, sandbox.ErrSandboxNotFound) {
					t.Errorf("acquire %s = %v, want ErrSandboxNotFound", id, err)
				}
			}
		})
		t.Run("tenant contexts", func(t *testing.T) { leaseInTenantContexts(t, e) })
	})
}

// leaseInTenantContexts checks that the leaser names tenant_id itself: the
// caller's tenant and tenant.CrossTenant behave alike, and another tenant's row
// of the same id is left alone.
func leaseInTenantContexts(t *testing.T, e engine) {
	{
		database := openSandboxDatabase(t, e)
		manual := clocktest.New(testEpoch)
		m, err := newManager(deps{
			DB: database.DB(), Dialect: database.Dialect(), Runtime: &fakeRuntime{},
			Tunables: newFakeTunables(), Clock: manual, Catalog: database.roster,
		})
		if err != nil {
			t.Fatal(err)
		}
		own := database.enter(t, string(tablesTestTenant))
		database.enter(t, "globex")
		contexts := []struct {
			name string
			ctx  context.Context
		}{
			{"caller tenant", own},
			{"cross tenant", tenant.CrossTenant(t.Context())},
		}
		for i, c := range contexts {
			name, ctx := c.name, c.ctx
			t.Run(name, func(t *testing.T) {
				id := "sbx-" + string(rune('a'+i))
				mine := tablesSandboxRow(t, id, tablesDeclaration())
				mine.IdempotencyKey = optionalText("mine-" + id)
				theirs := tablesSandboxRow(t, id, tablesDeclaration())
				theirs.TenantID = "globex"
				theirs.IdempotencyKey = optionalText("theirs-" + id)
				if err := database.session(t).Create([]*sandboxRow{&mine, &theirs}).Error; err != nil {
					t.Fatal(err)
				}
				ref := sandboxRef{TenantID: string(tablesTestTenant), ID: id}
				held, err := m.leases.acquire(ctx, ref, leaseExclusive, "test", nil)
				if err != nil {
					t.Fatalf("acquire: %v", err)
				}
				readID := func(tenantID, rowID string) sandboxRow {
					var row sandboxRow
					if readErr := database.session(t).Where("tenant_id = ? AND id = ?", tenantID, rowID).Take(&row).Error; readErr != nil {
						t.Fatal(readErr)
					}
					return row
				}
				read := func(tenantID string) sandboxRow { return readID(tenantID, id) }
				if got := read("acme"); got.LeaseHolder == "" || got.Generation != held.Generation() {
					t.Errorf("own row after acquire: %+v", got)
				}
				if got := read("globex"); got.LeaseHolder != "" || got.Generation != theirs.Generation {
					t.Errorf("another tenant's row changed: %+v", got)
				}
				if updateErr := database.session(t).Table(sandboxesTable).Where("tenant_id = ? AND id = ?", "acme", id).
					Update("lease_until", 1).Error; updateErr != nil {
					t.Fatal(updateErr)
				}
				manual.Advance(m.tunables.leaseDuration(ctx) / 4)
				leaseEventually(t, "a renewal under "+name, func() bool { return read("acme").LeaseUntil > 1 })
				if releaseErr := held.Release(ctx, nil); releaseErr != nil {
					t.Fatalf("Release: %v", releaseErr)
				}
				if got := read("acme"); got.LeaseHolder != "" || got.Generation != held.Generation()+1 {
					t.Errorf("own row after Release: %+v", got)
				}

				fresh := tablesSandboxRow(t, id+"-new", tablesDeclaration())
				fresh.IdempotencyKey = optionalText("fresh-" + id)
				inserted, err := m.leases.insertHeld(ctx, &fresh, nil, "test", nil)
				if err != nil {
					t.Fatalf("insertHeld: %v", err)
				}
				if got := readID("acme", fresh.ID); got.LeaseHolder == "" || got.LeaseHolder != fresh.LeaseHolder ||
					got.Generation != inserted.Generation() {
					t.Errorf("inserted row after insertHeld: %+v", got)
				}
				if err := inserted.Release(ctx, nil); err != nil {
					t.Fatalf("Release of the inserted lease: %v", err)
				}
			})
		}
	}
}

// TestAcquireTakeover checks that a takeover replaces the current holder, whose
// lease then notices the loss, and that it reaches a tombstone.
func TestAcquireTakeover(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		t.Run("replaces a holder", func(t *testing.T) {
			tm, logs := leaseManager(t, e)
			seedSandbox(t, tm, "sbx-1")
			first := leaseHold(t, tm, leaseRef("sbx-1"), leaseExclusive, nil)
			holder := leaseStored(t, tm, "sbx-1").LeaseHolder
			second := leaseHold(t, tm, leaseRef("sbx-1"), leaseTakeover, nil)
			stored := leaseStored(t, tm, "sbx-1")
			if stored.LeaseHolder == holder || stored.LeaseHolder == "" || stored.Generation != second.Generation() {
				t.Fatalf("after takeover: holder %q (was %q), generation %d (want %d)",
					stored.LeaseHolder, holder, stored.Generation, second.Generation())
			}

			tm.manual.Advance(tm.tunables.LeaseDuration / 4)
			leaseDone(t, first.Context(), "the first lease to notice the takeover")
			if second.Context().Err() != nil {
				t.Error("the new holder's context was canceled")
			}
			err := first.Release(t.Context(), nil)
			if !errors.Is(err, sandbox.ErrSandboxBusy) {
				t.Fatalf("Release of the displaced lease = %v, want ErrSandboxBusy", err)
			}
			if out := logs.String(); !strings.Contains(out, "level=WARN") || !strings.Contains(out, "sandbox_id=sbx-1") ||
				!strings.Contains(out, "operation=test") {
				t.Errorf("no Warn naming the sandbox and operation:\n%s", out)
			}
			if after := leaseStored(t, tm, "sbx-1"); after.LeaseHolder != stored.LeaseHolder {
				t.Error("the displaced Release cleared the new holder's lease")
			}
		})
		t.Run("takes a tombstone", func(t *testing.T) {
			tm, _ := leaseManager(t, e)
			seedSandbox(t, tm, "sbx-1")
			leaseUpdate(t, tm, "sbx-1", map[string]any{"state": rowStateDestroyed})
			held := leaseHold(t, tm, leaseRef("sbx-1"), leaseTakeover, nil)
			if got := held.Row(); got.State != rowStateDestroyed {
				t.Errorf("Row().State = %q, want the tombstone", got.State)
			}
			_, err := tm.m.leases.acquire(t.Context(), leaseRef("missing"), leaseTakeover, "test", nil)
			if !errors.Is(err, sandbox.ErrSandboxNotFound) {
				t.Errorf("takeover of a missing row = %v, want ErrSandboxNotFound", err)
			}
		})
	})
}

// TestAcquireUsesDatabaseClock checks that lease expiry is judged against the
// database clock, not the process clock.
func TestAcquireUsesDatabaseClock(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, _ := leaseManager(t, e)
		seedSandbox(t, tm, "sbx-1")
		// The far future comes first so that no later move of the clock passes a
		// renewal tick of the lease taken below.
		tm.manual.Set(time.Date(2300, 1, 1, 0, 0, 0, 0, time.UTC))
		leaseHold(t, tm, leaseRef("sbx-1"), leaseExclusive, nil)
		for _, at := range []time.Time{time.Date(2300, 1, 1, 0, 0, 0, 0, time.UTC), time.Unix(1, 0)} {
			tm.manual.Set(at)
			_, err := tm.m.leases.acquire(t.Context(), leaseRef("sbx-1"), leaseExclusive, "test", nil)
			if !errors.Is(err, sandbox.ErrSandboxBusy) {
				t.Errorf("acquire with the Go clock at %v = %v, want ErrSandboxBusy", at, err)
			}
		}
		leaseUpdate(t, tm, "sbx-1", map[string]any{"lease_until": 1})
		tm.manual.Set(time.Unix(1, 0))
		leaseHold(t, tm, leaseRef("sbx-1"), leaseExclusive, nil)
	})
}

// TestAcquireInTxRollsBackWithLease checks that inTx runs in the acquiring
// transaction, so its writes commit with the lease and roll back with it.
func TestAcquireInTxRollsBackWithLease(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		t.Run("inTx runs in the transaction before the lease is visible to its row", func(t *testing.T) {
			tm, _ := leaseManager(t, e)
			seeded := seedSandbox(t, tm, "sbx-1")
			var seen sandboxRow
			var holderInTx string
			held := leaseHold(t, tm, leaseRef("sbx-1"), leaseExclusive, func(tx *gorm.DB, row *sandboxRow) error {
				seen = *row
				if err := tx.Raw(`SELECT lease_holder FROM `+sandboxesTable+` WHERE tenant_id = ? AND id = ?`,
					string(tablesTestTenant), "sbx-1").Scan(&holderInTx).Error; err != nil {
					return err
				}
				return tx.Table(sandboxesTable).Where("tenant_id = ? AND id = ?", string(tablesTestTenant), "sbx-1").
					Update("suspend_reason", "from-inTx").Error
			})
			if seen.LeaseHolder != seeded.LeaseHolder || seen.Generation != seeded.Generation {
				t.Errorf("inTx saw holder %q, generation %d; want the row before the lease", seen.LeaseHolder, seen.Generation)
			}
			if holderInTx == "" {
				t.Error("the lease was not written in inTx's transaction")
			}
			if seen.Env == "" || seen.Env != seeded.Env {
				t.Errorf("env as inTx saw it = %q, want the decrypted %q", seen.Env, seeded.Env)
			}
			if got := held.Row(); got.Env != seeded.Env || got.Generation != seeded.Generation {
				t.Errorf("Row() = env %q generation %d, want the row inTx saw", got.Env, got.Generation)
			}
			stored := leaseStored(t, tm, "sbx-1")
			if held.Generation() != seeded.Generation+1 || stored.Generation != held.Generation() {
				t.Errorf("Generation() = %d, stored %d, want %d", held.Generation(), stored.Generation, seeded.Generation+1)
			}
			if stored.SuspendReason != "from-inTx" {
				t.Errorf("the write through tx was not committed: %q", stored.SuspendReason)
			}
		})
		t.Run("an error rolls the lease and the writes back", func(t *testing.T) {
			tm, _ := leaseManager(t, e)
			seeded := seedSandbox(t, tm, "sbx-1")
			boom := errors.New("boom")
			_, err := tm.m.leases.acquire(t.Context(), leaseRef("sbx-1"), leaseExclusive, "test",
				func(tx *gorm.DB, _ *sandboxRow) error {
					if updateErr := tx.Table(sandboxesTable).
						Where("tenant_id = ? AND id = ?", string(tablesTestTenant), "sbx-1").
						Update("suspend_reason", "rolled-back").Error; updateErr != nil {
						return updateErr
					}
					return boom
				})
			if !errors.Is(err, boom) {
				t.Fatalf("acquire = %v, want boom", err)
			}
			after := leaseStored(t, tm, "sbx-1")
			if after.LeaseHolder != seeded.LeaseHolder || after.Generation != seeded.Generation ||
				after.LeaseUntil != seeded.LeaseUntil || after.SuspendReason != seeded.SuspendReason {
				t.Errorf("the failed acquire left %+v", after)
			}
			if tm.manual.Waiters() != 0 {
				t.Error("a failed acquire started a renewal")
			}
		})
	})
}

// TestAcquireRenewal checks that a held lease renews every quarter of its
// duration, stops after Release, survives database errors for up to a whole
// duration since the last success and is lost once its row no longer matches.
func TestAcquireRenewal(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		t.Run("a quarter of the duration pushes lease_until back", func(t *testing.T) {
			tm, _ := leaseManager(t, e)
			seedSandbox(t, tm, "sbx-1")
			held := leaseHold(t, tm, leaseRef("sbx-1"), leaseExclusive, nil)
			for round := range 3 {
				leaseUpdate(t, tm, "sbx-1", map[string]any{"lease_until": 1})
				tm.manual.Advance(tm.tunables.LeaseDuration / 4)
				leaseEventually(t, "a renewal", func() bool { return leaseStored(t, tm, "sbx-1").LeaseUntil > 1 })
				if stored := leaseStored(t, tm, "sbx-1"); stored.Generation != held.Generation() {
					t.Fatalf("round %d: renewal changed generation to %d", round, stored.Generation)
				}
			}
			if held.Context().Err() != nil {
				t.Error("the lease context ended while renewing")
			}
		})
		t.Run("no renewal after Release", func(t *testing.T) {
			tm, _ := leaseManager(t, e)
			seedSandbox(t, tm, "sbx-1")
			held := leaseHold(t, tm, leaseRef("sbx-1"), leaseExclusive, nil)
			if tm.manual.Waiters() != 1 {
				t.Fatalf("armed waiters = %d, want the renewal ticker", tm.manual.Waiters())
			}
			if err := held.Release(t.Context(), nil); err != nil {
				t.Fatal(err)
			}
			if tm.manual.Waiters() != 0 {
				t.Errorf("armed waiters after Release = %d, want 0", tm.manual.Waiters())
			}
			leaseUpdate(t, tm, "sbx-1", map[string]any{"lease_until": 5})
			tm.manual.Advance(tm.tunables.LeaseDuration)
			if got := leaseStored(t, tm, "sbx-1").LeaseUntil; got != 5 {
				t.Errorf("lease_until = %d, a renewal ran after Release", got)
			}
			if held.Context().Err() == nil {
				t.Error("Release left the lease context alive")
			}
		})
		t.Run("database errors are retried and the lease survives", func(t *testing.T) {
			tm, _ := leaseManager(t, e)
			seedSandbox(t, tm, "sbx-1")
			failing, attempts, rec := leaseFailRenewals(t, tm)
			held := leaseHold(t, tm, leaseRef("sbx-1"), leaseExclusive, nil)
			interval := tm.tunables.LeaseDuration / 4
			failing.Store(true)
			tm.manual.Advance(interval)
			leaseEventually(t, "a failed attempt", func() bool { return attempts.Load() == 1 })
			if held.Context().Err() != nil {
				t.Fatal("one failed renewal lost the lease")
			}
			failing.Store(false)
			leaseUpdate(t, tm, "sbx-1", map[string]any{"lease_until": 1})
			tm.manual.Advance(interval)
			leaseEventually(t, "the renewal after recovery", func() bool { return leaseStored(t, tm, "sbx-1").LeaseUntil > 1 })
			if held.Context().Err() != nil {
				t.Error("the lease context ended after recovery")
			}
			if got := rec.failures(); len(got) != 1 {
				t.Errorf("%d statements failed, want the one injected renewal failure: %v", len(got), got)
			}
		})
		t.Run("failing for a whole duration loses the lease", func(t *testing.T) {
			tm, logs := leaseManager(t, e)
			seedSandbox(t, tm, "sbx-1")
			failing, attempts, rec := leaseFailRenewals(t, tm)
			held := leaseHold(t, tm, leaseRef("sbx-1"), leaseExclusive, nil)
			failing.Store(true)
			interval := tm.tunables.LeaseDuration / 4
			for round := int32(1); round <= 4; round++ {
				tm.manual.Advance(interval)
				leaseEventually(t, "a failed attempt", func() bool { return attempts.Load() >= round })
			}
			leaseDone(t, held.Context(), "the lease to be given up")
			leaseEventually(t, "the warning", func() bool { return leaseWarnCount(logs) > 0 })
			if got := rec.failures(); len(got) != 4 {
				t.Errorf("%d statements failed, want the four injected renewal failures: %v", len(got), got)
			}
		})
		t.Run("the failing duration is counted from the last success", func(t *testing.T) {
			tm, _ := leaseManager(t, e)
			seedSandbox(t, tm, "sbx-1")
			failing, attempts, rec := leaseFailRenewals(t, tm)
			held := leaseHold(t, tm, leaseRef("sbx-1"), leaseExclusive, nil)
			interval := tm.tunables.LeaseDuration / 4
			for range 4 {
				leaseUpdate(t, tm, "sbx-1", map[string]any{"lease_until": 1})
				tm.manual.Advance(interval)
				leaseEventually(t, "a renewal", func() bool { return leaseStored(t, tm, "sbx-1").LeaseUntil > 1 })
			}
			failing.Store(true)
			base := attempts.Load()
			for round := int32(1); round <= 4; round++ {
				tm.manual.Advance(interval)
				leaseEventually(t, "a failed attempt or the end of the lease", func() bool {
					return attempts.Load() >= base+round || held.Context().Err() != nil
				})
				if round < 4 && held.Context().Err() != nil {
					t.Fatalf("the lease was lost by failed renewal %d, want it kept until the fourth", round)
				}
			}
			if got := attempts.Load() - base; got != 4 {
				t.Fatalf("failed renewals = %d, want 4 before the lease is given up", got)
			}
			leaseDone(t, held.Context(), "the lease to be given up")
			if got := rec.failures(); len(got) != 4 {
				t.Errorf("%d statements failed, want the four injected renewal failures: %v", len(got), got)
			}
		})
		t.Run("a renewal needs the generation as well as the holder", func(t *testing.T) {
			tm, logs := leaseManager(t, e)
			seedSandbox(t, tm, "sbx-1")
			held := leaseHold(t, tm, leaseRef("sbx-1"), leaseExclusive, nil)
			holder := leaseStored(t, tm, "sbx-1").LeaseHolder
			leaseUpdate(t, tm, "sbx-1", map[string]any{"lease_until": 1, "generation": held.Generation() + 1})
			tm.manual.Advance(tm.tunables.LeaseDuration / 4)
			leaseEventually(t, "the renewal to be answered", func() bool {
				return held.Context().Err() != nil || leaseStored(t, tm, "sbx-1").LeaseUntil > 1
			})
			if held.Context().Err() == nil {
				t.Fatal("a renewal matched a row whose generation had moved on")
			}
			stored := leaseStored(t, tm, "sbx-1")
			if stored.LeaseUntil != 1 || stored.LeaseHolder != holder || stored.Generation != held.Generation()+1 {
				t.Errorf("the lost lease's renewal changed the row: %+v", stored)
			}
			leaseEventually(t, "the warning", func() bool { return leaseWarnCount(logs) > 0 })
		})
	})
}

// leaseFailRenewals makes every renewal statement fail while the returned flag
// is set and counts the attempts. The returned recorder keeps the failed
// statements instead of logging them. It also makes the manager read time
// through a renewalClock, so call it before the lease is taken.
func leaseFailRenewals(t *testing.T, tm *testManager) (*atomic.Bool, *atomic.Int32, *reconcileSQLErrors) {
	t.Helper()
	failing, attempts := new(atomic.Bool), new(atomic.Int32)
	rec := &reconcileSQLErrors{}
	tm.m.db = tm.m.db.Session(&gorm.Session{Logger: rec})
	pinned := &renewalClock{Manual: tm.manual}
	tm.m.clock = pinned
	err := tm.m.db.Callback().Raw().Before("gorm:raw").Register("lease-test:fail-renewal", func(tx *gorm.DB) {
		if strings.Contains(tx.Statement.SQL.String(), "SET lease_until") {
			reading := tm.manual.Now()
			pinned.reading.Store(&reading)
			fail := failing.Load()
			attempts.Add(1)
			if fail {
				_ = tx.AddError(errors.New("injected renewal failure"))
			}
		}
	})
	if err != nil {
		t.Fatalf("registering the failure callback: %v", err)
	}
	return failing, attempts, rec
}

// renewalClock reads the manual clock as it stood when the last renewal
// statement began, so a test that moves the manual clock once it has counted
// the attempt cannot change what that attempt reads afterwards.
type renewalClock struct {
	*clocktest.Manual
	reading atomic.Pointer[time.Time]
}

func (c *renewalClock) Now() time.Time {
	if r := c.reading.Load(); r != nil {
		return *r
	}
	return c.Manual.Now()
}

// TestReleaseDetachedFromCallerContext checks that Release completes after the
// caller's context ended and is bounded by exec-timeout instead.
func TestReleaseDetachedFromCallerContext(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		t.Run("completes after the caller's context ended", func(t *testing.T) {
			tm, _ := leaseManager(t, e)
			seeded := seedSandbox(t, tm, "sbx-1")
			ctx, cancel := context.WithCancel(t.Context())
			held, err := tm.m.leases.acquire(ctx, leaseRef("sbx-1"), leaseExclusive, "test", nil)
			if err != nil {
				t.Fatal(err)
			}
			cancel()
			if held.Context().Err() == nil {
				t.Error("the lease context outlived the caller's context")
			}
			if err = held.Release(ctx, nil); err != nil {
				t.Fatalf("Release with an ended context = %v", err)
			}
			stored := leaseStored(t, tm, "sbx-1")
			if stored.LeaseHolder != "" || stored.LeaseUntil != 0 || stored.Generation != seeded.Generation+2 {
				t.Errorf("after Release: %+v", stored)
			}
		})
		t.Run("is limited by exec-timeout", func(t *testing.T) {
			tunables := newFakeTunables()
			tunables.ExecTimeout = coretest.Declared(100 * time.Millisecond)
			tm, _ := leaseManager(t, e, withClock(clock.Real()), withTunables(tunables))
			rec := &reconcileSQLErrors{}
			tm.m.db = tm.m.db.Session(&gorm.Session{Logger: rec})
			seedSandbox(t, tm, "sbx-1")
			held := leaseHold(t, tm, leaseRef("sbx-1"), leaseExclusive, nil)
			holder := leaseStored(t, tm, "sbx-1").LeaseHolder

			blocker := tm.seeded(t).Begin()
			if blocker.Error != nil {
				t.Fatal(blocker.Error)
			}
			if err := blocker.Exec(`UPDATE `+sandboxesTable+` SET updated_at = updated_at WHERE tenant_id = ? AND id = ?`,
				string(tablesTestTenant), "sbx-1").Error; err != nil {
				_ = blocker.Rollback()
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			err := held.Release(ctx, nil)
			if rollbackErr := blocker.Rollback().Error; rollbackErr != nil {
				t.Fatal(rollbackErr)
			}
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("Release behind a held lock = %v, want an error wrapping context.DeadlineExceeded", err)
			}
			failed := rec.failures()
			switch e.name {
			case "sqlite":
				// SQLite begins a transaction with BEGIN IMMEDIATE, so Release times out
				// waiting for the write lock and issues no statement.
				if len(failed) != 0 {
					t.Errorf("a Release that timed out before its first statement failed %v, want none", failed)
				}
			default:
				if len(failed) != 1 || !errors.Is(failed[0], context.DeadlineExceeded) {
					t.Errorf("a Release behind a held lock failed %v, want one statement failing with context.DeadlineExceeded", failed)
				}
			}
			if got := leaseStored(t, tm, "sbx-1").LeaseHolder; got != holder {
				t.Errorf("a timed out Release changed the holder to %q", got)
			}
		})
	})
}

// TestReleaseConditionalOnHolderAndGeneration checks that Release clears only a
// lease that still matches its holder and generation, runs inTx on the locked
// row and keeps the lease when inTx fails.
func TestReleaseConditionalOnHolderAndGeneration(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		t.Run("a changed generation answers busy", func(t *testing.T) {
			tm, _ := leaseManager(t, e)
			seedSandbox(t, tm, "sbx-1")
			held := leaseHold(t, tm, leaseRef("sbx-1"), leaseExclusive, nil)
			leaseUpdate(t, tm, "sbx-1", map[string]any{"generation": gorm.Expr("generation + 1")})
			before := leaseStored(t, tm, "sbx-1")
			err := held.Release(t.Context(), func(*gorm.DB, *sandboxRow) error {
				t.Error("inTx ran for a lost lease")
				return nil
			})
			if !errors.Is(err, sandbox.ErrSandboxBusy) {
				t.Fatalf("Release = %v, want ErrSandboxBusy", err)
			}
			if after := leaseStored(t, tm, "sbx-1"); after.LeaseHolder != before.LeaseHolder || after.Generation != before.Generation {
				t.Errorf("a lost Release wrote the row: %+v", after)
			}
		})
		t.Run("the matching lease runs inTx on the locked row and clears the lease", func(t *testing.T) {
			tm, _ := leaseManager(t, e)
			seeded := seedSandbox(t, tm, "sbx-1")
			held := leaseHold(t, tm, leaseRef("sbx-1"), leaseExclusive, nil)
			leaseUpdate(t, tm, "sbx-1", map[string]any{"suspend_reason": "changed-elsewhere"})
			var seen sandboxRow
			err := held.Release(t.Context(), func(tx *gorm.DB, row *sandboxRow) error {
				seen = *row
				return tx.Table(sandboxesTable).Where("tenant_id = ? AND id = ?", string(tablesTestTenant), "sbx-1").
					Update("state", rowStateSuspended).Error
			})
			if err != nil {
				t.Fatal(err)
			}
			if seen.SuspendReason != "changed-elsewhere" || seen.Generation != held.Generation() || seen.Env != seeded.Env {
				t.Errorf("inTx saw %+v, want the locked, current row", seen)
			}
			stored := leaseStored(t, tm, "sbx-1")
			if stored.State != rowStateSuspended || stored.LeaseHolder != "" || stored.LeaseUntil != 0 ||
				stored.Generation != held.Generation()+1 {
				t.Errorf("after Release: %+v", stored)
			}
		})
		t.Run("an inTx error keeps the lease", func(t *testing.T) {
			tm, _ := leaseManager(t, e)
			seedSandbox(t, tm, "sbx-1")
			held := leaseHold(t, tm, leaseRef("sbx-1"), leaseExclusive, nil)
			holder := leaseStored(t, tm, "sbx-1").LeaseHolder
			boom := errors.New("boom")
			if err := held.Release(t.Context(), func(*gorm.DB, *sandboxRow) error { return boom }); !errors.Is(err, boom) {
				t.Fatalf("Release = %v, want boom", err)
			}
			stored := leaseStored(t, tm, "sbx-1")
			if stored.LeaseHolder != holder || stored.Generation != held.Generation() {
				t.Errorf("a failed inTx cleared the lease: %+v", stored)
			}
		})
	})
}

// TestReleaseAfterInTxDeletedRow checks that Release writes no lease columns
// and logs no warning when inTx deleted the row.
func TestReleaseAfterInTxDeletedRow(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, logs := leaseManager(t, e)
		seedSandbox(t, tm, "sbx-1")
		held := leaseHold(t, tm, leaseRef("sbx-1"), leaseExclusive, nil)
		var statements []string
		if err := tm.m.db.Callback().Raw().Before("gorm:raw").Register("lease-test:record-writes", func(tx *gorm.DB) {
			statements = append(statements, tx.Statement.SQL.String())
		}); err != nil {
			t.Fatal(err)
		}

		err := held.Release(t.Context(), func(tx *gorm.DB, _ *sandboxRow) error {
			return tx.Exec(`DELETE FROM `+sandboxesTable+` WHERE tenant_id = ? AND id = ?`,
				string(tablesTestTenant), "sbx-1").Error
		})
		if err != nil {
			t.Fatalf("Release after inTx deleted the row = %v, want nil", err)
		}
		if _, err = storedSandbox(t, tm, "sbx-1"); !errors.Is(err, gorm.ErrRecordNotFound) {
			t.Errorf("the row is still there: %v", err)
		}
		if n := leaseWarnCount(logs); n != 0 {
			t.Errorf("Release logged %d warnings:\n%s", n, logs.String())
		}
		for _, s := range statements {
			if strings.Contains(s, "SET lease_holder") {
				t.Errorf("Release wrote the lease columns of a deleted row: %s", s)
			}
		}
	})
}

// TestReleaseMismatchAnswersBusyWithWarn checks that Release of a lease whose
// holder, generation or row changed answers ErrSandboxBusy and logs a warning
// naming the sandbox and the operation.
func TestReleaseMismatchAnswersBusyWithWarn(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		cases := map[string]func() map[string]any{
			"another holder":     func() map[string]any { return map[string]any{"lease_holder": "someone-else"} },
			"another generation": func() map[string]any { return map[string]any{"generation": gorm.Expr("generation + 5")} },
		}
		for name, change := range cases {
			t.Run(name, func(t *testing.T) {
				tm, logs := leaseManager(t, e)
				seedSandbox(t, tm, "sbx-1")
				held := leaseHold(t, tm, leaseRef("sbx-1"), leaseExclusive, nil)
				leaseUpdate(t, tm, "sbx-1", change())
				err := held.Release(t.Context(), func(*gorm.DB, *sandboxRow) error {
					t.Error("inTx ran for a lost lease")
					return nil
				})
				if !errors.Is(err, sandbox.ErrSandboxBusy) {
					t.Fatalf("Release = %v, want ErrSandboxBusy", err)
				}
				out := logs.String()
				if n := leaseWarnCount(logs); n != 1 || !strings.Contains(out, "sandbox_id=sbx-1") ||
					!strings.Contains(out, "operation=test") {
					t.Errorf("want one Warn with sandbox_id and operation, got:\n%s", out)
				}
			})
		}
		t.Run("a missing row", func(t *testing.T) {
			tm, logs := leaseManager(t, e)
			seedSandbox(t, tm, "sbx-1")
			held := leaseHold(t, tm, leaseRef("sbx-1"), leaseExclusive, nil)
			if err := tm.seeded(t).Exec(`DELETE FROM `+sandboxesTable+` WHERE tenant_id = ? AND id = ?`,
				string(tablesTestTenant), "sbx-1").Error; err != nil {
				t.Fatal(err)
			}
			if err := held.Release(t.Context(), nil); !errors.Is(err, sandbox.ErrSandboxBusy) {
				t.Fatalf("Release of a vanished row = %v, want ErrSandboxBusy", err)
			}
			if leaseWarnCount(logs) == 0 {
				t.Error("no Warn for the lost lease")
			}
		})
	})
}

func leaseInsertRow(t *testing.T, id, key string) sandboxRow {
	t.Helper()
	row := tablesSandboxRow(t, id, tablesDeclaration())
	row.IdempotencyKey = nil
	if key != "" {
		row.IdempotencyKey = optionalText(key)
	}
	return row
}

// TestInsertHeld checks that it writes the row, labels and lease together,
// leaves nothing behind if inTx fails, ignores tombstone keys, and maps a taken
// key to errIdempotencyTaken and other conflicts to internal errors.
func TestInsertHeld(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		labels := func(id string) []labelRow {
			return newLabelRows(tablesTestTenant, id, map[string]string{"team": "a", "env": "ci"})
		}
		countLabels := func(t *testing.T, tm *testManager, id string) int64 {
			t.Helper()
			var n int64
			if err := tm.seeded(t).Table(labelsTable).Where("tenant_id = ? AND sandbox_id = ?",
				string(tablesTestTenant), id).Count(&n).Error; err != nil {
				t.Fatal(err)
			}
			return n
		}
		t.Run("writes the row, labels and lease", func(t *testing.T) {
			tm, _ := leaseManager(t, e)
			row := leaseInsertRow(t, "sbx-1", "key-1")
			row.State = rowStateSuspended
			var ranInTx bool
			held, err := tm.m.leases.insertHeld(t.Context(), &row, labels("sbx-1"), "test", func(*gorm.DB) error {
				ranInTx = true
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = held.Release(context.Background(), nil) })
			stored := leaseStored(t, tm, "sbx-1")
			if !ranInTx || stored.State != rowStateRunning || stored.Generation != 1 || held.Generation() != 1 ||
				stored.LeaseHolder == "" || stored.LeaseUntil <= time.Now().UnixMilli() {
				t.Errorf("ran %v, stored %+v", ranInTx, stored)
			}
			if n := countLabels(t, tm, "sbx-1"); n != 2 {
				t.Errorf("%d labels stored, want 2", n)
			}
			if got := held.Row(); got.ID != "sbx-1" || got.Env != row.Env {
				t.Errorf("Row() = %+v", got)
			}
			if err = held.Release(t.Context(), nil); err != nil {
				t.Fatal(err)
			}
			if got := leaseStored(t, tm, "sbx-1"); got.LeaseHolder != "" || got.Generation != 2 {
				t.Errorf("after Release: %+v", got)
			}
		})
		t.Run("an inTx error leaves nothing", func(t *testing.T) {
			tm, _ := leaseManager(t, e)
			row := leaseInsertRow(t, "sbx-1", "key-1")
			boom := errors.New("boom")
			_, err := tm.m.leases.insertHeld(t.Context(), &row, labels("sbx-1"), "test", func(*gorm.DB) error { return boom })
			if !errors.Is(err, boom) {
				t.Fatalf("insertHeld = %v, want boom", err)
			}
			if _, err = storedSandbox(t, tm, "sbx-1"); !errors.Is(err, gorm.ErrRecordNotFound) {
				t.Errorf("the row was left behind: %v", err)
			}
			if n := countLabels(t, tm, "sbx-1"); n != 0 {
				t.Errorf("%d labels left behind", n)
			}
			if tm.manual.Waiters() != 0 {
				t.Error("a failed insert started a renewal")
			}
		})
		t.Run("the same idempotency key is taken", func(t *testing.T) {
			tm, _ := leaseManager(t, e)
			first := leaseInsertRow(t, "sbx-1", "key-1")
			held, err := tm.m.leases.insertHeld(t.Context(), &first, labels("sbx-1"), "test", nil)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = held.Release(context.Background(), nil) })
			second := leaseInsertRow(t, "sbx-2", "key-1")
			if _, err = tm.m.leases.insertHeld(t.Context(), &second, labels("sbx-2"), "test", nil); !errors.Is(err, errIdempotencyTaken) {
				t.Fatalf("second insertHeld = %v, want errIdempotencyTaken", err)
			}
			if n := countLabels(t, tm, "sbx-2"); n != 0 {
				t.Errorf("%d labels of the refused insert left behind", n)
			}
		})
		t.Run("a keyless conflict is an internal error", func(t *testing.T) {
			tm, _ := leaseManager(t, e)
			rec := &reconcileSQLErrors{}
			tm.m.db = tm.m.db.Session(&gorm.Session{Logger: rec})
			first := leaseInsertRow(t, "sbx-1", "")
			held, err := tm.m.leases.insertHeld(t.Context(), &first, nil, "test", nil)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = held.Release(context.Background(), nil) })
			again := leaseInsertRow(t, "sbx-1", "")
			_, err = tm.m.leases.insertHeld(t.Context(), &again, nil, "test", nil)
			if err == nil || errors.Is(err, errIdempotencyTaken) {
				t.Fatalf("insertHeld of a taken id without a key = %v, want an error that is not errIdempotencyTaken", err)
			}
			if got := rec.failures(); len(got) != 1 || !errors.Is(got[0], gorm.ErrDuplicatedKey) {
				t.Errorf("a conflict on the id failed %v, want one statement failing with gorm.ErrDuplicatedKey", got)
			}
		})
		t.Run("a tombstone does not hold the key", func(t *testing.T) {
			tm, _ := leaseManager(t, e)
			seedSandbox(t, tm, "sbx-1")
			leaseUpdate(t, tm, "sbx-1", map[string]any{"state": rowStateDestroyed})
			row := leaseInsertRow(t, "sbx-2", "key-sbx-1")
			held, err := tm.m.leases.insertHeld(t.Context(), &row, nil, "test", nil)
			if err != nil {
				t.Fatalf("insertHeld with the key of a tombstone = %v", err)
			}
			t.Cleanup(func() { _ = held.Release(context.Background(), nil) })
		})
	})
}

// TestInsertHeldConflictStatements checks that a taken idempotency key fails no
// statement, while a keyed insert that conflicts on the id still does.
func TestInsertHeldConflictStatements(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		recorded := func(tm *testManager) *reconcileSQLErrors {
			rec := &reconcileSQLErrors{}
			tm.m.db = tm.m.db.Session(&gorm.Session{Logger: rec})
			return rec
		}
		t.Run("the same idempotency key fails no statement", func(t *testing.T) {
			tm, _ := leaseManager(t, e)
			rec := recorded(tm)
			first := leaseInsertRow(t, "sbx-1", "key-1")
			held, err := tm.m.leases.insertHeld(t.Context(), &first, nil, "test", nil)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = held.Release(context.Background(), nil) })
			second := leaseInsertRow(t, "sbx-2", "key-1")
			var ranInTx bool
			_, err = tm.m.leases.insertHeld(t.Context(), &second, nil, "test", func(*gorm.DB) error {
				ranInTx = true
				return nil
			})
			if !errors.Is(err, errIdempotencyTaken) {
				t.Fatalf("second insertHeld = %v, want errIdempotencyTaken", err)
			}
			if ranInTx {
				t.Error("inTx ran for a taken key")
			}
			if got := rec.failures(); len(got) != 0 {
				t.Errorf("a taken key failed %d statements, want none; the first is gorm.ErrDuplicatedKey: %v: %v",
					len(got), errors.Is(got[0], gorm.ErrDuplicatedKey), got)
			}
		})
		t.Run("a keyed conflict on the id is an internal error", func(t *testing.T) {
			tm, _ := leaseManager(t, e)
			rec := recorded(tm)
			first := leaseInsertRow(t, "sbx-1", "key-1")
			held, err := tm.m.leases.insertHeld(t.Context(), &first, nil, "test", nil)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = held.Release(context.Background(), nil) })
			again := leaseInsertRow(t, "sbx-1", "key-2")
			_, err = tm.m.leases.insertHeld(t.Context(), &again, nil, "test", nil)
			if err == nil || errors.Is(err, errIdempotencyTaken) {
				t.Fatalf("insertHeld of a taken id with a free key = %v, want an error that is not errIdempotencyTaken", err)
			}
			got := rec.failures()
			if len(got) != 1 || !errors.Is(got[0], gorm.ErrDuplicatedKey) {
				t.Errorf("a conflict on the id failed %v, want one statement failing with gorm.ErrDuplicatedKey", got)
			}
		})
	})
}

// TestAcquireConcurrentOnlyOneWins checks that of several concurrent acquires
// of one row exactly one wins and the others answer ErrSandboxBusy.
func TestAcquireConcurrentOnlyOneWins(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, _ := leaseManager(t, e)
		seedSandbox(t, tm, "sbx-1")
		const workers = 8
		type result struct {
			held heldLease
			err  error
		}
		results := make(chan result, workers)
		start := make(chan struct{})
		var wg sync.WaitGroup
		for range workers {
			wg.Go(func() {
				<-start
				held, err := tm.m.leases.acquire(context.Background(), leaseRef("sbx-1"), leaseExclusive, "test", nil)
				results <- result{held, err}
			})
		}
		close(start)
		wg.Wait()
		close(results)
		var won int
		for r := range results {
			switch {
			case r.err == nil:
				won++
				t.Cleanup(func() { _ = r.held.Release(context.Background(), nil) })
			case !errors.Is(r.err, sandbox.ErrSandboxBusy):
				t.Errorf("a losing acquire answered %v, want ErrSandboxBusy", r.err)
			}
		}
		if won != 1 {
			t.Errorf("%d acquisitions won, want exactly 1", won)
		}
	})
}
