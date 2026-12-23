package sqlite

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	moderncsqlite "modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"github.com/vislake/speed/pkg/core/coretest"
)

func snapshotTargetPath(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	return dir, filepath.Join(dir, "snapshot.db")
}

func requireNoSnapshotTemp(t *testing.T, dir, base string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("listing %s: %v", dir, err)
	}
	prefix := "." + base + ".tmp-"
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), prefix) {
			t.Errorf("temporary snapshot file %s remains in %s", entry.Name(), dir)
		}
	}
}

func snapshotItems(t *testing.T, path string) []string {
	t.Helper()
	pool, err := sql.Open(driverName, path)
	if err != nil {
		t.Fatalf("opening %s: %v", path, err)
	}
	defer func() { _ = pool.Close() }()
	rows, err := pool.Query("SELECT name FROM items ORDER BY id")
	if err != nil {
		t.Fatalf("querying %s: %v", path, err)
	}
	defer func() { _ = rows.Close() }()
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatalf("scanning a row of %s: %v", path, err)
		}
		names = append(names, name)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("reading rows of %s: %v", path, err)
	}
	return names
}

func snapshotQueryInt(t *testing.T, path, query string, args ...any) int {
	t.Helper()
	pool, err := sql.Open(driverName, path)
	if err != nil {
		t.Fatalf("opening %s: %v", path, err)
	}
	defer func() { _ = pool.Close() }()
	var value int
	if err := pool.QueryRow(query, args...).Scan(&value); err != nil {
		t.Fatalf("running %q on %s: %v", query, path, err)
	}
	return value
}

func snapshotBatchCounts(t *testing.T, path string) map[int]int {
	t.Helper()
	pool, err := sql.Open(driverName, path)
	if err != nil {
		t.Fatalf("opening %s: %v", path, err)
	}
	defer func() { _ = pool.Close() }()
	rows, err := pool.Query("SELECT batch, count(*) FROM entries GROUP BY batch")
	if err != nil {
		t.Fatalf("querying batches of %s: %v", path, err)
	}
	defer func() { _ = rows.Close() }()
	counts := make(map[int]int)
	for rows.Next() {
		var batch, count int
		if err := rows.Scan(&batch, &count); err != nil {
			t.Fatalf("scanning a batch of %s: %v", path, err)
		}
		counts[batch] = count
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("reading batches of %s: %v", path, err)
	}
	return counts
}

func createSnapshotBatchesDatabase(t *testing.T, path string, batches, rowsPerBatch, bodySize int) {
	t.Helper()
	createClosedIntegrityDatabase(t, path,
		"CREATE TABLE entries (id INTEGER PRIMARY KEY, batch INTEGER NOT NULL, body BLOB NOT NULL)",
		fmt.Sprintf("WITH RECURSIVE c(x) AS (SELECT 1 UNION ALL SELECT x+1 FROM c WHERE x < %d) INSERT INTO entries(batch, body) SELECT (x-1)/%d, zeroblob(%d) FROM c",
			batches*rowsPerBatch, rowsPerBatch, bodySize),
	)
}

// waitForSnapshotTempWrite waits until a temporary snapshot file in dir has reached at least
// minimumSize bytes, so a test can act while the copy is running.
func waitForSnapshotTempWrite(t *testing.T, dir, base string, minimumSize int64, finished <-chan struct{}) string {
	t.Helper()
	prefix := "." + base + ".tmp-"
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	deadline := time.NewTimer(coretest.Scale(30 * time.Second))
	defer deadline.Stop()
	for {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("listing %s: %v", dir, err)
		}
		for _, entry := range entries {
			if !strings.HasPrefix(entry.Name(), prefix) {
				continue
			}
			info, err := entry.Info()
			if err == nil && info.Size() >= minimumSize {
				return filepath.Join(dir, entry.Name())
			}
		}
		select {
		case <-finished:
			t.Fatalf("the snapshot and its temporary file in %s finished before the test observed the copy", dir)
		case <-ticker.C:
		case <-deadline.C:
			t.Fatalf("no temporary snapshot file in %s reached %d bytes within the wait budget", dir, minimumSize)
		}
	}
}

// TestSnapshotCopiesRollbackAndWALDatabases checks that snapshots of a rollback-journal database
// and of a WAL database whose commits are only in its -wal keep every committed row in a
// standalone database that passes the integrity check.
func TestSnapshotCopiesRollbackAndWALDatabases(t *testing.T) {
	t.Run("rollback journal", func(t *testing.T) {
		source := filepath.Join(t.TempDir(), "source.db")
		healthyIntegrityDatabase(t, source)
		targetDir, target := snapshotTargetPath(t)
		if err := Snapshot(t.Context(), source, target); err != nil {
			t.Fatalf("Snapshot on a rollback-journal database returned %v", err)
		}
		if got, want := snapshotItems(t, target), []string{"alpha", "beta", "gamma"}; !slices.Equal(got, want) {
			t.Errorf("snapshot rows = %v, want %v", got, want)
		}
		if err := CheckIntegrity(t.Context(), target); err != nil {
			t.Errorf("CheckIntegrity on the snapshot returned %v", err)
		}
		requireNoSnapshotTemp(t, targetDir, filepath.Base(target))
	})

	t.Run("WAL with committed rows only in -wal", func(t *testing.T) {
		source := filepath.Join(t.TempDir(), "source.db")
		_ = createWALIntegrityDatabase(t, source)
		targetDir, target := snapshotTargetPath(t)
		if err := Snapshot(t.Context(), source, target); err != nil {
			t.Fatalf("Snapshot on a WAL database returned %v", err)
		}
		if got, want := snapshotItems(t, target), []string{"alpha", "beta", "gamma"}; !slices.Equal(got, want) {
			t.Errorf("snapshot rows = %v, want %v", got, want)
		}
		if err := CheckIntegrity(t.Context(), target); err != nil {
			t.Errorf("CheckIntegrity on the WAL snapshot returned %v", err)
		}
		requireNoSnapshotTemp(t, targetDir, filepath.Base(target))
	})

	t.Run("explicit default VFS", func(t *testing.T) {
		source := filepath.Join(t.TempDir(), "source.db")
		healthyIntegrityDatabase(t, source)
		targetDir, target := snapshotTargetPath(t)
		if err := Snapshot(t.Context(), source+"?vfs="+defaultVFSName(), target); err != nil {
			t.Fatalf("Snapshot naming the default VFS returned %v", err)
		}
		requireCompleteSnapshot(t, targetDir, target)
	})
}

