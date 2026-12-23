//go:build integration

package db

import (
	"context"
	"sync"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/changelog"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/internal/pgpool/pgtest"
)

func postgresSpec(t *testing.T, dsn, poll string, streams ...changelog.Stream) assemblySpec {
	t.Helper()
	return assemblySpec{
		engine: "postgres",
		dsn:    dsn,
		extras: []core.Module{streamModule("test.streams", streams...)},
		changelog: map[string]any{
			"poll-interval": poll,
			"retire-every":  "1h",
		},
	}
}

type txOutcome struct {
	pos int64
	err error
}

func awaitOutcome(t *testing.T, what string, ch <-chan txOutcome) txOutcome {
	t.Helper()
	select {
	case outcome := <-ch:
		return outcome
	case <-time.After(coretest.Scale(15 * time.Second)):
		t.Fatalf("timed out waiting for %s", what)
		return txOutcome{}
	}
}

func waitForLockWaiters(t *testing.T, database interface {
	DB() *gorm.DB
},
) {
	t.Helper()
	eventually(t, "a backend of this database to wait on a lock", func() bool {
		var n int
		if err := database.DB().Raw(`SELECT count(*) FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock'
			AND pid <> pg_backend_pid()`).Row().Scan(&n); err != nil {
			t.Fatalf("reading pg_stat_activity: %v", err)
		}
		return n > 0
	})
}

// TestAppenderWaitsForTheCountersRowAndReaderSeesNothingInBetween checks commit-order locking on
// PostgreSQL: a second appender waits and a reader sees nothing until the first commits.
func TestAppenderWaitsForTheCountersRowAndReaderSeesNothingInBetween(t *testing.T) {
	dsn := pgtest.Acquire(t)
	a := startAssembly(t, postgresSpec(t, dsn, "1h", changelog.Stream{Name: "s"}))
	rec := changelog.Record{Kind: "k"}

	tx1 := a.database.DB().WithContext(context.Background()).Begin()
	if tx1.Error != nil {
		t.Fatalf("beginning the first transaction: %v", tx1.Error)
	}
	defer func() { _ = tx1.Rollback().Error }()
	pos1, err := a.log.Append(tx1, "s", rec)
	if err != nil || pos1 != 1 {
		t.Fatalf("the first Append returned %d, %v, want 1, nil", pos1, err)
	}

	result := make(chan txOutcome, 1)
	go func() {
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
	page, err := a.log.Read(a.database.DB(), "s", 0, 10)
	if err != nil {
		t.Fatalf("Read while the first transaction is open and the second waits: %v", err)
	}
	if len(page.Entries) != 0 || page.Next != 0 || page.More || page.Floor != 1 {
		t.Errorf("the reader saw entries %v Next %d More %v Floor %d between the two transactions, "+
			"want an empty page with Floor 1", positionsOf(page.Entries), page.Next, page.More, page.Floor)
	}
	if latest, err := a.log.Latest(a.database.DB(), "s"); err != nil || latest != 0 {
		t.Errorf("Latest between the transactions is %d, %v, want 0, nil", latest, err)
	}

	if err := tx1.Commit().Error; err != nil {
		t.Fatalf("committing the first transaction: %v", err)
	}
	outcome := awaitOutcome(t, "the second appender to commit", result)
	if outcome.err != nil || outcome.pos != 2 {
		t.Fatalf("the second Append returned %d, %v, want 2, nil", outcome.pos, outcome.err)
	}
	page = readPage(t, a.database, a.log, "s", 0, 10)
	if len(page.Entries) != 2 || page.Entries[0].Position != 1 || page.Entries[1].Position != 2 ||
		page.Next != 2 || page.More || page.Floor != 1 {
		t.Errorf("Read after both commits returned entries %v Next %d More %v Floor %d, want [1 2] 2 false 1",
			positionsOf(page.Entries), page.Next, page.More, page.Floor)
	}
}

// TestConcurrentAppendersProduceAContiguousReaderSequence checks concurrent appends yield one
// gap-free reader sequence in commit order.
func TestConcurrentAppendersProduceAContiguousReaderSequence(t *testing.T) {
	dsn := pgtest.Acquire(t)
	a := startAssembly(t, postgresSpec(t, dsn, "1h", changelog.Stream{Name: "s"}))
	rec := changelog.Record{Kind: "k"}
	const writers = 24

	start := make(chan struct{})
	errs := make(chan error, writers)
	done := make(chan struct{})
	go func() {
		var wg sync.WaitGroup
		for i := 0; i < writers; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				err := a.database.DB().WithContext(context.Background()).Transaction(
					func(tx *gorm.DB) error {
						_, err := a.log.Append(tx, "s", rec)
						return err
					})
				if err != nil {
					errs <- err
				}
			}()
		}
		wg.Wait()
		close(errs)
		close(done)
	}()
	close(start)

	var after, expected int64
	deadline := time.Now().Add(coretest.Scale(30 * time.Second))
