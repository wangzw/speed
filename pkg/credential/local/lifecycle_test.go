//go:build unix

package local

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/credential/delivery"
	"github.com/vislake/speed/pkg/credential/internal/helperwire"
)

// errLifecycleBoom is the failure the stand-ins answer on purpose.
var errLifecycleBoom = errors.New("lifecycle test: injected failure")

// lifecycleRoot returns a fresh root directory and its resolved path.
func lifecycleRoot(t *testing.T) (root, resolved string) {
	t.Helper()
	root = t.TempDir()
	resolved, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("resolving %s: %v", root, err)
	}
	return root, resolved
}

// lifecycleOpen opens environment id of the tenant ctx carries on root and
// fails the case when Open fails.
func lifecycleOpen(t *testing.T, tc *testCarrier, ctx context.Context, id, root string) {
	t.Helper()
	if err := tc.Open(ctx, id, LocalSpec{Root: root}); err != nil {
		t.Fatalf("Open(%s) = %v", id, err)
	}
}

// lifecycleRow reads the record of environment id of tenant ten directly.
func lifecycleRow(t *testing.T, tc *testCarrier, ten, id string) (environmentRow, bool) {
	t.Helper()
	var rows []environmentRow
	if err := tc.database.session(t).Where("tenant_id = ? AND id = ?", ten, id).Find(&rows).Error; err != nil {
		t.Fatalf("reading the record of %s/%s: %v", ten, id, err)
	}
	if len(rows) == 0 {
		return environmentRow{}, false
	}
	return rows[0], true
}

// lifecycleState returns the state c holds for environment id of the tenant
// ctx carries.
func lifecycleState(t *testing.T, c *carrier, ctx context.Context, id string) (envState, bool) {
	t.Helper()
	key, err := keyOf(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	return c.held(key)
}

// lifecycleMethods returns the methods of calls, in order.
func lifecycleMethods(calls []deliveriesCall) []string {
	out := make([]string, 0, len(calls))
	for _, call := range calls {
		out = append(out, call.Method)
	}
	return out
}

// lifecycleAbsent reports whether nothing exists at p, not even a link.
func lifecycleAbsent(p string) bool {
	_, err := os.Lstat(p)
	return errors.Is(err, fs.ErrNotExist)
}

// lifecycleWaitCtx is a context that reports when something first waits on
// it: the lock of an environment is the first thing Open and Close wait on.
type lifecycleWaitCtx struct {
	context.Context
	once    sync.Once
	waiting chan struct{}
}

func newLifecycleWaitCtx(parent context.Context) *lifecycleWaitCtx {
	return &lifecycleWaitCtx{Context: parent, waiting: make(chan struct{})}
}

func (c *lifecycleWaitCtx) Done() <-chan struct{} {
	c.once.Do(func() { close(c.waiting) })
	return c.Context.Done()
}

// lifecycleEvents records the order of what the stand-ins observe.
type lifecycleEvents struct {
	mu     sync.Mutex
	events []string
}

func (e *lifecycleEvents) add(event string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.events = append(e.events, event)
}

func (e *lifecycleEvents) list() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return slices.Clone(e.events)
}

// lifecycleResult waits for an error that a goroutine sends on out.
func lifecycleResult(t *testing.T, what string, out <-chan error) error {
	t.Helper()
	select {
	case err := <-out:
		return err
	case <-time.After(coretest.Scale(10 * time.Second)):
	}
	t.Fatalf("timed out waiting for %s", what)
	return nil
}

// TestOpenWritesRowAndSyncs checks that Open records the resolved root, this
// replica's host and the moment, synchronizes the environment once within
// its tenant, and leaves it running.
func TestOpenWritesRowAndSyncs(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tc := newTestCarrier(t, e, testCarrierOptions{})
		ctx := tc.database.enter(t, "ten-one")
		root, resolved := lifecycleRoot(t)
		lifecycleOpen(t, tc, ctx, "env", root)

		row, found := lifecycleRow(t, tc, "ten-one", "env")
		want := environmentRow{Root: resolved, Host: testHost, OpenedAt: testNow.UnixMilli()}
		if !found || row.Root != want.Root || row.Host != want.Host || row.OpenedAt != want.OpenedAt {
			t.Errorf("the record = %+v (found %v), want root %q, host %q, opened_at %d",
				row, found, want.Root, want.Host, want.OpenedAt)
		}
		calls := tc.deliveries.Calls()
		wantCall := deliveriesCall{Method: "Sync", Env: delivery.Environment{Kind: Kind, ID: "env"}, Tenant: "ten-one"}
		if len(calls) != 1 || calls[0] != wantCall {
			t.Errorf("the delivery layer received %+v, want one %+v", calls, wantCall)
		}
		info, err := tc.Stat(ctx, "env")
		if err != nil || !info.Running || info.Root != resolved {
			t.Errorf("Stat after Open = %+v, %v, want running on %q", info, err, resolved)
		}
	})
}

