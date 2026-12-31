package delivery

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/db"
	"github.com/vislake/speed/pkg/tenant"
)

// leaseEnv is the environment the lease cases take the lease of.
var leaseEnv = credential.Holder{Kind: "sandbox", ID: "env-1"}

// leaseLostLine is the message the leaser logs when a lease is lost.
const leaseLostLine = `level=WARN msg="credential.delivery: the environment lease was lost"`

// leaseLog is a log destination safe for the renewal goroutine to write to.
type leaseLog struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *leaseLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *leaseLog) lines() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.FieldsFunc(l.buf.String(), func(r rune) bool { return r == '\n' })
}

// leaseFixture is a delivery with the real leaser and a context of the
// tenant tablesTestTenant. When the case ends, the delivery's log must hold
// exactly wantLost lease-lost lines and nothing else.
type leaseFixture struct {
	td       *testDeliveries
	ctx      context.Context
	log      *leaseLog
	wantLost int
}

func newLeaseFixture(t *testing.T, e engine) *leaseFixture {
	t.Helper()
	log := &leaseLog{}
	td := newTestDeliveries(t, e, withRealConstructors("newLeaser"),
		withLogger(slog.New(slog.NewTextHandler(log, &slog.HandlerOptions{Level: slog.LevelDebug}))))
	f := &leaseFixture{td: td, ctx: td.enter(t, string(tablesTestTenant)), log: log}
	t.Cleanup(func() {
		lost := 0
		for _, line := range log.lines() {
			if strings.Contains(line, leaseLostLine) {
				lost++
				continue
			}
			t.Errorf("the delivery logged the unexpected line %q", line)
		}
		if lost != f.wantLost {
			t.Errorf("the delivery logged %d lease-lost lines, want %d", lost, f.wantLost)
		}
	})
	return f
}

// seed inserts the plan row of env in tenantID with the given lease.
func (f *leaseFixture) seed(t *testing.T, tenantID tenant.ID, env Environment, holder string, until *int64) {
	t.Helper()
	row := tablesBarePlanRow(tenantID, env.Kind, env.ID)
	row.LeaseHolder = holder
	row.LeaseUntil = until
	tablesMustCreate(t, f.td.database, "the plan row of "+env.ID, &row)
}

// row reads the plan row of env in tablesTestTenant.
func (f *leaseFixture) row(t *testing.T, env Environment) planRow {
	t.Helper()
	var row planRow
	if err := f.td.database.session(t).Where("tenant_id = ? AND kind = ? AND id = ?", tablesTestTenant, env.Kind, env.ID).
		Take(&row).Error; err != nil {
		t.Fatalf("reading the plan row of %s: %v", env.ID, err)
	}
	return row
}

// setLease writes the lease columns of env's plan row directly, as another
// holder would.
func (f *leaseFixture) setLease(t *testing.T, env Environment, holder string, until *int64) {
	t.Helper()
	if err := f.td.database.session(t).Exec(`UPDATE `+plansTable+` SET lease_holder = ?, lease_until = ?`+
		` WHERE tenant_id = ? AND kind = ? AND id = ?`, holder, until, tablesTestTenant, env.Kind, env.ID).Error; err != nil {
		t.Fatalf("writing the lease of %s: %v", env.ID, err)
	}
}

// dbNow reads the database clock in epoch milliseconds.
func (f *leaseFixture) dbNow(t *testing.T) int64 {
	t.Helper()
	var now int64
	if err := f.td.database.session(t).Raw(`SELECT ` + f.td.d.stmts.Now).Scan(&now).Error; err != nil {
		t.Fatalf("reading the database clock: %v", err)
	}
	return now
}

// take acquires the lease of env and fails the case unless one is handed out;
// the lease is released when the case ends.
func (f *leaseFixture) take(t *testing.T, env Environment, fg bool) heldLease {
	t.Helper()
	lease, err := f.td.d.leases.acquire(f.ctx, env, fg)
	if err != nil || lease == nil {
		t.Fatalf("acquire(%s, fg=%v) = %v, %v, want a lease", env.ID, fg, lease, err)
	}
	t.Cleanup(func() {
		if err := lease.release(context.Background()); err != nil {
			t.Errorf("releasing the lease of %s: %v", env.ID, err)
		}
	})
	return lease
}

