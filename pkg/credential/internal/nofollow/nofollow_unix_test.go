//go:build unix

package nofollow

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/vislake/speed/pkg/core/coretest"
)

func openRoot(t *testing.T) (*Root, string) {
	t.Helper()
	dir := t.TempDir()
	r, err := Open(dir)
	if err != nil {
		t.Fatalf("Open(%q): %v", dir, err)
	}
	t.Cleanup(func() { _ = r.Close() })
	return r, dir
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("writing %s: %v", path, err)
	}
}

func mkdir(t *testing.T, path string) {
	t.Helper()
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatalf("creating %s: %v", path, err)
	}
}

func symlink(t *testing.T, target, path string) {
	t.Helper()
	if err := os.Symlink(target, path); err != nil {
		t.Fatalf("linking %s: %v", path, err)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading %s: %v", path, err)
	}
	return string(data)
}

func setUmask(t *testing.T, mask int) {
	t.Helper()
	old := unix.Umask(mask)
	t.Cleanup(func() { unix.Umask(old) })
}

func snapshot(t *testing.T, dir string) map[string]string {
	t.Helper()
	got := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := os.Lstat(path)
		if err != nil {
			return err
		}
		detail := ""
		switch {
		case info.Mode()&fs.ModeSymlink != 0:
			detail, err = os.Readlink(path)
		case info.Mode().IsRegular():
			var data []byte
			data, err = os.ReadFile(path)
			detail = string(data)
		}
		got[path] = fmt.Sprintf("%v %s", info.Mode(), detail)
		return err
	})
	if err != nil {
		t.Fatalf("snapshotting %s: %v", dir, err)
	}
	return got
}

func within(t *testing.T, what string, f func() error) error {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- f() }()
	select {
	case err := <-done:
		return err
	case <-time.After(coretest.Scale(5 * time.Second)):
		t.Fatalf("%s did not return", what)
		return nil
	}
}

func names(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("listing %s: %v", dir, err)
	}
	var out []string
	for _, entry := range entries {
		out = append(out, entry.Name())
	}
	return out
}

// TestRefusesSymlinkAtAnyLevel checks that every method fails with ErrSymlink when the first or a
// middle level of the path is a symbolic link, and leaves the directory the link points to unchanged.
func TestRefusesSymlinkAtAnyLevel(t *testing.T) {
	r, root := openRoot(t)
	outside := t.TempDir()
	writeFile(t, filepath.Join(outside, "secret"), "s3cret")
	mkdir(t, filepath.Join(outside, "emptydir"))
	symlink(t, outside, filepath.Join(root, "link"))
	mkdir(t, filepath.Join(root, "sub"))
	symlink(t, outside, filepath.Join(root, "sub", "link"))

	ops := []struct {
		name   string
		target string
		call   func(name string) error
	}{
		{"Lstat", "secret", func(n string) error { _, err := r.Lstat(n); return err }},
		{"ReadFile", "secret", func(n string) error { _, err := r.ReadFile(n, 1<<20); return err }},
		{"WriteFile", "new", func(n string) error { return r.WriteFile(n, 0o600, []byte("x")) }},
		{"MkdirAll", "a/b", func(n string) error { return r.MkdirAll(n, 0o700) }},
		{"Mkdir", "newdir", func(n string) error { return r.Mkdir(n, 0o700) }},
		{"Remove", "secret", r.Remove},
		{"Rmdir", "emptydir", r.Rmdir},
		{"Touch", "touched", r.Touch},
		{"Symlink", "newlink", func(n string) error { return r.Symlink("elsewhere", n) }},
		{"Flock", "lock", func(n string) error {
			unlock, err := r.Flock(t.Context(), n)
			if err == nil {
				unlock()
			}
			return err
		}},
	}
	for _, prefix := range []string{"link", "sub/link"} {
		for _, op := range ops {
			t.Run(op.name+"/"+prefix, func(t *testing.T) {
				before := snapshot(t, outside)
				name := prefix + "/" + op.target
				if err := op.call(name); !errors.Is(err, ErrSymlink) {
					t.Errorf("%s(%q) = %v, want ErrSymlink", op.name, name, err)
				}
				if after := snapshot(t, outside); !maps.Equal(before, after) {
					t.Errorf("%s(%q) changed the directory behind the link:\nbefore %v\nafter  %v", op.name, name, before, after)
				}
			})
		}
	}
}

