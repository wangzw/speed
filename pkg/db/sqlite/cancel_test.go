package sqlite_test

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"gorm.io/gorm"
	"modernc.org/libc"
	moderncsqlite "modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/db"
)

// probeCycle is one armed round of a cyclingProbe: the SQL function blocks its
// first call until releaseProbe runs.
type probeCycle struct {
	started     chan struct{}
	release     chan struct{}
	blockOnce   sync.Once
	releaseOnce sync.Once
}

func (c *probeCycle) releaseProbe() {
	c.releaseOnce.Do(func() { close(c.release) })
}

func (c *probeCycle) waitStarted(t *testing.T, ended <-chan error) {
	t.Helper()
	select {
	case <-c.started:
	case err := <-ended:
		t.Fatalf("the statement ended with %v before it reached the probe, want it running when the context ends", err)
	case <-time.After(coretest.Scale(10 * time.Second)):
		t.Fatal("the statement did not reach the probe within the bound")
	}
}

// cyclingProbe is a SQL scalar function that signals when a statement reaches
// it and keeps that statement running until the test releases the armed round.
// The name is registered process-wide on the driver before the handles using
// it open, and is unique to the case.
type cyclingProbe struct {
	mu      sync.Mutex
	current *probeCycle
	cycles  []*probeCycle
}

var (
	sqlProbeMu sync.Mutex
	sqlProbes  = map[string]*cyclingProbe{}
)

func newCyclingProbe(t *testing.T, name string) *cyclingProbe {
	t.Helper()
	p := &cyclingProbe{}
	sqlProbeMu.Lock()
	if _, registered := sqlProbes[name]; !registered {
		if err := moderncsqlite.RegisterScalarFunction(name, 1,
			func(_ *moderncsqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
				sqlProbeMu.Lock()
				probe := sqlProbes[name]
				sqlProbeMu.Unlock()
				return probe.call(args)
			}); err != nil {
			sqlProbeMu.Unlock()
			t.Fatalf("registering the SQL probe %s: %v", name, err)
		}
	}
	sqlProbes[name] = p
	sqlProbeMu.Unlock()
	t.Cleanup(p.releaseAll)
	return p
}

func (p *cyclingProbe) call(args []driver.Value) (driver.Value, error) {
	p.mu.Lock()
	cycle := p.current
	p.mu.Unlock()
	cycle.blockOnce.Do(func() {
		cycle.started <- struct{}{}
		<-cycle.release
	})
	return args[0], nil
}

func (p *cyclingProbe) arm() *probeCycle {
	cycle := &probeCycle{started: make(chan struct{}, 1), release: make(chan struct{})}
	p.mu.Lock()
	p.current = cycle
	p.cycles = append(p.cycles, cycle)
	p.mu.Unlock()
	return cycle
}

func (p *cyclingProbe) releaseAll() {
	p.mu.Lock()
	cycles := p.cycles
	p.mu.Unlock()
	for _, cycle := range cycles {
		cycle.releaseProbe()
	}
}

func unboundedInsertWith(probe string) string {
	return "WITH RECURSIVE gen(n) AS (SELECT 1 UNION ALL SELECT n + 1 FROM gen) " +
		"INSERT INTO t (id) SELECT n FROM gen WHERE " + probe + "(n) > 0"
}

func unboundedReadWith(probe string) string {
	return "WITH RECURSIVE gen(n) AS (SELECT 1 UNION ALL SELECT n + 1 FROM gen) " +
		"SELECT count(*) FROM gen WHERE " + probe + "(n) > 0"
}

func isAllowedInterruptionError(err error) bool {
	if err == nil {
		return true
	}
	return errors.Is(err, context.Canceled) ||
		errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, sql.ErrTxDone) ||
		errors.Is(err, sql.ErrConnDone) ||
		strings.Contains(err.Error(), "database is closed")
}

func requireEndedBySQLiteError(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		t.Fatal("the statement succeeded, want an error that the transaction was ended by SQLite")
	}
	if !errors.Is(err, context.Canceled) {
		t.Errorf("the statement gave %v, want an error wrapping context.Canceled", err)
	}
	if !strings.Contains(err.Error(), "ended by SQLite") {
		t.Errorf("the statement gave %v, want an error naming the transaction as ended by SQLite", err)
	}
}

