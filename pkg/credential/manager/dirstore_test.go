package manager

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/credential"
)

// dirSnapshot is the snapshot most rebuild cases seed.
var dirSnapshot = []snapshotFile{
	{Path: "auth.json", Mode: 0o600, Content: []byte(`{"token":"t"}`)},
	{Path: "sub/state", Mode: 0o640, Content: []byte("state")},
}

// TestDirStoreCreateRefusedWhenUnmounted checks that create answers
// ErrUnsupported and creates nothing while the root is not configured or not
// mounted.
func TestDirStoreCreateRefusedWhenUnmounted(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		t.Run("not configured", func(t *testing.T) {
			tm := newTestManager(t, e, withRealConstructors("newDirStore"))
			if err := tm.m.dirs.create(t.Context(), dirTenant, "c1"); !errors.Is(err, credential.ErrUnsupported) {
				t.Errorf("create without directory-root = %v, want ErrUnsupported", err)
			}
		})
		t.Run("marker missing", func(t *testing.T) {
			f := newDirFixture(t, e)
			f.unmount(t)
			if err := f.store.create(t.Context(), dirTenant, "c1"); !errors.Is(err, credential.ErrUnsupported) {
				t.Errorf("create on an unmounted root = %v, want ErrUnsupported", err)
			}
			if names := dirEntriesOf(t, f.root); len(names) != 0 {
				t.Errorf("the unmounted root holds %q, want nothing", names)
			}
		})
	})
}

// TestDirStoreRejectsUnsafeIdentifiers checks that every method refuses a
// tenant or credential identifier that is not a single safe path level, with
// an internal error and without touching the disk.
func TestDirStoreRejectsUnsafeIdentifiers(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newDirFixture(t, e)
		if !f.store.rootMounted(t.Context()) {
			t.Fatalf("the root is not mounted")
		}
		ids := [][2]string{
			{"", "c1"},
			{dirTenant, ""},
			{".", "c1"},
			{"..", "c1"},
			{dirTenant, "."},
			{dirTenant, ".."},
			{dirTenant, "a/b"},
			{dirTenant, "../c1"},
			{"../t1", "c1"},
			{dirTenant, dirRebuildPrefix + "x"},
			{rootMarkerFile, "c1"},
			{`a\b`, "c1"},
			{dirTenant, "c\x001"},
		}
		ctx := t.Context()
		methods := map[string]func(tenantID, id string) error{
			"create": func(tenantID, id string) error { return f.store.create(ctx, tenantID, id) },
			"ensure": func(tenantID, id string) error { _, err := f.store.ensure(ctx, tenantID, id); return err },
			"clear":  func(tenantID, id string) error { return f.store.clear(ctx, tenantID, id) },
			"remove": func(tenantID, id string) error { return f.store.remove(ctx, tenantID, id) },
		}
		for name, call := range methods {
			for _, id := range ids {
				err := call(id[0], id[1])
				if err == nil || errors.Is(err, credential.ErrUnsupported) || errors.Is(err, credential.ErrNotFound) {
					t.Errorf("%s(%q, %q) = %v, want an internal error", name, id[0], id[1], err)
				}
			}
		}
		if names := dirEntriesOf(t, f.root); !slices.Equal(names, []string{rootMarkerFile}) {
			t.Errorf("the root holds %q, want only the marker file", names)
		}
		if names := dirEntriesOf(t, f.parent); !slices.Equal(names, []string{"root"}) {
			t.Errorf("the root's parent holds %q, want only the root", names)
		}
	})
}

