package admin

import (
	"bytes"
	"encoding/json"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

const (
	moduleImportPath = "github.com/vislake/speed/pkg"
	adminPath        = moduleImportPath + "/credential/admin"
)

// forbiddenRoots are the packages this module may not import, each with
// everything beneath it: the implementation behind the capabilities it takes,
// the delivery layer, the sandbox, and the database, which it has no table in.
var forbiddenRoots = []string{
	moduleImportPath + "/credential/manager",
	moduleImportPath + "/credential/delivery",
	moduleImportPath + "/sandbox",
	moduleImportPath + "/db",
}

var requiredImports = []string{
	moduleImportPath + "/credential",
	moduleImportPath + "/authz",
	moduleImportPath + "/authz/guard",
	moduleImportPath + "/authn",
	moduleImportPath + "/tenant",
	moduleImportPath + "/audit",
	moduleImportPath + "/http",
	moduleImportPath + "/core",
	moduleImportPath + "/config",
	moduleImportPath + "/feature",
	moduleImportPath + "/i18n",
	moduleImportPath + "/log",
}

func adminImports(t *testing.T) []string {
	t.Helper()
	cmd := exec.Command("go", "list", "-e", "-json=ImportPath,Imports", adminPath)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list %s: %v\n%s", adminPath, err, stderr.String())
	}
	var listed struct {
		ImportPath string
		Imports    []string
	}
	if err := json.Unmarshal(out, &listed); err != nil {
		t.Fatalf("decoding the go list output: %v", err)
	}
	if listed.ImportPath != adminPath {
		t.Fatalf("go list reported %q, want %q", listed.ImportPath, adminPath)
	}
	return listed.Imports
}

func forbiddenImports(imports []string) []string {
	var out []string
	for _, imp := range imports {
		for _, root := range forbiddenRoots {
			if imp == root || strings.HasPrefix(imp, root+"/") {
				out = append(out, imp)
			}
		}
	}
	slices.Sort(out)
	return out
}

func missingImports(imports []string) []string {
	var out []string
	for _, want := range requiredImports {
		if !slices.Contains(imports, want) {
			out = append(out, want)
		}
	}
	return out
}

// TestAdminDependencies checks that the package imports no implementation
// behind the capabilities it takes, no delivery layer, no sandbox and no
// database, and imports the interface packages it consumes, and that the
// rules report a violation.
func TestAdminDependencies(t *testing.T) {
	imports := adminImports(t)
	if len(imports) == 0 {
		t.Fatal("the listing holds no import, so it is not reading the package's files")
	}
	for _, imp := range forbiddenImports(imports) {
		t.Errorf("%s imports %s, which this module may not import", adminPath, imp)
	}
	for _, imp := range missingImports(imports) {
		t.Errorf("%s does not import %s, which the module consumes", adminPath, imp)
	}

	bad := []string{
		moduleImportPath + "/credential/manager",
		moduleImportPath + "/credential/manager/store",
		moduleImportPath + "/credential/delivery",
		moduleImportPath + "/sandbox/runtime",
		moduleImportPath + "/db",
		moduleImportPath + "/db/migrate",
	}
	if got := forbiddenImports(append([]string{"context", moduleImportPath + "/credential"}, bad...)); !slices.Equal(got, sortedCopy(bad)) {
		t.Errorf("the forbidden rule reports %v, want %v", got, sortedCopy(bad))
	}
	if got := forbiddenImports([]string{moduleImportPath + "/database", moduleImportPath + "/credentials"}); len(got) != 0 {
		t.Errorf("the forbidden rule reports %v for sibling names, want none", got)
	}
	short := slices.DeleteFunc(slices.Clone(requiredImports), func(s string) bool { return s == moduleImportPath+"/audit" })
	if got := missingImports(short); !slices.Equal(got, []string{moduleImportPath + "/audit"}) {
		t.Errorf("the presence rule reports %v, want the one missing import", got)
	}
}

func sortedCopy(in []string) []string {
	out := slices.Clone(in)
	slices.Sort(out)
	return out
}