// check runs lease.check in a transaction of the fixture's tenant.
func (f *leaseFixture) check(lease heldLease) error {
	return f.td.d.db.WithContext(f.ctx).Transaction(func(tx *gorm.DB) error { return lease.check(tx) })
}

// leaseCountRefusals counts, from the call on, the takes on gdb that found the
// lease held.
func leaseCountRefusals(t *testing.T, gdb *gorm.DB) *atomic.Int64 {
	t.Helper()
	refused := &atomic.Int64{}
	if err := gdb.Callback().Raw().After("gorm:raw").Register("test:refused-takes", func(tx *gorm.DB) {
		if tx.Error == nil && tx.RowsAffected == 0 && strings.Contains(tx.Statement.SQL.String(), "lease_until IS NULL OR") {
			refused.Add(1)
		}
	}); err != nil {
		t.Fatalf("registering the refusal counter: %v", err)
	}
	return refused
}

// leaseAwaitPause waits until n takes on gdb have found the lease held and the
// transaction of the last one has ended, so the foreground acquire is past
// that take.
func leaseAwaitPause(t *testing.T, gdb *gorm.DB, refused *atomic.Int64, n int64) {
	t.Helper()
	pool, err := gdb.DB()
	if err != nil {
		t.Fatalf("reaching the connection pool: %v", err)
	}
	leaseWaitFor(t, fmt.Sprintf("%d refused takes", n), coretest.Scale(5*time.Second), func() bool {
		return refused.Load() >= n && pool.Stats().InUse == 0
	})
}

func leaseWaitFor(t *testing.T, what string, limit time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(limit)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

// leaseEnded waits for ctx to end and fails the case if it does not.
func leaseEnded(t *testing.T, what string, ctx context.Context) {
	t.Helper()
	select {
	case <-ctx.Done():
	case <-time.After(coretest.Scale(5 * time.Second)):
		t.Fatalf("%s: the lease context did not end", what)
	}
}

// expectUntil fails the case unless until lies within duration after the
// database instants before and after.
func expectUntil(t *testing.T, until *int64, before, after int64, duration time.Duration) {
	t.Helper()
	if until == nil {
		t.Fatal("lease_until is NULL, want an expiry")
	}
	low, high := before+duration.Milliseconds(), after+duration.Milliseconds()
	if *until < low || *until > high {
		t.Errorf("lease_until = %d, want within [%d, %d]", *until, low, high)
	}
}

// leaseAcquireResult is what an acquire run in a goroutine answered.
type leaseAcquireResult struct {
	lease heldLease
	err   error
}

// TestLeaseAcquireTakesFreeLease checks that a plan row without a lease is
// taken: a fresh token and an expiry of the database clock plus lease-duration
// are written, and the lease context carries the tenant.
func TestLeaseAcquireTakesFreeLease(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newLeaseFixture(t, e)
		f.seed(t, tablesTestTenant, leaseEnv, "", nil)

		before := f.dbNow(t)
		lease := f.take(t, leaseEnv, false)
		after := f.dbNow(t)

		row := f.row(t, leaseEnv)
		if _, err := uuid.Parse(row.LeaseHolder); err != nil {
			t.Errorf("lease_holder = %q, want a random UUID: %v", row.LeaseHolder, err)
		}
		expectUntil(t, row.LeaseUntil, before, after, f.td.tunables.LeaseDuration)
		leaseCtx := lease.leaseContext()
		if err := leaseCtx.Err(); err != nil {
			t.Errorf("the lease context ended right after acquire: %v", err)
		}
		if id, ok := tenant.FromContext(leaseCtx); !ok || id != tablesTestTenant {
			t.Errorf("the lease context carries tenant %q (%v), want %q", id, ok, tablesTestTenant)
		}
		if err := f.check(lease); err != nil {
			t.Errorf("check of a lease just taken = %v, want nil", err)
		}
	})
}

