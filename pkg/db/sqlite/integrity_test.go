package sqlite

import (
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	moderncsqlite "modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"github.com/vislake/speed/pkg/core/coretest"
)

var integritySentinels = []error{ErrCorrupt, ErrIO, ErrUnreadable, ErrHotJournal}

func requireOnlySentinel(t *testing.T, err error, want error) {
	t.Helper()
	if err == nil {
		t.Fatalf("got nil, want an error wrapping %v", want)
	}
	for _, sentinel := range integritySentinels {
		got := errors.Is(err, sentinel)
		expected := errors.Is(sentinel, want)
		if expected && !got {
			t.Errorf("error %v does not wrap %v", err, want)
		}
		if !expected && got {
			t.Errorf("error %v wraps %v, and only %v was expected", err, sentinel, want)
		}
	}
}

func requireNoSentinel(t *testing.T, err error) {
	t.Helper()
	for _, sentinel := range integritySentinels {
		if errors.Is(err, sentinel) {
			t.Errorf("error %v wraps %v, and none of the four sentinels was expected", err, sentinel)
		}
	}
}

func openIntegrityFixture(t *testing.T, dsn string) *sql.DB {
	t.Helper()
	pool, err := sql.Open(driverName, dsn)
	if err != nil {
		t.Fatalf("opening the SQLite fixture %q: %v", dsn, err)
	}
	pool.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = pool.Close() })
	return pool
}

func createClosedIntegrityDatabase(t *testing.T, path string, statements ...string) {
	t.Helper()
	pool, err := sql.Open(driverName, path)
	if err != nil {
		t.Fatalf("opening the SQLite fixture at %s: %v", path, err)
	}
	pool.SetMaxOpenConns(1)
	for _, statement := range statements {
		if _, err := pool.Exec(statement); err != nil {
			_ = pool.Close()
			t.Fatalf("running %q on %s: %v", statement, path, err)
		}
	}
	if err := pool.Close(); err != nil {
		t.Fatalf("closing the SQLite fixture at %s: %v", path, err)
	}
}

func healthyIntegrityDatabase(t *testing.T, path string) {
	t.Helper()
	createClosedIntegrityDatabase(t, path,
		"CREATE TABLE items (id INTEGER PRIMARY KEY, name TEXT NOT NULL)",
		"INSERT INTO items (name) VALUES ('alpha'), ('beta'), ('gamma')",
	)
}

func readIntegrityFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading %s: %v", path, err)
	}
	return data
}

func nonSQLiteFileBytes() []byte {
	return bytes.Repeat([]byte("this file is not a SQLite database\n"), 3)
}

func copyIntegrityFile(t *testing.T, source, target string) {
	t.Helper()
	if err := os.WriteFile(target, readIntegrityFile(t, source), 0o600); err != nil {
		t.Fatalf("copying %s to %s: %v", source, target, err)
	}
}

type integrityFileState struct {
	size    int64
	modTime time.Time
}

func snapshotIntegrityDirectory(t *testing.T, dir string) map[string]integrityFileState {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("listing %s: %v", dir, err)
	}
	state := make(map[string]integrityFileState, len(entries))
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil {
			t.Fatalf("reading the state of %s: %v", filepath.Join(dir, entry.Name()), err)
		}
		state[entry.Name()] = integrityFileState{size: info.Size(), modTime: info.ModTime()}
	}
	return state
}

func requireIntegrityDirectoryUnchanged(t *testing.T, dir string, before map[string]integrityFileState, allowed string) {
	t.Helper()
	after := snapshotIntegrityDirectory(t, dir)
	for name, old := range before {
		if name == allowed {
			continue
		}
		state, ok := after[name]
		if !ok {
			t.Errorf("%s disappeared from %s", name, dir)
			continue
		}
		if state != old {
			t.Errorf("%s changed: size %d -> %d, modification time %v -> %v",
				name, old.size, state.size, old.modTime, state.modTime)
		}
	}
	for name := range after {
		if _, existed := before[name]; existed || name == allowed {
			continue
		}
		t.Errorf("%s appeared in %s", name, dir)
	}
}

func createWALIntegrityDatabase(t *testing.T, path string) *sql.DB {
	t.Helper()
	pool := openIntegrityFixture(t, path)
	for _, statement := range []string{
		"PRAGMA journal_mode = WAL",
		"PRAGMA wal_autocheckpoint = 0",
		"CREATE TABLE items (id INTEGER PRIMARY KEY, name TEXT NOT NULL)",
		"INSERT INTO items (name) VALUES ('alpha'), ('beta'), ('gamma')",
	} {
		if _, err := pool.Exec(statement); err != nil {
			t.Fatalf("running %q on the WAL fixture at %s: %v", statement, path, err)
		}
	}
	info, err := os.Stat(path + "-wal")
	if err != nil {
		t.Fatalf("the WAL fixture at %s left no -wal file: %v", path, err)
	}
	if info.Size() == 0 {
		t.Fatalf("the WAL fixture at %s left an empty -wal file", path)
	}
	return pool
}

func copyWALIntegrityDatabase(t *testing.T, source, destDir string) string {
	t.Helper()
	target := filepath.Join(destDir, filepath.Base(source))
	copyIntegrityFile(t, source, target)
	copyIntegrityFile(t, source+"-wal", target+"-wal")
	return target
}

func createShadowedWALIntegrityDatabase(t *testing.T, dir string) string {
	t.Helper()
	sourceDir := filepath.Join(dir, "source")
	copyDir := filepath.Join(dir, "copy")
	for _, subdir := range []string{sourceDir, copyDir} {
		if err := os.Mkdir(subdir, 0o755); err != nil {
			t.Fatalf("creating %s: %v", subdir, err)
		}
	}
	source := filepath.Join(sourceDir, "shadow.db")
	pool := openIntegrityFixture(t, source)
	for _, statement := range []string{
		"PRAGMA journal_mode = WAL",
		"PRAGMA wal_autocheckpoint = 0",
		"CREATE TABLE items (id INTEGER PRIMARY KEY, name TEXT NOT NULL)",
		"CREATE INDEX items_name ON items (name)",
		"INSERT INTO items (name) VALUES ('needle-0001'), ('needle-0002'), ('needle-0003')",
		"PRAGMA wal_checkpoint(TRUNCATE)",
		"UPDATE items SET name = 'fresh-' || id",
	} {
		if _, err := pool.Exec(statement); err != nil {
			_ = pool.Close()
			t.Fatalf("running %q on the shadowed-WAL fixture at %s: %v", statement, source, err)
		}
	}
	info, err := os.Stat(source + "-wal")
	if err != nil {
		_ = pool.Close()
		t.Fatalf("the shadowed-WAL fixture left no -wal file: %v", err)
	}
	if info.Size() == 0 {
		_ = pool.Close()
		t.Fatalf("the shadowed-WAL fixture left an empty -wal file")
	}
	target := copyWALIntegrityDatabase(t, source, copyDir)
	if err := pool.Close(); err != nil {
		t.Fatalf("closing the shadowed-WAL fixture: %v", err)
	}
	data := readIntegrityFile(t, target)
	needle := []byte("needle-0001")
	at := bytes.Index(data, needle)
	if at < 0 {
		t.Fatalf("the database file %s does not contain %s to corrupt", target, needle)
	}
	copy(data[at:at+len(needle)], bytes.Repeat([]byte{0xff}, len(needle)))
	if err := os.WriteFile(target, data, 0o600); err != nil {
		t.Fatalf("writing the corrupted database copy: %v", err)
	}
	return target
}

func createHotJournalFixture(t *testing.T, dir string) string {
	t.Helper()
	sourceDir := filepath.Join(dir, "source")
	destDir := filepath.Join(dir, "copy")
	for _, subdir := range []string{sourceDir, destDir} {
		if err := os.Mkdir(subdir, 0o755); err != nil {
			t.Fatalf("creating %s: %v", subdir, err)
		}
	}
	source := filepath.Join(sourceDir, "hot.db")
	pool, err := sql.Open(driverName, source)
	if err != nil {
		t.Fatalf("opening the hot-journal source at %s: %v", source, err)
	}
	pool.SetMaxOpenConns(1)
	fail := func(format string, args ...any) {
		t.Helper()
		_ = pool.Close()
		t.Fatalf(format, args...)
	}
	if _, err = pool.Exec("CREATE TABLE held (id INTEGER PRIMARY KEY, body BLOB)"); err != nil {
		fail("creating the table for the hot-journal fixture: %v", err)
	}
	if _, err = pool.Exec("PRAGMA cache_size = 1"); err != nil {
		fail("shrinking the cache for the hot-journal fixture: %v", err)
	}
	tx, err := pool.Begin()
	if err != nil {
		fail("beginning the hot-journal transaction: %v", err)
	}
	for i := range 200 {
		if _, err = tx.Exec("INSERT INTO held (id, body) VALUES (?, zeroblob(4096))", i); err != nil {
			_ = tx.Rollback()
			fail("writing row %d of the hot-journal fixture: %v", i, err)
		}
	}
	journal := source + "-journal"
	info, err := os.Stat(journal)
	if err != nil {
		_ = tx.Rollback()
		fail("the hot-journal fixture left no journal: %v", err)
	}
	if info.Size() == 0 {
		_ = tx.Rollback()
		fail("the hot-journal fixture left an empty journal")
	}
	target := filepath.Join(destDir, "hot.db")
	copyIntegrityFile(t, source, target)
	copyIntegrityFile(t, journal, target+"-journal")
	if err := tx.Rollback(); err != nil {
		_ = pool.Close()
		t.Fatalf("ending the hot-journal transaction: %v", err)
	}
	if err := pool.Close(); err != nil {
		t.Fatalf("closing the hot-journal source: %v", err)
	}
	return target
}

