package sqlite_test

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"gorm.io/gorm"
	moderncsqlite "modernc.org/sqlite"

	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/db"
	"github.com/vislake/speed/pkg/db/internal/dbsuite"
)

func carriesSQLiteError(err error) bool {
	var refusal *moderncsqlite.Error
	return errors.As(err, &refusal)
}

func sqliteDriverError(err error) error {
	if refusal, ok := errors.AsType[*moderncsqlite.Error](err); ok {
		return refusal
	}
	return nil
}

// constraintRefusalFailures is the number of failed statements dbsuite.ConstraintRefusals logs: ten
// of its table cases, the one inside the savepoint and the three of another kind. The deferred
// foreign key is refused by the COMMIT, which the statement log does not see.
const constraintRefusalFailures = 14

// busyRefusalFailures is the number of failed statements sqliteBusyCases log: every case but the
// BEGIN of a GORM transaction, which the statement log does not see.
const busyRefusalFailures = 4

// TestConstraintRefusalsOnTheDeliveredHandle runs the engine-neutral cases on the handle this
// engine's module delivers.
func TestConstraintRefusalsOnTheDeliveredHandle(t *testing.T) {
	capability := deliver(t, enforcingLocator(t, "delivered.db"))
	dbsuite.ConstraintRefusals(t, capability.DB(), carriesSQLiteError, db.ErrBusy)
	dbsuite.StatementLogOf(t, capability).ClaimFailures(t, constraintRefusalFailures)
}

// TestConstraintRefusalsOnAnOpenedHandle runs them on a connection built with Open, which is
// assembled the way the delivered one is.
func TestConstraintRefusalsOnAnOpenedHandle(t *testing.T) {
	capability := deliver(t, enforcingLocator(t, "delivered.db"))
	opened, err := capability.Open(t.Context(), enforcingLocator(t, "opened.db"))
	if err != nil {
		t.Fatalf("opening a second connection: %v", err)
	}
	t.Cleanup(func() { _ = db.Close(opened) })
	dbsuite.ConstraintRefusals(t, opened, carriesSQLiteError, db.ErrBusy)
	dbsuite.StatementLogOf(t, capability).ClaimFailures(t, constraintRefusalFailures)
}

type busyRow struct {
	ID int64 `gorm:"column:id;primaryKey"`
	N  int64 `gorm:"column:n"`
}

func (busyRow) TableName() string { return "busy_rows" }

func busyLocators(t *testing.T, name string) (deferred, immediate, holding string) {
	t.Helper()
	file := filepath.Join(t.TempDir(), name)
	return file + "?_pragma=busy_timeout(100)&_txlock=deferred",
		file + "?_pragma=busy_timeout(100)",
		file + "?_pragma=busy_timeout(0)"
}

func writeLockHolder(t *testing.T, capability db.Database, dsn string) func() {
	t.Helper()
	holder, err := capability.Open(t.Context(), dsn)
	if err != nil {
		t.Fatalf("opening the second connection that holds the write lock: %v", err)
	}
	tx := holder.Begin()
	if tx.Error != nil {
		_ = db.Close(holder)
		t.Fatalf("taking the write lock: %v", tx.Error)
	}
	return func() {
		if err := tx.Rollback().Error; err != nil {
			t.Errorf("releasing the write lock: %v", err)
		}
		if err := db.Close(holder); err != nil {
			t.Errorf("closing the lock holder: %v", err)
		}
	}
}

func sqliteBusyCases(handle, beginHandle *gorm.DB) []dbsuite.BusyCase {
	return []dbsuite.BusyCase{
		{Name: "a model write", Run: func() error {
			return handle.Model(&busyRow{}).Where("id = ?", 1).Update("n", 2).Error
		}},
		{Name: "a statement through Exec", Run: func() error {
			return handle.Exec("UPDATE busy_rows SET n = 2 WHERE id = 1").Error
		}},
		{Name: "a write inside a transaction", Run: func() error {
			return handle.Transaction(func(tx *gorm.DB) error {
				return tx.Exec("UPDATE busy_rows SET n = 2 WHERE id = 1").Error
			})
		}},
		{Name: "the BEGIN of a GORM transaction", Run: func() error {
			return beginHandle.Begin().Error
		}},
		{Name: "a write read through Scan", Run: func() error {
			var id int64
			return handle.Raw("INSERT INTO busy_rows (id, n) VALUES (2, 2) RETURNING id").Scan(&id).Error
		}},
	}
}

// TestBusyRefusalsOnTheDeliveredHandle runs the engine-neutral lock-wait cases on the handle this
// engine's module delivers.
func TestBusyRefusalsOnTheDeliveredHandle(t *testing.T) {
	deferred, immediate, holding := busyLocators(t, "delivered-busy.db")
	capability := deliver(t, deferred)
	beginHandle, err := capability.Open(t.Context(), immediate)
	if err != nil {
		t.Fatalf("opening the connection whose BEGIN waits for the lock: %v", err)
	}
	t.Cleanup(func() {
		if err := db.Close(beginHandle); err != nil {
			t.Errorf("closing the BEGIN connection: %v", err)
		}
	})
	dbsuite.BusyRefusals(t, capability.DB(),
		func(t *testing.T) func() { return writeLockHolder(t, capability, holding) },
		sqliteBusyCases(capability.DB(), beginHandle),
		func(err error) bool { return errors.Is(err, db.ErrBusy) },
		sqliteDriverError)
	dbsuite.StatementLogOf(t, capability).ClaimFailures(t, busyRefusalFailures)
}

