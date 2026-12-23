package db

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/internal/sqlitedialect"
)

func openHookTestDB(t *testing.T, path string) *gorm.DB {
	t.Helper()
	handle, err := gorm.Open(sqlitedialect.Open(path), &gorm.Config{Logger: logger.Discard})
	if err != nil {
		t.Fatalf("opening SQLite %s: %v", path, err)
	}
	pool, err := handle.DB()
	if err != nil {
		t.Fatalf("reaching the connection pool of %s: %v", path, err)
	}
	t.Cleanup(func() {
		if err := pool.Close(); err != nil {
			t.Errorf("closing %s: %v", path, err)
		}
	})
	return handle
}

func withBeforeMigrate(module core.Module, hooks ...BeforeMigrate) core.Module {
	resources := append([]any(nil), module.Resources...)
	for _, hook := range hooks {
		resources = append(resources, hook)
	}
	module.Resources = resources
	return module
}

type hookObservation struct {
	module        string
	pending       []PlannedMigration
	records       []recordRow
	widgetsExists bool
	contextSeen   bool
}

// TestBeforeMigrateHooksSeePendingMigrationsBeforeTheFirstIsApplied checks that
// hooks receive the pending list in apply order, before any migration runs, and
// are skipped on a run with nothing pending.
func TestBeforeMigrateHooksSeePendingMigrationsBeforeTheFirstIsApplied(t *testing.T) {
	handle := openHookTestDB(t, filepath.Join(t.TempDir(), "hooks.db"))
	type contextKey struct{}
	ctx := context.WithValue(t.Context(), contextKey{}, "migrate")
	var calls []hookObservation
	observe := func(module string) func(context.Context, []PlannedMigration) error {
		return func(hookCtx context.Context, pending []PlannedMigration) error {
			var records []recordRow
			if err := handle.Raw(selectRecords).Scan(&records).Error; err != nil {
				return err
			}
			calls = append(calls, hookObservation{
				module:        module,
				pending:       slices.Clone(pending),
				records:       records,
				widgetsExists: hasTable(t, handle, "zeta_rows"),
				contextSeen:   hookCtx.Value(contextKey{}) == "migrate",
			})
			return nil
		}
	}
	build := func(extraAlpha bool) *core.Registry {
		zeta := declaring("zeta", migrationSet(SQLite, map[string]string{
			"0001_create_zeta_rows.sql": `CREATE TABLE zeta_rows (id INTEGER NOT NULL, PRIMARY KEY (id))`,
			"0002_fill_zeta_rows.sql":   `INSERT INTO zeta_rows (id) VALUES (1)`,
		}))
		zeta.Provides = []core.Provision{{Token: (*probeCapability)(nil)}}
		zeta = withBeforeMigrate(zeta,
			BeforeMigrate{Run: observe("zeta-first")},
			BeforeMigrate{Run: observe("zeta-second")})

		alphaFiles := map[string]string{
			"0001_fill_zeta_rows.sql": `INSERT INTO zeta_rows (id) VALUES (2)`,
		}
		if extraAlpha {
			alphaFiles["0002_fill_more_zeta_rows.sql"] = `INSERT INTO zeta_rows (id) VALUES (3)`
		}
		alpha := declaring("alpha", migrationSet(SQLite, alphaFiles))
		alpha.Requires = []core.Requirement{{Token: (*probeCapability)(nil)}}
		alpha = withBeforeMigrate(alpha, BeforeMigrate{Run: observe("alpha")})
		return settledRegistry(t, alpha, zeta)
	}

	firstPending := []PlannedMigration{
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
	if err := applyMigrations(ctx, build(false), handle, SQLite, nil, discardingLogger()); err != nil {
		t.Fatalf("applying the fixture migrations: %v", err)
	}
	wantOrder := []string{"zeta-first", "zeta-second", "alpha"}
	if len(calls) != len(wantOrder) {
		t.Fatalf("the hooks were called %d times, want %d: %+v", len(calls), len(wantOrder), calls)
	}
	for i, call := range calls {
		if call.module != wantOrder[i] {
			t.Errorf("hook call %d came from %q, want %q", i, call.module, wantOrder[i])
		}
		if !reflect.DeepEqual(call.pending, firstPending) {
			t.Errorf("hook %q saw pending %+v, want %+v", call.module, call.pending, firstPending)
		}
		if len(call.records) != 0 {
			t.Errorf("hook %q observed recorded migrations %v before applying, want none",
				call.module, call.records)
		}
		if call.widgetsExists {
			t.Errorf("hook %q observed zeta_rows already created, so a migration ran before the hook",
				call.module)
		}
		if !call.contextSeen {
			t.Errorf("hook %q did not receive the context Migrate was given", call.module)
		}
	}
	if !hasTable(t, handle, "zeta_rows") {
		t.Error("the pending migration was not applied after the hooks returned")
	}
	if rows := recordedMigrations(t, handle); len(rows) != len(firstPending) {
		t.Errorf("the record table holds %v, want %d records", rows, len(firstPending))
	}

	calls = nil
	if err := applyMigrations(ctx, build(false), handle, SQLite, nil, discardingLogger()); err != nil {
		t.Fatalf("applying a second time: %v", err)
	}
	if len(calls) != 0 {
		t.Errorf("a run with nothing pending called %d hooks: %+v", len(calls), calls)
	}

	calls = nil
	if err := applyMigrations(ctx, build(true), handle, SQLite, nil, discardingLogger()); err != nil {
		t.Fatalf("applying after adding one migration: %v", err)
	}
	oneNew := []PlannedMigration{{
		Module: "alpha", File: "0002_fill_more_zeta_rows.sql",
		Body: `INSERT INTO zeta_rows (id) VALUES (3)`,
	}}
	if len(calls) != len(wantOrder) {
		t.Fatalf("the hooks were called %d times after one file was added, want %d", len(calls), len(wantOrder))
	}
	for _, call := range calls {
		if !reflect.DeepEqual(call.pending, oneNew) {
			t.Errorf("hook %q saw pending %+v, want only the new file %+v", call.module, call.pending, oneNew)
		}
		if len(call.records) != len(firstPending) {
			t.Errorf("hook %q observed %d recorded migrations, want the %d already applied",
				call.module, len(call.records), len(firstPending))
		}
	}
}

// TestBeforeMigrateHookFailureStopsTheRunBeforeAnyMigration checks that a failing
// hook stops later hooks, wraps both sentinels, and leaves the database untouched.
func TestBeforeMigrateHookFailureStopsTheRunBeforeAnyMigration(t *testing.T) {
	handle := openHookTestDB(t, filepath.Join(t.TempDir(), "hook-failure.db"))
	lock := &probeLock{handle: handle}
	errHook := errors.New("the snapshot was refused")
	var called []string
	zeta := declaring("zeta", migrationSet(SQLite, map[string]string{
		"0001_create_zeta_rows.sql": `CREATE TABLE zeta_rows (id INTEGER NOT NULL, PRIMARY KEY (id))`,
	}))
	zeta.Provides = []core.Provision{{Token: (*probeCapability)(nil)}}
	zeta = withBeforeMigrate(zeta, BeforeMigrate{Run: func(context.Context, []PlannedMigration) error {
		called = append(called, "zeta")
		return errHook
	}})
	alpha := declaring("alpha", migrationSet(SQLite, map[string]string{
		"0001_create_alpha_rows.sql": `CREATE TABLE alpha_rows (id INTEGER NOT NULL, PRIMARY KEY (id))`,
	}))
	alpha.Requires = []core.Requirement{{Token: (*probeCapability)(nil)}}
	alpha = withBeforeMigrate(alpha, BeforeMigrate{Run: func(context.Context, []PlannedMigration) error {
		called = append(called, "alpha")
		return nil
	}})

	err := applyMigrations(t.Context(), settledRegistry(t, alpha, zeta), handle, SQLite, lock, discardingLogger())
	if !errors.Is(err, ErrMigrationFailed) {
		t.Fatalf("a failing hook reported %v, want ErrMigrationFailed", err)
	}
	if lock.acquires != 1 || lock.releases != 1 {
		t.Errorf("the mutex was taken %d times and released %d when a hook failed, want once each",
			lock.acquires, lock.releases)
	}
	if !errors.Is(err, errHook) {
		t.Errorf("the error %v does not carry the hook's own error", err)
	}
	for _, want := range []string{"zeta", "no migration of this run was applied"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the error %q does not mention %q", err, want)
		}
	}
	if !reflect.DeepEqual(called, []string{"zeta"}) {
		t.Errorf("hook calls were %v, want only zeta's: the hook after the failure must not run", called)
	}
	for _, table := range []string{"zeta_rows", "alpha_rows"} {
		if hasTable(t, handle, table) {
			t.Errorf("table %q was created although a hook failed before any migration", table)
		}
	}
	if rows := recordedMigrations(t, handle); len(rows) != 0 {
		t.Errorf("the record table holds %v although a hook failed before any migration", rows)
	}
}

