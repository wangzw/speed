package manager

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/core/coretest"
)

// watchPoll is how often a watch case looks again while it waits.
const watchPoll = 5 * time.Millisecond

// newWatchFixture builds a scan fixture with the credential c1 of scanTenantA
// holding files, lets configure set the store's test hooks, and runs one scan
// round, which starts the watcher and watches the directory. It returns the
// fixture and the credential's directory once the watcher has settled.
func newWatchFixture(t *testing.T, e engine, files map[string]string, configure func(*dirKeeper)) (*dirFixture, string) {
	t.Helper()
	f := newScanFixture(t, e)
	path := scanAdd(t, f, scanTenantA, "c1", dirKindName, files)
	if configure != nil {
		configure(f.store)
	}
	scanRun(t, f)
	watchSettle(t, f)
	return f, path
}

// watchRunning returns the running watcher and fails the case when there is
// none.
func watchRunning(t *testing.T, f *dirFixture) *dirWatch {
	t.Helper()
	w := f.store.watchRunning()
	if w == nil {
		t.Fatal("the watcher does not run")
	}
	return w
}

// watchSettle moves the manual clock past the debounce until the watcher has
// nothing queued, no debounce armed and no inspection under way, twice in a
// row.
func watchSettle(t *testing.T, f *dirFixture) {
	t.Helper()
	w := watchRunning(t, f)
	deadline := time.Now().Add(coretest.Scale(10 * time.Second))
	quietRounds := 0
	for quietRounds < 2 {
		if time.Now().After(deadline) {
			t.Fatal("the watcher did not settle")
		}
		f.tm.manual.Advance(watchDebounce)
		time.Sleep(watchPoll)
		w.mu.Lock()
		quiet := w.timer == nil && len(w.pending) == 0 && w.inspecting == 0
		w.mu.Unlock()
		if quiet {
			quietRounds++
		} else {
			quietRounds = 0
		}
	}
}

// watchAwaitChange moves the manual clock past the debounce until the digest
// of c1 differs from before, and returns the row. No scan round runs, so only
// the watcher can have inspected it.
func watchAwaitChange(t *testing.T, f *dirFixture, before, what string) credentialRow {
	t.Helper()
	deadline := time.Now().Add(coretest.Scale(10 * time.Second))
	for {
		row := scanRowOf(t, f, scanTenantA, "c1")
		if row.ContentDigest != before {
			return row
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s did not lead to an inspection", what)
		}
		f.tm.manual.Advance(watchDebounce)
		time.Sleep(watchPoll)
	}
}

// watchSnapshotHas fails the case unless the snapshot of row holds name.
func watchSnapshotHas(t *testing.T, row credentialRow, name string) {
	t.Helper()
	files := inspectFilesOf(t, row)
	if !slices.ContainsFunc(files, func(f snapshotFile) bool { return f.Path == name }) {
		t.Errorf("the snapshot holds %+v, want %s among them", files, name)
	}
}

// watchPause is a watchBeforeAdd hook that holds the watcher, the first time a
// directory named dir appears, until the case releases it.
type watchPause struct {
	dir      string
	once     sync.Once
	reached  chan struct{}
	released chan struct{}
}

func newWatchPause(dir string) *watchPause {
	return &watchPause{dir: dir, reached: make(chan struct{}), released: make(chan struct{})}
}

func (p *watchPause) hook(path string) {
	if path != p.dir {
		return
	}
	p.once.Do(func() {
		close(p.reached)
		select {
		case <-p.released:
		case <-time.After(coretest.Scale(10 * time.Second)):
		}
	})
}

// await waits until the watcher is held.
func (p *watchPause) await(t *testing.T) {
	t.Helper()
	select {
	case <-p.reached:
	case <-time.After(coretest.Scale(10 * time.Second)):
		t.Fatalf("the watcher never saw %s appear", p.dir)
	}
}

// TestWatchTriggersInspectOnWrite checks that a new file, a file replaced by
// a rename, and a change of a file's permission bits alone each lead to an
// inspection without a scan round.
func TestWatchTriggersInspectOnWrite(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f, path := newWatchFixture(t, e, nil, nil)
		before := scanRowOf(t, f, scanTenantA, "c1").ContentDigest

		dirWriteHostFile(t, filepath.Join(path, "auth.json"), "first")
		row := watchAwaitChange(t, f, before, "writing a new file")
		watchSnapshotHas(t, row, "auth.json")

		staged := filepath.Join(path, ".auth.json.tmp")
		dirWriteHostFile(t, staged, "second")
		if err := os.Rename(staged, filepath.Join(path, "auth.json")); err != nil {
			t.Fatal(err)
		}
		watchAwaitChange(t, f, row.ContentDigest, "replacing a file by a rename")
		watchSettle(t, f)
		row = scanRowOf(t, f, scanTenantA, "c1")

		if err := os.Chmod(filepath.Join(path, "auth.json"), 0o640); err != nil {
			t.Fatal(err)
		}
		watchAwaitChange(t, f, row.ContentDigest, "changing the permission bits")
	})
}