// TestOpenRunningBeforeSync checks that the environment already runs when
// Sync is called, so the synchronization can write into it.
func TestOpenRunningBeforeSync(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tc := newTestCarrier(t, e, testCarrierOptions{})
		ctx := tc.database.enter(t, "ten-one")
		root, resolved := lifecycleRoot(t)
		var during delivery.CarrierInfo
		var statErr, writeErr error
		tc.deliveries.SyncFunc = func(ctx context.Context, env delivery.Environment) error {
			during, statErr = tc.Stat(ctx, env.ID)
			writeErr = tc.WriteFile(ctx, env.ID, "/etc/tool/config", 0o600, []byte("synced"))
			return nil
		}
		lifecycleOpen(t, tc, ctx, "env", root)
		if statErr != nil || !during.Running || during.Root != resolved {
			t.Errorf("Stat during Sync = %+v, %v, want running on %q", during, statErr, resolved)
		}
		if writeErr != nil {
			t.Fatalf("WriteFile during Sync = %v", writeErr)
		}
		got, err := os.ReadFile(filepath.Join(root, "etc", "tool", "config"))
		if err != nil || string(got) != "synced" {
			t.Errorf("the file written during Sync = %q, %v, want %q", got, err, "synced")
		}
	})
}

// TestOpenWaitsForSync checks that Open does not return while Sync runs.
func TestOpenWaitsForSync(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tc := newTestCarrier(t, e, testCarrierOptions{})
		ctx := tc.database.enter(t, "ten-one")
		root, _ := lifecycleRoot(t)
		entered := make(chan struct{})
		release := make(chan struct{})
		tc.deliveries.SyncFunc = func(context.Context, delivery.Environment) error {
			close(entered)
			<-release
			return nil
		}
		done := make(chan error, 1)
		go func() { done <- tc.Open(ctx, "env", LocalSpec{Root: root}) }()
		helperSockAwait(t, "Sync is called", entered)
		select {
		case err := <-done:
			t.Fatalf("Open returned %v while Sync was running", err)
		default:
		}
		close(release)
		if err := lifecycleResult(t, "Open", done); err != nil {
			t.Errorf("Open = %v", err)
		}
	})
}

// TestOpenRootChecks checks that Open refuses an empty identifier and a root
// that is relative, missing or not a directory, writing no record and
// calling no delivery method.
func TestOpenRootChecks(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tc := newTestCarrier(t, e, testCarrierOptions{})
		ctx := tc.database.enter(t, "ten-one")
		parent := t.TempDir()
		file := filepath.Join(parent, "file")
		writeTestFile(t, file, "", 0o600)
		for _, c := range []struct {
			name, id, root string
			want           error
		}{
			{"empty identifier", "", parent, nil},
			{"relative", "env", "relative/root", fs.ErrInvalid},
			{"missing", "env", filepath.Join(parent, "missing"), fs.ErrNotExist},
			{"not a directory", "env", file, fs.ErrInvalid},
		} {
			err := tc.Open(ctx, c.id, LocalSpec{Root: c.root})
			if err == nil || (c.want != nil && !errors.Is(err, c.want)) {
				t.Errorf("Open with %s = %v, want an error wrapping %v", c.name, err, c.want)
			}
			checkNoSentinel(t, "Open with "+c.name, err)
		}
		if _, found := lifecycleRow(t, tc, "ten-one", "env"); found {
			t.Error("a refused Open left a record")
		}
		if calls := tc.deliveries.Calls(); len(calls) != 0 {
			t.Errorf("a refused Open called the delivery layer: %+v", calls)
		}
		if _, err := tc.Stat(ctx, "env"); !errors.Is(err, delivery.ErrGone) {
			t.Errorf("Stat after a refused Open = %v, want ErrGone", err)
		}
	})
}

// TestOpenResolvesSymlinkedRoot checks that a root given through a symbolic
// link is recorded and used as the directory it resolves to.
func TestOpenResolvesSymlinkedRoot(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tc := newTestCarrier(t, e, testCarrierOptions{})
		ctx := tc.database.enter(t, "ten-one")
		_, resolved := lifecycleRoot(t)
		link := filepath.Join(t.TempDir(), "link")
		writeTestLink(t, resolved, link)
		lifecycleOpen(t, tc, ctx, "env", link)

		if row, _ := lifecycleRow(t, tc, "ten-one", "env"); row.Root != resolved {
			t.Errorf("the recorded root = %q, want %q", row.Root, resolved)
		}
		if info, err := tc.Stat(ctx, "env"); err != nil || info.Root != resolved {
			t.Errorf("Stat = %+v, %v, want root %q", info, err, resolved)
		}
	})
}

