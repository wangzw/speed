package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	nethttp "net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"

	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/mcp/events"
	"github.com/vislake/speed/pkg/mcp/eventsclient"
)

const subscriptionTestEventName = "orders.shipped"

type panickingMarshalPayload struct{}

func (panickingMarshalPayload) MarshalJSON() ([]byte, error) {
	panic("the payload marshaler panicked")
}

type frameCall struct {
	kind      string
	cursor    string
	truncated bool
	name      string
	event     events.Event
	data      json.RawMessage
	reason    *jsonrpc.Error
	err       error
	at        time.Time
}

type recordingFrames struct {
	mu sync.Mutex

	calls      []frameCall
	eventCount int

	failEventAt int
	eventErr    error

	activeErr     error
	beatErr       error
	failedErr     error
	terminatedErr error
	endErr        error

	onActive     func(cursor string, truncated bool)
	onEvent      func(index int, event events.Event)
	onBeat       func(cursor string)
	onFailed     func(reason *jsonrpc.Error)
	onTerminated func(reason *jsonrpc.Error)
	onEnd        func()
}

func (f *recordingFrames) record(call frameCall) {
	f.mu.Lock()
	f.calls = append(f.calls, call)
	f.mu.Unlock()
}

func (f *recordingFrames) active(cursor string, truncated bool) error {
	err := f.activeErr
	f.record(frameCall{kind: "active", cursor: cursor, truncated: truncated, err: err, at: time.Now()})
	if hook := f.onActive; hook != nil {
		hook(cursor, truncated)
	}
	return err
}

func (f *recordingFrames) event(name string, event events.Event, data json.RawMessage) error {
	f.mu.Lock()
	f.eventCount++
	index := f.eventCount
	f.mu.Unlock()
	err := error(nil)
	if f.failEventAt > 0 && index == f.failEventAt {
		err = f.eventErr
		if err == nil {
			err = errors.New("the event write failed")
		}
	}
	copied := event
	copied.Payload = event.Payload
	f.record(frameCall{
		kind: "event", name: name, event: copied,
		data: append(json.RawMessage(nil), data...), err: err, at: time.Now(),
	})
	if hook := f.onEvent; hook != nil {
		hook(index, event)
	}
	return err
}

func (f *recordingFrames) beat(cursor string) error {
	err := f.beatErr
	f.record(frameCall{kind: "beat", cursor: cursor, err: err, at: time.Now()})
	if hook := f.onBeat; hook != nil {
		hook(cursor)
	}
	return err
}

func (f *recordingFrames) failed(reason *jsonrpc.Error) error {
	err := f.failedErr
	f.record(frameCall{kind: "failed", reason: reason, err: err, at: time.Now()})
	if hook := f.onFailed; hook != nil {
		hook(reason)
	}
	return err
}

func (f *recordingFrames) terminated(reason *jsonrpc.Error) error {
	err := f.terminatedErr
	f.record(frameCall{kind: "terminated", reason: reason, err: err, at: time.Now()})
	if hook := f.onTerminated; hook != nil {
		hook(reason)
	}
	return err
}

func (f *recordingFrames) end() error {
	err := f.endErr
	f.record(frameCall{kind: "end", err: err, at: time.Now()})
	if hook := f.onEnd; hook != nil {
		hook()
	}
	return err
}

func (f *recordingFrames) snapshot() []frameCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]frameCall, len(f.calls))
	copy(out, f.calls)
	return out
}

func (f *recordingFrames) kinds() []string {
	calls := f.snapshot()
	kinds := make([]string, len(calls))
	for i, call := range calls {
		kinds[i] = call.kind
	}
	return kinds
}

func (f *recordingFrames) successfulEvents() []frameCall {
	var out []frameCall
	for _, call := range f.snapshot() {
		if call.kind == "event" && call.err == nil {
			out = append(out, call)
		}
	}
	return out
}

func subscriptionTestLogger() (*slog.Logger, *bytes.Buffer) {
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil)).With(
		"server", "agent", "event", subscriptionTestEventName)
	return logger, &logs
}

func subscriptionRequest(t *testing.T, cursor *string) streamRequest {
	t.Helper()
	return streamRequest{
		id:        streamFramesRequestID(t, "sub-1"),
		name:      subscriptionTestEventName,
		arguments: json.RawMessage(`{}`),
		cursor:    cursor,
		heartbeat: 30 * time.Second,
	}
}

func pointer[T any](value T) *T {
	return &value
}

func newSubscriptionOn(t *testing.T, fake *fakeSource, req streamRequest,
) (*recordingFrames, *subscription, *bytes.Buffer) {
	t.Helper()
	logger, logs := subscriptionTestLogger()
	rec := newRecordingFrames()
	sub := &subscription{
		request: req,
		calls:   newSourceCalls(fake, logger),
		caller:  events.Caller{Account: "alice", Tenant: "acme"},
		guard: func(context.Context) (verdict, error) {
			return verdict{}, nil
		},
		guardEvery:    5 * time.Minute,
		frames:        rec,
		maxEventBytes: defaultMaxEventBytes,
		logger:        logger,
	}
	return rec, sub, logs
}

func newSubscriptionFixture(t *testing.T, evs []events.Event, req streamRequest,
) (*fakeSource, *recordingFrames, *subscription, *bytes.Buffer) {
	t.Helper()
	fake := newFakeSource(evs...)
	rec, sub, logs := newSubscriptionOn(t, fake, req)
	return fake, rec, sub, logs
}

func newRecordingFrames() *recordingFrames {
	return &recordingFrames{}
}

type subscriptionOutcome struct {
	refused *jsonrpc.Error
	cause   error
}

// startSubscriptionRun runs the subscription and releases it, reporting run's answer after release returns.
func startSubscriptionRun(sub *subscription, ctx context.Context) <-chan subscriptionOutcome {
	outcome := make(chan subscriptionOutcome, 1)
	go func() {
		refused, cause := sub.run(ctx)
		sub.release()
		outcome <- subscriptionOutcome{refused: refused, cause: cause}
	}()
	return outcome
}

// startSubscriptionRunOnly reports run's answer without waiting for release.
func startSubscriptionRunOnly(sub *subscription, ctx context.Context) <-chan subscriptionOutcome {
	outcome := make(chan subscriptionOutcome, 1)
	go func() {
		refused, cause := sub.run(ctx)
		outcome <- subscriptionOutcome{refused: refused, cause: cause}
	}()
	return outcome
}

func waitSubscription(t *testing.T, outcome <-chan subscriptionOutcome) subscriptionOutcome {
	t.Helper()
	result := <-outcome
	return result
}

func subscriptionLogRecords(t *testing.T, logs *bytes.Buffer) []map[string]any {
	t.Helper()
	return sourceCallsLogRecords(t, logs)
}

func findSubscriptionLog(t *testing.T, logs *bytes.Buffer, msg, level string) map[string]any {
	t.Helper()
	for _, record := range subscriptionLogRecords(t, logs) {
		if record["msg"] == msg && record["level"] == level {
			return record
		}
	}
	t.Fatalf("no %s log record %q; logs:\n%s", level, msg, logs.String())
	return nil
}

func countSubscriptionLogs(t *testing.T, logs *bytes.Buffer, msg, level string) int {
	t.Helper()
	count := 0
	for _, record := range subscriptionLogRecords(t, logs) {
		if record["msg"] == msg && record["level"] == level {
			count++
		}
	}
	return count
}

func logAttrInt(t *testing.T, record map[string]any, key string) int {
	t.Helper()
	value, ok := record[key].(float64)
	if !ok {
		t.Fatalf("log attribute %q is %v, want a number; record %v", key, record[key], record)
	}
	return int(value)
}

func requireFrames(t *testing.T, rec *recordingFrames, want ...string) []frameCall {
	t.Helper()
	calls := rec.snapshot()
	var got []string
	for _, call := range calls {
		if call.err != nil {
			got = append(got, call.kind+"(failed)")
			continue
		}
		got = append(got, call.kind)
	}
	if len(got) != len(want) {
		t.Fatalf("the stream wrote %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("the stream wrote %v, want %v", got, want)
		}
	}
	return calls
}

// TestSubscriptionStartAndResume checks the opening position, resume delivery and a cut replay.
func TestSubscriptionStartAndResume(t *testing.T) {
	t.Run("start at null keeps an event that arrives between Latest and the first read", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			now := time.Now()
			arrived := events.Event{
				ID: "e1", Time: now, Payload: map[string]any{"n": 1},
			}
			fake, rec, sub, logs := newSubscriptionFixture(t, nil, subscriptionRequest(t, nil))
			fake.latestFunc = func(context.Context) (string, error) {
				fake.add(arrived)
				return "0", nil
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			rec.onEvent = func(int, events.Event) { cancel() }
			outcome := startSubscriptionRun(sub, ctx)
			result := waitSubscription(t, outcome)
			if result.refused != nil || result.cause != nil {
				t.Fatalf("run returned (%v, %v), want (nil, nil)", result.refused, result.cause)
			}
			calls := requireFrames(t, rec, "active", "event")
			if calls[0].cursor != "0" || calls[0].truncated {
				t.Errorf("the first active is cursor=%q truncated=%v, want 0 false",
					calls[0].cursor, calls[0].truncated)
			}
			if calls[1].event.ID != "e1" || calls[1].event.Cursor != "1" {
				t.Errorf("the event is %+v, want e1 at cursor 1", calls[1].event)
			}
			if got := string(calls[1].data); got != `{"n":1}` {
				t.Errorf("the event data is %s, want {\"n\":1}", got)
			}
			if fake.openCount() != 1 || fake.closeCount() != 1 {
				t.Errorf("Open was called %d times and Close %d, want 1 and 1",
					fake.openCount(), fake.closeCount())
			}
			opened := findSubscriptionLog(t, logs, "mcp: an event subscription has opened", "INFO")
			if truncated, _ := opened["truncated"].(bool); truncated {
				t.Error("the opened record says truncated, want false")
			}
			ended := findSubscriptionLog(t, logs, "mcp: an event subscription has ended", "INFO")
			if ended["reason"] != "disconnected" {
				t.Errorf("the ended reason is %v, want disconnected", ended["reason"])
			}
			if got := logAttrInt(t, ended, "sent"); got != 1 {
				t.Errorf("the ended record says sent=%d, want 1", got)
			}
			callers, args := fake.recorded()
			if len(callers) != 1 || callers[0] != (events.Caller{Account: "alice", Tenant: "acme"}) {
				t.Errorf("Open received caller %+v", callers)
			}
			if len(args) != 1 || string(args[0]) != `{}` {
				t.Errorf("Open received arguments %s, want {}", args)
			}
		})
	})

	t.Run("resume sends the client cursor and missed events in order", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			now := time.Now()
			evs := []events.Event{
				{ID: "e1", Time: now, Payload: map[string]any{"n": 1}},
				{ID: "e2", Time: now, Payload: map[string]any{"n": 2}},
				{ID: "e3", Time: now, Payload: map[string]any{"n": 3}},
			}
			fake, rec, sub, logs := newSubscriptionFixture(t, evs, subscriptionRequest(t, pointer("1")))
			fake.end()
			outcome := startSubscriptionRun(sub, context.Background())
			result := waitSubscription(t, outcome)
			if result.refused != nil || result.cause != nil {
				t.Fatalf("run returned (%v, %v), want (nil, nil)", result.refused, result.cause)
			}
			calls := requireFrames(t, rec, "active", "event", "event", "terminated", "end")
			if calls[0].cursor != "1" || calls[0].truncated {
				t.Errorf("the first active is cursor=%q truncated=%v, want 1 false",
					calls[0].cursor, calls[0].truncated)
			}
			var ids, cursors []string
			for _, call := range calls[1:3] {
				ids = append(ids, call.event.ID)
				cursors = append(cursors, call.event.Cursor)
			}
			if fmt.Sprint(ids) != "[e2 e3]" || fmt.Sprint(cursors) != "[2 3]" {
				t.Errorf("the resumed events are ids %v cursors %v, want [e2 e3] [2 3]", ids, cursors)
			}
			if calls[3].reason == nil || calls[3].reason.Code != eventsclient.CodeNotFound {
				t.Errorf("the terminated reason is %v, want code %d", calls[3].reason, eventsclient.CodeNotFound)
			}
			if fake.openCount() != 1 || fake.closeCount() != 1 {
				t.Errorf("Open was called %d times and Close %d, want 1 and 1",
					fake.openCount(), fake.closeCount())
			}
			ended := findSubscriptionLog(t, logs, "mcp: an event subscription has ended", "INFO")
			if ended["reason"] != "source_ended" {
				t.Errorf("the ended reason is %v, want source_ended", ended["reason"])
			}
			if got := logAttrInt(t, ended, "sent"); got != 2 {
				t.Errorf("the ended record says sent=%d, want 2", got)
			}
		})
	})

	t.Run("a resume cut after the first event loses none when taken up again", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			now := time.Now()
			evs := []events.Event{
				{ID: "e1", Time: now, Payload: map[string]any{"n": 1}},
				{ID: "e2", Time: now, Payload: map[string]any{"n": 2}},
				{ID: "e3", Time: now, Payload: map[string]any{"n": 3}},
			}
			fake := newFakeSource(evs...)
			firstRec, firstSub, firstLogs := newSubscriptionOn(t, fake, subscriptionRequest(t, pointer("0")))
			ctx, cancel := context.WithCancel(context.Background())
			firstRec.onEvent = func(index int, _ events.Event) {
				if index == 1 {
					cancel()
				}
			}
			firstOutcome := startSubscriptionRun(firstSub, ctx)
			firstResult := waitSubscription(t, firstOutcome)
			if firstResult.refused != nil || firstResult.cause != nil {
				t.Fatalf("the first run returned (%v, %v)", firstResult.refused, firstResult.cause)
			}
			firstCalls := firstRec.snapshot()
			if len(firstCalls) != 2 || firstCalls[0].kind != "active" || firstCalls[1].kind != "event" {
				t.Fatalf("the first stream wrote %v, want active and one event", firstRec.kinds())
			}
			lastSent := firstCalls[1].event.Cursor
			if lastSent != "1" {
				t.Fatalf("the first event cursor is %q, want 1", lastSent)
			}

			fake.end()
			secondRec, secondSub, secondLogs := newSubscriptionOn(t, fake, subscriptionRequest(t, pointer(lastSent)))
			secondOutcome := startSubscriptionRun(secondSub, context.Background())
			secondResult := waitSubscription(t, secondOutcome)
			if secondResult.refused != nil || secondResult.cause != nil {
				t.Fatalf("the second run returned (%v, %v)", secondResult.refused, secondResult.cause)
			}
			secondCalls := requireFrames(t, secondRec, "active", "event", "event", "terminated", "end")
			if secondCalls[0].cursor != "1" || secondCalls[0].truncated {
				t.Errorf("the second active is cursor=%q truncated=%v, want 1 false",
					secondCalls[0].cursor, secondCalls[0].truncated)
			}
			var ids []string
			for _, call := range secondCalls[1:3] {
				ids = append(ids, call.event.ID)
			}
			if fmt.Sprint(ids) != "[e2 e3]" {
				t.Errorf("the resumed events are %v, want [e2 e3]", ids)
			}
			if fake.openCount() != 2 || fake.closeCount() != 2 {
				t.Errorf("Open was called %d times and Close %d, want 2 and 2",
					fake.openCount(), fake.closeCount())
			}
			firstEnded := findSubscriptionLog(t, firstLogs, "mcp: an event subscription has ended", "INFO")
			if firstEnded["reason"] != "disconnected" || logAttrInt(t, firstEnded, "sent") != 1 {
				t.Errorf("the first ended record is %v, want disconnected with sent=1", firstEnded)
			}
			secondEnded := findSubscriptionLog(t, secondLogs, "mcp: an event subscription has ended", "INFO")
			if secondEnded["reason"] != "source_ended" || logAttrInt(t, secondEnded, "sent") != 2 {
				t.Errorf("the second ended record is %v, want source_ended with sent=2", secondEnded)
			}
		})
	})
}

