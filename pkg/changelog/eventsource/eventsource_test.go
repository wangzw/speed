package eventsource_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/vislake/speed/pkg/changelog"
	"github.com/vislake/speed/pkg/changelog/eventsource"
	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/db/sqlite"
	"github.com/vislake/speed/pkg/mcp/events"
)

func baseTime() time.Time {
	return time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
}

func entryAt(position int64, at time.Time, key string) changelog.Entry {
	return changelog.Entry{Stream: "changes", Position: position, Key: key, At: at}
}

func openTestDB(t *testing.T, maxOpenConns int) *gorm.DB {
	t.Helper()
	handle, err := gorm.Open(sqlite.Dialector(filepath.Join(t.TempDir(), "eventsource.db")),
		&gorm.Config{Logger: logger.Discard})
	if err != nil {
		t.Fatalf("opening the SQLite handle: %v", err)
	}
	pool, err := handle.DB()
	if err != nil {
		t.Fatalf("reaching the SQLite pool: %v", err)
	}
	if maxOpenConns > 0 {
		pool.SetMaxOpenConns(maxOpenConns)
	}
	t.Cleanup(func() {
		if err := pool.Close(); err != nil {
			t.Errorf("closing the SQLite pool: %v", err)
		}
	})
	return handle
}

type recordingPool struct {
	*sql.DB
	mu      sync.Mutex
	options []*sql.TxOptions
}

func (p *recordingPool) GetDBConn() (*sql.DB, error) { return p.DB, nil }

func (p *recordingPool) BeginTx(ctx context.Context, opts *sql.TxOptions) (*sql.Tx, error) {
	var copied *sql.TxOptions
	if opts != nil {
		value := *opts
		copied = &value
	}
	p.mu.Lock()
	p.options = append(p.options, copied)
	p.mu.Unlock()
	return p.DB.BeginTx(ctx, opts)
}

func (p *recordingPool) snapshot() []*sql.TxOptions {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]*sql.TxOptions(nil), p.options...)
}

func recordTransactions(t *testing.T, db *gorm.DB) *recordingPool {
	t.Helper()
	pool, err := db.DB()
	if err != nil {
		t.Fatalf("reaching the SQLite pool: %v", err)
	}
	recorder := &recordingPool{DB: pool}
	db.ConnPool = recorder
	db.Statement.ConnPool = recorder
	return recorder
}

func openStream(t *testing.T, db *gorm.DB, log changelog.Log, pageSize int, match eventsource.Match) events.Stream {
	t.Helper()
	source, err := eventsource.New(eventsource.Options{
		Log:      log,
		DB:       db,
		Stream:   "changes",
		PageSize: pageSize,
		Open: func(context.Context, events.Caller, json.RawMessage) (eventsource.Subscription, error) {
			return eventsource.Subscription{Match: match}, nil
		},
	})
	if err != nil {
		t.Fatalf("eventsource.New: %v", err)
	}
	stream, err := source.Open(t.Context(), events.Caller{Account: "alice", Tenant: "acme"}, json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("Source.Open: %v", err)
	}
	return stream
}

func showKey(_ context.Context, e changelog.Entry) (eventsource.Item, bool, error) {
	return eventsource.Item{Payload: e.Key}, true, nil
}

func hideAll(context.Context, changelog.Entry) (eventsource.Item, bool, error) {
	return eventsource.Item{}, false, nil
}

// fakeLog is an in-package test double of changelog.Log. It answers from
// entries in memory, honours the log's floor and limit rules, and records the
// transactions and contexts of every call so tests can hold the adapter to the
// source contract. When db is set, each call also touches that database inside
// the transaction it was given.
type fakeLog struct {
	mu             sync.Mutex
	db             *gorm.DB
	entries        []changelog.Entry
	floor          int64
	latestValue    int64
	hasLatest      bool
	readErr        error
	latestErr      error
	readCalls      int
	latestCalls    int
	onRead         func(call int) // called before the call answers, with mu held
	readLimits     []int
	readAfters     []int64
	readStreams    []string
	latestStreams  []string
	changedCalls   int
	changedStreams []string
	changedChans   []chan struct{}
	txConns        []any
	contexts       []context.Context
}

func (f *fakeLog) Append(*gorm.DB, string, changelog.Record) (int64, error) {
	return 0, errors.New("fakeLog.Append is not used by the adapter")
}

func (f *fakeLog) recordLocked(tx *gorm.DB) error {
	if tx == nil {
		return changelog.ErrNoTransaction
	}
	conn := tx.Statement.ConnPool
	if _, ok := conn.(*sql.Tx); !ok {
		return errors.New("fakeLog: the session is not in a transaction")
	}
	f.txConns = append(f.txConns, conn)
	f.contexts = append(f.contexts, tx.Statement.Context)
	if f.db != nil {
		var one int
		if err := tx.Raw("SELECT 1").Scan(&one).Error; err != nil {
			return err
		}
	}
	return nil
}

func (f *fakeLog) floorValue() int64 {
	if f.floor > 0 {
		return f.floor
	}
	return 1
}

func (f *fakeLog) latestLocked() int64 {
	if f.hasLatest {
		return f.latestValue
	}
	var latest int64
	for _, e := range f.entries {
		if e.Position > latest {
			latest = e.Position
		}
	}
	return latest
}

