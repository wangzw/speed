package sqlite_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	moderncsqlite "modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/db"
	dbsqlite "github.com/vislake/speed/pkg/db/sqlite"
)

func checkDriverDefaults(t *testing.T, handle *gorm.DB) {
	t.Helper()
	var busy int64
	if err := handle.Raw("PRAGMA busy_timeout").Scan(&busy).Error; err != nil {
		t.Fatalf("reading PRAGMA busy_timeout: %v", err)
	}
	if busy != 5000 {
		t.Errorf("PRAGMA busy_timeout reads %d, want the default 5000", busy)
	}
	if err := handle.Exec("CREATE TABLE moments (at DATETIME)").Error; err != nil {
		t.Fatalf("creating the table: %v", err)
	}
	at := time.Date(2026, 12, 18, 7, 0, 0, 0, time.FixedZone("EST", -5*3600))
	if err := handle.Exec("INSERT INTO moments (at) VALUES (?)", at).Error; err != nil {
		t.Fatalf("writing the time: %v", err)
	}
	var text string
	if err := handle.Raw("SELECT CAST(at AS TEXT) FROM moments").Scan(&text).Error; err != nil {
		t.Fatalf("reading the stored time text: %v", err)
	}
	const want = "2026-12-18 07:00:00-05:00"
	if text != want {
		t.Errorf("the stored time text is %q, want %q", text, want)
	}
	after := time.Date(2026, 12, 18, 11, 0, 0, 0, time.UTC)
	var count int64
	if err := handle.Raw("SELECT count(*) FROM moments WHERE at > ?", after).Scan(&count).Error; err != nil {
		t.Fatalf("comparing the stored time: %v", err)
	}
	if count != 0 {
		t.Errorf("the rows after 11:00:00Z count %d, want 0", count)
	}
}

// TestAFileLocatorOpensWithTheDriverDefaults checks that a delivered handle and
// a direct Dialector handle both carry the busy timeout and time text defaults.
func TestAFileLocatorOpensWithTheDriverDefaults(t *testing.T) {
	t.Run("delivered", func(t *testing.T) {
		handle := deliver(t, filepath.Join(t.TempDir(), "delivered.db")).DB()
		checkDriverDefaults(t, handle)
	})
	t.Run("dialector", func(t *testing.T) {
		handle := open(t, filepath.Join(t.TempDir(), "dialector.db"))
		checkDriverDefaults(t, handle)
	})
}

// TestAnExplicitBusyTimeoutSurvivesTheDefaults checks that the locator's own
// busy timeout is kept on a delivered file handle.
func TestAnExplicitBusyTimeoutSurvivesTheDefaults(t *testing.T) {
	dsn := filepath.Join(t.TempDir(), "busy.db") + "?_pragma=busy_timeout(7000)"
	handle := deliver(t, dsn).DB()
	var busy int64
	if err := handle.Raw("PRAGMA busy_timeout").Scan(&busy).Error; err != nil {
		t.Fatalf("reading PRAGMA busy_timeout: %v", err)
	}
	if busy != 7000 {
		t.Errorf("PRAGMA busy_timeout reads %d, want the locator's 7000", busy)
	}
}

func checkEmptyStatementResult(t *testing.T, label string, result sql.Result, err error) {
	t.Helper()
	if err != nil {
		t.Errorf("%s failed: %v", label, err)
		return
	}
	affected, err := result.RowsAffected()
	if err != nil {
		t.Errorf("%s RowsAffected failed: %v", label, err)
	} else if affected != 0 {
		t.Errorf("%s reported %d rows affected, want 0", label, affected)
	}
	lastID, err := result.LastInsertId()
	if err != nil {
		t.Errorf("%s LastInsertId failed: %v", label, err)
	} else if lastID != 0 {
		t.Errorf("%s reported insert ID %d, want 0", label, lastID)
	}
}

