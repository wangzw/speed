//go:build unix

package local

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/credential/delivery"
	"github.com/vislake/speed/pkg/credential/internal/nofollow"
)

// writeEnv is an environment held open by a test carrier, with a directory
// outside its root that no write may change.
type writeEnv struct {
	tc      *testCarrier
	ctx     context.Context
	root    string
	outside string
}

// newWriteEnv holds the environment "env" of tenant "ten-one" open on a fresh
// root, and creates the outside directory with a file in it.
func newWriteEnv(t *testing.T, e engine) *writeEnv {
	t.Helper()
	tc := newTestCarrier(t, e, testCarrierOptions{})
	we := &writeEnv{
		tc:      tc,
		ctx:     tc.database.enter(t, "ten-one"),
		root:    t.TempDir(),
		outside: t.TempDir(),
	}
	hold(t, tc.carrier, we.ctx, "env", we.root, false)
	writeTestFile(t, filepath.Join(we.outside, "victim"), "keep", 0o600)
	return we
}

func writeTestFile(t *testing.T, p, content string, mode fs.FileMode) {
	t.Helper()
	if err := os.WriteFile(p, []byte(content), mode); err != nil {
		t.Fatalf("writing %s: %v", p, err)
	}
}

func writeTestMkdir(t *testing.T, p string) {
	t.Helper()
	if err := os.MkdirAll(p, 0o700); err != nil {
		t.Fatalf("creating %s: %v", p, err)
	}
}

func writeTestLink(t *testing.T, target, p string) {
	t.Helper()
	if err := os.Symlink(target, p); err != nil {
		t.Fatalf("linking %s: %v", p, err)
	}
}

// writeSnapshot describes every entry below dir: its type and permissions and
// its content or link target.
func writeSnapshot(t *testing.T, dir string) map[string]string {
	t.Helper()
	got := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, _ fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		info, err := os.Lstat(p)
		if err != nil {
			return err
		}
		detail := ""
		switch {
		case info.Mode()&fs.ModeSymlink != 0:
			detail, err = os.Readlink(p)
		case info.Mode().IsRegular():
			var data []byte
			data, err = os.ReadFile(p)
			detail = string(data)
		}
		got[p] = fmt.Sprintf("%v %s", info.Mode(), detail)
		return err
	})
	if err != nil {
		t.Fatalf("snapshotting %s: %v", dir, err)
	}
	return got
}

// checkUnchanged fails the case when dir differs from before.
func checkUnchanged(t *testing.T, dir string, before map[string]string) {
	t.Helper()
	if after := writeSnapshot(t, dir); !maps.Equal(before, after) {
		t.Errorf("%s changed:\nbefore %v\nafter  %v", dir, before, after)
	}
}

// checkNoSentinel fails the case when err wraps a delivery sentinel.
func checkNoSentinel(t *testing.T, what string, err error) {
	t.Helper()
	for _, sentinel := range deliverySentinels {
		if errors.Is(err, sentinel) {
			t.Errorf("%s = %v, which wraps %v", what, err, sentinel)
		}
	}
}

func writeEntries(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("listing %s: %v", dir, err)
	}
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}

