package sso

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/core/coretest"
)

const localZoneChild = "SPEED_AUTHN_SSO_LOCAL_ZONE_CHILD"

// inNewYorkLocalZone reports whether the calling test runs in a process whose
// local zone is America/New_York. Otherwise it reruns the test in such a child
// process, fails t unless the child passes, and reports false so the caller
// returns: assigning time.Local would race with this process's own readers.
func inNewYorkLocalZone(t *testing.T) bool {
	t.Helper()
	if os.Getenv(localZoneChild) != "" {
		if _, offset := time.Date(2026, time.January, 1, 12, 0, 0, 0, time.Local).Zone(); offset != -5*60*60 {
			t.Fatalf("the child's local zone is %d seconds from UTC in January, want -18000 (America/New_York)", offset)
		}
		return true
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("locating the test binary: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), coretest.Scale(time.Minute))
	defer cancel()
	child := exec.CommandContext(ctx, exe, "-test.run=^"+t.Name()+"$", "-test.count=1", "-test.v")
	child.Env = append(os.Environ(), "TZ=America/New_York", localZoneChild+"=1")
	out, err := child.CombinedOutput()
	if err != nil {
		t.Fatalf("the case failed in a process whose local zone is America/New_York: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "--- PASS: "+t.Name()) {
		t.Fatalf("the child process did not run the case:\n%s", out)
	}
	return false
}

// TestTheSweepsHoldUnderAnotherLocalZone checks that both sweeps hold when the clock reads in another zone.
func TestTheSweepsHoldUnderAnotherLocalZone(t *testing.T) {
	if !inNewYorkLocalZone(t) {
		return
	}
	newYork, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatalf("load zone: %v", err)
	}

	r := newRigSQLite(t)
	r.clock = newClock(base.In(newYork))
	r.p.clock = r.clock.read

	if got := r.p.now().Location(); got != time.UTC {
		t.Fatalf("now() is in %v, want UTC", got)
	}

	idp := r.putOIDC("tenant-a", "idp")
	if _, err := r.p.ClaimDomain(context.Background(), idp.ID, "example.com"); err != nil {
		t.Fatalf("ClaimDomain: %v", err)
	}
	r.insertAssertion(idp.ID, "expired", base.In(newYork).Add(-time.Minute), base.In(newYork).Add(-10*time.Minute))

	r.clock.advance(8 * 24 * time.Hour)
	if err := r.p.Sweep(context.Background()); err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	if r.count(domainTable) != 0 {
		t.Error("the unverified claim past the window was not removed under a non-UTC zone")
	}
	if r.count(assertionTable) != 0 {
		t.Error("the expired assertion was not removed under a non-UTC zone")
	}
}
