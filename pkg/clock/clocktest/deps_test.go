package clocktest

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
	clocktestPath    = moduleImportPath + "/clock/clocktest"
)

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

// TestClocktestImportsOnlyStdlibAndClock checks that clocktest imports only the standard library and pkg/clock.
func TestClocktestImportsOnlyStdlibAndClock(t *testing.T) {
	pkgs := goList(t)
	if len(pkgs) == 0 {
		t.Fatal("the listing is empty")
	}
	if !slices.ContainsFunc(pkgs, func(p listed) bool { return p.ImportPath == clocktestPath }) {
		t.Fatalf("the listing does not hold %s, so the rule has nothing to read", clocktestPath)
	}
	for _, v := range clocktestImportViolations(pkgs) {
		t.Error(v)
	}
}

// TestTheClocktestImportRuleFailsOnAForbiddenImport checks that the rule reports a forbidden import.
func TestTheClocktestImportRuleFailsOnAForbiddenImport(t *testing.T) {
	forbidden := moduleImportPath + "/log"
	pkgs := []listed{
		{ImportPath: clocktestPath, Imports: []string{"time", clockPath, forbidden}},
	}
	got := clocktestImportViolations(pkgs)
	want := []string{fmt.Sprintf("%s imports %s, which is outside the standard library and pkg/clock", clocktestPath, forbidden)}
	if !slices.Equal(got, want) {
		t.Fatalf("violations = %v, want %v", got, want)
	}
}

func clocktestImportViolations(pkgs []listed) []string {
	var out []string
	for _, p := range pkgs {
		if p.ImportPath != clocktestPath {
			continue
		}
		for _, imp := range p.Imports {
			if imp == clockPath || isStdlib(imp) {
				continue
			}
			out = append(out, fmt.Sprintf(
				"%s imports %s, which is outside the standard library and pkg/clock", p.ImportPath, imp))
		}
	}
	slices.Sort(out)
	return out
}

// TestNoProductionCodeImportsClocktest checks that no non-test package of pkg other than clocktest imports clocktest.
func TestNoProductionCodeImportsClocktest(t *testing.T) {
	pkgs := goList(t)
	if len(pkgs) == 0 {
		t.Fatal("the listing is empty")
	}
	for _, want := range []string{clocktestPath, clockPath} {
		if !slices.ContainsFunc(pkgs, func(p listed) bool { return p.ImportPath == want }) {
			t.Fatalf("the listing does not hold %s, so the rule has nothing to judge", want)
		}
	}
	for _, v := range productionClocktestViolations(pkgs) {
		t.Error(v)
	}
}

// TestTheClocktestProductionRuleFailsOnAForbiddenImport checks that a non-test import of clocktest is reported.
func TestTheClocktestProductionRuleFailsOnAForbiddenImport(t *testing.T) {
	pkgs := []listed{
		{ImportPath: clocktestPath, Imports: []string{clockPath}},
		{ImportPath: clockPath, Imports: []string{clocktestPath}},
		{ImportPath: moduleImportPath + "/log", Imports: []string{"strings"}},
	}
	got := productionClocktestViolations(pkgs)
	want := []string{clockPath + " imports clocktest outside a test file"}
	if !slices.Equal(got, want) {
		t.Fatalf("violations = %v, want %v", got, want)
	}
}

func productionClocktestViolations(pkgs []listed) []string {
	var out []string
	for _, p := range pkgs {
		if p.ImportPath == clocktestPath {
			continue
		}
		if slices.Contains(p.Imports, clocktestPath) {
			out = append(out, p.ImportPath+" imports clocktest outside a test file")
		}
	}
	slices.Sort(out)
	return out
}

func isStdlib(path string) bool {
	first, _, _ := strings.Cut(path, "/")
	return !strings.Contains(first, ".")
}
