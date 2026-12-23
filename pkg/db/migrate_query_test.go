package db

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/db/internal/dbsuite"
	"github.com/vislake/speed/pkg/internal/sqlitedialect"
)

type queryProbeProduct struct{}

func (queryProbeProduct) probe() {}

func openMigrationTestDB(t *testing.T, dsn string) *gorm.DB {
	t.Helper()
	handle, err := gorm.Open(sqlitedialect.Open(dsn), &gorm.Config{Logger: logger.Discard})
	if err != nil {
		t.Fatalf("opening SQLite %s: %v", dsn, err)
	}
	pool, err := handle.DB()
	if err != nil {
		t.Fatalf("reaching the connection pool of %s: %v", dsn, err)
	}
	pool.SetMaxOpenConns(1)
	t.Cleanup(func() {
		if err := pool.Close(); err != nil {
			t.Errorf("closing %s: %v", dsn, err)
		}
	})
	return handle
}

// TestAppliedMigrationsReturnsEveryRecordOrderedByModuleAndFile checks the result order and the UTC times.
func TestAppliedMigrationsReturnsEveryRecordOrderedByModuleAndFile(t *testing.T) {
	handle := openMigrationTestDB(t, filepath.Join(t.TempDir(), "ordered.db"))
	zeta := declaring("zeta", migrationSet(SQLite, map[string]string{
		"0002_fill_zeta_rows.sql":   `INSERT INTO zeta_rows (id) VALUES (1)`,
		"0001_create_zeta_rows.sql": `CREATE TABLE zeta_rows (id INTEGER NOT NULL, PRIMARY KEY (id))`,
	}))
	zeta.Provides = []core.Provision{{Token: (*probeCapability)(nil)}}
	alpha := declaring("alpha", migrationSet(SQLite, map[string]string{
		"0001_fill_zeta_rows.sql": `INSERT INTO zeta_rows (id) VALUES (2)`,
	}))
	alpha.Requires = []core.Requirement{{Token: (*probeCapability)(nil)}}

	before := time.Now().UTC()
	if err := applyMigrations(t.Context(), settledRegistry(t, alpha, zeta), handle, SQLite, nil, discardingLogger()); err != nil {
		t.Fatalf("applying the fixture migrations: %v", err)
	}
	after := time.Now().UTC()

	got, err := AppliedMigrations(t.Context(), handle)
	if err != nil {
		t.Fatalf("reading the applied migrations: %v", err)
	}
	want := []MigrationRecord{
		{Module: "alpha", File: "0001_fill_zeta_rows.sql"},
		{Module: "zeta", File: "0001_create_zeta_rows.sql"},
		{Module: "zeta", File: "0002_fill_zeta_rows.sql"},
	}
	if len(got) != len(want) {
		t.Fatalf("AppliedMigrations returned %d records %+v, want %d", len(got), got, len(want))
	}
	for i, record := range got {
		if record.Module != want[i].Module || record.File != want[i].File {
			t.Errorf("record %d is %s/%s, want %s/%s", i, record.Module, record.File,
				want[i].Module, want[i].File)
		}
		if record.AppliedAt.Location() != time.UTC {
			t.Errorf("record %s/%s has AppliedAt in %v, want UTC", record.Module, record.File,
				record.AppliedAt.Location())
		}
		if record.AppliedAt.Before(before) || record.AppliedAt.After(after) {
			t.Errorf("record %s/%s has AppliedAt %v, want within %v..%v", record.Module, record.File,
				record.AppliedAt, before, after)
		}
	}
}

