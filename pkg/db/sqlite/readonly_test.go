package sqlite_test

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	moderncsqlite "modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"github.com/vislake/speed/pkg/db"
)

func readOnlyDatabase(t *testing.T, dir, name string) string {
	t.Helper()
	file := filepath.Join(dir, name)
	handle := open(t, file)
	if err := handle.Exec("CREATE TABLE t (id INTEGER PRIMARY KEY)").Error; err != nil {
		t.Fatalf("creating the table in %s: %v", file, err)
	}
	if err := handle.Exec("INSERT INTO t (id) VALUES (1)").Error; err != nil {
		t.Fatalf("writing the row in %s: %v", file, err)
	}
	pool, err := handle.DB()
	if err != nil {
		t.Fatalf("reaching the pool on %s: %v", file, err)
	}
	if err := pool.Close(); err != nil {
		t.Fatalf("closing %s: %v", file, err)
	}
	return file
}

// TestATransactionOnADatabaseItsConnectionsCannotWriteRuns holds every shape of a locator whose
// connections cannot write to the transactions this engine begins on it: each one runs and reads.
func TestATransactionOnADatabaseItsConnectionsCannotWriteRuns(t *testing.T) {
	dir := t.TempDir()
	instance := deliver(t, filepath.Join(dir, "delivered.db"))
	file := readOnlyDatabase(t, dir, "read-only.db")
	unwritable := readOnlyDatabase(t, dir, "unwritable.db")
	if err := os.Chmod(unwritable, 0o444); err != nil {
		t.Fatalf("taking the write permission off %s: %v", unwritable, err)
	}
	unwritableSkipped := ""
	if f, err := os.OpenFile(unwritable, os.O_RDWR, 0); err == nil {
		_ = f.Close()
		unwritableSkipped = "this process writes a file whatever its permissions say"
	}

	cases := []struct {
		name, dsn, skip string
	}{
		{"query_only turned on", file + "?_pragma=query_only(1)", ""},
		{"query_only turned on in another spelling", file + "?_pragma=QUERY_ONLY=true", ""},
		{"query_only beside an immediate _txlock", file + "?_pragma=query_only(1)&_txlock=immediate", ""},
		{"query_only beside an exclusive _txlock", file + "?_pragma=query_only(1)&_txlock=Exclusive", ""},
		{"query_only beside _time_format", file + "?_time_format=sqlite&_pragma=query_only(1)", ""},
		{"a file: URI turning query_only on", "file:" + file + "?_pragma=query_only(1)", ""},
		{"mode=ro", "file:" + file + "?mode=ro", ""},
		{"mode=ro beside an exclusive _txlock", "file:" + file + "?mode=ro&_txlock=exclusive", ""},
		{"immutable=1", "file:" + file + "?immutable=1", ""},
		{"a file the process may not write", unwritable, unwritableSkipped},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if c.skip != "" {
				t.Skip(c.skip)
			}
			handle, err := instance.Open(context.Background(), c.dsn)
			if err != nil {
				t.Fatalf("opening %q: %v", c.dsn, err)
			}
			t.Cleanup(func() { _ = db.Close(handle) })
			readsAndRefusesWrites(t, handle.Session(&gorm.Session{Logger: logger.Discard}), nil)
			readsAndRefusesWrites(t, handle.Session(&gorm.Session{Logger: logger.Discard}),
				&sql.TxOptions{ReadOnly: true})
		})
	}
}