// TestSubscriptionPositionsAndPages checks expired positions, filtered pages, several pages and a floor.
func TestSubscriptionPositionsAndPages(t *testing.T) {
	t.Run("expired position at the opening", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			now := time.Now()
			evs := []events.Event{
				{ID: "e1", Time: now, Payload: map[string]any{"n": 1}},
				{ID: "e2", Time: now, Payload: map[string]any{"n": 2}},
				{ID: "e3", Time: now, Payload: map[string]any{"n": 3}},
			}
			fake, rec, sub, logs := newSubscriptionFixture(t, evs, subscriptionRequest(t, pointer("0")))
			fake.expireBefore(2)
			fake.end()
			outcome := startSubscriptionRun(sub, context.Background())
			result := waitSubscription(t, outcome)
			if result.refused != nil || result.cause != nil {
				t.Fatalf("run returned (%v, %v)", result.refused, result.cause)
			}
			calls := requireFrames(t, rec, "active", "event", "terminated", "end")
			if calls[0].cursor != "2" || !calls[0].truncated {
				t.Errorf("the first active is cursor=%q truncated=%v, want 2 true",
					calls[0].cursor, calls[0].truncated)
			}
			if calls[1].event.ID != "e3" || calls[1].event.Cursor != "3" {
				t.Errorf("the event is %+v, want e3 at 3", calls[1].event)
			}
			opened := findSubscriptionLog(t, logs, "mcp: an event subscription has opened", "INFO")
			if truncated, _ := opened["truncated"].(bool); !truncated {
				t.Errorf("the opened record is %v, want truncated=true", opened)
			}
		})
	})

	t.Run("expired position in mid-stream", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			now := time.Now()
			evs := []events.Event{
				{ID: "e1", Time: now, Payload: map[string]any{"n": 1}},
				{ID: "e2", Time: now, Payload: map[string]any{"n": 2}},
				{ID: "e3", Time: now, Payload: map[string]any{"n": 3}},
			}
			fake, rec, sub, logs := newSubscriptionFixture(t, evs, subscriptionRequest(t, pointer("0")))
			fake.setPageSize(1)
			fake.end()
			expired := false
			fake.setReadAfter(func() {
				if !expired {
					expired = true
					fake.expireBefore(2)
				}
			})
			outcome := startSubscriptionRun(sub, context.Background())
			result := waitSubscription(t, outcome)
			if result.refused != nil || result.cause != nil {
				t.Fatalf("run returned (%v, %v)", result.refused, result.cause)
			}
			calls := requireFrames(t, rec, "active", "event", "active", "event", "terminated", "end")
			if calls[0].cursor != "0" || calls[0].truncated {
				t.Errorf("the first active is cursor=%q truncated=%v, want 0 false",
					calls[0].cursor, calls[0].truncated)
			}
			if calls[1].event.ID != "e1" {
				t.Errorf("the first event is %q, want e1", calls[1].event.ID)
			}
			if calls[2].cursor != "2" || !calls[2].truncated {
				t.Errorf("the mid-stream active is cursor=%q truncated=%v, want 2 true",
					calls[2].cursor, calls[2].truncated)
			}
			if calls[3].event.ID != "e3" || calls[3].event.Cursor != "3" {
				t.Errorf("the second event is %+v, want e3 at 3", calls[3].event)
			}
			ended := findSubscriptionLog(t, logs, "mcp: an event subscription has ended", "INFO")
			if logAttrInt(t, ended, "sent") != 2 {
				t.Errorf("the ended record is %v, want sent=2", ended)
			}
		})
	})

	t.Run("page filtered out entirely advances the position", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			now := time.Now()
			evs := []events.Event{
				{ID: "e1", Time: now, Payload: map[string]any{"n": 1}},
				{ID: "e2", Time: now, Payload: map[string]any{"n": 2}},
			}
			fake, rec, sub, logs := newSubscriptionFixture(t, evs, subscriptionRequest(t, pointer("0")))
			fake.setFilter(func(events.Event) bool { return false })
			var mu sync.Mutex
			var afterArgs []string
			fake.setReadFunc(func(_ context.Context, after string,
				notBefore time.Time,
			) (events.Page, error) {
				mu.Lock()
				afterArgs = append(afterArgs, after)
				mu.Unlock()
				return fake.defaultRead(after, notBefore)
			})
			fake.setReadAfter(func() {
				fake.end()
				fake.setReadAfter(nil)
			})
			outcome := startSubscriptionRun(sub, context.Background())
			result := waitSubscription(t, outcome)
			if result.refused != nil || result.cause != nil {
				t.Fatalf("run returned (%v, %v)", result.refused, result.cause)
			}
			calls := requireFrames(t, rec, "active", "terminated", "end")
			if calls[0].cursor != "0" || calls[0].truncated {
				t.Errorf("the first active is cursor=%q truncated=%v, want 0 false",
					calls[0].cursor, calls[0].truncated)
			}
			if calls[1].reason == nil || calls[1].reason.Code != eventsclient.CodeNotFound {
				t.Errorf("the terminated reason is %v, want code %d", calls[1].reason, eventsclient.CodeNotFound)
			}
			mu.Lock()
			afters := append([]string(nil), afterArgs...)
			mu.Unlock()
			if fmt.Sprint(afters) != "[0 2]" {
				t.Errorf("Read was called after cursors %v, want [0 2]", afters)
			}
			ended := findSubscriptionLog(t, logs, "mcp: an event subscription has ended", "INFO")
			if ended["reason"] != "source_ended" || logAttrInt(t, ended, "sent") != 0 {
				t.Errorf("the ended record is %v, want source_ended with sent=0", ended)
			}
		})
	})

	t.Run("several pages keep the order", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			now := time.Now()
			var evs []events.Event
			for i := 1; i <= 5; i++ {
				evs = append(evs, events.Event{
					ID: fmt.Sprintf("e%d", i), Time: now,
					Payload: map[string]any{"n": i},
				})
			}
			fake, rec, sub, _ := newSubscriptionFixture(t, evs, subscriptionRequest(t, pointer("0")))
			fake.setPageSize(2)
			fake.end()
			outcome := startSubscriptionRun(sub, context.Background())
			result := waitSubscription(t, outcome)
			if result.refused != nil || result.cause != nil {
				t.Fatalf("run returned (%v, %v)", result.refused, result.cause)
			}
			calls := requireFrames(t, rec, "active", "event", "event", "event", "event", "event", "terminated", "end")
			var ids, cursors []string
			for _, call := range calls[1:6] {
				ids = append(ids, call.event.ID)
				cursors = append(cursors, call.event.Cursor)
			}
			if fmt.Sprint(ids) != "[e1 e2 e3 e4 e5]" || fmt.Sprint(cursors) != "[1 2 3 4 5]" {
				t.Errorf("the events are ids %v cursors %v, want e1..e5 at 1..5", ids, cursors)
			}
		})
	})

	t.Run("maxAge sets the floor and truncates when it skips events", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			now := time.Now()
			evs := []events.Event{
				{ID: "e1", Time: now.Add(-10 * time.Second), Payload: map[string]any{"n": 1}},
				{ID: "e2", Time: now.Add(-3 * time.Second), Payload: map[string]any{"n": 2}},
				{ID: "e3", Time: now, Payload: map[string]any{"n": 3}},
			}
			req := subscriptionRequest(t, pointer("0"))
			req.maxAge = pointer(5 * time.Second)
			fake, rec, sub, _ := newSubscriptionFixture(t, evs, req)
			fake.end()
			outcome := startSubscriptionRun(sub, context.Background())
			result := waitSubscription(t, outcome)
			if result.refused != nil || result.cause != nil {
				t.Fatalf("run returned (%v, %v)", result.refused, result.cause)
			}
			calls := requireFrames(t, rec, "active", "event", "event", "terminated", "end")
			if calls[0].cursor != "1" || !calls[0].truncated {
				t.Errorf("the first active is cursor=%q truncated=%v, want 1 true",
					calls[0].cursor, calls[0].truncated)
			}
			if calls[1].event.ID != "e2" || calls[2].event.ID != "e3" {
				t.Errorf("the events are %q and %q, want e2 and e3",
					calls[1].event.ID, calls[2].event.ID)
			}
		})
	})
}

// TestSubscriptionEventLimitsAndDefects checks the payload size limit and each event defect.
func TestSubscriptionEventLimitsAndDefects(t *testing.T) {
	t.Run("one event at the size limit and one byte over", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			now := time.Now()
			atLimit := map[string]any{"text": strings.Repeat("a", 8)}
			atLimitData, err := json.Marshal(atLimit)
			if err != nil {
				t.Fatalf("marshalling the limit payload: %v", err)
			}
			overLimit := map[string]any{"text": strings.Repeat("a", 9)}
			overLimitData, err := json.Marshal(overLimit)
			if err != nil {
				t.Fatalf("marshalling the oversized payload: %v", err)
			}
			if len(overLimitData) != len(atLimitData)+1 {
				t.Fatalf("the payloads are %d and %d bytes, want a one-byte difference",
					len(atLimitData), len(overLimitData))
			}
			evs := []events.Event{
				{ID: "e1", Time: now, Payload: atLimit},
				{ID: "e2", Time: now, Payload: overLimit},
				{ID: "e3", Time: now, Payload: map[string]any{"ok": true}},
			}
			fake, rec, sub, logs := newSubscriptionFixture(t, evs, subscriptionRequest(t, pointer("0")))
			sub.maxEventBytes = int64(len(atLimitData))
			fake.end()
			outcome := startSubscriptionRun(sub, context.Background())
			result := waitSubscription(t, outcome)
			if result.refused != nil || result.cause != nil {
				t.Fatalf("run returned (%v, %v)", result.refused, result.cause)
			}
			calls := requireFrames(t, rec, "active", "event", "active", "event", "terminated", "end")
			if calls[1].event.ID != "e1" {
				t.Errorf("the first event is %q, want e1", calls[1].event.ID)
			}
			if calls[2].cursor != "2" || !calls[2].truncated {
				t.Errorf("the active after the skipped event is cursor=%q truncated=%v, want 2 true",
					calls[2].cursor, calls[2].truncated)
			}
			if calls[3].event.ID != "e3" || calls[3].event.Cursor != "3" {
				t.Errorf("the event after the skip is %+v, want e3 at 3", calls[3].event)
			}
			skipped := findSubscriptionLog(t, logs, "mcp: an event is skipped", "WARN")
			if skipped["event_id"] != "e2" {
				t.Errorf("the skipped record names event %v, want e2", skipped["event_id"])
			}
			if size := logAttrInt(t, skipped, "size"); size != len(overLimitData) {
				t.Errorf("the skipped record says size=%d, want %d", size, len(overLimitData))
			}
			if _, hasError := skipped["error"]; hasError {
				t.Errorf("the oversized record carries an error attribute: %v", skipped)
			}
			if strings.Contains(logs.String(), strings.Repeat("a", 8)) {
				t.Error("a log record carries the event payload")
			}
			ended := findSubscriptionLog(t, logs, "mcp: an event subscription has ended", "INFO")
			if logAttrInt(t, ended, "sent") != 2 {
				t.Errorf("the ended record is %v, want sent=2", ended)
			}
		})
	})

	now := time.Now()
	cases := []struct {
		name   string
		event  events.Event
		wantID string
		forbid string
	}{
		{
			name:   "empty id",
			event:  events.Event{ID: "", Time: now, Payload: map[string]any{"n": 1}},
			wantID: "",
		},
		{
			name:   "zero time",
			event:  events.Event{ID: "bad", Time: time.Time{}, Payload: map[string]any{"n": 1}},
			wantID: "bad",
		},
		{
			name:   "array payload",
			event:  events.Event{ID: "bad", Time: now, Payload: []any{"SECRET"}},
			wantID: "bad",
			forbid: "SECRET",
		},
		{
			name:   "scalar payload",
			event:  events.Event{ID: "bad", Time: now, Payload: "SECRET"},
			wantID: "bad",
			forbid: "SECRET",
		},
		{
			name:   "payload that cannot be marshalled",
			event:  events.Event{ID: "bad", Time: now, Payload: map[string]any{"ch": make(chan int)}},
			wantID: "bad",
		},
		{
			name:   "payload whose marshaler panics",
			event:  events.Event{ID: "bad", Time: now, Payload: panickingMarshalPayload{}},
			wantID: "bad",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				evs := []events.Event{
					tc.event,
					{ID: "good", Time: now, Payload: map[string]any{"ok": true}},
				}
				fake, rec, sub, logs := newSubscriptionFixture(t, evs, subscriptionRequest(t, pointer("0")))
				fake.end()
				outcome := startSubscriptionRun(sub, context.Background())
				result := waitSubscription(t, outcome)
				if result.refused != nil || result.cause != nil {
					t.Fatalf("run returned (%v, %v)", result.refused, result.cause)
				}
				calls := requireFrames(t, rec, "active", "active", "event", "terminated", "end")
				if calls[1].cursor != "1" || !calls[1].truncated {
					t.Errorf("the active after the defective event is cursor=%q truncated=%v, want 1 true",
						calls[1].cursor, calls[1].truncated)
				}
				if calls[2].event.ID != "good" || calls[2].event.Cursor != "2" {
					t.Errorf("the event after the defect is %+v, want good at 2", calls[2].event)
				}
				skipped := findSubscriptionLog(t, logs, "mcp: an event is skipped", "WARN")
				if skipped["event_id"] != tc.wantID {
					t.Errorf("the skipped record names event %v, want %q",
						skipped["event_id"], tc.wantID)
				}
				message, _ := skipped["error"].(string)
				if message == "" {
					t.Errorf("the skipped record carries no error: %v", skipped)
				}
				if tc.forbid != "" && strings.Contains(logs.String(), tc.forbid) {
					t.Errorf("a log record carries %q", tc.forbid)
				}
				if fake.closeCount() != 1 {
					t.Errorf("Close was called %d times, want 1", fake.closeCount())
				}
			})
		})
	}
}

// TestSubscriptionOpeningGuard checks the opening guard's refusals, undecided answer, 401 and panic.
func TestSubscriptionOpeningGuard(t *testing.T) {
	cases := []struct {
		name      string
		guard     func(context.Context) (verdict, error)
		wantCode  int64
		wantCause bool
		wantPanic bool
	}{
		{
			name: "forbidden refusal",
			guard: func(context.Context) (verdict, error) {
				return verdict{refusal: &jsonrpc.Error{
					Code: eventsclient.CodeForbidden, Message: "denied",
				}}, nil
			},
			wantCode: eventsclient.CodeForbidden,
		},
		{
			name: "invalid arguments refusal",
			guard: func(context.Context) (verdict, error) {
				return verdict{refusal: &jsonrpc.Error{
					Code: eventsclient.CodeInvalidParams, Message: "bad arguments",
				}}, nil
			},
			wantCode: eventsclient.CodeInvalidParams,
		},
		{
			name: "undecided error",
			guard: func(context.Context) (verdict, error) {
				return verdict{}, errors.New("SECRET guard failure")
			},
			wantCode:  jsonrpc.CodeInternalError,
			wantCause: true,
		},
		{
			name: "401 at opening is forbidden",
			guard: func(context.Context) (verdict, error) {
				return verdict{
					refusal: &jsonrpc.Error{
						Code: eventsclient.CodeForbidden, Message: "unauthenticated",
					},
					unauthenticated: true,
				}, nil
			},
			wantCode: eventsclient.CodeForbidden,
		},
		{
			name: "panic in guard",
			guard: func(context.Context) (verdict, error) {
				panic("guard exploded")
			},
			wantCode:  jsonrpc.CodeInternalError,
			wantCause: true,
			wantPanic: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				fake, rec, sub, logs := newSubscriptionFixture(t, nil, subscriptionRequest(t, nil))
				sub.guard = tc.guard
				outcome := startSubscriptionRun(sub, context.Background())
				result := waitSubscription(t, outcome)
				if result.refused == nil {
					t.Fatal("run returned no refusal")
				}
				if result.refused.Code != tc.wantCode {
					t.Errorf("the refusal code is %d, want %d", result.refused.Code, tc.wantCode)
				}
				if strings.Contains(result.refused.Message, "SECRET") {
					t.Errorf("the refusal message carries the guard error: %q", result.refused.Message)
				}
				if tc.wantCause != (result.cause != nil) {
					t.Errorf("cause is %v, want non-nil=%v", result.cause, tc.wantCause)
				}
				if tc.wantPanic {
					sourceCallsRequirePanicLog(t, logs)
				}
				if fake.openCount() != 0 {
					t.Errorf("Open was called %d times, want 0", fake.openCount())
				}
				if len(rec.snapshot()) != 0 {
					t.Errorf("frames written: %v, want none", rec.kinds())
				}
				if fake.closeCount() != 0 {
					t.Errorf("Close was called %d times, want 0", fake.closeCount())
				}
				if countSubscriptionLogs(t, logs, "mcp: an event subscription has opened", "INFO") != 0 ||
					countSubscriptionLogs(t, logs, "mcp: an event subscription has ended", "INFO") != 0 {
					t.Errorf("a refused opening logged opened or ended:\n%s", logs.String())
				}
			})
		})
	}
}

// TestSubscriptionOpeningSourceFailures checks failures of Open, Latest and the first Read at the opening.
func TestSubscriptionOpeningSourceFailures(t *testing.T) {
	secretErr := func(wraps error) error {
		return fmt.Errorf("SECRET source error: %w", wraps)
	}
	cases := []struct {
		name      string
		cursor    *string
		prepare   func(*fakeSource)
		wantCode  int64
		wantOpen  int
		wantClose int
		wantPanic bool
	}{
		{
			name:      "Open fails",
			prepare:   func(f *fakeSource) { f.openErr = secretErr(errors.New("boom")) },
			wantCode:  jsonrpc.CodeInternalError,
			wantOpen:  1,
			wantClose: 0,
		},
		{
			name:      "Open returns invalid arguments",
			prepare:   func(f *fakeSource) { f.openErr = secretErr(events.ErrInvalidArguments) },
			wantCode:  jsonrpc.CodeInvalidParams,
			wantOpen:  1,
			wantClose: 0,
		},
		{
			name:      "Open returns ended",
			prepare:   func(f *fakeSource) { f.openErr = secretErr(events.ErrEnded) },
			wantCode:  eventsclient.CodeNotFound,
			wantOpen:  1,
			wantClose: 0,
		},
		{
			name:      "Open panics",
			prepare:   func(f *fakeSource) { f.openPanic = "open exploded" },
			wantCode:  jsonrpc.CodeInternalError,
			wantOpen:  1,
			wantClose: 0,
			wantPanic: true,
		},
		{
			name:      "Latest fails",
			prepare:   func(f *fakeSource) { f.latestErr = secretErr(errors.New("boom")) },
			wantCode:  jsonrpc.CodeInternalError,
			wantOpen:  1,
			wantClose: 1,
		},
		{
			name:      "Latest returns invalid arguments",
			prepare:   func(f *fakeSource) { f.latestErr = secretErr(events.ErrInvalidArguments) },
			wantCode:  jsonrpc.CodeInvalidParams,
			wantOpen:  1,
			wantClose: 1,
		},
		{
			name:      "Latest returns ended",
			prepare:   func(f *fakeSource) { f.latestErr = secretErr(events.ErrEnded) },
			wantCode:  eventsclient.CodeNotFound,
			wantOpen:  1,
			wantClose: 1,
		},
		{
			name:      "First Read fails",
			cursor:    pointer("0"),
			prepare:   func(f *fakeSource) { f.readErr = secretErr(errors.New("boom")) },
			wantCode:  jsonrpc.CodeInternalError,
			wantOpen:  1,
			wantClose: 1,
		},
		{
			name:      "First Read returns invalid arguments",
			cursor:    pointer("0"),
			prepare:   func(f *fakeSource) { f.readErr = secretErr(events.ErrInvalidArguments) },
			wantCode:  jsonrpc.CodeInvalidParams,
			wantOpen:  1,
			wantClose: 1,
		},
		{
			name:      "First Read returns ended",
			cursor:    pointer("0"),
			prepare:   func(f *fakeSource) { f.readErr = secretErr(events.ErrEnded) },
			wantCode:  eventsclient.CodeNotFound,
			wantOpen:  1,
			wantClose: 1,
		},
		{
			name:      "First Read panics",
			cursor:    pointer("0"),
			prepare:   func(f *fakeSource) { f.readPanic = "read exploded" },
			wantCode:  jsonrpc.CodeInternalError,
			wantOpen:  1,
			wantClose: 1,
			wantPanic: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				fake, rec, sub, logs := newSubscriptionFixture(t, nil, subscriptionRequest(t, tc.cursor))
				tc.prepare(fake)
				outcome := startSubscriptionRun(sub, context.Background())
				result := waitSubscription(t, outcome)
				if result.refused == nil {
					t.Fatal("run returned no refusal")
				}
				if result.refused.Code != tc.wantCode {
					t.Errorf("the refusal code is %d, want %d", result.refused.Code, tc.wantCode)
				}
				if result.cause == nil {
					t.Error("run returned no cause for the log")
				}
				if strings.Contains(result.refused.Message, "SECRET") {
					t.Errorf("the refusal message carries the source error: %q", result.refused.Message)
				}
				if tc.wantPanic {
					sourceCallsRequirePanicLog(t, logs)
				}
				if fake.openCount() != tc.wantOpen {
					t.Errorf("Open was called %d times, want %d", fake.openCount(), tc.wantOpen)
				}
				if fake.closeCount() != tc.wantClose {
					t.Errorf("Close was called %d times, want %d", fake.closeCount(), tc.wantClose)
				}
				if len(rec.snapshot()) != 0 {
					t.Errorf("frames written: %v, want none", rec.kinds())
				}
			})
		})
	}
}