func checkEmptyStatementsThroughHandle(t *testing.T, handle *gorm.DB) {
	t.Helper()
	pool, err := handle.DB()
	if err != nil {
		t.Fatalf("reaching the handle's pool: %v", err)
	}
	for _, input := range []string{"", "  ", "-- comment only", ";"} {
		t.Run(fmt.Sprintf("%q", input), func(t *testing.T) {
			outcome := handle.Exec(input)
			if outcome.Error != nil {
				t.Errorf("GORM Exec reported %v, want nil", outcome.Error)
			}
			if outcome.RowsAffected != 0 {
				t.Errorf("GORM Exec reported %d rows affected, want 0", outcome.RowsAffected)
			}

			result, err := pool.ExecContext(t.Context(), input)
			checkEmptyStatementResult(t, "database/sql Exec", result, err)

			stmt, err := pool.PrepareContext(t.Context(), input)
			if err != nil {
				t.Fatalf("preparing the statement failed: %v", err)
			}
			defer func() {
				if closeErr := stmt.Close(); closeErr != nil {
					t.Errorf("closing the prepared statement failed: %v", closeErr)
				}
			}()
			result, err = stmt.ExecContext(t.Context())
			checkEmptyStatementResult(t, "database/sql prepared Exec", result, err)

			tx, err := pool.BeginTx(t.Context(), nil)
			if err != nil {
				t.Fatalf("beginning a transaction failed: %v", err)
			}
			result, err = tx.ExecContext(t.Context(), input)
			checkEmptyStatementResult(t, "database/sql Tx.Exec", result, err)
			if err := tx.Rollback(); err != nil {
				t.Errorf("rolling the transaction back failed: %v", err)
			}

			if err := handle.Transaction(func(session *gorm.DB) error {
				out := session.Exec(input)
				if out.Error != nil {
					return out.Error
				}
				if out.RowsAffected != 0 {
					return fmt.Errorf("reported %d rows affected, want 0", out.RowsAffected)
				}
				return nil
			}); err != nil {
				t.Errorf("GORM transaction Exec failed: %v", err)
			}
		})
	}
}

func openDialectorWithConfig(t *testing.T, dsn string, config *gorm.Config) *gorm.DB {
	t.Helper()
	handle, err := gorm.Open(dbsqlite.Dialector(dsn), config)
	if err != nil {
		t.Fatalf("opening the SQLite handle: %v", err)
	}
	pool, err := handle.DB()
	if err != nil {
		t.Fatalf("reaching the handle's pool: %v", err)
	}
	t.Cleanup(func() {
		if err := pool.Close(); err != nil {
			t.Errorf("closing the handle's pool: %v", err)
		}
	})
	return handle
}

// TestEmptyStatementsThroughTheDialector checks that the four empty and
// comment-only inputs give a zero result through the engine's Dialector with
// PrepareStmt off and on, through the delivered handle, its database/sql pool,
// prepared statements and transactions.
func TestEmptyStatementsThroughTheDialector(t *testing.T) {
	for _, prepareStmt := range []bool{false, true} {
		t.Run(fmt.Sprintf("PrepareStmt=%t", prepareStmt), func(t *testing.T) {
			handle := openDialectorWithConfig(t, filepath.Join(t.TempDir(), "empty.db"),
				&gorm.Config{Logger: logger.Discard, PrepareStmt: prepareStmt})
			checkEmptyStatementsThroughHandle(t, handle)
		})
	}
	t.Run("delivered", func(t *testing.T) {
		handle := deliver(t, filepath.Join(t.TempDir(), "delivered-empty.db")).DB()
		checkEmptyStatementsThroughHandle(t, handle)
	})
}

// TestAStatementEndsItsLockWaitWhenItsContextExpires checks that a statement
// waiting on another connection's lock stops with the context's error rather
// than the busy timeout.
func TestAStatementEndsItsLockWaitWhenItsContextExpires(t *testing.T) {
	const busyTimeout = 5 * time.Second
	const contextWait = 500 * time.Millisecond
	dsn := filepath.Join(t.TempDir(), "context-lock.db")
	capability := deliver(t, dsn+"?_pragma=busy_timeout(5000)")
	handle := capability.DB()
	if err := handle.Exec("CREATE TABLE lock_rows (id INTEGER PRIMARY KEY, n INTEGER)").Error; err != nil {
		t.Fatalf("creating the locked table: %v", err)
	}
	if err := handle.Exec("INSERT INTO lock_rows (id, n) VALUES (1, 0)").Error; err != nil {
		t.Fatalf("writing the locked row: %v", err)
	}

	other, err := capability.Open(t.Context(), dsn+"?_pragma=busy_timeout(0)")
	if err != nil {
		t.Fatalf("opening the second pool: %v", err)
	}
	t.Cleanup(func() { _ = db.Close(other) })
	holder := other.Begin()
	if holder.Error != nil {
		t.Fatalf("beginning the transaction that holds the lock: %v", holder.Error)
	}
	t.Cleanup(func() { _ = holder.Rollback() })
	if updateErr := holder.Exec("UPDATE lock_rows SET n = 1 WHERE id = 1").Error; updateErr != nil {
		t.Fatalf("taking the lock: %v", updateErr)
	}

	ctx, cancel := context.WithTimeout(t.Context(), contextWait)
	defer cancel()
	started := time.Now()
	err = handle.WithContext(ctx).Exec("UPDATE lock_rows SET n = 2 WHERE id = 1").Error
	took := time.Since(started)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("the waiting statement gave %v, want context.DeadlineExceeded", err)
	}
	if limit := coretest.DeclaredAgainst(t, contextWait, time.Second, busyTimeout); took > limit {
		t.Errorf("the waiting statement gave up after %v, past the bound of %v and the busy timeout of %v",
			took, limit, busyTimeout)
	}
}