// TestAppliedMigrationsConvertsAppliedAtToUTC checks the conversion of a record written with a zone offset.
func TestAppliedMigrationsConvertsAppliedAtToUTC(t *testing.T) {
	handle := openMigrationTestDB(t, filepath.Join(t.TempDir(), "offset.db"))
	reg := settledRegistry(t, declaring("catalog", migrationSet(SQLite, map[string]string{
		"0001_create_widgets.sql": createWidgets,
	})))
	if err := applyMigrations(t.Context(), reg, handle, SQLite, nil, discardingLogger()); err != nil {
		t.Fatalf("applying the fixture migration: %v", err)
	}
	offset := time.FixedZone("UTC+2", 2*60*60)
	instant := time.Date(2026, time.December, 23, 12, 0, 0, 0, offset)
	if err := handle.Exec(`INSERT INTO db_migrations (module, file, applied_at) VALUES (?, ?, ?)`,
		"extra", "0001_extra.sql", instant).Error; err != nil {
		t.Fatalf("inserting a record written with a zone offset: %v", err)
	}

	got, err := AppliedMigrations(t.Context(), handle)
	if err != nil {
		t.Fatalf("reading the applied migrations: %v", err)
	}
	for _, record := range got {
		if record.File != "0001_extra.sql" {
			continue
		}
		if record.AppliedAt.Location() != time.UTC {
			t.Errorf("AppliedAt has location %v, want UTC", record.AppliedAt.Location())
		}
		if !record.AppliedAt.Equal(instant) {
			t.Errorf("AppliedAt is %v, want the same instant as %v", record.AppliedAt, instant)
		}
		return
	}
	t.Fatalf("AppliedMigrations returned %+v, and the inserted record is missing", got)
}

// TestAppliedMigrationsLeavesAnAbsentRecordTableUncreated checks that a missing table yields an empty slice and stays missing.
func TestAppliedMigrationsLeavesAnAbsentRecordTableUncreated(t *testing.T) {
	handle := openMigrationTestDB(t, filepath.Join(t.TempDir(), "absent.db"))
	got, err := AppliedMigrations(t.Context(), handle)
	if err != nil {
		t.Fatalf("AppliedMigrations on a database without the record table: %v", err)
	}
	if got == nil {
		t.Error("AppliedMigrations returned a nil slice, want an empty non-nil slice")
	}
	if len(got) != 0 {
		t.Errorf("AppliedMigrations returned %+v, want no records", got)
	}
	if hasTable(t, handle, recordTableName) {
		t.Error("AppliedMigrations created the migration record table")
	}
}

// TestAppliedMigrationsReadsThroughAReadOnlyConnection checks that the query succeeds on a mode=ro locator.
func TestAppliedMigrationsReadsThroughAReadOnlyConnection(t *testing.T) {
	path := filepath.Join(t.TempDir(), "read-only.db")
	writer := openMigrationTestDB(t, path)
	reg := settledRegistry(t, declaring("catalog", migrationSet(SQLite, map[string]string{
		"0001_create_widgets.sql": createWidgets,
	})))
	if err := applyMigrations(t.Context(), reg, writer, SQLite, nil, discardingLogger()); err != nil {
		t.Fatalf("applying the fixture migration: %v", err)
	}
	if err := Close(writer); err != nil {
		t.Fatalf("closing the writing connection: %v", err)
	}

	reader := openMigrationTestDB(t, "file:"+path+"?mode=ro")
	got, err := AppliedMigrations(t.Context(), reader)
	if err != nil {
		t.Fatalf("AppliedMigrations on a read-only connection: %v", err)
	}
	if len(got) != 1 || got[0].Module != "catalog" || got[0].File != "0001_create_widgets.sql" {
		t.Errorf("AppliedMigrations returned %+v, want catalog/0001_create_widgets.sql", got)
	}
}

