package db

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"path/filepath"
	"sync/atomic"
	"testing"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/db/internal/dbsuite"
	"github.com/vislake/speed/pkg/internal/sqlitedialect"
)

func exclusiveSpec(hook func(dsn string) (func() error, error)) Spec {
	return Spec{
		ModuleName:          probeNamespace,
		ConfigNamespace:     probeNamespace,
		Dialect:             SQLite,
		Dialector:           sqlitedialect.Open,
		ConstraintViolation: func(error) error { return nil },
		Exclusive:           hook,
	}
}

func exclusiveBody(dsn string, items ...string) string {
	section := fmt.Sprintf(`"dsn":%q`, dsn)
	for _, item := range items {
		section += "," + item
	}
	return fmt.Sprintf(`{"db":{"probe":{%s}}}`, section)
}

func runNew(t *testing.T, spec Spec, body string, modules ...core.Module) (core.Module, any, error) {
	t.Helper()
	module := NewModule(spec)
	reg := core.New()
	reg.Register(config.Module())
	reg.Register(module)
	for _, m := range modules {
		reg.Register(m)
	}
	reg.Supply(readerFor(t, spec, body), config.ModuleName)
	built, err := module.New(t.Context(), reg)
	return module, built, err
}

type watchedDialector struct {
	gorm.Dialector
	initialized *atomic.Int64
}

func (d *watchedDialector) Initialize(handle *gorm.DB) error {
	d.initialized.Add(1)
	return d.Dialector.Initialize(handle)
}

func watchedDialectorFor(initialized *atomic.Int64) func(string) gorm.Dialector {
	return func(dsn string) gorm.Dialector {
		return &watchedDialector{Dialector: sqlitedialect.Open(dsn), initialized: initialized}
	}
}

// TestExclusiveHookRunsOnlyWhenEnabledWithTrimmedLocator pins when the hook is called, what it
// receives, and that it runs before any connection is opened.
func TestExclusiveHookRunsOnlyWhenEnabledWithTrimmedLocator(t *testing.T) {
	for _, c := range []struct {
		name    string
		enabled string
		want    int64
	}{
		{"absent", "", 0},
		{"false", `"exclusive":false`, 0},
		{"true", `"exclusive":true`, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			var calls atomic.Int64
			var opened, openedAtHook atomic.Int64
			var received atomic.Value
			spec := exclusiveSpec(func(dsn string) (func() error, error) {
				calls.Add(1)
				received.Store(dsn)
				openedAtHook.Store(opened.Load())
				return func() error { return nil }, nil
			})
			spec.Dialector = watchedDialectorFor(&opened)
			locator := filepath.Join(t.TempDir(), "exclusive.db")
			items := []string{}
			if c.enabled != "" {
				items = append(items, c.enabled)
			}
			module, built, err := runNew(t, spec, exclusiveBody("  "+locator+"\t", items...))
			if err != nil {
				t.Fatalf("New with exclusive %s: %v", c.name, err)
			}
			product, ok := built.(*database)
			if !ok {
				t.Fatalf("New built %T, want a *database", built)
			}
			t.Cleanup(func() {
				if err := module.Close(t.Context(), core.New(), product); err != nil {
					t.Errorf("closing the product: %v", err)
				}
			})
			if got := calls.Load(); got != c.want {
				t.Errorf("the hook ran %d times, want %d", got, c.want)
			}
			if c.want == 0 {
				if opened.Load() == 0 {
					t.Error("no connection was opened")
				}
				return
			}
			if got := received.Load(); got != locator {
				t.Errorf("the hook received %q, want the trimmed locator %q", got, locator)
			}
			if got := openedAtHook.Load(); got != 0 {
				t.Errorf("%d connections were opened before the hook ran", got)
			}
			if opened.Load() == 0 {
				t.Error("New succeeded without opening a connection")
			}
		})
	}
}