// TestInterruptedWriteStopsLaterStatementsOnTheTransaction checks that a write
// interrupted inside a transaction leaves its later statements, Commit and its
// marker row refused, with another connection seeing none of its rows.
func TestInterruptedWriteStopsLaterStatementsOnTheTransaction(t *testing.T) {
	probe := newCyclingProbe(t, "speed_302_cancel_repro_write")
	file := filepath.Join(t.TempDir(), "interrupted-write.db")
	handle, pool := openSingleConnection(t, file)
	if err := handle.Exec("CREATE TABLE t (id INTEGER PRIMARY KEY)").Error; err != nil {
		t.Fatalf("creating the table: %v", err)
	}
	tx, err := pool.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatalf("beginning the transaction: %v", err)
	}

	cycle := probe.arm()
	writeCtx, cancelWrite := context.WithCancel(context.Background())
	defer cancelWrite()
	writeErr := make(chan error, 1)
	go func() {
		_, err := tx.ExecContext(writeCtx, unboundedInsertWith("speed_302_cancel_repro_write"))
		writeErr <- err
	}()
	cycle.waitStarted(t, writeErr)
	cancelWrite()
	cycle.releaseProbe()
	if err := <-writeErr; !errors.Is(err, context.Canceled) {
		t.Fatalf("the interrupted write gave %v, want an error wrapping context.Canceled", err)
	}

	prepareStmt, prepareErr := tx.PrepareContext(context.Background(), "INSERT INTO t (id) VALUES (97)")
	if prepareStmt != nil {
		defer func() {
			if closeErr := prepareStmt.Close(); closeErr != nil {
				t.Errorf("closing the prepared statement failed: %v", closeErr)
			}
		}()
	}
	requireEndedBySQLiteError(t, prepareErr)

	markerErr := func() error {
		_, err := tx.ExecContext(context.Background(), "INSERT INTO t (id) VALUES (99)")
		return err
	}()
	requireEndedBySQLiteError(t, markerErr)

	commitErr := tx.Commit()
	requireEndedBySQLiteError(t, commitErr)

	observer := open(t, file)
	var markers int64
	if err := observer.Raw("SELECT count(*) FROM t WHERE id = 99").Scan(&markers).Error; err != nil {
		t.Fatalf("reading the marker rows through another connection: %v", err)
	}
	if markers != 0 {
		t.Errorf("another connection sees %d marker rows after the interrupted transaction, want none", markers)
	}
	var rows int64
	if err := observer.Raw("SELECT count(*) FROM t").Scan(&rows).Error; err != nil {
		t.Fatalf("counting the rows through another connection: %v", err)
	}
	if rows != 0 {
		t.Errorf("another connection sees %d rows after the interrupted write, want none", rows)
	}

	if _, err := pool.ExecContext(context.Background(), "INSERT INTO t (id) VALUES (98)"); err != nil {
		t.Errorf("the connection did not serve a later statement after the transaction ended: %v", err)
	}
	var later int64
	if err := observer.Raw("SELECT count(*) FROM t WHERE id = 98").Scan(&later).Error; err != nil {
		t.Fatalf("reading the later row through another connection: %v", err)
	}
	if later != 1 {
		t.Errorf("another connection sees %d rows written after the transaction ended, want 1", later)
	}
}

// TestTransactionSQLiteEndedOnAConflictStopsLaterStatements checks that
// SQLite ending a transaction on a conflict, not only an interruption, refuses
// later statements with the conflict wrapped and lets Rollback clear it.
func TestTransactionSQLiteEndedOnAConflictStopsLaterStatements(t *testing.T) {
	handle, pool := openSingleConnection(t, ":memory:")
	if err := handle.Exec("CREATE TABLE t (id INTEGER PRIMARY KEY)").Error; err != nil {
		t.Fatalf("creating the table: %v", err)
	}
	ctx := context.Background()
	tx, beginErr := pool.BeginTx(ctx, nil)
	if beginErr != nil {
		t.Fatalf("beginning the transaction: %v", beginErr)
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO t (id) VALUES (1)"); err != nil {
		t.Fatalf("writing the first row: %v", err)
	}
	_, conflictErr := tx.ExecContext(ctx, "INSERT OR ROLLBACK INTO t (id) VALUES (1)")
	if conflictErr == nil {
		t.Fatal("the conflicting insert succeeded, want SQLite's refusal")
	}
	var refusal *moderncsqlite.Error
	if !errors.As(conflictErr, &refusal) || refusal.Code()&0xff != sqlite3.SQLITE_CONSTRAINT {
		t.Fatalf("the conflicting insert gave %v, want SQLite's constraint refusal", conflictErr)
	}
	_, markerErr := tx.ExecContext(ctx, "INSERT INTO t (id) VALUES (99)")
	if markerErr == nil {
		t.Fatal("the marker insert ran after SQLite ended the transaction on its own, want it refused")
	}
	if !errors.Is(markerErr, conflictErr) {
		t.Errorf("the marker insert gave %v, want an error wrapping the conflicting statement's %v", markerErr, conflictErr)
	}
	var markerRefusal *moderncsqlite.Error
	if !errors.As(markerErr, &markerRefusal) || markerRefusal.Code()&0xff != sqlite3.SQLITE_CONSTRAINT {
		t.Errorf("the marker insert gave %v, want it to carry the constraint refusal", markerErr)
	}
	if err := tx.Rollback(); err != nil {
		t.Errorf("Rollback after SQLite ended the transaction gave %v, want nil", err)
	}
	if _, err := pool.ExecContext(ctx, "INSERT INTO t (id) VALUES (2)"); err != nil {
		t.Errorf("writing after the rollback gave %v, want the connection writing", err)
	}
	var count int64
	if err := pool.QueryRowContext(ctx, "SELECT count(*) FROM t").Scan(&count); err != nil {
		t.Fatalf("counting the rows after the rollback: %v", err)
	}
	if count != 1 {
		t.Errorf("the table holds %d rows after the rollback, want one", count)
	}
}