readLoop:
	for {
		page, err := a.log.Read(a.database.DB(), "s", after, 100)
		if err != nil {
			t.Fatalf("Read after %d: %v", after, err)
		}
		if page.Floor != 1 {
			t.Fatalf("Read after %d reported floor %d, want 1", after, page.Floor)
		}
		for _, entry := range page.Entries {
			expected++
			if entry.Position != expected {
				t.Fatalf("the reader observed position %d where %d was due: the sequence has a gap or "+
					"came out of commit order", entry.Position, expected)
			}
		}
		if page.Next != expected {
			t.Fatalf("Read after %d returned Next %d while %d positions were expected to be seen",
				after, page.Next, expected)
		}
		after = page.Next
		if expected == writers {
			break
		}
		select {
		case <-done:
			// Drain once more so an entry committed just before the last read is seen.
			page, err = a.log.Read(a.database.DB(), "s", after, 100)
			if err != nil {
				t.Fatalf("final Read after %d: %v", after, err)
			}
			for _, entry := range page.Entries {
				expected++
				if entry.Position != expected {
					t.Fatalf("the final reader observed position %d where %d was due", entry.Position,
						expected)
				}
			}
			after = page.Next
			if expected == writers {
				break readLoop
			}
			if time.Now().After(deadline) {
				t.Fatalf("the reader observed %d of %d positions after the appenders finished", expected,
					writers)
			}
			time.Sleep(coretest.Scale(2 * time.Millisecond))
		default:
			if time.Now().After(deadline) {
				t.Fatalf("the reader observed %d of %d positions before the deadline", expected, writers)
			}
			time.Sleep(coretest.Scale(2 * time.Millisecond))
		}
	}
	select {
	case <-done:
	case <-time.After(coretest.Scale(10 * time.Second)):
		t.Fatal("the appenders did not finish")
	}
	for err := range errs {
		t.Errorf("a concurrent append failed: %v", err)
	}
}

// TestClaimWaitsForTheConsumersRow checks a Claim on a just-created consumer row blocks a second
// transaction until the first ends.
func TestClaimWaitsForTheConsumersRow(t *testing.T) {
	dsn := pgtest.Acquire(t)
	a := startAssembly(t, postgresSpec(t, dsn, "1h", changelog.Stream{Name: "s"}))

	tx1 := a.database.DB().WithContext(context.Background()).Begin()
	if tx1.Error != nil {
		t.Fatalf("beginning the first transaction: %v", tx1.Error)
	}
	defer func() { _ = tx1.Rollback().Error }()
	pos, err := a.positions.Claim(tx1, "reader.one", "s")
	if err != nil || pos != 0 {
		t.Fatalf("the first Claim returned %d, %v, want 0, nil", pos, err)
	}
	if err := a.positions.Commit(tx1, "reader.one", "s", 7); err != nil {
		t.Fatalf("committing the consumer's position to 7: %v", err)
	}

	result := make(chan txOutcome, 1)
	go func() {
		tx2 := a.database.DB().WithContext(context.Background()).Begin()
		if tx2.Error != nil {
			result <- txOutcome{err: tx2.Error}
			return
		}
		claimed, err := a.positions.Claim(tx2, "reader.one", "s")
		if err != nil {
			_ = tx2.Rollback().Error
			result <- txOutcome{err: err}
			return
		}
		if err := tx2.Rollback().Error; err != nil {
			result <- txOutcome{err: err}
			return
		}
		result <- txOutcome{pos: claimed}
	}()

	waitForLockWaiters(t, a.database)
	if err := tx1.Commit().Error; err != nil {
		t.Fatalf("committing the first transaction: %v", err)
	}
	outcome := awaitOutcome(t, "the second Claim to return", result)
	if outcome.err != nil || outcome.pos != 7 {
		t.Fatalf("the second Claim returned %d, %v, want 7, nil", outcome.pos, outcome.err)
	}
	if got := claimInTx(t, a, "reader.one", "s"); got != 7 {
		t.Errorf("Claim after the second transaction returned %d, want 7", got)
	}
}

