package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"runtime"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/vislake/speed/pkg/mcp/events"
)

func sourceCallsTestLogger() (*slog.Logger, *bytes.Buffer) {
	var logs bytes.Buffer
	return slog.New(slog.NewJSONHandler(&logs, nil)), &logs
}

func sourceCallsLogRecords(t *testing.T, logs *bytes.Buffer) []map[string]any {
	t.Helper()
	var records []map[string]any
	for line := range strings.SplitSeq(strings.TrimSpace(logs.String()), "\n") {
		if line == "" {
			continue
		}
		var record map[string]any
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatalf("decoding a log record %q: %v", line, err)
		}
		records = append(records, record)
	}
	return records
}

func sourceCallsRequirePanicLog(t *testing.T, logs *bytes.Buffer) {
	t.Helper()
	for _, record := range sourceCallsLogRecords(t, logs) {
		if record["level"] != "ERROR" {
			continue
		}
		stack, _ := record["stack"].(string)
		if stack == "" {
			t.Fatalf("the panic log record carries no stack: %v", record)
		}
		return
	}
	t.Fatalf("no error log record was written; logs:\n%s", logs.String())
}

func openSourceCalls(t *testing.T, fake *fakeSource) (*sourceCalls, context.Context) {
	t.Helper()
	logger, _ := sourceCallsTestLogger()
	calls := newSourceCalls(fake, logger)
	ctx := context.Background()
	r := <-calls.open(ctx, events.Caller{Account: "alice", Tenant: "acme"},
		json.RawMessage(`{"warehouse":"north"}`))
	if r.err != nil {
		t.Fatalf("opening the source failed: %v", r.err)
	}
	return calls, ctx
}

// TestSourceCallsOpen checks Open's answer, error, panic and context handling.
func TestSourceCallsOpen(t *testing.T) {
	t.Run("answer", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			fake := newFakeSource()
			logger, _ := sourceCallsTestLogger()
			calls := newSourceCalls(fake, logger)
			parent := context.Background()
			var gotCtx context.Context
			fake.openFunc = func(ctx context.Context, _ events.Caller,
				_ json.RawMessage,
			) (events.Stream, error) {
				gotCtx = ctx
				return fake, nil
			}
			caller := events.Caller{Account: "alice", Tenant: "acme"}
			arguments := json.RawMessage(`{"warehouse":"north"}`)
			r := <-calls.open(parent, caller, arguments)
			if r.err != nil {
				t.Fatalf("open answered error %v, want success", r.err)
			}
			if gotCtx != parent {
				t.Fatalf("Open received a derived context, want the subscription's context")
			}
			if _, hasDeadline := gotCtx.Deadline(); hasDeadline {
				t.Fatalf("Open received a context with a deadline")
			}
			if got := fake.openCount(); got != 1 {
				t.Errorf("Open was called %d times, want 1", got)
			}
			callers, recordedArgs := fake.recorded()
			if len(callers) != 1 || callers[0] != caller {
				t.Errorf("Open received caller %+v, want %+v", callers, caller)
			}
			if len(recordedArgs) != 1 || !bytes.Equal(recordedArgs[0], arguments) {
				t.Errorf("Open received arguments %s, want %s", recordedArgs[0], arguments)
			}
			calls.close()
			if got := fake.closeCount(); got != 1 {
				t.Errorf("Close was called %d times, want 1", got)
			}
			calls.close()
			if got := fake.closeCount(); got != 1 {
				t.Errorf("a second close called Close %d times in all, want 1", got)
			}
		})
	})

	t.Run("error", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			sentinel := errors.New("open refused")
			fake := newFakeSource()
			fake.openErr = sentinel
			logger, _ := sourceCallsTestLogger()
			calls := newSourceCalls(fake, logger)
			r := <-calls.open(context.Background(), events.Caller{}, json.RawMessage(`{}`))
			if !errors.Is(r.err, sentinel) {
				t.Fatalf("open answered %v, want %v", r.err, sentinel)
			}
			calls.close()
			if got := fake.closeCount(); got != 0 {
				t.Errorf("Close was called %d times after a failed Open, want 0", got)
			}
		})
	})

	t.Run("panic", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			fake := newFakeSource()
			fake.openPanic = "open exploded"
			logger, logs := sourceCallsTestLogger()
			calls := newSourceCalls(fake, logger)
			r := <-calls.open(context.Background(), events.Caller{}, json.RawMessage(`{}`))
			if r.err == nil {
				t.Fatal("a panicking Open answered no error")
			}
			sourceCallsRequirePanicLog(t, logs)
			calls.close()
			if got := fake.closeCount(); got != 0 {
				t.Errorf("Close was called %d times after a panicking Open, want 0", got)
			}
		})
	})

	t.Run("nil stream", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			fake := newFakeSource()
			fake.openFunc = func(context.Context, events.Caller, json.RawMessage) (events.Stream, error) {
				return nil, nil
			}
			logger, _ := sourceCallsTestLogger()
			calls := newSourceCalls(fake, logger)
			r := <-calls.open(context.Background(), events.Caller{}, json.RawMessage(`{}`))
			if r.err == nil {
				t.Fatal("an Open that returned no stream and no error answered no error")
			}
			calls.close()
			if got := fake.closeCount(); got != 0 {
				t.Errorf("Close was called %d times for no stream, want 0", got)
			}
		})
	})

	t.Run("context already ended", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			fake := newFakeSource()
			logger, _ := sourceCallsTestLogger()
			calls := newSourceCalls(fake, logger)
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			r := <-calls.open(ctx, events.Caller{}, json.RawMessage(`{}`))
			if !errors.Is(r.err, context.Canceled) {
				t.Fatalf("open answered %v, want context.Canceled", r.err)
			}
			if got := fake.openCount(); got != 0 {
				t.Errorf("Open was called %d times on an ended context, want 0", got)
			}
			calls.close()
		})
	})
}