// TestDirStoreEnsureRebuildsEmptyWithoutSnapshot checks that ensure builds an
// empty directory for a credential whose row has no snapshot.
func TestDirStoreEnsureRebuildsEmptyWithoutSnapshot(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newDirFixture(t, e)
		f.seed(t, dirTenant, "c1", dirKindName, nil)

		path, err := f.store.ensure(t.Context(), dirTenant, "c1")
		if err != nil {
			t.Fatalf("ensure: %v", err)
		}

		if want := f.path(dirTenant, "c1"); path != want {
			t.Errorf("ensure = %s, want %s", path, want)
		}
		dirRequireMode(t, path, 0o700)
		if names := dirEntriesOf(t, path); len(names) != 0 {
			t.Errorf("the rebuilt directory holds %q, want nothing", names)
		}
	})
}

// TestDirStoreEnsureRefusedWhenUnmounted checks that ensure answers
// ErrUnsupported and builds nothing while the root is not mounted, whether the
// directory exists or not.
func TestDirStoreEnsureRefusedWhenUnmounted(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newDirFixture(t, e)
		f.seed(t, dirTenant, "missing", dirKindName, dirSnapshot)
		existing := f.mustCreate(t, "existing")
		f.unmount(t)

		for _, id := range []string{"missing", "existing"} {
			path, err := f.store.ensure(t.Context(), dirTenant, id)
			if !errors.Is(err, credential.ErrUnsupported) || path != "" {
				t.Errorf("ensure(%s) on an unmounted root = %q, %v; want no path and ErrUnsupported", id, path, err)
			}
		}
		if names := dirEntriesOf(t, filepath.Join(f.root, dirTenant)); !slices.Equal(names, []string{"existing"}) {
			t.Errorf("the tenant directory holds %q, want only the directory created before", names)
		}
		dirRequireMode(t, existing, 0o700)
	})
}

// TestDirStoreEnsureRefusesDeletingCredential checks that ensure answers
// ErrUnavailable and builds nothing for a credential that is being deleted or
// whose row is gone.
func TestDirStoreEnsureRefusesDeletingCredential(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newDirFixture(t, e)
		f.seed(t, dirTenant, "deleting", dirKindName, dirSnapshot)
		err := f.tm.database.session(t).Model(&credentialRow{}).
			Where("tenant_id = ? AND id = ?", dirTenant, "deleting").Update("deleting", true).Error
		if err != nil {
			t.Fatal(err)
		}
		f.store.beforeRename = func(_, id string) { t.Errorf("the rebuild of %s reached the rename", id) }

		for _, id := range []string{"deleting", "no-row"} {
			path, err := f.store.ensure(t.Context(), dirTenant, id)
			if !errors.Is(err, credential.ErrUnavailable) || path != "" {
				t.Errorf("ensure(%s) = %q, %v; want no path and ErrUnavailable", id, path, err)
			}
		}
		if names := dirEntriesOf(t, filepath.Join(f.root, dirTenant)); len(names) != 0 {
			t.Errorf("the tenant directory holds %q, want nothing", names)
		}
	})
}

// TestDirStoreEnsureNotifiesRebuild checks that the rebuild hook is told once
// for each directory create makes and each directory ensure rebuilds, also
// when another replica won the rebuild, and not for a directory already there.
func TestDirStoreEnsureNotifiesRebuild(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newDirFixture(t, e)
		calls := f.recordRebuilt()
		f.seed(t, dirTenant, "snap", dirKindName, dirSnapshot)
		f.seed(t, dirTenant, "empty", dirKindName, nil)
		f.seed(t, dirTenant, "race", dirKindName, dirSnapshot)
		f.store.beforeRename = func(_, id string) {
			if id == "race" {
				dirWriteHostFile(t, filepath.Join(f.path(dirTenant, id), "theirs"), "replica")
			}
		}
		ctx := t.Context()

		for _, id := range []string{"snap", "empty", "race", "snap"} {
			if _, err := f.store.ensure(ctx, dirTenant, id); err != nil {
				t.Fatalf("ensure(%s): %v", id, err)
			}
		}
		f.mustCreate(t, "made")
		f.mustCreate(t, "made")

		want := []fakeDirCall{
			{Tenant: dirTenant, ID: "snap"},
			{Tenant: dirTenant, ID: "empty"},
			{Tenant: dirTenant, ID: "race"},
			{Tenant: dirTenant, ID: "made"},
		}
		if got := calls.all(); !slices.Equal(got, want) {
			t.Errorf("the rebuild hook was told %v, want %v", got, want)
		}
	})
}

