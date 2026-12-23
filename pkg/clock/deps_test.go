package clock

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
	clockPath        = moduleImportPath + "/clock"
	corePath         = moduleImportPath + "/core"
)

type listed struct {
	ImportPath string
	Imports    []string
}

func goList(t *testing.T) []listed {
	t.Helper()
	cmd := exec.Command("go", "list", "-e", "-json=ImportPath,Imports", moduleImportPath+"/clock/...")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list %s/clock/...: %v\n%s", moduleImportPath, err, stderr.String())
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

// TestClockImportsOnlyStdlibAndCore checks that the root package imports only the standard library and core.
func TestClockImportsOnlyStdlibAndCore(t *testing.T) {
	pkgs := goList(t)
	if len(pkgs) == 0 {
		t.Fatal("the listing is empty")
	}
	if !slices.ContainsFunc(pkgs, func(p listed) bool { return p.ImportPath == clockPath }) {
		t.Fatalf("the listing does not hold %s, so the rule has nothing to read", clockPath)
	}
	for _, v := range clockImportViolations(pkgs) {
		t.Error(v)
	}
}

// TestTheClockImportRuleFailsOnAForbiddenImport checks that the rule reports a forbidden import.
func TestTheClockImportRuleFailsOnAForbiddenImport(t *testing.T) {
	forbidden := moduleImportPath + "/log"
	pkgs := []listed{
		{ImportPath: clockPath, Imports: []string{"time", corePath, forbidden}},
	}
	got := clockImportViolations(pkgs)
	want := []string{fmt.Sprintf("%s imports %s, which is outside the standard library and pkg/core", clockPath, forbidden)}
	if !slices.Equal(got, want) {
		t.Fatalf("violations = %v, want %v", got, want)
	}
}

func clockImportViolations(pkgs []listed) []string {
	var out []string
	for _, p := range pkgs {
		if p.ImportPath != clockPath {
			continue
		}
		for _, imp := range p.Imports {
			if imp == corePath || isStdlib(imp) {
				continue
			}
			out = append(out, fmt.Sprintf(
				"%s imports %s, which is outside the standard library and pkg/core", p.ImportPath, imp))
		}
	}
	slices.Sort(out)
	return out
}

func isStdlib(path string) bool {
	first, _, _ := strings.Cut(path, "/")
	return !strings.Contains(first, ".")
}
