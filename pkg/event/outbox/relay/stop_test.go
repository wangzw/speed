package relay

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/db"
	"github.com/vislake/speed/pkg/event"
)

const (
	readFailed     = "outbox: reading the staged events failed; they stay staged"
	removalFailed  = "outbox: a published event's row could not be removed"
	giveBackFailed = "outbox: a refused event's row could not be given back"
	refusedByBus   = "outbox: the bus refused a staged event"
)

// logged reports whether written holds a record at level or above whose message
// starts with prefix.
func logged(written *records, level slog.Level, prefix string) bool {
	return slices.ContainsFunc(written.atLeast(level), func(m string) bool { return strings.HasPrefix(m, prefix) })
}

func within(cond func() bool) bool {
	deadline := time.Now().Add(coretest.Scale(settle))
	for !cond() {
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(5 * time.Millisecond)
	}
	return true
}

func (r *records) delays(message string) []time.Duration {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []time.Duration
	for _, rec := range r.kept {
		rec.Attrs(func(a slog.Attr) bool {
			if rec.Message == message && a.Key == "retry_in" {
				out = append(out, a.Value.Duration())
			}
			return true
		})
	}
	return out
}

func failing(t *testing.T, database db.Database, picks func(tx *gorm.DB) bool, err error) {
	t.Helper()
	hook := func(tx *gorm.DB) {
		if picks(tx) {
			_ = tx.AddError(err)
		}
	}
	cb := database.DB().Callback()
	if rerr := errors.Join(cb.Raw().Before("gorm:raw").Register("case:failing", hook),
		cb.Row().Before("gorm:row").Register("case:failing", hook)); rerr != nil {
		t.Fatalf("registering the failing statement: %v", rerr)
	}
}

// TestAReadCutShortByTheCancelledWorkIsNotAFailure checks that a read failing
// because the relay's work was cancelled is recorded at Debug and does not put
// the next read off.
func TestAReadCutShortByTheCancelledWorkIsNotAFailure(t *testing.T) {
	onEachEngine(t, func(t *testing.T, e engine, dsn string) {
		written := &records{}
		r := newLogged(t, migrated(t, e, dsn), newRecordingBus("idle", &ledger{}), quick, slog.New(written))
		r.start(t.Context())
		// Cancelled without the stop, which would end the loop at its next turn.
		r.cancelWork()
		var delays []time.Duration
		if !within(func() bool { delays = written.delays(readFailed); return len(delays) >= 2 }) {
			t.Fatalf("the relay recorded %d failed reads after its work was cancelled, want at least 2", len(delays))
		}
		if got := written.atLeast(slog.LevelInfo); len(got) != 0 {
			t.Errorf("the relay recorded %q for reads its cancelled work cut short", got)
		}
		for _, d := range delays {
			if d != quick.poll {
				t.Errorf("a read the cancelled work cut short put the next off by %v, want the poll, %v", d, quick.poll)
			}
		}
	})
}

// TestARemovalCutShortByTheStopStageIsNotAFailure checks that a published
// event's row whose removal the stop stage's cancellation cut short leaves no
// record above Debug.
func TestARemovalCutShortByTheStopStageIsNotAFailure(t *testing.T) {
	onEachEngine(t, func(t *testing.T, e engine, dsn string) {
		database := migrated(t, e, dsn)
		held := make(chan struct{})
		// It accepts once its context ends, as the in-process bus does with a late subscriber.
		bus := funcBus{publish: func(ctx context.Context, _ event.Event) error {
			close(held)
			<-ctx.Done()
			return nil
		}}
		short := quick
		short.grace, short.cutoff = 50*time.Millisecond, coretest.Scale(settle)
		written := &records{}
		r := newLogged(t, database, bus, short, slog.New(written))
		r.start(t.Context())
		stageBacklog(t, database, r, 1)
		select {
		case <-held:
		case <-time.After(coretest.Scale(settle)):
			t.Fatal("the relay never began publishing")
		}
		err := r.stop(context.Background())
		if err == nil || !strings.Contains(err.Error(), fmt.Sprintf("grace of %v ran out", short.grace)) {
			t.Fatalf("the stop stage returned %v, want the report that its grace ran out and its loop ended", err)
		}
		if got := written.atLeast(slog.LevelInfo); len(got) != 0 {
			t.Errorf("the relay recorded %q for a removal the stop stage cut short", got)
		}
		if !logged(written, slog.LevelDebug, removalFailed) {
			t.Errorf("the relay recorded %q, want a Debug record starting %q", written.atLeast(slog.LevelDebug),
				removalFailed)
		}
	})
}