// TestCheckIntegrityHealthyDatabases checks that a healthy rollback-journal database and a WAL
// database whose committed content supersedes corrupted database pages both pass.
func TestCheckIntegrityHealthyDatabases(t *testing.T) {
	t.Run("rollback journal", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "healthy.db")
		healthyIntegrityDatabase(t, path)
		if err := CheckIntegrity(t.Context(), path); err != nil {
			t.Fatalf("CheckIntegrity on a healthy rollback-journal database returned %v", err)
		}
	})

	t.Run("zero-length file", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "empty.db")
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatalf("writing the zero-length database: %v", err)
		}
		before := snapshotIntegrityDirectory(t, dir)
		if err := CheckIntegrity(t.Context(), path); err != nil {
			t.Fatalf("CheckIntegrity on a zero-length file returned %v, want it healthy", err)
		}
		requireIntegrityDirectoryUnchanged(t, dir, before, "")
		if after := readIntegrityFile(t, path); len(after) != 0 {
			t.Errorf("CheckIntegrity gave the zero-length file %d bytes", len(after))
		}
	})

	t.Run("WAL with committed content in -wal", func(t *testing.T) {
		target := createShadowedWALIntegrityDatabase(t, t.TempDir())
		if err := CheckIntegrity(t.Context(), target); err != nil {
			t.Fatalf("CheckIntegrity on a WAL database whose -wal supersedes corrupted pages returned %v", err)
		}
	})

	t.Run("WAL with the writer still open", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "open-wal.db")
		_ = createWALIntegrityDatabase(t, path)
		if err := CheckIntegrity(t.Context(), path); err != nil {
			t.Fatalf("CheckIntegrity on a WAL database with its writer still open returned %v", err)
		}
	})

	t.Run("explicit default VFS", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "healthy.db")
		healthyIntegrityDatabase(t, path)
		if err := CheckIntegrity(t.Context(), path+"?vfs="+defaultVFSName()); err != nil {
			t.Fatalf("CheckIntegrity naming the default VFS returned %v", err)
		}
	})
}

// TestCheckIntegrityZeroLengthSideFiles checks that a zero-length database beside a non-empty
// -wal reports ErrCorrupt without touching its side files, and that a -journal leaves it healthy.
func TestCheckIntegrityZeroLengthSideFiles(t *testing.T) {
	t.Run("non-empty -wal", func(t *testing.T) {
		dir := t.TempDir()
		sourceDir := filepath.Join(dir, "source")
		copyDir := filepath.Join(dir, "copy")
		for _, subdir := range []string{sourceDir, copyDir} {
			if err := os.Mkdir(subdir, 0o755); err != nil {
				t.Fatalf("creating %s: %v", subdir, err)
			}
		}
		source := filepath.Join(sourceDir, "source.db")
		pool := createWALIntegrityDatabase(t, source)
		target := filepath.Join(copyDir, "empty.db")
		if err := os.WriteFile(target, nil, 0o600); err != nil {
			_ = pool.Close()
			t.Fatalf("writing the zero-length database: %v", err)
		}
		copyIntegrityFile(t, source+"-wal", target+"-wal")
		if err := pool.Close(); err != nil {
			t.Fatalf("closing the WAL fixture: %v", err)
		}
		before := snapshotIntegrityDirectory(t, copyDir)
		walBefore := readIntegrityFile(t, target+"-wal")
		err := CheckIntegrity(t.Context(), target)
		requireOnlySentinel(t, err, ErrCorrupt)
		if !strings.Contains(err.Error(), target) {
			t.Errorf("error %v does not name the database path %s", err, target)
		}
		requireIntegrityDirectoryUnchanged(t, copyDir, before, "")
		if after := readIntegrityFile(t, target+"-wal"); !bytes.Equal(after, walBefore) {
			t.Error("CheckIntegrity changed the -wal beside a zero-length database")
		}
		if after := readIntegrityFile(t, target); len(after) != 0 {
			t.Errorf("CheckIntegrity gave the zero-length database %d bytes", len(after))
		}
	})

	t.Run("non-zero -journal", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "empty.db")
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatalf("writing the zero-length database: %v", err)
		}
		journal := []byte{0xd9, 0xd5, 0x05, 0xf9, 0x20, 0xa1, 0x63, 0xd7}
		if err := os.WriteFile(path+"-journal", journal, 0o600); err != nil {
			t.Fatalf("writing the hot journal: %v", err)
		}
		before := snapshotIntegrityDirectory(t, dir)
		if err := CheckIntegrity(t.Context(), path); err != nil {
			t.Fatalf("CheckIntegrity on a zero-length database beside a hot journal returned %v, want nil", err)
		}
		requireIntegrityDirectoryUnchanged(t, dir, before, "")
		if after := readIntegrityFile(t, path+"-journal"); !bytes.Equal(after, journal) {
			t.Error("CheckIntegrity changed the -journal beside a zero-length database")
		}
		if after := readIntegrityFile(t, path); len(after) != 0 {
			t.Errorf("CheckIntegrity gave the zero-length database %d bytes", len(after))
		}
	})

	t.Run("non-empty -wal and hot -journal", func(t *testing.T) {
		dir := t.TempDir()
		sourceDir := filepath.Join(dir, "source")
		copyDir := filepath.Join(dir, "copy")
		for _, subdir := range []string{sourceDir, copyDir} {
			if err := os.Mkdir(subdir, 0o755); err != nil {
				t.Fatalf("creating %s: %v", subdir, err)
			}
		}
		source := filepath.Join(sourceDir, "source.db")
		pool := createWALIntegrityDatabase(t, source)
		target := filepath.Join(copyDir, "empty.db")
		if err := os.WriteFile(target, nil, 0o600); err != nil {
			_ = pool.Close()
			t.Fatalf("writing the zero-length database: %v", err)
		}
		copyIntegrityFile(t, source+"-wal", target+"-wal")
		if err := pool.Close(); err != nil {
			t.Fatalf("closing the WAL fixture: %v", err)
		}
		journal := []byte{0xd9, 0xd5, 0x05, 0xf9, 0x20, 0xa1, 0x63, 0xd7}
		if err := os.WriteFile(target+"-journal", journal, 0o600); err != nil {
			t.Fatalf("writing the hot journal: %v", err)
		}
		before := snapshotIntegrityDirectory(t, copyDir)
		walBefore := readIntegrityFile(t, target+"-wal")
		err := CheckIntegrity(t.Context(), target)
		requireOnlySentinel(t, err, ErrCorrupt)
		if !strings.Contains(err.Error(), target) {
			t.Errorf("error %v does not name the database path %s", err, target)
		}
		requireIntegrityDirectoryUnchanged(t, copyDir, before, "")
		if after := readIntegrityFile(t, target+"-wal"); !bytes.Equal(after, walBefore) {
			t.Error("CheckIntegrity changed the -wal beside a zero-length database")
		}
		if after := readIntegrityFile(t, target+"-journal"); !bytes.Equal(after, journal) {
			t.Error("CheckIntegrity changed the -journal beside a zero-length database")
		}
		if after := readIntegrityFile(t, target); len(after) != 0 {
			t.Errorf("CheckIntegrity gave the zero-length database %d bytes", len(after))
		}
	})
}

