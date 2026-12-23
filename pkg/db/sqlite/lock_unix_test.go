//go:build unix

package sqlite

import (
	"os"
	"path/filepath"
	"testing"
)

// TestResolveDatabasePathKeepsRootedNameAbsoluteAndUsesPhysicalWorkingDirectory checks that a
// rooted name stays absolute, while a relative name is joined to the physical working directory.
func TestResolveDatabasePathKeepsRootedNameAbsoluteAndUsesPhysicalWorkingDirectory(t *testing.T) {
	base, baseErr := filepath.EvalSymlinks(t.TempDir())
	if baseErr != nil {
		t.Fatalf("resolving the temporary directory: %v", baseErr)
	}
	realDir := filepath.Join(base, "real")
	rootedDir := filepath.Join(base, "rooted")
	for _, dir := range []string{realDir, rootedDir} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatalf("creating %s: %v", dir, err)
		}
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(realDir, link); err != nil {
		t.Fatalf("linking to the working directory: %v", err)
	}
	t.Chdir(link)

	rooted := filepath.Join(rootedDir, "app.db")
	got, err := resolveDatabasePath(rooted)
	if err != nil {
		t.Fatalf("resolving %s: %v", rooted, err)
	}
	if got != rooted {
		t.Errorf("resolveDatabasePath(%q) = %q, want %q", rooted, got, rooted)
	}

	wantRelative := filepath.Join(realDir, "app.db")
	got, err = resolveDatabasePath("app.db")
	if err != nil {
		t.Fatalf("resolving the relative name: %v", err)
	}
	if got != wantRelative {
		t.Errorf("resolveDatabasePath(%q) = %q, want %q", "app.db", got, wantRelative)
	}
}