// TestReadOnlyTransactionSQLiteEndedRestoresQueryOnlyOnRollback checks that a
// read-only transaction SQLite ended, by an interrupted write or a raw
// ROLLBACK, rolls back with nil and turns query_only back off.
func TestReadOnlyTransactionSQLiteEndedRestoresQueryOnlyOnRollback(t *testing.T) {
	for _, ending := range []string{"interrupted write", "raw rollback"} {
		t.Run(ending, func(t *testing.T) {
			name := "speed_302_cancel_readonly_" + strings.ReplaceAll(ending, " ", "_")
			probe := newCyclingProbe(t, name)
			file := filepath.Join(t.TempDir(), "read-only-ended.db")
			handle, pool := openSingleConnection(t, file)
			if err := handle.Exec("CREATE TABLE t (id INTEGER PRIMARY KEY)").Error; err != nil {
				t.Fatalf("creating the table: %v", err)
			}
			ctx := context.Background()
			tx, err := pool.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
			if err != nil {
				t.Fatalf("beginning the read-only transaction: %v", err)
			}
			if ending == "interrupted write" {
				if _, err := tx.ExecContext(ctx, "PRAGMA query_only = OFF"); err != nil {
					t.Fatalf("turning query_only off inside the read-only transaction: %v", err)
				}
				cycle := probe.arm()
				writeCtx, cancelWrite := context.WithCancel(context.Background())
				defer cancelWrite()
				writeErr := make(chan error, 1)
				go func() {
					_, err := tx.ExecContext(writeCtx, unboundedInsertWith(name))
					writeErr <- err
				}()
				cycle.waitStarted(t, writeErr)
				cancelWrite()
				cycle.releaseProbe()
				if err := <-writeErr; !errors.Is(err, context.Canceled) {
					t.Fatalf("the interrupted write gave %v, want an error wrapping context.Canceled", err)
				}
			} else {
				if _, err := tx.ExecContext(ctx, "ROLLBACK"); err != nil {
					t.Fatalf("rolling the transaction back by statement: %v", err)
				}
			}
			if err := tx.Rollback(); err != nil {
				t.Errorf("Rollback after SQLite ended the read-only transaction gave %v, want nil", err)
			}
			var queryOnly int64
			if err := pool.QueryRowContext(ctx, "PRAGMA query_only").Scan(&queryOnly); err != nil {
				t.Fatalf("reading query_only after the rollback: %v", err)
			}
			if queryOnly != 0 {
				t.Errorf("query_only reads %d after the read-only transaction ended, want 0", queryOnly)
			}
			if _, err := pool.ExecContext(ctx, "INSERT INTO t (id) VALUES (1)"); err != nil {
				t.Errorf("writing after the read-only transaction ended gave %v, want the connection writing", err)
			}
		})
	}
}

// TestEndedReadOnlyTransactionRestoresQueryOnlyOnCommit checks that Commit on
// a read-only transaction SQLite ended refuses without reaching SQLite and
// turns query_only back off so the connection writes again.
func TestEndedReadOnlyTransactionRestoresQueryOnlyOnCommit(t *testing.T) {
	handle, pool := openSingleConnection(t, ":memory:")
	if err := handle.Exec("CREATE TABLE t (id INTEGER PRIMARY KEY)").Error; err != nil {
		t.Fatalf("creating the table: %v", err)
	}
	ctx := context.Background()
	tx, err := pool.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatalf("beginning the read-only transaction: %v", err)
	}
	if _, err := tx.ExecContext(ctx, "ROLLBACK"); err != nil {
		t.Fatalf("rolling the transaction back by statement: %v", err)
	}
	if commitErr := tx.Commit(); commitErr == nil || !strings.Contains(commitErr.Error(), "ended by SQLite") {
		t.Errorf("Commit after SQLite ended the read-only transaction gave %v, want an error naming the transaction as ended by SQLite", commitErr)
	}
	var queryOnly int64
	if err := pool.QueryRowContext(ctx, "PRAGMA query_only").Scan(&queryOnly); err != nil {
		t.Fatalf("reading query_only after Commit: %v", err)
	}
	if queryOnly != 0 {
		t.Errorf("query_only reads %d after Commit of the ended read-only transaction, want 0", queryOnly)
	}
	if _, err := pool.ExecContext(ctx, "INSERT INTO t (id) VALUES (1)"); err != nil {
		t.Errorf("writing after Commit of the ended read-only transaction gave %v, want the connection writing", err)
	}
}

