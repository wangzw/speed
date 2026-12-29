//go:build integration

package e2e

import (
	"context"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/sandbox"
	"github.com/vislake/speed/pkg/tenant"
)

// journeyTenantDeletionTree returns every regular file under root, by path relative to root, with
// its content.
func journeyTenantDeletionTree(t *testing.T, root string) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		files[rel] = string(data)
		return nil
	})
	if err != nil {
		t.Fatalf("reading the mount source %s: %v", root, err)
	}
	return files
}

// TestTenantDeletionDestroysSandboxes checks that deleting a tenant destroys its running and its
// suspended sandbox through reconciliation, frees the deployment's slot and leaves the mount
// source as it was.
func TestTenantDeletionDestroysSandboxes(t *testing.T) {
	t.Parallel()
	forEachJourneyEngine(t, func(t *testing.T, e journeyEngine) {
		bed := newJourneyBed(t, e)
		bed.Settings["max-sandboxes"] = int64(1)
		written := map[string]string{
			"notes.txt":      "kept across the tenant's deletion\n",
			"deep/data.bin":  string([]byte{0, 1, 2, 0xfe, 0xff, '\n'}),
			"deep/empty.txt": "",
		}
		for rel, content := range written {
			path := filepath.Join(bed.MountRoot, rel)
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatalf("making the directory of %s: %v", rel, err)
			}
			if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
				t.Fatalf("writing %s in the mount source: %v", rel, err)
			}
			if os.Getuid() == 0 {
				for _, p := range []string{filepath.Dir(path), path} {
					if err := os.Chown(p, int(bed.User.UID), int(bed.User.GID)); err != nil {
						t.Fatalf("handing %s to %d:%d: %v", p, bed.User.UID, bed.User.GID, err)
					}
				}
			}
		}
		reg := bed.open(t)
		doomed := journeyTenant(t, reg, "doomed")
		other := journeyTenant(t, reg, "other")
		mounts := []sandbox.Mount{{Source: journeyMountSource, Target: "/work"}}

		d := bed.declaration("parked")
		d.Mounts = mounts
		parked := journeyCreate(t, doomed, reg.Sandboxes, d)
		suspendCtx, cancelSuspend := context.WithTimeout(doomed, coretest.Scale(2*time.Minute))
		defer cancelSuspend()
		if err := reg.Sandboxes.Suspend(suspendCtx, parked.ID, sandbox.SuspendOptions{}); err != nil {
			t.Fatalf("suspending the sandbox %s: %v", parked.ID, err)
		}

		d = bed.declaration("busy")
		d.Mounts = mounts
		busy := journeyCreate(t, doomed, reg.Sandboxes, d)
		runCtx, cancelRun := context.WithTimeout(doomed, coretest.Scale(2*time.Minute))
		defer cancelRun()
		cmd, err := reg.Sandboxes.Run(runCtx, busy.ID, sandbox.CommandSpec{Argv: []string{"sleep", "3600"}})
		if err != nil {
			t.Fatalf("running a command in the sandbox %s: %v", busy.ID, err)
		}
		running, err := reg.Sandboxes.Command(doomed, cmd.ID)
		if err != nil || running.State != sandbox.CommandRunning {
			t.Fatalf("the command %s is %v (%v), want %s", cmd.ID, running.State, err, sandbox.CommandRunning)
		}
		suspended, err := reg.Sandboxes.Get(doomed, parked.ID)
		if err != nil || suspended.State != sandbox.StateSuspended {
			t.Fatalf("the sandbox %s is %v (%v), want %s", parked.ID, suspended.State, err, sandbox.StateSuspended)
		}

		otherCtx, cancelOther := context.WithTimeout(other, coretest.Scale(5*time.Minute))
		defer cancelOther()
		if _, err = reg.Sandboxes.Create(otherCtx, bed.declaration("other-early")); !errors.Is(err, sandbox.ErrCapacityExceeded) {
			t.Fatalf("creating a sandbox for another tenant at the deployment's limit answered %v, want ErrCapacityExceeded", err)
		}

		before := journeyTenantDeletionTree(t, bed.MountRoot)
		if !maps.Equal(before, written) {
			t.Fatalf("the mount source holds %v before the deletion, want what the test wrote", slices.Sorted(maps.Keys(before)))
		}
		observed := journeyObserved(t, reg.Runtime)
		for _, id := range []string{parked.ID, busy.ID} {
			if _, ok := observed[id]; !ok {
				t.Fatalf("the runtime does not report the sandbox %s before the tenant's deletion", id)
			}
		}
		if err = reg.Catalog.Delete(t.Context(), tenant.ID("doomed")); err != nil {
			t.Fatalf("deleting the tenant: %v", err)
		}

		bound := coretest.Scale(60 * journeyReconcileInterval)
		deadline := time.Now().Add(bound)
		for {
			observed := journeyObserved(t, reg.Runtime)
			_, parkedLeft := observed[parked.ID]
			_, busyLeft := observed[busy.ID]
			if !parkedLeft && !busyLeft {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s after the tenant's deletion the runtime still reports the suspended sandbox (%t) "+
					"or the running one (%t)", bound, parkedLeft, busyLeft)
			}
			time.Sleep(journeyPollInterval)
		}

		sbx := journeyCreate(t, other, reg.Sandboxes, bed.declaration("other-late"))
		if got := journeyRun(t, other, reg.Sandboxes, sbx.ID, "true"); got.Command.Reason != sandbox.ReasonExited ||
			got.Command.ExitCode != 0 {
			t.Errorf("true in the other tenant's sandbox finished with reason %q and exit code %d, want %q and 0",
				got.Command.Reason, got.Command.ExitCode, sandbox.ReasonExited)
		}
		after := journeyTenantDeletionTree(t, bed.MountRoot)
		for _, rel := range slices.Sorted(maps.Keys(written)) {
			got, ok := after[rel]
			switch {
			case !ok:
				t.Errorf("%s is gone from the mount source after the tenant's deletion", rel)
			case got != written[rel]:
				t.Errorf("%s in the mount source holds %q after the tenant's deletion, want %q", rel, got, written[rel])
			}
		}
		for _, rel := range slices.Sorted(maps.Keys(after)) {
			if _, ok := written[rel]; !ok {
				t.Errorf("the mount source holds %s after the tenant's deletion, which the test did not write", rel)
			}
		}
	})
}
