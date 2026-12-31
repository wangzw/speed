//go:build integration

package e2e

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/internal/dockertest"
	"github.com/vislake/speed/pkg/sandbox"
)

// journeyArchFromMachine maps what uname -m prints to the GOARCH spelling, for the two
// architectures the journeys run on.
func journeyArchFromMachine(machine string) (string, bool) {
	switch machine {
	case "x86_64":
		return "amd64", true
	case "aarch64":
		return "arm64", true
	}
	return "", false
}

// journeyArchCheck fails the test unless Get, List and uname -m inside the sandbox all report
// want as the sandbox's architecture; when names the moment in the failure.
func journeyArchCheck(t *testing.T, ctx context.Context, s sandbox.Sandboxes, sandboxID, want, when string) {
	t.Helper()
	if got := journeyGet(t, ctx, s, sandboxID).Arch; got != want {
		t.Errorf("Get reports the architecture %q %s, want %q", got, when, want)
	}

	listCtx, cancel := context.WithTimeout(ctx, coretest.Scale(time.Minute))
	defer cancel()
	listed, err := s.List(listCtx, sandbox.ListQuery{})
	if err != nil {
		t.Fatalf("listing the sandboxes %s: %v", when, err)
	}
	found := false
	for _, sbx := range listed {
		if sbx.ID != sandboxID {
			continue
		}
		found = true
		if sbx.Arch != want {
			t.Errorf("List reports the architecture %q %s, want %q", sbx.Arch, when, want)
		}
	}
	if !found {
		t.Errorf("List does not report the sandbox %s %s", sandboxID, when)
	}

	got := journeyRun(t, ctx, s, sandboxID, "uname", "-m")
	if got.Command.Reason != sandbox.ReasonExited || got.Command.ExitCode != 0 {
		t.Fatalf("uname -m finished with reason %q and exit code %d %s, want %q and 0; standard error: %q",
			got.Command.Reason, got.Command.ExitCode, when, sandbox.ReasonExited, got.Stderr)
	}
	machine := strings.TrimSpace(got.Stdout)
	inside, ok := journeyArchFromMachine(machine)
	if !ok {
		t.Fatalf("uname -m in the sandbox printed %q %s, which is neither x86_64 nor aarch64", machine, when)
	}
	if inside != want {
		t.Errorf("uname -m in the sandbox printed %q (%s) %s, want the architecture %q", machine, inside, when, want)
	}
}

// TestArchMatchesInside checks that the architecture Create, Get and List report for a sandbox is
// the daemon's and the one a command inside the sandbox sees, before and after a suspension.
func TestArchMatchesInside(t *testing.T) {
	t.Parallel()
	forEachJourneyEngine(t, func(t *testing.T, e journeyEngine) {
		bed := newJourneyBed(t, e)
		reg := bed.open(t)
		ctx := journeyTenant(t, reg, "acme")
		want := dockertest.Arch(t)

		sbx := journeyCreate(t, ctx, reg.Sandboxes, bed.declaration("arch"))
		if sbx.Arch != want {
			t.Errorf("Create reports the architecture %q, want the daemon's %q", sbx.Arch, want)
		}
		journeyArchCheck(t, ctx, reg.Sandboxes, sbx.ID, want, "after Create")

		suspendCtx, cancelSuspend := context.WithTimeout(ctx, coretest.Scale(2*time.Minute))
		defer cancelSuspend()
		if err := reg.Sandboxes.Suspend(suspendCtx, sbx.ID, sandbox.SuspendOptions{}); err != nil {
			t.Fatalf("suspending the sandbox: %v", err)
		}
		resumeCtx, cancelResume := context.WithTimeout(ctx, coretest.Scale(5*time.Minute))
		defer cancelResume()
		if err := reg.Sandboxes.Resume(resumeCtx, sbx.ID); err != nil {
			t.Fatalf("resuming the sandbox: %v", err)
		}
		journeyArchCheck(t, ctx, reg.Sandboxes, sbx.ID, want, "after Suspend and Resume")
	})
}