// TestAppliedMigrationsWorksOnDeliveredOpenedAndHostBuiltHandles checks the three handle origins a host can query.
func TestAppliedMigrationsWorksOnDeliveredOpenedAndHostBuiltHandles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "handles.db")
	product := builtByNew(t, sqliteSpec(), path)
	reg := settledRegistry(t, declaring("catalog", migrationSet(SQLite, map[string]string{
		"0001_create_widgets.sql": createWidgets,
	})))
	if err := applyMigrations(t.Context(), reg, product.DB(), SQLite, nil, discardingLogger()); err != nil {
		t.Fatalf("applying the fixture migration: %v", err)
	}
	opened, err := product.Open(t.Context(), path)
	if err != nil {
		t.Fatalf("opening a second connection through Open: %v", err)
	}
	t.Cleanup(func() {
		if err := Close(opened); err != nil {
			t.Errorf("closing the Open connection: %v", err)
		}
	})
	host := openMigrationTestDB(t, path)

	for _, c := range []struct {
		name   string
		handle *gorm.DB
	}{
		{"the delivered handle", product.DB()},
		{"an Open handle", opened},
		{"a host-built handle", host},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, err := AppliedMigrations(t.Context(), c.handle)
			if err != nil {
				t.Fatalf("AppliedMigrations: %v", err)
			}
			if len(got) != 1 || got[0].Module != "catalog" || got[0].File != "0001_create_widgets.sql" {
				t.Errorf("AppliedMigrations returned %+v, want catalog/0001_create_widgets.sql", got)
			}
		})
	}
}

// TestAppliedMigrationsRefusesANilHandleAndReportsReadFailuresWithoutASentinel checks that neither failure carries a startup sentinel.
func TestAppliedMigrationsRefusesANilHandleAndReportsReadFailuresWithoutASentinel(t *testing.T) {
	startupSentinels := []error{
		ErrConnectFailed, ErrPluginFailed, ErrMigrationFailed, ErrMigrationLockTimeout, ErrForeignInstance,
	}
	assertPlain := func(t *testing.T, err error) {
		t.Helper()
		if err == nil {
			t.Fatal("got a nil error, want a refusal")
		}
		for _, sentinel := range startupSentinels {
			if errors.Is(err, sentinel) {
				t.Errorf("the error %v matches the startup sentinel %v", err, sentinel)
			}
		}
	}

	t.Run("nil handle", func(t *testing.T) {
		_, err := AppliedMigrations(t.Context(), nil)
		assertPlain(t, err)
	})
	t.Run("unreadable record table", func(t *testing.T) {
		handle := openMigrationTestDB(t, filepath.Join(t.TempDir(), "unreadable.db"))
		if err := handle.Exec("CREATE TABLE db_migrations (module TEXT NOT NULL)").Error; err != nil {
			t.Fatalf("preparing an unusable record table: %v", err)
		}
		_, err := AppliedMigrations(t.Context(), handle)
		assertPlain(t, err)
		if !strings.Contains(err.Error(), recordTableName) {
			t.Errorf("the error %q does not name the record table %q", err, recordTableName)
		}
	})
}