// TestDirStoreRebuildLeavesNoPartialDirectory checks that a rebuilt directory
// appears in place only complete and that neither success nor failure leaves
// the temporary directory behind.
func TestDirStoreRebuildLeavesNoPartialDirectory(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		t.Run("renamed complete", func(t *testing.T) {
			f := newDirFixture(t, e)
			f.seed(t, dirTenant, "c1", dirKindName, dirSnapshot)
			target := f.path(dirTenant, "c1")
			var paused atomic.Int32
			f.store.beforeRename = func(string, string) {
				paused.Add(1)
				if _, err := os.Lstat(target); !os.IsNotExist(err) {
					t.Errorf("before the rename the target answers %v, want it absent", err)
				}
				temps := f.tempEntries(t, dirTenant)
				if len(temps) != 1 {
					t.Fatalf("before the rename the tenant directory holds rebuild directories %q, want one", temps)
				}
				for _, file := range dirSnapshot {
					data, err := os.ReadFile(filepath.Join(f.root, dirTenant, temps[0], filepath.FromSlash(file.Path)))
					if err != nil || string(data) != string(file.Content) {
						t.Errorf("before the rename %s holds %q, %v; want it written", file.Path, data, err)
					}
				}
			}

			if _, err := f.store.ensure(t.Context(), dirTenant, "c1"); err != nil {
				t.Fatalf("ensure: %v", err)
			}

			if paused.Load() != 1 {
				t.Errorf("the rename was reached %d times, want once", paused.Load())
			}
			if temps := f.tempEntries(t, dirTenant); len(temps) != 0 {
				t.Errorf("rebuild directories %q are left", temps)
			}
			if names := dirEntriesOf(t, target); !slices.Equal(names, []string{"auth.json", "sub"}) {
				t.Errorf("the rebuilt directory holds %q", names)
			}
		})
		t.Run("failure", func(t *testing.T) {
			f := newDirFixture(t, e)
			snapshots := map[string][]snapshotFile{
				"file-as-dir": {
					{Path: "a", Mode: 0o600, Content: []byte("a")},
					{Path: "a/b", Mode: 0o600, Content: []byte("b")},
				},
				"escape": {
					{Path: "ok", Mode: 0o600, Content: []byte("ok")},
					{Path: "../escape", Mode: 0o600, Content: []byte("x")},
				},
			}
			f.store.beforeRename = func(_, id string) { t.Errorf("the failed rebuild of %s reached the rename", id) }
			for id, files := range snapshots {
				f.seed(t, dirTenant, id, dirKindName, files)

				if path, err := f.store.ensure(t.Context(), dirTenant, id); err == nil {
					t.Errorf("ensure(%s) = %s, want an error", id, path)
				}

				if _, err := os.Lstat(f.path(dirTenant, id)); !os.IsNotExist(err) {
					t.Errorf("after the failed rebuild of %s the target answers %v, want it absent", id, err)
				}
			}
			if temps := f.tempEntries(t, dirTenant); len(temps) != 0 {
				t.Errorf("failed rebuilds left %q", temps)
			}
			if names := dirEntriesOf(t, filepath.Join(f.root, dirTenant)); len(names) != 0 {
				t.Errorf("the tenant directory holds %q after failed rebuilds, want nothing", names)
			}
			if names := dirEntriesOf(t, f.parent); !slices.Equal(names, []string{"root"}) {
				t.Errorf("the root's parent holds %q, want only the root", names)
			}
		})
	})
}