// TestCheckIntegrityShortFile checks that a non-empty file shorter than the SQLite header reports
// ErrCorrupt before SQLite opens it, that a hot journal beside it reports ErrHotJournal first,
// that side files beside it stay untouched, and that 100 bytes still reaches SQLite.
func TestCheckIntegrityShortFile(t *testing.T) {
	full := filepath.Join(t.TempDir(), "full.db")
	healthyIntegrityDatabase(t, full)
	realPrefix := readIntegrityFile(t, full)[:50]

	cases := []struct {
		name string
		data []byte
	}{
		{"1 byte", []byte{0x01}},
		{"2 bytes", []byte{0x01, 0x02}},
		{"50 bytes", bytes.Repeat([]byte{0x5a}, 50)},
		{"99 bytes", bytes.Repeat([]byte{0x5a}, 99)},
		{"first 50 bytes of a database", realPrefix},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "short.db")
			if err := os.WriteFile(path, c.data, 0o600); err != nil {
				t.Fatalf("writing %s: %v", path, err)
			}
			before := snapshotIntegrityDirectory(t, dir)
			err := CheckIntegrity(t.Context(), path)
			requireOnlySentinel(t, err, ErrCorrupt)
			if !strings.Contains(err.Error(), path) {
				t.Errorf("error %v does not name the database path %s", err, path)
			}
			if _, ok := errors.AsType[*moderncsqlite.Error](err); ok {
				t.Errorf("error %v carries a *moderncsqlite.Error; a short file is rejected before SQLite opens it", err)
			}
			requireIntegrityDirectoryUnchanged(t, dir, before, "")
			if after := readIntegrityFile(t, path); !bytes.Equal(after, c.data) {
				t.Error("CheckIntegrity changed the bytes of a short file")
			}
		})
	}

	t.Run("non-empty -wal", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "short.db")
		data := bytes.Repeat([]byte{0x5a}, 50)
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatalf("writing %s: %v", path, err)
		}
		wal := []byte("non-empty wal bytes")
		if err := os.WriteFile(path+"-wal", wal, 0o600); err != nil {
			t.Fatalf("writing the -wal file: %v", err)
		}
		before := snapshotIntegrityDirectory(t, dir)
		err := CheckIntegrity(t.Context(), path)
		requireOnlySentinel(t, err, ErrCorrupt)
		if !strings.Contains(err.Error(), path) {
			t.Errorf("error %v does not name the database path %s", err, path)
		}
		requireIntegrityDirectoryUnchanged(t, dir, before, "")
		if after := readIntegrityFile(t, path+"-wal"); !bytes.Equal(after, wal) {
			t.Error("CheckIntegrity changed the -wal beside a short file")
		}
		if after := readIntegrityFile(t, path); !bytes.Equal(after, data) {
			t.Error("CheckIntegrity changed the bytes of a short file beside a -wal")
		}
	})

	t.Run("hot -journal", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "short.db")
		data := bytes.Repeat([]byte{0x5a}, 50)
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatalf("writing %s: %v", path, err)
		}
		journal := []byte{0xd9, 0xd5, 0x05, 0xf9, 0x20, 0xa1, 0x63, 0xd7}
		if err := os.WriteFile(path+"-journal", journal, 0o600); err != nil {
			t.Fatalf("writing the hot journal: %v", err)
		}
		before := snapshotIntegrityDirectory(t, dir)
		err := CheckIntegrity(t.Context(), path)
		requireOnlySentinel(t, err, ErrHotJournal)
		if !strings.Contains(err.Error(), path) {
			t.Errorf("error %v does not name the database path %s", err, path)
		}
		requireIntegrityDirectoryUnchanged(t, dir, before, "")
		if after := readIntegrityFile(t, path+"-journal"); !bytes.Equal(after, journal) {
			t.Error("CheckIntegrity changed the -journal beside a short file")
		}
		if after := readIntegrityFile(t, path); !bytes.Equal(after, data) {
			t.Error("CheckIntegrity changed the bytes of a short file beside a hot journal")
		}
	})

	t.Run("100-byte boundary", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "plain.db")
		data := bytes.Repeat([]byte("x"), 100)
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatalf("writing %s: %v", path, err)
		}
		err := CheckIntegrity(t.Context(), path)
		requireOnlySentinel(t, err, ErrCorrupt)
		if sqliteErr, ok := errors.AsType[*moderncsqlite.Error](err); !ok {
			t.Errorf("error %v does not carry a *moderncsqlite.Error; a 100-byte file reaches SQLite", err)
		} else if sqliteErr.Code() != sqlite3.SQLITE_NOTADB {
			t.Errorf("SQLite error code is %d, want SQLITE_NOTADB (%d)", sqliteErr.Code(), sqlite3.SQLITE_NOTADB)
		}
		if after := readIntegrityFile(t, path); !bytes.Equal(after, data) {
			t.Error("CheckIntegrity changed the bytes of a 100-byte file")
		}
	})

	t.Run("short file without read permission", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "short.db")
		if err := os.WriteFile(path, bytes.Repeat([]byte{0x5a}, 50), 0o600); err != nil {
			t.Fatalf("writing %s: %v", path, err)
		}
		if err := os.Chmod(path, 0o000); err != nil {
			t.Fatalf("removing read permission from %s: %v", path, err)
		}
		t.Cleanup(func() { _ = os.Chmod(path, 0o600) })
		if file, err := os.Open(path); err == nil {
			_ = file.Close()
			t.Skip("this process can read a file without read permission")
		}
		err := CheckIntegrity(t.Context(), path)
		requireOnlySentinel(t, err, ErrUnreadable)
		if !strings.Contains(err.Error(), path) {
			t.Errorf("error %v does not name the unreadable path %s", err, path)
		}
	})
}

func writeSchemaFormat(t *testing.T, path string, format uint32) {
	t.Helper()
	data := readIntegrityFile(t, path)
	if len(data) < 100 {
		t.Fatalf("database %s is %d bytes, shorter than the SQLite header", path, len(data))
	}
	binary.BigEndian.PutUint32(data[44:48], format)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("writing schema format %d to %s: %v", format, path, err)
	}
}

// TestCheckIntegrityUnsupportedFileFormat checks that SQLite's unsupported file format error
// wraps ErrCorrupt with the driver error in the chain and leaves the file unchanged.
func TestCheckIntegrityUnsupportedFileFormat(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "format.db")
	healthyIntegrityDatabase(t, path)
	writeSchemaFormat(t, path, 5)
	before := snapshotIntegrityDirectory(t, dir)
	dataBefore := readIntegrityFile(t, path)
	err := CheckIntegrity(t.Context(), path)
	requireOnlySentinel(t, err, ErrCorrupt)
	if !strings.Contains(err.Error(), path) {
		t.Errorf("error %v does not name the database path %s", err, path)
	}
	if sqliteErr, ok := errors.AsType[*moderncsqlite.Error](err); !ok {
		t.Errorf("error %v does not carry a *moderncsqlite.Error", err)
	} else if sqliteErr.Code()&0xff != sqlite3.SQLITE_ERROR {
		t.Errorf("SQLite primary error code is %d, want SQLITE_ERROR (%d)", sqliteErr.Code()&0xff, sqlite3.SQLITE_ERROR)
	}
	requireIntegrityDirectoryUnchanged(t, dir, before, "")
	if after := readIntegrityFile(t, path); !bytes.Equal(after, dataBefore) {
		t.Error("CheckIntegrity changed the bytes of a database with an unsupported format")
	}
}

// TestClassifyOtherSQLiteErrorWrapsNoSentinel checks that a SQLITE_ERROR with a message other than
// unsupported file format wraps no sentinel.
func TestClassifyOtherSQLiteErrorWrapsNoSentinel(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing-table.db")
	healthyIntegrityDatabase(t, path)
	pool := openIntegrityFixture(t, path+"?mode=ro")
	var name string
	err := pool.QueryRow("SELECT name FROM missing_integrity_table").Scan(&name)
	if err == nil {
		t.Fatal("querying a missing table returned nil")
	}
	var sqliteErr *moderncsqlite.Error
	if !errors.As(err, &sqliteErr) {
		t.Fatalf("query error %v does not carry a *moderncsqlite.Error", err)
	}
	if sqliteErr.Code()&0xff != sqlite3.SQLITE_ERROR {
		t.Fatalf("query error code is %d, want SQLITE_ERROR (%d)", sqliteErr.Code()&0xff, sqlite3.SQLITE_ERROR)
	}
	classified := classify(path, err)
	requireNoSentinel(t, classified)
	if !strings.Contains(classified.Error(), path) {
		t.Errorf("error %v does not name the path %s", classified, path)
	}
}

// TestCheckIntegrityZeroLengthWALVariants checks that an empty -wal, a -wal that is a directory, a
// -wal that is a symbolic link to a non-empty file and a -journal alone leave a zero-length
// database healthy.
func TestCheckIntegrityZeroLengthWALVariants(t *testing.T) {
	cases := []struct {
		name  string
		setup func(t *testing.T, root, path string) func()
	}{
		{"zero-length -wal", func(t *testing.T, root, path string) func() {
			if err := os.WriteFile(path+"-wal", nil, 0o600); err != nil {
				t.Fatalf("writing the empty -wal: %v", err)
			}
			return func() {
				if got := readIntegrityFile(t, path+"-wal"); len(got) != 0 {
					t.Errorf("the -wal gained %d bytes", len(got))
				}
			}
		}},
		{"-wal is a directory", func(t *testing.T, root, path string) func() {
			if err := os.Mkdir(path+"-wal", 0o755); err != nil {
				t.Fatalf("creating the -wal directory: %v", err)
			}
			return func() {}
		}},
		{"-wal is a symbolic link to a non-empty file", func(t *testing.T, root, path string) func() {
			target := filepath.Join(root, "other-wal")
			contents := []byte("non-empty wal target bytes")
			if err := os.WriteFile(target, contents, 0o600); err != nil {
				t.Fatalf("writing %s: %v", target, err)
			}
			if err := os.Symlink(target, path+"-wal"); err != nil {
				t.Skipf("creating a symbolic link is unsupported: %v", err)
			}
			return func() {
				if got := readIntegrityFile(t, target); !bytes.Equal(got, contents) {
					t.Error("CheckIntegrity changed the file the -wal links to")
				}
			}
		}},
		{"-journal alone", func(t *testing.T, root, path string) func() {
			journal := []byte{0xd9, 0xd5, 0x05, 0xf9, 0x20, 0xa1, 0x63, 0xd7}
			if err := os.WriteFile(path+"-journal", journal, 0o600); err != nil {
				t.Fatalf("writing the hot journal: %v", err)
			}
			return func() {
				if got := readIntegrityFile(t, path+"-journal"); !bytes.Equal(got, journal) {
					t.Error("CheckIntegrity changed the -journal")
				}
			}
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			dir := filepath.Join(root, "source")
			if err := os.Mkdir(dir, 0o755); err != nil {
				t.Fatalf("creating %s: %v", dir, err)
			}
			path := filepath.Join(dir, "empty.db")
			if err := os.WriteFile(path, nil, 0o600); err != nil {
				t.Fatalf("writing the zero-length database: %v", err)
			}
			verify := c.setup(t, root, path)
			before := snapshotIntegrityDirectory(t, dir)
			if err := CheckIntegrity(t.Context(), path); err != nil {
				t.Fatalf("CheckIntegrity returned %v, want nil", err)
			}
			requireIntegrityDirectoryUnchanged(t, dir, before, "")
			if got := readIntegrityFile(t, path); len(got) != 0 {
				t.Errorf("CheckIntegrity gave the zero-length database %d bytes", len(got))
			}
			verify()
		})
	}
}

