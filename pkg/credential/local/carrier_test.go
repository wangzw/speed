package local

import (
	"context"
	"errors"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/credential/delivery"
	"github.com/vislake/speed/pkg/credential/internal/nofollow"
)

// deliverySentinels are the errors a carrier answer may wrap.
var deliverySentinels = []error{
	delivery.ErrInvalidPlan, delivery.ErrUnsupported, delivery.ErrNotFound,
	delivery.ErrNotRunning, delivery.ErrBusy, delivery.ErrGone,
}

// hold puts environment id of the tenant ctx carries into c's memory, open or
// closing, with root opened through nofollow, and returns the handle.
func hold(t *testing.T, c *carrier, ctx context.Context, id, root string, closing bool) *nofollow.Root {
	t.Helper()
	key, err := keyOf(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	handle, err := nofollow.Open(root)
	if err != nil {
		t.Fatalf("opening the root of %s: %v", id, err)
	}
	t.Cleanup(func() { _ = handle.Close() })
	st := envState{closing: closing, root: root, handle: handle}
	if !closing {
		st.helperSocket = filepath.Join(root, "helper.sock")
	}
	c.mu.Lock()
	c.envs[key] = st
	c.mu.Unlock()
	return handle
}

// waitUntil polls cond until it holds, failing the case after a scaled bound.
func waitUntil(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(coretest.Scale(10 * time.Second))
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting until %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

// TestMigrationsApply checks that both dialects' migrations create the
// environment table with its columns, all NOT NULL, and the host index.
func TestMigrationsApply(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		database := openLocalDatabase(t, e)
		types, err := database.DB().Migrator().ColumnTypes(environmentsTable)
		if err != nil {
			t.Fatalf("reading the columns of %s: %v", environmentsTable, err)
		}
		columns := map[string]bool{}
		for _, column := range types {
			nullable, known := column.Nullable()
			if !known {
				t.Fatalf("the engine does not report whether %s accepts NULL", column.Name())
			}
			columns[column.Name()] = nullable
		}
		for _, name := range []string{"tenant_id", "id", "root", "host", "opened_at"} {
			nullable, ok := columns[name]
			if !ok {
				t.Errorf("%s has no column %s", environmentsTable, name)
			} else if nullable {
				t.Errorf("%s.%s accepts NULL", environmentsTable, name)
			}
		}
		if len(columns) != 5 {
			t.Errorf("%s has columns %v, want five", environmentsTable, columns)
		}
		if !database.DB().Migrator().HasIndex(environmentsTable, "credential_local_environments_host_opened_at_idx") {
			t.Errorf("%s has no index on (host, opened_at)", environmentsTable)
		}
	})
}

// TestEnvironmentKey checks that one tenant cannot hold two records of one
// environment while two tenants, or two environments of one tenant, can.
func TestEnvironmentKey(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		database := openLocalDatabase(t, e)
		row := environmentRow{TenantID: "ten-one", ID: "env", Root: "/r1", Host: testHost, OpenedAt: 1}
		database.insertEnvironment(t, row)

		twin := row
		twin.Root = "/r2"
		rec := &sqlErrorRecorder{}
		err := database.session(t).Session(&gorm.Session{Logger: rec}).Create(&twin).Error
		if !errors.Is(err, gorm.ErrDuplicatedKey) {
			t.Errorf("a second record of t1/env = %v, want a duplicate key", err)
		}
		if failed := rec.failures(); len(failed) != 1 || !errors.Is(failed[0], gorm.ErrDuplicatedKey) {
			t.Errorf("the refused record failed %v, want one statement failing with gorm.ErrDuplicatedKey", failed)
		}

		other := row
		other.TenantID = "ten-two"
		database.insertEnvironment(t, other)
		sibling := row
		sibling.ID = "env-2"
		database.insertEnvironment(t, sibling)

		var count int64
		if err = database.session(t).Model(&environmentRow{}).Count(&count).Error; err != nil || count != 3 {
			t.Errorf("the table holds %d records (%v), want 3", count, err)
		}
	})
}

