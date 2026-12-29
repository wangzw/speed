package wire

import (
	"path/filepath"
	"sort"
	"testing"
)

// TestCommandDir checks the path of a command's directory below a record directory and the fixed
// generation path.
func TestCommandDir(t *testing.T) {
	t.Parallel()
	got := CommandDir("/rec", "cmd-1")
	if want := filepath.Join("/rec", "commands", "cmd-1"); got != want {
		t.Fatalf("CommandDir = %q, want %q", got, want)
	}
	if got := CommandDir(RecordDir, "x"); got != "/.speed-sandbox-record/commands/x" {
		t.Fatalf("CommandDir(RecordDir) = %q", got)
	}
	if GenerationPath != "/.speed-sandbox/generation" {
		t.Fatalf("GenerationPath = %q", GenerationPath)
	}
}

// TestSegmentNames checks that segment names survive formatting and parsing, sort in offset order
// and that any other spelling is refused.
func TestSegmentNames(t *testing.T) {
	t.Parallel()
	offsets := []int64{0, 1, SegmentSize, 3 * SegmentSize, 1<<63 - 1}
	names := make([]string, 0, len(offsets))
	for _, off := range offsets {
		name := SegmentName(off)
		got, err := ParseSegmentName(name)
		if err != nil || got != off {
			t.Fatalf("round trip of %d via %q = %d, %v", off, name, got, err)
		}
		names = append(names, name)
	}
	if !sort.StringsAreSorted(names) {
		t.Fatalf("names do not sort by offset: %v", names)
	}
	for _, bad := range []string{
		"", "0", "1", SegmentName(1) + "0", SegmentName(1)[1:],
		"000000000000000000a", "-000000000000000001", "+000000000000000001",
		" 000000000000000001", "9999999999999999999", "0000000000000000.1",
		"00000000000000000١",
	} {
		if off, err := ParseSegmentName(bad); err == nil {
			t.Errorf("ParseSegmentName(%q) = %d, want an error", bad, off)
		}
	}
}

// TestSealed checks that a segment is sealed exactly when it has reached the segment size, a later
// segment exists or a write to it has been seen.
func TestSealed(t *testing.T) {
	t.Parallel()
	for _, size := range []int64{0, SegmentSize - 1, SegmentSize, SegmentSize + 1} {
		for _, later := range []bool{false, true} {
			for _, written := range []bool{false, true} {
				want := size >= SegmentSize || later || written
				if got := Sealed(size, later, written); got != want {
					t.Errorf("Sealed(%d, %v, %v) = %v, want %v", size, later, written, got, want)
				}
			}
		}
	}
}
