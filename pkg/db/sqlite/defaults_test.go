package sqlite_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	moderncsqlite "modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/db"
	"github.com/vislake/speed/pkg/db/internal/dbsuite"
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
	var journalMode string
	if err := handle.Raw("PRAGMA journal_mode").Scan(&journalMode).Error; err != nil {
		t.Fatalf("reading PRAGMA journal_mode: %v", err)
	}
	if !strings.EqualFold(journalMode, "delete") {
		t.Errorf("PRAGMA journal_mode reads %q, want SQLite's default rollback journal, not WAL", journalMode)
	}
	var foreignKeys int64
	if err := handle.Raw("PRAGMA foreign_keys").Scan(&foreignKeys).Error; err != nil {
		t.Fatalf("reading PRAGMA foreign_keys: %v", err)
	}
	if foreignKeys != 0 {
		t.Errorf("PRAGMA foreign_keys reads %d, want SQLite's default off", foreignKeys)
	}
	if err := handle.Exec("CREATE TABLE moments (at DATETIME)").Error; err != nil {
		t.Fatalf("creating the table: %v", err)
	}
	newYork, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatalf("loading America/New_York: %v", err)
	}
	at := time.Date(2026, 12, 18, 7, 0, 0, 0, newYork)
	if err := handle.Exec("INSERT INTO moments (at) VALUES (?)", at).Error; err != nil {
		t.Fatalf("writing the time: %v", err)
	}
	var text string
	if err := handle.Raw("SELECT CAST(at AS TEXT) FROM moments").Scan(&text).Error; err != nil {
		t.Fatalf("reading the stored time text: %v", err)
	}
	if !strings.Contains(text, "+00:00") {
		t.Errorf("the stored time text is %q, want the UTC offset +00:00", text)
	}
	var got time.Time
	if err := handle.Raw("SELECT at FROM moments").Scan(&got).Error; err != nil {
		t.Fatalf("reading the time back: %v", err)
	}
	if !got.Equal(at) {
		t.Errorf("the time read back is %v, want the instant %v", got, at)
	}
	if got.Location() != time.UTC {
		t.Errorf("the time read back is in %v, want time.UTC", got.Location())
	}
}

// TestAFileLocatorOpensWithTheDriverDefaults checks that a delivered handle and
// a direct Dialector handle both carry the dialect's locator defaults.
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

// TestAnExplicitTimeZoneSurvivesTheDefaults checks that a locator's time zone is
// kept and that times read back in that zone.
func TestAnExplicitTimeZoneSurvivesTheDefaults(t *testing.T) {
	dsn := filepath.Join(t.TempDir(), "zone.db") + "?_timezone=America/New_York"
	handle := deliver(t, dsn).DB()
	if err := handle.Exec("CREATE TABLE moments (at DATETIME)").Error; err != nil {
		t.Fatalf("creating the table: %v", err)
	}
	at := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	if err := handle.Exec("INSERT INTO moments (at) VALUES (?)", at).Error; err != nil {
		t.Fatalf("writing the time: %v", err)
	}
	var text string
	if err := handle.Raw("SELECT CAST(at AS TEXT) FROM moments").Scan(&text).Error; err != nil {
		t.Fatalf("reading the stored time text: %v", err)
	}
	if !strings.Contains(text, "-05:00") {
		t.Errorf("the stored time text is %q, want New York's offset -05:00", text)
	}
	var got time.Time
	if err := handle.Raw("SELECT at FROM moments").Scan(&got).Error; err != nil {
		t.Fatalf("reading the time back: %v", err)
	}
	if !got.Equal(at) {
		t.Errorf("the time read back is %v, want the instant %v", got, at)
	}
	if got.Location().String() != "America/New_York" {
		t.Errorf("the time read back is in %v, want America/New_York", got.Location())
	}
}

// TestAStoredOffsetReadsBackAsUTC checks that text already stored with a
// non-UTC offset reads back as the same instant in time.UTC.
func TestAStoredOffsetReadsBackAsUTC(t *testing.T) {
	handle := deliver(t, filepath.Join(t.TempDir(), "stored-offset.db")).DB()
	if err := handle.Exec("CREATE TABLE moments (at DATETIME)").Error; err != nil {
		t.Fatalf("creating the table: %v", err)
	}
	if err := handle.Exec("INSERT INTO moments (at) VALUES ('2026-12-18 07:00:00-05:00')").Error; err != nil {
		t.Fatalf("inserting the stored offset text: %v", err)
	}
	var got time.Time
	if err := handle.Raw("SELECT at FROM moments").Scan(&got).Error; err != nil {
		t.Fatalf("reading the stored offset text: %v", err)
	}
	want := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	if !got.Equal(want) || got.Location() != time.UTC {
		t.Errorf("the stored offset text reads back as %v in %v, want %v in UTC", got, got.Location(), want)
	}
}

