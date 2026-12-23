package sqlite_test

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	moderncsqlite "modernc.org/sqlite"

	"github.com/vislake/speed/pkg/db"
)

func bindLimitQuery(placeholders int) string {
	return "SELECT 1 IN (" + strings.TrimSuffix(strings.Repeat("?,", placeholders), ",") + ")"
}

func bindLimitArgs(values int) []any {
	args := make([]any, values)
	for i := range args {
		args[i] = 1
	}
	return args
}

// TestMaxBindVariablesMatchesSQLite checks that the delivered SQLite handle
// runs a statement binding the limit reported for SQLite and refuses one
// binding a single extra value with SQLite's too-many-variables error.
func TestMaxBindVariablesMatchesSQLite(t *testing.T) {
	limit := db.SQLite.MaxBindVariables()
	if limit <= 0 {
		t.Fatalf("SQLite reports a bind-variable limit of %d, want a positive limit", limit)
	}
	handle := deliver(t, filepath.Join(t.TempDir(), "bind-limit.db")).DB().
		Session(&gorm.Session{Logger: logger.Discard})

	var result int
	if err := handle.Raw(bindLimitQuery(limit), bindLimitArgs(limit)...).Scan(&result).Error; err != nil {
		t.Errorf("a statement binding %d values failed: %v", limit, err)
	} else if result != 1 {
		t.Errorf("the statement binding %d values returned %d, want 1", limit, result)
	}

	err := handle.Raw(bindLimitQuery(limit+1), bindLimitArgs(limit+1)...).Scan(&result).Error
	if err == nil {
		t.Fatalf("a statement binding %d values ran, and SQLite's limit is %d", limit+1, limit)
	}
	var refusal *moderncsqlite.Error
	if !errors.As(err, &refusal) {
		t.Errorf("a statement binding %d values gave %v, want SQLite's own error", limit+1, err)
	}
	if !strings.Contains(err.Error(), "too many SQL variables") {
		t.Errorf("a statement binding %d values gave %v, want SQLite's too-many-variables refusal", limit+1, err)
	}
}