// TestDeclaredMigrationsAnswersAllRegisteredModulesWithoutADrive checks dependency ordering, file order and bodies on an undriven registry.
func TestDeclaredMigrationsAnswersAllRegisteredModulesWithoutADrive(t *testing.T) {
	zeta := declaring("zeta", migrationSet(SQLite, map[string]string{
		"0002_fill_zeta_rows.sql":   `INSERT INTO zeta_rows (id) VALUES (1)`,
		"0001_create_zeta_rows.sql": `CREATE TABLE zeta_rows (id INTEGER NOT NULL, PRIMARY KEY (id))`,
	}))
	zeta.Provides = []core.Provision{{Token: (*probeCapability)(nil)}}
	alpha := declaring("alpha", migrationSet(SQLite, map[string]string{
		"0001_fill_zeta_rows.sql": `INSERT INTO zeta_rows (id) VALUES (2)`,
	}))
	alpha.Requires = []core.Requirement{{Token: (*probeCapability)(nil)}}
	mysqlOnly := declaring("mysqlonly", migrationSet("mysql", map[string]string{
		"0001_create_mysql_rows.sql": `CREATE TABLE mysql_rows (id INTEGER)`,
	}))
	noMigrations := core.Module{Name: "plain"}

	reg := registryOf(alpha, zeta, mysqlOnly, noMigrations)
	if reg.Declaring("zeta") {
		t.Fatal("the fixture registry already has a declaring set, so the case cannot show the query needs no drive")
	}
	got, err := DeclaredMigrations(reg, SQLite)
	if err != nil {
		t.Fatalf("DeclaredMigrations: %v", err)
	}
	want := []PlannedMigration{
		{
			Module: "zeta", File: "0001_create_zeta_rows.sql",
			Body: `CREATE TABLE zeta_rows (id INTEGER NOT NULL, PRIMARY KEY (id))`,
		},
		{
			Module: "zeta", File: "0002_fill_zeta_rows.sql",
			Body: `INSERT INTO zeta_rows (id) VALUES (1)`,
		},
		{
			Module: "alpha", File: "0001_fill_zeta_rows.sql",
			Body: `INSERT INTO zeta_rows (id) VALUES (2)`,
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("DeclaredMigrations returned %+v, want %+v", got, want)
	}

	empty, err := DeclaredMigrations(registryOf(), SQLite)
	if err != nil {
		t.Fatalf("DeclaredMigrations on an empty registry: %v", err)
	}
	if empty == nil || len(empty) != 0 {
		t.Errorf("DeclaredMigrations on an empty registry returned %#v, want an empty non-nil slice", empty)
	}
	only, err := DeclaredMigrations(registryOf(mysqlOnly), SQLite)
	if err != nil {
		t.Fatalf("DeclaredMigrations for a module without a SQLite subdirectory: %v", err)
	}
	if only == nil || len(only) != 0 {
		t.Errorf("DeclaredMigrations for a module without a SQLite subdirectory returned %#v, want an empty non-nil slice", only)
	}
}

// TestDeclaredMigrationsRejectsAdmissionFailures checks the collection errors a migration run also rejects.
func TestDeclaredMigrationsRejectsAdmissionFailures(t *testing.T) {
	cases := []struct {
		name     string
		modules  []core.Module
		mentions []string
	}{
		{
			name: "a directory inside the dialect directory",
			modules: []core.Module{declaring("catalog", migrationSet(SQLite, map[string]string{
				"0001_create_widgets.sql":         createWidgets,
				"archive/0002_create_gadgets.sql": `CREATE TABLE gadgets (id INTEGER)`,
			}))},
			mentions: []string{"catalog", "archive"},
		},
		{
			name: "an entry that is not a sql file",
			modules: []core.Module{declaring("catalog", migrationSet(SQLite, map[string]string{
				"0001_create_widgets.sql": createWidgets,
				"NOTES.txt":               "not a migration",
			}))},
			mentions: []string{"catalog", "NOTES.txt"},
		},
		{
			name: "a duplicate file name within a module",
			modules: []core.Module{declaring("catalog",
				migrationSet(SQLite, map[string]string{"0001_create.sql": createWidgets}),
				migrationSet(SQLite, map[string]string{"0001_create.sql": `CREATE TABLE gadgets (id INTEGER)`}),
			)},
			mentions: []string{"catalog", "0001_create.sql"},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := DeclaredMigrations(registryOf(c.modules...), SQLite)
			if !errors.Is(err, ErrMigrationFailed) {
				t.Fatalf("DeclaredMigrations returned %v, want ErrMigrationFailed", err)
			}
			for _, want := range c.mentions {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("the error %q does not name %q", err, want)
				}
			}
		})
	}
}