// TestCheckIntegritySymlinkZeroLengthWAL checks that a symbolic link to a zero-length database
// whose resolved -wal file is non-empty reports ErrCorrupt from CheckIntegrity and Snapshot.
func TestCheckIntegritySymlinkZeroLengthWAL(t *testing.T) {
	dir := t.TempDir()
	realDir := filepath.Join(dir, "real")
	if err := os.Mkdir(realDir, 0o755); err != nil {
		t.Fatalf("creating %s: %v", realDir, err)
	}
	db := filepath.Join(realDir, "empty.db")
	if err := os.WriteFile(db, nil, 0o600); err != nil {
		t.Fatalf("writing the zero-length database: %v", err)
	}
	wal := []byte("non-empty wal bytes")
	if err := os.WriteFile(db+"-wal", wal, 0o600); err != nil {
		t.Fatalf("writing the -wal file: %v", err)
	}
	link := createIntegritySymlink(t, dir, db)
	before := snapshotIntegrityDirectory(t, realDir)

	err := CheckIntegrity(t.Context(), link)
	requireOnlySentinel(t, err, ErrCorrupt)
	if !strings.Contains(err.Error(), link) {
		t.Errorf("error %v does not name the database path %s", err, link)
	}
	requireIntegrityDirectoryUnchanged(t, realDir, before, "")
	if after := readIntegrityFile(t, db+"-wal"); !bytes.Equal(after, wal) {
		t.Error("CheckIntegrity through a symbolic link changed the -wal file")
	}
	if after := readIntegrityFile(t, db); len(after) != 0 {
		t.Errorf("CheckIntegrity gave the zero-length database %d bytes", len(after))
	}

	targetDir, target := snapshotTargetPath(t)
	old := []byte("existing target content")
	if err := os.WriteFile(target, old, 0o600); err != nil {
		t.Fatalf("writing the existing target: %v", err)
	}
	snapErr := Snapshot(t.Context(), link, target)
	requireOnlySentinel(t, snapErr, ErrCorrupt)
	if !strings.Contains(snapErr.Error(), link) {
		t.Errorf("snapshot error %v does not name the database path %s", snapErr, link)
	}
	requireIntegrityDirectoryUnchanged(t, realDir, before, "")
	if after := readIntegrityFile(t, db+"-wal"); !bytes.Equal(after, wal) {
		t.Error("Snapshot through a symbolic link changed the -wal file")
	}
	if after := readIntegrityFile(t, db); len(after) != 0 {
		t.Errorf("Snapshot gave the zero-length database %d bytes", len(after))
	}
	if after := readIntegrityFile(t, target); !bytes.Equal(after, old) {
		t.Error("Snapshot through a symbolic link changed the existing target")
	}
	requireNoSnapshotTemp(t, targetDir, filepath.Base(target))
}

// TestCheckIntegrityZeroLengthUnreadableWithWAL checks that a zero-length database without read
// permission beside a non-empty -wal reports ErrUnreadable from CheckIntegrity and Snapshot.
func TestCheckIntegrityZeroLengthUnreadableWithWAL(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "empty.db")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatalf("writing the zero-length database: %v", err)
	}
	wal := []byte("non-empty wal bytes")
	if err := os.WriteFile(path+"-wal", wal, 0o600); err != nil {
		t.Fatalf("writing the -wal file: %v", err)
	}
	if err := os.Chmod(path, 0o000); err != nil {
		t.Fatalf("removing read permission from %s: %v", path, err)
	}
	t.Cleanup(func() { _ = os.Chmod(path, 0o600) })
	if file, err := os.Open(path); err == nil {
		_ = file.Close()
		t.Skip("this process can read a file without read permission")
	}
	before := snapshotIntegrityDirectory(t, dir)

	err := CheckIntegrity(t.Context(), path)
	requireOnlySentinel(t, err, ErrUnreadable)
	if !strings.Contains(err.Error(), path) {
		t.Errorf("error %v does not name the unreadable path %s", err, path)
	}
	requireIntegrityDirectoryUnchanged(t, dir, before, "")
	if after := readIntegrityFile(t, path+"-wal"); !bytes.Equal(after, wal) {
		t.Error("CheckIntegrity changed the -wal beside an unreadable zero-length database")
	}

	targetDir, target := snapshotTargetPath(t)
	old := []byte("existing target content")
	if writeErr := os.WriteFile(target, old, 0o600); writeErr != nil {
		t.Fatalf("writing the existing target: %v", writeErr)
	}
	err = Snapshot(t.Context(), path, target)
	requireOnlySentinel(t, err, ErrUnreadable)
	if !strings.Contains(err.Error(), path) {
		t.Errorf("error %v does not name the unreadable path %s", err, path)
	}
	requireIntegrityDirectoryUnchanged(t, dir, before, "")
	if after := readIntegrityFile(t, path+"-wal"); !bytes.Equal(after, wal) {
		t.Error("Snapshot changed the -wal beside an unreadable zero-length database")
	}
	if after := readIntegrityFile(t, target); !bytes.Equal(after, old) {
		t.Error("Snapshot of an unreadable zero-length database changed the existing target")
	}
	requireNoSnapshotTemp(t, targetDir, filepath.Base(target))
}

// TestCheckIntegrityLeavesNoFileWithoutWAL checks that the offline check creates, changes or
// removes nothing beside a database that has no -wal file, including one in WAL mode whose -wal
// was checkpointed away.
func TestCheckIntegrityLeavesNoFileWithoutWAL(t *testing.T) {
	t.Run("rollback journal", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "healthy.db")
		healthyIntegrityDatabase(t, path)
		before := snapshotIntegrityDirectory(t, dir)
		bytesBefore := readIntegrityFile(t, path)
		if err := CheckIntegrity(t.Context(), path); err != nil {
			t.Fatalf("CheckIntegrity on a healthy database returned %v", err)
		}
		requireIntegrityDirectoryUnchanged(t, dir, before, "")
		if after := readIntegrityFile(t, path); !bytes.Equal(after, bytesBefore) {
			t.Error("CheckIntegrity changed the bytes of the database file")
		}
	})

	t.Run("WAL mode after clean close", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "closed-wal.db")
		createClosedIntegrityDatabase(t, path,
			"PRAGMA journal_mode = WAL",
			"CREATE TABLE items (id INTEGER PRIMARY KEY, name TEXT NOT NULL)",
			"INSERT INTO items (name) VALUES ('alpha')",
		)
		if _, err := os.Stat(path + "-wal"); err == nil {
			t.Fatalf("the fixture still has %s after closing, so it does not test a WAL-mode database without -wal", path+"-wal")
		} else if !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("checking for %s: %v", path+"-wal", err)
		}
		before := snapshotIntegrityDirectory(t, dir)
		bytesBefore := readIntegrityFile(t, path)
		if err := CheckIntegrity(t.Context(), path); err != nil {
			t.Fatalf("CheckIntegrity on a WAL-mode database without -wal returned %v", err)
		}
		requireIntegrityDirectoryUnchanged(t, dir, before, "")
		if after := readIntegrityFile(t, path); !bytes.Equal(after, bytesBefore) {
			t.Error("CheckIntegrity changed the bytes of the WAL-mode database file")
		}
	})
}

// TestCheckIntegrityWALLeavesOnlySHMChange checks that a database with a -wal keeps both its
// database and -wal bytes, and that only the -shm file SQLite needs to read the WAL may appear or
// change.
func TestCheckIntegrityWALLeavesOnlySHMChange(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "source.db")
	pool := createWALIntegrityDatabase(t, source)
	copyDir := filepath.Join(dir, "copy")
	if err := os.Mkdir(copyDir, 0o755); err != nil {
		t.Fatalf("creating %s: %v", copyDir, err)
	}
	target := copyWALIntegrityDatabase(t, source, copyDir)
	if err := pool.Close(); err != nil {
		t.Fatalf("closing the WAL fixture: %v", err)
	}
	before := snapshotIntegrityDirectory(t, copyDir)
	dbBefore := readIntegrityFile(t, target)
	walBefore := readIntegrityFile(t, target+"-wal")
	if err := CheckIntegrity(t.Context(), target); err != nil {
		t.Fatalf("CheckIntegrity on a database with -wal returned %v", err)
	}
	requireIntegrityDirectoryUnchanged(t, copyDir, before, filepath.Base(target)+"-shm")
	if after := readIntegrityFile(t, target); !bytes.Equal(after, dbBefore) {
		t.Error("CheckIntegrity changed the bytes of the database file")
	}
	if after := readIntegrityFile(t, target+"-wal"); !bytes.Equal(after, walBefore) {
		t.Error("CheckIntegrity changed the bytes of the -wal file")
	}
}

// TestCheckIntegrityCorruptPage checks that overwriting a table record's content with garbage
// reports ErrCorrupt and quotes an integrity_check problem.
func TestCheckIntegrityCorruptPage(t *testing.T) {
	path := filepath.Join(t.TempDir(), "corrupt.db")
	createClosedIntegrityDatabase(t, path,
		"CREATE TABLE items (id INTEGER PRIMARY KEY, name TEXT NOT NULL)",
		"CREATE INDEX items_name ON items (name)",
		"INSERT INTO items (name) VALUES ('needle-0001'), ('needle-0002'), ('needle-0003')",
	)
	data := readIntegrityFile(t, path)
	needle := []byte("needle-0001")
	at := bytes.Index(data, needle)
	if at < 0 {
		t.Fatal("the fixture did not contain the record text it corrupts")
	}
	copy(data[at:at+len(needle)], bytes.Repeat([]byte{0xff}, len(needle)))
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("writing the corrupted database: %v", err)
	}
	err := CheckIntegrity(t.Context(), path)
	requireOnlySentinel(t, err, ErrCorrupt)
	if !strings.Contains(err.Error(), path) {
		t.Errorf("error %v does not name the database path %s", err, path)
	}
	if !strings.Contains(err.Error(), "items_name") && !strings.Contains(err.Error(), "database main") {
		t.Errorf("error %v does not quote an integrity_check problem", err)
	}
}