// TestSnapshotZeroLengthSourceWritesEmptyTarget checks that a zero-length source is never opened
// and produces an empty target atomically while its side files stay untouched.
func TestSnapshotZeroLengthSourceWritesEmptyTarget(t *testing.T) {
	t.Run("writes empty target and preserves source", func(t *testing.T) {
		dir := t.TempDir()
		sourceDir := filepath.Join(dir, "source")
		targetDir := filepath.Join(dir, "target")
		for _, subdir := range []string{sourceDir, targetDir} {
			if err := os.Mkdir(subdir, 0o755); err != nil {
				t.Fatalf("creating %s: %v", subdir, err)
			}
		}
		source := filepath.Join(sourceDir, "empty.db")
		if err := os.WriteFile(source, nil, 0o600); err != nil {
			t.Fatalf("writing the zero-length source: %v", err)
		}
		journal := []byte{0xd9, 0xd5, 0x05, 0xf9, 0x20, 0xa1, 0x63, 0xd7}
		if err := os.WriteFile(source+"-journal", journal, 0o600); err != nil {
			t.Fatalf("writing the hot journal: %v", err)
		}
		target := filepath.Join(targetDir, "snapshot.db")
		if err := os.WriteFile(target, []byte("previous snapshot bytes"), 0o644); err != nil {
			t.Fatalf("writing the previous target: %v", err)
		}
		beforeSource := snapshotIntegrityDirectory(t, sourceDir)
		if err := Snapshot(t.Context(), source, target); err != nil {
			t.Fatalf("Snapshot of a zero-length source returned %v", err)
		}
		info, err := os.Stat(target)
		if err != nil {
			t.Fatalf("statting the snapshot: %v", err)
		}
		if info.Size() != 0 {
			t.Errorf("snapshot of a zero-length source has %d bytes, want 0", info.Size())
		}
		if info.Mode().Perm() != 0o600 {
			t.Errorf("snapshot permission is %o, want 600", info.Mode().Perm())
		}
		requireIntegrityDirectoryUnchanged(t, sourceDir, beforeSource, "")
		if got := readIntegrityFile(t, source+"-journal"); !bytes.Equal(got, journal) {
			t.Error("Snapshot of a zero-length source changed the source -journal")
		}
		if got := readIntegrityFile(t, source); len(got) != 0 {
			t.Errorf("Snapshot gave the zero-length source %d bytes", len(got))
		}
		if entries := snapshotIntegrityDirectory(t, targetDir); len(entries) != 1 {
			t.Errorf("target directory has %d entries after snapshot, want only the target", len(entries))
		}
		requireNoSnapshotTemp(t, targetDir, filepath.Base(target))
		if err := CheckIntegrity(t.Context(), target); err != nil {
			t.Errorf("CheckIntegrity on an empty snapshot returned %v", err)
		}
	})

	t.Run("target parent missing", func(t *testing.T) {
		sourceDir := t.TempDir()
		source := filepath.Join(sourceDir, "empty.db")
		if err := os.WriteFile(source, nil, 0o600); err != nil {
			t.Fatalf("writing the zero-length source: %v", err)
		}
		beforeSource := snapshotIntegrityDirectory(t, sourceDir)
		root := t.TempDir()
		target := filepath.Join(root, "missing-parent", "snapshot.db")
		err := Snapshot(t.Context(), source, target)
		if err == nil {
			t.Fatal("Snapshot of a zero-length source into a missing parent returned nil")
		}
		requireNoSentinel(t, err)
		if !strings.Contains(err.Error(), target) {
			t.Errorf("error %v does not name the target %s", err, target)
		}
		if _, statErr := os.Stat(filepath.Dir(target)); !errors.Is(statErr, fs.ErrNotExist) {
			t.Errorf("the missing parent directory exists or could not be statted: %v", statErr)
		}
		if entries, readErr := os.ReadDir(root); readErr != nil || len(entries) != 0 {
			t.Errorf("target root has %d entries after the failed call (err %v), want 0", len(entries), readErr)
		}
		requireIntegrityDirectoryUnchanged(t, sourceDir, beforeSource, "")
	})

	t.Run("refuses source target and directory", func(t *testing.T) {
		sourceDir := t.TempDir()
		source := filepath.Join(sourceDir, "empty.db")
		if err := os.WriteFile(source, nil, 0o600); err != nil {
			t.Fatalf("writing the zero-length source: %v", err)
		}
		targetDir := filepath.Join(sourceDir, "outdir")
		if err := os.Mkdir(targetDir, 0o755); err != nil {
			t.Fatalf("creating the target directory: %v", err)
		}
		beforeSource := snapshotIntegrityDirectory(t, sourceDir)
		for _, call := range []struct{ name, target string }{
			{"source itself", source},
			{"directory", targetDir},
		} {
			err := Snapshot(t.Context(), source, call.target)
			if err == nil {
				t.Fatalf("Snapshot with target %s returned nil", call.name)
			}
			requireNoSentinel(t, err)
			if !strings.Contains(err.Error(), call.target) {
				t.Errorf("error %v does not name the target %s", err, call.target)
			}
		}
		requireIntegrityDirectoryUnchanged(t, sourceDir, beforeSource, "")
		if entries, readErr := os.ReadDir(targetDir); readErr != nil || len(entries) != 0 {
			t.Errorf("target directory has %d entries after refusal (err %v), want 0", len(entries), readErr)
		}
		if got := readIntegrityFile(t, source); len(got) != 0 {
			t.Errorf("Snapshot gave the zero-length source %d bytes", len(got))
		}
	})

	t.Run("ended context", func(t *testing.T) {
		sourceDir := t.TempDir()
		source := filepath.Join(sourceDir, "empty.db")
		if err := os.WriteFile(source, nil, 0o600); err != nil {
			t.Fatalf("writing the zero-length source: %v", err)
		}
		targetDir, target := snapshotTargetPath(t)
		old := []byte("keep this target content")
		if err := os.WriteFile(target, old, 0o600); err != nil {
			t.Fatalf("writing the existing target: %v", err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		err := Snapshot(ctx, source, target)
		if !errors.Is(err, context.Canceled) {
			t.Errorf("Snapshot of a zero-length source with a canceled context returned %v, want context.Canceled", err)
		}
		requireNoSentinel(t, err)
		if got := readIntegrityFile(t, target); !bytes.Equal(got, old) {
			t.Error("Snapshot of a zero-length source with a canceled context changed the existing target")
		}
		requireNoSnapshotTemp(t, targetDir, filepath.Base(target))
	})
}

func requireSnapshotRefusesShortSource(t *testing.T, want error, data []byte, sideName string, sideData []byte) {
	t.Helper()
	root := t.TempDir()
	sourceDir := filepath.Join(root, "source")
	targetDir := filepath.Join(root, "target")
	for _, dir := range []string{sourceDir, targetDir} {
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatalf("creating %s: %v", dir, err)
		}
	}
	source := filepath.Join(sourceDir, "short.db")
	if err := os.WriteFile(source, data, 0o600); err != nil {
		t.Fatalf("writing %s: %v", source, err)
	}
	if sideName != "" {
		if err := os.WriteFile(source+sideName, sideData, 0o600); err != nil {
			t.Fatalf("writing %s: %v", source+sideName, err)
		}
	}
	target := filepath.Join(targetDir, "snapshot.db")
	old := []byte("existing target bytes")
	if err := os.WriteFile(target, old, 0o600); err != nil {
		t.Fatalf("writing the existing target: %v", err)
	}
	before := snapshotIntegrityDirectory(t, sourceDir)
	err := Snapshot(t.Context(), source, target)
	requireOnlySentinel(t, err, want)
	if !strings.Contains(err.Error(), source) {
		t.Errorf("error %v does not name the database path %s", err, source)
	}
	var sqliteErr *moderncsqlite.Error
	if errors.As(err, &sqliteErr) {
		t.Errorf("error %v carries a *moderncsqlite.Error; a short file is rejected before SQLite opens it", err)
	}
	requireIntegrityDirectoryUnchanged(t, sourceDir, before, "")
	if after := readIntegrityFile(t, source); !bytes.Equal(after, data) {
		t.Error("Snapshot changed the bytes of a short source")
	}
	if sideName != "" {
		if after := readIntegrityFile(t, source+sideName); !bytes.Equal(after, sideData) {
			t.Errorf("Snapshot changed the %s beside a short source", sideName)
		}
	}
	if after := readIntegrityFile(t, target); !bytes.Equal(after, old) {
		t.Error("Snapshot of a short source changed the existing target")
	}
	requireNoSnapshotTemp(t, targetDir, filepath.Base(target))
}

// TestSnapshotShortFileSource checks that a non-empty source shorter than the SQLite header
// reports ErrCorrupt before SQLite opens it, that a hot journal beside it reports ErrHotJournal
// first, leaves side files and the target untouched and creates no temporary file, while 100
// bytes still reaches SQLite.
func TestSnapshotShortFileSource(t *testing.T) {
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
			requireSnapshotRefusesShortSource(t, ErrCorrupt, c.data, "", nil)
		})
	}

	t.Run("non-empty -wal", func(t *testing.T) {
		requireSnapshotRefusesShortSource(t, ErrCorrupt, bytes.Repeat([]byte{0x5a}, 50), "-wal", []byte("non-empty wal bytes"))
	})

	t.Run("hot -journal", func(t *testing.T) {
		journal := []byte{0xd9, 0xd5, 0x05, 0xf9, 0x20, 0xa1, 0x63, 0xd7}
		requireSnapshotRefusesShortSource(t, ErrHotJournal, bytes.Repeat([]byte{0x5a}, 50), "-journal", journal)
	})

	t.Run("100-byte boundary", func(t *testing.T) {
		dir := t.TempDir()
		source := filepath.Join(dir, "plain.db")
		data := bytes.Repeat([]byte("x"), 100)
		if err := os.WriteFile(source, data, 0o600); err != nil {
			t.Fatalf("writing %s: %v", source, err)
		}
		before := snapshotIntegrityDirectory(t, dir)
		targetDir, target := snapshotTargetPath(t)
		old := []byte("existing target bytes")
		if err := os.WriteFile(target, old, 0o600); err != nil {
			t.Fatalf("writing the existing target: %v", err)
		}
		err := Snapshot(t.Context(), source, target)
		requireOnlySentinel(t, err, ErrCorrupt)
		var sqliteErr *moderncsqlite.Error
		if !errors.As(err, &sqliteErr) {
			t.Errorf("error %v does not carry a *moderncsqlite.Error; a 100-byte file reaches SQLite", err)
		} else if sqliteErr.Code() != sqlite3.SQLITE_NOTADB {
			t.Errorf("SQLite error code is %d, want SQLITE_NOTADB (%d)", sqliteErr.Code(), sqlite3.SQLITE_NOTADB)
		}
		requireIntegrityDirectoryUnchanged(t, dir, before, "")
		if after := readIntegrityFile(t, source); !bytes.Equal(after, data) {
			t.Error("Snapshot changed the bytes of a 100-byte source")
		}
		if after := readIntegrityFile(t, target); !bytes.Equal(after, old) {
			t.Error("Snapshot of a 100-byte non-SQLite file changed the existing target")
		}
		requireNoSnapshotTemp(t, targetDir, filepath.Base(target))
	})

	t.Run("short source without read permission", func(t *testing.T) {
		dir := t.TempDir()
		source := filepath.Join(dir, "short.db")
		if err := os.WriteFile(source, bytes.Repeat([]byte{0x5a}, 50), 0o600); err != nil {
			t.Fatalf("writing %s: %v", source, err)
		}
		if err := os.Chmod(source, 0o000); err != nil {
			t.Fatalf("removing read permission from %s: %v", source, err)
		}
		t.Cleanup(func() { _ = os.Chmod(source, 0o600) })
		if file, err := os.Open(source); err == nil {
			_ = file.Close()
			t.Skip("this process can read a file without read permission")
		}
		targetDir, target := snapshotTargetPath(t)
		old := []byte("existing target bytes")
		if err := os.WriteFile(target, old, 0o600); err != nil {
			t.Fatalf("writing the existing target: %v", err)
		}
		err := Snapshot(t.Context(), source, target)
		requireOnlySentinel(t, err, ErrUnreadable)
		if !strings.Contains(err.Error(), source) {
			t.Errorf("error %v does not name the unreadable path %s", err, source)
		}
		if after := readIntegrityFile(t, target); !bytes.Equal(after, old) {
			t.Error("Snapshot of an unreadable short source changed the existing target")
		}
		requireNoSnapshotTemp(t, targetDir, filepath.Base(target))
	})
}