// TestCanceledTransactionContextRollsBackAndLeavesTheConnectionUsable checks
// that a transaction whose own context ends rolls back and leaves an in-memory
// handle usable with its first write absent.
func TestCanceledTransactionContextRollsBackAndLeavesTheConnectionUsable(t *testing.T) {
	handle, pool := openSingleConnection(t, ":memory:")
	if err := handle.Exec("CREATE TABLE t (id INTEGER PRIMARY KEY)").Error; err != nil {
		t.Fatalf("creating the table: %v", err)
	}
	txCtx, cancel := context.WithCancel(context.Background())
	tx, beginErr := pool.BeginTx(txCtx, nil)
	if beginErr != nil {
		cancel()
		t.Fatalf("beginning the transaction: %v", beginErr)
	}
	if _, err := tx.ExecContext(context.Background(), "INSERT INTO t (id) VALUES (1)"); err != nil {
		cancel()
		t.Fatalf("writing inside the transaction: %v", err)
	}
	cancel()

	if _, err := tx.ExecContext(txCtx, "INSERT INTO t (id) VALUES (2)"); err == nil ||
		(!errors.Is(err, context.Canceled) && !errors.Is(err, sql.ErrTxDone)) {
		t.Errorf("ExecContext on the transaction after its context ended gave %v, want the context's error or sql.ErrTxDone", err)
	}

	// The pool holds one connection, so this reading waits for database/sql's
	// rollback to return it and proves the first transaction's write is absent.
	var count int64
	if err := pool.QueryRowContext(context.Background(), "SELECT count(*) FROM t").Scan(&count); err != nil {
		t.Fatalf("reading the table after the transaction's context ended: %v", err)
	}
	if count != 0 {
		t.Errorf("the table holds %d rows after the transaction's context ended, want the first write absent", count)
	}
	if _, err := tx.ExecContext(context.Background(), "INSERT INTO t (id) VALUES (3)"); !errors.Is(err, sql.ErrTxDone) &&
		!errors.Is(err, context.Canceled) {
		t.Errorf("ExecContext on the ended transaction gave %v, want sql.ErrTxDone or the context's error", err)
	}
	if err := tx.Commit(); !errors.Is(err, sql.ErrTxDone) && !errors.Is(err, context.Canceled) {
		t.Errorf("Commit on the ended transaction gave %v, want sql.ErrTxDone or the context's error", err)
	}

	next, err := pool.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatalf("beginning a new transaction on the in-memory handle: %v", err)
	}
	if _, err := next.ExecContext(context.Background(), "INSERT INTO t (id) VALUES (4)"); err != nil {
		t.Fatalf("writing in the new transaction: %v", err)
	}
	if err := next.Commit(); err != nil {
		t.Fatalf("committing the new transaction: %v", err)
	}
	if err := pool.QueryRowContext(context.Background(), "SELECT count(*) FROM t").Scan(&count); err != nil {
		t.Fatalf("reading the table after the new transaction committed: %v", err)
	}
	if count != 1 {
		t.Errorf("the table holds %d rows after the new transaction committed, want 1", count)
	}
}

// manualContext is a context whose Done channel the test closes with a chosen
// error, so a statement sees the context end while it runs.
type manualContext struct {
	context.Context
	done chan struct{}
	err  error
}

func newManualContext() *manualContext {
	return &manualContext{Context: context.Background(), done: make(chan struct{})}
}

func (c *manualContext) Done() <-chan struct{} { return c.done }

func (c *manualContext) Err() error {
	select {
	case <-c.done:
		return c.err
	default:
		return nil
	}
}

func (c *manualContext) end(err error) {
	c.err = err
	close(c.done)
}

// TestInterruptedStatementOutsideATransactionLetsTheHandleContinue checks that
// an interrupted read or write outside a transaction fails with the context's
// error and leaves the in-memory handle serving the next statement.
func TestInterruptedStatementOutsideATransactionLetsTheHandleContinue(t *testing.T) {
	for _, endedWith := range []error{context.Canceled, context.DeadlineExceeded} {
		for _, kind := range []string{"write", "read"} {
			t.Run(endedWith.Error()+"/"+kind, func(t *testing.T) {
				name := "speed_302_cancel_outside_" + kind + "_" + strings.ReplaceAll(endedWith.Error(), " ", "_")
				probe := newCyclingProbe(t, name)
				handle, pool := openSingleConnection(t, ":memory:")
				if err := handle.Exec("CREATE TABLE t (id INTEGER PRIMARY KEY)").Error; err != nil {
					t.Fatalf("creating the table: %v", err)
				}
				if kind == "read" {
					if _, err := pool.ExecContext(context.Background(), "INSERT INTO t (id) VALUES (1)"); err != nil {
						t.Fatalf("seeding the table: %v", err)
					}
				}
				cycle := probe.arm()
				ctx := newManualContext()
				statementErr := make(chan error, 1)
				if kind == "write" {
					go func() {
						_, err := pool.ExecContext(ctx, unboundedInsertWith(name))
						statementErr <- err
					}()
				} else {
					go func() {
						var rows int64
						statementErr <- pool.QueryRowContext(ctx, unboundedReadWith(name)).Scan(&rows)
					}()
				}
				cycle.waitStarted(t, statementErr)
				ctx.end(endedWith)
				cycle.releaseProbe()
				if err := <-statementErr; !errors.Is(err, endedWith) {
					t.Fatalf("the interrupted %s gave %v, want an error wrapping %v", kind, err, endedWith)
				}
				var count int64
				if err := pool.QueryRowContext(context.Background(), "SELECT count(*) FROM t").Scan(&count); err != nil {
					t.Fatalf("reading the table after the interrupted %s: %v", kind, err)
				}
				if kind == "write" && count != 0 {
					t.Errorf("the table holds %d rows after the interrupted write, want none", count)
				}
				if kind == "read" && count != 1 {
					t.Errorf("the table holds %d rows after the interrupted read, want the seeded 1", count)
				}
				want := count + 1
				if _, err := pool.ExecContext(context.Background(), "INSERT INTO t (id) VALUES (?)", want); err != nil {
					t.Errorf("the next statement on the handle gave %v, want it served", err)
				}
				if err := pool.QueryRowContext(context.Background(), "SELECT count(*) FROM t").Scan(&count); err != nil {
					t.Fatalf("reading the table after the next statement: %v", err)
				}
				if count != want {
					t.Errorf("the table holds %d rows after the next statement, want %d", count, want)
				}
			})
		}
	}
}

