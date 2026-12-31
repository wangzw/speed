//go:build unix

package manager

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// TestInspectSkipsSpecialEntries checks that symbolic links and pipes in a
// credential directory are neither read nor kept in the snapshot, that the
// inspection does not block on a pipe, and that their skipping is logged once
// per change.
func TestInspectSkipsSpecialEntries(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newDirFixture(t, e)
		inspectSeed(t, f, "c1", dirKindName, nil)
		outside := t.TempDir()
		dirWriteHostFile(t, filepath.Join(outside, "secret"), "outside secret")
		path := f.mustCreate(t, "c1")
		dirWriteHostFile(t, filepath.Join(path, "auth.json"), "token")
		dirSymlink(t, filepath.Join(outside, "secret"), filepath.Join(path, "link"))
		dirSymlink(t, outside, filepath.Join(path, "dir-link"))
		dirMkfifo(t, filepath.Join(path, "fifo"))

		for range 2 {
			err := dirWithin(t, "inspectCredential", func() error {
				return f.store.inspectCredential(t.Context(), dirTenant, "c1")
			})
			if err != nil {
				t.Fatalf("inspectCredential: %v", err)
			}
		}

		want := []snapshotFile{{Path: "auth.json", Mode: 0o600, Content: []byte("token")}}
		if got := inspectFilesOf(t, inspectRowOf(t, f, "c1")); !reflect.DeepEqual(got, want) {
			t.Errorf("snapshot = %+v, want %+v", got, want)
		}
		if got := inspectWarnings(f, "skipped", "credential_id=c1"); len(got) != 1 {
			t.Errorf("Warn records %q, want one about the skipped entries", got)
		}
	})
}

// TestInspectUnreadableSubdirectoryKeepsState checks that a subdirectory the
// process cannot read leaves the row untouched, is logged only when the
// directory turns unreadable, and that inspection resumes once it is readable.
func TestInspectUnreadableSubdirectoryKeepsState(t *testing.T) {
	dirRequireNonRoot(t)
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newDirFixture(t, e)
		inspectSeed(t, f, "c1", dirKindName, func(r *credentialRow) {
			r.Snapshot = inspectEncoded(t, dirSnapshot)
			r.ContentDigest = "recorded"
		})
		path := f.mustCreate(t, "c1")
		dirChmodTreeOnCleanup(t, path)
		dirWriteHostFile(t, filepath.Join(path, "auth.json"), "token")
		locked := filepath.Join(path, "locked")
		dirWriteHostFile(t, filepath.Join(locked, "x"), "x")
		chmod := func(perm os.FileMode) {
			t.Helper()
			if err := os.Chmod(locked, perm); err != nil {
				t.Fatal(err)
			}
		}
		chmod(0)
		before := inspectRowOf(t, f, "c1")
		unreadable := func() []string { return inspectWarnings(f, "could not be read", "credential_id=c1") }

		inspectRun(t, f, "c1")
		inspectRun(t, f, "c1")

		inspectRequireUnchanged(t, inspectRowOf(t, f, "c1"), before)
		if n := f.tm.changes.stageCalls.count() + f.kind.inspectCalls.count(); n != 0 {
			t.Errorf("%d events or Inspect calls for an unreadable directory, want none", n)
		}
		if got := unreadable(); len(got) != 1 || !strings.Contains(got[0], "cause=permission-denied") {
			t.Errorf("Warn records %q, want one with the cause", got)
		}

		chmod(0o700)
		inspectRun(t, f, "c1")
		row := inspectRowOf(t, f, "c1")
		if row.ContentDigest == before.ContentDigest || row.Version != 2 || len(inspectFilesOf(t, row)) != 2 {
			t.Errorf("once readable: digest %q, version %d, %d files; want a new digest, 2 and 2 files",
				row.ContentDigest, row.Version, len(inspectFilesOf(t, row)))
		}

		chmod(0)
		inspectRun(t, f, "c1")
		if got := unreadable(); len(got) != 2 {
			t.Errorf("Warn records %q, want a second one when the directory turns unreadable again", got)
		}
	})
}