// TestLeaseAcquireIsConditionalOnExpiry checks that a lease is taken over once
// its expiry has passed, whoever holds it, that the displaced holder's check
// answers errLeaseLost, and that of concurrent acquires of one row exactly one
// takes it.
func TestLeaseAcquireIsConditionalOnExpiry(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		t.Run("expired holder", func(t *testing.T) {
			f := newLeaseFixture(t, e)
			f.seed(t, tablesTestTenant, leaseEnv, "crashed-holder", new(int64(1)))
			f.take(t, leaseEnv, false)
			if holder := f.row(t, leaseEnv).LeaseHolder; holder == "crashed-holder" || holder == "" {
				t.Errorf("lease_holder = %q, want the new token", holder)
			}
		})
		t.Run("displaced holder", func(t *testing.T) {
			f := newLeaseFixture(t, e)
			f.wantLost = 1
			f.seed(t, tablesTestTenant, leaseEnv, "", nil)
			first := f.take(t, leaseEnv, false)
			f.setLease(t, leaseEnv, f.row(t, leaseEnv).LeaseHolder, new(int64(1)))
			second := f.take(t, leaseEnv, false)
			if err := f.check(first); !errors.Is(err, errLeaseLost) {
				t.Errorf("check of the displaced lease = %v, want errLeaseLost", err)
			}
			if err := f.check(second); err != nil {
				t.Errorf("check of the new lease = %v, want nil", err)
			}
		})
		t.Run("concurrent acquires", func(t *testing.T) {
			f := newLeaseFixture(t, e)
			f.seed(t, tablesTestTenant, leaseEnv, "", nil)
			const callers = 8
			results := make([]leaseAcquireResult, callers)
			start := make(chan struct{})
			var wg sync.WaitGroup
			for i := range callers {
				wg.Go(func() {
					<-start
					lease, err := f.td.d.leases.acquire(f.ctx, leaseEnv, false)
					results[i] = leaseAcquireResult{lease: lease, err: err}
				})
			}
			close(start)
			wg.Wait()
			taken := 0
			for i, r := range results {
				if r.err != nil {
					t.Errorf("acquire %d = %v, want nil or a lease", i, r.err)
				}
				if r.lease != nil {
					taken++
					if err := r.lease.release(context.Background()); err != nil {
						t.Errorf("releasing lease %d: %v", i, err)
					}
				}
			}
			if taken != 1 {
				t.Errorf("%d of %d concurrent acquires took the lease, want exactly 1", taken, callers)
			}
		})
	})
}

// TestLeaseAcquireBackgroundSkipsHeld checks that a background acquire of a
// lease whose expiry has not passed answers (nil, nil) and leaves the row as
// it was.
func TestLeaseAcquireBackgroundSkipsHeld(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newLeaseFixture(t, e)
		until := f.dbNow(t) + time.Hour.Milliseconds()
		f.seed(t, tablesTestTenant, leaseEnv, "other-holder", &until)

		lease, err := f.td.d.leases.acquire(f.ctx, leaseEnv, false)
		if lease != nil || err != nil {
			t.Fatalf("acquire(background) of a held lease = %v, %v, want nil, nil", lease, err)
		}
		row := f.row(t, leaseEnv)
		if row.LeaseHolder != "other-holder" || row.LeaseUntil == nil || *row.LeaseUntil != until {
			t.Errorf("the lease became %q until %v, want other-holder until %d", row.LeaseHolder, row.LeaseUntil, until)
		}
	})
}

// TestLeaseAcquireForegroundWaits checks that a foreground acquire of a held
// lease keeps trying while the deliverer's clock stands still, and takes the
// lease on the attempt after the other holder's expiry has passed.
func TestLeaseAcquireForegroundWaits(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newLeaseFixture(t, e)
		until := f.dbNow(t) + time.Hour.Milliseconds()
		f.seed(t, tablesTestTenant, leaseEnv, "other-holder", &until)
		refused := leaseCountRefusals(t, f.td.d.db)

		ctx, cancel := context.WithCancel(f.ctx)
		defer cancel()
		done := make(chan leaseAcquireResult, 1)
		go func() {
			lease, err := f.td.d.leases.acquire(ctx, leaseEnv, true)
			done <- leaseAcquireResult{lease: lease, err: err}
		}()
		leaseAwaitPause(t, f.td.d.db, refused, 2)
		select {
		case r := <-done:
			t.Fatalf("acquire returned %v, %v while the other holder's lease ran", r.lease, r.err)
		default:
		}
		f.setLease(t, leaseEnv, "other-holder", new(int64(1)))

		select {
		case r := <-done:
			if r.err != nil || r.lease == nil {
				t.Fatalf("acquire(foreground) = %v, %v, want a lease", r.lease, r.err)
			}
			t.Cleanup(func() { _ = r.lease.release(context.Background()) })
		case <-time.After(coretest.Scale(5 * time.Second)):
			t.Fatal("acquire(foreground) did not return after the other holder's expiry")
		}
		if holder := f.row(t, leaseEnv).LeaseHolder; holder == "other-holder" {
			t.Error("the lease is still the other holder's")
		}
	})
}