// TestFinalSymlinkAndSpecialFiles checks that a final symbolic link is refused but described by Lstat,
// and that a directory or a pipe is refused as not regular without blocking.
func TestFinalSymlinkAndSpecialFiles(t *testing.T) {
	r, root := openRoot(t)
	outside := t.TempDir()
	target := filepath.Join(outside, "target")
	writeFile(t, target, "outside")
	writeFile(t, filepath.Join(root, "file"), "data")
	symlink(t, target, filepath.Join(root, "flink"))
	mkdir(t, filepath.Join(root, "dir"))
	if err := unix.Mkfifo(filepath.Join(root, "fifo"), 0o600); err != nil {
		t.Fatalf("creating the pipe: %v", err)
	}

	calls := map[string]func(name string) error{
		"ReadFile":  func(n string) error { _, err := r.ReadFile(n, 1<<20); return err },
		"WriteFile": func(n string) error { return r.WriteFile(n, 0o600, []byte("new")) },
		"Touch":     r.Touch,
		"Flock": func(n string) error {
			unlock, err := r.Flock(t.Context(), n)
			if err == nil {
				unlock()
			}
			return err
		},
	}
	for opName, call := range calls {
		if err := within(t, opName+" on a symbolic link", func() error { return call("flink") }); !errors.Is(err, ErrSymlink) {
			t.Errorf("%s(flink) = %v, want ErrSymlink", opName, err)
		}
		for _, name := range []string{"dir", "fifo"} {
			if err := within(t, opName+" on "+name, func() error { return call(name) }); !errors.Is(err, ErrNotRegular) {
				t.Errorf("%s(%s) = %v, want ErrNotRegular", opName, name, err)
			}
		}
	}
	if got := readFile(t, target); got != "outside" {
		t.Errorf("the file behind the link holds %q, want it unchanged", got)
	}

	info, err := r.Lstat("flink")
	if err != nil {
		t.Fatalf("Lstat(flink): %v", err)
	}
	if info.Mode()&fs.ModeSymlink == 0 || info.Name() != "flink" {
		t.Errorf("Lstat(flink) = %v %q, want the link itself", info.Mode(), info.Name())
	}
	if info, err = r.Lstat("fifo"); err != nil || info.Mode()&fs.ModeNamedPipe == 0 {
		t.Errorf("Lstat(fifo) = %v, %v, want a named pipe", info, err)
	}
	if info, err = r.Lstat("dir"); err != nil || !info.IsDir() {
		t.Errorf("Lstat(dir) = %v, %v, want a directory", info, err)
	}
	if info, err = r.Lstat("file"); err != nil || !info.Mode().IsRegular() || info.Size() != 4 {
		t.Errorf("Lstat(file) = %v, %v, want a regular file of 4 bytes", info, err)
	}
}

// TestReadFileLimit checks that ReadFile returns files up to the limit and refuses larger ones.
func TestReadFileLimit(t *testing.T) {
	r, root := openRoot(t)
	writeFile(t, filepath.Join(root, "ten"), "0123456789")
	writeFile(t, filepath.Join(root, "empty"), "")
	big := strings.Repeat("0123456789abcdef", 1<<14)
	writeFile(t, filepath.Join(root, "big"), big)

	if got, err := r.ReadFile("ten", 10); err != nil || string(got) != "0123456789" {
		t.Errorf("ReadFile(ten, 10) = %q, %v, want the content", got, err)
	}
	got, err := r.ReadFile("ten", 9)
	if !errors.Is(err, errTooLarge) || got != nil {
		t.Errorf("ReadFile(ten, 9) = %q, %v, want errTooLarge and no data", got, err)
	}
	if got, err := r.ReadFile("empty", 0); err != nil || got == nil || len(got) != 0 {
		t.Errorf("ReadFile(empty, 0) = %q, %v, want an empty slice", got, err)
	}
	if got, err := r.ReadFile("big", int64(len(big))); err != nil || string(got) != big {
		t.Errorf("ReadFile(big, %d) returned %d bytes, %v, want the whole file", len(big), len(got), err)
	}
	if got, err := r.ReadFile("big", int64(len(big))-1); !errors.Is(err, errTooLarge) || got != nil {
		t.Errorf("ReadFile(big, %d) = %d bytes, %v, want errTooLarge", len(big)-1, len(got), err)
	}
}

