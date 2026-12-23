package quiescetest

import (
	"encoding/json"
	"fmt"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

const (
	moduleImportPath = "github.com/vislake/speed/pkg"
	corePath         = moduleImportPath + "/core"
	quiescePath      = moduleImportPath + "/quiesce"
	quiescetestPath  = quiescePath + "/quiescetest"
)

// TestQuiesceTestImportsOnlyAllowedPackages checks that the helper's non-test code imports only
// the standard library, pkg/core and pkg/quiesce.
func TestQuiesceTestImportsOnlyAllowedPackages(t *testing.T) {
	out, err := exec.Command("go", "list", "-json=ImportPath,Imports", quiescetestPath).CombinedOutput()
	if err != nil {
		t.Fatalf("go list %s: %v\n%s", quiescetestPath, err, out)
	}
	var p listed
	if err := json.Unmarshal(out, &p); err != nil {
		t.Fatalf("decoding go list output: %v", err)
	}
	if p.ImportPath != quiescetestPath {
		t.Fatalf("the listing names package %q, want %q", p.ImportPath, quiescetestPath)
	}
	if len(p.Imports) == 0 {
		t.Fatal("the listing reports no imports, so the import rule has nothing to read")
	}
	for _, v := range quiescetestImportViolations(p) {
		t.Error(v)
	}
}

// TestTheQuiesceTestImportRuleFailsOnAForbiddenImport checks that an import outside the allowed
// packages is reported as a violation.
func TestTheQuiesceTestImportRuleFailsOnAForbiddenImport(t *testing.T) {
	p := listed{
		ImportPath: quiescetestPath,
		Imports:    []string{"context", corePath, quiescePath, moduleImportPath + "/log"},
	}
	got := quiescetestImportViolations(p)
	want := []string{fmt.Sprintf(
		"%s imports %s, which is neither the standard library nor pkg/core nor pkg/quiesce",
		quiescetestPath, moduleImportPath+"/log")}
	if !slices.Equal(got, want) {
		t.Fatalf("violations = %v, want %v", got, want)
	}
}

type listed struct {
	ImportPath string
	Imports    []string
}

func quiescetestImportViolations(p listed) []string {
	var out []string
	for _, imp := range p.Imports {
		switch {
		case stdlibPackage(imp), imp == corePath, imp == quiescePath:
			continue
		}
		out = append(out, fmt.Sprintf(
			"%s imports %s, which is neither the standard library nor pkg/core nor pkg/quiesce",
			p.ImportPath, imp))
	}
	slices.Sort(out)
	return out
}

func stdlibPackage(pkg string) bool {
	first, _, _ := strings.Cut(pkg, "/")
	return !strings.Contains(first, ".")
}
