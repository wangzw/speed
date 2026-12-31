package manager

import (
	"os/exec"
	"slices"
	"strings"
	"testing"
)

const (
	speedPackagePath = "github.com/vislake/speed/pkg/"
	sandboxPackage   = speedPackagePath + "sandbox"
)

// consumerPackages are the packages that use credentials by way of a
// consumption mode. The manager sits below them and imports none.
var consumerPackages = []string{
	speedPackagePath + "credential/delivery",
	speedPackagePath + "credential/sandbox",
	speedPackagePath + "credential/local",
	speedPackagePath + "credential/admin",
}

// TestManagerImportsNoConsumer checks that the dependency closure of the
// manager holds neither the sandbox capability nor a consumption mode, so a
// consumer depends on the manager and never the other way round.
func TestManagerImportsNoConsumer(t *testing.T) {
	synthetic := []string{
		"context",
		sandboxPackage,
		sandboxPackage + "/docker",
		sandboxPackage + "x",
		speedPackagePath + "credential",
		speedPackagePath + "credential/admin",
		speedPackagePath + "credential/admin/internal/x",
		speedPackagePath + "credential/delivery",
		speedPackagePath + "credential/deliveryx",
		speedPackagePath + "credential/internal/nofollow",
	}
	want := []string{
		speedPackagePath + "credential/admin",
		speedPackagePath + "credential/admin/internal/x",
		speedPackagePath + "credential/delivery",
		sandboxPackage,
		sandboxPackage + "/docker",
	}
	if got := forbiddenImports(synthetic); !slices.Equal(got, want) {
		t.Fatalf("forbiddenImports reports %v, want %v", got, want)
	}

	out, err := exec.Command("go", "list", "-deps", ".").CombinedOutput()
	if err != nil {
		t.Fatalf("go list -deps failed: %v\n%s", err, out)
	}
	reached := strings.Fields(string(out))
	if len(reached) == 0 {
		t.Fatal("go list -deps listed nothing, so there is no dependency face to check")
	}
	for _, pkg := range forbiddenImports(reached) {
		t.Errorf("the manager depends on %s: it must not reach the sandbox capability or a consumption mode", pkg)
	}
}

// forbiddenImports returns the packages among reached that are the sandbox
// capability or a consumption mode, or below one, sorted.
func forbiddenImports(reached []string) []string {
	roots := append([]string{sandboxPackage}, consumerPackages...)
	var out []string
	for _, pkg := range reached {
		if slices.ContainsFunc(roots, func(root string) bool {
			return pkg == root || strings.HasPrefix(pkg, root+"/")
		}) {
			out = append(out, pkg)
		}
	}
	slices.Sort(out)
	return out
}