// TestWriteFileUnderRoot checks that a file lands under the root with its
// content and exactly the given permissions whatever the umask, that the
// parent directories it needs are created with mode 0700, that an existing
// file is replaced as a whole, and that the path is cleaned lexically.
func TestWriteFileUnderRoot(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		we := newWriteEnv(t, e)
		old := unix.Umask(0o077)
		t.Cleanup(func() { unix.Umask(old) })

		if err := we.tc.WriteFile(we.ctx, "env", "/etc/app/token", 0o640, []byte("first")); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
		file := filepath.Join(we.root, "etc", "app", "token")
		if got, err := os.ReadFile(file); err != nil || string(got) != "first" {
			t.Errorf("the file holds %q, %v, want %q", got, err, "first")
		}
		if info, err := os.Stat(file); err != nil || info.Mode().Perm() != 0o640 {
			t.Errorf("the file is %v, %v, want mode 0640", info, err)
		}
		for _, dir := range []string{"etc", filepath.Join("etc", "app")} {
			if info, err := os.Stat(filepath.Join(we.root, dir)); err != nil || !info.IsDir() || info.Mode().Perm() != 0o700 {
				t.Errorf("%s is %v, %v, want a directory with mode 0700", dir, info, err)
			}
		}

		if err := we.tc.WriteFile(we.ctx, "env", "/etc/app/token", 0o600, []byte("2")); err != nil {
			t.Fatalf("WriteFile over an existing file: %v", err)
		}
		if got, err := os.ReadFile(file); err != nil || string(got) != "2" {
			t.Errorf("the replaced file holds %q, %v, want %q", got, err, "2")
		}
		if info, err := os.Stat(file); err != nil || info.Mode().Perm() != 0o600 {
			t.Errorf("the replaced file is %v, %v, want mode 0600", info, err)
		}
		if names := writeEntries(t, filepath.Dir(file)); !slices.Equal(names, []string{"token"}) {
			t.Errorf("the directory holds %v, want only token", names)
		}

		if err := we.tc.WriteFile(we.ctx, "env", "/top", 0o600, nil); err != nil {
			t.Fatalf("WriteFile at the top: %v", err)
		}
		if info, err := os.Stat(filepath.Join(we.root, "top")); err != nil || info.Size() != 0 {
			t.Errorf("top is %v, %v, want an empty file", info, err)
		}
		if err := we.tc.WriteFile(we.ctx, "env", "/etc//app/../app/./other", 0o600, []byte("c")); err != nil {
			t.Fatalf("WriteFile of an unclean path: %v", err)
		}
		if got, err := os.ReadFile(filepath.Join(we.root, "etc", "app", "other")); err != nil || string(got) != "c" {
			t.Errorf("the cleaned path holds %q, %v, want %q", got, err, "c")
		}
		if err := we.tc.WriteFile(we.ctx, "env", "/../../escape", 0o600, []byte("e")); err != nil {
			t.Fatalf("WriteFile of a path above the root: %v", err)
		}
		if _, err := os.Stat(filepath.Join(we.root, "escape")); err != nil {
			t.Errorf("a path above the root did not land at the root: %v", err)
		}
	})
}

// TestWriteFileRefusesSymlinks checks that a symbolic link on a middle level or
// on the last level fails the write with an error wrapping nofollow.ErrSymlink
// and no delivery sentinel, creates nothing through it, and leaves everything
// outside the root as it was.
func TestWriteFileRefusesSymlinks(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		we := newWriteEnv(t, e)
		writeTestLink(t, we.outside, filepath.Join(we.root, "link"))
		writeTestMkdir(t, filepath.Join(we.root, "mid"))
		writeTestLink(t, we.outside, filepath.Join(we.root, "mid", "link"))
		writeTestLink(t, filepath.Join(we.outside, "victim"), filepath.Join(we.root, "final"))
		rootBefore := writeSnapshot(t, we.root)
		outsideBefore := writeSnapshot(t, we.outside)

		for _, p := range []string{"/link/x", "/link/new/deeper/x", "/mid/link/x", "/final"} {
			err := we.tc.WriteFile(we.ctx, "env", p, 0o600, []byte("x"))
			if !errors.Is(err, nofollow.ErrSymlink) {
				t.Errorf("WriteFile(%s) = %v, want an error wrapping ErrSymlink", p, err)
			}
			checkNoSentinel(t, "WriteFile("+p+")", err)
		}
		checkUnchanged(t, we.outside, outsideBefore)
		checkUnchanged(t, we.root, rootBefore)
	})
}

