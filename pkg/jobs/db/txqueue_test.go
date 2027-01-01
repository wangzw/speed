package db

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/db"
	"github.com/vislake/speed/pkg/db/sqlite"
	"github.com/vislake/speed/pkg/jobs"
	"github.com/vislake/speed/pkg/jobs/txqueue"
	"github.com/vislake/speed/pkg/tenant"
)

func databaseOf(t *testing.T, reg *core.Registry) db.Database {
	t.Helper()
	database, err := core.Resolve[db.Database](reg)
	if err != nil {
		t.Fatalf("resolving the database: %v", err)
	}
	return database
}

func enqueueTxOf(t *testing.T, reg *core.Registry) txqueue.Queue {
	t.Helper()
	q, err := core.Resolve[txqueue.Queue](reg)
	if err != nil {
		t.Fatalf("resolving the transaction-scoped queue: %v", err)
	}
	return q
}

// TestEnqueueTxCommitsWithTheCaller checks that a row written inside a
// transaction becomes claimable once the caller commits.
func TestEnqueueTxCommitsWithTheCaller(t *testing.T) {
	rec := &recorder{typ: jobType}
	quickHost(engines[0], t, rec).drive(t, func(_ context.Context, reg *core.Registry) error {
		q := enqueueTxOf(t, reg)
		database := databaseOf(t, reg)
		acme := tenantCtx(t, reg, "acme")
		var id jobs.JobID
		err := database.DB().WithContext(acme).Transaction(func(tx *gorm.DB) error {
			var enqueueErr error
			id, enqueueErr = q.EnqueueTx(tx, jobs.Task{Type: jobType, Payload: []byte("committed")})
			return enqueueErr
		})
		if err != nil {
			t.Errorf("enqueuing in the caller's transaction: %v", err)
			return errCaseFailed
		}
		if !eventually(func() bool { return rec.callsOf(id) == 1 }) {
			t.Errorf("the committed job %s was never claimed", id)
			return errCaseFailed
		}
		return nil
	})
}

// TestEnqueueTxRollsBackWithTheCaller checks that a row written inside a
// transaction leaves no row once the caller rolls back.
func TestEnqueueTxRollsBackWithTheCaller(t *testing.T) {
	rec := &recorder{typ: jobType}
	quickHost(engines[0], t, rec).drive(t, func(_ context.Context, reg *core.Registry) error {
		q := enqueueTxOf(t, reg)
		database := databaseOf(t, reg)
		acme := tenantCtx(t, reg, "acme")
		tx := database.DB().WithContext(acme).Begin()
		if tx.Error != nil {
			t.Errorf("beginning the transaction: %v", tx.Error)
			return errCaseFailed
		}
		if _, err := q.EnqueueTx(tx, jobs.Task{Type: jobType, IdempotencyKey: "rolled-back"}); err != nil {
			t.Errorf("enqueuing in the caller's transaction: %v", err)
			return errCaseFailed
		}
		if err := tx.Rollback().Error; err != nil {
			t.Errorf("rolling back the transaction: %v", err)
			return errCaseFailed
		}
		if n := rowCount(t, reg); n != 0 {
			t.Errorf("the table holds %d rows after the rollback, want none", n)
		}
		time.Sleep(100 * time.Millisecond)
		if n := rec.called(); n != 0 {
			t.Errorf("the handler ran %d times, and the rolled-back job must never be claimed", n)
		}
		return nil
	})
}