// TestATransactionOnAConnectionAStatementTurnedQueryOnlyRuns covers the one shape no locator gives:
// a statement turning query_only on for the connection it runs on.
func TestATransactionOnAConnectionAStatementTurnedQueryOnlyRuns(t *testing.T) {
	dir := t.TempDir()
	instance := deliver(t, filepath.Join(dir, "delivered.db"))
	file := readOnlyDatabase(t, dir, "turned.db")
	handle, err := instance.Open(context.Background(), file)
	if err != nil {
		t.Fatalf("opening %s: %v", file, err)
	}
	t.Cleanup(func() { _ = db.Close(handle) })
	quiet := handle.Session(&gorm.Session{Logger: logger.Discard})
	err = db.Connection(context.Background(), quiet, time.Second, func(conn *gorm.DB) error {
		if turned := conn.Exec("PRAGMA query_only = ON").Error; turned != nil {
			return turned
		}
		readsAndRefusesWrites(t, conn, nil)
		return conn.Exec("PRAGMA query_only = OFF").Error
	})
	if err != nil {
		t.Fatalf("running on one connection of %s: %v", file, err)
	}
}

// readsAndRefusesWrites runs a transaction on handle that reads table t's one row and then tries to write it, and fails the case unless the transaction began, read the row, and had the write refused as a write to a database the connection cannot write.
func readsAndRefusesWrites(t *testing.T, handle *gorm.DB, options *sql.TxOptions) {
	t.Helper()
	var rows int64
	var refused error
	err := handle.Transaction(func(tx *gorm.DB) error {
		if err := tx.Raw("SELECT count(*) FROM t").Scan(&rows).Error; err != nil {
			return err
		}
		refused = tx.Exec("INSERT INTO t (id) VALUES (2)").Error
		return nil
	}, options)
	if err != nil {
		t.Fatalf("a transaction (options %+v) that reads gave %v, want it to run", options, err)
	}
	if rows != 1 {
		t.Errorf("the transaction (options %+v) read %d rows, want the 1 in the file", options, rows)
	}
	if refused == nil || !strings.Contains(refused.Error(), "readonly database") {
		t.Errorf("a write in the transaction (options %+v) gave %v, want SQLite's refusal of a write "+
			"to a database the connection cannot write", options, refused)
	}
}

func openSingleConnection(t *testing.T, dsn string) (*gorm.DB, *sql.DB) {
	t.Helper()
	handle := open(t, dsn)
	pool, err := handle.DB()
	if err != nil {
		t.Fatalf("reaching the pool on %q: %v", dsn, err)
	}
	pool.SetMaxOpenConns(1)
	pool.SetMaxIdleConns(1)
	return handle, pool
}

func seedReadOnlyWriteCases(t *testing.T, handle *gorm.DB) {
	t.Helper()
	for _, statement := range []string{
		"CREATE TABLE t (id INTEGER PRIMARY KEY, name TEXT NOT NULL)",
		"INSERT INTO t (id, name) VALUES (1, 'one')",
		"CREATE TABLE droppable (id INTEGER PRIMARY KEY)",
		"CREATE TABLE alterable (id INTEGER PRIMARY KEY)",
	} {
		if err := handle.Exec(statement).Error; err != nil {
			t.Fatalf("seeding %q: %v", statement, err)
		}
	}
}

func requireSQLiteReadOnly(t *testing.T, err error) {
	t.Helper()
	var refusal *moderncsqlite.Error
	if !errors.As(err, &refusal) {
		t.Fatalf("the write gave %v (%T), want *moderncsqlite.Error", err, err)
	}
	if code := refusal.Code(); code&0xff != sqlite3.SQLITE_READONLY {
		t.Errorf("the refusal code is %d (primary %d), want SQLITE_READONLY (%d)", code, code&0xff, sqlite3.SQLITE_READONLY)
	}
}

func readOnlyWriteThroughSQL(t *testing.T, pool *sql.DB, statement string) (int64, string, error) {
	t.Helper()
	ctx := context.Background()
	tx, beginErr := pool.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if beginErr != nil {
		t.Fatalf("beginning a read-only transaction: %v", beginErr)
	}
	defer func() { _ = tx.Rollback() }()
	_, writeErr := tx.ExecContext(ctx, statement)
	var count int64
	if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM t").Scan(&count); err != nil {
		t.Fatalf("reading the row count after %q: %v", statement, err)
	}
	var name string
	if err := tx.QueryRowContext(ctx, "SELECT name FROM t WHERE id = 1").Scan(&name); err != nil && !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("reading the committed row after %q: %v", statement, err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("committing the read-only transaction after %q: %v", statement, err)
	}
	return count, name, writeErr
}

