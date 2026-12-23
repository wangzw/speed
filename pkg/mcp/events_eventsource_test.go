package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/vislake/speed/pkg/changelog"
	"github.com/vislake/speed/pkg/changelog/eventsource"
	"github.com/vislake/speed/pkg/db/sqlite"
	"github.com/vislake/speed/pkg/mcp/events"
)

type eventsourceOpenCall struct {
	ctx       context.Context
	caller    events.Caller
	arguments json.RawMessage
}

type eventsourceWrittenCall struct {
	written []events.Event
}

// eventsourceHookLog is an in-file changelog.Log double for the adapter's hooks
// tests. It answers from entries in memory and never closes its Changed channel.
type eventsourceHookLog struct {
	mu      sync.Mutex
	entries []changelog.Entry
	changed chan struct{}
}

func newEventsourceHookLog(entries ...changelog.Entry) *eventsourceHookLog {
	return &eventsourceHookLog{entries: entries, changed: make(chan struct{})}
}

func (l *eventsourceHookLog) Append(*gorm.DB, string, changelog.Record) (int64, error) {
	return 0, errors.New("eventsourceHookLog.Append is not used")
}

func (l *eventsourceHookLog) Read(_ *gorm.DB, _ string, after int64, limit int) (changelog.Page, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	var candidates []changelog.Entry
	for _, entry := range l.entries {
		if entry.Position > after {
			candidates = append(candidates, entry)
		}
	}
	more := len(candidates) > limit
	selected := candidates
	if more {
		selected = candidates[:limit]
	}
	next := after
	if len(selected) > 0 {
		next = selected[len(selected)-1].Position
	}
	return changelog.Page{Entries: selected, Next: next, More: more, Floor: 1}, nil
}

func (l *eventsourceHookLog) Latest(_ *gorm.DB, _ string) (int64, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	var latest int64
	for _, entry := range l.entries {
		if entry.Position > latest {
			latest = entry.Position
		}
	}
	return latest, nil
}

func (l *eventsourceHookLog) Changed(string) <-chan struct{} {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.changed
}

func openEventsourceHookDB(t *testing.T) *gorm.DB {
	t.Helper()
	handle, err := gorm.Open(sqlite.Dialector(filepath.Join(t.TempDir(), "eventsource-hooks.db")),
		&gorm.Config{Logger: logger.Discard})
	if err != nil {
		t.Fatalf("opening the SQLite handle: %v", err)
	}
	pool, err := handle.DB()
	if err != nil {
		t.Fatalf("reaching the SQLite pool: %v", err)
	}
	t.Cleanup(func() {
		if err := pool.Close(); err != nil {
			t.Errorf("closing the SQLite pool: %v", err)
		}
	})
	return handle
}

func eventsourceHookMatch(_ context.Context, entry changelog.Entry) (eventsource.Item, bool, error) {
	return eventsource.Item{
		ID:      entry.Key,
		Payload: map[string]any{"position": entry.Position},
	}, true, nil
}

func newEventsourceHookSource(t *testing.T, log changelog.Log, db *gorm.DB, pageSize int,
	open func(context.Context, events.Caller, json.RawMessage) (eventsource.Subscription, error),
) events.Source {
	t.Helper()
	source, err := eventsource.New(eventsource.Options{
		Log:      log,
		DB:       db,
		Stream:   "changes",
		PageSize: pageSize,
		Open:     open,
	})
	if err != nil {
		t.Fatalf("eventsource.New: %v", err)
	}
	return source
}

func newEventsourceHookSubscription(t *testing.T, log changelog.Log, db *gorm.DB, pageSize int,
	req streamRequest,
	open func(context.Context, events.Caller, json.RawMessage) (eventsource.Subscription, error),
) (*recordingFrames, *subscription) {
	t.Helper()
	return newEventsourceHookSubscriptionOn(t, newEventsourceHookSource(t, log, db, pageSize, open), req)
}

func newEventsourceHookSubscriptionOn(t *testing.T, source events.Source,
	req streamRequest,
) (*recordingFrames, *subscription) {
	t.Helper()
	rec, sub, _ := newSubscriptionOn(t, newFakeSource(), req)
	sub.calls = newSourceCalls(source, sub.logger)
	return rec, sub
}

