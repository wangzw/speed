package manager

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/credential/internal/nofollow"
	"github.com/vislake/speed/pkg/tenant"
)

// dirRebuildPrefix starts the name of the temporary directory a rebuild writes
// inside the tenant's directory. dirSegmentValid refuses identifiers that
// start with a dot, so no credential directory is named like it.
const dirRebuildPrefix = ".rebuild-"

// The causes of the log line written when clear goes on without the kind's
// lock.
const (
	dirCauseLockTimeout = "lock-timeout"
	dirCauseLockFailed  = "lock-failed"
	dirCauseDatabase    = "database"
	dirCauseUnreadable  = "directory-unreadable"
)

// errDirRootUnmounted is what every dirKeeper method answers while the
// directory root is not configured or not mounted.
var errDirRootUnmounted = fmt.Errorf("%w: the directory root is not mounted", credential.ErrUnsupported)

// dirKeeper is the dirStore over directory-root: the directory of a
// credential is <directory-root>/<tenant>/<id>. It is safe for concurrent use.
type dirKeeper struct {
	m    *manager
	root *rootGuard

	// rebuilt holds the function told about a credential directory that
	// create made or ensure rebuilt; nil tells no one.
	rebuilt atomic.Pointer[func(tenant, id string)]
	// beforeRename, when set, runs once a rebuilt directory is complete and
	// just before it is renamed into place. Only tests set it.
	beforeRename func(tenant, id string)
	// unreadable holds the credentials whose directory the last inspection
	// could not read.
	unreadable inspectUnreadable
	// gate lets one inspection of a credential run at a time.
	gate inspectGate

	watchMu     sync.Mutex
	watch       *dirWatch
	watchClosed bool
	// watchAdd, when set, replaces the fsnotify watcher's Add. Only tests set
	// it, before the first scan round.
	watchAdd func(path string) error
	// watchBeforeAdd, when set, runs when the watcher sees a directory appear,
	// before it watches the directory. Only tests set it, before the first
	// scan round.
	watchBeforeAdd func(path string)
}

var _ dirStore = (*dirKeeper)(nil)

func newDirStore(m *manager) dirStore { return &dirKeeper{m: m, root: newRootGuard(m)} }

// setRebuilt makes fn the function told, with the tenant and the credential
// ID, each time create makes a credential directory or ensure rebuilds one,
// including when ensure finds that another replica rebuilt it first. fn runs
// on the caller's goroutine and must not judge the credential there. A nil fn
// tells no one.
func (k *dirKeeper) setRebuilt(fn func(tenant, id string)) {
	if fn == nil {
		k.rebuilt.Store(nil)
		return
	}
	k.rebuilt.Store(&fn)
}

func (k *dirKeeper) notifyRebuilt(tenantID, id string) {
	if fn := k.rebuilt.Load(); fn != nil {
		(*fn)(tenantID, id)
	}
}

// dirSegmentValid reports whether s can be one level of a credential
// directory's path: not empty, no separator or NUL, and not starting with a
// dot, which also refuses "." and "..".
func dirSegmentValid(s string) bool {
	return s != "" && !strings.HasPrefix(s, ".") && !strings.ContainsAny(s, "/\\\x00")
}

// dirRelative returns err with the path of a *fs.PathError replaced by rel, so
// that the error carries no location on the host.
func dirRelative(err error, rel string) error {
	if pe, ok := errors.AsType[*fs.PathError](err); ok {
		return &fs.PathError{Op: pe.Op, Path: rel, Err: pe.Err}
	}
	return err
}

// locate checks the identifiers and that the root is mounted, and returns the
// credential directory's path relative to directory-root.
func (k *dirKeeper) locate(ctx context.Context, tenantID, id string) (string, error) {
	if !dirSegmentValid(tenantID) || !dirSegmentValid(id) {
		return "", fmt.Errorf("credential.manager: tenant %q and credential %q do not name a credential directory", tenantID, id)
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if !k.root.ensure(ctx) {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		return "", errDirRootUnmounted
	}
	return tenantID + "/" + id, nil
}

func (k *dirKeeper) hostPath(tenantID, id string) string {
	return filepath.Join(k.m.cfg.directoryRoot, tenantID, id)
}

func (k *dirKeeper) openBase() (*nofollow.Root, error) {
	base, err := nofollow.Open(k.m.cfg.directoryRoot)
	if err != nil {
		return nil, dirError(dirRelative(err, "."))
	}
	return base, nil
}

// checkDir answers nil when rel is a real directory and an error when it is
// anything else, a symbolic link included.
func checkDir(base *nofollow.Root, rel string) error {
	info, err := base.Lstat(rel)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("credential.manager: %s is a %v, not a directory", rel, info.Mode().Type())
	}
	return nil
}