// TestSubscriptionLaterReadEndings checks invalid, ended, panic and ended-with-events later reads.
func TestSubscriptionLaterReadEndings(t *testing.T) {
	t.Run("ended with events left sends them before terminated", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			now := time.Now()
			evs := []events.Event{
				{ID: "e1", Time: now, Payload: map[string]any{"n": 1}},
				{ID: "e2", Time: now, Payload: map[string]any{"n": 2}},
			}
			fake, rec, sub, _ := newSubscriptionFixture(t, evs, subscriptionRequest(t, pointer("0")))
			fake.end()
			outcome := startSubscriptionRun(sub, context.Background())
			result := waitSubscription(t, outcome)
			if result.refused != nil || result.cause != nil {
				t.Fatalf("run returned (%v, %v)", result.refused, result.cause)
			}
			calls := requireFrames(t, rec, "active", "event", "event", "terminated", "end")
			if calls[1].event.ID != "e1" || calls[2].event.ID != "e2" {
				t.Errorf("the events are %q and %q, want e1 and e2",
					calls[1].event.ID, calls[2].event.ID)
			}
			if calls[3].reason == nil || calls[3].reason.Code != eventsclient.CodeNotFound {
				t.Errorf("the terminated reason is %v, want code %d",
					calls[3].reason, eventsclient.CodeNotFound)
			}
		})
	})

	for _, tc := range []struct {
		name       string
		err        error
		wantCode   int64
		wantReason string
	}{
		{
			name:       "invalid arguments",
			err:        fmt.Errorf("SECRET invalid: %w", events.ErrInvalidArguments),
			wantCode:   jsonrpc.CodeInvalidParams,
			wantReason: "invalid_arguments",
		},
		{
			name:       "source ended",
			err:        fmt.Errorf("SECRET ended: %w", events.ErrEnded),
			wantCode:   eventsclient.CodeNotFound,
			wantReason: "source_ended",
		},
	} {
		t.Run(tc.name+" on a later read", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				now := time.Now()
				fake, rec, sub, logs := newSubscriptionFixture(t, nil, subscriptionRequest(t, pointer("0")))
				calls := 0
				fake.setReadFunc(func(_ context.Context, after string,
					notBefore time.Time,
				) (events.Page, error) {
					calls++
					if calls == 1 {
						return events.Page{
							Events: []events.Event{{
								ID: "e1", Cursor: "1", Time: now,
								Payload: map[string]any{"n": 1},
							}},
							Cursor: "1", More: true,
						}, nil
					}
					return events.Page{}, tc.err
				})
				outcome := startSubscriptionRun(sub, context.Background())
				result := waitSubscription(t, outcome)
				if result.refused != nil || result.cause != nil {
					t.Fatalf("run returned (%v, %v)", result.refused, result.cause)
				}
				frames := requireFrames(t, rec, "active", "event", "terminated", "end")
				if frames[2].reason == nil || frames[2].reason.Code != tc.wantCode {
					t.Errorf("the terminated reason is %v, want code %d",
						frames[2].reason, tc.wantCode)
				}
				if strings.Contains(frames[2].reason.Message, "SECRET") {
					t.Errorf("the terminated message carries the source error: %q",
						frames[2].reason.Message)
				}
				ended := findSubscriptionLog(t, logs, "mcp: an event subscription has ended", "INFO")
				if ended["reason"] != tc.wantReason {
					t.Errorf("the ended reason is %v, want %s", ended["reason"], tc.wantReason)
				}
				if fake.closeCount() != 1 {
					t.Errorf("Close was called %d times, want 1", fake.closeCount())
				}
			})
		})
	}

	t.Run("panic in a later read", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			fake, rec, sub, logs := newSubscriptionFixture(t, nil, subscriptionRequest(t, nil))
			fake.readPanic = "read exploded"
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			rec.onFailed = func(*jsonrpc.Error) { cancel() }
			outcome := startSubscriptionRun(sub, ctx)
			result := waitSubscription(t, outcome)
			if result.refused != nil || result.cause != nil {
				t.Fatalf("run returned (%v, %v)", result.refused, result.cause)
			}
			frames := requireFrames(t, rec, "active", "failed")
			if frames[1].reason == nil || frames[1].reason.Code != jsonrpc.CodeInternalError {
				t.Errorf("the error notification is %v, want code %d",
					frames[1].reason, jsonrpc.CodeInternalError)
			}
			if strings.Contains(frames[1].reason.Message, "SECRET") ||
				strings.Contains(frames[1].reason.Message, "exploded") {
				t.Errorf("the error notification carries the panic: %q", frames[1].reason.Message)
			}
			sourceCallsRequirePanicLog(t, logs)
			failure := findSubscriptionLog(t, logs, "mcp: reading events failed", "WARN")
			if failure["error"] == nil {
				t.Errorf("the failure record carries no error: %v", failure)
			}
			ended := findSubscriptionLog(t, logs, "mcp: an event subscription has ended", "INFO")
			if ended["reason"] != "disconnected" {
				t.Errorf("the ended reason is %v, want disconnected", ended["reason"])
			}
			if fake.closeCount() != 1 {
				t.Errorf("Close was called %d times, want 1", fake.closeCount())
			}
		})
	})
}

// TestSubscriptionEndings checks disconnect and drain at rest, during a read and in the middle of a page.
func TestSubscriptionEndings(t *testing.T) {
	t.Run("disconnect at rest", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			fake, rec, sub, logs := newSubscriptionFixture(t, nil, subscriptionRequest(t, nil))
			ctx, cancel := context.WithCancel(context.Background())
			outcome := startSubscriptionRun(sub, ctx)
			synctest.Wait()
			cancel()
			result := waitSubscription(t, outcome)
			if result.refused != nil || result.cause != nil {
				t.Fatalf("run returned (%v, %v)", result.refused, result.cause)
			}
			requireFrames(t, rec, "active")
			ended := findSubscriptionLog(t, logs, "mcp: an event subscription has ended", "INFO")
			if ended["reason"] != "disconnected" || logAttrInt(t, ended, "sent") != 0 {
				t.Errorf("the ended record is %v, want disconnected with sent=0", ended)
			}
			if fake.closeCount() != 1 {
				t.Errorf("Close was called %d times, want 1", fake.closeCount())
			}
		})
	})

	t.Run("disconnect during a read", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			fake, rec, sub, _ := newSubscriptionFixture(t, nil, subscriptionRequest(t, nil))
			started := make(chan struct{})
			fake.setReadFunc(func(ctx context.Context, _ string, _ time.Time) (events.Page, error) {
				close(started)
				<-ctx.Done()
				return events.Page{}, ctx.Err()
			})
			ctx, cancel := context.WithCancel(context.Background())
			outcome := startSubscriptionRun(sub, ctx)
			<-started
			cancel()
			result := waitSubscription(t, outcome)
			if result.refused != nil || result.cause != nil {
				t.Fatalf("run returned (%v, %v)", result.refused, result.cause)
			}
			requireFrames(t, rec, "active")
			if fake.closeCount() != 1 {
				t.Errorf("Close was called %d times, want 1", fake.closeCount())
			}
		})
	})

	t.Run("disconnect in the middle of a page", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			now := time.Now()
			evs := []events.Event{
				{ID: "e1", Time: now, Payload: map[string]any{"n": 1}},
				{ID: "e2", Time: now, Payload: map[string]any{"n": 2}},
				{ID: "e3", Time: now, Payload: map[string]any{"n": 3}},
			}
			fake, rec, sub, logs := newSubscriptionFixture(t, evs, subscriptionRequest(t, pointer("0")))
			ctx, cancel := context.WithCancel(context.Background())
			rec.onEvent = func(index int, _ events.Event) {
				if index == 1 {
					cancel()
				}
			}
			outcome := startSubscriptionRun(sub, ctx)
			result := waitSubscription(t, outcome)
			if result.refused != nil || result.cause != nil {
				t.Fatalf("run returned (%v, %v)", result.refused, result.cause)
			}
			frames := requireFrames(t, rec, "active", "event")
			if frames[1].event.ID != "e1" {
				t.Errorf("the sent event is %q, want e1", frames[1].event.ID)
			}
			if rec.eventCount != 1 {
				t.Errorf("the event frame was attempted %d times, want 1", rec.eventCount)
			}
			ended := findSubscriptionLog(t, logs, "mcp: an event subscription has ended", "INFO")
			if ended["reason"] != "disconnected" || logAttrInt(t, ended, "sent") != 1 {
				t.Errorf("the ended record is %v, want disconnected with sent=1", ended)
			}
			if fake.closeCount() != 1 {
				t.Errorf("Close was called %d times, want 1", fake.closeCount())
			}
		})
	})

	t.Run("drain at rest", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			fake, rec, sub, logs := newSubscriptionFixture(t, nil, subscriptionRequest(t, nil))
			draining := make(chan struct{})
			sub.draining = draining
			outcome := startSubscriptionRun(sub, context.Background())
			synctest.Wait()
			close(draining)
			result := waitSubscription(t, outcome)
			if result.refused != nil || result.cause != nil {
				t.Fatalf("run returned (%v, %v)", result.refused, result.cause)
			}
			requireFrames(t, rec, "active", "end")
			ended := findSubscriptionLog(t, logs, "mcp: an event subscription has ended", "INFO")
			if ended["reason"] != "drained" || logAttrInt(t, ended, "sent") != 0 {
				t.Errorf("the ended record is %v, want drained with sent=0", ended)
			}
			if fake.closeCount() != 1 {
				t.Errorf("Close was called %d times, want 1", fake.closeCount())
			}
		})
	})

	t.Run("drain during a read", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			fake, rec, sub, logs := newSubscriptionFixture(t, nil, subscriptionRequest(t, nil))
			started := make(chan struct{})
			fake.setReadFunc(func(ctx context.Context, _ string, _ time.Time) (events.Page, error) {
				close(started)
				<-ctx.Done()
				return events.Page{}, ctx.Err()
			})
			draining := make(chan struct{})
			sub.draining = draining
			outcome := startSubscriptionRun(sub, context.Background())
			<-started
			close(draining)
			result := waitSubscription(t, outcome)
			if result.refused != nil || result.cause != nil {
				t.Fatalf("run returned (%v, %v)", result.refused, result.cause)
			}
			requireFrames(t, rec, "active", "end")
			ended := findSubscriptionLog(t, logs, "mcp: an event subscription has ended", "INFO")
			if ended["reason"] != "drained" {
				t.Errorf("the ended reason is %v, want drained", ended["reason"])
			}
			if fake.closeCount() != 1 {
				t.Errorf("Close was called %d times, want 1", fake.closeCount())
			}
		})
	})

	t.Run("drain in the middle of a page", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			now := time.Now()
			evs := []events.Event{
				{ID: "e1", Time: now, Payload: map[string]any{"n": 1}},
				{ID: "e2", Time: now, Payload: map[string]any{"n": 2}},
				{ID: "e3", Time: now, Payload: map[string]any{"n": 3}},
			}
			fake, rec, sub, logs := newSubscriptionFixture(t, evs, subscriptionRequest(t, pointer("0")))
			draining := make(chan struct{})
			sub.draining = draining
			rec.onEvent = func(index int, _ events.Event) {
				if index == 1 {
					close(draining)
				}
			}
			outcome := startSubscriptionRun(sub, context.Background())
			result := waitSubscription(t, outcome)
			if result.refused != nil || result.cause != nil {
				t.Fatalf("run returned (%v, %v)", result.refused, result.cause)
			}
			frames := requireFrames(t, rec, "active", "event", "end")
			if frames[1].event.ID != "e1" {
				t.Errorf("the sent event is %q, want e1", frames[1].event.ID)
			}
			if rec.eventCount != 1 {
				t.Errorf("the event frame was attempted %d times, want 1", rec.eventCount)
			}
			ended := findSubscriptionLog(t, logs, "mcp: an event subscription has ended", "INFO")
			if ended["reason"] != "drained" || logAttrInt(t, ended, "sent") != 1 {
				t.Errorf("the ended record is %v, want drained with sent=1", ended)
			}
			if fake.closeCount() != 1 {
				t.Errorf("Close was called %d times, want 1", fake.closeCount())
			}
		})
	})

	t.Run("write failure in the middle of a page ends write_failed", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			now := time.Now()
			evs := []events.Event{
				{ID: "e1", Time: now, Payload: map[string]any{"n": 1}},
				{ID: "e2", Time: now, Payload: map[string]any{"n": 2}},
				{ID: "e3", Time: now, Payload: map[string]any{"n": 3}},
			}
			fake, rec, sub, logs := newSubscriptionFixture(t, evs, subscriptionRequest(t, pointer("0")))
			rec.failEventAt = 2
			rec.eventErr = errors.New("the socket broke")
			outcome := startSubscriptionRun(sub, context.Background())
			result := waitSubscription(t, outcome)
			if result.refused != nil || result.cause != nil {
				t.Fatalf("run returned (%v, %v)", result.refused, result.cause)
			}
			calls := rec.snapshot()
			if len(calls) != 3 || calls[0].kind != "active" || calls[1].kind != "event" ||
				calls[2].kind != "event" || calls[2].err == nil {
				t.Fatalf("the stream wrote %v, want active, event and a failed event write", rec.kinds())
			}
			if rec.eventCount != 2 {
				t.Errorf("the event frame was attempted %d times, want 2", rec.eventCount)
			}
			ended := findSubscriptionLog(t, logs, "mcp: an event subscription has ended", "INFO")
			if ended["reason"] != "write_failed" || logAttrInt(t, ended, "sent") != 1 {
				t.Errorf("the ended record is %v, want write_failed with sent=1", ended)
			}
			if fake.closeCount() != 1 {
				t.Errorf("Close was called %d times, want 1", fake.closeCount())
			}
		})
	})

	t.Run("panic in Close is logged and changes nothing", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			fake, rec, sub, logs := newSubscriptionFixture(t, nil, subscriptionRequest(t, nil))
			fake.closePanic = "close exploded"
			ctx, cancel := context.WithCancel(context.Background())
			outcome := startSubscriptionRun(sub, ctx)
			synctest.Wait()
			cancel()
			result := waitSubscription(t, outcome)
			if result.refused != nil || result.cause != nil {
				t.Fatalf("run returned (%v, %v)", result.refused, result.cause)
			}
			requireFrames(t, rec, "active")
			if fake.closeCount() != 1 {
				t.Errorf("Close was called %d times, want 1", fake.closeCount())
			}
			sourceCallsRequirePanicLog(t, logs)
			ended := findSubscriptionLog(t, logs, "mcp: an event subscription has ended", "INFO")
			if ended["reason"] != "disconnected" {
				t.Errorf("the ended reason is %v, want disconnected", ended["reason"])
			}
		})
	})
}

