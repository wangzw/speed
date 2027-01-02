package sqlitetest_test

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/db"
	"github.com/vislake/speed/pkg/db/sqlite/sqlitetest"
)

var _ func(testing.TB, ...core.Module) db.Database = sqlitetest.Open

const foreignKeyMigration = `CREATE TABLE parents (id INTEGER PRIMARY KEY);
CREATE TABLE children (id INTEGER PRIMARY KEY, parent_id INTEGER NOT NULL REFERENCES parents(id))`

func foreignKeyModule() core.Module {
	return migrationModule("keyed", "0001_create_parents_and_children.sql", foreignKeyMigration)
}

func foreignKeysOf(t *testing.T, database db.Database) int {
	t.Helper()
	pool, err := database.DB().DB()
	if err != nil {
		t.Fatalf("reaching the returned handle's pool: %v", err)
	}
	var enabled int
	if err := pool.QueryRowContext(t.Context(), "PRAGMA foreign_keys").Scan(&enabled); err != nil {
		t.Fatalf("reading PRAGMA foreign_keys: %v", err)
	}
	return enabled
}

// TestOpenWithQueryTurnsForeignKeysOnForEveryConnection checks that the query's foreign_keys
// pragma holds on every connection of the pool.
func TestOpenWithQueryTurnsForeignKeysOnForEveryConnection(t *testing.T) {
	database := sqlitetest.OpenWith(t, sqlitetest.Options{
		Query: url.Values{"_pragma": {"foreign_keys(1)"}},
	}, foreignKeyModule())

	handle := database.DB()
	err := handle.Exec("INSERT INTO children (id, parent_id) VALUES (1, 999)").Error
	if !errors.Is(err, gorm.ErrForeignKeyViolated) {
		t.Errorf("inserting a child with no parent reported %v, want gorm.ErrForeignKeyViolated", err)
	}

	pool, err := handle.DB()
	if err != nil {
		t.Fatalf("reaching the returned handle's pool: %v", err)
	}
	ctx := t.Context()
	first, err := pool.Conn(ctx)
	if err != nil {
		t.Fatalf("holding the first connection: %v", err)
	}
	defer first.Close()
	second, err := pool.Conn(ctx)
	if err != nil {
		t.Fatalf("holding the second connection: %v", err)
	}
	defer second.Close()
	for i, conn := range []*sql.Conn{first, second} {
		var enabled int
		if err := conn.QueryRowContext(ctx, "PRAGMA foreign_keys").Scan(&enabled); err != nil {
			t.Fatalf("reading PRAGMA foreign_keys on connection %d: %v", i+1, err)
		}
		if enabled != 1 {
			t.Errorf("connection %d reads PRAGMA foreign_keys = %d, want 1", i+1, enabled)
		}
	}
}

// TestForeignKeysStayOffWithoutTheQuery checks that foreign keys stay off through Open and
// through OpenWith with foreign_keys(0).
func TestForeignKeysStayOffWithoutTheQuery(t *testing.T) {
	cases := []struct {
		name string
		open func(t *testing.T) db.Database
	}{
		{
			name: "Open",
			open: func(t *testing.T) db.Database {
				return sqlitetest.Open(t, foreignKeyModule())
			},
		},
		{
			name: "OpenWith foreign_keys(0)",
			open: func(t *testing.T) db.Database {
				return sqlitetest.OpenWith(t, sqlitetest.Options{
					Query: url.Values{"_pragma": {"foreign_keys(0)"}},
				}, foreignKeyModule())
			},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			database := c.open(t)
			if enabled := foreignKeysOf(t, database); enabled != 0 {
				t.Errorf("PRAGMA foreign_keys reads %d, want 0", enabled)
			}
			if err := database.DB().Exec("INSERT INTO children (id, parent_id) VALUES (1, 999)").Error; err != nil {
				t.Errorf("inserting a child with no parent failed with foreign keys off: %v", err)
			}
		})
	}
}

