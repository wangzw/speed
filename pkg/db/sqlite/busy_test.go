package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"testing"

	moderncsqlite "modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

func openBusyRaw(t *testing.T, dsn string) *sql.DB {
	t.Helper()
	raw, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatalf("opening the raw SQLite connection: %v", err)
	}
	t.Cleanup(func() {
		if err := raw.Close(); err != nil {
			t.Errorf("closing the raw SQLite connection: %v", err)
		}
	})
	return raw
}

func driverErrorFrom(t *testing.T, err error) *moderncsqlite.Error {
	t.Helper()
	var refusal *moderncsqlite.Error
	if !errors.As(err, &refusal) {
		t.Fatalf("the failure %v (%T) is not the driver's error", err, err)
	}
	return refusal
}

func primaryBusyError(t *testing.T) error {
	t.Helper()
	file := filepath.Join(t.TempDir(), "primary-busy.db")
	holder := openBusyRaw(t, file+"?_pragma=busy_timeout(0)")
	waiter := openBusyRaw(t, file+"?_pragma=busy_timeout(0)")
	ctx := t.Context()
	held, err := holder.Conn(ctx)
	if err != nil {
		t.Fatalf("taking the holding connection: %v", err)
	}
	t.Cleanup(func() { _ = held.Close() })
	if _, lockErr := held.ExecContext(ctx, "BEGIN IMMEDIATE"); lockErr != nil {
		t.Fatalf("taking the write lock: %v", lockErr)
	}
	t.Cleanup(func() { _, _ = held.ExecContext(context.Background(), "ROLLBACK") })
	waiting, err := waiter.Conn(ctx)
	if err != nil {
		t.Fatalf("taking the waiting connection: %v", err)
	}
	t.Cleanup(func() { _ = waiting.Close() })
	_, err = waiting.ExecContext(ctx, "BEGIN IMMEDIATE")
	if err == nil {
		t.Fatal("the second connection took the write lock while the first held it")
	}
	return err
}

func extendedBusyError(t *testing.T) error {
	t.Helper()
	file := filepath.Join(t.TempDir(), "extended-busy.db")
	dsn := file + "?_pragma=journal_mode(WAL)&_pragma=busy_timeout(0)"
	setup := openBusyRaw(t, dsn)
	for _, statement := range []string{
		"CREATE TABLE snapshot_rows (id INTEGER PRIMARY KEY, n INTEGER)",
		"INSERT INTO snapshot_rows (id, n) VALUES (1, 0)",
	} {
		if _, err := setup.Exec(statement); err != nil {
			t.Fatalf("preparing the WAL database: %v", err)
		}
	}
	reader := openBusyRaw(t, dsn)
	writer := openBusyRaw(t, dsn)
	ctx := t.Context()
	snapshot, err := reader.Conn(ctx)
	if err != nil {
		t.Fatalf("taking the reading connection: %v", err)
	}
	t.Cleanup(func() { _ = snapshot.Close() })
	if _, beginErr := snapshot.ExecContext(ctx, "BEGIN"); beginErr != nil {
		t.Fatalf("beginning the reading transaction: %v", beginErr)
	}
	t.Cleanup(func() { _, _ = snapshot.ExecContext(context.Background(), "ROLLBACK") })
	var n int64
	if readErr := snapshot.QueryRowContext(ctx, "SELECT n FROM snapshot_rows WHERE id = 1").Scan(&n); readErr != nil {
		t.Fatalf("reading the snapshot: %v", readErr)
	}
	if _, writeErr := writer.ExecContext(ctx, "UPDATE snapshot_rows SET n = 1 WHERE id = 1"); writeErr != nil {
		t.Fatalf("committing the other writer: %v", writeErr)
	}
	_, err = snapshot.ExecContext(ctx, "UPDATE snapshot_rows SET n = 2 WHERE id = 1")
	if err == nil {
		t.Fatal("the stale snapshot committed an update after another connection wrote")
	}
	return err
}

