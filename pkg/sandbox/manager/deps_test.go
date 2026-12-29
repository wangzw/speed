package manager

import (
	"os/exec"
	"slices"
	"strings"
	"testing"
)

const (
	sandboxPackagePath = "github.com/vislake/speed/pkg/sandbox"
	containerClientDir = "github.com/moby/"
)

var backendPackages = []string{
	sandboxPackagePath + "/docker",
	sandboxPackagePath + "/supervisor",
}

// TestManagerImportsNoBackend checks that the manager package does not
// depend on a backend implementation or a container client, so it reaches a
// backend only through sandbox.Runtime.
func TestManagerImportsNoBackend(t *testing.T) {
	synthetic := []string{
		"context",
		sandboxPackagePath,
		sandboxPackagePath + "/docker/internal/x",
		sandboxPackagePath + "/supervisor",
		containerClientDir + "moby/client",
		sandboxPackagePath + "/dockerish",
	}
	want := []string{
		containerClientDir + "moby/client",
		sandboxPackagePath + "/docker/internal/x",
		sandboxPackagePath + "/supervisor",
	}
	if got := backendImports(synthetic); !slices.Equal(got, want) {
		t.Fatalf("backendImports reports %v, want %v", got, want)
	}

	out, err := exec.Command("go", "list", "-deps", ".").CombinedOutput()
	if err != nil {
		t.Fatalf("go list -deps failed: %v\n%s", err, out)
	}
	reached := strings.Fields(string(out))
	if len(reached) == 0 {
		t.Fatal("go list -deps listed nothing, so there is no dependency face to check")
	}
	for _, pkg := range backendImports(reached) {
		t.Errorf("the manager depends on %s: it reaches a backend only through sandbox.Runtime", pkg)
	}
}

// backendImports returns the packages among reached that are a backend
// implementation subpackage or a container client, sorted.
func backendImports(reached []string) []string {
	var out []string
	for _, pkg := range reached {
		if strings.HasPrefix(pkg, containerClientDir) || slices.ContainsFunc(backendPackages, func(root string) bool {
			return pkg == root || strings.HasPrefix(pkg, root+"/")
		}) {
			out = append(out, pkg)
		}
	}
	slices.Sort(out)
	return out
}