// TestWritePathValidation checks that a relative path and the root itself are
// refused with an error wrapping fs.ErrInvalid by all four methods, and a
// relative directory path by PlaceDir, and that nothing is created.
func TestWritePathValidation(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		we := newWriteEnv(t, e)
		ref := credential.DirRef{Path: filepath.Join(we.outside, "dir")}
		for _, p := range []string{"", "etc/x", "./x", "/", "//", "/a/..", "/.."} {
			calls := map[string]error{
				"WriteFile":  we.tc.WriteFile(we.ctx, "env", p, 0o600, []byte("x")),
				"RemoveFile": we.tc.RemoveFile(we.ctx, "env", p),
				"PlaceDir":   we.tc.PlaceDir(we.ctx, "env", ref, p),
				"UnplaceDir": we.tc.UnplaceDir(we.ctx, "env", p),
			}
			for name, err := range calls {
				if !errors.Is(err, fs.ErrInvalid) {
					t.Errorf("%s(%q) = %v, want an error wrapping fs.ErrInvalid", name, p, err)
				}
				checkNoSentinel(t, name+"("+p+")", err)
			}
		}
		for _, dir := range []string{"", "relative/dir", "."} {
			err := we.tc.PlaceDir(we.ctx, "env", credential.DirRef{Path: dir}, "/home/tool")
			if !errors.Is(err, fs.ErrInvalid) {
				t.Errorf("PlaceDir with the directory path %q = %v, want an error wrapping fs.ErrInvalid", dir, err)
			}
		}
		if names := writeEntries(t, we.root); len(names) != 0 {
			t.Errorf("the root holds %v after refused calls, want nothing", names)
		}
	})
}

// TestWriteStates checks the four methods against the states of the
// environment: not held with a record answers ErrNotRunning, without a record
// ErrGone, a closing one works as an open one, a closing one whose root is gone
// deletes as success and answers ErrNotRunning to a write, and a call without a
// tenant answers an error that wraps no sentinel.
func TestWriteStates(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		we := newWriteEnv(t, e)
		ref := credential.DirRef{Path: filepath.Join(we.outside, "dir")}
		methods := []struct {
			name string
			call func(ctx context.Context, id string) error
		}{
			{"WriteFile", func(ctx context.Context, id string) error {
				return we.tc.WriteFile(ctx, id, "/a/f", 0o600, []byte("x"))
			}},
			{"RemoveFile", func(ctx context.Context, id string) error { return we.tc.RemoveFile(ctx, id, "/a/f") }},
			{"PlaceDir", func(ctx context.Context, id string) error { return we.tc.PlaceDir(ctx, id, ref, "/a/d") }},
			{"UnplaceDir", func(ctx context.Context, id string) error { return we.tc.UnplaceDir(ctx, id, "/a/d") }},
		}
		we.tc.database.insertEnvironment(t, environmentRow{
			TenantID: "ten-one", ID: "idle", Root: "/recorded", Host: testHost, OpenedAt: 1,
		})
		for _, m := range methods {
			if err := m.call(we.ctx, "idle"); !errors.Is(err, delivery.ErrNotRunning) {
				t.Errorf("%s of an environment that is not held = %v, want ErrNotRunning", m.name, err)
			}
			if err := m.call(we.ctx, "absent"); !errors.Is(err, delivery.ErrGone) {
				t.Errorf("%s of an environment with no record = %v, want ErrGone", m.name, err)
			}
			err := m.call(t.Context(), "env")
			if err == nil {
				t.Errorf("%s without a tenant succeeded", m.name)
			}
			checkNoSentinel(t, m.name+" without a tenant", err)
		}

		closingRoot := t.TempDir()
		hold(t, we.tc.carrier, we.ctx, "closing", closingRoot, true)
		if err := we.tc.WriteFile(we.ctx, "closing", "/dir/f", 0o600, []byte("w")); err != nil {
			t.Errorf("WriteFile into a closing environment: %v", err)
		}
		if got, err := os.ReadFile(filepath.Join(closingRoot, "dir", "f")); err != nil || string(got) != "w" {
			t.Errorf("the closing environment's file holds %q, %v, want %q", got, err, "w")
		}
		if err := we.tc.RemoveFile(we.ctx, "closing", "/dir/f"); err != nil {
			t.Errorf("RemoveFile in a closing environment: %v", err)
		}
		if _, err := os.Lstat(filepath.Join(closingRoot, "dir", "f")); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("the closing environment's file after RemoveFile: %v, want it gone", err)
		}

		key, err := keyOf(we.ctx, "goneroot")
		if err != nil {
			t.Fatal(err)
		}
		we.tc.mu.Lock()
		we.tc.envs[key] = envState{closing: true, root: "/vanished"}
		we.tc.mu.Unlock()
		for _, m := range methods {
			err := m.call(we.ctx, "goneroot")
			switch m.name {
			case "WriteFile", "PlaceDir":
				if !errors.Is(err, delivery.ErrNotRunning) {
					t.Errorf("%s with the root gone = %v, want ErrNotRunning", m.name, err)
				}
			default:
				if err != nil {
					t.Errorf("%s with the root gone = %v, want success", m.name, err)
				}
			}
		}
	})
}