// TestEnqueueTxRefusesASessionOutsideATransaction checks that the handle, a
// session derived from it, no session and a nil statement context are all
// ErrNoTransaction and write nothing.
func TestEnqueueTxRefusesASessionOutsideATransaction(t *testing.T) {
	rec := &recorder{typ: jobType}
	quickHost(engines[0], t, rec).drive(t, func(_ context.Context, reg *core.Registry) error {
		q := enqueueTxOf(t, reg)
		database := databaseOf(t, reg)
		acme := tenantCtx(t, reg, "acme")
		task := jobs.Task{Type: jobType, IdempotencyKey: "no-transaction"}
		calls := []struct {
			name    string
			session *gorm.DB
		}{
			{"the delivered handle", database.DB().WithContext(acme)},
			{"a session derived from the handle", database.DB().WithContext(acme).Session(&gorm.Session{})},
			{"a session with no statement", &gorm.DB{}},
			{"no session", nil},
		}
		for _, call := range calls {
			if _, err := q.EnqueueTx(call.session, task); !errors.Is(err, txqueue.ErrNoTransaction) {
				t.Errorf("%s gave %v, want ErrNoTransaction", call.name, err)
			}
		}
		tx := database.DB().WithContext(acme).Begin()
		if tx.Error != nil {
			t.Errorf("beginning the transaction: %v", tx.Error)
			return errCaseFailed
		}
		tx.Statement.Context = nil
		if _, err := q.EnqueueTx(tx, task); !errors.Is(err, txqueue.ErrNoTransaction) {
			t.Errorf("a transaction with a nil statement context gave %v, want ErrNoTransaction", err)
		}
		if err := tx.Rollback().Error; err != nil {
			t.Errorf("rolling back the transaction: %v", err)
		}
		if n := rowCount(t, reg); n != 0 {
			t.Errorf("the refused submissions left %d rows, want none", n)
		}
		return nil
	})
}

// TestEnqueueTxRefusesAnotherDatabase checks that a connection built with Open
// and a host-built handle are both ErrOtherDatabase and write nothing.
func TestEnqueueTxRefusesAnotherDatabase(t *testing.T) {
	rec := &recorder{typ: jobType}
	h := quickHost(engines[0], t, rec)
	h.drive(t, func(_ context.Context, reg *core.Registry) error {
		q := enqueueTxOf(t, reg)
		database := databaseOf(t, reg)
		acme := tenantCtx(t, reg, "acme")
		task := jobs.Task{Type: jobType, IdempotencyKey: "other-database"}

		opened, err := database.Open(acme, h.dsn)
		if err != nil {
			t.Errorf("building a connection with Open: %v", err)
			return errCaseFailed
		}
		defer func() { _ = db.Close(opened) }()
		if openErr := opened.WithContext(acme).Transaction(func(tx *gorm.DB) error {
			_, enqueueErr := q.EnqueueTx(tx, task)
			return enqueueErr
		}); !errors.Is(openErr, txqueue.ErrOtherDatabase) {
			t.Errorf("a transaction on a connection built with Open gave %v, want ErrOtherDatabase", openErr)
		}

		hostBuilt, err := gorm.Open(sqlite.Dialector(h.dsn), &gorm.Config{})
		if err != nil {
			t.Errorf("building a handle outside the assembly: %v", err)
			return errCaseFailed
		}
		defer func() {
			pool, poolErr := hostBuilt.DB()
			if poolErr == nil {
				_ = pool.Close()
			}
		}()
		if builtErr := hostBuilt.WithContext(acme).Transaction(func(tx *gorm.DB) error {
			_, enqueueErr := q.EnqueueTx(tx, task)
			return enqueueErr
		}); !errors.Is(builtErr, txqueue.ErrOtherDatabase) {
			t.Errorf("a transaction on a host-built handle gave %v, want ErrOtherDatabase", builtErr)
		}

		if n := rowCount(t, reg); n != 0 {
			t.Errorf("the refused submissions left %d rows, want none", n)
		}
		return nil
	})
}