// TestInterruptedReadInsideATransactionKeepsTheTransactionOpen checks that an
// interrupted read leaves an explicit transaction open so later statements and
// Commit succeed.
func TestInterruptedReadInsideATransactionKeepsTheTransactionOpen(t *testing.T) {
	const probeName = "speed_302_cancel_tx_read"
	probe := newCyclingProbe(t, probeName)
	file := filepath.Join(t.TempDir(), "interrupted-read.db")
	handle, pool := openSingleConnection(t, file)
	if err := handle.Exec("CREATE TABLE t (id INTEGER PRIMARY KEY)").Error; err != nil {
		t.Fatalf("creating the table: %v", err)
	}
	tx, err := pool.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatalf("beginning the transaction: %v", err)
	}
	cycle := probe.arm()
	readCtx, cancelRead := context.WithCancel(context.Background())
	defer cancelRead()
	readErr := make(chan error, 1)
	go func() {
		var rows int64
		readErr <- tx.QueryRowContext(readCtx, unboundedReadWith(probeName)).Scan(&rows)
	}()
	cycle.waitStarted(t, readErr)
	cancelRead()
	cycle.releaseProbe()
	if err := <-readErr; !errors.Is(err, context.Canceled) {
		t.Fatalf("the interrupted read gave %v, want an error wrapping context.Canceled", err)
	}
	if _, err := tx.ExecContext(context.Background(), "INSERT INTO t (id) VALUES (1)"); err != nil {
		t.Errorf("a later statement on the transaction gave %v, want it served", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("committing after the interrupted read gave %v, want it to commit", err)
	}
	observer := open(t, file)
	var count int64
	if err := observer.Raw("SELECT count(*) FROM t WHERE id = 1").Scan(&count).Error; err != nil {
		t.Fatalf("reading the committed row: %v", err)
	}
	if count != 1 {
		t.Errorf("another connection sees %d rows committed after the interrupted read, want 1", count)
	}
}

