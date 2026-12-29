package wire

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/core/coretest"
)

type openResult struct {
	file *os.File
	err  error
}

// openWithin runs OpenRegular and fails the test when it does not return in time.
func openWithin(t *testing.T, path string, flag int) openResult {
	t.Helper()
	done := make(chan openResult, 1)
	go func() {
		f, err := OpenRegular(path, flag, 0o600)
		done <- openResult{f, err}
	}()
	select {
	case r := <-done:
		return r
	case <-time.After(coretest.Scale(10 * time.Second)):
		t.Fatalf("OpenRegular(%s, %#x) did not return", path, flag)
		return openResult{}
	}
}

// TestOpenRegularRefusesSymlinkAndFifo checks that opening a symbolic link, a named pipe or a
// directory for reading or writing fails with ErrNotRegular without blocking.
func TestOpenRegularRefusesSymlinkAndFifo(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	if err := os.WriteFile(target, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	fifo := filepath.Join(dir, "fifo")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		path string
		flag int
	}{
		{"symlink read", link, os.O_RDONLY},
		{"symlink write", link, os.O_WRONLY},
		{"fifo read", fifo, os.O_RDONLY},
		{"fifo write without reader", fifo, os.O_WRONLY},
		{"directory read", dir, os.O_RDONLY},
		{"directory write", dir, os.O_WRONLY},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := openWithin(t, c.path, c.flag)
			if r.file != nil {
				_ = r.file.Close()
			}
			if !errors.Is(r.err, ErrNotRegular) {
				t.Fatalf("error = %v, want ErrNotRegular", r.err)
			}
		})
	}
}

// TestOpenRegularAcceptsRegularFile checks that a regular file opens for reading and creation, and
// that a missing file fails with the not-exist error rather than ErrNotRegular.
func TestOpenRegularAcceptsRegularFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "plain")
	if err := os.WriteFile(path, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	r := openWithin(t, path, os.O_RDONLY)
	if r.err != nil {
		t.Fatalf("OpenRegular: %v", r.err)
	}
	defer r.file.Close()
	got, err := io.ReadAll(r.file)
	if err != nil || string(got) != "hello" {
		t.Fatalf("read = %q, %v", got, err)
	}

	created := openWithin(t, filepath.Join(t.TempDir(), "new"), os.O_WRONLY|os.O_CREATE|os.O_EXCL)
	if created.err != nil {
		t.Fatalf("OpenRegular with O_CREATE: %v", created.err)
	}
	_ = created.file.Close()

	missing := openWithin(t, filepath.Join(t.TempDir(), "absent"), os.O_RDONLY)
	if !errors.Is(missing.err, os.ErrNotExist) || errors.Is(missing.err, ErrNotRegular) {
		t.Fatalf("missing file error = %v, want not-exist only", missing.err)
	}
}