func readOnlyWriteThroughGORM(t *testing.T, handle *gorm.DB, statement string) (int64, string, error) {
	t.Helper()
	var (
		writeErr error
		count    int64
		name     string
	)
	txErr := handle.Transaction(func(tx *gorm.DB) error {
		writeErr = tx.Exec(statement).Error
		if err := tx.Raw("SELECT count(*) FROM t").Scan(&count).Error; err != nil {
			return err
		}
		return tx.Raw("SELECT name FROM t WHERE id = 1").Scan(&name).Error
	}, &sql.TxOptions{ReadOnly: true})
	if txErr != nil {
		t.Fatalf("the GORM transaction after %q gave %v", statement, txErr)
	}
	return count, name, writeErr
}

// TestAReadOnlyTransactionRefusesWrites holds data writes and schema changes
// inside a read-only transaction to SQLite's SQLITE_READONLY on a file and an
// in-memory database, through database/sql and GORM, while reads keep working.
func TestAReadOnlyTransactionRefusesWrites(t *testing.T) {
	writes := []struct{ name, statement string }{
		{"insert", "INSERT INTO t (id, name) VALUES (2, 'two')"},
		{"update", "UPDATE t SET name = 'changed' WHERE id = 1"},
		{"delete", "DELETE FROM t WHERE id = 1"},
		{"create table", "CREATE TABLE created_in_readonly (id INTEGER PRIMARY KEY)"},
		{"drop table", "DROP TABLE droppable"},
		{"alter table", "ALTER TABLE alterable ADD COLUMN extra INTEGER"},
	}
	for _, database := range []string{"file", "memory"} {
		for _, api := range []string{"database/sql", "gorm"} {
			for _, write := range writes {
				t.Run(database+"/"+api+"/"+write.name, func(t *testing.T) {
					dsn := ":memory:"
					if database == "file" {
						dsn = filepath.Join(t.TempDir(), "readonly.db")
					}
					handle, pool := openSingleConnection(t, dsn)
					seedReadOnlyWriteCases(t, handle)
					var (
						writeErr error
						count    int64
						name     string
					)
					if api == "database/sql" {
						count, name, writeErr = readOnlyWriteThroughSQL(t, pool, write.statement)
					} else {
						count, name, writeErr = readOnlyWriteThroughGORM(t, handle, write.statement)
					}
					requireSQLiteReadOnly(t, writeErr)
					if count != 1 || name != "one" {
						t.Errorf("after the refused %s the transaction read %d rows and name %q, want the committed row",
							write.name, count, name)
					}
				})
			}
		}
	}
}

func assertConnectionWritesAndQueryOnlyOff(t *testing.T, pool *sql.DB) {
	t.Helper()
	ctx := context.Background()
	var queryOnly int64
	if err := pool.QueryRowContext(ctx, "PRAGMA query_only").Scan(&queryOnly); err != nil {
		t.Fatalf("reading query_only: %v", err)
	}
	if queryOnly != 0 {
		t.Errorf("query_only reads %d after the transaction ended, want 0", queryOnly)
	}
	if _, err := pool.ExecContext(ctx, "INSERT INTO t (id, name) VALUES (2, 'two')"); err != nil {
		t.Errorf("writing after the transaction ended gave %v, want the connection writing", err)
	}
	var count int64
	if err := pool.QueryRowContext(ctx, "SELECT count(*) FROM t").Scan(&count); err != nil {
		t.Fatalf("counting the rows after the write: %v", err)
	}
	if count != 2 {
		t.Errorf("the table holds %d rows after the write, want 2", count)
	}
}