// TestOpenHelperSocketOnlyWithSocketDir checks that Open creates the helper
// socket in socket-dir when one is configured and none otherwise.
func TestOpenHelperSocketOnlyWithSocketDir(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		t.Run("without socket-dir", func(t *testing.T) {
			tc := newTestCarrier(t, e, testCarrierOptions{})
			ctx := tc.database.enter(t, "ten-one")
			root, _ := lifecycleRoot(t)
			lifecycleOpen(t, tc, ctx, "env", root)
			if st, _ := lifecycleState(t, tc.carrier, ctx, "env"); st.helperSocket != "" {
				t.Errorf("the helper socket = %q, want none", st.helperSocket)
			}
			if _, err := tc.HelperChannel(ctx, "env"); !errors.Is(err, delivery.ErrUnsupported) {
				t.Errorf("HelperChannel = %v, want ErrUnsupported", err)
			}
		})
		t.Run("with socket-dir", func(t *testing.T) {
			dir := shortSocketDir(t)
			tc := newTestCarrier(t, e, testCarrierOptions{socketDir: dir})
			ctx := tc.database.enter(t, "ten-one")
			root, _ := lifecycleRoot(t)
			lifecycleOpen(t, tc, ctx, "env", root)
			st, _ := lifecycleState(t, tc.carrier, ctx, "env")
			if filepath.Dir(st.helperSocket) != dir || helperSockUnreachable(st.helperSocket) {
				t.Fatalf("the helper socket %q is not reachable in %s", st.helperSocket, dir)
			}
			raw, err := tc.HelperChannel(ctx, "env")
			if err != nil {
				t.Fatalf("HelperChannel = %v", err)
			}
			ch, err := helperwire.DecodeChannel(raw)
			if err != nil || ch.Kind != "unix" || ch.Path != st.helperSocket {
				t.Errorf("the channel = %+v, %v, want unix at %q", ch, err, st.helperSocket)
			}
		})
	})
}

// TestOpenSyncFailureKeepsOpen checks that a failed Sync fails Open while
// the environment stays open, and that another Open synchronizes again.
func TestOpenSyncFailureKeepsOpen(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tc := newTestCarrier(t, e, testCarrierOptions{})
		ctx := tc.database.enter(t, "ten-one")
		root, _ := lifecycleRoot(t)
		var fail atomic.Bool
		fail.Store(true)
		tc.deliveries.SyncFunc = func(context.Context, delivery.Environment) error {
			if fail.Load() {
				return errLifecycleBoom
			}
			return nil
		}
		if err := tc.Open(ctx, "env", LocalSpec{Root: root}); !errors.Is(err, errLifecycleBoom) {
			t.Fatalf("Open with a failing Sync = %v, want the Sync failure", err)
		}
		if info, err := tc.Stat(ctx, "env"); err != nil || !info.Running {
			t.Errorf("Stat after the failed Sync = %+v, %v, want running", info, err)
		}
		fail.Store(false)
		lifecycleOpen(t, tc, ctx, "env", root)
		if syncs := tc.deliveries.CallsTo("Sync"); len(syncs) != 2 {
			t.Errorf("Sync was called %d times, want 2", len(syncs))
		}
	})
}

// TestOpenAgainUpdatesRow checks that opening an open environment again on
// the same root updates the recorded moment, keeps the root handle and the
// helper socket, and synchronizes again.
func TestOpenAgainUpdatesRow(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tc := newTestCarrier(t, e, testCarrierOptions{socketDir: shortSocketDir(t)})
		ctx := tc.database.enter(t, "ten-one")
		root, _ := lifecycleRoot(t)
		lifecycleOpen(t, tc, ctx, "env", root)
		first, _ := lifecycleState(t, tc.carrier, ctx, "env")

		tc.clock.Advance(time.Minute)
		lifecycleOpen(t, tc, ctx, "env", root)
		row, _ := lifecycleRow(t, tc, "ten-one", "env")
		if want := testNow.Add(time.Minute).UnixMilli(); row.OpenedAt != want {
			t.Errorf("opened_at = %d, want %d", row.OpenedAt, want)
		}
		second, _ := lifecycleState(t, tc.carrier, ctx, "env")
		if second.handle != first.handle || second.helperSocket != first.helperSocket {
			t.Errorf("the second Open changed the state from %+v to %+v", first, second)
		}
		if helperSockUnreachable(second.helperSocket) {
			t.Error("the helper socket is not reachable after the second Open")
		}
		if syncs := tc.deliveries.CallsTo("Sync"); len(syncs) != 2 {
			t.Errorf("Sync was called %d times, want 2", len(syncs))
		}
	})
}