// TestInterruptedStatementsRaceCloseRollbackAndConnectionRelease interrupts
// statements while the pool closes, a transaction rolls back or its context
// ends, or db.Connection releases the connection.
func TestInterruptedStatementsRaceCloseRollbackAndConnectionRelease(t *testing.T) {
	const iterations = 4

	checkAllowed := func(t *testing.T, what string, err error) {
		t.Helper()
		if !isAllowedInterruptionError(err) {
			t.Errorf("%s gave %v, want nil, the context's error, sql.ErrTxDone, sql.ErrConnDone or the closed-pool error", what, err)
		}
	}
	checkStatement := func(t *testing.T, what string, err error) {
		t.Helper()
		if err == nil {
			t.Errorf("%s succeeded, want an error wrapping the context's error", what)
			return
		}
		checkAllowed(t, what, err)
	}

	t.Run("rollback", func(t *testing.T) {
		const probeName = "speed_302_cancel_race_rollback"
		probe := newCyclingProbe(t, probeName)
		file := filepath.Join(t.TempDir(), "race-rollback.db")
		handle, pool := openSingleConnection(t, file)
		if err := handle.Exec("CREATE TABLE t (id INTEGER PRIMARY KEY)").Error; err != nil {
			t.Fatalf("creating the table: %v", err)
		}
		for i := 0; i < iterations; i++ {
			txCtx, cancelTx := context.WithCancel(context.Background())
			tx, err := pool.BeginTx(txCtx, nil)
			if err != nil {
				cancelTx()
				t.Fatalf("iteration %d: beginning the transaction: %v", i, err)
			}
			cycle := probe.arm()
			writeCtx, cancelWrite := context.WithCancel(context.Background())
			writeErr := make(chan error, 1)
			go func() {
				_, err := tx.ExecContext(writeCtx, unboundedInsertWith(probeName))
				writeErr <- err
			}()
			cycle.waitStarted(t, writeErr)
			rollbackErr := make(chan error, 1)
			start := make(chan struct{})
			go func() {
				<-start
				cancelWrite()
				cycle.releaseProbe()
			}()
			go func() {
				<-start
				cancelTx()
				rollbackErr <- tx.Rollback()
			}()
			close(start)
			checkStatement(t, "the interrupted write", <-writeErr)
			checkAllowed(t, "the concurrent Rollback", <-rollbackErr)
			cancelWrite()
			cancelTx()
		}
	})

	t.Run("transaction context ends", func(t *testing.T) {
		const probeName = "speed_302_cancel_race_txctx"
		probe := newCyclingProbe(t, probeName)
		file := filepath.Join(t.TempDir(), "race-txctx.db")
		handle, pool := openSingleConnection(t, file)
		if err := handle.Exec("CREATE TABLE t (id INTEGER PRIMARY KEY)").Error; err != nil {
			t.Fatalf("creating the table: %v", err)
		}
		for i := 0; i < iterations; i++ {
			txCtx, cancelTx := context.WithCancel(context.Background())
			tx, err := pool.BeginTx(txCtx, nil)
			if err != nil {
				cancelTx()
				t.Fatalf("iteration %d: beginning the transaction: %v", i, err)
			}
			cycle := probe.arm()
			writeCtx, cancelWrite := context.WithCancel(context.Background())
			writeErr := make(chan error, 1)
			go func() {
				_, err := tx.ExecContext(writeCtx, unboundedInsertWith(probeName))
				writeErr <- err
			}()
			cycle.waitStarted(t, writeErr)
			start := make(chan struct{})
			go func() {
				<-start
				cancelWrite()
				cycle.releaseProbe()
			}()
			go func() {
				<-start
				cancelTx()
			}()
			close(start)
			checkStatement(t, "the interrupted write", <-writeErr)
			// The pool holds one connection, so this reading waits for
			// database/sql's rollback goroutine to return the connection.
			var count int64
			if err := pool.QueryRowContext(context.Background(), "SELECT count(*) FROM t").Scan(&count); err != nil {
				checkAllowed(t, "the reading after the rollback", err)
			} else if count != 0 {
				t.Errorf("iteration %d: the table holds %d rows after the rollback, want none", i, count)
			}
			checkAllowed(t, "Rollback after the context ended", tx.Rollback())
			cancelWrite()
			cancelTx()
		}
	})

	t.Run("pool close", func(t *testing.T) {
		const probeName = "speed_302_cancel_race_close"
		probe := newCyclingProbe(t, probeName)
		dir := t.TempDir()
		for i := 0; i < iterations; i++ {
			handle, pool := openSingleConnection(t, filepath.Join(dir, fmt.Sprintf("race-close-%d.db", i)))
			if err := handle.Exec("CREATE TABLE t (id INTEGER PRIMARY KEY)").Error; err != nil {
				t.Fatalf("iteration %d: creating the table: %v", i, err)
			}
			cycle := probe.arm()
			writeCtx, cancelWrite := context.WithCancel(context.Background())
			writeErr := make(chan error, 1)
			go func() {
				_, err := pool.ExecContext(writeCtx, unboundedInsertWith(probeName))
				writeErr <- err
			}()
			cycle.waitStarted(t, writeErr)
			closeErr := make(chan error, 1)
			start := make(chan struct{})
			go func() {
				<-start
				cancelWrite()
				cycle.releaseProbe()
			}()
			go func() {
				<-start
				closeErr <- pool.Close()
			}()
			close(start)
			checkStatement(t, "the interrupted write", <-writeErr)
			checkAllowed(t, "the concurrent pool Close", <-closeErr)
			cancelWrite()
		}
	})

	t.Run("Connection release", func(t *testing.T) {
		const probeName = "speed_302_cancel_race_connection"
		probe := newCyclingProbe(t, probeName)
		file := filepath.Join(t.TempDir(), "race-connection.db")
		handle, _ := openSingleConnection(t, file)
		if err := handle.Exec("CREATE TABLE t (id INTEGER PRIMARY KEY)").Error; err != nil {
			t.Fatalf("creating the table: %v", err)
		}
		for i := 0; i < iterations; i++ {
			cycle := probe.arm()
			queryErr := make(chan error, 1)
			connectionErr := make(chan error, 1)
			proceed := make(chan struct{})
			go func() {
				connectionErr <- db.Connection(context.Background(), handle, coretest.Scale(5*time.Second),
					func(session *gorm.DB) error {
						go func() {
							var rows int64
							queryErr <- session.WithContext(context.Background()).Raw(unboundedReadWith(probeName)).Scan(&rows).Error
						}()
						<-proceed
						return nil
					})
			}()
			cycle.waitStarted(t, queryErr)
			start := make(chan struct{})
			go func() {
				<-start
				close(proceed)
			}()
			go func() {
				<-start
				cycle.releaseProbe()
			}()
			close(start)
			checkStatement(t, "the query inside Connection", <-queryErr)
			checkAllowed(t, "Connection", <-connectionErr)
		}
	})
}

type endedTransactionRow struct {
	ID int64 `gorm:"column:id;primaryKey;autoIncrement"`
}

func (endedTransactionRow) TableName() string { return "t" }

func seedConflictTransaction(t *testing.T, tx *sql.Tx) {
	t.Helper()
	ctx := context.Background()
	if _, err := tx.ExecContext(ctx, "INSERT OR ROLLBACK INTO t (id) VALUES (1)"); err == nil {
		t.Fatal("the conflicting insert succeeded, want SQLite's refusal")
	}
}