func lockedError(t *testing.T) error {
	t.Helper()
	raw := openBusyRaw(t, filepath.Join(t.TempDir(), "locked.db"))
	ctx := t.Context()
	if _, err := raw.ExecContext(ctx, "CREATE TABLE locked_rows (id INTEGER PRIMARY KEY, n INTEGER)"); err != nil {
		t.Fatalf("creating the table: %v", err)
	}
	if _, err := raw.ExecContext(ctx, "INSERT INTO locked_rows (id, n) VALUES (1, 0)"); err != nil {
		t.Fatalf("writing the row: %v", err)
	}
	conn, err := raw.Conn(ctx)
	if err != nil {
		t.Fatalf("taking the connection: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	rows, err := conn.QueryContext(ctx, "SELECT n FROM locked_rows")
	if err != nil {
		t.Fatalf("starting the read that locks the table: %v", err)
	}
	t.Cleanup(func() { _ = rows.Close() })
	if !rows.Next() {
		t.Fatalf("the read returned no row: %v", rows.Err())
	}
	_, err = conn.ExecContext(ctx, "DROP TABLE locked_rows")
	if err == nil {
		t.Fatal("dropping a table a statement on the same connection was reading went through")
	}
	return err
}

func uniqueConstraintError(t *testing.T) error {
	t.Helper()
	raw := openBusyRaw(t, filepath.Join(t.TempDir(), "unique.db"))
	ctx := t.Context()
	for _, statement := range []string{
		"CREATE TABLE unique_rows (id INTEGER PRIMARY KEY, code TEXT NOT NULL UNIQUE)",
		"INSERT INTO unique_rows (id, code) VALUES (1, 'taken')",
	} {
		if _, err := raw.ExecContext(ctx, statement); err != nil {
			t.Fatalf("preparing the unique constraint: %v", err)
		}
	}
	_, err := raw.ExecContext(ctx, "INSERT INTO unique_rows (id, code) VALUES (2, 'taken')")
	if err == nil {
		t.Fatal("a second row under the unique value was written")
	}
	return err
}

func readOnlyError(t *testing.T) error {
	t.Helper()
	raw := openBusyRaw(t, filepath.Join(t.TempDir(), "readonly.db"))
	ctx := t.Context()
	if _, err := raw.ExecContext(ctx, "CREATE TABLE readonly_rows (id INTEGER PRIMARY KEY)"); err != nil {
		t.Fatalf("creating the table: %v", err)
	}
	conn, err := raw.Conn(ctx)
	if err != nil {
		t.Fatalf("taking the connection: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if _, pragmaErr := conn.ExecContext(ctx, "PRAGMA query_only = ON"); pragmaErr != nil {
		t.Fatalf("turning query_only on: %v", pragmaErr)
	}
	_, err = conn.ExecContext(ctx, "INSERT INTO readonly_rows (id) VALUES (1)")
	if err == nil {
		t.Fatal("the write went through on a query_only connection")
	}
	return err
}

// TestBusyRecognizesSQLiteLockRefusals holds the predicate to SQLite's lock-wait codes on the
// driver's own errors, including an extended busy code and a wrapped driver error.
func TestBusyRecognizesSQLiteLockRefusals(t *testing.T) {
	cases := []struct {
		name string
		err  func(*testing.T) error
		code int
		want bool
	}{
		{"SQLITE_BUSY", primaryBusyError, sqlite3.SQLITE_BUSY, true},
		{"an extended busy code", extendedBusyError, sqlite3.SQLITE_BUSY_SNAPSHOT, true},
		{"SQLITE_LOCKED", lockedError, sqlite3.SQLITE_LOCKED, true},
		{"SQLITE_CONSTRAINT_UNIQUE", uniqueConstraintError, sqlite3.SQLITE_CONSTRAINT_UNIQUE, false},
		{"SQLITE_READONLY", readOnlyError, sqlite3.SQLITE_READONLY, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := c.err(t)
			refusal := driverErrorFrom(t, err)
			if c.code != 0 && refusal.Code() != c.code {
				t.Errorf("the refusal carries driver code %d, want %d", refusal.Code(), c.code)
			}
			if got := busy(err); got != c.want {
				t.Errorf("busy(%v) with driver code %d is %t, want %t", err, refusal.Code(), got, c.want)
			}
			if c.want {
				wrapped := fmt.Errorf("wrapped: %w", err)
				if !busy(wrapped) {
					t.Errorf("busy did not see the wrapped driver error %v through its wrapping", wrapped)
				}
			}
			if !c.want && busy(fmt.Errorf("wrapped: %w", err)) {
				t.Errorf("busy matched the wrapped refusal %v, which is not a lock wait", err)
			}
		})
	}
	if busy(errors.New("database is locked")) {
		t.Error("busy matched an error without the driver's type")
	}
}