// TestDirStoreRebuildLosesRaceCleanly checks that when the directory appears
// while ensure rebuilds it, ensure keeps the one in place, answers its path
// and drops its own temporary directory.
func TestDirStoreRebuildLosesRaceCleanly(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newDirFixture(t, e)
		f.seed(t, dirTenant, "c1", dirKindName, dirSnapshot)
		target := f.path(dirTenant, "c1")
		f.store.beforeRename = func(string, string) {
			dirWriteHostFile(t, filepath.Join(target, "theirs"), "replica")
		}

		path, err := f.store.ensure(t.Context(), dirTenant, "c1")
		if err != nil {
			t.Fatalf("ensure: %v", err)
		}

		if path != target {
			t.Errorf("ensure = %s, want %s", path, target)
		}
		if names := dirEntriesOf(t, target); !slices.Equal(names, []string{"theirs"}) {
			t.Errorf("the directory holds %q, want only what the other replica wrote", names)
		}
		if data, err := os.ReadFile(filepath.Join(target, "theirs")); err != nil || string(data) != "replica" {
			t.Errorf("the other replica's file holds %q, %v", data, err)
		}
		if temps := f.tempEntries(t, dirTenant); len(temps) != 0 {
			t.Errorf("rebuild directories %q are left", temps)
		}
	})
}

// credentialRead is what watchCredentialReads sees of one query: the state of
// its context when it started.
type credentialRead struct {
	ctxErr      error
	deadline    time.Time
	hasDeadline bool
}

// watchCredentialReads records every later query of the credential rows and,
// when fail is not nil, makes each of them answer fail.
func watchCredentialReads(t *testing.T, f *dirFixture, name string, fail error) *fakeCalls[credentialRead] {
	t.Helper()
	reads := &fakeCalls[credentialRead]{}
	watch := func(tx *gorm.DB) {
		if tx.Statement.Table != credentialsTable {
			return
		}
		read := credentialRead{ctxErr: tx.Statement.Context.Err()}
		read.deadline, read.hasDeadline = tx.Statement.Context.Deadline()
		reads.record(read)
		if fail != nil {
			_ = tx.AddError(fail)
		}
	}
	if err := f.tm.m.db.Callback().Query().Before("gorm:query").Register(name, watch); err != nil {
		t.Fatalf("registering the query callback: %v", err)
	}
	return reads
}

// TestEnsureKeepsDirectoryOnReadError checks that a directory ensure has
// renamed into place stays when the second read of the credential row fails
// for a reason other than a missing or deleting credential: the path is
// already in another caller's hands, and the leftover is for reclaim or the
// next ensure.
func TestEnsureKeepsDirectoryOnReadError(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newDirFixture(t, e)
		f.seed(t, dirTenant, "c1", dirKindName, dirSnapshot)
		injected := errors.New("injected read failure")
		f.store.beforeRename = func(string, string) {
			watchCredentialReads(t, f, "test:ensure-fail-reread", injected)
		}

		path, err := f.store.ensure(t.Context(), dirTenant, "c1")

		if !errors.Is(err, injected) || errors.Is(err, credential.ErrUnavailable) || path != "" {
			t.Errorf("ensure = %q, %v; want no path and the read error", path, err)
		}
		if _, err := os.Lstat(f.path(dirTenant, "c1")); err != nil {
			t.Errorf("the rebuilt directory after the failed read: %v, want it kept", err)
		} else if names := dirEntriesOf(t, f.path(dirTenant, "c1")); !slices.Equal(names, []string{"auth.json", "sub"}) {
			t.Errorf("the rebuilt directory holds %q after the failed read, want it kept whole", names)
		}
		if temps := f.tempEntries(t, dirTenant); len(temps) != 0 {
			t.Errorf("rebuild directories %q are left", temps)
		}
	})
}

