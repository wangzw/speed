package db

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/changelog"
	"github.com/vislake/speed/pkg/core/coretest"
	speeddb "github.com/vislake/speed/pkg/db"
	"github.com/vislake/speed/pkg/internal/dbtest"
)

type scriptedNotifications struct {
	started    chan struct{}
	startedOne sync.Once
	lost       chan struct{}
}

func (n *scriptedNotifications) Wait(ctx context.Context) (string, error) {
	n.startedOne.Do(func() { close(n.started) })
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case <-n.lost:
		return "", errors.New("the listening connection was lost")
	}
}

func (*scriptedNotifications) Close(context.Context) error { return nil }

func waitForSignal(t *testing.T, what string, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(coretest.Scale(5 * time.Second)):
		t.Fatalf("timed out waiting for %s", what)
	}
}

func watchItemsOf(w *watcher) []pendingWatch {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]pendingWatch(nil), w.items...)
}

// TestListenerClosesEveryStreamOnEachConnect checks the first connect and each reconnect close
// every current stream's channel, since notifications may have been dropped.
func TestListenerClosesEveryStreamOnEachConnect(t *testing.T) {
	r := &store{
		logger: newTestLogger().logger,
		sig:    newSignaler(),
		set:    construction{pollInterval: 5 * time.Millisecond},
	}
	first := &scriptedNotifications{started: make(chan struct{}), lost: make(chan struct{})}
	second := &scriptedNotifications{started: make(chan struct{}), lost: make(chan struct{})}
	var calls atomic.Int32
	r.listen = func(context.Context, speeddb.Database, string) (speeddb.Notifications, error) {
		if calls.Add(1) == 1 {
			return first, nil
		}
		return second, nil
	}

	beforeX := r.sig.changed("x")
	beforeY := r.sig.changed("y")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		r.listenLoop(ctx)
	}()

	waitForSignal(t, "the first connect to start waiting", first.started)
	waitClosed(t, beforeX, "Changed on stream x after the listener's first connect")
	waitClosed(t, beforeY, "Changed on stream y after the listener's first connect")

	reconnected := r.sig.changed("x")
	close(first.lost)
	waitForSignal(t, "the reconnected listener to start waiting", second.started)
	waitClosed(t, reconnected, "Changed on stream x after the listener reconnected")

	cancel()
	select {
	case <-done:
	case <-time.After(coretest.Scale(5 * time.Second)):
		t.Fatal("listenLoop did not end after its context ended")
	}
}

type failingNotifications struct{}

func (*failingNotifications) Wait(context.Context) (string, error) {
	return "", errors.New("the listening connection was lost at once")
}

func (*failingNotifications) Close(context.Context) error { return nil }

// TestListenerWaitsAPollIntervalBetweenReopens checks a lost connection and a failed open each wait
// one poll interval before the next open: the three recorded opens are each at least one poll
// interval after the previous one.
func TestListenerWaitsAPollIntervalBetweenReopens(t *testing.T) {
	for _, c := range []struct {
		name   string
		listen func(context.Context, speeddb.Database, string) (speeddb.Notifications, error)
	}{
		{"a lost connection", func(context.Context, speeddb.Database, string) (speeddb.Notifications, error) {
			return &failingNotifications{}, nil
		}},
		{"a failed open", func(context.Context, speeddb.Database, string) (speeddb.Notifications, error) {
			return nil, errors.New("the listening connection could not be opened")
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := &store{
				logger: newTestLogger().logger,
				sig:    newSignaler(),
				set:    construction{pollInterval: coretest.Scale(50 * time.Millisecond)},
			}
			ctx, cancel := context.WithTimeout(t.Context(), coretest.Scale(5*time.Second))
			defer cancel()
			var opens []time.Time
			r.listen = func(ctx context.Context, database speeddb.Database,
				channel string,
			) (speeddb.Notifications, error) {
				opens = append(opens, time.Now())
				if len(opens) == 3 {
					cancel()
				}
				return c.listen(ctx, database, channel)
			}
			r.listenLoop(ctx)
			if len(opens) != 3 {
				t.Fatalf("listen was called %d times, want 3 to compare two waits between opens", len(opens))
			}
			for i := 1; i < len(opens); i++ {
				if gap := opens[i].Sub(opens[i-1]); gap < r.set.pollInterval {
					t.Errorf("open %d came %v after open %d, want at least the %v poll interval after a "+
						"failed open or a lost connection", i+1, gap, i, r.set.pollInterval)
				}
			}
		})
	}
}