func (f *fakeLog) Read(tx *gorm.DB, stream string, after int64, limit int) (changelog.Page, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.readCalls++
	f.readLimits = append(f.readLimits, limit)
	f.readAfters = append(f.readAfters, after)
	f.readStreams = append(f.readStreams, stream)
	if f.onRead != nil {
		f.onRead(f.readCalls)
	}
	if err := f.recordLocked(tx); err != nil {
		return changelog.Page{}, err
	}
	if f.readErr != nil {
		return changelog.Page{}, f.readErr
	}
	floor := f.floorValue()
	readAfter := after
	if readAfter < 0 {
		readAfter = 0
	}
	if readAfter < floor-1 {
		return changelog.Page{Floor: floor}, fmt.Errorf("fakeLog: %w", changelog.ErrBeforeFloor)
	}
	if limit < 1 {
		return changelog.Page{}, errors.New("fakeLog: limit below 1")
	}
	if limit > 1000 {
		limit = 1000
	}
	var candidates []changelog.Entry
	for _, e := range f.entries {
		if e.Position > readAfter {
			candidates = append(candidates, e)
		}
	}
	more := len(candidates) > limit
	selected := candidates
	if more {
		selected = candidates[:limit]
	}
	next := readAfter
	if len(selected) > 0 {
		next = selected[len(selected)-1].Position
	}
	return changelog.Page{Entries: selected, Next: next, More: more, Floor: floor}, nil
}

func (f *fakeLog) Latest(tx *gorm.DB, stream string) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.latestCalls++
	f.latestStreams = append(f.latestStreams, stream)
	if err := f.recordLocked(tx); err != nil {
		return 0, err
	}
	if f.latestErr != nil {
		return 0, f.latestErr
	}
	return f.latestLocked(), nil
}

func (f *fakeLog) Changed(stream string) <-chan struct{} {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.changedCalls++
	f.changedStreams = append(f.changedStreams, stream)
	ch := make(chan struct{})
	f.changedChans = append(f.changedChans, ch)
	return ch
}

func (f *fakeLog) snapshotReads() (calls int, limits []int, afters []int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.readCalls, append([]int(nil), f.readLimits...), append([]int64(nil), f.readAfters...)
}

// TestNewRefusesInvalidOptions checks that New refuses each invalid option
// with a plain error and accepts the boundary page sizes.
func TestNewRefusesInvalidOptions(t *testing.T) {
	db := openTestDB(t, 0)
	log := &fakeLog{}
	open := func(context.Context, events.Caller, json.RawMessage) (eventsource.Subscription, error) {
		return eventsource.Subscription{Match: showKey}, nil
	}
	base := eventsource.Options{Log: log, DB: db, Stream: "changes", Open: open}
	cases := []struct {
		name   string
		mutate func(*eventsource.Options)
	}{
		{"nil log", func(o *eventsource.Options) { o.Log = nil }},
		{"nil database", func(o *eventsource.Options) { o.DB = nil }},
		{"empty stream", func(o *eventsource.Options) { o.Stream = "" }},
		{"nil open", func(o *eventsource.Options) { o.Open = nil }},
		{"negative page size", func(o *eventsource.Options) { o.PageSize = -1 }},
		{"page size above 1000", func(o *eventsource.Options) { o.PageSize = 1001 }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			options := base
			tc.mutate(&options)
			source, err := eventsource.New(options)
			if err == nil {
				t.Fatalf("New accepted %s", tc.name)
			}
			if source != nil {
				t.Errorf("New returned a source alongside error %v", err)
			}
			if errors.Is(err, events.ErrEnded) || errors.Is(err, events.ErrInvalidArguments) {
				t.Errorf("New's error %v matches an events sentinel, want a plain error", err)
			}
		})
	}
	for _, size := range []int{0, 1000} {
		options := base
		options.PageSize = size
		if _, err := eventsource.New(options); err != nil {
			t.Errorf("New with PageSize %d: %v", size, err)
		}
	}
}

// TestPageSizeDefaultsToOneHundred checks that the page size defaults to 100
// and reaches Log.Read unchanged when set.
func TestPageSizeDefaultsToOneHundred(t *testing.T) {
	cases := []struct {
		name     string
		pageSize int
		want     int
	}{
		{"default", 0, 100},
		{"explicit", 7, 7},
		{"upper bound", 1000, 1000},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db := openTestDB(t, 0)
			fake := &fakeLog{}
			stream := openStream(t, db, fake, tc.pageSize, hideAll)
			if _, err := stream.Read(t.Context(), "0", time.Time{}); err != nil {
				t.Fatalf("Read: %v", err)
			}
			_, limits, _ := fake.snapshotReads()
			if len(limits) != 1 || limits[0] != tc.want {
				t.Fatalf("Log.Read limits = %v, want [%d]", limits, tc.want)
			}
		})
	}
}

// TestLatestReturnsLogLatest checks that Latest returns Log.Latest as a
// decimal string for the configured stream.
func TestLatestReturnsLogLatest(t *testing.T) {
	cases := []struct {
		name string
		fake *fakeLog
		want string
	}{
		{"empty stream", &fakeLog{}, "0"},
		{"non-empty stream", &fakeLog{entries: []changelog.Entry{
			entryAt(2, baseTime(), "two"),
			entryAt(5, baseTime(), "five"),
		}}, "5"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db := openTestDB(t, 0)
			stream := openStream(t, db, tc.fake, 0, showKey)
			got, err := stream.Latest(t.Context())
			if err != nil {
				t.Fatalf("Latest: %v", err)
			}
			if got != tc.want {
				t.Errorf("Latest = %q, want %q", got, tc.want)
			}
			tc.fake.mu.Lock()
			streams := append([]string(nil), tc.fake.latestStreams...)
			tc.fake.mu.Unlock()
			if len(streams) != 1 || streams[0] != "changes" {
				t.Errorf("Log.Latest streams = %v, want [changes]", streams)
			}
		})
	}
}