// TestStatCases checks Stat's three cases, an environment held open, one with
// a record this process does not hold, including one it holds closing, and
// one with no record, together with the roots writableRoot hands out for the
// same cases.
func TestStatCases(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		for _, socketDir := range []string{"", "/run/cs"} {
			name := "without socket-dir"
			if socketDir != "" {
				name = "with socket-dir"
			}
			t.Run(name, func(t *testing.T) {
				tc := newTestCarrier(t, e, testCarrierOptions{socketDir: socketDir})
				helper := socketDir != ""
				ctx := tc.database.enter(t, "ten-one")
				disabled := tc.database.enterDisabled(t, "ten-off")

				openRoot := t.TempDir()
				for _, rec := range []environmentRow{
					{TenantID: "ten-one", ID: "open", Root: "/recorded/open", Host: testHost, OpenedAt: 1},
					{TenantID: "ten-one", ID: "idle", Root: "/recorded/idle", Host: testHost, OpenedAt: 2},
					{TenantID: "ten-one", ID: "closing", Root: "/recorded/closing", Host: testHost, OpenedAt: 3},
					{TenantID: "ten-off", ID: "idle", Root: "/recorded/off", Host: testHost, OpenedAt: 4},
				} {
					tc.database.insertEnvironment(t, rec)
				}
				openHandle := hold(t, tc.carrier, ctx, "open", openRoot, false)
				closingHandle := hold(t, tc.carrier, ctx, "closing", t.TempDir(), true)

				info, err := tc.Stat(ctx, "open")
				want := delivery.CarrierInfo{Running: true, Arch: runtime.GOARCH, Helper: helper, Root: openRoot}
				if err != nil || info != want {
					t.Errorf("Stat(open) = %+v, %v, want %+v", info, err, want)
				}
				for _, c := range []struct {
					ctx  context.Context
					id   string
					root string
				}{
					{ctx, "idle", "/recorded/idle"},
					{ctx, "closing", "/recorded/closing"},
					{disabled, "idle", "/recorded/off"},
				} {
					info, err = tc.Stat(c.ctx, c.id)
					want = delivery.CarrierInfo{Helper: helper, Root: c.root}
					if err != nil || info != want {
						t.Errorf("Stat(%s in %s) = %+v, %v, want %+v", c.id, tenantIn(c.ctx), info, err, want)
					}
				}
				if _, err = tc.Stat(ctx, "absent"); !errors.Is(err, delivery.ErrGone) {
					t.Errorf("Stat(absent) = %v, want ErrGone", err)
				}
				if _, err = tc.Stat(tc.database.enter(t, "ten-two"), "open"); !errors.Is(err, delivery.ErrGone) {
					t.Errorf("Stat(open) in another tenant = %v, want ErrGone", err)
				}

				if root, err := tc.writableRoot(ctx, "open"); err != nil || root != openHandle {
					t.Errorf("writableRoot(open) = %p, %v, want the open handle", root, err)
				}
				if root, err := tc.writableRoot(ctx, "closing"); err != nil || root != closingHandle {
					t.Errorf("writableRoot(closing) = %p, %v, want the closing handle", root, err)
				}
				if _, err := tc.writableRoot(ctx, "idle"); !errors.Is(err, delivery.ErrNotRunning) {
					t.Errorf("writableRoot(idle) = %v, want ErrNotRunning", err)
				}
				if _, err := tc.writableRoot(ctx, "absent"); !errors.Is(err, delivery.ErrGone) {
					t.Errorf("writableRoot(absent) = %v, want ErrGone", err)
				}
			})
		}
	})
}

