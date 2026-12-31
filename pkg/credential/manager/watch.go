package manager

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"

	"github.com/vislake/speed/pkg/clock"
)

// watchDebounce is how long the watcher gathers the events of a credential
// before it inspects the credential once for all of them.
const watchDebounce = 200 * time.Millisecond

// The causes of the Warn the watcher writes when it falls back to the scan.
// Each is written once in the life of a watcher.
const (
	watchCauseUnavailable = "watcher-unavailable"
	watchCauseAddFailed   = "watch-add-failed"
	watchCauseOverflow    = "event-overflow"
	watchCauseFailed      = "watcher-error"
)

var _ io.Closer = (*dirKeeper)(nil)

// dirWatch watches the credential directories and the directories below them,
// one watch each and none recursive. From the first event queued it gathers
// events for watchDebounce, then inspects each credential they belong to once.
// It only makes a change seen sooner: the scan finds every change anyway.
type dirWatch struct {
	k      *dirKeeper
	fs     *fsnotify.Watcher // nil when no watcher could be made
	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}

	mu sync.Mutex
	// paths maps each watched directory to the "tenant/id" of its credential.
	paths map[string]string
	// pending holds the credentials whose events wait for the debounce.
	pending map[string]bool
	timer   clock.Timer
	// inspecting counts the inspections under way.
	inspecting int
	warned     map[string]bool
	stopped    bool
	working    sync.WaitGroup
}

// watchStart starts the watcher with ctx unless one runs or Close was called.
// The watcher stops when ctx is done or Close is called; a later call after
// it stopped through ctx starts a new one.
func (k *dirKeeper) watchStart(ctx context.Context) {
	k.watchMu.Lock()
	defer k.watchMu.Unlock()
	if k.watchClosed {
		return
	}
	if w := k.watch; w != nil {
		select {
		case <-w.done:
		default:
			return
		}
	}
	wctx, cancel := context.WithCancel(ctx)
	w := &dirWatch{
		k: k, ctx: wctx, cancel: cancel, done: make(chan struct{}),
		paths: map[string]string{}, pending: map[string]bool{}, warned: map[string]bool{},
	}
	fsw, err := fsnotify.NewWatcher()
	if err != nil {
		w.warnOnce(watchCauseUnavailable)
	} else {
		w.fs = fsw
		k.setRebuilt(w.rebuilt)
	}
	k.watch = w
	go w.run()
}

// Close stops the watcher and waits until it has stopped. A scan round after
// Close does not start one again.
func (k *dirKeeper) Close() error {
	k.watchMu.Lock()
	k.watchClosed = true
	w := k.watch
	k.watchMu.Unlock()
	if w != nil {
		w.cancel()
		<-w.done
	}
	return nil
}

// watchDone returns a channel closed once the current watcher has stopped,
// nil when none was started.
func (k *dirKeeper) watchDone() <-chan struct{} {
	k.watchMu.Lock()
	defer k.watchMu.Unlock()
	if k.watch == nil {
		return nil
	}
	return k.watch.done
}

// watchRunning returns the watcher when it runs with an fsnotify watcher.
func (k *dirKeeper) watchRunning() *dirWatch {
	k.watchMu.Lock()
	w := k.watch
	k.watchMu.Unlock()
	if w == nil || w.fs == nil {
		return nil
	}
	select {
	case <-w.done:
		return nil
	default:
		return w
	}
}

// watchSync watches the credential directory of id and every directory below
// it, and drops the watches of the directories no longer there.
func (k *dirKeeper) watchSync(tenantID, id string) {
	if w := k.watchRunning(); w != nil {
		w.sync(tenantID+"/"+id, k.hostPath(tenantID, id))
	}
}

// watchPrune drops the watches of every credential listed does not name.
func (k *dirKeeper) watchPrune(listed map[string]bool) {
	if w := k.watchRunning(); w != nil {
		w.prune(func(key string) bool { return !listed[key] }, nil)
	}
}