// TestSourceCallsLatest checks Latest's answer, deadline, error and panic.
func TestSourceCallsLatest(t *testing.T) {
	t.Run("answer", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			fake := newFakeSource()
			logger, _ := sourceCallsTestLogger()
			calls := newSourceCalls(fake, logger)
			parent := context.Background()
			if r := <-calls.open(parent, events.Caller{}, json.RawMessage(`{}`)); r.err != nil {
				t.Fatalf("opening the source: %v", r.err)
			}
			defer calls.close()
			var gotDeadline time.Duration
			var hasDeadline bool
			var gotCtx context.Context
			fake.latestFunc = func(ctx context.Context) (string, error) {
				gotCtx = ctx
				deadline, ok := ctx.Deadline()
				hasDeadline = ok
				if ok {
					gotDeadline = time.Until(deadline)
				}
				return "7", nil
			}
			r := <-calls.latest(parent)
			if r.err != nil {
				t.Fatalf("latest answered %v, want cursor 7", r.err)
			}
			if r.value != "7" {
				t.Errorf("latest answered %q, want %q", r.value, "7")
			}
			if !hasDeadline || gotDeadline != eventSourceCallLimit {
				t.Errorf("Latest received deadline %v (present %v), want %v", gotDeadline, hasDeadline,
					eventSourceCallLimit)
			}
			if gotCtx == parent {
				t.Errorf("Latest received the subscription's context, want one limited to %v",
					eventSourceCallLimit)
			}
		})
	})

	t.Run("error", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			sentinel := errors.New("latest failed")
			fake := newFakeSource()
			fake.latestErr = sentinel
			calls, ctx := openSourceCalls(t, fake)
			defer calls.close()
			r := <-calls.latest(ctx)
			if !errors.Is(r.err, sentinel) {
				t.Fatalf("latest answered %v, want %v", r.err, sentinel)
			}
		})
	})

	t.Run("panic", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			fake := newFakeSource()
			fake.latestPanic = "latest exploded"
			logger, logs := sourceCallsTestLogger()
			calls := newSourceCalls(fake, logger)
			if r := <-calls.open(context.Background(), events.Caller{}, json.RawMessage(`{}`)); r.err != nil {
				t.Fatalf("opening the source: %v", r.err)
			}
			defer calls.close()
			r := <-calls.latest(context.Background())
			if r.err == nil {
				t.Fatal("a panicking Latest answered no error")
			}
			sourceCallsRequirePanicLog(t, logs)
		})
	})

	t.Run("not open", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			fake := newFakeSource()
			logger, _ := sourceCallsTestLogger()
			calls := newSourceCalls(fake, logger)
			r := <-calls.latest(context.Background())
			if r.err == nil {
				t.Fatal("Latest before Open answered no error")
			}
			calls.close()
			if got := fake.closeCount(); got != 0 {
				t.Errorf("Close was called %d times without an open stream, want 0", got)
			}
		})
	})
}

