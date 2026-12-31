package manager

import (
	"context"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/core/coretest"
)

// dirOpenForTest opens the credential directory at path and closes it when the
// test ends.
func dirOpenForTest(t *testing.T, path string) *dirHandle {
	t.Helper()
	d, closeDir, err := openDir(path)
	if err != nil {
		t.Fatalf("openDir: %v", err)
	}
	t.Cleanup(func() {
		if err := closeDir(); err != nil {
			t.Errorf("closing the directory: %v", err)
		}
	})
	return d
}

// dirWriteHostFile writes content to the file at path on the host, creating
// its parent directories.
func dirWriteHostFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// dirWithin runs call and returns its error, failing the test when call does
// not return in time.
func dirWithin(t *testing.T, what string, call func() error) error {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- call() }()
	limit := coretest.Scale(5 * time.Second)
	select {
	case err := <-done:
		return err
	case <-time.After(limit):
		t.Fatalf("%s did not return within %v", what, limit)
		return nil
	}
}

// TestDirListRelativePaths checks that List returns every regular file below
// the directory in lexical order, named by its relative path and with its size.
func TestDirListRelativePaths(t *testing.T) {
	root := t.TempDir()
	dirWriteHostFile(t, filepath.Join(root, "a"), "1")
	dirWriteHostFile(t, filepath.Join(root, "sub", "b"), "333")
	dirWriteHostFile(t, filepath.Join(root, "sub", "deeper", "c"), "")
	if err := os.Mkdir(filepath.Join(root, "empty"), 0o700); err != nil {
		t.Fatal(err)
	}
	d := dirOpenForTest(t, root)

	files, err := d.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	wantNames := []string{"a", "sub/b", "sub/deeper/c"}
	wantSizes := map[string]int64{"a": 1, "sub/b": 3, "sub/deeper/c": 0}
	var names []string
	sizes := map[string]int64{}
	for _, f := range files {
		if !f.Mode().IsRegular() {
			t.Errorf("List returned %s with mode %v, want a regular file", f.Name(), f.Mode())
		}
		names = append(names, f.Name())
		sizes[f.Name()] = f.Size()
	}
	if !slices.Equal(names, wantNames) {
		t.Errorf("List names = %q, want %q", names, wantNames)
	}
	if !maps.Equal(sizes, wantSizes) {
		t.Errorf("List sizes = %v, want %v", sizes, wantSizes)
	}

	counted, skipped, err := d.listCounted()
	if err != nil {
		t.Fatalf("listCounted: %v", err)
	}
	if len(counted) != len(wantNames) || skipped != 0 {
		t.Errorf("listCounted = %d files and %d skipped, want %d and 0", len(counted), skipped, len(wantNames))
	}
}

// TestDirReadFileLimit checks that ReadFile returns a file within the limit and
// fails without data for a file over it.
func TestDirReadFileLimit(t *testing.T) {
	root := t.TempDir()
	dirWriteHostFile(t, filepath.Join(root, "f"), "0123456789")
	dirWriteHostFile(t, filepath.Join(root, "sub", "g"), "xyz")
	d := dirOpenForTest(t, root)

	data, err := d.ReadFile("f", 10)
	if err != nil || string(data) != "0123456789" {
		t.Errorf("ReadFile(f, 10) = %q, %v; want the whole file", data, err)
	}
	if data, err = d.ReadFile("sub/g", 3); err != nil || string(data) != "xyz" {
		t.Errorf("ReadFile(sub/g, 3) = %q, %v; want the whole file", data, err)
	}
	for _, limit := range []int64{9, 0} {
		data, err := d.ReadFile("f", limit)
		if err == nil || data != nil {
			t.Errorf("ReadFile(f, %d) = %q, %v; want no data and an error", limit, data, err)
		}
		if errors.Is(err, fs.ErrNotExist) {
			t.Errorf("ReadFile(f, %d) = %v, which reports a missing file", limit, err)
		}
	}
}

