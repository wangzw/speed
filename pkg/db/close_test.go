package db_test

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	moderncsqlite "modernc.org/sqlite"

	"github.com/vislake/speed/pkg/config"
	jsonformat "github.com/vislake/speed/pkg/config/format/json"
	filesource "github.com/vislake/speed/pkg/config/source/file"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/db"
	"github.com/vislake/speed/pkg/internal/sqlitedialect"
)

const moduleDefaultCloseWait = 5 * time.Second

var errInjectedPoolClose = errors.New("injected pool close failure")

type failingCloseConnector struct {
	driver.Connector
	err error
}

func (c failingCloseConnector) Close() error { return c.err }

func handleWithPoolCloseError(t *testing.T, path string) *gorm.DB {
	t.Helper()
	base, err := moderncsqlite.NewConnector(path)
	if err != nil {
		t.Fatalf("building the SQLite connector: %v", err)
	}
	pool := sql.OpenDB(failingCloseConnector{Connector: base, err: errInjectedPoolClose})
	handle, err := gorm.Open(&sqlitedialect.Dialector{Conn: pool}, &gorm.Config{Logger: logger.Discard})
	if err != nil {
		_ = pool.Close()
		t.Fatalf("opening the handle with a failing pool close: %v", err)
	}
	return handle
}

type shutdownResult struct {
	err error
	at  time.Time
}

type closeDrive struct {
	Instance db.Database

	cancel context.CancelFunc
	done   chan error
	once   sync.Once
	err    error
}

func (d *closeDrive) shutdown() error {
	d.once.Do(func() {
		d.cancel()
		d.err = <-d.done
	})
	return d.err
}

func startCloseDrive(t *testing.T, spec db.Spec, body string) *closeDrive {
	t.Helper()
	locator := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(locator, []byte(body), 0o600); err != nil {
		t.Fatalf("writing the primary configuration source: %v", err)
	}

	reg := core.New()
	reg.Register(config.Module())
	reg.Register(jsonformat.Module())
	reg.Register(filesource.Module())
	reg.Register(core.Module{
		Name:      "host",
		Resources: []any{config.HostIdentity{Prefix: "SPEEDDBTEST", DefaultLocator: "file://" + locator}},
	})
	reg.Register(db.NewModule(spec))

	delivered := make(chan db.Database, 1)
	started := make(chan struct{})
	reg.Register(core.Module{
		Name:     "probe",
		Requires: []core.Requirement{{Token: (*db.Database)(nil)}},
		New: func(_ context.Context, reg *core.Registry) (any, error) {
			instance, err := core.Resolve[db.Database](reg)
			if err != nil {
				return nil, err
			}
			delivered <- instance
			return nil, nil
		},
		Init: func(context.Context, *core.Registry, any) error {
			close(started)
			return nil
		},
	})

	previous := os.Args
	os.Args = []string{"db.test"}
	app := config.NewApp(reg)
	app.Root().IncludeAll()
	app.Root().Do(core.StageServe, nil)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- app.Execute(ctx) }()

	var instance db.Database
	select {
	case err := <-done:
		os.Args = previous
		cancel()
		t.Fatalf("starting the drive: %v", err)
	case instance = <-delivered:
		os.Args = previous
	}
	select {
	case err := <-done:
		cancel()
		t.Fatalf("the drive ended before it began serving: %v", err)
	case <-started:
	}
	drive := &closeDrive{Instance: instance, cancel: cancel, done: done}
	t.Cleanup(func() { _ = drive.shutdown() })
	return drive
}

