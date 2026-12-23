//go:build integration

package db

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/changelog"
	"github.com/vislake/speed/pkg/internal/pgpool/pgtest"
)

// TestSweepDeletesOnlyAPrefixOnPostgres checks the prefix boundary and Floor on PostgreSQL.
func TestSweepDeletesOnlyAPrefixOnPostgres(t *testing.T) {
	dsn := pgtest.Acquire(t)
	spec := postgresSpec(t, dsn, "1h", changelog.Stream{Name: "s", Retention: time.Hour})
	a := startAssembly(t, spec)
	rec := changelog.Record{Kind: "k"}
	for i := 0; i < 3; i++ {
		appendOne(t, a.database, a.log, "s", rec)
	}
	old := time.Now().Add(-2 * time.Hour).UnixMilli()
	young := time.Now().UnixMilli()
	updateAt(t, a, "s", []int64{1}, old)
	updateAt(t, a, "s", []int64{2}, young)
	updateAt(t, a, "s", []int64{3}, old)

	a.log.(*store).sweepOnce(context.Background())

	if left := countEntries(t, a, "s"); left != 2 {
		t.Errorf("after the sweep %d entries remain, want 2", left)
	}
	page, err := a.log.Read(a.database.DB(), "s", 0, 10)
	if !errors.Is(err, changelog.ErrBeforeFloor) {
		t.Fatalf("Read(after=0) after deleting the prefix gave %v, want ErrBeforeFloor", err)
	}
	if page.Floor != 2 || page.Next != 0 || page.More || len(page.Entries) != 0 {
		t.Errorf("the ErrBeforeFloor answer is %+v, want only Floor 2 set", page)
	}
	page = readPage(t, a.database, a.log, "s", 1, 10)
	if len(page.Entries) != 2 || page.Entries[0].Position != 2 || page.Entries[1].Position != 3 ||
		page.Next != 3 || page.More || page.Floor != 2 {
		t.Errorf("Read(after=1) returned entries %v Next %d More %v Floor %d, want [2 3] 3 false 2",
			positionsOf(page.Entries), page.Next, page.More, page.Floor)
	}
}