// TestStatOtherHostNotRunning checks that an environment this process holds
// open is not running once its record names another replica's host, and its
// root is the recorded one.
func TestStatOtherHostNotRunning(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tc := newTestCarrier(t, e, testCarrierOptions{})
		ctx := tc.database.enter(t, "ten-one")
		tc.database.insertEnvironment(t, environmentRow{
			TenantID: "ten-one", ID: "env", Root: "/taken/over", Host: "host-b", OpenedAt: 5,
		})
		hold(t, tc.carrier, ctx, "env", t.TempDir(), false)

		info, err := tc.Stat(ctx, "env")
		want := delivery.CarrierInfo{Root: "/taken/over"}
		if err != nil || info != want {
			t.Errorf("Stat = %+v, %v, want %+v", info, err, want)
		}
	})
}

// TestStatWithoutTenant checks that Stat and writableRoot under a context
// with no tenant answer an error that wraps no delivery sentinel.
func TestStatWithoutTenant(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tc := newTestCarrier(t, e, testCarrierOptions{})
		tc.database.insertEnvironment(t, environmentRow{
			TenantID: "ten-one", ID: "env", Root: "/r", Host: testHost, OpenedAt: 1,
		})
		_, statErr := tc.Stat(t.Context(), "env")
		_, rootErr := tc.writableRoot(t.Context(), "env")
		for name, err := range map[string]error{"Stat": statErr, "writableRoot": rootErr} {
			if err == nil {
				t.Errorf("%s without a tenant succeeded", name)
				continue
			}
			for _, sentinel := range deliverySentinels {
				if errors.Is(err, sentinel) {
					t.Errorf("%s without a tenant = %v, which wraps %v", name, err, sentinel)
				}
			}
		}
	})
}

// TestDeclareAndCheckDir checks that DeclareDir needs no declaration and
// CheckDir accepts every directory, whether or not the environment exists.
func TestDeclareAndCheckDir(t *testing.T) {
	c := newCarrier(deps{Config: config{host: testHost}})
	ref := credential.DirRef{Path: "/var/lib/speed/creds/c1"}
	decl, err := c.DeclareDir(t.Context(), ref, "/home/app/.config/tool")
	if decl != nil || err != nil {
		t.Errorf("DeclareDir = %v, %v, want nil, nil", decl, err)
	}
	if err = c.CheckDir(t.Context(), "absent", ref, "/home/app/.config/tool"); err != nil {
		t.Errorf("CheckDir = %v, want nil", err)
	}
}