// TestWatcherReschedulesFromFiveMillisecondsAndBacksOff checks the first re-read is due after
// 5ms, each later one doubles, and both the poll interval and the append's deadline cap it.
func TestWatcherReschedulesFromFiveMillisecondsAndBacksOff(t *testing.T) {
	appended := time.Unix(1000, 0)
	item := pendingWatch{
		stream:   "s",
		position: 1,
		appended: appended,
		next:     appended,
		delay:    watchInitialDelay,
	}
	poll := 5 * time.Second
	now := appended.Add(time.Millisecond)
	intervals := []time.Duration{
		5 * time.Millisecond, 10 * time.Millisecond, 20 * time.Millisecond, 40 * time.Millisecond,
		80 * time.Millisecond, 160 * time.Millisecond, 320 * time.Millisecond, 640 * time.Millisecond,
	}
	for i, want := range intervals {
		next, keep := rescheduleWatch(item, now, poll)
		if !keep {
			t.Fatalf("step %d dropped the item inside its poll interval", i)
		}
		if got := next.next.Sub(now); got != want {
			t.Fatalf("step %d scheduled the re-read in %v, want %v", i, got, want)
		}
		if wantDelay := min(want*2, poll); next.delay != wantDelay {
			t.Fatalf("step %d stored delay %v, want %v", i, next.delay, wantDelay)
		}
		item = next
		now = item.next
	}

	capped := pendingWatch{stream: "s", appended: appended, delay: 800 * time.Millisecond}
	next, keep := rescheduleWatch(capped, appended, time.Second)
	if !keep || next.delay != time.Second {
		t.Fatalf("a delay of 800ms under a 1s poll stored delay %v, keep %v; want 1s, true",
			next.delay, keep)
	}
	if got := next.next.Sub(appended); got != 800*time.Millisecond {
		t.Errorf("the capped item scheduled its next read in %v, want 800ms", got)
	}

	near := pendingWatch{stream: "s", appended: appended, delay: 20 * time.Millisecond}
	at := appended.Add(95 * time.Millisecond)
	next, keep = rescheduleWatch(near, at, 100*time.Millisecond)
	if !keep || !next.next.Equal(appended.Add(100*time.Millisecond)) {
		t.Errorf("near the deadline next is %v, keep %v; want the deadline and true", next.next, keep)
	}
	if _, keep = rescheduleWatch(near, appended.Add(100*time.Millisecond), 100*time.Millisecond); keep {
		t.Error("an item at its deadline was kept, want it dropped")
	}
}

// TestWatcherKeepsOneItemPerStreamAndTransaction checks one item per stream and appending
// transaction: a later append keeps the item's lowest position and resets its backoff, while
// another transaction or another stream keeps an item of its own.
func TestWatcherKeepsOneItemPerStreamAndTransaction(t *testing.T) {
	w := newWatcher(watchInitialDelay)
	t0 := time.Unix(1000, 0)
	first, second := new(int), new(int)
	backedOff := t0.Add(time.Second)
	w.enqueue("s", 1, t0, first)
	w.mu.Lock()
	w.items[0].next = backedOff
	w.items[0].delay = time.Second
	w.mu.Unlock()
	later := t0.Add(2 * time.Second)
	w.enqueue("s", 4, later, first)
	w.enqueue("s", 2, t0, second)
	w.enqueue("other", 1, t0, second)

	items := watchItemsOf(w)
	if len(items) != 3 {
		t.Fatalf("the watcher holds %d pending items for two streams and two transactions, want 3",
			len(items))
	}
	want := map[string]map[any]pendingWatch{
		"s": {
			first:  {stream: "s", owner: first, position: 1, appended: later, next: later, delay: watchInitialDelay},
			second: {stream: "s", owner: second, position: 2, appended: t0, next: t0, delay: watchInitialDelay},
		},
		"other": {
			second: {stream: "other", owner: second, position: 1, appended: t0, next: t0, delay: watchInitialDelay},
		},
	}
	for _, item := range items {
		byOwner, ok := want[item.stream]
		if !ok {
			t.Errorf("the watcher holds an unexpected stream %q", item.stream)
			continue
		}
		expected, ok := byOwner[item.owner]
		if !ok {
			t.Errorf("stream %q holds an item for an unexpected owner", item.stream)
			continue
		}
		if item.position != expected.position || !item.appended.Equal(expected.appended) ||
			!item.next.Equal(expected.next) || item.delay != expected.delay {
			t.Errorf("stream %q's item is %+v, want position %d appended %v next %v delay %v",
				item.stream, item, expected.position, expected.appended, expected.next, expected.delay)
		}
		delete(byOwner, item.owner)
	}
	for stream, byOwner := range want {
		for range byOwner {
			t.Errorf("stream %q lost its pending item", stream)
		}
	}
}

