package sqlitetest_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

const (
	moduleImportPath = "github.com/vislake/speed/pkg"
	sqliteTestPath   = moduleImportPath + "/db/sqlite/sqlitetest"
	sqlitePath       = moduleImportPath + "/db/sqlite"
	postgresPath     = moduleImportPath + "/db/postgres"
	dbtestPath       = moduleImportPath + "/internal/dbtest"
	pgDriverPath     = "gorm.io/driver/postgres"
	pgxPath          = "github.com/jackc/pgx"
)

// TestSQLiteFixtureImportsNoPostgres checks that the SQLite fixture's dependency list carries
// neither the PostgreSQL implementation nor a package of the PostgreSQL driver nor
// pkg/internal/dbtest.
func TestSQLiteFixtureImportsNoPostgres(t *testing.T) {
	deps := dependenciesOf(t, ".")
	if !deps[sqlitePath] {
		t.Fatalf("the dependency list does not hold %s, so what is checked below is not this "+
			"package's dependency face", sqlitePath)
	}
	for _, pkg := range forbiddenDependencies(deps) {
		t.Errorf("sqlitetest depends on %s: a host's test closure gains the SQLite driver alone, "+
			"so the fixture must not pull in the PostgreSQL driver, pkg/db/postgres or pkg/internal/dbtest", pkg)
	}
}

// TestFixtureDepsRuleFailsOnForbiddenDependencies checks that the dependency rule reports
// the PostgreSQL implementation, pkg/internal/dbtest and the PostgreSQL driver packages.
func TestFixtureDepsRuleFailsOnForbiddenDependencies(t *testing.T) {
	got := forbiddenDependencies(map[string]bool{
		sqlitePath:             true,
		"gorm.io/gorm":         true,
		postgresPath:           true,
		dbtestPath:             true,
		pgDriverPath:           true,
		pgxPath:                true,
		pgxPath + "/v5":        true,
		pgxPath + "/v5/pgconn": true,
	})
	want := []string{
		pgxPath,
		pgxPath + "/v5",
		pgxPath + "/v5/pgconn",
		postgresPath,
		dbtestPath,
		pgDriverPath,
	}
	if !slices.Equal(got, want) {
		t.Fatalf("forbidden dependencies = %v, want %v", got, want)
	}
	if allowed := forbiddenDependencies(map[string]bool{
		sqlitePath:     true,
		"gorm.io/gorm": true,
	}); len(allowed) != 0 {
		t.Errorf("the rule reports %v for dependencies it allows", allowed)
	}
}

// TestNoProductionCodeImportsSQLiteTest checks that no package of the pkg module imports the
// SQLite fixture in a non-test file.
func TestNoProductionCodeImportsSQLiteTest(t *testing.T) {
	pkgs := goList(t)
	if !slices.ContainsFunc(pkgs, func(p listed) bool { return p.ImportPath == sqliteTestPath }) {
		t.Fatalf("the listing does not hold %s, so the fixture rule has nothing to read", sqliteTestPath)
	}
	for _, v := range sqliteTestImportViolations(pkgs) {
		t.Error(v)
	}
}

// TestTheSQLiteTestImportRuleFailsOnAForbiddenImport checks that a non-test import of the SQLite
// fixture outside its own package is reported as a violation.
func TestTheSQLiteTestImportRuleFailsOnAForbiddenImport(t *testing.T) {
	pkgs := []listed{
		{ImportPath: sqliteTestPath, Imports: []string{"strings"}},
		{ImportPath: moduleImportPath + "/db", Imports: []string{"strings"}},
		{ImportPath: moduleImportPath + "/settings", Imports: []string{sqliteTestPath}},
	}
	got := sqliteTestImportViolations(pkgs)
	want := []string{moduleImportPath + "/settings imports " + sqliteTestPath + " outside a test file"}
	if !slices.Equal(got, want) {
		t.Fatalf("violations = %v, want %v", got, want)
	}
}

func dependenciesOf(t *testing.T, target string) map[string]bool {
	t.Helper()
	out, err := exec.Command("go", "list", "-deps", target).CombinedOutput()
	if err != nil {
		t.Fatalf("go list -deps %s failed: %v\n%s", target, err, out)
	}
	reached := make(map[string]bool)
	for line := range strings.SplitSeq(strings.TrimSpace(string(out)), "\n") {
		if pkg := strings.TrimSpace(line); pkg != "" {
			reached[pkg] = true
		}
	}
	if len(reached) == 0 {
		t.Fatalf("go list -deps %s listed nothing, so there is no dependency face to check", target)
	}
	return reached
}

func forbiddenDependencies(deps map[string]bool) []string {
	var out []string
	for pkg := range deps {
		switch {
		case pkg == postgresPath, pkg == dbtestPath, pkg == pgDriverPath,
			pkg == pgxPath, strings.HasPrefix(pkg, pgxPath+"/"):
			out = append(out, pkg)
		}
	}
	slices.Sort(out)
	return out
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

func sqliteTestImportViolations(pkgs []listed) []string {
	var out []string
	for _, p := range pkgs {
		if p.ImportPath == sqliteTestPath {
			continue
		}
		if slices.Contains(p.Imports, sqliteTestPath) {
			out = append(out, p.ImportPath+" imports "+sqliteTestPath+" outside a test file")
		}
	}
	slices.Sort(out)
	return out
}
