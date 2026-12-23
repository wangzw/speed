package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"

	moderncsqlite "modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"github.com/vislake/speed/pkg/internal/sqlitedialect"
)

const (
	integrityBusyTimeout = 5000
	maxIntegrityProblems = 10
	sqliteHeaderSize     = 100
)

var (
	// ErrCorrupt reports that the database file is malformed, is not a SQLite
	// database, holds a file format SQLite does not support, is a non-empty file
	// shorter than the 100-byte SQLite header with no hot journal beside it, or
	// is a zero-length database beside a non-empty regular -wal file.
	// CheckIntegrity and Snapshot return errors wrapping it.
	ErrCorrupt = errors.New("db: SQLite database is corrupt")
	// ErrIO reports that reading the database file failed with an I/O error.
	// CheckIntegrity and Snapshot return errors wrapping it.
	ErrIO = errors.New("db: SQLite database read failed with an I/O error")
	// ErrUnreadable reports that the database file is missing, unreadable or not
	// a regular file. CheckIntegrity and Snapshot return errors wrapping it.
	ErrUnreadable = errors.New("db: SQLite database file is unreadable")
	// ErrHotJournal reports a hot rollback journal beside the database.
	// CheckIntegrity and Snapshot return errors wrapping it and leave the journal
	// untouched.
	ErrHotJournal = errors.New("db: SQLite database has a hot journal")
)

// CheckIntegrity checks the SQLite database file named by dsn offline with
// PRAGMA integrity_check, returning nil for a healthy database; it assumes no
// other connection writes the database during the call. A zero-length file is
// a healthy empty database, whatever -journal sits beside it, unless a
// non-empty regular -wal file sits beside it, which is ErrCorrupt. A non-empty
// file shorter than the 100-byte SQLite header with no hot journal beside it
// is ErrCorrupt. Neither is opened. It applies only the locator's file name,
// refuses temporary, in-memory, memdb and non-default-VFS locators, and ctx
// bounds the call, which waits up to 5 seconds for a lock. A failure wraps at
// most one of ErrCorrupt, ErrIO, ErrUnreadable and ErrHotJournal with the
// underlying error in the chain; a refused locator, a busy timeout, an ended
// context and a scan error wrap none.
func CheckIntegrity(ctx context.Context, dsn string) error {
	conn, path, err := openSource(ctx, dsn, true)
	if err != nil {
		if ctxErr := contextFailure(ctx, path); ctxErr != nil {
			return ctxErr
		}
		return err
	}
	if conn == nil {
		if ctxErr := contextFailure(ctx, path); ctxErr != nil {
			return ctxErr
		}
		return nil
	}
	defer func() { _ = conn.Close() }()
	return integrityCheck(ctx, path, conn)
}

func integrityCheck(ctx context.Context, path string, conn *sql.DB) error {
	rows, err := conn.QueryContext(ctx, "PRAGMA integrity_check")
	if err != nil {
		if ctxErr := contextFailure(ctx, path); ctxErr != nil {
			return ctxErr
		}
		return classify(path, err)
	}
	defer func() { _ = rows.Close() }()

	var (
		count    int
		only     string
		problems []string
	)
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			if ctxErr := contextFailure(ctx, path); ctxErr != nil {
				return ctxErr
			}
			return fmt.Errorf("db: SQLite integrity check on %s failed: %w", path, err)
		}
		count++
		if count == 1 {
			only = line
		}
		if line != "ok" && len(problems) < maxIntegrityProblems {
			problems = append(problems, line)
		}
	}
	if err := rows.Err(); err != nil {
		if ctxErr := contextFailure(ctx, path); ctxErr != nil {
			return ctxErr
		}
		return classify(path, err)
	}
	if ctxErr := contextFailure(ctx, path); ctxErr != nil {
		return ctxErr
	}
	if count == 1 && only == "ok" {
		return nil
	}
	if len(problems) == 0 {
		if count == 0 {
			problems = append(problems, "integrity_check returned no rows")
		} else {
			problems = append(problems, only)
		}
	}
	return fmt.Errorf("%w: %s: %s", ErrCorrupt, path, strings.Join(problems, "; "))
}