// TestOpenAgainSwitchesRoot checks that opening an open environment on
// another root makes writes land in the new root, keeps the helper socket
// and leaves the old root's files alone.
func TestOpenAgainSwitchesRoot(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tc := newTestCarrier(t, e, testCarrierOptions{socketDir: shortSocketDir(t)})
		ctx := tc.database.enter(t, "ten-one")
		oldRoot, _ := lifecycleRoot(t)
		newRoot, resolved := lifecycleRoot(t)
		lifecycleOpen(t, tc, ctx, "env", oldRoot)
		if err := tc.WriteFile(ctx, "env", "/kept", 0o600, []byte("old")); err != nil {
			t.Fatalf("WriteFile in the old root = %v", err)
		}
		first, _ := lifecycleState(t, tc.carrier, ctx, "env")

		lifecycleOpen(t, tc, ctx, "env", newRoot)
		if err := tc.WriteFile(ctx, "env", "/fresh", 0o600, []byte("new")); err != nil {
			t.Fatalf("WriteFile after switching = %v", err)
		}
		if got, err := os.ReadFile(filepath.Join(newRoot, "fresh")); err != nil || string(got) != "new" {
			t.Errorf("the new root holds %q, %v, want %q", got, err, "new")
		}
		if !lifecycleAbsent(filepath.Join(oldRoot, "fresh")) {
			t.Error("the write after switching landed in the old root")
		}
		if got, err := os.ReadFile(filepath.Join(oldRoot, "kept")); err != nil || string(got) != "old" {
			t.Errorf("the old root's file = %q, %v, want it kept", got, err)
		}
		second, _ := lifecycleState(t, tc.carrier, ctx, "env")
		if second.helperSocket != first.helperSocket || second.root != resolved {
			t.Errorf("after switching the state is %+v, want root %q and helper socket %q",
				second, resolved, first.helperSocket)
		}
		if row, _ := lifecycleRow(t, tc, "ten-one", "env"); row.Root != resolved {
			t.Errorf("the recorded root = %q, want %q", row.Root, resolved)
		}
	})
}

// TestOpenTakesOverRow checks that Open takes over a record of another host.
func TestOpenTakesOverRow(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tc := newTestCarrier(t, e, testCarrierOptions{})
		ctx := tc.database.enter(t, "ten-one")
		tc.database.insertEnvironment(t, environmentRow{
			TenantID: "ten-one", ID: "env", Root: "/elsewhere", Host: "host-b", OpenedAt: 1,
		})
		root, resolved := lifecycleRoot(t)
		lifecycleOpen(t, tc, ctx, "env", root)
		row, _ := lifecycleRow(t, tc, "ten-one", "env")
		if row.Host != testHost || row.Root != resolved || row.OpenedAt != testNow.UnixMilli() {
			t.Errorf("the record after the take-over = %+v, want host %q on %q", row, testHost, resolved)
		}
		if info, err := tc.Stat(ctx, "env"); err != nil || !info.Running {
			t.Errorf("Stat after the take-over = %+v, %v, want running", info, err)
		}
	})
}

// TestCloseSteps checks the order of Close: Withdraw while the environment
// is closing, Status and the removal of each placed directory, the removal
// of the helper socket, Forget, then the record; and that afterwards the
// environment is gone.
func TestCloseSteps(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tc := newTestCarrier(t, e, testCarrierOptions{socketDir: shortSocketDir(t)})
		ctx := tc.database.enter(t, "ten-one")
		root, _ := lifecycleRoot(t)
		lifecycleOpen(t, tc, ctx, "env", root)
		st, _ := lifecycleState(t, tc.carrier, ctx, "env")
		source := t.TempDir()
		const target = "/home/app/.config/tool"
		if err := tc.PlaceDir(ctx, "env", credential.DirRef{Path: source}, target); err != nil {
			t.Fatalf("PlaceDir = %v", err)
		}
		link := filepath.Join(root, "home", "app", ".config", "tool")

		events := &lifecycleEvents{}
		tc.deliveries.WithdrawFunc = func(ctx context.Context, env delivery.Environment) error {
			info, err := tc.Stat(ctx, env.ID)
			events.add(fmt.Sprintf("withdraw running=%v err=%v", info.Running, err))
			return nil
		}
		tc.deliveries.StatusFunc = func(context.Context, delivery.Environment) (delivery.PlanStatus, error) {
			events.add(fmt.Sprintf("status link=%v", !lifecycleAbsent(link)))
			return delivery.PlanStatus{Dirs: []delivery.DirStatus{
				{Mount: delivery.DirMount{Alias: "tool", Target: target}, Placed: true},
			}}, nil
		}
		tc.deliveries.ForgetFunc = func(context.Context, delivery.Environment) error {
			_, recorded := lifecycleRow(t, tc, "ten-one", "env")
			events.add(fmt.Sprintf("forget link=%v socket=%v record=%v",
				!lifecycleAbsent(link), !lifecycleAbsent(st.helperSocket), recorded))
			return nil
		}
		if err := tc.Close(ctx, "env"); err != nil {
			t.Fatalf("Close = %v", err)
		}
		want := []string{
			"withdraw running=false err=<nil>",
			"status link=true",
			"forget link=false socket=false record=true",
		}
		if got := events.list(); !slices.Equal(got, want) {
			t.Errorf("the steps = %q, want %q", got, want)
		}
		if got := lifecycleMethods(tc.deliveries.Calls()); !slices.Equal(got, []string{"Sync", "Withdraw", "Status", "Forget"}) {
			t.Errorf("the delivery calls = %v", got)
		}
		for _, call := range tc.deliveries.Calls() {
			if call.Tenant != "ten-one" || call.Env != (delivery.Environment{Kind: Kind, ID: "env"}) {
				t.Errorf("the call %+v is not for ten-one/env", call)
			}
		}
		if _, err := tc.Stat(ctx, "env"); !errors.Is(err, delivery.ErrGone) {
			t.Errorf("Stat after Close = %v, want ErrGone", err)
		}
		if _, held := lifecycleState(t, tc.carrier, ctx, "env"); held {
			t.Error("the carrier still holds the environment after Close")
		}
		if !lifecycleAbsent(link) || !lifecycleAbsent(st.helperSocket) {
			t.Error("the placed link or the helper socket outlived Close")
		}
		if _, err := os.Stat(source); err != nil {
			t.Errorf("the placed directory itself = %v, want it kept", err)
		}
	})
}