// TestSourceCallsRead checks Read's answer, deadline, Changed order, error and panic.
func TestSourceCallsRead(t *testing.T) {
	t.Run("answer", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			now := time.Now()
			fake := newFakeSource(
				events.Event{ID: "e1", Time: now, Payload: map[string]any{"n": 1}},
				events.Event{ID: "e2", Time: now.Add(time.Second), Payload: map[string]any{"n": 2}},
			)
			calls, ctx := openSourceCalls(t, fake)
			defer calls.close()
			wantChanged := fake.Changed()
			r := <-calls.read(ctx, "0", time.Time{})
			if r.err != nil {
				t.Fatalf("read answered %v, want two events", r.err)
			}
			page := r.value
			if r.value.changed != wantChanged {
				t.Errorf("the page carries changed channel %p, want the one Changed returned before the read (%p)",
					r.value.changed, wantChanged)
			}
			if len(page.Events) != 2 {
				t.Fatalf("read returned %d events, want 2", len(page.Events))
			}
			if page.Events[0].ID != "e1" || page.Events[0].Cursor != "1" ||
				page.Events[1].ID != "e2" || page.Events[1].Cursor != "2" {
				t.Errorf("read returned events %+v, want e1 at 1 and e2 at 2", page.Events)
			}
			if page.Cursor != "2" || page.Truncated || page.More {
				t.Errorf("page cursor=%q truncated=%v more=%v, want 2 false false",
					page.Cursor, page.Truncated, page.More)
			}
		})
	})

	t.Run("deadline and changed order", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			fake := newFakeSource(events.Event{ID: "e1", Time: time.Now(), Payload: map[string]any{}})
			calls, ctx := openSourceCalls(t, fake)
			defer calls.close()
			var gotDeadline time.Duration
			var hasDeadline bool
			var gotCtx context.Context
			var added bool
			fake.setReadFunc(func(callCtx context.Context, after string,
				notBefore time.Time,
			) (events.Page, error) {
				gotCtx = callCtx
				deadline, ok := callCtx.Deadline()
				hasDeadline = ok
				if ok {
					gotDeadline = time.Until(deadline)
				}
				return fake.defaultRead(after, notBefore)
			})
			fake.setReadAfter(func() {
				added = true
				fake.add(events.Event{ID: "e2", Time: time.Now(), Payload: map[string]any{}})
				fake.setReadAfter(nil)
			})
			r := <-calls.read(ctx, "0", time.Time{})
			if r.err != nil {
				t.Fatalf("read answered %v, want one event", r.err)
			}
			if !hasDeadline || gotDeadline != eventSourceCallLimit {
				t.Errorf("Read received deadline %v (present %v), want %v", gotDeadline, hasDeadline,
					eventSourceCallLimit)
			}
			if gotCtx == ctx {
				t.Errorf("Read received the subscription's context, want one limited to %v",
					eventSourceCallLimit)
			}
			if !added {
				t.Fatal("the read hook did not run")
			}
			if len(r.value.Events) != 1 || r.value.Events[0].ID != "e1" {
				t.Errorf("the page carries %+v, want only e1", r.value.Events)
			}
			select {
			case <-r.value.changed:
			default:
				t.Fatal("the Changed channel taken before Read stayed open after the hook added an event")
			}
			next := <-calls.read(ctx, r.value.Cursor, time.Time{})
			if next.err != nil {
				t.Fatalf("the next read answered %v", next.err)
			}
			if len(next.value.Events) != 1 || next.value.Events[0].ID != "e2" ||
				next.value.Events[0].Cursor != "2" {
				t.Errorf("the next read carries %+v, want e2 at 2", next.value.Events)
			}
		})
	})

	t.Run("error", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			sentinel := fmt.Errorf("read failed: %w", events.ErrEnded)
			fake := newFakeSource()
			fake.readErr = sentinel
			calls, ctx := openSourceCalls(t, fake)
			defer calls.close()
			r := <-calls.read(ctx, "0", time.Time{})
			if !errors.Is(r.err, events.ErrEnded) {
				t.Fatalf("read answered %v, want it to wrap ErrEnded", r.err)
			}
		})
	})

	t.Run("panic", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			fake := newFakeSource(events.Event{ID: "e1", Time: time.Now(), Payload: map[string]any{}})
			fake.readPanic = "read exploded"
			logger, logs := sourceCallsTestLogger()
			calls := newSourceCalls(fake, logger)
			if r := <-calls.open(context.Background(), events.Caller{}, json.RawMessage(`{}`)); r.err != nil {
				t.Fatalf("opening the source: %v", r.err)
			}
			defer calls.close()
			r := <-calls.read(context.Background(), "0", time.Time{})
			if r.err == nil {
				t.Fatal("a panicking Read answered no error")
			}
			sourceCallsRequirePanicLog(t, logs)
		})
	})

	t.Run("panic in Changed", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			fake := newFakeSource(events.Event{ID: "e1", Time: time.Now(), Payload: map[string]any{}})
			fake.changedPanic = "Changed exploded"
			logger, logs := sourceCallsTestLogger()
			calls := newSourceCalls(fake, logger)
			if r := <-calls.open(context.Background(), events.Caller{}, json.RawMessage(`{}`)); r.err != nil {
				t.Fatalf("opening the source: %v", r.err)
			}
			defer calls.close()
			r := <-calls.read(context.Background(), "0", time.Time{})
			if r.err == nil {
				t.Fatal("a panicking Changed answered no error")
			}
			sourceCallsRequirePanicLog(t, logs)
		})
	})

	t.Run("not open", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			fake := newFakeSource()
			logger, _ := sourceCallsTestLogger()
			calls := newSourceCalls(fake, logger)
			r := <-calls.read(context.Background(), "0", time.Time{})
			if r.err == nil {
				t.Fatal("Read before Open answered no error")
			}
			calls.close()
			if got := fake.closeCount(); got != 0 {
				t.Errorf("Close was called %d times without an open stream, want 0", got)
			}
		})
	})
}