// TestWatcherStartsANewAppendAfterABackedOffItemAtTheFirstStep checks that a new append after a
// backed-off item is due immediately and, when its first check does not find the commit, reschedules
// from the 5ms first step rather than inheriting the old item's delay.
func TestWatcherStartsANewAppendAfterABackedOffItemAtTheFirstStep(t *testing.T) {
	dsn := filepath.Join(t.TempDir(), "watch.db")
	database := dbtest.SQLite(t, dsn, nil)
	handle := database.DB().WithContext(t.Context())
	if err := handle.Exec(`CREATE TABLE ` + streamsTable +
		` (stream TEXT PRIMARY KEY, last BIGINT NOT NULL)`).Error; err != nil {
		t.Fatalf("creating the stream counter table: %v", err)
	}
	stmts, err := statementsFor(speeddb.SQLite)
	if err != nil {
		t.Fatalf("building the SQLite statements: %v", err)
	}
	r := &store{
		handle: handle,
		sql:    stmts,
		logger: newTestLogger().logger,
		sig:    newSignaler(),
		set:    construction{pollInterval: time.Hour},
		watch:  newWatcher(watchInitialDelay),
	}
	w := r.watch
	now := time.Now()
	earlier, later := new(int), new(int)
	w.enqueue("s", 1, now.Add(-time.Second), earlier)
	w.mu.Lock()
	w.items[0].next = now.Add(time.Second)
	w.items[0].delay = time.Second
	w.mu.Unlock()
	w.enqueue("s", 2, now, later)

	due, wait, hasFuture := w.takeDue(now)
	if len(due) != 1 || due[0].position != 2 || due[0].delay != watchInitialDelay {
		t.Fatalf("takeDue returned %d due items (%+v), want only the new append at delay %v", len(due),
			due, watchInitialDelay)
	}
	if !hasFuture || wait <= 0 || wait > time.Second {
		t.Errorf("takeDue reported wait %v and hasFuture %v, want the backed-off item's wait inside 1s",
			wait, hasFuture)
	}

	r.watchDue(t.Context(), due)
	items := watchItemsOf(w)
	var oldItem, newItem *pendingWatch
	for i := range items {
		switch items[i].position {
		case 1:
			oldItem = &items[i]
		case 2:
			newItem = &items[i]
		}
	}
	if oldItem == nil || !oldItem.next.Equal(now.Add(time.Second)) || oldItem.delay != time.Second {
		t.Errorf("the backed-off item changed or disappeared: %+v, want next %v delay %v", oldItem,
			now.Add(time.Second), time.Second)
	}
	if newItem == nil {
		t.Fatal("the new append's item was not rescheduled after its first check")
	}
	step := newItem.next.Sub(now)
	const wrongStep = time.Second
	if limit := coretest.DeclaredAgainst(t, 0, 200*time.Millisecond, wrongStep); step > limit {
		t.Errorf("the new append's first re-read is scheduled in %v, want its first step of %v; a wrong "+
			"implementation inheriting the backed-off item's %v would exceed the bound of %v", step,
			watchInitialDelay, wrongStep, limit)
	}
	if step < watchInitialDelay {
		t.Errorf("the new append's first re-read is scheduled in %v, before its first step of %v", step,
			watchInitialDelay)
	}
	if newItem.delay != 2*watchInitialDelay {
		t.Errorf("the new append stored delay %v after its first re-read, want %v", newItem.delay,
			2*watchInitialDelay)
	}
}