// TestCheckIntegrityNotADatabase checks that a file of non-SQLite bytes reports ErrCorrupt with
// SQLITE_NOTADB in the error chain and does not echo locator parameters.
func TestCheckIntegrityNotADatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "plain.db")
	if err := os.WriteFile(path, nonSQLiteFileBytes(), 0o600); err != nil {
		t.Fatalf("writing %s: %v", path, err)
	}
	err := CheckIntegrity(t.Context(), path+"?_pragma=secret_marker")
	requireOnlySentinel(t, err, ErrCorrupt)
	if strings.Contains(err.Error(), "secret_marker") {
		t.Errorf("error %v echoes a locator parameter", err)
	}
	if !strings.Contains(err.Error(), path) {
		t.Errorf("error %v does not name the database path %s", err, path)
	}
	if sqliteErr, ok := errors.AsType[*moderncsqlite.Error](err); !ok {
		t.Errorf("error %v does not carry a *moderncsqlite.Error", err)
	} else if sqliteErr.Code() != sqlite3.SQLITE_NOTADB {
		t.Errorf("SQLite error code is %d, want SQLITE_NOTADB (%d)", sqliteErr.Code(), sqlite3.SQLITE_NOTADB)
	}
}

// TestCheckIntegrityUnreadable checks that a missing file, a directory and a file without read
// permission report ErrUnreadable.
func TestCheckIntegrityUnreadable(t *testing.T) {
	t.Run("missing file", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "missing.db")
		err := CheckIntegrity(t.Context(), path)
		requireOnlySentinel(t, err, ErrUnreadable)
		if !strings.Contains(err.Error(), path) {
			t.Errorf("error %v does not name the missing path %s", err, path)
		}
		if _, ok := errors.AsType[*fs.PathError](err); !ok {
			t.Errorf("error %v does not carry a *fs.PathError", err)
		}
	})

	t.Run("directory", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "directory.db")
		if err := os.Mkdir(path, 0o755); err != nil {
			t.Fatalf("creating directory %s: %v", path, err)
		}
		err := CheckIntegrity(t.Context(), path)
		requireOnlySentinel(t, err, ErrUnreadable)
		if !strings.Contains(err.Error(), path) {
			t.Errorf("error %v does not name the directory %s", err, path)
		}
	})

	t.Run("path component is a file", func(t *testing.T) {
		dir := t.TempDir()
		file := filepath.Join(dir, "plain.db")
		if err := os.WriteFile(file, []byte("not a directory"), 0o600); err != nil {
			t.Fatalf("writing %s: %v", file, err)
		}
		path := filepath.Join(file, "inner.db")
		err := CheckIntegrity(t.Context(), path)
		requireOnlySentinel(t, err, ErrUnreadable)
		if !strings.Contains(err.Error(), path) {
			t.Errorf("error %v does not name the path %s", err, path)
		}
	})

	t.Run("zero-length without read permission", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "empty.db")
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatalf("writing the zero-length database: %v", err)
		}
		if err := os.Chmod(path, 0o000); err != nil {
			t.Fatalf("removing read permission from %s: %v", path, err)
		}
		t.Cleanup(func() { _ = os.Chmod(path, 0o600) })
		if file, err := os.Open(path); err == nil {
			_ = file.Close()
			t.Skip("this process can read a file without read permission")
		}
		err := CheckIntegrity(t.Context(), path)
		requireOnlySentinel(t, err, ErrUnreadable)
		if !strings.Contains(err.Error(), path) {
			t.Errorf("error %v does not name the unreadable path %s", err, path)
		}
	})

	t.Run("no read permission", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "unreadable.db")
		healthyIntegrityDatabase(t, path)
		if err := os.Chmod(path, 0o000); err != nil {
			t.Fatalf("removing read permission from %s: %v", path, err)
		}
		t.Cleanup(func() { _ = os.Chmod(path, 0o600) })
		if file, err := os.Open(path); err == nil {
			_ = file.Close()
			t.Skip("this process can read a file without read permission")
		}
		err := CheckIntegrity(t.Context(), path)
		requireOnlySentinel(t, err, ErrUnreadable)
		if !strings.Contains(err.Error(), path) {
			t.Errorf("error %v does not name the unreadable path %s", err, path)
		}
	})
}

// TestCheckIntegrityHotJournal checks that a hot rollback journal fails with ErrHotJournal and
// that neither the journal nor the database file changes.
func TestCheckIntegrityHotJournal(t *testing.T) {
	t.Run("real hot journal", func(t *testing.T) {
		dir := t.TempDir()
		path := createHotJournalFixture(t, dir)
		copyDir := filepath.Dir(path)
		before := snapshotIntegrityDirectory(t, copyDir)
		dbBefore := readIntegrityFile(t, path)
		journalBefore := readIntegrityFile(t, path+"-journal")
		err := CheckIntegrity(t.Context(), path)
		requireOnlySentinel(t, err, ErrHotJournal)
		if !strings.Contains(err.Error(), path) {
			t.Errorf("error %v does not name the database path %s", err, path)
		}
		requireIntegrityDirectoryUnchanged(t, copyDir, before, "")
		if after := readIntegrityFile(t, path); !bytes.Equal(after, dbBefore) {
			t.Error("CheckIntegrity changed the bytes of a database beside a hot journal")
		}
		if after := readIntegrityFile(t, path+"-journal"); !bytes.Equal(after, journalBefore) {
			t.Error("CheckIntegrity changed the bytes of the hot journal")
		}
	})

	t.Run("detected before reading the database", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "garbage.db")
		if err := os.WriteFile(path, []byte("this is not a SQLite database"), 0o600); err != nil {
			t.Fatalf("writing the database fixture: %v", err)
		}
		journal := []byte{0xd9, 0xd5, 0x05, 0xf9, 0x20, 0xa1, 0x63, 0xd7}
		if err := os.WriteFile(path+"-journal", journal, 0o600); err != nil {
			t.Fatalf("writing the hot journal: %v", err)
		}
		err := CheckIntegrity(t.Context(), path)
		requireOnlySentinel(t, err, ErrHotJournal)
		if after := readIntegrityFile(t, path+"-journal"); !bytes.Equal(after, journal) {
			t.Error("CheckIntegrity changed the bytes of the hot journal")
		}
	})
}

// TestShortFileBesideHotJournal checks that a database truncated to 50 bytes beside its hot
// journal reports ErrHotJournal from both CheckIntegrity and Snapshot, because a read-write open
// can roll the journal back and restore the database.
func TestShortFileBesideHotJournal(t *testing.T) {
	dir := t.TempDir()
	path := createHotJournalFixture(t, dir)
	if err := os.Truncate(path, 50); err != nil {
		t.Fatalf("truncating the database to 50 bytes: %v", err)
	}
	dbBefore := readIntegrityFile(t, path)
	journalBefore := readIntegrityFile(t, path+"-journal")
	before := snapshotIntegrityDirectory(t, filepath.Dir(path))

	checkErr := CheckIntegrity(t.Context(), path)
	requireOnlySentinel(t, checkErr, ErrHotJournal)
	if !strings.Contains(checkErr.Error(), path) {
		t.Errorf("error %v does not name the database path %s", checkErr, path)
	}
	if after := readIntegrityFile(t, path+"-journal"); !bytes.Equal(after, journalBefore) {
		t.Error("CheckIntegrity changed the hot journal")
	}
	if after := readIntegrityFile(t, path); !bytes.Equal(after, dbBefore) {
		t.Error("CheckIntegrity changed the truncated database")
	}
	requireIntegrityDirectoryUnchanged(t, filepath.Dir(path), before, "")

	targetDir, target := snapshotTargetPath(t)
	old := []byte("existing target bytes")
	if err := os.WriteFile(target, old, 0o600); err != nil {
		t.Fatalf("writing the existing target: %v", err)
	}
	snapErr := Snapshot(t.Context(), path, target)
	requireOnlySentinel(t, snapErr, ErrHotJournal)
	if !strings.Contains(snapErr.Error(), path) {
		t.Errorf("snapshot error %v does not name the database path %s", snapErr, path)
	}
	if after := readIntegrityFile(t, path+"-journal"); !bytes.Equal(after, journalBefore) {
		t.Error("Snapshot changed the hot journal")
	}
	if after := readIntegrityFile(t, path); !bytes.Equal(after, dbBefore) {
		t.Error("Snapshot changed the truncated database")
	}
	requireIntegrityDirectoryUnchanged(t, filepath.Dir(path), before, "")
	if after := readIntegrityFile(t, target); !bytes.Equal(after, old) {
		t.Error("Snapshot of a truncated database beside a hot journal changed the existing target")
	}
	requireNoSnapshotTemp(t, targetDir, filepath.Base(target))
}

func createIntegritySymlink(t *testing.T, dir, target string) string {
	t.Helper()
	linkDir := filepath.Join(dir, "link")
	if err := os.Mkdir(linkDir, 0o755); err != nil {
		t.Fatalf("creating %s: %v", linkDir, err)
	}
	link := filepath.Join(linkDir, "link.db")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("creating a symbolic link is unsupported: %v", err)
	}
	return link
}

// TestCheckIntegritySymlinkWAL checks that a WAL database reached through a symbolic link is
// checked against the -wal file beside the link target rather than beside the link.
func TestCheckIntegritySymlinkWAL(t *testing.T) {
	dir := t.TempDir()
	target := createShadowedWALIntegrityDatabase(t, dir)
	if err := CheckIntegrity(t.Context(), target); err != nil {
		t.Fatalf("CheckIntegrity on the direct path returned %v", err)
	}
	link := createIntegritySymlink(t, dir, target)
	walBefore := readIntegrityFile(t, target+"-wal")
	dbBefore := readIntegrityFile(t, target)
	if err := CheckIntegrity(t.Context(), link); err != nil {
		t.Fatalf("CheckIntegrity through a symbolic link reported %v, want nil like the direct path", err)
	}
	if after := readIntegrityFile(t, target+"-wal"); !bytes.Equal(after, walBefore) {
		t.Error("CheckIntegrity through a symbolic link changed the target's -wal file")
	}
	if after := readIntegrityFile(t, target); !bytes.Equal(after, dbBefore) {
		t.Error("CheckIntegrity through a symbolic link changed the target database")
	}
}