// TestCanonicalCursorsAreDecimalPositions checks that Read advances through
// canonical decimal positions and answers an empty page at the end.
func TestCanonicalCursorsAreDecimalPositions(t *testing.T) {
	db := openTestDB(t, 0)
	at := baseTime()
	fake := &fakeLog{entries: []changelog.Entry{
		entryAt(1, at, "one"),
		entryAt(2, at, "two"),
	}}
	stream := openStream(t, db, fake, 0, showKey)

	page, err := stream.Read(t.Context(), "0", time.Time{})
	if err != nil {
		t.Fatalf("Read(0): %v", err)
	}
	if page.Truncated || page.More || page.Cursor != "2" || len(page.Events) != 2 {
		t.Fatalf("Read(0) = %+v, want two events, cursor 2, not truncated or more", page)
	}
	if page.Events[0].Cursor != "1" || page.Events[1].Cursor != "2" {
		t.Errorf("event cursors = %q, %q, want 1 and 2", page.Events[0].Cursor, page.Events[1].Cursor)
	}

	page, err = stream.Read(t.Context(), "1", time.Time{})
	if err != nil {
		t.Fatalf("Read(1): %v", err)
	}
	if page.Truncated || page.More || page.Cursor != "2" || len(page.Events) != 1 || page.Events[0].Cursor != "2" {
		t.Errorf("Read(1) = %+v, want the event at position 2 only", page)
	}

	page, err = stream.Read(t.Context(), "2", time.Time{})
	if err != nil {
		t.Fatalf("Read(2): %v", err)
	}
	if page.Truncated || page.More || page.Cursor != "2" || len(page.Events) != 0 {
		t.Errorf("Read(2) = %+v, want an empty page with cursor 2", page)
	}
}

// TestNonCanonicalCursorsAreUnknown checks that non-canonical cursors truncate
// at Floor-1 without calling Match.
func TestNonCanonicalCursorsAreUnknown(t *testing.T) {
	db := openTestDB(t, 0)
	fake := &fakeLog{
		floor:   3,
		entries: []changelog.Entry{entryAt(3, baseTime(), "three")},
	}
	matchCalls := 0
	match := func(context.Context, changelog.Entry) (eventsource.Item, bool, error) {
		matchCalls++
		return eventsource.Item{}, true, nil
	}
	stream := openStream(t, db, fake, 0, match)
	cursors := []string{"", "00", "01", "+1", "-1", " 1", "1 ", "1.0", "abc", "9223372036854775808"}
	for _, cursor := range cursors {
		page, err := stream.Read(t.Context(), cursor, time.Time{})
		if err != nil {
			t.Fatalf("Read(%q): %v", cursor, err)
		}
		if !page.Truncated || len(page.Events) != 0 || page.Cursor != "2" {
			t.Errorf("Read(%q) = %+v, want truncated page with no events and cursor 2", cursor, page)
		}
		if page.Cursor == cursor {
			t.Errorf("Read(%q) returned the given cursor on a truncated page", cursor)
		}
	}
	if matchCalls != 0 {
		t.Errorf("Match called %d times for unknown cursors, want 0", matchCalls)
	}
}

// TestUnknownExpiredAndAheadPositionsTruncateAtFloor checks that unknown,
// expired and ahead cursors answer a truncated empty page at Floor-1.
func TestUnknownExpiredAndAheadPositionsTruncateAtFloor(t *testing.T) {
	at := baseTime()
	t.Run("unknown", func(t *testing.T) {
		db := openTestDB(t, 0)
		fake := &fakeLog{floor: 4, entries: []changelog.Entry{entryAt(4, at, "four")}}
		stream := openStream(t, db, fake, 0, showKey)
		page, err := stream.Read(t.Context(), "bogus", time.Time{})
		if err != nil {
			t.Fatalf("Read: %v", err)
		}
		if !page.Truncated || len(page.Events) != 0 || page.Cursor != "3" {
			t.Errorf("unknown cursor gave %+v, want truncated page with no events and cursor 3", page)
		}
	})
	t.Run("expired", func(t *testing.T) {
		db := openTestDB(t, 0)
		fake := &fakeLog{floor: 3, entries: []changelog.Entry{entryAt(3, at, "three")}}
		stream := openStream(t, db, fake, 0, showKey)
		page, err := stream.Read(t.Context(), "1", time.Time{})
		if err != nil {
			t.Fatalf("Read: %v", err)
		}
		if !page.Truncated || len(page.Events) != 0 || page.Cursor != "2" {
			t.Errorf("expired cursor gave %+v, want truncated page with no events and cursor 2", page)
		}
		if page.Cursor == "1" {
			t.Errorf("expired cursor page returned the given cursor")
		}
	})
	t.Run("ahead", func(t *testing.T) {
		db := openTestDB(t, 0)
		fake := &fakeLog{entries: []changelog.Entry{
			entryAt(1, at, "one"),
			entryAt(2, at, "two"),
			entryAt(3, at, "three"),
		}}
		stream := openStream(t, db, fake, 0, showKey)
		page, err := stream.Read(t.Context(), "5", time.Time{})
		if err != nil {
			t.Fatalf("Read: %v", err)
		}
		if !page.Truncated || len(page.Events) != 0 || page.Cursor != "0" {
			t.Errorf("ahead cursor gave %+v, want truncated page with no events and cursor 0", page)
		}
		calls, _, _ := fake.snapshotReads()
		fake.mu.Lock()
		latestCalls := fake.latestCalls
		fake.mu.Unlock()
		if calls != 1 || latestCalls != 1 {
			t.Errorf("ahead check made %d Log.Read and %d Log.Latest calls, want 1 and 1", calls, latestCalls)
		}
	})
	t.Run("ahead after retention floor", func(t *testing.T) {
		db := openTestDB(t, 0)
		fake := &fakeLog{floor: 2, entries: []changelog.Entry{
			entryAt(2, at, "two"),
			entryAt(3, at, "three"),
		}}
		stream := openStream(t, db, fake, 0, showKey)
		page, err := stream.Read(t.Context(), "5", time.Time{})
		if err != nil {
			t.Fatalf("Read: %v", err)
		}
		if !page.Truncated || len(page.Events) != 0 || page.Cursor != "1" {
			t.Errorf("ahead cursor with floor 2 gave %+v, want truncated page with no events and cursor 1", page)
		}
	})
}