// TestOpenWithQuerySurvivesAMetacharacterTemporaryDirectory checks that the query parameters
// survive a temporary directory whose name holds #, %, ? and a space, with the database file
// still under that directory and the pragma in effect.
func TestOpenWithQuerySurvivesAMetacharacterTemporaryDirectory(t *testing.T) {
	special := filepath.Join(t.TempDir(), "tmp #1%2?3")
	if err := os.Mkdir(special, 0o700); err != nil {
		t.Fatalf("creating the metacharacter directory: %v", err)
	}
	t.Run("fixture", func(t *testing.T) {
		t.Setenv("TMPDIR", special)
		t.Setenv("GOTMPDIR", special) // t.TempDir reads GOTMPDIR first and TMPDIR only when it is unset.
		database := sqlitetest.OpenWith(t, sqlitetest.Options{
			Query: url.Values{"_pragma": {"foreign_keys(1)"}},
		}, migrationModule("widgets", "0001_create_widgets.sql", widgetsMigration))
		file := databaseFilePath(t, database)
		if !strings.HasPrefix(file, special+string(os.PathSeparator)) {
			t.Fatalf("the database file %q is not under the temporary directory %q", file, special)
		}
		if enabled := foreignKeysOf(t, database); enabled != 1 {
			t.Errorf("PRAGMA foreign_keys reads %d, want 1", enabled)
		}
	})
}

// TestOpenWithRefusesParametersThatMoveTheDatabase checks that vfs, modeof and mode make
// OpenWith panic before it assembles anything, naming the refused parameter.
func TestOpenWithRefusesParametersThatMoveTheDatabase(t *testing.T) {
	cases := []struct {
		name  string
		key   string
		value string
	}{
		{name: "vfs", key: "vfs", value: "memdb"},
		{name: "mode memory", key: "mode", value: "memory"},
		{name: "modeof", key: "modeof", value: "/tmp/somewhere/other.db"},
		{name: "mode with NUL", key: "mode\x00", value: "memory"},
		{name: "mode with NUL and suffix", key: "mode\x00x", value: "memory"},
		{name: "vfs with NUL", key: "vfs\x00", value: "memdb"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			defer func() {
				recovered := recover()
				if recovered == nil {
					t.Fatal("OpenWith did not panic on a refused query parameter")
					return
				}
				message, ok := recovered.(string)
				if !ok {
					t.Fatalf("OpenWith panicked with %T (%v), want a string naming the query parameter", recovered, recovered)
				}
				for _, want := range []string{"sqlitetest:", strconv.Quote(c.key)} {
					if !strings.Contains(message, want) {
						t.Errorf("the panic %q does not name %q", message, want)
					}
				}
			}()
			sqlitetest.OpenWith(t, sqlitetest.Options{Query: url.Values{c.key: {c.value}}})
		})
	}
}

func openWithRecording(t *testing.T, opts sqlitetest.Options, modules ...core.Module) (db.Database, *recordingTB) {
	t.Helper()
	recorder := &recordingTB{TB: t}
	delivered := make(chan db.Database, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		delivered <- sqlitetest.OpenWith(recorder, opts, modules...)
	}()
	<-done
	select {
	case database := <-delivered:
		return database, recorder
	default:
		return nil, recorder
	}
}

// TestOpenWithFailsTheTestOnAParameterTheEngineRefuses checks that a query parameter SQLite
// refuses fails the test through Fatalf with the engine's error and returns no handle.
func TestOpenWithFailsTheTestOnAParameterTheEngineRefuses(t *testing.T) {
	database, recorder := openWithRecording(t, sqlitetest.Options{Query: url.Values{"cache": {"shared"}}})
	if database != nil {
		t.Errorf("OpenWith returned a handle %v despite the refused parameter", database)
	}
	fatals := recorder.fatals()
	if len(fatals) != 1 {
		t.Fatalf("OpenWith reported %d Fatalf calls (%v), want 1", len(fatals), fatals)
	}
	for _, want := range []string{"opening the SQLite fixture", "cache=shared"} {
		if !strings.Contains(fatals[0], want) {
			t.Errorf("the Fatalf message %q does not name %q", fatals[0], want)
		}
	}
}

type unavailableCapability interface {
	Unavailable()
}

