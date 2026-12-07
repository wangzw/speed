//go:build integration

package db

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/jobs"
	"github.com/vislake/speed/pkg/jobs/txqueue"
)

func postgresOf(t *testing.T) engine {
	t.Helper()
	for _, e := range engines {
		if e.name == "postgres" {
			return e
		}
	}
	t.Fatalf("the integration build registered no PostgreSQL engine")
	return engine{}
}

type txOutcome struct {
	id  jobs.JobID
	err error
	tx  *gorm.DB
}

// holdKey writes a job under key in a transaction left open, so the key is
// held until the caller commits or rolls back.
func holdKey(t *testing.T, q txqueue.Queue, handle *gorm.DB, key string) (*gorm.DB, jobs.JobID) {
	t.Helper()
	tx := handle.Begin()
	if tx.Error != nil {
		t.Fatalf("beginning the transaction that holds the key: %v", tx.Error)
	}
	t.Cleanup(func() { _ = tx.Rollback() })
	id, err := q.EnqueueTx(tx, jobs.Task{Type: jobType, IdempotencyKey: key},
		jobs.WithScheduledAt(time.Now().Add(time.Hour)))
	if err != nil {
		t.Fatalf("holding the key %q: %v", key, err)
	}
	return tx, id
}

// enqueueInAnotherTransaction submits under key in a transaction of its own and
// reports the outcome when it returns.
func enqueueInAnotherTransaction(q txqueue.Queue, handle *gorm.DB, key string) <-chan txOutcome {
	done := make(chan txOutcome, 1)
	go func() {
		tx := handle.Begin()
		if tx.Error != nil {
			done <- txOutcome{err: tx.Error}
			return
		}
		id, err := q.EnqueueTx(tx, jobs.Task{Type: jobType, IdempotencyKey: key},
			jobs.WithScheduledAt(time.Now().Add(time.Hour)))
		done <- txOutcome{id: id, err: err, tx: tx}
	}()
	return done
}

func assertWaiting(t *testing.T, done <-chan txOutcome) {
	t.Helper()
	select {
	case got := <-done:
		t.Fatalf("the second submission returned %s, %v while the key was held, want it waiting",
			got.id, got.err)
	case <-time.After(300 * time.Millisecond):
	}
}

func awaitOutcome(t *testing.T, done <-chan txOutcome) txOutcome {
	t.Helper()
	select {
	case got := <-done:
		return got
	case <-time.After(10 * time.Second):
		t.Fatalf("the second submission never returned once the key was free")
		return txOutcome{}
	}
}

// TestAKeyHeldByAnotherTransactionWaitsThenLetsThisCallWrite checks that on
// PostgreSQL a submission under a key another open transaction holds waits, and
// writes its own row once that transaction rolls back.
func TestAKeyHeldByAnotherTransactionWaitsThenLetsThisCallWrite(t *testing.T) {
	rec := &recorder{typ: jobType}
	postgresOf(t).on(t, host{jobs: quickJobs(), extra: []core.Module{consumer(rec)}}).drive(t,
		func(_ context.Context, reg *core.Registry) error {
			q := enqueueTxOf(t, reg)
			database := databaseOf(t, reg)
			acme := tenantCtx(t, reg, "acme")
			handle := database.DB().WithContext(acme)
			holder, heldID := holdKey(t, q, handle, "held")
			done := enqueueInAnotherTransaction(q, handle, "held")
			assertWaiting(t, done)
			if err := holder.Rollback().Error; err != nil {
				t.Errorf("rolling back the transaction that held the key: %v", err)
				return errCaseFailed
			}
			got := awaitOutcome(t, done)
			if got.err != nil {
				t.Errorf("the submission under the freed key failed: %v", got.err)
				return errCaseFailed
			}
			if got.id == heldID {
				t.Errorf("the submission returned the rolled-back job %s, want the row it wrote itself", got.id)
			}
			if err := got.tx.Commit().Error; err != nil {
				t.Errorf("committing the second submission: %v", err)
				return errCaseFailed
			}
			if n := rowCount(t, reg); n != 1 {
				t.Errorf("the table holds %d rows, want the one the second submission wrote", n)
			}
			if _, err := queueOf(t, reg).Get(acme, heldID); !errors.Is(err, jobs.ErrJobNotFound) {
				t.Errorf("reading the rolled-back job gave %v, want ErrJobNotFound", err)
			}
			if _, err := queueOf(t, reg).Get(acme, got.id); err != nil {
				t.Errorf("reading the job the second submission wrote: %v", err)
			}
			return nil
		})
}