// TestCheckIntegritySymlinkHotJournal checks that a hot journal beside the link target is
// detected through a symbolic link, and that a snapshot through the link reports it too.
func TestCheckIntegritySymlinkHotJournal(t *testing.T) {
	dir := t.TempDir()
	path := createHotJournalFixture(t, dir)
	link := createIntegritySymlink(t, dir, path)
	dbBefore := readIntegrityFile(t, path)
	journalBefore := readIntegrityFile(t, path+"-journal")
	err := CheckIntegrity(t.Context(), link)
	requireOnlySentinel(t, err, ErrHotJournal)
	if !strings.Contains(err.Error(), link) {
		t.Errorf("error %v does not name the database path %s", err, link)
	}
	if after := readIntegrityFile(t, path+"-journal"); !bytes.Equal(after, journalBefore) {
		t.Error("CheckIntegrity through a symbolic link changed the hot journal")
	}
	if after := readIntegrityFile(t, path); !bytes.Equal(after, dbBefore) {
		t.Error("CheckIntegrity through a symbolic link changed the database beside the hot journal")
	}

	targetDir := filepath.Join(dir, "snapshot")
	if err := os.Mkdir(targetDir, 0o755); err != nil {
		t.Fatalf("creating %s: %v", targetDir, err)
	}
	target := filepath.Join(targetDir, "snapshot.db")
	snapErr := Snapshot(t.Context(), link, target)
	requireOnlySentinel(t, snapErr, ErrHotJournal)
	if !strings.Contains(snapErr.Error(), link) {
		t.Errorf("snapshot error %v does not name the database path %s", snapErr, link)
	}
	if after := readIntegrityFile(t, path+"-journal"); !bytes.Equal(after, journalBefore) {
		t.Error("Snapshot through a symbolic link changed the hot journal")
	}
	if after := readIntegrityFile(t, path); !bytes.Equal(after, dbBefore) {
		t.Error("Snapshot through a symbolic link changed the database beside the hot journal")
	}
	if _, statErr := os.Stat(target); !errors.Is(statErr, fs.ErrNotExist) {
		t.Errorf("snapshot target exists after a hot-journal failure: %v", statErr)
	}
	requireNoSnapshotTemp(t, targetDir, filepath.Base(target))
}

// TestCheckIntegrityJournalNotHot checks that an empty -journal or one whose header is zeroed is
// not hot.
func TestCheckIntegrityJournalNotHot(t *testing.T) {
	cases := []struct {
		name     string
		contents []byte
	}{
		{"empty journal", nil},
		{"zeroed journal header", make([]byte, 512)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "healthy.db")
			healthyIntegrityDatabase(t, path)
			if err := os.WriteFile(path+"-journal", c.contents, 0o600); err != nil {
				t.Fatalf("writing the non-hot journal: %v", err)
			}
			before := snapshotIntegrityDirectory(t, dir)
			if err := CheckIntegrity(t.Context(), path); err != nil {
				t.Fatalf("CheckIntegrity beside a non-hot journal returned %v", err)
			}
			requireIntegrityDirectoryUnchanged(t, dir, before, "")
		})
	}
}

type scriptedIntegrityConnector struct {
	lines []string
}

func (c scriptedIntegrityConnector) Connect(context.Context) (driver.Conn, error) {
	return scriptedIntegrityConn(c), nil
}

func (scriptedIntegrityConnector) Driver() driver.Driver { return scriptedIntegrityDriver{} }

type scriptedIntegrityDriver struct{}

func (scriptedIntegrityDriver) Open(string) (driver.Conn, error) {
	return scriptedIntegrityConn{}, nil
}

type scriptedIntegrityConn struct {
	lines []string
}

func (scriptedIntegrityConn) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("the integrity fixture prepares no statements")
}
func (scriptedIntegrityConn) Close() error { return nil }
func (scriptedIntegrityConn) Begin() (driver.Tx, error) {
	return nil, errors.New("the integrity fixture begins no transaction")
}

func (c scriptedIntegrityConn) QueryContext(context.Context, string, []driver.NamedValue) (driver.Rows, error) {
	return &scriptedIntegrityRows{lines: c.lines}, nil
}

type scriptedIntegrityRows struct {
	lines []string
	next  int
}

func (*scriptedIntegrityRows) Columns() []string { return []string{"integrity_check"} }
func (*scriptedIntegrityRows) Close() error      { return nil }

func (r *scriptedIntegrityRows) Next(dest []driver.Value) error {
	if len(r.lines) == 0 {
		if r.next > 0 {
			return io.EOF
		}
		r.next = 1
		dest[0] = nil
		return nil
	}
	if r.next >= len(r.lines) {
		return io.EOF
	}
	dest[0] = r.lines[r.next]
	r.next++
	return nil
}

// TestCheckIntegrityScanErrorWrapsNoSentinel checks that a failure scanning an integrity_check
// result row is reported without any of the four sentinels.
func TestCheckIntegrityScanErrorWrapsNoSentinel(t *testing.T) {
	path := filepath.Join(t.TempDir(), "scan.db")
	pool := sql.OpenDB(scriptedIntegrityConnector{})
	defer func() { _ = pool.Close() }()
	err := integrityCheck(t.Context(), path, pool)
	if err == nil {
		t.Fatal("scanning a NULL integrity_check row returned nil, want an error")
	}
	requireNoSentinel(t, err)
	if !strings.Contains(err.Error(), path) {
		t.Errorf("error %v does not name the database path %s", err, path)
	}
	if !strings.Contains(err.Error(), "Scan error") {
		t.Errorf("error %v does not carry the scan failure", err)
	}
}

// TestCheckIntegrityCorruptProblemsCappedAtTen checks that the ErrCorrupt text carries at most the
// first ten problems integrity_check reports.
func TestCheckIntegrityCorruptProblemsCappedAtTen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "many.db")
	lines := make([]string, 0, 15)
	for i := 1; i <= 15; i++ {
		lines = append(lines, fmt.Sprintf("problem-%02d", i))
	}
	pool := sql.OpenDB(scriptedIntegrityConnector{lines: lines})
	defer func() { _ = pool.Close() }()
	err := integrityCheck(t.Context(), path, pool)
	requireOnlySentinel(t, err, ErrCorrupt)
	if !strings.Contains(err.Error(), path) {
		t.Errorf("error %v does not name the database path %s", err, path)
	}
	for _, line := range lines[:10] {
		if !strings.Contains(err.Error(), line) {
			t.Errorf("error %v does not carry reported problem %q", err, line)
		}
	}
	for _, line := range lines[10:] {
		if strings.Contains(err.Error(), line) {
			t.Errorf("error %v carries problem %q beyond the cap of 10", err, line)
		}
	}
}

// TestClassifyIOErrorExtendedCodes checks that every SQLITE_IOERR extended code maps to ErrIO
// and to no other sentinel.
func TestClassifyIOErrorExtendedCodes(t *testing.T) {
	for subcode := range 256 {
		code := sqlite3.SQLITE_IOERR | subcode<<8
		sentinel := sentinelForCode(code)
		if !errors.Is(sentinel, ErrIO) {
			t.Errorf("sentinelForCode(%d) = %v, want ErrIO", code, sentinel)
			continue
		}
		for _, other := range integritySentinels {
			if errors.Is(sentinel, other) != errors.Is(other, ErrIO) {
				t.Errorf("sentinelForCode(%d) matched %v, want only ErrIO", code, other)
			}
		}
	}
}

// TestClassifyErrorCodeSentinels checks the non-IO SQLite result codes against the sentinel
// table.
func TestClassifyErrorCodeSentinels(t *testing.T) {
	cases := []struct {
		name string
		code int
		want error
	}{
		{"SQLITE_CORRUPT", sqlite3.SQLITE_CORRUPT, ErrCorrupt},
		{"SQLITE_CORRUPT_INDEX", sqlite3.SQLITE_CORRUPT_INDEX, ErrCorrupt},
		{"SQLITE_CORRUPT_SEQUENCE", sqlite3.SQLITE_CORRUPT_SEQUENCE, ErrCorrupt},
		{"SQLITE_CORRUPT_VTAB", sqlite3.SQLITE_CORRUPT_VTAB, ErrCorrupt},
		{"SQLITE_NOTADB", sqlite3.SQLITE_NOTADB, ErrCorrupt},
		{"SQLITE_CANTOPEN", sqlite3.SQLITE_CANTOPEN, ErrUnreadable},
		{"SQLITE_CANTOPEN_ISDIR", sqlite3.SQLITE_CANTOPEN_ISDIR, ErrUnreadable},
		{"SQLITE_CANTOPEN_NOTEMPDIR", sqlite3.SQLITE_CANTOPEN_NOTEMPDIR, ErrUnreadable},
		{"SQLITE_PERM", sqlite3.SQLITE_PERM, ErrUnreadable},
		{"SQLITE_READONLY_ROLLBACK", sqlite3.SQLITE_READONLY_ROLLBACK, ErrHotJournal},
		{"SQLITE_BUSY", sqlite3.SQLITE_BUSY, nil},
		{"SQLITE_READONLY", sqlite3.SQLITE_READONLY, nil},
		{"SQLITE_READONLY_RECOVERY", sqlite3.SQLITE_READONLY_RECOVERY, nil},
	}
	for _, c := range cases {
		got := sentinelForCode(c.code)
		if c.want == nil {
			if got != nil {
				t.Errorf("sentinelForCode(%s) = %v, want no sentinel", c.name, got)
			}
			continue
		}
		if !errors.Is(got, c.want) {
			t.Errorf("sentinelForCode(%s) = %v, want %v", c.name, got, c.want)
		}
	}
}