// TestWatcherQueuesOneItemPerStreamAndTransaction checks a long transaction's appends to one
// stream leave one pending item carrying the lowest position, and committing it closes the
// channel without another append or a poll.
func TestWatcherQueuesOneItemPerStreamAndTransaction(t *testing.T) {
	spec := sqliteSpec(changelog.Stream{Name: "s"})
	spec.changelog = map[string]any{"poll-interval": "1h", "retire-every": "1h"}
	a := startAssembly(t, spec)
	r := a.log.(*store)
	rec := changelog.Record{Kind: "k"}
	changed := a.log.Changed("s")

	tx := a.database.DB().WithContext(t.Context()).Begin()
	if tx.Error != nil {
		t.Fatalf("beginning the transaction: %v", tx.Error)
	}
	defer func() { _ = tx.Rollback().Error }()
	const n = 100
	for i := 0; i < n; i++ {
		if _, err := a.log.Append(tx, "s", rec); err != nil {
			t.Fatalf("append %d: %v", i, err)
		}
	}
	items := watchItemsOf(r.watch)
	if len(items) != 1 {
		t.Fatalf("one open transaction appending %d times left %d pending items, want 1", n, len(items))
	}
	if items[0].stream != "s" || items[0].position != 1 {
		t.Errorf("the pending item is stream %q at position %d, want stream s at position 1",
			items[0].stream, items[0].position)
	}
	if err := tx.Commit().Error; err != nil {
		t.Fatalf("committing the transaction: %v", err)
	}
	waitClosed(t, changed, "Changed after the transaction committed")
	eventually(t, "the committed transaction's pending item to settle", func() bool {
		return len(watchItemsOf(r.watch)) == 0
	})
}

// TestWatcherWakesForAnEarlierCommitWhileALaterAppendIsOpen checks a committed append closes the
// channel while a later transaction of the same stream is open, without that commit or a poll.
func TestWatcherWakesForAnEarlierCommitWhileALaterAppendIsOpen(t *testing.T) {
	spec := sqliteSpec(changelog.Stream{Name: "s"})
	spec.changelog = map[string]any{"poll-interval": "1h", "retire-every": "1h"}
	a := startAssembly(t, spec)
	r := a.log.(*store)
	rec := changelog.Record{Kind: "k"}
	changed := a.log.Changed("s")

	earlier := a.database.DB().WithContext(t.Context()).Begin()
	if earlier.Error != nil {
		t.Fatalf("beginning the earlier transaction: %v", earlier.Error)
	}
	defer func() { _ = earlier.Rollback().Error }()
	pos1, err := a.log.Append(earlier, "s", rec)
	if err != nil || pos1 != 1 {
		t.Fatalf("the earlier transaction's Append returned %d, %v, want 1, nil", pos1, err)
	}
	eventually(t, "the first append's watcher item to back off", func() bool {
		r.watch.mu.Lock()
		defer r.watch.mu.Unlock()
		for _, item := range r.watch.items {
			if item.stream == "s" && item.position == 1 && item.delay >= 1280*time.Millisecond {
				return true
			}
		}
		return false
	})
	if commitErr := earlier.Commit().Error; commitErr != nil {
		t.Fatalf("committing the earlier transaction: %v", commitErr)
	}

	later := a.database.DB().WithContext(t.Context()).Begin()
	if later.Error != nil {
		t.Fatalf("beginning the later transaction: %v", later.Error)
	}
	defer func() { _ = later.Rollback().Error }()
	pos2, err := a.log.Append(later, "s", rec)
	if err != nil || pos2 != 2 {
		t.Fatalf("the later transaction's Append returned %d, %v, want 2, nil", pos2, err)
	}
	waitClosed(t, changed, "Changed after the earlier append committed while the later one is open")
}