// TestLeaseAcquireForegroundTakesReleasedLease checks that a foreground
// acquire refused by a background holder takes the lease soon after that
// holder releases it, while the deliverer's clock stands still.
func TestLeaseAcquireForegroundTakesReleasedLease(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newLeaseFixture(t, e)
		f.seed(t, tablesTestTenant, leaseEnv, "", nil)
		refused := leaseCountRefusals(t, f.td.d.db)
		background, err := f.td.d.leases.acquire(f.ctx, leaseEnv, false)
		if err != nil || background == nil {
			t.Fatalf("acquire(background) = %v, %v, want a lease", background, err)
		}

		ctx, cancel := context.WithCancel(f.ctx)
		defer cancel()
		done := make(chan leaseAcquireResult, 1)
		go func() {
			lease, acquireErr := f.td.d.leases.acquire(ctx, leaseEnv, true)
			done <- leaseAcquireResult{lease: lease, err: acquireErr}
		}()
		leaseAwaitPause(t, f.td.d.db, refused, 1)
		if err = background.release(context.Background()); err != nil {
			t.Fatalf("releasing the background lease: %v", err)
		}

		select {
		case r := <-done:
			if r.err != nil || r.lease == nil {
				t.Fatalf("acquire(foreground) = %v, %v, want a lease", r.lease, r.err)
			}
			t.Cleanup(func() { _ = r.lease.release(context.Background()) })
		case <-time.After(coretest.Scale(5 * time.Second)):
			t.Fatal("acquire(foreground) did not take the lease the background holder released")
		}
	})
}

// TestLeaseAcquireForegroundEndsWithContext checks that a foreground acquire
// stops waiting when its context ends and answers an error wrapping the
// context's error.
func TestLeaseAcquireForegroundEndsWithContext(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newLeaseFixture(t, e)
		until := f.dbNow(t) + time.Hour.Milliseconds()
		f.seed(t, tablesTestTenant, leaseEnv, "other-holder", &until)
		refused := leaseCountRefusals(t, f.td.d.db)

		ctx, cancel := context.WithCancel(f.ctx)
		defer cancel()
		done := make(chan leaseAcquireResult, 1)
		go func() {
			lease, err := f.td.d.leases.acquire(ctx, leaseEnv, true)
			done <- leaseAcquireResult{lease: lease, err: err}
		}()
		leaseAwaitPause(t, f.td.d.db, refused, 1)
		cancel()

		select {
		case r := <-done:
			if r.lease != nil || !errors.Is(r.err, context.Canceled) {
				t.Errorf("acquire after the context ended = %v, %v, want nil and context.Canceled", r.lease, r.err)
			}
			if errors.Is(r.err, ErrNotFound) {
				t.Errorf("acquire after the context ended matches ErrNotFound: %v", r.err)
			}
		case <-time.After(coretest.Scale(5 * time.Second)):
			t.Fatal("acquire(foreground) kept waiting after its context ended")
		}
	})
}

// TestLeaseAcquireMissingRowIsNotFound checks that an environment without a
// plan row in the context's tenant, or a context without a tenant, answers an
// error wrapping ErrNotFound in either mode.
func TestLeaseAcquireMissingRowIsNotFound(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newLeaseFixture(t, e)
		f.seed(t, tablesOtherTenant, leaseEnv, "", nil)
		for _, fg := range []bool{true, false} {
			lease, err := f.td.d.leases.acquire(f.ctx, leaseEnv, fg)
			if lease != nil || !errors.Is(err, ErrNotFound) {
				t.Errorf("acquire(fg=%v) without a plan row = %v, %v, want ErrNotFound", fg, lease, err)
			} else if !strings.Contains(err.Error(), leaseEnv.ID) {
				t.Errorf("acquire(fg=%v) error %q does not name the environment", fg, err)
			}
		}
		lease, err := f.td.d.leases.acquire(context.Background(), leaseEnv, true)
		if lease != nil || !errors.Is(err, ErrNotFound) {
			t.Errorf("acquire without a tenant = %v, %v, want ErrNotFound", lease, err)
		}
	})
}