// TestBusyRefusalsOnAnOpenedHandle runs them on a connection built with Open, which is assembled
// the way the delivered one is.
func TestBusyRefusalsOnAnOpenedHandle(t *testing.T) {
	deferred, immediate, holding := busyLocators(t, "opened-busy.db")
	capability := deliver(t, deferred)
	opened, err := capability.Open(t.Context(), deferred)
	if err != nil {
		t.Fatalf("opening a second connection: %v", err)
	}
	t.Cleanup(func() {
		if closeErr := db.Close(opened); closeErr != nil {
			t.Errorf("closing the opened connection: %v", closeErr)
		}
	})
	beginHandle, err := capability.Open(t.Context(), immediate)
	if err != nil {
		t.Fatalf("opening the connection whose BEGIN waits for the lock: %v", err)
	}
	t.Cleanup(func() {
		if closeErr := db.Close(beginHandle); closeErr != nil {
			t.Errorf("closing the BEGIN connection: %v", closeErr)
		}
	})
	dbsuite.BusyRefusals(t, opened,
		func(t *testing.T) func() { return writeLockHolder(t, capability, holding) },
		sqliteBusyCases(opened, beginHandle),
		func(err error) bool { return errors.Is(err, db.ErrBusy) },
		sqliteDriverError)
	dbsuite.StatementLogOf(t, capability).ClaimFailures(t, busyRefusalFailures)
}

// TestAContextEndedLockWaitIsNotBusy checks that a lock wait ended by its context reports the
// context's error and not ErrBusy.
func TestAContextEndedLockWaitIsNotBusy(t *testing.T) {
	const busyTimeout = 5 * time.Second
	const contextWait = 500 * time.Millisecond
	file := filepath.Join(t.TempDir(), "context-busy.db")
	capability := deliver(t, file+"?_pragma=busy_timeout(5000)")
	handle := capability.DB()
	for _, statement := range []string{
		"CREATE TABLE lock_rows (id INTEGER PRIMARY KEY, n INTEGER)",
		"INSERT INTO lock_rows (id, n) VALUES (1, 0)",
	} {
		if err := handle.Exec(statement).Error; err != nil {
			t.Fatalf("preparing the locked table: %v", err)
		}
	}
	holder, err := capability.Open(t.Context(), file+"?_pragma=busy_timeout(0)")
	if err != nil {
		t.Fatalf("opening the connection that holds the lock: %v", err)
	}
	t.Cleanup(func() {
		if closeErr := db.Close(holder); closeErr != nil {
			t.Errorf("closing the lock holder: %v", closeErr)
		}
	})
	tx := holder.Begin()
	if tx.Error != nil {
		t.Fatalf("beginning the transaction that holds the lock: %v", tx.Error)
	}
	if lockErr := tx.Exec("UPDATE lock_rows SET n = 1 WHERE id = 1").Error; lockErr != nil {
		_ = tx.Rollback()
		t.Fatalf("taking the lock: %v", lockErr)
	}
	t.Cleanup(func() {
		if rollbackErr := tx.Rollback().Error; rollbackErr != nil {
			t.Errorf("releasing the lock: %v", rollbackErr)
		}
	})

	ctx, cancel := context.WithTimeout(t.Context(), contextWait)
	defer cancel()
	started := time.Now()
	err = handle.WithContext(ctx).Exec("UPDATE lock_rows SET n = 2 WHERE id = 1").Error
	took := time.Since(started)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("the lock wait ended by its context gave %v, want context.DeadlineExceeded", err)
	}
	if errors.Is(err, db.ErrBusy) {
		t.Errorf("a lock wait ended by its context carries ErrBusy: %v", err)
	}
	if limit := coretest.DeclaredAgainst(t, contextWait, time.Second, busyTimeout); took > limit {
		t.Errorf("the waiting statement gave up after %v, past the bound of %v and the busy timeout of %v",
			took, limit, busyTimeout)
	}
	dbsuite.StatementLogOf(t, capability).ClaimFailures(t, 1)
}

// TestADuplicateRowidIsADuplicatedKey covers the uniqueness refusal of a table without an INTEGER
// PRIMARY KEY written with an explicit rowid.
func TestADuplicateRowidIsADuplicatedKey(t *testing.T) {
	capability := deliver(t, enforcingLocator(t, "rowid.db"))
	handle := capability.DB()
	if err := handle.Exec("CREATE TABLE notes (body TEXT)").Error; err != nil {
		t.Fatalf("creating the table: %v", err)
	}
	if err := handle.Exec("INSERT INTO notes (rowid, body) VALUES (1, 'first')").Error; err != nil {
		t.Fatalf("writing the first row: %v", err)
	}
	err := handle.Exec("INSERT INTO notes (rowid, body) VALUES (1, 'second')").Error
	if !errors.Is(err, gorm.ErrDuplicatedKey) {
		t.Errorf("a second row under one rowid reported %v, want gorm.ErrDuplicatedKey in its chain", err)
	}
	dbsuite.StatementLogOf(t, capability).ClaimFailures(t, 1)
}
