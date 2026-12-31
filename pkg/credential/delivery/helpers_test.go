package delivery

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	hostconfig "github.com/vislake/speed/pkg/config"
	jsonformat "github.com/vislake/speed/pkg/config/format/json"
	filesource "github.com/vislake/speed/pkg/config/source/file"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/db"
	"github.com/vislake/speed/pkg/db/sqlite"
	"github.com/vislake/speed/pkg/tenant"
	"github.com/vislake/speed/pkg/tenant/catalog"
)

// engine is one database a case runs against. Every case that touches a
// database runs once per entry of engines; the integration build appends
// PostgreSQL.
type engine struct {
	name    string
	module  core.Module
	section string
	locate  func(t *testing.T) string
}

var engines = []engine{
	{
		name:    "sqlite",
		module:  sqlite.Module(),
		section: "sqlite",
		locate:  locateSQLite,
	},
}

// locateSQLite returns a DSN for a fresh SQLite file under the test's temporary directory.
func locateSQLite(t *testing.T) string {
	path := filepath.Join(t.TempDir(), "delivery.db")
	return fmt.Sprintf("%s?_busy_timeout=%d", path, coretest.Scale(30*time.Second).Milliseconds())
}

const (
	tablesTestKey    = "credential-delivery-tests-root-key-0123456789abcdef"
	tablesTestModule = "credential.delivery.tables-test"
	tablesTestPrefix = "SPEEDDELIVERYTABLES"
)

// The sources the configuration loader names for a sensitive item in its
// diagnostics.
const (
	loadedFromPrimary = "the primary config source"
	loadedFromDefault = "its declared default"
)

// sensitiveItemLine returns the diagnostic line the loader writes for the
// sensitive item at path that takes its value from source.
func sensitiveItemLine(path, source string) string {
	return fmt.Sprintf("config: sensitive item %q takes its value from %s", path, source)
}

// checkLoaderDiagnostics fails the case unless the diagnostics the loader wrote
// are exactly the lines in want, each once, so a new warning is never hidden
// among the lines a fixture expects.
func checkLoaderDiagnostics(t *testing.T, diagnostics string, want []string) {
	t.Helper()
	remaining := make(map[string]int, len(want))
	for _, line := range want {
		remaining[line]++
	}
	for line := range strings.SplitSeq(diagnostics, "\n") {
		switch {
		case line == "":
		case remaining[line] > 0:
			remaining[line]--
		default:
			t.Errorf("loading the configuration wrote the unexpected diagnostic %q", line)
		}
	}
	for line, missing := range remaining {
		if missing > 0 {
			t.Errorf("loading the configuration did not write the diagnostic %q", line)
		}
	}
}

// forEachEngine runs fn as a subtest on every engine.
func forEachEngine(t *testing.T, fn func(t *testing.T, e engine)) {
	t.Helper()
	for _, e := range engines {
		t.Run(e.name, func(t *testing.T) { fn(t, e) })
	}
}

// deliveryDatabase is the database the cases run on: the engine's capability
// with the tenant filter registered, as in production.
type deliveryDatabase struct {
	db.Database
	roster tenant.Catalog
}

// seeded returns a context that bypasses the tenant filter, for the cases that
// write or read rows directly.
func (d deliveryDatabase) seeded(t *testing.T) context.Context {
	t.Helper()
	return tenant.CrossTenant(t.Context())
}

// session returns the connection handle bound to the seeded context.
func (d deliveryDatabase) session(t *testing.T) *gorm.DB {
	t.Helper()
	return d.DB().WithContext(d.seeded(t))
}

// enter registers the tenant id and returns a context that belongs to it.
func (d deliveryDatabase) enter(t *testing.T, id string) context.Context {
	t.Helper()
	ctx := t.Context()
	if err := d.roster.Put(ctx, tenant.Tenant{ID: tenant.ID(id), Name: id, Status: tenant.StatusActive}); err != nil {
		t.Fatalf("registering tenant %q: %v", id, err)
	}
	entered, err := d.roster.Enter(ctx, tenant.ID(id))
	if err != nil {
		t.Fatalf("entering tenant %q: %v", id, err)
	}
	return entered
}

