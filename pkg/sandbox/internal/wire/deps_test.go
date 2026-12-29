package wire

import (
	"os/exec"
	"slices"
	"strings"
	"testing"
)

const unixImportPath = "golang.org/x/sys/unix"

// TestWireDependencies checks that the package reaches only the standard library and
// golang.org/x/sys/unix, so the manager and the supervisor can both import it.
func TestWireDependencies(t *testing.T) {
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
	if !slices.Contains(reached, "context") && !slices.Contains(reached, "io") {
		t.Fatalf("go list -deps listed no standard library package: %v", reached)
	}
	for _, pkg := range reached {
		if offendsWireDependencies(pkg) {
			t.Errorf("wire depends on %s: only the standard library and %s are allowed", pkg, unixImportPath)
		}
	}
}

// TestWireDependencyGuardReports checks that the dependency check flags exactly the packages
// outside the standard library and golang.org/x/sys/unix, so that TestWireDependencies can be
// trusted.
func TestWireDependencyGuardReports(t *testing.T) {
	for pkg, want := range map[string]bool{
		"io":                                   false,
		"internal/abi":                         false,
		unixImportPath:                         false,
		"golang.org/x/sys/cpu":                 true,
		"github.com/vislake/speed/pkg/core":    true,
		"github.com/vislake/speed/pkg/sandbox": true,
	} {
		if got := offendsWireDependencies(pkg); got != want {
			t.Errorf("offendsWireDependencies(%q) = %v, want %v", pkg, got, want)
		}
	}
}

func offendsWireDependencies(pkg string) bool {
	if pkg == unixImportPath || strings.HasSuffix(pkg, "/internal/wire") {
		return false
	}
	first, _, _ := strings.Cut(pkg, "/")
	return strings.Contains(first, ".")
}