// afterFirstCallLog runs commit after whichever of Latest and Read answers
// first, so a test can place commits between the two calls in either order.
type afterFirstCallLog struct {
	*fakeLog
	commit func()
	once   sync.Once
}

func (l *afterFirstCallLog) after() {
	if l.commit != nil {
		l.once.Do(l.commit)
	}
}

func (l *afterFirstCallLog) Read(tx *gorm.DB, stream string, after int64, limit int) (changelog.Page, error) {
	page, err := l.fakeLog.Read(tx, stream, after, limit)
	l.after()
	return page, err
}

func (l *afterFirstCallLog) Latest(tx *gorm.DB, stream string) (int64, error) {
	latest, err := l.fakeLog.Latest(tx, stream)
	l.after()
	return latest, err
}

// TestAheadCheckUsesLatestTakenBeforeRead checks that an ahead cursor still
// truncates when positions at or below it are committed after Latest.
func TestAheadCheckUsesLatestTakenBeforeRead(t *testing.T) {
	db := openTestDB(t, 0)
	at := baseTime()
	fake := &fakeLog{entries: []changelog.Entry{
		entryAt(1, at, "one"),
		entryAt(2, at, "two"),
		entryAt(3, at, "three"),
	}}
	log := &afterFirstCallLog{fakeLog: fake, commit: func() {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		for position := int64(4); position <= 10; position++ {
			fake.entries = append(fake.entries, entryAt(position, at, "reused"))
		}
	}}
	stream := openStream(t, db, log, 0, showKey)
	page, err := stream.Read(t.Context(), "10", time.Time{})
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if !page.Truncated || len(page.Events) != 0 || page.Cursor != "0" {
		t.Errorf("ahead race page = %+v, want truncated page with no events and cursor 0", page)
	}
	calls, _, _ := fake.snapshotReads()
	fake.mu.Lock()
	latestCalls := fake.latestCalls
	fake.mu.Unlock()
	if calls != 1 || latestCalls != 1 {
		t.Errorf("ahead check made %d Log.Read and %d Log.Latest calls, want 1 and 1", calls, latestCalls)
	}
}

// TestHiddenEntriesAdvanceCursor checks that entries Match hides only advance
// the cursor.
func TestHiddenEntriesAdvanceCursor(t *testing.T) {
	at := baseTime()
	t.Run("all hidden", func(t *testing.T) {
		db := openTestDB(t, 0)
		fake := &fakeLog{entries: []changelog.Entry{
			entryAt(1, at, "one"),
			entryAt(2, at, "two"),
		}}
		matchCalls := 0
		match := func(context.Context, changelog.Entry) (eventsource.Item, bool, error) {
			matchCalls++
			return eventsource.Item{}, false, nil
		}
		stream := openStream(t, db, fake, 0, match)
		page, err := stream.Read(t.Context(), "0", time.Time{})
		if err != nil {
			t.Fatalf("Read: %v", err)
		}
		if page.Truncated || page.More || page.Cursor != "2" || len(page.Events) != 0 {
			t.Errorf("all-hidden page = %+v, want empty cursor 2, not truncated or more", page)
		}
		if matchCalls != 2 {
			t.Errorf("Match called %d times, want once per entry (2)", matchCalls)
		}
	})
	t.Run("hidden before shown", func(t *testing.T) {
		db := openTestDB(t, 0)
		fake := &fakeLog{entries: []changelog.Entry{
			entryAt(1, at, "one"),
			entryAt(2, at, "two"),
		}}
		match := func(_ context.Context, e changelog.Entry) (eventsource.Item, bool, error) {
			return eventsource.Item{Payload: e.Key}, e.Position == 2, nil
		}
		stream := openStream(t, db, fake, 0, match)
		page, err := stream.Read(t.Context(), "0", time.Time{})
		if err != nil {
			t.Fatalf("Read: %v", err)
		}
		if page.Truncated || len(page.Events) != 1 || page.Events[0].Cursor != "2" || page.Cursor != "2" {
			t.Errorf("hidden-then-shown page = %+v, want the event at position 2 with cursor 2", page)
		}
	})
}