// TestExclusiveHookFailureFailsNewWithoutOpeningAnything pins the error path of the hook.
func TestExclusiveHookFailureFailsNewWithoutOpeningAnything(t *testing.T) {
	sentinel := errors.New("the database file is in use")
	var opened atomic.Int64
	var openedAtHook atomic.Int64
	spec := exclusiveSpec(func(string) (func() error, error) {
		openedAtHook.Store(opened.Load())
		return nil, sentinel
	})
	spec.Dialector = watchedDialectorFor(&opened)
	_, built, err := runNew(t, spec, exclusiveBody(filepath.Join(t.TempDir(), "exclusive.db"), `"exclusive":true`))
	if !errors.Is(err, sentinel) {
		t.Fatalf("New gave %v, want an error wrapping the hook's error", err)
	}
	if built != nil {
		t.Errorf("New returned %T beside the hook's error, want nothing", built)
	}
	if got := openedAtHook.Load(); got != 0 {
		t.Errorf("%d connections were opened before the hook failed", got)
	}
	if got := opened.Load(); got != 0 {
		t.Errorf("%d connections were opened after the hook failed", got)
	}
}

// TestNilExclusiveReleaseLetsNewSucceed pins that a hook with nothing to hold is accepted.
func TestNilExclusiveReleaseLetsNewSucceed(t *testing.T) {
	spec := exclusiveSpec(func(string) (func() error, error) { return nil, nil })
	module, built, err := runNew(t, spec, exclusiveBody(filepath.Join(t.TempDir(), "exclusive.db"), `"exclusive":true`))
	if err != nil {
		t.Fatalf("New with a nil release: %v", err)
	}
	product, ok := built.(*database)
	if !ok {
		t.Fatalf("New built %T, want a *database", built)
	}
	if err := module.Close(t.Context(), core.New(), product); err != nil {
		t.Errorf("Close with no release to run: %v", err)
	}
}

// TestCloseRunsExclusiveReleaseOnceAfterPoolCloses pins the order and the once-only release.
func TestCloseRunsExclusiveReleaseOnceAfterPoolCloses(t *testing.T) {
	releaseErr := errors.New("releasing the exclusive lock failed")
	for _, c := range []struct {
		name       string
		releaseErr error
	}{
		{"clean release", nil},
		{"release error", releaseErr},
	} {
		t.Run(c.name, func(t *testing.T) {
			var calls atomic.Int64
			var product *database
			var pingErr error
			spec := exclusiveSpec(func(string) (func() error, error) {
				return func() error {
					calls.Add(1)
					pool, err := product.handle.DB()
					if err != nil {
						pingErr = err
					} else {
						pingErr = pool.PingContext(t.Context())
					}
					return c.releaseErr
				}, nil
			})
			module, built, err := runNew(t, spec,
				exclusiveBody(filepath.Join(t.TempDir(), "exclusive.db"), `"exclusive":true`))
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			var ok bool
			product, ok = built.(*database)
			if !ok {
				t.Fatalf("New built %T, want a *database", built)
			}
			pool, err := product.handle.DB()
			if err != nil {
				t.Fatalf("reaching the delivered pool: %v", err)
			}
			if beforeClose := pool.PingContext(t.Context()); beforeClose != nil {
				t.Fatalf("the delivered pool does not answer before Close: %v", beforeClose)
			}

			err = module.Close(t.Context(), core.New(), product)
			if c.releaseErr == nil {
				if err != nil {
					t.Errorf("Close reported %v, want nil", err)
				}
			} else if !errors.Is(err, c.releaseErr) {
				t.Errorf("Close reported %v, which does not carry the release error", err)
			}
			if got := calls.Load(); got != 1 {
				t.Errorf("the release ran %d times, want once", got)
			}
			if pingErr == nil {
				t.Error("the release ran while the pool still answered a ping")
			}

			if err := module.Close(t.Context(), core.New(), product); c.releaseErr == nil && err != nil {
				t.Errorf("a second Close reported %v, want nil", err)
			}
			if got := calls.Load(); got != 1 {
				t.Errorf("a second Close ran the release again: %d runs, want one", got)
			}
		})
	}
}

type closeFailConnector struct{ closeErr error }

func (c closeFailConnector) Connect(context.Context) (driver.Conn, error) {
	return closeFailConn(c), nil
}

func (c closeFailConnector) Driver() driver.Driver { return closeFailDriver(c) }

type closeFailDriver struct{ closeErr error }