// TestClaimOnAnExistingPositionRowWaitsForItsLocker checks FOR UPDATE on a consumer row that
// already exists, so removing the row lock lets the second Claim return before the first ends.
func TestClaimOnAnExistingPositionRowWaitsForItsLocker(t *testing.T) {
	dsn := pgtest.Acquire(t)
	a := startAssembly(t, postgresSpec(t, dsn, "1h", changelog.Stream{Name: "s"}))
	commitInTx(t, a, "reader.one", "s", 4)

	tx1 := a.database.DB().WithContext(context.Background()).Begin()
	if tx1.Error != nil {
		t.Fatalf("beginning the first transaction: %v", tx1.Error)
	}
	defer func() { _ = tx1.Rollback().Error }()
	pos, err := a.positions.Claim(tx1, "reader.one", "s")
	if err != nil || pos != 4 {
		t.Fatalf("the first Claim on the existing row returned %d, %v, want 4, nil", pos, err)
	}

	result := make(chan txOutcome, 1)
	go func() {
		tx2 := a.database.DB().WithContext(context.Background()).Begin()
		if tx2.Error != nil {
			result <- txOutcome{err: tx2.Error}
			return
		}
		claimed, claimErr := a.positions.Claim(tx2, "reader.one", "s")
		if claimErr != nil {
			_ = tx2.Rollback().Error
			result <- txOutcome{err: claimErr}
			return
		}
		if rollbackErr := tx2.Rollback().Error; rollbackErr != nil {
			result <- txOutcome{err: rollbackErr}
			return
		}
		result <- txOutcome{pos: claimed}
	}()

	waitForLockWaiters(t, a.database)
	select {
	case outcome := <-result:
		t.Fatalf("the second Claim returned %d, %v while the first transaction still holds the row",
			outcome.pos, outcome.err)
	default:
	}
	if err := tx1.Commit().Error; err != nil {
		t.Fatalf("committing the first transaction: %v", err)
	}
	outcome := awaitOutcome(t, "the second Claim to return", result)
	if outcome.err != nil || outcome.pos != 4 {
		t.Fatalf("the second Claim returned %d, %v, want 4, nil", outcome.pos, outcome.err)
	}
	if got := claimInTx(t, a, "reader.one", "s"); got != 4 {
		t.Errorf("Claim after the second transaction returned %d, want 4", got)
	}
}

