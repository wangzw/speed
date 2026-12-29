package sandbox_test

import (
	"os/exec"
	"slices"
	"strings"
	"testing"
)

const moduleImportPath = "github.com/vislake/speed/pkg"

const sandboxRootPath = moduleImportPath + "/sandbox"

const containerClientPrefix = "github.com/moby/"

// allowedRepositoryImports are the only packages of this repository the root
// package may import directly.
var allowedRepositoryImports = []string{
	moduleImportPath + "/config",
	moduleImportPath + "/core",
	moduleImportPath + "/internal/literal",
	moduleImportPath + "/log",
}

var upperLayerPrefixes = []string{
	moduleImportPath + "/authz",
	moduleImportPath + "/db",
	moduleImportPath + "/http",
	moduleImportPath + "/tenant",
}

// TestRootPackageDependencies checks that the root package imports from this
// repository only the allowed packages, and that its dependency closure stays
// within the standard library, this repository and the closures of those
// allowed packages, with no container client and no upper-layer directory.
func TestRootPackageDependencies(t *testing.T) {
	for _, pkg := range repositoryImportsOutside(directImportsOf(t, "."), allowedRepositoryImports) {
		t.Errorf("the root package imports %s directly: only %s may be imported from this repository",
			pkg, strings.Join(allowedRepositoryImports, ", "))
	}

	budget := map[string]bool{}
	for _, pkg := range allowedRepositoryImports {
		for reached := range dependenciesOf(t, pkg) {
			budget[reached] = true
		}
	}

	for _, pkg := range offenders(dependenciesOf(t, "."), budget) {
		t.Errorf("the root package depends on %s: %s", pkg, reason(pkg))
	}
}

// TestDependencyGuardReportsOffenders checks that offenders reports a container
// client and an upper-layer directory once each while accepting budgeted
// packages, and that the direct-import check reports a package outside the
// allowed list.
func TestDependencyGuardReportsOffenders(t *testing.T) {
	const budgeted = "github.com/spf13/viper"
	budget := map[string]bool{budgeted: true}

	clean := map[string]bool{
		sandboxRootPath:                        true,
		"context":                              true,
		"time":                                 true,
		"internal/abi":                         true,
		moduleImportPath + "/core":             true,
		moduleImportPath + "/internal/literal": true,
		budgeted:                               true,
	}
	if got := offenders(clean, budget); len(got) != 0 {
		t.Errorf("the standard library, this repository and the budget closures are reported as "+
			"offending: %v", got)
	}

	client := containerClientPrefix + "moby/client"
	got := offenders(map[string]bool{sandboxRootPath: true, "context": true, client: true}, budget)
	if !slices.Equal(got, []string{client}) {
		t.Errorf("a container client is not reported exactly once: %v", got)
	}

	for _, dir := range upperLayerPrefixes {
		upper := dir + "/sub"
		got = offenders(map[string]bool{sandboxRootPath: true, "time": true, upper: true}, budget)
		if !slices.Equal(got, []string{upper}) {
			t.Errorf("an upper-layer feature directory %s is not reported exactly once: %v", dir, got)
		}
	}

	direct := []string{"context", moduleImportPath + "/core", moduleImportPath + "/db", moduleImportPath + "/log"}
	got = repositoryImportsOutside(direct, allowedRepositoryImports)
	if !slices.Equal(got, []string{moduleImportPath + "/db"}) {
		t.Errorf("a direct import outside the allowed list is not reported exactly once: %v", got)
	}
}

func repositoryImportsOutside(direct, allowed []string) []string {
	var out []string
	for _, pkg := range direct {
		if strings.HasPrefix(pkg, moduleImportPath+"/") && !slices.Contains(allowed, pkg) {
			out = append(out, pkg)
		}
	}
	slices.Sort(out)
	return out
}

func offenders(reached, budget map[string]bool) []string {
	var out []string
	for pkg := range reached {
		if underAny(pkg, upperLayerPrefixes) || strings.HasPrefix(pkg, containerClientPrefix) {
			out = append(out, pkg)
			continue
		}
		if stdlibPackage(pkg) || strings.HasPrefix(pkg, moduleImportPath+"/") || budget[pkg] {
			continue
		}
		out = append(out, pkg)
	}
	slices.Sort(out)
	return out
}

func reason(pkg string) string {
	switch {
	case strings.HasPrefix(pkg, containerClientPrefix):
		return "a container client belongs to the backend subpackage that binds it, so that a host " +
			"compiling this package carries no backend but the one it deploys on"
	case underAny(pkg, upperLayerPrefixes):
		return "an upper-layer feature directory belongs to the module that takes it up, not to the " +
			"interface package a caller and a backend both import"
	}
	return "a third-party module outside the closures of the allowed packages does not belong to the " +
		"interface package"
}

func underAny(path string, roots []string) bool {
	return slices.ContainsFunc(roots, func(root string) bool {
		return path == root || strings.HasPrefix(path, root+"/")
	})
}

func directImportsOf(t *testing.T, target string) []string {
	t.Helper()
	out, err := exec.Command("go", "list", "-f", `{{join .Imports "\n"}}`, target).CombinedOutput()
	if err != nil {
		t.Fatalf("go list %s failed: %v\n%s", target, err, out)
	}
	var imports []string
	for line := range strings.SplitSeq(strings.TrimSpace(string(out)), "\n") {
		if pkg := strings.TrimSpace(line); pkg != "" {
			imports = append(imports, pkg)
		}
	}
	return imports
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

func stdlibPackage(pkg string) bool {
	first, _, _ := strings.Cut(pkg, "/")
	return !strings.Contains(first, ".")
}
