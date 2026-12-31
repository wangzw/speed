package main

import (
	"os/exec"
	"strings"
	"testing"
)

const entryWireImportPath = "github.com/vislake/speed/pkg/credential/internal/helperwire"

// TestHelperDependencies checks that the program reaches only the standard library and the
// helperwire package.
func TestHelperDependencies(t *testing.T) {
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
		if entryOffendsDependencies(pkg) {
			t.Errorf("the helper depends on %s: only the standard library and %s are allowed",
				pkg, entryWireImportPath)
		}
	}
}

// TestHelperDependencyGuardReports checks that the dependency guard accepts the allowed import
// paths and the program itself and reports every other module path.
func TestHelperDependencyGuardReports(t *testing.T) {
	for pkg, want := range map[string]bool{
		"io":                false,
		"internal/abi":      false,
		entryWireImportPath: false,
		"github.com/vislake/speed/pkg/credential/helper":  false,
		"github.com/vislake/speed/pkg/credential":         true,
		"github.com/vislake/speed/pkg/credential/manager": true,
		"github.com/vislake/speed/pkg/core":               true,
		"golang.org/x/crypto/ssh":                         true,
	} {
		if got := entryOffendsDependencies(pkg); got != want {
			t.Errorf("entryOffendsDependencies(%q) = %v, want %v", pkg, got, want)
		}
	}
}

func entryOffendsDependencies(pkg string) bool {
	if pkg == entryWireImportPath || strings.HasSuffix(pkg, "/credential/helper") {
		return false
	}
	first, _, _ := strings.Cut(pkg, "/")
	return strings.Contains(first, ".")
}