// TestReadFileNeverReadsPastLimit checks that, while a file keeps growing under the reader, no read
// is handed room that would take the total past limit+1 bytes, and that the read ends in errTooLarge.
func TestReadFileNeverReadsPastLimit(t *testing.T) {
	r, root := openRoot(t)
	writeFile(t, filepath.Join(root, "ten"), "0123456789")
	for _, limit := range []int64{10, 100, 1000} {
		t.Run(fmt.Sprint(limit), func(t *testing.T) {
			total := 0
			readFD = func(_ int, p []byte) (int, error) {
				if int64(total+len(p)) > limit+1 {
					t.Errorf("read offered %d bytes after %d were read, past the limit %d plus one", len(p), total, limit)
				}
				total += len(p)
				return len(p), nil
			}
			t.Cleanup(func() { readFD = unix.Read })
			got, err := r.ReadFile("ten", limit)
			if !errors.Is(err, errTooLarge) || got != nil {
				t.Errorf("ReadFile(ten, %d) of a growing file = %d bytes, %v, want errTooLarge", limit, len(got), err)
			}
		})
	}
}

// TestReadFileLimitMaxInt64 checks that the largest limit neither overflows the read bound nor
// refuses a file, including once the buffer has to grow.
func TestReadFileLimitMaxInt64(t *testing.T) {
	r, root := openRoot(t)
	writeFile(t, filepath.Join(root, "ten"), "0123456789")
	if got, err := r.ReadFile("ten", math.MaxInt64); err != nil || string(got) != "0123456789" {
		t.Errorf("ReadFile(ten, MaxInt64) = %q, %v, want the content", got, err)
	}

	calls := 0
	readFD = func(_ int, p []byte) (int, error) {
		calls++
		if calls == 1 {
			return len(p), nil
		}
		if len(p) == 0 {
			t.Errorf("read %d was offered no room", calls)
		}
		return 0, nil
	}
	t.Cleanup(func() { readFD = unix.Read })
	if got, err := r.ReadFile("ten", math.MaxInt64); err != nil || len(got) == 0 {
		t.Errorf("ReadFile(ten, MaxInt64) with a full buffer = %d bytes, %v, want the data read", len(got), err)
	}
	if calls != 2 {
		t.Errorf("ReadFile made %d reads, want 2", calls)
	}
}

// TestWriteFileRenames checks that WriteFile gives the exact permissions despite the umask, replaces
// an existing file as a whole by renaming, and leaves no temporary file when it fails.
func TestWriteFileRenames(t *testing.T) {
	setUmask(t, 0o077)
	r, root := openRoot(t)
	mkdir(t, filepath.Join(root, "d"))
	path := filepath.Join(root, "a")

	if err := r.WriteFile("a", 0o640, []byte("first version")); err != nil {
		t.Fatalf("WriteFile(a): %v", err)
	}
	if got := readFile(t, path); got != "first version" {
		t.Errorf("a holds %q", got)
	}
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if before.Mode().Perm() != 0o640 {
		t.Errorf("a has permissions %v, want 0640", before.Mode().Perm())
	}

	if err = r.WriteFile("a", 0o604, []byte("2nd")); err != nil {
		t.Fatalf("replacing a: %v", err)
	}
	after, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, path); got != "2nd" || after.Mode().Perm() != 0o604 {
		t.Errorf("a holds %q with %v, want %q with 0604", got, after.Mode().Perm(), "2nd")
	}
	if os.SameFile(before, after) {
		t.Errorf("replacing a rewrote the existing file instead of renaming a new one over it")
	}
	if err := r.WriteFile("d/b", 0o600, nil); err != nil {
		t.Errorf("WriteFile(d/b): %v", err)
	}
	if got := names(t, root); len(got) != 2 {
		t.Errorf("the root holds %v, want only a and d", got)
	}

	renameat = func(int, string, int, string) error { return unix.EIO }
	t.Cleanup(func() { renameat = unix.Renameat })
	if err := r.WriteFile("a", 0o600, []byte("never")); !errors.Is(err, unix.EIO) {
		t.Errorf("WriteFile(a) with a failing rename = %v, want EIO", err)
	}
	if got := readFile(t, path); got != "2nd" {
		t.Errorf("a holds %q after the failed write, want it unchanged", got)
	}
	if got := names(t, root); len(got) != 2 {
		t.Errorf("the root holds %v after the failed write, want no temporary file", got)
	}
}