// TestAReadOnlyTransactionRefusesWritesThroughPreparedStatements checks that a
// write refused only when it executes is still refused when its statement was
// compiled before the transaction: one prepared through database/sql and used
// through Tx.StmtContext, and one GORM prepared through a PrepareStmt session.
func TestAReadOnlyTransactionRefusesWritesThroughPreparedStatements(t *testing.T) {
	t.Run("database/sql statement prepared before the transaction", func(t *testing.T) {
		handle, pool := openSingleConnection(t, ":memory:")
		seedReadOnlyWriteCases(t, handle)
		ctx := context.Background()
		stmt, prepareErr := pool.PrepareContext(ctx, "INSERT INTO t (id, name) VALUES (?, ?)")
		if prepareErr != nil {
			t.Fatalf("preparing the insert before the transaction: %v", prepareErr)
		}
		defer func() {
			if closeErr := stmt.Close(); closeErr != nil {
				t.Errorf("closing the prepared statement: %v", closeErr)
			}
		}()
		tx, beginErr := pool.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
		if beginErr != nil {
			t.Fatalf("beginning the read-only transaction: %v", beginErr)
		}
		txStmt := tx.StmtContext(ctx, stmt)
		writeErr := func() error {
			defer func() {
				if closeErr := txStmt.Close(); closeErr != nil {
					t.Errorf("closing the transaction's prepared statement: %v", closeErr)
				}
			}()
			_, err := txStmt.ExecContext(ctx, 2, "two")
			return err
		}()
		requireSQLiteReadOnly(t, writeErr)
		var count int64
		if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM t").Scan(&count); err != nil {
			t.Fatalf("reading the row count after the refused insert: %v", err)
		}
		if count != 1 {
			t.Errorf("the transaction read %d rows after the refused insert, want the seed row", count)
		}
		if err := tx.Commit(); err != nil {
			t.Fatalf("committing the read-only transaction: %v", err)
		}
	})
	t.Run("gorm PrepareStmt session", func(t *testing.T) {
		handle := openDialectorWithConfig(t, filepath.Join(t.TempDir(), "prepared.db"),
			&gorm.Config{Logger: logger.Discard, PrepareStmt: true})
		pool, poolErr := handle.DB()
		if poolErr != nil {
			t.Fatalf("reaching the prepared handle's pool: %v", poolErr)
		}
		pool.SetMaxOpenConns(1)
		pool.SetMaxIdleConns(1)
		seedReadOnlyWriteCases(t, handle)
		const insert = "INSERT INTO t (id, name) VALUES (?, ?)"
		if err := handle.Exec(insert, 2, "two").Error; err != nil {
			t.Fatalf("warming the prepared statement before the transaction: %v", err)
		}
		var writeErr error
		txErr := handle.Transaction(func(tx *gorm.DB) error {
			writeErr = tx.Exec(insert, 3, "three").Error
			return nil
		}, &sql.TxOptions{ReadOnly: true})
		if txErr != nil {
			t.Fatalf("the GORM transaction gave %v", txErr)
		}
		requireSQLiteReadOnly(t, writeErr)
		var count int64
		if err := handle.Raw("SELECT count(*) FROM t").Scan(&count).Error; err != nil {
			t.Fatalf("reading the row count after the refused insert: %v", err)
		}
		if count != 2 {
			t.Errorf("the table holds %d rows after the refused insert, want the seed row and the warmed row", count)
		}
	})
}

