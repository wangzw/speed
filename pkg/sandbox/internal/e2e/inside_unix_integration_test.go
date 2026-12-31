//go:build integration && unix

package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/vislake/speed/pkg/sandbox"
)

// journeyInsideHostOwner returns the owner of the host file at path.
func journeyInsideHostOwner(t *testing.T, path string) sandbox.User {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("reading the owner of %s on the host: %v", path, err)
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		t.Fatalf("the host file %s carries no owner (%T)", path, info.Sys())
	}
	return sandbox.User{UID: st.Uid, GID: st.Gid}
}

// TestRunAsIdentity checks that commands run as the declared identity and that the files they and
// WriteFile create in a read-write mount belong to it on the host.
func TestRunAsIdentity(t *testing.T) {
	t.Parallel()
	forEachJourneyEngine(t, func(t *testing.T, e journeyEngine) {
		bed := newJourneyBed(t, e)
		reg := bed.open(t)
		ctx := journeyTenant(t, reg, "acme")
		d := bed.declaration("identity")
		d.Mounts = []sandbox.Mount{{Source: journeyMountSource, Target: "/work"}}
		sbx := journeyCreate(t, ctx, reg.Sandboxes, d)

		got := journeyRun(t, ctx, reg.Sandboxes, sbx.ID, "sh", "-c", "id -u; id -g")
		journeyInsideSucceeded(t, "id", got)
		if want := fmt.Sprintf("%d\n%d\n", bed.User.UID, bed.User.GID); got.Stdout != want {
			t.Errorf("id -u and id -g printed %q, want %q", got.Stdout, want)
		}

		made := journeyRun(t, ctx, reg.Sandboxes, sbx.ID, "sh", "-c", "echo made > /work/by-command")
		journeyInsideSucceeded(t, "creating a file in the mount", made)
		if err := journeyInsideWriteFile(t, ctx, reg.Sandboxes, sbx.ID, "/work/by-write-file", "written\n"); err != nil {
			t.Fatalf("writing a file in the mount: %v", err)
		}
		for _, name := range []string{"by-command", "by-write-file"} {
			if owner := journeyInsideHostOwner(t, filepath.Join(bed.MountRoot, name)); owner != bed.User {
				t.Errorf("the host file %s belongs to %d:%d, want %d:%d",
					name, owner.UID, owner.GID, bed.User.UID, bed.User.GID)
			}
		}
	})
}
