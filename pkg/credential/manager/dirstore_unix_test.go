//go:build unix

package manager

import (
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// dirChmodTreeOnCleanup gives every directory below dir its owner's
// permissions back when the test ends, so that the temporary directory can be
// removed even when the case failed before clearing.
func dirChmodTreeOnCleanup(t *testing.T, dir string) {
	t.Helper()
	t.Cleanup(func() {
		pending := []string{dir}
		for len(pending) > 0 {
			current := pending[len(pending)-1]
			pending = pending[:len(pending)-1]
			info, err := os.Lstat(current)
			if err != nil || !info.IsDir() {
				continue
			}
			_ = os.Chmod(current, 0o700)
			entries, _ := os.ReadDir(current)
			for _, e := range entries {
				pending = append(pending, filepath.Join(current, e.Name()))
			}
		}
	})
}

// TestDirStoreCreate checks that create makes the tenant's and the
// credential's directories with permissions 0700 whatever the umask, and that
// repeating it keeps the directory and its content.
func TestDirStoreCreate(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newDirFixture(t, e)
		dirSetUmask(t, 0o277)

		path := f.mustCreate(t, "c1")

		if want := f.path(dirTenant, "c1"); path != want {
			t.Fatalf("the directory is at %s, want %s", path, want)
		}
		dirRequireMode(t, filepath.Join(f.root, dirTenant), 0o700)
		dirRequireMode(t, path, 0o700)
		dirWriteHostFile(t, filepath.Join(path, "kept"), "content")
		f.mustCreate(t, "c1")
		if data, err := os.ReadFile(filepath.Join(path, "kept")); err != nil || string(data) != "content" {
			t.Errorf("after a second create the file holds %q, %v; want it kept", data, err)
		}
	})
}

// TestDirStoreEnsureExisting checks that ensure returns the path of a
// directory that exists without changing it, and refuses a symbolic link or a
// regular file in the directory's place without following or replacing it.
func TestDirStoreEnsureExisting(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newDirFixture(t, e)
		f.seed(t, dirTenant, "c1", dirKindName, dirSnapshot)
		path := f.mustCreate(t, "c1")
		dirWriteHostFile(t, filepath.Join(path, "a"), "tool wrote this")
		before := dirTreeState(t, path)

		got, err := f.store.ensure(t.Context(), dirTenant, "c1")
		if err != nil {
			t.Fatalf("ensure: %v", err)
		}
		if got != path {
			t.Errorf("ensure = %s, want %s", got, path)
		}
		if after := dirTreeState(t, path); !maps.Equal(before, after) {
			t.Errorf("ensure changed the directory:\nbefore %v\nafter  %v", before, after)
		}

		outside := t.TempDir()
		dirWriteHostFile(t, filepath.Join(outside, "secret"), "secret")
		beforeOutside := dirTreeState(t, outside)
		dirSymlink(t, outside, f.path(dirTenant, "link"))
		dirWriteHostFile(t, f.path(dirTenant, "file"), "a file")
		for _, id := range []string{"link", "file"} {
			f.seed(t, dirTenant, id, dirKindName, dirSnapshot)
			if got, err := f.store.ensure(t.Context(), dirTenant, id); err == nil {
				t.Errorf("ensure(%s) = %s, want an error", id, got)
			}
		}
		if target, err := os.Readlink(f.path(dirTenant, "link")); err != nil || target != outside {
			t.Errorf("the symbolic link now reads %q, %v; want it left as it was", target, err)
		}
		if data, err := os.ReadFile(f.path(dirTenant, "file")); err != nil || string(data) != "a file" {
			t.Errorf("the regular file now holds %q, %v; want it left as it was", data, err)
		}
		if after := dirTreeState(t, outside); !maps.Equal(beforeOutside, after) {
			t.Errorf("the directory outside changed:\nbefore %v\nafter  %v", beforeOutside, after)
		}
		if temps := f.tempEntries(t, dirTenant); len(temps) != 0 {
			t.Errorf("rebuild directories %q are left", temps)
		}
	})
}

