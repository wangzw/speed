package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/changelog"
	speeddb "github.com/vislake/speed/pkg/db"
)

type markedStatement struct{}

// countMarkedStatements counts the statements each database's pool runs under the returned context,
// so a refusal can be shown to send none while the background routines run their own.
func countMarkedStatements(t *testing.T, databases ...speeddb.Database) (context.Context, *atomic.Int64) {
	t.Helper()
	var n atomic.Int64
	count := func(tx *gorm.DB) {
		if ctx := tx.Statement.Context; ctx != nil && ctx.Value(markedStatement{}) != nil {
			n.Add(1)
		}
	}
	for _, database := range databases {
		callbacks := database.DB().Callback()
		if err := callbacks.Row().Before("gorm:row").Register("test:count-marked-rows", count); err != nil {
			t.Fatalf("registering the row statement counter: %v", err)
		}
		if err := callbacks.Raw().Before("gorm:raw").Register("test:count-marked-raw", count); err != nil {
			t.Fatalf("registering the raw statement counter: %v", err)
		}
	}
	return context.WithValue(t.Context(), markedStatement{}, true), &n
}

// quietSpec is sqliteSpec on the file dsn with the poll and the sweep an hour apart, so no
// background statement runs while a test registers callbacks.
func quietSpec(dsn string, streams ...changelog.Stream) assemblySpec {
	spec := sqliteSpec(streams...)
	spec.dsn = dsn
	spec.changelog = map[string]any{"poll-interval": "1h", "retire-every": "1h"}
	return spec
}

func appendKeys(t *testing.T, a *liveAssembly, stream string, keys ...string) {
	t.Helper()
	for i, key := range keys {
		appendOne(t, a.database, a.log, stream, changelog.Record{
			Kind: "k", Key: key, Tenant: "acme", Data: json.RawMessage(fmt.Sprintf(`{"n":%d}`, i+1)),
		})
	}
}