type declarationsOnlyProduct struct{}

type declarationsOnlyConfig struct {
	Value string `config:"value"`
}

type callbackCalls struct {
	prepare atomic.Int32
	new     atomic.Int32
	migrate atomic.Int32
	close   atomic.Int32
}

func declarationsOnlyModule(calls *callbackCalls, plugin *recordingPlugin, step *atomic.Int32) core.Module {
	return core.Module{
		Name:     "declarations-only-probe",
		Requires: []core.Requirement{{Token: (*unavailableCapability)(nil)}},
		Resources: []any{
			db.Migrations{FS: fstest.MapFS{
				"sqlite/0001_create_declared_only_rows.sql": &fstest.MapFile{
					Data: []byte(`CREATE TABLE declared_only_rows (id INTEGER PRIMARY KEY)`),
				},
			}},
			config.Schema{
				Namespace: "declaredonlyprobe",
				Mounts:    []config.Mount{{Value: &declarationsOnlyConfig{}}},
				Items: map[string]config.Item{
					"value": {Required: true, Description: "a value no source gives"},
				},
			},
			db.Plugin{Plugin: plugin},
			db.BeforeMigrate{Run: func(context.Context, []db.PlannedMigration) error {
				step.Add(1)
				return nil
			}},
		},
		Prepare: func(_ context.Context, reg *core.Registry) (core.Enablement, error) {
			calls.prepare.Add(1)
			reader, err := core.Resolve[config.Reader](reg)
			if err != nil {
				return core.Enablement{}, err
			}
			var cfg declarationsOnlyConfig
			if err := reader.Decode("declaredonlyprobe", &cfg); err != nil {
				return core.Enablement{}, err
			}
			return core.Enablement{State: core.StateEnabled}, nil
		},
		New: func(context.Context, *core.Registry) (any, error) {
			calls.new.Add(1)
			return &declarationsOnlyProduct{}, nil
		},
		Migrate: func(context.Context, *core.Registry, any) error {
			calls.migrate.Add(1)
			return nil
		},
		Close: func(context.Context, *core.Registry, any) error {
			calls.close.Add(1)
			return nil
		},
	}
}

// TestOpenWithDeclarationsOnlyAppliesDeclarationsWithoutCallbacks checks that a declarations-only
// module whose Requires names no provider and whose required item has no value still opens:
// its table, migration record, plugin and BeforeMigrate step are in force, while none of its
// callbacks runs, before or after cleanup.
func TestOpenWithDeclarationsOnlyAppliesDeclarationsWithoutCallbacks(t *testing.T) {
	var (
		calls  callbackCalls
		step   atomic.Int32
		plugin = &recordingPlugin{name: "sqlitetest.declarations-only-plugin"}
	)
	module := declarationsOnlyModule(&calls, plugin, &step)

	if !t.Run("fixture", func(t *testing.T) {
		database := sqlitetest.OpenWith(t, sqlitetest.Options{DeclarationsOnly: true}, module)
		handle := database.DB()
		if !handle.Migrator().HasTable("declared_only_rows") {
			t.Error("the table created by the declarations-only module's migration is not there")
		}
		var count int64
		if err := handle.Raw("SELECT count(*) FROM db_migrations WHERE module = ? AND file = ?",
			"declarations-only-probe", "0001_create_declared_only_rows.sql").Scan(&count).Error; err != nil {
			t.Fatalf("reading the db_migrations record table: %v", err)
		}
		if count != 1 {
			t.Errorf("db_migrations holds %d rows for the declarations-only module, want 1", count)
		}
		if err := handle.Exec("CREATE TABLE plugin_rows (id INTEGER PRIMARY KEY)").Error; err != nil {
			t.Fatalf("creating the plugin's table: %v", err)
		}
		if err := handle.Create(&pluginRow{ID: 1}).Error; err != nil {
			t.Fatalf("inserting a row through the returned handle: %v", err)
		}
		if plugin.triggered.Load() == 0 {
			t.Error("the plugin declared by the declarations-only module did not run on a statement through the handle")
		}
		if got := step.Load(); got != 1 {
			t.Errorf("the declarations-only module's BeforeMigrate step ran %d times, want 1", got)
		}
	}) {
		t.Fatal("the fixture subtest failed, so the callbacks after cleanup are not checked")
	}

	for name, got := range map[string]int32{
		"Prepare": calls.prepare.Load(),
		"New":     calls.new.Load(),
		"Migrate": calls.migrate.Load(),
		"Close":   calls.close.Load(),
	} {
		if got != 0 {
			t.Errorf("the declarations-only module's %s ran %d times, want 0", name, got)
		}
	}
}