// TestDirStoreEnsureRebuildsFromSnapshot checks that ensure rebuilds a missing
// directory with exactly the snapshot's files, contents and permission bits,
// and its directories with permissions 0700, whatever the umask.
func TestDirStoreEnsureRebuildsFromSnapshot(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newDirFixture(t, e)
		files := []snapshotFile{
			{Path: "auth.json", Mode: 0o600, Content: []byte(`{"token":"t"}`)},
			{Path: "empty", Mode: 0o644, Content: []byte{}},
			{Path: "sub/deeper/x", Mode: 0o400, Content: []byte("x")},
			{Path: "sub/token", Mode: 0o640, Content: []byte("token")},
		}
		f.seed(t, dirTenant, "c1", dirKindName, files)
		dirSetUmask(t, 0o277)

		path, err := f.store.ensure(t.Context(), dirTenant, "c1")
		if err != nil {
			t.Fatalf("ensure: %v", err)
		}

		if want := f.path(dirTenant, "c1"); path != want {
			t.Fatalf("ensure = %s, want %s", path, want)
		}
		for _, dir := range []string{".", "sub", "sub/deeper"} {
			dirRequireMode(t, filepath.Join(path, filepath.FromSlash(dir)), 0o700)
		}
		var listed []string
		for _, info := range dirOpenForTest(t, path).mustList(t) {
			listed = append(listed, info.Name())
		}
		want := []string{"auth.json", "empty", "sub/deeper/x", "sub/token"}
		if !slices.Equal(listed, want) {
			t.Errorf("the rebuilt directory holds %q, want %q", listed, want)
		}
		for _, file := range files {
			full := filepath.Join(path, filepath.FromSlash(file.Path))
			info, err := os.Lstat(full)
			if err != nil {
				t.Errorf("stat of %s: %v", file.Path, err)
				continue
			}
			if info.Mode() != fs.FileMode(file.Mode) {
				t.Errorf("%s has mode %v, want %v", file.Path, info.Mode(), fs.FileMode(file.Mode))
			}
			if data, err := os.ReadFile(full); err != nil || string(data) != string(file.Content) {
				t.Errorf("%s holds %q, %v; want %q", file.Path, data, err, file.Content)
			}
		}
	})
}

// mustList lists the handle's files and fails the case on an error.
func (d *dirHandle) mustList(t *testing.T) []fs.FileInfo {
	t.Helper()
	files, err := d.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	return files
}

// TestDirStoreClearRemovesEveryEntryType checks that clear deletes every type
// of entry a tool can leave, leaves the directory with permissions 0700 when a
// tool widened them, and leaves the targets of symbolic links alone.
func TestDirStoreClearRemovesEveryEntryType(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newDirFixture(t, e)
		path := f.mustCreate(t, "c1")
		outside := t.TempDir()
		dirWriteHostFile(t, filepath.Join(outside, "secret"), "secret")
		dirWriteHostFile(t, filepath.Join(path, "a"), "1")
		dirWriteHostFile(t, filepath.Join(path, "sub", "deeper", "b"), "2")
		dirWriteHostFile(t, filepath.Join(path, "read-only"), "3")
		dirWriteHostFile(t, filepath.Join(path, "no-write", "c"), "4")
		if err := os.Mkdir(filepath.Join(path, "empty"), 0o700); err != nil {
			t.Fatal(err)
		}
		dirSymlink(t, filepath.Join(outside, "secret"), filepath.Join(path, "to-file"))
		dirSymlink(t, outside, filepath.Join(path, "to-dir"))
		dirSymlink(t, filepath.Join(path, "nowhere"), filepath.Join(path, "dangling"))
		dirSymlink(t, outside, filepath.Join(path, "sub", "link"))
		dirMkfifo(t, filepath.Join(path, "fifo"))
		dirMkfifo(t, filepath.Join(path, "sub", "fifo"))
		dirPlaceSocket(t, filepath.Join(path, "sock"))
		dirChmodTreeOnCleanup(t, path)
		if err := os.Chmod(filepath.Join(path, "read-only"), 0o400); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(filepath.Join(path, "no-write"), 0o500); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, 0o755); err != nil {
			t.Fatal(err)
		}
		beforeOutside := dirTreeState(t, outside)

		err := dirWithin(t, "clear", func() error { return f.store.clear(t.Context(), dirTenant, "c1") })
		if err != nil {
			t.Fatalf("clear: %v", err)
		}

		if names := dirEntriesOf(t, path); len(names) != 0 {
			t.Errorf("the cleared directory holds %q, want nothing", names)
		}
		dirRequireMode(t, path, 0o700)
		if after := dirTreeState(t, outside); !maps.Equal(beforeOutside, after) {
			t.Errorf("the directory outside changed:\nbefore %v\nafter  %v", beforeOutside, after)
		}
		if err := f.store.clear(t.Context(), dirTenant, "never-created"); err != nil {
			t.Errorf("clear of a missing directory = %v, want nil", err)
		}
	})
}