// TestBeforeMigrateHookCannotChangeTheRunOrWhatALaterHookSees checks that each
// hook receives its own copy of the pending slice.
func TestBeforeMigrateHookCannotChangeTheRunOrWhatALaterHookSees(t *testing.T) {
	handle := openHookTestDB(t, filepath.Join(t.TempDir(), "hook-mutation.db"))
	wantPending := []PlannedMigration{
		{Module: "catalog", File: "0001_create_widgets.sql", Body: createWidgets},
		{Module: "catalog", File: "0002_fill_widgets.sql", Body: `INSERT INTO widgets (id) VALUES (1)`},
	}
	var secondSaw []PlannedMigration
	catalog := declaring("catalog", migrationSet(SQLite, map[string]string{
		"0001_create_widgets.sql": createWidgets,
		"0002_fill_widgets.sql":   `INSERT INTO widgets (id) VALUES (1)`,
	}))
	catalog = withBeforeMigrate(catalog,
		BeforeMigrate{Run: func(_ context.Context, pending []PlannedMigration) error {
			pending[0].File = "tampered.sql"
			pending[0].Body = `DROP TABLE widgets`
			mutated := append(pending, PlannedMigration{
				Module: "catalog", File: "extra.sql", Body: `SELECT 1`,
			})
			if len(mutated) != len(wantPending)+1 {
				return errors.New("the hook did not receive its own slice to extend")
			}
			return nil
		}},
		BeforeMigrate{Run: func(_ context.Context, pending []PlannedMigration) error {
			secondSaw = slices.Clone(pending)
			return nil
		}},
	)

	if err := applyMigrations(t.Context(), settledRegistry(t, catalog), handle, SQLite, nil, discardingLogger()); err != nil {
		t.Fatalf("applying after a mutating hook: %v", err)
	}
	if !reflect.DeepEqual(secondSaw, wantPending) {
		t.Errorf("the later hook saw %+v, want the unchanged pending list %+v", secondSaw, wantPending)
	}
	if !hasTable(t, handle, "widgets") {
		t.Error("the migration named by the pending list before the hook changed it was not applied")
	}
	records, err := AppliedMigrations(t.Context(), handle)
	if err != nil {
		t.Fatalf("reading the applied migrations: %v", err)
	}
	wantRecords := []MigrationRecord{
		{Module: "catalog", File: "0001_create_widgets.sql"},
		{Module: "catalog", File: "0002_fill_widgets.sql"},
	}
	if len(records) != len(wantRecords) {
		t.Fatalf("the record table holds %+v, want %+v", records, wantRecords)
	}
	for i := range wantRecords {
		if records[i].Module != wantRecords[i].Module || records[i].File != wantRecords[i].File {
			t.Errorf("record %d is %s/%s, want %s/%s", i, records[i].Module, records[i].File,
				wantRecords[i].Module, wantRecords[i].File)
		}
	}
}