// TestReadKeepsScanningPastHiddenEntries checks that one Read keeps scanning
// log pages while it has collected no events.
func TestReadKeepsScanningPastHiddenEntries(t *testing.T) {
	db := openTestDB(t, 0)
	at := baseTime()
	fake := &fakeLog{entries: []changelog.Entry{
		entryAt(1, at, "one"),
		entryAt(2, at, "two"),
		entryAt(3, at, "three"),
		entryAt(4, at, "four"),
		entryAt(5, at, "five"),
	}}
	match := func(_ context.Context, e changelog.Entry) (eventsource.Item, bool, error) {
		return eventsource.Item{Payload: e.Key}, e.Position == 4, nil
	}
	stream := openStream(t, db, fake, 2, match)
	page, err := stream.Read(t.Context(), "0", time.Time{})
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if page.Truncated || !page.More || page.Cursor != "4" || len(page.Events) != 1 || page.Events[0].Cursor != "4" {
		t.Errorf("scanning read = %+v, want event 4 with cursor 4 and More", page)
	}
	calls, _, afters := fake.snapshotReads()
	if calls != 2 || !reflect.DeepEqual(afters, []int64{0, 2}) {
		t.Errorf("Log.Read calls = %d, afters = %v, want 2 calls at 0 and 2", calls, afters)
	}
}

// TestTimeFloor checks that the time floor passes over old shown entries,
// truncates or stops with More, and leaves hidden old entries alone.
func TestTimeFloor(t *testing.T) {
	at := baseTime()
	newer := at.Add(time.Minute)
	notBefore := at.Add(30 * time.Second)

	t.Run("passing over shown entries truncates", func(t *testing.T) {
		db := openTestDB(t, 0)
		fake := &fakeLog{entries: []changelog.Entry{
			entryAt(1, at, "one"),
			entryAt(2, at, "two"),
		}}
		stream := openStream(t, db, fake, 0, showKey)
		page, err := stream.Read(t.Context(), "0", notBefore)
		if err != nil {
			t.Fatalf("Read: %v", err)
		}
		if !page.Truncated || len(page.Events) != 0 || page.Cursor != "2" || page.More {
			t.Errorf("time-floor page = %+v, want truncated, no events, cursor 2, not more", page)
		}
	})
	t.Run("passing over only hidden entries is not truncated", func(t *testing.T) {
		db := openTestDB(t, 0)
		fake := &fakeLog{entries: []changelog.Entry{
			entryAt(1, at, "one"),
			entryAt(2, at, "two"),
		}}
		stream := openStream(t, db, fake, 0, hideAll)
		page, err := stream.Read(t.Context(), "0", notBefore)
		if err != nil {
			t.Fatalf("Read: %v", err)
		}
		if page.Truncated || len(page.Events) != 0 || page.Cursor != "2" {
			t.Errorf("hidden time-floor page = %+v, want not truncated, no events, cursor 2", page)
		}
	})
	t.Run("hidden old entry does not hide shown newer entry", func(t *testing.T) {
		db := openTestDB(t, 0)
		fake := &fakeLog{entries: []changelog.Entry{
			entryAt(1, at, "one"),
			entryAt(2, newer, "two"),
		}}
		match := func(_ context.Context, e changelog.Entry) (eventsource.Item, bool, error) {
			return eventsource.Item{Payload: e.Key}, e.Position == 2, nil
		}
		stream := openStream(t, db, fake, 0, match)
		page, err := stream.Read(t.Context(), "0", notBefore)
		if err != nil {
			t.Fatalf("Read: %v", err)
		}
		if page.Truncated || len(page.Events) != 1 || page.Cursor != "2" {
			t.Errorf("hidden-old page = %+v, want the event at position 2", page)
		}
	})
	t.Run("older shown entry after newer entries stops the page with More", func(t *testing.T) {
		db := openTestDB(t, 0)
		fake := &fakeLog{entries: []changelog.Entry{
			entryAt(1, newer, "one"),
			entryAt(2, at, "two"),
		}}
		stream := openStream(t, db, fake, 0, showKey)
		page, err := stream.Read(t.Context(), "0", notBefore)
		if err != nil {
			t.Fatalf("Read: %v", err)
		}
		if page.Truncated || !page.More || len(page.Events) != 1 || page.Events[0].Cursor != "1" ||
			page.Cursor != "1" {
			t.Errorf("first read = %+v, want event 1, cursor 1, More set, not truncated", page)
		}
		next, err := stream.Read(t.Context(), page.Cursor, notBefore)
		if err != nil {
			t.Fatalf("second Read: %v", err)
		}
		if !next.Truncated || len(next.Events) != 0 || next.Cursor != "2" {
			t.Errorf("second read = %+v, want truncated page with no events and cursor 2", next)
		}
		if next.Cursor == page.Cursor {
			t.Errorf("truncated page returned the given cursor %q", page.Cursor)
		}
	})
	t.Run("older shown entry before newer entries truncates and resumes", func(t *testing.T) {
		db := openTestDB(t, 0)
		fake := &fakeLog{entries: []changelog.Entry{
			entryAt(1, at, "one"),
			entryAt(2, newer, "two"),
		}}
		stream := openStream(t, db, fake, 0, showKey)
		page, err := stream.Read(t.Context(), "0", notBefore)
		if err != nil {
			t.Fatalf("Read: %v", err)
		}
		if !page.Truncated || len(page.Events) != 0 || page.Cursor != "1" {
			t.Errorf("first read = %+v, want truncated page with no events and cursor 1", page)
		}
		next, err := stream.Read(t.Context(), page.Cursor, notBefore)
		if err != nil {
			t.Fatalf("second Read: %v", err)
		}
		if next.Truncated || len(next.Events) != 1 || next.Events[0].Cursor != "2" {
			t.Errorf("second read = %+v, want the event at position 2", next)
		}
	})
}

