package sqlite_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/db"
	"github.com/vislake/speed/pkg/db/internal/dbsuite"
	"github.com/vislake/speed/pkg/db/sqlite"
)

// TestSQLiteModuleDeclaresExclusive checks that this module declares the exclusive item with a
// description and accepts the configuration with it turned on or left out.
func TestSQLiteModuleDeclaresExclusive(t *testing.T) {
	schema := firstSchema(t)
	item, declared := schema.Items["exclusive"]
	if !declared {
		t.Fatal("the module declares no exclusive item, so a host cannot turn the process lock on")
	}
	if item.Description == "" {
		t.Error("the exclusive item has no description, so help output does not say what it does")
	}

	dir := t.TempDir()
	for _, body := range []string{
		fmt.Sprintf(`{"db":{"sqlite":{"dsn":%q}}}`, filepath.Join(dir, "default.db")),
		fmt.Sprintf(`{"db":{"sqlite":{"dsn":%q,"exclusive":true}}}`, filepath.Join(dir, "enabled.db")),
	} {
		if _, err := load(t, body, sqlite.Module()); err != nil {
			t.Errorf("loading %s: %v", body, err)
		}
	}
}

// TestExclusiveLockIsHeldForTheDriveAndReleasedAtClose checks that an assembly with exclusive
// turned on creates the lock file, holds the process lock until its Close stage runs, and drops
// the lock then.
func TestExclusiveLockIsHeldForTheDriveAndReleasedAtClose(t *testing.T) {
	dir := t.TempDir()
	dsn := filepath.Join(dir, "exclusive.db")
	body := fmt.Sprintf(`{"db":{"sqlite":{"dsn":%q,"exclusive":true}}}`, dsn)

	p := newProbe()
	reg := assembly(t, body, sqlite.Module(), catalog(), p.module())
	instance, stop := startAssembly(t, reg, p)
	if !instance.DB().Migrator().HasTable("widgets") {
		t.Error("the assembly with exclusive on did not apply the migration")
	}

	info, err := os.Stat(dsn + ".lock")
	if err != nil {
		t.Fatalf("the assembly with exclusive on did not create %s: %v", dsn+".lock", err)
	}
	if info.Size() != 0 {
		t.Errorf("the lock file holds %d bytes, want it empty", info.Size())
	}
	if got := probeLock(t, dsn, ""); got != "lock=in-use" {
		t.Errorf("a child process saw %s while the assembly ran, want lock=in-use", got)
	}
	if err := stop(); err != nil {
		t.Fatalf("shutting down the assembly: %v", err)
	}
	if got := probeLock(t, dsn, ""); got != "lock=free" {
		t.Errorf("a child process saw %s after the assembly closed, want lock=free", got)
	}
}

// TestExclusiveLockRefusesStartWhileAnotherProcessHoldsTheFile checks that a file lock held by
// another process fails New with ErrDatabaseInUse without migrating, and leaves no lock behind
// once that process exits.
func TestExclusiveLockRefusesStartWhileAnotherProcessHoldsTheFile(t *testing.T) {
	dir := t.TempDir()
	dsn := filepath.Join(dir, "contended.db")
	resolved := resolvedDatabasePath(t, dsn)
	holder := startLockHolder(t, dsn, "")

	body := fmt.Sprintf(`{"db":{"sqlite":{"dsn":%q,"exclusive":true}}}`, dsn)
	p := newProbe()
	reg := assembly(t, body, sqlite.Module(), catalog(), p.module())
	_, err := execute(t, reg, p)
	if err == nil {
		t.Fatal("an assembly with exclusive on started while another process held the file lock")
	}
	requireDatabaseInUse(t, err, resolved, holder)

	if _, statErr := os.Stat(dsn); statErr == nil {
		handle := open(t, dsn)
		for _, table := range []string{"widgets", "db_migrations"} {
			if handle.Migrator().HasTable(table) {
				t.Errorf("table %q exists in the database behind the refused start, want no migration applied", table)
			}
		}
	} else if !errors.Is(statErr, os.ErrNotExist) {
		t.Errorf("stat on the database file after the refused start: %v", statErr)
	}

	holder.stopGraceful()

	p = newProbe()
	reg = assembly(t, body, sqlite.Module(), catalog(), p.module())
	instance, stop := startAssembly(t, reg, p)
	if !instance.DB().Migrator().HasTable("widgets") {
		t.Error("the assembly after the child exited did not apply the migration")
	}
	if err := stop(); err != nil {
		t.Fatalf("shutting down the assembly after the child exited: %v", err)
	}
	if got := probeLock(t, dsn, ""); got != "lock=free" {
		t.Errorf("a child process saw %s after the assembly closed, want lock=free", got)
	}
}