// TestEnqueueTxRefusesBadTasksAndAMissingTenant checks that the task checks and
// the tenant read from tx's context refuse without writing.
func TestEnqueueTxRefusesBadTasksAndAMissingTenant(t *testing.T) {
	rec := &recorder{typ: jobType}
	quickHost(engines[0], t, rec).drive(t, func(_ context.Context, reg *core.Registry) error {
		q := enqueueTxOf(t, reg)
		database := databaseOf(t, reg)
		acme := tenantCtx(t, reg, "acme")
		tx := database.DB().WithContext(acme).Begin()
		if tx.Error != nil {
			t.Errorf("beginning the transaction: %v", tx.Error)
			return errCaseFailed
		}
		defer func() { _ = tx.Rollback() }()
		if _, err := q.EnqueueTx(tx, jobs.Task{Type: "   "}); !errors.Is(err, jobs.ErrInvalidTask) {
			t.Errorf("a blank type gave %v, want ErrInvalidTask", err)
		}
		if _, err := q.EnqueueTx(tx, jobs.Task{Type: "no.such.type"}); !errors.Is(err, jobs.ErrNoHandler) {
			t.Errorf("a type with no handler gave %v, want ErrNoHandler", err)
		}
		withoutTenant := tx.Session(&gorm.Session{Context: context.Background()})
		if _, err := q.EnqueueTx(withoutTenant, jobs.Task{Type: jobType}); !errors.Is(err, tenant.ErrNoTenantInContext) {
			t.Errorf("a transaction with no tenant in its context gave %v, want ErrNoTenantInContext", err)
		}
		if n := rowCount(t, reg); n != 0 {
			t.Errorf("the refused submissions left %d rows, want none", n)
		}
		return nil
	})
}

// TestEnqueueTxJudgesTheTransactionFirst checks the order of the refusals: the
// transaction first, then whether the queue is accepting, then the task and the
// handler as Enqueue checks them.
func TestEnqueueTxJudgesTheTransactionFirst(t *testing.T) {
	rec := &recorder{typ: jobType}
	quickHost(engines[0], t, rec).drive(t, func(_ context.Context, reg *core.Registry) error {
		q := enqueueTxOf(t, reg)
		database := databaseOf(t, reg)
		acme := tenantCtx(t, reg, "acme")
		tx := database.DB().WithContext(acme).Begin()
		if tx.Error != nil {
			t.Errorf("beginning the transaction: %v", tx.Error)
			return errCaseFailed
		}
		defer func() { _ = tx.Rollback() }()
		if _, err := q.EnqueueTx(nil, jobs.Task{Type: "   "}); !errors.Is(err, txqueue.ErrNoTransaction) {
			t.Errorf("no session with a blank type gave %v, want the transaction judged first", err)
		}
		if _, err := q.EnqueueTx(tx, jobs.Task{Type: "   "}); !errors.Is(err, jobs.ErrInvalidTask) {
			t.Errorf("a blank type gave %v, want ErrInvalidTask", err)
		}
		if _, err := q.EnqueueTx(tx, jobs.Task{Type: "no.such.type"}); !errors.Is(err, jobs.ErrNoHandler) {
			t.Errorf("a type with no handler gave %v, want ErrNoHandler", err)
		}
		// The transaction takes SQLite's write lock at BEGIN, so it ends before Close:
		// a claim loop waiting on that lock would hold the stop stage past its cutoff.
		if err := tx.Rollback().Error; err != nil {
			t.Errorf("rolling back the transaction before closing the queue: %v", err)
			return errCaseFailed
		}
		if err := Module().Close(t.Context(), reg, product(t, reg)); err != nil {
			t.Errorf("closing the queue: %v", err)
			return errCaseFailed
		}
		closedTx := database.DB().WithContext(acme).Begin()
		if closedTx.Error != nil {
			t.Errorf("beginning the transaction after closing the queue: %v", closedTx.Error)
			return errCaseFailed
		}
		defer func() { _ = closedTx.Rollback() }()
		if _, err := q.EnqueueTx(closedTx, jobs.Task{Type: "no.such.type"}); !errors.Is(err, jobs.ErrNotRunning) {
			t.Errorf("a closed queue with a type with no handler gave %v, want ErrNotRunning before "+
				"the task checks", err)
		}
		if _, err := q.EnqueueTx(closedTx, jobs.Task{Type: "   "}); !errors.Is(err, jobs.ErrNotRunning) {
			t.Errorf("a closed queue with a blank type gave %v, want ErrNotRunning before the task "+
				"checks", err)
		}
		if _, err := q.EnqueueTx(closedTx, jobs.Task{Type: jobType}); !errors.Is(err, jobs.ErrNotRunning) {
			t.Errorf("a closed queue gave %v, want ErrNotRunning before the tenant and the write", err)
		}
		if n := rowCount(t, reg); n != 0 {
			t.Errorf("the refused submissions left %d rows, want none", n)
		}
		return nil
	})
}