// TestEnsureRereadsUnderEndedContext checks that a caller's context that ends
// after the rename does not decide the second read of the credential row: the
// read still runs, within renew-timeout, so the directory stays for a
// credential that is still wanted and goes for one that is not.
func TestEnsureRereadsUnderEndedContext(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		for _, deleted := range []bool{false, true} {
			name := "credential kept"
			if deleted {
				name = "credential deleted"
			}
			t.Run(name, func(t *testing.T) {
				f := newDirFixture(t, e)
				f.seed(t, dirTenant, "c1", dirKindName, dirSnapshot)
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				var reads *fakeCalls[credentialRead]
				f.store.beforeRename = func(tenantID, id string) {
					reads = watchCredentialReads(t, f, "test:ensure-ended-reread", nil)
					if deleted {
						err := f.tm.database.session(t).Where("tenant_id = ? AND id = ?", tenantID, id).Delete(&credentialRow{}).Error
						if err != nil {
							t.Errorf("deleting the row of %s: %v", id, err)
						}
					}
					cancel()
				}

				start := time.Now()
				path, err := f.store.ensure(ctx, dirTenant, "c1")
				finish := time.Now()

				target := f.path(dirTenant, "c1")
				if deleted {
					if !errors.Is(err, credential.ErrUnavailable) || path != "" {
						t.Errorf("ensure = %q, %v; want no path and ErrUnavailable", path, err)
					}
					if _, statErr := os.Lstat(target); !errors.Is(statErr, os.ErrNotExist) {
						t.Errorf("the directory of the deleted credential: %v, want it gone", statErr)
					}
				} else {
					if err != nil || path != target {
						t.Errorf("ensure = %q, %v; want %s and no error", path, err, target)
					}
					if _, statErr := os.Lstat(target); statErr != nil {
						t.Errorf("the rebuilt directory: %v, want it kept", statErr)
					} else if names := dirEntriesOf(t, target); !slices.Equal(names, []string{"auth.json", "sub"}) {
						t.Errorf("the rebuilt directory holds %q, want it kept whole", names)
					}
				}
				got := reads.all()
				if len(got) != 1 {
					t.Fatalf("the credential row was read %d times after the rename, want once", len(got))
				}
				if got[0].ctxErr != nil {
					t.Errorf("the second read ran under an ended context: %v", got[0].ctxErr)
				}
				timeout := f.tm.tunables.RenewTimeout
				deadline := got[0].deadline
				if !got[0].hasDeadline || deadline.Before(start.Add(timeout)) || deadline.After(finish.Add(timeout)) {
					t.Errorf("the second read's deadline is %v (set: %t) after the start, want renew-timeout %v",
						deadline.Sub(start), got[0].hasDeadline, timeout)
				}
			})
		}
	})
}

// TestEnsureDropsRebuildOfDeletingCredential checks that a directory rebuilt
// for a credential that is marked as being deleted while the rebuild runs is
// removed again and ensure answers ErrUnavailable.
func TestEnsureDropsRebuildOfDeletingCredential(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newDirFixture(t, e)
		f.seed(t, dirTenant, "c1", dirKindName, dirSnapshot)
		f.store.beforeRename = func(tenantID, id string) {
			err := f.tm.database.session(t).Model(&credentialRow{}).
				Where("tenant_id = ? AND id = ?", tenantID, id).Update("deleting", true).Error
			if err != nil {
				t.Errorf("marking %s as being deleted: %v", id, err)
			}
		}

		path, err := f.store.ensure(t.Context(), dirTenant, "c1")

		if !errors.Is(err, credential.ErrUnavailable) || path != "" {
			t.Errorf("ensure = %q, %v; want no path and ErrUnavailable", path, err)
		}
		if _, err := os.Lstat(f.path(dirTenant, "c1")); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("the directory of the deleting credential: %v, want it gone", err)
		}
		if temps := f.tempEntries(t, dirTenant); len(temps) != 0 {
			t.Errorf("rebuild directories %q are left", temps)
		}
	})
}