// TestBeforeMigrateHookWithoutRunFailsTheRun checks that a declaration with no
// Run fails even when nothing is pending, and before any migration otherwise.
func TestBeforeMigrateHookWithoutRunFailsTheRun(t *testing.T) {
	catalog := declaring("catalog", migrationSet(SQLite, map[string]string{
		"0001_create_widgets.sql": createWidgets,
	}))
	t.Run("nothing pending", func(t *testing.T) {
		handle := openHookTestDB(t, filepath.Join(t.TempDir(), "nil-run-empty.db"))
		if err := applyMigrations(t.Context(), settledRegistry(t, catalog), handle, SQLite, nil, discardingLogger()); err != nil {
			t.Fatalf("preparing the applied database: %v", err)
		}
		lock := &probeLock{handle: handle}
		broken := core.Module{Name: "nohook", Resources: []any{BeforeMigrate{}}}
		err := applyMigrations(t.Context(), settledRegistry(t, catalog, broken), handle, SQLite, lock, discardingLogger())
		if !errors.Is(err, ErrMigrationFailed) {
			t.Fatalf("a nil Run with nothing pending reported %v, want ErrMigrationFailed", err)
		}
		if lock.acquires != 1 || lock.releases != 1 {
			t.Errorf("the mutex was taken %d times and released %d when a nil Run failed with nothing "+
				"pending, want once each", lock.acquires, lock.releases)
		}
		if !strings.Contains(err.Error(), "nohook") {
			t.Errorf("the error %q does not name the declaring module", err)
		}
	})
	t.Run("migrations pending", func(t *testing.T) {
		handle := openHookTestDB(t, filepath.Join(t.TempDir(), "nil-run-pending.db"))
		lock := &probeLock{handle: handle}
		broken := withBeforeMigrate(catalog, BeforeMigrate{})
		err := applyMigrations(t.Context(), settledRegistry(t, broken), handle, SQLite, lock, discardingLogger())
		if !errors.Is(err, ErrMigrationFailed) {
			t.Fatalf("a nil Run with pending migrations reported %v, want ErrMigrationFailed", err)
		}
		if lock.acquires != 1 || lock.releases != 1 {
			t.Errorf("the mutex was taken %d times and released %d when a nil Run failed with migrations "+
				"pending, want once each", lock.acquires, lock.releases)
		}
		if !strings.Contains(err.Error(), "catalog") {
			t.Errorf("the error %q does not name the declaring module", err)
		}
		assertNothingWasApplied(t, handle)
	})
}