// TestMkdirAllParents checks that MkdirAll creates each missing level with the exact permissions,
// uses existing directories as they are, and refuses a symbolic link or a file on the way.
func TestMkdirAllParents(t *testing.T) {
	setUmask(t, 0o077)
	r, root := openRoot(t)
	existing := filepath.Join(root, "a")
	mkdir(t, existing)
	if err := os.Chmod(existing, 0o711); err != nil {
		t.Fatal(err)
	}

	if err := r.MkdirAll("a/b/c", 0o750); err != nil {
		t.Fatalf("MkdirAll(a/b/c): %v", err)
	}
	for path, want := range map[string]fs.FileMode{"a": 0o711, "a/b": 0o750, "a/b/c": 0o750} {
		info, err := os.Stat(filepath.Join(root, path))
		if err != nil || !info.IsDir() || info.Mode().Perm() != want {
			t.Errorf("%s = %v, %v, want a directory with %v", path, info, err, want)
		}
	}
	if err := r.MkdirAll("a/b/c", 0o700); err != nil {
		t.Errorf("MkdirAll on existing directories: %v", err)
	}
	if err := r.Mkdir("a/d", 0o755); err != nil {
		t.Fatalf("Mkdir(a/d): %v", err)
	}
	if info, err := os.Stat(filepath.Join(root, "a", "d")); err != nil || info.Mode().Perm() != 0o755 {
		t.Errorf("a/d = %v, %v, want 0755", info, err)
	}
	if err := r.Mkdir("a/d", 0o755); !errors.Is(err, fs.ErrExist) {
		t.Errorf("Mkdir on an existing directory = %v, want ErrExist", err)
	}

	writeFile(t, filepath.Join(root, "f"), "file")
	if err := r.MkdirAll("f/x", 0o700); !errors.Is(err, unix.ENOTDIR) || errors.Is(err, ErrSymlink) {
		t.Errorf("MkdirAll through a file = %v, want ENOTDIR", err)
	}

	outside := t.TempDir()
	symlink(t, outside, filepath.Join(root, "link"))
	for _, name := range []string{"link/x/y", "link"} {
		if err := r.MkdirAll(name, 0o700); !errors.Is(err, ErrSymlink) {
			t.Errorf("MkdirAll(%s) = %v, want ErrSymlink", name, err)
		}
	}
	if got := names(t, outside); len(got) != 0 {
		t.Errorf("the directory behind the link holds %v, want it empty", got)
	}
}