// TestSnapshotUnsupportedFileFormat checks that a source whose SQLite format is unsupported
// reports ErrCorrupt with the driver error in the chain, changes no source byte and keeps an
// existing target.
func TestSnapshotUnsupportedFileFormat(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "format.db")
	healthyIntegrityDatabase(t, source)
	writeSchemaFormat(t, source, 5)
	before := snapshotIntegrityDirectory(t, dir)
	dataBefore := readIntegrityFile(t, source)
	targetDir, target := snapshotTargetPath(t)
	old := []byte("existing target content")
	if err := os.WriteFile(target, old, 0o600); err != nil {
		t.Fatalf("writing the existing target: %v", err)
	}
	err := Snapshot(t.Context(), source, target)
	requireOnlySentinel(t, err, ErrCorrupt)
	if !strings.Contains(err.Error(), source) {
		t.Errorf("error %v does not name the database path %s", err, source)
	}
	var sqliteErr *moderncsqlite.Error
	if !errors.As(err, &sqliteErr) {
		t.Errorf("error %v does not carry a *moderncsqlite.Error", err)
	} else if sqliteErr.Code()&0xff != sqlite3.SQLITE_ERROR {
		t.Errorf("SQLite primary error code is %d, want SQLITE_ERROR (%d)", sqliteErr.Code()&0xff, sqlite3.SQLITE_ERROR)
	}
	requireIntegrityDirectoryUnchanged(t, dir, before, "")
	if after := readIntegrityFile(t, source); !bytes.Equal(after, dataBefore) {
		t.Error("Snapshot changed the bytes of a database with an unsupported format")
	}
	if after := readIntegrityFile(t, target); !bytes.Equal(after, old) {
		t.Error("Snapshot of a database with an unsupported format changed the existing target")
	}
	requireNoSnapshotTemp(t, targetDir, filepath.Base(target))
}

// TestSnapshotZeroLengthSourceWithWAL checks that a zero-length source beside a non-empty -wal,
// with or without a hot -journal, reports ErrCorrupt, leaves its side files unchanged and writes
// nothing.
func TestSnapshotZeroLengthSourceWithWAL(t *testing.T) {
	for _, withJournal := range []bool{false, true} {
		name := "non-empty -wal"
		if withJournal {
			name = "non-empty -wal and hot -journal"
		}
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			sourceDir := filepath.Join(root, "source")
			targetDir := filepath.Join(root, "target")
			for _, dir := range []string{sourceDir, targetDir} {
				if err := os.Mkdir(dir, 0o755); err != nil {
					t.Fatalf("creating %s: %v", dir, err)
				}
			}
			source := filepath.Join(sourceDir, "empty.db")
			if err := os.WriteFile(source, nil, 0o600); err != nil {
				t.Fatalf("writing the zero-length source: %v", err)
			}
			wal := []byte("non-empty wal bytes")
			if err := os.WriteFile(source+"-wal", wal, 0o600); err != nil {
				t.Fatalf("writing the -wal file: %v", err)
			}
			var journal []byte
			if withJournal {
				journal = []byte{0xd9, 0xd5, 0x05, 0xf9, 0x20, 0xa1, 0x63, 0xd7}
				if err := os.WriteFile(source+"-journal", journal, 0o600); err != nil {
					t.Fatalf("writing the hot journal: %v", err)
				}
			}
			target := filepath.Join(targetDir, "snapshot.db")
			old := []byte("previous snapshot bytes")
			if err := os.WriteFile(target, old, 0o644); err != nil {
				t.Fatalf("writing the previous target: %v", err)
			}
			beforeSource := snapshotIntegrityDirectory(t, sourceDir)
			err := Snapshot(t.Context(), source, target)
			requireOnlySentinel(t, err, ErrCorrupt)
			if !strings.Contains(err.Error(), source) {
				t.Errorf("error %v does not name the database path %s", err, source)
			}
			requireIntegrityDirectoryUnchanged(t, sourceDir, beforeSource, "")
			if got := readIntegrityFile(t, source+"-wal"); !bytes.Equal(got, wal) {
				t.Error("Snapshot changed the -wal beside a zero-length source")
			}
			if withJournal {
				if got := readIntegrityFile(t, source+"-journal"); !bytes.Equal(got, journal) {
					t.Error("Snapshot changed the -journal beside a zero-length source")
				}
			}
			if got := readIntegrityFile(t, source); len(got) != 0 {
				t.Errorf("Snapshot gave the zero-length source %d bytes", len(got))
			}
			if got := readIntegrityFile(t, target); !bytes.Equal(got, old) {
				t.Error("Snapshot of a zero-length source beside a -wal changed the existing target")
			}
			requireNoSnapshotTemp(t, targetDir, filepath.Base(target))
			if entries := snapshotIntegrityDirectory(t, targetDir); len(entries) != 1 {
				t.Errorf("target directory has %d entries after the refusal, want only the target", len(entries))
			}
		})
	}
}

// TestSnapshotZeroLengthSideFileVariants checks that an empty -wal, a -wal that is a directory, a
// -wal that is a symbolic link to a non-empty file and a -journal alone leave a zero-length source
// producing an empty target with its directory unchanged.
func TestSnapshotZeroLengthSideFileVariants(t *testing.T) {
	cases := []struct {
		name  string
		setup func(t *testing.T, root, source string) func()
	}{
		{"zero-length -wal", func(t *testing.T, root, source string) func() {
			if err := os.WriteFile(source+"-wal", nil, 0o600); err != nil {
				t.Fatalf("writing the empty -wal: %v", err)
			}
			return func() {
				if got := readIntegrityFile(t, source+"-wal"); len(got) != 0 {
					t.Errorf("the -wal gained %d bytes", len(got))
				}
			}
		}},
		{"-wal is a directory", func(t *testing.T, root, source string) func() {
			if err := os.Mkdir(source+"-wal", 0o755); err != nil {
				t.Fatalf("creating the -wal directory: %v", err)
			}
			return func() {}
		}},
		{"-wal is a symbolic link to a non-empty file", func(t *testing.T, root, source string) func() {
			target := filepath.Join(root, "other-wal")
			contents := []byte("non-empty wal target bytes")
			if err := os.WriteFile(target, contents, 0o600); err != nil {
				t.Fatalf("writing %s: %v", target, err)
			}
			if err := os.Symlink(target, source+"-wal"); err != nil {
				t.Skipf("creating a symbolic link is unsupported: %v", err)
			}
			return func() {
				if got := readIntegrityFile(t, target); !bytes.Equal(got, contents) {
					t.Error("Snapshot changed the file the -wal links to")
				}
			}
		}},
		{"-journal alone", func(t *testing.T, root, source string) func() {
			journal := []byte{0xd9, 0xd5, 0x05, 0xf9, 0x20, 0xa1, 0x63, 0xd7}
			if err := os.WriteFile(source+"-journal", journal, 0o600); err != nil {
				t.Fatalf("writing the hot journal: %v", err)
			}
			return func() {
				if got := readIntegrityFile(t, source+"-journal"); !bytes.Equal(got, journal) {
					t.Error("Snapshot changed the -journal")
				}
			}
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			sourceDir := filepath.Join(root, "source")
			if err := os.Mkdir(sourceDir, 0o755); err != nil {
				t.Fatalf("creating %s: %v", sourceDir, err)
			}
			source := filepath.Join(sourceDir, "empty.db")
			if err := os.WriteFile(source, nil, 0o600); err != nil {
				t.Fatalf("writing the zero-length source: %v", err)
			}
			verify := c.setup(t, root, source)
			beforeSource := snapshotIntegrityDirectory(t, sourceDir)
			targetDir, target := snapshotTargetPath(t)
			old := []byte("previous snapshot bytes")
			if err := os.WriteFile(target, old, 0o644); err != nil {
				t.Fatalf("writing the previous target: %v", err)
			}
			if err := Snapshot(t.Context(), source, target); err != nil {
				t.Fatalf("Snapshot of a zero-length source returned %v", err)
			}
			info, err := os.Stat(target)
			if err != nil {
				t.Fatalf("statting the snapshot: %v", err)
			}
			if info.Size() != 0 {
				t.Errorf("snapshot of a zero-length source has %d bytes, want 0", info.Size())
			}
			if info.Mode().Perm() != 0o600 {
				t.Errorf("snapshot permission is %o, want 600", info.Mode().Perm())
			}
			requireIntegrityDirectoryUnchanged(t, sourceDir, beforeSource, "")
			if got := readIntegrityFile(t, source); len(got) != 0 {
				t.Errorf("Snapshot gave the zero-length source %d bytes", len(got))
			}
			requireNoSnapshotTemp(t, targetDir, filepath.Base(target))
			if entries := snapshotIntegrityDirectory(t, targetDir); len(entries) != 1 {
				t.Errorf("target directory has %d entries after snapshot, want only the target", len(entries))
			}
			verify()
		})
	}
}

