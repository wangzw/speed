package db

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/db/internal/dbsuite"
)

type migrationLogRecord struct {
	level   slog.Level
	message string
	attrs   map[string]slog.Value
}

type migrationLogSink struct {
	mu      sync.Mutex
	records []migrationLogRecord
}

func (s *migrationLogSink) logger() *slog.Logger {
	return slog.New(migrationLogHandler{sink: s})
}

func (s *migrationLogSink) entries() []migrationLogRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.records)
}

type migrationLogHandler struct {
	sink  *migrationLogSink
	bound []slog.Attr
}

func (migrationLogHandler) Enabled(context.Context, slog.Level) bool { return true }

func (h migrationLogHandler) Handle(_ context.Context, r slog.Record) error {
	attrs := make(map[string]slog.Value, len(h.bound)+r.NumAttrs())
	for _, attr := range h.bound {
		attrs[attr.Key] = attr.Value
	}
	r.Attrs(func(attr slog.Attr) bool {
		attrs[attr.Key] = attr.Value
		return true
	})
	h.sink.mu.Lock()
	h.sink.records = append(h.sink.records, migrationLogRecord{level: r.Level, message: r.Message, attrs: attrs})
	h.sink.mu.Unlock()
	return nil
}

func (h migrationLogHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	bound := make([]slog.Attr, 0, len(h.bound)+len(attrs))
	bound = append(bound, h.bound...)
	bound = append(bound, attrs...)
	return migrationLogHandler{sink: h.sink, bound: bound}
}

func (h migrationLogHandler) WithGroup(string) slog.Handler { return h }

func requireWarning(t *testing.T, sink *migrationLogSink, message string) migrationLogRecord {
	t.Helper()
	var found []migrationLogRecord
	for _, record := range sink.entries() {
		if record.message == message {
			found = append(found, record)
		}
	}
	if len(found) != 1 {
		t.Fatalf("logged %d %q records, want 1: %+v", len(found), message, sink.entries())
	}
	if found[0].level != slog.LevelWarn {
		t.Errorf("the %q record has level %v, want Warn", message, found[0].level)
	}
	return found[0]
}

func assertUnknownWarning(t *testing.T, record migrationLogRecord, count int, migrations []string) {
	t.Helper()
	countValue, ok := record.attrs["count"]
	if !ok {
		t.Fatalf("the %q record carries no count: %+v", record.message, record.attrs)
	}
	if countValue.Kind() != slog.KindInt64 {
		t.Fatalf("count is %v, want an integer", countValue.Kind())
	}
	if got := int(countValue.Int64()); got != count {
		t.Errorf("count is %d, want %d", got, count)
	}
	migrationsValue, ok := record.attrs["migrations"]
	if !ok {
		t.Fatalf("the %q record carries no migrations: %+v", record.message, record.attrs)
	}
	got, ok := migrationsValue.Any().([]string)
	if !ok {
		t.Fatalf("migrations is %T, want a list of strings", migrationsValue.Any())
	}
	if !slices.Equal(got, migrations) {
		t.Errorf("migrations is %q, want %q", got, migrations)
	}
}

func assertSkippedWarning(t *testing.T, record migrationLogRecord, module string) {
	t.Helper()
	moduleValue, ok := record.attrs["module"]
	if !ok {
		t.Fatalf("the %q record carries no module: %+v", record.message, record.attrs)
	}
	if got := moduleValue.String(); got != module {
		t.Errorf("module is %q, want %q", got, module)
	}
	errorValue, ok := record.attrs["error"]
	if !ok {
		t.Fatalf("the %q record carries no error: %+v", record.message, record.attrs)
	}
	if !strings.Contains(errorValue.String(), module) {
		t.Errorf("error is %q, want it to name module %q", errorValue.String(), module)
	}
}

func migrationRegistryDeclaring(t *testing.T, declaringNames []string, modules ...core.Module) *core.Registry {
	t.Helper()
	reg := registryOf(modules...)
	if err := reg.Drive(t.Context(), core.Drive{Participants: declaringNames}); err != nil {
		t.Fatalf("settling the sets of %v: %v", declaringNames, err)
	}
	return reg
}