// TestLeaseRenewsInRealTime checks that a held lease is renewed while the
// deliverer's clock stands still, each renewal pushing lease_until to the
// database clock plus the duration.
func TestLeaseRenewsInRealTime(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newLeaseFixture(t, e)
		// A renewal statement that outlasts its timeout, a quarter of the
		// duration, loses the lease at once, even when it committed: 10s, the
		// shortest lease-duration the setting accepts, gives each one 2.5s.
		f.td.tunables.LeaseDuration = coretest.Scale(10 * time.Second)
		f.seed(t, tablesTestTenant, leaseEnv, "", nil)
		lease := f.take(t, leaseEnv, false)
		duration := f.td.tunables.LeaseDuration
		// The renewal a round waits for starts within a quarter of the duration
		// after the clock read and ends within its timeout, another quarter.
		limit := duration/2 + coretest.Scale(5*time.Second)

		for round := 1; round <= 2; round++ {
			token := f.row(t, leaseEnv).LeaseHolder
			f.setLease(t, leaseEnv, token, new(int64(5)))
			before := f.dbNow(t)
			leaseWaitFor(t, fmt.Sprintf("renewal %d", round), limit, func() bool {
				until := f.row(t, leaseEnv).LeaseUntil
				return until != nil && *until >= before+duration.Milliseconds()
			})
			after := f.dbNow(t)
			row := f.row(t, leaseEnv)
			expectUntil(t, row.LeaseUntil, before, after, duration)
			if row.LeaseHolder != token {
				t.Errorf("renewal %d changed the token from %q to %q", round, token, row.LeaseHolder)
			}
		}
		if err := lease.leaseContext().Err(); err != nil {
			t.Errorf("the lease context ended while renewals succeeded: %v", err)
		}
	})
}

// TestLeaseLostWhenRenewalsFail checks that a lease whose renewals keep
// failing is lost once the failures have lasted half its duration, while the
// deliverer's clock stands still.
func TestLeaseLostWhenRenewalsFail(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newLeaseFixture(t, e)
		f.wantLost = 1
		f.td.tunables.LeaseDuration = 400 * time.Millisecond
		rec := &sqlErrorRecorder{}
		f.td.d.db = f.td.d.db.Session(&gorm.Session{Logger: rec})
		errRenewal := errors.New("injected renewal failure")
		if err := f.td.d.db.Callback().Raw().Before("gorm:raw").Register("test:fail-renewals", func(tx *gorm.DB) {
			if strings.Contains(tx.Statement.SQL.String(), "SET lease_until = ") {
				_ = tx.AddError(errRenewal)
			}
		}); err != nil {
			t.Fatalf("registering the failing renewal: %v", err)
		}
		f.seed(t, tablesTestTenant, leaseEnv, "", nil)
		lease := f.take(t, leaseEnv, false)
		leaseEnded(t, "while every renewal failed", lease.leaseContext())
		if err := f.check(lease); !errors.Is(err, errLeaseLost) {
			t.Errorf("check after the loss = %v, want errLeaseLost", err)
		}
		failed := rec.failures()
		if len(failed) == 0 {
			t.Error("no renewal failed")
		}
		for _, err := range failed {
			if !errors.Is(err, errRenewal) {
				t.Errorf("a statement failed with %v, want only the injected renewal failure", err)
			}
		}
	})
}