func holdConn(t *testing.T, pool *sql.DB) *sql.Conn {
	t.Helper()
	conn, err := pool.Conn(t.Context())
	if err != nil {
		t.Fatalf("holding a connection: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func holdTx(t *testing.T, pool *sql.DB) *sql.Tx {
	t.Helper()
	tx, err := pool.Begin()
	if err != nil {
		t.Fatalf("holding a transaction's connection: %v", err)
	}
	t.Cleanup(func() { _ = tx.Rollback() })
	return tx
}

func observeCloseWaitingForRelease(t *testing.T, pool *sql.DB, release func(), wait time.Duration,
	closeFn func() error,
) shutdownResult {
	t.Helper()
	pinged := make(chan error, 1)
	go func() { pinged <- pool.PingContext(t.Context()) }()

	finished := make(chan shutdownResult, 1)
	go func() {
		err := closeFn()
		finished <- shutdownResult{err: err, at: time.Now()}
	}()

	select {
	case err := <-pinged:
		if err == nil {
			t.Fatal("the waiting ping found a connection while the only one was held")
		}
	case res := <-finished:
		t.Fatalf("the close returned %v before the pool was closed", res.err)
	case <-time.After(coretest.Scale(5 * time.Second)):
		t.Fatal("the close never closed the pool")
	}

	select {
	case res := <-finished:
		t.Fatalf("the close returned %v while a connection was still held", res.err)
	case <-time.After(coretest.Scale(50 * time.Millisecond)):
	}

	releaseAt := time.Now()
	release()
	var res shutdownResult
	select {
	case res = <-finished:
	case <-time.After(coretest.Scale(5 * time.Second)):
		t.Fatal("the close did not return after the held connection was released")
	}
	if res.at.Before(releaseAt) {
		t.Errorf("the close returned at %v, before the connection was released at %v",
			res.at, releaseAt)
	}
	if limit := coretest.DeclaredAgainst(t, 200*time.Millisecond, 500*time.Millisecond, wait); res.at.Sub(releaseAt) > limit {
		t.Errorf("the close returned %v after the release, past the prompt bound of %v",
			res.at.Sub(releaseAt), limit)
	}
	return res
}

// TestTheModulesShutdownWaitsForAHeldConnection checks that the module's Close
// waits for a connection in use before it returns.
func TestTheModulesShutdownWaitsForAHeldConnection(t *testing.T) {
	drive := startCloseDrive(t, sqliteSpec(), hostConfig(t))
	pool := poolOf(t, drive.Instance.DB())
	pool.SetMaxOpenConns(1)
	pool.SetMaxIdleConns(0)
	held := holdConn(t, pool)

	res := observeCloseWaitingForRelease(t, pool, func() { _ = held.Close() },
		moduleDefaultCloseWait, drive.shutdown)
	if res.err != nil {
		t.Fatalf("shutdown returned %v after the held connection was released", res.err)
	}
}

// TestCloseWithinReturnsWhenConnectionsAreIdle checks that CloseWithin on a pool
// with no connection in use returns without waiting for its bound.
func TestCloseWithinReturnsWhenConnectionsAreIdle(t *testing.T) {
	handle := plainHandle(t, filepath.Join(t.TempDir(), "idle-close.db"))
	wait := moduleDefaultCloseWait
	started := time.Now()
	if err := db.CloseWithin(handle, wait); err != nil {
		t.Fatalf("CloseWithin on an idle pool returned %v, want nil", err)
	}
	took := time.Since(started)
	if limit := coretest.DeclaredAgainst(t, 200*time.Millisecond, 200*time.Millisecond, wait); took > limit {
		t.Errorf("CloseWithin waited %v on an idle pool, past the prompt bound of %v", took, limit)
	}
}

// TestCloseWithinWaitsForAConnectionReleasedDuringTheWait checks that
// CloseWithin stays blocked while a connection is in use and returns nil once
// it is released, for a held *sql.Conn and a held *sql.Tx.
func TestCloseWithinWaitsForAConnectionReleasedDuringTheWait(t *testing.T) {
	for _, c := range []struct {
		name string
		hold func(*testing.T, *sql.DB) func()
	}{
		{"connection", func(t *testing.T, pool *sql.DB) func() {
			conn := holdConn(t, pool)
			return func() { _ = conn.Close() }
		}},
		{"transaction", func(t *testing.T, pool *sql.DB) func() {
			tx := holdTx(t, pool)
			return func() { _ = tx.Rollback() }
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			handle := plainHandle(t, filepath.Join(t.TempDir(), "released.db"))
			pool := poolOf(t, handle)
			pool.SetMaxOpenConns(1)
			pool.SetMaxIdleConns(0)
			release := c.hold(t, pool)
			wait := coretest.Scale(5 * time.Second)

			res := observeCloseWaitingForRelease(t, pool, release, wait, func() error {
				return db.CloseWithin(handle, wait)
			})
			if res.err != nil {
				t.Fatalf("CloseWithin returned %v after the held connection was released", res.err)
			}
		})
	}
}

// TestCloseWithinReportsConnectionsStillOpenAtTheBound checks the error a pool
// with connections still in use past the bound gives, its count and chain.
func TestCloseWithinReportsConnectionsStillOpenAtTheBound(t *testing.T) {
	const secret = "close-wait-locator-secret"
	handle := plainHandle(t, filepath.Join(t.TempDir(), secret+".db"))
	pool := poolOf(t, handle)
	pool.SetMaxOpenConns(2)
	pool.SetMaxIdleConns(0)
	_ = holdConn(t, pool)
	_ = holdConn(t, pool)

	wait := coretest.Scale(100 * time.Millisecond)
	started := time.Now()
	err := db.CloseWithin(handle, wait)
	took := time.Since(started)

	var held *db.ConnectionsHeldError
	if !errors.As(err, &held) {
		t.Fatalf("CloseWithin gave %v, want *db.ConnectionsHeldError", err)
	}
	if held.Remaining != 2 {
		t.Errorf("ConnectionsHeldError.Remaining is %d, want the 2 connections still held", held.Remaining)
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("errors.Is(err, context.DeadlineExceeded) is false for %v", err)
	}
	if took < wait {
		t.Errorf("CloseWithin returned after %v, before its bound of %v", took, wait)
	}
	if limit := coretest.DeclaredAgainst(t, wait, 200*time.Millisecond, moduleDefaultCloseWait); took > limit {
		t.Errorf("CloseWithin took %v, past its bound %v plus room for a poll of %v; "+
			"an implementation that ignores wait and waits the default close-wait needs %v",
			took, wait, limit, moduleDefaultCloseWait)
	}
	text := err.Error()
	if !strings.Contains(text, "2") || !strings.Contains(text, "in use") {
		t.Errorf("the error %q does not name the 2 connections still in use", text)
	}
	if strings.Contains(text, secret) {
		t.Errorf("the error %q echoes the locator", text)
	}
}

// TestCloseWithinJoinsAPoolCloseErrorWithConnectionsHeld checks that a pool
// close error is joined with the held-connections error when the bound passes
// with connections still open.
func TestCloseWithinJoinsAPoolCloseErrorWithConnectionsHeld(t *testing.T) {
	handle := handleWithPoolCloseError(t, filepath.Join(t.TempDir(), "close-error-held.db"))
	pool := poolOf(t, handle)
	pool.SetMaxOpenConns(1)
	pool.SetMaxIdleConns(0)
	_ = holdConn(t, pool)

	wait := coretest.Scale(100 * time.Millisecond)
	err := db.CloseWithin(handle, wait)
	var held *db.ConnectionsHeldError
	if !errors.As(err, &held) {
		t.Fatalf("CloseWithin gave %v, want *db.ConnectionsHeldError in its chain", err)
	}
	if held.Remaining != 1 {
		t.Errorf("ConnectionsHeldError.Remaining is %d, want 1", held.Remaining)
	}
	if !errors.Is(err, errInjectedPoolClose) {
		t.Errorf("the error %v does not wrap the pool-close error %v", err, errInjectedPoolClose)
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("errors.Is(err, context.DeadlineExceeded) is false for %v", err)
	}
}

// TestCloseWithinReturnsAPoolCloseErrorWhenTheWaitCompletes checks that a pool
// close error is returned when every connection returns before the bound.
func TestCloseWithinReturnsAPoolCloseErrorWhenTheWaitCompletes(t *testing.T) {
	handle := handleWithPoolCloseError(t, filepath.Join(t.TempDir(), "close-error-released.db"))
	pool := poolOf(t, handle)
	pool.SetMaxOpenConns(1)
	pool.SetMaxIdleConns(0)
	conn := holdConn(t, pool)
	wait := coretest.Scale(5 * time.Second)

	res := observeCloseWaitingForRelease(t, pool, func() { _ = conn.Close() }, wait,
		func() error { return db.CloseWithin(handle, wait) })
	if !errors.Is(res.err, errInjectedPoolClose) {
		t.Errorf("CloseWithin returned %v, want the pool-close error %v", res.err, errInjectedPoolClose)
	}
	var held *db.ConnectionsHeldError
	if errors.As(res.err, &held) {
		t.Errorf("CloseWithin returned %v with *db.ConnectionsHeldError after every connection returned", res.err)
	}
}

// TestCloseWithinToleratesNilAndNonPositiveWait checks that a nil handle returns
// nil and a non-positive bound closes without waiting.
func TestCloseWithinToleratesNilAndNonPositiveWait(t *testing.T) {
	t.Run("nil handle", func(t *testing.T) {
		for _, wait := range []time.Duration{time.Second, 0, -time.Second} {
			if err := db.CloseWithin(nil, wait); err != nil {
				t.Errorf("CloseWithin(nil, %v) returned %v, want nil", wait, err)
			}
		}
	})
	for _, c := range []struct {
		name string
		wait time.Duration
	}{
		{"zero", 0},
		{"negative", -time.Second},
	} {
		t.Run(c.name, func(t *testing.T) {
			handle := plainHandle(t, filepath.Join(t.TempDir(), "non-positive.db"))
			pool := poolOf(t, handle)
			pool.SetMaxOpenConns(2)
			pool.SetMaxIdleConns(0)
			_ = holdConn(t, pool)

			started := time.Now()
			if err := db.CloseWithin(handle, c.wait); err != nil {
				t.Fatalf("CloseWithin with a %s bound and a connection held returned %v, want nil",
					c.name, err)
			}
			took := time.Since(started)
			if limit := coretest.DeclaredAgainst(t, 200*time.Millisecond, 200*time.Millisecond,
				moduleDefaultCloseWait); took > limit {
				t.Errorf("CloseWithin with a %s bound waited %v, want no wait", c.name, took)
			}
			if err := pool.PingContext(t.Context()); err == nil {
				t.Error("the pool still answers after CloseWithin, so it was never closed")
			}
		})
	}
}

// TestCloseWithinIsReentrantOnAClosedHandle checks that a second CloseWithin on
// a closed handle returns promptly when nothing is open and waits for what is.
func TestCloseWithinIsReentrantOnAClosedHandle(t *testing.T) {
	t.Run("nothing open", func(t *testing.T) {
		handle := plainHandle(t, filepath.Join(t.TempDir(), "closed-idle.db"))
		if err := db.CloseWithin(handle, 0); err != nil {
			t.Fatalf("the first close returned %v", err)
		}
		wait := moduleDefaultCloseWait
		started := time.Now()
		if err := db.CloseWithin(handle, wait); err != nil {
			t.Fatalf("closing the already closed handle returned %v", err)
		}
		took := time.Since(started)
		if limit := coretest.DeclaredAgainst(t, 200*time.Millisecond, 200*time.Millisecond, wait); took > limit {
			t.Errorf("closing an already closed idle handle waited %v, past the prompt bound of %v", took, limit)
		}
	})
	t.Run("connection in use", func(t *testing.T) {
		handle := plainHandle(t, filepath.Join(t.TempDir(), "closed-held.db"))
		pool := poolOf(t, handle)
		pool.SetMaxOpenConns(1)
		pool.SetMaxIdleConns(0)
		conn := holdConn(t, pool)
		if err := db.CloseWithin(handle, 0); err != nil {
			t.Fatalf("the first close with a connection held returned %v", err)
		}
		wait := coretest.Scale(5 * time.Second)

		res := observeCloseWaitingForRelease(t, pool, func() { _ = conn.Close() }, wait,
			func() error { return db.CloseWithin(handle, wait) })
		if res.err != nil {
			t.Fatalf("closing the already closed handle returned %v after the release", res.err)
		}
	})
}

// TestCloseWaitZeroClosesWithoutWaitingWhileAConnectionIsHeld checks that a
// configured close-wait of zero closes the pool without waiting while a
// connection is held.
func TestCloseWaitZeroClosesWithoutWaitingWhileAConnectionIsHeld(t *testing.T) {
	drive := startCloseDrive(t, sqliteSpec(), hostConfig(t, `"close-wait":"0s"`))
	pool := poolOf(t, drive.Instance.DB())
	pool.SetMaxOpenConns(1)
	pool.SetMaxIdleConns(0)
	_ = holdConn(t, pool)

	started := time.Now()
	if err := drive.shutdown(); err != nil {
		t.Fatalf("shutdown with close-wait 0 returned %v, want nil", err)
	}
	took := time.Since(started)
	if limit := coretest.DeclaredAgainst(t, 200*time.Millisecond, 200*time.Millisecond,
		moduleDefaultCloseWait); took > limit {
		t.Errorf("shutdown with close-wait 0 waited %v, want no wait", took)
	}
}

// TestShortCloseWaitMakesShutdownReportConnectionsInUse checks that the drive's
// shutdown returns a *db.ConnectionsHeldError when the configured bound passes
// with a connection still held.
func TestShortCloseWaitMakesShutdownReportConnectionsInUse(t *testing.T) {
	wait := coretest.Scale(100 * time.Millisecond)
	drive := startCloseDrive(t, sqliteSpec(),
		hostConfig(t, fmt.Sprintf(`"close-wait":%q`, wait.String())))
	pool := poolOf(t, drive.Instance.DB())
	pool.SetMaxOpenConns(1)
	pool.SetMaxIdleConns(0)
	_ = holdConn(t, pool)

	started := time.Now()
	err := drive.shutdown()
	took := time.Since(started)
	var held *db.ConnectionsHeldError
	if !errors.As(err, &held) {
		t.Fatalf("shutdown with close-wait %v gave %v, want an error carrying *db.ConnectionsHeldError",
			wait, err)
	}
	if held.Remaining != 1 {
		t.Errorf("ConnectionsHeldError.Remaining is %d, want the held connection count 1", held.Remaining)
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("errors.Is(err, context.DeadlineExceeded) is false for %v", err)
	}
	if took < wait {
		t.Errorf("shutdown returned after %v, before its bound of %v", took, wait)
	}
}

// TestAForeignSuppliedInstanceIsClosedWithoutWaiting checks that an instance
// the module did not build is closed by Close without waiting for its bound.
func TestAForeignSuppliedInstanceIsClosedWithoutWaiting(t *testing.T) {
	handle := plainHandle(t, filepath.Join(t.TempDir(), "foreign-close.db"))
	pool := poolOf(t, handle)
	pool.SetMaxOpenConns(1)
	pool.SetMaxIdleConns(0)
	_ = holdConn(t, pool)

	started := time.Now()
	err := db.NewModule(sqliteSpec()).Close(t.Context(), core.New(), &hostDatabase{handle: handle})
	if err != nil {
		t.Fatalf("the Close callback on a foreign instance returned %v, want nil", err)
	}
	took := time.Since(started)
	if limit := coretest.DeclaredAgainst(t, 200*time.Millisecond, 200*time.Millisecond,
		moduleDefaultCloseWait); took > limit {
		t.Errorf("the Close callback waited %v on a foreign instance, want no wait", took)
	}
}

// TestASuppliedOwnProductCloseWaitsForConnectionsInUse checks that a product
// this module's New built in another registry keeps its own Close bound when
// supplied.
func TestASuppliedOwnProductCloseWaitsForConnectionsInUse(t *testing.T) {
	spec := sqliteSpec()
	built := builtByNew(t, filepath.Join(t.TempDir(), "supplied-close.db"))
	pool := poolOf(t, built.DB())
	pool.SetMaxOpenConns(1)
	pool.SetMaxIdleConns(0)
	held := holdConn(t, pool)

	res := observeCloseWaitingForRelease(t, pool, func() { _ = held.Close() },
		moduleDefaultCloseWait, func() error {
			return db.NewModule(spec).Close(t.Context(), core.New(), built)
		})
	if res.err != nil {
		t.Fatalf("the Close callback on a supplied product returned %v after the release", res.err)
	}
}
