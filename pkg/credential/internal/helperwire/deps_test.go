package helperwire

import (
	"os/exec"
	"strings"
	"testing"
)

const helperwireImportPath = "github.com/vislake/speed/pkg/credential/internal/helperwire"

// TestHelperwireDependencies checks that the package reaches only the standard library.
func TestHelperwireDependencies(t *testing.T) {
	out, err := exec.Command("go", "list", "-deps", ".").CombinedOutput()
	if err != nil {
		t.Fatalf("go list -deps . failed: %v\n%s", err, out)
	}
	var reached []string
	for line := range strings.SplitSeq(strings.TrimSpace(string(out)), "\n") {
		if pkg := strings.TrimSpace(line); pkg != "" {
			reached = append(reached, pkg)
		}
	}
	if len(reached) == 0 {
		t.Fatalf("go list -deps . listed nothing")
	}
	for _, pkg := range reached {
		if offendsDependencies(pkg) {
			t.Errorf("helperwire depends on %s: only the standard library is allowed", pkg)
		}
	}
}

// TestHelperwireDependencyGuardReports checks that the dependency guard accepts standard library
// paths and the package itself and reports every other module path.
func TestHelperwireDependencyGuardReports(t *testing.T) {
	for pkg, want := range map[string]bool{
		"io":                                      false,
		"encoding/json":                           false,
		"internal/abi":                            false,
		helperwireImportPath:                      false,
		"golang.org/x/crypto/ssh":                 true,
		"golang.org/x/sys/unix":                   true,
		"github.com/vislake/speed/pkg/core":       true,
		"github.com/vislake/speed/pkg/sandbox":    true,
		"github.com/vislake/speed/pkg/credential": true,
		helperwireImportPath + "/other":           true,
	} {
		if got := offendsDependencies(pkg); got != want {
			t.Errorf("offendsDependencies(%q) = %v, want %v", pkg, got, want)
		}
	}
}

func offendsDependencies(pkg string) bool {
	if pkg == helperwireImportPath {
		return false
	}
	first, _, _ := strings.Cut(pkg, "/")
	return strings.Contains(first, ".")
}