// TestOwnTransactionSeesItsAppendsOnPostgres checks Latest, Read and More inside the appending
// transaction on a one-connection pool.
func TestOwnTransactionSeesItsAppendsOnPostgres(t *testing.T) {
	dsn := pgtest.Acquire(t)
	spec := postgresSpec(t, dsn, "1h", changelog.Stream{Name: "s"})
	spec.dbItems = map[string]any{"max-open-conns": 1, "max-idle-conns": 1}
	a := startAssembly(t, spec)
	rec := changelog.Record{Kind: "k"}

	err := a.database.DB().WithContext(context.Background()).Transaction(func(tx *gorm.DB) error {
		pos, appendErr := a.log.Append(tx, "s", rec)
		if appendErr != nil {
			return appendErr
		}
		if pos != 1 {
			t.Errorf("the first append in the transaction got position %d, want 1", pos)
		}
		if latest, latestErr := a.log.Latest(tx, "s"); latestErr != nil || latest != 1 {
			t.Errorf("Latest inside the appending transaction is %d, %v, want 1, nil", latest, latestErr)
		}
		page, readErr := a.log.Read(tx, "s", 0, 10)
		if readErr != nil {
			return readErr
		}
		if len(page.Entries) != 1 || page.Entries[0].Position != 1 || page.Next != 1 || page.More ||
			page.Floor != 1 {
			t.Errorf("Read inside the transaction returned entries %v Next %d More %v Floor %d, want "+
				"[1] 1 false 1", positionsOf(page.Entries), page.Next, page.More, page.Floor)
		}
		pos, appendErr = a.log.Append(tx, "s", rec)
		if appendErr != nil {
			return appendErr
		}
		if pos != 2 {
			t.Errorf("the second append in the transaction got position %d, want 2", pos)
		}
		if latest, latestErr := a.log.Latest(tx, "s"); latestErr != nil || latest != 2 {
			t.Errorf("Latest after two appends in the transaction is %d, %v, want 2, nil", latest, latestErr)
		}
		first, readErr := a.log.Read(tx, "s", 0, 1)
		if readErr != nil {
			return readErr
		}
		if len(first.Entries) != 1 || first.Entries[0].Position != 1 || first.Next != 1 || !first.More ||
			first.Floor != 1 {
			t.Errorf("the first page inside the transaction returned entries %v Next %d More %v Floor %d, "+
				"want [1] 1 true 1", positionsOf(first.Entries), first.Next, first.More, first.Floor)
		}
		second, readErr := a.log.Read(tx, "s", 1, 1)
		if readErr != nil {
			return readErr
		}
		if len(second.Entries) != 1 || second.Entries[0].Position != 2 || second.Next != 2 ||
			second.More || second.Floor != 1 {
			t.Errorf("the second page inside the transaction returned entries %v Next %d More %v Floor %d, "+
				"want [2] 2 false 1", positionsOf(second.Entries), second.Next, second.More, second.Floor)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("the appending transaction on PostgreSQL: %v", err)
	}
}

// TestAppendingHundredRecordsInOneTransactionOnPostgres checks one transaction appends 100 entries
// without a savepoint and the reader sees them in order once it commits.
func TestAppendingHundredRecordsInOneTransactionOnPostgres(t *testing.T) {
	dsn := pgtest.Acquire(t)
	a := startAssembly(t, postgresSpec(t, dsn, "1h", changelog.Stream{Name: "s"}))
	rec := changelog.Record{Kind: "k"}
	var positions []int64
	err := a.database.DB().WithContext(context.Background()).Transaction(func(tx *gorm.DB) error {
		for i := 0; i < 100; i++ {
			pos, appendErr := a.log.Append(tx, "s", rec)
			if appendErr != nil {
				return appendErr
			}
			if pos != int64(i+1) {
				t.Errorf("append %d in the transaction got position %d, want %d", i, pos, i+1)
			}
			positions = append(positions, pos)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("appending 100 records in one transaction: %v", err)
	}
	if len(positions) != 100 {
		t.Fatalf("the transaction returned %d positions, want 100", len(positions))
	}
	page := readPage(t, a.database, a.log, "s", 0, 1000)
	if len(page.Entries) != 100 || page.Next != 100 || page.More || page.Floor != 1 {
		t.Fatalf("Read after the 100 appends returned %d entries from %d to %d, Next %d, More %v, Floor %d; "+
			"want 100 entries 1..100, Next 100, More false, Floor 1", len(page.Entries),
			firstPosition(page.Entries), lastPosition(page.Entries), page.Next, page.More, page.Floor)
	}
	for i, entry := range page.Entries {
		if entry.Position != int64(i+1) {
			t.Errorf("entry %d has position %d, want %d", i, entry.Position, i+1)
		}
	}
	if latest, err := a.log.Latest(a.database.DB(), "s"); err != nil || latest != 100 {
		t.Errorf("Latest after the 100 appends is %d, %v, want 100, nil", latest, err)
	}
}

// TestInvalidTextIsRefusedOnPostgres checks the engine-neutral text validation on PostgreSQL too.
func TestInvalidTextIsRefusedOnPostgres(t *testing.T) {
	dsn := pgtest.Acquire(t)
	a := startAssembly(t, postgresSpec(t, dsn, "1h", changelog.Stream{Name: "s"}))
	assertInvalidTextIsRefused(t, a)
}
