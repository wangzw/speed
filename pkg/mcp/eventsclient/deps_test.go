package eventsclient_test

import (
	"encoding/json"
	"go/parser"
	"go/token"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const packagePath = "github.com/vislake/speed/pkg/mcp/eventsclient"

// listed is the part of go list's package description this test reads.
type listed struct {
	ImportPath     string
	Dir            string
	IgnoredGoFiles []string
}

// TestTheClientPackageImportsTheStandardLibraryAlone checks that the dependency
// closure of this package's non-test files, including files a build constraint
// leaves out of the build, holds no package outside the standard library
// except the package itself.
func TestTheClientPackageImportsTheStandardLibraryAlone(t *testing.T) {
	face := dependenciesOf(t, ".")
	if !face["encoding/json"] {
		t.Fatalf("the client package's dependency list does not hold encoding/json: what is " +
			"checked below is not this package's dependency face")
	}
	for pkg := range face {
		if pkg == packagePath || stdlibPackage(pkg) {
			continue
		}
		t.Errorf("the client package depends on %s, beyond the standard library. Hosts import "+
			"this package for their event tests, and the SDK or pkg/mcp in its closure would reach "+
			"each of them", pkg)
	}
	pkg := packageList(t, ".")
	if pkg.ImportPath != packagePath {
		t.Fatalf("go list described %s, not %s", pkg.ImportPath, packagePath)
	}
	for _, name := range pkg.IgnoredGoFiles {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		for _, imp := range readImports(t, filepath.Join(pkg.Dir, name)) {
			if imp == packagePath || stdlibPackage(imp) {
				continue
			}
			t.Errorf("the client package's ignored non-test file %s imports %s, beyond the standard "+
				"library. Hosts import this package for their event tests, and the SDK or pkg/mcp "+
				"in its closure would reach each of them", name, imp)
		}
	}
}

func dependenciesOf(t *testing.T, target string) map[string]bool {
	t.Helper()
	out, err := exec.Command("go", "list", "-deps", target).CombinedOutput()
	if err != nil {
		t.Fatalf("go list -deps %s failed: %v\n%s", target, err, out)
	}
	reached := make(map[string]bool)
	for line := range strings.SplitSeq(strings.TrimSpace(string(out)), "\n") {
		if pkg := strings.TrimSpace(line); pkg != "" {
			reached[pkg] = true
		}
	}
	if len(reached) == 0 {
		t.Fatalf("go list -deps %s listed nothing, so there is no dependency face to check", target)
	}
	return reached
}

func packageList(t *testing.T, target string) listed {
	t.Helper()
	const fields = "ImportPath,Dir,IgnoredGoFiles"
	cmd := exec.Command("go", "list", "-e", "-json="+fields, target)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list -e -json %s failed: %v\n%s", target, err, stderr.String())
	}
	var p listed
	if err := json.Unmarshal(out, &p); err != nil {
		t.Fatalf("decoding go list output for %s: %v\n%s", target, err, out)
	}
	if p.ImportPath == "" || p.Dir == "" {
		t.Fatalf("go list -e -json %s described no package:\n%s", target, out)
	}
	return p
}

func readImports(t *testing.T, path string) []string {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
	if err != nil {
		t.Fatalf("reading the imports of %s: %v", path, err)
	}
	var out []string
	for _, spec := range f.Imports {
		out = append(out, strings.Trim(spec.Path.Value, "\"`"))
	}
	return out
}

// stdlibPackage reports whether a package path names a package of the standard
// library, whose first path element never carries a dot.
func stdlibPackage(pkg string) bool {
	first, _, _ := strings.Cut(pkg, "/")
	return !strings.Contains(first, ".")
}