// TestCloseNoRow checks that closing an environment without a record
// succeeds without calling the delivery layer.
func TestCloseNoRow(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tc := newTestCarrier(t, e, testCarrierOptions{})
		ctx := tc.database.enter(t, "ten-one")
		if err := tc.Close(ctx, "absent"); err != nil {
			t.Errorf("Close(absent) = %v, want nil", err)
		}
		if calls := tc.deliveries.Calls(); len(calls) != 0 {
			t.Errorf("Close(absent) called the delivery layer: %+v", calls)
		}
	})
}

// TestCloseElsewhere checks that closing an environment recorded for another
// host answers ErrElsewhere without calling the delivery layer, and that this
// process lets go of what it still held of it.
func TestCloseElsewhere(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tc := newTestCarrier(t, e, testCarrierOptions{socketDir: shortSocketDir(t)})
		ctx := tc.database.enter(t, "ten-one")
		root, _ := lifecycleRoot(t)
		lifecycleOpen(t, tc, ctx, "env", root)
		st, _ := lifecycleState(t, tc.carrier, ctx, "env")
		if err := tc.database.session(t).Model(&environmentRow{}).
			Where("tenant_id = ? AND id = ?", "ten-one", "env").Update("host", "host-b").Error; err != nil {
			t.Fatalf("handing the record to host-b: %v", err)
		}
		before := len(tc.deliveries.Calls())

		if err := tc.Close(ctx, "env"); !errors.Is(err, ErrElsewhere) {
			t.Fatalf("Close = %v, want ErrElsewhere", err)
		}
		if calls := tc.deliveries.Calls()[before:]; len(calls) != 0 {
			t.Errorf("Close called the delivery layer: %+v", calls)
		}
		if _, held := lifecycleState(t, tc.carrier, ctx, "env"); held {
			t.Error("the carrier still holds the environment")
		}
		if !lifecycleAbsent(st.helperSocket) {
			t.Error("the helper socket outlived the close")
		}
		if row, found := lifecycleRow(t, tc, "ten-one", "env"); !found || row.Host != "host-b" {
			t.Errorf("the record = %+v (found %v), want it kept for host-b", row, found)
		}
	})
}