// row reads the named columns of the credential row, reporting false when
// there is none.
func (k *dirKeeper) row(ctx context.Context, tenantID, id string, columns ...string) (credentialRow, bool, error) {
	var rows []credentialRow
	err := k.m.db.WithContext(tenant.CrossTenant(ctx)).
		Select(columns).
		Where("tenant_id = ? AND id = ?", tenantID, id).
		Limit(1).
		Find(&rows).Error
	if err != nil || len(rows) == 0 {
		return credentialRow{}, false, err
	}
	return rows[0], true, nil
}

func (k *dirKeeper) create(ctx context.Context, tenantID, id string) error {
	rel, err := k.locate(ctx, tenantID, id)
	if err != nil {
		return err
	}
	base, err := k.openBase()
	if err != nil {
		return err
	}
	defer func() { _ = base.Close() }()
	if err = base.MkdirAll(tenantID, dirPerm); err != nil {
		return fmt.Errorf("credential.manager: creating a credential directory: %w", err)
	}
	err = base.Mkdir(rel, dirPerm)
	switch {
	case err == nil:
		k.notifyRebuilt(tenantID, id)
		return nil
	case errors.Is(err, fs.ErrExist):
		return checkDir(base, rel)
	default:
		return fmt.Errorf("credential.manager: creating a credential directory: %w", err)
	}
}

func (k *dirKeeper) ensure(ctx context.Context, tenantID, id string) (string, error) {
	rel, err := k.locate(ctx, tenantID, id)
	if err != nil {
		return "", err
	}
	base, err := k.openBase()
	if err != nil {
		return "", err
	}
	defer func() { _ = base.Close() }()
	info, err := base.Lstat(rel)
	switch {
	case err == nil && info.IsDir():
		return k.hostPath(tenantID, id), nil
	case err == nil:
		return "", fmt.Errorf("credential.manager: %s is a %v, not a directory", rel, info.Mode().Type())
	case !errors.Is(err, fs.ErrNotExist):
		return "", err
	}

	row, found, err := k.row(ctx, tenantID, id, "id", "snapshot", "deleting")
	if err != nil {
		return "", fmt.Errorf("credential.manager: reading the snapshot of %s: %w", id, err)
	}
	if err = ensureWanted(id, row, found); err != nil {
		return "", err
	}
	files, err := decodeSnapshot(id, row.Snapshot)
	if err != nil {
		return "", err
	}
	renamed, err := k.rebuild(base, tenantID, id, files)
	if err != nil {
		return "", err
	}
	if renamed {
		if err = k.ensureKept(ctx, tenantID, id); err != nil {
			return "", err
		}
	}
	k.notifyRebuilt(tenantID, id)
	return k.hostPath(tenantID, id), nil
}

// ensureWanted answers an error wrapping credential.ErrUnavailable when the
// credential row is gone or the credential is being deleted, so that its
// directory is not rebuilt.
func ensureWanted(id string, row credentialRow, found bool) error {
	switch {
	case !found:
		return fmt.Errorf("%w: credential %s has been deleted", credential.ErrUnavailable, id)
	case row.Deleting:
		return fmt.Errorf("%w: credential %s is being deleted", credential.ErrUnavailable, id)
	}
	return nil
}

// ensureKept reads the credential row again once a rebuilt directory is in
// place. When the credential was deleted meanwhile or is being deleted, it
// removes that directory, which a later ensure can rebuild, and answers the
// error. When the row cannot be read it keeps the directory, which another
// caller may already hold, and answers the error. The read outlives the
// caller's context and is bounded by renew-timeout.
func (k *dirKeeper) ensureKept(ctx context.Context, tenantID, id string) error {
	readCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), k.m.tunables.renewTimeout(ctx))
	defer cancel()
	row, found, err := k.row(readCtx, tenantID, id, "id", "deleting")
	if err != nil {
		return fmt.Errorf("credential.manager: reading credential %s after rebuilding its directory: %w", id, err)
	}
	if err = ensureWanted(id, row, found); err == nil {
		return nil
	}
	tr, exists, openErr := k.openTenant(tenantID)
	if openErr != nil {
		return errors.Join(err, dirRelative(openErr, tenantID))
	}
	if !exists {
		return err
	}
	defer func() { _ = tr.Close() }()
	if rmErr := tr.RemoveAll(id); rmErr != nil {
		return errors.Join(err, dirRelative(rmErr, tenantID+"/"+id))
	}
	return err
}

