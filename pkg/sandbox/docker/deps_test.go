package docker_test

import (
	"os/exec"
	"slices"
	"strings"
	"testing"
)

const (
	moduleImportPath = "github.com/vislake/speed/pkg"
	// clientPrefix and errdefsImport open the import paths only the backend and its fixture may
	// import: the Docker client modules and the error categories they report.
	clientPrefix  = "github.com/moby/"
	errdefsImport = "github.com/containerd/errdefs"
)

var allowedImporters = []string{
	moduleImportPath + "/sandbox/docker",
	moduleImportPath + "/sandbox/internal/dockertest",
}

// TestOnlyTheBackendAndItsFixtureImportTheDockerClient checks that, in this module, the packages
// that import the Docker client modules or the error categories they report, test files left out,
// are the backend and its integration test fixture.
func TestOnlyTheBackendAndItsFixtureImportTheDockerClient(t *testing.T) {
	// The package directory is two levels below the module root.
	cmd := exec.Command("go", "list", "-f", `{{.ImportPath}}{{"\t"}}{{join .Imports " "}}`, "./...")
	cmd.Dir = "../.."
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go list failed: %v\n%s", err, out)
	}
	listing := string(out)
	for _, pkg := range allowedImporters {
		if !strings.Contains(listing, pkg+"\t") {
			t.Fatalf("the listing does not hold %s, so it is not the module's package list:\n%s", pkg, listing)
		}
	}
	for _, offender := range clientImporters(listing, allowedImporters) {
		t.Errorf("%s imports the Docker client, which only the backend and its fixture may", offender)
	}
}

// TestTheDependencyGuardReportsAnOffender checks that clientImporters reports a package outside
// the allowed ones once, and does not report the allowed ones or packages that import neither.
func TestTheDependencyGuardReportsAnOffender(t *testing.T) {
	listing := strings.Join([]string{
		moduleImportPath + "/sandbox/docker\tcontext github.com/moby/moby/client github.com/containerd/errdefs",
		moduleImportPath + "/sandbox/internal/dockertest\tgithub.com/moby/moby/client",
		moduleImportPath + "/sandbox\tcontext errors",
		moduleImportPath + "/sandbox/manager\tcontext github.com/moby/moby/api/types/container",
		moduleImportPath + "/tenant\tgithub.com/containerd/errdefs github.com/moby/moby/client",
		moduleImportPath + "/objectstore\tgithub.com/minio/minio-go/v7",
	}, "\n")
	got := clientImporters(listing, allowedImporters)
	want := []string{moduleImportPath + "/sandbox/manager", moduleImportPath + "/tenant"}
	if !slices.Equal(got, want) {
		t.Errorf("reported %v, want %v", got, want)
	}
}

func clientImporters(listing string, allowed []string) []string {
	var out []string
	for line := range strings.SplitSeq(listing, "\n") {
		pkg, imports, _ := strings.Cut(strings.TrimSpace(line), "\t")
		if pkg == "" || slices.Contains(allowed, pkg) {
			continue
		}
		for imp := range strings.FieldsSeq(imports) {
			if strings.HasPrefix(imp, clientPrefix) || imp == errdefsImport || strings.HasPrefix(imp, errdefsImport+"/") {
				out = append(out, pkg)
				break
			}
		}
	}
	slices.Sort(out)
	return out
}