// TestRemoveAndSymlink checks that Remove and Rmdir delete a link rather than its target, that Remove
// of a missing path succeeds, and that Symlink writes the target as given.
func TestRemoveAndSymlink(t *testing.T) {
	r, root := openRoot(t)
	outside := t.TempDir()
	writeFile(t, filepath.Join(outside, "target"), "kept")

	if err := r.Remove("missing"); err != nil {
		t.Errorf("Remove(missing) = %v, want nil", err)
	}
	if err := r.Remove("missing/deeper/file"); err != nil {
		t.Errorf("Remove(missing/deeper/file) = %v, want nil", err)
	}

	writeFile(t, filepath.Join(root, "f"), "x")
	if err := r.Remove("f"); err != nil {
		t.Errorf("Remove(f): %v", err)
	}
	if _, err := os.Lstat(filepath.Join(root, "f")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("f still exists: %v", err)
	}

	for _, target := range []string{filepath.Join(outside, "target"), "../relative/target"} {
		if err := r.Symlink(target, "l"); err != nil {
			t.Fatalf("Symlink(%q, l): %v", target, err)
		}
		if got, err := os.Readlink(filepath.Join(root, "l")); err != nil || got != target {
			t.Errorf("the link holds %q, %v, want %q", got, err, target)
		}
		if err := r.Symlink(target, "l"); !errors.Is(err, fs.ErrExist) {
			t.Errorf("Symlink over an existing name = %v, want ErrExist", err)
		}
		if err := r.Remove("l"); err != nil {
			t.Errorf("Remove(l): %v", err)
		}
	}
	if got := readFile(t, filepath.Join(outside, "target")); got != "kept" {
		t.Errorf("the target holds %q after removing links, want it kept", got)
	}

	for _, remove := range []func(string) error{r.Remove, r.Rmdir} {
		if err := r.Symlink(outside, "dirlink"); err != nil {
			t.Fatal(err)
		}
		if err := remove("dirlink"); err != nil {
			t.Errorf("removing a link to a directory: %v", err)
		}
		if _, err := os.Lstat(filepath.Join(root, "dirlink")); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("dirlink still exists: %v", err)
		}
		if got := readFile(t, filepath.Join(outside, "target")); got != "kept" {
			t.Errorf("the directory behind the link changed: target holds %q", got)
		}
	}

	mkdir(t, filepath.Join(root, "empty"))
	mkdir(t, filepath.Join(root, "full"))
	writeFile(t, filepath.Join(root, "full", "x"), "x")
	if err := r.Remove("empty"); !errors.Is(err, ErrNotRegular) {
		t.Errorf("Remove(empty directory) = %v, want ErrNotRegular", err)
	}
	if err := r.Rmdir("empty"); err != nil {
		t.Errorf("Rmdir(empty): %v", err)
	}
	if err := r.Rmdir("full"); !errors.Is(err, unix.ENOTEMPTY) {
		t.Errorf("Rmdir(full) = %v, want ENOTEMPTY", err)
	}
	if err := r.Rmdir("missing"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Rmdir(missing) = %v, want ErrNotExist", err)
	}
}

// TestWalkSkipsSpecialFiles checks that Walk hands over regular files with their relative paths and
// sizes, counts links, pipes and sockets as skipped without entering linked directories, and stops on
// an error from the callback.
func TestWalkSkipsSpecialFiles(t *testing.T) {
	r, root := openRoot(t)
	outside := t.TempDir()
	writeFile(t, filepath.Join(outside, "secret.txt"), "secret")
	writeFile(t, filepath.Join(root, "a.txt"), "abc")
	mkdir(t, filepath.Join(root, "sub"))
	writeFile(t, filepath.Join(root, "sub", "b.txt"), "de")
	mkdir(t, filepath.Join(root, "sub", "deep"))
	writeFile(t, filepath.Join(root, "sub", "deep", "c.txt"), "f")
	mkdir(t, filepath.Join(root, "empty"))
	symlink(t, filepath.Join(root, "a.txt"), filepath.Join(root, "link"))
	symlink(t, outside, filepath.Join(root, "dirlink"))
	if err := unix.Mkfifo(filepath.Join(root, "fifo"), 0o600); err != nil {
		t.Fatalf("creating the pipe: %v", err)
	}
	t.Chdir(root)
	sock, err := unix.Socket(unix.AF_UNIX, unix.SOCK_STREAM, 0)
	if err != nil {
		t.Fatalf("creating the socket: %v", err)
	}
	if err = unix.Bind(sock, &unix.SockaddrUnix{Name: "sock"}); err != nil {
		_ = unix.Close(sock)
		t.Fatalf("binding the socket: %v", err)
	}
	if err = unix.Close(sock); err != nil {
		t.Fatal(err)
	}

	type seen struct {
		rel  string
		name string
		size int64
	}
	var got []seen
	skipped, err := r.Walk(func(rel string, info fs.FileInfo) error {
		if !info.Mode().IsRegular() {
			t.Errorf("%s was handed over with mode %v", rel, info.Mode())
		}
		if _, lstatErr := r.Lstat(rel); lstatErr != nil {
			t.Errorf("Lstat(%s) inside the walk: %v", rel, lstatErr)
		}
		got = append(got, seen{rel, info.Name(), info.Size()})
		return nil
	})
	if err != nil {
		t.Fatalf("Walk: %v", err)
	}
	want := []seen{{"a.txt", "a.txt", 3}, {"sub/b.txt", "sub/b.txt", 2}, {"sub/deep/c.txt", "sub/deep/c.txt", 1}}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("Walk handed over %v, want %v", got, want)
	}
	if skipped != 4 {
		t.Errorf("Walk skipped %d entries, want 4 (link, dirlink, fifo, sock)", skipped)
	}

	stop := errors.New("stop")
	calls := 0
	if _, err = r.Walk(func(string, fs.FileInfo) error { calls++; return stop }); !errors.Is(err, stop) || calls != 1 {
		t.Errorf("Walk with a failing callback = %v after %d calls, want the callback's error after 1", err, calls)
	}
}