// TestCloseResumesAfterFailure checks that a Close whose step fails answers
// the failure, leaves the environment open as it was, without handing out a
// helper socket it already removed, and that the next Close carries on to the
// end, leaving no record and no socket behind.
func TestCloseResumesAfterFailure(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		for _, step := range []string{"withdraw", "status", "unplace", "helper", "forget", "delete"} {
			t.Run(step, func(t *testing.T) {
				dir := shortSocketDir(t)
				tc := newTestCarrier(t, e, testCarrierOptions{socketDir: dir})
				rec := &sqlErrorRecorder{}
				tc.db = tc.db.Session(&gorm.Session{Logger: rec})
				ctx := tc.database.enter(t, "ten-one")
				root, _ := lifecycleRoot(t)
				lifecycleOpen(t, tc, ctx, "env", root)
				st, _ := lifecycleState(t, tc.carrier, ctx, "env")
				if step == "helper" {
					if err := os.Remove(st.helperSocket); err != nil {
						t.Fatal(err)
					}
					if err := os.Mkdir(st.helperSocket, 0o700); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(filepath.Join(st.helperSocket, "keep"), nil, 0o600); err != nil {
						t.Fatal(err)
					}
				}

				var failing atomic.Bool
				failing.Store(true)
				failAt := func(name string) error {
					if step == name && failing.Load() {
						return errLifecycleBoom
					}
					return nil
				}
				tc.deliveries.WithdrawFunc = func(context.Context, delivery.Environment) error { return failAt("withdraw") }
				tc.deliveries.ForgetFunc = func(context.Context, delivery.Environment) error { return failAt("forget") }
				tc.deliveries.StatusFunc = func(context.Context, delivery.Environment) (delivery.PlanStatus, error) {
					target := "/placed"
					if step == "unplace" && failing.Load() {
						target = "placed"
					}
					return delivery.PlanStatus{Dirs: []delivery.DirStatus{{Mount: delivery.DirMount{Target: target}}}},
						failAt("status")
				}
				if err := tc.db.Callback().Delete().Before("gorm:delete").Register("lifecycle_test:fail",
					func(db *gorm.DB) {
						if failAt("delete") != nil {
							_ = db.AddError(errLifecycleBoom)
						}
					}); err != nil {
					t.Fatalf("registering the failing delete: %v", err)
				}

				err := tc.Close(ctx, "env")
				switch step {
				case "unplace":
					if !errors.Is(err, fs.ErrInvalid) {
						t.Fatalf("Close failing at %s = %v, want %v", step, err, fs.ErrInvalid)
					}
				case "helper":
					if !errors.Is(err, syscall.ENOTEMPTY) && !errors.Is(err, syscall.EEXIST) {
						t.Fatalf("Close failing at %s = %v, want the directory to be not empty", step, err)
					}
				default:
					if !errors.Is(err, errLifecycleBoom) {
						t.Fatalf("Close failing at %s = %v, want %v", step, err, errLifecycleBoom)
					}
				}
				if info, statErr := tc.Stat(ctx, "env"); statErr != nil || !info.Running {
					t.Errorf("Stat after the failed Close = %+v, %v, want running", info, statErr)
				}
				if step == "helper" {
					if raw, chErr := tc.HelperChannel(ctx, "env"); chErr == nil {
						if ch, decodeErr := helperwire.DecodeChannel(raw); decodeErr != nil || ch.Path == st.helperSocket {
							t.Errorf("HelperChannel after the failed Close = %+v, %v, still the removed socket %q",
								ch, decodeErr, st.helperSocket)
						}
					}
					if err = os.RemoveAll(st.helperSocket); err != nil {
						t.Fatal(err)
					}
				}
				if step == "forget" {
					lifecycleOpen(t, tc, ctx, "env", root)
					if reopened, _ := lifecycleState(t, tc.carrier, ctx, "env"); helperSockUnreachable(reopened.helperSocket) {
						t.Error("an Open after the helper socket was removed did not create a new one")
					}
				}

				failing.Store(false)
				if err = tc.Close(ctx, "env"); err != nil {
					t.Fatalf("the second Close = %v", err)
				}
				if _, statErr := tc.Stat(ctx, "env"); !errors.Is(statErr, delivery.ErrGone) {
					t.Errorf("Stat after the second Close = %v, want ErrGone", statErr)
				}
				if _, found := lifecycleRow(t, tc, "ten-one", "env"); found {
					t.Error("the record outlived the second Close")
				}
				if left, readErr := os.ReadDir(dir); readErr != nil || len(left) != 0 {
					t.Errorf("the socket directory after the second Close holds %v (%v), want nothing", left, readErr)
				}
				if withdraws := tc.deliveries.CallsTo("Withdraw"); len(withdraws) != 2 {
					t.Errorf("Withdraw was called %d times, want 2", len(withdraws))
				}
				if failures := rec.failures(); len(failures) != 0 {
					t.Errorf("statements failed: %v", failures)
				}
			})
		}
	})
}

// TestCloseWhenNotOpen checks that Close of an environment this process does
// not hold removes files through the recorded root while Stat answers not
// running.
func TestCloseWhenNotOpen(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tc := newTestCarrier(t, e, testCarrierOptions{})
		ctx := tc.database.enter(t, "ten-one")
		_, root := lifecycleRoot(t)
		writeTestFile(t, filepath.Join(root, "delivered"), "secret", 0o600)
		tc.database.insertEnvironment(t, environmentRow{
			TenantID: "ten-one", ID: "env", Root: root, Host: testHost, OpenedAt: 1,
		})
		var during delivery.CarrierInfo
		var statErr, removeErr error
		tc.deliveries.WithdrawFunc = func(ctx context.Context, env delivery.Environment) error {
			during, statErr = tc.Stat(ctx, env.ID)
			removeErr = tc.RemoveFile(ctx, env.ID, "/delivered")
			return removeErr
		}
		if err := tc.Close(ctx, "env"); err != nil {
			t.Fatalf("Close = %v", err)
		}
		if statErr != nil || during.Running || during.Root != root {
			t.Errorf("Stat while closing = %+v, %v, want not running on %q", during, statErr, root)
		}
		if removeErr != nil || !lifecycleAbsent(filepath.Join(root, "delivered")) {
			t.Errorf("RemoveFile while closing = %v, want the file removed", removeErr)
		}
		if _, found := lifecycleRow(t, tc, "ten-one", "env"); found {
			t.Error("the record outlived Close")
		}
		if _, held := lifecycleState(t, tc.carrier, ctx, "env"); held {
			t.Error("the carrier holds the environment after Close")
		}
	})
}