// TestSubscriptionFrameWriteFailures checks that a failed heartbeat, later active, error notification, terminated notification or final result write ends the subscription with write_failed.
func TestSubscriptionFrameWriteFailures(t *testing.T) {
	t.Run("a heartbeat due in the loop ends the stream when its write fails", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			req := subscriptionRequest(t, nil)
			req.heartbeat = 10 * time.Second
			fake, rec, sub, logs := newSubscriptionFixture(t, nil, req)
			rec.beatErr = errors.New("the beat write failed")
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			outcome := startSubscriptionRun(sub, ctx)
			synctest.Wait()
			time.Sleep(req.heartbeat)
			synctest.Wait()
			select {
			case result := <-outcome:
				if result.refused != nil || result.cause != nil {
					t.Fatalf("run returned (%v, %v)", result.refused, result.cause)
				}
			default:
				cancel()
				waitSubscription(t, outcome)
				t.Fatal("the subscription did not end after a failed heartbeat write")
			}
			calls := rec.snapshot()
			if len(calls) != 2 || calls[0].kind != "active" || calls[1].kind != "beat" ||
				calls[1].err == nil {
				t.Fatalf("the stream wrote %v, want active and a failed beat", rec.kinds())
			}
			ended := findSubscriptionLog(t, logs, "mcp: an event subscription has ended", "INFO")
			if ended["reason"] != "write_failed" || logAttrInt(t, ended, "sent") != 0 {
				t.Errorf("the ended record is %v, want write_failed with sent=0", ended)
			}
			if fake.closeCount() != 1 {
				t.Errorf("Close was called %d times, want 1", fake.closeCount())
			}
		})
	})

	t.Run("a heartbeat written from a handler ends the stream when its write fails", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			req := subscriptionRequest(t, nil)
			req.heartbeat = 10 * time.Second
			fake, rec, sub, logs := newSubscriptionFixture(t, nil, req)
			rec.beatErr = errors.New("the beat write failed")
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			opened := <-sub.calls.open(ctx, sub.caller, sub.request.arguments)
			if opened.err != nil {
				t.Fatalf("opening the source: %v", opened.err)
			}
			runner := &subscriptionRunner{s: sub, ctx: ctx, retryDelay: readRetryInitialDelay}
			runner.subCtx, runner.cancel = context.WithCancel(ctx)
			runner.openingCtx, runner.cancelOpening = context.WithTimeout(ctx, subscriptionOpeningLimit)
			defer func() {
				runner.cancel()
				runner.cancelOpening()
				sub.calls.close()
			}()
			runner.position = "0"
			runner.lastMessageAt = time.Now().Add(-req.heartbeat)
			runner.readInFlight = true
			if !runner.handleReadAnswer(result[sourcePage]{
				value: sourcePage{Page: events.Page{Cursor: "0"}},
			}) {
				t.Fatal("the handler did not end the subscription after the heartbeat write failed")
			}
			runner.cancel()
			runner.cancelOpening()
			sub.calls.close()
			ended := findSubscriptionLog(t, logs, "mcp: an event subscription has ended", "INFO")
			if ended["reason"] != "write_failed" || logAttrInt(t, ended, "sent") != 0 {
				t.Errorf("the ended record is %v, want write_failed with sent=0", ended)
			}
			if fake.closeCount() != 1 {
				t.Errorf("Close was called %d times, want 1", fake.closeCount())
			}
		})
	})

	t.Run("a later active write failure after a skipped event ends the stream", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			now := time.Now()
			evs := []events.Event{{
				ID: "e1", Time: now, Payload: map[string]any{"text": strings.Repeat("x", 16)},
			}}
			fake, rec, sub, logs := newSubscriptionFixture(t, evs, subscriptionRequest(t, pointer("0")))
			sub.maxEventBytes = 4
			rec.onActive = func(string, bool) {
				rec.activeErr = errors.New("the active write failed")
			}
			fake.end()
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			outcome := startSubscriptionRun(sub, ctx)
			result := waitSubscription(t, outcome)
			if result.refused != nil || result.cause != nil {
				t.Fatalf("run returned (%v, %v)", result.refused, result.cause)
			}
			calls := rec.snapshot()
			if len(calls) != 2 || calls[0].kind != "active" || calls[1].kind != "active" ||
				calls[1].err == nil || !calls[1].truncated {
				t.Fatalf("the stream wrote %v, want active and a failed later active", rec.kinds())
			}
			ended := findSubscriptionLog(t, logs, "mcp: an event subscription has ended", "INFO")
			if ended["reason"] != "write_failed" || logAttrInt(t, ended, "sent") != 0 {
				t.Errorf("the ended record is %v, want write_failed with sent=0", ended)
			}
			if fake.closeCount() != 1 {
				t.Errorf("Close was called %d times, want 1", fake.closeCount())
			}
		})
	})

	t.Run("a later active write failure after a truncated page ends the stream", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			now := time.Now()
			evs := []events.Event{
				{ID: "e1", Time: now, Payload: map[string]any{"n": 1}},
				{ID: "e2", Time: now, Payload: map[string]any{"n": 2}},
				{ID: "e3", Time: now, Payload: map[string]any{"n": 3}},
			}
			fake, rec, sub, logs := newSubscriptionFixture(t, evs, subscriptionRequest(t, pointer("0")))
			fake.setPageSize(1)
			fake.end()
			expired := false
			fake.setReadAfter(func() {
				if !expired {
					expired = true
					fake.expireBefore(2)
				}
			})
			rec.onActive = func(string, bool) {
				rec.activeErr = errors.New("the active write failed")
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			outcome := startSubscriptionRun(sub, ctx)
			result := waitSubscription(t, outcome)
			if result.refused != nil || result.cause != nil {
				t.Fatalf("run returned (%v, %v)", result.refused, result.cause)
			}
			calls := rec.snapshot()
			if len(calls) != 3 || calls[0].kind != "active" || calls[1].kind != "event" ||
				calls[2].kind != "active" || calls[2].err == nil || !calls[2].truncated {
				t.Fatalf("the stream wrote %v, want active, event and a failed truncated active",
					rec.kinds())
			}
			ended := findSubscriptionLog(t, logs, "mcp: an event subscription has ended", "INFO")
			if ended["reason"] != "write_failed" || logAttrInt(t, ended, "sent") != 1 {
				t.Errorf("the ended record is %v, want write_failed with sent=1", ended)
			}
			if fake.closeCount() != 1 {
				t.Errorf("Close was called %d times, want 1", fake.closeCount())
			}
		})
	})

	t.Run("an error notification write failure ends the stream", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			req := subscriptionRequest(t, nil)
			req.heartbeat = time.Hour
			fake, rec, sub, logs := newSubscriptionFixture(t, nil, req)
			fake.readErr = errors.New("the source failed")
			rec.failedErr = errors.New("the error notification failed")
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			outcome := startSubscriptionRun(sub, ctx)
			synctest.Wait()
			select {
			case result := <-outcome:
				if result.refused != nil || result.cause != nil {
					t.Fatalf("run returned (%v, %v)", result.refused, result.cause)
				}
			default:
				t.Fatal("the subscription did not end after a failed error notification write")
			}
			requireFrames(t, rec, "active", "failed(failed)")
			ended := findSubscriptionLog(t, logs, "mcp: an event subscription has ended", "INFO")
			if ended["reason"] != "write_failed" || logAttrInt(t, ended, "sent") != 0 {
				t.Errorf("the ended record is %v, want write_failed with sent=0", ended)
			}
			if fake.closeCount() != 1 {
				t.Errorf("Close was called %d times, want 1", fake.closeCount())
			}
		})
	})

	t.Run("a terminated write failure ends the stream", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			req := subscriptionRequest(t, nil)
			req.heartbeat = time.Hour
			fake, rec, sub, logs := newSubscriptionFixture(t, nil, req)
			fake.end()
			rec.terminatedErr = errors.New("the terminated write failed")
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			outcome := startSubscriptionRun(sub, ctx)
			result := waitSubscription(t, outcome)
			if result.refused != nil || result.cause != nil {
				t.Fatalf("run returned (%v, %v)", result.refused, result.cause)
			}
			requireFrames(t, rec, "active", "terminated(failed)")
			ended := findSubscriptionLog(t, logs, "mcp: an event subscription has ended", "INFO")
			if ended["reason"] != "write_failed" || logAttrInt(t, ended, "sent") != 0 {
				t.Errorf("the ended record is %v, want write_failed with sent=0", ended)
			}
			if fake.closeCount() != 1 {
				t.Errorf("Close was called %d times, want 1", fake.closeCount())
			}
		})
	})

	t.Run("a final result write failure on drain ends with write_failed", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			req := subscriptionRequest(t, nil)
			req.heartbeat = time.Hour
			fake, rec, sub, logs := newSubscriptionFixture(t, nil, req)
			rec.endErr = errors.New("the final result failed")
			draining := make(chan struct{})
			sub.draining = draining
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			outcome := startSubscriptionRun(sub, ctx)
			synctest.Wait()
			close(draining)
			result := waitSubscription(t, outcome)
			if result.refused != nil || result.cause != nil {
				t.Fatalf("run returned (%v, %v)", result.refused, result.cause)
			}
			requireFrames(t, rec, "active", "end(failed)")
			ended := findSubscriptionLog(t, logs, "mcp: an event subscription has ended", "INFO")
			if ended["reason"] != "write_failed" || logAttrInt(t, ended, "sent") != 0 {
				t.Errorf("the ended record is %v, want write_failed with sent=0", ended)
			}
			if fake.closeCount() != 1 {
				t.Errorf("Close was called %d times, want 1", fake.closeCount())
			}
		})
	})

	t.Run("a final result write failure after terminated ends with write_failed", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			req := subscriptionRequest(t, nil)
			req.heartbeat = time.Hour
			fake, rec, sub, logs := newSubscriptionFixture(t, nil, req)
			fake.end()
			rec.endErr = errors.New("the final result failed")
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			outcome := startSubscriptionRun(sub, ctx)
			result := waitSubscription(t, outcome)
			if result.refused != nil || result.cause != nil {
				t.Fatalf("run returned (%v, %v)", result.refused, result.cause)
			}
			requireFrames(t, rec, "active", "terminated", "end(failed)")
			ended := findSubscriptionLog(t, logs, "mcp: an event subscription has ended", "INFO")
			if ended["reason"] != "write_failed" || logAttrInt(t, ended, "sent") != 0 {
				t.Errorf("the ended record is %v, want write_failed with sent=0", ended)
			}
			if fake.closeCount() != 1 {
				t.Errorf("Close was called %d times, want 1", fake.closeCount())
			}
		})
	})

	t.Run("a final result write failure after a later 401 ends with write_failed", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			req := subscriptionRequest(t, nil)
			req.heartbeat = time.Hour
			fake, rec, sub, logs := newSubscriptionFixture(t, nil, req)
			rec.endErr = errors.New("the final result failed")
			sub.guardEvery = 10 * time.Second
			var mu sync.Mutex
			guardCalls := 0
			sub.guard = func(context.Context) (verdict, error) {
				mu.Lock()
				guardCalls++
				call := guardCalls
				mu.Unlock()
				if call == 1 {
					return verdict{}, nil
				}
				return verdict{
					refusal: &jsonrpc.Error{
						Code: eventsclient.CodeForbidden, Message: "unauthenticated",
					},
					unauthenticated: true,
				}, nil
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			outcome := startSubscriptionRun(sub, ctx)
			synctest.Wait()
			time.Sleep(sub.guardEvery)
			synctest.Wait()
			select {
			case result := <-outcome:
				if result.refused != nil || result.cause != nil {
					t.Fatalf("run returned (%v, %v)", result.refused, result.cause)
				}
			default:
				cancel()
				waitSubscription(t, outcome)
				t.Fatal("the subscription did not end after the later 401")
			}
			requireFrames(t, rec, "active", "end(failed)")
			ended := findSubscriptionLog(t, logs, "mcp: an event subscription has ended", "INFO")
			if ended["reason"] != "write_failed" || logAttrInt(t, ended, "sent") != 0 {
				t.Errorf("the ended record is %v, want write_failed with sent=0", ended)
			}
			if fake.closeCount() != 1 {
				t.Errorf("Close was called %d times, want 1", fake.closeCount())
			}
		})
	})
}

// TestSubscriptionChangedBeforeHeartbeat checks that an event added inside Read after the page arrives before the heartbeat is due.
func TestSubscriptionChangedBeforeHeartbeat(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		now := time.Now()
		e1 := events.Event{ID: "e1", Time: now, Payload: map[string]any{"n": 1}}
		e2 := events.Event{ID: "e2", Time: now, Payload: map[string]any{"n": 2}}
		fake, rec, sub, logs := newSubscriptionFixture(t, []events.Event{e1},
			subscriptionRequest(t, pointer("0")))
		fake.setReadAfter(func() {
			fake.add(e2)
			fake.setReadAfter(nil)
		})
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		rec.onEvent = func(index int, _ events.Event) {
			if index == 2 {
				cancel()
			}
		}
		outcome := startSubscriptionRun(sub, ctx)
		result := waitSubscription(t, outcome)
		if result.refused != nil || result.cause != nil {
			t.Fatalf("run returned (%v, %v)", result.refused, result.cause)
		}
		calls := requireFrames(t, rec, "active", "event", "event")
		if calls[1].event.ID != "e1" || calls[2].event.ID != "e2" {
			t.Errorf("the events are %q and %q, want e1 and e2",
				calls[1].event.ID, calls[2].event.ID)
		}
		gap := calls[2].at.Sub(calls[1].at)
		if gap != changedReadMinSpacing {
			t.Errorf("the second event arrived %v after the first, want %v",
				gap, changedReadMinSpacing)
		}
		for _, call := range calls {
			if call.kind == "beat" {
				t.Fatal("a heartbeat was sent before the event added inside Read")
			}
		}
		ended := findSubscriptionLog(t, logs, "mcp: an event subscription has ended", "INFO")
		if ended["reason"] != "disconnected" || logAttrInt(t, ended, "sent") != 2 {
			t.Errorf("the ended record is %v, want disconnected with sent=2", ended)
		}
	})
}

// TestSubscriptionChangedReadsAreSpacedFromThePreviousStart checks that a Changed read that takes fake time makes the next Changed read start 100 ms after the previous started.
func TestSubscriptionChangedReadsAreSpacedFromThePreviousStart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		now := time.Now()
		req := subscriptionRequest(t, pointer("0"))
		req.heartbeat = time.Hour
		fake, rec, sub, _ := newSubscriptionFixture(t, nil, req)
		var mu sync.Mutex
		reads := 0
		var readTimes []time.Time
		thirdStarted := make(chan struct{})
		fake.setReadFunc(func(_ context.Context, after string,
			notBefore time.Time,
		) (events.Page, error) {
			mu.Lock()
			reads++
			n := reads
			readTimes = append(readTimes, time.Now())
			mu.Unlock()
			switch n {
			case 1:
				return events.Page{Cursor: after}, nil
			case 2:
				time.Sleep(50 * time.Millisecond)
				fake.add(events.Event{ID: "e2", Time: now, Payload: map[string]any{"n": 2}})
				return events.Page{
					Events: []events.Event{{
						ID: "e1", Cursor: "1", Time: now, Payload: map[string]any{"n": 1},
					}},
					Cursor: "1",
				}, nil
			default:
				close(thirdStarted)
				return events.Page{Cursor: after}, nil
			}
		})
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		outcome := startSubscriptionRun(sub, ctx)
		synctest.Wait()
		fake.add(events.Event{ID: "trigger", Time: now, Payload: map[string]any{"n": 0}})
		<-thirdStarted
		cancel()
		result := waitSubscription(t, outcome)
		if result.refused != nil || result.cause != nil {
			t.Fatalf("run returned (%v, %v)", result.refused, result.cause)
		}
		mu.Lock()
		times := append([]time.Time(nil), readTimes...)
		mu.Unlock()
		if len(times) != 3 {
			t.Fatalf("Read was called %d times, want 3", len(times))
		}
		if got := times[1].Sub(times[0]); got != changedReadMinSpacing {
			t.Errorf("the first Changed read started %v after the opening read, want %v",
				got, changedReadMinSpacing)
		}
		if got := times[2].Sub(times[1]); got != changedReadMinSpacing {
			t.Errorf("the second Changed read started %v after the first started, want %v",
				got, changedReadMinSpacing)
		}
		if got := len(rec.successfulEvents()); got != 1 {
			t.Errorf("the stream delivered %d events, want 1: %v", got, rec.kinds())
		}
	})
}

// TestSubscriptionHeartbeat checks heartbeats during silence, event flow, hanging reads and hanging guards.
func TestSubscriptionHeartbeat(t *testing.T) {
	t.Run("heartbeat after silence and withheld events at each heartbeat", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			const heartbeat = 10 * time.Second
			now := time.Now()
			req := subscriptionRequest(t, nil)
			req.heartbeat = heartbeat
			fake, rec, sub, logs := newSubscriptionFixture(t, nil, req)
			fake.holdSignal(true)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			outcome := startSubscriptionRun(sub, ctx)
			synctest.Wait()
			active := rec.snapshot()[0]
			if active.kind != "active" {
				t.Fatalf("the first frame is %q, want active", active.kind)
			}
			e1 := events.Event{ID: "e1", Time: now, Payload: map[string]any{"n": 1}}
			fake.add(e1)
			time.Sleep(heartbeat)
			synctest.Wait()
			calls := rec.snapshot()
			if len(calls) != 3 || calls[1].kind != "beat" || calls[2].kind != "event" {
				t.Fatalf("after the first interval the stream wrote %v, want active, beat, event",
					rec.kinds())
			}
			if got := calls[1].at.Sub(active.at); got != heartbeat {
				t.Errorf("the first heartbeat was sent %v after active, want %v", got, heartbeat)
			}
			if calls[2].event.ID != "e1" {
				t.Errorf("the event after the first heartbeat is %q, want e1", calls[2].event.ID)
			}
			if calls[1].cursor != "0" {
				t.Errorf("the first heartbeat cursor is %q, want 0", calls[1].cursor)
			}
			e2 := events.Event{ID: "e2", Time: now, Payload: map[string]any{"n": 2}}
			fake.add(e2)
			time.Sleep(heartbeat)
			synctest.Wait()
			calls = rec.snapshot()
			if len(calls) != 5 || calls[3].kind != "beat" || calls[4].kind != "event" {
				t.Fatalf("after the second interval the stream wrote %v, want another beat and event",
					rec.kinds())
			}
			if got := calls[3].at.Sub(calls[2].at); got != heartbeat {
				t.Errorf("the second heartbeat was sent %v after the event, want %v", got, heartbeat)
			}
			if calls[4].event.ID != "e2" {
				t.Errorf("the event after the second heartbeat is %q, want e2", calls[4].event.ID)
			}
			cancel()
			result := waitSubscription(t, outcome)
			if result.refused != nil || result.cause != nil {
				t.Fatalf("run returned (%v, %v)", result.refused, result.cause)
			}
			ended := findSubscriptionLog(t, logs, "mcp: an event subscription has ended", "INFO")
			if logAttrInt(t, ended, "sent") != 2 {
				t.Errorf("the ended record is %v, want sent=2", ended)
			}
			if fake.closeCount() != 1 {
				t.Errorf("Close was called %d times, want 1", fake.closeCount())
			}
		})
	})

	t.Run("no heartbeat while events flow", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			const heartbeat = 10 * time.Second
			now := time.Now()
			req := subscriptionRequest(t, nil)
			req.heartbeat = heartbeat
			fake, rec, sub, _ := newSubscriptionFixture(t, nil, req)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			outcome := startSubscriptionRun(sub, ctx)
			synctest.Wait()
			for i := 1; i <= 4; i++ {
				fake.add(events.Event{
					ID: fmt.Sprintf("e%d", i), Time: now,
					Payload: map[string]any{"n": i},
				})
				synctest.Wait()
				time.Sleep(3 * time.Second)
				synctest.Wait()
			}
			for _, call := range rec.snapshot() {
				if call.kind == "beat" {
					t.Fatalf("a heartbeat was sent while events flowed: %v", rec.kinds())
				}
			}
			if got := len(rec.successfulEvents()); got != 4 {
				t.Errorf("the stream delivered %d events, want 4", got)
			}
			cancel()
			result := waitSubscription(t, outcome)
			if result.refused != nil || result.cause != nil {
				t.Fatalf("run returned (%v, %v)", result.refused, result.cause)
			}
		})
	})

	t.Run("heartbeat on time while a read hangs", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			const heartbeat = 10 * time.Second
			req := subscriptionRequest(t, nil)
			req.heartbeat = heartbeat
			fake, rec, sub, _ := newSubscriptionFixture(t, nil, req)
			fake.readBlock = true
			ctx, cancel := context.WithCancel(context.Background())
			outcome := startSubscriptionRun(sub, ctx)
			synctest.Wait()
			active := rec.snapshot()[0]
			time.Sleep(22 * time.Second)
			synctest.Wait()
			calls := rec.snapshot()
			if len(calls) != 3 || calls[1].kind != "beat" || calls[2].kind != "beat" {
				t.Fatalf("while the read hung the stream wrote %v, want active and two beats",
					rec.kinds())
			}
			if got := calls[1].at.Sub(active.at); got != heartbeat {
				t.Errorf("the first heartbeat was sent %v after active, want %v", got, heartbeat)
			}
			if got := calls[2].at.Sub(calls[1].at); got != heartbeat {
				t.Errorf("the second heartbeat was sent %v after the first, want %v", got, heartbeat)
			}
			cancel()
			result := waitSubscription(t, outcome)
			if result.refused != nil || result.cause != nil {
				t.Fatalf("run returned (%v, %v)", result.refused, result.cause)
			}
			if fake.closeCount() != 1 {
				t.Errorf("Close was called %d times, want 1", fake.closeCount())
			}
		})
	})

	t.Run("heartbeat on time while a guard run hangs", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			const (
				heartbeat  = 10 * time.Second
				guardEvery = 15 * time.Second
			)
			req := subscriptionRequest(t, nil)
			req.heartbeat = heartbeat
			fake, rec, sub, logs := newSubscriptionFixture(t, nil, req)
			sub.guardEvery = guardEvery
			var mu sync.Mutex
			guardCalls := 0
			sub.guard = func(ctx context.Context) (verdict, error) {
				mu.Lock()
				guardCalls++
				call := guardCalls
				mu.Unlock()
				if call == 1 {
					return verdict{}, nil
				}
				<-ctx.Done()
				return verdict{}, ctx.Err()
			}
			ctx, cancel := context.WithCancel(context.Background())
			outcome := startSubscriptionRun(sub, ctx)
			synctest.Wait()
			active := rec.snapshot()[0]
			time.Sleep(46 * time.Second)
			synctest.Wait()
			calls := rec.snapshot()
			var beats []frameCall
			for _, call := range calls {
				if call.kind == "beat" {
					beats = append(beats, call)
				}
			}
			if len(beats) != 4 {
				t.Fatalf("while the guard hung the stream wrote beats %d times (%v), want 4",
					len(beats), rec.kinds())
			}
			for i, beat := range beats {
				want := active.at.Add(time.Duration(i+1) * heartbeat)
				if !beat.at.Equal(want) {
					t.Errorf("beat %d was sent at %v, want %v", i+1, beat.at, want)
				}
			}
			mu.Lock()
			callsCount := guardCalls
			mu.Unlock()
			if callsCount != 2 {
				t.Errorf("the guard ran %d times, want 2", callsCount)
			}
			warn := findSubscriptionLog(t, logs, "mcp: the guard could not be checked", "WARN")
			if warn["error"] == nil {
				t.Errorf("the guard warning carries no error: %v", warn)
			}
			if _, ok := warn["guard"]; !ok {
				t.Errorf("the guard warning carries no guard attribute: %v", warn)
			}
			cancel()
			result := waitSubscription(t, outcome)
			if result.refused != nil || result.cause != nil {
				t.Fatalf("run returned (%v, %v)", result.refused, result.cause)
			}
			if fake.closeCount() != 1 {
				t.Errorf("Close was called %d times, want 1", fake.closeCount())
			}
		})
	})

	t.Run("a beat while a read hangs owes a read when the read returns", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			const heartbeat = 10 * time.Second
			req := subscriptionRequest(t, pointer("0"))
			req.heartbeat = heartbeat
			fake, rec, sub, _ := newSubscriptionFixture(t, nil, req)
			fake.holdSignal(true)
			slowStarted := make(chan struct{})
			slowRelease := make(chan struct{})
			var mu sync.Mutex
			reads := 0
			var readTimes []time.Time
			fake.setReadFunc(func(_ context.Context, after string,
				notBefore time.Time,
			) (events.Page, error) {
				mu.Lock()
				reads++
				n := reads
				readTimes = append(readTimes, time.Now())
				mu.Unlock()
				page, err := fake.defaultRead(after, notBefore)
				if n == 2 {
					close(slowStarted)
					<-slowRelease
				}
				return page, err
			})
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			outcome := startSubscriptionRun(sub, ctx)
			synctest.Wait()
			time.Sleep(heartbeat)
			synctest.Wait()
			<-slowStarted
			time.Sleep(time.Second)
			fake.add(events.Event{ID: "e1", Time: time.Now(), Payload: map[string]any{"n": 1}})
			synctest.Wait()
			time.Sleep(9 * time.Second)
			synctest.Wait()
			if got := countFrameKind(rec.snapshot(), "beat"); got != 2 {
				t.Fatalf("before the slow read returned the stream wrote %d beats, want 2: %v",
					got, rec.kinds())
			}
			time.Sleep(2 * time.Second)
			close(slowRelease)
			synctest.Wait()
			calls := rec.snapshot()
			if got := len(rec.successfulEvents()); got != 1 {
				t.Fatalf("after the slow read returned at 22s the stream delivered %d events, want 1: %v",
					got, rec.kinds())
			}
			if got, want := calls[len(calls)-1].event.ID, "e1"; got != want {
				t.Errorf("the event delivered when the slow read returned is %q, want %q", got, want)
			}
			mu.Lock()
			times := append([]time.Time(nil), readTimes...)
			mu.Unlock()
			if len(times) != 3 {
				t.Fatalf("Read was called %d times, want 3", len(times))
			}
			if got := times[2].Sub(times[1]); got != 12*time.Second {
				t.Errorf("the read owed by the beat started %v after the slow read began, want 12s", got)
			}
			cancel()
			result := waitSubscription(t, outcome)
			if result.refused != nil || result.cause != nil {
				t.Fatalf("run returned (%v, %v)", result.refused, result.cause)
			}
		})
	})
}

