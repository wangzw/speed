package sqlite

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	moderncsqlite "modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

// Snapshot copies the SQLite database named by dsn into target as it stood at
// one moment: every committed transaction, including those only in the -wal
// file, and no uncommitted change. On a WAL-mode source writers are not
// blocked; on a rollback-journal source a writer's commit waits until the copy
// ends, for up to the writer's own busy timeout, and fails busy past it. dsn is
// a db.sqlite locator: only its file name and SQLite's default VFS are used,
// other parameters are ignored, and temporary, in-memory, memdb and
// non-default-VFS locators are refused. Snapshot does not check the integrity
// of the source database. It uses one read-only connection of its own and
// waits up to 5 seconds for a lock.
//
// The source is opened only for the call and is never read immutable. A
// zero-length source is an empty database: it is not opened, and the snapshot
// is an empty target, unless a non-empty regular -wal file sits beside it,
// which is ErrCorrupt with nothing written. A non-empty source shorter than
// the 100-byte SQLite header with no hot journal beside it is ErrCorrupt, is
// not opened and nothing is written. The source database file keeps its
// content and is never checkpointed; for a WAL-mode source SQLite may create
// or update the -wal and -shm files beside it. A hot journal is reported as
// ErrHotJournal and left untouched.
//
// target is a file path whose parent directory must exist; no directory is
// created. A target that is a directory, the source itself, one of the source's
// -wal, -journal or -shm files, or that has such a file beside it is refused
// before anything is written, wrapping no sentinel. The copy goes to a
// temporary file in target's directory named "." + base(target) + ".tmp-" + a
// random suffix with mode 0600; it is synced, renamed over target and the
// directory is synced (skipped on Windows). The snapshot's permission is 0600.
// On failure the temporary file is removed and an existing target keeps its
// content; a failure of the directory sync after the rename is returned with
// target already holding the new snapshot. Concurrent calls with different
// targets are independent; with the same target, the last rename wins.
//
// A failure wraps at most one of ErrCorrupt, ErrIO, ErrUnreadable and
// ErrHotJournal, with the underlying error in the chain; a refused locator, a
// busy timeout, a context end and target-side failures wrap none. Error text
// names the source or target file path and never echoes the rest of the
// locator. A context that ends returns an error satisfying
// errors.Is(err, ctx.Err()) and leaves no temporary file.
func Snapshot(ctx context.Context, dsn, target string) error {
	conn, sourcePath, err := openSource(ctx, dsn, false)
	if err != nil {
		if ctxErr := contextFailure(ctx, sourcePath); ctxErr != nil {
			return ctxErr
		}
		return err
	}
	if conn != nil {
		defer func() { _ = conn.Close() }()
	}

	if ctxErr := contextFailure(ctx, sourcePath); ctxErr != nil {
		return ctxErr
	}
	if err = checkSnapshotTarget(sourcePath, target); err != nil {
		return err
	}
	if err = checkTargetSideFiles(target); err != nil {
		return err
	}
	if ctxErr := contextFailure(ctx, sourcePath); ctxErr != nil {
		return ctxErr
	}

	temp, err := os.CreateTemp(filepath.Dir(target), snapshotTempPattern(target))
	if err != nil {
		return snapshotTargetError(target, "creating a temporary file", err)
	}
	tempPath := temp.Name()
	installed := false
	defer func() {
		if installed {
			return
		}
		_ = os.Remove(tempPath)
		_ = os.Remove(tempPath + "-journal")
		_ = os.Remove(tempPath + "-wal")
		_ = os.Remove(tempPath + "-shm")
	}()
	if err := temp.Close(); err != nil {
		return snapshotTargetError(target, "closing the temporary file", err)
	}

	if ctxErr := contextFailure(ctx, sourcePath); ctxErr != nil {
		return ctxErr
	}
	if conn != nil {
		if _, err := conn.ExecContext(ctx, "VACUUM INTO ?", tempPath); err != nil {
			if ctxErr := contextFailure(ctx, sourcePath); ctxErr != nil {
				return ctxErr
			}
			return snapshotCopyError(sourcePath, target, tempPath, err)
		}
	}
	if ctxErr := contextFailure(ctx, sourcePath); ctxErr != nil {
		return ctxErr
	}
	if err := syncSnapshotFile(tempPath); err != nil {
		return snapshotTargetError(target, "syncing the temporary file", err)
	}
	if ctxErr := contextFailure(ctx, sourcePath); ctxErr != nil {
		return ctxErr
	}
	if err := os.Rename(tempPath, target); err != nil {
		return snapshotTargetError(target, "renaming the temporary file", err)
	}
	installed = true
	if err := syncSnapshotDirectory(target); err != nil {
		return snapshotTargetError(target, "syncing the target directory", err)
	}
	return nil
}

func snapshotTempPattern(target string) string {
	return "." + filepath.Base(target) + ".tmp-*"
}