// TestAssemblyWithoutExclusiveStartsBesideAChildProcessLock checks that leaving exclusive out
// keeps the default: the assembly starts and migrates even while another process holds the lock.
func TestAssemblyWithoutExclusiveStartsBesideAChildProcessLock(t *testing.T) {
	dir := t.TempDir()
	dsn := filepath.Join(dir, "default.db")
	holder := startLockHolder(t, dsn, "")

	body := fmt.Sprintf(`{"db":{"sqlite":{"dsn":%q}}}`, dsn)
	p := newProbe()
	reg := assembly(t, body, sqlite.Module(), catalog(), p.module())
	instance, stop := startAssembly(t, reg, p)
	if !instance.DB().Migrator().HasTable("widgets") {
		t.Error("the assembly without exclusive did not apply the migration while another process held the file lock")
	}
	if got := probeLock(t, dsn, ""); got != "lock=in-use" {
		t.Errorf("probe saw %s while the child holder ran, want lock=in-use", got)
	}
	if err := stop(); err != nil {
		t.Fatalf("shutting down the assembly: %v", err)
	}

	holder.stopGraceful()
	if got := probeLock(t, dsn, ""); got != "lock=free" {
		t.Errorf("a child process saw %s after the holder exited, want lock=free", got)
	}
}

// TestExclusiveLockTakesNoLockForMemoryAndReadOnlyLocators checks that exclusive starts an
// assembly on an in-memory and on a read-only locator without creating a lock file or holding a
// lock.
func TestExclusiveLockTakesNoLockForMemoryAndReadOnlyLocators(t *testing.T) {
	t.Run("an in-memory locator", func(t *testing.T) {
		dir := t.TempDir()
		t.Chdir(dir)

		body := `{"db":{"sqlite":{"dsn":":memory:","exclusive":true}}}`
		p := newProbe()
		reg := assembly(t, body, sqlite.Module(), catalog(), p.module())
		instance, stop := startAssembly(t, reg, p)
		if !instance.DB().Migrator().HasTable("widgets") {
			t.Error("the in-memory assembly did not apply the migration")
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("reading the working directory: %v", err)
		}
		if len(entries) != 0 {
			var names []string
			for _, entry := range entries {
				names = append(names, entry.Name())
			}
			t.Errorf("the in-memory assembly left %v in the working directory, want no lock file", names)
		}
		if err := stop(); err != nil {
			t.Fatalf("shutting down the in-memory assembly: %v", err)
		}
	})

	t.Run("a read-only file locator", func(t *testing.T) {
		dir := t.TempDir()
		dsn := filepath.Join(dir, "read-only.db")

		prepareBody := fmt.Sprintf(`{"db":{"sqlite":{"dsn":%q}}}`, dsn)
		prepareProbe := newProbe()
		prepareReg := assembly(t, prepareBody, sqlite.Module(), catalog(), prepareProbe.module())
		_, stopPrepare := startAssembly(t, prepareReg, prepareProbe)
		if err := stopPrepare(); err != nil {
			t.Fatalf("shutting down the assembly that created the database: %v", err)
		}

		body := fmt.Sprintf(`{"db":{"sqlite":{"dsn":%q,"exclusive":true}}}`, "file:"+dsn+"?mode=ro")
		p := newProbe()
		reg := assembly(t, body, sqlite.Module(), catalog(), p.module())
		instance, stop := startAssembly(t, reg, p)
		if !instance.DB().Migrator().HasTable("widgets") {
			t.Error("the read-only assembly does not see the table the migration created")
		}
		if _, err := os.Stat(dsn + ".lock"); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("stat on the lock file beside the read-only locator gave %v, want os.ErrNotExist", err)
		}
		if got := probeLock(t, dsn, ""); got != "lock=free" {
			t.Errorf("a child process saw %s while the read-only assembly ran, want lock=free", got)
		}
		if err := stop(); err != nil {
			t.Fatalf("shutting down the read-only assembly: %v", err)
		}
	})
}

// TestExtraHandleFromOpenTakesNoSecondLock checks that a handle built by Database.Open on a
// process-locked file works and leaves the module's release as the only hold on the lock.
func TestExtraHandleFromOpenTakesNoSecondLock(t *testing.T) {
	dir := t.TempDir()
	dsn := filepath.Join(dir, "opened.db")
	body := fmt.Sprintf(`{"db":{"sqlite":{"dsn":%q,"exclusive":true}}}`, dsn)

	p := newProbe()
	reg := assembly(t, body, sqlite.Module(), catalog(), p.module())
	instance, stop := startAssembly(t, reg, p)

	extra, err := instance.Open(t.Context(), dsn)
	if err != nil {
		t.Fatalf("Open on the locked database file: %v", err)
	}
	closed := false
	t.Cleanup(func() {
		if !closed {
			_ = db.Close(extra)
		}
	})
	if err := extra.Exec("CREATE TABLE opened_through_extra (id INTEGER PRIMARY KEY)").Error; err != nil {
		t.Errorf("a write through the handle Open built failed: %v", err)
	}
	if !extra.Migrator().HasTable("opened_through_extra") {
		t.Error("the table created through the handle Open built is missing")
	}

	if err := stop(); err != nil {
		t.Fatalf("shutting down the assembly: %v", err)
	}
	if got := probeLock(t, dsn, ""); got != "lock=free" {
		t.Errorf("a child process saw %s after the assembly closed while the handle Open built stayed open, want lock=free", got)
	}
	if err := db.Close(extra); err != nil {
		t.Errorf("closing the handle Open built: %v", err)
	}
	closed = true
}

