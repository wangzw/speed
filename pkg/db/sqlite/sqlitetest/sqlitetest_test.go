package sqlitetest_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/db"
	"github.com/vislake/speed/pkg/db/sqlite"
	"github.com/vislake/speed/pkg/db/sqlite/sqlitetest"
)

const widgetsMigration = `CREATE TABLE widgets (id INTEGER NOT NULL, PRIMARY KEY (id))`

func migrationModule(name, file, sql string) core.Module {
	return core.Module{
		Name: name,
		Resources: []any{db.Migrations{FS: fstest.MapFS{
			"sqlite/" + file: &fstest.MapFile{Data: []byte(sql)},
		}}},
	}
}

func databaseFilePath(t *testing.T, database db.Database) string {
	t.Helper()
	var entries []struct {
		Seq  int64
		Name string
		File string
	}
	if err := database.DB().Raw("PRAGMA database_list").Scan(&entries).Error; err != nil {
		t.Fatalf("reading PRAGMA database_list: %v", err)
	}
	for _, entry := range entries {
		if entry.Name == "main" {
			if entry.File == "" {
				t.Fatal("PRAGMA database_list reports the main database with no file")
			}
			return entry.File
		}
	}
	t.Fatal("PRAGMA database_list reports no main database")
	return ""
}

type recordingPlugin struct {
	name      string
	triggered atomic.Int32
}

func (p *recordingPlugin) Name() string { return p.name }

func (p *recordingPlugin) Initialize(handle *gorm.DB) error {
	return handle.Callback().Create().Before("gorm:create").
		Register("sqlitetest:recording-plugin", func(*gorm.DB) {
			p.triggered.Add(1)
		})
}

type pluginRow struct {
	ID int64 `gorm:"column:id;primaryKey"`
}

func (pluginRow) TableName() string { return "plugin_rows" }

// TestOpenAppliesTheGivenModulesMigrations checks that a given module's SQLite migration creates
// its table and records its row in db_migrations.
func TestOpenAppliesTheGivenModulesMigrations(t *testing.T) {
	const (
		moduleName = "catalog"
		fileName   = "0001_create_widgets.sql"
	)
	database := sqlitetest.Open(t, migrationModule(moduleName, fileName, widgetsMigration))

	handle := database.DB()
	if !handle.Migrator().HasTable("widgets") {
		t.Fatal("the table created by the given module's migration is not there")
	}
	var count int64
	if err := handle.Raw("SELECT count(*) FROM db_migrations WHERE module = ? AND file = ?",
		moduleName, fileName).Scan(&count).Error; err != nil {
		t.Fatalf("reading the db_migrations record table: %v", err)
	}
	if count != 1 {
		t.Errorf("db_migrations holds %d rows for module %q and file %q, want 1", count, moduleName, fileName)
	}
}

// TestOpenInstallsTheGivenModulesPlugins checks that a plugin declared by a given module is
// installed on the returned handle and that a statement through the handle triggers it.
func TestOpenInstallsTheGivenModulesPlugins(t *testing.T) {
	plugin := &recordingPlugin{name: "sqlitetest.test-recording-plugin"}
	database := sqlitetest.Open(t, core.Module{
		Name:      "plugin-probe",
		Resources: []any{db.Plugin{Plugin: plugin}},
	})

	handle := database.DB()
	if err := handle.Exec("CREATE TABLE plugin_rows (id INTEGER PRIMARY KEY)").Error; err != nil {
		t.Fatalf("creating the table: %v", err)
	}
	if err := handle.Create(&pluginRow{ID: 1}).Error; err != nil {
		t.Fatalf("inserting a row through the returned handle: %v", err)
	}
	if plugin.triggered.Load() == 0 {
		t.Error("the plugin declared by the given module did not run on a statement through the handle")
	}
}

