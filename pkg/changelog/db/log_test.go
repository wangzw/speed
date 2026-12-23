package db

import (
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/changelog"
	speeddb "github.com/vislake/speed/pkg/db"
)

func assertPlainError(t *testing.T, err error, what string) {
	t.Helper()
	if err == nil {
		t.Fatalf("%s returned no error, want a plain error", what)
	}
	for _, sentinel := range []error{
		changelog.ErrNoTransaction, changelog.ErrOtherDatabase, changelog.ErrUnknownStream,
		changelog.ErrBeforeFloor, ErrInvalidStream, ErrDuplicateStream,
	} {
		if errors.Is(err, sentinel) {
			t.Errorf("%s returned %v, which wraps %v, want a plain error", what, err, sentinel)
		}
	}
}

// TestSessionsAreChecked covers nil, non-transactional, read-only and foreign-pool sessions.
func TestSessionsAreChecked(t *testing.T) {
	dsn := filepath.Join(t.TempDir(), "changelog.db")
	spec := sqliteSpec(changelog.Stream{Name: "s"})
	spec.dsn = dsn
	a := startAssembly(t, spec)
	b := startAssembly(t, spec)
	handle := a.database.DB().WithContext(t.Context())
	rec := changelog.Record{Kind: "k"}

	if _, err := a.log.Append(nil, "s", rec); !errors.Is(err, changelog.ErrNoTransaction) {
		t.Errorf("Append(nil) gave %v, want ErrNoTransaction", err)
	}
	if _, err := a.log.Append(handle, "s", rec); !errors.Is(err, changelog.ErrNoTransaction) {
		t.Errorf("Append(handle) gave %v, want ErrNoTransaction", err)
	}
	derived := handle.Session(&gorm.Session{})
	if _, err := a.log.Append(derived, "s", rec); !errors.Is(err, changelog.ErrNoTransaction) {
		t.Errorf("Append(derived session) gave %v, want ErrNoTransaction", err)
	}
	if _, err := a.positions.Claim(nil, "c", "s"); !errors.Is(err, changelog.ErrNoTransaction) {
		t.Errorf("Claim(nil) gave %v, want ErrNoTransaction", err)
	}
	if _, err := a.positions.Claim(handle, "c", "s"); !errors.Is(err, changelog.ErrNoTransaction) {
		t.Errorf("Claim(handle) gave %v, want ErrNoTransaction", err)
	}
	if _, err := a.positions.Claim(derived, "c", "s"); !errors.Is(err, changelog.ErrNoTransaction) {
		t.Errorf("Claim(derived session) gave %v, want ErrNoTransaction", err)
	}
	if err := a.positions.Commit(nil, "c", "s", 1); !errors.Is(err, changelog.ErrNoTransaction) {
		t.Errorf("Commit(nil) gave %v, want ErrNoTransaction", err)
	}
	if err := a.positions.Commit(handle, "c", "s", 1); !errors.Is(err, changelog.ErrNoTransaction) {
		t.Errorf("Commit(handle) gave %v, want ErrNoTransaction", err)
	}
	if err := a.positions.Commit(derived, "c", "s", 1); !errors.Is(err, changelog.ErrNoTransaction) {
		t.Errorf("Commit(derived session) gave %v, want ErrNoTransaction", err)
	}
	if _, err := a.log.Read(nil, "s", 0, 10); !errors.Is(err, changelog.ErrNoTransaction) {
		t.Errorf("Read(nil) gave %v, want ErrNoTransaction", err)
	}
	if _, err := a.log.Latest(nil, "s"); !errors.Is(err, changelog.ErrNoTransaction) {
		t.Errorf("Latest(nil) gave %v, want ErrNoTransaction", err)
	}
	if _, err := a.log.Read(handle, "s", 0, 10); err != nil {
		t.Errorf("Read on the delivered handle gave %v, want success", err)
	}
	if _, err := a.log.Latest(handle, "s"); err != nil {
		t.Errorf("Latest on the delivered handle gave %v, want success", err)
	}
	err := a.database.DB().WithContext(t.Context()).Transaction(func(tx *gorm.DB) error {
		page, err := a.log.Read(tx, "s", 0, 10)
		if err != nil {
			t.Errorf("Read in a read-only transaction gave %v", err)
		}
		if page.Floor != 1 {
			t.Errorf("Read in a read-only transaction reported floor %d, want 1", page.Floor)
		}
		if _, err := a.log.Latest(tx, "s"); err != nil {
			t.Errorf("Latest in a read-only transaction gave %v", err)
		}
		return nil
	}, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Errorf("running a read-only transaction: %v", err)
	}

	err = b.database.DB().WithContext(t.Context()).Transaction(func(tx *gorm.DB) error {
		if _, appendErr := a.log.Append(tx, "s", rec); !errors.Is(appendErr, changelog.ErrOtherDatabase) {
			t.Errorf("Append in another assembly's transaction gave %v, want ErrOtherDatabase", appendErr)
		}
		if _, claimErr := a.positions.Claim(tx, "c", "s"); !errors.Is(claimErr, changelog.ErrOtherDatabase) {
			t.Errorf("Claim in another assembly's transaction gave %v, want ErrOtherDatabase", claimErr)
		}
		if commitErr := a.positions.Commit(tx, "c", "s", 1); !errors.Is(commitErr, changelog.ErrOtherDatabase) {
			t.Errorf("Commit in another assembly's transaction gave %v, want ErrOtherDatabase", commitErr)
		}
		return nil
	})
	if err != nil {
		t.Errorf("running the other assembly's transaction: %v", err)
	}
	if _, err := a.log.Read(b.database.DB(), "s", 0, 10); !errors.Is(err, changelog.ErrOtherDatabase) {
		t.Errorf("Read on another assembly's handle gave %v, want ErrOtherDatabase", err)
	}
	if _, err := a.log.Latest(b.database.DB(), "s"); !errors.Is(err, changelog.ErrOtherDatabase) {
		t.Errorf("Latest on another assembly's handle gave %v, want ErrOtherDatabase", err)
	}
}