// watchKey returns the tenant and credential a path below directory-root
// belongs to: its first two levels, both valid identifiers. The marker file,
// a rebuild's temporary directory and the tenant directories belong to none.
func (k *dirKeeper) watchKey(name string) (string, bool) {
	rel, err := filepath.Rel(k.m.cfg.directoryRoot, name)
	if err != nil {
		return "", false
	}
	parts := strings.SplitN(filepath.ToSlash(rel), "/", 3)
	if len(parts) < 2 || !dirSegmentValid(parts[0]) || !dirSegmentValid(parts[1]) {
		return "", false
	}
	return parts[0] + "/" + parts[1], true
}

func (w *dirWatch) run() {
	defer close(w.done)
	defer w.shutdown()
	if w.fs == nil {
		<-w.ctx.Done()
		return
	}
	for {
		select {
		case <-w.ctx.Done():
			return
		case ev, ok := <-w.fs.Events:
			if !ok {
				return
			}
			w.event(ev)
		case err, ok := <-w.fs.Errors:
			if !ok {
				return
			}
			w.failure(err)
		}
	}
}

// shutdown stops the debounce, closes the fsnotify watcher and waits for the
// inspections under way.
func (w *dirWatch) shutdown() {
	if w.fs != nil {
		w.k.setRebuilt(nil)
	}
	w.mu.Lock()
	w.stopped = true
	if w.timer != nil {
		w.timer.Stop()
		w.timer = nil
	}
	w.pending = map[string]bool{}
	w.mu.Unlock()
	if w.fs != nil {
		_ = w.fs.Close()
	}
	w.working.Wait()
}

// event queues the credential an event belongs to, whatever the operation.
// A directory that appears is watched, together with every directory already
// below it, before the credential is queued.
func (w *dirWatch) event(ev fsnotify.Event) {
	key, ok := w.k.watchKey(ev.Name)
	if !ok {
		return
	}
	if ev.Has(fsnotify.Create) && w.isDir(key, ev.Name) {
		if hook := w.k.watchBeforeAdd; hook != nil {
			hook(ev.Name)
		}
		w.addTree(key, ev.Name, nil)
	}
	w.enqueue(key)
}

// isDir reports whether name, a path below the credential directory of key,
// is a directory, without following a symbolic link.
func (w *dirWatch) isDir(key, name string) bool {
	root, rel, ok := w.openBelow(key, name)
	if !ok {
		return false
	}
	defer func() { _ = root.Close() }()
	info, err := root.Lstat(rel)
	return err == nil && info.IsDir()
}

// openBelow opens the credential directory of key as a root that resolves
// nothing outside it, and returns the path of name relative to it.
func (w *dirWatch) openBelow(key, name string) (*os.Root, string, bool) {
	tenantID, id, _ := strings.Cut(key, "/")
	rel, err := filepath.Rel(w.k.hostPath(tenantID, id), name)
	if err != nil || !filepath.IsLocal(rel) {
		return nil, "", false
	}
	tr, found, err := w.k.openTenant(tenantID)
	if err != nil || !found {
		return nil, "", false
	}
	defer func() { _ = tr.Close() }()
	root, err := tr.OpenRoot(id)
	if err != nil {
		return nil, "", false
	}
	return root, rel, true
}

// failure handles an error of the fsnotify watcher. After an overflow every
// watched credential is queued, since its events may have been lost.
func (w *dirWatch) failure(err error) {
	if !errors.Is(err, fsnotify.ErrEventOverflow) {
		w.warnOnce(watchCauseFailed)
		return
	}
	w.warnOnce(watchCauseOverflow)
	w.mu.Lock()
	keys := make(map[string]bool, len(w.paths))
	for _, key := range w.paths {
		keys[key] = true
	}
	w.mu.Unlock()
	for key := range keys {
		w.enqueue(key)
	}
}

// rebuilt watches a credential directory that create made or ensure rebuilt,
// with every directory below it, and queues the credential. It runs on the
// caller's goroutine and does not inspect there.
func (w *dirWatch) rebuilt(tenantID, id string) {
	key := tenantID + "/" + id
	w.addTree(key, w.k.hostPath(tenantID, id), nil)
	w.enqueue(key)
}

// sync watches dir and every directory below it for key, and drops the
// watches of key's directories that are no longer there.
func (w *dirWatch) sync(key, dir string) {
	present := map[string]bool{}
	if info, err := os.Lstat(dir); err == nil && info.IsDir() {
		w.addTree(key, dir, present)
	}
	w.prune(func(k string) bool { return k == key }, present)
}