// TestOpenReturnsTheEngineModulesOwnHandle checks that a duplicate-key insert through the
// returned handle reports gorm.ErrDuplicatedKey.
func TestOpenReturnsTheEngineModulesOwnHandle(t *testing.T) {
	database := sqlitetest.Open(t, migrationModule("records", "0001_create_widgets.sql", widgetsMigration))

	handle := database.DB()
	if err := handle.Exec("INSERT INTO widgets (id) VALUES (1)").Error; err != nil {
		t.Fatalf("writing the first row: %v", err)
	}
	err := handle.Exec("INSERT INTO widgets (id) VALUES (1)").Error
	if !errors.Is(err, gorm.ErrDuplicatedKey) {
		t.Errorf("a duplicate-key insert reported %v, want gorm.ErrDuplicatedKey", err)
	}
}

// TestOpenWithoutModulesReturnsAUsableHandle checks that Open with no modules returns a handle
// that executes statements and reports the SQLite dialect.
func TestOpenWithoutModulesReturnsAUsableHandle(t *testing.T) {
	database := sqlitetest.Open(t)
	if database == nil {
		t.Fatal("Open(t) returned no handle")
	}
	if got := database.Dialect(); got != db.SQLite {
		t.Errorf("the returned handle reports the dialect %q, want %q", got, db.SQLite)
	}

	handle := database.DB()
	if err := handle.Exec("CREATE TABLE plain_rows (id INTEGER PRIMARY KEY, body TEXT)").Error; err != nil {
		t.Fatalf("creating a table through the returned handle: %v", err)
	}
	if err := handle.Exec("INSERT INTO plain_rows (id, body) VALUES (1, 'written')").Error; err != nil {
		t.Fatalf("inserting a row through the returned handle: %v", err)
	}
	var body string
	if err := handle.Raw("SELECT body FROM plain_rows WHERE id = 1").Scan(&body).Error; err != nil {
		t.Fatalf("reading the row back: %v", err)
	}
	if body != "written" {
		t.Errorf("the row reads back with body %q, want %q", body, "written")
	}
}

// TestOpenClosesTheHandleAndRemovesTheFileAfterTheTest checks that the handle stays open while
// the test runs, that cleanup waits for the given module's Close to return, and that the pool
// is closed and the database file removed once the test ends.
func TestOpenClosesTheHandleAndRemovesTheFileAfterTheTest(t *testing.T) {
	var (
		pool    *sql.DB
		file    string
		closed  atomic.Bool
		modules = []core.Module{
			migrationModule("widgets", "0001_create_widgets.sql", widgetsMigration),
			{
				Name: "close-probe",
				Close: func(context.Context, *core.Registry, any) error {
					time.Sleep(100 * time.Millisecond)
					closed.Store(true)
					return nil
				},
			},
		}
	)
	if !t.Run("fixture", func(t *testing.T) {
		database := sqlitetest.Open(t, modules...)
		var err error
		pool, err = database.DB().DB()
		if err != nil {
			t.Fatalf("reaching the returned handle's pool: %v", err)
		}
		file = databaseFilePath(t, database)
		if err := pool.Ping(); err != nil {
			t.Fatalf("the pool refused a ping while the test runs: %v", err)
		}
		if _, err := os.Stat(file); err != nil {
			t.Fatalf("the database file %q is not there while the test runs: %v", file, err)
		}
	}) {
		t.Fatal("the fixture subtest failed, so the handle after cleanup is not checked")
	}
	if !closed.Load() {
		t.Error("the fixture's cleanup returned before the given module's Close completed")
	}
	if err := pool.Ping(); err == nil {
		t.Error("the pool still answers a ping after the subtest ended, want it closed")
	}
	if _, err := os.Stat(file); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the database file %q still exists after the subtest ended (stat: %v), want it removed", file, err)
	}
}

// TestOpenCallsAreIndependentDatabases checks that two Open calls in one test use two files and
// that a row written through one is absent through the other.
func TestOpenCallsAreIndependentDatabases(t *testing.T) {
	first := sqlitetest.Open(t)
	second := sqlitetest.Open(t)
	firstFile := databaseFilePath(t, first)
	secondFile := databaseFilePath(t, second)
	if firstFile == secondFile {
		t.Fatalf("two Open calls both report the database file %q, want two files", firstFile)
	}

	for _, each := range []struct {
		name     string
		database db.Database
	}{
		{name: "first", database: first},
		{name: "second", database: second},
	} {
		if err := each.database.DB().Exec("CREATE TABLE shared_name (id INTEGER PRIMARY KEY)").Error; err != nil {
			t.Fatalf("creating the table in the %s database: %v", each.name, err)
		}
	}
	if err := first.DB().Exec("INSERT INTO shared_name (id) VALUES (1)").Error; err != nil {
		t.Fatalf("writing a row through the first handle: %v", err)
	}
	var count int64
	if err := second.DB().Raw("SELECT count(*) FROM shared_name").Scan(&count).Error; err != nil {
		t.Fatalf("reading through the second handle: %v", err)
	}
	if count != 0 {
		t.Errorf("the second database sees %d rows written through the first, want 0", count)
	}
}