// TestWatcherWakesAfterARolledBackNestedAppend checks an outer transaction committing position 1
// after a nested transaction failed still closes Changed without a poll.
func TestWatcherWakesAfterARolledBackNestedAppend(t *testing.T) {
	spec := sqliteSpec(changelog.Stream{Name: "s"})
	spec.changelog = map[string]any{"poll-interval": "1h", "retire-every": "1h"}
	a := startAssembly(t, spec)
	rec := changelog.Record{Kind: "k"}
	changed := a.log.Changed("s")
	err := a.database.DB().WithContext(t.Context()).Transaction(func(tx *gorm.DB) error {
		if _, err := a.log.Append(tx, "s", rec); err != nil {
			return err
		}
		nested := tx.Transaction(func(inner *gorm.DB) error {
			if _, err := a.log.Append(inner, "s", rec); err != nil {
				return err
			}
			return errors.New("inner step fails")
		})
		if nested == nil {
			return errors.New("the nested transaction did not fail")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if latest, latestErr := a.log.Latest(a.database.DB(), "s"); latestErr != nil || latest != 1 {
		t.Fatalf("Latest = %d, %v, want 1", latest, latestErr)
	}
	waitClosed(t, changed, "Changed after a failed nested Transaction and an outer commit of position 1")
}

// TestWatcherWakesAfterASavepointRollsBack checks a savepoint rollback discarding position 2 still
// lets the commit of position 1 close Changed without a poll.
func TestWatcherWakesAfterASavepointRollsBack(t *testing.T) {
	spec := sqliteSpec(changelog.Stream{Name: "s"})
	spec.changelog = map[string]any{"poll-interval": "1h", "retire-every": "1h"}
	a := startAssembly(t, spec)
	rec := changelog.Record{Kind: "k"}
	changed := a.log.Changed("s")
	err := a.database.DB().WithContext(t.Context()).Transaction(func(tx *gorm.DB) error {
		if _, err := a.log.Append(tx, "s", rec); err != nil {
			return err
		}
		if err := tx.Exec("SAVEPOINT review_sp").Error; err != nil {
			return err
		}
		pos, err := a.log.Append(tx, "s", rec)
		if err != nil {
			return err
		}
		if pos != 2 {
			return errors.New("the savepoint append did not get position 2")
		}
		return tx.Exec("ROLLBACK TO SAVEPOINT review_sp").Error
	})
	if err != nil {
		t.Fatal(err)
	}
	if latest, latestErr := a.log.Latest(a.database.DB(), "s"); latestErr != nil || latest != 1 {
		t.Fatalf("Latest = %d, %v, want 1", latest, latestErr)
	}
	waitClosed(t, changed, "Changed after a savepoint rollback and a commit of position 1")
}

// TestWatcherCounterReadSettlesAReachedBackedOffItem checks a counter read triggered by one due
// item settles another item of the same stream that the read reaches while backed off.
func TestWatcherCounterReadSettlesAReachedBackedOffItem(t *testing.T) {
	spec := sqliteSpec(changelog.Stream{Name: "s"})
	spec.changelog = map[string]any{"poll-interval": "1h", "retire-every": "1h"}
	a := startAssembly(t, spec)
	r := a.log.(*store)
	rec := changelog.Record{Kind: "k"}
	changed := a.log.Changed("s")
	txA := a.database.DB().WithContext(t.Context()).Begin()
	if txA.Error != nil {
		t.Fatalf("beginning the earlier transaction: %v", txA.Error)
	}
	defer func() { _ = txA.Rollback().Error }()
	if _, err := a.log.Append(txA, "s", rec); err != nil {
		t.Fatal(err)
	}
	ownerA := any(txA.Statement.ConnPool)
	func() {
		r.watch.mu.Lock()
		defer r.watch.mu.Unlock()
		for i := range r.watch.items {
			if sameWatchOwner(r.watch.items[i].owner, ownerA) {
				r.watch.items[i].next = time.Now().Add(30 * time.Minute)
				r.watch.items[i].delay = 30 * time.Minute
			}
		}
	}()
	if err := txA.Commit().Error; err != nil {
		t.Fatal(err)
	}
	txB := a.database.DB().WithContext(t.Context()).Begin()
	if txB.Error != nil {
		t.Fatalf("beginning the later transaction: %v", txB.Error)
	}
	defer func() { _ = txB.Rollback().Error }()
	if _, err := a.log.Append(txB, "s", rec); err != nil {
		t.Fatal(err)
	}
	waitClosed(t, changed, "Changed after a counter read reached the backed-off item of stream s")
}

// TestWatcherKeepsNonPointerOwnersSeparate checks owners that are not pointers never merge,
// compare across mismatched dynamic types without panicking, and settle on one counter read.
func TestWatcherKeepsNonPointerOwnersSeparate(t *testing.T) {
	type valueTx struct{ hook func() }
	w := newWatcher(watchInitialDelay)
	t0 := time.Unix(1000, 0)
	owner := valueTx{hook: func() {}}
	w.enqueue("s", 1, t0, owner)
	w.enqueue("s", 2, t0, owner)
	items := watchItemsOf(w)
	if len(items) != 2 {
		t.Fatalf("two appends under a non-pointer owner left %d items, want 2", len(items))
	}
	if items[0].position != 1 || items[1].position != 2 {
		t.Errorf("the items are at positions %d and %d, want 1 and 2", items[0].position, items[1].position)
	}
	due, _, _ := w.takeDue(t0)
	if len(due) != 2 {
		t.Fatalf("takeDue returned %d items, want 2", len(due))
	}
	if !w.settleStream("s", 5, false, t0, time.Hour) {
		t.Error("settleStream with the counter past both positions returned false")
	}
	if again, _, _ := w.takeDue(t0); len(again) != 0 {
		t.Errorf("after settleStream %d items are still due at the same instant", len(again))
	}
	type wrapTx struct{ inner any }
	for _, c := range []struct {
		name string
		a, b any
	}{
		{"int against string", wrapTx{1}, wrapTx{"x"}},
		{"pointer against struct", wrapTx{new(int)}, wrapTx{struct{}{}}},
		{"two fields against one", wrapTx{struct{ x, y int }{1, 2}}, wrapTx{struct{ x int }{1}}},
		{"two elements against one", wrapTx{[2]int{}}, wrapTx{[1]int{}}},
	} {
		if sameWatchOwner(c.a, c.b) {
			t.Errorf("sameWatchOwner treated %s as one owner", c.name)
		}
	}
}

// TestWatcherMergesOnlyEqualPointerOwners checks one stream merges appends only when their
// pointer owners are equal, keeping one item per different pointer and per non-pointer append.
func TestWatcherMergesOnlyEqualPointerOwners(t *testing.T) {
	w := newWatcher(watchInitialDelay)
	t0 := time.Unix(1000, 0)
	first, second := new(int), new(int)
	w.enqueue("s", 3, t0, first)
	w.enqueue("s", 1, t0, first)
	w.enqueue("s", 2, t0, second)
	w.enqueue("s", 4, t0, struct{ n int }{4})
	w.enqueue("s", 5, t0, struct{ n int }{4})
	items := watchItemsOf(w)
	if len(items) != 4 {
		t.Fatalf("the watcher holds %d items, want 4", len(items))
	}
	for i, want := range []int64{1, 2, 4, 5} {
		if items[i].position != want {
			t.Errorf("item %d is at position %d, want %d", i, items[i].position, want)
		}
	}
}

// TestWatcherSettleStreamLeavesOtherStreamsAndReschedulesUnreadItems checks a counter read
// affects only its own stream, reschedules a due item it misses, and does not drop items on a
// failed read.
func TestWatcherSettleStreamLeavesOtherStreamsAndReschedulesUnreadItems(t *testing.T) {
	w := newWatcher(watchInitialDelay)
	t0 := time.Unix(1000, 0)
	owner, other := new(int), new(int)
	w.enqueue("s", 2, t0, owner)
	w.enqueue("other", 1, t0, other)
	if w.settleStream("s", 1, false, t0, time.Hour) {
		t.Error("settleStream reported a close for a counter below the item's position")
	}
	items := watchItemsOf(w)
	if len(items) != 2 {
		t.Fatalf("after settling stream s the watcher holds %d items, want 2", len(items))
	}
	for _, item := range items {
		switch item.stream {
		case "s":
			if !item.next.Equal(t0.Add(watchInitialDelay)) || item.delay != 2*watchInitialDelay {
				t.Errorf("the unreached item on stream s is next %v with delay %v, want %v and %v",
					item.next, item.delay, t0.Add(watchInitialDelay), 2*watchInitialDelay)
			}
		case "other":
			if !item.next.Equal(t0) || item.delay != watchInitialDelay {
				t.Errorf("stream other's item changed to next %v with delay %v", item.next, item.delay)
			}
		default:
			t.Errorf("unexpected stream %q", item.stream)
		}
	}
	now := t0.Add(watchInitialDelay)
	if w.settleStream("s", 0, true, now, time.Hour) {
		t.Error("settleStream reported a close after a failed counter read")
	}
	for _, item := range watchItemsOf(w) {
		if item.stream != "s" {
			continue
		}
		if !item.next.Equal(now.Add(2*watchInitialDelay)) || item.delay != 4*watchInitialDelay {
			t.Errorf("after a failed read stream s's item is next %v with delay %v, want %v and %v",
				item.next, item.delay, now.Add(2*watchInitialDelay), 4*watchInitialDelay)
		}
	}
}

type valueConnPool struct {
	tx    *sql.Tx
	pool  *sql.DB
	label any
}

func (v valueConnPool) PrepareContext(ctx context.Context, query string) (*sql.Stmt, error) {
	return v.tx.PrepareContext(ctx, query)
}

func (v valueConnPool) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return v.tx.ExecContext(ctx, query, args...)
}

func (v valueConnPool) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	return v.tx.QueryContext(ctx, query, args...)
}

func (v valueConnPool) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	return v.tx.QueryRowContext(ctx, query, args...)
}

