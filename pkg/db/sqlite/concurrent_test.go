package sqlite_test

import (
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/db"
	"github.com/vislake/speed/pkg/db/internal/dbsuite"
)

func scaledLocator(t *testing.T, name string) string {
	t.Helper()
	return fmt.Sprintf("%s?_busy_timeout=%d", filepath.Join(t.TempDir(), name), coretest.Scale(30*time.Second).Milliseconds())
}

// TestConcurrentTransactionsThatReadBeforeTheyWriteAllCommit runs the engine-neutral case on a
// database file, over the pool the delivered handle opens on it and over one Open builds.
func TestConcurrentTransactionsThatReadBeforeTheyWriteAllCommit(t *testing.T) {
	capability := deliver(t, scaledLocator(t, "delivered.db"))
	t.Run("the delivered handle", func(t *testing.T) {
		dbsuite.ReadThenWriteCommits(t, capability.DB())
	})
	t.Run("a handle Open built", func(t *testing.T) {
		opened, err := capability.Open(t.Context(), scaledLocator(t, "opened.db"))
		if err != nil {
			t.Fatalf("opening a second connection: %v", err)
		}
		t.Cleanup(func() { _ = db.Close(opened) })
		dbsuite.ReadThenWriteCommits(t, opened)
	})
}