// TestRemoveFile checks that an existing file is deleted, that a missing file,
// a missing parent directory and a root deleted under the open handle each
// succeed, that a symbolic link at the path is deleted without touching its
// target, and that a directory is refused and stays.
func TestRemoveFile(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		we := newWriteEnv(t, e)
		writeTestMkdir(t, filepath.Join(we.root, "dir", "sub"))
		writeTestFile(t, filepath.Join(we.root, "dir", "file"), "x", 0o600)
		writeTestFile(t, filepath.Join(we.root, "dir", "plain"), "x", 0o600)
		writeTestLink(t, filepath.Join(we.outside, "victim"), filepath.Join(we.root, "dir", "link"))
		outsideBefore := writeSnapshot(t, we.outside)

		if err := we.tc.RemoveFile(we.ctx, "env", "/dir/file"); err != nil {
			t.Errorf("RemoveFile of an existing file: %v", err)
		}
		if _, err := os.Lstat(filepath.Join(we.root, "dir", "file")); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("the file after RemoveFile: %v, want it gone", err)
		}
		for _, p := range []string{"/dir/file", "/dir/absent", "/nodir/file", "/nodir/deeper/file", "/dir/file/below", "/dir/plain/below"} {
			if err := we.tc.RemoveFile(we.ctx, "env", p); err != nil {
				t.Errorf("RemoveFile(%s) of what is not there: %v", p, err)
			}
		}
		if got, err := os.ReadFile(filepath.Join(we.root, "dir", "plain")); err != nil || string(got) != "x" {
			t.Errorf("the file below which a delete was tried holds %q, %v, want it kept", got, err)
		}
		if err := we.tc.RemoveFile(we.ctx, "env", "/dir/link"); err != nil {
			t.Errorf("RemoveFile of a symbolic link: %v", err)
		}
		if _, err := os.Lstat(filepath.Join(we.root, "dir", "link")); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("the link after RemoveFile: %v, want it gone", err)
		}
		checkUnchanged(t, we.outside, outsideBefore)

		err := we.tc.RemoveFile(we.ctx, "env", "/dir/sub")
		if !errors.Is(err, nofollow.ErrNotRegular) {
			t.Errorf("RemoveFile of a directory = %v, want an error wrapping ErrNotRegular", err)
		}
		checkNoSentinel(t, "RemoveFile of a directory", err)
		if info, statErr := os.Stat(filepath.Join(we.root, "dir", "sub")); statErr != nil || !info.IsDir() {
			t.Errorf("the directory after a refused RemoveFile: %v, %v, want it kept", info, statErr)
		}

		goneRoot := filepath.Join(t.TempDir(), "root")
		writeTestMkdir(t, filepath.Join(goneRoot, "dir"))
		hold(t, we.tc.carrier, we.ctx, "vanishing", goneRoot, false)
		if err := os.RemoveAll(goneRoot); err != nil {
			t.Fatal(err)
		}
		for _, p := range []string{"/file", "/dir/file"} {
			if err := we.tc.RemoveFile(we.ctx, "vanishing", p); err != nil {
				t.Errorf("RemoveFile(%s) after the root was deleted: %v", p, err)
			}
		}
	})
}

// TestRemoveFileThroughSymlink checks that a symbolic link on a middle level is
// not followed and the file is taken as already gone: the call succeeds and
// nothing outside the root or of the link changes.
func TestRemoveFileThroughSymlink(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		we := newWriteEnv(t, e)
		writeTestLink(t, we.outside, filepath.Join(we.root, "link"))
		writeTestMkdir(t, filepath.Join(we.root, "mid"))
		writeTestLink(t, we.outside, filepath.Join(we.root, "mid", "link"))
		rootBefore := writeSnapshot(t, we.root)
		outsideBefore := writeSnapshot(t, we.outside)

		for _, p := range []string{"/link/victim", "/mid/link/victim"} {
			if err := we.tc.RemoveFile(we.ctx, "env", p); err != nil {
				t.Errorf("RemoveFile(%s) through a symbolic link = %v, want success", p, err)
			}
		}
		checkUnchanged(t, we.outside, outsideBefore)
		checkUnchanged(t, we.root, rootBefore)
	})
}

