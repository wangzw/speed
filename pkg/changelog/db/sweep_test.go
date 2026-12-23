package db

import (
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/changelog"
	"github.com/vislake/speed/pkg/core"
)

func updateAt(t *testing.T, a *liveAssembly, stream string, positions []int64, atMS int64) {
	t.Helper()
	for _, pos := range positions {
		if err := a.database.DB().WithContext(t.Context()).
			Exec(`UPDATE `+entriesTable+` SET at_ms = ? WHERE stream = ? AND pos = ?`, atMS, stream, pos).Error; err != nil {
			t.Fatalf("stamping position %d of stream %q: %v", pos, stream, err)
		}
	}
}

func countEntries(t *testing.T, a *liveAssembly, stream string) int64 {
	t.Helper()
	var n int64
	if err := a.database.DB().WithContext(t.Context()).
		Raw(`SELECT count(*) FROM `+entriesTable+` WHERE stream = ?`, stream).Row().Scan(&n); err != nil {
		t.Fatalf("counting entries of stream %q: %v", stream, err)
	}
	return n
}

// TestSweepDeletesOnlyAPrefix checks the sweep keeps entries at or after the first young entry.
func TestSweepDeletesOnlyAPrefix(t *testing.T) {
	a := startAssembly(t, sqliteSpec(changelog.Stream{Name: "s", Retention: time.Hour}))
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
		t.Errorf("after the sweep %d entries remain, want 2 (positions 2 and 3)", left)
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
		t.Errorf("Read(after=1) after the sweep returned entries %v Next %d More %v Floor %d, want "+
			"[2 3] 3 false 2", positionsOf(page.Entries), page.Next, page.More, page.Floor)
	}
}

// TestRetentionZeroKeepsEveryEntry checks a retention of zero removes nothing.
func TestRetentionZeroKeepsEveryEntry(t *testing.T) {
	a := startAssembly(t, sqliteSpec(changelog.Stream{Name: "keep", Retention: 0}))
	rec := changelog.Record{Kind: "k"}
	appendOne(t, a.database, a.log, "keep", rec)
	appendOne(t, a.database, a.log, "keep", rec)
	updateAt(t, a, "keep", []int64{1, 2}, time.Now().Add(-24*time.Hour).UnixMilli())

	a.log.(*store).sweepOnce(context.Background())

	if left := countEntries(t, a, "keep"); left != 2 {
		t.Errorf("a stream with retention 0 lost entries: %d remain, want 2", left)
	}
	page := readPage(t, a.database, a.log, "keep", 0, 10)
	if len(page.Entries) != 2 || page.Floor != 1 {
		t.Errorf("Read after sweeping a retention-0 stream returned %v with Floor %d, want 2 entries and 1",
			positionsOf(page.Entries), page.Floor)
	}
}

// TestSweepDeletesMoreThanOneBatch checks the sweep repeats its bounded delete until fewer rows go.
func TestSweepDeletesMoreThanOneBatch(t *testing.T) {
	a := startAssembly(t, sqliteSpec(changelog.Stream{Name: "many", Retention: time.Hour}))
	old := time.Now().Add(-2 * time.Hour).UnixMilli()
	err := a.database.DB().WithContext(t.Context()).Transaction(func(tx *gorm.DB) error {
		for i := 1; i <= 1005; i++ {
			if err := tx.Exec(`INSERT INTO `+entriesTable+` (stream, pos, kind, entry_key, tenant, data, at_ms) `+
				`VALUES (?, ?, ?, ?, ?, ?, ?)`, "many", i, "k", "key", "", "{}", old).Error; err != nil {
				return err
			}
		}
		return tx.Exec(`INSERT INTO `+streamsTable+` (stream, last) VALUES (?, ?)`, "many", 1005).Error
	})
	if err != nil {
		t.Fatalf("seeding 1005 entries: %v", err)
	}

	a.log.(*store).sweepOnce(context.Background())

	if left := countEntries(t, a, "many"); left != 0 {
		t.Errorf("after the sweep %d entries remain out of 1005, want 0", left)
	}
	page, err := a.log.Read(a.database.DB(), "many", 0, 1000)
	if !errors.Is(err, changelog.ErrBeforeFloor) {
		t.Fatalf("Read(after=0) after deleting everything gave %v, want ErrBeforeFloor", err)
	}
	if page.Floor != 1006 || page.Next != 0 || page.More || len(page.Entries) != 0 {
		t.Errorf("the ErrBeforeFloor answer is %+v, want only Floor 1006 set", page)
	}
	page = readPage(t, a.database, a.log, "many", 1005, 10)
	if page.Floor != 1006 || page.Next != 1005 || page.More || len(page.Entries) != 0 {
		t.Errorf("Read(after=1005) returned %+v, want empty Next 1005 Floor 1006", page)
	}
}