type lockedRow struct {
	ID int64 `gorm:"column:id;primaryKey"`
	N  int64 `gorm:"column:n"`
}

func (lockedRow) TableName() string { return "locked_rows" }

// TestATransactionBeginEndsItsLockWaitWhenTheContextExpires checks that a GORM
// write's transaction begins under the caller's context: a context that ends
// while BEGIN waits for another connection's write lock ends the wait with the
// context's error, opens no transaction and leaves the connection usable, while
// a begin without an ending context waits out the busy timeout and fails with
// SQLite's busy refusal.
func TestATransactionBeginEndsItsLockWaitWhenTheContextExpires(t *testing.T) {
	const busyTimeoutMS = 2000
	const contextWait = 500 * time.Millisecond
	dsn := filepath.Join(t.TempDir(), "transaction-lock.db")
	capability := deliver(t, fmt.Sprintf("%s?_pragma=busy_timeout(%d)", dsn, busyTimeoutMS), `"max-open-conns":1`)
	handle := capability.DB()
	if err := handle.Exec("CREATE TABLE locked_rows (id INTEGER PRIMARY KEY, n INTEGER)").Error; err != nil {
		t.Fatalf("creating the locked table: %v", err)
	}
	if err := handle.Exec("CREATE TEMP TABLE connection_rows (id INTEGER)").Error; err != nil {
		t.Fatalf("creating the connection-local table: %v", err)
	}

	other, err := capability.Open(t.Context(), dsn+"?_pragma=busy_timeout(0)")
	if err != nil {
		t.Fatalf("opening the second pool: %v", err)
	}
	t.Cleanup(func() { _ = db.Close(other) })
	holder := other.Begin()
	if holder.Error != nil {
		t.Fatalf("beginning the transaction that holds the write lock: %v", holder.Error)
	}
	t.Cleanup(func() { _ = holder.Rollback() })
	if writeErr := holder.Exec("INSERT INTO locked_rows (id, n) VALUES (1, 0)").Error; writeErr != nil {
		t.Fatalf("taking the write lock: %v", writeErr)
	}

	ctx, cancel := context.WithTimeout(t.Context(), contextWait)
	defer cancel()
	err = handle.WithContext(ctx).Create(&lockedRow{ID: 2, N: 2}).Error
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("the transaction write ended with %v, want context.DeadlineExceeded", err)
	}
	var sqliteErr *moderncsqlite.Error
	if errors.As(err, &sqliteErr) && sqliteErr.Code()&0xff == sqlite3.SQLITE_BUSY {
		t.Errorf("the transaction write failed with SQLite's SQLITE_BUSY (%v), want the context's error", err)
	}
	var connectionRows int64
	if queryErr := handle.Raw("SELECT count(*) FROM connection_rows").Scan(&connectionRows).Error; queryErr != nil {
		t.Fatalf("the connection-local table did not survive the context-ended begin: %v", queryErr)
	}

	pool, err := handle.DB()
	if err != nil {
		t.Fatalf("reaching the handle's pool: %v", err)
	}
	background, err := pool.Begin()
	if err == nil {
		_ = background.Rollback()
		t.Fatal("a transaction began while another connection held the write lock")
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		t.Fatalf("the background begin ended with a context error %v, want SQLite's busy refusal", err)
	}
	var busyErr *moderncsqlite.Error
	if !errors.As(err, &busyErr) {
		t.Fatalf("the background begin failed with %v (%T), want *sqlite.Error carrying SQLITE_BUSY", err, err)
	}
	if code := busyErr.Code(); code&0xff != sqlite3.SQLITE_BUSY {
		t.Errorf("the background begin failed with SQLite code %d, want SQLITE_BUSY (%d)",
			code, sqlite3.SQLITE_BUSY)
	}

	if rollbackErr := holder.Rollback().Error; rollbackErr != nil {
		t.Fatalf("rolling the write lock holder back: %v", rollbackErr)
	}
	if err := handle.Create(&lockedRow{ID: 2, N: 2}).Error; err != nil {
		t.Fatalf("a statement through the delivered handle after the failed begin: %v", err)
	}
	var rows []lockedRow
	if err := handle.Order("id").Find(&rows).Error; err != nil {
		t.Fatalf("reading through the delivered handle after the failed begin: %v", err)
	}
	if len(rows) != 1 || rows[0].ID != 2 || rows[0].N != 2 {
		t.Errorf("the delivered handle reads %v after the failed begin, want only row 2 with n=2", rows)
	}
}