// TestANonDefaultTimeFormatSurvivesTheDefaults checks that an explicit
// _time_format other than the default is honoured on every pool connection.
func TestANonDefaultTimeFormatSurvivesTheDefaults(t *testing.T) {
	handle := deliver(t, filepath.Join(t.TempDir(), "datetime.db")+"?_time_format=datetime").DB()
	pool, err := handle.DB()
	if err != nil {
		t.Fatalf("reaching the handle's pool: %v", err)
	}
	ctx := context.Background()
	conns := make([]*sql.Conn, 0, 2)
	for range 2 {
		conn, connErr := pool.Conn(ctx)
		if connErr != nil {
			t.Fatalf("taking a pool connection: %v", connErr)
		}
		t.Cleanup(func() { _ = conn.Close() })
		conns = append(conns, conn)
	}
	if _, createErr := conns[0].ExecContext(ctx, "CREATE TABLE moments (id INTEGER PRIMARY KEY, at DATETIME)"); createErr != nil {
		t.Fatalf("creating the table: %v", createErr)
	}
	newYork, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatalf("loading America/New_York: %v", err)
	}
	for i, conn := range conns {
		at := time.Date(2026, 12, 18, 7+i, 0, 0, 0, newYork)
		if _, err := conn.ExecContext(ctx, "INSERT INTO moments (id, at) VALUES (?, ?)", i+1, at); err != nil {
			t.Fatalf("connection %d writing a time: %v", i, err)
		}
		var text string
		if err := conn.QueryRowContext(ctx, "SELECT CAST(at AS TEXT) FROM moments WHERE id = ?", i+1).Scan(&text); err != nil {
			t.Fatalf("connection %d reading the stored time text: %v", i, err)
		}
		if want := at.UTC().Format("2006-01-02 15:04:05"); text != want {
			t.Errorf("connection %d stores the time as %q, want the _time_format=datetime text %q", i, text, want)
		}
		var got time.Time
		if err := conn.QueryRowContext(ctx, "SELECT at FROM moments WHERE id = ?", i+1).Scan(&got); err != nil {
			t.Fatalf("connection %d reading the time back: %v", i, err)
		}
		if !got.Equal(at) || got.Location() != time.UTC {
			t.Errorf("connection %d reads the time as %v in %v, want %v in UTC", i, got, got.Location(), at)
		}
	}
}

const (
	committedKeysOrderA = "_busy_timeout=7000&_journal_mode=WAL&_foreign_keys=1&_timezone=UTC&_time_format=sqlite&_txlock=immediate&_pragma=temp_store(2)"
	committedKeysOrderB = "_pragma=temp_store(2)&_txlock=immediate&_time_format=sqlite&_timezone=UTC&_foreign_keys=1&_journal_mode=WAL&_busy_timeout=7000"
)

func checkCommittedTxlock(t *testing.T, ctx context.Context, conns []*sql.Conn, i int) {
	t.Helper()
	otherIndex := (i + 1) % len(conns)
	other := conns[otherIndex]
	if _, err := other.ExecContext(ctx, "PRAGMA busy_timeout = 0"); err != nil {
		t.Fatalf("connection %d setting busy_timeout to 0: %v", otherIndex, err)
	}
	defer func() {
		if _, err := other.ExecContext(ctx, "PRAGMA busy_timeout = 7000"); err != nil {
			t.Errorf("connection %d restoring busy_timeout: %v", otherIndex, err)
		}
	}()
	tx, beginErr := conns[i].BeginTx(ctx, nil)
	if beginErr != nil {
		t.Fatalf("connection %d beginning a transaction: %v", i, beginErr)
	}
	defer func() {
		if rollbackErr := tx.Rollback(); rollbackErr != nil {
			t.Errorf("connection %d rolling the transaction back: %v", i, rollbackErr)
		}
	}()
	_, writeErr := other.ExecContext(ctx, "INSERT INTO contract_txlock (id) VALUES (?)", i+1)
	var refusal *moderncsqlite.Error
	if !errors.As(writeErr, &refusal) || refusal.Code()&0xff != sqlite3.SQLITE_BUSY {
		t.Errorf("connection %d did not hold the write lock before any statement: insert on connection %d gave %v, want SQLITE_BUSY",
			i, otherIndex, writeErr)
	}
}