// TestOpenInATemporaryDirectoryWithURLMetacharacters checks that a temporary directory named
// with #, %, ? and a space still opens, migrates and writes through the returned handle.
func TestOpenInATemporaryDirectoryWithURLMetacharacters(t *testing.T) {
	special := filepath.Join(t.TempDir(), "tmp #1%2?3")
	if err := os.Mkdir(special, 0o700); err != nil {
		t.Fatalf("creating the metacharacter directory: %v", err)
	}
	t.Run("fixture", func(t *testing.T) {
		t.Setenv("TMPDIR", special)
		t.Setenv("GOTMPDIR", special) // t.TempDir reads GOTMPDIR first and TMPDIR only when it is unset.
		database := sqlitetest.Open(t, migrationModule("widgets", "0001_create_widgets.sql", widgetsMigration))
		file := databaseFilePath(t, database)
		if !strings.HasPrefix(file, special+string(os.PathSeparator)) {
			t.Fatalf("the database file %q is not under the temporary directory %q", file, special)
		}
		if err := database.DB().Exec("INSERT INTO widgets (id) VALUES (1)").Error; err != nil {
			t.Fatalf("writing a row through the handle: %v", err)
		}
	})
}

type recordingTB struct {
	testing.TB
	mu            sync.Mutex
	fatalMessages []string
	errorMessages []string
}

func (*recordingTB) Helper() {}

func (r *recordingTB) Fatalf(format string, args ...any) {
	r.mu.Lock()
	r.fatalMessages = append(r.fatalMessages, fmt.Sprintf(format, args...))
	r.mu.Unlock()
	runtime.Goexit()
}

func (r *recordingTB) Errorf(format string, args ...any) {
	r.mu.Lock()
	r.errorMessages = append(r.errorMessages, fmt.Sprintf(format, args...))
	r.mu.Unlock()
}

func (r *recordingTB) fatals() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.fatalMessages...)
}

func openRecording(t *testing.T, modules ...core.Module) (db.Database, *recordingTB) {
	t.Helper()
	recorder := &recordingTB{TB: t}
	delivered := make(chan db.Database, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		delivered <- sqlitetest.Open(recorder, modules...)
	}()
	<-done
	select {
	case database := <-delivered:
		return database, recorder
	default:
		return nil, recorder
	}
}

// TestOpenFailsTheTestOnABrokenMigration checks that a migration that cannot be applied fails
// Open through Fatalf with the migration error and returns no handle.
func TestOpenFailsTheTestOnABrokenMigration(t *testing.T) {
	database, recorder := openRecording(t,
		migrationModule("broken-migrations", "0001_broken.sql", "THIS IS NOT SQL"))
	if database != nil {
		t.Errorf("Open returned a handle %v despite the failing migration", database)
	}
	fatals := recorder.fatals()
	if len(fatals) != 1 {
		t.Fatalf("Open reported %d Fatalf calls (%v), want 1", len(fatals), fatals)
	}
	for _, want := range []string{"opening the SQLite fixture", "0001_broken.sql", "broken-migrations"} {
		if !strings.Contains(fatals[0], want) {
			t.Errorf("the Fatalf message %q does not name %q", fatals[0], want)
		}
	}
}

type requiredProbe struct {
	Value string `config:"value"`
}