// TestSubscriptionRetry checks the growing retry delays, the return to one second and the changed-read rate.
func TestSubscriptionRetry(t *testing.T) {
	t.Run("delays grow to thirty seconds and return to one second", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			now := time.Now()
			req := subscriptionRequest(t, nil)
			req.heartbeat = 5 * time.Minute
			fake, rec, sub, logs := newSubscriptionFixture(t, nil, req)
			var mu sync.Mutex
			var readTimes []time.Time
			reads := 0
			done := make(chan struct{})
			fake.setReadFunc(func(_ context.Context, after string,
				_ time.Time,
			) (events.Page, error) {
				mu.Lock()
				reads++
				n := reads
				readTimes = append(readTimes, time.Now())
				mu.Unlock()
				switch {
				case n <= 7:
					return events.Page{}, fmt.Errorf("SECRET attempt %d failed", n)
				case n == 8:
					return events.Page{
						Events: []events.Event{{
							ID: "e8", Cursor: "1", Time: now,
							Payload: map[string]any{"n": 8},
						}},
						Cursor: "1", More: true,
					}, nil
				case n == 9:
					return events.Page{}, errors.New("failure after recovery")
				case n == 10:
					close(done)
					return events.Page{Cursor: after}, nil
				default:
					return events.Page{Cursor: after}, nil
				}
			})
			ctx, cancel := context.WithCancel(context.Background())
			outcome := startSubscriptionRun(sub, ctx)
			<-done
			synctest.Wait()
			cancel()
			result := waitSubscription(t, outcome)
			if result.refused != nil || result.cause != nil {
				t.Fatalf("run returned (%v, %v)", result.refused, result.cause)
			}
			mu.Lock()
			times := append([]time.Time(nil), readTimes...)
			mu.Unlock()
			if len(times) != 10 {
				t.Fatalf("Read was called %d times, want 10", len(times))
			}
			wantOffsets := []time.Duration{
				0,
				time.Second,
				3 * time.Second,
				7 * time.Second,
				15 * time.Second,
				31 * time.Second,
				61 * time.Second,
				91 * time.Second,
				91 * time.Second,
				92 * time.Second,
			}
			for i, want := range wantOffsets {
				if got := times[i].Sub(times[0]); got != want {
					t.Errorf("Read %d started %v after the first, want %v", i+1, got, want)
				}
			}
			frames := rec.snapshot()
			if got := countFrameKind(frames, "failed"); got != 8 {
				t.Errorf("the stream wrote %d error notifications, want 8", got)
			}
			for _, call := range frames {
				if call.kind == "failed" {
					if call.reason == nil || call.reason.Code != jsonrpc.CodeInternalError {
						t.Errorf("the error notification is %v, want code %d",
							call.reason, jsonrpc.CodeInternalError)
					}
					if strings.Contains(call.reason.Message, "SECRET") {
						t.Errorf("the error notification carries the source error: %q",
							call.reason.Message)
					}
				}
			}
			if got := countFrameKind(frames, "event"); got != 1 {
				t.Errorf("the stream wrote %d events, want 1", got)
			}
			if got := countSubscriptionLogs(t, logs, "mcp: reading events failed", "WARN"); got != 2 {
				t.Errorf("reading events failed was logged %d times, want 2", got)
			}
			if got := countSubscriptionLogs(t, logs, "mcp: reading events works again", "INFO"); got != 2 {
				t.Errorf("reading events works again was logged %d times, want 2", got)
			}
			if fake.closeCount() != 1 {
				t.Errorf("Close was called %d times, want 1", fake.closeCount())
			}
		})
	})

	t.Run("a source whose channel is always closed is read ten times a second at most", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			req := subscriptionRequest(t, pointer("0"))
			req.heartbeat = 5 * time.Minute
			fake, _, sub, _ := newSubscriptionFixture(t, nil, req)
			fake.end()
			var mu sync.Mutex
			var readTimes []time.Time
			fake.setReadFunc(func(_ context.Context, after string,
				_ time.Time,
			) (events.Page, error) {
				mu.Lock()
				readTimes = append(readTimes, time.Now())
				mu.Unlock()
				return events.Page{Cursor: after}, nil
			})
			ctx, cancel := context.WithCancel(context.Background())
			outcome := startSubscriptionRun(sub, ctx)
			synctest.Wait()
			time.Sleep(2 * time.Second)
			synctest.Wait()
			cancel()
			result := waitSubscription(t, outcome)
			if result.refused != nil || result.cause != nil {
				t.Fatalf("run returned (%v, %v)", result.refused, result.cause)
			}
			mu.Lock()
			times := append([]time.Time(nil), readTimes...)
			mu.Unlock()
			if len(times) < 2 {
				t.Fatalf("Read was called %d times, want repeated reads", len(times))
			}
			for i := 1; i < len(times); i++ {
				if gap := times[i].Sub(times[i-1]); gap < changedReadMinSpacing {
					t.Errorf("Read %d started %v after Read %d, want at least %v",
						i+1, gap, i, changedReadMinSpacing)
				}
			}
			elapsed := times[len(times)-1].Sub(times[0]).Seconds()
			if rate := float64(len(times)-1) / elapsed; rate > 10.01 {
				t.Errorf("the source was read %.2f times a second, want at most 10", rate)
			}
			if len(times) > 21 {
				t.Errorf("the source was read %d times in two seconds, want at most 21", len(times))
			}
		})
	})
}

func countFrameKind(calls []frameCall, kind string) int {
	count := 0
	for _, call := range calls {
		if call.kind == kind {
			count++
		}
	}
	return count
}

// TestSubscriptionGuardRuns checks guard re-checks at five and ten minutes.
func TestSubscriptionGuardRuns(t *testing.T) {
	cases := []struct {
		name           string
		sleep          time.Duration
		answers        []func() (verdict, error)
		wantCalls      int
		wantKinds      []string
		wantReason     string
		wantTerminated bool
		wantWarnings   int
	}{
		{
			name:      "refusing at five minutes terminates",
			sleep:     5 * time.Minute,
			wantCalls: 2,
			answers: []func() (verdict, error){
				func() (verdict, error) { return verdict{}, nil },
				func() (verdict, error) {
					return verdict{refusal: &jsonrpc.Error{
						Code: eventsclient.CodeForbidden, Message: "revoked",
					}}, nil
				},
			},
			wantKinds:      []string{"active", "terminated", "end"},
			wantReason:     "access_lost",
			wantTerminated: true,
		},
		{
			name:      "401 at ten minutes ends with the final result alone",
			sleep:     10 * time.Minute,
			wantCalls: 3,
			answers: []func() (verdict, error){
				func() (verdict, error) { return verdict{}, nil },
				func() (verdict, error) { return verdict{}, nil },
				func() (verdict, error) {
					return verdict{
						refusal: &jsonrpc.Error{
							Code: eventsclient.CodeForbidden, Message: "unauthenticated",
						},
						unauthenticated: true,
					}, nil
				},
			},
			wantKinds:  []string{"active", "end"},
			wantReason: "unauthenticated",
		},
		{
			name:      "undecided then refusing",
			sleep:     10 * time.Minute,
			wantCalls: 3,
			answers: []func() (verdict, error){
				func() (verdict, error) { return verdict{}, nil },
				func() (verdict, error) {
					return verdict{}, errors.New("SECRET guard unavailable")
				},
				func() (verdict, error) {
					return verdict{refusal: &jsonrpc.Error{
						Code: eventsclient.CodeForbidden, Message: "revoked",
					}}, nil
				},
			},
			wantKinds:      []string{"active", "terminated", "end"},
			wantReason:     "access_lost",
			wantTerminated: true,
			wantWarnings:   1,
		},
		{
			name:      "guard rejects arguments at five minutes",
			sleep:     5 * time.Minute,
			wantCalls: 2,
			answers: []func() (verdict, error){
				func() (verdict, error) { return verdict{}, nil },
				func() (verdict, error) {
					return verdict{refusal: &jsonrpc.Error{
						Code: eventsclient.CodeInvalidParams, Message: "bad arguments",
					}}, nil
				},
			},
			wantKinds:      []string{"active", "terminated", "end"},
			wantReason:     "invalid_arguments",
			wantTerminated: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				req := subscriptionRequest(t, nil)
				req.heartbeat = time.Hour
				fake, rec, sub, logs := newSubscriptionFixture(t, nil, req)
				const guardOperationID = "orders.watch"
				sub.guardName = guardOperationID
				var mu sync.Mutex
				var callTimes []time.Time
				sub.guard = func(context.Context) (verdict, error) {
					mu.Lock()
					index := len(callTimes)
					callTimes = append(callTimes, time.Now())
					mu.Unlock()
					if index >= len(tc.answers) {
						t.Errorf("the guard ran more times than scripted (%d)", index+1)
						return verdict{}, nil
					}
					return tc.answers[index]()
				}
				outcome := startSubscriptionRun(sub, context.Background())
				time.Sleep(tc.sleep)
				result := waitSubscription(t, outcome)
				if result.refused != nil || result.cause != nil {
					t.Fatalf("run returned (%v, %v)", result.refused, result.cause)
				}
				calls := requireFrames(t, rec, tc.wantKinds...)
				mu.Lock()
				times := append([]time.Time(nil), callTimes...)
				mu.Unlock()
				if len(times) != tc.wantCalls {
					t.Fatalf("the guard ran %d times, want %d", len(times), tc.wantCalls)
				}
				for i, at := range times {
					want := time.Duration(i) * 5 * time.Minute
					if got := at.Sub(times[0]); got != want {
						t.Errorf("guard run %d started %v after the first, want %v", i+1, got, want)
					}
				}
				if tc.wantTerminated {
					wantCode := int64(eventsclient.CodeForbidden)
					if tc.wantReason == "invalid_arguments" {
						wantCode = eventsclient.CodeInvalidParams
					}
					if calls[1].reason == nil || calls[1].reason.Code != wantCode {
						t.Errorf("the terminated reason is %v, want code %d",
							calls[1].reason, wantCode)
					}
				}
				ended := findSubscriptionLog(t, logs, "mcp: an event subscription has ended", "INFO")
				if ended["reason"] != tc.wantReason {
					t.Errorf("the ended reason is %v, want %s", ended["reason"], tc.wantReason)
				}
				if got := countSubscriptionLogs(t, logs, "mcp: the guard could not be checked", "WARN"); got != tc.wantWarnings {
					t.Errorf("the guard warning was logged %d times, want %d", got, tc.wantWarnings)
				}
				if tc.wantWarnings > 0 {
					warn := findSubscriptionLog(t, logs, "mcp: the guard could not be checked", "WARN")
					if got, _ := warn["guard"].(string); got != guardOperationID {
						t.Errorf("the guard warning names %v, want %q", warn["guard"], guardOperationID)
					}
				}
				if strings.Contains(logs.String(), "revoked") {
					t.Error("a log record carries the guard's message")
				}
				if fake.closeCount() != 1 {
					t.Errorf("Close was called %d times, want 1", fake.closeCount())
				}
			})
		})
	}
}

// TestSubscriptionGuardPanic checks that a panic in a later guard run is logged and leaves the subscription open.
func TestSubscriptionGuardPanic(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		req := subscriptionRequest(t, nil)
		req.heartbeat = time.Hour
		fake, rec, sub, logs := newSubscriptionFixture(t, nil, req)
		sub.guardEvery = 5 * time.Second
		const guardOperationID = "orders.watch"
		sub.guardName = guardOperationID
		var mu sync.Mutex
		guardCalls := 0
		sub.guard = func(context.Context) (verdict, error) {
			mu.Lock()
			guardCalls++
			call := guardCalls
			mu.Unlock()
			if call == 1 {
				return verdict{}, nil
			}
			panic("guard exploded")
		}
		ctx, cancel := context.WithCancel(context.Background())
		outcome := startSubscriptionRun(sub, ctx)
		synctest.Wait()
		time.Sleep(6 * time.Second)
		synctest.Wait()
		mu.Lock()
		callsCount := guardCalls
		mu.Unlock()
		if callsCount != 2 {
			t.Fatalf("the guard ran %d times, want 2", callsCount)
		}
		requireFrames(t, rec, "active")
		sourceCallsRequirePanicLog(t, logs)
		warn := findSubscriptionLog(t, logs, "mcp: the guard could not be checked", "WARN")
		if warn["error"] == nil {
			t.Errorf("the guard warning carries no error: %v", warn)
		}
		if got, _ := warn["guard"].(string); got != guardOperationID {
			t.Errorf("the guard warning names %v, want %q", warn["guard"], guardOperationID)
		}
		cancel()
		result := waitSubscription(t, outcome)
		if result.refused != nil || result.cause != nil {
			t.Fatalf("run returned (%v, %v)", result.refused, result.cause)
		}
		ended := findSubscriptionLog(t, logs, "mcp: an event subscription has ended", "INFO")
		if ended["reason"] != "disconnected" {
			t.Errorf("the ended reason is %v, want disconnected", ended["reason"])
		}
		if fake.closeCount() != 1 {
			t.Errorf("Close was called %d times, want 1", fake.closeCount())
		}
	})
}