func (v valueConnPool) Commit() error               { return v.tx.Commit() }
func (v valueConnPool) Rollback() error             { return v.tx.Rollback() }
func (v valueConnPool) GetDBConn() (*sql.DB, error) { return v.pool, nil }

func valuePoolSession(t *testing.T, tx *gorm.DB, pool *sql.DB, label any) *gorm.DB {
	t.Helper()
	sqlTx, ok := tx.Statement.ConnPool.(*sql.Tx)
	if !ok {
		t.Fatalf("a transaction's connection pool is %T, want *sql.Tx", tx.Statement.ConnPool)
	}
	session := tx.Session(&gorm.Session{NewDB: true, Context: t.Context()})
	session.Statement.ConnPool = valueConnPool{tx: sqlTx, pool: pool, label: label}
	return session
}

// TestAppendThroughValueConnPoolDoesNotPanicOrHang checks appends whose session connection
// pool is a value type keep their own items, compare labels of different kinds without
// panicking, settle once committed, and leave later appends free to run.
func TestAppendThroughValueConnPoolDoesNotPanicOrHang(t *testing.T) {
	spec := sqliteSpec(changelog.Stream{Name: "s"})
	spec.changelog = map[string]any{"poll-interval": "1h", "retire-every": "1h"}
	a := startAssembly(t, spec)
	r := a.log.(*store)
	rec := changelog.Record{Kind: "k"}
	pool, err := a.database.DB().DB()
	if err != nil {
		t.Fatal(err)
	}
	tx := a.database.DB().WithContext(t.Context()).Begin()
	if tx.Error != nil {
		t.Fatalf("beginning the transaction: %v", tx.Error)
	}
	defer func() { _ = tx.Rollback().Error }()
	if pos, err := a.log.Append(valuePoolSession(t, tx, pool, 1), "s", rec); err != nil || pos != 1 {
		t.Fatalf("the first append through a value connection pool returned %d, %v, want 1, nil", pos, err)
	}
	if pos, err := a.log.Append(valuePoolSession(t, tx, pool, "x"), "s", rec); err != nil || pos != 2 {
		t.Fatalf("the second append through a value connection pool returned %d, %v, want 2, nil", pos, err)
	}
	items := watchItemsOf(r.watch)
	if len(items) != 2 {
		t.Fatalf("two appends through value connection pools left %d items, want 2", len(items))
	}
	if items[0].position != 1 || items[1].position != 2 {
		t.Errorf("the items are at positions %d and %d, want 1 and 2", items[0].position, items[1].position)
	}
	if err := tx.Commit().Error; err != nil {
		t.Fatalf("committing the transaction: %v", err)
	}
	eventually(t, "the value-pool items to settle", func() bool {
		return len(watchItemsOf(r.watch)) == 0
	})
	done := make(chan error, 1)
	go func() {
		done <- a.database.DB().WithContext(t.Context()).Transaction(func(tx *gorm.DB) error {
			_, err := a.log.Append(tx, "s", rec)
			return err
		})
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("a later plain append failed: %v", err)
		}
	case <-time.After(coretest.Scale(2 * time.Second)):
		t.Fatal("a later plain Append did not return within 2s")
	}
}