// TestAKeyCommittedByAnotherTransactionIsReadBackAtReadCommitted checks that on
// PostgreSQL read committed the conflicting insert reads back the other job.
func TestAKeyCommittedByAnotherTransactionIsReadBackAtReadCommitted(t *testing.T) {
	rec := &recorder{typ: jobType}
	postgresOf(t).on(t, host{jobs: quickJobs(), extra: []core.Module{consumer(rec)}}).drive(t,
		func(_ context.Context, reg *core.Registry) error {
			q := enqueueTxOf(t, reg)
			database := databaseOf(t, reg)
			acme := tenantCtx(t, reg, "acme")
			handle := database.DB().WithContext(acme)
			holder, heldID := holdKey(t, q, handle, "held")
			done := enqueueInAnotherTransaction(q, handle, "held")
			assertWaiting(t, done)
			if err := holder.Commit().Error; err != nil {
				t.Errorf("committing the transaction that held the key: %v", err)
				return errCaseFailed
			}
			got := awaitOutcome(t, done)
			if got.err != nil {
				t.Errorf("the submission under the committed key failed: %v", got.err)
				return errCaseFailed
			}
			if got.id != heldID {
				t.Errorf("the submission returned %s, want the committed job %s", got.id, heldID)
			}
			if err := got.tx.Commit().Error; err != nil {
				t.Errorf("committing the second submission: %v", err)
				return errCaseFailed
			}
			if n := rowCount(t, reg); n != 1 {
				t.Errorf("the table holds %d rows, want the one committed job", n)
			}
			return nil
		})
}

// TestAKeyCommittedUnderRepeatableReadIsASerializationFailure checks that on
// PostgreSQL repeatable read the conflicting insert reports a serialization
// failure to the caller.
func TestAKeyCommittedUnderRepeatableReadIsASerializationFailure(t *testing.T) {
	rec := &recorder{typ: jobType}
	postgresOf(t).on(t, host{jobs: quickJobs(), extra: []core.Module{consumer(rec)}}).drive(t,
		func(_ context.Context, reg *core.Registry) error {
			q := enqueueTxOf(t, reg)
			database := databaseOf(t, reg)
			acme := tenantCtx(t, reg, "acme")
			handle := database.DB().WithContext(acme)
			holder, _ := holdKey(t, q, handle, "held")

			done := make(chan txOutcome, 1)
			go func() {
				tx := handle.Begin(&sql.TxOptions{Isolation: sql.LevelRepeatableRead})
				if tx.Error != nil {
					done <- txOutcome{err: tx.Error}
					return
				}
				id, err := q.EnqueueTx(tx, jobs.Task{Type: jobType, IdempotencyKey: "held"},
					jobs.WithScheduledAt(time.Now().Add(time.Hour)))
				done <- txOutcome{id: id, err: err, tx: tx}
			}()
			assertWaiting(t, done)
			if err := holder.Commit().Error; err != nil {
				t.Errorf("committing the transaction that held the key: %v", err)
				return errCaseFailed
			}
			got := awaitOutcome(t, done)
			defer func() { _ = got.tx.Rollback() }()
			var pgErr *pgconn.PgError
			if !errors.As(got.err, &pgErr) || pgErr.Code != "40001" {
				t.Errorf("the submission under the committed key gave %v, want the serialization failure "+
					"40001 to reach the caller", got.err)
			}
			if n := rowCount(t, reg); n != 1 {
				t.Errorf("the table holds %d rows, want the one committed job", n)
			}
			return nil
		})
}

// TestAWriteFailureWrapsTheDatabaseError checks that on PostgreSQL a refused
// write hands the caller an error that still carries the database's own.
func TestAWriteFailureWrapsTheDatabaseError(t *testing.T) {
	rec := &recorder{typ: jobType}
	postgresOf(t).on(t, host{jobs: quickJobs(), extra: []core.Module{consumer(rec)}}).drive(t,
		func(_ context.Context, reg *core.Registry) error {
			q := enqueueTxOf(t, reg)
			database := databaseOf(t, reg)
			acme := tenantCtx(t, reg, "acme")
			tx := database.DB().WithContext(acme).Begin()
			if tx.Error != nil {
				t.Errorf("beginning the transaction: %v", tx.Error)
				return errCaseFailed
			}
			defer func() { _ = tx.Rollback() }()
			if err := tx.Exec("SET TRANSACTION READ ONLY").Error; err != nil {
				t.Errorf("making the transaction read-only: %v", err)
				return errCaseFailed
			}
			_, err := q.EnqueueTx(tx, jobs.Task{Type: jobType},
				jobs.WithScheduledAt(time.Now().Add(time.Hour)))
			var pgErr *pgconn.PgError
			if !errors.As(err, &pgErr) || pgErr.Code != "25006" {
				t.Errorf("the write in a read-only transaction gave %v, want the database error 25006 "+
					"wrapped into the caller's error", err)
			}
			if n := rowCount(t, reg); n != 0 {
				t.Errorf("the refused write left %d rows, want none", n)
			}
			return nil
		})
}
