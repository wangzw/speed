package sqlite

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

// ErrDatabaseInUse reports that another process holds the advisory lock on a
// database file. A refusal from LockDatabase wraps it with %w and names the
// resolved database file path; failures to resolve the path, create the lock
// file or acquire it for another reason leave it out.
var ErrDatabaseInUse = errors.New("db: SQLite database file is held by another process")

var errFileLocked = errors.New("db: SQLite lock file is held by another process")

// LockDatabase takes a non-blocking exclusive advisory lock on the file
// database dsn names and returns the function that releases this hold. The
// lock is taken on <resolved database file>.lock and is left in place, empty,
// on release. The lock file is created if absent with owner-only permissions
// on Unix; on Windows it inherits the directory's ACL.
//
// The resolved path is absolute and follows symbolic links as the kernel does:
// a relative name is joined to the physical working directory, the directory
// part of the name as written is resolved first, a relative link target is
// applied to that real directory, and the chain is walked to the final name,
// whether or not that final name exists yet. Too many hops is an error, and the
// final name's directory is resolved the same way. A second holder in the same
// process shares the lock by resolved path, so exclusion is between processes
// only: another program that does not take this lock, and another holder in
// this process, are not excluded. The advisory lock is unreliable on network
// file systems.
//
// LockDatabase returns a release that does nothing and a nil error when the
// locator names nothing that may be locked: an empty name, :memory:,
// mode=memory, the memdb VFS, mode=ro, immutable=1, or a locator the package
// cannot parse. Otherwise an error is returned: another process holding the
// lock yields an error wrapping ErrDatabaseInUse, and any other failure wraps
// its cause. release is idempotent, safe to call from several goroutines,
// returns the error of the closing step, and drops the file lock when the last
// holder releases.
func LockDatabase(dsn string) (release func() error, err error) {
	l, ok := readLocator(dsn)
	if !ok || !lockable(l) {
		return func() error { return nil }, nil
	}
	resolved, err := resolveDatabasePath(l.name)
	if err != nil {
		return nil, fmt.Errorf("db: SQLite cannot resolve database file %s: %w", l.name, err)
	}
	return holdDatabaseLock(resolved, resolved+".lock")
}

func lockable(l sqliteLocator) bool {
	return l.name != "" && l.name != ":memory:" && !l.memory && !l.readOnly && !l.immutable && l.vfs != memdbVFS
}

const maxSymlinkHops = 40

func resolveDatabasePath(name string) (string, error) {
	if filepath.VolumeName(name) == "" && !filepath.IsAbs(name) {
		wd, err := os.Getwd()
		if err != nil {
			return "", err
		}
		if len(name) > 0 && os.IsPathSeparator(name[0]) {
			name = filepath.VolumeName(wd) + name
		} else {
			realWd, err := filepath.EvalSymlinks(wd)
			if err != nil {
				return "", err
			}
			name = joinRawPath(realWd, name)
		}
	}
	current := name
	for hops := 0; ; hops++ {
		dir, base := splitDirBase(current)
		if base == "" || base == "." || base == ".." {
			return filepath.EvalSymlinks(current)
		}
		realDir, err := filepath.EvalSymlinks(dir)
		if err != nil {
			return "", err
		}
		candidate := joinRawPath(realDir, base)
		info, err := os.Lstat(candidate)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return candidate, nil
			}
			return "", err
		}
		if info.Mode()&os.ModeSymlink == 0 {
			return candidate, nil
		}
		if hops >= maxSymlinkHops {
			return "", fmt.Errorf("too many symbolic links resolving %s (more than %d)",
				candidate, maxSymlinkHops)
		}
		target, err := os.Readlink(candidate)
		if err != nil {
			return "", err
		}
		if filepath.IsAbs(target) {
			current = target
		} else {
			current = joinRawPath(realDir, target)
		}
	}
}

// splitDirBase splits name at its last path separator without cleaning it. A name with no
// separator has the current directory as its directory part.
func splitDirBase(name string) (dir, base string) {
	for i := len(name) - 1; i >= 0; i-- {
		if os.IsPathSeparator(name[i]) {
			return name[:i+1], name[i+1:]
		}
	}
	return ".", name
}

func joinRawPath(dir, name string) string {
	if dir == "" {
		return name
	}
	if os.IsPathSeparator(dir[len(dir)-1]) {
		return dir + name
	}
	return dir + string(os.PathSeparator) + name
}

type databaseLock struct {
	refs    int
	release func() error
}

var databaseLocks = struct {
	sync.Mutex
	byPath map[string]*databaseLock
}{byPath: make(map[string]*databaseLock)}

func holdDatabaseLock(resolved, lockPath string) (func() error, error) {
	databaseLocks.Lock()
	defer databaseLocks.Unlock()

	held, ok := databaseLocks.byPath[lockPath]
	if !ok {
		releaseFile, err := lockFile(lockPath)
		if err != nil {
			if errors.Is(err, errFileLocked) {
				return nil, fmt.Errorf("%w: the database file is %s", ErrDatabaseInUse, resolved)
			}
			return nil, fmt.Errorf("db: SQLite cannot lock database file %s: %w", resolved, err)
		}
		held = &databaseLock{release: releaseFile}
		databaseLocks.byPath[lockPath] = held
	}
	held.refs++
	return releaseDatabaseLock(lockPath, held), nil
}

func releaseDatabaseLock(lockPath string, held *databaseLock) func() error {
	var (
		once sync.Once
		err  error
	)
	return func() error {
		once.Do(func() {
			databaseLocks.Lock()
			defer databaseLocks.Unlock()
			held.refs--
			if held.refs == 0 {
				delete(databaseLocks.byPath, lockPath)
				err = held.release()
			}
		})
		return err
	}
}