// TestUnknownRecordsAreWarnedAndTheRunGoesOn pins the Warn record for a record
// of no registered module and for a renamed file of a declared module, and that
// pending migrations still apply.
func TestUnknownRecordsAreWarnedAndTheRunGoesOn(t *testing.T) {
	cases := []struct {
		name    string
		record  recordRow
		files   map[string]string
		unknown []string
		applied string
		table   string
	}{
		{
			name:    "a module no registered module declares",
			record:  recordRow{Module: "ghost", File: "0001_create_ghosts.sql"},
			files:   map[string]string{"0001_create_widgets.sql": createWidgets},
			unknown: []string{"ghost/0001_create_ghosts.sql"},
			applied: "0001_create_widgets.sql",
			table:   "widgets",
		},
		{
			name:   "a renamed file of a declared module",
			record: recordRow{Module: "catalog", File: "0001_create_widgets.sql"},
			files: map[string]string{
				"0002_create_widgets.sql": createWidgets,
			},
			unknown: []string{"catalog/0001_create_widgets.sql"},
			applied: "0002_create_widgets.sql",
			table:   "widgets",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			handle := dbsuite.OpenSQLite(t)
			if err := handle.Exec(createRecordTable).Error; err != nil {
				t.Fatalf("creating the migration record table: %v", err)
			}
			if err := handle.Exec(insertRecord, c.record.Module, c.record.File, time.Now().UTC()).Error; err != nil {
				t.Fatalf("inserting the recorded migration: %v", err)
			}
			sink := &migrationLogSink{}
			reg := settledRegistry(t, declaring("catalog", migrationSet(SQLite, c.files)))

			if err := applyMigrations(t.Context(), reg, handle, SQLite, nil, sink.logger()); err != nil {
				t.Fatalf("applying migrations with an unknown record: %v", err)
			}

			record := requireWarning(t, sink, "unknown migrations")
			assertUnknownWarning(t, record, 1, c.unknown)
			if !hasTable(t, handle, c.table) {
				t.Errorf("the pending migration %q was not applied", c.applied)
			}
			var applied bool
			for _, row := range recordedMigrations(t, handle) {
				if row.Module == "catalog" && row.File == c.applied {
					applied = true
				}
			}
			if !applied {
				t.Errorf("the record table %v does not hold the applied migration %q",
					recordedMigrations(t, handle), c.applied)
			}
		})
	}
}

// TestARecordAppliedByAWiderDeclaringSetIsNotUnknown pins that detection judges
// by every registered module, not by this command's declaring set.
func TestARecordAppliedByAWiderDeclaringSetIsNotUnknown(t *testing.T) {
	handle := dbsuite.OpenSQLite(t)
	outsiderFiles := map[string]string{
		"0001_create_outsider_rows.sql": `CREATE TABLE outsider_rows (id INTEGER NOT NULL, PRIMARY KEY (id))`,
	}
	wide := settledRegistry(t,
		declaring("outsider", migrationSet(SQLite, outsiderFiles)),
		declaring("catalog", migrationSet(SQLite, map[string]string{
			"0001_create_widgets.sql": createWidgets,
		})),
	)
	if err := applyMigrations(t.Context(), wide, handle, SQLite, nil, discardingLogger()); err != nil {
		t.Fatalf("applying the migrations of a wider declaring set: %v", err)
	}

	narrow := migrationRegistryDeclaring(t, []string{"catalog"},
		declaring("outsider", migrationSet(SQLite, outsiderFiles)),
		declaring("catalog", migrationSet(SQLite, map[string]string{
			"0001_create_widgets.sql": createWidgets,
			"0002_create_gadgets.sql": `CREATE TABLE gadgets (id INTEGER NOT NULL, PRIMARY KEY (id))`,
		})),
	)
	sink := &migrationLogSink{}
	if err := applyMigrations(t.Context(), narrow, handle, SQLite, nil, sink.logger()); err != nil {
		t.Fatalf("applying migrations with a narrower declaring set: %v", err)
	}
	if entries := sink.entries(); len(entries) != 0 {
		t.Errorf("a record of a registered module outside this declaring set was reported: %+v", entries)
	}
	if !hasTable(t, handle, "gadgets") {
		t.Error("the pending migration of the narrower run was not applied")
	}
}