// TestWatchCoversNewSubdirectory checks that a subdirectory made after the
// watch began is watched, so a file written into it later leads to an
// inspection.
func TestWatchCoversNewSubdirectory(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f, path := newWatchFixture(t, e, nil, nil)
		before := scanRowOf(t, f, scanTenantA, "c1").ContentDigest
		sub := filepath.Join(path, "sub")
		if err := os.Mkdir(sub, 0o700); err != nil {
			t.Fatal(err)
		}
		dirWriteHostFile(t, filepath.Join(sub, "one"), "1")
		watchAwaitChange(t, f, before, "writing into a new subdirectory")
		watchSettle(t, f)
		row := scanRowOf(t, f, scanTenantA, "c1")
		if !slices.Contains(watchRunning(t, f).watched(), sub) {
			t.Fatalf("the watched directories are %q, want %s among them", watchRunning(t, f).watched(), sub)
		}

		dirWriteHostFile(t, filepath.Join(sub, "two"), "2")
		row = watchAwaitChange(t, f, row.ContentDigest, "writing again into the subdirectory")
		watchSnapshotHas(t, row, "sub/two")
	})
}

// TestWatchRescanFindsFilesWrittenBeforeAdd checks that a file written into a
// new subdirectory before the subdirectory is watched is found by the
// inspection that follows.
func TestWatchRescanFindsFilesWrittenBeforeAdd(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		var pause *watchPause
		f, path := newWatchFixture(t, e, nil, func(k *dirKeeper) {
			pause = newWatchPause(filepath.Join(watchC1Dir(k), "sub"))
			k.watchBeforeAdd = pause.hook
		})
		before := scanRowOf(t, f, scanTenantA, "c1").ContentDigest
		sub := filepath.Join(path, "sub")
		if err := os.Mkdir(sub, 0o700); err != nil {
			t.Fatal(err)
		}
		pause.await(t)
		dirWriteHostFile(t, filepath.Join(sub, "early"), "written before the watch")
		close(pause.released)

		row := watchAwaitChange(t, f, before, "a file written before the watch was added")
		watchSnapshotHas(t, row, "sub/early")
	})
}

// TestWatchCoversNestedSubdirectories checks that directories made below a new
// subdirectory before it is watched are watched too, and that what was written
// into them is found.
func TestWatchCoversNestedSubdirectories(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		var pause *watchPause
		f, path := newWatchFixture(t, e, nil, func(k *dirKeeper) {
			pause = newWatchPause(filepath.Join(watchC1Dir(k), "a"))
			k.watchBeforeAdd = pause.hook
		})
		before := scanRowOf(t, f, scanTenantA, "c1").ContentDigest
		nested := filepath.Join(path, "a", "b")
		if err := os.Mkdir(filepath.Join(path, "a"), 0o700); err != nil {
			t.Fatal(err)
		}
		pause.await(t)
		dirWriteHostFile(t, filepath.Join(nested, "f1"), "1")
		close(pause.released)

		row := watchAwaitChange(t, f, before, "a file in a nested directory")
		watchSnapshotHas(t, row, "a/b/f1")
		watchSettle(t, f)
		row = scanRowOf(t, f, scanTenantA, "c1")
		if watched := watchRunning(t, f).watched(); !slices.Contains(watched, nested) {
			t.Fatalf("the watched directories are %q, want %s among them", watched, nested)
		}

		dirWriteHostFile(t, filepath.Join(nested, "f2"), "2")
		row = watchAwaitChange(t, f, row.ContentDigest, "writing again into the nested directory")
		watchSnapshotHas(t, row, "a/b/f2")
	})
}

// watchC1Dir returns the directory of c1 in scanTenantA under the store's root.
func watchC1Dir(k *dirKeeper) string { return k.hostPath(scanTenantA, "c1") }