// TestStopReleasesRegisteredSockets checks the stop framework: a registered
// listener cannot be reached after Stop and its file is removed while a
// released one is left alone, Stop waits for a tracked connection, gives up
// when its context ends, and is safe to repeat and to call before start.
func TestStopReleasesRegisteredSockets(t *testing.T) {
	t.Run("listeners", func(t *testing.T) {
		dir := shortSocketDir(t)
		c := newCarrier(deps{Config: config{host: testHost}})

		temporary, final := filepath.Join(dir, "t"), filepath.Join(dir, "f")
		ln, err := net.Listen("unix", temporary)
		if err != nil {
			t.Fatalf("listening: %v", err)
		}
		if err = os.Rename(temporary, final); err != nil {
			t.Fatal(err)
		}
		accepting := serve(ln)
		if _, err = c.shutdown.addListener(ln, final); err != nil {
			t.Fatalf("registering the listener: %v", err)
		}

		kept, err := net.Listen("unix", filepath.Join(dir, "k"))
		if err != nil {
			t.Fatalf("listening: %v", err)
		}
		t.Cleanup(func() { _ = kept.Close() })
		keptAccepting := serve(kept)
		release, err := c.shutdown.addListener(kept, "")
		if err != nil {
			t.Fatalf("registering the kept listener: %v", err)
		}
		release()
		release()

		dial(t, final)
		if err = c.stop(t.Context()); err != nil {
			t.Fatalf("Stop: %v", err)
		}
		select {
		case <-accepting:
		case <-time.After(coretest.Scale(10 * time.Second)):
			t.Fatal("the registered listener still accepts after Stop")
		}
		if conn, dialErr := net.Dial("unix", final); dialErr == nil {
			_ = conn.Close()
			t.Error("the registered socket is reachable after Stop")
		}
		if _, err = os.Lstat(final); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("the registered file after Stop: %v, want it removed", err)
		}
		select {
		case <-keptAccepting:
			t.Error("Stop closed a released listener")
		default:
		}
		dial(t, filepath.Join(dir, "k"))
	})

	t.Run("waits for connections", func(t *testing.T) {
		c := newCarrier(deps{Config: config{host: testHost}})
		server, client := net.Pipe()
		t.Cleanup(func() { _ = client.Close() })
		done := c.shutdown.track(server)
		stopped := make(chan error, 1)
		go func() { stopped <- c.stop(context.Background()) }()
		waitUntil(t, "Stop waits for the tracked connection", func() bool {
			c.shutdown.mu.Lock()
			defer c.shutdown.mu.Unlock()
			return c.shutdown.idle != nil
		})
		select {
		case err := <-stopped:
			t.Fatalf("Stop returned %v while a connection was being served", err)
		default:
		}
		if !c.shutdown.stopping() {
			t.Error("stopping() is false after Stop began")
		}
		if err := c.shutdown.answerContext().Err(); err != nil {
			t.Errorf("the answer context ended while Stop waits: %v", err)
		}
		done()
		done()
		select {
		case err := <-stopped:
			if err != nil {
				t.Errorf("Stop = %v, want nil", err)
			}
		case <-time.After(coretest.Scale(10 * time.Second)):
			t.Fatal("Stop did not return after the connection ended")
		}
		if c.shutdown.answerContext().Err() == nil {
			t.Error("the answer context is not canceled after Stop")
		}
	})

	t.Run("context ends", func(t *testing.T) {
		c := newCarrier(deps{Config: config{host: testHost}})
		conn := &closeRecorder{}
		done := c.shutdown.track(conn)
		t.Cleanup(done)
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if err := c.stop(ctx); !errors.Is(err, context.Canceled) {
			t.Errorf("Stop with an ended context = %v, want context.Canceled", err)
		}
		if c.shutdown.answerContext().Err() == nil {
			t.Error("the answer context is not canceled after Stop gave up")
		}
		if !conn.isClosed() {
			t.Error("Stop gave up without closing the tracked connection")
		}
	})

	t.Run("repeated and before start", func(t *testing.T) {
		c := newCarrier(deps{Config: config{host: testHost}})
		for i := range 2 {
			if err := c.stop(t.Context()); err != nil {
				t.Errorf("Stop #%d = %v, want nil", i+1, err)
			}
		}
		dir := shortSocketDir(t)
		ln, err := net.Listen("unix", filepath.Join(dir, "late"))
		if err != nil {
			t.Fatalf("listening: %v", err)
		}
		t.Cleanup(func() { _ = ln.Close() })
		if _, err = c.shutdown.addListener(ln, ""); !errors.Is(err, errStopped) {
			t.Errorf("registering after Stop = %v, want errStopped", err)
		}
	})
}

// closeRecorder is a connection that only records that it was closed.
type closeRecorder struct {
	mu     sync.Mutex
	closed bool
}

func (c *closeRecorder) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed = true
	return nil
}

func (c *closeRecorder) isClosed() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closed
}

// serve accepts and closes connections on ln until it is closed, and returns
// a channel closed when it stops accepting.
func serve(ln net.Listener) <-chan struct{} {
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			_ = conn.Close()
		}
	}()
	return stopped
}

// dial connects to the unix socket at path and fails the case when it cannot.
func dial(t *testing.T, path string) {
	t.Helper()
	conn, err := net.Dial("unix", path)
	if err != nil {
		t.Fatalf("connecting to the socket: %v", err)
	}
	_ = conn.Close()
}