// openSource opens one read-only connection through the plain SQLite driver to
// the database file a locator names and classifies failures. It returns a nil
// conn for a zero-length file without a non-empty regular -wal file, and when
// offline reads immutable=1 only when no -wal file exists.
func openSource(ctx context.Context, dsn string, offline bool) (conn *sql.DB, path string, err error) {
	locator, locErr := sourceLocator(dsn)
	path = locator.name
	if err = contextFailure(ctx, path); err != nil {
		return nil, path, err
	}
	if locErr != nil {
		return nil, "", locErr
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, path, classify(path, err)
	}
	if !info.Mode().IsRegular() {
		return nil, path, fmt.Errorf("%w: %s is not a regular file", ErrUnreadable, path)
	}
	if info.Size() < sqliteHeaderSize {
		//nolint:gosec // G304: the path is the database file the host configured for its own check or snapshot.
		file, openErr := os.Open(path)
		if openErr != nil {
			return nil, path, classify(path, openErr)
		}
		_ = file.Close()
	}
	if info.Size() == 0 {
		resolvedPath, evalErr := filepath.EvalSymlinks(path)
		if evalErr != nil {
			return nil, path, classify(path, evalErr)
		}
		walInfo, lstatErr := os.Lstat(resolvedPath + "-wal")
		switch {
		case lstatErr == nil:
			if walInfo.Mode().IsRegular() && walInfo.Size() > 0 {
				return nil, path, fmt.Errorf("%w: %s is empty but its -wal file holds %d bytes", ErrCorrupt, path, walInfo.Size())
			}
		case errors.Is(lstatErr, fs.ErrNotExist):
		default:
			return nil, path, classify(path, lstatErr)
		}
		return nil, path, nil
	}
	resolvedPath, err := filepath.EvalSymlinks(path)
	if err != nil {
		return nil, path, classify(path, err)
	}
	// A hot journal beside a short file is reported before the short-file rule,
	// because rolling it back can restore a database truncated mid-write.
	if offline || info.Size() < sqliteHeaderSize {
		if err = rejectHotJournal(path, resolvedPath); err != nil {
			return nil, path, err
		}
	}
	if info.Size() < sqliteHeaderSize {
		return nil, path, fmt.Errorf("%w: %s is shorter than the 100-byte SQLite header (%d bytes)", ErrCorrupt, path, info.Size())
	}
	immutable := false
	if offline {
		_, err = os.Stat(resolvedPath + "-wal")
		switch {
		case err == nil:
			// SQLite reads the committed content in the -wal file.
		case errors.Is(err, fs.ErrNotExist):
			immutable = true
		default:
			return nil, path, classify(path, err)
		}
	}
	pool, err := sql.Open(sqlitedialect.DriverName, operationalDSN(locator, resolvedPath, immutable))
	if err != nil {
		return nil, path, classify(path, err)
	}
	pool.SetMaxOpenConns(1)
	pool.SetMaxIdleConns(1)
	if err = pool.PingContext(ctx); err != nil {
		_ = pool.Close()
		if ctxErr := contextFailure(ctx, path); ctxErr != nil {
			return nil, path, ctxErr
		}
		return nil, path, classify(path, err)
	}
	return pool, path, nil
}

// classify wraps err in at most one sentinel, names path, and keeps err in the
// chain.
func classify(path string, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("db: SQLite file operation on %s: %w", path, err)
	}
	if isUnreachablePath(err) {
		return fmt.Errorf("%w: %s: %w", ErrUnreadable, path, err)
	}
	var pathErr *fs.PathError
	if errors.As(err, &pathErr) {
		if pathErr.Op == "read" {
			return fmt.Errorf("%w: %s: %w", ErrIO, path, err)
		}
		return fmt.Errorf("%w: %s: %w", ErrUnreadable, path, err)
	}
	var sqliteErr *moderncsqlite.Error
	if errors.As(err, &sqliteErr) {
		if sentinel := sentinelForCode(sqliteErr.Code()); sentinel != nil {
			return fmt.Errorf("%w: %s: %w", sentinel, path, err)
		}
		if unsupportedFileFormat(sqliteErr) {
			return fmt.Errorf("%w: %s: %w", ErrCorrupt, path, err)
		}
	}
	return fmt.Errorf("db: SQLite file operation on %s failed: %w", path, err)
}

func unsupportedFileFormat(err *moderncsqlite.Error) bool {
	return err.Code()&0xff == sqlite3.SQLITE_ERROR && strings.Contains(err.Error(), "unsupported file format")
}

func isUnreachablePath(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrPermission) ||
		errors.Is(err, syscall.ENOTDIR) || errors.Is(err, syscall.ENAMETOOLONG) ||
		errors.Is(err, syscall.ELOOP)
}