func checkSnapshotTarget(sourcePath, target string) error {
	if target == "" {
		return errors.New("db: SQLite snapshot needs a target file path")
	}
	sourceAbs, err := filepath.Abs(sourcePath)
	if err != nil {
		return fmt.Errorf("db: SQLite snapshot source %s: %w", sourcePath, err)
	}
	targetAbs, err := filepath.Abs(target)
	if err != nil {
		return snapshotTargetError(target, "resolving the target path", err)
	}
	for _, source := range []string{filepath.Clean(sourceAbs), canonicalSnapshotPath(sourcePath)} {
		for _, candidate := range []string{filepath.Clean(targetAbs), canonicalSnapshotPath(target)} {
			if candidate == source {
				return fmt.Errorf("db: SQLite snapshot target %s is the source database", target)
			}
			for _, suffix := range snapshotSideSuffixes {
				if candidate == source+suffix {
					return fmt.Errorf("db: SQLite snapshot target %s is a side file of the source database", target)
				}
			}
		}
	}
	targetInfo, err := os.Stat(target)
	switch {
	case err == nil:
		if targetInfo.IsDir() {
			return fmt.Errorf("db: SQLite snapshot target %s is a directory", target)
		}
		sourceInfo, statErr := os.Stat(sourcePath)
		if statErr != nil {
			return classify(sourcePath, statErr)
		}
		if os.SameFile(sourceInfo, targetInfo) {
			return fmt.Errorf("db: SQLite snapshot target %s is the source database", target)
		}
	case errors.Is(err, fs.ErrNotExist):
	default:
		return snapshotTargetError(target, "inspecting the target", err)
	}
	parent := filepath.Dir(target)
	parentInfo, err := os.Stat(parent)
	if err != nil {
		return snapshotTargetError(target, "inspecting the parent directory", err)
	}
	if !parentInfo.IsDir() {
		return fmt.Errorf("db: SQLite snapshot target %s: parent %s is not a directory", target, parent)
	}
	return nil
}

var snapshotSideSuffixes = [...]string{"-wal", "-journal", "-shm"}

func canonicalSnapshotPath(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		return filepath.Clean(path)
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return filepath.Clean(resolved)
	}
	if parent, err := filepath.EvalSymlinks(filepath.Dir(abs)); err == nil {
		return filepath.Clean(filepath.Join(parent, filepath.Base(abs)))
	}
	return filepath.Clean(abs)
}

func checkTargetSideFiles(target string) error {
	for _, suffix := range snapshotSideSuffixes {
		side := target + suffix
		_, err := os.Lstat(side)
		switch {
		case err == nil:
			return fmt.Errorf("db: SQLite snapshot target %s has a side file %s", target, side)
		case errors.Is(err, fs.ErrNotExist):
		default:
			return snapshotTargetError(target, "inspecting a target side file", err)
		}
	}
	return nil
}

func snapshotCopyError(sourcePath, target, tempPath string, err error) error {
	if strings.Contains(err.Error(), tempPath) || targetSideSnapshotError(err) {
		return snapshotTargetError(target, "writing the snapshot", err)
	}
	return classify(sourcePath, err)
}

func targetSideSnapshotError(err error) bool {
	var sqliteErr *moderncsqlite.Error
	if !errors.As(err, &sqliteErr) {
		return false
	}
	return targetSideSnapshotCode(sqliteErr.Code())
}

func targetSideSnapshotCode(code int) bool {
	if code == sqlite3.SQLITE_FULL || code&0xff == sqlite3.SQLITE_CANTOPEN {
		return true
	}
	switch code {
	case sqlite3.SQLITE_IOERR_WRITE, sqlite3.SQLITE_IOERR_FSYNC, sqlite3.SQLITE_IOERR_DIR_FSYNC,
		sqlite3.SQLITE_IOERR_TRUNCATE, sqlite3.SQLITE_IOERR_DELETE, sqlite3.SQLITE_IOERR_DELETE_NOENT,
		sqlite3.SQLITE_IOERR_CLOSE, sqlite3.SQLITE_IOERR_DIR_CLOSE,
		sqlite3.SQLITE_IOERR_GETTEMPPATH, sqlite3.SQLITE_IOERR_CONVPATH:
		return true
	}
	return false
}

func snapshotTargetError(target, action string, err error) error {
	return fmt.Errorf("db: SQLite snapshot target %s: %s: %w", target, action, err)
}

func syncSnapshotFile(path string) error {
	//nolint:gosec // G304: the path is this call's own temporary file in the target directory the host configured.
	file, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return err
	}
	return file.Close()
}

func syncSnapshotDirectory(target string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	//nolint:gosec // G304: the directory is the parent of the target path the host configured for its own snapshot.
	dir, err := os.Open(filepath.Dir(target))
	if err != nil {
		return err
	}
	if err := dir.Sync(); err != nil {
		_ = dir.Close()
		return err
	}
	return dir.Close()
}