// TestCloseRootGone checks that Close completes when the recorded root no
// longer exists, its removals succeeding.
func TestCloseRootGone(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tc := newTestCarrier(t, e, testCarrierOptions{})
		ctx := tc.database.enter(t, "ten-one")
		gone := filepath.Join(t.TempDir(), "gone")
		tc.database.insertEnvironment(t, environmentRow{
			TenantID: "ten-one", ID: "env", Root: gone, Host: testHost, OpenedAt: 1,
		})
		tc.deliveries.WithdrawFunc = func(ctx context.Context, env delivery.Environment) error {
			return tc.RemoveFile(ctx, env.ID, "/delivered")
		}
		tc.deliveries.StatusFunc = func(context.Context, delivery.Environment) (delivery.PlanStatus, error) {
			return delivery.PlanStatus{Dirs: []delivery.DirStatus{{Mount: delivery.DirMount{Target: "/placed"}}}}, nil
		}
		if err := tc.Close(ctx, "env"); err != nil {
			t.Fatalf("Close = %v", err)
		}
		if _, found := lifecycleRow(t, tc, "ten-one", "env"); found {
			t.Error("the record outlived Close")
		}
		if got := lifecycleMethods(tc.deliveries.Calls()); !slices.Equal(got, []string{"Withdraw", "Status", "Forget"}) {
			t.Errorf("the delivery calls = %v", got)
		}
	})
}

// TestCloseDisabledTenant checks that an environment of a disabled tenant is
// closed within that tenant.
func TestCloseDisabledTenant(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tc := newTestCarrier(t, e, testCarrierOptions{})
		ctx := tc.database.enterDisabled(t, "ten-off")
		tc.database.insertEnvironment(t, environmentRow{
			TenantID: "ten-off", ID: "env", Root: t.TempDir(), Host: testHost, OpenedAt: 1,
		})
		if err := tc.Close(ctx, "env"); err != nil {
			t.Fatalf("Close = %v", err)
		}
		calls := tc.deliveries.Calls()
		if got := lifecycleMethods(calls); !slices.Equal(got, []string{"Withdraw", "Status", "Forget"}) {
			t.Errorf("the delivery calls = %v", got)
		}
		for _, call := range calls {
			if call.Tenant != "ten-off" {
				t.Errorf("%s ran in tenant %q, want ten-off", call.Method, call.Tenant)
			}
		}
		if _, found := lifecycleRow(t, tc, "ten-off", "env"); found {
			t.Error("the record outlived Close")
		}
	})
}

// TestCloseNoPlanSkipsDirs checks that a Status answering ErrNotFound counts
// as no placed directory and the close carries on.
func TestCloseNoPlanSkipsDirs(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tc := newTestCarrier(t, e, testCarrierOptions{})
		ctx := tc.database.enter(t, "ten-one")
		root, _ := lifecycleRoot(t)
		lifecycleOpen(t, tc, ctx, "env", root)
		tc.deliveries.StatusFunc = func(context.Context, delivery.Environment) (delivery.PlanStatus, error) {
			return delivery.PlanStatus{}, fmt.Errorf("no plan: %w", delivery.ErrNotFound)
		}
		if err := tc.Close(ctx, "env"); err != nil {
			t.Fatalf("Close = %v", err)
		}
		if got := lifecycleMethods(tc.deliveries.Calls()); !slices.Equal(got, []string{"Sync", "Withdraw", "Status", "Forget"}) {
			t.Errorf("the delivery calls = %v", got)
		}
		if _, found := lifecycleRow(t, tc, "ten-one", "env"); found {
			t.Error("the record outlived Close")
		}
	})
}

// TestOpenCloseMutualExclusion checks that a Close arriving while an Open of
// the same environment runs waits for it, and the other way round.
func TestOpenCloseMutualExclusion(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tc := newTestCarrier(t, e, testCarrierOptions{})
		ctx := tc.database.enter(t, "ten-one")
		root, _ := lifecycleRoot(t)
		events := &lifecycleEvents{}
		var blockSync, blockWithdraw atomic.Bool
		entered := make(chan struct{}, 1)
		release := make(chan struct{})
		tc.deliveries.SyncFunc = func(context.Context, delivery.Environment) error {
			if blockSync.Load() {
				entered <- struct{}{}
				<-release
			}
			events.add("sync")
			return nil
		}
		tc.deliveries.WithdrawFunc = func(context.Context, delivery.Environment) error {
			if blockWithdraw.Load() {
				entered <- struct{}{}
				<-release
			}
			events.add("withdraw")
			return nil
		}
		tc.deliveries.ForgetFunc = func(context.Context, delivery.Environment) error {
			events.add("forget")
			return nil
		}

		blockSync.Store(true)
		opened := make(chan error, 1)
		go func() { opened <- tc.Open(ctx, "env", LocalSpec{Root: root}) }()
		helperSockAwait(t, "Open reaches Sync", entered)
		blockSync.Store(false)
		waiting := newLifecycleWaitCtx(ctx)
		closed := make(chan error, 1)
		go func() { closed <- tc.Close(waiting, "env") }()
		helperSockAwait(t, "Close waits for the lock", waiting.waiting)
		release <- struct{}{}
		if err := lifecycleResult(t, "Open", opened); err != nil {
			t.Fatalf("Open = %v", err)
		}
		if err := lifecycleResult(t, "Close", closed); err != nil {
			t.Fatalf("Close = %v", err)
		}

		lifecycleOpen(t, tc, ctx, "env", root)
		blockWithdraw.Store(true)
		go func() { closed <- tc.Close(ctx, "env") }()
		helperSockAwait(t, "Close reaches Withdraw", entered)
		blockWithdraw.Store(false)
		waiting = newLifecycleWaitCtx(ctx)
		go func() { opened <- tc.Open(waiting, "env", LocalSpec{Root: root}) }()
		helperSockAwait(t, "Open waits for the lock", waiting.waiting)
		release <- struct{}{}
		if err := lifecycleResult(t, "Close", closed); err != nil {
			t.Fatalf("Close = %v", err)
		}
		if err := lifecycleResult(t, "Open", opened); err != nil {
			t.Fatalf("Open = %v", err)
		}

		want := []string{"sync", "withdraw", "forget", "sync", "withdraw", "forget", "sync"}
		if got := events.list(); !slices.Equal(got, want) {
			t.Errorf("the events = %v, want %v", got, want)
		}
		if info, err := tc.Stat(ctx, "env"); err != nil || !info.Running {
			t.Errorf("Stat after the last Open = %+v, %v, want running", info, err)
		}
	})
}