// TestEnqueueTxOptionsMatchEnqueue checks that the options apply in their order
// and that the defaults are the ones Enqueue uses.
func TestEnqueueTxOptionsMatchEnqueue(t *testing.T) {
	rec := &recorder{typ: jobType}
	quickHost(engines[0], t, rec).drive(t, func(_ context.Context, reg *core.Registry) error {
		q := enqueueTxOf(t, reg)
		handleQueue := queueOf(t, reg)
		database := databaseOf(t, reg)
		acme := tenantCtx(t, reg, "acme")
		due := time.Now().Add(time.Hour).UTC().Truncate(time.Millisecond)
		opts := []jobs.EnqueueOption{
			jobs.WithPriority(jobs.PriorityHigh),
			jobs.WithMaxRetries(7),
			jobs.WithTimeout(90 * time.Second),
			jobs.WithDelay(2 * time.Hour),
			jobs.WithScheduledAt(due),
		}
		tx := database.DB().WithContext(acme).Begin()
		if tx.Error != nil {
			t.Errorf("beginning the transaction: %v", tx.Error)
			return errCaseFailed
		}
		fromTx, err := q.EnqueueTx(tx, jobs.Task{Type: jobType, Payload: []byte("tx")}, opts...)
		if err != nil {
			t.Errorf("enqueuing in the caller's transaction: %v", err)
			_ = tx.Rollback()
			return errCaseFailed
		}
		defaultTx, err := q.EnqueueTx(tx, jobs.Task{Type: jobType, Payload: []byte("defaults")},
			jobs.WithScheduledAt(due))
		if err != nil {
			t.Errorf("enqueuing with the defaults: %v", err)
			_ = tx.Rollback()
			return errCaseFailed
		}
		if commitErr := tx.Commit().Error; commitErr != nil {
			t.Errorf("committing the transaction: %v", commitErr)
			return errCaseFailed
		}
		fromHandle, err := handleQueue.Enqueue(acme, jobs.Task{Type: jobType, Payload: []byte("handle")}, opts...)
		if err != nil {
			t.Errorf("enqueuing through the handle: %v", err)
			return errCaseFailed
		}
		defaultHandle, err := handleQueue.Enqueue(acme, jobs.Task{Type: jobType, Payload: []byte("defaults")},
			jobs.WithScheduledAt(due))
		if err != nil {
			t.Errorf("enqueuing through the handle with the defaults: %v", err)
			return errCaseFailed
		}

		compare := func(name string, txID, handleID jobs.JobID) {
			t.Helper()
			gotTx, readErr := handleQueue.Get(acme, txID)
			if readErr != nil {
				t.Errorf("reading back the transaction's %s job: %v", name, readErr)
				return
			}
			gotHandle, readErr := handleQueue.Get(acme, handleID)
			if readErr != nil {
				t.Errorf("reading back the handle's %s job: %v", name, readErr)
				return
			}
			if gotTx.Priority != gotHandle.Priority || gotTx.MaxRetries != gotHandle.MaxRetries ||
				gotTx.Timeout != gotHandle.Timeout || gotTx.ScheduledAt.UnixMilli() != gotHandle.ScheduledAt.UnixMilli() {
				t.Errorf("the %s job written in a transaction is %+v, and the one written through the handle "+
					"is %+v, want one shape", name, gotTx, gotHandle)
			}
		}
		compare("selected", fromTx, fromHandle)
		compare("default", defaultTx, defaultHandle)

		got, err := handleQueue.Get(acme, fromTx)
		if err != nil {
			t.Errorf("reading back the selected job: %v", err)
			return errCaseFailed
		}
		if got.Priority != jobs.PriorityHigh || got.MaxRetries != 7 || got.Timeout != 90*time.Second ||
			got.ScheduledAt.UnixMilli() != due.UnixMilli() {
			t.Errorf("the selected options gave priority %d, retries %d, timeout %v and due %v, want the "+
				"last scheduled instant to win", got.Priority, got.MaxRetries, got.Timeout, got.ScheduledAt)
		}
		defaults, err := handleQueue.Get(acme, defaultTx)
		if err != nil {
			t.Errorf("reading back the default job: %v", err)
			return errCaseFailed
		}
		if defaults.Priority != jobs.PriorityNormal || defaults.MaxRetries != jobs.DefaultMaxRetries ||
			defaults.Timeout != jobs.DefaultTimeout {
			t.Errorf("the defaults gave priority %d, retries %d and timeout %v, want %d, %d and %v",
				defaults.Priority, defaults.MaxRetries, defaults.Timeout,
				jobs.PriorityNormal, jobs.DefaultMaxRetries, jobs.DefaultTimeout)
		}
		return nil
	})
}