// TestSourceCallsLimits checks the 30-second limits, late answers and Open's lack of one.
func TestSourceCallsLimits(t *testing.T) {
	t.Run("Latest and Read end at 30 seconds", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			call func(*sourceCalls, context.Context) error
		}{
			{"Latest", func(c *sourceCalls, ctx context.Context) error {
				return (<-c.latest(ctx)).err
			}},
			{"Read", func(c *sourceCalls, ctx context.Context) error {
				return (<-c.read(ctx, "0", time.Time{})).err
			}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					fake := newFakeSource()
					if tc.name == "Latest" {
						fake.latestBlock = true
					} else {
						fake.readBlock = true
					}
					calls, ctx := openSourceCalls(t, fake)
					defer calls.close()
					started := time.Now()
					err := tc.call(calls, ctx)
					elapsed := time.Since(started)
					if !errors.Is(err, context.DeadlineExceeded) {
						t.Fatalf("%s answered %v, want a deadline error", tc.name, err)
					}
					if elapsed != eventSourceCallLimit {
						t.Errorf("%s ended after %v, want %v", tc.name, elapsed, eventSourceCallLimit)
					}
					<-calls.idle()
				})
			})
		}
	})

	t.Run("a call past its limit still runs", func(t *testing.T) {
		for _, name := range []string{"Latest", "Read"} {
			t.Run(name, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					fake := newFakeSource()
					release := make(chan struct{})
					if name == "Latest" {
						fake.latestFunc = func(context.Context) (string, error) {
							<-release
							return "late", nil
						}
					} else {
						fake.readFunc = func(context.Context, string, time.Time) (events.Page, error) {
							<-release
							return events.Page{Cursor: "0"}, nil
						}
					}
					calls, ctx := openSourceCalls(t, fake)
					defer calls.close()
					started := time.Now()
					var answer <-chan result[string]
					var readAnswer <-chan result[sourcePage]
					if name == "Latest" {
						answer = calls.latest(ctx)
					} else {
						readAnswer = calls.read(ctx, "0", time.Time{})
					}
					var err error
					if name == "Latest" {
						err = (<-answer).err
					} else {
						err = (<-readAnswer).err
					}
					if !errors.Is(err, context.DeadlineExceeded) {
						t.Fatalf("%s answered %v, want a deadline error", name, err)
					}
					if elapsed := time.Since(started); elapsed != eventSourceCallLimit {
						t.Errorf("%s ended after %v, want %v", name, elapsed, eventSourceCallLimit)
					}
					select {
					case <-calls.idle():
						t.Fatalf("idle closed while the %s call past its limit was still running", name)
					default:
					}
					close(release)
					<-calls.idle()
					select {
					case r := <-answer:
						t.Fatalf("a late Latest answer %+v was delivered after the timeout", r)
					default:
					}
					select {
					case r := <-readAnswer:
						t.Fatalf("a late Read answer %+v was delivered after the timeout", r)
					default:
					}
				})
			})
		}
	})

	t.Run("parent cancellation", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			fake := newFakeSource()
			logger, _ := sourceCallsTestLogger()
			calls := newSourceCalls(fake, logger)
			if r := <-calls.open(context.Background(), events.Caller{}, json.RawMessage(`{}`)); r.err != nil {
				t.Fatalf("opening the source: %v", r.err)
			}
			defer calls.close()
			ctx, cancel := context.WithCancel(context.Background())
			started := make(chan struct{})
			fake.latestFunc = func(context.Context) (string, error) {
				close(started)
				<-ctx.Done()
				return "", ctx.Err()
			}
			answer := calls.latest(ctx)
			<-started
			cancel()
			r := <-answer
			if !errors.Is(r.err, context.Canceled) {
				t.Fatalf("latest answered %v, want context.Canceled", r.err)
			}
			<-calls.idle()
		})
	})

	t.Run("Open has no shorter limit", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			fake := newFakeSource()
			logger, _ := sourceCallsTestLogger()
			calls := newSourceCalls(fake, logger)
			release := make(chan struct{})
			fake.openFunc = func(context.Context, events.Caller,
				json.RawMessage,
			) (events.Stream, error) {
				<-release
				return fake, nil
			}
			answer := calls.open(context.Background(), events.Caller{}, json.RawMessage(`{}`))
			time.Sleep(2 * eventSourceCallLimit)
			select {
			case r := <-answer:
				t.Fatalf("Open answered %+v after %v, want it still waiting",
					r, 2*eventSourceCallLimit)
			default:
			}
			close(release)
			r := <-answer
			if r.err != nil {
				t.Fatalf("Open answered %v, want success", r.err)
			}
			calls.close()
			if got := fake.closeCount(); got != 1 {
				t.Errorf("Close was called %d times, want 1", got)
			}
		})
	})
}