// TestEventsourceHooksRecheck checks that closing the channel the
// subscription's Recheck returns runs the guard promptly and that Open saw the
// subscription's caller, arguments and ctx.
func TestEventsourceHooksRecheck(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		db := openEventsourceHookDB(t)
		log := newEventsourceHookLog()
		req := subscriptionRequest(t, pointer("0"))
		req.heartbeat = time.Hour
		req.arguments = json.RawMessage(`{"watch":"orders"}`)
		recheckCh := make(chan struct{})
		var mu sync.Mutex
		var opens []eventsourceOpenCall
		recheckCalls := 0
		open := func(ctx context.Context, caller events.Caller,
			arguments json.RawMessage,
		) (eventsource.Subscription, error) {
			mu.Lock()
			opens = append(opens, eventsourceOpenCall{
				ctx: ctx, caller: caller,
				arguments: append(json.RawMessage(nil), arguments...),
			})
			mu.Unlock()
			return eventsource.Subscription{
				Match: eventsourceHookMatch,
				Recheck: func() <-chan struct{} {
					mu.Lock()
					recheckCalls++
					mu.Unlock()
					return recheckCh
				},
			}, nil
		}
		rec, sub := newEventsourceHookSubscription(t, log, db, 1, req, open)
		sub.guardEvery = time.Hour
		var guardMu sync.Mutex
		var guardRuns []time.Time
		sub.guard = func(context.Context) (verdict, error) {
			guardMu.Lock()
			guardRuns = append(guardRuns, time.Now())
			guardMu.Unlock()
			return verdict{}, nil
		}
		runs := func() []time.Time {
			guardMu.Lock()
			defer guardMu.Unlock()
			return append([]time.Time(nil), guardRuns...)
		}
		countRechecks := func() int {
			mu.Lock()
			defer mu.Unlock()
			return recheckCalls
		}
		openSnapshot := func() []eventsourceOpenCall {
			mu.Lock()
			defer mu.Unlock()
			return append([]eventsourceOpenCall(nil), opens...)
		}

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		outcome := startSubscriptionRun(sub, ctx)
		synctest.Wait()
		if got := runs(); len(got) != 1 {
			t.Fatalf("the guard ran %d times before the recheck, want 1", len(got))
		}
		if got := countRechecks(); got == 0 {
			t.Fatal("the subscription's Recheck was not called before the recheck channel closed")
		}
		gotOpens := openSnapshot()
		if len(gotOpens) != 1 {
			t.Fatalf("Options.Open was called %d times, want 1", len(gotOpens))
		}
		wantCaller := events.Caller{Account: "alice", Tenant: "acme"}
		if gotOpens[0].caller != wantCaller {
			t.Errorf("Open received caller %+v, want %+v", gotOpens[0].caller, wantCaller)
		}
		if string(gotOpens[0].arguments) != string(req.arguments) {
			t.Errorf("Open received arguments %s, want %s", gotOpens[0].arguments, req.arguments)
		}
		select {
		case <-gotOpens[0].ctx.Done():
			t.Fatal("Open's ctx ended while the subscription was active")
		default:
		}

		closedAt := time.Now()
		close(recheckCh)
		time.Sleep(time.Second)
		synctest.Wait()
		got := runs()
		if len(got) != 2 {
			t.Fatalf("the guard ran %d times after closing the recheck channel, want 2", len(got))
		}
		if gap := got[1].Sub(closedAt); gap > time.Second {
			t.Errorf("the recheck ran the guard %v after closing the channel, want promptly", gap)
		}
		time.Sleep(10 * time.Second)
		synctest.Wait()
		if got := len(runs()); got != 2 {
			t.Errorf("the guard ran %d times in all with an hour period, want 2", got)
		}
		requireFrames(t, rec, "active")

		cancel()
		result := waitSubscription(t, outcome)
		if result.refused != nil || result.cause != nil {
			t.Fatalf("run returned (%v, %v)", result.refused, result.cause)
		}
		select {
		case <-gotOpens[0].ctx.Done():
		default:
			t.Error("Open's ctx did not end with the subscription")
		}
	})
}