// TestARelayFailureWhileItsWorkIsLiveIsAnError checks that a claim or a removal
// failing while the relay's work is live is recorded as an error, whether its
// error carries a cancellation or a deadline.
func TestARelayFailureWhileItsWorkIsLiveIsAnError(t *testing.T) {
	claims := func(tx *gorm.DB) bool { rows, _ := tx.Get("rows"); return rows == true }
	removes := func(tx *gorm.DB) bool { return strings.HasPrefix(tx.Statement.SQL.String(), "DELETE ") }
	statements := []struct {
		name  string
		picks func(tx *gorm.DB) bool
		want  string
	}{
		{"claim", claims, readFailed},
		{"removal", removes, "outbox: a published event's row could not be removed"},
	}
	for _, s := range statements {
		for _, cause := range []error{context.Canceled, context.DeadlineExceeded} {
			t.Run(s.name+"/"+cause.Error(), func(t *testing.T) {
				onEachEngine(t, func(t *testing.T, e engine, dsn string) {
					database := migrated(t, e, dsn)
					failing(t, database, s.picks, fmt.Errorf("the statement gave up: %w", cause))
					written := &records{}
					r := newLogged(t, database, newRecordingBus("accepting", &ledger{}), quick, slog.New(written))
					r.handle = r.handle.Session(&gorm.Session{Logger: r.handle.Logger.LogMode(logger.Silent)})
					r.start(t.Context())
					stageBacklog(t, database, r, 1)
					if !within(func() bool {
						return slices.ContainsFunc(written.atLeast(slog.LevelError),
							func(m string) bool { return strings.HasPrefix(m, s.want) })
					}) {
						t.Fatalf("the relay recorded %q, want an error starting %q", written.atLeast(slog.LevelDebug), s.want)
					}
				})
			})
		}
	}
}

// during runs do before every statement picks chooses, on the statement's way to
// the database.
func during(t *testing.T, database db.Database, picks func(tx *gorm.DB) bool, do func(tx *gorm.DB)) {
	t.Helper()
	if err := database.DB().Callback().Raw().Before("gorm:raw").Register("case:during", func(tx *gorm.DB) {
		if picks(tx) {
			do(tx)
		}
	}); err != nil {
		t.Fatalf("registering the hook on the statement: %v", err)
	}
}

// TestAGiveBackTheStopCutShortIsNotAFailure checks that a refused event's row
// whose give-back the stop's cancellation cut short is recorded at Debug alone,
// with no warning of the refusal, while a give-back failing on a live work
// context, or once the work context passed its deadline, is still an error
// followed by that warning.
func TestAGiveBackTheStopCutShortIsNotAFailure(t *testing.T) {
	refuses := func(tx *gorm.DB) bool { return strings.Contains(tx.Statement.SQL.String(), "attempts = attempts + 1") }
	gaveUp := func(cause error) error { return fmt.Errorf("the statement gave up: %w", cause) }
	cases := []struct {
		name   string
		during func(r *relay, tx *gorm.DB)
		failed bool
	}{
		{"the stop cancels the work", func(r *relay, _ *gorm.DB) { r.cancelWork() }, false},
		{"the work is live and the statement fails", func(_ *relay, tx *gorm.DB) {
			_ = tx.AddError(errors.New("the database went away"))
		}, true},
		{"the work is live and the error carries a cancellation", func(_ *relay, tx *gorm.DB) {
			_ = tx.AddError(gaveUp(context.Canceled))
		}, true},
		{"the work passed its deadline", func(r *relay, tx *gorm.DB) {
			r.work, r.cancelWork = context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
			_ = tx.AddError(gaveUp(context.DeadlineExceeded))
		}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			onEachEngine(t, func(t *testing.T, e engine, dsn string) {
				database := migrated(t, e, dsn)
				written := &records{}
				bus := funcBus{publish: func(context.Context, event.Event) error { return errRefused }}
				r := newLogged(t, database, bus, quick, slog.New(written))
				r.handle = r.handle.Session(&gorm.Session{Logger: r.handle.Logger.LogMode(logger.Silent)})
				during(t, database, refuses, func(tx *gorm.DB) { tc.during(r, tx) })
				stageBacklog(t, database, r, 1)
				held, err := r.claim()
				if err != nil || len(held) != 1 {
					t.Fatalf("the relay claimed %+v (%v), want the one row", held, err)
				}
				r.relayOne(held[0])
				switch {
				case tc.failed && (!logged(written, slog.LevelError, giveBackFailed) ||
					!logged(written, slog.LevelWarn, refusedByBus)):
					t.Errorf("the relay recorded %q, want an error starting %q and a warning starting %q",
						written.atLeast(slog.LevelDebug), giveBackFailed, refusedByBus)
				case !tc.failed && len(written.atLeast(slog.LevelInfo)) != 0:
					t.Errorf("the relay recorded %q for a give-back the stop cut short", written.atLeast(slog.LevelInfo))
				case !tc.failed && !logged(written, slog.LevelDebug, giveBackFailed):
					t.Errorf("the relay recorded %q, want a Debug record starting %q", written.atLeast(slog.LevelDebug),
						giveBackFailed)
				}
			})
		})
	}
}

