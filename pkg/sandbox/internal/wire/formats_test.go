package wire

import (
	"strings"
	"testing"
	"time"
)

var finishedAt = time.Date(2026, 1, 2, 3, 4, 5, 6000, time.UTC)

// TestStatusFormat checks that a command status survives encoding and decoding for every reason and
// any time zone, and that a status with an unknown or empty reason, an out-of-range exit code or
// length, a zero time, or malformed, extended or mistyped JSON is refused.
func TestStatusFormat(t *testing.T) {
	t.Parallel()
	for _, reason := range []string{"exited", "timeout", "cancelled", "oom", "lost"} {
		in := Status{Reason: reason, ExitCode: 137, FinishedAt: finishedAt, StdoutLength: 12, StderrLength: 0, OOMKilled: reason == "oom"}
		got, err := DecodeStatus(EncodeStatus(in))
		if err != nil {
			t.Fatalf("%s: %v", reason, err)
		}
		if got.Reason != in.Reason || got.ExitCode != in.ExitCode || !got.FinishedAt.Equal(in.FinishedAt) ||
			got.StdoutLength != in.StdoutLength || got.StderrLength != in.StderrLength || got.OOMKilled != in.OOMKilled {
			t.Fatalf("%s: round trip = %+v, want %+v", reason, got, in)
		}
	}
	zone := time.FixedZone("x", 8*3600)
	got, err := DecodeStatus(EncodeStatus(Status{Reason: "exited", FinishedAt: finishedAt.In(zone)}))
	if err != nil || !got.FinishedAt.Equal(finishedAt) {
		t.Fatalf("zoned time = %v, %v", got.FinishedAt, err)
	}

	good := string(EncodeStatus(Status{Reason: "exited", FinishedAt: finishedAt}))
	bad := map[string]string{
		"destroyed":      string(EncodeStatus(Status{Reason: "destroyed", FinishedAt: finishedAt})),
		"empty reason":   string(EncodeStatus(Status{Reason: "", FinishedAt: finishedAt})),
		"unknown reason": string(EncodeStatus(Status{Reason: "gone", FinishedAt: finishedAt})),
		"negative exit":  string(EncodeStatus(Status{Reason: "exited", ExitCode: -1, FinishedAt: finishedAt})),
		"large exit":     string(EncodeStatus(Status{Reason: "exited", ExitCode: 256, FinishedAt: finishedAt})),
		"negative out":   string(EncodeStatus(Status{Reason: "exited", StdoutLength: -1, FinishedAt: finishedAt})),
		"negative err":   string(EncodeStatus(Status{Reason: "exited", StderrLength: -1, FinishedAt: finishedAt})),
		"zero time":      string(EncodeStatus(Status{Reason: "exited"})),
		"empty":          "",
		"not json":       "exited",
		"trailing":       good + "{}",
		"trailing text":  good + "x",
		"unknown field":  strings.Replace(good, `"oom_killed"`, `"extra":1,"oom_killed"`, 1),
		"missing field":  strings.Replace(good, `"exit_code":0,`, "", 1),
		"null field":     strings.Replace(good, `"exit_code":0`, `"exit_code":null`, 1),
		"wrong type":     strings.Replace(good, `"exit_code":0`, `"exit_code":"0"`, 1),
	}
	for name, p := range bad {
		if s, err := DecodeStatus([]byte(p)); err == nil {
			t.Errorf("%s: DecodeStatus(%q) = %+v, want an error", name, p, s)
		}
	}
}

// TestBootFormat checks that the boot value survives encoding and decoding and that anything but a
// plain non-negative decimal number is refused.
func TestBootFormat(t *testing.T) {
	t.Parallel()
	for _, n := range []int64{0, 1, 42, 1<<63 - 1} {
		got, ok := DecodeBoot(EncodeBoot(n))
		if !ok || got != n {
			t.Fatalf("round trip of %d = %d, %v", n, got, ok)
		}
	}
	for _, bad := range []string{"", "-1", "+1", " 1", "1 ", "1\n", "1.5", "abc", "0x10", "9223372036854775808", "１"} {
		if n, ok := DecodeBoot([]byte(bad)); ok {
			t.Errorf("DecodeBoot(%q) = %d, true, want false", bad, n)
		}
	}
}