func requireEndedTransactionRefusal(t *testing.T, what string, err error) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), "ended by SQLite") {
		t.Errorf("%s gave %v, want an error naming the transaction as ended by SQLite", what, err)
	}
}

func countRowsFromAnotherConnection(t *testing.T, file string, id int64) int64 {
	t.Helper()
	observer := open(t, file)
	var count int64
	if err := observer.Raw("SELECT count(*) FROM t WHERE id = ?", id).Scan(&count).Error; err != nil {
		t.Fatalf("counting row %d from another connection: %v", id, err)
	}
	return count
}

// TestEndedTransactionRefusesWritesOnEveryStatementPath checks that a
// transaction SQLite ended refuses a write through a prepared statement's
// Exec and Query, a transaction query and GORM Create, leaving no row for
// another connection to see.
func TestEndedTransactionRefusesWritesOnEveryStatementPath(t *testing.T) {
	ctx := context.Background()
	prepareFixture := func(t *testing.T, name string) (*gorm.DB, *sql.DB, string) {
		t.Helper()
		file := filepath.Join(t.TempDir(), name+".db")
		handle, pool := openSingleConnection(t, file)
		if err := handle.Exec("CREATE TABLE t (id INTEGER PRIMARY KEY)").Error; err != nil {
			t.Fatalf("creating the table: %v", err)
		}
		if err := handle.Exec("INSERT INTO t (id) VALUES (1)").Error; err != nil {
			t.Fatalf("seeding the conflicting row: %v", err)
		}
		return handle, pool, file
	}

	t.Run("prepared statement executed", func(t *testing.T) {
		_, pool, file := prepareFixture(t, "prepared-exec")
		tx, err := pool.BeginTx(ctx, nil)
		if err != nil {
			t.Fatalf("beginning the transaction: %v", err)
		}
		stmt, err := tx.PrepareContext(ctx, "INSERT INTO t (id) VALUES (?)")
		if err != nil {
			t.Fatalf("preparing the write: %v", err)
		}
		defer func() { _ = stmt.Close() }()
		seedConflictTransaction(t, tx)
		_, writeErr := stmt.ExecContext(ctx, 99)
		requireEndedTransactionRefusal(t, "the prepared Exec", writeErr)
		_ = tx.Rollback()
		if count := countRowsFromAnotherConnection(t, file, 99); count != 0 {
			t.Errorf("another connection sees %d rows of the prepared Exec write, want none", count)
		}
	})

	t.Run("prepared statement queried", func(t *testing.T) {
		_, pool, file := prepareFixture(t, "prepared-query")
		tx, err := pool.BeginTx(ctx, nil)
		if err != nil {
			t.Fatalf("beginning the transaction: %v", err)
		}
		stmt, err := tx.PrepareContext(ctx, "INSERT INTO t (id) VALUES (?) RETURNING id")
		if err != nil {
			t.Fatalf("preparing the write: %v", err)
		}
		defer func() { _ = stmt.Close() }()
		seedConflictTransaction(t, tx)
		writeErr := func() error {
			rows, queryErr := stmt.QueryContext(ctx, 99)
			if queryErr != nil {
				return queryErr
			}
			defer func() {
				if closeErr := rows.Close(); closeErr != nil {
					t.Errorf("closing the prepared Query's rows: %v", closeErr)
				}
			}()
			for rows.Next() {
			}
			if err := rows.Err(); err != nil {
				t.Errorf("reading the prepared Query's rows: %v", err)
			}
			return nil
		}()
		requireEndedTransactionRefusal(t, "the prepared Query", writeErr)
		_ = tx.Rollback()
		if count := countRowsFromAnotherConnection(t, file, 99); count != 0 {
			t.Errorf("another connection sees %d rows of the prepared Query write, want none", count)
		}
	})

	t.Run("transaction query", func(t *testing.T) {
		_, pool, file := prepareFixture(t, "transaction-query")
		tx, err := pool.BeginTx(ctx, nil)
		if err != nil {
			t.Fatalf("beginning the transaction: %v", err)
		}
		seedConflictTransaction(t, tx)
		writeErr := func() error {
			rows, queryErr := tx.QueryContext(ctx, "INSERT INTO t (id) VALUES (99) RETURNING id")
			if queryErr != nil {
				return queryErr
			}
			defer func() {
				if closeErr := rows.Close(); closeErr != nil {
					t.Errorf("closing the transaction Query's rows: %v", closeErr)
				}
			}()
			for rows.Next() {
			}
			if err := rows.Err(); err != nil {
				t.Errorf("reading the transaction Query's rows: %v", err)
			}
			return nil
		}()
		requireEndedTransactionRefusal(t, "the transaction Query", writeErr)
		_ = tx.Rollback()
		if count := countRowsFromAnotherConnection(t, file, 99); count != 0 {
			t.Errorf("another connection sees %d rows of the transaction Query write, want none", count)
		}
	})

	t.Run("gorm create", func(t *testing.T) {
		handle, _, file := prepareFixture(t, "gorm-create")
		tx := handle.Begin()
		if tx.Error != nil {
			t.Fatalf("beginning the GORM transaction: %v", tx.Error)
		}
		conflict := tx.Exec("INSERT OR ROLLBACK INTO t (id) VALUES (1)")
		if conflict.Error == nil {
			t.Fatal("the conflicting insert succeeded, want SQLite's refusal")
		}
		createErr := tx.Create(&endedTransactionRow{ID: 99}).Error
		requireEndedTransactionRefusal(t, "GORM Create", createErr)
		_ = tx.Rollback()
		if count := countRowsFromAnotherConnection(t, file, 99); count != 0 {
			t.Errorf("another connection sees %d rows of the GORM Create write, want none", count)
		}
	})
}