// TestSweepRunsAtTheStartStage checks an assembly sweeps existing old entries when it starts.
func TestSweepRunsAtTheStartStage(t *testing.T) {
	dsn := filepath.Join(t.TempDir(), "changelog.db")
	spec := sqliteSpec(changelog.Stream{Name: "s", Retention: time.Hour})
	spec.dsn = dsn
	spec.changelog = map[string]any{"retire-every": "1h", "poll-interval": "1h"}
	first := startAssembly(t, spec)
	rec := changelog.Record{Kind: "k"}
	appendOne(t, first.database, first.log, "s", rec)
	appendOne(t, first.database, first.log, "s", rec)
	updateAt(t, first, "s", []int64{1, 2}, time.Now().Add(-2*time.Hour).UnixMilli())

	second := startAssembly(t, spec)

	if left := countEntries(t, second, "s"); left != 0 {
		t.Errorf("the second assembly's start sweep left %d old entries, want 0", left)
	}
	page, err := second.log.Read(second.database.DB(), "s", 0, 10)
	if !errors.Is(err, changelog.ErrBeforeFloor) {
		t.Fatalf("Read(after=0) after the start sweep gave %v, want ErrBeforeFloor", err)
	}
	if page.Floor != 3 {
		t.Errorf("Floor after the start sweep is %d, want 3", page.Floor)
	}
}

// TestSweepRepeatsWithoutAnExplicitCall checks retire-every schedules further sweeps.
func TestSweepRepeatsWithoutAnExplicitCall(t *testing.T) {
	spec := sqliteSpec(changelog.Stream{Name: "s", Retention: time.Hour})
	spec.changelog = map[string]any{"retire-every": "20ms", "poll-interval": "1h"}
	a := startAssembly(t, spec)
	rec := changelog.Record{Kind: "k"}
	appendOne(t, a.database, a.log, "s", rec)
	appendOne(t, a.database, a.log, "s", rec)
	updateAt(t, a, "s", []int64{1, 2}, time.Now().Add(-2*time.Hour).UnixMilli())

	eventually(t, "the retention sweep to delete the old entries", func() bool {
		return countEntries(t, a, "s") == 0
	})
}

// TestFailedSweepLogsWarnAndRetries checks a failing sweep logs Warn and retries at the next interval.
func TestFailedSweepLogsWarnAndRetries(t *testing.T) {
	capture := newTestLogger()
	spec := assemblySpec{
		extras: []core.Module{
			capture.module(),
			streamModule("test.streams", changelog.Stream{Name: "s", Retention: time.Hour}),
		},
		changelog: map[string]any{"retire-every": "20ms", "poll-interval": "1h"},
	}
	a := startAssembly(t, spec)
	if err := a.database.DB().WithContext(t.Context()).
		Exec(`DROP TABLE ` + entriesTable).Error; err != nil {
		t.Fatalf("dropping the entries table to force sweep failures: %v", err)
	}
	eventually(t, "the failed sweeps to log warnings at least twice", func() bool {
		n := 0
		for _, message := range capture.handler.atLeast(slog.LevelWarn) {
			if containsAll(message, "changelog.db", "retention") {
				n++
			}
		}
		return n >= 2
	})
}