// TestOpenFailsOnAModuleThatLacksAProviderAndHasARequiredItemWithoutAValue checks that Open
// fails the test when the module is a participant, unlike DeclarationsOnly.
func TestOpenFailsOnAModuleThatLacksAProviderAndHasARequiredItemWithoutAValue(t *testing.T) {
	var (
		calls  callbackCalls
		step   atomic.Int32
		plugin = &recordingPlugin{name: "sqlitetest.declarations-only-control-plugin"}
	)
	module := declarationsOnlyModule(&calls, plugin, &step)

	database, recorder := openRecording(t, module)
	if database != nil {
		t.Errorf("Open returned a handle %v despite the declarations-only module being a participant", database)
	}
	fatals := recorder.fatals()
	if len(fatals) != 1 {
		t.Fatalf("Open reported %d Fatalf calls (%v), want 1", len(fatals), fatals)
	}
	for _, want := range []string{"opening the SQLite fixture", "required input item has no value", "declarations-only-probe"} {
		if !strings.Contains(fatals[0], want) {
			t.Errorf("the Fatalf message %q does not name %q", fatals[0], want)
		}
	}
}

// TestOpenWithDeclarationsOnlyDoesNotLoadGivenModulesItems checks that a declarations-only
// module whose schema declares an item key matching no field of its mounts opens.
func TestOpenWithDeclarationsOnlyDoesNotLoadGivenModulesItems(t *testing.T) {
	module := core.Module{
		Name: "unloaded-items-probe",
		Resources: []any{config.Schema{
			Namespace: "unloadeditemsprobe",
			Mounts:    []config.Mount{{Value: &declarationsOnlyConfig{}}},
			Items: map[string]config.Item{
				"no_such_field": {Required: true, Description: "a key matching no field of the mount"},
			},
		}},
	}

	database := sqlitetest.OpenWith(t, sqlitetest.Options{DeclarationsOnly: true}, module)
	var one int
	if err := database.DB().Raw("SELECT 1").Scan(&one).Error; err != nil || one != 1 {
		t.Errorf("using the handle opened without loading the module's items reported %d and %v, want 1 and no error", one, err)
	}
}

type orderedCapability interface {
	Ordered()
}

// TestOpenWithDeclarationsOnlyAppliesMigrationsInDependencyOrder checks that a declarations-only
// provider's migration runs before its dependent's even when the alphabet puts the dependent
// first.
func TestOpenWithDeclarationsOnlyAppliesMigrationsInDependencyOrder(t *testing.T) {
	provider := core.Module{
		Name:     "zz-provider",
		Provides: []core.Provision{{Token: (*orderedCapability)(nil)}},
		Resources: []any{db.Migrations{FS: fstest.MapFS{
			"sqlite/0001_create_provider_rows.sql": &fstest.MapFile{
				Data: []byte(`CREATE TABLE provider_rows (id INTEGER PRIMARY KEY)`),
			},
		}}},
	}
	dependent := core.Module{
		Name:     "a-dependent",
		Requires: []core.Requirement{{Token: (*orderedCapability)(nil)}},
		Resources: []any{db.Migrations{FS: fstest.MapFS{
			"sqlite/0001_insert_provider_row.sql": &fstest.MapFile{
				Data: []byte(`INSERT INTO provider_rows (id) VALUES (1)`),
			},
		}}},
	}

	database := sqlitetest.OpenWith(t, sqlitetest.Options{DeclarationsOnly: true}, dependent, provider)
	var rows []struct {
		Module string
	}
	if err := database.DB().Raw("SELECT module FROM db_migrations ORDER BY rowid").Scan(&rows).Error; err != nil {
		t.Fatalf("reading the db_migrations record table in rowid order: %v", err)
	}
	var modules []string
	for _, row := range rows {
		modules = append(modules, row.Module)
	}
	if want := []string{"zz-provider", "a-dependent"}; !slices.Equal(modules, want) {
		t.Errorf("db_migrations lists %v in rowid order, want %v", modules, want)
	}
}