// TestUnknownRecordCheckSkipsOtherModulesOnlyWhenCandidatesExist pins that no
// module outside the declaring set is collected without a candidate record,
// and that a broken module's collection becomes a skipped warning rather than a
// failed run once a candidate exists.
func TestUnknownRecordCheckSkipsOtherModulesOnlyWhenCandidatesExist(t *testing.T) {
	broken := declaring("broken", migrationSet(SQLite, map[string]string{
		"0001_create_broken.sql": `CREATE TABLE broken_rows (id INTEGER NOT NULL, PRIMARY KEY (id))`,
		"NOTES.txt":              "not a migration",
	}))
	catalog := declaring("catalog", migrationSet(SQLite, map[string]string{
		"0001_create_gadgets.sql": `CREATE TABLE gadgets (id INTEGER NOT NULL, PRIMARY KEY (id))`,
	}))

	t.Run("no candidate record", func(t *testing.T) {
		handle := dbsuite.OpenSQLite(t)
		sink := &migrationLogSink{}
		reg := migrationRegistryDeclaring(t, []string{"catalog"}, broken, catalog)

		if err := applyMigrations(t.Context(), reg, handle, SQLite, nil, sink.logger()); err != nil {
			t.Fatalf("a broken migration directory outside the declaring set failed the run: %v", err)
		}
		if entries := sink.entries(); len(entries) != 0 {
			t.Errorf("modules outside the declaring set were collected without a candidate: %+v", entries)
		}
		if !hasTable(t, handle, "gadgets") {
			t.Error("the pending migration was not applied")
		}
	})

	t.Run("candidate record", func(t *testing.T) {
		handle := dbsuite.OpenSQLite(t)
		if err := handle.Exec(createRecordTable).Error; err != nil {
			t.Fatalf("creating the migration record table: %v", err)
		}
		if err := handle.Exec(insertRecord, "ghost", "0001_ghost.sql", time.Now().UTC()).Error; err != nil {
			t.Fatalf("inserting the unknown record: %v", err)
		}
		sink := &migrationLogSink{}
		reg := migrationRegistryDeclaring(t, []string{"catalog"}, broken, catalog)

		if err := applyMigrations(t.Context(), reg, handle, SQLite, nil, sink.logger()); err != nil {
			t.Fatalf("a module whose check could not run failed the run: %v", err)
		}
		assertSkippedWarning(t, requireWarning(t, sink, "unknown migrations check skipped"), "broken")
		assertUnknownWarning(t, requireWarning(t, sink, "unknown migrations"), 1,
			[]string{"ghost/0001_ghost.sql"})
		if !hasTable(t, handle, "gadgets") {
			t.Error("the run did not go on to apply the pending migration")
		}
	})

	t.Run("a skipped module's record is not unknown", func(t *testing.T) {
		handle := dbsuite.OpenSQLite(t)
		if err := handle.Exec(createRecordTable).Error; err != nil {
			t.Fatalf("creating the migration record table: %v", err)
		}
		for _, row := range []recordRow{
			{Module: "broken", File: "0001_create_broken.sql"},
			{Module: "ghost", File: "0001_ghost.sql"},
		} {
			if err := handle.Exec(insertRecord, row.Module, row.File, time.Now().UTC()).Error; err != nil {
				t.Fatalf("inserting record %s/%s: %v", row.Module, row.File, err)
			}
		}
		sink := &migrationLogSink{}
		reg := migrationRegistryDeclaring(t, []string{"catalog"}, broken, catalog)

		if err := applyMigrations(t.Context(), reg, handle, SQLite, nil, sink.logger()); err != nil {
			t.Fatalf("a record of a skipped module failed the run: %v", err)
		}
		assertSkippedWarning(t, requireWarning(t, sink, "unknown migrations check skipped"), "broken")
		assertUnknownWarning(t, requireWarning(t, sink, "unknown migrations"), 1,
			[]string{"ghost/0001_ghost.sql"})
		if !hasTable(t, handle, "gadgets") {
			t.Error("the run did not go on to apply the pending migration")
		}
	})
}