// TestEnqueueTxIsIdempotentInsideOneTransaction checks that a repeated key in
// one transaction returns the first job and leaves one row.
func TestEnqueueTxIsIdempotentInsideOneTransaction(t *testing.T) {
	rec := &recorder{typ: jobType}
	quickHost(engines[0], t, rec).drive(t, func(_ context.Context, reg *core.Registry) error {
		q := enqueueTxOf(t, reg)
		database := databaseOf(t, reg)
		acme := tenantCtx(t, reg, "acme")
		due := time.Now().Add(time.Hour)
		tx := database.DB().WithContext(acme).Begin()
		if tx.Error != nil {
			t.Errorf("beginning the transaction: %v", tx.Error)
			return errCaseFailed
		}
		first, err := q.EnqueueTx(tx, jobs.Task{Type: jobType, IdempotencyKey: "same"}, jobs.WithScheduledAt(due))
		if err != nil {
			t.Errorf("enqueuing the first job: %v", err)
			_ = tx.Rollback()
			return errCaseFailed
		}
		second, err := q.EnqueueTx(tx, jobs.Task{Type: jobType, IdempotencyKey: "same"}, jobs.WithScheduledAt(due))
		if err != nil {
			t.Errorf("re-enqueuing with the same key in one transaction: %v", err)
			_ = tx.Rollback()
			return errCaseFailed
		}
		if second != first {
			t.Errorf("the second submission returned %s, want the job already written, %s", second, first)
		}
		if err := tx.Commit().Error; err != nil {
			t.Errorf("committing the transaction: %v", err)
			return errCaseFailed
		}
		if n := rowCount(t, reg); n != 1 {
			t.Errorf("the table holds %d rows, want the one job", n)
		}
		return nil
	})
}

// TestEnqueueTxIgnoresTheCallersClauses checks that a clause the caller chained
// on tx reaches neither the job write nor the idempotency read-back.
func TestEnqueueTxIgnoresTheCallersClauses(t *testing.T) {
	rec := &recorder{typ: jobType}
	quickHost(engines[0], t, rec).drive(t, func(_ context.Context, reg *core.Registry) error {
		q := enqueueTxOf(t, reg)
		database := databaseOf(t, reg)
		acme := tenantCtx(t, reg, "acme")
		tx := database.DB().WithContext(acme).Begin()
		if tx.Error != nil {
			t.Errorf("beginning the transaction: %v", tx.Error)
			return errCaseFailed
		}
		defer func() { _ = tx.Rollback() }()
		first, err := q.EnqueueTx(tx, jobs.Task{Type: jobType, IdempotencyKey: "leaked"})
		if err != nil {
			t.Errorf("enqueuing the first job: %v", err)
			return errCaseFailed
		}
		second, err := q.EnqueueTx(tx.Where("1 = 0"), jobs.Task{Type: jobType, IdempotencyKey: "leaked"})
		if err != nil {
			t.Errorf("re-enqueuing under a clause chained on tx gave %v, want the job already written", err)
			return errCaseFailed
		}
		if second != first {
			t.Errorf("the second submission returned %s, want the job already written, %s", second, first)
		}
		return nil
	})
}

