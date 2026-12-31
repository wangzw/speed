//go:build windows

package manager

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vislake/speed/pkg/credential"
)

// TestDirOpenUnsupportedOnWindows checks that opening a credential directory
// answers credential.ErrUnsupported without the host path.
func TestDirOpenUnsupportedOnWindows(t *testing.T) {
	root := t.TempDir()
	d, closeDir, err := openDir(root)
	if !errors.Is(err, credential.ErrUnsupported) || d != nil || closeDir != nil {
		t.Fatalf("openDir = %v, %v, %v; want only an error matching credential.ErrUnsupported", d, closeDir != nil, err)
	}
	if host := filepath.Dir(root); strings.Contains(err.Error(), host) {
		t.Errorf("error %q carries the host path %s", err, host)
	}
}