// TestSubscriptionLimits checks a read that ignores its context, the sixty-second opening limit and maxAgeMs.
func TestSubscriptionLimits(t *testing.T) {
	t.Run("a read that ignores its context is not followed by a second call while heartbeats go on", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			const heartbeat = 10 * time.Second
			req := subscriptionRequest(t, nil)
			req.heartbeat = heartbeat
			fake, rec, sub, logs := newSubscriptionFixture(t, nil, req)
			release := make(chan struct{})
			started := make(chan struct{})
			secondStarted := make(chan struct{})
			var mu sync.Mutex
			reads := 0
			var readTimes []time.Time
			fake.setReadFunc(func(_ context.Context, after string,
				_ time.Time,
			) (events.Page, error) {
				mu.Lock()
				reads++
				n := reads
				readTimes = append(readTimes, time.Now())
				mu.Unlock()
				if n == 1 {
					close(started)
					<-release
					return events.Page{Cursor: after}, nil
				}
				if n == 2 {
					close(secondStarted)
				}
				return events.Page{Cursor: after}, nil
			})
			ctx, cancel := context.WithCancel(context.Background())
			outcome := startSubscriptionRun(sub, ctx)
			<-started
			synctest.Wait()
			active := rec.snapshot()[0]
			time.Sleep(42 * time.Second)
			synctest.Wait()
			mu.Lock()
			readsNow := reads
			mu.Unlock()
			if readsNow != 1 {
				t.Fatalf("Read was called %d times while the first call hung, want 1", readsNow)
			}
			calls := rec.snapshot()
			var beats []frameCall
			for _, call := range calls {
				if call.kind == "beat" {
					beats = append(beats, call)
				}
			}
			if len(beats) != 4 {
				t.Fatalf("the stream wrote %d heartbeats (%v), want 4", len(beats), rec.kinds())
			}
			for i, beat := range beats {
				want := active.at.Add(time.Duration(i+1) * heartbeat)
				if !beat.at.Equal(want) {
					t.Errorf("beat %d was sent at %v, want %v", i+1, beat.at, want)
				}
			}
			failure := findSubscriptionLog(t, logs, "mcp: reading events failed", "WARN")
			if failure["error"] == nil {
				t.Errorf("the failure record carries no error: %v", failure)
			}
			if countFrameKind(calls, "failed") != 1 {
				t.Errorf("the stream wrote %d error notifications, want 1",
					countFrameKind(calls, "failed"))
			}
			close(release)
			<-secondStarted
			synctest.Wait()
			mu.Lock()
			times := append([]time.Time(nil), readTimes...)
			mu.Unlock()
			if len(times) != 2 {
				t.Fatalf("Read was called %d times after the hang, want 2", len(times))
			}
			if got := times[1].Sub(times[0]); got != 42*time.Second {
				t.Errorf("the second Read started %v after the first, want 42s", got)
			}
			cancel()
			result := waitSubscription(t, outcome)
			if result.refused != nil || result.cause != nil {
				t.Fatalf("run returned (%v, %v)", result.refused, result.cause)
			}
			if fake.closeCount() != 1 {
				t.Errorf("Close was called %d times, want 1", fake.closeCount())
			}
		})
	})

	t.Run("an opening that hangs ends at sixty seconds with an internal error", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			fake, rec, sub, logs := newSubscriptionFixture(t, nil, subscriptionRequest(t, nil))
			fake.openBlock = true
			start := time.Now()
			outcome := startSubscriptionRun(sub, context.Background())
			result := waitSubscription(t, outcome)
			if elapsed := time.Since(start); elapsed != subscriptionOpeningLimit {
				t.Errorf("the opening ended after %v, want %v", elapsed, subscriptionOpeningLimit)
			}
			if result.refused == nil {
				t.Fatal("run returned no refusal")
			}
			if result.refused.Code != jsonrpc.CodeInternalError {
				t.Errorf("the refusal code is %d, want %d",
					result.refused.Code, jsonrpc.CodeInternalError)
			}
			if result.cause == nil {
				t.Error("run returned no cause for the log")
			}
			if strings.Contains(result.refused.Message, "timed out") {
				t.Errorf("the refusal text %q names the timeout, want a generic message",
					result.refused.Message)
			}
			if fake.openCount() != 1 {
				t.Errorf("Open was called %d times, want 1", fake.openCount())
			}
			if fake.closeCount() != 0 {
				t.Errorf("Close was called %d times, want 0", fake.closeCount())
			}
			if len(rec.snapshot()) != 0 {
				t.Errorf("frames written: %v, want none", rec.kinds())
			}
			if logs.Len() != 0 {
				t.Errorf("logs written on a refused opening:\n%s", logs.String())
			}
		})
	})

	t.Run("maxAgeMs sets notBefore for a resume", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			start := time.Now()
			req := subscriptionRequest(t, pointer("0"))
			req.maxAge = pointer(5 * time.Second)
			req.heartbeat = time.Hour
			fake, rec, sub, _ := newSubscriptionFixture(t, nil, req)
			var mu sync.Mutex
			var notBefores []time.Time
			reads := 0
			fake.setReadFunc(func(_ context.Context, _ string, notBefore time.Time) (events.Page, error) {
				mu.Lock()
				reads++
				n := reads
				notBefores = append(notBefores, notBefore)
				mu.Unlock()
				if n == 1 {
					return events.Page{Cursor: "1", More: true}, nil
				}
				return events.Page{}, events.ErrEnded
			})
			outcome := startSubscriptionRun(sub, context.Background())
			result := waitSubscription(t, outcome)
			if result.refused != nil || result.cause != nil {
				t.Fatalf("run returned (%v, %v)", result.refused, result.cause)
			}
			requireFrames(t, rec, "active", "terminated", "end")
			mu.Lock()
			got := append([]time.Time(nil), notBefores...)
			mu.Unlock()
			if len(got) != 2 {
				t.Fatalf("Read was called %d times, want 2", len(got))
			}
			want := start.Add(-5 * time.Second)
			for i, value := range got {
				if !value.Equal(want) {
					t.Errorf("Read %d received notBefore %v, want %v", i+1, value, want)
				}
			}
		})
	})

	t.Run("maxAgeMs is ignored for a null cursor", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			req := subscriptionRequest(t, nil)
			req.maxAge = pointer(5 * time.Second)
			req.heartbeat = time.Hour
			fake, rec, sub, _ := newSubscriptionFixture(t, nil, req)
			var mu sync.Mutex
			var notBefores []time.Time
			reads := 0
			fake.setReadFunc(func(_ context.Context, _ string, notBefore time.Time) (events.Page, error) {
				mu.Lock()
				reads++
				n := reads
				notBefores = append(notBefores, notBefore)
				mu.Unlock()
				if n == 1 {
					return events.Page{Cursor: "1", More: true}, nil
				}
				return events.Page{}, events.ErrEnded
			})
			outcome := startSubscriptionRun(sub, context.Background())
			result := waitSubscription(t, outcome)
			if result.refused != nil || result.cause != nil {
				t.Fatalf("run returned (%v, %v)", result.refused, result.cause)
			}
			calls := requireFrames(t, rec, "active", "terminated", "end")
			if calls[0].cursor != "0" || calls[0].truncated {
				t.Errorf("the active is cursor=%q truncated=%v, want 0 false",
					calls[0].cursor, calls[0].truncated)
			}
			mu.Lock()
			got := append([]time.Time(nil), notBefores...)
			mu.Unlock()
			if len(got) != 2 {
				t.Fatalf("Read was called %d times, want 2", len(got))
			}
			for i, value := range got {
				if !value.IsZero() {
					t.Errorf("Read %d received notBefore %v with a null cursor, want zero", i+1, value)
				}
			}
		})
	})

	t.Run("a drain during the opening is refused with an internal error", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			fake, rec, sub, logs := newSubscriptionFixture(t, nil, subscriptionRequest(t, nil))
			fake.openBlock = true
			draining := make(chan struct{})
			sub.draining = draining
			outcome := startSubscriptionRun(sub, context.Background())
			synctest.Wait()
			close(draining)
			result := waitSubscription(t, outcome)
			if result.refused == nil {
				t.Fatal("run returned no refusal")
			}
			if result.refused.Code != jsonrpc.CodeInternalError {
				t.Errorf("the refusal code is %d, want %d",
					result.refused.Code, jsonrpc.CodeInternalError)
			}
			if result.cause == nil {
				t.Error("run returned no cause for the log")
			}
			if fake.openCount() != 1 {
				t.Errorf("Open was called %d times, want 1", fake.openCount())
			}
			if fake.closeCount() != 0 {
				t.Errorf("Close was called %d times, want 0", fake.closeCount())
			}
			if len(rec.snapshot()) != 0 {
				t.Errorf("frames written: %v, want none", rec.kinds())
			}
			if logs.Len() != 0 {
				t.Errorf("logs written on a refused opening:\n%s", logs.String())
			}
		})
	})

	t.Run("the opening limit covers a slow guard and a hanging Open together", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			fake, rec, sub, _ := newSubscriptionFixture(t, nil, subscriptionRequest(t, nil))
			fake.openBlock = true
			sub.guard = func(context.Context) (verdict, error) {
				time.Sleep(25 * time.Second)
				return verdict{}, nil
			}
			start := time.Now()
			outcome := startSubscriptionRun(sub, context.Background())
			result := waitSubscription(t, outcome)
			if elapsed := time.Since(start); elapsed != subscriptionOpeningLimit {
				t.Errorf("the opening ended after %v, want %v", elapsed, subscriptionOpeningLimit)
			}
			if result.refused == nil || result.refused.Code != jsonrpc.CodeInternalError {
				t.Fatalf("the refusal is %v, want code %d", result.refused, jsonrpc.CodeInternalError)
			}
			if result.cause == nil {
				t.Error("run returned no cause for the log")
			}
			if len(rec.snapshot()) != 0 {
				t.Errorf("frames written: %v, want none", rec.kinds())
			}
			if fake.openCount() != 1 {
				t.Errorf("Open was called %d times, want 1", fake.openCount())
			}
		})
	})

	t.Run("Open receives the subscription's context, which outlives the opening", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			req := subscriptionRequest(t, nil)
			req.heartbeat = time.Hour
			fake, _, sub, _ := newSubscriptionFixture(t, nil, req)
			openCtxCh := make(chan context.Context, 1)
			fake.openFunc = func(ctx context.Context, _ events.Caller,
				_ json.RawMessage,
			) (events.Stream, error) {
				openCtxCh <- ctx
				return fake, nil
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			outcome := startSubscriptionRun(sub, ctx)
			synctest.Wait()
			openCtx := <-openCtxCh
			time.Sleep(subscriptionOpeningLimit + time.Second)
			synctest.Wait()
			if err := openCtx.Err(); err != nil {
				t.Fatalf("Open's context ended after %v while the subscription was open: %v",
					subscriptionOpeningLimit+time.Second, err)
			}
			select {
			case result := <-outcome:
				t.Fatalf("the subscription ended before it was cancelled: %+v", result)
			default:
			}
			cancel()
			result := waitSubscription(t, outcome)
			if result.refused != nil || result.cause != nil {
				t.Fatalf("run returned (%v, %v)", result.refused, result.cause)
			}
			if !errors.Is(openCtx.Err(), context.Canceled) {
				t.Errorf("Open's context ended with %v after the subscription ended, want context.Canceled",
					openCtx.Err())
			}
		})
	})

	t.Run("maxAgeMs 1000 sets notBefore one second before the opening", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			start := time.Now()
			maxAge, ok := streamMaxAge(json.RawMessage(`1000`))
			if !ok || maxAge == nil {
				t.Fatal("maxAgeMs 1000 was refused")
			}
			req := subscriptionRequest(t, pointer("0"))
			req.maxAge = maxAge
			req.heartbeat = time.Hour
			old := events.Event{
				ID: "old", Time: start.Add(-1500 * time.Millisecond),
				Payload: map[string]any{"n": 1},
			}
			recent := events.Event{
				ID: "recent", Time: start.Add(-500 * time.Millisecond),
				Payload: map[string]any{"n": 2},
			}
			fake, rec, sub, _ := newSubscriptionFixture(t, []events.Event{old, recent}, req)
			var mu sync.Mutex
			var notBefores []time.Time
			fake.setReadFunc(func(_ context.Context, after string,
				notBefore time.Time,
			) (events.Page, error) {
				mu.Lock()
				notBefores = append(notBefores, notBefore)
				mu.Unlock()
				return fake.defaultRead(after, notBefore)
			})
			fake.end()
			outcome := startSubscriptionRun(sub, context.Background())
			result := waitSubscription(t, outcome)
			if result.refused != nil || result.cause != nil {
				t.Fatalf("run returned (%v, %v)", result.refused, result.cause)
			}
			calls := requireFrames(t, rec, "active", "event", "terminated", "end")
			if calls[0].cursor != "1" || !calls[0].truncated {
				t.Errorf("the first active is cursor=%q truncated=%v, want 1 true",
					calls[0].cursor, calls[0].truncated)
			}
			if calls[1].event.ID != "recent" || calls[1].event.Cursor != "2" {
				t.Errorf("the event is %q at %q, want recent at 2",
					calls[1].event.ID, calls[1].event.Cursor)
			}
			mu.Lock()
			got := append([]time.Time(nil), notBefores...)
			mu.Unlock()
			if len(got) == 0 {
				t.Fatal("Read was not called")
			}
			want := start.Add(-time.Second)
			for i, value := range got {
				if !value.Equal(want) {
					t.Errorf("Read %d received notBefore %v, want %v", i+1, value, want)
				}
			}
		})
	})

	t.Run("notBefore stays fixed at the opening across reads at different times", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			const heartbeat = 10 * time.Second
			start := time.Now()
			req := subscriptionRequest(t, pointer("0"))
			req.maxAge = pointer(5 * time.Second)
			req.heartbeat = heartbeat
			fake, rec, sub, _ := newSubscriptionFixture(t, nil, req)
			fake.holdSignal(true)
			var mu sync.Mutex
			var notBefores []time.Time
			fake.setReadFunc(func(_ context.Context, after string,
				notBefore time.Time,
			) (events.Page, error) {
				mu.Lock()
				notBefores = append(notBefores, notBefore)
				mu.Unlock()
				return events.Page{Cursor: after}, nil
			})
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			outcome := startSubscriptionRun(sub, ctx)
			synctest.Wait()
			time.Sleep(heartbeat)
			synctest.Wait()
			cancel()
			result := waitSubscription(t, outcome)
			if result.refused != nil || result.cause != nil {
				t.Fatalf("run returned (%v, %v)", result.refused, result.cause)
			}
			requireFrames(t, rec, "active", "beat")
			mu.Lock()
			got := append([]time.Time(nil), notBefores...)
			mu.Unlock()
			if len(got) < 2 {
				t.Fatalf("Read was called %d times, want at least 2", len(got))
			}
			want := start.Add(-5 * time.Second)
			for i, value := range got {
				if !value.Equal(want) {
					t.Errorf("Read %d received notBefore %v, want %v", i+1, value, want)
				}
			}
		})
	})
}

// TestSubscriptionGuardDuringPage checks that a guard run that becomes due while a page is written starts between events and its refusal or 401 ends the subscription before the next event.
func TestSubscriptionGuardDuringPage(t *testing.T) {
	cases := []struct {
		name      string
		answer    func() (verdict, error)
		wantKinds []string
		wantCode  int64
		reason    string
	}{
		{
			name: "refusal terminates before the next event",
			answer: func() (verdict, error) {
				return verdict{refusal: &jsonrpc.Error{
					Code: eventsclient.CodeForbidden, Message: "revoked",
				}}, nil
			},
			wantKinds: []string{"active", "event", "terminated", "end"},
			wantCode:  eventsclient.CodeForbidden,
			reason:    "access_lost",
		},
		{
			name: "401 ends with the final result alone",
			answer: func() (verdict, error) {
				return verdict{
					refusal: &jsonrpc.Error{
						Code: eventsclient.CodeForbidden, Message: "unauthenticated",
					},
					unauthenticated: true,
				}, nil
			},
			wantKinds: []string{"active", "event", "end"},
			reason:    "unauthenticated",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				const guardEvery = 10 * time.Second
				now := time.Now()
				evs := []events.Event{
					{ID: "e1", Time: now, Payload: map[string]any{"n": 1}},
					{ID: "e2", Time: now, Payload: map[string]any{"n": 2}},
					{ID: "e3", Time: now, Payload: map[string]any{"n": 3}},
				}
				req := subscriptionRequest(t, pointer("0"))
				req.heartbeat = time.Hour
				fake, rec, sub, logs := newSubscriptionFixture(t, evs, req)
				fake.end()
				sub.guardEvery = guardEvery
				var mu sync.Mutex
				guardCalls := 0
				sub.guard = func(context.Context) (verdict, error) {
					mu.Lock()
					guardCalls++
					call := guardCalls
					mu.Unlock()
					if call == 1 {
						return verdict{}, nil
					}
					return tc.answer()
				}
				rec.onEvent = func(index int, _ events.Event) {
					if index == 1 {
						time.Sleep(guardEvery)
					}
				}
				outcome := startSubscriptionRun(sub, context.Background())
				result := waitSubscription(t, outcome)
				if result.refused != nil || result.cause != nil {
					t.Fatalf("run returned (%v, %v)", result.refused, result.cause)
				}
				calls := requireFrames(t, rec, tc.wantKinds...)
				if tc.wantCode != 0 {
					if calls[2].reason == nil || calls[2].reason.Code != tc.wantCode {
						t.Errorf("the terminated reason is %v, want code %d",
							calls[2].reason, tc.wantCode)
					}
				}
				mu.Lock()
				ran := guardCalls
				mu.Unlock()
				if ran != 2 {
					t.Errorf("the guard ran %d times, want 2", ran)
				}
				ended := findSubscriptionLog(t, logs, "mcp: an event subscription has ended", "INFO")
				if ended["reason"] != tc.reason {
					t.Errorf("the ended reason is %v, want %s", ended["reason"], tc.reason)
				}
				if fake.closeCount() != 1 {
					t.Errorf("Close was called %d times, want 1", fake.closeCount())
				}
			})
		})
	}
}

// TestSubscriptionGuardOverlapAndRetry checks that only one guard run is in flight at a time and that a heartbeat does not read while a retry is pending.
func TestSubscriptionGuardOverlapAndRetry(t *testing.T) {
	t.Run("only one guard run at a time", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			req := subscriptionRequest(t, nil)
			req.heartbeat = time.Hour
			_, _, sub, _ := newSubscriptionFixture(t, nil, req)
			sub.guardEvery = 5 * time.Second
			started := make(chan struct{})
			release := make(chan struct{})
			var mu sync.Mutex
			guardCalls := 0
			active := 0
			maxActive := 0
			sub.guard = func(context.Context) (verdict, error) {
				mu.Lock()
				guardCalls++
				call := guardCalls
				active++
				if active > maxActive {
					maxActive = active
				}
				mu.Unlock()
				if call == 2 {
					close(started)
					<-release
				}
				mu.Lock()
				active--
				mu.Unlock()
				return verdict{}, nil
			}
			ctx, cancel := context.WithCancel(context.Background())
			outcome := startSubscriptionRun(sub, ctx)
			<-started
			synctest.Wait()
			time.Sleep(50 * time.Second)
			synctest.Wait()
			mu.Lock()
			ran := guardCalls
			peak := maxActive
			mu.Unlock()
			if ran != 2 {
				t.Errorf("the guard ran %d times while the second run blocked, want 2", ran)
			}
			if peak > 1 {
				t.Errorf("%d guard runs overlapped, want at most 1", peak)
			}
			close(release)
			cancel()
			result := waitSubscription(t, outcome)
			if result.refused != nil || result.cause != nil {
				t.Fatalf("run returned (%v, %v)", result.refused, result.cause)
			}
		})
	})

	t.Run("a heartbeat does not read while a retry is pending", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			const heartbeat = 5 * time.Second
			req := subscriptionRequest(t, nil)
			req.heartbeat = heartbeat
			fake, rec, sub, _ := newSubscriptionFixture(t, nil, req)
			var mu sync.Mutex
			reads := 0
			var readTimes []time.Time
			fake.setReadFunc(func(_ context.Context, after string,
				_ time.Time,
			) (events.Page, error) {
				mu.Lock()
				reads++
				n := reads
				readTimes = append(readTimes, time.Now())
				mu.Unlock()
				if n <= 4 {
					return events.Page{}, fmt.Errorf("read %d failed", n)
				}
				return events.Page{Cursor: after}, nil
			})
			ctx, cancel := context.WithCancel(context.Background())
			outcome := startSubscriptionRun(sub, ctx)
			synctest.Wait()
			time.Sleep(13 * time.Second)
			synctest.Wait()
			mu.Lock()
			readsBeforeRetry := reads
			mu.Unlock()
			if readsBeforeRetry != 4 {
				t.Fatalf("Read was called %d times before the retry was due, want 4", readsBeforeRetry)
			}
			var beatAt time.Time
			for _, call := range rec.snapshot() {
				if call.kind == "beat" {
					beatAt = call.at
				}
			}
			if beatAt.IsZero() {
				t.Fatalf("no heartbeat was written during the retry wait: %v", rec.kinds())
			}
			time.Sleep(3 * time.Second)
			synctest.Wait()
			mu.Lock()
			readsAfterRetry := reads
			times := append([]time.Time(nil), readTimes...)
			mu.Unlock()
			if readsAfterRetry != 5 {
				t.Fatalf("Read was called %d times after the retry was due, want 5", readsAfterRetry)
			}
			if got := times[4].Sub(times[0]); got != 15*time.Second {
				t.Errorf("the retry read started %v after the first, want 15s", got)
			}
			if got := times[4].Sub(beatAt); got != 3*time.Second {
				t.Errorf("the retry read started %v after the heartbeat, want 3s", got)
			}
			cancel()
			result := waitSubscription(t, outcome)
			if result.refused != nil || result.cause != nil {
				t.Fatalf("run returned (%v, %v)", result.refused, result.cause)
			}
		})
	})
}