// TestAssemblyWithExclusiveSharesTheHostsLockInTheSameProcess checks that a host holding
// LockDatabase keeps the file lock through the life of an assembly with exclusive on, until the
// host's own release.
func TestAssemblyWithExclusiveSharesTheHostsLockInTheSameProcess(t *testing.T) {
	dir := t.TempDir()
	dsn := filepath.Join(dir, "shared-in-process.db")
	hostRelease, err := sqlite.LockDatabase(dsn)
	if err != nil {
		t.Fatalf("LockDatabase(%q): %v", dsn, err)
	}
	hostHeld := true
	t.Cleanup(func() {
		if hostHeld {
			_ = hostRelease()
		}
	})

	body := fmt.Sprintf(`{"db":{"sqlite":{"dsn":%q,"exclusive":true}}}`, dsn)
	p := newProbe()
	reg := assembly(t, body, sqlite.Module(), catalog(), p.module())
	instance, stop := startAssembly(t, reg, p)
	if !instance.DB().Migrator().HasTable("widgets") {
		t.Error("the assembly sharing the host's lock did not apply the migration")
	}
	if got := probeLock(t, dsn, ""); got != "lock=in-use" {
		t.Errorf("a child process saw %s while the host and the assembly held the lock, want lock=in-use", got)
	}
	if err := stop(); err != nil {
		t.Fatalf("shutting down the assembly: %v", err)
	}
	if got := probeLock(t, dsn, ""); got != "lock=in-use" {
		t.Errorf("a child process saw %s after the assembly closed, want lock=in-use while the host still holds it", got)
	}
	if err := hostRelease(); err != nil {
		t.Fatalf("releasing the host's lock: %v", err)
	}
	hostHeld = false
	if got := probeLock(t, dsn, ""); got != "lock=free" {
		t.Errorf("a child process saw %s after the host released its lock, want lock=free", got)
	}
}

// TestExclusiveLockIsReleasedWhenInitFails checks that a failure in a later module's Init releases
// the process lock the SQLite module took during New.
func TestExclusiveLockIsReleasedWhenInitFails(t *testing.T) {
	dir := t.TempDir()
	dsn := filepath.Join(dir, "init-failure.db")
	body := fmt.Sprintf(`{"db":{"sqlite":{"dsn":%q,"exclusive":true}}}`, dsn)
	failing := core.Module{
		Name:     "failing",
		Requires: []core.Requirement{{Token: (*db.Database)(nil)}},
		New:      func(context.Context, *core.Registry) (any, error) { return nil, nil },
		Init:     func(context.Context, *core.Registry, any) error { return errors.New("init failure") },
	}
	reg := assembly(t, body, sqlite.Module(), catalog(), failing)
	if err := executeToEnd(t, reg); err == nil {
		t.Fatal("the assembly succeeded even though a later module's Init fails")
	}
	requireExclusiveLockReleased(t, dsn)
}

// TestExclusiveLockIsReleasedWhenMigrateFails checks that a failing migration releases the process
// lock the SQLite module took during New.
func TestExclusiveLockIsReleasedWhenMigrateFails(t *testing.T) {
	dir := t.TempDir()
	dsn := filepath.Join(dir, "migrate-failure.db")
	body := fmt.Sprintf(`{"db":{"sqlite":{"dsn":%q,"exclusive":true}}}`, dsn)
	bad := core.Module{Name: "catalog", Resources: []any{db.Migrations{FS: fstest.MapFS{
		"sqlite/0001_bad.sql": &fstest.MapFile{Data: []byte("CREATE TABLE (;")},
	}}}}
	reg := assembly(t, body, sqlite.Module(), bad)
	if err := executeToEnd(t, reg); err == nil {
		t.Fatal("the assembly succeeded despite a migration that cannot apply")
	}
	dbsuite.StatementLogOf(t, reg).ClaimFailures(t, 1)
	requireExclusiveLockReleased(t, dsn)
}