// openDeliveryDatabase delivers the engine's database capability with the
// encryption key configured, the tenant filter registered and this package's
// migrations applied by a module that declares nothing else. The assembly is
// shut down when the test ends.
func openDeliveryDatabase(t *testing.T, e engine) deliveryDatabase {
	t.Helper()
	body, err := json.Marshal(map[string]any{
		"db": map[string]any{e.section: map[string]any{
			"dsn":            e.locate(t),
			"encryption-key": tablesTestKey,
		}},
	})
	if err != nil {
		t.Fatalf("encoding the configuration: %v", err)
	}
	locator := filepath.Join(t.TempDir(), "config.json")
	if err = os.WriteFile(locator, body, 0o600); err != nil {
		t.Fatalf("writing the primary config source: %v", err)
	}
	declarer := core.Module{
		Name:      tablesTestModule,
		Resources: []any{db.Migrations{FS: migrations}},
	}
	modules := []core.Module{e.module, catalog.Module(), declarer}
	loading := core.New()
	loading.Register(jsonformat.Module())
	loading.Register(filesource.Module())
	loading.Register(core.Module{
		Name: "host",
		Resources: []any{hostconfig.HostIdentity{
			Prefix:         tablesTestPrefix,
			DefaultLocator: (&url.URL{Scheme: "file", Path: locator}).String(),
		}},
	})
	reg := core.New()
	reg.Register(hostconfig.Module())
	names := make([]string, 0, len(modules))
	for _, m := range modules {
		loading.Register(m)
		reg.Register(m)
		names = append(names, m.Name)
	}
	var diagnostics bytes.Buffer
	reader, err := hostconfig.LoadWith(t.Context(), loading, nil, hostconfig.LoadOptions{Stderr: &diagnostics})
	if err != nil {
		t.Fatalf("loading the configuration: %v", err)
	}
	prefix := "db." + e.section + "."
	checkLoaderDiagnostics(t, diagnostics.String(), []string{
		sensitiveItemLine(prefix+"dsn", loadedFromPrimary),
		sensitiveItemLine(prefix+"encryption-key", loadedFromPrimary),
		sensitiveItemLine(prefix+"encryption-retired-keys", loadedFromDefault),
	})
	reg.Supply(reader, hostconfig.ModuleName)

	delivered := make(chan deliveryDatabase, 1)
	release := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- reg.Drive(context.Background(), core.Drive{
			Depth:        core.StageStart,
			Participants: names,
			Action: func(_ context.Context, reg *core.Registry) error {
				database, resolveErr := core.Resolve[db.Database](reg)
				if resolveErr != nil {
					return resolveErr
				}
				roster, resolveErr := core.Resolve[tenant.Catalog](reg)
				if resolveErr != nil {
					return resolveErr
				}
				delivered <- deliveryDatabase{Database: database, roster: roster}
				<-release
				return nil
			},
		})
	}()
	select {
	case database := <-delivered:
		t.Cleanup(func() {
			close(release)
			if driveErr := <-done; driveErr != nil {
				t.Errorf("shutting the %s assembly down: %v", e.name, driveErr)
			}
		})
		return database
	case driveErr := <-done:
		if driveErr == nil {
			driveErr = errors.New("the drive ended without delivering the capability")
		}
		t.Fatalf("delivering the %s capability with the delivery tables: %v", e.name, driveErr)
		return deliveryDatabase{}
	}
}

// columnsOf lists a table's columns as the engine reports them, each with
// whether it accepts NULL.
func columnsOf(t *testing.T, database db.Database, table string) map[string]bool {
	t.Helper()
	types, err := database.DB().Migrator().ColumnTypes(table)
	if err != nil {
		t.Fatalf("reading the columns of %s: %v", table, err)
	}
	columns := make(map[string]bool, len(types))
	for _, column := range types {
		nullable, known := column.Nullable()
		if !known {
			t.Fatalf("the engine does not report whether %s.%s accepts NULL", table, column.Name())
		}
		columns[strings.ToLower(column.Name())] = nullable
	}
	return columns
}

// sqlErrorRecorder is a gorm logger that keeps the errors of failed
// statements instead of logging them, for a case that fails a statement on
// purpose and asserts the failure itself.
type sqlErrorRecorder struct {
	mu   sync.Mutex
	errs []error
}

func (l *sqlErrorRecorder) LogMode(logger.LogLevel) logger.Interface { return l }
func (l *sqlErrorRecorder) Info(context.Context, string, ...any)     {}
func (l *sqlErrorRecorder) Warn(context.Context, string, ...any)     {}
func (l *sqlErrorRecorder) Error(context.Context, string, ...any)    {}

func (l *sqlErrorRecorder) Trace(_ context.Context, _ time.Time, _ func() (string, int64), err error) {
	if err == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.errs = append(l.errs, err)
}

// failures returns the errors of the statements that failed so far.
func (l *sqlErrorRecorder) failures() []error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.errs)
}