// TestEnqueueTxReadsBackOnlyItsOwnTenantsKey checks that a key other tenants
// hold does not stand in for the key the caller's transaction repeats.
func TestEnqueueTxReadsBackOnlyItsOwnTenantsKey(t *testing.T) {
	rec := &recorder{typ: jobType}
	quickHost(engines[0], t, rec).drive(t, func(_ context.Context, reg *core.Registry) error {
		q := enqueueTxOf(t, reg)
		handleQueue := queueOf(t, reg)
		database := databaseOf(t, reg)
		const key = "shared"
		now := dbNowMilli(t, reg)
		var others []jobs.JobID
		for i, name := range []string{
			"tenant1", "tenant2", "tenant3", "tenant4", "tenant5", "tenant6", "tenant7", "tenant8",
		} {
			tenantCtx(t, reg, name)
			// The ids sort before any UUID, so an unfiltered First lands on one of
			// these rows rather than acme's.
			id := fmt.Sprintf("00000000-0000-0000-0000-%012d", i+1)
			update(t, reg, "INSERT INTO jobs (id, tenant_id, type, status, priority, attempts, max_retries, "+
				"timeout_ms, progress_pct, progress_msg, idempotency_key, scheduled_at, available_at, "+
				"cancel_requested, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
				id, name, jobType, string(jobs.StatusPending), 5, 0, 3, 300000, 0, "", key, now, now, false,
				now, now)
			others = append(others, jobs.JobID(id))
		}
		acme := tenantCtx(t, reg, "acme")
		tx := database.DB().WithContext(acme).Begin()
		if tx.Error != nil {
			t.Errorf("beginning the transaction: %v", tx.Error)
			return errCaseFailed
		}
		first, err := q.EnqueueTx(tx, jobs.Task{Type: jobType, IdempotencyKey: key})
		if err != nil {
			t.Errorf("enqueuing the key under acme: %v", err)
			_ = tx.Rollback()
			return errCaseFailed
		}
		second, err := q.EnqueueTx(tx, jobs.Task{Type: jobType, IdempotencyKey: key})
		if err != nil {
			t.Errorf("re-enqueuing the key under acme: %v", err)
			_ = tx.Rollback()
			return errCaseFailed
		}
		if second != first {
			t.Errorf("the repeat returned %s, want acme's job, %s", second, first)
		}
		for _, other := range others {
			if first == other {
				t.Errorf("the job acme wrote is %s, which another tenant holds", first)
			}
		}
		if err = tx.Commit().Error; err != nil {
			t.Errorf("committing the transaction: %v", err)
			return errCaseFailed
		}
		got, err := handleQueue.Get(acme, first)
		if err != nil {
			t.Errorf("reading acme's job back: %v", err)
			return errCaseFailed
		}
		if got.ID != first {
			t.Errorf("the job read back is %s, want %s", got.ID, first)
		}
		return nil
	})
}

