package sqlitedialect

import (
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	moderncsqlite "modernc.org/sqlite"
)

func openHandle(t *testing.T, dialector gorm.Dialector) *gorm.DB {
	t.Helper()
	return openWithConfig(t, dialector, &gorm.Config{Logger: logger.Discard})
}

func openWithConfig(t *testing.T, dialector gorm.Dialector, config *gorm.Config) *gorm.DB {
	t.Helper()
	handle, err := gorm.Open(dialector, config)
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

func checkBusyTimeout(t *testing.T, handle *gorm.DB, want int64) {
	t.Helper()
	var got int64
	if err := handle.Raw("PRAGMA busy_timeout").Scan(&got).Error; err != nil {
		t.Fatalf("reading PRAGMA busy_timeout: %v", err)
	}
	if got != want {
		t.Errorf("PRAGMA busy_timeout reads %d, want %d", got, want)
	}
}

func checkSQLiteTimeLayout(t *testing.T, handle *gorm.DB) {
	t.Helper()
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
	const want = "2026-12-18 12:00:00+00:00"
	if text != want {
		t.Errorf("the stored time text is %q, want %q", text, want)
	}
	after := time.Date(2026, 12, 18, 11, 0, 0, 0, time.UTC)
	var count int64
	if err := handle.Raw("SELECT count(*) FROM moments WHERE at > ?", after).Scan(&count).Error; err != nil {
		t.Fatalf("comparing the stored time: %v", err)
	}
	if count != 1 {
		t.Errorf("the rows after 11:00:00Z count %d, want 1", count)
	}
}

// TestTranslateClassifiesRealModerncErrors checks that unique, primary-key and
// foreign-key refusals from modernc map to GORM's classes through the handle.
func TestTranslateClassifiesRealModerncErrors(t *testing.T) {
	path := filepath.Join(t.TempDir(), "translate.db")
	handle := openWithConfig(t, &Dialector{DSN: path + "?_pragma=foreign_keys(1)"},
		&gorm.Config{Logger: logger.Discard, TranslateError: true})
	if err := handle.Exec(`CREATE TABLE parents (id INTEGER PRIMARY KEY)`).Error; err != nil {
		t.Fatalf("creating the parent table: %v", err)
	}
	if err := handle.Exec(`CREATE TABLE items (id INTEGER PRIMARY KEY, code TEXT UNIQUE, parent_id INTEGER REFERENCES parents(id))`).Error; err != nil {
		t.Fatalf("creating the item table: %v", err)
	}
	if err := handle.Exec(`INSERT INTO parents (id) VALUES (1)`).Error; err != nil {
		t.Fatalf("writing the parent row: %v", err)
	}
	if err := handle.Exec(`INSERT INTO items (id, code, parent_id) VALUES (1, 'first', 1)`).Error; err != nil {
		t.Fatalf("writing the first item: %v", err)
	}

	for name, err := range map[string]error{
		"a duplicate unique value": handle.Exec(`INSERT INTO items (id, code, parent_id) VALUES (2, 'first', 1)`).Error,
		"a duplicate primary key":  handle.Exec(`INSERT INTO items (id, code, parent_id) VALUES (1, 'second', 1)`).Error,
	} {
		if !errors.Is(err, gorm.ErrDuplicatedKey) {
			t.Errorf("%s reported %v, want gorm.ErrDuplicatedKey in its chain", name, err)
		}
	}
	err := handle.Exec(`INSERT INTO items (id, code, parent_id) VALUES (2, 'second', 99)`).Error
	if !errors.Is(err, gorm.ErrForeignKeyViolated) {
		t.Errorf("a missing parent reported %v, want gorm.ErrForeignKeyViolated in its chain", err)
	}
}

// TestTranslateLeavesUnrelatedErrorsUnchanged checks that errors outside the
// two refused constraint classes pass through the translator untouched.
func TestTranslateLeavesUnrelatedErrorsUnchanged(t *testing.T) {
	dialector := Dialector{}
	unrelated := errors.New("an unrelated failure")
	if got := dialector.Translate(unrelated); got != unrelated { //nolint:errorlint // identity is the assertion: the translator returns the error itself.
		t.Errorf("Translate changed an unrelated error to %v", got)
	}

	path := filepath.Join(t.TempDir(), "raw.db")
	raw, err := sql.Open(DriverName, path)
	if err != nil {
		t.Fatalf("opening the raw driver: %v", err)
	}
	t.Cleanup(func() { _ = raw.Close() })
	_, err = raw.Exec("SELECT * FROM no_such_table")
	if err == nil {
		t.Fatal("selecting from a missing table succeeded")
	}
	var sqliteErr *moderncsqlite.Error
	if !errors.As(err, &sqliteErr) {
		t.Fatalf("the driver error is %T, want *sqlite.Error", err)
	}
	if got := dialector.Translate(err); got != err { //nolint:errorlint // identity is the assertion: the translator returns the error itself.
		t.Errorf("Translate changed an unrelated driver error to %v", got)
	}
}

// TestDefaultsApplyToAPlainFileAndAFileURI checks that both locator forms open
// with the 5-second busy timeout, the sqlite time text layout and UTC times.
func TestDefaultsApplyToAPlainFileAndAFileURI(t *testing.T) {
	for name, dsn := range map[string]string{
		"plain path": func() string { return filepath.Join(t.TempDir(), "plain.db") }(),
		"file URI":   func() string { return "file:" + filepath.Join(t.TempDir(), "uri.db") }(),
	} {
		t.Run(name, func(t *testing.T) {
			handle := openHandle(t, Open(dsn))
			checkBusyTimeout(t, handle, 5000)
			checkSQLiteTimeLayout(t, handle)
		})
	}
}

// TestExplicitDSNParametersWin checks that explicit busy-timeout, time-format
// and time-zone parameters survive the defaults and that unusual query forms
// stay openable.
func TestExplicitDSNParametersWin(t *testing.T) {
	t.Run("explicit busy timeout", func(t *testing.T) {
		dsn := filepath.Join(t.TempDir(), "busy.db") + "?_pragma=busy_timeout(7000)"
		handle := openHandle(t, Open(dsn))
		checkBusyTimeout(t, handle, 7000)
		checkSQLiteTimeLayout(t, handle)
	})
	t.Run("explicit time format", func(t *testing.T) {
		dsn := filepath.Join(t.TempDir(), "format.db") + "?_time_format=sqlite"
		handle := openHandle(t, Open(dsn))
		checkBusyTimeout(t, handle, 5000)
		checkSQLiteTimeLayout(t, handle)
	})
	t.Run("explicit time zone", func(t *testing.T) {
		dsn := filepath.Join(t.TempDir(), "zone.db") + "?_timezone=America/New_York"
		handle := openHandle(t, Open(dsn))
		checkBusyTimeout(t, handle, 5000)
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
		const want = "2026-12-18 07:00:00-05:00"
		if text != want {
			t.Errorf("the stored time text is %q, want %q in the locator's zone", text, want)
		}
	})
	t.Run("DSN ending in a question mark", func(t *testing.T) {
		dsn := filepath.Join(t.TempDir(), "trailing.db") + "?"
		handle := openHandle(t, Open(dsn))
		checkBusyTimeout(t, handle, 5000)
		checkSQLiteTimeLayout(t, handle)
	})
	t.Run("existing query parameter", func(t *testing.T) {
		dsn := filepath.Join(t.TempDir(), "foreign.db") + "?_pragma=foreign_keys(1)"
		handle := openHandle(t, Open(dsn))
		checkBusyTimeout(t, handle, 5000)
		var foreignKeys int64
		if err := handle.Raw("PRAGMA foreign_keys").Scan(&foreignKeys).Error; err != nil {
			t.Fatalf("reading PRAGMA foreign_keys: %v", err)
		}
		if foreignKeys != 1 {
			t.Errorf("PRAGMA foreign_keys reads %d, want 1", foreignKeys)
		}
		checkSQLiteTimeLayout(t, handle)
	})
	for name, query := range map[string]string{
		"empty _timeout alias after _busy_timeout":  "?_busy_timeout=7000&_timeout=",
		"empty _timeout alias before _busy_timeout": "?_timeout=&_busy_timeout=7000",
	} {
		t.Run(name, func(t *testing.T) {
			dsn := filepath.Join(t.TempDir(), "alias.db") + query
			handle := openHandle(t, Open(dsn))
			checkBusyTimeout(t, handle, 5000)
			checkSQLiteTimeLayout(t, handle)
		})
	}
}

// TestWithDefaultsAddsOnlyMissingParameters pins the exact DSN rewriting rules
// for the three defaults.
func TestWithDefaultsAddsOnlyMissingParameters(t *testing.T) {
	cases := map[string]string{
		"":                                "",
		"?x=1":                            "?x=1",
		"?":                               "?",
		"x.db?%zz":                        "x.db?%zz",
		"x.db":                            "x.db?_time_format=sqlite&_pragma=busy_timeout(5000)&_timezone=UTC",
		"x.db?":                           "x.db?_time_format=sqlite&_pragma=busy_timeout(5000)&_timezone=UTC",
		"x.db?mode=ro":                    "x.db?_time_format=sqlite&_pragma=busy_timeout(5000)&_timezone=UTC&mode=ro",
		"x.db?_pragma=busy_timeout(7000)": "x.db?_time_format=sqlite&_timezone=UTC&_pragma=busy_timeout(7000)",
		"x.db?_pragma=BUSY_TIMEOUT(7000)": "x.db?_time_format=sqlite&_timezone=UTC&_pragma=BUSY_TIMEOUT(7000)",
		"x.db?_pragma=foreign_keys(1)&_pragma=busy_timeout(100)": "x.db?_time_format=sqlite&_timezone=UTC&_pragma=foreign_keys(1)&_pragma=busy_timeout(100)",
		"x.db?_busy_timeout=7000":                                "x.db?_time_format=sqlite&_timezone=UTC&_busy_timeout=7000",
		"x.db?_timeout=7000":                                     "x.db?_time_format=sqlite&_timezone=UTC&_timeout=7000",
		"x.db?_busy_timeout=7000&_timeout=":                      "x.db?_time_format=sqlite&_pragma=busy_timeout(5000)&_timezone=UTC&_busy_timeout=7000&_timeout=",
		"x.db?_timeout=&_busy_timeout=7000":                      "x.db?_time_format=sqlite&_pragma=busy_timeout(5000)&_timezone=UTC&_timeout=&_busy_timeout=7000",
		"x.db?_time_format=datetime":                             "x.db?_pragma=busy_timeout(5000)&_timezone=UTC&_time_format=datetime",
		"x.db?_time_format=":                                     "x.db?_time_format=sqlite&_pragma=busy_timeout(5000)&_timezone=UTC&_time_format=",
		"x.db?_timezone=UTC":                                     "x.db?_time_format=sqlite&_pragma=busy_timeout(5000)&_timezone=UTC",
		"x.db?_timezone=America/New_York":                        "x.db?_time_format=sqlite&_pragma=busy_timeout(5000)&_timezone=America/New_York",
		"x.db?_timezone=Local":                                   "x.db?_time_format=sqlite&_pragma=busy_timeout(5000)&_timezone=Local",
		"x.db?_timezone=":                                        "x.db?_time_format=sqlite&_pragma=busy_timeout(5000)&_timezone=UTC&_timezone=",
		"file:/a/b.db?_pragma=foreign_keys(1)":                   "file:/a/b.db?_time_format=sqlite&_pragma=busy_timeout(5000)&_timezone=UTC&_pragma=foreign_keys(1)",
		"file:/a/b.db?":                                          "file:/a/b.db?_time_format=sqlite&_pragma=busy_timeout(5000)&_timezone=UTC",
	}
	for dsn, want := range cases {
		if got := withDefaults(dsn); got != want {
			t.Errorf("withDefaults(%q) = %q, want %q", dsn, got, want)
		}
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

			result, err := pool.Exec(input)
			checkEmptyStatementResult(t, "database/sql Exec", result, err)

			stmt, err := pool.Prepare(input)
			if err != nil {
				t.Fatalf("preparing the statement failed: %v", err)
			}
			defer func() {
				if closeErr := stmt.Close(); closeErr != nil {
					t.Errorf("closing the prepared statement failed: %v", closeErr)
				}
			}()
			result, err = stmt.Exec()
			checkEmptyStatementResult(t, "database/sql prepared Exec", result, err)

			tx, err := pool.Begin()
			if err != nil {
				t.Fatalf("beginning a transaction failed: %v", err)
			}
			result, err = tx.Exec(input)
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

// TestEmptyStatementsThroughDialectOpen checks that empty and comment-only
// statements give a zero result on the GORM handle, its database/sql pool,
// prepared statements and transactions, with PrepareStmt both off and on.
func TestEmptyStatementsThroughDialectOpen(t *testing.T) {
	handle := openHandle(t, Open(filepath.Join(t.TempDir(), "empty.db")))
	checkEmptyStatementsThroughHandle(t, handle)

	prepared := openWithConfig(t, Open(filepath.Join(t.TempDir(), "empty-prepared.db")),
		&gorm.Config{Logger: logger.Discard, PrepareStmt: true})
	checkEmptyStatementsThroughHandle(t, prepared)
}

type recordingDriver struct {
	inner  driver.Driver
	opened atomic.Int64
}

func (d *recordingDriver) Open(name string) (driver.Conn, error) {
	d.opened.Add(1)
	return d.inner.Open(name)
}

var driverSeq atomic.Int64

// TestCustomDriverNameIsHonoured checks that Dialector opens through a custom
// registered driver and still applies the DSN defaults.
func TestCustomDriverNameIsHonoured(t *testing.T) {
	pool, err := sql.Open(DriverName, "")
	if err != nil {
		t.Fatalf("reaching the registered SQLite driver: %v", err)
	}
	inner := pool.Driver()
	_ = pool.Close()

	recorder := &recordingDriver{inner: inner}
	name := fmt.Sprintf("sqlitedialect-test-driver-%d", driverSeq.Add(1))
	sql.Register(name, recorder)

	path := filepath.Join(t.TempDir(), "custom.db")
	handle := openHandle(t, &Dialector{DriverName: name, DSN: path})
	checkBusyTimeout(t, handle, 5000)
	if recorder.opened.Load() == 0 {
		t.Error("the custom driver was never asked to open a connection")
	}
}

// TestDialectorWithConnDoesNotOpenDSN checks that a Dialector given Conn uses it
// instead of opening the DSN under its driver name.
func TestDialectorWithConnDoesNotOpenDSN(t *testing.T) {
	pool, err := sql.Open(DriverName, ":memory:")
	if err != nil {
		t.Fatalf("opening the supplied pool: %v", err)
	}
	t.Cleanup(func() { _ = pool.Close() })

	handle, err := gorm.Open(&Dialector{
		DriverName: "sqlitedialect-driver-not-registered",
		DSN:        "not-a-locator",
		Conn:       pool,
	}, &gorm.Config{Logger: logger.Discard})
	if err != nil {
		t.Fatalf("opening with Conn set opened the DSN: %v", err)
	}
	if handle.ConnPool != pool {
		t.Errorf("the handle's pool is %T, want the supplied pool", handle.ConnPool)
	}
}
