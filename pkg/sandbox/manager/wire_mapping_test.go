package manager

import (
	"reflect"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/sandbox"
	"github.com/vislake/speed/pkg/sandbox/internal/wire"
)

// TestRootPathConstantsMatchWire checks that the root package's record,
// supervisor, generation and call paths equal the wire package's.
func TestRootPathConstantsMatchWire(t *testing.T) {
	cases := []struct {
		name       string
		root, wire string
	}{
		{"RecordDir", sandbox.RecordDir, wire.RecordDir},
		{"SupervisorDir", sandbox.SupervisorDir, wire.SupervisorDir},
		{"GenerationPath", sandbox.GenerationPath, wire.GenerationPath},
		{"CallPath", sandbox.CallPath, wire.CallPath},
	}
	for _, c := range cases {
		if c.root != c.wire {
			t.Errorf("%s: sandbox = %q, wire = %q", c.name, c.root, c.wire)
		}
	}
}

// TestRootReasonsMatchWireStatus checks that every command end reason of the
// root package survives a wire status round trip, and that the destroyed reason
// is refused on the wire.
func TestRootReasonsMatchWireStatus(t *testing.T) {
	finished := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	reasons := []sandbox.Reason{
		sandbox.ReasonExited,
		sandbox.ReasonTimeout,
		sandbox.ReasonCancelled,
		sandbox.ReasonOOM,
		sandbox.ReasonLost,
	}
	for _, r := range reasons {
		t.Run(string(r), func(t *testing.T) {
			in := wire.Status{Reason: string(r), FinishedAt: finished}
			out, err := wire.DecodeStatus(wire.EncodeStatus(in))
			if err != nil {
				t.Fatalf("DecodeStatus: %v", err)
			}
			if sandbox.Reason(out.Reason) != r {
				t.Errorf("Reason = %q, want %q", out.Reason, r)
			}
		})
	}

	t.Run(string(sandbox.ReasonDestroyed), func(t *testing.T) {
		in := wire.Status{Reason: string(sandbox.ReasonDestroyed), FinishedAt: finished}
		if _, err := wire.DecodeStatus(wire.EncodeStatus(in)); err == nil {
			t.Error("DecodeStatus accepted the destroyed reason")
		}
	})
}

// TestTerminalSizeMatchesWireTTYSize checks that the root terminal size and the
// wire TTY size have the same fields, so one converts to the other field by
// field.
func TestTerminalSizeMatchesWireTTYSize(t *testing.T) {
	root := reflect.TypeFor[sandbox.TerminalSize]()
	wired := reflect.TypeFor[wire.TTYSize]()
	if root.NumField() != wired.NumField() {
		t.Fatalf("field count: sandbox %d, wire %d", root.NumField(), wired.NumField())
	}
	for i := range root.NumField() {
		a, b := root.Field(i), wired.Field(i)
		if a.Name != b.Name || a.Type != b.Type {
			t.Errorf("field %d: sandbox %s %s, wire %s %s", i, a.Name, a.Type, b.Name, b.Type)
		}
	}
	got := wire.TTYSize{Rows: 24, Cols: 80}
	back := sandbox.TerminalSize{Rows: got.Rows, Cols: got.Cols}
	if back.Rows != 24 || back.Cols != 80 {
		t.Errorf("field-wise conversion = %+v", back)
	}
}
