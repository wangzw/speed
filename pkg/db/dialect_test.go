package db_test

import (
	"testing"

	"github.com/vislake/speed/pkg/db"
)

// TestMaxBindVariablesOfAnUnknownDialectIsZero checks that a dialect value
// other than the two engines this module delivers reports no bind-variable
// limit.
func TestMaxBindVariablesOfAnUnknownDialectIsZero(t *testing.T) {
	if got := db.Dialect("unknown").MaxBindVariables(); got != 0 {
		t.Errorf("an unknown dialect reports a bind-variable limit of %d, want 0", got)
	}
}