// TestFlockExclusive checks that two holders exclude each other, that the waiting one gets the lock
// once the first releases it, that its context ends the wait, and that unlock may be repeated.
func TestFlockExclusive(t *testing.T) {
	r, _ := openRoot(t)
	ctx := t.Context()

	first, err := r.Flock(ctx, "lock")
	if err != nil {
		t.Fatalf("first Flock: %v", err)
	}
	shortCtx := func() (context.Context, context.CancelFunc) {
		return context.WithTimeout(ctx, coretest.Scale(100*time.Millisecond))
	}
	waitCtx, cancel := shortCtx()
	if _, err = r.Flock(waitCtx, "lock"); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Flock on a held lock = %v, want the context's deadline error", err)
	}
	cancel()

	type result struct {
		unlock func()
		err    error
	}
	acquired := make(chan result, 1)
	go func() {
		unlock, lockErr := r.Flock(ctx, "lock")
		acquired <- result{unlock, lockErr}
	}()
	first()
	first()
	var second result
	select {
	case second = <-acquired:
	case <-time.After(coretest.Scale(10 * time.Second)):
		t.Fatal("the waiting Flock did not get the lock after the first holder released it")
	}
	if second.err != nil {
		t.Fatalf("the waiting Flock: %v", second.err)
	}
	waitCtx, cancel = shortCtx()
	if _, err = r.Flock(waitCtx, "lock"); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Flock while the second holder has the lock = %v, want the context's deadline error", err)
	}
	cancel()
	second.unlock()

	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err = r.Flock(canceled, "lock"); !errors.Is(err, context.Canceled) {
		t.Errorf("Flock with a canceled context = %v, want context.Canceled", err)
	}
	third, err := r.Flock(ctx, "lock")
	if err != nil {
		t.Fatalf("Flock after both releases: %v", err)
	}
	third()
}

// TestRejectsInvalidNames checks that names that are absolute, contain "..", empty elements or a
// trailing slash are refused by every method, and that a missing path reports ErrNotExist with the
// relative name.
func TestRejectsInvalidNames(t *testing.T) {
	r, root := openRoot(t)
	ops := map[string]func(name string) error{
		"Lstat":     func(n string) error { _, err := r.Lstat(n); return err },
		"ReadFile":  func(n string) error { _, err := r.ReadFile(n, 1); return err },
		"WriteFile": func(n string) error { return r.WriteFile(n, 0o600, nil) },
		"MkdirAll":  func(n string) error { return r.MkdirAll(n, 0o700) },
		"Mkdir":     func(n string) error { return r.Mkdir(n, 0o700) },
		"Remove":    r.Remove,
		"Rmdir":     r.Rmdir,
		"Touch":     r.Touch,
		"Symlink":   func(n string) error { return r.Symlink("target", n) },
		"Flock": func(n string) error {
			unlock, err := r.Flock(t.Context(), n)
			if err == nil {
				unlock()
			}
			return err
		},
	}
	invalid := []string{"/abs", "/", "../x", "..", "a/../b", "a//b", "a/", "", "./a", "a/.", "."}
	for opName, call := range ops {
		for _, name := range invalid {
			if opName == "Lstat" && name == "." {
				continue
			}
			if err := call(name); !errors.Is(err, fs.ErrInvalid) {
				t.Errorf("%s(%q) = %v, want ErrInvalid", opName, name, err)
			}
		}
	}
	if info, err := r.Lstat("."); err != nil || !info.IsDir() || info.Name() != "." {
		t.Errorf("Lstat(.) = %v, %v, want the root directory", info, err)
	}
	if got := names(t, root); len(got) != 0 {
		t.Errorf("rejected names created %v", got)
	}

	missing := map[string]string{
		"Lstat":     "missing/deeper",
		"ReadFile":  "missing/deeper",
		"WriteFile": "missing/deeper",
		"Mkdir":     "missing/deeper",
		"Rmdir":     "missing/deeper",
		"Touch":     "missing/deeper",
		"Symlink":   "missing/deeper",
		"Flock":     "missing/deeper",
	}
	for opName, name := range missing {
		err := ops[opName](name)
		if !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s(%q) = %v, want ErrNotExist", opName, name, err)
			continue
		}
		if text := err.Error(); !strings.Contains(text, name) || strings.Contains(text, root) {
			t.Errorf("%s(%q) error %q, want the relative name and no absolute path", opName, name, text)
		}
	}
	for _, name := range []string{"missing", "missing/deeper"} {
		if err := ops["ReadFile"](name); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("ReadFile(%q) = %v, want ErrNotExist", name, err)
		}
	}
}

