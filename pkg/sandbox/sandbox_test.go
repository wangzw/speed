package sandbox_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strings"
	"testing"

	"github.com/vislake/speed/pkg/event"
	"github.com/vislake/speed/pkg/sandbox"
)

// TestSupervisorPath checks the path format and that different digests give
// different paths, all under SupervisorDir.
func TestSupervisorPath(t *testing.T) {
	sum := sha256.Sum256([]byte("supervisor"))
	digest := hex.EncodeToString(sum[:])

	if got, want := sandbox.SupervisorPath(digest), "/.speed-sandbox/"+digest+"/supervisor"; got != want {
		t.Errorf("SupervisorPath(%q) = %q, want %q", digest, got, want)
	}

	seen := map[string]string{}
	for _, d := range []string{digest, strings.Repeat("0", 64), strings.Repeat("a", 64), "abc"} {
		p := sandbox.SupervisorPath(d)
		if !strings.HasPrefix(p, sandbox.SupervisorDir+"/") {
			t.Errorf("SupervisorPath(%q) = %q, not under %s", d, p, sandbox.SupervisorDir)
		}
		if other, ok := seen[p]; ok {
			t.Errorf("digests %q and %q give the same path %q", other, d, p)
		}
		seen[p] = d
	}

	if sandbox.GenerationPath != sandbox.SupervisorDir+"/generation" {
		t.Errorf("GenerationPath = %q", sandbox.GenerationPath)
	}
}

// TestSentinelsAreDistinct checks that no two of the sixteen sentinels match
// each other through errors.Is.
func TestSentinelsAreDistinct(t *testing.T) {
	sentinels := []error{
		sandbox.ErrSandboxNotFound, sandbox.ErrCommandNotFound, sandbox.ErrStateConflict,
		sandbox.ErrCommandsRunning, sandbox.ErrSandboxBusy, sandbox.ErrIdempotencyConflict,
		sandbox.ErrQuotaExceeded, sandbox.ErrCapacityExceeded, sandbox.ErrImageNotAllowed,
		sandbox.ErrImageUnusable, sandbox.ErrMountNotAllowed, sandbox.ErrInvalidRequest,
		sandbox.ErrFileNotFound, sandbox.ErrSupervisorUnavailable, sandbox.ErrRuntimeUnavailable,
		sandbox.ErrInvalidConfig,
	}
	if len(sentinels) != 16 {
		t.Fatalf("%d sentinels listed, want 16", len(sentinels))
	}
	for i, a := range sentinels {
		if a == nil {
			t.Fatalf("sentinel %d is nil", i)
		}
		for j, b := range sentinels {
			if got := errors.Is(a, b); got != (i == j) {
				t.Errorf("errors.Is(%q, %q) = %v", a, b, got)
			}
		}
	}
}

// TestMountNotAllowedErrorKeepsSentinelAndText checks that a MountNotAllowedError has the text of
// the error it carries, matches that error's sentinel and no other, and is found by errors.As under
// further wrapping with its fields.
func TestMountNotAllowedErrorKeepsSentinelAndText(t *testing.T) {
	inner := fmt.Errorf("%w: mount target %q: does not exist", sandbox.ErrMountNotAllowed, "/work")
	refused := &sandbox.MountNotAllowedError{Source: "repo", SubPath: "a/b", Target: "/work", Err: inner}
	var err error = refused
	if err.Error() != inner.Error() {
		t.Errorf("Error() = %q, want %q", err.Error(), inner.Error())
	}
	if !errors.Is(err, sandbox.ErrMountNotAllowed) || errors.Is(err, sandbox.ErrRuntimeUnavailable) {
		t.Errorf("errors.Is does not follow Err alone: %v", err)
	}
	got, ok := errors.AsType[*sandbox.MountNotAllowedError](fmt.Errorf("creating: %w", err))
	if !ok || got != refused {
		t.Errorf("errors.As found %+v, %v; want %+v", got, ok, refused)
	}
}