func stageBacklog(t *testing.T, database db.Database, r *relay, n int) []string {
	t.Helper()
	var ids []string
	err := database.DB().WithContext(t.Context()).Transaction(func(tx *gorm.DB) error {
		for i := range n {
			id := event.NewID()
			ids = append(ids, id)
			if err := r.Stage(tx, event.Event{ID: id, Type: "order.placed", Payload: placed{OrderID: orderID(i)}}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("staging the backlog: %v", err)
	}
	return ids
}

func dueUnclaimed(t *testing.T, database db.Database, r *relay) int64 {
	t.Helper()
	var n int64
	query := `SELECT count(*) FROM ` + tableName + ` WHERE claimed_by IS NULL AND available_at <= ` + r.sql.now
	if err := database.DB().Raw(query).Row().Scan(&n); err != nil {
		t.Fatalf("counting the due rows: %v", err)
	}
	return n
}

func stopDuring(t *testing.T, r *relay, hold chan struct{}) {
	t.Helper()
	stopped := make(chan error, 1)
	go func() { stopped <- r.stop(context.Background()) }()
	if !eventually(r.isStopping) {
		t.Fatalf("the stop stage never began")
	}
	close(hold)
	if err := <-stopped; err != nil {
		t.Fatalf("stopping the relay: %v", err)
	}
}

// The stop stage lets the publish under way finish, publishes nothing
// more, and gives every row the relay still held back, due at once.
func TestTheRelayStopsWithoutLosingStagedRows(t *testing.T) {
	onEachEngine(t, func(t *testing.T, e engine, dsn string) {
		database := migrated(t, e, dsn)
		l := &ledger{}
		bus := newRecordingBus("stopping", l)
		hold, held := make(chan struct{}), make(chan event.Event, 1)
		bus.hold, bus.held = hold, held
		long := quick
		long.claim = time.Hour
		stopping := newQuick(t, database, bus, long)
		stopping.start(t.Context())

		ids := stageBacklog(t, database, stopping, 3)
		select {
		case <-held:
		case <-time.After(settle):
			t.Fatalf("the relay never began publishing the backlog")
		}
		stopDuring(t, stopping, hold)
		if got := idsOf(l.events()); len(got) != 1 || got[0] != ids[0] {
			t.Fatalf("the stopping relay published %v, want the one under way, %s", got, ids[0])
		}
		if n := claimedBy(t, database, stopping.token); n != 0 {
			t.Errorf("the stopped relay still holds %d rows", n)
		}
		if n := dueUnclaimed(t, database, stopping); n != 2 {
			t.Errorf("%d rows are due and unclaimed after the stop, want the 2 the relay never published", n)
		}

		next := newQuick(t, e.open(t, dsn), newRecordingBus("next", l), quick)
		next.start(t.Context())
		if !eventually(func() bool { return l.count() >= len(ids) && stagedRows(t, database) == 0 }) {
			t.Fatalf("the relays published %v across the stop, want every one of %v", idsOf(l.events()), ids)
		}
		seen := map[string]int{}
		for _, evt := range l.events() {
			seen[evt.ID]++
		}
		for _, id := range ids {
			if seen[id] != 1 {
				t.Errorf("event %s was published %d times across the stop, want once", id, seen[id])
			}
		}
	})
}

// The stop stage gives back the rows the stopping relay holds and no
// other relay's.
func TestTheStopStageGivesBackTheRelaysOwnRowsAlone(t *testing.T) {
	onEachEngine(t, func(t *testing.T, e engine, dsn string) {
		database := migrated(t, e, dsn)
		l := &ledger{}
		bus := newRecordingBus("stopping", l)
		hold, held := make(chan struct{}), make(chan event.Event, 1)
		bus.hold, bus.held = hold, held
		stopping := newQuick(t, database, bus, quick)
		ids := stageBacklog(t, database, stopping, 3)

		// Another replica's relay has claimed the first row and is publishing
		// it.
		busy := quick
		busy.batch, busy.claim = 1, time.Hour
		other := newQuick(t, e.open(t, dsn), newRecordingBus("other", &ledger{}), busy)
		taken, err := other.claim()
		if err != nil || len(taken) != 1 || taken[0].eventID != ids[0] {
			t.Fatalf("the other relay claimed %+v (%v), want the first row", taken, err)
		}

		stopping.start(t.Context())
		select {
		case evt := <-held:
			if evt.ID != ids[1] {
				t.Fatalf("the stopping relay began publishing %s, want %s", evt.ID, ids[1])
			}
		case <-time.After(settle):
			t.Fatalf("the relay never began publishing the rows no other relay holds")
		}
		stopDuring(t, stopping, hold)

		if met := refusalOf(t, database, ids[0]); met.claimedBy != other.token || met.dueIn <= 0 {
			t.Errorf("after another relay stopped, the row this one is publishing is claimed by %q and falls "+
				"due in %v, want it still held by %q", met.claimedBy, met.dueIn, other.token)
		}
		if n := claimedBy(t, database, stopping.token); n != 0 {
			t.Errorf("the stopped relay still holds %d rows", n)
		}
		if n := dueUnclaimed(t, database, stopping); n != 1 {
			t.Errorf("%d rows are due and unclaimed after the stop, want the one the stopped relay held and "+
				"never published", n)
		}
		if got := idsOf(l.events()); len(got) != 1 || got[0] != ids[1] {
			t.Errorf("the stopping relay published %v, want the one under way, %s", got, ids[1])
		}
	})
}

// A publish cut off by the stop stage's grace is cancelled and reported, the
// event stays staged, and the next relay publishes it.
func TestAPublishCutShortAtTheStopStageLeavesItsEventStaged(t *testing.T) {
	onEachEngine(t, func(t *testing.T, e engine, dsn string) {
		database := migrated(t, e, dsn)
		l := &ledger{}
		bus := newRecordingBus("stuck", l)
		held := make(chan event.Event, 1)
		bus.hold, bus.held = make(chan struct{}), held
		short := quick
		short.grace = 200 * time.Millisecond
		written := &records{}
		stuck := newLogged(t, database, bus, short, slog.New(written))
		stuck.start(t.Context())

		ids := stageBacklog(t, database, stuck, 1)
		select {
		case <-held:
		case <-time.After(settle):
			t.Fatalf("the relay never began publishing")
		}
		began := time.Now()
		if err := stuck.stop(context.Background()); err == nil {
			t.Errorf("the stop stage cut a publish short and reported nothing")
		}
		if took := time.Since(began); took > short.grace+short.cutoff+time.Second {
			t.Errorf("the stop stage took %v, want it bounded by its grace of %v", took, short.grace)
		}
		var attempts int
		if err := database.DB().Raw(`SELECT attempts FROM `+tableName+` WHERE event_id = ?`, ids[0]).
			Row().Scan(&attempts); err != nil {
			t.Fatalf("reading the row cut short: %v", err)
		}
		if attempts != 0 || dueUnclaimed(t, database, stuck) != 1 {
			t.Errorf("the row cut short carries %d attempts and %d rows are due and unclaimed, want it given "+
				"back as it was", attempts, dueUnclaimed(t, database, stuck))
		}
		if got := written.atLeast(slog.LevelWarn); len(got) != 0 {
			t.Errorf("the relay recorded %q for a publish the stop stage cut short, which nothing refused", got)
		}

		next := newQuick(t, e.open(t, dsn), newRecordingBus("next", l), quick)
		next.start(t.Context())
		if !eventually(func() bool { return l.count() == 1 }) {
			t.Fatalf("the event cut short at the stop was never published")
		}
		if got := idsOf(l.events()); got[0] != ids[0] {
			t.Errorf("the next relay published %v, want %s", got, ids[0])
		}
	})
}

// A relay that never started stops and closes without complaint, and
// stopping twice is stopping once.
func TestARelayThatNeverStartedStopsCleanly(t *testing.T) {
	onEachEngine(t, func(t *testing.T, e engine, dsn string) {
		database := migrated(t, e, dsn)
		idle, err := newRelay(database, newRecordingBus("idle", &ledger{}), discard, quick)
		if err != nil {
			t.Fatalf("building the relay: %v", err)
		}
		ids := stageBacklog(t, database, idle, 1)
		for range 2 {
			if err := idle.stop(context.Background()); err != nil {
				t.Errorf("stopping a relay that never started: %v", err)
			}
		}
		idle.start(t.Context())
		if n := stagedRows(t, database); n != 1 {
			t.Errorf("the table holds %d rows, want the one staged before the stop", n)
		}

		l := &ledger{}
		next := newQuick(t, database, newRecordingBus("next", l), quick)
		next.start(t.Context())
		if !eventually(func() bool { return l.count() == 1 }) || idsOf(l.events())[0] != ids[0] {
			t.Errorf("the next relay published %v, want %s", idsOf(l.events()), ids[0])
		}
	})
}