// TestProcFormat checks that the process record survives encoding and decoding and that any
// deviation from its exact two-line form, such as a bad session number or marker, is refused.
func TestProcFormat(t *testing.T) {
	t.Parallel()
	in := Proc{SessionID: 4242, Marker: "speed-cmd-0123abcd"}
	got, err := DecodeProc(EncodeProc(in))
	if err != nil || got != in {
		t.Fatalf("round trip = %+v, %v", got, err)
	}
	for name, p := range map[string]string{
		"empty":           "",
		"one line":        "session=1\n",
		"no final eol":    "session=1\nmarker=m",
		"extra line":      "session=1\nmarker=m\nx\n",
		"swapped":         "marker=m\nsession=1\n",
		"zero session":    "session=0\nmarker=m\n",
		"negative":        "session=-1\nmarker=m\n",
		"signed":          "session=+1\nmarker=m\n",
		"leading zero":    "session=01\nmarker=m\n",
		"huge session":    "session=99999999999999999999\nmarker=m\n",
		"empty marker":    "session=1\nmarker=\n",
		"space in marker": "session=1\nmarker=a b\n",
		"tab in marker":   "session=1\nmarker=a\tb\n",
		"non-ascii":       "session=1\nmarker=é\n",
		"long marker":     "session=1\nmarker=" + strings.Repeat("a", maxMarkerLen+1) + "\n",
		"crlf":            "session=1\r\nmarker=m\r\n",
	} {
		if v, err := DecodeProc([]byte(p)); err == nil {
			t.Errorf("%s: DecodeProc(%q) = %+v, want an error", name, p, v)
		}
	}
}

// TestFixedFormatsAreStable checks the bytes of the formats that never change between versions,
// since a change that makes it fail breaks supervisors of other versions.
func TestFixedFormatsAreStable(t *testing.T) {
	t.Parallel()
	if got := string(EncodeBoot(1234567890123)); got != "1234567890123" {
		t.Fatalf("boot = %q", got)
	}
	lost := Status{Reason: "lost", FinishedAt: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)}
	const want = `{"reason":"lost","exit_code":0,"finished_at":"2026-01-02T03:04:05Z","stdout_length":0,"stderr_length":0,"oom_killed":false}`
	if got := string(EncodeStatus(lost)); got != want {
		t.Fatalf("lost status = %s\nwant        %s", got, want)
	}
	if s, err := DecodeStatus([]byte(want)); err != nil || s.Reason != "lost" {
		t.Fatalf("decode of the literal lost status = %+v, %v", s, err)
	}
	for name, got := range map[string]string{
		"RecordDir": RecordDir, "SupervisorDir": SupervisorDir, "GenerationPath": GenerationPath,
		"CommandsDir": CommandsDir, "BootFile": BootFile, "ClaimFile": ClaimFile, "StatusFile": StatusFile,
		"ProcFile": ProcFile, "CtlSocket": CtlSocket, "StdoutDir": StdoutDir, "StderrDir": StderrDir, "WorkDirFile": WorkDirFile,
	} {
		want := map[string]string{
			"RecordDir": "/.speed-sandbox-record", "SupervisorDir": "/.speed-sandbox", "GenerationPath": "/.speed-sandbox/generation",
			"CommandsDir": "commands", "BootFile": "boot", "ClaimFile": "claim", "StatusFile": "status",
			"ProcFile": "proc", "CtlSocket": "ctl", "StdoutDir": "stdout", "StderrDir": "stderr", "WorkDirFile": "workdir",
		}[name]
		if got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	if SegmentSize != 1<<20 {
		t.Fatalf("SegmentSize = %d", SegmentSize)
	}
	if got := SegmentName(0); got != "0000000000000000000" {
		t.Errorf("SegmentName(0) = %q", got)
	}
	if got := SegmentName(1 << 20); got != "0000000000001048576" {
		t.Errorf("SegmentName(1<<20) = %q", got)
	}
}
