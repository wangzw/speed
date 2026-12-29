//go:build linux

package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"syscall"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/sandbox/internal/wire"
)

// captureTestLayout lays out a command directory with both stream directories,
// the way run does, and returns the command directory.
func captureTestLayout(t *testing.T, root, id string) string {
	t.Helper()
	dir := wire.CommandDir(root, id)
	for _, name := range []string{wire.StdoutDir, wire.StderrDir} {
		if err := os.MkdirAll(filepath.Join(dir, name), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func captureTestConfig(root, id string, limit int64) captureConfig {
	return captureConfig{Root: root, CommandID: id, Limit: limit}
}

// captureTestNames lists the entry names of dir, sorted.
func captureTestNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	sort.Strings(names)
	return names
}

func captureTestPut(t *testing.T, dir string, offset int64, size int, mtime time.Time) string {
	t.Helper()
	path := filepath.Join(dir, wire.SegmentName(offset))
	if err := os.WriteFile(path, bytes.Repeat([]byte("x"), size), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, mtime, mtime); err != nil {
		t.Fatal(err)
	}
	return path
}

func captureTestExists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

func captureTestPattern(n int) []byte {
	p := make([]byte, n)
	for i := range p {
		p[i] = byte(i*7 + i/251)
	}
	return p
}

// TestCaptureWritesSegments checks that captured stdout and stderr are stored as fixed-size
// segments named by their byte offset, that the segments concatenate back to the written bytes, and
// that the stream lengths count every byte.
func TestCaptureWritesSegments(t *testing.T) {
	root := t.TempDir()
	cmd := captureTestLayout(t, root, "c1")
	set := newCaptureSet(captureTestConfig(root, "c1", 1<<40))
	defer set.Close()

	want := captureTestPattern(2*wire.SegmentSize + 12345)
	for rest := want; len(rest) > 0; {
		n := min(len(rest), 100_003)
		if got, err := set.Stdout.Write(rest[:n]); got != n || err != nil {
			t.Fatalf("Write = %d, %v", got, err)
		}
		rest = rest[n:]
	}
	if _, err := set.Stderr.Write([]byte("err")); err != nil {
		t.Fatal(err)
	}

	dir := filepath.Join(cmd, wire.StdoutDir)
	wantNames := []string{wire.SegmentName(0), wire.SegmentName(wire.SegmentSize), wire.SegmentName(2 * wire.SegmentSize)}
	if got := captureTestNames(t, dir); !captureTestEqualNames(got, wantNames) {
		t.Fatalf("segments = %v, want %v", got, wantNames)
	}
	var joined []byte
	for i, name := range wantNames {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if i < 2 && len(data) != wire.SegmentSize {
			t.Fatalf("segment %s holds %d bytes, want %d", name, len(data), wire.SegmentSize)
		}
		joined = append(joined, data...)
	}
	if !bytes.Equal(joined, want) {
		t.Fatal("segment contents differ from what was written")
	}
	if got := set.Stdout.Length(); got != int64(len(want)) {
		t.Fatalf("stdout length = %d, want %d", got, len(want))
	}
	if got := set.Stderr.Length(); got != 3 {
		t.Fatalf("stderr length = %d, want 3", got)
	}
	data, err := os.ReadFile(filepath.Join(cmd, wire.StderrDir, wire.SegmentName(0)))
	if err != nil || string(data) != "err" {
		t.Fatalf("stderr segment = %q, %v", data, err)
	}
}

func captureTestEqualNames(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// TestCaptureSealsWhenFull checks that a segment that has reached the segment size is left
// untouched and sealed, and that the next write starts a new segment.
func TestCaptureSealsWhenFull(t *testing.T) {
	root := t.TempDir()
	cmd := captureTestLayout(t, root, "c1")
	s := newCaptureStream(captureTestConfig(root, "c1", 1<<40), wire.StdoutDir)
	defer s.Close()
	dir := filepath.Join(cmd, wire.StdoutDir)

	s.Write(make([]byte, wire.SegmentSize))
	if got := captureTestNames(t, dir); len(got) != 1 {
		t.Fatalf("segments after a full write = %v, want one", got)
	}
	info, err := os.Stat(filepath.Join(dir, wire.SegmentName(0)))
	if err != nil || !wire.Sealed(info.Size(), false, false) {
		t.Fatalf("first segment is not sealed: %v, %v", info, err)
	}
	s.Write([]byte("z"))
	want := []string{wire.SegmentName(0), wire.SegmentName(wire.SegmentSize)}
	if got := captureTestNames(t, dir); !captureTestEqualNames(got, want) {
		t.Fatalf("segments = %v, want %v", got, want)
	}
	info, err = os.Stat(filepath.Join(dir, wire.SegmentName(0)))
	if err != nil || info.Size() != wire.SegmentSize {
		t.Fatalf("first segment grew or vanished: %v, %v", info, err)
	}
}

// TestCaptureReopensAfterDrop checks that when a disk write fails the bytes are dropped but still
// counted in the stream length, no empty segment remains, and later writes continue in a new
// segment at the right offset.
func TestCaptureReopensAfterDrop(t *testing.T) {
	root := t.TempDir()
	cmd := captureTestLayout(t, root, "c1")
	s := newCaptureStream(captureTestConfig(root, "c1", 1<<40), wire.StdoutDir)
	defer s.Close()
	dir := filepath.Join(cmd, wire.StdoutDir)

	s.Write([]byte("0123456789"))

	fail := true
	real := s.write
	s.write = func(f *os.File, p []byte) (int, error) {
		if fail {
			return 0, syscall.ENOSPC
		}
		return real(f, p)
	}
	if n, err := s.Write(bytes.Repeat([]byte("d"), 20)); n != 20 || err != nil {
		t.Fatalf("Write on a failing disk = %d, %v; want 20, nil", n, err)
	}
	if got := s.Length(); got != 30 {
		t.Fatalf("length after drop = %d, want 30", got)
	}
	if got := captureTestNames(t, dir); !captureTestEqualNames(got, []string{wire.SegmentName(0)}) {
		t.Fatalf("segments after drop = %v: an empty segment must not remain", got)
	}

	fail = false
	s.Write([]byte("abcde"))
	if got := s.Length(); got != 35 {
		t.Fatalf("length = %d, want 35", got)
	}
	want := map[int64]string{0: "0123456789", 30: "abcde"}
	for off, content := range want {
		data, err := os.ReadFile(filepath.Join(dir, wire.SegmentName(off)))
		if err != nil || string(data) != content {
			t.Fatalf("segment %d = %q, %v; want %q", off, data, err, content)
		}
	}
	if got := captureTestNames(t, dir); len(got) != 2 {
		t.Fatalf("segments = %v, want two", got)
	}
}

// TestCaptureReclaimsOldestSealed checks that a full output budget is made room for by deleting the
// oldest sealed segments of finished commands, ordered by modification time and then by offset, and
// never an unsealed segment or the stream's own.
func TestCaptureReclaimsOldestSealed(t *testing.T) {
	root := t.TempDir()
	limit := int64(wire.SegmentSize + 200)
	t0 := time.Now().Add(-time.Hour)
	t1 := t0.Add(time.Minute)
	t2 := t1.Add(time.Minute)

	// The scan visits commands by name and, within one, stdout before stderr, so the first
	// sealed segments it meets are those of "a-keep", which must all stay. Reclaiming in scan
	// order would delete them first.
	for _, id := range []string{"a-keep", "z-done"} {
		dir := captureTestLayout(t, root, id)
		if err := os.WriteFile(filepath.Join(dir, wire.StatusFile), []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	keepStdout := filepath.Join(root, wire.CommandsDir, "a-keep", wire.StdoutDir)
	doneStdout := filepath.Join(root, wire.CommandsDir, "z-done", wire.StdoutDir)
	doneStderr := filepath.Join(root, wire.CommandsDir, "z-done", wire.StderrDir)
	// The oldest modification time has the largest offset and the path that sorts last.
	oldest := captureTestPut(t, doneStdout, 120, 60, t0)
	// Equal modification times in two directories, whose offset order is the reverse of their
	// path order: the smaller offset goes first.
	tieSmallOffset := captureTestPut(t, doneStderr, 0, 60, t1)
	tieLargeOffset := captureTestPut(t, keepStdout, 60, 60, t1)
	newest := captureTestPut(t, keepStdout, 0, 60, t2)

	running := captureTestLayout(t, root, "running")
	unsealed := captureTestPut(t, filepath.Join(running, wire.StdoutDir), 0, 60, t0.Add(-time.Hour))

	captureTestLayout(t, root, "mine")
	s := newCaptureStream(captureTestConfig(root, "mine", limit), wire.StdoutDir)
	defer s.Close()
	s.Write([]byte("new"))

	for name, p := range map[string]string{"oldest": oldest, "equal time, smaller offset": tieSmallOffset} {
		if captureTestExists(p) {
			t.Errorf("%s: %s should have been reclaimed", name, p)
		}
	}
	for name, p := range map[string]string{"equal time, larger offset": tieLargeOffset, "newest": newest, "not sealed": unsealed} {
		if !captureTestExists(p) {
			t.Errorf("%s: %s should have been kept", name, p)
		}
	}
	data, err := os.ReadFile(filepath.Join(root, wire.CommandsDir, "mine", wire.StdoutDir, wire.SegmentName(0)))
	if err != nil || string(data) != "new" {
		t.Fatalf("own segment = %q, %v", data, err)
	}
}

// TestCaptureKeepsStreamDirectories checks that capture, reclaiming and discarding remove segment
// files only and never replace or remove the stream directories themselves.
func TestCaptureKeepsStreamDirectories(t *testing.T) {
	root := t.TempDir()
	limit := int64(wire.SegmentSize + 10)
	done := captureTestLayout(t, root, "done")
	if err := os.WriteFile(filepath.Join(done, wire.StatusFile), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	mine := captureTestLayout(t, root, "mine")
	captureTestPut(t, filepath.Join(done, wire.StdoutDir), 0, 60, time.Now().Add(-time.Hour))

	dirs := []string{
		filepath.Join(done, wire.StdoutDir),
		filepath.Join(mine, wire.StdoutDir),
		filepath.Join(mine, wire.StderrDir),
	}
	before := make([]os.FileInfo, len(dirs))
	for i, d := range dirs {
		info, err := os.Lstat(d)
		if err != nil {
			t.Fatal(err)
		}
		before[i] = info
	}

	set := newCaptureSet(captureTestConfig(root, "mine", limit))
	defer set.Close()
	set.Stdout.Write([]byte("hello"))
	set.Stderr.Write([]byte("world"))
	set.Discard()

	for i, d := range dirs {
		info, err := os.Lstat(d)
		if err != nil || !os.SameFile(before[i], info) {
			t.Errorf("stream directory %s was replaced or removed: %v", d, err)
		}
	}
}

// TestCaptureDropsWhenNothingSealed checks that when the budget is full and no sealed segment can
// be reclaimed the output is dropped but still counted, and that writing resumes once a segment
// becomes reclaimable.
func TestCaptureDropsWhenNothingSealed(t *testing.T) {
	root := t.TempDir()
	limit := int64(wire.SegmentSize + 100)
	other := captureTestLayout(t, root, "other")
	busy := captureTestPut(t, filepath.Join(other, wire.StdoutDir), 0, 150, time.Now().Add(-time.Hour))

	captureTestLayout(t, root, "mine")
	s := newCaptureStream(captureTestConfig(root, "mine", limit), wire.StdoutDir)
	defer s.Close()
	dir := filepath.Join(root, wire.CommandsDir, "mine", wire.StdoutDir)

	s.Write([]byte("0123456789"))
	if got := captureTestNames(t, dir); len(got) != 0 {
		t.Fatalf("segments = %v, want none: nothing could be reclaimed", got)
	}
	if !captureTestExists(busy) {
		t.Fatal("a segment that is not sealed was deleted")
	}
	if got := s.Length(); got != 10 {
		t.Fatalf("length = %d, want 10", got)
	}

	if err := os.WriteFile(filepath.Join(other, wire.StatusFile), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	s.Write([]byte("abc"))
	data, err := os.ReadFile(filepath.Join(dir, wire.SegmentName(10)))
	if err != nil || string(data) != "abc" {
		t.Fatalf("segment at offset 10 = %q, %v", data, err)
	}
	if captureTestExists(busy) {
		t.Fatal("the sealed segment was not reclaimed")
	}
	if got := s.Length(); got != 13 {
		t.Fatalf("length = %d, want 13", got)
	}
}

// TestCaptureNoOutputCountsLength checks that a command run without output capture stores nothing
// but still counts the bytes of each stream.
func TestCaptureNoOutputCountsLength(t *testing.T) {
	root := t.TempDir()
	cmd := captureTestLayout(t, root, "c1")
	cfg := captureTestConfig(root, "c1", 1<<40)
	cfg.NoOutput = true
	set := newCaptureSet(cfg)
	defer set.Close()

	set.Stdout.Write(make([]byte, 5000))
	set.Stdout.Write(make([]byte, 7))
	set.Stderr.Write(make([]byte, 3))
	if set.Stdout.Length() != 5007 || set.Stderr.Length() != 3 {
		t.Fatalf("lengths = %d, %d; want 5007, 3", set.Stdout.Length(), set.Stderr.Length())
	}
	for _, name := range []string{wire.StdoutDir, wire.StderrDir} {
		if got := captureTestNames(t, filepath.Join(cmd, name)); len(got) != 0 {
			t.Fatalf("%s holds %v, want nothing", name, got)
		}
	}
}

// TestCaptureDiscard checks that discarding removes the stored segments and stops storing later
// output while the stream lengths keep counting it.
func TestCaptureDiscard(t *testing.T) {
	root := t.TempDir()
	cmd := captureTestLayout(t, root, "c1")
	set := newCaptureSet(captureTestConfig(root, "c1", 1<<40))
	defer set.Close()

	set.Stdout.Write(make([]byte, wire.SegmentSize+5))
	set.Stderr.Write([]byte("err"))
	set.Discard()
	for _, name := range []string{wire.StdoutDir, wire.StderrDir} {
		if got := captureTestNames(t, filepath.Join(cmd, name)); len(got) != 0 {
			t.Fatalf("%s holds %v after discard", name, got)
		}
	}
	set.Stdout.Write([]byte("more"))
	set.Stderr.Write([]byte("more"))
	set.Discard()
	if got := captureTestNames(t, filepath.Join(cmd, wire.StdoutDir)); len(got) != 0 {
		t.Fatalf("segments appeared after discard: %v", got)
	}
	if got := set.Stdout.Length(); got != wire.SegmentSize+9 {
		t.Fatalf("stdout length = %d, want %d", got, wire.SegmentSize+9)
	}
	if got := set.Stderr.Length(); got != 7 {
		t.Fatalf("stderr length = %d, want 7", got)
	}
}

// TestCaptureMissingStreamDirectory checks that a stream directory that was removed or replaced by
// a symbolic link is not recreated or written through, while the output is still counted.
func TestCaptureMissingStreamDirectory(t *testing.T) {
	root := t.TempDir()
	cmd := captureTestLayout(t, root, "c1")
	set := newCaptureSet(captureTestConfig(root, "c1", 1<<40))
	defer set.Close()

	out := filepath.Join(cmd, wire.StdoutDir)
	if err := os.Remove(out); err != nil {
		t.Fatal(err)
	}
	if n, err := set.Stdout.Write([]byte("hello")); n != 5 || err != nil {
		t.Fatalf("Write = %d, %v", n, err)
	}
	if captureTestExists(out) {
		t.Fatal("the stream directory was recreated")
	}
	if set.Stdout.Length() != 5 {
		t.Fatalf("length = %d, want 5", set.Stdout.Length())
	}

	outside := t.TempDir()
	if err := os.Symlink(outside, out); err != nil {
		t.Fatal(err)
	}
	set.Stdout.Write([]byte("hello"))
	if got := captureTestNames(t, outside); len(got) != 0 {
		t.Fatalf("wrote through a linked stream directory: %v", got)
	}
	set.Discard()
	if set.Stdout.Length() != 10 {
		t.Fatalf("length = %d, want 10", set.Stdout.Length())
	}
}

// TestCaptureIgnoresHostileEntries checks that symbolic links, named pipes, directories and oddly
// named files in a record are neither deleted, counted nor followed when reclaiming or writing, and
// that a missing commands directory is reported as not existing.
func TestCaptureIgnoresHostileEntries(t *testing.T) {
	t.Run("reclaim", func(t *testing.T) {
		root := t.TempDir()
		limit := int64(wire.SegmentSize + 3)
		old := time.Now().Add(-time.Hour)
		other := captureTestLayout(t, root, "other")
		if err := os.WriteFile(filepath.Join(other, wire.StatusFile), []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
		dir := filepath.Join(other, wire.StdoutDir)

		outside := filepath.Join(t.TempDir(), "outside")
		if err := os.WriteFile(outside, bytes.Repeat([]byte("o"), wire.SegmentSize), 0o600); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(dir, wire.SegmentName(0))
		fifo := filepath.Join(dir, wire.SegmentName(100))
		sub := filepath.Join(dir, wire.SegmentName(200))
		odd := filepath.Join(dir, "segment")
		if err := os.Symlink(outside, link); err != nil {
			t.Fatal(err)
		}
		if err := syscall.Mkfifo(fifo, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(sub, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(odd, bytes.Repeat([]byte("x"), 5000), 0o600); err != nil {
			t.Fatal(err)
		}
		real := captureTestPut(t, dir, 300, 5, old)

		captureTestLayout(t, root, "mine")
		s := newCaptureStream(captureTestConfig(root, "mine", limit), wire.StdoutDir)
		defer s.Close()
		s.Write([]byte("go"))

		for _, p := range []string{link, fifo, sub, odd, outside} {
			if !captureTestExists(p) {
				t.Errorf("%s was deleted", p)
			}
		}
		if captureTestExists(real) {
			t.Error("the real sealed segment was not reclaimed; hostile entries must not count against it")
		}
		data, err := os.ReadFile(filepath.Join(root, wire.CommandsDir, "mine", wire.StdoutDir, wire.SegmentName(0)))
		if err != nil || string(data) != "go" {
			t.Fatalf("own segment = %q, %v", data, err)
		}
	})

	t.Run("occupied target", func(t *testing.T) {
		root := t.TempDir()
		cmd := captureTestLayout(t, root, "c1")
		outside := filepath.Join(t.TempDir(), "outside")
		if err := os.WriteFile(outside, []byte("keep"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, filepath.Join(cmd, wire.StdoutDir, wire.SegmentName(0))); err != nil {
			t.Fatal(err)
		}
		s := newCaptureStream(captureTestConfig(root, "c1", 1<<40), wire.StdoutDir)
		defer s.Close()
		if n, err := s.Write([]byte("hello")); n != 5 || err != nil {
			t.Fatalf("Write = %d, %v", n, err)
		}
		data, err := os.ReadFile(outside)
		if err != nil || string(data) != "keep" {
			t.Fatalf("a link was followed: %q, %v", data, err)
		}
		if s.Length() != 5 {
			t.Fatalf("length = %d, want 5", s.Length())
		}
		s.Write([]byte("more"))
		data, err = os.ReadFile(filepath.Join(cmd, wire.StdoutDir, wire.SegmentName(5)))
		if err != nil || string(data) != "more" {
			t.Fatalf("segment after the occupied name = %q, %v", data, err)
		}
	})

	t.Run("missing commands directory", func(t *testing.T) {
		if _, err := captureScan(filepath.Join(t.TempDir(), "missing"), ""); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("captureScan error = %v, want not exist", err)
		}
	})
}