// TestClassifyFileErrors checks the classification of filesystem errors, context endings and
// unclassified failures.
func TestClassifyFileErrors(t *testing.T) {
	path := filepath.Join(t.TempDir(), "classified.db")
	cases := []struct {
		name     string
		err      error
		want     error
		pathErr  bool
		contexts error
	}{
		{"not exist", &fs.PathError{Op: "stat", Path: path, Err: fs.ErrNotExist}, ErrUnreadable, true, nil},
		{"permission", &fs.PathError{Op: "open", Path: path, Err: fs.ErrPermission}, ErrUnreadable, true, nil},
		{"access denied", &fs.PathError{Op: "open", Path: path, Err: syscall.EACCES}, ErrUnreadable, true, nil},
		{"not a directory", &fs.PathError{Op: "stat", Path: path, Err: syscall.ENOTDIR}, ErrUnreadable, true, nil},
		{"name too long", &fs.PathError{Op: "stat", Path: path, Err: syscall.ENAMETOOLONG}, ErrUnreadable, true, nil},
		{"symbolic link loop", &fs.PathError{Op: "stat", Path: path, Err: syscall.ELOOP}, ErrUnreadable, true, nil},
		{"too many open files at open", &fs.PathError{Op: "open", Path: path, Err: syscall.EMFILE}, ErrUnreadable, true, nil},
		{"too many open files at stat", &fs.PathError{Op: "stat", Path: path, Err: syscall.EMFILE}, ErrUnreadable, true, nil},
		{"i/o error at open", &fs.PathError{Op: "open", Path: path, Err: syscall.EIO}, ErrUnreadable, true, nil},
		{"i/o error while reading", &fs.PathError{Op: "read", Path: path, Err: syscall.EIO}, ErrIO, true, nil},
		{"context canceled", context.Canceled, nil, false, context.Canceled},
		{"context deadline", context.DeadlineExceeded, nil, false, context.DeadlineExceeded},
		{"unclassified", errors.New("something else"), nil, false, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := classify(path, c.err)
			if c.want == nil {
				requireNoSentinel(t, err)
			} else {
				requireOnlySentinel(t, err, c.want)
			}
			if !strings.Contains(err.Error(), path) {
				t.Errorf("error %v does not name the path %s", err, path)
			}
			if c.pathErr {
				if _, ok := errors.AsType[*fs.PathError](err); !ok {
					t.Errorf("error %v does not carry the *fs.PathError", err)
				}
			}
			if c.contexts != nil && !errors.Is(err, c.contexts) {
				t.Errorf("error %v does not match %v", err, c.contexts)
			}
		})
	}
}

// TestClassifyReadOnlyRollbackOnHotJournal checks that reading beside a hot journal through a
// mode=ro connection elicits SQLITE_READONLY_ROLLBACK, which classify turns into ErrHotJournal
// without touching the journal.
func TestClassifyReadOnlyRollbackOnHotJournal(t *testing.T) {
	path := createHotJournalFixture(t, t.TempDir())
	journalBefore := readIntegrityFile(t, path+"-journal")
	ctx := t.Context()
	conn, sourcePath, err := openSource(ctx, path, false)
	if err == nil {
		defer func() { _ = conn.Close() }()
		rows, queryErr := conn.QueryContext(ctx, "PRAGMA integrity_check")
		if queryErr == nil {
			defer func() { _ = rows.Close() }()
			for rows.Next() {
			}
			queryErr = rows.Err()
		}
		err = queryErr
	}
	if err == nil {
		t.Fatal("reading a database beside a hot journal through mode=ro succeeded, want SQLite's refusal")
	}
	requireOnlySentinel(t, err, ErrHotJournal)
	if sqliteErr, ok := errors.AsType[*moderncsqlite.Error](err); !ok {
		t.Errorf("error %v does not carry a *moderncsqlite.Error", err)
	} else if sqliteErr.Code() != sqlite3.SQLITE_READONLY_ROLLBACK {
		t.Errorf("SQLite error code is %d, want SQLITE_READONLY_ROLLBACK (%d)", sqliteErr.Code(), sqlite3.SQLITE_READONLY_ROLLBACK)
	}
	if sourcePath != path {
		t.Errorf("openSource reported path %q, want %q", sourcePath, path)
	}
	if after := readIntegrityFile(t, path+"-journal"); !bytes.Equal(after, journalBefore) {
		t.Error("opening the source read-only changed the hot journal")
	}
}

// TestCheckIntegrityIgnoresWritingLocatorParameters checks that writing _pragma parameters on the
// locator are not applied and the file keeps its journal mode.
func TestCheckIntegrityIgnoresWritingLocatorParameters(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "rollback.db")
	healthyIntegrityDatabase(t, path)
	before := readIntegrityFile(t, path)
	dirBefore := snapshotIntegrityDirectory(t, dir)
	dsn := path + "?_pragma=journal_mode(WAL)&_pragma=busy_timeout(1)&_txlock=exclusive"
	if err := CheckIntegrity(t.Context(), dsn); err != nil {
		t.Fatalf("CheckIntegrity with writing locator parameters returned %v", err)
	}
	requireIntegrityDirectoryUnchanged(t, dir, dirBefore, "")
	if after := readIntegrityFile(t, path); !bytes.Equal(after, before) {
		t.Error("CheckIntegrity changed the database file when the locator carried writing parameters")
	}
	pool := openIntegrityFixture(t, path)
	var mode string
	if err := pool.QueryRow("PRAGMA journal_mode").Scan(&mode); err != nil {
		t.Fatalf("reading the journal mode: %v", err)
	}
	if !strings.EqualFold(mode, "delete") {
		t.Errorf("the database's journal mode is %q after CheckIntegrity, want delete", mode)
	}
}

// TestCheckIntegrityEscapedFileName checks that a file: locator whose file name contains # and %
// checks the file it names.
func TestCheckIntegrityEscapedFileName(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "data#100%.db")
	healthyIntegrityDatabase(t, path)
	escaped := strings.NewReplacer("%", "%25", "#", "%23").Replace(path)
	if err := CheckIntegrity(t.Context(), path); err != nil {
		t.Fatalf("CheckIntegrity on plain path %s returned %v", path, err)
	}
	if err := CheckIntegrity(t.Context(), "file:"+escaped); err != nil {
		t.Fatalf("CheckIntegrity on file:%s returned %v", escaped, err)
	}
}

// TestCheckIntegrityRefusesNonFileLocators checks that locators naming temporary, in-memory,
// memdb or invalid databases are refused with the reason and no sentinel.
func TestCheckIntegrityRefusesNonFileLocators(t *testing.T) {
	cases := []struct {
		name    string
		dsn     string
		keyword string
	}{
		{"empty locator", "", "temporary"},
		{"file: temporary", "file:", "temporary"},
		{":memory:", ":memory:", "in-memory"},
		{"file::memory:", "file::memory:", "in-memory"},
		{"mode=memory", "file:scratch?mode=memory", "in-memory"},
		{"shared memory", "file:scratch?mode=memory&cache=shared", "in-memory"},
		{"private memdb", "file:scratch?vfs=memdb", "memdb"},
		{"shared memdb", "file:/scratch?vfs=memdb", "memdb"},
		{"non-default VFS from query", "scratch?vfs=unix-dotfile", "vfs"},
		{"non-default VFS from URI", "file:scratch?vfs=unix-excl", "vfs"},
		{"unregistered VFS", "file:scratch?vfs=no-such-vfs", "vfs"},
		{"invalid mode", "file:scratch?mode=bogus", "locator"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := CheckIntegrity(t.Context(), c.dsn)
			if err == nil {
				t.Fatalf("CheckIntegrity(%q) returned nil, want a refusal", c.dsn)
			}
			requireNoSentinel(t, err)
			if !strings.Contains(strings.ToLower(err.Error()), c.keyword) {
				t.Errorf("refusal %v does not name the reason %q", err, c.keyword)
			}
		})
	}
}

// TestCheckIntegrityCanceledContext checks that a context that has already ended is reported
// without a sentinel.
func TestCheckIntegrityCanceledContext(t *testing.T) {
	path := filepath.Join(t.TempDir(), "healthy.db")
	healthyIntegrityDatabase(t, path)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	err := CheckIntegrity(ctx, path)
	if !errors.Is(err, context.Canceled) {
		t.Errorf("CheckIntegrity with a canceled context returned %v, want context.Canceled", err)
	}
	requireNoSentinel(t, err)
	if !strings.Contains(err.Error(), path) {
		t.Errorf("error %v does not name the database path %s", err, path)
	}

	deadlineCtx, cancelDeadline := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer cancelDeadline()
	err = CheckIntegrity(deadlineCtx, path)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("CheckIntegrity with an expired deadline returned %v, want context.DeadlineExceeded", err)
	}
	requireNoSentinel(t, err)
	if !strings.Contains(err.Error(), path) {
		t.Errorf("error %v does not name the database path %s", err, path)
	}
}

func createLargeIntegrityDatabase(t *testing.T, path string, rows, bodySize int) {
	t.Helper()
	createClosedIntegrityDatabase(t, path,
		"CREATE TABLE items (id INTEGER PRIMARY KEY, name TEXT NOT NULL, body BLOB)",
		"CREATE INDEX items_name ON items (name)",
		fmt.Sprintf("WITH RECURSIVE c(x) AS (SELECT 1 UNION ALL SELECT x+1 FROM c WHERE x < %d) INSERT INTO items(name, body) SELECT printf('n%%08d', x), zeroblob(%d) FROM c", rows, bodySize),
	)
}

// processReadBytes returns the bytes this process has read, from rchar in /proc/self/io; the
// error wraps fs.ErrNotExist where the platform has no such file. It does not touch a
// testing.T, so a goroutine other than the test's may call it. The calling test must not call
// t.Parallel: rchar counts the whole process, and Go runs no other test while a sequential
// top-level test runs.
func processReadBytes() (int64, error) {
	data, err := os.ReadFile("/proc/self/io")
	if err != nil {
		return 0, fmt.Errorf("reading /proc/self/io: %w", err)
	}
	for line := range strings.SplitSeq(string(data), "\n") {
		value, ok := strings.CutPrefix(line, "rchar:")
		if !ok {
			continue
		}
		n, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
		if err != nil {
			return 0, fmt.Errorf("parsing rchar in /proc/self/io: %w", err)
		}
		return n, nil
	}
	return 0, fmt.Errorf("/proc/self/io has no rchar line: %q", data)
}

