package mcp

import (
	"bytes"
	"os/exec"
	"strings"
	"testing"
)

const (
	modulePrefix   = "github.com/vislake/speed/pkg"
	mcpPath        = modulePrefix + "/mcp"
	eventsPath     = mcpPath + "/events"
	eventsgenPath  = mcpPath + "/eventsgen"
	manifestPath   = mcpPath + "/manifest"
	openapigenPath = modulePrefix + "/internal/openapigen"
	sdkPath        = "github.com/modelcontextprotocol/go-sdk/mcp"
	sdkJSONRPCPath = "github.com/modelcontextprotocol/go-sdk/jsonrpc"
	jsonschemaPath = "github.com/google/jsonschema-go/jsonschema"
	swaggestPrefix = "github.com/swaggest/"
)

// designDependencies is the import set design-mcp.md "依赖" names: the packages
// this module may take directly, and the SDK it serves the protocol through.
var designDependencies = map[string]bool{
	modulePrefix + "/core":             true,
	modulePrefix + "/config":           true,
	modulePrefix + "/http":             true,
	modulePrefix + "/authn":            true,
	modulePrefix + "/tenant":           true,
	modulePrefix + "/authz":            true,
	modulePrefix + "/log":              true,
	modulePrefix + "/clock":            true,
	modulePrefix + "/mcp/events":       true,
	modulePrefix + "/mcp/eventsclient": true,
	modulePrefix + "/mcp/manifest":     true,
	sdkPath:                            true,
}

// designThirdParty is the third-party import set design-mcp.md "依赖" names for
// pkg/mcp: gin for the handlers, the official Go SDK and its jsonrpc package,
// and the JSON Schema library.
var designThirdParty = map[string]bool{
	"github.com/gin-gonic/gin": true,
	jsonschemaPath:             true,
	sdkPath:                    true,
	sdkJSONRPCPath:             true,
}

// manifestDependencies is the direct import set pkg/mcp/manifest is allowed.
var manifestDependencies = map[string]bool{
	modulePrefix + "/core": true,
	modulePrefix + "/http": true,
	sdkPath:                true,
}

// manifestThirdParty is the third-party import set pkg/mcp/manifest is allowed:
// the official Go SDK only.
var manifestThirdParty = map[string]bool{sdkPath: true}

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
	checkDesignImports(t, ".", "pkg/mcp", designDependencies, designThirdParty,
		[]string{
			modulePrefix + "/core", modulePrefix + "/config", modulePrefix + "/http",
			eventsPath, manifestPath,
		})
}

// TestManifestImportsOnlyItsDesignSet pins the manifest's direct imports to the
// design's pure dependency face.
func TestManifestImportsOnlyItsDesignSet(t *testing.T) {
	checkDesignImports(t, manifestPath, "pkg/mcp/manifest", manifestDependencies,
		manifestThirdParty, []string{modulePrefix + "/core", modulePrefix + "/http"})
}

// TestEventsgenImportsOnlyTheGeneratorAndStandardLibrary checks that the
// eventsgen forwarder takes no direct import beyond pkg/internal/openapigen and
// the standard library.
func TestEventsgenImportsOnlyTheGeneratorAndStandardLibrary(t *testing.T) {
	direct := goList(t, "-f", "{{range .Imports}}{{.}}\n{{end}}", eventsgenPath)
	if !contains(direct, openapigenPath) {
		t.Fatalf("eventsgen does not import %s, so this is not its dependency face", openapigenPath)
	}
	for _, imp := range direct {
		if imp == openapigenPath || stdlibImport(imp) {
			continue
		}
		t.Errorf("pkg/mcp/eventsgen imports %s, beyond pkg/internal/openapigen and the standard library", imp)
	}
}

// TestMCPClosureHoldsNoEventSchemaGenerator checks that pkg/mcp's non-test
// closure reaches neither pkg/mcp/eventsgen nor the generator's libraries.
func TestMCPClosureHoldsNoEventSchemaGenerator(t *testing.T) {
	closure := goList(t, "-deps", "-f", "{{.ImportPath}}", mcpPath)
	if !contains(closure, mcpPath) || !contains(closure, sdkPath) {
		t.Fatalf("the closure listing does not hold pkg/mcp and the SDK, so it is not the " +
			"dependency face checked below")
	}
	for _, pkg := range closure {
		if pkg == eventsgenPath {
			t.Errorf("the non-test closure of pkg/mcp holds %s", eventsgenPath)
		}
		if strings.HasPrefix(pkg, swaggestPrefix) {
			t.Errorf("the non-test closure of pkg/mcp holds %s, which reaches the build-time generator", pkg)
		}
	}
}

func stdlibImport(imp string) bool {
	first, _, _ := strings.Cut(imp, "/")
	return !strings.Contains(first, ".")
}

func checkDesignImports(t *testing.T, pkg, label string, allowed map[string]bool,
	thirdParty map[string]bool, required []string,
) {
	t.Helper()
	direct := goList(t, "-f", "{{range .Imports}}{{.}}\n{{end}}", pkg)
	var repoImports []string
	for _, imp := range direct {
		if strings.HasPrefix(imp, modulePrefix) {
			repoImports = append(repoImports, imp)
			if !allowed[imp] {
				t.Errorf("%s imports %s, which design-mcp.md \"依赖\" does not list", label, imp)
			}
			continue
		}
		if first, _, _ := strings.Cut(imp, "/"); !strings.Contains(first, ".") {
			continue
		}
		if !thirdParty[imp] {
			t.Errorf("%s imports %s, which design-mcp.md \"依赖\" does not allow as a "+
				"third-party package", label, imp)
		}
	}
	for _, need := range required {
		if !contains(repoImports, need) {
			t.Errorf("%s does not import %s, and the design makes it a dependency", label, need)
		}
	}
	if !contains(direct, sdkPath) {
		t.Errorf("%s does not import the official Go SDK %s; the MCP protocol is served "+
			"through it", label, sdkPath)
	}
}

// TestNoModuleBelowMCPImportsIt guards the dependency direction: the closure of
// every module under this one stays free of pkg/mcp and pkg/mcp/manifest, so
// the SDK reaches only the binaries that assemble it.
func TestNoModuleBelowMCPImportsIt(t *testing.T) {
	for _, module := range modulesThatMustNotImportMCP {
		closure := goList(t, "-deps", "-f", "{{.ImportPath}}", module)
		for _, forbidden := range []string{mcpPath, manifestPath} {
			if contains(closure, forbidden) {
				t.Errorf("the closure of %s holds %s, so the SDK enters a module's closure "+
					"without an assembly asking for it", module, forbidden)
			}
		}
		if contains(closure, sdkPath) {
			t.Errorf("the closure of %s holds the SDK %s, so the SDK enters a module's "+
				"closure without an assembly asking for it", module, sdkPath)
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