// TestSourceCallsOpenAfterContextEnded checks that a stream opened too late is closed.
func TestSourceCallsOpenAfterContextEnded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fake := newFakeSource()
		logger, _ := sourceCallsTestLogger()
		started := make(chan struct{})
		fake.openFunc = func(ctx context.Context, _ events.Caller,
			_ json.RawMessage,
		) (events.Stream, error) {
			close(started)
			<-ctx.Done()
			return fake, nil
		}
		calls := newSourceCalls(fake, logger)
		ctx, cancel := context.WithCancel(context.Background())
		answer := calls.open(ctx, events.Caller{}, json.RawMessage(`{}`))
		<-started
		cancel()
		r := <-answer
		if !errors.Is(r.err, context.Canceled) {
			t.Fatalf("Open answered %v after its context ended, want context.Canceled", r.err)
		}
		<-calls.idle()
		if got := fake.closeCount(); got != 1 {
			t.Fatalf("the stream Open returned after its context ended was closed %d times, want 1", got)
		}
		calls.close()
		if got := fake.closeCount(); got != 1 {
			t.Errorf("close closed the stream again: %d closes in all, want 1", got)
		}
	})
}

// TestSourceCallsLatestCursor checks Latest accepts valid cursors and refuses invalid ones.
func TestSourceCallsLatestCursor(t *testing.T) {
	cases := []struct {
		name    string
		cursor  string
		wantErr bool
	}{
		{name: "4096 bytes accepted", cursor: strings.Repeat("a", maxEventCursorBytes)},
		{name: "4096 multibyte bytes accepted", cursor: strings.Repeat("é", maxEventCursorBytes/2)},
		{name: "empty", cursor: "", wantErr: true},
		{name: "4097 bytes", cursor: "SECRET" + strings.Repeat("a", maxEventCursorBytes-5), wantErr: true},
		{name: "invalid UTF-8", cursor: "SECRET\xff", wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				fake := newFakeSource()
				fake.latestFunc = func(context.Context) (string, error) {
					return tc.cursor, nil
				}
				calls, ctx := openSourceCalls(t, fake)
				defer calls.close()
				r := <-calls.latest(ctx)
				if tc.wantErr {
					if r.err == nil {
						t.Fatalf("Latest accepted cursor %q", tc.cursor)
					}
					if strings.Contains(r.err.Error(), "SECRET") {
						t.Errorf("the error %q carries the cursor", r.err)
					}
					return
				}
				if r.err != nil {
					t.Fatalf("Latest refused a valid cursor of %d bytes: %v", len(tc.cursor), r.err)
				}
				if r.value != tc.cursor {
					t.Errorf("Latest answered a different cursor of %d bytes", len(r.value))
				}
			})
		})
	}
}