// addTree watches dir, the credential directory of key or a directory below
// it, and, going down, every directory below dir. A directory is watched
// before it is read, so a file written into it later has an event and one
// written earlier is read by the inspection that follows. The directories are
// listed through a root on the credential directory, so the walk reaches
// nothing outside it; a directory replaced by a symbolic link between being
// listed and being watched gets its watch on the link's target, and the walk
// does not go below it. present, when given, collects the directories met.
func (w *dirWatch) addTree(key, dir string, present map[string]bool) {
	root, start, ok := w.openBelow(key, dir)
	if !ok {
		return
	}
	defer func() { _ = root.Close() }()
	tenantID, id, _ := strings.Cut(key, "/")
	base := w.k.hostPath(tenantID, id)
	start = filepath.ToSlash(start)
	_ = fs.WalkDir(root.FS(), start, func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			if d != nil && d.IsDir() && name != start {
				return fs.SkipDir
			}
			return nil
		}
		if !d.IsDir() {
			return nil
		}
		path := filepath.Join(base, filepath.FromSlash(name))
		if present != nil {
			present[path] = true
		}
		w.add(key, path)
		return nil
	})
}

func (w *dirWatch) add(key, path string) {
	w.mu.Lock()
	stopped := w.stopped
	w.mu.Unlock()
	if stopped {
		return
	}
	add := w.fs.Add
	if hook := w.k.watchAdd; hook != nil {
		add = hook
	}
	if err := add(path); err != nil {
		w.warnOnce(watchCauseAddFailed)
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.stopped {
		w.paths[path] = key
	}
}

// prune drops the watches whose credential drop selects, except the paths
// keep holds; keep may be nil.
func (w *dirWatch) prune(drop func(key string) bool, keep map[string]bool) {
	w.mu.Lock()
	var gone []string
	for path, key := range w.paths {
		if !drop(key) || keep[path] {
			continue
		}
		gone = append(gone, path)
		delete(w.paths, path)
	}
	w.mu.Unlock()
	for _, path := range gone {
		// The kernel already dropped the watch of a directory that was
		// deleted, so the error is expected.
		_ = w.fs.Remove(path)
	}
}

// watched returns the watched directories in order.
func (w *dirWatch) watched() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	paths := make([]string, 0, len(w.paths))
	for path := range w.paths {
		paths = append(paths, path)
	}
	slices.Sort(paths)
	return paths
}

// enqueue queues key and arms the debounce when it is not armed.
func (w *dirWatch) enqueue(key string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.stopped {
		return
	}
	w.pending[key] = true
	if w.timer == nil {
		w.timer = w.k.m.clock.AfterFunc(watchDebounce, w.flush)
	}
}

// flush inspects every queued credential, each on its own goroutine.
func (w *dirWatch) flush() {
	w.mu.Lock()
	w.timer = nil
	batch := w.pending
	w.pending = map[string]bool{}
	if w.stopped {
		w.mu.Unlock()
		return
	}
	w.working.Add(len(batch))
	w.inspecting += len(batch)
	w.mu.Unlock()
	for key := range batch {
		go w.inspect(key)
	}
}

func (w *dirWatch) inspect(key string) {
	defer w.working.Done()
	defer func() {
		w.mu.Lock()
		w.inspecting--
		w.mu.Unlock()
	}()
	tenantID, id, _ := strings.Cut(key, "/")
	entered := w.k.scanEnter(w.ctx, tenantID)
	if entered == nil {
		return
	}
	if err := w.k.inspectSerial(entered, tenantID, id); err != nil && w.ctx.Err() == nil {
		w.k.m.logger.Warn("credential.manager: inspecting a directory credential failed",
			slog.String("credential_id", id), slog.String("cause", scanCauseInspect))
	}
}

// warnOnce logs that changes are left to the scan, once per cause.
func (w *dirWatch) warnOnce(cause string) {
	w.mu.Lock()
	first := !w.warned[cause]
	w.warned[cause] = true
	w.mu.Unlock()
	if first {
		w.k.m.logger.Warn("credential.manager: directory changes are left to the scan",
			slog.String("cause", cause))
	}
}