func checkCommittedLocatorKeys(t *testing.T, handle *gorm.DB) {
	t.Helper()
	pool, err := handle.DB()
	if err != nil {
		t.Fatalf("reaching the handle's pool: %v", err)
	}
	ctx := t.Context()
	const held = 3
	conns := make([]*sql.Conn, 0, held)
	for range held {
		conn, connErr := pool.Conn(ctx)
		if connErr != nil {
			t.Fatalf("taking a pool connection: %v", connErr)
		}
		t.Cleanup(func() { _ = conn.Close() })
		conns = append(conns, conn)
	}
	if _, createErr := conns[0].ExecContext(ctx, "CREATE TABLE contract_times (id INTEGER PRIMARY KEY, at DATETIME)"); createErr != nil {
		t.Fatalf("creating the table: %v", createErr)
	}
	if _, createErr := conns[0].ExecContext(ctx, "CREATE TABLE contract_txlock (id INTEGER PRIMARY KEY)"); createErr != nil {
		t.Fatalf("creating the transaction probe table: %v", createErr)
	}
	newYork, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatalf("loading America/New_York: %v", err)
	}
	for i, conn := range conns {
		var busy int64
		if busyErr := conn.QueryRowContext(ctx, "PRAGMA busy_timeout").Scan(&busy); busyErr != nil {
			t.Fatalf("connection %d reading PRAGMA busy_timeout: %v", i, busyErr)
		}
		if busy != 7000 {
			t.Errorf("connection %d PRAGMA busy_timeout reads %d, want the locator's 7000", i, busy)
		}
		var journalMode string
		if modeErr := conn.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&journalMode); modeErr != nil {
			t.Fatalf("connection %d reading PRAGMA journal_mode: %v", i, modeErr)
		}
		if !strings.EqualFold(journalMode, "wal") {
			t.Errorf("connection %d PRAGMA journal_mode reads %q, want the locator's WAL", i, journalMode)
		}
		var foreignKeys int64
		if keysErr := conn.QueryRowContext(ctx, "PRAGMA foreign_keys").Scan(&foreignKeys); keysErr != nil {
			t.Fatalf("connection %d reading PRAGMA foreign_keys: %v", i, keysErr)
		}
		if foreignKeys != 1 {
			t.Errorf("connection %d PRAGMA foreign_keys reads %d, want the locator's 1", i, foreignKeys)
		}
		var tempStore int64
		if storeErr := conn.QueryRowContext(ctx, "PRAGMA temp_store").Scan(&tempStore); storeErr != nil {
			t.Fatalf("connection %d reading PRAGMA temp_store: %v", i, storeErr)
		}
		if tempStore != 2 {
			t.Errorf("connection %d PRAGMA temp_store reads %d, want the locator's _pragma=temp_store(2)", i, tempStore)
		}
		at := time.Date(2026, 12, 18, 7+i, 0, 0, 0, newYork)
		if _, writeErr := conn.ExecContext(ctx, "INSERT INTO contract_times (id, at) VALUES (?, ?)", i+1, at); writeErr != nil {
			t.Fatalf("connection %d writing a time: %v", i, writeErr)
		}
		var text string
		if textErr := conn.QueryRowContext(ctx, "SELECT CAST(at AS TEXT) FROM contract_times WHERE id = ?", i+1).Scan(&text); textErr != nil {
			t.Fatalf("connection %d reading the stored time text: %v", i, textErr)
		}
		if wantText := at.UTC().Format("2006-01-02 15:04:05-07:00"); text != wantText {
			t.Errorf("connection %d stores the time as %q, want the _time_format=sqlite text %q", i, text, wantText)
		}
		var got time.Time
		if readErr := conn.QueryRowContext(ctx, "SELECT at FROM contract_times WHERE id = ?", i+1).Scan(&got); readErr != nil {
			t.Fatalf("connection %d reading the time back: %v", i, readErr)
		}
		if !got.Equal(at) || got.Location() != time.UTC {
			t.Errorf("connection %d reads the time as %v in %v, want %v in UTC", i, got, got.Location(), at)
		}
		checkCommittedTxlock(t, ctx, conns, i)
	}
}

// TestCommittedLocatorKeysHoldOnEveryConnection checks the locator keys the
// sqlite package commits to on every connection of a pool, in either order and
// on delivered and opened handles.
func TestCommittedLocatorKeysHoldOnEveryConnection(t *testing.T) {
	base := deliver(t, filepath.Join(t.TempDir(), "base.db"))
	orders := map[string]string{
		"documented order": committedKeysOrderA,
		"reversed order":   committedKeysOrderB,
	}
	for name, query := range orders {
		t.Run("delivered "+name, func(t *testing.T) {
			handle := deliver(t, filepath.Join(t.TempDir(), "delivered.db")+"?"+query).DB()
			checkCommittedLocatorKeys(t, handle)
		})
		t.Run("opened "+name, func(t *testing.T) {
			handle, err := base.Open(t.Context(), filepath.Join(t.TempDir(), "opened.db")+"?"+query)
			if err != nil {
				t.Fatalf("opening the locator through the database capability: %v", err)
			}
			t.Cleanup(func() { _ = db.Close(handle) })
			checkCommittedLocatorKeys(t, handle)
		})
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
	dbsuite.StatementLogOf(t, capability).ClaimFailures(t, 1)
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