// TestWatchCoversRebuiltDirectory checks that a directory that ensure rebuilt
// after it was deleted is watched at once, with its subdirectories, so a write
// into it leads to an inspection without a scan round.
func TestWatchCoversRebuiltDirectory(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f, path := newWatchFixture(t, e, map[string]string{"auth.json": "a", "sub/state": "s"}, nil)
		if err := os.RemoveAll(path); err != nil {
			t.Fatal(err)
		}
		if _, err := f.store.ensure(t.Context(), scanTenantA, "c1"); err != nil {
			t.Fatalf("ensure: %v", err)
		}
		watchSettle(t, f)
		row := scanRowOf(t, f, scanTenantA, "c1")

		dirWriteHostFile(t, filepath.Join(path, "new"), "n")
		row = watchAwaitChange(t, f, row.ContentDigest, "writing into the rebuilt directory")
		watchSnapshotHas(t, row, "new")
		watchSettle(t, f)
		row = scanRowOf(t, f, scanTenantA, "c1")

		dirWriteHostFile(t, filepath.Join(path, "sub", "more"), "m")
		row = watchAwaitChange(t, f, row.ContentDigest, "writing into a subdirectory of the rebuilt directory")
		watchSnapshotHas(t, row, "sub/more")
	})
}

// TestWatchDropsRemovedDirectory checks that the next scan round drops the
// watch of a subdirectory that was deleted and of a credential that no longer
// exists, without waiting for an event.
func TestWatchDropsRemovedDirectory(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f, path := newWatchFixture(t, e, map[string]string{"sub/state": "s"}, nil)
		other := scanAdd(t, f, scanTenantA, "c2", dirKindName, map[string]string{"auth.json": "o"})
		scanRun(t, f)
		sub := filepath.Join(path, "sub")
		if got, want := watchRunning(t, f).watched(), []string{path, sub, other}; !slices.Equal(got, want) {
			t.Fatalf("the watched directories are %q, want %q", got, want)
		}

		if err := os.RemoveAll(sub); err != nil {
			t.Fatal(err)
		}
		if err := f.tm.database.session(t).Where("tenant_id = ? AND id = ?", scanTenantA, "c2").Delete(&credentialRow{}).Error; err != nil {
			t.Fatal(err)
		}
		if err := os.RemoveAll(other); err != nil {
			t.Fatal(err)
		}
		scanRun(t, f)

		if got, want := watchRunning(t, f).watched(), []string{path}; !slices.Equal(got, want) {
			t.Errorf("after the round the watched directories are %q, want %q", got, want)
		}
	})
}

// TestWatchStopsWithContext checks that the watcher stops once the context
// the scan round started it with is done, and that after Close a round starts
// none.
func TestWatchStopsWithContext(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newScanFixture(t, e)
		scanAdd(t, f, scanTenantA, "c1", dirKindName, nil)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		if err := f.tm.m.scanRound(ctx); err != nil {
			t.Fatalf("scanRound: %v", err)
		}
		done := f.store.watchDone()
		if done == nil || f.store.watchRunning() == nil {
			t.Fatal("the round did not start the watcher")
		}

		cancel()
		select {
		case <-done:
		case <-time.After(coretest.Scale(10 * time.Second)):
			t.Fatal("the watcher did not stop once its context was done")
		}

		if err := f.store.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
		scanRun(t, f)
		if f.store.watchRunning() != nil {
			t.Error("a round after Close started the watcher")
		}
	})
}

// TestWatchFallsBackToScanning checks that when no watch can be added the
// failure is logged once and a scan round still finds the change.
func TestWatchFallsBackToScanning(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f, path := newWatchFixture(t, e, nil, func(k *dirKeeper) {
			k.watchAdd = func(string) error { return errors.New("no space left on device") }
		})
		before := scanRowOf(t, f, scanTenantA, "c1").ContentDigest
		if watched := watchRunning(t, f).watched(); len(watched) != 0 {
			t.Fatalf("the watched directories are %q, want none", watched)
		}

		dirWriteHostFile(t, filepath.Join(path, "auth.json"), "a")
		scanRun(t, f)

		row := scanRowOf(t, f, scanTenantA, "c1")
		if row.ContentDigest == before {
			t.Error("the scan round did not find the change")
		}
		watchSnapshotHas(t, row, "auth.json")
		if warns := inspectWarnings(f, "cause="+watchCauseAddFailed); len(warns) != 1 {
			t.Errorf("the failure to watch was logged as %q, want one warning", f.logs.atLevel("WARN"))
		}
	})
}
