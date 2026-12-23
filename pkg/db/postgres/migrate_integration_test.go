//go:build integration

package postgres_test

import (
	"testing"
	"time"

	"github.com/vislake/speed/pkg/db"
	"github.com/vislake/speed/pkg/internal/pgpool/pgtest"
)

// TestAppliedMigrationsOnAFreshDatabaseAndAfterARun checks the read-only query on a host-built handle before assembly and after a run records a migration.
func TestAppliedMigrationsOnAFreshDatabaseAndAfterARun(t *testing.T) {
	dsn := pgtest.Acquire(t)
	direct := open(t, dsn)

	fresh, err := db.AppliedMigrations(t.Context(), direct)
	if err != nil {
		t.Fatalf("AppliedMigrations on a fresh database: %v", err)
	}
	if fresh == nil || len(fresh) != 0 {
		t.Errorf("AppliedMigrations on a fresh database returned %#v, want an empty non-nil slice", fresh)
	}
	if tableExists(t, direct, "db_migrations") {
		t.Error("AppliedMigrations created the migration record table")
	}

	if _, assemblyErr := runAssembly(t, dsn); assemblyErr != nil {
		t.Fatalf("running the assembly that applies migrations: %v", assemblyErr)
	}
	applied, err := db.AppliedMigrations(t.Context(), direct)
	if err != nil {
		t.Fatalf("AppliedMigrations after a migration run: %v", err)
	}
	if len(applied) != 1 || applied[0].Module != dependantName || applied[0].File != dependantFile {
		t.Fatalf("AppliedMigrations returned %+v, want %s/%s", applied, dependantName, dependantFile)
	}
	after := time.Now().UTC()
	if applied[0].AppliedAt.Location() != time.UTC || applied[0].AppliedAt.IsZero() {
		t.Errorf("AppliedAt is %v, want a non-zero UTC time", applied[0].AppliedAt)
	}
	if applied[0].AppliedAt.After(after) {
		t.Errorf("AppliedAt is %v, later than the test's clock %v", applied[0].AppliedAt, after)
	}
}