// TestCheckIntegrityCanceledDuringCheck checks that a deadline expiring mid-check stops a long
// integrity_check with the context's error and no descriptor left behind, reading less than
// half of what an uncanceled check still had to read when the deadline expired.
func TestCheckIntegrityCanceledDuringCheck(t *testing.T) {
	// The large database keeps SQLite's default page size.
	const defaultPageSize = 4096
	readBytes := func(t *testing.T) int64 {
		t.Helper()
		n, err := processReadBytes()
		if errors.Is(err, fs.ErrNotExist) {
			t.Skip("no /proc/self/io on this platform")
		}
		if err != nil {
			t.Fatal(err)
		}
		return n
	}

	path := filepath.Join(t.TempDir(), "large.db")
	createStart := time.Now()
	createLargeIntegrityDatabase(t, path, 10000, 8192)
	t.Logf("created the large database in %v", time.Since(createStart))

	readBefore := readBytes(t)
	fullStart := time.Now()
	if err := CheckIntegrity(t.Context(), path); err != nil {
		t.Fatalf("CheckIntegrity on the large database returned %v", err)
	}
	fullRead := readBytes(t) - readBefore
	full := time.Since(fullStart)
	t.Logf("full integrity check took %v and read %d bytes", full, fullRead)

	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("statting the large database: %v", err)
	}
	if fullRead < info.Size() {
		t.Fatalf("the uncanceled check read %d bytes, below the database size %d; the byte count does not see SQLite's reads",
			fullRead, info.Size())
	}

	readBefore = readBytes(t)
	expired, cancelExpired := context.WithTimeout(t.Context(), 0)
	err = CheckIntegrity(expired, path)
	cancelExpired()
	expiredRead := readBytes(t) - readBefore
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("CheckIntegrity with an expired deadline returned %v, want context.DeadlineExceeded", err)
	}
	t.Logf("integrity check with an expired deadline read %d bytes", expiredRead)

	// Most of the bytes are read early in the check, more so under the race detector, so the
	// bytes read by a fraction of the full time are no measure of progress; only the bytes read
	// after the deadline are judged, against what remained at the deadline. A trial whose deadline
	// expired before the check read past the expired-deadline baseline plus two pages is retried:
	// opening the database reads its header and first page before the walk starts.
	const maxTrials = 5
	threshold := expiredRead + 2*defaultPageSize
	for _, divisor := range []int{40, 16} {
		t.Run(fmt.Sprintf("deadline full/%d", divisor), func(t *testing.T) {
			type sample struct {
				read int64
				err  error
			}
			type trialResult struct {
				took              time.Duration
				readByDeadline    int64
				readAfterDeadline int64
			}
			timeout := full / time.Duration(divisor)
			runTrial := func() trialResult {
				readBefore := readBytes(t)
				ctx, cancel := context.WithTimeout(t.Context(), timeout)
				defer cancel()
				atDeadline := make(chan sample, 1)
				context.AfterFunc(ctx, func() {
					read, err := processReadBytes()
					atDeadline <- sample{read, err}
				})
				result := make(chan error, 1)
				started := time.Now()
				go func() { result <- CheckIntegrity(ctx, path) }()
				guard := time.NewTimer(coretest.Scale(30 * time.Second))
				defer guard.Stop()
				var err error
				select {
				case err = <-result:
				case <-guard.C:
					t.Fatalf("CheckIntegrity with a %v deadline did not return", timeout)
				}
				took := time.Since(started)
				readEnd := readBytes(t)
				var deadlineSample sample
				select {
				case deadlineSample = <-atDeadline:
				case <-guard.C:
					t.Fatalf("the read count was not sampled when the %v deadline expired", timeout)
				}
				if deadlineSample.err != nil {
					t.Fatalf("sampling the read count at the deadline: %v", deadlineSample.err)
				}
				if !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("CheckIntegrity canceled mid-check returned %v, want context.DeadlineExceeded", err)
				}
				requireNoSentinel(t, err)
				if !strings.Contains(err.Error(), path) {
					t.Errorf("error %v does not name the database path %s", err, path)
				}
				return trialResult{
					took:              took,
					readByDeadline:    deadlineSample.read - readBefore,
					readAfterDeadline: readEnd - deadlineSample.read,
				}
			}

			var discarded []int64
			var trial trialResult
			for {
				trial = runTrial()
				if trial.readByDeadline > threshold {
					break
				}
				discarded = append(discarded, trial.readByDeadline)
				t.Logf("discarded trial %d: the %v deadline expired after CheckIntegrity had read %d bytes, not beyond the %d-byte threshold (expired-deadline read %d plus two %d-byte pages)",
					len(discarded), timeout, trial.readByDeadline, threshold, expiredRead, defaultPageSize)
				if len(discarded) == maxTrials {
					t.Fatalf("%s: in all %d trials the %v deadline expired before CheckIntegrity read beyond the %d-byte threshold; read by the deadline: %v",
						t.Name(), maxTrials, timeout, threshold, discarded)
				}
			}

			remaining := fullRead - trial.readByDeadline
			remainingShare := float64(remaining) / float64(fullRead)
			t.Logf("divisor %d: deadline %v, took %v, fullRead %d, read by the deadline %d, read after the deadline %d, remaining at the deadline %d (%.1f%% of fullRead), read after / remaining %.4f",
				divisor, timeout, trial.took, fullRead, trial.readByDeadline, trial.readAfterDeadline, remaining, 100*remainingShare,
				float64(trial.readAfterDeadline)/float64(remaining))
			if remaining*4 < fullRead {
				t.Fatalf("the full/%d deadline expired after CheckIntegrity had read %d of the %d bytes an uncanceled check reads, leaving %.1f%%, under a quarter: the deadline is too late to tell a check that stops from one that runs to the end",
					divisor, trial.readByDeadline, fullRead, 100*remainingShare)
			}
			if trial.readAfterDeadline*2 >= remaining {
				t.Errorf("CheckIntegrity read %d bytes after its %v deadline, at least half of the %d bytes an uncanceled check still had to read; it had read %d of %d by the deadline and took %v",
					trial.readAfterDeadline, timeout, remaining, trial.readByDeadline, fullRead, trial.took)
			}
			requireNoDescriptorFor(t, path, path+"-wal", path+"-shm", path+"-journal")
		})
	}
}

// TestCheckIntegrityClosesFileDescriptors checks that no file descriptor still points at the
// database, its -wal or its -shm once CheckIntegrity returns.
func TestCheckIntegrityClosesFileDescriptors(t *testing.T) {
	if _, err := os.Stat("/proc/self/fd"); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			t.Skip("no /proc/self/fd on this platform")
		}
		t.Fatalf("checking /proc/self/fd: %v", err)
	}

	t.Run("rollback journal", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "fds.db")
		healthyIntegrityDatabase(t, path)
		if err := CheckIntegrity(t.Context(), path); err != nil {
			t.Fatalf("CheckIntegrity returned %v", err)
		}
		requireNoDescriptorFor(t, path, path+"-wal", path+"-shm")
	})

	t.Run("WAL copy", func(t *testing.T) {
		dir := t.TempDir()
		source := filepath.Join(dir, "source.db")
		pool := createWALIntegrityDatabase(t, source)
		copyDir := filepath.Join(dir, "copy")
		if err := os.Mkdir(copyDir, 0o755); err != nil {
			t.Fatalf("creating %s: %v", copyDir, err)
		}
		target := copyWALIntegrityDatabase(t, source, copyDir)
		if err := pool.Close(); err != nil {
			t.Fatalf("closing the WAL fixture: %v", err)
		}
		if err := CheckIntegrity(t.Context(), target); err != nil {
			t.Fatalf("CheckIntegrity on the WAL copy returned %v", err)
		}
		requireNoDescriptorFor(t, target, target+"-wal", target+"-shm")
	})

	t.Run("zero-length file", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "empty.db")
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatalf("writing the zero-length database: %v", err)
		}
		if err := CheckIntegrity(t.Context(), path); err != nil {
			t.Fatalf("CheckIntegrity on a zero-length file returned %v", err)
		}
		requireNoDescriptorFor(t, path, path+"-wal", path+"-shm", path+"-journal")
	})

	t.Run("hot journal", func(t *testing.T) {
		path := createHotJournalFixture(t, t.TempDir())
		err := CheckIntegrity(t.Context(), path)
		requireOnlySentinel(t, err, ErrHotJournal)
		requireNoDescriptorFor(t, path, path+"-journal", path+"-wal", path+"-shm")
	})
}

func requireNoDescriptorFor(t *testing.T, paths ...string) {
	t.Helper()
	entries, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Fatalf("listing /proc/self/fd: %v", err)
	}
	watched := make(map[string]string, len(paths))
	for _, path := range paths {
		abs, err := filepath.Abs(path)
		if err != nil {
			t.Fatalf("resolving %s: %v", path, err)
		}
		watched[filepath.Clean(abs)] = path
		if resolved, err := filepath.EvalSymlinks(abs); err == nil {
			watched[filepath.Clean(resolved)] = path
		}
	}
	for _, entry := range entries {
		target, err := os.Readlink(filepath.Join("/proc/self/fd", entry.Name()))
		if err != nil {
			continue
		}
		clean := filepath.Clean(target)
		if abs, err := filepath.Abs(clean); err == nil {
			clean = filepath.Clean(abs)
		}
		if path, ok := watched[clean]; ok {
			t.Errorf("file descriptor %s still points at %s", entry.Name(), path)
		}
	}
}
