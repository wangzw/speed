//go:build integration

package db

import (
	"context"
	"strings"
	"testing"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/changelog"
	"github.com/vislake/speed/pkg/internal/pgpool/pgtest"
)

// TestReadByKeyOnPostgresSeesOnlyCommittedEntries checks the key reads of another session see a
// matching append only once it commits, in commit order.
func TestReadByKeyOnPostgresSeesOnlyCommittedEntries(t *testing.T) {
	dsn := pgtest.Acquire(t)
	a := startAssembly(t, postgresSpec(t, dsn, "1h", changelog.Stream{Name: "s"}))
	rec := changelog.Record{Kind: "k", Key: "a"}
	appendKeys(t, a, "s", "a", "b")

	tx1 := a.database.DB().WithContext(context.Background()).Begin()
	if tx1.Error != nil {
		t.Fatalf("beginning the first transaction: %v", tx1.Error)
	}
	defer func() { _ = tx1.Rollback().Error }()
	if pos, err := a.log.Append(tx1, "s", rec); err != nil || pos != 3 {
		t.Fatalf("the first transaction's Append returned %d, %v, want 3, nil", pos, err)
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
	assertPage(t, "ReadByKey while a matching append is uncommitted and another waits",
		readByKey(t, a, "s", "a", 0, 10), []int64{1}, 1, false, 1)
	assertNewest(t, "NewestByKey while a matching append is uncommitted and another waits",
		newestByKey(t, a, "s", "a", 10), 1)

	if err := tx1.Commit().Error; err != nil {
		t.Fatalf("committing the first transaction: %v", err)
	}
	outcome := awaitOutcome(t, "the second appender to commit", result)
	if outcome.err != nil || outcome.pos != 4 {
		t.Fatalf("the second Append returned %d, %v, want 4, nil", outcome.pos, outcome.err)
	}
	assertPage(t, "ReadByKey after both commits", readByKey(t, a, "s", "a", 0, 10), []int64{1, 3, 4}, 4, false, 1)
	assertNewest(t, "NewestByKey after both commits", newestByKey(t, a, "s", "a", 10), 4, 3, 1)
}

// TestKeyLimitOnPostgres checks the 1024-byte Key limit on PostgreSQL.
func TestKeyLimitOnPostgres(t *testing.T) {
	dsn := pgtest.Acquire(t)
	assertKeyLimit(t, startAssembly(t, postgresSpec(t, dsn, "1h", changelog.Stream{Name: "s"})))
}

// TestKeyIndexIsUsedOnPostgres checks migration 0002's index and that both key reads scan it once
// sequential scans are ruled out, which a table this small needs before the planner takes an index.
func TestKeyIndexIsUsedOnPostgres(t *testing.T) {
	dsn := pgtest.Acquire(t)
	a := startAssembly(t, postgresSpec(t, dsn, "1h", changelog.Stream{Name: "s"}))
	var definition string
	if err := a.database.DB().Raw(`SELECT indexdef FROM pg_indexes WHERE tablename = ? `+
		`AND indexname = 'changelog_entries_key'`, entriesTable).Row().Scan(&definition); err != nil {
		t.Fatalf("reading changelog_entries_key from pg_indexes: %v", err)
	}
	if !strings.Contains(definition, "(stream, entry_key, pos)") {
		t.Errorf("changelog_entries_key is %q, want an index on (stream, entry_key, pos)", definition)
	}

	statements := a.log.(*store).sql
	err := a.database.DB().WithContext(t.Context()).Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("SET LOCAL enable_seqscan = off").Error; err != nil {
			return err
		}
		for _, c := range []struct {
			name  string
			query string
			args  []any
		}{
			{"readEntriesByKey", statements.readEntriesByKey, []any{"s", "k", 0, 10}},
			{"readNewestByKey", statements.readNewestByKey, []any{"s", "k", 10}},
		} {
			plan, err := postgresPlan(tx, c.query, c.args...)
			if err != nil {
				return err
			}
			if !strings.Contains(plan, "changelog_entries_key") {
				t.Errorf("the plan of %s is\n%s\nwant a scan of changelog_entries_key", c.name, plan)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("explaining the key reads: %v", err)
	}
}

// TestPositionDoesNotWaitForAClaimOnPostgres checks Position returns the committed position while
// another transaction holds the reader's row after Claim and Commit, and the new one once it
// commits. lock_timeout turns a Position that waits on the row into an error instead of a hang.
func TestPositionDoesNotWaitForAClaimOnPostgres(t *testing.T) {
	dsn := pgtest.Acquire(t)
	a := startAssembly(t, postgresSpec(t, dsn, "1h", changelog.Stream{Name: "s"}))
	commitInTx(t, a, "reader.one", "s", 4)

	tx1 := a.database.DB().WithContext(context.Background()).Begin()
	if tx1.Error != nil {
		t.Fatalf("beginning the claiming transaction: %v", tx1.Error)
	}
	defer func() { _ = tx1.Rollback().Error }()
	for _, c := range []struct {
		consumer string
		pos      int64
	}{
		{"reader.one", 9},
		{"reader.new", 7},
	} {
		if _, err := a.positions.Claim(tx1, c.consumer, "s"); err != nil {
			t.Fatalf("claiming %s: %v", c.consumer, err)
		}
		if err := a.positions.Commit(tx1, c.consumer, "s", c.pos); err != nil {
			t.Fatalf("committing %d for %s: %v", c.pos, c.consumer, err)
		}
	}

	err := a.database.DB().WithContext(t.Context()).Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("SET LOCAL lock_timeout = '200ms'").Error; err != nil {
			return err
		}
		for _, c := range []struct {
			consumer string
			want     int64
		}{
			{"reader.one", 4},
			{"reader.new", 0},
		} {
			if pos, err := a.reader.Position(tx, c.consumer, "s"); err != nil || pos != c.want {
				t.Errorf("Position of %s while another transaction holds its row is %d, %v, want %d, nil",
					c.consumer, pos, err, c.want)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("reading the positions beside the claiming transaction: %v", err)
	}

	if err := tx1.Commit().Error; err != nil {
		t.Fatalf("committing the claiming transaction: %v", err)
	}
	if got := position(t, a, "reader.one", "s"); got != 9 {
		t.Errorf("Position of reader.one after the claiming transaction committed is %d, want 9", got)
	}
	if got := position(t, a, "reader.new", "s"); got != 7 {
		t.Errorf("Position of reader.new after the claiming transaction committed is %d, want 7", got)
	}
}

// TestPositionInAReadOnlyTransactionOnPostgres checks Position runs in a transaction set READ ONLY,
// where PostgreSQL refuses every write, for a reader with a row and for one without.
func TestPositionInAReadOnlyTransactionOnPostgres(t *testing.T) {
	dsn := pgtest.Acquire(t)
	a := startAssembly(t, postgresSpec(t, dsn, "1h", changelog.Stream{Name: "s"}))
	commitInTx(t, a, "reader.one", "s", 6)
	err := a.database.DB().WithContext(t.Context()).Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("SET TRANSACTION READ ONLY").Error; err != nil {
			return err
		}
		for _, c := range []struct {
			consumer string
			want     int64
		}{
			{"reader.one", 6},
			{"reader.new", 0},
		} {
			if pos, err := a.reader.Position(tx, c.consumer, "s"); err != nil || pos != c.want {
				t.Errorf("Position of %s in a READ ONLY transaction is %d, %v, want %d, nil", c.consumer, pos,
					err, c.want)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("running the READ ONLY transaction: %v", err)
	}
}

func postgresPlan(tx *gorm.DB, query string, args ...any) (string, error) {
	rows, err := tx.Raw("EXPLAIN "+query, args...).Rows()
	if err != nil {
		return "", err
	}
	defer func() { _ = rows.Close() }()
	var lines []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			return "", err
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n"), rows.Err()
}