// TestScanStopsAfterTenLogReads checks that a scan through hidden entries
// stops after ten Log.Read calls.
func TestScanStopsAfterTenLogReads(t *testing.T) {
	db := openTestDB(t, 0)
	at := baseTime()
	var entries []changelog.Entry
	for position := int64(1); position <= 35; position++ {
		entries = append(entries, entryAt(position, at, fmt.Sprintf("e%d", position)))
	}
	fake := &fakeLog{entries: entries}
	stream := openStream(t, db, fake, 3, hideAll)
	page, err := stream.Read(t.Context(), "0", time.Time{})
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if len(page.Events) != 0 || page.Truncated || !page.More || page.Cursor != "30" {
		t.Errorf("bounded scan = %+v, want empty page, cursor 30, More, not truncated", page)
	}
	calls, limits, afters := fake.snapshotReads()
	if calls != 10 {
		t.Errorf("Log.Read calls = %d, want 10", calls)
	}
	wantAfters := []int64{0, 3, 6, 9, 12, 15, 18, 21, 24, 27}
	if !reflect.DeepEqual(afters, wantAfters) {
		t.Errorf("Log.Read afters = %v, want %v", afters, wantAfters)
	}
	for i, limit := range limits {
		if limit != 3 {
			t.Errorf("Log.Read call %d asked limit %d, want 3", i, limit)
		}
	}
}

// TestMidScanFloorRaisesALaterReadToTruncated checks that ErrBeforeFloor on a
// later scan read still answers a truncated page at Floor-1.
func TestMidScanFloorRaisesALaterReadToTruncated(t *testing.T) {
	db := openTestDB(t, 0)
	at := baseTime()
	fake := &fakeLog{}
	for position := int64(1); position <= 6; position++ {
		fake.entries = append(fake.entries, entryAt(position, at, fmt.Sprintf("e%d", position)))
	}
	fake.onRead = func(call int) {
		if call == 2 {
			fake.floor = 5
			fake.entries = fake.entries[4:]
		}
	}
	stream := openStream(t, db, fake, 2, hideAll)
	page, err := stream.Read(t.Context(), "0", time.Time{})
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if !page.Truncated || len(page.Events) != 0 || page.Cursor != "4" || page.More {
		t.Errorf("mid-scan floor page = %+v, want truncated, no events, cursor 4, not more", page)
	}
}

// TestEventsUseItemIDAndEntryFields checks that events carry Item.ID or the
// position and the entry's position, time and Item.Payload.
func TestEventsUseItemIDAndEntryFields(t *testing.T) {
	db := openTestDB(t, 0)
	at := baseTime()
	later := at.Add(time.Second)
	fake := &fakeLog{entries: []changelog.Entry{
		entryAt(7, at, "seven"),
		entryAt(8, later, "eight"),
	}}
	payloadA := map[string]any{"n": float64(1)}
	match := func(_ context.Context, e changelog.Entry) (eventsource.Item, bool, error) {
		switch e.Position {
		case 7:
			return eventsource.Item{ID: "custom-id", Payload: payloadA}, true, nil
		case 8:
			return eventsource.Item{Payload: "payload-b"}, true, nil
		default:
			return eventsource.Item{}, false, nil
		}
	}
	stream := openStream(t, db, fake, 0, match)
	page, err := stream.Read(t.Context(), "0", time.Time{})
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	want := []events.Event{
		{ID: "custom-id", Cursor: "7", Time: at, Payload: payloadA},
		{ID: "8", Cursor: "8", Time: later, Payload: "payload-b"},
	}
	if !reflect.DeepEqual(page.Events, want) {
		t.Errorf("events = %+v, want %+v", page.Events, want)
	}
	if page.Cursor != "8" || page.Truncated || page.More {
		t.Errorf("page = %+v, want cursor 8, not truncated or more", page)
	}
}

// TestChangedForwardsToLogAndCloseReleasesNothing checks that Changed forwards
// to Log.Changed on every call, including after Close.
func TestChangedForwardsToLogAndCloseReleasesNothing(t *testing.T) {
	db := openTestDB(t, 0)
	fake := &fakeLog{}
	stream := openStream(t, db, fake, 0, showKey)
	first := stream.Changed()
	second := stream.Changed()
	fake.mu.Lock()
	calls := fake.changedCalls
	chans := append([]chan struct{}(nil), fake.changedChans...)
	streams := append([]string(nil), fake.changedStreams...)
	fake.mu.Unlock()
	if calls != 2 || len(chans) != 2 {
		t.Fatalf("Log.Changed calls = %d, channels = %d, want 2 each", calls, len(chans))
	}
	if first != chans[0] || second != chans[1] {
		t.Errorf("Changed did not return the channels Log.Changed gave")
	}
	if len(streams) != 2 || streams[0] != "changes" || streams[1] != "changes" {
		t.Errorf("Log.Changed streams = %v, want changes twice", streams)
	}
	stream.Close()
	third := stream.Changed()
	fake.mu.Lock()
	calls = fake.changedCalls
	chans = append([]chan struct{}(nil), fake.changedChans...)
	fake.mu.Unlock()
	if calls != 3 || len(chans) != 3 || third != chans[2] {
		t.Errorf("Changed after Close called Log.Changed %d times, want 3 with the same channel", calls)
	}
}