// TestAReadOnlyTransactionRestoresQueryOnlyAfterCommitAndRollback checks that a
// committed or rolled-back read-only transaction turns query_only back off on
// its connection, which then writes.
func TestAReadOnlyTransactionRestoresQueryOnlyAfterCommitAndRollback(t *testing.T) {
	for _, ending := range []string{"commit", "rollback"} {
		t.Run(ending, func(t *testing.T) {
			for _, database := range []string{"file", "memory"} {
				t.Run(database, func(t *testing.T) {
					dsn := ":memory:"
					if database == "file" {
						dsn = filepath.Join(t.TempDir(), "ending.db")
					}
					handle, pool := openSingleConnection(t, dsn)
					seedReadOnlyWriteCases(t, handle)
					ctx := context.Background()
					tx, beginErr := pool.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
					if beginErr != nil {
						t.Fatalf("beginning the read-only transaction: %v", beginErr)
					}
					var count int64
					if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM t").Scan(&count); err != nil {
						t.Fatalf("reading inside the read-only transaction: %v", err)
					}
					if ending == "commit" {
						if err := tx.Commit(); err != nil {
							t.Fatalf("committing the read-only transaction: %v", err)
						}
					} else if err := tx.Rollback(); err != nil {
						t.Fatalf("rolling back the read-only transaction: %v", err)
					}
					assertConnectionWritesAndQueryOnlyOff(t, pool)
				})
			}
		})
	}
}

// TestAReadOnlyTransactionRestoresQueryOnlyAfterARefusedCommit checks that a
// COMMIT refused for a reader's lock still turns query_only back off after the
// driver rolls the transaction back and reports the refusal.
func TestAReadOnlyTransactionRestoresQueryOnlyAfterARefusedCommit(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "refused-commit.db")
	handle, pool := openSingleConnection(t, file+"?_pragma=journal_mode(DELETE)&_pragma=busy_timeout(100)")
	seedReadOnlyWriteCases(t, handle)

	readerHandle := open(t, file)
	readerPool, readerPoolErr := readerHandle.DB()
	if readerPoolErr != nil {
		t.Fatalf("reaching the reader's pool: %v", readerPoolErr)
	}
	readerPool.SetMaxOpenConns(1)
	ctx := context.Background()
	reader, readerConnErr := readerPool.Conn(ctx)
	if readerConnErr != nil {
		t.Fatalf("taking the reader's connection: %v", readerConnErr)
	}
	defer func() { _ = reader.Close() }()
	if _, err := reader.ExecContext(ctx, "BEGIN"); err != nil {
		t.Fatalf("beginning the reader's transaction: %v", err)
	}
	var readerRows int64
	if err := reader.QueryRowContext(ctx, "SELECT count(*) FROM t").Scan(&readerRows); err != nil {
		t.Fatalf("reading inside the reader's transaction: %v", err)
	}

	tx, beginErr := pool.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if beginErr != nil {
		t.Fatalf("beginning the read-only transaction: %v", beginErr)
	}
	var count int64
	if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM t").Scan(&count); err != nil {
		t.Fatalf("reading inside the read-only transaction: %v", err)
	}
	if _, err := tx.ExecContext(ctx, "PRAGMA query_only = OFF"); err != nil {
		t.Fatalf("turning query_only off inside the transaction: %v", err)
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO t (id, name) VALUES (2, 'two')"); err != nil {
		t.Fatalf("writing inside the transaction after turning query_only off: %v", err)
	}
	if _, err := tx.ExecContext(ctx, "PRAGMA query_only = ON"); err != nil {
		t.Fatalf("turning query_only back on inside the transaction: %v", err)
	}
	commitErr := tx.Commit()
	if commitErr == nil {
		t.Fatal("COMMIT succeeded while the reader held a shared lock, want SQLite's refusal")
	}
	var refusal *moderncsqlite.Error
	if !errors.As(commitErr, &refusal) || refusal.Code()&0xff != sqlite3.SQLITE_BUSY {
		t.Errorf("the refused COMMIT gave %v, want SQLite's SQLITE_BUSY", commitErr)
	}
	if _, err := reader.ExecContext(ctx, "COMMIT"); err != nil {
		t.Fatalf("ending the reader's transaction: %v", err)
	}
	assertConnectionWritesAndQueryOnlyOff(t, pool)
}