// TestEnqueueTxAcceptsATransactionOnAPinnedConnection checks that a transaction
// begun on a session db.Connection pinned is on the delivered pool and works.
func TestEnqueueTxAcceptsATransactionOnAPinnedConnection(t *testing.T) {
	rec := &recorder{typ: jobType}
	quickHost(engines[0], t, rec).drive(t, func(_ context.Context, reg *core.Registry) error {
		q := enqueueTxOf(t, reg)
		database := databaseOf(t, reg)
		acme := tenantCtx(t, reg, "acme")
		due := time.Now().Add(time.Hour)
		var id jobs.JobID
		err := db.Connection(acme, database.DB(), time.Second, func(session *gorm.DB) error {
			return session.Transaction(func(tx *gorm.DB) error {
				var enqueueErr error
				id, enqueueErr = q.EnqueueTx(tx, jobs.Task{Type: jobType, Payload: []byte("pinned")},
					jobs.WithScheduledAt(due))
				return enqueueErr
			})
		})
		if err != nil {
			t.Errorf("enqueuing on a pinned connection: %v", err)
			return errCaseFailed
		}
		got, err := queueOf(t, reg).Get(acme, id)
		if err != nil {
			t.Errorf("reading back the job written on a pinned connection: %v", err)
			return errCaseFailed
		}
		if string(got.Payload) != "pinned" {
			t.Errorf("the job read back has payload %q, want the one written", got.Payload)
		}
		return nil
	})
}

// TestTheModuleDeliversTheThreeCapabilitiesFromOneInstance checks that the
// module's product answers as jobs.Queue, jobs.Handlers and txqueue.Queue.
func TestTheModuleDeliversTheThreeCapabilitiesFromOneInstance(t *testing.T) {
	rec := &recorder{typ: jobType}
	quickHost(engines[0], t, rec).drive(t, func(_ context.Context, reg *core.Registry) error {
		queueProduct := product(t, reg)
		queueFace, err := core.Resolve[jobs.Queue](reg)
		if err != nil {
			t.Errorf("resolving the queue: %v", err)
		}
		handlers, err := core.Resolve[jobs.Handlers](reg)
		if err != nil {
			t.Errorf("resolving the handlers: %v", err)
		}
		tx := enqueueTxOf(t, reg)
		if got, ok := queueFace.(*queue); !ok || got != queueProduct {
			t.Errorf("jobs.Queue resolves to %T, not the module's one product", queueFace)
		}
		if got, ok := handlers.(*queue); !ok || got != queueProduct {
			t.Errorf("jobs.Handlers resolves to %T, not the module's one product", handlers)
		}
		if got, ok := tx.(*queue); !ok || got != queueProduct {
			t.Errorf("txqueue.Queue resolves to %T, not the module's one product", tx)
		}
		return nil
	})
	provided := false
	for _, provision := range Module().Provides {
		if provision.Token == (*txqueue.Queue)(nil) && provision.Exclusive {
			provided = true
		}
	}
	if !provided {
		t.Errorf("the module does not declare (*txqueue.Queue)(nil) as an exclusive provision")
	}
}