// TestDirStoreClearTakesKindLock checks that clear holds the lock of a DirKind
// while it deletes and releases it afterwards, and takes none for a generic
// kind.
func TestDirStoreClearTakesKindLock(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		t.Run("dir kind", func(t *testing.T) {
			f := newDirFixture(t, e)
			f.seed(t, dirTenant, "c1", dirKindName, nil)
			path := f.mustCreate(t, "c1")
			dirWriteHostFile(t, filepath.Join(path, "a"), "1")
			dirWriteHostFile(t, filepath.Join(path, "sub", "b"), "2")
			var listedAtLock, leftAtRelease, released atomic.Int32
			listedAtLock.Store(-1)
			leftAtRelease.Store(-1)
			f.kind.lockFn = func(_ context.Context, dir credential.Dir) (func(), error) {
				files, err := dir.List()
				if err != nil {
					t.Errorf("listing through the lock's handle: %v", err)
				}
				listedAtLock.Store(int32(len(files)))
				return func() {
					leftAtRelease.Store(int32(len(dirEntriesOf(t, path))))
					released.Add(1)
				}, nil
			}

			if err := f.store.clear(t.Context(), dirTenant, "c1"); err != nil {
				t.Fatalf("clear: %v", err)
			}

			if n := f.kind.lockCalls.count(); n != 1 {
				t.Errorf("Lock was called %d times, want once", n)
			}
			if n := listedAtLock.Load(); n != 2 {
				t.Errorf("the lock was taken over %d files, want the 2 still there", n)
			}
			if n := released.Load(); n != 1 {
				t.Errorf("the lock was released %d times, want once", n)
			}
			if n := leftAtRelease.Load(); n != 0 {
				t.Errorf("%d entries were left when the lock was released, want none", n)
			}
		})
		t.Run("generic kind", func(t *testing.T) {
			f := newDirFixture(t, e)
			f.seed(t, dirTenant, "c1", dirGenericKindName, nil)
			path := f.mustCreate(t, "c1")
			dirWriteHostFile(t, filepath.Join(path, "a"), "1")

			if err := f.store.clear(t.Context(), dirTenant, "c1"); err != nil {
				t.Fatalf("clear: %v", err)
			}

			if n := f.kind.lockCalls.count(); n != 0 {
				t.Errorf("Lock was called %d times for a generic kind, want never", n)
			}
			if names := dirEntriesOf(t, path); len(names) != 0 {
				t.Errorf("the cleared directory holds %q", names)
			}
		})
	})
}

// TestDirStoreClearProceedsAfterLockTimeout checks that clear waits for the
// kind's lock at most renew-timeout and then clears without it.
func TestDirStoreClearProceedsAfterLockTimeout(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newDirFixture(t, e)
		f.tm.tunables.RenewTimeout = 100 * time.Millisecond
		f.seed(t, dirTenant, "c1", dirKindName, nil)
		path := f.mustCreate(t, "c1")
		dirWriteHostFile(t, filepath.Join(path, "a"), "1")
		deadlines := make(chan time.Time, 1)
		f.kind.lockFn = func(ctx context.Context, _ credential.Dir) (func(), error) {
			deadline, ok := ctx.Deadline()
			if !ok {
				t.Errorf("Lock got a context without a deadline")
			}
			deadlines <- deadline
			<-ctx.Done()
			return nil, ctx.Err()
		}

		start := time.Now()
		err := dirWithin(t, "clear", func() error { return f.store.clear(t.Context(), dirTenant, "c1") })
		finish := time.Now()
		if err != nil {
			t.Fatalf("clear: %v", err)
		}

		deadline := <-deadlines
		timeout := f.tm.tunables.RenewTimeout
		if deadline.Before(start.Add(timeout)) || deadline.After(finish.Add(timeout)) {
			t.Errorf("Lock's deadline is %v after the start of clear, want renew-timeout %v", deadline.Sub(start), timeout)
		}
		if names := dirEntriesOf(t, path); len(names) != 0 {
			t.Errorf("the directory holds %q after clear, want nothing", names)
		}
		warns := f.logs.atLevel("WARN")
		if len(warns) != 1 || !strings.Contains(warns[0], "credential_id=c1") ||
			!strings.Contains(warns[0], "cause="+dirCauseLockTimeout) {
			t.Errorf("the Warn records are %q, want one naming c1 and the lock timeout", warns)
		}
	})
}