// TestPlaceDirCreatesLink checks that PlaceDir creates a symbolic link holding
// ref.Path, creates the parents with mode 0700, and that the directory is
// reachable through it.
func TestPlaceDirCreatesLink(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		we := newWriteEnv(t, e)
		dir := filepath.Join(we.outside, "creds", "c1")
		writeTestMkdir(t, dir)
		writeTestFile(t, filepath.Join(dir, "cert"), "pem", 0o600)

		if err := we.tc.PlaceDir(we.ctx, "env", credential.DirRef{Path: dir}, "/home/app/.config/tool"); err != nil {
			t.Fatalf("PlaceDir: %v", err)
		}
		link := filepath.Join(we.root, "home", "app", ".config", "tool")
		if got, err := os.Readlink(link); err != nil || got != dir {
			t.Errorf("the link holds %q, %v, want %q", got, err, dir)
		}
		if got, err := os.ReadFile(filepath.Join(link, "cert")); err != nil || string(got) != "pem" {
			t.Errorf("reading through the link gives %q, %v, want %q", got, err, "pem")
		}
		for _, parent := range []string{"home", "home/app", "home/app/.config"} {
			if info, err := os.Stat(filepath.Join(we.root, parent)); err != nil || info.Mode().Perm() != 0o700 {
				t.Errorf("%s is %v, %v, want mode 0700", parent, info, err)
			}
		}
	})
}

// TestPlaceDirKeepsSameLink checks that placing a directory twice leaves the
// existing link alone: the same inode, and a modification time that was set to
// the past stays there, which a deleted and recreated link would not keep.
func TestPlaceDirKeepsSameLink(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		we := newWriteEnv(t, e)
		ref := credential.DirRef{Path: filepath.Join(we.outside, "dir")}
		if err := we.tc.PlaceDir(we.ctx, "env", ref, "/tool"); err != nil {
			t.Fatalf("PlaceDir: %v", err)
		}
		link := filepath.Join(we.root, "tool")
		past := unix.NsecToTimespec(time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC).UnixNano())
		if err := unix.UtimesNanoAt(unix.AT_FDCWD, link, []unix.Timespec{past, past}, unix.AT_SYMLINK_NOFOLLOW); err != nil {
			t.Fatalf("aging the link: %v", err)
		}
		before, err := os.Lstat(link)
		if err != nil {
			t.Fatal(err)
		}

		for range 2 {
			if err = we.tc.PlaceDir(we.ctx, "env", ref, "/tool"); err != nil {
				t.Fatalf("PlaceDir again: %v", err)
			}
		}
		after, err := os.Lstat(link)
		if err != nil {
			t.Fatal(err)
		}
		if !os.SameFile(before, after) || !after.ModTime().Equal(before.ModTime()) {
			t.Errorf("the link was recreated: it was %v at %v and is now %v at %v",
				before.Sys(), before.ModTime(), after.Sys(), after.ModTime())
		}
		if got, err := os.Readlink(link); err != nil || got != ref.Path {
			t.Errorf("the link holds %q, %v, want %q", got, err, ref.Path)
		}
	})
}

// TestPlaceDirReplacesOtherLink checks that a symbolic link holding another
// path is replaced by one holding ref.Path, including a link to a path that
// does not exist, and that nothing the old link pointed to changes.
func TestPlaceDirReplacesOtherLink(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		we := newWriteEnv(t, e)
		outsideBefore := writeSnapshot(t, we.outside)
		for _, old := range []string{we.outside, "/nonexistent/dangling", "relative"} {
			link := filepath.Join(we.root, "tool")
			if err := os.RemoveAll(link); err != nil {
				t.Fatal(err)
			}
			writeTestLink(t, old, link)
			ref := credential.DirRef{Path: filepath.Join(we.outside, "new")}
			if err := we.tc.PlaceDir(we.ctx, "env", ref, "/tool"); err != nil {
				t.Fatalf("PlaceDir over a link to %q: %v", old, err)
			}
			if got, err := os.Readlink(link); err != nil || got != ref.Path {
				t.Errorf("the link replacing one to %q holds %q, %v, want %q", old, got, err, ref.Path)
			}
			if names := writeEntries(t, we.root); !slices.Equal(names, []string{"tool"}) {
				t.Errorf("the root holds %v, want only tool", names)
			}
		}
		checkUnchanged(t, we.outside, outsideBefore)
	})
}