// TestOpen checks that Open resolves the directory it is given in the usual way and fails for a path
// that is missing or not a directory.
func TestOpen(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "f"), "data")
	link := filepath.Join(t.TempDir(), "link")
	symlink(t, dir, link)

	r, err := Open(link)
	if err != nil {
		t.Fatalf("Open through a symbolic link: %v", err)
	}
	defer func() { _ = r.Close() }()
	if got, err := r.ReadFile("f", 10); err != nil || !bytes.Equal(got, []byte("data")) {
		t.Errorf("ReadFile(f) = %q, %v", got, err)
	}
	if _, err := Open(filepath.Join(dir, "missing")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Open(missing) = %v, want ErrNotExist", err)
	}
	if _, err := Open(filepath.Join(dir, "f")); !errors.Is(err, unix.ENOTDIR) {
		t.Errorf("Open(file) = %v, want ENOTDIR", err)
	}
}

// TestClosedRootRefusesCalls checks that every method fails with fs.ErrClosed after Close, Close included.
func TestClosedRootRefusesCalls(t *testing.T) {
	r, _ := openRoot(t)
	if err := r.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	checks := map[string]error{
		"Close":     r.Close(),
		"Lstat":     func() error { _, err := r.Lstat("a"); return err }(),
		"ReadFile":  func() error { _, err := r.ReadFile("a", 1); return err }(),
		"WriteFile": r.WriteFile("a", 0o600, nil),
		"MkdirAll":  r.MkdirAll("a", 0o700),
		"Mkdir":     r.Mkdir("a", 0o700),
		"Remove":    r.Remove("a"),
		"Rmdir":     r.Rmdir("a"),
		"Touch":     r.Touch("a"),
		"Symlink":   r.Symlink("t", "a"),
		"Walk":      func() error { _, err := r.Walk(func(string, fs.FileInfo) error { return nil }); return err }(),
		"Flock":     func() error { _, err := r.Flock(t.Context(), "a"); return err }(),
	}
	for name, err := range checks {
		if !errors.Is(err, fs.ErrClosed) {
			t.Errorf("%s after Close = %v, want ErrClosed", name, err)
		}
	}
}

// TestCreatedLockFilesKeepMode0600 checks that Touch and Flock give a file they create exactly mode
// 0600 although the umask would remove the owner's write bit, and leave the mode of an existing file.
func TestCreatedLockFilesKeepMode0600(t *testing.T) {
	r, root := openRoot(t)
	setUmask(t, 0o277)
	create := map[string]func(name string) error{
		"Touch": r.Touch,
		"Flock": func(name string) error {
			unlock, err := r.Flock(t.Context(), name)
			if err == nil {
				unlock()
			}
			return err
		},
	}
	for _, method := range []string{"Touch", "Flock"} {
		t.Run(method, func(t *testing.T) {
			path := filepath.Join(root, strings.ToLower(method))
			if err := create[method](strings.ToLower(method)); err != nil {
				t.Fatalf("%s creating: %v", method, err)
			}
			info, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			if info.Mode().Perm() != 0o600 {
				t.Errorf("created file has mode %v, want 0600", info.Mode().Perm())
			}

			existing := path + "-existing"
			writeFile(t, existing, "keep")
			if err = os.Chmod(existing, 0o640); err != nil {
				t.Fatal(err)
			}
			if err = create[method](strings.ToLower(method) + "-existing"); err != nil {
				t.Fatalf("%s on an existing file: %v", method, err)
			}
			if info, err = os.Stat(existing); err != nil {
				t.Fatal(err)
			}
			if info.Mode().Perm() != 0o640 {
				t.Errorf("existing file has mode %v, want 0640 unchanged", info.Mode().Perm())
			}
		})
	}
}

