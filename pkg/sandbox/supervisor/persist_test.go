//go:build linux

package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/sandbox/internal/wire"
)

func persistWrite(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func persistNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read %s: %v", dir, err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

// TestPersistWriteReplacesAtomically checks that persisting a file replaces an existing target or
// creates a new one and leaves no temporary file behind.
func TestPersistWriteReplacesAtomically(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "status")
	persistWrite(t, target, "old content that is longer")

	if err := persistWriteFile(target, []byte("new")); err != nil {
		t.Fatalf("persistWriteFile: %v", err)
	}
	got, err := os.ReadFile(target)
	if err != nil || string(got) != "new" {
		t.Fatalf("target = %q, %v; want %q", got, err, "new")
	}
	if names := persistNames(t, dir); len(names) != 1 || names[0] != "status" {
		t.Fatalf("directory holds %v, want only status", names)
	}

	fresh := filepath.Join(dir, "proc")
	if err := persistWriteFile(fresh, []byte("x")); err != nil {
		t.Fatalf("persistWriteFile of a new target: %v", err)
	}
	if names := persistNames(t, dir); len(names) != 2 {
		t.Fatalf("directory holds %v, want status and proc", names)
	}
}

// TestPersistWriteFailureKeepsTarget checks that a persist whose write or rename fails reports the
// error, leaves the old target content intact and leaves no temporary file, and that a missing
// directory is an error.
func TestPersistWriteFailureKeepsTarget(t *testing.T) {
	injected := errors.New("injected")
	cases := map[string]persistWriteHooks{
		"write": {write: func(*os.File, []byte) error { return injected }},
		"rename": {rename: func(string, string) error {
			return injected
		}},
	}
	for name, hooks := range cases {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			target := filepath.Join(dir, "status")
			persistWrite(t, target, "old")
			err := persistWriteFileWith(target, []byte("new"), hooks)
			if !errors.Is(err, injected) {
				t.Fatalf("error = %v, want the injected one", err)
			}
			got, _ := os.ReadFile(target)
			if string(got) != "old" {
				t.Fatalf("target = %q after a failed write, want %q", got, "old")
			}
			if names := persistNames(t, dir); len(names) != 1 {
				t.Fatalf("directory holds %v, want only the target", names)
			}
		})
	}

	t.Run("missing directory", func(t *testing.T) {
		missing := filepath.Join(t.TempDir(), "absent", "status")
		if err := persistWriteFile(missing, []byte("x")); err == nil {
			t.Fatalf("writing into a missing directory succeeded")
		}
	})
}

// TestPersistTempNamesAreNotRecordNames checks that the temporary names persisting uses follow the
// documented format, are unique, and can never be mistaken for a record file name or a segment
// name.
func TestPersistTempNamesAreNotRecordNames(t *testing.T) {
	fixed := map[string]bool{
		wire.CommandsDir: true, wire.BootFile: true, wire.ClaimFile: true, wire.StatusFile: true,
		wire.ProcFile: true, wire.CtlSocket: true, wire.StdoutDir: true, wire.StderrDir: true,
		wire.WorkDirFile: true,
	}
	dir := t.TempDir()
	seen := map[string]bool{}
	for range 3 {
		var temp string
		hooks := persistWriteHooks{rename: func(oldpath, _ string) error {
			temp = filepath.Base(oldpath)
			return errors.New("stop here")
		}}
		_ = persistWriteFileWith(filepath.Join(dir, "boot"), []byte("1"), hooks)
		if temp == "" {
			t.Fatalf("no temporary file was named")
		}
		if fixed[temp] {
			t.Fatalf("temporary name %q is a fixed record name", temp)
		}
		if _, err := wire.ParseSegmentName(temp); err == nil {
			t.Fatalf("temporary name %q is accepted as a segment name", temp)
		}
		if !strings.HasPrefix(temp, persistTempPrefix) || len(temp) != len(persistTempPrefix)+32 {
			t.Fatalf("temporary name %q does not follow the documented format", temp)
		}
		if seen[temp] {
			t.Fatalf("temporary name %q was used twice", temp)
		}
		seen[temp] = true
	}
}