// TestAReadOnlyTransactionRestoresQueryOnlyAfterItsContextEnds checks that the
// rollback database/sql runs when the transaction's context ends turns
// query_only back off and leaves the connection writing.
func TestAReadOnlyTransactionRestoresQueryOnlyAfterItsContextEnds(t *testing.T) {
	handle, pool := openSingleConnection(t, ":memory:")
	seedReadOnlyWriteCases(t, handle)
	ctx, cancel := context.WithCancel(context.Background())
	tx, beginErr := pool.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if beginErr != nil {
		t.Fatalf("beginning the read-only transaction: %v", beginErr)
	}
	var count int64
	if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM t").Scan(&count); err != nil {
		t.Fatalf("reading inside the read-only transaction: %v", err)
	}
	cancel()
	// The pool holds one connection, so this reading waits for database/sql's rollback to return it.
	var queryOnly int64
	if err := pool.QueryRowContext(context.Background(), "PRAGMA query_only").Scan(&queryOnly); err != nil {
		t.Fatalf("reading query_only after the transaction's context ended: %v", err)
	}
	if queryOnly != 0 {
		t.Errorf("query_only reads %d after the transaction's context ended, want 0", queryOnly)
	}
	var name string
	if err := pool.QueryRowContext(context.Background(), "SELECT name FROM t WHERE id = 1").Scan(&name); err != nil {
		t.Fatalf("reading the seed row after the transaction's context ended: %v", err)
	}
	if name != "one" {
		t.Errorf("the seed row reads %q after the transaction's context ended, want one", name)
	}
}

// TestAReadOnlyTransactionKeepsQueryOnlyOnWhenItWasAlreadyOn checks that a
// connection whose query_only was on before the transaction still reads 1 after
// it ends, whether the locator or a statement on a pinned connection turned it
// on.
func TestAReadOnlyTransactionKeepsQueryOnlyOnWhenItWasAlreadyOn(t *testing.T) {
	ctx := context.Background()
	t.Run("locator", func(t *testing.T) {
		dir := t.TempDir()
		file := readOnlyDatabase(t, dir, "query-only.db")
		_, pool := openSingleConnection(t, file+"?_pragma=query_only(1)")
		tx, beginErr := pool.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
		if beginErr != nil {
			t.Fatalf("beginning the read-only transaction: %v", beginErr)
		}
		var count int64
		if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM t").Scan(&count); err != nil {
			t.Fatalf("reading inside the read-only transaction: %v", err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatalf("committing the read-only transaction: %v", err)
		}
		var queryOnly int64
		if err := pool.QueryRowContext(ctx, "PRAGMA query_only").Scan(&queryOnly); err != nil {
			t.Fatalf("reading query_only: %v", err)
		}
		if queryOnly != 1 {
			t.Errorf("query_only reads %d after the transaction, want 1", queryOnly)
		}
		if _, err := pool.ExecContext(ctx, "INSERT INTO t (id) VALUES (2)"); err == nil {
			t.Error("a write succeeded on a connection whose query_only was on, want SQLite's refusal")
		} else {
			requireSQLiteReadOnly(t, err)
		}
	})
	t.Run("statement on a pinned connection", func(t *testing.T) {
		file := filepath.Join(t.TempDir(), "pinned.db")
		handle := open(t, file)
		pool, poolErr := handle.DB()
		if poolErr != nil {
			t.Fatalf("reaching the pool: %v", poolErr)
		}
		pool.SetMaxOpenConns(1)
		pool.SetMaxIdleConns(1)
		if err := handle.Exec("CREATE TABLE t (id INTEGER PRIMARY KEY)").Error; err != nil {
			t.Fatalf("creating the table: %v", err)
		}
		if err := handle.Exec("INSERT INTO t (id) VALUES (1)").Error; err != nil {
			t.Fatalf("writing the row: %v", err)
		}
		conn, connErr := pool.Conn(ctx)
		if connErr != nil {
			t.Fatalf("pinning the connection: %v", connErr)
		}
		defer func() { _ = conn.Close() }()
		if _, err := conn.ExecContext(ctx, "PRAGMA query_only = ON"); err != nil {
			t.Fatalf("turning query_only on: %v", err)
		}
		tx, beginErr := conn.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
		if beginErr != nil {
			t.Fatalf("beginning the read-only transaction: %v", beginErr)
		}
		var count int64
		if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM t").Scan(&count); err != nil {
			t.Fatalf("reading inside the read-only transaction: %v", err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatalf("committing the read-only transaction: %v", err)
		}
		var queryOnly int64
		if err := conn.QueryRowContext(ctx, "PRAGMA query_only").Scan(&queryOnly); err != nil {
			t.Fatalf("reading query_only: %v", err)
		}
		if queryOnly != 1 {
			t.Errorf("query_only reads %d after the transaction, want 1", queryOnly)
		}
		if _, err := conn.ExecContext(ctx, "INSERT INTO t (id) VALUES (2)"); err == nil {
			t.Error("a write succeeded on a connection whose query_only was on, want SQLite's refusal")
		} else {
			requireSQLiteReadOnly(t, err)
		}
	})
}