// TestSourceCallsPageDefects checks which pages Read accepts and which it refuses.
func TestSourceCallsPageDefects(t *testing.T) {
	longCursor := "SECRET" + strings.Repeat("a", maxEventCursorBytes-5)
	validLong := strings.Repeat("a", maxEventCursorBytes)
	cases := []struct {
		name    string
		after   string
		page    events.Page
		wantErr bool
	}{
		{
			name:  "all events valid",
			after: "0",
			page: events.Page{
				Events: []events.Event{{ID: "e1", Cursor: "1"}},
				Cursor: "1",
			},
		},
		{
			name:  "4096-byte cursors accepted",
			after: "",
			page: events.Page{
				Events: []events.Event{{ID: "e1", Cursor: validLong}},
				Cursor: validLong,
			},
		},
		{
			name:  "More moved accepted",
			after: "0",
			page:  events.Page{Cursor: "2", More: true},
		},
		{
			name:  "Truncated moved accepted",
			after: "0",
			page:  events.Page{Cursor: "2", Truncated: true},
		},
		{
			name:  "unchanged cursor without continuation accepted",
			after: "5",
			page:  events.Page{Cursor: "5"},
		},
		{
			name:    "page cursor empty",
			after:   "0",
			page:    events.Page{Cursor: ""},
			wantErr: true,
		},
		{
			name:    "page cursor too long",
			after:   "0",
			page:    events.Page{Cursor: longCursor},
			wantErr: true,
		},
		{
			name:    "page cursor invalid UTF-8",
			after:   "0",
			page:    events.Page{Cursor: "SECRET\xff"},
			wantErr: true,
		},
		{
			name:  "event cursor empty",
			after: "0",
			page: events.Page{
				Events: []events.Event{{ID: "e1", Cursor: ""}},
				Cursor: "1",
			},
			wantErr: true,
		},
		{
			name:  "event cursor too long",
			after: "0",
			page: events.Page{
				Events: []events.Event{{ID: "e1", Cursor: longCursor}},
				Cursor: "1",
			},
			wantErr: true,
		},
		{
			name:  "event cursor invalid UTF-8",
			after: "0",
			page: events.Page{
				Events: []events.Event{{ID: "e1", Cursor: "SECRET\xff"}},
				Cursor: "1",
			},
			wantErr: true,
		},
		{
			name:  "truncated with events",
			after: "0",
			page: events.Page{
				Events:    []events.Event{{ID: "e1", Cursor: "1"}},
				Cursor:    "1",
				Truncated: true,
			},
			wantErr: true,
		},
		{
			name:    "truncated without moved position",
			after:   "0",
			page:    events.Page{Cursor: "0", Truncated: true},
			wantErr: true,
		},
		{
			name:    "More without moved position",
			after:   "0",
			page:    events.Page{Cursor: "0", More: true},
			wantErr: true,
		},
		{
			name:  "More with events but unmoved position",
			after: "0",
			page: events.Page{
				Events: []events.Event{{ID: "e1", Cursor: "1"}},
				Cursor: "0",
				More:   true,
			},
			wantErr: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				fake := newFakeSource()
				page := tc.page
				fake.setReadFunc(func(context.Context, string, time.Time) (events.Page, error) {
					return page, nil
				})
				calls, ctx := openSourceCalls(t, fake)
				defer calls.close()
				r := <-calls.read(ctx, tc.after, time.Time{})
				if tc.wantErr {
					if r.err == nil {
						t.Fatalf("Read accepted a defective page: %+v", tc.page)
					}
					if strings.Contains(r.err.Error(), "SECRET") {
						t.Errorf("the error %q carries a cursor", r.err)
					}
					return
				}
				if r.err != nil {
					t.Fatalf("Read refused a valid page: %v", r.err)
				}
				if len(r.value.Events) != len(tc.page.Events) || r.value.Cursor != tc.page.Cursor ||
					r.value.Truncated != tc.page.Truncated || r.value.More != tc.page.More {
					t.Errorf("Read answered page %+v, want %+v", r.value.Page, tc.page)
				}
			})
		})
	}
}

