//go:build unix

package manager

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/vislake/speed/pkg/credential/internal/nofollow"
)

// dirTreeState describes every entry below root, root included, by its type,
// permissions and modification time, with the content of a regular file and
// the target of a symbolic link.
func dirTreeState(t *testing.T, root string) map[string]string {
	t.Helper()
	state := map[string]string{}
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		desc := fmt.Sprintf("%v %d", info.Mode(), info.ModTime().UnixNano())
		switch {
		case info.Mode().IsRegular():
			data, readErr := os.ReadFile(path)
			if readErr != nil {
				return readErr
			}
			desc += " " + string(data)
		case info.Mode()&fs.ModeSymlink != 0:
			target, linkErr := os.Readlink(path)
			if linkErr != nil {
				return linkErr
			}
			desc += " -> " + target
		}
		state[filepath.ToSlash(rel)] = desc
		return nil
	})
	if err != nil {
		t.Fatalf("describing %s: %v", root, err)
	}
	return state
}

// dirSetUmask sets the process umask until the test ends.
func dirSetUmask(t *testing.T, mask int) {
	t.Helper()
	old := unix.Umask(mask)
	t.Cleanup(func() { unix.Umask(old) })
}

// dirSymlink creates a symbolic link at path pointing to target.
func dirSymlink(t *testing.T, target, path string) {
	t.Helper()
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
}

// dirMkfifo creates a named pipe at path.
func dirMkfifo(t *testing.T, path string) {
	t.Helper()
	if err := unix.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
}

// dirRequireNonRoot fails the test when it runs as root, whose access ignores
// permission bits.
func dirRequireNonRoot(t *testing.T) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Fatalf("this case relies on permission bits, which root bypasses; run it as an ordinary user")
	}
}

// dirPlaceSocket leaves a unix socket file at path. It binds in a short
// directory under TMPDIR and renames the socket into place, since path itself
// may be longer than a socket address holds.
func dirPlaceSocket(t *testing.T, path string) {
	t.Helper()
	short, err := os.MkdirTemp("", "cs")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(short) })
	addr := filepath.Join(short, "s")
	// sun_path holds 108 bytes on Linux and 104 on darwin and the BSDs, the
	// terminating NUL included.
	limit := 103
	if runtime.GOOS == "linux" {
		limit = 107
	}
	if len(addr) > limit {
		tmp := len(os.TempDir())
		t.Fatalf("the socket address %s is %d bytes, over the %d a socket address holds: TMPDIR is %d bytes "+
			"and may be at most %d; set TMPDIR to a shorter directory", addr, len(addr), limit, tmp, limit-(len(addr)-tmp))
	}
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: addr, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	ln.SetUnlinkOnClose(false)
	if err := ln.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(addr, path); err != nil {
		t.Fatal(err)
	}
}

// TestDirListSkipsSpecialEntries checks that List leaves out symbolic links,
// pipes and sockets and that listCounted counts each of them.
func TestDirListSkipsSpecialEntries(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	dirWriteHostFile(t, filepath.Join(root, "a"), "1")
	dirWriteHostFile(t, filepath.Join(root, "sub", "b"), "22")
	dirWriteHostFile(t, filepath.Join(outside, "secret"), "secret")
	dirSymlink(t, filepath.Join(outside, "secret"), filepath.Join(root, "to-file"))
	dirSymlink(t, outside, filepath.Join(root, "to-dir"))
	dirSymlink(t, filepath.Join(root, "nowhere"), filepath.Join(root, "dangling"))
	dirSymlink(t, outside, filepath.Join(root, "sub", "link"))
	dirMkfifo(t, filepath.Join(root, "fifo"))
	dirMkfifo(t, filepath.Join(root, "sub", "fifo"))
	dirPlaceSocket(t, filepath.Join(root, "sock"))
	const special = 7
	d := dirOpenForTest(t, root)

	var files []fs.FileInfo
	var skipped int
	err := dirWithin(t, "listCounted", func() error {
		var listErr error
		files, skipped, listErr = d.listCounted()
		return listErr
	})
	if err != nil {
		t.Fatalf("listCounted: %v", err)
	}
	var names []string
	for _, f := range files {
		names = append(names, f.Name())
	}
	want := []string{"a", "sub/b"}
	if !slices.Equal(names, want) {
		t.Errorf("listCounted names = %q, want %q", names, want)
	}
	if skipped != special {
		t.Errorf("listCounted skipped %d entries, want %d", skipped, special)
	}
	listed, err := d.List()
	if err != nil || len(listed) != len(want) {
		t.Errorf("List = %d files, %v; want %d files", len(listed), err, len(want))
	}
}

