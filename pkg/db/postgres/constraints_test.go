//go:build integration

package postgres_test

import (
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/db"
	"github.com/vislake/speed/pkg/db/internal/dbsuite"
	"github.com/vislake/speed/pkg/internal/pgpool/pgtest"
)

// constraintRefusalFailures is the number of failed statements dbsuite.ConstraintRefusals logs: ten
// of its table cases, the one inside the savepoint and the three of another kind. The deferred
// foreign key is refused by the COMMIT, which the statement log does not see.
const constraintRefusalFailures = 14

// busyRefusalFailures is the number of failed statements postgresBusyCases log: one for each of its
// four cases.
const busyRefusalFailures = 4

func carriesPostgresError(err error) bool {
	var refusal *pgconn.PgError
	return errors.As(err, &refusal)
}

func postgresDriverError(err error) error {
	if refusal, ok := errors.AsType[*pgconn.PgError](err); ok {
		return refusal
	}
	return nil
}

// TestConstraintRefusalsOnTheDeliveredHandle runs the engine-neutral cases on the handle this
// engine's module delivers.
func TestConstraintRefusalsOnTheDeliveredHandle(t *testing.T) {
	capability, err := runAssembly(t, pgtest.Acquire(t))
	if err != nil {
		t.Fatalf("starting a host on this engine: %v", err)
	}
	dbsuite.ConstraintRefusals(t, capability.DB(), carriesPostgresError, db.ErrBusy)
	dbsuite.StatementLogOf(t, capability).ClaimFailures(t, constraintRefusalFailures)
}

// TestConstraintRefusalsOnAnOpenedHandle runs them on a connection built with Open, which is
// assembled the way the delivered one is.
func TestConstraintRefusalsOnAnOpenedHandle(t *testing.T) {
	capability, err := runAssembly(t, pgtest.Acquire(t))
	if err != nil {
		t.Fatalf("starting a host on this engine: %v", err)
	}
	opened, err := capability.Open(t.Context(), pgtest.Acquire(t))
	if err != nil {
		t.Fatalf("opening a second connection: %v", err)
	}
	t.Cleanup(func() { _ = db.Close(opened) })
	dbsuite.ConstraintRefusals(t, opened, carriesPostgresError, db.ErrBusy)
	dbsuite.StatementLogOf(t, capability).ClaimFailures(t, constraintRefusalFailures)
}

type busyRow struct {
	ID int64 `gorm:"column:id;primaryKey"`
	N  int64 `gorm:"column:n"`
}

func (busyRow) TableName() string { return "busy_rows" }

func rowLockHolder(t *testing.T, capability db.Database, dsn string) func() {
	t.Helper()
	holder, err := capability.Open(t.Context(), dsn)
	if err != nil {
		t.Fatalf("opening the second connection that holds the row lock: %v", err)
	}
	tx := holder.Begin()
	if tx.Error != nil {
		_ = db.Close(holder)
		t.Fatalf("beginning the transaction that holds the row lock: %v", tx.Error)
	}
	if err := tx.Exec("UPDATE busy_rows SET n = 1 WHERE id = 1").Error; err != nil {
		_ = tx.Rollback()
		_ = db.Close(holder)
		t.Fatalf("taking the row lock: %v", err)
	}
	return func() {
		if err := tx.Rollback().Error; err != nil {
			t.Errorf("releasing the row lock: %v", err)
		}
		if err := db.Close(holder); err != nil {
			t.Errorf("closing the lock holder: %v", err)
		}
	}
}

func postgresBusyCases(handle *gorm.DB) []dbsuite.BusyCase {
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
		{Name: "a read of the locked row with NOWAIT", Run: func() error {
			var n int64
			return handle.Raw("SELECT n FROM busy_rows WHERE id = 1 FOR UPDATE NOWAIT").Scan(&n).Error
		}},
	}
}

// TestBusyRefusalsOnTheDeliveredHandle runs the engine-neutral lock-wait cases on the handle this
// engine's module delivers.
func TestBusyRefusalsOnTheDeliveredHandle(t *testing.T) {
	dsn := pgtest.Acquire(t) + "&lock_timeout=200"
	capability, err := runAssembly(t, dsn)
	if err != nil {
		t.Fatalf("starting a host on this engine: %v", err)
	}
	dbsuite.BusyRefusals(t, capability.DB(),
		func(t *testing.T) func() { return rowLockHolder(t, capability, dsn) },
		postgresBusyCases(capability.DB()),
		func(err error) bool { return errors.Is(err, db.ErrBusy) },
		postgresDriverError)
	dbsuite.StatementLogOf(t, capability).ClaimFailures(t, busyRefusalFailures)
}

// TestBusyRefusalsOnAnOpenedHandle runs them on a connection built with Open, which is assembled
// the way the delivered one is.
func TestBusyRefusalsOnAnOpenedHandle(t *testing.T) {
	dsn := pgtest.Acquire(t)
	capability, err := runAssembly(t, dsn)
	if err != nil {
		t.Fatalf("starting a host on this engine: %v", err)
	}
	opened, err := capability.Open(t.Context(), dsn+"&lock_timeout=200")
	if err != nil {
		t.Fatalf("opening a second connection: %v", err)
	}
	t.Cleanup(func() { _ = db.Close(opened) })
	dbsuite.BusyRefusals(t, opened,
		func(t *testing.T) func() { return rowLockHolder(t, capability, dsn) },
		postgresBusyCases(opened),
		func(err error) bool { return errors.Is(err, db.ErrBusy) },
		postgresDriverError)
	dbsuite.StatementLogOf(t, capability).ClaimFailures(t, busyRefusalFailures)
}