// TestOpenFailsTheTestOnAMissingRequiredItem checks that a given module whose required item has
// no value fails Open through Fatalf with the configuration error and returns no handle.
func TestOpenFailsTheTestOnAMissingRequiredItem(t *testing.T) {
	module := core.Module{
		Name: "required-probe",
		Resources: []any{config.Schema{
			Namespace: "requiredprobe",
			Mounts:    []config.Mount{{Value: &requiredProbe{}}},
			Items: map[string]config.Item{
				"value": {Required: true, Description: "a value no source gives"},
			},
		}},
		Prepare: func(_ context.Context, reg *core.Registry) (core.Enablement, error) {
			reader, err := core.Resolve[config.Reader](reg)
			if err != nil {
				return core.Enablement{}, err
			}
			var probe requiredProbe
			if err := reader.Decode("requiredprobe", &probe); err != nil {
				return core.Enablement{}, err
			}
			return core.Enablement{State: core.StateEnabled}, nil
		},
	}

	database, recorder := openRecording(t, module)
	if database != nil {
		t.Errorf("Open returned a handle %v despite the missing required item", database)
	}
	fatals := recorder.fatals()
	if len(fatals) != 1 {
		t.Fatalf("Open reported %d Fatalf calls (%v), want 1", len(fatals), fatals)
	}
	for _, want := range []string{"opening the SQLite fixture", "required input item has no value", "required-probe"} {
		if !strings.Contains(fatals[0], want) {
			t.Errorf("the Fatalf message %q does not name %q", fatals[0], want)
		}
	}
}

// TestOpenPanicsOnDuplicateOrFixtureModuleNames checks that Open panics and names the module
// when a module name is given twice or matches one Open registers itself.
func TestOpenPanicsOnDuplicateOrFixtureModuleNames(t *testing.T) {
	cases := []struct {
		name       string
		modules    []core.Module
		reportedAs string
	}{
		{
			name:       "duplicate",
			modules:    []core.Module{{Name: "duplicate-probe"}, {Name: "duplicate-probe"}},
			reportedAs: "duplicate-probe",
		},
		{
			name:       "fixture config module",
			modules:    []core.Module{{Name: config.ModuleName}},
			reportedAs: config.ModuleName,
		},
		{
			name:       "fixture sqlite module",
			modules:    []core.Module{{Name: sqlite.ModuleName}},
			reportedAs: sqlite.ModuleName,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			defer func() {
				recovered := recover()
				if recovered == nil {
					t.Fatal("Open did not panic on an invalid module set")
					return
				}
				message, ok := recovered.(string)
				if !ok {
					t.Fatalf("Open panicked with %T (%v), want a string naming the module", recovered, recovered)
				}
				for _, want := range []string{"sqlitetest:", c.reportedAs} {
					if !strings.Contains(message, want) {
						t.Errorf("the panic %q does not name %q in the fixture's own wording", message, want)
					}
				}
			}()
			sqlitetest.Open(t, c.modules...)
		})
	}
}

const (
	shutdownErrorChildEnv = "SPEED_SQLITETEST_SHUTDOWN_ERROR_CHILD"
	shutdownErrorText     = "closing the shutdown-probe module failed"
)

// TestOpenReportsAShutdownErrorFromItsCleanup checks that an error from a given module's Close
// makes the test fail from Open's cleanup with that error's text.
func TestOpenReportsAShutdownErrorFromItsCleanup(t *testing.T) {
	if os.Getenv(shutdownErrorChildEnv) == "" {
		ctx := t.Context()
		if deadline, ok := t.Deadline(); ok {
			var cancel context.CancelFunc
			ctx, cancel = context.WithDeadline(ctx, deadline)
			defer cancel()
		}
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^"+t.Name()+"$", "-test.count=1")
		cmd.Env = append(os.Environ(), shutdownErrorChildEnv+"=1")
		out, err := cmd.CombinedOutput()
		if err == nil {
			t.Fatalf("the child test passed, want its inner subtest to fail:\n%s", out)
		}
		for _, want := range []string{"shutting the SQLite fixture assembly down", shutdownErrorText} {
			if !strings.Contains(string(out), want) {
				t.Errorf("the child output does not name %q:\n%s", want, out)
			}
		}
		return
	}
	t.Run("fixture", func(t *testing.T) {
		sqlitetest.Open(t, core.Module{
			Name: "shutdown-probe",
			Close: func(context.Context, *core.Registry, any) error {
				return errors.New(shutdownErrorText)
			},
		})
	})
}