// slowRecordsOf returns the records of lines that db.sqlite wrote as slow statements.
func slowRecordsOf(lines []string) []string {
	var slow []string
	for _, line := range lines {
		if strings.Contains(line, `msg="slow statement"`) {
			slow = append(slow, line)
		}
	}
	return slow
}

// TestSlowStatementThresholdReachesTheLogger checks that the threshold given as an option is the
// one db.sqlite judges a statement by, as the records the test's Log receives show.
func TestSlowStatementThresholdReachesTheLogger(t *testing.T) {
	cases := []struct {
		name      string
		threshold time.Duration
		wantSlow  bool
	}{
		{name: "an hour", threshold: time.Hour, wantSlow: false},
		{name: "a nanosecond", threshold: time.Nanosecond, wantSlow: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec := &logTB{TB: t}
			database := sqlitetest.OpenWith(t, sqlitetest.Options{Log: rec, SlowStatementThreshold: c.threshold})
			before := len(rec.records())
			var one int
			if err := database.DB().Raw("SELECT 1").Scan(&one).Error; err != nil {
				t.Fatalf("running a statement: %v", err)
			}
			slow := slowRecordsOf(rec.records()[before:])
			if c.wantSlow != (len(slow) > 0) {
				t.Fatalf("with threshold %v the statement's slow records are %q, want slow: %v", c.threshold, slow, c.wantSlow)
			}
			if c.wantSlow && !strings.Contains(slow[0], "threshold="+c.threshold.String()) {
				t.Errorf("the slow record %q does not carry threshold=%v", slow[0], c.threshold)
			}
		})
	}
}

// TestSlowStatementThresholdZeroKeepsTheDefault checks that the zero value leaves the item out of
// the configuration, so db.sqlite applies its default, and that a given value is written as is.
func TestSlowStatementThresholdZeroKeepsTheDefault(t *testing.T) {
	cases := []struct {
		name      string
		threshold time.Duration
		want      string
		wantSet   bool
	}{
		{name: "zero", threshold: 0, wantSet: false},
		{name: "two seconds", threshold: 2 * time.Second, want: "2s", wantSet: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			tree := sqlitetest.ConfigTree("file:x.db", c.threshold)
			settings := tree["db"].(map[string]any)["sqlite"].(map[string]any)
			got, set := settings["slow-statement-threshold"]
			if set != c.wantSet || (set && got != c.want) {
				t.Errorf("with threshold %v slow-statement-threshold is %v (set: %v), want %q (set: %v)", c.threshold, got, set, c.want, c.wantSet)
			}
			if settings["dsn"] != "file:x.db" {
				t.Errorf("dsn is %v, want file:x.db", settings["dsn"])
			}
		})
	}
}

// TestSlowStatementThresholdNegativeFailsTheTest checks that db.sqlite's refusal of a negative
// threshold fails the test and returns no handle.
func TestSlowStatementThresholdNegativeFailsTheTest(t *testing.T) {
	database, recorder := openWithRecording(t, sqlitetest.Options{SlowStatementThreshold: -time.Second})
	if database != nil {
		t.Errorf("OpenWith returned a handle %v despite the negative threshold", database)
	}
	fatals := recorder.fatals()
	if len(fatals) != 1 {
		t.Fatalf("OpenWith reported %d Fatalf calls (%v), want 1", len(fatals), fatals)
	}
	for _, want := range []string{"opening the SQLite fixture", "slow-statement-threshold"} {
		if !strings.Contains(fatals[0], want) {
			t.Errorf("the Fatalf message %q does not name %q", fatals[0], want)
		}
	}
}