// rebuild writes files into a temporary directory beside the credential
// directory and renames it into place, reporting whether it did. When the
// credential directory appears meanwhile, the temporary directory is dropped
// and the one in place is kept. No outcome leaves the temporary directory
// behind.
func (k *dirKeeper) rebuild(base *nofollow.Root, tenantID, id string, files []snapshotFile) (renamed bool, err error) {
	rel := tenantID + "/" + id
	if err = base.MkdirAll(tenantID, dirPerm); err != nil {
		return false, fmt.Errorf("credential.manager: rebuilding a credential directory: %w", err)
	}
	tmpName := dirRebuildPrefix + rand.Text()
	tmp := tenantID + "/" + tmpName
	if err = base.Mkdir(tmp, dirPerm); err != nil {
		return false, fmt.Errorf("credential.manager: rebuilding a credential directory: %w", err)
	}
	tmpHost := filepath.Join(k.m.cfg.directoryRoot, tenantID, tmpName)
	defer func() {
		if !renamed {
			if rmErr := os.RemoveAll(tmpHost); rmErr != nil {
				err = errors.Join(err, dirRelative(rmErr, tmp))
			}
		}
	}()

	for _, f := range files {
		if !fs.ValidPath(f.Path) || f.Path == "." {
			return false, fmt.Errorf("credential.manager: the snapshot of %s holds the invalid path %q", id, f.Path)
		}
		if dir := path.Dir(f.Path); dir != "." {
			if err = base.MkdirAll(tmp+"/"+dir, dirPerm); err != nil {
				return false, fmt.Errorf("credential.manager: rebuilding a credential directory: %w", err)
			}
		}
		if err = base.WriteFile(tmp+"/"+f.Path, fs.FileMode(f.Mode).Perm(), f.Content); err != nil {
			return false, fmt.Errorf("credential.manager: rebuilding a credential directory: %w", err)
		}
	}

	switch _, err = base.Lstat(rel); {
	case err == nil:
		return false, checkDir(base, rel)
	case !errors.Is(err, fs.ErrNotExist):
		return false, err
	}
	if k.beforeRename != nil {
		k.beforeRename(tenantID, id)
	}
	err = os.Rename(tmpHost, k.hostPath(tenantID, id))
	if err == nil {
		return true, nil
	}
	if le, ok := errors.AsType[*os.LinkError](err); ok {
		err = le.Err
	}
	// A rename onto a directory that is not empty fails with EEXIST or
	// ENOTEMPTY, and both match fs.ErrExist.
	if errors.Is(err, fs.ErrExist) {
		return false, checkDir(base, rel)
	}
	return false, fmt.Errorf("credential.manager: renaming the rebuilt directory into %s: %w", rel, err)
}

func (k *dirKeeper) clear(ctx context.Context, tenantID, id string) error {
	if _, err := k.locate(ctx, tenantID, id); err != nil {
		return err
	}
	return k.empty(ctx, tenantID, id)
}

func (k *dirKeeper) remove(ctx context.Context, tenantID, id string) error {
	if _, err := k.locate(ctx, tenantID, id); err != nil {
		return err
	}
	if err := k.empty(ctx, tenantID, id); err != nil {
		return err
	}
	tr, found, err := k.openTenant(tenantID)
	if err != nil || !found {
		return err
	}
	defer func() { _ = tr.Close() }()
	if err = tr.RemoveAll(id); err != nil {
		return fmt.Errorf("credential.manager: removing a credential directory: %w", dirRelative(err, tenantID+"/"+id))
	}
	return nil
}

func (k *dirKeeper) refresh(ctx context.Context, row credentialRow, mode renewMode) error {
	return k.refreshDirectory(ctx, row, mode)
}

func (k *dirKeeper) rootMounted(ctx context.Context) bool { return k.root.ensure(ctx) }

// openTenant opens the tenant's directory, reporting false when it does not
// exist. The returned root resolves nothing outside that directory.
func (k *dirKeeper) openTenant(tenantID string) (*os.Root, bool, error) {
	base, err := os.OpenRoot(k.m.cfg.directoryRoot)
	if err != nil {
		return nil, false, dirRelative(err, ".")
	}
	defer func() { _ = base.Close() }()
	tr, err := base.OpenRoot(tenantID)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, false, nil
	case err != nil:
		return nil, false, err
	}
	return tr, true, nil
}

