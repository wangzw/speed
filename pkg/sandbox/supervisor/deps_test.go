//go:build linux

package main

import (
	"os/exec"
	"strings"
	"testing"
)

const (
	entryUnixImportPath = "golang.org/x/sys/unix"
	entryWireImportPath = "github.com/vislake/speed/pkg/sandbox/internal/wire"
)

// TestSupervisorDependencies checks that the program reaches only the standard library,
// golang.org/x/sys/unix and the wire package.
func TestSupervisorDependencies(t *testing.T) {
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
			t.Errorf("the supervisor depends on %s: only the standard library, %s and %s are allowed",
				pkg, entryUnixImportPath, entryWireImportPath)
		}
	}
}

// TestSupervisorDependencyGuardReports checks that the dependency guard accepts the allowed import
// paths and the program itself and reports every other module path.
func TestSupervisorDependencyGuardReports(t *testing.T) {
	for pkg, want := range map[string]bool{
		"io":                false,
		"internal/abi":      false,
		entryUnixImportPath: false,
		entryWireImportPath: false,
		"github.com/vislake/speed/pkg/sandbox/supervisor": false,
		"golang.org/x/sys/cpu":                            true,
		"github.com/vislake/speed/pkg/core":               true,
		"github.com/vislake/speed/pkg/sandbox":            true,
	} {
		if got := entryOffendsDependencies(pkg); got != want {
			t.Errorf("entryOffendsDependencies(%q) = %v, want %v", pkg, got, want)
		}
	}
}

func entryOffendsDependencies(pkg string) bool {
	if pkg == entryUnixImportPath || pkg == entryWireImportPath || strings.HasSuffix(pkg, "/sandbox/supervisor") {
		return false
	}
	first, _, _ := strings.Cut(pkg, "/")
	return strings.Contains(first, ".")
}