// TestLeaseLostEndsContext checks that the lease context ends when a renewal
// finds another holder's token, after which check answers errLeaseLost, and
// that it ends with the acquiring context.
func TestLeaseLostEndsContext(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		t.Run("token replaced", func(t *testing.T) {
			f := newLeaseFixture(t, e)
			f.wantLost = 1
			f.td.tunables.LeaseDuration = 2 * time.Second
			f.seed(t, tablesTestTenant, leaseEnv, "", nil)
			lease := f.take(t, leaseEnv, false)
			thief := f.dbNow(t) + time.Hour.Milliseconds()
			f.setLease(t, leaseEnv, "other-holder", &thief)

			leaseEnded(t, "after the token was replaced", lease.leaseContext())
			if err := f.check(lease); !errors.Is(err, errLeaseLost) {
				t.Errorf("check after the loss = %v, want errLeaseLost", err)
			}
			row := f.row(t, leaseEnv)
			if row.LeaseHolder != "other-holder" || row.LeaseUntil == nil || *row.LeaseUntil != thief {
				t.Errorf("the lost lease wrote %q until %v over the other holder's", row.LeaseHolder, row.LeaseUntil)
			}
		})
		t.Run("acquiring context ends", func(t *testing.T) {
			f := newLeaseFixture(t, e)
			f.seed(t, tablesTestTenant, leaseEnv, "", nil)
			ctx, cancel := context.WithCancel(f.ctx)
			lease, err := f.td.d.leases.acquire(ctx, leaseEnv, false)
			if err != nil || lease == nil {
				t.Fatalf("acquire = %v, %v, want a lease", lease, err)
			}
			cancel()
			leaseEnded(t, "after the acquiring context ended", lease.leaseContext())
			if err = lease.release(context.Background()); err != nil {
				t.Errorf("release = %v, want nil", err)
			}
		})
	})
}

// TestLeaseCheckLocksPlanRow checks that check locks the plan row in its
// transaction: on PostgreSQL another transaction cannot lock the row until it
// commits; on SQLite, which needs no row lock, check succeeds.
func TestLeaseCheckLocksPlanRow(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newLeaseFixture(t, e)
		f.seed(t, tablesTestTenant, leaseEnv, "", nil)
		lease := f.take(t, leaseEnv, false)
		postgres := f.td.database.Dialect() == db.Postgres
		lockOther := func() ([]error, error) {
			rec := &sqlErrorRecorder{}
			err := f.td.database.session(t).Session(&gorm.Session{Logger: rec}).Exec(`SELECT 1 FROM `+plansTable+
				` WHERE tenant_id = ? AND kind = ? AND id = ? FOR UPDATE NOWAIT`,
				tablesTestTenant, leaseEnv.Kind, leaseEnv.ID).Error
			return rec.failures(), err
		}

		err := f.td.d.db.WithContext(f.ctx).Transaction(func(tx *gorm.DB) error {
			if checkErr := lease.check(tx); checkErr != nil {
				return checkErr
			}
			if postgres {
				failed, lockErr := lockOther()
				if lockErr == nil || !strings.Contains(lockErr.Error(), "55P03") {
					t.Errorf("locking the row while check holds it = %v, want lock_not_available (55P03)", lockErr)
				}
				if len(failed) != 1 {
					t.Errorf("%d statements failed, want only the refused lock", len(failed))
				}
			}
			return nil
		})
		if err != nil {
			t.Fatalf("check in a transaction = %v, want nil", err)
		}
		if postgres {
			if _, lockErr := lockOther(); lockErr != nil {
				t.Errorf("locking the row after the transaction committed = %v, want nil", lockErr)
			}
		}
	})
}

// TestLeaseCheckRejectsOtherHolder checks that check answers errLeaseLost
// once the plan row carries another token or is gone, and that the lease then
// counts as lost.
func TestLeaseCheckRejectsOtherHolder(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		t.Run("other token", func(t *testing.T) {
			f := newLeaseFixture(t, e)
			f.wantLost = 1
			f.seed(t, tablesTestTenant, leaseEnv, "", nil)
			lease := f.take(t, leaseEnv, false)
			if err := f.check(lease); err != nil {
				t.Fatalf("check of the held lease = %v, want nil", err)
			}
			f.setLease(t, leaseEnv, "other-holder", f.row(t, leaseEnv).LeaseUntil)
			if err := f.check(lease); !errors.Is(err, errLeaseLost) {
				t.Errorf("check after the token changed = %v, want errLeaseLost", err)
			}
			leaseEnded(t, "after check found another token", lease.leaseContext())
			f.setLease(t, leaseEnv, f.row(t, leaseEnv).LeaseHolder, nil)
			if err := f.check(lease); !errors.Is(err, errLeaseLost) {
				t.Errorf("check of a lost lease = %v, want errLeaseLost", err)
			}
		})
		t.Run("row gone", func(t *testing.T) {
			f := newLeaseFixture(t, e)
			f.wantLost = 1
			f.seed(t, tablesTestTenant, leaseEnv, "", nil)
			lease := f.take(t, leaseEnv, false)
			if err := f.td.database.session(t).Exec(`DELETE FROM `+plansTable+` WHERE tenant_id = ? AND kind = ? AND id = ?`,
				tablesTestTenant, leaseEnv.Kind, leaseEnv.ID).Error; err != nil {
				t.Fatalf("deleting the plan row: %v", err)
			}
			if err := f.check(lease); !errors.Is(err, errLeaseLost) {
				t.Errorf("check after the row was deleted = %v, want errLeaseLost", err)
			}
		})
	})
}