// TestPersistCreateExclusive checks that exclusive creation makes an empty file only the first
// time, reports an existing file or symbolic link as already existing without following it, and
// fails in a missing directory.
func TestPersistCreateExclusive(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "claim")

	if got, err := persistCreateExclusive(path); got != persistCreated || err != nil {
		t.Fatalf("first create = %v, %v; want created", got, err)
	}
	if info, err := os.Stat(path); err != nil || info.Size() != 0 {
		t.Fatalf("created file: %v, %v; want an empty file", info, err)
	}
	if got, err := persistCreateExclusive(path); got != persistExisted || err != nil {
		t.Fatalf("second create = %v, %v; want existed", got, err)
	}

	elsewhere := filepath.Join(dir, "elsewhere")
	link := filepath.Join(dir, "linked")
	if err := os.Symlink(elsewhere, link); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	if got, err := persistCreateExclusive(link); got != persistExisted || err != nil {
		t.Fatalf("create at a symbolic link = %v, %v; want existed", got, err)
	}
	if _, err := os.Lstat(elsewhere); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the link was followed: %v", err)
	}

	got, err := persistCreateExclusive(filepath.Join(dir, "absent", "claim"))
	if got != persistFailed || err == nil {
		t.Fatalf("create in a missing directory = %v, %v; want failed with an error", got, err)
	}
}

// persistWithin runs f and fails the test when it does not return within the scaled limit,
// which is how a read that hangs on a FIFO shows up.
func persistWithin(t *testing.T, f func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		f()
	}()
	select {
	case <-done:
	case <-time.After(coretest.Scale(5 * time.Second)):
		t.Fatalf("the read did not return")
	}
}

// TestPersistReadGeneration checks that the boot generation file is accepted only as a plain
// non-negative decimal number that fits in 64 bits, and that a missing file, a named pipe or a
// symbolic link is rejected.
func TestPersistReadGeneration(t *testing.T) {
	dir := t.TempDir()
	valid := map[string]int64{"0": 0, "7": 7, "1234567890": 1234567890, "9223372036854775807": 9223372036854775807}
	for content, want := range valid {
		path := filepath.Join(dir, "valid")
		persistWrite(t, path, content)
		got, err := persistReadGeneration(path)
		if err != nil || got != want {
			t.Errorf("generation %q = %d, %v; want %d", content, got, err, want)
		}
	}
	invalid := map[string]string{
		"newline":  "7\n",
		"plus":     "+7",
		"minus":    "-1",
		"empty":    "",
		"space":    " 7",
		"text":     "seven",
		"overflow": "9223372036854775808",
		"long":     strings.Repeat("1", 1000),
	}
	for name, content := range invalid {
		path := filepath.Join(dir, "invalid")
		persistWrite(t, path, content)
		if got, err := persistReadGeneration(path); err == nil {
			t.Errorf("%s: generation %q was accepted as %d", name, content, got)
		}
	}

	if _, err := persistReadGeneration(filepath.Join(dir, "absent")); err == nil {
		t.Errorf("a missing generation file was accepted")
	}

	fifo := filepath.Join(dir, "fifo")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatalf("mkfifo: %v", err)
	}
	persistWithin(t, func() {
		if _, err := persistReadGeneration(fifo); err == nil {
			t.Errorf("a FIFO was accepted as the generation file")
		}
	})

	target := filepath.Join(dir, "valid")
	persistWrite(t, target, "3")
	link := filepath.Join(dir, "link")
	if err := os.Symlink(target, link); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	if _, err := persistReadGeneration(link); err == nil {
		t.Errorf("a symbolic link was followed")
	}
}

// TestPersistReadWorkDir checks that the recorded working directory is returned when it is a valid
// absolute path, that a missing file falls back to the root directory and is reported as not found,
// and that an invalid file, a named pipe or a symbolic link falls back to it but is reported found.
func TestPersistReadWorkDir(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, wire.WorkDirFile)

	if dir, found := persistReadWorkDir(root); found || dir != "/" {
		t.Fatalf("missing file = %q, %v; want \"/\" and not found", dir, found)
	}

	persistWrite(t, path, "/srv/app")
	if dir, found := persistReadWorkDir(root); !found || dir != "/srv/app" {
		t.Fatalf("valid file = %q, %v; want /srv/app", dir, found)
	}

	bad := map[string]string{
		"relative": "srv/app",
		"empty":    "",
		"nul":      "/srv\x00/app",
		"long":     "/" + strings.Repeat("a", persistWorkDirLimit),
	}
	for name, content := range bad {
		persistWrite(t, path, content)
		if dir, found := persistReadWorkDir(root); !found || dir != "/" {
			t.Errorf("%s: got %q, %v; want \"/\" and found", name, dir, found)
		}
	}

	if err := os.Remove(path); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatalf("mkfifo: %v", err)
	}
	persistWithin(t, func() {
		if dir, found := persistReadWorkDir(root); !found || dir != "/" {
			t.Errorf("FIFO: got %q, %v; want \"/\" and found", dir, found)
		}
	})
	if err := os.Remove(path); err != nil {
		t.Fatalf("remove: %v", err)
	}

	target := filepath.Join(root, "real")
	persistWrite(t, target, "/srv/app")
	if err := os.Symlink(target, path); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	if dir, found := persistReadWorkDir(root); !found || dir != "/" {
		t.Errorf("symbolic link: got %q, %v; want \"/\" and found", dir, found)
	}
}