// TestCallPathUnderSupervisorDir checks that CallPath is the file named call
// directly under SupervisorDir.
func TestCallPathUnderSupervisorDir(t *testing.T) {
	if got, want := sandbox.CallPath, "/.speed-sandbox/call"; got != want {
		t.Errorf("CallPath = %q, want %q", got, want)
	}
	if got := path.Dir(sandbox.CallPath); got != sandbox.SupervisorDir {
		t.Errorf("CallPath is in %q, want %q", got, sandbox.SupervisorDir)
	}
	if got := path.Base(sandbox.CallPath); got != "call" {
		t.Errorf("CallPath ends in %q, want call", got)
	}
}

// TestScratchDirStandsApart checks the literal value of ScratchDir and that it
// is a direct child of the root that neither equals, lies inside nor contains
// RecordDir or SupervisorDir.
func TestScratchDirStandsApart(t *testing.T) {
	if got, want := sandbox.ScratchDir, "/.speed-scratch"; got != want {
		t.Errorf("ScratchDir = %q, want %q", got, want)
	}
	if got := path.Dir(sandbox.ScratchDir); got != "/" {
		t.Errorf("ScratchDir is in %q, want the root directory", got)
	}
	for name, other := range map[string]string{"RecordDir": sandbox.RecordDir, "SupervisorDir": sandbox.SupervisorDir} {
		if sandbox.ScratchDir == other {
			t.Errorf("ScratchDir equals %s", name)
		}
		if strings.HasPrefix(sandbox.ScratchDir, other+"/") {
			t.Errorf("ScratchDir is inside %s", name)
		}
		if strings.HasPrefix(other, sandbox.ScratchDir+"/") {
			t.Errorf("ScratchDir is a parent of %s", name)
		}
	}
}

// TestStateEventNames checks the literal state event type names and that they
// differ from each other and from the two audit action type names.
func TestStateEventNames(t *testing.T) {
	cases := []struct{ got, want string }{
		{sandbox.EventStateSuspended, "sandbox.state.suspended"},
		{sandbox.EventStateResumed, "sandbox.state.resumed"},
		{sandbox.EventStateDestroyed, "sandbox.state.destroyed"},
	}
	for _, c := range cases {
		if c.got != c.want {
			t.Errorf("event type = %q, want %q", c.got, c.want)
		}
	}

	names := []string{
		sandbox.EventStateSuspended, sandbox.EventStateResumed, sandbox.EventStateDestroyed,
		sandbox.EventSandboxCreated, sandbox.EventSandboxDestroyed,
	}
	seen := map[string]bool{}
	for _, n := range names {
		if seen[n] {
			t.Errorf("event type %q is declared twice", n)
		}
		seen[n] = true
	}
}

// TestStateChangedPayload checks the JSON keys of StateChanged, that an empty
// reason leaves its key out, and that a payload decoded into a generic map
// reads back through event.DecodePayload without loss.
func TestStateChangedPayload(t *testing.T) {
	cases := []struct {
		value sandbox.StateChanged
		json  string
	}{
		{sandbox.StateChanged{SandboxID: "sbx-1"}, `{"sandbox_id":"sbx-1"}`},
		{
			sandbox.StateChanged{SandboxID: "sbx-2", Reason: sandbox.SuspendInstanceLost},
			`{"sandbox_id":"sbx-2","reason":"instance-lost"}`,
		},
	}
	for _, c := range cases {
		encoded, err := json.Marshal(c.value)
		if err != nil {
			t.Fatal(err)
		}
		if string(encoded) != c.json {
			t.Errorf("payload of %+v = %s, want %s", c.value, encoded, c.json)
		}

		var generic map[string]any
		if err := json.Unmarshal(encoded, &generic); err != nil {
			t.Fatal(err)
		}
		var got sandbox.StateChanged
		if err := event.DecodePayload(generic, &got); err != nil {
			t.Fatalf("DecodePayload(%s): %v", encoded, err)
		}
		if got != c.value {
			t.Errorf("DecodePayload(%s) = %+v, want %+v", encoded, got, c.value)
		}
	}
}
