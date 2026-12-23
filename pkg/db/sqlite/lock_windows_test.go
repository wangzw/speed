//go:build windows

package sqlite

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// TestResolveDatabasePathPrependsDriveToRootedName checks that a rooted name without a drive gets
// the working directory's drive volume prepended and is not joined to the working directory.
func TestResolveDatabasePathPrependsDriveToRootedName(t *testing.T) {
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("reading the working directory: %v", err)
	}
	volume := filepath.VolumeName(wd)
	if volume == "" {
		t.Fatalf("the working directory %s has no volume name", wd)
	}
	rootedDir := volume + `\x`
	created := false
	if err := os.Mkdir(rootedDir, 0o700); err != nil {
		if !errors.Is(err, os.ErrExist) {
			t.Skipf("cannot create %s to resolve a path under it: %v", rootedDir, err)
		}
	} else {
		created = true
	}
	if created {
		t.Cleanup(func() { _ = os.Remove(rootedDir) })
	}

	got, err := resolveDatabasePath(`\x\app.db`)
	if err != nil {
		t.Fatalf("resolving a rooted name: %v", err)
	}
	want := volume + `\x\app.db`
	if got != want {
		t.Errorf("resolveDatabasePath(%q) = %q, want %q", `\x\app.db`, got, want)
	}
}