// empty deletes every entry of the credential directory and keeps the
// directory with permissions 0700. A directory that does not exist is
// already empty.
func (k *dirKeeper) empty(ctx context.Context, tenantID, id string) error {
	rel := tenantID + "/" + id
	tr, found, err := k.openTenant(tenantID)
	if err != nil || !found {
		return err
	}
	defer func() { _ = tr.Close() }()
	info, err := tr.Lstat(id)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return dirRelative(err, rel)
	case !info.IsDir():
		return fmt.Errorf("credential.manager: %s is a %v, not a directory", rel, info.Mode().Type())
	}
	// Without the owner's permissions the directory can neither be opened for
	// the kind's lock nor emptied; permissions a tool widened are narrowed.
	if info.Mode().Perm() != dirPerm {
		if err = tr.Chmod(id, dirPerm); err != nil {
			return fmt.Errorf("credential.manager: clearing a credential directory: %w", dirRelative(err, rel))
		}
	}

	release := k.lockKind(ctx, tenantID, id)
	defer release()

	cr, err := tr.OpenRoot(id)
	if err != nil {
		return fmt.Errorf("credential.manager: clearing a credential directory: %w", dirRelative(err, rel))
	}
	defer func() { _ = cr.Close() }()
	entries, err := dirReadNames(cr, ".")
	if err != nil {
		return fmt.Errorf("credential.manager: clearing a credential directory: %w", dirRelative(err, rel))
	}
	var failed []error
	for _, name := range entries {
		err = cr.RemoveAll(name)
		if errors.Is(err, fs.ErrPermission) {
			dirRestoreAccess(cr, name)
			err = cr.RemoveAll(name)
		}
		if err != nil {
			failed = append(failed, err)
		}
	}
	if len(failed) > 0 {
		return fmt.Errorf("credential.manager: clearing %s: %w", rel, errors.Join(failed...))
	}
	return nil
}

// lockKind takes the tool's lock of a credential whose kind is a DirKind,
// waiting at most renew-timeout, and returns the function that releases it.
// Without a row, with a kind that is not registered or generic, or when the
// lock is not taken, it holds nothing and the returned function does nothing.
func (k *dirKeeper) lockKind(ctx context.Context, tenantID, id string) func() {
	nothing := func() {}
	row, found, err := k.row(ctx, tenantID, id, "id", "kind")
	if err != nil {
		k.warnUnlocked(ctx, id, dirCauseDatabase)
		return nothing
	}
	if !found {
		return nothing
	}
	kind, known := k.m.kinds.lookup(row.Kind)
	if !known || kind.Dir == nil {
		return nothing
	}
	handle, closeDir, err := openDir(k.hostPath(tenantID, id))
	if err != nil {
		k.warnUnlocked(ctx, id, dirCauseUnreadable)
		return nothing
	}
	lockCtx, cancel := context.WithTimeout(ctx, k.m.tunables.renewTimeout(ctx))
	unlock, err := kind.Dir.Lock(lockCtx, handle)
	if err != nil {
		cancel()
		_ = closeDir()
		cause := dirCauseLockFailed
		if errors.Is(err, context.DeadlineExceeded) {
			cause = dirCauseLockTimeout
		}
		k.warnUnlocked(ctx, id, cause)
		return nothing
	}
	return func() {
		unlock()
		cancel()
		_ = closeDir()
	}
}

func (k *dirKeeper) warnUnlocked(ctx context.Context, id, cause string) {
	k.m.logger.Log(ctx, stopLevel(ctx, slog.LevelWarn),
		"credential.manager: clearing a credential directory without the kind's lock",
		slog.String("credential_id", id), slog.String("cause", cause))
}

// dirReadNames returns the names of the entries of the directory name below r.
func dirReadNames(r *os.Root, name string) ([]string, error) {
	f, err := r.Open(name)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return f.Readdirnames(-1)
}

// dirRestoreAccess gives permissions 0700 to every directory at or below name
// that lacks one of the owner's permissions, so that RemoveAll can enter and
// empty it. Symbolic links are not followed out of r. A failure is left for
// the next RemoveAll to report.
func dirRestoreAccess(r *os.Root, name string) {
	pending := []string{name}
	for len(pending) > 0 {
		rel := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		info, err := r.Lstat(rel)
		if err != nil || !info.IsDir() {
			continue
		}
		if info.Mode().Perm()&dirPerm != dirPerm {
			if r.Chmod(rel, dirPerm) != nil {
				continue
			}
		}
		f, err := r.Open(rel)
		if err != nil {
			continue
		}
		entries, _ := f.ReadDir(-1)
		_ = f.Close()
		for _, e := range entries {
			if e.IsDir() {
				pending = append(pending, filepath.Join(rel, e.Name()))
			}
		}
	}
}
