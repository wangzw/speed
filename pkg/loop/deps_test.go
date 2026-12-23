package loop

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
	loopPath         = moduleImportPath + "/loop"
	clockPath        = moduleImportPath + "/clock"
	logPath          = moduleImportPath + "/log"
	quiescePath      = moduleImportPath + "/quiesce"
)

type listed struct {
	ImportPath string
	Imports    []string
}

func goList(t *testing.T) []listed {
	t.Helper()
	cmd := exec.Command("go", "list", "-e", "-json=ImportPath,Imports", moduleImportPath+"/loop/...")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list %s/loop/...: %v\n%s", moduleImportPath, err, stderr.String())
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

// TestLoopImportsOnlyAllowedPackages checks that non-test code of pkg/loop imports only the standard library, pkg/clock, pkg/log and pkg/quiesce.
func TestLoopImportsOnlyAllowedPackages(t *testing.T) {
	pkgs := goList(t)
	if len(pkgs) == 0 {
		t.Fatal("the listing is empty")
	}
	if !slices.ContainsFunc(pkgs, func(p listed) bool { return p.ImportPath == loopPath }) {
		t.Fatalf("the listing does not hold %s, so the rule has nothing to read", loopPath)
	}
	for _, v := range loopImportViolations(pkgs) {
		t.Error(v)
	}
}

// TestTheLoopImportRuleFailsOnAForbiddenImport checks that the rule reports a forbidden import.
func TestTheLoopImportRuleFailsOnAForbiddenImport(t *testing.T) {
	forbidden := moduleImportPath + "/core"
	pkgs := []listed{
		{ImportPath: loopPath, Imports: []string{"context", clockPath, logPath, quiescePath, forbidden}},
	}
	got := loopImportViolations(pkgs)
	want := []string{fmt.Sprintf(
		"%s imports %s, which is outside the standard library, pkg/clock, pkg/log and pkg/quiesce", loopPath, forbidden)}
	if !slices.Equal(got, want) {
		t.Fatalf("violations = %v, want %v", got, want)
	}
}

func loopImportViolations(pkgs []listed) []string {
	var out []string
	for _, p := range pkgs {
		if p.ImportPath != loopPath {
			continue
		}
		for _, imp := range p.Imports {
			if isStdlib(imp) || imp == clockPath || imp == logPath || imp == quiescePath {
				continue
			}
			out = append(out, fmt.Sprintf(
				"%s imports %s, which is outside the standard library, pkg/clock, pkg/log and pkg/quiesce", p.ImportPath, imp))
		}
	}
	slices.Sort(out)
	return out
}

func isStdlib(path string) bool {
	first, _, _ := strings.Cut(path, "/")
	return !strings.Contains(first, ".")
}