// TestEventsourceHooksWritten checks that the subscription's Written receives
// the events written to the subscriber once per page, in order.
func TestEventsourceHooksWritten(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		db := openEventsourceHookDB(t)
		now := time.Now()
		log := newEventsourceHookLog(
			changelog.Entry{Stream: "changes", Position: 1, Key: "e1", Tenant: "acme", At: now},
			changelog.Entry{Stream: "changes", Position: 2, Key: "e2", Tenant: "acme", At: now.Add(time.Second)},
		)
		req := subscriptionRequest(t, pointer("0"))
		req.heartbeat = time.Hour
		req.arguments = json.RawMessage(`{"watch":"orders"}`)
		var mu sync.Mutex
		var calls []eventsourceWrittenCall
		open := func(context.Context, events.Caller,
			json.RawMessage,
		) (eventsource.Subscription, error) {
			return eventsource.Subscription{
				Match: eventsourceHookMatch,
				Written: func(_ context.Context, evs []events.Event) {
					mu.Lock()
					calls = append(calls, eventsourceWrittenCall{
						written: append([]events.Event(nil), evs...),
					})
					mu.Unlock()
				},
			}, nil
		}
		rec, sub := newEventsourceHookSubscription(t, log, db, 1, req, open)
		sub.guardEvery = time.Hour

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		outcome := startSubscriptionRun(sub, ctx)
		synctest.Wait()
		if !sub.calls.reportsWrites() {
			t.Error("the runner does not treat the subscription's stream as a write reporter")
		}
		mu.Lock()
		gotCalls := append([]eventsourceWrittenCall(nil), calls...)
		mu.Unlock()
		if len(gotCalls) != 2 {
			t.Fatalf("the subscription's Written was called %d times, want once per page (2)", len(gotCalls))
		}
		frames := requireFrames(t, rec, "active", "event", "event")
		var frameIDs, reportedIDs []string
		for _, call := range rec.successfulEvents() {
			frameIDs = append(frameIDs, call.event.ID)
		}
		for _, call := range gotCalls {
			if len(call.written) != 1 {
				t.Errorf("a page report carried %d events, want 1: %+v", len(call.written), call.written)
			}
			for _, event := range call.written {
				reportedIDs = append(reportedIDs, event.ID)
			}
		}
		if want := []string{"e1", "e2"}; !reflect.DeepEqual(frameIDs, want) {
			t.Errorf("the event frames wrote %v, want %v", frameIDs, want)
		}
		if !reflect.DeepEqual(reportedIDs, frameIDs) {
			t.Errorf("Written received IDs %v, want the frame IDs in order %v", reportedIDs, frameIDs)
		}
		if len(frames) == 0 {
			t.Fatal("no frames were recorded")
		}

		cancel()
		result := waitSubscription(t, outcome)
		if result.refused != nil || result.cause != nil {
			t.Fatalf("run returned (%v, %v)", result.refused, result.cause)
		}
	})
}

// TestEventsourceHooksAbsent checks that a subscription without hooks opens a
// stream that is not a write reporter or rechecker and runs the guard only
// periodically.
func TestEventsourceHooksAbsent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		db := openEventsourceHookDB(t)
		log := newEventsourceHookLog()
		req := subscriptionRequest(t, pointer("0"))
		req.heartbeat = time.Hour
		open := func(context.Context, events.Caller,
			json.RawMessage,
		) (eventsource.Subscription, error) {
			return eventsource.Subscription{Match: eventsourceHookMatch}, nil
		}
		rec, sub := newEventsourceHookSubscription(t, log, db, 1, req, open)
		sub.guardEvery = time.Hour
		var mu sync.Mutex
		guardCalls := 0
		sub.guard = func(context.Context) (verdict, error) {
			mu.Lock()
			guardCalls++
			mu.Unlock()
			return verdict{}, nil
		}
		count := func() int {
			mu.Lock()
			defer mu.Unlock()
			return guardCalls
		}

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		outcome := startSubscriptionRun(sub, ctx)
		synctest.Wait()
		if sub.calls.reportsWrites() {
			t.Error("the runner treats the stream as a write reporter")
		}
		if _, ok := sub.calls.opened().(events.Rechecker); ok {
			t.Error("the stream implements events.Rechecker")
		}
		if got := count(); got != 1 {
			t.Fatalf("the guard ran %d times after opening, want 1", got)
		}
		time.Sleep(10 * time.Second)
		synctest.Wait()
		if got := count(); got != 1 {
			t.Errorf("the guard ran %d times over the period, want 1", got)
		}
		requireFrames(t, rec, "active")

		cancel()
		result := waitSubscription(t, outcome)
		if result.refused != nil || result.cause != nil {
			t.Fatalf("run returned (%v, %v)", result.refused, result.cause)
		}
	})
}

