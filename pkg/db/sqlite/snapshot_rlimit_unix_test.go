//go:build unix

package sqlite

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/core/coretest"
)

const rlimitChildEnv = "SPEED_SQLITE_RLIMIT_FSIZE_CHILD"

// TestSnapshotTargetWriteFailureReportsTarget checks that a target-side write failure while
// VACUUM INTO fills the temporary file wraps no sentinel, names the target path, keeps an
// existing target and leaves no temporary file. RLIMIT_FSIZE is process-wide, so the case runs
// in a child process and the parent never lowers its own limit.
func TestSnapshotTargetWriteFailureReportsTarget(t *testing.T) {
	if os.Getenv(rlimitChildEnv) == "" {
		ctx, cancel := context.WithTimeout(t.Context(), coretest.Scale(60*time.Second))
		defer cancel()
		child := exec.CommandContext(ctx, os.Args[0], "-test.run=^"+t.Name()+"$", "-test.count=1")
		child.Env = append(os.Environ(), rlimitChildEnv+"=1")
		out, err := child.CombinedOutput()
		if err != nil {
			t.Fatalf("the child process holding RLIMIT_FSIZE failed: %v\n%s", err, out)
		}
		return
	}

	dir := t.TempDir()
	source := filepath.Join(dir, "source.db")
	createClosedIntegrityDatabase(t, source,
		"CREATE TABLE items (id INTEGER PRIMARY KEY, name TEXT NOT NULL, body BLOB NOT NULL)",
		"WITH RECURSIVE c(x) AS (SELECT 1 UNION ALL SELECT x+1 FROM c WHERE x < 4000) INSERT INTO items(name, body) SELECT 'n'||x, zeroblob(2048) FROM c",
	)
	sourceBefore := readIntegrityFile(t, source)

	targetDir := filepath.Join(dir, "target")
	if err := os.Mkdir(targetDir, 0o755); err != nil {
		t.Fatalf("creating %s: %v", targetDir, err)
	}
	target := filepath.Join(targetDir, "snapshot.db")
	old := []byte("existing target content")
	if err := os.WriteFile(target, old, 0o600); err != nil {
		t.Fatalf("writing the existing target: %v", err)
	}

	signal.Ignore(syscall.SIGXFSZ)
	t.Cleanup(func() { signal.Reset(syscall.SIGXFSZ) })
	var current syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_FSIZE, &current); err != nil {
		t.Fatalf("reading RLIMIT_FSIZE: %v", err)
	}
	const fileLimit = 64 * 1024
	if current.Cur < fileLimit {
		t.Skipf("RLIMIT_FSIZE %d is already below %d", current.Cur, fileLimit)
	}
	original := current
	restricted := current
	restricted.Cur = fileLimit
	if err := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &restricted); err != nil {
		t.Fatalf("setting RLIMIT_FSIZE to %d: %v", fileLimit, err)
	}
	t.Cleanup(func() { _ = syscall.Setrlimit(syscall.RLIMIT_FSIZE, &original) })

	err := Snapshot(t.Context(), source, target)
	if err == nil {
		t.Fatal("Snapshot under a file-size limit returned nil")
	}
	requireNoSentinel(t, err)
	if !strings.Contains(err.Error(), target) {
		t.Errorf("error %v does not name the target path %s", err, target)
	}
	if got := readIntegrityFile(t, target); !bytes.Equal(got, old) {
		t.Error("Snapshot with a failed target write changed the existing target")
	}
	requireNoSnapshotTemp(t, targetDir, filepath.Base(target))
	if entries := snapshotIntegrityDirectory(t, targetDir); len(entries) != 1 {
		t.Errorf("target directory has %d entries after the failed write, want only the target", len(entries))
	}
	if got := readIntegrityFile(t, source); !bytes.Equal(got, sourceBefore) {
		t.Error("Snapshot with a failed target write changed the source database")
	}
}
