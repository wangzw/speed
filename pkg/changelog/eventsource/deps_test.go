package eventsource_test

import (
	"go/parser"
	"go/token"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const (
	packagePath   = "github.com/vislake/speed/pkg/changelog/eventsource"
	changelogPath = "github.com/vislake/speed/pkg/changelog"
	eventsPath    = "github.com/vislake/speed/pkg/mcp/events"
	mcpPath       = "github.com/vislake/speed/pkg/mcp"
	gormPath      = "gorm.io/gorm"
)

// TestDirectImportsAreTheDeclaredSet holds the non-test source files to the
// package's documented dependency set: the standard library, pkg/changelog,
// pkg/mcp/events and GORM.
func TestDirectImportsAreTheDeclaredSet(t *testing.T) {
	out, err := exec.Command("go", "list", "-f", "{{.Dir}}\n{{range .GoFiles}}{{.}}\n{{end}}", ".").CombinedOutput()
	if err != nil {
		t.Fatalf("go list . failed: %v\n%s", err, out)
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) < 2 {
		t.Fatalf("go list . listed no Go files:\n%s", out)
	}
	dir := lines[0]
	files := lines[1:]
	allowed := map[string]bool{
		changelogPath: true,
		eventsPath:    true,
		gormPath:      true,
	}
	seen := map[string]bool{}
	for _, name := range files {
		file := filepath.Join(dir, name)
		parsed, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("reading the imports of %s: %v", file, err)
		}
		for _, spec := range parsed.Imports {
			imported := strings.Trim(spec.Path.Value, "\"`")
			if stdlibPackage(imported) {
				continue
			}
			if !allowed[imported] {
				t.Errorf("%s imports %s, outside the declared dependency set", name, imported)
			}
			seen[imported] = true
		}
	}
	for _, required := range []string{changelogPath, eventsPath, gormPath} {
		if !seen[required] {
			t.Errorf("the package does not import %s, and the declared dependency set names it", required)
		}
	}
}

// TestMCPDoesNotImportTheAdapter checks that pkg/mcp, which sits outside the
// adapter's dependency closure, does not import the adapter.
func TestMCPDoesNotImportTheAdapter(t *testing.T) {
	out, err := exec.Command("go", "list", "-deps", mcpPath).CombinedOutput()
	if err != nil {
		t.Fatalf("go list -deps %s failed: %v\n%s", mcpPath, err, out)
	}
	reached := make(map[string]bool)
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if pkg := strings.TrimSpace(line); pkg != "" {
			reached[pkg] = true
		}
	}
	if !reached[mcpPath] {
		t.Fatalf("go list -deps %s does not list %s, so there is no closure to check", mcpPath, mcpPath)
	}
	if reached[packagePath] {
		t.Errorf("%s imports %s, but the MCP server sits outside the change-log adapter", mcpPath, packagePath)
	}
}

// stdlibPackage reports whether a package path names a package of the standard
// library, whose first path element never carries a dot.
func stdlibPackage(pkg string) bool {
	first, _, _ := strings.Cut(pkg, "/")
	return !strings.Contains(first, ".")
}