// TestDirStoreRemove checks that remove deletes the directory with its content
// and keeps the tenant's directory, that repeating it succeeds, and that it
// refuses while the root is not mounted.
func TestDirStoreRemove(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		t.Run("removed", func(t *testing.T) {
			f := newDirFixture(t, e)
			f.seed(t, dirTenant, "c1", dirKindName, nil)
			path := f.mustCreate(t, "c1")
			f.mustCreate(t, "c2")
			dirWriteHostFile(t, filepath.Join(path, "a"), "1")
			dirWriteHostFile(t, filepath.Join(path, "sub", "deeper", "b"), "2")
			ctx := t.Context()

			if err := f.store.remove(ctx, dirTenant, "c1"); err != nil {
				t.Fatalf("remove: %v", err)
			}

			if _, err := os.Lstat(path); !os.IsNotExist(err) {
				t.Errorf("after remove the directory answers %v, want it absent", err)
			}
			if names := dirEntriesOf(t, filepath.Join(f.root, dirTenant)); !slices.Equal(names, []string{"c2"}) {
				t.Errorf("the tenant directory holds %q, want only the other credential", names)
			}
			if n := f.kind.releaseCalls.count(); n != 1 {
				t.Errorf("the kind's lock was released %d times, want once", n)
			}
			for _, id := range []string{"c1", "never-created"} {
				if err := f.store.remove(ctx, dirTenant, id); err != nil {
					t.Errorf("remove(%s) of a missing directory = %v, want nil", id, err)
				}
			}
			if err := f.store.remove(ctx, "no-such-tenant", "c1"); err != nil {
				t.Errorf("remove in a tenant without a directory = %v, want nil", err)
			}
		})
		t.Run("refused while unmounted", func(t *testing.T) {
			f := newDirFixture(t, e)
			path := f.mustCreate(t, "c1")
			dirWriteHostFile(t, filepath.Join(path, "a"), "1")
			f.unmount(t)

			if err := f.store.clear(t.Context(), dirTenant, "c1"); !errors.Is(err, credential.ErrUnsupported) {
				t.Errorf("clear on an unmounted root = %v, want ErrUnsupported", err)
			}
			if err := f.store.remove(t.Context(), dirTenant, "c1"); !errors.Is(err, credential.ErrUnsupported) {
				t.Errorf("remove on an unmounted root = %v, want ErrUnsupported", err)
			}

			if names := dirEntriesOf(t, path); !slices.Equal(names, []string{"a"}) {
				t.Errorf("the directory holds %q, want its content left alone", names)
			}
		})
	})
}

// TestDirStoreRemoveWithoutCredentialRow checks that remove takes no lock and
// still deletes the directory when the credential row is gone or its kind is
// not registered.
func TestDirStoreRemoveWithoutCredentialRow(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newDirFixture(t, e)
		f.kind.lockFn = func(context.Context, credential.Dir) (func(), error) {
			t.Errorf("Lock was called for a credential without a registered kind")
			return func() {}, nil
		}
		f.seed(t, dirTenant, "unknown-kind", "a-kind-no-module-declares", nil)
		for _, id := range []string{"no-row", "unknown-kind"} {
			path := f.mustCreate(t, id)
			dirWriteHostFile(t, filepath.Join(path, "sub", "a"), "1")

			if err := f.store.remove(t.Context(), dirTenant, id); err != nil {
				t.Fatalf("remove(%s): %v", id, err)
			}

			if _, err := os.Lstat(path); !os.IsNotExist(err) {
				t.Errorf("after remove(%s) the directory answers %v, want it absent", id, err)
			}
		}
	})
}