// TestTouchCreatesAndRefreshes checks that Touch creates a missing file with mode 0600 and moves the
// modification time of an existing one to now without changing its content.
func TestTouchCreatesAndRefreshes(t *testing.T) {
	r, root := openRoot(t)
	path := filepath.Join(root, "t")
	if err := r.Touch("t"); err != nil {
		t.Fatalf("Touch creating: %v", err)
	}
	if info, err := os.Stat(path); err != nil || info.Size() != 0 || info.Mode().Perm() != 0o600 {
		t.Errorf("t = %v, %v, want an empty file with 0600", info, err)
	}
	writeFile(t, path, "keep")
	old := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	if err := r.Touch("t"); err != nil {
		t.Fatalf("Touch refreshing: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if time.Since(info.ModTime()) > time.Hour {
		t.Errorf("the modification time is %v, want it moved to now", info.ModTime())
	}
	if got := readFile(t, path); got != "keep" {
		t.Errorf("t holds %q, want it unchanged", got)
	}
}

// TestReadlink checks that Readlink returns the stored target of a link on the last level as written,
// including a dangling, a relative and a very long one, refuses a link on a middle level, and fails
// with fs.ErrInvalid on a last level that is not a link, fs.ErrNotExist on a missing path, and
// fs.ErrClosed after Close.
func TestReadlink(t *testing.T) {
	r, root := openRoot(t)
	outside := t.TempDir()
	long := "/" + strings.Repeat("d/", 280) + "end"
	symlink(t, outside, filepath.Join(root, "abs"))
	symlink(t, "../relative/target", filepath.Join(root, "rel"))
	symlink(t, "/nonexistent/dangling", filepath.Join(root, "dangling"))
	symlink(t, long, filepath.Join(root, "long"))
	mkdir(t, filepath.Join(root, "sub"))
	symlink(t, "inner", filepath.Join(root, "sub", "link"))
	symlink(t, outside, filepath.Join(root, "via"))
	writeFile(t, filepath.Join(outside, "file"), "x")
	symlink(t, "file", filepath.Join(outside, "inner-link"))
	writeFile(t, filepath.Join(root, "regular"), "x")

	for name, want := range map[string]string{
		"abs":      outside,
		"rel":      "../relative/target",
		"dangling": "/nonexistent/dangling",
		"long":     long,
		"sub/link": "inner",
	} {
		if got, err := r.Readlink(name); err != nil || got != want {
			t.Errorf("Readlink(%q) = %q, %v, want %q", name, got, err, want)
		}
	}

	if _, err := r.Readlink("via/inner-link"); !errors.Is(err, ErrSymlink) {
		t.Errorf("Readlink through a link on a middle level = %v, want ErrSymlink", err)
	}
	for _, name := range []string{"regular", "sub"} {
		if _, err := r.Readlink(name); !errors.Is(err, fs.ErrInvalid) {
			t.Errorf("Readlink(%q), which is not a link = %v, want fs.ErrInvalid", name, err)
		}
	}
	for _, name := range []string{"absent", "sub/absent", "nodir/link"} {
		if _, err := r.Readlink(name); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("Readlink(%q), which does not exist = %v, want fs.ErrNotExist", name, err)
		}
	}
	for _, name := range []string{"", ".", "/abs", "sub/../abs", "sub/"} {
		if _, err := r.Readlink(name); !errors.Is(err, fs.ErrInvalid) {
			t.Errorf("Readlink(%q) = %v, want fs.ErrInvalid", name, err)
		}
	}
	if err := r.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if _, err := r.Readlink("abs"); !errors.Is(err, fs.ErrClosed) {
		t.Errorf("Readlink after Close = %v, want fs.ErrClosed", err)
	}
}