// TestPlaceDirRefusesRealDir checks that a real directory or a regular file at
// the target is refused with an error and stays with its content, and that a
// symbolic link above the target is refused without changing what it points to.
func TestPlaceDirRefusesRealDir(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		we := newWriteEnv(t, e)
		ref := credential.DirRef{Path: filepath.Join(we.outside, "dir")}
		writeTestMkdir(t, filepath.Join(we.root, "realdir"))
		writeTestFile(t, filepath.Join(we.root, "realdir", "inside"), "mine", 0o600)
		writeTestFile(t, filepath.Join(we.root, "regular"), "mine", 0o600)
		writeTestLink(t, we.outside, filepath.Join(we.root, "up"))
		rootBefore := writeSnapshot(t, we.root)
		outsideBefore := writeSnapshot(t, we.outside)

		for _, target := range []string{"/realdir", "/regular"} {
			err := we.tc.PlaceDir(we.ctx, "env", ref, target)
			if !errors.Is(err, fs.ErrExist) {
				t.Errorf("PlaceDir over %s = %v, want an error wrapping fs.ErrExist", target, err)
			}
			checkNoSentinel(t, "PlaceDir over "+target, err)
		}
		err := we.tc.PlaceDir(we.ctx, "env", ref, "/up/tool")
		if !errors.Is(err, nofollow.ErrSymlink) {
			t.Errorf("PlaceDir below a symbolic link = %v, want an error wrapping ErrSymlink", err)
		}
		checkUnchanged(t, we.root, rootBefore)
		checkUnchanged(t, we.outside, outsideBefore)
	})
}

// TestUnplaceDir checks that UnplaceDir deletes the link and not the
// directory it points to, leaves a real directory or a regular file at the
// target alone, and succeeds when there is nothing at the target, when the
// parent is missing or is a symbolic link, and when called twice.
func TestUnplaceDir(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		we := newWriteEnv(t, e)
		dir := filepath.Join(we.outside, "dir")
		writeTestMkdir(t, dir)
		writeTestFile(t, filepath.Join(dir, "cert"), "pem", 0o600)
		ref := credential.DirRef{Path: dir}
		writeTestMkdir(t, filepath.Join(we.root, "realdir"))
		writeTestFile(t, filepath.Join(we.root, "realdir", "inside"), "mine", 0o600)
		writeTestFile(t, filepath.Join(we.root, "regular"), "mine", 0o600)
		writeTestLink(t, we.outside, filepath.Join(we.root, "up"))
		if err := we.tc.PlaceDir(we.ctx, "env", ref, "/home/tool"); err != nil {
			t.Fatalf("PlaceDir: %v", err)
		}
		outsideBefore := writeSnapshot(t, we.outside)

		for range 2 {
			if err := we.tc.UnplaceDir(we.ctx, "env", "/home/tool"); err != nil {
				t.Errorf("UnplaceDir: %v", err)
			}
			if _, err := os.Lstat(filepath.Join(we.root, "home", "tool")); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("the link after UnplaceDir: %v, want it gone", err)
			}
		}
		checkUnchanged(t, we.outside, outsideBefore)

		rootBefore := writeSnapshot(t, we.root)
		for _, target := range []string{"/realdir", "/regular", "/absent", "/nodir/tool", "/regular/below", "/up/dir"} {
			if err := we.tc.UnplaceDir(we.ctx, "env", target); err != nil {
				t.Errorf("UnplaceDir(%s) = %v, want success", target, err)
			}
		}
		checkUnchanged(t, we.root, rootBefore)
		checkUnchanged(t, we.outside, outsideBefore)

		if err := we.tc.UnplaceDir(we.ctx, "env", "/up"); err != nil {
			t.Errorf("UnplaceDir of a link to a directory: %v", err)
		}
		if _, err := os.Lstat(filepath.Join(we.root, "up")); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("the link at /up after UnplaceDir: %v, want it gone", err)
		}
		checkUnchanged(t, we.outside, outsideBefore)
	})
}