// TestSourceCallsClose checks close waits for a call, closes once, and logs Close panics.
func TestSourceCallsClose(t *testing.T) {
	t.Run("waits for running call and closes once", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			fake := newFakeSource()
			started := make(chan struct{})
			release := make(chan struct{})
			fake.setReadFunc(func(_ context.Context, after string,
				_ time.Time,
			) (events.Page, error) {
				close(started)
				<-release
				return events.Page{Cursor: after}, nil
			})
			calls, ctx := openSourceCalls(t, fake)
			answer := calls.read(ctx, "0", time.Time{})
			<-started
			closed := make(chan struct{})
			go func() {
				calls.close()
				close(closed)
			}()
			synctest.Wait()
			select {
			case <-closed:
				t.Fatal("close returned while a source call was still running")
			default:
			}
			if got := fake.closeCount(); got != 0 {
				t.Fatalf("Close was called %d times before the running call returned", got)
			}
			close(release)
			<-closed
			if got := fake.closeCount(); got != 1 {
				t.Fatalf("Close was called %d times, want 1", got)
			}
			r := <-answer
			if r.err != nil || r.value.Cursor != "0" {
				t.Errorf("the running read answered %+v, want cursor 0", r)
			}
			calls.close()
			if got := fake.closeCount(); got != 1 {
				t.Errorf("a second close called Close %d times in all, want 1", got)
			}
		})
	})

	t.Run("never closes a stream that did not open", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			fake := newFakeSource()
			fake.openErr = errors.New("no stream")
			logger, _ := sourceCallsTestLogger()
			calls := newSourceCalls(fake, logger)
			r := <-calls.open(context.Background(), events.Caller{}, json.RawMessage(`{}`))
			if r.err == nil {
				t.Fatal("Open answered no error")
			}
			calls.close()
			if got := fake.closeCount(); got != 0 {
				t.Errorf("Close was called %d times after a failed Open, want 0", got)
			}
		})
	})

	t.Run("never closes a stream Open returned with an error", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			fake := newFakeSource()
			fake.openFunc = func(context.Context, events.Caller,
				json.RawMessage,
			) (events.Stream, error) {
				return fake, errors.New("no stream")
			}
			logger, _ := sourceCallsTestLogger()
			calls := newSourceCalls(fake, logger)
			r := <-calls.open(context.Background(), events.Caller{}, json.RawMessage(`{}`))
			if r.err == nil {
				t.Fatal("Open answered no error")
			}
			calls.close()
			if got := fake.closeCount(); got != 0 {
				t.Errorf("Close was called %d times for a stream returned with an error, want 0", got)
			}
		})
	})

	t.Run("close without open", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			fake := newFakeSource()
			logger, _ := sourceCallsTestLogger()
			calls := newSourceCalls(fake, logger)
			calls.close()
			if got := fake.closeCount(); got != 0 {
				t.Errorf("Close was called %d times without an open stream, want 0", got)
			}
		})
	})

	t.Run("panic in Close is logged and changes nothing", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			fake := newFakeSource()
			fake.closePanic = "close exploded"
			logger, logs := sourceCallsTestLogger()
			calls := newSourceCalls(fake, logger)
			if r := <-calls.open(context.Background(), events.Caller{}, json.RawMessage(`{}`)); r.err != nil {
				t.Fatalf("opening the source: %v", r.err)
			}
			calls.close()
			if got := fake.closeCount(); got != 1 {
				t.Fatalf("Close was called %d times, want 1", got)
			}
			sourceCallsRequirePanicLog(t, logs)
			calls.close()
			if got := fake.closeCount(); got != 1 {
				t.Errorf("a second close called Close %d times in all, want 1", got)
			}
		})
	})
}

