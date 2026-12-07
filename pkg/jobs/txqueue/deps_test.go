package txqueue_test

import (
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"testing"

	"github.com/vislake/speed/pkg/jobs/txqueue"
)

// TestTheInterfacePackageCostsTheJobPackageAndGORMAlone checks the package
// depends on the jobs root package, GORM and the standard library alone.
func TestTheInterfacePackageCostsTheJobPackageAndGORMAlone(t *testing.T) {
	face := dependenciesOf(t, ".")
	// The positive control. This package names *gorm.DB, so a listing without
	// GORM came from a load that did not happen, and the assertion below would
	// pass on an empty list.
	if !face["gorm.io/gorm"] {
		t.Fatalf("the interface package's dependency list does not hold GORM: what is checked below is " +
			"not this package's dependency face")
	}
	budget := map[string]bool{}
	for _, target := range []string{"github.com/vislake/speed/pkg/jobs", "gorm.io/gorm"} {
		for pkg := range dependenciesOf(t, target) {
			budget[pkg] = true
		}
	}
	for pkg := range face {
		if pkg == "github.com/vislake/speed/pkg/jobs/txqueue" || budget[pkg] || stdlibPackage(pkg) {
			continue
		}
		t.Errorf("the interface package depends on %s, beyond the jobs package and GORM. Storage and the "+
			"tenant roster belong to the module that delivers the capability; a caller that enqueues in "+
			"its transaction has both already", pkg)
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

// TestSentinelsCarryTheirText checks each sentinel's message is the one the
// contract states.
func TestSentinelsCarryTheirText(t *testing.T) {
	cases := []struct {
		name   string
		err    error
		expect string
	}{
		{"ErrNoTransaction", txqueue.ErrNoTransaction, "txqueue: the session is not in a transaction"},
		{"ErrOtherDatabase", txqueue.ErrOtherDatabase, "txqueue: the transaction is not on the delivered database"},
	}
	for _, c := range cases {
		if got := c.err.Error(); got != c.expect {
			t.Errorf("%s text is %q, want %q", c.name, got, c.expect)
		}
	}
}

// TestErrorsIsIdentifiesTheSentinels checks a wrapped sentinel is recognised by
// its own identity and not the other's.
func TestErrorsIsIdentifiesTheSentinels(t *testing.T) {
	noTx := fmt.Errorf("enqueue: %w", txqueue.ErrNoTransaction)
	if !errors.Is(noTx, txqueue.ErrNoTransaction) {
		t.Error("a wrapped ErrNoTransaction is not recognised by errors.Is")
	}
	if errors.Is(noTx, txqueue.ErrOtherDatabase) {
		t.Error("a wrapped ErrNoTransaction matches ErrOtherDatabase")
	}
	otherDB := fmt.Errorf("enqueue: %w", txqueue.ErrOtherDatabase)
	if !errors.Is(otherDB, txqueue.ErrOtherDatabase) {
		t.Error("a wrapped ErrOtherDatabase is not recognised by errors.Is")
	}
	if errors.Is(otherDB, txqueue.ErrNoTransaction) {
		t.Error("a wrapped ErrOtherDatabase matches ErrNoTransaction")
	}
}