// TestBeforeMigrateHookOutsideTheDeclaringSetIsNotCalled checks that a hook from
// a module this drive does not include is left alone.
func TestBeforeMigrateHookOutsideTheDeclaringSetIsNotCalled(t *testing.T) {
	handle := openHookTestDB(t, filepath.Join(t.TempDir(), "outside-hook.db"))
	var called []string
	inside := declaring("inside", migrationSet(SQLite, map[string]string{
		"0001_create_widgets.sql": createWidgets,
	}))
	inside = withBeforeMigrate(inside, BeforeMigrate{Run: func(context.Context, []PlannedMigration) error {
		called = append(called, "inside")
		return nil
	}})
	outside := declaring("outside", migrationSet(SQLite, map[string]string{
		"0001_create_gadgets.sql": `CREATE TABLE gadgets (id INTEGER NOT NULL, PRIMARY KEY (id))`,
	}))
	outside = withBeforeMigrate(outside, BeforeMigrate{Run: func(context.Context, []PlannedMigration) error {
		called = append(called, "outside")
		return nil
	}})

	if err := driveSpec(t, handle, SQLite, []string{"inside"}, nil, inside, outside); err != nil {
		t.Fatalf("driving the migrations of inside: %v", err)
	}
	if !reflect.DeepEqual(called, []string{"inside"}) {
		t.Errorf("hook calls were %v, want only inside's", called)
	}
	if !hasTable(t, handle, "widgets") {
		t.Error("the included module's migration was not applied")
	}
	if hasTable(t, handle, "gadgets") {
		t.Error("the excluded module's migration was applied")
	}
}

type observingLock struct {
	held             bool
	hookRanWhileHeld bool
}

func (l *observingLock) Acquire(context.Context, *sql.Conn) error {
	l.held = true
	return nil
}

func (l *observingLock) Release(context.Context, *sql.Conn) error {
	l.held = false
	return nil
}

var _ MigrationLock = (*observingLock)(nil)

// TestBeforeMigrateHooksRunUnderTheMutex checks that the mutex is held while a
// hook runs.
func TestBeforeMigrateHooksRunUnderTheMutex(t *testing.T) {
	handle := openHookTestDB(t, filepath.Join(t.TempDir(), "hook-mutex.db"))
	lock := &observingLock{}
	catalog := declaring("catalog", migrationSet(SQLite, map[string]string{
		"0001_create_widgets.sql": createWidgets,
	}))
	catalog = withBeforeMigrate(catalog, BeforeMigrate{Run: func(context.Context, []PlannedMigration) error {
		lock.hookRanWhileHeld = lock.held
		return nil
	}})
	if err := applyMigrations(t.Context(), settledRegistry(t, catalog), handle, SQLite, lock, discardingLogger()); err != nil {
		t.Fatalf("applying under the observing mutex: %v", err)
	}
	if !lock.hookRanWhileHeld {
		t.Error("the hook ran while the migration mutex was not held")
	}
}
