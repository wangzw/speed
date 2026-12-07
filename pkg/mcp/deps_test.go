package mcp

import (
	"bytes"
	"os/exec"
	"strings"
	"testing"
)

const (
	modulePrefix = "github.com/vislake/speed/pkg"
	mcpPath      = modulePrefix + "/mcp"
	sdkPath      = "github.com/modelcontextprotocol/go-sdk/mcp"
)

// designDependencies is the import set design-mcp.md "依赖" names: the packages
// this module may take directly, and the SDK it serves the protocol through.
var designDependencies = map[string]bool{
	modulePrefix + "/core":   true,
	modulePrefix + "/config": true,
	modulePrefix + "/http":   true,
	modulePrefix + "/authn":  true,
	modulePrefix + "/tenant": true,
	modulePrefix + "/authz":  true,
	modulePrefix + "/log":    true,
	sdkPath:                  true,
}

// modulesThatMustNotImportMCP are the modules the design says sit below this
// one: none of them may grow a dependency on it, because the SDK would then
// enter their closures.
var modulesThatMustNotImportMCP = []string{
	modulePrefix + "/core",
	modulePrefix + "/config",
	modulePrefix + "/http",
	modulePrefix + "/authn",
	modulePrefix + "/tenant",
	modulePrefix + "/authz",
	modulePrefix + "/log",
}

// TestMCPImportsOnlyItsDesignSet pins the direct imports to design-mcp.md "依赖".
func TestMCPImportsOnlyItsDesignSet(t *testing.T) {
	direct := goList(t, "-f", "{{range .Imports}}{{.}}\n{{end}}", "./mcp")
	var repoImports []string
	for _, imp := range direct {
		switch {
		case imp == sdkPath:
			// in the declared set below
		case strings.HasPrefix(imp, modulePrefix):
			repoImports = append(repoImports, imp)
		}
		if strings.HasPrefix(imp, modulePrefix) && !designDependencies[imp] {
			t.Errorf("pkg/mcp imports %s, which design-mcp.md \"依赖\" does not list", imp)
		}
	}
	for _, required := range []string{modulePrefix + "/core", modulePrefix + "/config", modulePrefix + "/http"} {
		if !contains(repoImports, required) {
			t.Errorf("pkg/mcp does not import %s, and the design makes it a dependency", required)
		}
	}
	if !contains(direct, sdkPath) {
		t.Errorf("pkg/mcp does not import the official Go SDK %s; the MCP protocol is served "+
			"through it", sdkPath)
	}
}

// TestNoModuleBelowMCPImportsIt guards the dependency direction: the closure of
// every module under this one stays free of pkg/mcp, so the SDK reaches only the
// binaries that assemble it.
func TestNoModuleBelowMCPImportsIt(t *testing.T) {
	for _, module := range modulesThatMustNotImportMCP {
		closure := goList(t, "-deps", "-f", "{{.ImportPath}}", module)
		if contains(closure, mcpPath) {
			t.Errorf("the closure of %s holds %s, so the SDK enters a module's closure "+
				"without an assembly asking for it", module, mcpPath)
		}
	}
}

func goList(t *testing.T, args ...string) []string {
	t.Helper()
	cmd := exec.Command("go", append([]string{"list", "-e"}, args...)...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list %v: %v\n%s", args, err, stderr.String())
	}
	return strings.Fields(string(out))
}

func contains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}