func (d closeFailDriver) Open(string) (driver.Conn, error) {
	return closeFailConn(d), nil
}

type closeFailConn struct{ closeErr error }

func (closeFailConn) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("prepare is not supported")
}

func (c closeFailConn) Close() error { return c.closeErr }

func (closeFailConn) Begin() (driver.Tx, error) {
	return nil, errors.New("transactions are not supported")
}

type namedPool struct{ *sql.DB }

func (p namedPool) GetDBConn() (*sql.DB, error) { return p.DB, nil }

// TestCloseJoinsExclusiveReleaseErrorWithPoolCloseError pins that both failures are reported.
func TestCloseJoinsExclusiveReleaseErrorWithPoolCloseError(t *testing.T) {
	poolErr := errors.New("closing the connection pool failed")
	releaseErr := errors.New("releasing the exclusive lock failed")
	pool := sql.OpenDB(closeFailConnector{closeErr: poolErr})
	t.Cleanup(func() { _ = pool.Close() })
	if err := pool.Ping(); err != nil {
		t.Fatalf("opening a connection in the test pool: %v", err)
	}
	handle := &gorm.DB{Config: &gorm.Config{ConnPool: namedPool{DB: pool}}}
	var calls atomic.Int64
	product := &database{
		handle:  handle,
		release: func() error { calls.Add(1); return releaseErr },
	}
	err := NewModule(probeSpec()).Close(t.Context(), core.New(), product)
	if !errors.Is(err, poolErr) {
		t.Errorf("Close reported %v, which does not carry the pool-close error", err)
	}
	if !errors.Is(err, releaseErr) {
		t.Errorf("Close reported %v, which does not carry the release error", err)
	}
	if got := calls.Load(); got != 1 {
		t.Errorf("the release ran %d times, want once", got)
	}
}

type failingExclusivePlugin struct{ err error }

func (failingExclusivePlugin) Name() string { return "exclusive-failing" }

func (p failingExclusivePlugin) Initialize(*gorm.DB) error { return p.err }

// TestFailedNewAfterExclusiveHookReleasesOnce covers every failing path after the hook succeeds.
func TestFailedNewAfterExclusiveHookReleasesOnce(t *testing.T) {
	for _, c := range []struct {
		name    string
		body    func(t *testing.T) (string, []core.Module)
		wantErr error
	}{
		{
			name: "connection fails",
			body: func(t *testing.T) (string, []core.Module) {
				dsn := filepath.Join(t.TempDir(), "no-such-directory", "exclusive.db")
				return exclusiveBody(dsn, `"exclusive":true`), nil
			},
			wantErr: ErrConnectFailed,
		},
		{
			name: "encryption key refused",
			body: func(t *testing.T) (string, []core.Module) {
				dsn := filepath.Join(t.TempDir(), "exclusive.db")
				return exclusiveBody(dsn, `"exclusive":true`, `"encryption-key":"short"`), nil
			},
		},
		{
			name: "plugin fails",
			body: func(t *testing.T) (string, []core.Module) {
				dsn := filepath.Join(t.TempDir(), "exclusive.db")
				pluginErr := errors.New("the plugin refused to install")
				declarer := core.Module{
					Name:      "exclusive-failing",
					Resources: []any{Plugin{Plugin: failingExclusivePlugin{err: pluginErr}}},
				}
				return exclusiveBody(dsn, `"exclusive":true`), []core.Module{declarer}
			},
			wantErr: ErrPluginFailed,
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			var calls atomic.Int64
			spec := exclusiveSpec(func(string) (func() error, error) {
				return func() error { calls.Add(1); return nil }, nil
			})
			body, modules := c.body(t)
			_, built, err := runNew(t, spec, body, modules...)
			if err == nil {
				t.Fatalf("New succeeded, want the %s failure", c.name)
			}
			if c.wantErr != nil && !errors.Is(err, c.wantErr) {
				t.Errorf("New reported %v, want %v", err, c.wantErr)
			}
			if built != nil {
				t.Errorf("New returned %T beside the error, want nothing", built)
			}
			if got := calls.Load(); got != 1 {
				t.Errorf("the release ran %d times, want once", got)
			}
		})
	}
}

