//go:build integration

package db

import (
	"context"
	"testing"

	"github.com/vislake/speed/pkg/changelog"
	"github.com/vislake/speed/pkg/internal/pgpool/pgtest"
)

// TestStartAfterWaitsForAnUncommittedAppendOnPostgres checks that a start waits for an
// appender's transaction holding position 1 and decides on the counter after the wait, refusing
// once the append commits.
func TestStartAfterWaitsForAnUncommittedAppendOnPostgres(t *testing.T) {
	dsn := pgtest.Acquire(t)
	a := startAssembly(t, postgresSpec(t, dsn, "1h", changelog.Stream{Name: "s"}))
	rec := changelog.Record{Kind: "k"}

	tx1 := a.database.DB().WithContext(context.Background()).Begin()
	if tx1.Error != nil {
		t.Fatalf("beginning the appender's transaction: %v", tx1.Error)
	}
	defer func() { _ = tx1.Rollback().Error }()
	pos, err := a.log.Append(tx1, "s", rec)
	if err != nil || pos != 1 {
		t.Fatalf("the appender's Append returned %d, %v, want 1, nil", pos, err)
	}

	result := make(chan txOutcome, 1)
	go func() {
		tx2 := a.database.DB().WithContext(context.Background()).Begin()
		if tx2.Error != nil {
			result <- txOutcome{err: tx2.Error}
			return
		}
		startErr := a.starter.StartAfter(tx2, "s", 10)
		if commitErr := tx2.Commit().Error; commitErr != nil {
			result <- txOutcome{err: commitErr}
			return
		}
		result <- txOutcome{err: startErr}
	}()

	waitForLockWaiters(t, a.database)
	select {
	case outcome := <-result:
		t.Fatalf("StartAfter(10) returned %v while the appender's transaction was still open", outcome.err)
	default:
	}
	if err := tx1.Commit().Error; err != nil {
		t.Fatalf("committing the appender's transaction: %v", err)
	}
	outcome := awaitOutcome(t, "StartAfter to return after the append commits", result)
	assertStartErrStarted(t, outcome.err, "s", 1, 10)
	if latest, err := a.log.Latest(a.database.DB(), "s"); err != nil || latest != 1 {
		t.Errorf("Latest after the refused start is %d, %v, want 1, nil", latest, err)
	}
}

// TestAppendWaitsForAnOpenStartOnPostgres checks that an append waits for an open start
// transaction, and takes position 11 after commit or position 1 after rollback.
func TestAppendWaitsForAnOpenStartOnPostgres(t *testing.T) {
	t.Run("committed start", func(t *testing.T) {
		dsn := pgtest.Acquire(t)
		a := startAssembly(t, postgresSpec(t, dsn, "1h", changelog.Stream{Name: "s"}))
		tx1 := a.database.DB().WithContext(context.Background()).Begin()
		if tx1.Error != nil {
			t.Fatalf("beginning the start transaction: %v", tx1.Error)
		}
		defer func() { _ = tx1.Rollback().Error }()
		if err := a.starter.StartAfter(tx1, "s", 10); err != nil {
			t.Fatalf("StartAfter(10) in the open transaction: %v", err)
		}

		result := make(chan txOutcome, 1)
		go func() {
			rec := changelog.Record{Kind: "k"}
			tx2 := a.database.DB().WithContext(context.Background()).Begin()
			if tx2.Error != nil {
				result <- txOutcome{err: tx2.Error}
				return
			}
			pos, appendErr := a.log.Append(tx2, "s", rec)
			if appendErr != nil {
				_ = tx2.Rollback().Error
				result <- txOutcome{err: appendErr}
				return
			}
			if commitErr := tx2.Commit().Error; commitErr != nil {
				result <- txOutcome{err: commitErr}
				return
			}
			result <- txOutcome{pos: pos}
		}()

		waitForLockWaiters(t, a.database)
		select {
		case outcome := <-result:
			t.Fatalf("the Append returned %d, %v while the start transaction was open", outcome.pos,
				outcome.err)
		default:
		}
		if err := tx1.Commit().Error; err != nil {
			t.Fatalf("committing the start transaction: %v", err)
		}
		outcome := awaitOutcome(t, "the Append to return after the start commits", result)
		if outcome.err != nil || outcome.pos != 11 {
			t.Fatalf("the Append after the committed start returned %d, %v, want 11, nil", outcome.pos,
				outcome.err)
		}
		if latest, err := a.log.Latest(a.database.DB(), "s"); err != nil || latest != 11 {
			t.Errorf("Latest after the committed start and append is %d, %v, want 11, nil", latest, err)
		}
		page := readPage(t, a.database, a.log, "s", 10, 10)
		if len(page.Entries) != 1 || page.Entries[0].Position != 11 || page.Next != 11 || page.More ||
			page.Floor != 11 {
			t.Errorf("Read(10) returned entries %v Next %d More %v Floor %d, want [11] 11 false 11",
				positionsOf(page.Entries), page.Next, page.More, page.Floor)
		}
	})

	t.Run("rolled-back start", func(t *testing.T) {
		dsn := pgtest.Acquire(t)
		a := startAssembly(t, postgresSpec(t, dsn, "1h", changelog.Stream{Name: "s"}))
		tx1 := a.database.DB().WithContext(context.Background()).Begin()
		if tx1.Error != nil {
			t.Fatalf("beginning the start transaction: %v", tx1.Error)
		}
		defer func() { _ = tx1.Rollback().Error }()
		if err := a.starter.StartAfter(tx1, "s", 10); err != nil {
			t.Fatalf("StartAfter(10) in the open transaction: %v", err)
		}

		result := make(chan txOutcome, 1)
		go func() {
			rec := changelog.Record{Kind: "k"}
			tx2 := a.database.DB().WithContext(context.Background()).Begin()
			if tx2.Error != nil {
				result <- txOutcome{err: tx2.Error}
				return
			}
			pos, appendErr := a.log.Append(tx2, "s", rec)
			if appendErr != nil {
				_ = tx2.Rollback().Error
				result <- txOutcome{err: appendErr}
				return
			}
			if commitErr := tx2.Commit().Error; commitErr != nil {
				result <- txOutcome{err: commitErr}
				return
			}
			result <- txOutcome{pos: pos}
		}()

		waitForLockWaiters(t, a.database)
		select {
		case outcome := <-result:
			t.Fatalf("the Append returned %d, %v while the start transaction was open", outcome.pos,
				outcome.err)
		default:
		}
		if err := tx1.Rollback().Error; err != nil {
			t.Fatalf("rolling the start transaction back: %v", err)
		}
		outcome := awaitOutcome(t, "the Append to return after the start rolls back", result)
		if outcome.err != nil || outcome.pos != 1 {
			t.Fatalf("the Append after the rolled-back start returned %d, %v, want 1, nil", outcome.pos,
				outcome.err)
		}
		if latest, err := a.log.Latest(a.database.DB(), "s"); err != nil || latest != 1 {
			t.Errorf("Latest after the rolled-back start and append is %d, %v, want 1, nil", latest, err)
		}
		page := readPage(t, a.database, a.log, "s", 0, 10)
		if len(page.Entries) != 1 || page.Entries[0].Position != 1 || page.Next != 1 || page.More ||
			page.Floor != 1 {
			t.Errorf("Read(0) returned entries %v Next %d More %v Floor %d, want [1] 1 false 1",
				positionsOf(page.Entries), page.Next, page.More, page.Floor)
		}
	})
}