// TestLockWaitHonoursContext checks that an Open or Close waiting for the
// lock of an environment returns with its context's error when the context
// ends, doing nothing.
func TestLockWaitHonoursContext(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tc := newTestCarrier(t, e, testCarrierOptions{})
		ctx := tc.database.enter(t, "ten-one")
		root, _ := lifecycleRoot(t)
		entered := make(chan struct{})
		release := make(chan struct{})
		tc.deliveries.SyncFunc = func(context.Context, delivery.Environment) error {
			close(entered)
			<-release
			return nil
		}
		opened := make(chan error, 1)
		go func() { opened <- tc.Open(ctx, "env", LocalSpec{Root: root}) }()
		helperSockAwait(t, "Open reaches Sync", entered)

		for name, call := range map[string]func(context.Context) error{
			"Close": func(ctx context.Context) error { return tc.Close(ctx, "env") },
			"Open":  func(ctx context.Context) error { return tc.Open(ctx, "env", LocalSpec{Root: root}) },
		} {
			cancelable, cancel := context.WithCancel(ctx)
			waiting := newLifecycleWaitCtx(cancelable)
			done := make(chan error, 1)
			go func() { done <- call(waiting) }()
			helperSockAwait(t, name+" waits for the lock", waiting.waiting)
			cancel()
			if err := lifecycleResult(t, name, done); !errors.Is(err, context.Canceled) {
				t.Errorf("%s with its context ended while waiting = %v, want context.Canceled", name, err)
			}
		}
		close(release)
		if err := lifecycleResult(t, "Open", opened); err != nil {
			t.Fatalf("Open = %v", err)
		}
		if got := lifecycleMethods(tc.deliveries.Calls()); !slices.Equal(got, []string{"Sync"}) {
			t.Errorf("the delivery calls = %v, want only the first Open's Sync", got)
		}
	})
}

// TestCloseGivesUpOnCondition checks that the close process hands the record
// read under the lock and whether this process holds the environment open to
// its give-up condition, and does nothing when the condition holds.
func TestCloseGivesUpOnCondition(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tc := newTestCarrier(t, e, testCarrierOptions{})
		ctx := tc.database.enter(t, "ten-one")
		root, resolved := lifecycleRoot(t)
		lifecycleOpen(t, tc, ctx, "env", root)
		key, err := keyOf(ctx, "env")
		if err != nil {
			t.Fatal(err)
		}
		type seen struct {
			row         environmentRow
			found, open bool
		}
		var got []seen
		giveUp := func(answer bool) closeGiveUp {
			return func(row environmentRow, found, open bool) bool {
				got = append(got, seen{row, found, open})
				return answer
			}
		}

		if err = tc.closeEnv(ctx, key, giveUp(true)); err != nil {
			t.Fatalf("closeEnv giving up = %v", err)
		}
		if len(got) != 1 || !got[0].found || !got[0].open || got[0].row.Root != resolved || got[0].row.Host != testHost {
			t.Errorf("the condition saw %+v, want the record on %q, found and open", got, resolved)
		}
		if calls := lifecycleMethods(tc.deliveries.Calls()); !slices.Equal(calls, []string{"Sync"}) {
			t.Errorf("giving up called the delivery layer: %v", calls)
		}
		if info, statErr := tc.Stat(ctx, "env"); statErr != nil || !info.Running {
			t.Errorf("Stat after giving up = %+v, %v, want running", info, statErr)
		}

		if err = tc.closeEnv(ctx, key, giveUp(false)); err != nil {
			t.Fatalf("closeEnv not giving up = %v", err)
		}
		if _, found := lifecycleRow(t, tc, "ten-one", "env"); found {
			t.Error("the record outlived the close that did not give up")
		}
		got = nil
		if err = tc.closeEnv(ctx, key, giveUp(true)); err != nil || len(got) != 1 || got[0].found || got[0].open {
			t.Errorf("closeEnv without a record = %v, the condition saw %+v, want not found and not open", err, got)
		}
	})
}