// TestLeaseReleaseIsConditionalAndIdempotent checks that release clears both
// lease columns only while the token is still the lease's, even with an ended
// context, stops the renewals, and may be called again.
func TestLeaseReleaseIsConditionalAndIdempotent(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		t.Run("own token", func(t *testing.T) {
			f := newLeaseFixture(t, e)
			f.seed(t, tablesTestTenant, leaseEnv, "", nil)
			lease, err := f.td.d.leases.acquire(f.ctx, leaseEnv, false)
			if err != nil || lease == nil {
				t.Fatalf("acquire = %v, %v, want a lease", lease, err)
			}
			ended, cancel := context.WithCancel(f.ctx)
			cancel()
			if err = lease.release(ended); err != nil {
				t.Fatalf("release with an ended context = %v, want nil", err)
			}
			row := f.row(t, leaseEnv)
			if row.LeaseHolder != "" || row.LeaseUntil != nil {
				t.Errorf("after release the lease is %q until %v, want empty and NULL", row.LeaseHolder, row.LeaseUntil)
			}
			if lease.leaseContext().Err() == nil {
				t.Error("the lease context did not end with release")
			}
			select {
			case <-lease.(*planLease).done:
			default:
				t.Error("the renewals still run after release")
			}
			f.setLease(t, leaseEnv, "next-holder", nil)
			if err = lease.release(f.ctx); err != nil {
				t.Errorf("a second release = %v, want nil", err)
			}
			if holder := f.row(t, leaseEnv).LeaseHolder; holder != "next-holder" {
				t.Errorf("a second release changed the lease to %q", holder)
			}
			if err = f.check(lease); !errors.Is(err, errLeaseLost) {
				t.Errorf("check after release = %v, want errLeaseLost", err)
			}
		})
		t.Run("other token", func(t *testing.T) {
			f := newLeaseFixture(t, e)
			f.seed(t, tablesTestTenant, leaseEnv, "", nil)
			lease := f.take(t, leaseEnv, false)
			until := f.dbNow(t) + time.Hour.Milliseconds()
			f.setLease(t, leaseEnv, "other-holder", &until)
			if err := lease.release(f.ctx); err != nil {
				t.Fatalf("release = %v, want nil", err)
			}
			row := f.row(t, leaseEnv)
			if row.LeaseHolder != "other-holder" || row.LeaseUntil == nil || *row.LeaseUntil != until {
				t.Errorf("release cleared another holder's lease: %q until %v", row.LeaseHolder, row.LeaseUntil)
			}
		})
	})
}

// TestLeaseDurationReadPerAcquire checks that each acquire reads
// lease-duration anew, so a changed setting sets the next lease's expiry and
// the duration its renewals work from.
func TestLeaseDurationReadPerAcquire(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newLeaseFixture(t, e)
		f.seed(t, tablesTestTenant, leaseEnv, "", nil)
		for _, duration := range []time.Duration{2 * time.Minute, 5 * time.Minute} {
			f.td.tunables.LeaseDuration = duration
			before := f.dbNow(t)
			lease, err := f.td.d.leases.acquire(f.ctx, leaseEnv, false)
			if err != nil || lease == nil {
				t.Fatalf("acquire with lease-duration %s = %v, %v, want a lease", duration, lease, err)
			}
			after := f.dbNow(t)
			expectUntil(t, f.row(t, leaseEnv).LeaseUntil, before, after, duration)
			if got := lease.(*planLease).duration; got != duration {
				t.Errorf("the lease renews over %s, want %s", got, duration)
			}
			if err = lease.release(f.ctx); err != nil {
				t.Fatalf("release = %v", err)
			}
		}
	})
}