// TestAReadOnlyTransactionRefusesWritesOnlyOnItsConnection checks that another
// connection of the pool writes and commits while a read-only transaction that
// has not read holds its connection.
func TestAReadOnlyTransactionRefusesWritesOnlyOnItsConnection(t *testing.T) {
	file := filepath.Join(t.TempDir(), "per-connection.db")
	handle := open(t, file+"?_pragma=journal_mode(DELETE)")
	pool, poolErr := handle.DB()
	if poolErr != nil {
		t.Fatalf("reaching the pool: %v", poolErr)
	}
	pool.SetMaxOpenConns(2)
	pool.SetMaxIdleConns(2)
	seedReadOnlyWriteCases(t, handle)
	ctx := context.Background()
	var journal string
	if err := pool.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&journal); err != nil {
		t.Fatalf("reading journal_mode: %v", err)
	}
	if !strings.EqualFold(journal, "delete") {
		t.Fatalf("journal_mode is %q, want the rollback journal", journal)
	}

	held, heldErr := pool.Conn(ctx)
	if heldErr != nil {
		t.Fatalf("taking the read-only transaction's connection: %v", heldErr)
	}
	defer func() { _ = held.Close() }()
	tx, beginErr := held.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if beginErr != nil {
		t.Fatalf("beginning the read-only transaction: %v", beginErr)
	}
	defer func() { _ = tx.Rollback() }()

	other, otherErr := pool.Conn(ctx)
	if otherErr != nil {
		t.Fatalf("taking the writing connection: %v", otherErr)
	}
	otherTx, otherTxErr := other.BeginTx(ctx, nil)
	if otherTxErr != nil {
		t.Fatalf("beginning the writer's transaction: %v", otherTxErr)
	}
	if _, err := otherTx.ExecContext(ctx, "INSERT INTO t (id, name) VALUES (2, 'two')"); err != nil {
		t.Fatalf("writing on another connection while the read-only transaction is open gave %v", err)
	}
	if err := otherTx.Commit(); err != nil {
		t.Fatalf("committing the writer's transaction: %v", err)
	}
	if err := other.Close(); err != nil {
		t.Fatalf("returning the writer's connection to the pool: %v", err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatalf("rolling back the read-only transaction: %v", err)
	}
	var count int64
	if err := pool.QueryRowContext(ctx, "SELECT count(*) FROM t").Scan(&count); err != nil {
		t.Fatalf("counting the rows: %v", err)
	}
	if count != 2 {
		t.Errorf("the table holds %d rows after the other connection committed, want 2", count)
	}
}