// TestEventsourceHooksPerSubscription checks that two subscriptions of one
// source get the stream shapes their own Open results ask for.
func TestEventsourceHooksPerSubscription(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		db := openEventsourceHookDB(t)
		log := newEventsourceHookLog()
		open := func(_ context.Context, _ events.Caller,
			arguments json.RawMessage,
		) (eventsource.Subscription, error) {
			var args struct {
				Recheck bool `json:"recheck"`
				Written bool `json:"written"`
			}
			if err := json.Unmarshal(arguments, &args); err != nil {
				return eventsource.Subscription{}, err
			}
			sub := eventsource.Subscription{Match: eventsourceHookMatch}
			if args.Recheck {
				sub.Recheck = func() <-chan struct{} { return nil }
			}
			if args.Written {
				sub.Written = func(context.Context, []events.Event) {}
			}
			return sub, nil
		}
		source := newEventsourceHookSource(t, log, db, 1, open)
		reqWithHooks := subscriptionRequest(t, pointer("0"))
		reqWithHooks.heartbeat = time.Hour
		reqWithHooks.arguments = json.RawMessage(`{"recheck":true,"written":true}`)
		reqWithoutHooks := subscriptionRequest(t, pointer("0"))
		reqWithoutHooks.heartbeat = time.Hour
		reqWithoutHooks.arguments = json.RawMessage(`{}`)
		rec1, sub1 := newEventsourceHookSubscriptionOn(t, source, reqWithHooks)
		rec2, sub2 := newEventsourceHookSubscriptionOn(t, source, reqWithoutHooks)
		sub1.guardEvery = time.Hour
		sub2.guardEvery = time.Hour

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		outcome1 := startSubscriptionRun(sub1, ctx)
		outcome2 := startSubscriptionRun(sub2, ctx)
		synctest.Wait()
		if !sub1.calls.reportsWrites() {
			t.Error("the first subscription's stream is not a write reporter")
		}
		if sub2.calls.reportsWrites() {
			t.Error("the second subscription's stream is a write reporter")
		}
		if _, ok := sub1.calls.opened().(events.Rechecker); !ok {
			t.Error("the first subscription's stream is not a rechecker")
		}
		if _, ok := sub2.calls.opened().(events.Rechecker); ok {
			t.Error("the second subscription's stream is a rechecker")
		}
		requireFrames(t, rec1, "active")
		requireFrames(t, rec2, "active")

		cancel()
		result1 := waitSubscription(t, outcome1)
		result2 := waitSubscription(t, outcome2)
		if result1.refused != nil || result1.cause != nil {
			t.Fatalf("the first run returned (%v, %v)", result1.refused, result1.cause)
		}
		if result2.refused != nil || result2.cause != nil {
			t.Fatalf("the second run returned (%v, %v)", result2.refused, result2.cause)
		}
	})
}

// TestEventsourceHooksPerSubscriptionOneHookEach checks that a source opens
// each single-hook stream shape for the subscription that asks for only it.
func TestEventsourceHooksPerSubscriptionOneHookEach(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		db := openEventsourceHookDB(t)
		log := newEventsourceHookLog()
		open := func(_ context.Context, _ events.Caller,
			arguments json.RawMessage,
		) (eventsource.Subscription, error) {
			var args struct {
				Recheck bool `json:"recheck"`
				Written bool `json:"written"`
			}
			if err := json.Unmarshal(arguments, &args); err != nil {
				return eventsource.Subscription{}, err
			}
			sub := eventsource.Subscription{Match: eventsourceHookMatch}
			if args.Recheck {
				sub.Recheck = func() <-chan struct{} { return nil }
			}
			if args.Written {
				sub.Written = func(context.Context, []events.Event) {}
			}
			return sub, nil
		}
		source := newEventsourceHookSource(t, log, db, 1, open)
		reqWritten := subscriptionRequest(t, pointer("0"))
		reqWritten.heartbeat = time.Hour
		reqWritten.arguments = json.RawMessage(`{"written":true}`)
		reqRecheck := subscriptionRequest(t, pointer("0"))
		reqRecheck.heartbeat = time.Hour
		reqRecheck.arguments = json.RawMessage(`{"recheck":true}`)
		rec1, sub1 := newEventsourceHookSubscriptionOn(t, source, reqWritten)
		rec2, sub2 := newEventsourceHookSubscriptionOn(t, source, reqRecheck)
		sub1.guardEvery = time.Hour
		sub2.guardEvery = time.Hour

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		outcome1 := startSubscriptionRun(sub1, ctx)
		outcome2 := startSubscriptionRun(sub2, ctx)
		synctest.Wait()
		if !sub1.calls.reportsWrites() {
			t.Error("the Written-only subscription's stream is not a write reporter")
		}
		if _, ok := sub1.calls.opened().(events.Rechecker); ok {
			t.Error("the Written-only subscription's stream is a rechecker")
		}
		if sub2.calls.reportsWrites() {
			t.Error("the Recheck-only subscription's stream is a write reporter")
		}
		if _, ok := sub2.calls.opened().(events.Rechecker); !ok {
			t.Error("the Recheck-only subscription's stream is not a rechecker")
		}
		requireFrames(t, rec1, "active")
		requireFrames(t, rec2, "active")

		cancel()
		result1 := waitSubscription(t, outcome1)
		result2 := waitSubscription(t, outcome2)
		if result1.refused != nil || result1.cause != nil {
			t.Fatalf("the Written-only run returned (%v, %v)", result1.refused, result1.cause)
		}
		if result2.refused != nil || result2.cause != nil {
			t.Fatalf("the Recheck-only run returned (%v, %v)", result2.refused, result2.cause)
		}
	})
}

