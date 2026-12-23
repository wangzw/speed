package quiesce

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

const (
	moduleImportPath = "github.com/vislake/speed/pkg"
	quiescePath      = moduleImportPath + "/quiesce"
	quiescetestPath  = quiescePath + "/quiescetest"
)

// TestQuiesceImportsStandardLibraryOnly checks that the root package depends on the standard
// library alone.
func TestQuiesceImportsStandardLibraryOnly(t *testing.T) {
	out, err := exec.Command("go", "list", "-deps", quiescePath).CombinedOutput()
	if err != nil {
		t.Fatalf("go list -deps %s: %v\n%s", quiescePath, err, out)
	}
	deps := splitLines(out)
	if !slices.Contains(deps, quiescePath) {
		t.Fatalf("the dependency listing does not hold %s, so the import rule has nothing to read", quiescePath)
	}
	for _, v := range rootImportViolations(deps, quiescePath) {
		t.Error(v)
	}
}

// TestTheQuiesceImportRuleFailsOnAForbiddenImport checks that a non-standard dependency of the
// root package is reported as a violation.
func TestTheQuiesceImportRuleFailsOnAForbiddenImport(t *testing.T) {
	deps := []string{quiescePath, "context", moduleImportPath + "/core"}
	got := rootImportViolations(deps, quiescePath)
	want := []string{fmt.Sprintf("%s imports %s, which is outside the standard library",
		quiescePath, moduleImportPath+"/core")}
	if !slices.Equal(got, want) {
		t.Fatalf("violations = %v, want %v", got, want)
	}
}

type listed struct {
	ImportPath string
	Imports    []string
}

func goList(t *testing.T) []listed {
	t.Helper()
	cmd := exec.Command("go", "list", "-e", "-json=ImportPath,Imports", moduleImportPath+"/...")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list %s/...: %v\n%s", moduleImportPath, err, stderr.String())
	}
	var pkgs []listed
	dec := json.NewDecoder(bytes.NewReader(out))
	for {
		var p listed
		if err := dec.Decode(&p); err != nil {
			if errors.Is(err, io.EOF) {
				return pkgs
			}
			t.Fatalf("decoding go list output: %v", err)
		}
		pkgs = append(pkgs, p)
	}
}

// TestNoProductionCodeImportsQuiescetest checks that only test code in pkg imports the helper.
func TestNoProductionCodeImportsQuiescetest(t *testing.T) {
	pkgs := goList(t)
	if len(pkgs) == 0 {
		t.Fatal("the package listing is empty, so the import rule has nothing to read")
	}
	if !slices.ContainsFunc(pkgs, func(p listed) bool { return p.ImportPath == quiescetestPath }) {
		t.Fatalf("the listing does not hold %s, so the import rule has nothing to read", quiescetestPath)
	}
	for _, v := range quiescetestImportViolations(pkgs) {
		t.Error(v)
	}
}

// TestTheQuiescetestImportRuleFailsOnAForbiddenImport checks that a non-test import of the
// helper outside its own package is reported as a violation.
func TestTheQuiescetestImportRuleFailsOnAForbiddenImport(t *testing.T) {
	pkgs := []listed{
		{ImportPath: quiescetestPath, Imports: []string{quiescePath}},
		{ImportPath: quiescePath, Imports: []string{"context"}},
		{ImportPath: moduleImportPath + "/settings", Imports: []string{quiescetestPath}},
	}
	got := quiescetestImportViolations(pkgs)
	want := []string{moduleImportPath + "/settings imports quiescetest outside a test file"}
	if !slices.Equal(got, want) {
		t.Fatalf("violations = %v, want %v", got, want)
	}
}

func rootImportViolations(deps []string, self string) []string {
	var out []string
	for _, dep := range deps {
		if dep == self || stdlibPackage(dep) {
			continue
		}
		out = append(out, fmt.Sprintf("%s imports %s, which is outside the standard library", self, dep))
	}
	slices.Sort(out)
	return out
}

func quiescetestImportViolations(pkgs []listed) []string {
	var out []string
	for _, p := range pkgs {
		if p.ImportPath == quiescetestPath {
			continue
		}
		if slices.Contains(p.Imports, quiescetestPath) {
			out = append(out, p.ImportPath+" imports quiescetest outside a test file")
		}
	}
	slices.Sort(out)
	return out
}

func splitLines(out []byte) []string {
	trimmed := strings.TrimSpace(string(out))
	if trimmed == "" {
		return nil
	}
	return strings.Split(trimmed, "\n")
}

func stdlibPackage(pkg string) bool {
	first, _, _ := strings.Cut(pkg, "/")
	return !strings.Contains(first, ".")
}
