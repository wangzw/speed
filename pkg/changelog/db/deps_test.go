package db_test

import (
	"os/exec"
	"strings"
	"testing"
)

// TestTheImplementationImportsNoDatabaseDriver checks the boundary this
// package's documentation draws: it lists the package's dependencies and fails
// for any database driver or implementation subpackage among them. The
// PostgreSQL implementation is a positive control whose dependency list does
// hold pgx, so a load that listed nothing cannot pass the check above.
func TestTheImplementationImportsNoDatabaseDriver(t *testing.T) {
	face := dependenciesOf(t, ".")
	if !face["gorm.io/gorm"] {
		t.Fatalf("the package's dependency list does not hold gorm.io/gorm: what is checked below is not " +
			"this package's dependency face")
	}
	drivers := []string{
		"github.com/jackc/pgx",
		"gorm.io/driver/postgres",
		"gorm.io/driver/sqlite",
		"modernc.org/sqlite",
	}
	postgresFace := dependenciesOf(t, "github.com/vislake/speed/pkg/db/postgres")
	if !hasPrefix(postgresFace, "github.com/jackc/pgx") {
		t.Fatalf("the PostgreSQL implementation's dependency list does not hold pgx: the driver check " +
			"below cannot tell a driver from an ordinary package")
	}
	for pkg := range face {
		for _, driver := range drivers {
			if pkg == driver || strings.HasPrefix(pkg, driver+"/") {
				t.Errorf("pkg/changelog/db depends on the database driver %s. PostgreSQL notifications are "+
					"received through db.Listen, which the database implementation subpackage serves with "+
					"the driver it binds; a SQLite-only host must link no pgx", pkg)
			}
		}
		for _, impl := range []string{"github.com/vislake/speed/pkg/db/postgres", "github.com/vislake/speed/pkg/db/sqlite"} {
			if pkg == impl {
				t.Errorf("pkg/changelog/db depends on the database implementation %s; it reaches the delivered "+
					"database only through the capability in pkg/db", pkg)
			}
		}
	}
}

func hasPrefix(set map[string]bool, prefix string) bool {
	for pkg := range set {
		if pkg == prefix || strings.HasPrefix(pkg, prefix+"/") {
			return true
		}
	}
	return false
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