// TestEnqueueTxFailsAtOnceWhileAnotherConnectionHoldsTheWriteLock checks that a
// DEFERRED SQLite transaction whose write lock is held elsewhere is SQLITE_BUSY
// at once and writes nothing.
func TestEnqueueTxFailsAtOnceWhileAnotherConnectionHoldsTheWriteLock(t *testing.T) {
	rec := &recorder{typ: jobType}
	h := quickHost(engines[0], t, rec)
	// A deliberate lock refusal: keep the short default lock wait rather than the scaled one.
	h.dsn = sqlitePath(t) + "?_txlock=deferred"
	h.depth = core.StageInit
	h.drive(t, func(_ context.Context, reg *core.Registry) error {
		q := enqueueTxOf(t, reg)
		database := databaseOf(t, reg)
		// No start stage means no claim loop competing for the write lock; the
		// running flag alone admits the write path.
		product(t, reg).running.Store(true)
		acme := tenantCtx(t, reg, "acme")
		pool, err := database.DB().DB()
		if err != nil {
			t.Errorf("taking the delivered pool: %v", err)
			return errCaseFailed
		}
		holder, err := pool.Conn(t.Context())
		if err != nil {
			t.Errorf("taking the holding connection: %v", err)
			return errCaseFailed
		}
		defer func() {
			_, _ = holder.ExecContext(context.Background(), "ROLLBACK")
			_ = holder.Close()
		}()
		if _, lockErr := holder.ExecContext(t.Context(), "BEGIN IMMEDIATE"); lockErr != nil {
			t.Errorf("taking the write lock on another connection: %v", lockErr)
			return errCaseFailed
		}

		tx := database.DB().WithContext(acme).Begin()
		if tx.Error != nil {
			t.Errorf("beginning the transaction: %v", tx.Error)
			return errCaseFailed
		}
		defer func() { _ = tx.Rollback() }()
		// The read is load-bearing: the case is a deferred transaction that has
		// already read when it writes.
		var seen int
		if err = tx.Raw("SELECT count(*) FROM jobs").Row().Scan(&seen); err != nil {
			t.Errorf("reading a table in the deferred transaction: %v", err)
			return errCaseFailed
		}
		started := time.Now()
		_, err = q.EnqueueTx(tx, jobs.Task{Type: jobType, IdempotencyKey: "locked"})
		took := time.Since(started)
		if err == nil {
			t.Errorf("enqueuing while another connection held the write lock succeeded, want SQLITE_BUSY")
			return errCaseFailed
		}
		if !strings.Contains(err.Error(), "SQLITE_BUSY") && !strings.Contains(err.Error(), "database is locked") {
			t.Errorf("the write failed with %v, want the SQLite lock refusal", err)
		}
		if took > coretest.DeclaredAgainst(t, 0, time.Second, 5*time.Second) {
			t.Errorf("the write took %v to meet the held lock, want it to fail at once", took)
		}
		if n := rowCount(t, reg); n != 0 {
			t.Errorf("the refused submit left %d rows, want none", n)
		}
		return nil
	})
}

// TestAClaimWaitsForTheOnlyConnectionAndProceedsAfterCommit checks that on a
// one-connection database the claim loop waits while the caller holds the
// connection, then claims the committed job.
func TestAClaimWaitsForTheOnlyConnectionAndProceedsAfterCommit(t *testing.T) {
	rec := &recorder{typ: jobType}
	h := quickHost(engines[0], t, rec)
	h.drive(t, func(_ context.Context, reg *core.Registry) error {
		q := enqueueTxOf(t, reg)
		database := databaseOf(t, reg)
		acme := tenantCtx(t, reg, "acme")
		pool, err := database.DB().DB()
		if err != nil {
			t.Errorf("taking the delivered pool: %v", err)
			return errCaseFailed
		}
		pool.SetMaxOpenConns(1)
		pool.SetMaxIdleConns(1)

		// The deadline is load-bearing: a regression that reads the clock or
		// writes through the handle would otherwise wait behind the only
		// connection until the package's own timeout.
		bounded, cancel := context.WithTimeout(acme, 30*time.Second)
		defer cancel()
		var id jobs.JobID
		err = db.Connection(bounded, database.DB(), time.Second, func(session *gorm.DB) error {
			// The connection is pinned here, so a wait counted from now on is
			// the claim loop's own.
			held := pool.Stats().WaitCount
			return session.Transaction(func(tx *gorm.DB) error {
				var enqueueErr error
				id, enqueueErr = q.EnqueueTx(tx, jobs.Task{Type: jobType, Payload: []byte("one-connection")})
				if enqueueErr != nil {
					return enqueueErr
				}
				if !eventually(func() bool { return pool.Stats().WaitCount > held }) {
					t.Errorf("the claim loop never waited for the connection the caller held")
				}
				if n := rec.called(); n != 0 {
					t.Errorf("the handler ran %d times while the caller held the only connection, want none", n)
				}
				return nil
			})
		})
		if err != nil {
			t.Errorf("enqueuing while holding the only connection: %v", err)
			return errCaseFailed
		}
		if !eventually(func() bool { return rec.callsOf(id) == 1 }) {
			t.Errorf("the job committed on a one-connection database was never claimed")
			return errCaseFailed
		}
		return nil
	})
}
