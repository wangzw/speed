package tenanttest_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os/exec"
	"slices"
	"testing"
)

const (
	moduleImportPath = "github.com/vislake/speed/pkg"
	tenanttestPath   = moduleImportPath + "/tenant/tenanttest"
)

// TestNoProductionCodeImportsTenanttest checks that no package of the pkg module imports tenanttest
// in a non-test file.
func TestNoProductionCodeImportsTenanttest(t *testing.T) {
	pkgs := goList(t)
	if !slices.ContainsFunc(pkgs, func(p listed) bool { return p.ImportPath == tenanttestPath }) {
		t.Fatalf("the listing does not hold %s, so the rule has nothing to read", tenanttestPath)
	}
	for _, v := range tenanttestImportViolations(pkgs) {
		t.Error(v)
	}
}

// TestTheTenanttestImportRuleFailsOnAForbiddenImport checks that a non-test import of tenanttest
// outside its own package is reported.
func TestTheTenanttestImportRuleFailsOnAForbiddenImport(t *testing.T) {
	pkgs := []listed{
		{ImportPath: tenanttestPath, Imports: []string{moduleImportPath + "/tenant"}},
		{ImportPath: moduleImportPath + "/tenant/catalog", Imports: []string{tenanttestPath}},
		{ImportPath: moduleImportPath + "/log", Imports: []string{"context"}},
	}
	got := tenanttestImportViolations(pkgs)
	want := []string{moduleImportPath + "/tenant/catalog imports " + tenanttestPath + " outside a test file"}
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

func tenanttestImportViolations(pkgs []listed) []string {
	var out []string
	for _, p := range pkgs {
		if p.ImportPath != tenanttestPath && slices.Contains(p.Imports, tenanttestPath) {
			out = append(out, p.ImportPath+" imports "+tenanttestPath+" outside a test file")
		}
	}
	slices.Sort(out)
	return out
}