func appendMany(t *testing.T, a *liveAssembly, stream, key string, n int) {
	t.Helper()
	err := a.database.DB().WithContext(t.Context()).Transaction(func(tx *gorm.DB) error {
		for range n {
			if _, err := a.log.Append(tx, stream, changelog.Record{Kind: "k", Key: key}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("appending %d entries to stream %q: %v", n, stream, err)
	}
}

func deleteBelow(t *testing.T, a *liveAssembly, stream string, pos int64) {
	t.Helper()
	if err := a.database.DB().WithContext(t.Context()).
		Exec(`DELETE FROM `+entriesTable+` WHERE stream = ? AND pos < ?`, stream, pos).Error; err != nil {
		t.Fatalf("deleting the entries of stream %q below %d: %v", stream, pos, err)
	}
}

func readByKey(t *testing.T, a *liveAssembly, stream, key string, after int64, limit int) changelog.Page {
	t.Helper()
	page, err := a.keyReader.ReadByKey(a.database.DB(), stream, key, after, limit)
	if err != nil {
		t.Fatalf("ReadByKey(%q, %q, %d, %d): %v", stream, key, after, limit, err)
	}
	return page
}

func assertPage(t *testing.T, what string, page changelog.Page, positions []int64, next int64, more bool,
	floor int64,
) {
	t.Helper()
	if got := positionsOf(page.Entries); !slices.Equal(got, positions) || page.Next != next ||
		page.More != more || page.Floor != floor {
		t.Errorf("%s returned entries %v Next %d More %v Floor %d, want %v %d %v %d", what, got, page.Next,
			page.More, page.Floor, positions, next, more, floor)
	}
}

func assertBeforeFloorPage(t *testing.T, what string, page changelog.Page, err error, floor int64) {
	t.Helper()
	if !errors.Is(err, changelog.ErrBeforeFloor) {
		t.Errorf("%s gave %v, want ErrBeforeFloor", what, err)
	}
	if page.Floor != floor || page.Next != 0 || page.More || len(page.Entries) != 0 {
		t.Errorf("%s returned page %+v, want only Floor %d set", what, page, floor)
	}
}

// TestKeyReaderAndPositionReaderResolveToTheLogInstance checks the read capabilities resolve from
// the instance Log is delivered from.
func TestKeyReaderAndPositionReaderResolveToTheLogInstance(t *testing.T) {
	a := startAssembly(t, sqliteSpec(changelog.Stream{Name: "s"}))
	for _, c := range []struct {
		name string
		got  any
	}{
		{"KeyReader", a.keyReader},
		{"PositionReader", a.reader},
	} {
		if c.got == nil || c.got != any(a.log) {
			t.Errorf("%s resolved to %T %p, want the instance Log is delivered from (%T %p)", c.name, c.got,
				c.got, a.log, a.log)
		}
	}
}

// TestKeyIndexExistsAndIsUsedOnSQLite checks migration 0002's index and that both key reads search
// it in position order.
func TestKeyIndexExistsAndIsUsedOnSQLite(t *testing.T) {
	a := startAssembly(t, sqliteSpec(changelog.Stream{Name: "s"}))
	handle := a.database.DB().WithContext(t.Context())
	var indexes int
	if err := handle.Raw(`SELECT count(*) FROM sqlite_master WHERE type = 'index' `+
		`AND name = 'changelog_entries_key' AND tbl_name = ?`, entriesTable).Row().Scan(&indexes); err != nil {
		t.Fatalf("reading sqlite_master: %v", err)
	}
	if indexes != 1 {
		t.Fatalf("sqlite_master lists %d indexes named changelog_entries_key on %s, want 1", indexes, entriesTable)
	}
	var columns []string
	if err := handle.Raw(`SELECT name FROM pragma_index_info('changelog_entries_key') ORDER BY seqno`).
		Scan(&columns).Error; err != nil {
		t.Fatalf("reading the index's columns: %v", err)
	}
	if want := []string{"stream", "entry_key", "pos"}; !slices.Equal(columns, want) {
		t.Errorf("changelog_entries_key covers %v, want %v", columns, want)
	}

	statements := a.log.(*store).sql
	for _, c := range []struct {
		name  string
		query string
		args  []any
	}{
		{"readEntriesByKey", statements.readEntriesByKey, []any{"s", "k", 0, 10}},
		{"readNewestByKey", statements.readNewestByKey, []any{"s", "k", 10}},
	} {
		plan := sqlitePlan(t, handle, c.name, c.query, c.args...)
		if !strings.Contains(plan, "USING INDEX changelog_entries_key") || strings.Contains(plan, "TEMP B-TREE") {
			t.Errorf("the plan of %s is %q, want a search of changelog_entries_key with no sort", c.name, plan)
		}
	}
}

func sqlitePlan(t *testing.T, session *gorm.DB, name, query string, args ...any) string {
	t.Helper()
	rows, err := session.Raw("EXPLAIN QUERY PLAN "+query, args...).Rows()
	if err != nil {
		t.Fatalf("explaining %s: %v", name, err)
	}
	defer func() { _ = rows.Close() }()
	var details []string
	for rows.Next() {
		var (
			id, parent, unused int
			detail             string
		)
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatalf("reading the plan of %s: %v", name, err)
		}
		details = append(details, detail)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("reading the plan of %s: %v", name, err)
	}
	return strings.Join(details, "; ")
}

// TestReadByKeyFiltersAndPages checks ReadByKey returns only the entries whose Key equals the key,
// byte for byte, in position order, and pages through them on the stream's positions.
func TestReadByKeyFiltersAndPages(t *testing.T) {
	a := startAssembly(t, sqliteSpec(changelog.Stream{Name: "s"}))
	appendKeys(t, a, "s", "a", "b", "a", "", "A", "b", "a", "")

	page := readByKey(t, a, "s", "a", 0, 2)
	assertPage(t, "ReadByKey(a, 0, 2)", page, []int64{1, 3}, 3, true, 1)
	if len(page.Entries) == 2 {
		entry := page.Entries[1]
		if entry.Stream != "s" || entry.Kind != "k" || entry.Key != "a" || entry.Tenant != "acme" ||
			string(entry.Data) != `{"n":3}` || entry.At.IsZero() || entry.At.Location() != time.UTC {
			t.Errorf("the entry at position 3 came back as %+v, want the appended fields", entry)
		}
	}
	assertPage(t, "ReadByKey(a, 3, 2)", readByKey(t, a, "s", "a", 3, 2), []int64{7}, 7, false, 1)
	assertPage(t, "ReadByKey(a) after its last entry, below Latest 8", readByKey(t, a, "s", "a", 7, 2), nil, 7,
		false, 1)
	assertPage(t, "ReadByKey(A, 0, 10)", readByKey(t, a, "s", "A", 0, 10), []int64{5}, 5, false, 1)
	assertPage(t, "ReadByKey(b, 2, 10)", readByKey(t, a, "s", "b", 2, 10), []int64{6}, 6, false, 1)
	assertPage(t, "ReadByKey with the empty key", readByKey(t, a, "s", "", 0, 10), []int64{4, 8}, 8, false, 1)
	assertPage(t, "ReadByKey of a key no entry carries", readByKey(t, a, "s", "missing", 0, 10), nil, 0, false, 1)
}

// TestReadByKeyMoreCountsMatchingEntriesOnly checks More ignores the entries of other keys that
// follow Next.
func TestReadByKeyMoreCountsMatchingEntriesOnly(t *testing.T) {
	a := startAssembly(t, sqliteSpec(changelog.Stream{Name: "s"}))
	appendKeys(t, a, "s", "a", "a", "b", "b", "b")
	assertPage(t, "ReadByKey(a, 0, 2) followed only by other keys", readByKey(t, a, "s", "a", 0, 2),
		[]int64{1, 2}, 2, false, 1)

	appendKeys(t, a, "s", "a")
	assertPage(t, "ReadByKey(a, 0, 2) with a matching entry at 6", readByKey(t, a, "s", "a", 0, 2),
		[]int64{1, 2}, 2, true, 1)
	assertPage(t, "ReadByKey(a, 2, 2)", readByKey(t, a, "s", "a", 2, 2), []int64{6}, 6, false, 1)
	assertPage(t, "ReadByKey(a, 0, 3)", readByKey(t, a, "s", "a", 0, 3), []int64{1, 2, 6}, 6, false, 1)
}

// TestReadByKeyFloorAndBeforeFloor checks the stream's floor decides ErrBeforeFloor, even when no
// removed entry carried the key.
func TestReadByKeyFloorAndBeforeFloor(t *testing.T) {
	a := startAssembly(t, sqliteSpec(changelog.Stream{Name: "s"}, changelog.Stream{Name: "fresh"}))
	assertPage(t, "ReadByKey of a never-appended stream", readByKey(t, a, "fresh", "a", 0, 10), nil, 0, false, 1)

	appendKeys(t, a, "s", "b", "b", "a", "a", "b")
	deleteBelow(t, a, "s", 3)
	page, err := a.keyReader.ReadByKey(a.database.DB(), "s", "a", 1, 10)
	assertBeforeFloorPage(t, "ReadByKey(a, after=1) once positions 1 and 2, both of key b, were removed", page,
		err, 3)
	page, err = a.keyReader.ReadByKey(a.database.DB(), "s", "a", -1, 10)
	assertBeforeFloorPage(t, "ReadByKey(a, after=-1) once positions 1 and 2 were removed", page, err, 3)
	assertPage(t, "ReadByKey(a, after=Floor-1)", readByKey(t, a, "s", "a", 2, 10), []int64{3, 4}, 4, false, 3)

	deleteBelow(t, a, "s", 6)
	page, err = a.keyReader.ReadByKey(a.database.DB(), "s", "a", 4, 10)
	assertBeforeFloorPage(t, "ReadByKey(a, after=4) once every entry was removed", page, err, 6)
	assertPage(t, "ReadByKey(a, after=Floor-1) once every entry was removed", readByKey(t, a, "s", "a", 5, 10),
		nil, 5, false, 6)
}

// TestReadByKeyDetectsASweepBetweenItsStatements checks the floor is read again after the entries,
// so a sweep between the statements that removed an entry after after is reported.
func TestReadByKeyDetectsASweepBetweenItsStatements(t *testing.T) {
	a := startAssembly(t, sqliteSpec(changelog.Stream{Name: "s"}))
	appendKeys(t, a, "s", "a", "b", "a")
	store := a.log.(*store)
	var (
		below   int64
		hookErr error
	)
	store.beforeReadEntries = func() {
		hookErr = a.database.DB().Exec(`DELETE FROM `+entriesTable+` WHERE stream = ? AND pos < ?`, "s",
			below).Error
	}
	defer func() { store.beforeReadEntries = nil }()

	below = 3
	page, err := a.keyReader.ReadByKey(a.database.DB(), "s", "a", 0, 10)
	if hookErr != nil {
		t.Fatalf("the test hook deleting the prefix: %v", hookErr)
	}
	assertBeforeFloorPage(t, "ReadByKey(a, 0) across a sweep that removed positions 1 and 2", page, err, 3)

	appendKeys(t, a, "s", "b", "a")
	below = 4
	page, err = a.keyReader.ReadByKey(a.database.DB(), "s", "a", 3, 10)
	if hookErr != nil {
		t.Fatalf("the test hook deleting the prefix: %v", hookErr)
	}
	if err != nil {
		t.Fatalf("ReadByKey(a, 3) across a sweep that removed only position 3: %v", err)
	}
	assertPage(t, "ReadByKey(a, 3) across a sweep that removed only position 3", page, []int64{5}, 5, false, 4)
}

// TestReadByKeySeesItsOwnAppends checks ReadByKey inside the appending transaction sees its
// appends and a session outside it does not until it commits.
func TestReadByKeySeesItsOwnAppends(t *testing.T) {
	a := startAssembly(t, sqliteSpec(changelog.Stream{Name: "s"}))
	appendKeys(t, a, "s", "a")

	err := a.database.DB().WithContext(t.Context()).Transaction(func(tx *gorm.DB) error {
		for _, key := range []string{"a", "b", "a"} {
			if _, err := a.log.Append(tx, "s", changelog.Record{Kind: "k", Key: key}); err != nil {
				return err
			}
		}
		page, err := a.keyReader.ReadByKey(tx, "s", "a", 0, 10)
		if err != nil {
			return err
		}
		assertPage(t, "ReadByKey inside the appending transaction", page, []int64{1, 2, 4}, 4, false, 1)
		page, err = a.keyReader.ReadByKey(tx, "s", "a", 0, 2)
		if err != nil {
			return err
		}
		assertPage(t, "ReadByKey(a, 0, 2) inside the appending transaction", page, []int64{1, 2}, 2, true, 1)
		assertPage(t, "ReadByKey outside the open transaction", readByKey(t, a, "s", "a", 0, 10), []int64{1}, 1,
			false, 1)
		return nil
	})
	if err != nil {
		t.Fatalf("the appending transaction: %v", err)
	}
	assertPage(t, "ReadByKey after the commit", readByKey(t, a, "s", "a", 0, 10), []int64{1, 2, 4}, 4, false, 1)
}

// assertKeyReadSessions checks read, ReadByKey or NewestByKey on stream "s", refuses bad limits and
// keys with plain errors, nil, another pool and an undeclared stream with their sentinels, all with
// the zero result and no statement sent, and accepts the delivered handle, a session derived from
// it, db.Connection's session and a read-only transaction. a and b are assemblies on one file.
func assertKeyReadSessions(t *testing.T, method string, a, b *liveAssembly,
	read func(tx *gorm.DB, stream, key string, limit int) (zero bool, err error),
) {
	t.Helper()
	marked, statements := countMarkedStatements(t, a.database, b.database)
	handle := a.database.DB().WithContext(marked)
	refused := func(what string, zero bool, err error, sentinel error) {
		t.Helper()
		if sentinel == nil {
			assertPlainError(t, err, method+" with "+what)
		} else if !errors.Is(err, sentinel) {
			t.Errorf("%s with %s gave %v, want %v", method, what, err, sentinel)
		}
		if !zero {
			t.Errorf("%s with %s returned a result beside its error, want the zero value", method, what)
		}
	}
	for _, c := range []struct {
		what  string
		key   string
		limit int
	}{
		{"limit 0", "k", 0},
		{"limit -1", "k", -1},
		{"a key with a NUL byte", "nul\x00inside", 10},
		{"a key that is not valid UTF-8", "bad\xffutf8", 10},
		{"a key of 1025 bytes", printableKey(1025), 10},
	} {
		zero, err := read(handle, "s", c.key, c.limit)
		refused(c.what, zero, err, nil)
	}
	zero, err := read(nil, "s", "k", 10)
	refused("a nil session", zero, err, changelog.ErrNoTransaction)
	zero, err = read(handle, "missing", "k", 10)
	refused("an undeclared stream", zero, err, changelog.ErrUnknownStream)
	zero, err = read(b.database.DB().WithContext(marked), "s", "k", 10)
	refused("another assembly's handle", zero, err, changelog.ErrOtherDatabase)
	err = speeddb.Connection(marked, b.database.DB(), time.Second, func(session *gorm.DB) error {
		zero, readErr := read(session, "s", "k", 10)
		refused("another pool's db.Connection session", zero, readErr, changelog.ErrOtherDatabase)
		return nil
	})
	if err != nil {
		t.Fatalf("running through db.Connection on another pool: %v", err)
	}
	if n := statements.Load(); n != 0 {
		t.Errorf("the refused %s calls sent %d statements, want none", method, n)
	}

	if _, err = read(handle, "s", "k", 10); err != nil {
		t.Errorf("%s on the delivered handle gave %v, want success", method, err)
	}
	if _, err = read(handle.Session(&gorm.Session{}), "s", "k", 10); err != nil {
		t.Errorf("%s on a session derived from the delivered handle gave %v, want success", method, err)
	}
	err = speeddb.Connection(marked, a.database.DB(), time.Second, func(session *gorm.DB) error {
		if _, readErr := read(session, "s", "k", 10); readErr != nil {
			t.Errorf("%s via db.Connection gave %v, want success", method, readErr)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("running through db.Connection on the delivered pool: %v", err)
	}
	err = handle.Transaction(func(tx *gorm.DB) error {
		if _, readErr := read(tx, "s", "k", 10); readErr != nil {
			t.Errorf("%s in a read-only transaction gave %v, want success", method, readErr)
		}
		return nil
	}, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Errorf("running a read-only transaction: %v", err)
	}
	if statements.Load() == 0 {
		t.Errorf("the statement counter saw no statement of an accepted %s, so it shows nothing of the refusals",
			method)
	}
}

// TestReadByKeyArgumentsAndSessions covers ReadByKey's argument refusals, limit cap and negative
// after, and the sessions it accepts and refuses; no refusal sends a statement.
func TestReadByKeyArgumentsAndSessions(t *testing.T) {
	spec := quietSpec(filepath.Join(t.TempDir(), "changelog.db"), changelog.Stream{Name: "s"},
		changelog.Stream{Name: "cap"})
	a := startAssembly(t, spec)
	b := startAssembly(t, spec)
	assertKeyReadSessions(t, "ReadByKey", a, b, func(tx *gorm.DB, stream, key string, limit int) (bool, error) {
		page, err := a.keyReader.ReadByKey(tx, stream, key, 0, limit)
		return len(page.Entries) == 0 && page.Next == 0 && !page.More && page.Floor == 0, err
	})

	appendMany(t, a, "cap", "k", 1005)
	page := readByKey(t, a, "cap", "k", 0, 5000)
	if len(page.Entries) != 1000 || firstPosition(page.Entries) != 1 || lastPosition(page.Entries) != 1000 ||
		page.Next != 1000 || !page.More {
		t.Errorf("ReadByKey with limit 5000 returned %d entries from %d to %d, Next %d, More %v; want 1000 "+
			"entries 1..1000, Next 1000, More true", len(page.Entries), firstPosition(page.Entries),
			lastPosition(page.Entries), page.Next, page.More)
	}
	appendKeys(t, a, "s", "k")
	assertPage(t, "ReadByKey(k, after=-1)", readByKey(t, a, "s", "k", -1, 10), []int64{1}, 1, false, 1)
	assertPage(t, "ReadByKey of no entry after -1", readByKey(t, a, "s", "missing", -1, 10), nil, 0, false, 1)
}

func newestByKey(t *testing.T, a *liveAssembly, stream, key string, limit int) []changelog.Entry {
	t.Helper()
	entries, err := a.keyReader.NewestByKey(a.database.DB(), stream, key, limit)
	if err != nil {
		t.Fatalf("NewestByKey(%q, %q, %d): %v", stream, key, limit, err)
	}
	return entries
}

func assertNewest(t *testing.T, what string, entries []changelog.Entry, positions ...int64) {
	t.Helper()
	if entries == nil {
		t.Errorf("%s returned a nil slice, want a slice of length %d", what, len(positions))
	}
	if got := positionsOf(entries); !slices.Equal(got, positions) {
		t.Errorf("%s returned positions %v, want %v", what, got, positions)
	}
}

// TestNewestByKeyOrderAndLimit checks NewestByKey returns the newest matching entries first, up to
// the limit, an empty slice when none matches, and only kept entries.
func TestNewestByKeyOrderAndLimit(t *testing.T) {
	a := startAssembly(t, sqliteSpec(changelog.Stream{Name: "s"}, changelog.Stream{Name: "fresh"}))
	appendKeys(t, a, "s", "a", "b", "a", "", "a", "b")

	entries := newestByKey(t, a, "s", "a", 2)
	assertNewest(t, "NewestByKey(a, 2)", entries, 5, 3)
	if len(entries) == 2 {
		entry := entries[0]
		if entry.Stream != "s" || entry.Kind != "k" || entry.Key != "a" || entry.Tenant != "acme" ||
			string(entry.Data) != `{"n":5}` || entry.At.IsZero() || entry.At.Location() != time.UTC {
			t.Errorf("the entry at position 5 came back as %+v, want the appended fields", entry)
		}
	}
	assertNewest(t, "NewestByKey(a, 10)", newestByKey(t, a, "s", "a", 10), 5, 3, 1)
	assertNewest(t, "NewestByKey with the empty key", newestByKey(t, a, "s", "", 10), 4)
	assertNewest(t, "NewestByKey of a key no entry carries", newestByKey(t, a, "s", "missing", 10))
	assertNewest(t, "NewestByKey of a never-appended stream", newestByKey(t, a, "fresh", "a", 10))

	deleteBelow(t, a, "s", 4)
	assertNewest(t, "NewestByKey(a, 10) once positions 1 to 3 were removed", newestByKey(t, a, "s", "a", 10), 5)
	deleteBelow(t, a, "s", 7)
	assertNewest(t, "NewestByKey(a, 10) once every entry was removed", newestByKey(t, a, "s", "a", 10))

	err := a.database.DB().WithContext(t.Context()).Transaction(func(tx *gorm.DB) error {
		if _, err := a.log.Append(tx, "s", changelog.Record{Kind: "k", Key: "a"}); err != nil {
			return err
		}
		entries, err := a.keyReader.NewestByKey(tx, "s", "a", 10)
		if err != nil {
			return err
		}
		assertNewest(t, "NewestByKey inside the appending transaction", entries, 7)
		assertNewest(t, "NewestByKey outside the open transaction", newestByKey(t, a, "s", "a", 10))
		return nil
	})
	if err != nil {
		t.Fatalf("the appending transaction: %v", err)
	}
}

// TestNewestByKeyCapsAtOneThousand checks a limit above 1000 returns the newest 1000 entries.
func TestNewestByKeyCapsAtOneThousand(t *testing.T) {
	a := startAssembly(t, sqliteSpec(changelog.Stream{Name: "s"}))
	appendMany(t, a, "s", "k", 1001)
	appendKeys(t, a, "s", "other")
	entries := newestByKey(t, a, "s", "k", 5000)
	if len(entries) != 1000 || firstPosition(entries) != 1001 || lastPosition(entries) != 2 {
		t.Errorf("NewestByKey with limit 5000 returned %d entries from %d to %d, want 1000 from 1001 to 2",
			len(entries), firstPosition(entries), lastPosition(entries))
	}
}

// TestNewestByKeyArgumentsAndSessions covers NewestByKey's argument refusals and the sessions it
// accepts and refuses; no refusal sends a statement.
func TestNewestByKeyArgumentsAndSessions(t *testing.T) {
	spec := quietSpec(filepath.Join(t.TempDir(), "changelog.db"), changelog.Stream{Name: "s"})
	a := startAssembly(t, spec)
	b := startAssembly(t, spec)
	assertKeyReadSessions(t, "NewestByKey", a, b, func(tx *gorm.DB, stream, key string, limit int) (bool, error) {
		entries, err := a.keyReader.NewestByKey(tx, stream, key, limit)
		return entries == nil, err
	})
}

func printableKey(n int) string {
	key := make([]byte, n)
	for i := range key {
		key[i] = byte(0x21 + rand.N(94))
	}
	return string(key)
}

// assertKeyLimit checks a 1024-byte Key of random printable characters is appended to stream "s"
// and read back by key, and a 1025-byte one is refused by Append with a plain error naming its size
// and the limit, with no statement sent.
func assertKeyLimit(t *testing.T, a *liveAssembly) {
	t.Helper()
	marked, statements := countMarkedStatements(t, a.database)
	longest := printableKey(1024)
	pos := appendOne(t, a.database, a.log, "s", changelog.Record{Kind: "k", Key: longest})
	assertPage(t, "ReadByKey of a 1024-byte key", readByKey(t, a, "s", longest, 0, 10), []int64{pos}, pos, false, 1)
	assertNewest(t, "NewestByKey of a 1024-byte key", newestByKey(t, a, "s", longest, 10), pos)

	var appendErr error
	err := a.database.DB().WithContext(marked).Transaction(func(tx *gorm.DB) error {
		_, appendErr = a.log.Append(tx, "s", changelog.Record{Kind: "k", Key: printableKey(1025)})
		return nil
	})
	if err != nil {
		t.Fatalf("running the transaction of the 1025-byte append: %v", err)
	}
	assertPlainError(t, appendErr, "Append with a 1025-byte Key")
	if !containsAll(appendErr.Error(), `"s"`, "Key", "1025", "1024") {
		t.Errorf("Append refused a 1025-byte Key with %q, want the error to name the stream, the field, the "+
			"size and the limit", appendErr)
	}
	if n := statements.Load(); n != 0 {
		t.Errorf("the refused Append sent %d statements, want none", n)
	}
	if latest, err := a.log.Latest(a.database.DB(), "s"); err != nil || latest != pos {
		t.Errorf("Latest after the refused Append is %d, %v, want %d, nil", latest, err, pos)
	}
	if _, err := a.keyReader.ReadByKey(a.database.DB().WithContext(marked), "s", longest, 0, 10); err != nil ||
		statements.Load() == 0 {
		t.Errorf("an accepted ReadByKey gave %v and the counter saw %d statements, want success and some",
			err, statements.Load())
	}
}

// TestKeyLimitOnSQLite checks the 1024-byte Key limit on SQLite.
func TestKeyLimitOnSQLite(t *testing.T) {
	assertKeyLimit(t, startAssembly(t, quietSpec(filepath.Join(t.TempDir(), "changelog.db"),
		changelog.Stream{Name: "s"})))
}
