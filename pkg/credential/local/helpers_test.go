package local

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

	"github.com/vislake/speed/pkg/clock/clocktest"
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
	path := filepath.Join(t.TempDir(), "local.db")
	return fmt.Sprintf("%s?_busy_timeout=%d", path, coretest.Scale(30*time.Second).Milliseconds())
}

const (
	tablesTestKey    = "credential-local-tests-root-key-0123456789abcdef"
	tablesTestModule = "credential.local.tables-test"
	tablesTestPrefix = "SPEEDLOCALTABLES"
)

// testHost is the host of the carriers the cases build unless they set one.
const testHost = "host-a"

// testNow is where the manual clock of a test carrier starts.
var testNow = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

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

// loadConfigQuietly loads the configuration of reg and fails the case on any
// diagnostic other than the line naming the source of a sensitive item, so the
// lines a load writes stay out of the test log without hiding a warning.
func loadConfigQuietly(t *testing.T, reg *core.Registry) hostconfig.Reader {
	t.Helper()
	var diagnostics bytes.Buffer
	reader, err := hostconfig.LoadWith(t.Context(), reg, nil, hostconfig.LoadOptions{Stderr: &diagnostics})
	if err != nil {
		t.Fatalf("loading the configuration: %v", err)
	}
	for line := range strings.SplitSeq(diagnostics.String(), "\n") {
		if line != "" && !strings.HasPrefix(line, "config: sensitive item ") {
			t.Errorf("loading the configuration wrote the diagnostic %q", line)
		}
	}
	return reader
}

// forEachEngine runs fn as a subtest on every engine.
func forEachEngine(t *testing.T, fn func(t *testing.T, e engine)) {
	t.Helper()
	for _, e := range engines {
		t.Run(e.name, func(t *testing.T) { fn(t, e) })
	}
}

// localDatabase is the database the cases run on: the engine's capability
// with the tenant filter registered, as in production.
type localDatabase struct {
	db.Database
	roster tenant.Catalog
}

// session returns the connection handle under a context that bypasses the
// tenant filter, for the cases that write or read rows directly.
func (d localDatabase) session(t *testing.T) *gorm.DB {
	t.Helper()
	return d.DB().WithContext(tenant.CrossTenant(t.Context()))
}

// putTenant registers the tenant id with status s.
func (d localDatabase) putTenant(t *testing.T, id string, s tenant.Status) {
	t.Helper()
	if err := d.roster.Put(t.Context(), tenant.Tenant{ID: tenant.ID(id), Name: id, Status: s}); err != nil {
		t.Fatalf("registering tenant %q: %v", id, err)
	}
}

// enter registers the tenant id as active and returns a context that belongs
// to it.
func (d localDatabase) enter(t *testing.T, id string) context.Context {
	t.Helper()
	d.putTenant(t, id, tenant.StatusActive)
	entered, err := d.roster.Enter(t.Context(), tenant.ID(id))
	if err != nil {
		t.Fatalf("entering tenant %q: %v", id, err)
	}
	return entered
}

// enterDisabled registers the tenant id as disabled and returns a context
// that belongs to it, entered as work done while the tenant is not served.
func (d localDatabase) enterDisabled(t *testing.T, id string) context.Context {
	t.Helper()
	d.putTenant(t, id, tenant.StatusDisabled)
	entered, err := d.roster.EnterRegistered(t.Context(), tenant.ID(id))
	if err != nil {
		t.Fatalf("entering disabled tenant %q: %v", id, err)
	}
	return entered
}

// insertEnvironment writes an environment record directly.
func (d localDatabase) insertEnvironment(t *testing.T, row environmentRow) {
	t.Helper()
	if err := d.session(t).Create(&row).Error; err != nil {
		t.Fatalf("writing the record of environment %s/%s: %v", row.TenantID, row.ID, err)
	}
}

// openLocalDatabase delivers the engine's database capability with the
// encryption key configured, the tenant filter registered and this package's
// migrations applied by a module that declares nothing else. The assembly is
// shut down when the test ends.
func openLocalDatabase(t *testing.T, e engine) localDatabase {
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

	delivered := make(chan localDatabase, 1)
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
				delivered <- localDatabase{Database: database, roster: roster}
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
		t.Fatalf("delivering the %s capability with the local tables: %v", e.name, driveErr)
		return localDatabase{}
	}
}

// testCarrierOptions sets the configuration of a test carrier. An empty host
// is testHost.
type testCarrierOptions struct {
	host       string
	socketDir  string
	staleAfter time.Duration
}

// testCarrier is a carrier over a migrated database, with stand-ins for the
// delivery layer and a manual clock.
type testCarrier struct {
	*carrier
	database   localDatabase
	deliveries *fakeDeliveries
	helpers    *fakeHelpers
	clock      *clocktest.Manual
}

// newTestCarrier builds a carrier on the engine's database. It is not
// started; it is stopped when the test ends.
func newTestCarrier(t *testing.T, e engine, opts testCarrierOptions) *testCarrier {
	t.Helper()
	database := openLocalDatabase(t, e)
	return newTestCarrierOn(t, database, opts)
}

// newTestCarrierOn builds a carrier on an open database, so several carriers,
// standing for replicas, can share one. It is not started; it is stopped when
// the test ends.
func newTestCarrierOn(t *testing.T, database localDatabase, opts testCarrierOptions) *testCarrier {
	t.Helper()
	host := opts.host
	if host == "" {
		host = testHost
	}
	tc := &testCarrier{
		database:   database,
		deliveries: &fakeDeliveries{},
		helpers:    &fakeHelpers{},
		clock:      clocktest.New(testNow),
	}
	tc.carrier = newCarrier(deps{
		DB:         database.DB(),
		Catalog:    database.roster,
		Deliveries: tc.deliveries,
		Helpers:    tc.helpers,
		Clock:      tc.clock,
		Config:     config{host: host, socketDir: opts.socketDir, staleAfter: opts.staleAfter},
	})
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), coretest.Scale(10*time.Second))
		defer cancel()
		if err := tc.stop(ctx); err != nil {
			t.Errorf("stopping the test carrier: %v", err)
		}
	})
	return tc
}

// shortSocketDir creates a directory with a short name directly under TMPDIR
// for the sockets of a case, removed when the test ends. It fails the case
// when a socket name of socketNameLen characters would not fit after it.
func shortSocketDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "cs")
	if err != nil {
		t.Fatalf("creating a socket directory: %v", err)
	}
	t.Cleanup(func() {
		if removeErr := os.RemoveAll(dir); removeErr != nil {
			t.Errorf("removing the socket directory: %v", removeErr)
		}
	})
	if length := len(dir) + 1 + socketNameLen; length > maxSocketPath {
		tmp := os.TempDir()
		t.Fatalf("a socket in %q would take %d bytes, over the platform's limit of %d: TMPDIR %q is %d bytes long; "+
			"set TMPDIR to a shorter directory", dir, length, maxSocketPath, tmp, len(tmp))
	}
	return dir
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