// TestEventsourceHooksClose checks that the subscription's Close runs once,
// after the last Written call has returned and after Open's ctx ended.
func TestEventsourceHooksClose(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		db := openEventsourceHookDB(t)
		now := time.Now()
		log := newEventsourceHookLog(
			changelog.Entry{Stream: "changes", Position: 1, Key: "e1", Tenant: "acme", At: now},
			changelog.Entry{Stream: "changes", Position: 2, Key: "e2", Tenant: "acme", At: now.Add(time.Second)},
			changelog.Entry{Stream: "changes", Position: 3, Key: "e3", Tenant: "acme", At: now.Add(2 * time.Second)},
		)
		req := subscriptionRequest(t, pointer("0"))
		req.heartbeat = time.Hour
		req.arguments = json.RawMessage(`{"watch":"orders"}`)
		var mu sync.Mutex
		var trace []string
		var openCtx context.Context
		writtenCalls := 0
		var writtenEvents []events.Event
		openCtxDoneAtWritten := false
		closeCalls := 0
		open := func(ctx context.Context, _ events.Caller,
			_ json.RawMessage,
		) (eventsource.Subscription, error) {
			mu.Lock()
			openCtx = ctx
			mu.Unlock()
			return eventsource.Subscription{
				Match: eventsourceHookMatch,
				Written: func(_ context.Context, evs []events.Event) {
					mu.Lock()
					writtenCalls++
					writtenEvents = append([]events.Event(nil), evs...)
					select {
					case <-openCtx.Done():
						openCtxDoneAtWritten = true
					default:
					}
					trace = append(trace, "written:start")
					mu.Unlock()
					time.Sleep(time.Second)
					mu.Lock()
					trace = append(trace, "written:end")
					mu.Unlock()
				},
				Close: func() {
					mu.Lock()
					closeCalls++
					trace = append(trace, "close")
					mu.Unlock()
				},
			}, nil
		}
		rec, sub := newEventsourceHookSubscription(t, log, db, 3, req, open)
		sub.guardEvery = time.Hour
		rec.failEventAt = 2
		rec.eventErr = errors.New("the socket broke")
		outcome := startSubscriptionRun(sub, context.Background())
		result := waitSubscription(t, outcome)
		if result.refused != nil || result.cause != nil {
			t.Fatalf("run returned (%v, %v)", result.refused, result.cause)
		}
		requireFrames(t, rec, "active", "event", "event(failed)")
		mu.Lock()
		gotTrace := append([]string(nil), trace...)
		gotWrittenCalls := writtenCalls
		gotWrittenEvents := append([]events.Event(nil), writtenEvents...)
		gotCloseCalls := closeCalls
		gotOpenCtxDone := openCtxDoneAtWritten
		mu.Unlock()
		if gotWrittenCalls != 1 {
			t.Fatalf("the subscription's Written was called %d times, want 1", gotWrittenCalls)
		}
		if len(gotWrittenEvents) != 1 || gotWrittenEvents[0].ID != "e1" {
			t.Errorf("Written received %+v, want only e1", gotWrittenEvents)
		}
		if !gotOpenCtxDone {
			t.Error("Written did not find Open's ctx done")
		}
		wantTrace := []string{"written:start", "written:end", "close"}
		if !reflect.DeepEqual(gotTrace, wantTrace) {
			t.Errorf("the trace is %v, want %v", gotTrace, wantTrace)
		}
		if gotCloseCalls != 1 {
			t.Errorf("the subscription's Close was called %d times, want 1", gotCloseCalls)
		}
	})
}
