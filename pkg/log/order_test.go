package log

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func baseNames(paths []string) []string {
	names := make([]string, len(paths))
	for i, p := range paths {
		names[i] = filepath.Base(p)
	}
	return names
}

func setMtime(t *testing.T, path string, mtime time.Time) {
	t.Helper()
	if err := os.Chtimes(path, mtime, mtime); err != nil {
		t.Fatalf("setting the modification time of %s failed: %v", path, err)
	}
}

func touch(t *testing.T, path string, mtime time.Time) {
	t.Helper()
	if err := os.WriteFile(path, []byte("x\n"), 0o600); err != nil {
		t.Fatalf("writing %s failed: %v", path, err)
	}
	setMtime(t, path, mtime)
}

func assertOrder(t *testing.T, path string, want []string) {
	t.Helper()
	got, err := ArchivesInWriteOrder(path)
	if err != nil {
		t.Fatalf("ArchivesInWriteOrder(%s) failed: %v", path, err)
	}
	if names := baseNames(got); !slices.Equal(names, want) {
		t.Errorf("ArchivesInWriteOrder returned\n  %v\nwant\n  %v", names, want)
	}
	for _, p := range got {
		if filepath.Dir(p) != filepath.Dir(path) {
			t.Errorf("%s is not inside the directory of %s", p, path)
		}
	}
}

// TestArchivesInWriteOrderSameSecond rotates a dozen times inside one clock second, so the archive
// names carry the sequence suffixes -1 to -11 beside the plain first name.
func TestArchivesInWriteOrderSameSecond(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.log")
	frozen := time.Date(2026, 9, 13, 12, 0, 0, 0, time.Local)
	rf := newTestFile(t, path, 24, 0, 0, func() time.Time { return frozen })

	for i := range 13 {
		write(t, rf, fmt.Sprintf("record number %d, long enough to fill the file\n", i))
	}
	stamp := frozen.Format(testArchiveStamp)
	want := []string{"app-" + stamp + ".log"}
	for seq := 1; seq <= 11; seq++ {
		want = append(want, fmt.Sprintf("app-%s-%d.log", stamp, seq))
	}
	want = append(want, "app.log")

	if byName := slices.Clone(want); slices.IsSorted(byName) {
		t.Fatal("the names of this batch already sort in write order, so the case proves nothing")
	}
	for _, name := range want[:len(want)-1] {
		setMtime(t, filepath.Join(dir, name), frozen)
	}
	assertOrder(t, path, want)
}

// TestArchivesInWriteOrderAcrossSeconds advances the clock by seconds, minutes and days between
// rotations.
func TestArchivesInWriteOrderAcrossSeconds(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.log")
	steps := []time.Duration{time.Second, 2 * time.Second, 59 * time.Second, time.Hour, 26 * time.Hour, time.Second}
	now := time.Date(2026, 9, 13, 23, 59, 50, 0, time.Local)
	rf := newTestFile(t, path, 24, 0, 0, func() time.Time { return now })

	var want []string
	write(t, rf, "record number 0, long enough to fill the file\n")
	for i, step := range steps {
		now = now.Add(step)
		write(t, rf, fmt.Sprintf("record number %d, long enough to fill the file\n", i+1))
		archive := "app-" + now.Format(testArchiveStamp) + ".log"
		setMtime(t, filepath.Join(dir, archive), now)
		want = append(want, archive)
	}
	want = append(want, "app.log")

	assertOrder(t, path, want)
}

// TestArchivesInWriteOrderAcrossAFallBack models the hour a clock fall-back repeats: the second
// pass through 01:10 is named earlier than the first pass through 01:30 but was written later.
func TestArchivesInWriteOrderAcrossAFallBack(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.log")
	first := filepath.Join(dir, "app-20261101-013000.log")
	second := filepath.Join(dir, "app-20261101-011000.log")
	written := time.Date(2026, 11, 1, 5, 30, 0, 0, time.UTC)
	touch(t, first, written)
	touch(t, second, written.Add(40*time.Minute))

	names := baseNames([]string{first, second})
	if slices.IsSorted(names) {
		t.Fatal("the names already sort in write order, so the case proves nothing")
	}
	assertOrder(t, path, []string{"app-20261101-013000.log", "app-20261101-011000.log"})
}

// TestArchivesInWriteOrderTiesBreakByNameNumerically gives every archive the same modification
// time, as a file system with coarse timestamps does.
func TestArchivesInWriteOrderTiesBreakByNameNumerically(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.log")
	same := time.Date(2026, 9, 13, 12, 0, 0, 0, time.UTC)
	for _, name := range []string{
		"app-20260913-120001.log",
		"app-20260913-120000-10.log",
		"app-20260913-120000-2.log",
		"app-20260913-120000.log",
		"app-20260913-120000-1.log",
	} {
		touch(t, filepath.Join(dir, name), same)
	}
	assertOrder(t, path, []string{
		"app-20260913-120000.log",
		"app-20260913-120000-1.log",
		"app-20260913-120000-2.log",
		"app-20260913-120000-10.log",
		"app-20260913-120001.log",
	})
}

// TestArchivesInWriteOrderSkipsWhatItDidNotProduce pins the same boundary the prune keeps: only
// names this module writes are listed.
func TestArchivesInWriteOrderSkipsWhatItDidNotProduce(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.log")
	when := time.Date(2026, 9, 13, 12, 0, 0, 0, time.UTC)
	for _, name := range []string{
		"notes.txt",
		"app-garbage.log",
		"app-20260913-120000.log.bak",
		"other-20260913-120000.log",
		"app-20260913-120000-x.log",
		"app-20260913-120000-1-2.log",
	} {
		touch(t, filepath.Join(dir, name), when)
	}
	if err := os.Mkdir(filepath.Join(dir, "app-20260913-130000.log"), 0o700); err != nil {
		t.Fatal(err)
	}
	ours := filepath.Join(dir, "app-20260913-120000.log")
	touch(t, ours, when)

	assertOrder(t, path, []string{"app-20260913-120000.log"})

	touch(t, path, when.Add(time.Hour))
	assertOrder(t, path, []string{"app-20260913-120000.log", "app.log"})

	_, err := ArchivesInWriteOrder(filepath.Join(dir, "missing", "app.log"))
	if !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a missing directory returned %v, want an error satisfying fs.ErrNotExist", err)
	}
}

// TestArchivesInWriteOrderAgreesWithPrune pins that, when names and modification times agree, the
// archives the prune keeps are the last ones of the write order.
func TestArchivesInWriteOrderAgreesWithPrune(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.log")
	base := time.Date(2026, 9, 13, 12, 0, 0, 0, time.Local)
	for i := range 7 {
		stamp := base.Add(time.Duration(i/2) * time.Second)
		file := makeArchive(t, dir, stamp, i%2, "x\n")
		setMtime(t, file, base.Add(time.Duration(i)*time.Minute))
	}
	before, err := ArchivesInWriteOrder(path)
	if err != nil || len(before) != 7 {
		t.Fatalf("listing before the prune returned %v, %v", before, err)
	}

	newTestFile(t, path, 0, 3, 0, time.Now)

	after, err := ArchivesInWriteOrder(path)
	if err != nil {
		t.Fatal(err)
	}
	after = slices.DeleteFunc(after, func(p string) bool { return filepath.Base(p) == "app.log" })
	if want := before[len(before)-3:]; !slices.Equal(after, want) {
		t.Errorf("the prune kept %v, want the last three of the write order %v", baseNames(after), baseNames(want))
	}
}