// TestOneStreamsSweepFailureDoesNotSkipTheOthers makes the first stream's delete fail and checks
// the second stream is still swept while the error is returned.
func TestOneStreamsSweepFailureDoesNotSkipTheOthers(t *testing.T) {
	a := startAssembly(t, sqliteSpec(
		changelog.Stream{Name: "bad", Retention: time.Hour},
		changelog.Stream{Name: "good", Retention: time.Hour},
	))
	rec := changelog.Record{Kind: "k"}
	old := time.Now().Add(-2 * time.Hour).UnixMilli()
	for _, stream := range []string{"bad", "good"} {
		appendOne(t, a.database, a.log, stream, rec)
		updateAt(t, a, stream, []int64{1}, old)
	}
	trigger := `CREATE TRIGGER reject_bad_delete BEFORE DELETE ON ` + entriesTable + `
		WHEN OLD.stream = 'bad'
		BEGIN SELECT RAISE(ABORT, 'bad delete fails'); END`
	if err := a.database.DB().WithContext(t.Context()).Exec(trigger).Error; err != nil {
		t.Fatalf("creating the trigger that refuses the bad stream's delete: %v", err)
	}

	err := a.log.(*store).sweepOnce(context.Background())
	if err == nil {
		t.Error("the sweep returned nil, want the failing stream's error")
	}
	if left := countEntries(t, a, "bad"); left != 1 {
		t.Errorf("the failing stream has %d entries left, want its one entry kept", left)
	}
	if left := countEntries(t, a, "good"); left != 0 {
		t.Errorf("the good stream has %d entries left after the bad stream failed, want 0", left)
	}
}

// TestSweepDoesNotLowerLatest checks deleting every entry keeps Latest at the stream's counter.
func TestSweepDoesNotLowerLatest(t *testing.T) {
	a := startAssembly(t, sqliteSpec(changelog.Stream{Name: "s", Retention: time.Hour}))
	rec := changelog.Record{Kind: "k"}
	for i := 0; i < 3; i++ {
		appendOne(t, a.database, a.log, "s", rec)
	}
	updateAt(t, a, "s", []int64{1, 2, 3}, time.Now().Add(-2*time.Hour).UnixMilli())

	a.log.(*store).sweepOnce(context.Background())

	if left := countEntries(t, a, "s"); left != 0 {
		t.Fatalf("after the sweep %d entries remain, want 0", left)
	}
	latest, err := a.log.Latest(a.database.DB(), "s")
	if err != nil || latest != 3 {
		t.Errorf("Latest after the sweep is %d, %v, want 3, nil", latest, err)
	}
	page := readPage(t, a.database, a.log, "s", 3, 10)
	if page.Floor != 4 || page.Next != 3 || page.More || len(page.Entries) != 0 {
		t.Errorf("Read(after=3) after the sweep returned %+v, want empty Next 3 Floor 4", page)
	}
}

// TestRetentionIsRoundedUpToMilliseconds checks sub-millisecond retention rounds up so no entry
// younger than its retention is deleted.
func TestRetentionIsRoundedUpToMilliseconds(t *testing.T) {
	cases := []struct {
		retention time.Duration
		want      int64
	}{
		{time.Nanosecond, 1},
		{999 * time.Microsecond, 1},
		{time.Millisecond, 1},
		{time.Millisecond + time.Nanosecond, 2},
		{1500 * time.Microsecond, 2},
		{time.Second, 1000},
	}
	for _, tc := range cases {
		if got := retentionMillis(tc.retention); got != tc.want {
			t.Errorf("retentionMillis(%v) = %d, want %d", tc.retention, got, tc.want)
		}
	}
}