// TestStartAfterFreshStreamOnPostgres starts a fresh stream at 5 on PostgreSQL and reads around
// the new floor.
func TestStartAfterFreshStreamOnPostgres(t *testing.T) {
	dsn := pgtest.Acquire(t)
	a := startAssembly(t, postgresSpec(t, dsn, "1h", changelog.Stream{Name: "s"}))
	assertStartAfterFreshStream(t, a, "s")
}

// TestStartAfterRefusalsOnPostgres checks refused starts on PostgreSQL leave the stream unchanged
// and the transaction usable.
func TestStartAfterRefusalsOnPostgres(t *testing.T) {
	t.Run("stream with an entry asked above its Latest", func(t *testing.T) {
		dsn := pgtest.Acquire(t)
		a := startAssembly(t, postgresSpec(t, dsn, "1h", changelog.Stream{Name: "s"}))
		if pos := appendOne(t, a.database, a.log, "s", changelog.Record{Kind: "k"}); pos != 1 {
			t.Fatalf("the first Append got position %d, want 1", pos)
		}
		assertRefusedStartLeavesTxUsable(t, a, "s", 1, 10, 1, 2)
		if latest, err := a.log.Latest(a.database.DB(), "s"); err != nil || latest != 2 {
			t.Errorf("Latest after the refused start and the Append is %d, %v, want 2, nil", latest, err)
		}
	})
	t.Run("stream started at 5 asked for 3", func(t *testing.T) {
		dsn := pgtest.Acquire(t)
		a := startAssembly(t, postgresSpec(t, dsn, "1h", changelog.Stream{Name: "s"}))
		if err := startAfterInTx(t, a, "s", 5); err != nil {
			t.Fatalf("starting the stream at 5: %v", err)
		}
		assertRefusedStartLeavesTxUsable(t, a, "s", 5, 3, 6, 6)
		if latest, err := a.log.Latest(a.database.DB(), "s"); err != nil || latest != 6 {
			t.Errorf("Latest after the refused start and the Append is %d, %v, want 6, nil", latest, err)
		}
	})
}

// TestStartAfterSessionsAndArgumentsOnPostgres checks session and argument refusals on PostgreSQL.
func TestStartAfterSessionsAndArgumentsOnPostgres(t *testing.T) {
	dsn := pgtest.Acquire(t)
	spec := postgresSpec(t, dsn, "1h", changelog.Stream{Name: "s"})
	a := startAssembly(t, spec)
	b := startAssembly(t, spec)
	assertStartAfterSessionsAndArguments(t, a, b, "s")
}
