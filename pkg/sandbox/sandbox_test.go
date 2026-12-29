package sandbox_test

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"testing"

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