func sentinelForCode(code int) error {
	if code == sqlite3.SQLITE_READONLY_ROLLBACK {
		return ErrHotJournal
	}
	switch code & 0xff {
	case sqlite3.SQLITE_CORRUPT, sqlite3.SQLITE_NOTADB:
		return ErrCorrupt
	case sqlite3.SQLITE_IOERR:
		return ErrIO
	case sqlite3.SQLITE_CANTOPEN, sqlite3.SQLITE_PERM:
		return ErrUnreadable
	}
	return nil
}

func sourceLocator(dsn string) (sqliteLocator, error) {
	locator, ok := readLocator(dsn)
	if !ok {
		return locator, errors.New("db: SQLite cannot read the database locator")
	}
	if connectionScoped(dsn) || locator.memory || locator.name == ":memory:" || locator.vfs == memdbVFS {
		return locator, refusedSource(locator)
	}
	if locator.vfs != "" && locator.vfs != defaultVFSName() {
		return locator, errors.New("db: SQLite file operation requires SQLite's default operating-system VFS")
	}
	return locator, nil
}

func defaultVFSName() string {
	if runtime.GOOS == "windows" {
		return "win32"
	}
	return "unix"
}

func refusedSource(locator sqliteLocator) error {
	switch {
	case locator.name == "":
		return errors.New("db: SQLite file operation needs a file database; the locator names a temporary database")
	case locator.memory || locator.name == ":memory:":
		return errors.New("db: SQLite file operation needs a file database; the locator names an in-memory database")
	case locator.vfs == memdbVFS:
		return errors.New("db: SQLite file operation needs a file database; the locator names a memdb database")
	default:
		return errors.New("db: SQLite file operation needs a file database; the locator is connection-scoped")
	}
}

func rejectHotJournal(path, resolvedPath string) error {
	journal := resolvedPath + "-journal"
	info, err := os.Stat(journal)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return classify(path, err)
	}
	if info.Size() == 0 {
		return nil
	}
	//nolint:gosec // G304: the journal path is built from the database path the host configured for its own check.
	file, err := os.Open(journal)
	if err != nil {
		return classify(path, err)
	}
	defer func() { _ = file.Close() }()
	var header [1]byte
	n, err := file.Read(header[:])
	if err != nil && !errors.Is(err, io.EOF) {
		return classify(path, err)
	}
	if n == 1 && header[0] != 0 {
		return fmt.Errorf("%w: %s", ErrHotJournal, path)
	}
	return nil
}

func operationalDSN(locator sqliteLocator, filePath string, immutable bool) string {
	var b strings.Builder
	b.WriteString("file:")
	b.WriteString(escapeSQLiteURIPath(filePath))
	b.WriteString("?mode=ro")
	if immutable {
		b.WriteString("&immutable=1")
	}
	if locator.vfs != "" {
		b.WriteString("&vfs=")
		b.WriteString(escapeURIComponent(locator.vfs))
	}
	fmt.Fprintf(&b, "&_pragma=busy_timeout(%d)", integrityBusyTimeout)
	return b.String()
}

func escapeSQLiteURIPath(name string) string {
	if strings.HasPrefix(name, "//") {
		return "%2F" + escapeSQLitePathBody(name[1:])
	}
	return escapeSQLitePathBody(name)
}

func escapeSQLitePathBody(name string) string {
	var b strings.Builder
	for i := 0; i < len(name); i++ {
		c := name[i]
		if isURIUnreserved(c) || c == '/' || c == '\\' || c == ':' {
			b.WriteByte(c)
			continue
		}
		writePercentEscape(&b, c)
	}
	return b.String()
}

func escapeURIComponent(value string) string {
	var b strings.Builder
	for i := 0; i < len(value); i++ {
		c := value[i]
		if isURIUnreserved(c) {
			b.WriteByte(c)
			continue
		}
		writePercentEscape(&b, c)
	}
	return b.String()
}

func isURIUnreserved(c byte) bool {
	return 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9' ||
		c == '-' || c == '.' || c == '_' || c == '~'
}

func writePercentEscape(b *strings.Builder, c byte) {
	const upperHex = "0123456789ABCDEF"
	b.WriteByte('%')
	b.WriteByte(upperHex[c>>4])
	b.WriteByte(upperHex[c&0x0f])
}

func contextFailure(ctx context.Context, path string) error {
	err := ctx.Err()
	if err == nil {
		return nil
	}
	if path != "" {
		return fmt.Errorf("db: SQLite file operation on %s: %w", path, err)
	}
	return fmt.Errorf("db: SQLite file operation: %w", err)
}