// TestSnapshotIsConsistentUnderWrites checks that a snapshot taken while WAL transactions commit
// holds only complete committed batches and no row of an uncommitted transaction.
func TestSnapshotIsConsistentUnderWrites(t *testing.T) {
	t.Run("concurrent committed writer", func(t *testing.T) {
		const (
			rowsPerBatch = 10
			maxBatches   = 500
		)
		source := filepath.Join(t.TempDir(), "source.db")
		pool := openIntegrityFixture(t, source)
		for _, statement := range []string{
			"PRAGMA journal_mode = WAL",
			"PRAGMA wal_autocheckpoint = 0",
			"CREATE TABLE entries (id INTEGER PRIMARY KEY, batch INTEGER NOT NULL, body BLOB NOT NULL)",
		} {
			if _, err := pool.Exec(statement); err != nil {
				t.Fatalf("running %q on %s: %v", statement, source, err)
			}
		}
		started := make(chan struct{})
		stop := make(chan struct{})
		var stopOnce sync.Once
		stopWriter := func() { stopOnce.Do(func() { close(stop) }) }
		finished := make(chan struct{})
		writerErr := make(chan error, 1)
		go func() {
			defer close(finished)
			for batch := 0; batch < maxBatches; batch++ {
				select {
				case <-stop:
					writerErr <- nil
					return
				default:
				}
				tx, err := pool.Begin()
				if err != nil {
					writerErr <- fmt.Errorf("beginning batch %d: %w", batch, err)
					return
				}
				for row := 0; row < rowsPerBatch; row++ {
					if _, err := tx.Exec("INSERT INTO entries (batch, body) VALUES (?, zeroblob(4096))", batch); err != nil {
						_ = tx.Rollback()
						writerErr <- fmt.Errorf("writing row %d of batch %d: %w", row, batch, err)
						return
					}
				}
				if err := tx.Commit(); err != nil {
					writerErr <- fmt.Errorf("committing batch %d: %w", batch, err)
					return
				}
				if batch == 0 {
					close(started)
				}
			}
			writerErr <- nil
		}()
		t.Cleanup(func() {
			stopWriter()
			<-finished
		})
		select {
		case <-started:
		case <-finished:
			if err := <-writerErr; err != nil {
				t.Fatalf("the writer failed before its first commit: %v", err)
			}
			t.Fatal("the writer exited before committing its first batch")
		case <-time.After(coretest.Scale(10 * time.Second)):
			t.Fatal("the writer did not commit its first batch within the wait budget")
		}
		targetDir, target := snapshotTargetPath(t)
		ctx, cancel := context.WithTimeout(t.Context(), coretest.Scale(15*time.Second))
		defer cancel()
		if err := Snapshot(ctx, source, target); err != nil {
			t.Fatalf("Snapshot during concurrent writes returned %v", err)
		}
		stopWriter()
		<-finished
		if err := <-writerErr; err != nil {
			t.Fatalf("the writer failed: %v", err)
		}
		total := snapshotQueryInt(t, target, "SELECT count(*) FROM entries")
		if total == 0 || total%rowsPerBatch != 0 {
			t.Errorf("snapshot has %d rows, want a positive multiple of %d", total, rowsPerBatch)
		}
		batches := snapshotBatchCounts(t, target)
		if len(batches) != total/rowsPerBatch {
			t.Errorf("snapshot has %d batches for %d rows, want %d", len(batches), total, total/rowsPerBatch)
		}
		for batch, count := range batches {
			if count != rowsPerBatch {
				t.Errorf("snapshot batch %d has %d rows, want %d", batch, count, rowsPerBatch)
			}
		}
		requireNoSnapshotTemp(t, targetDir, filepath.Base(target))
	})

	t.Run("uncommitted transaction", func(t *testing.T) {
		source := filepath.Join(t.TempDir(), "source.db")
		pool := openIntegrityFixture(t, source)
		for _, statement := range []string{
			"PRAGMA journal_mode = WAL",
			"PRAGMA wal_autocheckpoint = 0",
			"CREATE TABLE entries (id INTEGER PRIMARY KEY, name TEXT NOT NULL)",
		} {
			if _, err := pool.Exec(statement); err != nil {
				t.Fatalf("running %q on %s: %v", statement, source, err)
			}
		}
		for _, name := range []string{"committed-1", "committed-2", "committed-3", "committed-4"} {
			if _, err := pool.Exec("INSERT INTO entries (name) VALUES (?)", name); err != nil {
				t.Fatalf("inserting %s: %v", name, err)
			}
		}
		tx, err := pool.Begin()
		if err != nil {
			t.Fatalf("beginning the uncommitted transaction: %v", err)
		}
		defer func() { _ = tx.Rollback() }()
		for _, name := range []string{"pending-1", "pending-2", "pending-3"} {
			if _, err := tx.Exec("INSERT INTO entries (name) VALUES (?)", name); err != nil {
				t.Fatalf("inserting %s in the open transaction: %v", name, err)
			}
		}
		targetDir, target := snapshotTargetPath(t)
		ctx, cancel := context.WithTimeout(t.Context(), coretest.Scale(15*time.Second))
		defer cancel()
		if err := Snapshot(ctx, source, target); err != nil {
			t.Fatalf("Snapshot with an uncommitted transaction open returned %v", err)
		}
		if got := snapshotQueryInt(t, target, "SELECT count(*) FROM entries"); got != 4 {
			t.Errorf("snapshot has %d rows, want the 4 committed rows", got)
		}
		if got := snapshotQueryInt(t, target, "SELECT count(*) FROM entries WHERE name LIKE 'pending-%'"); got != 0 {
			t.Errorf("snapshot has %d uncommitted rows, want 0", got)
		}
		if err := CheckIntegrity(t.Context(), target); err != nil {
			t.Errorf("CheckIntegrity on the snapshot returned %v", err)
		}
		requireNoSnapshotTemp(t, targetDir, filepath.Base(target))
	})
}

// TestSnapshotRollbackJournalWriterWaitsForCopy checks that a rollback-journal snapshot holds its
// read lock for the whole copy: a writer's commit gets busy while the copy runs, the snapshot
// holds only committed data, and the commit succeeds once the snapshot returns.
func TestSnapshotRollbackJournalWriterWaitsForCopy(t *testing.T) {
	const (
		rowsPerBatch = 10
		batches      = 600
		bodySize     = 8192
	)
	source := filepath.Join(t.TempDir(), "source.db")
	createSnapshotBatchesDatabase(t, source, batches, rowsPerBatch, bodySize)

	writer := openIntegrityFixture(t, source)
	writer.SetMaxOpenConns(1)
	conn, err := writer.Conn(t.Context())
	if err != nil {
		t.Fatalf("taking the writer connection: %v", err)
	}
	defer func() { _ = conn.Close() }()
	if _, err := conn.ExecContext(t.Context(), "PRAGMA busy_timeout = 0"); err != nil {
		t.Fatalf("setting the writer's busy timeout: %v", err)
	}
	if _, err := conn.ExecContext(t.Context(), "BEGIN IMMEDIATE"); err != nil {
		t.Fatalf("beginning the writer transaction: %v", err)
	}
	for row := 0; row < rowsPerBatch; row++ {
		if _, err := conn.ExecContext(t.Context(), "INSERT INTO entries (batch, body) VALUES (?, zeroblob(?))", batches, bodySize); err != nil {
			t.Fatalf("writing row %d of the pending batch: %v", row, err)
		}
	}

	targetDir, target := snapshotTargetPath(t)
	result := make(chan error, 1)
	finished := make(chan struct{})
	go func() {
		result <- Snapshot(t.Context(), source, target)
		close(finished)
	}()
	waitForSnapshotTempWrite(t, targetDir, filepath.Base(target), 1, finished)

	if _, err := conn.ExecContext(t.Context(), "COMMIT"); err == nil {
		t.Fatal("the writer committed while the rollback-journal snapshot still held its read lock")
	} else {
		var sqliteErr *moderncsqlite.Error
		if !errors.As(err, &sqliteErr) || sqliteErr.Code() != sqlite3.SQLITE_BUSY {
			t.Fatalf("the writer commit during the rollback-journal snapshot returned %v, want SQLITE_BUSY", err)
		}
	}

	select {
	case err := <-result:
		if err != nil {
			t.Fatalf("Snapshot during a concurrent rollback-journal writer returned %v", err)
		}
	case <-time.After(coretest.Scale(30 * time.Second)):
		t.Fatal("Snapshot did not return within the wait budget")
	}
	counts := snapshotBatchCounts(t, target)
	if len(counts) != batches {
		t.Errorf("snapshot has %d batches, want the %d committed batches", len(counts), batches)
	}
	for batch, count := range counts {
		if count != rowsPerBatch {
			t.Errorf("snapshot batch %d has %d rows, want %d", batch, count, rowsPerBatch)
		}
	}
	if _, err := conn.ExecContext(t.Context(), "COMMIT"); err != nil {
		t.Fatalf("the writer commit after the snapshot returned %v", err)
	}
	if got := snapshotQueryInt(t, source, "SELECT count(*) FROM entries"); got != (batches+1)*rowsPerBatch {
		t.Errorf("the source has %d rows after the writer committed, want %d", got, (batches+1)*rowsPerBatch)
	}
	requireNoSnapshotTemp(t, targetDir, filepath.Base(target))
	if err := CheckIntegrity(t.Context(), target); err != nil {
		t.Errorf("CheckIntegrity on the rollback-journal snapshot returned %v", err)
	}
}