// TestUnknownStreamIsRefused checks every method and Changed's closed channel for an undeclared stream.
func TestUnknownStreamIsRefused(t *testing.T) {
	a := startAssembly(t, sqliteSpec(changelog.Stream{Name: "s"}))
	rec := changelog.Record{Kind: "k"}

	select {
	case <-a.log.Changed("missing"):
	default:
		t.Error("Changed of an undeclared stream returned an open channel, want a closed one")
	}
	err := a.database.DB().WithContext(t.Context()).Transaction(func(tx *gorm.DB) error {
		if _, err := a.log.Append(tx, "missing", rec); !errors.Is(err, changelog.ErrUnknownStream) {
			t.Errorf("Append of an undeclared stream gave %v, want ErrUnknownStream", err)
		}
		if _, err := a.positions.Claim(tx, "c", "missing"); !errors.Is(err, changelog.ErrUnknownStream) {
			t.Errorf("Claim on an undeclared stream gave %v, want ErrUnknownStream", err)
		}
		if err := a.positions.Commit(tx, "c", "missing", 1); !errors.Is(err, changelog.ErrUnknownStream) {
			t.Errorf("Commit on an undeclared stream gave %v, want ErrUnknownStream", err)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("running the transaction: %v", err)
	}
	if _, err := a.log.Read(a.database.DB(), "missing", 0, 10); !errors.Is(err, changelog.ErrUnknownStream) {
		t.Errorf("Read of an undeclared stream gave %v, want ErrUnknownStream", err)
	}
	if _, err := a.log.Latest(a.database.DB(), "missing"); !errors.Is(err, changelog.ErrUnknownStream) {
		t.Errorf("Latest of an undeclared stream gave %v, want ErrUnknownStream", err)
	}
	if latest, err := a.log.Latest(a.database.DB(), "s"); err != nil || latest != 0 {
		t.Errorf("Latest of the declared stream after refused calls is %d, %v, want 0, nil", latest, err)
	}
}

// TestRollbackLeavesLatestAndReusesPosition checks a rolled-back append leaves no position behind.
func TestRollbackLeavesLatestAndReusesPosition(t *testing.T) {
	a := startAssembly(t, sqliteSpec(
		changelog.Stream{Name: "s"},
		changelog.Stream{Name: "fresh"},
	))
	rec := changelog.Record{Kind: "k"}
	first := appendOne(t, a.database, a.log, "s", rec)
	if first != 1 {
		t.Fatalf("the first position is %d, want 1", first)
	}
	rolled := errors.New("roll this append back")
	err := a.database.DB().WithContext(t.Context()).Transaction(func(tx *gorm.DB) error {
		pos, appendErr := a.log.Append(tx, "s", rec)
		if appendErr != nil {
			return appendErr
		}
		if pos != 2 {
			t.Errorf("the rolled-back append got position %d, want 2", pos)
		}
		return rolled
	})
	if !errors.Is(err, rolled) {
		t.Fatalf("the rolled-back transaction returned %v, want its own error", err)
	}
	if latest, latestErr := a.log.Latest(a.database.DB(), "s"); latestErr != nil || latest != 1 {
		t.Errorf("Latest after the rollback is %d, %v, want 1, nil", latest, latestErr)
	}
	if pos := appendOne(t, a.database, a.log, "s", rec); pos != 2 {
		t.Errorf("the append after the rollback got position %d, want 2", pos)
	}
	page := readPage(t, a.database, a.log, "s", 0, 10)
	if len(page.Entries) != 2 || page.Entries[0].Position != 1 || page.Entries[1].Position != 2 {
		t.Errorf("read after the rollback returned positions %v, want 1 and 2", positionsOf(page.Entries))
	}

	err = a.database.DB().WithContext(t.Context()).Transaction(func(tx *gorm.DB) error {
		if _, appendErr := a.log.Append(tx, "fresh", rec); appendErr != nil {
			return appendErr
		}
		return rolled
	})
	if !errors.Is(err, rolled) {
		t.Fatalf("the fresh stream's rolled-back transaction returned %v", err)
	}
	if latest, latestErr := a.log.Latest(a.database.DB(), "fresh"); latestErr != nil || latest != 0 {
		t.Errorf("Latest of the fresh stream after rollback is %d, %v, want 0, nil", latest, latestErr)
	}
	if pos := appendOne(t, a.database, a.log, "fresh", rec); pos != 1 {
		t.Errorf("the fresh stream's first committed position is %d, want 1", pos)
	}
}

func positionsOf(entries []changelog.Entry) []int64 {
	out := make([]int64, 0, len(entries))
	for _, entry := range entries {
		out = append(out, entry.Position)
	}
	return out
}

// TestReadPagingAndArguments covers Read's paging fields, limit cap, negative after and validation.
func TestReadPagingAndArguments(t *testing.T) {
	a := startAssembly(t, sqliteSpec(
		changelog.Stream{Name: "s"},
		changelog.Stream{Name: "cap"},
		changelog.Stream{Name: "empty"},
	))
	first := appendOne(t, a.database, a.log, "s", changelog.Record{
		Kind: "order.placed", Key: "o1", Tenant: "acme", Data: json.RawMessage(`{"n":1}`),
	})
	second := appendOne(t, a.database, a.log, "s", changelog.Record{
		Kind: "order.paid", Key: "o2", Tenant: "acme", Data: json.RawMessage(`{"n":2}`),
	})
	third := appendOne(t, a.database, a.log, "s", changelog.Record{
		Kind: "order.shipped", Key: "o3", Tenant: "beta", Data: json.RawMessage(`{"n":3}`),
	})
	if first != 1 || second != 2 || third != 3 {
		t.Fatalf("appended positions are %d, %d, %d, want 1, 2, 3", first, second, third)
	}

	page := readPage(t, a.database, a.log, "s", 0, 2)
	if len(page.Entries) != 2 || page.Next != 2 || !page.More || page.Floor != 1 {
		t.Fatalf("first page is entries %v Next %d More %v Floor %d, want [1 2] 2 true 1",
			positionsOf(page.Entries), page.Next, page.More, page.Floor)
	}
	entry := page.Entries[0]
	if entry.Stream != "s" || entry.Kind != "order.placed" || entry.Key != "o1" ||
		entry.Tenant != "acme" || string(entry.Data) != `{"n":1}` {
		t.Errorf("the first entry came back as %+v, want the appended fields", entry)
	}
	if entry.At.IsZero() || entry.At.Location() != time.UTC {
		t.Errorf("the entry's At is %v, want a nonzero UTC instant", entry.At)
	}
	if now := time.Now(); entry.At.Before(now.Add(-time.Minute)) || entry.At.After(now.Add(time.Minute)) {
		t.Errorf("the entry's At is %v, far from the current time %v", entry.At, now)
	}
	page = readPage(t, a.database, a.log, "s", 2, 2)
	if len(page.Entries) != 1 || page.Entries[0].Position != 3 || page.Next != 3 || page.More || page.Floor != 1 {
		t.Fatalf("second page is entries %v Next %d More %v Floor %d, want [3] 3 false 1",
			positionsOf(page.Entries), page.Next, page.More, page.Floor)
	}
	page = readPage(t, a.database, a.log, "s", 3, 2)
	if len(page.Entries) != 0 || page.Next != 3 || page.More || page.Floor != 1 {
		t.Fatalf("page after the last entry is entries %v Next %d More %v Floor %d, want [] 3 false 1",
			positionsOf(page.Entries), page.Next, page.More, page.Floor)
	}

	bad, err := a.log.Read(a.database.DB(), "s", 0, 0)
	if err == nil {
		t.Fatal("Read with limit 0 returned no error")
	}
	if len(bad.Entries) != 0 || bad.Next != 0 || bad.More || bad.Floor != 0 {
		t.Errorf("Read with limit 0 returned page %+v, want the zero Page", bad)
	}
	assertPlainError(t, err, "Read with limit 0")

	page = readPage(t, a.database, a.log, "s", -1, 10)
	if len(page.Entries) != 3 || page.Entries[0].Position != 1 || page.Next != 3 || page.More || page.Floor != 1 {
		t.Errorf("Read after -1 returned entries %v Next %d More %v Floor %d, want [1 2 3] 3 false 1",
			positionsOf(page.Entries), page.Next, page.More, page.Floor)
	}
	page = readPage(t, a.database, a.log, "empty", -1, 10)
	if len(page.Entries) != 0 || page.Next != 0 || page.More || page.Floor != 1 {
		t.Errorf("empty Read after -1 returned entries %v Next %d More %v Floor %d, want [] 0 false 1",
			positionsOf(page.Entries), page.Next, page.More, page.Floor)
	}

	err = a.database.DB().WithContext(t.Context()).Transaction(func(tx *gorm.DB) error {
		for i := 1; i <= 1005; i++ {
			if execErr := tx.Exec(`INSERT INTO `+entriesTable+` (stream, pos, kind, entry_key, tenant, data, at_ms) `+
				`VALUES (?, ?, ?, ?, ?, ?, ?)`, "cap", i, "k", "key", "", "{}", time.Now().UnixMilli()).Error; execErr != nil {
				return execErr
			}
		}
		return tx.Exec(`INSERT INTO `+streamsTable+` (stream, last) VALUES (?, ?)`, "cap", 1005).Error
	})
	if err != nil {
		t.Fatalf("seeding the capped stream: %v", err)
	}
	page = readPage(t, a.database, a.log, "cap", 0, 5000)
	if len(page.Entries) != 1000 || page.Entries[0].Position != 1 || page.Entries[999].Position != 1000 ||
		page.Next != 1000 || !page.More || page.Floor != 1 {
		t.Errorf("Read with limit 5000 returned %d entries from %d to %d, Next %d, More %v, Floor %d; "+
			"want 1000 entries 1..1000, Next 1000, More true, Floor 1", len(page.Entries),
			firstPosition(page.Entries), lastPosition(page.Entries), page.Next, page.More, page.Floor)
	}
	page = readPage(t, a.database, a.log, "cap", 1000, 5000)
	if len(page.Entries) != 5 || page.Entries[0].Position != 1001 || page.Next != 1005 || page.More ||
		page.Floor != 1 {
		t.Errorf("Read after position 1000 returned entries %v Next %d More %v Floor %d, want [1001..1005] "+
			"1005 false 1", positionsOf(page.Entries), page.Next, page.More, page.Floor)
	}
	page = readPage(t, a.database, a.log, "cap", 5000, 10)
	if len(page.Entries) != 0 || page.Next != 5000 || page.More || page.Floor != 1 {
		t.Errorf("Read after a position past Latest returned entries %v Next %d More %v Floor %d, want "+
			"[] 5000 false 1", positionsOf(page.Entries), page.Next, page.More, page.Floor)
	}
}

func firstPosition(entries []changelog.Entry) int64 {
	if len(entries) == 0 {
		return 0
	}
	return entries[0].Position
}

func lastPosition(entries []changelog.Entry) int64 {
	if len(entries) == 0 {
		return 0
	}
	return entries[len(entries)-1].Position
}

// TestFloorAndBeforeFloor checks the retained floor and ErrBeforeFloor answers.
func TestFloorAndBeforeFloor(t *testing.T) {
	a := startAssembly(t, sqliteSpec(
		changelog.Stream{Name: "s"},
		changelog.Stream{Name: "fresh"},
	))
	rec := changelog.Record{Kind: "k"}

	page := readPage(t, a.database, a.log, "fresh", 0, 10)
	if page.Floor != 1 || page.Next != 0 || len(page.Entries) != 0 {
		t.Fatalf("Read of a never-appended stream gave Floor %d Next %d entries %d, want 1 0 0",
			page.Floor, page.Next, len(page.Entries))
	}
	page = readPage(t, a.database, a.log, "fresh", 0, 10)
	if page.Floor != 1 {
		t.Fatalf("Read(after = Floor-1) of a fresh stream gave Floor %d, want 1", page.Floor)
	}

	for i := 0; i < 3; i++ {
		appendOne(t, a.database, a.log, "s", rec)
	}
	if err := a.database.DB().WithContext(t.Context()).
		Exec(`DELETE FROM `+entriesTable+` WHERE stream = ? AND pos < ?`, "s", 3).Error; err != nil {
		t.Fatalf("deleting the stream's prefix: %v", err)
	}
	page, err := a.log.Read(a.database.DB(), "s", 1, 10)
	if !errors.Is(err, changelog.ErrBeforeFloor) {
		t.Fatalf("Read(after=1) after deleting positions 1 and 2 gave %v, want ErrBeforeFloor", err)
	}
	if page.Floor != 3 || page.Next != 0 || page.More || len(page.Entries) != 0 {
		t.Errorf("ErrBeforeFloor page is %+v, want only Floor 3 set", page)
	}
	page = readPage(t, a.database, a.log, "s", 2, 10)
	if page.Floor != 3 || len(page.Entries) != 1 || page.Entries[0].Position != 3 || page.Next != 3 ||
		page.More {
		t.Errorf("Read(after=Floor-1) returned entries %v Next %d More %v Floor %d, want [3] 3 false 3",
			positionsOf(page.Entries), page.Next, page.More, page.Floor)
	}
	if deleteErr := a.database.DB().WithContext(t.Context()).
		Exec(`DELETE FROM `+entriesTable+` WHERE stream = ?`, "s").Error; deleteErr != nil {
		t.Fatalf("deleting the remaining entries: %v", deleteErr)
	}
	page, err = a.log.Read(a.database.DB(), "s", 2, 10)
	if !errors.Is(err, changelog.ErrBeforeFloor) {
		t.Fatalf("Read(after=2) after deleting every entry gave %v, want ErrBeforeFloor", err)
	}
	if page.Floor != 4 || page.Next != 0 || page.More || len(page.Entries) != 0 {
		t.Errorf("ErrBeforeFloor page after deleting everything is %+v, want only Floor 4 set", page)
	}
	page = readPage(t, a.database, a.log, "s", 3, 10)
	if page.Floor != 4 || page.Next != 3 || page.More || len(page.Entries) != 0 {
		t.Errorf("Read(after=Floor-1=3) returned entries %v Next %d More %v Floor %d, want [] 3 false 4",
			positionsOf(page.Entries), page.Next, page.More, page.Floor)
	}
}

// TestReadDetectsAGapBetweenItsStatements checks the floor is re-read when a sweep lands between its queries.
func TestReadDetectsAGapBetweenItsStatements(t *testing.T) {
	a := startAssembly(t, sqliteSpec(changelog.Stream{Name: "s"}))
	rec := changelog.Record{Kind: "k"}
	for i := 0; i < 3; i++ {
		appendOne(t, a.database, a.log, "s", rec)
	}
	store := a.log.(*store)
	var hookErr error
	store.beforeReadEntries = func() {
		hookErr = a.database.DB().Exec(
			`DELETE FROM `+entriesTable+` WHERE stream = ? AND pos < ?`, "s", 3).Error
	}
	defer func() { store.beforeReadEntries = nil }()
	page, err := a.log.Read(a.database.DB(), "s", 0, 10)
	if hookErr != nil {
		t.Fatalf("the test hook deleting the prefix: %v", hookErr)
	}
	if !errors.Is(err, changelog.ErrBeforeFloor) {
		t.Fatalf("Read across a sweep that removed the prefix gave %v, want ErrBeforeFloor", err)
	}
	if page.Floor != 3 || page.Next != 0 || page.More || len(page.Entries) != 0 {
		t.Errorf("the gap answer is %+v, want only Floor 3 set", page)
	}
}

// TestDataValidationAndEntryShape covers Record.Data handling and the fields returned by Read.
func TestDataValidationAndEntryShape(t *testing.T) {
	a := startAssembly(t, sqliteSpec(changelog.Stream{Name: "s"}))

	for _, empty := range []json.RawMessage{nil, {}} {
		pos := appendOne(t, a.database, a.log, "s", changelog.Record{Kind: "empty.data", Data: empty})
		page := readPage(t, a.database, a.log, "s", pos-1, 1)
		if len(page.Entries) != 1 || string(page.Entries[0].Data) != "{}" {
			t.Errorf("empty Data read back as %+v, want {}", page.Entries)
		}
	}

	object := json.RawMessage(` {"amount": 9007199254740993, "note": "x"} `)
	pos := appendOne(t, a.database, a.log, "s", changelog.Record{
		Kind: "object", Key: "k1", Tenant: "t1", Data: object,
	})
	page := readPage(t, a.database, a.log, "s", pos-1, 1)
	if len(page.Entries) != 1 {
		t.Fatalf("reading the object entry returned %d entries, want 1", len(page.Entries))
	}
	entry := page.Entries[0]
	if string(entry.Data) != string(object) || entry.Kind != "object" || entry.Key != "k1" ||
		entry.Tenant != "t1" {
		t.Errorf("the object entry came back as %+v, want the appended fields and data %q", entry, object)
	}

	before, err := a.log.Latest(a.database.DB(), "s")
	if err != nil {
		t.Fatalf("reading Latest before invalid Data: %v", err)
	}
	for _, invalid := range []string{`{`, `[]`, `"text"`, `42`, `null`, `true`} {
		refusal := a.database.DB().WithContext(t.Context()).Transaction(func(tx *gorm.DB) error {
			_, appendErr := a.log.Append(tx, "s", changelog.Record{
				Kind: "bad.kind", Data: json.RawMessage(invalid),
			})
			return appendErr
		})
		if refusal == nil {
			t.Errorf("Data %s was accepted, want a refusal", invalid)
			continue
		}
		assertPlainError(t, refusal, "Append with Data "+invalid)
		if !containsAll(refusal.Error(), "s", "bad.kind") {
			t.Errorf("the refusal %q does not name the stream and kind", refusal)
		}
	}
	after, err := a.log.Latest(a.database.DB(), "s")
	if err != nil {
		t.Fatalf("reading Latest after invalid Data: %v", err)
	}
	if after != before {
		t.Errorf("Latest moved from %d to %d across refused appends, want it unchanged", before, after)
	}
}

// TestChangedClosesAfterACommittedAppendOnSQLite checks the watcher wakes on commit and not on rollback.
func TestChangedClosesAfterACommittedAppendOnSQLite(t *testing.T) {
	spec := sqliteSpec(changelog.Stream{Name: "s"})
	spec.changelog = map[string]any{
		"poll-interval": "1h",
		"retire-every":  "1h",
	}
	a := startAssembly(t, spec)
	rec := changelog.Record{Kind: "k"}

	ch := a.log.Changed("s")
	waitOpen(t, ch, 50*time.Millisecond, "Changed before any append")
	appendOne(t, a.database, a.log, "s", rec)
	waitClosed(t, ch, "Changed after a committed append")

	next := a.log.Changed("s")
	waitOpen(t, next, 20*time.Millisecond, "the fresh Changed channel")
	rolled := errors.New("roll back this append")
	err := a.database.DB().WithContext(t.Context()).Transaction(func(tx *gorm.DB) error {
		if _, err := a.log.Append(tx, "s", rec); err != nil {
			return err
		}
		return rolled
	})
	if !errors.Is(err, rolled) {
		t.Fatalf("the rolled-back append returned %v", err)
	}
	waitOpen(t, next, 150*time.Millisecond, "Changed after a rolled-back append")
	appendOne(t, a.database, a.log, "s", rec)
	waitClosed(t, next, "Changed after the next committed append")
}

// TestChangedClosesThroughThePollForAnotherAssembliesAppend checks polling wakes a second assembly.
func TestChangedClosesThroughThePollForAnotherAssembliesAppend(t *testing.T) {
	dsn := filepath.Join(t.TempDir(), "changelog.db")
	spec := sqliteSpec(changelog.Stream{Name: "s"})
	spec.dsn = dsn
	spec.changelog = map[string]any{
		"poll-interval": "25ms",
		"retire-every":  "1h",
	}
	a := startAssembly(t, spec)
	b := startAssembly(t, spec)

	ch := b.log.Changed("s")
	appendOne(t, a.database, a.log, "s", changelog.Record{Kind: "k"})
	waitClosed(t, ch, "Changed on the second assembly after the first committed an append")
}

// TestFailedAppendLeavesNoGap makes the insert at position 2 fail, commits anyway and checks that
// the counter rolled back and Read(after=1) returns an empty page without ErrBeforeFloor.
func TestFailedAppendLeavesNoGap(t *testing.T) {
	a := startAssembly(t, sqliteSpec(changelog.Stream{Name: "s"}))
	rec := changelog.Record{Kind: "k"}
	if pos := appendOne(t, a.database, a.log, "s", rec); pos != 1 {
		t.Fatalf("the first append got position %d, want 1", pos)
	}
	trigger := `CREATE TRIGGER fail_position_two BEFORE INSERT ON ` + entriesTable + `
		WHEN NEW.stream = 's' AND NEW.pos = 2
		BEGIN SELECT RAISE(ABORT, 'position two fails'); END`
	if err := a.database.DB().WithContext(t.Context()).Exec(trigger).Error; err != nil {
		t.Fatalf("creating the trigger that refuses position 2: %v", err)
	}

	tx := a.database.DB().WithContext(t.Context()).Begin()
	if tx.Error != nil {
		t.Fatalf("beginning the appending transaction: %v", tx.Error)
	}
	if pos, err := a.log.Append(tx, "s", rec); err == nil {
		t.Fatalf("Append with its insert refused returned position %d and no error", pos)
	}
	if err := tx.Commit().Error; err != nil {
		t.Fatalf("committing after ignoring the append error: %v", err)
	}

	latest, err := a.log.Latest(a.database.DB(), "s")
	if err != nil || latest != 1 {
		t.Errorf("Latest after the failed append is %d, %v, want 1, nil", latest, err)
	}
	page, err := a.log.Read(a.database.DB(), "s", 1, 10)
	if err != nil {
		t.Fatalf("Read(after=1) after the failed append returned %v, want an empty page", err)
	}
	if len(page.Entries) != 0 || page.Next != 1 || page.More || page.Floor != 1 {
		t.Errorf("Read(after=1) after the failed append returned entries %v Next %d More %v Floor %d, "+
			"want [] 1 false 1", positionsOf(page.Entries), page.Next, page.More, page.Floor)
	}

	if err := a.database.DB().WithContext(t.Context()).Exec(`DROP TRIGGER fail_position_two`).Error; err != nil {
		t.Fatalf("dropping the trigger: %v", err)
	}
	if pos := appendOne(t, a.database, a.log, "s", rec); pos != 2 {
		t.Errorf("the append after the failure got position %d, want 2", pos)
	}
}

// TestOwnTransactionSeesItsAppends checks Latest, Read and More inside the appending transaction,
// on the default pool and on a one-connection pool.
func TestOwnTransactionSeesItsAppends(t *testing.T) {
	for _, tc := range []struct {
		name    string
		dbItems map[string]any
	}{
		{"default pool", nil},
		{"one connection", map[string]any{"max-open-conns": 1, "max-idle-conns": 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := sqliteSpec(changelog.Stream{Name: "s"})
			spec.dbItems = tc.dbItems
			spec.changelog = map[string]any{"poll-interval": "1h", "retire-every": "1h"}
			a := startAssembly(t, spec)
			rec := changelog.Record{Kind: "k"}

			err := a.database.DB().WithContext(t.Context()).Transaction(func(tx *gorm.DB) error {
				pos, appendErr := a.log.Append(tx, "s", rec)
				if appendErr != nil {
					return appendErr
				}
				if pos != 1 {
					t.Errorf("the first append in the transaction got position %d, want 1", pos)
				}
				if latest, latestErr := a.log.Latest(tx, "s"); latestErr != nil || latest != 1 {
					t.Errorf("Latest inside the appending transaction is %d, %v, want 1, nil",
						latest, latestErr)
				}
				page, readErr := a.log.Read(tx, "s", 0, 10)
				if readErr != nil {
					return readErr
				}
				if len(page.Entries) != 1 || page.Entries[0].Position != 1 || page.Next != 1 ||
					page.More || page.Floor != 1 {
					t.Errorf("Read inside the transaction returned entries %v Next %d More %v Floor %d, "+
						"want [1] 1 false 1", positionsOf(page.Entries), page.Next, page.More, page.Floor)
				}

				pos, appendErr = a.log.Append(tx, "s", rec)
				if appendErr != nil {
					return appendErr
				}
				if pos != 2 {
					t.Errorf("the second append in the transaction got position %d, want 2", pos)
				}
				if latest, latestErr := a.log.Latest(tx, "s"); latestErr != nil || latest != 2 {
					t.Errorf("Latest after two appends in the transaction is %d, %v, want 2, nil",
						latest, latestErr)
				}
				first, readErr := a.log.Read(tx, "s", 0, 1)
				if readErr != nil {
					return readErr
				}
				if len(first.Entries) != 1 || first.Entries[0].Position != 1 || first.Next != 1 ||
					!first.More || first.Floor != 1 {
					t.Errorf("the first page inside the transaction returned entries %v Next %d More %v "+
						"Floor %d, want [1] 1 true 1", positionsOf(first.Entries), first.Next, first.More,
						first.Floor)
				}
				second, readErr := a.log.Read(tx, "s", 1, 1)
				if readErr != nil {
					return readErr
				}
				if len(second.Entries) != 1 || second.Entries[0].Position != 2 || second.Next != 2 ||
					second.More || second.Floor != 1 {
					t.Errorf("the second page inside the transaction returned entries %v Next %d More %v "+
						"Floor %d, want [2] 2 false 1", positionsOf(second.Entries), second.Next,
						second.More, second.Floor)
				}
				return nil
			})
			if err != nil {
				t.Fatalf("the appending transaction: %v", err)
			}
		})
	}
}

// TestReadAndLatestAcceptAConnectionSession checks db.Connection's pinned session is accepted as
// the delivered pool while another pool's session is still refused.
func TestReadAndLatestAcceptAConnectionSession(t *testing.T) {
	dsn := filepath.Join(t.TempDir(), "changelog.db")
	spec := sqliteSpec(changelog.Stream{Name: "s"})
	spec.dsn = dsn
	spec.changelog = map[string]any{"poll-interval": "1h", "retire-every": "1h"}
	a := startAssembly(t, spec)
	b := startAssembly(t, spec)
	appendOne(t, a.database, a.log, "s", changelog.Record{Kind: "k"})

	err := speeddb.Connection(t.Context(), a.database.DB(), time.Second, func(session *gorm.DB) error {
		latest, latestErr := a.log.Latest(session, "s")
		if latestErr != nil {
			t.Errorf("Latest via db.Connection returned %v, want success", latestErr)
		} else if latest != 1 {
			t.Errorf("Latest via db.Connection returned %d, want 1", latest)
		}
		page, readErr := a.log.Read(session, "s", 0, 10)
		if readErr != nil {
			t.Errorf("Read via db.Connection returned %v, want success", readErr)
		} else if len(page.Entries) != 1 || page.Entries[0].Position != 1 {
			t.Errorf("Read via db.Connection returned entries %v, want [1]", positionsOf(page.Entries))
		}
		return nil
	})
	if err != nil {
		t.Fatalf("running through db.Connection on the delivered pool: %v", err)
	}

	err = speeddb.Connection(t.Context(), b.database.DB(), time.Second, func(session *gorm.DB) error {
		if _, latestErr := a.log.Latest(session, "s"); !errors.Is(latestErr, changelog.ErrOtherDatabase) {
			t.Errorf("Latest via another pool's db.Connection returned %v, want ErrOtherDatabase", latestErr)
		}
		if _, readErr := a.log.Read(session, "s", 0, 10); !errors.Is(readErr, changelog.ErrOtherDatabase) {
			t.Errorf("Read via another pool's db.Connection returned %v, want ErrOtherDatabase", readErr)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("running through db.Connection on another pool: %v", err)
	}
}

// TestInvalidTextIsRefused checks Kind, Key, Tenant and a consumer name reject NUL and invalid UTF-8.
func TestInvalidTextIsRefused(t *testing.T) {
	a := startAssembly(t, sqliteSpec(changelog.Stream{Name: "s"}))
	assertInvalidTextIsRefused(t, a)
}