// TestSuperviseGoexit checks that a supervised call ending by runtime.Goexit answers with an error, cancels its context and closes returned.
func TestSuperviseGoexit(t *testing.T) {
	t.Run("direct call", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			logger, _ := sourceCallsTestLogger()
			var callCtx context.Context
			answer, returned := supervise(context.Background(), time.Minute, logger,
				func(ctx context.Context) (struct{}, error) {
					callCtx = ctx
					runtime.Goexit()
					return struct{}{}, nil
				})
			res := <-answer
			if res.err == nil {
				t.Fatal("the Goexit call delivered no error")
			}
			select {
			case <-returned:
			case <-time.After(time.Second):
				t.Fatal("returned did not close after Goexit")
			}
			if callCtx == nil {
				t.Fatal("the call did not run")
			}
			select {
			case <-callCtx.Done():
			default:
				t.Error("the call context was not cancelled after Goexit")
			}
		})
	})

	t.Run("source call", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			logger, _ := sourceCallsTestLogger()
			fake := newFakeSource()
			fake.openFunc = func(context.Context, events.Caller,
				json.RawMessage,
			) (events.Stream, error) {
				runtime.Goexit()
				return nil, nil
			}
			calls := newSourceCalls(fake, logger)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			answer := calls.open(ctx, events.Caller{}, json.RawMessage(`{}`))
			res := <-answer
			if res.err == nil {
				t.Fatal("the source call ending by Goexit answered with no error")
			}
			<-calls.idle()
			calls.close()
			if fake.closeCount() != 0 {
				t.Errorf("Close was called %d times, want 0", fake.closeCount())
			}
		})
	})
}

// TestSourceCallsLeaveNoGoroutine checks a sequence of source calls leaves no goroutine behind.
func TestSourceCallsLeaveNoGoroutine(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fake := newFakeSource(
			events.Event{ID: "e1", Time: time.Now(), Payload: map[string]any{}},
			events.Event{ID: "e2", Time: time.Now(), Payload: map[string]any{}},
		)
		calls, ctx := openSourceCalls(t, fake)
		latest := <-calls.latest(ctx)
		if latest.err != nil {
			t.Fatalf("Latest answered %v", latest.err)
		}
		read := <-calls.read(ctx, "0", time.Time{})
		if read.err != nil {
			t.Fatalf("Read answered %v", read.err)
		}
		if read.value.Cursor != "2" || len(read.value.Events) != 2 {
			t.Fatalf("Read answered %+v, want two events through cursor 2", read.value.Page)
		}
		<-calls.idle()
		calls.close()
	})
}
