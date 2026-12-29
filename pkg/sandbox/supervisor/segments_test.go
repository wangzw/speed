//go:build linux

package main

import (
	"math"
	"os"
	"strings"
	"syscall"
	"testing"

	"github.com/vislake/speed/pkg/sandbox/internal/wire"
)

// TestStreamSegmentsIgnoreHostileEntries checks that listing a stream's segments returns only
// well-named regular files in offset order, with their end offset, and an empty list for a missing
// or linked stream directory.
func TestStreamSegmentsIgnoreHostileEntries(t *testing.T) {
	r := queryNewRecord(t, "c1")
	dir := r.Dir()

	r.Segment(wire.StdoutDir, 5, []byte("1234567"))
	r.Segment(wire.StdoutDir, 0, []byte("12345"))
	if err := os.Symlink(r.Path(wire.StdoutDir, wire.SegmentName(0)), r.Path(wire.StdoutDir, wire.SegmentName(100))); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(r.Path(wire.StdoutDir, wire.SegmentName(200)), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(r.Path(wire.StdoutDir, wire.SegmentName(300)), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"notes", "5", strings.Repeat("x", 19), wire.SegmentName(400) + "0", wire.SegmentName(400) + ".tmp"} {
		if err := os.WriteFile(r.Path(wire.StdoutDir, name), []byte("zz"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	segs, err := streamSegList(dir, wire.StdoutDir)
	if err != nil {
		t.Fatal(err)
	}
	want := []streamSeg{
		{Name: wire.SegmentName(0), Offset: 0, Size: 5},
		{Name: wire.SegmentName(5), Offset: 5, Size: 7},
	}
	if len(segs) != len(want) {
		t.Fatalf("segments = %+v, want %+v", segs, want)
	}
	for i := range want {
		if segs[i] != want[i] {
			t.Errorf("segment %d = %+v, want %+v", i, segs[i], want[i])
		}
	}
	if got := streamSegEnd(segs); got != 12 {
		t.Errorf("end = %d, want 12", got)
	}

	if segs, err := streamSegList(dir, wire.StderrDir); err != nil || len(segs) != 0 || streamSegEnd(segs) != 0 {
		t.Errorf("empty stream: %+v, %v", segs, err)
	}

	// A stream directory that is missing, or is a link to somewhere else, lists nothing.
	if err := os.Remove(r.Path(wire.StderrDir)); err != nil {
		t.Fatal(err)
	}
	if segs, err := streamSegList(dir, wire.StderrDir); err != nil || len(segs) != 0 {
		t.Errorf("missing stream directory: %+v, %v", segs, err)
	}
	if err := os.Symlink(r.Path(wire.StdoutDir), r.Path(wire.StderrDir)); err != nil {
		t.Fatal(err)
	}
	if segs, err := streamSegList(dir, wire.StderrDir); err != nil || len(segs) != 0 {
		t.Errorf("linked stream directory: %+v, %v", segs, err)
	}
}

// TestStreamSegEndCapsOverflow checks that the end offset of a stream saturates at the largest
// 64-bit value instead of overflowing.
func TestStreamSegEndCapsOverflow(t *testing.T) {
	for _, last := range []streamSeg{
		{Offset: math.MaxInt64, Size: 1},
		{Offset: math.MaxInt64 - 2, Size: 5},
		{Offset: 0, Size: math.MaxInt64},
	} {
		if got := streamSegEnd([]streamSeg{last}); got != math.MaxInt64 {
			t.Errorf("end of %+v = %d, want %d", last, got, int64(math.MaxInt64))
		}
	}
}