// sqliteHandleOf reaches the SQLite database handle behind a pooled driver
// connection, so a case can interrupt a statement from outside the driver.
func sqliteHandleOf(t *testing.T, driverConn any) uintptr {
	t.Helper()
	v := reflect.ValueOf(driverConn)
	for i := 0; i < 20; i++ {
		switch v.Kind() {
		case reflect.Interface, reflect.Pointer:
			v = v.Elem()
			continue
		case reflect.Struct:
			if f := v.FieldByName("db"); f.IsValid() && f.Kind() == reflect.Uintptr {
				return uintptr(f.Uint())
			}
			if f := v.FieldByName("Conn"); f.IsValid() {
				v = f
				continue
			}
		}
		break
	}
	t.Fatalf("no SQLite handle reached, stopped at %v", v.Type())
	return 0
}

// TestRollbackDuringRowsNextStopsLaterStatementsOnTheTransaction checks that
// SQLite ending an explicit transaction while a result set is being read
// refuses the next statement and Commit instead of letting the next statement
// autocommit.
func TestRollbackDuringRowsNextStopsLaterStatementsOnTheTransaction(t *testing.T) {
	file := filepath.Join(t.TempDir(), "rollback-during-next.db")
	handle, pool := openSingleConnection(t, file)
	if err := handle.Exec("CREATE TABLE t (id INTEGER PRIMARY KEY)").Error; err != nil {
		t.Fatalf("creating the table: %v", err)
	}
	ctx := context.Background()
	conn, connErr := pool.Conn(ctx)
	if connErr != nil {
		t.Fatalf("taking the connection: %v", connErr)
	}
	t.Cleanup(func() { _ = conn.Close() })
	var db uintptr
	if err := conn.Raw(func(driverConn any) error {
		db = sqliteHandleOf(t, driverConn)
		return nil
	}); err != nil {
		t.Fatalf("reaching the SQLite handle: %v", err)
	}
	tx, beginErr := conn.BeginTx(ctx, nil)
	if beginErr != nil {
		t.Fatalf("beginning the transaction: %v", beginErr)
	}
	t.Cleanup(func() { _ = tx.Rollback() })
	if _, err := tx.ExecContext(ctx, "INSERT INTO t (id) VALUES (1)"); err != nil {
		t.Fatalf("writing the first row: %v", err)
	}
	rows, queryErr := tx.QueryContext(ctx,
		"WITH RECURSIVE c(x) AS (SELECT 10 UNION ALL SELECT x+1 FROM c LIMIT 50) "+
			"INSERT INTO t (id) SELECT x FROM c RETURNING id")
	if queryErr != nil {
		t.Fatalf("starting the insert with returning: %v", queryErr)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		t.Fatalf("reading the first returned row: %v", rows.Err())
	}
	tls := libc.NewTLS()
	defer tls.Close()
	sqlite3.Xsqlite3_interrupt(tls, db)
	for rows.Next() {
	}
	rowsErr := rows.Err()
	if rowsErr == nil {
		t.Fatal("the result set ended without SQLite's interruption error")
	}
	_ = rows.Close()

	_, markerErr := tx.ExecContext(ctx, "INSERT INTO t (id) VALUES (99)")
	if markerErr == nil || !strings.Contains(markerErr.Error(), "ended by SQLite") {
		t.Fatalf("the marker insert gave %v, want an error naming the transaction as ended by SQLite", markerErr)
	}
	if !errors.Is(markerErr, rowsErr) {
		t.Errorf("the marker insert gave %v, want an error wrapping the result set's %v", markerErr, rowsErr)
	}
	commitErr := tx.Commit()
	if commitErr == nil || !strings.Contains(commitErr.Error(), "ended by SQLite") {
		t.Errorf("Commit gave %v, want an error naming the transaction as ended by SQLite", commitErr)
	}
	if !errors.Is(commitErr, rowsErr) {
		t.Errorf("Commit gave %v, want an error wrapping the result set's %v", commitErr, rowsErr)
	}

	observer := open(t, file)
	var marker, first int64
	if err := observer.Raw("SELECT count(*) FROM t WHERE id = 99").Scan(&marker).Error; err != nil {
		t.Fatalf("counting the marker row from another connection: %v", err)
	}
	if err := observer.Raw("SELECT count(*) FROM t WHERE id = 1").Scan(&first).Error; err != nil {
		t.Fatalf("counting the first row from another connection: %v", err)
	}
	if marker != 0 || first != 0 {
		t.Errorf("another connection sees marker=%d first=%d after SQLite rolled back during rows.Next, want none", marker, first)
	}
}