// TestSuppliedStandInHoldsNoExclusiveLock pins that a host's own Database carries no release.
func TestSuppliedStandInHoldsNoExclusiveLock(t *testing.T) {
	handle := dbsuite.OpenSQLite(t)
	pool, err := handle.DB()
	if err != nil {
		t.Fatalf("reaching the fixture's pool: %v", err)
	}
	var calls atomic.Int64
	spec := exclusiveSpec(func(string) (func() error, error) {
		calls.Add(1)
		return func() error { calls.Add(1); return nil }, nil
	})
	standIn := &stubDatabase{handle: handle, dialect: SQLite}
	if err := NewModule(spec).Close(t.Context(), core.New(), standIn); err != nil {
		t.Errorf("Close on the host's stand-in reported %v, want nil", err)
	}
	if err := pool.PingContext(t.Context()); err == nil {
		t.Error("the stand-in's pool still answers after Close")
	}
	if got := calls.Load(); got != 0 {
		t.Errorf("the hook or its release ran %d times for a supplied stand-in, want none", got)
	}
}

// TestCloseReleasesExclusiveProductBuiltInAnotherRegistry pins that Close releases any product of
// this package that holds a release, whatever Spec or registry built it.
func TestCloseReleasesExclusiveProductBuiltInAnotherRegistry(t *testing.T) {
	var calls atomic.Int64
	spec := exclusiveSpec(func(string) (func() error, error) {
		return func() error { calls.Add(1); return nil }, nil
	})
	_, built, err := runNew(t, spec,
		exclusiveBody(filepath.Join(t.TempDir(), "exclusive.db"), `"exclusive":true`))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	product, ok := built.(*database)
	if !ok {
		t.Fatalf("New built %T, want a *database", built)
	}
	other := probeSpec()
	other.ModuleName, other.ConfigNamespace = "db.other", "db.other"
	if err := NewModule(other).Close(t.Context(), core.New(), product); err != nil {
		t.Errorf("Close from another module reported %v, want nil", err)
	}
	if got := calls.Load(); got != 1 {
		t.Errorf("the release ran %d times, want once", got)
	}
}

// TestExclusiveDoesNotChangePrepareOrMigrate pins that a Spec with the hook behaves as one without.
func TestExclusiveDoesNotChangePrepareOrMigrate(t *testing.T) {
	for _, c := range []struct {
		name string
		spec func() (Spec, *atomic.Int64)
		body string
	}{
		{
			name: "without the hook",
			spec: func() (Spec, *atomic.Int64) { return probeSpec(), new(atomic.Int64) },
			body: `{"db":{"probe":{"dsn":"file::memory:"}}}`,
		},
		{
			name: "with the hook",
			spec: func() (Spec, *atomic.Int64) {
				called := new(atomic.Int64)
				return exclusiveSpec(func(string) (func() error, error) {
					called.Add(1)
					return nil, nil
				}), called
			},
			body: `{"db":{"probe":{"dsn":"file::memory:","exclusive":true}}}`,
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			spec, hookCalled := c.spec()

			if _, err := spec.prepare(readerFor(t, spec, `{}`)); err == nil {
				t.Error("Prepare accepted a configuration with no locator")
			}
			stance, err := spec.prepare(readerFor(t, spec, c.body))
			if err != nil {
				t.Fatalf("Prepare refused the configured locator: %v", err)
			}
			if stance.State != core.StateEnabled {
				t.Errorf("Prepare stated %v, want StateEnabled", stance.State)
			}

			handle := dbsuite.OpenSQLite(t)
			declarer := declaring("catalogue", migrationSet(SQLite, map[string]string{
				"0001_widgets.sql": createWidgets,
			}))
			if err := migrateThrough(t, spec, c.body, handle, declarer); err != nil {
				t.Fatalf("Migrate reported %v", err)
			}
			if !hasTable(t, handle, "widgets") {
				t.Error("Migrate applied no migration")
			}
			if got := hookCalled.Load(); got != 0 {
				t.Errorf("Prepare or Migrate called the hook %d times, want none", got)
			}
		})
	}
}