// TestDirFlockExclusive checks that two handles on one directory exclude each
// other through Flock and that a waiting Flock returns the error of its context.
func TestDirFlockExclusive(t *testing.T) {
	root := t.TempDir()
	first := dirOpenForTest(t, root)
	second := dirOpenForTest(t, root)

	unlock, err := first.Flock(context.Background(), "lock")
	if err != nil {
		t.Fatalf("first Flock: %v", err)
	}
	tryLock := func(ctx context.Context, d *dirHandle) error {
		release, lockErr := d.Flock(ctx, "lock")
		if lockErr == nil {
			release()
		}
		return lockErr
	}

	ctx, cancel := context.WithTimeout(context.Background(), coretest.Scale(100*time.Millisecond))
	defer cancel()
	err = dirWithin(t, "Flock on a held lock", func() error { return tryLock(ctx, second) })
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Flock while the other handle holds the lock = %v, want context.DeadlineExceeded", err)
	}
	cancelled, cancelNow := context.WithCancel(context.Background())
	cancelNow()
	if err = tryLock(cancelled, second); !errors.Is(err, context.Canceled) {
		t.Errorf("Flock with a cancelled context = %v, want context.Canceled", err)
	}

	unlock()
	unlock()
	waitCtx, cancelWait := context.WithTimeout(context.Background(), coretest.Scale(10*time.Second))
	defer cancelWait()
	release, err := second.Flock(waitCtx, "lock")
	if err != nil {
		t.Fatalf("Flock after the release: %v", err)
	}
	defer release()
	shortCtx, cancelShort := context.WithTimeout(context.Background(), coretest.Scale(100*time.Millisecond))
	defer cancelShort()
	err = dirWithin(t, "Flock on a lock the second handle holds", func() error { return tryLock(shortCtx, first) })
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Flock while the second handle holds the lock = %v, want context.DeadlineExceeded", err)
	}
}

// TestDirErrorsCarryNoHostPath checks that no error of the handle or of
// opening it carries the directory's path on the host, and that the errors
// still match their causes.
func TestDirErrorsCarryNoHostPath(t *testing.T) {
	root := t.TempDir()
	dirWriteHostFile(t, filepath.Join(root, "f"), "0123456789")
	if err := os.Mkdir(filepath.Join(root, "d"), 0o700); err != nil {
		t.Fatal(err)
	}
	d, closeDir, err := openDir(root)
	if err != nil {
		t.Fatalf("openDir: %v", err)
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	readErr := func(name string, limit int64) error {
		_, err := d.ReadFile(name, limit)
		return err
	}
	lockErr := func(ctx context.Context, name string) error {
		unlock, err := d.Flock(ctx, name)
		if err == nil {
			unlock()
		}
		return err
	}
	_, _, openErr := openDir(filepath.Join(root, "missing"))

	errs := map[string]error{
		"open a missing directory":  openErr,
		"ReadFile a missing file":   readErr("missing", 10),
		"ReadFile over the limit":   readErr("f", 1),
		"ReadFile an invalid name":  readErr("../f", 10),
		"WriteFile without parent":  d.WriteFile("no/such", 0o600, nil),
		"WriteFile on a directory":  d.WriteFile("d", 0o600, nil),
		"Remove a directory":        d.Remove("d"),
		"Mkdir an existing name":    d.Mkdir("d"),
		"Rmdir a missing directory": d.Rmdir("missing"),
		"Touch a directory":         d.Touch("d"),
		"Flock a cancelled context": lockErr(cancelled, "lock"),
	}
	if err := closeDir(); err != nil {
		t.Fatalf("closing the directory: %v", err)
	}
	_, errs["List after close"] = d.List()
	errs["ReadFile after close"] = readErr("f", 10)
	errs["WriteFile after close"] = d.WriteFile("f", 0o600, nil)
	errs["Mkdir after close"] = d.Mkdir("new")
	errs["Flock after close"] = lockErr(context.Background(), "lock")

	wantCause := map[string]error{
		"open a missing directory":  fs.ErrNotExist,
		"ReadFile a missing file":   fs.ErrNotExist,
		"ReadFile an invalid name":  fs.ErrInvalid,
		"Rmdir a missing directory": fs.ErrNotExist,
		"Flock a cancelled context": context.Canceled,
		"List after close":          fs.ErrClosed,
		"ReadFile after close":      fs.ErrClosed,
		"WriteFile after close":     fs.ErrClosed,
		"Mkdir after close":         fs.ErrClosed,
		"Flock after close":         fs.ErrClosed,
	}
	host := filepath.Dir(root)
	for what, err := range errs {
		if err == nil {
			t.Errorf("%s succeeded, want an error", what)
			continue
		}
		if strings.Contains(err.Error(), host) {
			t.Errorf("%s: error %q carries the host path %s", what, err, host)
		}
		if cause, ok := wantCause[what]; ok && !errors.Is(err, cause) {
			t.Errorf("%s = %v, want an error matching %v", what, err, cause)
		}
	}
}