// TestDirRefusesSymlinkAtAnyLevel checks that every method fails with
// ErrSymlink, and changes nothing outside, when the first or a middle level of
// the path is a symbolic link leading out of the directory.
func TestDirRefusesSymlinkAtAnyLevel(t *testing.T) {
	for _, tc := range []struct{ level, link string }{
		{"first level", "link"},
		{"middle level", "a/link"},
	} {
		t.Run(tc.level, func(t *testing.T) {
			root := t.TempDir()
			outside := t.TempDir()
			dirWriteHostFile(t, filepath.Join(outside, "f"), "content")
			dirWriteHostFile(t, filepath.Join(outside, "lock"), "")
			if err := os.Mkdir(filepath.Join(outside, "empty"), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(filepath.Join(root, "a"), 0o700); err != nil {
				t.Fatal(err)
			}
			dirSymlink(t, outside, filepath.Join(root, filepath.FromSlash(tc.link)))
			before := dirTreeState(t, outside)
			d := dirOpenForTest(t, root)
			p := tc.link + "/"
			lock := func(name string) func() error {
				return func() error {
					unlock, err := d.Flock(context.Background(), name)
					if err == nil {
						unlock()
					}
					return err
				}
			}

			calls := map[string]func() error{
				"ReadFile":         func() error { _, err := d.ReadFile(p+"f", 1<<20); return err },
				"WriteFile":        func() error { return d.WriteFile(p+"f", 0o600, []byte("x")) },
				"WriteFile new":    func() error { return d.WriteFile(p+"new", 0o600, []byte("x")) },
				"Remove":           func() error { return d.Remove(p + "f") },
				"Mkdir":            func() error { return d.Mkdir(p + "made") },
				"Rmdir":            func() error { return d.Rmdir(p + "empty") },
				"Touch":            func() error { return d.Touch(p + "f") },
				"Touch new":        func() error { return d.Touch(p + "touched") },
				"Flock":            lock(p + "lock"),
				"Flock a new file": lock(p + "newlock"),
			}
			for name, call := range calls {
				err := dirWithin(t, name, call)
				if !errors.Is(err, nofollow.ErrSymlink) {
					t.Errorf("%s through %s = %v, want ErrSymlink", name, tc.link, err)
				} else if strings.Contains(err.Error(), root) {
					t.Errorf("%s: error %q carries the host path", name, err)
				}
			}
			if after := dirTreeState(t, outside); !maps.Equal(before, after) {
				t.Errorf("the directory outside changed:\nbefore %v\nafter  %v", before, after)
			}
		})
	}
}

// TestDirRefusesSymlinkAndPipeAtLeaf checks that reading, writing, touching and
// locking a symbolic link or a named pipe at the last level fail without
// blocking and change nothing.
func TestDirRefusesSymlinkAndPipeAtLeaf(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	target := filepath.Join(outside, "target")
	dirWriteHostFile(t, target, "secret")
	dirSymlink(t, target, filepath.Join(root, "link"))
	if err := os.Mkdir(filepath.Join(root, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	dirSymlink(t, target, filepath.Join(root, "sub", "link"))
	dirMkfifo(t, filepath.Join(root, "fifo"))
	beforeOutside := dirTreeState(t, outside)
	beforeRoot := dirTreeState(t, root)
	d := dirOpenForTest(t, root)

	for _, leaf := range []struct {
		name string
		want error
	}{
		{"link", nofollow.ErrSymlink},
		{"sub/link", nofollow.ErrSymlink},
		{"fifo", nofollow.ErrNotRegular},
	} {
		calls := map[string]func() error{
			"ReadFile":  func() error { _, err := d.ReadFile(leaf.name, 1<<20); return err },
			"WriteFile": func() error { return d.WriteFile(leaf.name, 0o600, []byte("x")) },
			"Touch":     func() error { return d.Touch(leaf.name) },
			"Flock": func() error {
				unlock, err := d.Flock(context.Background(), leaf.name)
				if err == nil {
					unlock()
				}
				return err
			},
		}
		for name, call := range calls {
			if err := dirWithin(t, name+" on "+leaf.name, call); !errors.Is(err, leaf.want) {
				t.Errorf("%s on %s = %v, want %v", name, leaf.name, err, leaf.want)
			}
		}
	}
	if after := dirTreeState(t, outside); !maps.Equal(beforeOutside, after) {
		t.Errorf("the directory outside changed:\nbefore %v\nafter  %v", beforeOutside, after)
	}
	if after := dirTreeState(t, root); !maps.Equal(beforeRoot, after) {
		t.Errorf("the credential directory changed:\nbefore %v\nafter  %v", beforeRoot, after)
	}
}

// TestDirWriteFileReplaces checks that WriteFile gives the file exactly the
// content and permissions asked for by replacing it as a whole, and that a
// failed write leaves no temporary file.
func TestDirWriteFileReplaces(t *testing.T) {
	dirRequireNonRoot(t)
	root := t.TempDir()
	outside := t.TempDir()
	dirSetUmask(t, 0o077)
	dirWriteHostFile(t, filepath.Join(root, "f"), "old")
	if err := os.Link(filepath.Join(root, "f"), filepath.Join(outside, "keep")); err != nil {
		t.Fatal(err)
	}
	for _, sub := range []string{"sub", "d", "ro"} {
		if err := os.Mkdir(filepath.Join(root, sub), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	d := dirOpenForTest(t, root)

	for _, w := range []struct {
		name string
		mode fs.FileMode
		data string
	}{
		{"f", 0o640, "new"},
		{"sub/g", 0o604, "nested"},
		{"n", 0o600, ""},
	} {
		if err := d.WriteFile(w.name, w.mode, []byte(w.data)); err != nil {
			t.Fatalf("WriteFile(%s): %v", w.name, err)
		}
		path := filepath.Join(root, filepath.FromSlash(w.name))
		data, err := os.ReadFile(path)
		if err != nil || string(data) != w.data {
			t.Errorf("%s holds %q, %v; want %q", w.name, data, err, w.data)
		}
		info, err := os.Lstat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode() != w.mode {
			t.Errorf("%s has mode %v, want %v", w.name, info.Mode(), w.mode)
		}
	}
	if kept, err := os.ReadFile(filepath.Join(outside, "keep")); err != nil || string(kept) != "old" {
		t.Errorf("a second link to the old file holds %q, %v; want the old content left as it was", kept, err)
	}

	if err := d.WriteFile("d", 0o600, []byte("x")); !errors.Is(err, nofollow.ErrNotRegular) {
		t.Errorf("WriteFile on a directory = %v, want ErrNotRegular", err)
	}
	ro := filepath.Join(root, "ro")
	if err := os.Chmod(ro, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(ro, 0o700) })
	if err := d.WriteFile("ro/x", 0o600, []byte("x")); !errors.Is(err, fs.ErrPermission) {
		t.Errorf("WriteFile in a read-only directory = %v, want a permission error", err)
	}
	if err := os.Chmod(ro, 0o700); err != nil {
		t.Fatal(err)
	}
	var entries []string
	for rel := range dirTreeState(t, root) {
		entries = append(entries, rel)
	}
	slices.Sort(entries)
	want := []string{".", "d", "f", "n", "ro", "sub", "sub/g"}
	if !slices.Equal(entries, want) {
		t.Errorf("the directory holds %q, want %q with no temporary file", entries, want)
	}
}

// TestDirMkdirMode checks that Mkdir creates directories with permissions 0700
// whatever the umask.
func TestDirMkdirMode(t *testing.T) {
	root := t.TempDir()
	dirSetUmask(t, 0o277)
	d := dirOpenForTest(t, root)

	for _, name := range []string{"made", "made/inner"} {
		if err := d.Mkdir(name); err != nil {
			t.Fatalf("Mkdir(%s): %v", name, err)
		}
		info, err := os.Lstat(filepath.Join(root, filepath.FromSlash(name)))
		if err != nil {
			t.Fatal(err)
		}
		if !info.IsDir() || info.Mode().Perm() != 0o700 {
			t.Errorf("%s has mode %v, want a directory with permissions 0700", name, info.Mode())
		}
	}
	if err := d.Mkdir("made"); !errors.Is(err, fs.ErrExist) {
		t.Errorf("Mkdir of an existing directory = %v, want fs.ErrExist", err)
	}
	if err := d.Mkdir("no/such"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Mkdir without a parent = %v, want fs.ErrNotExist", err)
	}
}

// TestWatchDoesNotFollowSymlinks checks that a subdirectory replaced by a
// symbolic link to a directory outside, after the watcher listed it and as it
// adds its watch, is not walked through: at most the link itself is watched,
// nothing below its target.
func TestWatchDoesNotFollowSymlinks(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		outside := t.TempDir()
		if err := os.Mkdir(filepath.Join(outside, "deep"), 0o700); err != nil {
			t.Fatal(err)
		}
		var swapped atomic.Bool
		var x string
		f, path := newWatchFixture(t, e, map[string]string{"x/f": "x"}, func(k *dirKeeper) {
			x = filepath.Join(watchC1Dir(k), "x")
			k.watchAdd = func(name string) error {
				if name == x && swapped.CompareAndSwap(false, true) {
					if err := os.RemoveAll(x); err != nil {
						t.Error(err)
					}
					if err := os.Symlink(outside, x); err != nil {
						t.Error(err)
					}
				}
				if w := k.watchRunning(); w != nil {
					return w.fs.Add(name)
				}
				return nil
			}
		})

		if !swapped.Load() {
			t.Fatalf("the watcher never added %s", x)
		}
		for _, watched := range watchRunning(t, f).watched() {
			if watched != path && watched != x {
				t.Errorf("the watcher watches %s; want only %s and at most the link %s", watched, path, x)
			}
		}
	})
}