// TestTheUnknownMigrationsWarningIsOrderedWhateverTheQueryReturns pins that the
// warning lists entries in AppliedMigrations order, not in the order the record
// query returned them: reverse_unordered_selects makes the query return the rows
// reversed, so removing the sort changes the warning.
func TestTheUnknownMigrationsWarningIsOrderedWhateverTheQueryReturns(t *testing.T) {
	handle := dbsuite.OpenSQLite(t)
	if err := handle.Exec("PRAGMA reverse_unordered_selects = ON").Error; err != nil {
		t.Fatalf("reversing the order of un-ordered SELECTs: %v", err)
	}
	if err := handle.Exec(createRecordTable).Error; err != nil {
		t.Fatalf("creating the migration record table: %v", err)
	}
	for _, row := range []recordRow{
		{Module: "zeta", File: "0002_zeta.sql"},
		{Module: "alpha", File: "0002_alpha.sql"},
		{Module: "zeta", File: "0001_zeta.sql"},
		{Module: "alpha", File: "0001_alpha.sql"},
	} {
		if err := handle.Exec(insertRecord, row.Module, row.File, time.Now().UTC()).Error; err != nil {
			t.Fatalf("inserting record %s/%s: %v", row.Module, row.File, err)
		}
	}
	want := []string{
		"alpha/0001_alpha.sql",
		"alpha/0002_alpha.sql",
		"zeta/0001_zeta.sql",
		"zeta/0002_zeta.sql",
	}
	var returned []recordRow
	if err := handle.Raw(selectRecords).Scan(&returned).Error; err != nil {
		t.Fatalf("reading the record rows: %v", err)
	}
	returnedOrder := make([]string, len(returned))
	for i, row := range returned {
		returnedOrder[i] = row.Module + "/" + row.File
	}
	if slices.Equal(returnedOrder, want) {
		t.Fatalf("the record query returned %q in order, so this case cannot tell a sorted warning from an "+
			"unsorted one", returnedOrder)
	}

	sink := &migrationLogSink{}
	reg := settledRegistry(t, declaring("catalog", migrationSet(SQLite, map[string]string{
		"0001_create_widgets.sql": createWidgets,
	})))
	if err := applyMigrations(t.Context(), reg, handle, SQLite, nil, sink.logger()); err != nil {
		t.Fatalf("applying migrations with unordered records: %v", err)
	}
	assertUnknownWarning(t, requireWarning(t, sink, "unknown migrations"), len(want), want)
}

// TestUnknownMigrationsWarningListsAtMostTwenty pins the count and the limit of
// the listed entries, in the order AppliedMigrations uses.
func TestUnknownMigrationsWarningListsAtMostTwenty(t *testing.T) {
	handle := dbsuite.OpenSQLite(t)
	if err := handle.Exec(createRecordTable).Error; err != nil {
		t.Fatalf("creating the migration record table: %v", err)
	}
	for i := 25; i >= 1; i-- {
		if err := handle.Exec(insertRecord, "ghost", fmt.Sprintf("%04d_migration.sql", i), time.Now().UTC()).Error; err != nil {
			t.Fatalf("inserting unknown record %d: %v", i, err)
		}
	}
	sink := &migrationLogSink{}
	reg := settledRegistry(t, declaring("catalog", migrationSet(SQLite, map[string]string{
		"0001_create_widgets.sql": createWidgets,
	})))

	if err := applyMigrations(t.Context(), reg, handle, SQLite, nil, sink.logger()); err != nil {
		t.Fatalf("applying migrations with many unknown records: %v", err)
	}
	want := make([]string, 0, unknownRecordLimit)
	for i := 1; i <= unknownRecordLimit; i++ {
		want = append(want, fmt.Sprintf("ghost/%04d_migration.sql", i))
	}
	assertUnknownWarning(t, requireWarning(t, sink, "unknown migrations"), 25, want)
}

// TestUnknownMigrationsAreWarnedThroughTheProductsLogger pins that the run's
// warnings go through the logger the product took up for this module.
func TestUnknownMigrationsAreWarnedThroughTheProductsLogger(t *testing.T) {
	handle := dbsuite.OpenSQLite(t)
	if err := handle.Exec(createRecordTable).Error; err != nil {
		t.Fatalf("creating the migration record table: %v", err)
	}
	if err := handle.Exec(insertRecord, "ghost", "0001_ghost.sql", time.Now().UTC()).Error; err != nil {
		t.Fatalf("inserting the unknown record: %v", err)
	}
	sink := &migrationLogSink{}
	product := &database{
		spec:   sqliteSpec(),
		handle: handle,
		logger: sink.logger(),
	}
	reg := settledRegistry(t, declaring("catalog", migrationSet(SQLite, map[string]string{
		"0001_create_widgets.sql": createWidgets,
	})))

	if err := product.spec.migrate(t.Context(), reg, &pathRecordingReader{}, product); err != nil {
		t.Fatalf("migrating through the product's spec: %v", err)
	}
	assertUnknownWarning(t, requireWarning(t, sink, "unknown migrations"), 1,
		[]string{"ghost/0001_ghost.sql"})
	if !hasTable(t, handle, "widgets") {
		t.Error("the pending migration was not applied")
	}
}