// TestMatchRunsAfterLogTransactionEnds checks that Match can query the same
// one-connection database after the log transaction has ended.
func TestMatchRunsAfterLogTransactionEnds(t *testing.T) {
	db := openTestDB(t, 1)
	if err := db.Exec("CREATE TABLE markers (id INTEGER PRIMARY KEY, value TEXT NOT NULL)").Error; err != nil {
		t.Fatalf("creating markers: %v", err)
	}
	if err := db.Exec("INSERT INTO markers (id, value) VALUES (1, 'from-table')").Error; err != nil {
		t.Fatalf("inserting marker: %v", err)
	}
	fake := &fakeLog{db: db, entries: []changelog.Entry{entryAt(1, baseTime(), "one")}}
	ctx, cancel := context.WithTimeout(t.Context(), coretest.Scale(5*time.Second))
	defer cancel()
	match := func(ctx context.Context, _ changelog.Entry) (eventsource.Item, bool, error) {
		var value string
		if err := db.WithContext(ctx).Raw("SELECT value FROM markers WHERE id = 1").Scan(&value).Error; err != nil {
			return eventsource.Item{}, false, err
		}
		return eventsource.Item{Payload: value}, true, nil
	}
	stream := openStream(t, db, fake, 0, match)
	page, err := stream.Read(ctx, "0", time.Time{})
	if err != nil {
		t.Fatalf("Read while Match queries the same one-connection pool: %v", err)
	}
	if len(page.Events) != 1 || page.Events[0].Payload != "from-table" || page.Cursor != "1" {
		t.Errorf("read = %+v, want one event with payload from-table and cursor 1", page)
	}
}

// TestLogCallsUseReadOnlyTransactions checks that every transaction the
// adapter begins is read-only.
func TestLogCallsUseReadOnlyTransactions(t *testing.T) {
	db := openTestDB(t, 0)
	recorder := recordTransactions(t, db)
	fake := &fakeLog{entries: []changelog.Entry{entryAt(1, baseTime(), "one")}}
	stream := openStream(t, db, fake, 0, showKey)
	if _, err := stream.Read(t.Context(), "0", time.Time{}); err != nil {
		t.Fatalf("Read: %v", err)
	}
	if _, err := stream.Latest(t.Context()); err != nil {
		t.Fatalf("Latest: %v", err)
	}
	options := recorder.snapshot()
	if len(options) != 3 {
		t.Fatalf("recorded %d transactions, want 3", len(options))
	}
	for i, opt := range options {
		if opt == nil || !opt.ReadOnly {
			t.Errorf("transaction %d options = %+v, want ReadOnly true", i, opt)
		}
	}
}

// TestMatchReceivesTheCallContext checks that Match runs with the context of
// the Read call.
func TestMatchReceivesTheCallContext(t *testing.T) {
	type ctxKey struct{}
	db := openTestDB(t, 0)
	fake := &fakeLog{entries: []changelog.Entry{entryAt(1, baseTime(), "one")}}
	ctx := context.WithValue(t.Context(), ctxKey{}, "marker")
	var got any
	match := func(matchCtx context.Context, e changelog.Entry) (eventsource.Item, bool, error) {
		got = matchCtx.Value(ctxKey{})
		return eventsource.Item{Payload: e.Key}, true, nil
	}
	stream := openStream(t, db, fake, 0, match)
	if _, err := stream.Read(ctx, "0", time.Time{}); err != nil {
		t.Fatalf("Read: %v", err)
	}
	if got != "marker" {
		t.Errorf("Match context carried %v, want the call's marker", got)
	}
}

// TestEachLogCallUsesItsOwnTransactionUnderTheCallContext checks that every
// Log call runs in a fresh transaction carrying the call's context.
func TestEachLogCallUsesItsOwnTransactionUnderTheCallContext(t *testing.T) {
	type ctxKey struct{}
	db := openTestDB(t, 0)
	at := baseTime()
	fake := &fakeLog{entries: []changelog.Entry{
		entryAt(1, at, "one"),
		entryAt(2, at, "two"),
		entryAt(3, at, "three"),
	}}
	stream := openStream(t, db, fake, 1, hideAll)
	ctx := context.WithValue(t.Context(), ctxKey{}, "marker")
	if _, err := stream.Read(ctx, "0", time.Time{}); err != nil {
		t.Fatalf("Read: %v", err)
	}
	fake.mu.Lock()
	conns := append([]any(nil), fake.txConns...)
	contexts := append([]context.Context(nil), fake.contexts...)
	fake.mu.Unlock()
	if len(conns) != 4 {
		t.Fatalf("Log calls = %d, want 4", len(conns))
	}
	seen := map[any]bool{}
	for i, conn := range conns {
		if _, ok := conn.(*sql.Tx); !ok {
			t.Errorf("Log call %d got connection %T, want a *sql.Tx", i, conn)
		}
		if seen[conn] {
			t.Errorf("Log call %d reused a transaction from an earlier call", i)
		}
		seen[conn] = true
		if got := contexts[i].Value(ctxKey{}); got != "marker" {
			t.Errorf("Log call %d context carried %v, want the call's marker", i, got)
		}
	}
}