// TestDirStoreClearDoesNotFollowSymlinks checks that clearing a directory whose
// symbolic links point outside it, to a directory, a file or the tenant's
// directory, deletes the links only.
func TestDirStoreClearDoesNotFollowSymlinks(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newDirFixture(t, e)
		path := f.mustCreate(t, "c1")
		neighbour := f.mustCreate(t, "c2")
		dirWriteHostFile(t, filepath.Join(neighbour, "kept"), "neighbour")
		outside := t.TempDir()
		dirWriteHostFile(t, filepath.Join(outside, "keep"), "keep")
		dirWriteHostFile(t, filepath.Join(outside, "inner", "deep"), "deep")
		dirSymlink(t, outside, filepath.Join(path, "out"))
		dirSymlink(t, filepath.Join(outside, "keep"), filepath.Join(path, "file-link"))
		dirSymlink(t, "..", filepath.Join(path, "up"))
		if err := os.Mkdir(filepath.Join(path, "sub"), 0o700); err != nil {
			t.Fatal(err)
		}
		dirSymlink(t, outside, filepath.Join(path, "sub", "out"))
		dirSymlink(t, "../../c2", filepath.Join(path, "sub", "sibling"))
		beforeOutside := dirTreeState(t, outside)
		beforeNeighbour := dirTreeState(t, neighbour)

		if err := f.store.clear(t.Context(), dirTenant, "c1"); err != nil {
			t.Fatalf("clear: %v", err)
		}

		if names := dirEntriesOf(t, path); len(names) != 0 {
			t.Errorf("the cleared directory holds %q, want nothing", names)
		}
		if after := dirTreeState(t, outside); !maps.Equal(beforeOutside, after) {
			t.Errorf("the directory outside changed:\nbefore %v\nafter  %v", beforeOutside, after)
		}
		if after := dirTreeState(t, neighbour); !maps.Equal(beforeNeighbour, after) {
			t.Errorf("the neighbouring credential's directory changed:\nbefore %v\nafter  %v", beforeNeighbour, after)
		}
		if names := dirEntriesOf(t, filepath.Join(f.root, dirTenant)); !slices.Equal(names, []string{"c1", "c2"}) {
			t.Errorf("the tenant directory holds %q, want both credential directories", names)
		}
	})
}

// TestDirStoreClearRestoresUnreadableDirectories checks that clear empties a
// directory holding subdirectories without the owner's permissions, and one
// that lacks them itself, without changing anything a symbolic link inside
// points to.
func TestDirStoreClearRestoresUnreadableDirectories(t *testing.T) {
	dirRequireNonRoot(t)
	forEachEngine(t, func(t *testing.T, e engine) {
		t.Run("subdirectories", func(t *testing.T) {
			f := newDirFixture(t, e)
			path := f.mustCreate(t, "c1")
			outside := t.TempDir()
			dirWriteHostFile(t, filepath.Join(outside, "keep"), "keep")
			if err := os.Chmod(outside, 0o750); err != nil {
				t.Fatal(err)
			}
			dirWriteHostFile(t, filepath.Join(path, "a", "b", "file"), "content")
			dirSymlink(t, outside, filepath.Join(path, "a", "b", "out"))
			dirChmodTreeOnCleanup(t, path)
			for _, dir := range []string{"a/b", "a"} {
				if err := os.Chmod(filepath.Join(path, filepath.FromSlash(dir)), 0); err != nil {
					t.Fatal(err)
				}
			}
			beforeOutside := dirTreeState(t, outside)

			if err := f.store.clear(t.Context(), dirTenant, "c1"); err != nil {
				t.Fatalf("clear: %v", err)
			}

			if names := dirEntriesOf(t, path); len(names) != 0 {
				t.Errorf("the cleared directory holds %q, want nothing", names)
			}
			dirRequireMode(t, path, 0o700)
			if after := dirTreeState(t, outside); !maps.Equal(beforeOutside, after) {
				t.Errorf("the directory outside changed:\nbefore %v\nafter  %v", beforeOutside, after)
			}
		})
		t.Run("the directory itself", func(t *testing.T) {
			f := newDirFixture(t, e)
			path := f.mustCreate(t, "c1")
			dirWriteHostFile(t, filepath.Join(path, "x", "file"), "content")
			dirChmodTreeOnCleanup(t, path)
			if err := os.Chmod(path, 0); err != nil {
				t.Fatal(err)
			}

			if err := f.store.clear(t.Context(), dirTenant, "c1"); err != nil {
				t.Fatalf("clear: %v", err)
			}

			dirRequireMode(t, path, 0o700)
			if names := dirEntriesOf(t, path); len(names) != 0 {
				t.Errorf("the cleared directory holds %q, want nothing", names)
			}
		})
	})
}