// TestSubscriptionHeartbeatAnswerReadsFollow checks that a heartbeat written while handling a guard answer or a read answer is followed by a read.
func TestSubscriptionHeartbeatAnswerReadsFollow(t *testing.T) {
	type handlerCase struct {
		name   string
		answer func(t *testing.T, sub *subscription, runner *subscriptionRunner) bool
	}
	cases := []handlerCase{
		{
			name: "guard answer",
			answer: func(t *testing.T, sub *subscription, runner *subscriptionRunner) bool {
				t.Helper()
				guardReturned := make(chan struct{})
				close(guardReturned)
				runner.guardReturned = guardReturned
				runner.guardInFlight = true
				return runner.handleGuardAnswer(result[verdict]{})
			},
		},
		{
			name: "read answer",
			answer: func(t *testing.T, sub *subscription, runner *subscriptionRunner) bool {
				t.Helper()
				runner.readInFlight = true
				return runner.handleReadAnswer(result[sourcePage]{
					value: sourcePage{Page: events.Page{Cursor: "0"}},
				})
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				req := subscriptionRequest(t, nil)
				req.heartbeat = 10 * time.Second
				fake, rec, sub, _ := newSubscriptionFixture(t, nil, req)
				ctx, cancel := context.WithCancel(context.Background())
				opened := <-sub.calls.open(ctx, sub.caller, sub.request.arguments)
				if opened.err != nil {
					cancel()
					t.Fatalf("opening the source: %v", opened.err)
				}
				runner := &subscriptionRunner{s: sub, ctx: ctx, retryDelay: readRetryInitialDelay}
				runner.subCtx, runner.cancel = context.WithCancel(ctx)
				runner.openingCtx, runner.cancelOpening = context.WithTimeout(ctx, subscriptionOpeningLimit)
				defer func() {
					runner.cancel()
					runner.cancelOpening()
					cancel()
					sub.calls.close()
				}()
				runner.position = "0"
				runner.nextGuardAt = time.Now().Add(time.Hour)
				runner.lastMessageAt = time.Now().Add(-req.heartbeat)
				var once sync.Once
				readStarted := make(chan struct{})
				fake.setReadFunc(func(_ context.Context, after string,
					_ time.Time,
				) (events.Page, error) {
					once.Do(func() { close(readStarted) })
					return events.Page{Cursor: after}, nil
				})
				if tc.answer(t, sub, runner) {
					t.Fatal("the handler ended the subscription")
				}
				beats := 0
				for _, call := range rec.snapshot() {
					if call.kind == "beat" {
						beats++
					}
				}
				if beats != 1 {
					t.Fatalf("the handler wrote %d heartbeats, want 1", beats)
				}
				loopDone := make(chan struct{})
				go func() {
					runner.loop()
					close(loopDone)
				}()
				select {
				case <-readStarted:
				case <-time.After(time.Second):
					t.Fatal("no read followed the heartbeat written by the handler")
				}
				cancel()
				<-loopDone
			})
		})
	}
}

// TestSubscriptionHeartbeatPosition checks that a heartbeat carries the last page cursor after its events are out.
func TestSubscriptionHeartbeatPosition(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const heartbeat = 10 * time.Second
		now := time.Now()
		req := subscriptionRequest(t, pointer("0"))
		req.heartbeat = heartbeat
		fake, rec, sub, _ := newSubscriptionFixture(t, nil, req)
		reads := 0
		fake.setReadFunc(func(_ context.Context, after string,
			_ time.Time,
		) (events.Page, error) {
			reads++
			if reads == 1 {
				return events.Page{
					Events: []events.Event{{
						ID: "e1", Cursor: "1", Time: now,
						Payload: map[string]any{"n": 1},
					}},
					Cursor: "2",
				}, nil
			}
			return events.Page{Cursor: after}, nil
		})
		ctx, cancel := context.WithCancel(context.Background())
		outcome := startSubscriptionRun(sub, ctx)
		synctest.Wait()
		time.Sleep(heartbeat)
		synctest.Wait()
		calls := requireFrames(t, rec, "active", "event", "beat")
		if calls[2].cursor != "2" {
			t.Errorf("the heartbeat cursor is %q, want the page cursor 2", calls[2].cursor)
		}
		cancel()
		result := waitSubscription(t, outcome)
		if result.refused != nil || result.cause != nil {
			t.Fatalf("run returned (%v, %v)", result.refused, result.cause)
		}
		if reads != 2 {
			t.Errorf("Read was called %d times, want 2", reads)
		}
	})
}

// subscriptionGoroutines counts the goroutines running the subscription's own code: the
// subscription runner, the stream's drain watcher and the supervised source and guard calls.
// A process-wide count also holds the test runner's goroutines and recently exited goroutines
// that the runtime has not yet reclaimed.
func subscriptionGoroutines() int {
	buf := make([]byte, 64<<10)
	for {
		n := runtime.Stack(buf, true)
		if n < len(buf) {
			buf = buf[:n]
			break
		}
		buf = make([]byte, len(buf)*2)
	}
	prefix := "github.com/vislake/speed/pkg/mcp."
	count := 0
	for _, block := range strings.Split(string(buf), "\n\n") {
		if strings.Contains(block, prefix+"(*subscriptionRunner)") ||
			strings.Contains(block, prefix+"(*subscription).") ||
			strings.Contains(block, prefix+"(*streamFrames)") ||
			strings.Contains(block, prefix+"(*sourceCalls)") ||
			strings.Contains(block, prefix+"supervise") ||
			strings.Contains(block, prefix+"startSubscriptionRun") {
			count++
		}
	}
	return count
}

// TestSubscriptionRestGoroutines checks that a subscription at rest holds two goroutines and that both are gone after it ends.
func TestSubscriptionRestGoroutines(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fake := newFakeSource()
		logger, _ := subscriptionTestLogger()
		draining := make(chan struct{})
		stream := newStreamFrames(newStreamFrameRecorder(), streamFramesRequestID(t, "sub-1"),
			30*time.Second, draining)
		sub := &subscription{
			request: subscriptionRequest(t, nil),
			calls:   newSourceCalls(fake, logger),
			caller:  events.Caller{Account: "alice", Tenant: "acme"},
			guard: func(context.Context) (verdict, error) {
				return verdict{}, nil
			},
			guardEvery:    5 * time.Minute,
			frames:        stream,
			draining:      draining,
			maxEventBytes: defaultMaxEventBytes,
			logger:        logger,
		}
		ctx, cancel := context.WithCancel(context.Background())
		outcome := startSubscriptionRun(sub, ctx)
		synctest.Wait()
		if got := subscriptionGoroutines(); got != 2 {
			t.Fatalf("at rest there are %d subscription goroutines, want 2", got)
		}
		cancel()
		result := waitSubscription(t, outcome)
		if result.refused != nil || result.cause != nil {
			t.Fatalf("run returned (%v, %v)", result.refused, result.cause)
		}
		stream.close()
		synctest.Wait()
		if got := subscriptionGoroutines(); got != 0 {
			t.Errorf("after the subscription ended there are %d subscription goroutines, want 0", got)
		}
	})
}

// TestSubscriptionWaitsForRunningCalls checks that run returns on drain while release waits for the hanging read and guard and closes the stream.
func TestSubscriptionWaitsForRunningCalls(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		req := subscriptionRequest(t, nil)
		req.heartbeat = time.Hour
		fake, rec, sub, logs := newSubscriptionFixture(t, nil, req)
		sub.guardEvery = 5 * time.Second
		guardRelease := make(chan struct{})
		guardStarted := make(chan struct{})
		readRelease := make(chan struct{})
		readStarted := make(chan struct{})
		var mu sync.Mutex
		guardCalls := 0
		sub.guard = func(context.Context) (verdict, error) {
			mu.Lock()
			guardCalls++
			call := guardCalls
			mu.Unlock()
			if call == 1 {
				return verdict{}, nil
			}
			close(guardStarted)
			<-guardRelease
			return verdict{}, errors.New("guard done")
		}
		reads := 0
		fake.setReadFunc(func(_ context.Context, after string,
			_ time.Time,
		) (events.Page, error) {
			mu.Lock()
			reads++
			call := reads
			mu.Unlock()
			if call == 1 {
				return events.Page{Cursor: after}, nil
			}
			if call == 2 {
				close(readStarted)
				<-readRelease
			}
			return events.Page{Cursor: after}, nil
		})
		draining := make(chan struct{})
		sub.draining = draining
		outcome := startSubscriptionRunOnly(sub, context.Background())
		synctest.Wait()
		fake.add(events.Event{
			ID: "trigger", Time: time.Now(), Payload: map[string]any{"n": 1},
		})
		<-readStarted
		<-guardStarted
		synctest.Wait()
		close(draining)
		result := waitSubscription(t, outcome)
		if result.refused != nil || result.cause != nil {
			t.Fatalf("run returned (%v, %v)", result.refused, result.cause)
		}
		requireFrames(t, rec, "active", "end")
		ended := findSubscriptionLog(t, logs, "mcp: an event subscription has ended", "INFO")
		if ended["reason"] != "drained" {
			t.Errorf("the ended reason is %v, want drained", ended["reason"])
		}
		releaseDone := make(chan struct{})
		go func() {
			sub.release()
			close(releaseDone)
		}()
		synctest.Wait()
		select {
		case <-releaseDone:
			t.Fatal("release returned while the guard run and source call were still running")
		default:
		}
		if fake.closeCount() != 0 {
			t.Fatalf("Close was called %d times, want 0 while the guard still runs", fake.closeCount())
		}
		close(guardRelease)
		synctest.Wait()
		select {
		case <-releaseDone:
			t.Fatal("release returned while the source call was still running")
		default:
		}
		if fake.closeCount() != 0 {
			t.Fatalf("Close was called %d times, want 0 while the source call still runs", fake.closeCount())
		}
		close(readRelease)
		<-releaseDone
		if fake.closeCount() != 1 {
			t.Errorf("Close was called %d times, want 1", fake.closeCount())
		}
	})
}

// TestSubscriptionOpeningCallsThatIgnoreContext checks the opening limit at sixty seconds and the guard limit at thirty seconds, release waiting for each call and a late stream being closed.
func TestSubscriptionOpeningCallsThatIgnoreContext(t *testing.T) {
	t.Run("Open ignores its context", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			fake, rec, sub, _ := newSubscriptionFixture(t, nil, subscriptionRequest(t, nil))
			started := make(chan struct{})
			proceed := make(chan struct{})
			var proceedOnce sync.Once
			unblock := func() { proceedOnce.Do(func() { close(proceed) }) }
			defer unblock()
			fake.openFunc = func(context.Context, events.Caller, json.RawMessage) (events.Stream, error) {
				close(started)
				<-proceed
				return fake, nil
			}
			start := time.Now()
			outcome := startSubscriptionRunOnly(sub, context.Background())
			<-started
			result := waitSubscription(t, outcome)
			if elapsed := time.Since(start); elapsed != subscriptionOpeningLimit {
				t.Errorf("the opening ended after %v, want %v", elapsed, subscriptionOpeningLimit)
			}
			if result.refused == nil {
				t.Fatal("run returned no refusal")
			}
			if result.refused.Code != jsonrpc.CodeInternalError {
				t.Errorf("the refusal code is %d, want %d",
					result.refused.Code, jsonrpc.CodeInternalError)
			}
			if result.cause == nil {
				t.Error("run returned no cause for the log")
			}
			if len(rec.snapshot()) != 0 {
				t.Errorf("frames written: %v, want none", rec.kinds())
			}
			if fake.openCount() != 1 {
				t.Errorf("Open was called %d times, want 1", fake.openCount())
			}
			releaseDone := make(chan struct{})
			go func() {
				sub.release()
				close(releaseDone)
			}()
			synctest.Wait()
			select {
			case <-releaseDone:
				t.Fatal("release returned while Open still blocked")
			default:
			}
			if fake.closeCount() != 0 {
				t.Errorf("Close was called %d times, want 0 while Open blocks", fake.closeCount())
			}
			unblock()
			<-releaseDone
			if fake.closeCount() != 1 {
				t.Errorf("Close was called %d times, want 1 for the late stream", fake.closeCount())
			}
		})
	})

	t.Run("guard run ignores its context", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			fake, rec, sub, _ := newSubscriptionFixture(t, nil, subscriptionRequest(t, nil))
			started := make(chan struct{})
			proceed := make(chan struct{})
			var proceedOnce sync.Once
			unblock := func() { proceedOnce.Do(func() { close(proceed) }) }
			defer unblock()
			sub.guard = func(context.Context) (verdict, error) {
				close(started)
				<-proceed
				return verdict{}, nil
			}
			start := time.Now()
			outcome := startSubscriptionRunOnly(sub, context.Background())
			<-started
			result := waitSubscription(t, outcome)
			if elapsed := time.Since(start); elapsed != eventSourceCallLimit {
				t.Errorf("the opening ended after %v, want %v", elapsed, eventSourceCallLimit)
			}
			if result.refused == nil {
				t.Fatal("run returned no refusal")
			}
			if result.refused.Code != jsonrpc.CodeInternalError {
				t.Errorf("the refusal code is %d, want %d",
					result.refused.Code, jsonrpc.CodeInternalError)
			}
			if result.cause == nil {
				t.Error("run returned no cause for the log")
			}
			if len(rec.snapshot()) != 0 {
				t.Errorf("frames written: %v, want none", rec.kinds())
			}
			if fake.openCount() != 0 {
				t.Errorf("Open was called %d times, want 0", fake.openCount())
			}
			releaseDone := make(chan struct{})
			go func() {
				sub.release()
				close(releaseDone)
			}()
			synctest.Wait()
			select {
			case <-releaseDone:
				t.Fatal("release returned while the guard run still blocked")
			default:
			}
			unblock()
			<-releaseDone
			if fake.closeCount() != 0 {
				t.Errorf("Close was called %d times, want 0", fake.closeCount())
			}
		})
	})
}

// TestSubscriptionClientLeavesDuringOpening checks that a client that leaves during the guard, Open or the first Read gets no frame, an ended record with disconnected and no warning.
func TestSubscriptionClientLeavesDuringOpening(t *testing.T) {
	cases := []struct {
		name      string
		cursor    *string
		prepare   func(*fakeSource, *subscription, chan struct{}, <-chan struct{})
		wantOpen  int
		wantClose int
	}{
		{
			name: "during the guard run",
			prepare: func(_ *fakeSource, sub *subscription, started chan struct{},
				proceed <-chan struct{},
			) {
				sub.guard = func(context.Context) (verdict, error) {
					close(started)
					<-proceed
					return verdict{}, nil
				}
			},
		},
		{
			name: "during Open",
			prepare: func(fake *fakeSource, _ *subscription, started chan struct{},
				proceed <-chan struct{},
			) {
				fake.openFunc = func(context.Context, events.Caller,
					json.RawMessage,
				) (events.Stream, error) {
					close(started)
					<-proceed
					return fake, nil
				}
			},
			wantOpen:  1,
			wantClose: 1,
		},
		{
			name:   "during the first Read",
			cursor: pointer("0"),
			prepare: func(fake *fakeSource, _ *subscription, started chan struct{},
				proceed <-chan struct{},
			) {
				fake.setReadFunc(func(context.Context, string, time.Time) (events.Page, error) {
					close(started)
					<-proceed
					return events.Page{Cursor: "0"}, nil
				})
			},
			wantOpen:  1,
			wantClose: 1,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				req := subscriptionRequest(t, tc.cursor)
				req.heartbeat = time.Hour
				fake, rec, sub, logs := newSubscriptionFixture(t, nil, req)
				started := make(chan struct{})
				proceed := make(chan struct{})
				var proceedOnce sync.Once
				unblock := func() { proceedOnce.Do(func() { close(proceed) }) }
				defer unblock()
				tc.prepare(fake, sub, started, proceed)
				ctx, cancel := context.WithCancel(context.Background())
				outcome := startSubscriptionRunOnly(sub, ctx)
				<-started
				cancel()
				result := waitSubscription(t, outcome)
				if result.refused != nil || result.cause != nil {
					t.Fatalf("run returned (%v, %v), want (nil, nil)", result.refused, result.cause)
				}
				if len(rec.snapshot()) != 0 {
					t.Errorf("frames written: %v, want none", rec.kinds())
				}
				ended := findSubscriptionLog(t, logs, "mcp: an event subscription has ended", "INFO")
				if ended["reason"] != "disconnected" {
					t.Errorf("the ended reason is %v, want disconnected", ended["reason"])
				}
				if got := logAttrInt(t, ended, "sent"); got != 0 {
					t.Errorf("the ended record says sent=%d, want 0", got)
				}
				requireNoWarnOrRefusal := func() {
					t.Helper()
					for _, record := range subscriptionLogRecords(t, logs) {
						if record["level"] == "WARN" {
							t.Errorf("a warning was logged: %v", record)
						}
						switch record["msg"] {
						case "mcp: an event subscription has opened",
							"mcp: an event subscription is refused":
							t.Errorf("an opening record was logged: %v", record)
						}
					}
				}
				requireNoWarnOrRefusal()
				releaseDone := make(chan struct{})
				go func() {
					sub.release()
					close(releaseDone)
				}()
				synctest.Wait()
				select {
				case <-releaseDone:
					t.Fatal("release returned before the opening call returned")
				default:
				}
				unblock()
				<-releaseDone
				requireNoWarnOrRefusal()
				if fake.openCount() != tc.wantOpen {
					t.Errorf("Open was called %d times, want %d", fake.openCount(), tc.wantOpen)
				}
				if fake.closeCount() != tc.wantClose {
					t.Errorf("Close was called %d times, want %d", fake.closeCount(), tc.wantClose)
				}
			})
		})
	}
}