// TestARunsAppliedMigrationsAreDeclaredMigrationsFilteredToTheDeclaringSet checks that a run applies the declared set filtered to its declaring modules, in order.
func TestARunsAppliedMigrationsAreDeclaredMigrationsFilteredToTheDeclaringSet(t *testing.T) {
	widgets := declaring("widgets", migrationSet(SQLite, map[string]string{
		"0001_create_widgets.sql": createWidgets,
		"0002_fill_widgets.sql":   `INSERT INTO widgets (id) VALUES (1)`,
	}))
	widgets.Provides = []core.Provision{{Token: (*probeCapability)(nil)}}
	widgets.New = func(context.Context, *core.Registry) (any, error) { return queryProbeProduct{}, nil }
	catalog := declaring("catalog", migrationSet(SQLite, map[string]string{
		"0001_create_catalog.sql": `CREATE TABLE catalog_rows (id INTEGER NOT NULL, PRIMARY KEY (id))`,
	}))
	catalog.Requires = []core.Requirement{{Token: (*probeCapability)(nil)}}
	outsider := declaring("outsider", migrationSet(SQLite, map[string]string{
		"0001_create_outsider.sql": `CREATE TABLE outsider_rows (id INTEGER NOT NULL, PRIMARY KEY (id))`,
	}))

	declared, err := DeclaredMigrations(registryOf(outsider, widgets, catalog), SQLite)
	if err != nil {
		t.Fatalf("DeclaredMigrations: %v", err)
	}
	want := make([]recordRow, 0, 3)
	for _, migration := range declared {
		if migration.Module == "widgets" || migration.Module == "catalog" {
			want = append(want, recordRow{Module: migration.Module, File: migration.File})
		}
	}

	handle := dbsuite.OpenSQLite(t)
	if err := driveWith(t, handle, SQLite, []string{"widgets", "catalog"}, outsider, widgets, catalog); err != nil {
		t.Fatalf("applying the declared migrations: %v", err)
	}
	var got []recordRow
	if err := handle.Raw(`SELECT module, file FROM db_migrations ORDER BY rowid`).Scan(&got).Error; err != nil {
		t.Fatalf("reading the migration record table in apply order: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("the run applied %+v, want DeclaredMigrations filtered to the declaring modules: %+v",
			got, want)
	}
	if hasTable(t, handle, "outsider_rows") {
		t.Error("a migration of a module outside the declaring set was applied")
	}
}

// TestAppliedMigrationsReportsFailuresCheckingForTheRecordTable checks that a
// failed existence check or read is an error, not an absent table: a cancelled
// context and a closed pool each fail instead of answering "no records".
func TestAppliedMigrationsReportsFailuresCheckingForTheRecordTable(t *testing.T) {
	startupSentinels := []error{
		ErrConnectFailed, ErrPluginFailed, ErrMigrationFailed, ErrMigrationLockTimeout, ErrForeignInstance,
	}
	assertPlainError := func(t *testing.T, err error) {
		t.Helper()
		if err == nil {
			t.Fatal("got no error, want the failure checking or reading the record table")
		}
		for _, sentinel := range startupSentinels {
			if errors.Is(err, sentinel) {
				t.Errorf("the error %v matches the startup sentinel %v", err, sentinel)
			}
		}
	}
	setup := func(t *testing.T, path string) *gorm.DB {
		t.Helper()
		handle := openMigrationTestDB(t, path)
		if err := handle.Exec(createRecordTable).Error; err != nil {
			t.Fatalf("creating the migration record table: %v", err)
		}
		if err := handle.Exec(insertRecord, "catalog", "0001_create_widgets.sql", time.Now().UTC()).Error; err != nil {
			t.Fatalf("inserting a recorded migration: %v", err)
		}
		return handle
	}

	t.Run("cancelled context", func(t *testing.T) {
		handle := setup(t, filepath.Join(t.TempDir(), "cancelled.db"))
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		_, err := AppliedMigrations(ctx, handle)
		assertPlainError(t, err)
	})
	t.Run("closed pool", func(t *testing.T) {
		handle := setup(t, filepath.Join(t.TempDir(), "closed.db"))
		pool, err := handle.DB()
		if err != nil {
			t.Fatalf("reaching the connection pool: %v", err)
		}
		if err = pool.Close(); err != nil {
			t.Fatalf("closing the connection pool: %v", err)
		}
		_, err = AppliedMigrations(t.Context(), handle)
		assertPlainError(t, err)
	})
}
