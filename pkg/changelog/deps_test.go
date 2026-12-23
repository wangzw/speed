package changelog_test

import (
	"errors"
	"os/exec"
	"strings"
	"testing"

	"github.com/vislake/speed/pkg/changelog"
)

// TestTheInterfacePackageCostsGORMAlone checks the boundary this package's
// documentation draws: it lists the package's dependencies, confirms GORM is
// among them as a positive control, and fails for any dependency beyond this
// package, GORM's transitive closure, and the standard library.
func TestTheInterfacePackageCostsGORMAlone(t *testing.T) {
	face := dependenciesOf(t, ".")
	// The positive control. This package names *gorm.DB, so a listing without
	// GORM came from a load that did not happen, and the assertion below would
	// pass on an empty list.
	if !face["gorm.io/gorm"] {
		t.Fatalf("the interface package's dependency list does not hold GORM: what is checked below is " +
			"not this package's dependency face")
	}
	budget := dependenciesOf(t, "gorm.io/gorm")
	for pkg := range face {
		if pkg == "github.com/vislake/speed/pkg/changelog" || budget[pkg] || stdlibPackage(pkg) {
			continue
		}
		t.Errorf("the interface package depends on %s, beyond GORM and the standard library. Every "+
			"module that writes or reads a stream imports this package; a driver belongs to the "+
			"implementation a host registers", pkg)
	}
}

// TestTheFourSentinelsAreDistinct checks that a caller can tell the four
// refusals apart under errors.Is, and that each message carries the package
// prefix.
func TestTheFourSentinelsAreDistinct(t *testing.T) {
	sentinels := map[string]error{
		"ErrNoTransaction": changelog.ErrNoTransaction,
		"ErrOtherDatabase": changelog.ErrOtherDatabase,
		"ErrUnknownStream": changelog.ErrUnknownStream,
		"ErrBeforeFloor":   changelog.ErrBeforeFloor,
	}
	for aName, a := range sentinels {
		if a == nil {
			t.Errorf("sentinel %s is nil", aName)
			continue
		}
		if !strings.HasPrefix(a.Error(), "changelog: ") {
			t.Errorf("%s reads %q, which does not carry the package prefix", aName, a.Error())
		}
		for bName, b := range sentinels {
			if aName == bName {
				continue
			}
			if errors.Is(a, b) {
				t.Errorf("%s matches %s under errors.Is, and the two have to be told apart", aName, bName)
			}
		}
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

// stdlibPackage reports whether a package path names a package of the standard
// library, whose first path element never carries a dot.
func stdlibPackage(pkg string) bool {
	first, _, _ := strings.Cut(pkg, "/")
	return !strings.Contains(first, ".")
}