// TestSubscriptionRefusalReachesClientWhileACallBlocks checks over a real connection that the client gets the whole refusal before release waits for an opening call that ignores its context.
func TestSubscriptionRefusalReachesClientWhileACallBlocks(t *testing.T) {
	cases := []struct {
		name      string
		cursor    *string
		prepare   func(*fakeSource, *subscription, chan struct{}, <-chan struct{})
		wantClose int
	}{
		{
			name: "guard run blocks",
			prepare: func(_ *fakeSource, sub *subscription, started chan struct{},
				proceed <-chan struct{},
			) {
				sub.guard = func(context.Context) (verdict, error) {
					close(started)
					<-proceed
					return verdict{}, nil
				}
			},
		},
		{
			name: "Open blocks",
			prepare: func(fake *fakeSource, _ *subscription, started chan struct{},
				proceed <-chan struct{},
			) {
				fake.openFunc = func(context.Context, events.Caller,
					json.RawMessage,
				) (events.Stream, error) {
					close(started)
					<-proceed
					return fake, nil
				}
			},
			wantClose: 1,
		},
		{
			name:   "first Read blocks",
			cursor: pointer("0"),
			prepare: func(fake *fakeSource, _ *subscription, started chan struct{},
				proceed <-chan struct{},
			) {
				fake.setReadFunc(func(context.Context, string, time.Time) (events.Page, error) {
					close(started)
					<-proceed
					return events.Page{Cursor: "0"}, nil
				})
			},
			wantClose: 1,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := subscriptionRequest(t, tc.cursor)
			req.heartbeat = time.Hour
			fake, _, sub, _ := newSubscriptionFixture(t, nil, req)
			started := make(chan struct{})
			proceed := make(chan struct{})
			var proceedOnce sync.Once
			unblock := func() { proceedOnce.Do(func() { close(proceed) }) }
			tc.prepare(fake, sub, started, proceed)
			draining := make(chan struct{})
			var drainOnce sync.Once
			drain := func() { drainOnce.Do(func() { close(draining) }) }
			sub.draining = draining

			handlerDone := make(chan struct{})
			problem := make(chan error, 1)
			server := httptest.NewServer(nethttp.HandlerFunc(func(w nethttp.ResponseWriter, r *nethttp.Request) {
				refused, _ := sub.run(r.Context())
				if refused == nil {
					problem <- errors.New("run returned no refusal")
					w.WriteHeader(nethttp.StatusInternalServerError)
					sub.release()
					close(handlerDone)
					return
				}
				refusalFor(refused).write(w, sub.request.id)
				sub.release()
				close(handlerDone)
			}))
			defer func() {
				unblock()
				drain()
				server.Close()
			}()

			type clientAnswer struct {
				status      int
				body        []byte
				contentType string
				contentLen  int64
				err         error
			}
			answer := make(chan clientAnswer, 1)
			go func() {
				ctx, cancel := context.WithTimeout(t.Context(), coretest.Scale(10*time.Second))
				defer cancel()
				body := `{"jsonrpc":"2.0","id":"sub-1","method":"events/stream","params":{}}`
				request, err := nethttp.NewRequestWithContext(ctx, nethttp.MethodPost, server.URL,
					strings.NewReader(body))
				if err != nil {
					answer <- clientAnswer{err: err}
					return
				}
				response, err := server.Client().Do(request)
				if err != nil {
					answer <- clientAnswer{err: err}
					return
				}
				responseBody, readErr := io.ReadAll(response.Body)
				_ = response.Body.Close()
				answer <- clientAnswer{
					status:      response.StatusCode,
					body:        responseBody,
					contentType: response.Header.Get("Content-Type"),
					contentLen:  response.ContentLength,
					err:         readErr,
				}
			}()
			select {
			case <-started:
			case <-time.After(coretest.Scale(10 * time.Second)):
				t.Fatal("the opening call did not start")
			}
			drain()
			var got clientAnswer
			select {
			case got = <-answer:
			case <-time.After(coretest.Scale(10 * time.Second)):
				t.Fatal("the client did not receive the refusal while the call blocked")
			}
			if got.err != nil {
				t.Fatalf("reading the refusal: %v", got.err)
			}
			if got.status != nethttp.StatusOK {
				t.Errorf("the refusal answered status %d, want 200: %s", got.status, got.body)
			}
			if got.contentType != jsonMediaType {
				t.Errorf("the refusal answered Content-Type %q, want %q",
					got.contentType, jsonMediaType)
			}
			if got.contentLen != int64(len(got.body)) {
				t.Errorf("the refusal carried Content-Length %d, want %d",
					got.contentLen, len(got.body))
			}
			var decoded struct {
				Error *struct {
					Code int64 `json:"code"`
				} `json:"error"`
			}
			if err := json.Unmarshal(got.body, &decoded); err != nil {
				t.Fatalf("decoding the refusal %s: %v", got.body, err)
			}
			if decoded.Error == nil || decoded.Error.Code != jsonrpc.CodeInternalError {
				t.Errorf("the refusal is %s, want code %d", got.body, jsonrpc.CodeInternalError)
			}
			select {
			case <-handlerDone:
				t.Fatal("the handler released the subscription while the opening call blocked")
			default:
			}
			if fake.closeCount() != 0 {
				t.Errorf("Close was called %d times while the opening call blocked", fake.closeCount())
			}
			unblock()
			select {
			case <-handlerDone:
			case <-time.After(coretest.Scale(10 * time.Second)):
				t.Fatal("the handler did not finish after the opening call returned")
			}
			select {
			case err := <-problem:
				t.Fatal(err)
			default:
			}
			if fake.closeCount() != tc.wantClose {
				t.Errorf("Close was called %d times, want %d", fake.closeCount(), tc.wantClose)
			}
		})
	}
}

type smallBufferListener struct{ net.Listener }

func (l smallBufferListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	if tcp, ok := conn.(*net.TCPConn); ok {
		_ = tcp.SetWriteBuffer(4096)
	}
	return conn, nil
}

func smallBufferClient() (*nethttp.Client, func()) {
	transport := &nethttp.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			var dialer net.Dialer
			conn, err := dialer.DialContext(ctx, network, addr)
			if err != nil {
				return nil, err
			}
			if tcp, ok := conn.(*net.TCPConn); ok {
				_ = tcp.SetReadBuffer(4096)
			}
			return conn, nil
		},
	}
	return &nethttp.Client{Transport: transport}, transport.CloseIdleConnections
}

// TestSubscriptionWriteFailureReasonOverARealConnection checks that a client
// that stays connected without reading ends write_failed while one that closed
// ends disconnected.
func TestSubscriptionWriteFailureReasonOverARealConnection(t *testing.T) {
	t.Run("a client that stays connected without reading ends write_failed", func(t *testing.T) {
		id := streamFramesRequestID(t, "write-1")
		logger, logs := subscriptionTestLogger()
		huge := map[string]any{"text": strings.Repeat("x", 4<<20)}
		fake := newFakeSource(events.Event{ID: "big", Time: time.Now(), Payload: huge})
		handlerDone := make(chan struct{})
		server := httptest.NewUnstartedServer(nethttp.HandlerFunc(func(w nethttp.ResponseWriter, r *nethttp.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			_ = r.Body.Close()
			frames := newStreamFrames(w, id, 30*time.Second, nil)
			frames.messageTimeout = 100 * time.Millisecond
			defer frames.close()
			sub := &subscription{
				request: streamRequest{
					id: id, name: subscriptionTestEventName,
					arguments: json.RawMessage(`{}`), cursor: pointer("0"),
					heartbeat: time.Hour,
				},
				calls:         newSourceCalls(fake, logger),
				guard:         func(context.Context) (verdict, error) { return verdict{}, nil },
				guardEvery:    5 * time.Minute,
				frames:        frames,
				maxEventBytes: 8 << 20,
				logger:        logger,
			}
			defer func() {
				sub.release()
				close(handlerDone)
			}()
			_, _ = sub.run(r.Context())
		}))
		server.Listener = smallBufferListener{server.Listener}
		server.Start()
		t.Cleanup(server.Close)
		client, closeClient := smallBufferClient()
		t.Cleanup(closeClient)
		req, err := nethttp.NewRequestWithContext(t.Context(), nethttp.MethodPost,
			server.URL, strings.NewReader(`{}`))
		if err != nil {
			t.Fatalf("building the request: %v", err)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("opening the stream: %v", err)
		}
		defer func() { _ = resp.Body.Close() }()
		select {
		case <-handlerDone:
		case <-time.After(coretest.Scale(15 * time.Second)):
			t.Fatal("the handler did not drop the client that does not read")
		}
		ended := findSubscriptionLog(t, logs, "mcp: an event subscription has ended", "INFO")
		if ended["reason"] != "write_failed" {
			t.Errorf("the ended reason is %v, want write_failed", ended["reason"])
		}
		if fake.closeCount() != 1 {
			t.Errorf("Close was called %d times, want 1", fake.closeCount())
		}
	})

	t.Run("a client that closed ends disconnected", func(t *testing.T) {
		id := streamFramesRequestID(t, "write-2")
		logger, logs := subscriptionTestLogger()
		fake := newFakeSource()
		handlerDone := make(chan struct{})
		server := httptest.NewServer(nethttp.HandlerFunc(func(w nethttp.ResponseWriter, r *nethttp.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			_ = r.Body.Close()
			frames := newStreamFrames(w, id, 30*time.Second, nil)
			defer frames.close()
			sub := &subscription{
				request: streamRequest{
					id: id, name: subscriptionTestEventName,
					arguments: json.RawMessage(`{}`), heartbeat: time.Hour,
				},
				calls:         newSourceCalls(fake, logger),
				guard:         func(context.Context) (verdict, error) { return verdict{}, nil },
				guardEvery:    5 * time.Minute,
				frames:        frames,
				maxEventBytes: 8 << 20,
				logger:        logger,
			}
			defer func() {
				sub.release()
				close(handlerDone)
			}()
			_, _ = sub.run(r.Context())
		}))
		t.Cleanup(server.Close)
		req, err := nethttp.NewRequestWithContext(t.Context(), nethttp.MethodPost,
			server.URL, strings.NewReader(`{}`))
		if err != nil {
			t.Fatalf("building the request: %v", err)
		}
		resp, err := server.Client().Do(req)
		if err != nil {
			t.Fatalf("opening the stream: %v", err)
		}
		if err := resp.Body.Close(); err != nil {
			t.Fatalf("closing the stream: %v", err)
		}
		select {
		case <-handlerDone:
		case <-time.After(coretest.Scale(15 * time.Second)):
			t.Fatal("the handler did not finish after the client closed")
		}
		ended := findSubscriptionLog(t, logs, "mcp: an event subscription has ended", "INFO")
		if ended["reason"] != "disconnected" {
			t.Errorf("the ended reason is %v, want disconnected", ended["reason"])
		}
		if fake.closeCount() != 1 {
			t.Errorf("Close was called %d times, want 1", fake.closeCount())
		}
	})
}

func requireEndReasonData(t *testing.T, err *jsonrpc.Error, want string) {
	t.Helper()
	if err == nil {
		t.Fatal("the error is nil")
	}
	if len(err.Data) == 0 {
		t.Fatalf("the error %v carries no data, want data.reason %q", err, want)
	}
	var data map[string]any
	if merr := json.Unmarshal(err.Data, &data); merr != nil {
		t.Fatalf("the error data %s is not a JSON object: %v", err.Data, merr)
	}
	if len(data) != 1 || data["reason"] != want {
		t.Errorf("the error data is %v, want only data.reason %q", data, want)
	}
	encoded, merr := json.Marshal(err)
	if merr != nil {
		t.Fatalf("marshalling the error: %v", merr)
	}
	var wire struct {
		Data map[string]any `json:"data"`
	}
	if merr := json.Unmarshal(encoded, &wire); merr != nil {
		t.Fatalf("decoding the encoded error %s: %v", encoded, merr)
	}
	if len(wire.Data) != 1 || wire.Data["reason"] != want {
		t.Errorf("the encoded error %s carries data %v, want data.reason %q",
			encoded, wire.Data, want)
	}
}

func requireNoErrorData(t *testing.T, err *jsonrpc.Error) {
	t.Helper()
	if err == nil {
		t.Fatal("the error is nil")
	}
	if len(err.Data) != 0 {
		t.Errorf("the error %v carries data %s, want none", err, err.Data)
	}
	encoded, merr := json.Marshal(err)
	if merr != nil {
		t.Fatalf("marshalling the error: %v", merr)
	}
	if strings.Contains(string(encoded), `"data"`) {
		t.Errorf("the encoded error %s has a data member, want none", encoded)
	}
}

// TestSubscriptionSourceEndReason checks that a source's Ended reason reaches
// the terminated notification after opening and that an unusable or absent
// reason sends no data.
func TestSubscriptionSourceEndReason(t *testing.T) {
	cases := []struct {
		name       string
		err        error
		wantReason string
		wantCause  string
	}{
		{
			name:       "direct reason",
			err:        events.Ended("taken-over"),
			wantReason: "taken-over",
		},
		{
			name:       "wrapped reason",
			err:        fmt.Errorf("SECRET source error: %w", events.Ended("taken-over")),
			wantReason: "taken-over",
		},
		{
			name: "empty reason",
			err:  events.Ended(""),
		},
		{
			name: "plain ErrEnded",
			err:  fmt.Errorf("SECRET source error: %w", events.ErrEnded),
		},
		{
			name:      "invalid reason",
			err:       events.Ended("SECRET" + strings.Repeat("a", 251)),
			wantCause: "too_long",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				now := time.Now()
				fake, rec, sub, logs := newSubscriptionFixture(t, nil,
					subscriptionRequest(t, pointer("0")))
				calls := 0
				fake.setReadFunc(func(_ context.Context, _ string,
					_ time.Time,
				) (events.Page, error) {
					calls++
					if calls == 1 {
						return events.Page{
							Events: []events.Event{{
								ID: "e1", Cursor: "1", Time: now,
								Payload: map[string]any{"n": 1},
							}},
							Cursor: "1", More: true,
						}, nil
					}
					return events.Page{}, tc.err
				})
				outcome := startSubscriptionRun(sub, context.Background())
				result := waitSubscription(t, outcome)
				if result.refused != nil || result.cause != nil {
					t.Fatalf("run returned (%v, %v)", result.refused, result.cause)
				}
				frames := requireFrames(t, rec, "active", "event", "terminated", "end")
				terminated := frames[2].reason
				if terminated == nil || terminated.Code != eventsclient.CodeNotFound {
					t.Fatalf("the terminated reason is %v, want code %d",
						terminated, eventsclient.CodeNotFound)
				}
				if terminated.Message != "the event source has ended" {
					t.Errorf("the terminated message is %q, want the unchanged text",
						terminated.Message)
				}
				if tc.wantReason != "" {
					requireEndReasonData(t, terminated, tc.wantReason)
				} else {
					requireNoErrorData(t, terminated)
				}
				ended := findSubscriptionLog(t, logs, "mcp: an event subscription has ended", "INFO")
				if ended["reason"] != "source_ended" {
					t.Errorf("the ended reason is %v, want source_ended", ended["reason"])
				}
				if tc.wantCause != "" {
					if got := countSubscriptionLogs(t, logs, endReasonWarnMessage, "WARN"); got != 1 {
						t.Fatalf("the subscription wrote %d warnings, want 1:\n%s",
							got, logs.String())
					}
					warn := findSubscriptionLog(t, logs, endReasonWarnMessage, "WARN")
					if warn["from"] != "source" || warn["cause"] != tc.wantCause {
						t.Errorf("the warning is %v, want from source and cause %s",
							warn, tc.wantCause)
					}
				} else if got := countSubscriptionLogs(t, logs, endReasonWarnMessage, "WARN"); got != 0 {
					t.Errorf("the subscription wrote %d warnings, want 0:\n%s", got, logs.String())
				}
				if strings.Contains(logs.String(), "taken-over") ||
					strings.Contains(logs.String(), "SECRET") {
					t.Errorf("the logs carry the reason:\n%s", logs.String())
				}
				if fake.closeCount() != 1 {
					t.Errorf("Close was called %d times, want 1", fake.closeCount())
				}
			})
		})
	}
}

// TestSubscriptionOpeningSourceEndReason checks that the opening -32023 refusal
// for Open, Latest and the first Read carries a source's Ended reason, and that
// an absent, empty or unusable reason sends no data.
func TestSubscriptionOpeningSourceEndReason(t *testing.T) {
	endings := []struct {
		name       string
		err        error
		wantReason string
		wantCause  string
	}{
		{
			name:       "reason",
			err:        events.Ended("gone"),
			wantReason: "gone",
		},
		{
			name:       "wrapped reason",
			err:        fmt.Errorf("SECRET source error: %w", events.Ended("gone")),
			wantReason: "gone",
		},
		{
			name: "empty reason",
			err:  events.Ended(""),
		},
		{
			name: "plain ErrEnded",
			err:  fmt.Errorf("SECRET source error: %w", events.ErrEnded),
		},
		{
			name:      "invalid reason",
			err:       events.Ended("SECRET" + strings.Repeat("a", 251)),
			wantCause: "too_long",
		},
	}
	openings := []struct {
		name    string
		cursor  *string
		prepare func(*fakeSource, error)
	}{
		{
			name:    "Open",
			prepare: func(f *fakeSource, err error) { f.openErr = err },
		},
		{
			name:    "Latest",
			prepare: func(f *fakeSource, err error) { f.latestErr = err },
		},
		{
			name:    "first Read",
			cursor:  pointer("0"),
			prepare: func(f *fakeSource, err error) { f.readErr = err },
		},
	}
	for _, opening := range openings {
		for _, ending := range endings {
			t.Run(opening.name+" returning "+ending.name, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					fake, rec, sub, logs := newSubscriptionFixture(t, nil,
						subscriptionRequest(t, opening.cursor))
					opening.prepare(fake, ending.err)
					outcome := startSubscriptionRun(sub, context.Background())
					result := waitSubscription(t, outcome)
					if result.refused == nil {
						t.Fatal("run returned no refusal")
					}
					if result.refused.Code != eventsclient.CodeNotFound {
						t.Errorf("the refusal code is %d, want %d",
							result.refused.Code, eventsclient.CodeNotFound)
					}
					if result.refused.Message != "the event source has ended" {
						t.Errorf("the refusal message is %q, want the unchanged text",
							result.refused.Message)
					}
					if ending.wantReason != "" {
						requireEndReasonData(t, result.refused, ending.wantReason)
					} else {
						requireNoErrorData(t, result.refused)
					}
					if ending.wantCause != "" {
						if got := countSubscriptionLogs(t, logs, endReasonWarnMessage, "WARN"); got != 1 {
							t.Fatalf("the opening wrote %d warnings, want 1:\n%s",
								got, logs.String())
						}
						warn := findSubscriptionLog(t, logs, endReasonWarnMessage, "WARN")
						if warn["from"] != "source" || warn["cause"] != ending.wantCause {
							t.Errorf("the warning is %v, want from source and cause %s",
								warn, ending.wantCause)
						}
					} else if got := countSubscriptionLogs(t, logs, endReasonWarnMessage, "WARN"); got != 0 {
						t.Errorf("the opening wrote %d warnings, want 0:\n%s", got, logs.String())
					}
					if strings.Contains(logs.String(), "gone") ||
						strings.Contains(logs.String(), "SECRET") {
						t.Errorf("the logs carry the reason:\n%s", logs.String())
					}
					if len(rec.snapshot()) != 0 {
						t.Errorf("frames written: %v, want none", rec.kinds())
					}
				})
			})
		}
	}
}