// TestExclusiveLockIsReleasedWhenLaterModuleNewFails checks that a failure in a later module's New
// releases the process lock the SQLite module took during its own New.
func TestExclusiveLockIsReleasedWhenLaterModuleNewFails(t *testing.T) {
	dir := t.TempDir()
	dsn := filepath.Join(dir, "new-failure.db")
	body := fmt.Sprintf(`{"db":{"sqlite":{"dsn":%q,"exclusive":true}}}`, dsn)
	failing := core.Module{
		Name:     "failing",
		Requires: []core.Requirement{{Token: (*db.Database)(nil)}},
		New:      func(context.Context, *core.Registry) (any, error) { return nil, errors.New("new failure") },
	}
	reg := assembly(t, body, sqlite.Module(), failing)
	if err := executeToEnd(t, reg); err == nil {
		t.Fatal("the assembly succeeded even though a later module's New fails")
	}
	requireExclusiveLockReleased(t, dsn)
}

// TestExclusiveLockFailsAtNewWhenTheLockFileCannotBeCreated checks that an assembly with exclusive
// on fails at New when the lock file cannot be created, without wrapping ErrDatabaseInUse.
func TestExclusiveLockFailsAtNewWhenTheLockFileCannotBeCreated(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can create files in a directory without write permission")
	}
	base := t.TempDir()
	dir := filepath.Join(base, "read-only")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatalf("creating the read-only directory: %v", err)
	}
	dsn := filepath.Join(dir, "app.db")
	if err := os.WriteFile(dsn, nil, 0o600); err != nil {
		t.Fatalf("creating the database file: %v", err)
	}
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatalf("removing write permission from %s: %v", dir, err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })

	body := fmt.Sprintf(`{"db":{"sqlite":{"dsn":%q,"exclusive":true}}}`, dsn)
	p := newProbe()
	reg := assembly(t, body, sqlite.Module(), p.module())
	_, err := execute(t, reg, p)
	if err == nil {
		t.Fatal("an assembly with exclusive on started in a directory without write permission")
	}
	if errors.Is(err, sqlite.ErrDatabaseInUse) {
		t.Errorf("the assembly gave %v, want a failure that does not wrap ErrDatabaseInUse", err)
	}
	if !errors.Is(err, os.ErrPermission) {
		t.Errorf("the assembly gave %v, want it to wrap a permission failure", err)
	}
	if _, statErr := os.Stat(dsn + ".lock"); !errors.Is(statErr, os.ErrNotExist) {
		t.Errorf("stat on the lock file in the unwritable directory gave %v, want os.ErrNotExist", statErr)
	}
}

func executeToEnd(t *testing.T, reg *core.Registry) error {
	t.Helper()
	previous := os.Args
	os.Args = []string{"sqlite.test"}
	defer func() { os.Args = previous }()
	app, diagnostics := command(reg)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	err := app.Execute(ctx)
	checkRunDiagnostics(t, diagnostics, err)
	return err
}

func requireExclusiveLockReleased(t *testing.T, dsn string) {
	t.Helper()
	if _, err := os.Stat(dsn + ".lock"); err != nil {
		t.Fatalf("the failed assembly did not take the process lock at %s: %v", dsn+".lock", err)
	}
	if got := probeLock(t, dsn, ""); got != "lock=free" {
		t.Errorf("a child naming %s saw %s after the failed assembly, want lock=free", dsn, got)
	}
}

// startAssembly drives a real assembly around the modules to its Serve stage without waiting for
// it to stop, and returns the delivered instance and the function that stops it and reports the
// assembly's error.
func startAssembly(t *testing.T, reg *core.Registry, p *probe) (db.Database, func() error) {
	t.Helper()
	previous := os.Args
	os.Args = []string{"sqlite.test"}

	app, diagnostics := command(reg)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- app.Execute(ctx) }()

	var instance db.Database
	select {
	case err := <-done:
		os.Args = previous
		cancel()
		checkRunDiagnostics(t, diagnostics, err)
		t.Fatalf("the assembly ended before it delivered the database capability: %v", err)
	case instance = <-p.delivered:
		os.Args = previous
	}
	select {
	case err := <-done:
		cancel()
		checkRunDiagnostics(t, diagnostics, err)
		t.Fatalf("the assembly ended before its Init stage: %v", err)
	case <-p.migrated:
	}

	var (
		once  sync.Once
		err   error
		ended bool
	)
	stop := func() error {
		once.Do(func() {
			close(p.gate)
			cancel()
			err = <-done
			checkRunDiagnostics(t, diagnostics, err)
		})
		return err
	}
	t.Cleanup(func() {
		if !ended {
			if err := stop(); err != nil {
				t.Errorf("the assembly shut down with an error: %v", err)
			}
		}
	})
	return instance, func() error {
		ended = true
		return stop()
	}
}