// TestSnapshotCanceledDuringCopy checks that canceling the context while VACUUM INTO writes the
// temporary file stops the copy promptly with the context's error, keeps an existing target and
// leaves no temporary file or descriptor behind.
func TestSnapshotCanceledDuringCopy(t *testing.T) {
	const (
		rowsPerBatch       = 10
		batches            = 600
		bodySize           = 8192
		growthLimit  int64 = 8 << 20
	)
	source := filepath.Join(t.TempDir(), "source.db")
	createSnapshotBatchesDatabase(t, source, batches, rowsPerBatch, bodySize)
	sourceBefore := readIntegrityFile(t, source)

	targetDir, target := snapshotTargetPath(t)
	old := []byte("existing snapshot target")
	if err := os.WriteFile(target, old, 0o600); err != nil {
		t.Fatalf("writing the existing target: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	result := make(chan error, 1)
	finished := make(chan struct{})
	go func() {
		result <- Snapshot(ctx, source, target)
		close(finished)
	}()
	tempPath := waitForSnapshotTempWrite(t, targetDir, filepath.Base(target), 1<<20, finished)
	info, err := os.Stat(tempPath)
	if err != nil {
		t.Fatalf("statting the temporary file %s before cancellation: %v", tempPath, err)
	}
	initialSize := info.Size()
	cancel()

	// Once canceled, the copy must stop writing.
	largestSize := initialSize
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	deadline := time.NewTimer(coretest.Scale(30 * time.Second))
	defer deadline.Stop()
waitLoop:
	for {
		select {
		case <-finished:
			break waitLoop
		case <-ticker.C:
			stat, statErr := os.Stat(tempPath)
			if statErr != nil {
				continue
			}
			if stat.Size() > largestSize {
				largestSize = stat.Size()
			}
		case <-deadline.C:
			t.Fatal("Snapshot did not return after its context was canceled")
		}
	}
	t.Logf("temporary file size after cancellation: %d -> %d bytes", initialSize, largestSize)
	resultErr := <-result
	if !errors.Is(resultErr, context.Canceled) {
		t.Fatalf("Snapshot canceled mid-copy returned %v, want context.Canceled", resultErr)
	}
	requireNoSentinel(t, resultErr)
	if !strings.Contains(resultErr.Error(), source) {
		t.Errorf("error %v does not name the source path %s", resultErr, source)
	}
	if largestSize-initialSize > growthLimit {
		t.Errorf("the temporary file grew by %d bytes from %d after cancellation, past the %d-byte limit: the canceled copy kept writing",
			largestSize-initialSize, initialSize, growthLimit)
	}
	if got := readIntegrityFile(t, target); !bytes.Equal(got, old) {
		t.Error("Snapshot canceled mid-copy changed the existing target")
	}
	requireNoSnapshotTemp(t, targetDir, filepath.Base(target))
	if entries := snapshotIntegrityDirectory(t, targetDir); len(entries) != 1 {
		t.Errorf("target directory has %d entries after cancellation, want only the target", len(entries))
	}
	if got := readIntegrityFile(t, source); !bytes.Equal(got, sourceBefore) {
		t.Error("Snapshot canceled mid-copy changed the source database")
	}
	requireNoDescriptorFor(t, source, source+"-wal", source+"-shm", source+"-journal", target)
}

func requireCompleteSnapshot(t *testing.T, dir, target string) {
	t.Helper()
	if got, want := snapshotItems(t, target), []string{"alpha", "beta", "gamma"}; !slices.Equal(got, want) {
		t.Errorf("snapshot rows = %v, want %v", got, want)
	}
	if err := CheckIntegrity(t.Context(), target); err != nil {
		t.Errorf("CheckIntegrity on the snapshot returned %v", err)
	}
	requireNoSnapshotTemp(t, dir, filepath.Base(target))
}

// TestSnapshotConcurrentCallsAreIndependent checks that concurrent snapshots to different targets
// all succeed and concurrent snapshots to one target each install a complete snapshot.
func TestSnapshotConcurrentCallsAreIndependent(t *testing.T) {
	t.Run("different targets", func(t *testing.T) {
		source := filepath.Join(t.TempDir(), "source.db")
		healthyIntegrityDatabase(t, source)
		dirA, targetA := snapshotTargetPath(t)
		dirB, targetB := snapshotTargetPath(t)
		ctx := t.Context()
		results := make(chan error, 2)
		go func() { results <- Snapshot(ctx, source, targetA) }()
		go func() { results <- Snapshot(ctx, source, targetB) }()
		for i := 0; i < 2; i++ {
			if err := <-results; err != nil {
				t.Errorf("concurrent Snapshot returned %v", err)
			}
		}
		requireCompleteSnapshot(t, dirA, targetA)
		requireCompleteSnapshot(t, dirB, targetB)
	})

	t.Run("same target", func(t *testing.T) {
		source := filepath.Join(t.TempDir(), "source.db")
		healthyIntegrityDatabase(t, source)
		dir, target := snapshotTargetPath(t)
		const calls = 4
		ctx := t.Context()
		results := make(chan error, calls)
		for i := 0; i < calls; i++ {
			go func() { results <- Snapshot(ctx, source, target) }()
		}
		for i := 0; i < calls; i++ {
			if err := <-results; err != nil {
				t.Errorf("concurrent Snapshot returned %v", err)
			}
		}
		requireCompleteSnapshot(t, dir, target)
	})
}

// TestSnapshotReplacesTargetAndPreservesItOnFailure checks that a successful snapshot replaces an
// existing target, while an ended context or missing parent leaves no temporary file and an
// existing target keeps its bytes.
func TestSnapshotReplacesTargetAndPreservesItOnFailure(t *testing.T) {
	t.Run("replaces existing target", func(t *testing.T) {
		source := filepath.Join(t.TempDir(), "source.db")
		healthyIntegrityDatabase(t, source)
		targetDir, target := snapshotTargetPath(t)
		if err := os.WriteFile(target, []byte("previous snapshot bytes"), 0o644); err != nil {
			t.Fatalf("writing the previous target: %v", err)
		}
		if err := Snapshot(t.Context(), source, target); err != nil {
			t.Fatalf("Snapshot over an existing target returned %v", err)
		}
		if got, want := snapshotItems(t, target), []string{"alpha", "beta", "gamma"}; !slices.Equal(got, want) {
			t.Errorf("snapshot rows = %v, want %v", got, want)
		}
		requireNoSnapshotTemp(t, targetDir, filepath.Base(target))
		if entries := snapshotIntegrityDirectory(t, targetDir); len(entries) != 1 {
			t.Errorf("target directory has %d entries after snapshot, want only the target", len(entries))
		}
		info, err := os.Stat(target)
		if err != nil {
			t.Fatalf("statting the snapshot target: %v", err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Errorf("snapshot permission is %o, want 600", info.Mode().Perm())
		}
	})

	t.Run("ended context", func(t *testing.T) {
		source := filepath.Join(t.TempDir(), "source.db")
		healthyIntegrityDatabase(t, source)
		targetDir, target := snapshotTargetPath(t)
		old := []byte("keep this target content")
		if err := os.WriteFile(target, old, 0o600); err != nil {
			t.Fatalf("writing the existing target: %v", err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		err := Snapshot(ctx, source, target)
		if !errors.Is(err, context.Canceled) {
			t.Errorf("Snapshot with a canceled context returned %v, want context.Canceled", err)
		}
		requireNoSentinel(t, err)
		if got := readIntegrityFile(t, target); !bytes.Equal(got, old) {
			t.Error("Snapshot with a canceled context changed the existing target")
		}
		requireNoSnapshotTemp(t, targetDir, filepath.Base(target))

		deadlineCtx, cancelDeadline := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
		defer cancelDeadline()
		err = Snapshot(deadlineCtx, source, target)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("Snapshot with an expired deadline returned %v, want context.DeadlineExceeded", err)
		}
		requireNoSentinel(t, err)
		if got := readIntegrityFile(t, target); !bytes.Equal(got, old) {
			t.Error("Snapshot with an expired deadline changed the existing target")
		}
		requireNoSnapshotTemp(t, targetDir, filepath.Base(target))
	})

	t.Run("target parent missing", func(t *testing.T) {
		sourceDir := t.TempDir()
		source := filepath.Join(sourceDir, "source.db")
		healthyIntegrityDatabase(t, source)
		beforeDir := snapshotIntegrityDirectory(t, sourceDir)
		beforeBytes := readIntegrityFile(t, source)
		root := t.TempDir()
		target := filepath.Join(root, "missing-parent", "snapshot.db")
		err := Snapshot(t.Context(), source, target)
		if err == nil {
			t.Fatal("Snapshot into a missing parent directory returned nil")
		}
		requireNoSentinel(t, err)
		if !strings.Contains(err.Error(), target) {
			t.Errorf("error %v does not name the target %s", err, target)
		}
		if _, statErr := os.Stat(filepath.Dir(target)); !errors.Is(statErr, fs.ErrNotExist) {
			t.Errorf("the missing parent directory exists or could not be statted: %v", statErr)
		}
		if entries, readErr := os.ReadDir(root); readErr != nil || len(entries) != 0 {
			t.Errorf("target root has %d entries after the failed call (err %v), want 0", len(entries), readErr)
		}
		requireIntegrityDirectoryUnchanged(t, sourceDir, beforeDir, "")
		if got := readIntegrityFile(t, source); !bytes.Equal(got, beforeBytes) {
			t.Error("Snapshot into a missing parent changed the source database")
		}
	})
}

// TestSnapshotRefusesDirectoryAndSourceTarget checks that a target that is a directory or the
// source database is refused without a sentinel, without writing, and through any spelling of the
// source path.
func TestSnapshotRefusesDirectoryAndSourceTarget(t *testing.T) {
	t.Run("target is a directory", func(t *testing.T) {
		dir := t.TempDir()
		source := filepath.Join(dir, "source.db")
		createSnapshotBatchesDatabase(t, source, 200, 10, 8192)
		targetDir := filepath.Join(dir, "outdir")
		if err := os.Mkdir(targetDir, 0o755); err != nil {
			t.Fatalf("creating the target directory: %v", err)
		}
		before := snapshotIntegrityDirectory(t, dir)
		result := make(chan error, 1)
		finished := make(chan struct{})
		go func() {
			result <- Snapshot(t.Context(), source, targetDir)
			close(finished)
		}()
		prefix := "." + filepath.Base(targetDir) + ".tmp-"
		sawTemp := false
		ticker := time.NewTicker(time.Millisecond)
		defer ticker.Stop()
		deadline := time.NewTimer(coretest.Scale(30 * time.Second))
		defer deadline.Stop()
	waitLoop:
		for {
			select {
			case <-finished:
				break waitLoop
			case <-ticker.C:
				entries, readErr := os.ReadDir(dir)
				if readErr != nil {
					t.Fatalf("listing %s: %v", dir, readErr)
				}
				for _, entry := range entries {
					if strings.HasPrefix(entry.Name(), prefix) {
						sawTemp = true
					}
				}
			case <-deadline.C:
				t.Fatal("Snapshot into a directory did not return within the wait budget")
			}
		}
		err := <-result
		if err == nil {
			t.Fatal("Snapshot into a directory returned nil")
		}
		if sawTemp {
			t.Error("Snapshot into a directory created a temporary file in its parent before refusing")
		}
		requireNoSentinel(t, err)
		if !strings.Contains(err.Error(), targetDir) {
			t.Errorf("error %v does not name the target directory %s", err, targetDir)
		}
		requireIntegrityDirectoryUnchanged(t, dir, before, "")
		if entries, readErr := os.ReadDir(targetDir); readErr != nil || len(entries) != 0 {
			t.Errorf("target directory has %d entries after refusal (err %v), want 0", len(entries), readErr)
		}
	})

	t.Run("target is the source path", func(t *testing.T) {
		dir := t.TempDir()
		source := filepath.Join(dir, "same.db")
		healthyIntegrityDatabase(t, source)
		beforeDir := snapshotIntegrityDirectory(t, dir)
		beforeBytes := readIntegrityFile(t, source)
		err := Snapshot(t.Context(), source, source)
		if err == nil {
			t.Fatal("Snapshot with target equal to source returned nil")
		}
		requireNoSentinel(t, err)
		if !strings.Contains(err.Error(), source) {
			t.Errorf("error %v does not name the target %s", err, source)
		}
		requireIntegrityDirectoryUnchanged(t, dir, beforeDir, "")
		if got := readIntegrityFile(t, source); !bytes.Equal(got, beforeBytes) {
			t.Error("Snapshot with target equal to source changed the source")
		}
	})

	t.Run("target is the source through a relative path", func(t *testing.T) {
		dir := t.TempDir()
		source := filepath.Join(dir, "same.db")
		healthyIntegrityDatabase(t, source)
		cwd, err := os.Getwd()
		if err != nil {
			t.Fatalf("reading the working directory: %v", err)
		}
		relative, err := filepath.Rel(cwd, source)
		if err != nil || filepath.IsAbs(relative) {
			t.Skipf("cannot express %s relative to %s: %v", source, cwd, err)
		}
		beforeDir := snapshotIntegrityDirectory(t, dir)
		beforeBytes := readIntegrityFile(t, source)
		for _, call := range []struct {
			name           string
			dsn, targetArg string
		}{
			{"absolute source and relative target", source, relative},
			{"relative source and absolute target", relative, source},
		} {
			err := Snapshot(t.Context(), call.dsn, call.targetArg)
			if err == nil {
				t.Fatalf("Snapshot for %s returned nil", call.name)
			}
			requireNoSentinel(t, err)
		}
		requireIntegrityDirectoryUnchanged(t, dir, beforeDir, "")
		if got := readIntegrityFile(t, source); !bytes.Equal(got, beforeBytes) {
			t.Error("a relative-path refusal changed the source")
		}
	})

	t.Run("target is a symbolic link to the source", func(t *testing.T) {
		dir := t.TempDir()
		source := filepath.Join(dir, "same.db")
		healthyIntegrityDatabase(t, source)
		link := filepath.Join(dir, "link.db")
		if err := os.Symlink(source, link); err != nil {
			t.Skipf("creating a symbolic link is unsupported: %v", err)
		}
		beforeDir := snapshotIntegrityDirectory(t, dir)
		beforeBytes := readIntegrityFile(t, source)
		err := Snapshot(t.Context(), source, link)
		if err == nil {
			t.Fatal("Snapshot to a symbolic link naming the source returned nil")
		}
		requireNoSentinel(t, err)
		requireIntegrityDirectoryUnchanged(t, dir, beforeDir, "")
		if got := readIntegrityFile(t, source); !bytes.Equal(got, beforeBytes) {
			t.Error("Snapshot to a symbolic link naming the source changed the source")
		}
	})

	t.Run("target is a hard link to the source", func(t *testing.T) {
		dir := t.TempDir()
		source := filepath.Join(dir, "same.db")
		healthyIntegrityDatabase(t, source)
		target := filepath.Join(dir, "link.db")
		if err := os.Link(source, target); err != nil {
			t.Skipf("creating a hard link is unsupported: %v", err)
		}
		beforeDir := snapshotIntegrityDirectory(t, dir)
		beforeBytes := readIntegrityFile(t, source)
		err := Snapshot(t.Context(), source, target)
		if err == nil {
			t.Fatal("Snapshot to a hard link of the source returned nil")
		}
		requireNoSentinel(t, err)
		if !strings.Contains(err.Error(), target) {
			t.Errorf("error %v does not name the target %s", err, target)
		}
		requireIntegrityDirectoryUnchanged(t, dir, beforeDir, "")
		if got := readIntegrityFile(t, source); !bytes.Equal(got, beforeBytes) {
			t.Error("Snapshot to a hard link of the source changed the source")
		}
	})

	t.Run("target is a source side file path", func(t *testing.T) {
		for _, suffix := range []string{"-wal", "-journal", "-shm"} {
			t.Run(strings.TrimPrefix(suffix, "-"), func(t *testing.T) {
				dir := t.TempDir()
				source := filepath.Join(dir, "same.db")
				healthyIntegrityDatabase(t, source)
				side := source + suffix
				beforeDir := snapshotIntegrityDirectory(t, dir)
				beforeBytes := readIntegrityFile(t, source)
				err := Snapshot(t.Context(), source, side)
				if err == nil {
					t.Fatalf("Snapshot with target equal to the source side-file path %s returned nil", side)
				}
				requireNoSentinel(t, err)
				if !strings.Contains(err.Error(), side) {
					t.Errorf("error %v does not name the target %s", err, side)
				}
				requireIntegrityDirectoryUnchanged(t, dir, beforeDir, "")
				if got := readIntegrityFile(t, source); !bytes.Equal(got, beforeBytes) {
					t.Error("Snapshot to a source side-file path changed the source")
				}
			})
		}
	})

	t.Run("target is an existing source side file", func(t *testing.T) {
		dir := t.TempDir()
		source := filepath.Join(dir, "same.db")
		healthyIntegrityDatabase(t, source)
		for _, suffix := range []string{"-wal", "-journal", "-shm"} {
			side := source + suffix
			contents := []byte("existing side file bytes")
			if err := os.WriteFile(side, contents, 0o600); err != nil {
				t.Fatalf("writing %s: %v", side, err)
			}
			err := checkSnapshotTarget(source, side)
			if err == nil {
				t.Fatalf("checkSnapshotTarget accepted the source side file %s as a target", side)
			}
			requireNoSentinel(t, err)
			if !strings.Contains(err.Error(), side) {
				t.Errorf("error %v does not name the target %s", err, side)
			}
			if got := readIntegrityFile(t, side); !bytes.Equal(got, contents) {
				t.Error("checkSnapshotTarget changed the existing source side file")
			}
		}
	})

	t.Run("target is a symbolic link to a source side file", func(t *testing.T) {
		dir := t.TempDir()
		source := filepath.Join(dir, "same.db")
		healthyIntegrityDatabase(t, source)
		side := source + "-wal"
		if err := os.WriteFile(side, []byte("existing side file bytes"), 0o600); err != nil {
			t.Fatalf("writing %s: %v", side, err)
		}
		link := filepath.Join(dir, "link.db-wal")
		if err := os.Symlink(side, link); err != nil {
			t.Skipf("creating a symbolic link is unsupported: %v", err)
		}
		err := checkSnapshotTarget(source, link)
		if err == nil {
			t.Fatalf("checkSnapshotTarget accepted a symbolic link to the source side file %s", side)
		}
		requireNoSentinel(t, err)
		if !strings.Contains(err.Error(), link) {
			t.Errorf("error %v does not name the target %s", err, link)
		}
	})

	t.Run("target is a real source side file through a symlinked source", func(t *testing.T) {
		dir := t.TempDir()
		realDir := filepath.Join(dir, "real")
		linkDir := filepath.Join(dir, "link")
		for _, subdir := range []string{realDir, linkDir} {
			if err := os.Mkdir(subdir, 0o755); err != nil {
				t.Fatalf("creating %s: %v", subdir, err)
			}
		}
		source := filepath.Join(realDir, "same.db")
		healthyIntegrityDatabase(t, source)
		link := filepath.Join(linkDir, "link.db")
		if err := os.Symlink(source, link); err != nil {
			t.Skipf("creating a symbolic link is unsupported: %v", err)
		}
		side := source + "-wal"
		beforeDir := snapshotIntegrityDirectory(t, realDir)
		err := Snapshot(t.Context(), link, side)
		if err == nil {
			t.Fatalf("Snapshot through a symlinked source with target %s returned nil", side)
		}
		requireNoSentinel(t, err)
		if !strings.Contains(err.Error(), side) {
			t.Errorf("error %v does not name the target %s", err, side)
		}
		requireIntegrityDirectoryUnchanged(t, realDir, beforeDir, "")
	})
}

// TestSnapshotRefusesStaleTargetSideFiles checks that a target beside a leftover -wal, -journal
// or -shm side file is refused without a sentinel, naming that file, and nothing is written.
func TestSnapshotRefusesStaleTargetSideFiles(t *testing.T) {
	cases := []struct {
		name           string
		suffix         string
		existingTarget bool
	}{
		{"stale wal over an existing target", "-wal", true},
		{"stale journal over an existing target", "-journal", true},
		{"stale shm over an existing target", "-shm", true},
		{"stale wal with no target", "-wal", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			source := filepath.Join(dir, "source.db")
			healthyIntegrityDatabase(t, source)
			targetDir := filepath.Join(dir, "out")
			if err := os.Mkdir(targetDir, 0o755); err != nil {
				t.Fatalf("creating %s: %v", targetDir, err)
			}
			target := filepath.Join(targetDir, "snapshot.db")
			old := []byte("existing target content")
			if c.existingTarget {
				if err := os.WriteFile(target, old, 0o600); err != nil {
					t.Fatalf("writing the existing target: %v", err)
				}
			}
			stalePath := target + c.suffix
			stale := []byte("stale side file bytes")
			if err := os.WriteFile(stalePath, stale, 0o600); err != nil {
				t.Fatalf("writing the stale side file: %v", err)
			}
			beforeDir := snapshotIntegrityDirectory(t, targetDir)
			err := Snapshot(t.Context(), source, target)
			if err == nil {
				t.Fatal("Snapshot over a target with a stale side file returned nil")
			}
			requireNoSentinel(t, err)
			if !strings.Contains(err.Error(), stalePath) {
				t.Errorf("error %v does not name the stale side file %s", err, stalePath)
			}
			requireIntegrityDirectoryUnchanged(t, targetDir, beforeDir, "")
			if c.existingTarget {
				if got := readIntegrityFile(t, target); !bytes.Equal(got, old) {
					t.Error("Snapshot over a stale side file changed the existing target")
				}
			} else if _, statErr := os.Stat(target); !errors.Is(statErr, fs.ErrNotExist) {
				t.Errorf("snapshot target exists after a stale-side-file refusal: %v", statErr)
			}
			if got := readIntegrityFile(t, stalePath); !bytes.Equal(got, stale) {
				t.Error("Snapshot changed the stale side file")
			}
			requireNoSnapshotTemp(t, targetDir, filepath.Base(target))
		})
	}
}

// TestSnapshotTargetSideCodes checks which SQLite codes name a failure writing the snapshot
// target rather than reading the source.
func TestSnapshotTargetSideCodes(t *testing.T) {
	targetCodes := []int{
		sqlite3.SQLITE_FULL,
		sqlite3.SQLITE_CANTOPEN,
		sqlite3.SQLITE_CANTOPEN_ISDIR,
		sqlite3.SQLITE_CANTOPEN_FULLPATH,
		sqlite3.SQLITE_CANTOPEN_CONVPATH,
		sqlite3.SQLITE_CANTOPEN_DIRTYWAL,
		sqlite3.SQLITE_CANTOPEN_SYMLINK,
		sqlite3.SQLITE_CANTOPEN_NOTEMPDIR,
		sqlite3.SQLITE_IOERR_WRITE,
		sqlite3.SQLITE_IOERR_FSYNC,
		sqlite3.SQLITE_IOERR_DIR_FSYNC,
		sqlite3.SQLITE_IOERR_TRUNCATE,
		sqlite3.SQLITE_IOERR_DELETE,
		sqlite3.SQLITE_IOERR_DELETE_NOENT,
		sqlite3.SQLITE_IOERR_CLOSE,
		sqlite3.SQLITE_IOERR_DIR_CLOSE,
		sqlite3.SQLITE_IOERR_GETTEMPPATH,
		sqlite3.SQLITE_IOERR_CONVPATH,
	}
	for _, code := range targetCodes {
		if !targetSideSnapshotCode(code) {
			t.Errorf("targetSideSnapshotCode(%d) = false, want true", code)
		}
	}
	sourceCodes := []int{
		sqlite3.SQLITE_IOERR,
		sqlite3.SQLITE_IOERR_READ,
		sqlite3.SQLITE_IOERR_SHORT_READ,
		sqlite3.SQLITE_IOERR_SHMOPEN,
		sqlite3.SQLITE_IOERR_MMAP,
		sqlite3.SQLITE_CORRUPT,
		sqlite3.SQLITE_NOTADB,
		sqlite3.SQLITE_READONLY_ROLLBACK,
		sqlite3.SQLITE_BUSY,
	}
	for _, code := range sourceCodes {
		if targetSideSnapshotCode(code) {
			t.Errorf("targetSideSnapshotCode(%d) = true, want false", code)
		}
	}
}

// TestSnapshotCopyErrorTargetPathInTextIsTargetSide checks that a copy error whose text names the
// temporary file is reported as a target-side failure without a sentinel, even when the error
// would otherwise classify as a source read failure.
func TestSnapshotCopyErrorTargetPathInTextIsTargetSide(t *testing.T) {
	source := filepath.Join(t.TempDir(), "source.db")
	healthyIntegrityDatabase(t, source)
	targetDir, target := snapshotTargetPath(t)
	tempPath := filepath.Join(targetDir, "."+filepath.Base(target)+".tmp-123456")
	cause := &fs.PathError{Op: "read", Path: tempPath, Err: fs.ErrInvalid}
	err := snapshotCopyError(source, target, tempPath, cause)
	if err == nil {
		t.Fatal("snapshotCopyError with an error naming the temporary file returned nil")
	}
	requireNoSentinel(t, err)
	if !strings.Contains(err.Error(), target) {
		t.Errorf("error %v does not name the target %s", err, target)
	}
	if strings.Contains(err.Error(), source) {
		t.Errorf("target-side error %v names the source %s", err, source)
	}
	if !strings.Contains(err.Error(), "writing the snapshot") {
		t.Errorf("error %v does not report writing the snapshot as the failed action", err)
	}
	if !errors.Is(err, fs.ErrInvalid) {
		t.Errorf("error %v does not keep the underlying error in its chain", err)
	}
}

// TestSnapshotLeavesSourceUnchangedAndUsesPrivateMode checks that a snapshot leaves the source
// database and its -wal bytes unchanged and gives the snapshot file mode 0600.
func TestSnapshotLeavesSourceUnchangedAndUsesPrivateMode(t *testing.T) {
	t.Run("rollback journal", func(t *testing.T) {
		dir := t.TempDir()
		source := filepath.Join(dir, "source.db")
		healthyIntegrityDatabase(t, source)
		if err := os.Chmod(source, 0o644); err != nil {
			t.Fatalf("setting the source mode: %v", err)
		}
		beforeDir := snapshotIntegrityDirectory(t, dir)
		beforeBytes := readIntegrityFile(t, source)
		targetDir, target := snapshotTargetPath(t)
		if err := Snapshot(t.Context(), source, target); err != nil {
			t.Fatalf("Snapshot returned %v", err)
		}
		if got := readIntegrityFile(t, source); !bytes.Equal(got, beforeBytes) {
			t.Error("Snapshot changed the bytes of the source database")
		}
		requireIntegrityDirectoryUnchanged(t, dir, beforeDir, "")
		info, err := os.Stat(target)
		if err != nil {
			t.Fatalf("statting the snapshot: %v", err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Errorf("snapshot permission is %o, want 600", info.Mode().Perm())
		}
		requireNoSnapshotTemp(t, targetDir, filepath.Base(target))
	})

	t.Run("WAL copy", func(t *testing.T) {
		root := t.TempDir()
		sourceDir := filepath.Join(root, "source")
		copyDir := filepath.Join(root, "copy")
		for _, subdir := range []string{sourceDir, copyDir} {
			if err := os.Mkdir(subdir, 0o755); err != nil {
				t.Fatalf("creating %s: %v", subdir, err)
			}
		}
		source := filepath.Join(sourceDir, "source.db")
		pool := createWALIntegrityDatabase(t, source)
		walCopy := copyWALIntegrityDatabase(t, source, copyDir)
		if err := pool.Close(); err != nil {
			t.Fatalf("closing the WAL fixture: %v", err)
		}
		dbBefore := readIntegrityFile(t, walCopy)
		walBefore := readIntegrityFile(t, walCopy+"-wal")
		targetDir, target := snapshotTargetPath(t)
		if err := Snapshot(t.Context(), walCopy, target); err != nil {
			t.Fatalf("Snapshot on a WAL copy returned %v", err)
		}
		if got, want := snapshotItems(t, target), []string{"alpha", "beta", "gamma"}; !slices.Equal(got, want) {
			t.Errorf("snapshot rows = %v, want %v", got, want)
		}
		if err := CheckIntegrity(t.Context(), target); err != nil {
			t.Errorf("CheckIntegrity on the WAL snapshot returned %v", err)
		}
		if got := readIntegrityFile(t, walCopy); !bytes.Equal(got, dbBefore) {
			t.Error("Snapshot changed the bytes of the WAL source database")
		}
		if got := readIntegrityFile(t, walCopy+"-wal"); !bytes.Equal(got, walBefore) {
			t.Error("Snapshot changed the bytes of the source -wal file")
		}
		info, err := os.Stat(target)
		if err != nil {
			t.Fatalf("statting the WAL snapshot: %v", err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Errorf("WAL snapshot permission is %o, want 600", info.Mode().Perm())
		}
		requireNoSnapshotTemp(t, targetDir, filepath.Base(target))
	})
}

// TestSnapshotReportsSourceFailures checks that a missing, non-SQLite or hot-journal source maps
// to its sentinel and leaves the existing target, the journal and the directory untouched.
func TestSnapshotReportsSourceFailures(t *testing.T) {
	t.Run("missing source", func(t *testing.T) {
		source := filepath.Join(t.TempDir(), "missing.db")
		targetDir, target := snapshotTargetPath(t)
		old := []byte("existing target content")
		if err := os.WriteFile(target, old, 0o600); err != nil {
			t.Fatalf("writing the existing target: %v", err)
		}
		err := Snapshot(t.Context(), source, target)
		requireOnlySentinel(t, err, ErrUnreadable)
		if !strings.Contains(err.Error(), source) {
			t.Errorf("error %v does not name the missing path %s", err, source)
		}
		var pathErr *fs.PathError
		if !errors.As(err, &pathErr) {
			t.Errorf("error %v does not carry a *fs.PathError", err)
		}
		if got := readIntegrityFile(t, target); !bytes.Equal(got, old) {
			t.Error("Snapshot with a missing source changed the existing target")
		}
		requireNoSnapshotTemp(t, targetDir, filepath.Base(target))
		if entries := snapshotIntegrityDirectory(t, targetDir); len(entries) != 1 {
			t.Errorf("target directory has %d entries after the failure, want only the target", len(entries))
		}
	})

	t.Run("not a SQLite database", func(t *testing.T) {
		source := filepath.Join(t.TempDir(), "plain.db")
		if err := os.WriteFile(source, nonSQLiteFileBytes(), 0o600); err != nil {
			t.Fatalf("writing %s: %v", source, err)
		}
		targetDir, target := snapshotTargetPath(t)
		old := []byte("existing target content")
		if err := os.WriteFile(target, old, 0o600); err != nil {
			t.Fatalf("writing the existing target: %v", err)
		}
		err := Snapshot(t.Context(), source+"?_pragma=secret_marker", target)
		requireOnlySentinel(t, err, ErrCorrupt)
		if strings.Contains(err.Error(), "secret_marker") {
			t.Errorf("error %v echoes a locator parameter", err)
		}
		if !strings.Contains(err.Error(), source) {
			t.Errorf("error %v does not name the database path %s", err, source)
		}
		var sqliteErr *moderncsqlite.Error
		if !errors.As(err, &sqliteErr) {
			t.Errorf("error %v does not carry a *moderncsqlite.Error", err)
		} else if sqliteErr.Code() != sqlite3.SQLITE_NOTADB {
			t.Errorf("SQLite error code is %d, want SQLITE_NOTADB (%d)", sqliteErr.Code(), sqlite3.SQLITE_NOTADB)
		}
		if got := readIntegrityFile(t, target); !bytes.Equal(got, old) {
			t.Error("Snapshot with a non-SQLite source changed the existing target")
		}
		requireNoSnapshotTemp(t, targetDir, filepath.Base(target))
	})

	t.Run("hot journal", func(t *testing.T) {
		source := createHotJournalFixture(t, t.TempDir())
		dbBefore := readIntegrityFile(t, source)
		journalBefore := readIntegrityFile(t, source+"-journal")
		targetDir, target := snapshotTargetPath(t)
		err := Snapshot(t.Context(), source, target)
		requireOnlySentinel(t, err, ErrHotJournal)
		if !strings.Contains(err.Error(), source) {
			t.Errorf("error %v does not name the database path %s", err, source)
		}
		if got := readIntegrityFile(t, source); !bytes.Equal(got, dbBefore) {
			t.Error("Snapshot changed the bytes of a database beside a hot journal")
		}
		if got := readIntegrityFile(t, source+"-journal"); !bytes.Equal(got, journalBefore) {
			t.Error("Snapshot changed the bytes of the hot journal")
		}
		if _, statErr := os.Stat(target); !errors.Is(statErr, fs.ErrNotExist) {
			t.Errorf("snapshot target exists after a hot-journal failure: %v", statErr)
		}
		requireNoSnapshotTemp(t, targetDir, filepath.Base(target))
		if entries := snapshotIntegrityDirectory(t, targetDir); len(entries) != 0 {
			t.Errorf("target directory has %d entries after a hot-journal failure, want 0", len(entries))
		}
	})
}

// TestSnapshotIgnoresWritingLocatorParameters checks that writing _pragma and _txlock parameters
// on a locator are not applied, the source keeps its journal mode and the snapshot is readable.
func TestSnapshotIgnoresWritingLocatorParameters(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "rollback.db")
	healthyIntegrityDatabase(t, source)
	beforeDir := snapshotIntegrityDirectory(t, dir)
	before := readIntegrityFile(t, source)
	targetDir, target := snapshotTargetPath(t)
	dsn := source + "?_pragma=journal_mode(WAL)&_pragma=busy_timeout(1)&_txlock=exclusive"
	if err := Snapshot(t.Context(), dsn, target); err != nil {
		t.Fatalf("Snapshot with writing locator parameters returned %v", err)
	}
	requireIntegrityDirectoryUnchanged(t, dir, beforeDir, "")
	if got := readIntegrityFile(t, source); !bytes.Equal(got, before) {
		t.Error("Snapshot changed the database file when the locator carried writing parameters")
	}
	if got, want := snapshotItems(t, target), []string{"alpha", "beta", "gamma"}; !slices.Equal(got, want) {
		t.Errorf("snapshot rows = %v, want %v", got, want)
	}
	requireNoSnapshotTemp(t, targetDir, filepath.Base(target))
	pool := openIntegrityFixture(t, source)
	var mode string
	if err := pool.QueryRow("PRAGMA journal_mode").Scan(&mode); err != nil {
		t.Fatalf("reading the journal mode: %v", err)
	}
	if !strings.EqualFold(mode, "delete") {
		t.Errorf("the source's journal mode is %q after Snapshot, want delete", mode)
	}
}

// TestSnapshotReadsEscapedSourceFileName checks that a file: locator whose file name contains #
// and % snapshots the file it names.
func TestSnapshotReadsEscapedSourceFileName(t *testing.T) {
	source := filepath.Join(t.TempDir(), "data#100%.db")
	healthyIntegrityDatabase(t, source)
	escaped := strings.NewReplacer("%", "%25", "#", "%23").Replace(source)
	targetDir, target := snapshotTargetPath(t)
	if err := Snapshot(t.Context(), "file:"+escaped, target); err != nil {
		t.Fatalf("Snapshot on file:%s returned %v", escaped, err)
	}
	if got, want := snapshotItems(t, target), []string{"alpha", "beta", "gamma"}; !slices.Equal(got, want) {
		t.Errorf("snapshot rows = %v, want %v", got, want)
	}
	requireNoSnapshotTemp(t, targetDir, filepath.Base(target))
}

// TestSnapshotRefusesNonFileLocators checks that locators naming temporary, in-memory, memdb or
// invalid databases are refused with the reason, no sentinel and no target file.
func TestSnapshotRefusesNonFileLocators(t *testing.T) {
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
			targetDir, target := snapshotTargetPath(t)
			err := Snapshot(t.Context(), c.dsn, target)
			if err == nil {
				t.Fatalf("Snapshot(%q) returned nil, want a refusal", c.dsn)
			}
			requireNoSentinel(t, err)
			if !strings.Contains(strings.ToLower(err.Error()), c.keyword) {
				t.Errorf("refusal %v does not name the reason %q", err, c.keyword)
			}
			if entries, readErr := os.ReadDir(targetDir); readErr != nil || len(entries) != 0 {
				t.Errorf("target directory has %d entries after a refused locator (err %v), want 0", len(entries), readErr)
			}
		})
	}
}

// TestSnapshotClosesFileDescriptors checks that no open descriptor points at the source, its -wal
// or -shm, or the target once Snapshot returns.
func TestSnapshotClosesFileDescriptors(t *testing.T) {
	if _, err := os.Stat("/proc/self/fd"); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			t.Skip("no /proc/self/fd on this platform")
		}
		t.Fatalf("checking /proc/self/fd: %v", err)
	}

	t.Run("rollback journal", func(t *testing.T) {
		source := filepath.Join(t.TempDir(), "source.db")
		healthyIntegrityDatabase(t, source)
		_, target := snapshotTargetPath(t)
		if err := Snapshot(t.Context(), source, target); err != nil {
			t.Fatalf("Snapshot returned %v", err)
		}
		requireNoDescriptorFor(t, source, source+"-wal", source+"-shm", target)
	})

	t.Run("WAL copy", func(t *testing.T) {
		root := t.TempDir()
		sourceDir := filepath.Join(root, "source")
		copyDir := filepath.Join(root, "copy")
		for _, subdir := range []string{sourceDir, copyDir} {
			if err := os.Mkdir(subdir, 0o755); err != nil {
				t.Fatalf("creating %s: %v", subdir, err)
			}
		}
		source := filepath.Join(sourceDir, "source.db")
		pool := createWALIntegrityDatabase(t, source)
		walCopy := copyWALIntegrityDatabase(t, source, copyDir)
		if err := pool.Close(); err != nil {
			t.Fatalf("closing the WAL fixture: %v", err)
		}
		_, target := snapshotTargetPath(t)
		if err := Snapshot(t.Context(), walCopy, target); err != nil {
			t.Fatalf("Snapshot on the WAL copy returned %v", err)
		}
		requireNoDescriptorFor(t, walCopy, walCopy+"-wal", walCopy+"-shm", target)
	})

	t.Run("zero-length source", func(t *testing.T) {
		source := filepath.Join(t.TempDir(), "empty.db")
		if err := os.WriteFile(source, nil, 0o600); err != nil {
			t.Fatalf("writing the zero-length source: %v", err)
		}
		_, target := snapshotTargetPath(t)
		if err := Snapshot(t.Context(), source, target); err != nil {
			t.Fatalf("Snapshot of a zero-length source returned %v", err)
		}
		requireNoDescriptorFor(t, source, source+"-wal", source+"-shm", source+"-journal", target)
	})

	t.Run("hot journal", func(t *testing.T) {
		source := createHotJournalFixture(t, t.TempDir())
		_, target := snapshotTargetPath(t)
		err := Snapshot(t.Context(), source, target)
		requireOnlySentinel(t, err, ErrHotJournal)
		requireNoDescriptorFor(t, source, source+"-journal", source+"-wal", source+"-shm", target)
	})
}
