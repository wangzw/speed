package sandbox

import (
	"os/exec"
	"slices"
	"strings"
	"testing"
)

const speedPackagePath = "github.com/vislake/speed/pkg/"

// forbiddenRoots are the packages, each with everything below it, that the
// carrier must not depend on: the other credential modules, the sandbox
// capability's implementation and the Docker client.
var forbiddenRoots = []string{
	speedPackagePath + "credential/manager",
	speedPackagePath + "credential/local",
	speedPackagePath + "credential/admin",
	speedPackagePath + "sandbox/manager",
	speedPackagePath + "sandbox/docker",
	speedPackagePath + "sandbox/supervisor",
	speedPackagePath + "sandbox/internal",
	"github.com/moby",
	"github.com/docker/docker",
	"github.com/containerd/errdefs",
}

// TestPackageDependencies checks that the dependency closure of the package
// holds none of the forbidden packages, and that the check reports exactly
// those among a synthetic listing.
func TestPackageDependencies(t *testing.T) {
	synthetic := []string{
		"context",
		speedPackagePath + "credential",
		speedPackagePath + "credential/delivery",
		speedPackagePath + "credential/internal/helperwire",
		speedPackagePath + "credential/manager",
		speedPackagePath + "credential/managerx",
		speedPackagePath + "credential/admin/internal/x",
		speedPackagePath + "sandbox",
		speedPackagePath + "sandbox/docker",
		speedPackagePath + "sandbox/internal/wire",
		"github.com/moby/moby/client",
		"github.com/containerd/errdefs/pkg/errhttp",
	}
	want := []string{
		"github.com/containerd/errdefs/pkg/errhttp",
		"github.com/moby/moby/client",
		speedPackagePath + "credential/admin/internal/x",
		speedPackagePath + "credential/manager",
		speedPackagePath + "sandbox/docker",
		speedPackagePath + "sandbox/internal/wire",
	}
	if got := forbiddenDeps(synthetic); !slices.Equal(got, want) {
		t.Fatalf("forbiddenDeps reports %v, want %v", got, want)
	}

	out, err := exec.Command("go", "list", "-deps", ".").CombinedOutput()
	if err != nil {
		t.Fatalf("go list -deps failed: %v\n%s", err, out)
	}
	reached := strings.Fields(string(out))
	if !slices.Contains(reached, speedPackagePath+"sandbox") || !slices.Contains(reached, speedPackagePath+"credential/delivery") {
		t.Fatalf("go list -deps does not reach the sandbox contract and the delivery layer, so it is not this package's closure:\n%s", out)
	}
	for _, pkg := range forbiddenDeps(reached) {
		t.Errorf("the package depends on %s", pkg)
	}
}

// forbiddenDeps returns the packages among reached that are a forbidden root
// or below one, sorted.
func forbiddenDeps(reached []string) []string {
	var out []string
	for _, pkg := range reached {
		if slices.ContainsFunc(forbiddenRoots, func(root string) bool {
			return pkg == root || strings.HasPrefix(pkg, root+"/")
		}) {
			out = append(out, pkg)
		}
	}
	slices.Sort(out)
	return out
}