// TestOpenWrapsErrorsAndRefusesNilMatch checks that Open wraps errors with %w,
// refuses a nil Match, and passes the caller and arguments through.
func TestOpenWrapsErrorsAndRefusesNilMatch(t *testing.T) {
	db := openTestDB(t, 0)
	fake := &fakeLog{}
	plain := errors.New("open failure")
	invalid := fmt.Errorf("bad arguments: %w", events.ErrInvalidArguments)
	ended := fmt.Errorf("ended: %w", events.ErrEnded)
	cases := []struct {
		name   string
		open   func(context.Context, events.Caller, json.RawMessage) (eventsource.Subscription, error)
		wantIs error
	}{
		{"invalid arguments", func(context.Context, events.Caller, json.RawMessage) (eventsource.Subscription, error) {
			return eventsource.Subscription{}, invalid
		}, events.ErrInvalidArguments},
		{"ended", func(context.Context, events.Caller, json.RawMessage) (eventsource.Subscription, error) {
			return eventsource.Subscription{}, ended
		}, events.ErrEnded},
		{"plain failure", func(context.Context, events.Caller, json.RawMessage) (eventsource.Subscription, error) {
			return eventsource.Subscription{}, plain
		}, plain},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			source, err := eventsource.New(eventsource.Options{
				Log: fake, DB: db, Stream: "changes", Open: tc.open,
			})
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			stream, err := source.Open(t.Context(), events.Caller{Account: "alice", Tenant: "acme"}, json.RawMessage(`{}`))
			if err == nil {
				t.Fatalf("Open returned a stream and no error")
			}
			if stream != nil {
				t.Errorf("Open returned a stream alongside error %v", err)
			}
			if !errors.Is(err, tc.wantIs) {
				t.Errorf("Open error %v does not match %v under errors.Is", err, tc.wantIs)
			}
		})
	}
	t.Run("nil match with nil error", func(t *testing.T) {
		source, err := eventsource.New(eventsource.Options{
			Log: fake, DB: db, Stream: "changes",
			Open: func(context.Context, events.Caller, json.RawMessage) (eventsource.Subscription, error) {
				return eventsource.Subscription{}, nil
			},
		})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		_, err = source.Open(t.Context(), events.Caller{}, json.RawMessage(`{}`))
		if err == nil {
			t.Fatal("Open accepted a nil Match with no error")
		}
		if errors.Is(err, events.ErrEnded) || errors.Is(err, events.ErrInvalidArguments) {
			t.Errorf("nil Match error %v matches an events sentinel, want an error of its own", err)
		}
	})
	t.Run("passes caller and arguments to Open", func(t *testing.T) {
		caller := events.Caller{Account: "bob", Tenant: "other"}
		arguments := json.RawMessage(`{"group":"g"}`)
		var gotCaller events.Caller
		var gotArguments json.RawMessage
		source, err := eventsource.New(eventsource.Options{
			Log: fake, DB: db, Stream: "changes",
			Open: func(_ context.Context, c events.Caller, a json.RawMessage) (eventsource.Subscription, error) {
				gotCaller = c
				gotArguments = a
				return eventsource.Subscription{Match: showKey}, nil
			},
		})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		if _, err := source.Open(t.Context(), caller, arguments); err != nil {
			t.Fatalf("Open: %v", err)
		}
		if gotCaller != caller || !reflect.DeepEqual(gotArguments, arguments) {
			t.Errorf("Open received caller %+v and arguments %s, want %+v and %s",
				gotCaller, gotArguments, caller, arguments)
		}
	})
}

// TestLogAndMatchErrorsAreTemporary checks that Read, Latest and Match errors
// match neither events sentinel.
func TestLogAndMatchErrorsAreTemporary(t *testing.T) {
	failure := fmt.Errorf("failure: %w", errors.Join(events.ErrEnded, events.ErrInvalidArguments))
	check := func(t *testing.T, err error) {
		t.Helper()
		if err == nil {
			t.Fatal("got a nil error, want a temporary failure")
		}
		if errors.Is(err, events.ErrEnded) {
			t.Errorf("error %v matches events.ErrEnded, want a temporary failure", err)
		}
		if errors.Is(err, events.ErrInvalidArguments) {
			t.Errorf("error %v matches events.ErrInvalidArguments, want a temporary failure", err)
		}
	}
	t.Run("Latest from Log", func(t *testing.T) {
		db := openTestDB(t, 0)
		fake := &fakeLog{latestErr: failure}
		stream := openStream(t, db, fake, 0, showKey)
		_, err := stream.Latest(t.Context())
		check(t, err)
	})
	t.Run("Read from Log", func(t *testing.T) {
		db := openTestDB(t, 0)
		fake := &fakeLog{readErr: failure}
		stream := openStream(t, db, fake, 0, showKey)
		_, err := stream.Read(t.Context(), "0", time.Time{})
		check(t, err)
	})
	t.Run("Read from Match", func(t *testing.T) {
		db := openTestDB(t, 0)
		fake := &fakeLog{entries: []changelog.Entry{entryAt(1, baseTime(), "one")}}
		match := func(context.Context, changelog.Entry) (eventsource.Item, bool, error) {
			return eventsource.Item{}, false, failure
		}
		stream := openStream(t, db, fake, 0, match)
		_, err := stream.Read(t.Context(), "0", time.Time{})
		check(t, err)
	})
	t.Run("Match error text is preserved", func(t *testing.T) {
		db := openTestDB(t, 0)
		fake := &fakeLog{entries: []changelog.Entry{entryAt(1, baseTime(), "one")}}
		match := func(context.Context, changelog.Entry) (eventsource.Item, bool, error) {
			return eventsource.Item{}, false, failure
		}
		stream := openStream(t, db, fake, 0, match)
		_, err := stream.Read(t.Context(), "0", time.Time{})
		if err == nil || !strings.Contains(err.Error(), "failure") {
			t.Errorf("error = %v, want the cause text preserved", err)
		}
	})
}
