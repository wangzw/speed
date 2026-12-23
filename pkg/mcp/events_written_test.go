package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"

	"github.com/vislake/speed/pkg/mcp/events"
	"github.com/vislake/speed/pkg/mcp/eventsclient"
)

type writtenTestKey struct{}

type writtenCall struct {
	ctx    context.Context
	events []events.Event
}

// writtenStream is a fake stream that implements the write report and records
// overlapping calls.
type writtenStream struct {
	*fakeSource

	mu        sync.Mutex
	calls     []writtenCall
	trace     []string
	active    string
	overlap   string
	onWritten func(ctx context.Context, written []events.Event)
}

func (s *writtenStream) enter(method string) {
	s.mu.Lock()
	if s.active != "" && s.overlap == "" {
		s.overlap = s.active + " overlaps " + method
	}
	s.active = method
	s.trace = append(s.trace, method)
	s.mu.Unlock()
}

func (s *writtenStream) leave() {
	s.mu.Lock()
	s.active = ""
	s.mu.Unlock()
}

func (s *writtenStream) tracePoint(entry string) {
	s.mu.Lock()
	s.trace = append(s.trace, entry)
	s.mu.Unlock()
}

func (s *writtenStream) traceSnapshot() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.trace...)
}

func (s *writtenStream) writtenCalls() []writtenCall {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]writtenCall(nil), s.calls...)
}

func (s *writtenStream) overlapDescription() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.overlap
}

func (s *writtenStream) Latest(ctx context.Context) (string, error) {
	s.enter("latest")
	defer s.leave()
	return s.fakeSource.Latest(ctx)
}

func (s *writtenStream) Read(ctx context.Context, after string,
	notBefore time.Time,
) (events.Page, error) {
	s.enter("read")
	defer s.leave()
	return s.fakeSource.Read(ctx, after, notBefore)
}

func (s *writtenStream) Changed() <-chan struct{} {
	s.enter("changed")
	defer s.leave()
	return s.fakeSource.Changed()
}

func (s *writtenStream) Close() {
	s.enter("close")
	defer s.leave()
	s.fakeSource.Close()
}

func (s *writtenStream) Written(ctx context.Context, written []events.Event) {
	s.enter("written")
	defer s.leave()
	copied := append([]events.Event(nil), written...)
	s.mu.Lock()
	s.calls = append(s.calls, writtenCall{ctx: ctx, events: copied})
	hook := s.onWritten
	s.mu.Unlock()
	if hook != nil {
		hook(ctx, copied)
	}
}

type writtenSource struct {
	*fakeSource
	stream *writtenStream
}

func newWrittenSource(evs ...events.Event) *writtenSource {
	fake := newFakeSource(evs...)
	return &writtenSource{
		fakeSource: fake,
		stream:     &writtenStream{fakeSource: fake},
	}
}

func (s *writtenSource) Open(ctx context.Context, caller events.Caller,
	arguments json.RawMessage,
) (events.Stream, error) {
	stream, err := s.fakeSource.Open(ctx, caller, arguments)
	if err != nil {
		return nil, err
	}
	if stream == s.fakeSource {
		return s.stream, nil
	}
	return stream, nil
}

func newWrittenSubscription(t *testing.T, source events.Source, req streamRequest,
) (*recordingFrames, *subscription, *bytes.Buffer) {
	t.Helper()
	logger, logs := subscriptionTestLogger()
	rec := newRecordingFrames()
	sub := &subscription{
		request: req,
		calls:   newSourceCalls(source, logger),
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

func makePageEvents(prefix string, count int, at time.Time) []events.Event {
	out := make([]events.Event, count)
	for i := range out {
		out[i] = events.Event{
			ID:      fmt.Sprintf("%s%d", prefix, i+1),
			Cursor:  strconv.Itoa(i + 1),
			Time:    at,
			Payload: map[string]any{"n": i + 1},
		}
	}
	return out
}

func traceIndex(trace []string, entry string) int {
	for i, got := range trace {
		if got == entry {
			return i
		}
	}
	return -1
}

func traceCount(trace []string, entry string) int {
	count := 0
	for _, got := range trace {
		if got == entry {
			count++
		}
	}
	return count
}

func traceIndexFrom(trace []string, entry string, from int) int {
	for i := from; i < len(trace); i++ {
		if trace[i] == entry {
			return i
		}
	}
	return -1
}

func successfulEventIDs(rec *recordingFrames) []string {
	var ids []string
	for _, call := range rec.successfulEvents() {
		ids = append(ids, call.event.ID)
	}
	return ids
}

// TestSubscriptionWrittenReports checks that each page reports its written events
// once, in order, after its frames and before the next read.
func TestSubscriptionWrittenReports(t *testing.T) {
	t.Run("one report per page in order after its frames and before the next read", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			now := time.Now()
			evs := makePageEvents("e", 3, now)
			src := newWrittenSource()
			reads := 0
			src.setReadFunc(func(_ context.Context, _ string, _ time.Time) (events.Page, error) {
				reads++
				if reads == 1 {
					return events.Page{Events: evs, Cursor: "3", More: true}, nil
				}
				return events.Page{}, events.ErrEnded
			})
			req := subscriptionRequest(t, pointer("0"))
			req.heartbeat = time.Hour
			rec, sub, _ := newWrittenSubscription(t, src, req)
			rec.onEvent = func(_ int, event events.Event) {
				src.stream.tracePoint("frame:" + event.ID)
			}
			outcome := startSubscriptionRun(sub, context.Background())
			result := waitSubscription(t, outcome)
			if result.refused != nil || result.cause != nil {
				t.Fatalf("run returned (%v, %v)", result.refused, result.cause)
			}
			calls := src.stream.writtenCalls()
			if len(calls) != 1 {
				t.Fatalf("Written was called %d times, want 1; trace %v", len(calls), src.stream.traceSnapshot())
			}
			if !reflect.DeepEqual(calls[0].events, evs) {
				t.Errorf("Written received %+v, want %+v", calls[0].events, evs)
			}
			trace := src.stream.traceSnapshot()
			written := traceIndex(trace, "written")
			if written < 0 {
				t.Fatalf("Written was not recorded in the trace %v", trace)
			}
			lastFrame := traceIndex(trace, "frame:e3")
			if lastFrame < 0 || lastFrame >= written {
				t.Errorf("the report is at %d and the last event frame at %d; trace %v",
					written, lastFrame, trace)
			}
			for _, id := range []string{"frame:e1", "frame:e2", "frame:e3"} {
				at := traceIndex(trace, id)
				if at < 0 || at >= written {
					t.Errorf("frame %s is at %d, want before the report at %d; trace %v",
						id, at, written, trace)
				}
			}
			nextRead := traceIndexFrom(trace, "read", written+1)
			if nextRead < 0 {
				t.Errorf("no read followed the report; trace %v", trace)
			}
			if reads != 2 {
				t.Errorf("Read was called %d times, want 2", reads)
			}
		})
	})

	t.Run("skipped events are left out", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			now := time.Now()
			valid1 := events.Event{ID: "v1", Cursor: "1", Time: now, Payload: map[string]any{"n": 1}}
			noID := events.Event{ID: "", Cursor: "2", Time: now, Payload: map[string]any{"n": 2}}
			valid2 := events.Event{ID: "v2", Cursor: "3", Time: now, Payload: map[string]any{"n": 3}}
			noTime := events.Event{ID: "t1", Cursor: "4", Time: time.Time{}, Payload: map[string]any{"n": 4}}
			notObject := events.Event{ID: "p1", Cursor: "5", Time: now, Payload: []any{"x"}}
			tooLarge := events.Event{
				ID: "big", Cursor: "6", Time: now,
				Payload: map[string]any{"text": "0123456789"},
			}
			page := []events.Event{valid1, noID, valid2, noTime, notObject, tooLarge}
			src := newWrittenSource()
			reads := 0
			src.setReadFunc(func(_ context.Context, _ string, _ time.Time) (events.Page, error) {
				reads++
				if reads == 1 {
					return events.Page{Events: page, Cursor: "6", More: true}, nil
				}
				return events.Page{}, events.ErrEnded
			})
			req := subscriptionRequest(t, pointer("0"))
			req.heartbeat = time.Hour
			rec, sub, _ := newWrittenSubscription(t, src, req)
			sub.maxEventBytes = 8
			outcome := startSubscriptionRun(sub, context.Background())
			result := waitSubscription(t, outcome)
			if result.refused != nil || result.cause != nil {
				t.Fatalf("run returned (%v, %v)", result.refused, result.cause)
			}
			calls := src.stream.writtenCalls()
			if len(calls) != 1 {
				t.Fatalf("Written was called %d times, want 1", len(calls))
			}
			want := []events.Event{valid1, valid2}
			if !reflect.DeepEqual(calls[0].events, want) {
				t.Errorf("Written received %+v, want %+v", calls[0].events, want)
			}
			if got, wantIDs := successfulEventIDs(rec), []string{"v1", "v2"}; !reflect.DeepEqual(got, wantIDs) {
				t.Errorf("the event frames wrote %v, want %v", got, wantIDs)
			}
			requireFrames(t, rec, "active", "event", "active", "event", "active", "active", "active",
				"terminated", "end")
		})
	})

	t.Run("a page without a written event causes no call", func(t *testing.T) {
		t.Run("all events skipped", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				now := time.Now()
				noID := events.Event{ID: "", Cursor: "1", Time: now, Payload: map[string]any{"n": 1}}
				notObject := events.Event{ID: "p1", Cursor: "2", Time: now, Payload: []any{"x"}}
				valid := events.Event{ID: "v1", Cursor: "3", Time: now, Payload: map[string]any{"n": 1}}
				src := newWrittenSource()
				reads := 0
				src.setReadFunc(func(_ context.Context, _ string, _ time.Time) (events.Page, error) {
					reads++
					switch reads {
					case 1:
						return events.Page{Events: []events.Event{noID, notObject}, Cursor: "2", More: true}, nil
					case 2:
						return events.Page{Events: []events.Event{valid}, Cursor: "3", More: true}, nil
					default:
						return events.Page{}, events.ErrEnded
					}
				})
				req := subscriptionRequest(t, pointer("0"))
				req.heartbeat = time.Hour
				rec, sub, _ := newWrittenSubscription(t, src, req)
				outcome := startSubscriptionRun(sub, context.Background())
				result := waitSubscription(t, outcome)
				if result.refused != nil || result.cause != nil {
					t.Fatalf("run returned (%v, %v)", result.refused, result.cause)
				}
				calls := src.stream.writtenCalls()
				if len(calls) != 1 {
					t.Fatalf("Written was called %d times, want 1", len(calls))
				}
				if !reflect.DeepEqual(calls[0].events, []events.Event{valid}) {
					t.Errorf("Written received %+v, want only the later valid event", calls[0].events)
				}
				requireFrames(t, rec, "active", "active", "active", "event", "terminated", "end")
			})
		})

		t.Run("truncated page", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				now := time.Now()
				valid := events.Event{ID: "v1", Cursor: "6", Time: now, Payload: map[string]any{"n": 1}}
				src := newWrittenSource()
				reads := 0
				src.setReadFunc(func(_ context.Context, _ string, _ time.Time) (events.Page, error) {
					reads++
					switch reads {
					case 1:
						return events.Page{Cursor: "5", Truncated: true}, nil
					case 2:
						return events.Page{Events: []events.Event{valid}, Cursor: "6", More: true}, nil
					default:
						return events.Page{}, events.ErrEnded
					}
				})
				req := subscriptionRequest(t, nil)
				req.heartbeat = time.Hour
				rec, sub, _ := newWrittenSubscription(t, src, req)
				outcome := startSubscriptionRun(sub, context.Background())
				result := waitSubscription(t, outcome)
				if result.refused != nil || result.cause != nil {
					t.Fatalf("run returned (%v, %v)", result.refused, result.cause)
				}
				calls := src.stream.writtenCalls()
				if len(calls) != 1 {
					t.Fatalf("Written was called %d times, want 1", len(calls))
				}
				if !reflect.DeepEqual(calls[0].events, []events.Event{valid}) {
					t.Errorf("Written received %+v, want only the later valid event", calls[0].events)
				}
				requireFrames(t, rec, "active", "active", "event", "terminated", "end")
			})
		})
	})
}

// TestSubscriptionWrittenWriteFailures checks that a failed write reports the
// events written before it and nothing for the page whose first write failed.
func TestSubscriptionWrittenWriteFailures(t *testing.T) {
	t.Run("a failure at the third event reports the first two", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			now := time.Now()
			evs := makePageEvents("e", 4, now)
			src := newWrittenSource()
			src.setReadFunc(func(_ context.Context, _ string, _ time.Time) (events.Page, error) {
				return events.Page{Events: evs, Cursor: "4"}, nil
			})
			req := subscriptionRequest(t, pointer("0"))
			req.heartbeat = time.Hour
			rec, sub, logs := newWrittenSubscription(t, src, req)
			rec.failEventAt = 3
			rec.eventErr = errors.New("the socket broke")
			outcome := startSubscriptionRun(sub, context.Background())
			result := waitSubscription(t, outcome)
			if result.refused != nil || result.cause != nil {
				t.Fatalf("run returned (%v, %v)", result.refused, result.cause)
			}
			calls := src.stream.writtenCalls()
			if len(calls) != 1 {
				t.Fatalf("Written was called %d times, want 1; trace %v", len(calls), src.stream.traceSnapshot())
			}
			want := []events.Event{evs[0], evs[1]}
			if !reflect.DeepEqual(calls[0].events, want) {
				t.Errorf("Written received %+v, want %+v", calls[0].events, want)
			}
			requireFrames(t, rec, "active", "event", "event", "event(failed)")
			trace := src.stream.traceSnapshot()
			written, closeAt := traceIndex(trace, "written"), traceIndex(trace, "close")
			if written < 0 || closeAt < 0 || written > closeAt {
				t.Errorf("Written is at %d and Close at %d; trace %v", written, closeAt, trace)
			}
			if fakeCloses := src.closeCount(); fakeCloses != 1 {
				t.Errorf("Close was called %d times, want 1", fakeCloses)
			}
			ended := findSubscriptionLog(t, logs, "mcp: an event subscription has ended", "INFO")
			if ended["reason"] != "write_failed" || logAttrInt(t, ended, "sent") != 2 {
				t.Errorf("the ended record is %v, want write_failed with sent=2", ended)
			}
		})
	})

	t.Run("a failure at the first event of a page reports nothing for that page", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			now := time.Now()
			e1 := events.Event{ID: "e1", Cursor: "1", Time: now, Payload: map[string]any{"n": 1}}
			f1 := events.Event{ID: "f1", Cursor: "2", Time: now, Payload: map[string]any{"n": 2}}
			f2 := events.Event{ID: "f2", Cursor: "3", Time: now, Payload: map[string]any{"n": 3}}
			src := newWrittenSource()
			reads := 0
			src.setReadFunc(func(_ context.Context, _ string, _ time.Time) (events.Page, error) {
				reads++
				if reads == 1 {
					return events.Page{Events: []events.Event{e1}, Cursor: "1", More: true}, nil
				}
				return events.Page{Events: []events.Event{f1, f2}, Cursor: "3"}, nil
			})
			req := subscriptionRequest(t, pointer("0"))
			req.heartbeat = time.Hour
			rec, sub, logs := newWrittenSubscription(t, src, req)
			rec.failEventAt = 2
			rec.eventErr = errors.New("the socket broke")
			outcome := startSubscriptionRun(sub, context.Background())
			result := waitSubscription(t, outcome)
			if result.refused != nil || result.cause != nil {
				t.Fatalf("run returned (%v, %v)", result.refused, result.cause)
			}
			calls := src.stream.writtenCalls()
			if len(calls) != 1 {
				t.Fatalf("Written was called %d times, want 1", len(calls))
			}
			if !reflect.DeepEqual(calls[0].events, []events.Event{e1}) {
				t.Errorf("Written received %+v, want only %v", calls[0].events, e1)
			}
			requireFrames(t, rec, "active", "event", "event(failed)")
			trace := src.stream.traceSnapshot()
			written, closeAt := traceIndex(trace, "written"), traceIndex(trace, "close")
			if written < 0 || closeAt < 0 || written > closeAt {
				t.Errorf("Written is at %d and Close at %d; trace %v", written, closeAt, trace)
			}
			ended := findSubscriptionLog(t, logs, "mcp: an event subscription has ended", "INFO")
			if ended["reason"] != "write_failed" || logAttrInt(t, ended, "sent") != 1 {
				t.Errorf("the ended record is %v, want write_failed with sent=1", ended)
			}
		})
	})

	t.Run("a failure at the first event reports nothing", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			now := time.Now()
			evs := makePageEvents("e", 2, now)
			src := newWrittenSource()
			src.setReadFunc(func(_ context.Context, _ string, _ time.Time) (events.Page, error) {
				return events.Page{Events: evs, Cursor: "2"}, nil
			})
			req := subscriptionRequest(t, pointer("0"))
			req.heartbeat = time.Hour
			rec, sub, logs := newWrittenSubscription(t, src, req)
			rec.failEventAt = 1
			rec.eventErr = errors.New("the socket broke")
			outcome := startSubscriptionRun(sub, context.Background())
			result := waitSubscription(t, outcome)
			if result.refused != nil || result.cause != nil {
				t.Fatalf("run returned (%v, %v)", result.refused, result.cause)
			}
			if calls := src.stream.writtenCalls(); len(calls) != 0 {
				t.Errorf("Written was called %d times, want 0", len(calls))
			}
			requireFrames(t, rec, "active", "event(failed)")
			if got := src.closeCount(); got != 1 {
				t.Errorf("Close was called %d times, want 1", got)
			}
			ended := findSubscriptionLog(t, logs, "mcp: an event subscription has ended", "INFO")
			if ended["reason"] != "write_failed" || logAttrInt(t, ended, "sent") != 0 {
				t.Errorf("the ended record is %v, want write_failed with sent=0", ended)
			}
		})
	})
}

// TestSubscriptionWrittenEndedMidPage checks that a draining service and a due
// guard refusal each report the events written so far before Close.
func TestSubscriptionWrittenEndedMidPage(t *testing.T) {
	t.Run("drain", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			now := time.Now()
			evs := makePageEvents("e", 3, now)
			src := newWrittenSource()
			src.setReadFunc(func(_ context.Context, _ string, _ time.Time) (events.Page, error) {
				return events.Page{Events: evs, Cursor: "3"}, nil
			})
			req := subscriptionRequest(t, pointer("0"))
			req.heartbeat = time.Hour
			rec, sub, logs := newWrittenSubscription(t, src, req)
			draining := make(chan struct{})
			sub.draining = draining
			rec.onEvent = func(index int, event events.Event) {
				src.stream.tracePoint("frame:" + event.ID)
				if index == 1 {
					close(draining)
				}
			}
			outcome := startSubscriptionRun(sub, context.Background())
			result := waitSubscription(t, outcome)
			if result.refused != nil || result.cause != nil {
				t.Fatalf("run returned (%v, %v)", result.refused, result.cause)
			}
			calls := src.stream.writtenCalls()
			if len(calls) != 1 {
				t.Fatalf("Written was called %d times, want 1; trace %v", len(calls), src.stream.traceSnapshot())
			}
			if !reflect.DeepEqual(calls[0].events, []events.Event{evs[0]}) {
				t.Errorf("Written received %+v, want only %v", calls[0].events, evs[0])
			}
			requireFrames(t, rec, "active", "event", "end")
			trace := src.stream.traceSnapshot()
			written, closeAt := traceIndex(trace, "written"), traceIndex(trace, "close")
			if written < 0 || closeAt < 0 || written > closeAt {
				t.Errorf("Written is at %d and Close at %d; trace %v", written, closeAt, trace)
			}
			if got := src.closeCount(); got != 1 {
				t.Errorf("Close was called %d times, want 1", got)
			}
			ended := findSubscriptionLog(t, logs, "mcp: an event subscription has ended", "INFO")
			if ended["reason"] != "drained" || logAttrInt(t, ended, "sent") != 1 {
				t.Errorf("the ended record is %v, want drained with sent=1", ended)
			}
		})
	})

	t.Run("due guard refusal", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			const guardEvery = 10 * time.Second
			now := time.Now()
			evs := makePageEvents("e", 3, now)
			src := newWrittenSource()
			src.setReadFunc(func(_ context.Context, _ string, _ time.Time) (events.Page, error) {
				return events.Page{Events: evs, Cursor: "3"}, nil
			})
			req := subscriptionRequest(t, pointer("0"))
			req.heartbeat = time.Hour
			rec, sub, logs := newWrittenSubscription(t, src, req)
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
				return verdict{refusal: &jsonrpc.Error{
					Code: eventsclient.CodeForbidden, Message: "revoked",
				}}, nil
			}
			rec.onEvent = func(index int, event events.Event) {
				src.stream.tracePoint("frame:" + event.ID)
				if index == 1 {
					time.Sleep(guardEvery)
				}
			}
			outcome := startSubscriptionRun(sub, context.Background())
			result := waitSubscription(t, outcome)
			if result.refused != nil || result.cause != nil {
				t.Fatalf("run returned (%v, %v)", result.refused, result.cause)
			}
			calls := src.stream.writtenCalls()
			if len(calls) != 1 {
				t.Fatalf("Written was called %d times, want 1; trace %v", len(calls), src.stream.traceSnapshot())
			}
			if !reflect.DeepEqual(calls[0].events, []events.Event{evs[0]}) {
				t.Errorf("Written received %+v, want only %v", calls[0].events, evs[0])
			}
			frames := requireFrames(t, rec, "active", "event", "terminated", "end")
			if frames[2].reason == nil || frames[2].reason.Code != eventsclient.CodeForbidden {
				t.Errorf("the terminated reason is %v, want code %d", frames[2].reason, eventsclient.CodeForbidden)
			}
			trace := src.stream.traceSnapshot()
			written, closeAt := traceIndex(trace, "written"), traceIndex(trace, "close")
			if written < 0 || closeAt < 0 || written > closeAt {
				t.Errorf("Written is at %d and Close at %d; trace %v", written, closeAt, trace)
			}
			mu.Lock()
			ran := guardCalls
			mu.Unlock()
			if ran != 2 {
				t.Errorf("the guard ran %d times, want 2", ran)
			}
			if got := src.closeCount(); got != 1 {
				t.Errorf("Close was called %d times, want 1", got)
			}
			ended := findSubscriptionLog(t, logs, "mcp: an event subscription has ended", "INFO")
			if ended["reason"] != "access_lost" {
				t.Errorf("the ended reason is %v, want access_lost", ended["reason"])
			}
		})
	})
}

// TestSubscriptionWrittenContext checks that Written gets the subscription's
// context values, a deadline, survives the client leaving and ends at the
// per-call limit or five seconds after the drain signal.
func TestSubscriptionWrittenContext(t *testing.T) {
	t.Run("carries the subscription values and ends at the per-call limit", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			now := time.Now()
			evs := makePageEvents("e", 2, now)
			src := newWrittenSource()
			src.setReadFunc(func(_ context.Context, _ string, _ time.Time) (events.Page, error) {
				return events.Page{Events: evs, Cursor: "2"}, nil
			})
			req := subscriptionRequest(t, pointer("0"))
			req.heartbeat = time.Hour
			rec, sub, logs := newWrittenSubscription(t, src, req)
			type observation struct{ elapsed time.Duration }
			observed := make(chan observation, 1)
			src.stream.onWritten = func(ctx context.Context, _ []events.Event) {
				started := time.Now()
				<-ctx.Done()
				observed <- observation{elapsed: time.Since(started)}
			}
			root := context.WithValue(context.Background(), writtenTestKey{}, "from-open")
			runCtx, cancelClient := context.WithCancel(root)
			defer cancelClient()
			rec.onEvent = func(index int, _ events.Event) {
				if index == 1 {
					cancelClient()
				}
			}
			outcome := startSubscriptionRunOnly(sub, runCtx)
			result := waitSubscription(t, outcome)
			if result.refused != nil || result.cause != nil {
				t.Fatalf("run returned (%v, %v)", result.refused, result.cause)
			}
			synctest.Wait()
			calls := src.stream.writtenCalls()
			if len(calls) != 1 {
				sub.release()
				t.Fatalf("Written was called %d times, want 1", len(calls))
			}
			callCtx := calls[0].ctx
			if got := callCtx.Value(writtenTestKey{}); got != "from-open" {
				t.Errorf("Written's context holds %v, want the value from Open's context", got)
			}
			deadline, ok := callCtx.Deadline()
			if !ok {
				t.Fatal("Written's context has no deadline")
			}
			if left := time.Until(deadline); left != eventSourceCallLimit {
				t.Errorf("Written's context deadline is %v away, want %v", left, eventSourceCallLimit)
			}
			if callCtx.Err() != nil {
				t.Errorf("Written's context ended before the report: %v", callCtx.Err())
			}
			select {
			case <-callCtx.Done():
				t.Error("Written's context was already done when the client had left")
			default:
			}
			ended := findSubscriptionLog(t, logs, "mcp: an event subscription has ended", "INFO")
			if ended["reason"] != "disconnected" {
				t.Errorf("the ended reason is %v, want disconnected", ended["reason"])
			}
			time.Sleep(eventSourceCallLimit)
			obs := <-observed
			if obs.elapsed != eventSourceCallLimit {
				t.Errorf("Written's context ended %v after the call, want %v", obs.elapsed, eventSourceCallLimit)
			}
			sub.release()
			if got := src.closeCount(); got != 1 {
				t.Errorf("Close was called %d times, want 1", got)
			}
		})
	})

	t.Run("ends five seconds after the drain signal", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			now := time.Now()
			evs := makePageEvents("e", 2, now)
			src := newWrittenSource()
			src.setReadFunc(func(_ context.Context, _ string, _ time.Time) (events.Page, error) {
				return events.Page{Events: evs, Cursor: "2"}, nil
			})
			req := subscriptionRequest(t, pointer("0"))
			req.heartbeat = time.Hour
			rec, sub, logs := newWrittenSubscription(t, src, req)
			draining := make(chan struct{})
			sub.draining = draining
			type observation struct{ elapsed time.Duration }
			observed := make(chan observation, 1)
			src.stream.onWritten = func(ctx context.Context, _ []events.Event) {
				started := time.Now()
				<-ctx.Done()
				observed <- observation{elapsed: time.Since(started)}
			}
			rec.onEvent = func(index int, _ events.Event) {
				if index == 1 {
					close(draining)
				}
			}
			outcome := startSubscriptionRunOnly(sub, context.Background())
			result := waitSubscription(t, outcome)
			if result.refused != nil || result.cause != nil {
				t.Fatalf("run returned (%v, %v)", result.refused, result.cause)
			}
			synctest.Wait()
			calls := src.stream.writtenCalls()
			if len(calls) != 1 {
				sub.release()
				t.Fatalf("Written was called %d times, want 1", len(calls))
			}
			if _, ok := calls[0].ctx.Deadline(); !ok {
				t.Error("Written's context has no deadline")
			}
			time.Sleep(streamDrainWriteTimeout)
			obs := <-observed
			if obs.elapsed != streamDrainWriteTimeout {
				t.Errorf("Written's context ended %v after the drain, want %v", obs.elapsed, streamDrainWriteTimeout)
			}
			sub.release()
			ended := findSubscriptionLog(t, logs, "mcp: an event subscription has ended", "INFO")
			if ended["reason"] != "drained" {
				t.Errorf("the ended reason is %v, want drained", ended["reason"])
			}
		})
	})

	t.Run("ends five seconds after a drain signal that arrives during the call", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			now := time.Now()
			evs := makePageEvents("e", 2, now)
			src := newWrittenSource()
			src.setReadFunc(func(_ context.Context, _ string, _ time.Time) (events.Page, error) {
				return events.Page{Events: evs, Cursor: "2"}, nil
			})
			req := subscriptionRequest(t, pointer("0"))
			req.heartbeat = time.Hour
			_, sub, logs := newWrittenSubscription(t, src, req)
			draining := make(chan struct{})
			sub.draining = draining
			started := make(chan struct{})
			drainTimes := make(chan time.Time, 1)
			observed := make(chan time.Duration, 1)
			src.stream.onWritten = func(ctx context.Context, _ []events.Event) {
				close(started)
				<-ctx.Done()
				observed <- time.Since(<-drainTimes)
			}
			outcome := startSubscriptionRunOnly(sub, context.Background())
			select {
			case <-started:
			case res := <-outcome:
				t.Fatalf("the subscription ended before Written ran: refused=%v cause=%v",
					res.refused, res.cause)
			}
			synctest.Wait()
			time.Sleep(2 * time.Second)
			drainTimes <- time.Now()
			close(draining)
			result := waitSubscription(t, outcome)
			if result.refused != nil || result.cause != nil {
				t.Fatalf("run returned (%v, %v)", result.refused, result.cause)
			}
			elapsed := <-observed
			if elapsed != streamDrainWriteTimeout {
				t.Errorf("Written's context ended %v after the drain signal, want %v",
					elapsed, streamDrainWriteTimeout)
			}
			sub.release()
			ended := findSubscriptionLog(t, logs, "mcp: an event subscription has ended", "INFO")
			if ended["reason"] != "drained" {
				t.Errorf("the ended reason is %v, want drained", ended["reason"])
			}
		})
	})
}

// TestSubscriptionWrittenPanic checks that a panic in Written is logged and the
// subscription keeps reading and writing.
func TestSubscriptionWrittenPanic(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		now := time.Now()
		evs := makePageEvents("e", 2, now)
		src := newWrittenSource()
		reads := 0
		src.setReadFunc(func(_ context.Context, _ string, _ time.Time) (events.Page, error) {
			reads++
			switch reads {
			case 1:
				return events.Page{Events: []events.Event{evs[0]}, Cursor: "1", More: true}, nil
			case 2:
				return events.Page{Events: []events.Event{evs[1]}, Cursor: "2", More: true}, nil
			default:
				return events.Page{}, events.ErrEnded
			}
		})
		req := subscriptionRequest(t, pointer("0"))
		req.heartbeat = time.Hour
		rec, sub, logs := newWrittenSubscription(t, src, req)
		rec.onEvent = func(_ int, event events.Event) {
			src.stream.tracePoint("frame:" + event.ID)
		}
		src.stream.onWritten = func(context.Context, []events.Event) {
			panic("the write report panicked")
		}
		outcome := startSubscriptionRun(sub, context.Background())
		result := waitSubscription(t, outcome)
		if result.refused != nil || result.cause != nil {
			t.Fatalf("run returned (%v, %v)", result.refused, result.cause)
		}
		calls := src.stream.writtenCalls()
		if len(calls) != 2 {
			t.Fatalf("Written was called %d times, want 2", len(calls))
		}
		if got, want := successfulEventIDs(rec), []string{"e1", "e2"}; !reflect.DeepEqual(got, want) {
			t.Errorf("the event frames wrote %v, want %v", got, want)
		}
		requireFrames(t, rec, "active", "event", "event", "terminated", "end")
		sourceCallsRequirePanicLog(t, logs)
		trace := src.stream.traceSnapshot()
		firstWritten := traceIndex(trace, "written")
		e2Frame := traceIndex(trace, "frame:e2")
		if firstWritten < 0 || e2Frame < 0 || e2Frame <= firstWritten {
			t.Errorf("the second event frame is at %d and the first report at %d; trace %v",
				e2Frame, firstWritten, trace)
		}
	})
}

// TestSubscriptionWrittenSerialized checks that a report never overlaps another
// stream call and that the next read waits for it to return.
func TestSubscriptionWrittenSerialized(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		now := time.Now()
		evs := makePageEvents("e", 2, now)
		src := newWrittenSource()
		reads := 0
		src.setReadFunc(func(_ context.Context, _ string, _ time.Time) (events.Page, error) {
			reads++
			switch reads {
			case 1:
				return events.Page{Events: []events.Event{evs[0]}, Cursor: "1", More: true}, nil
			case 2:
				return events.Page{Events: []events.Event{evs[1]}, Cursor: "2", More: true}, nil
			default:
				return events.Page{}, events.ErrEnded
			}
		})
		req := subscriptionRequest(t, pointer("0"))
		req.heartbeat = time.Hour
		rec, sub, _ := newWrittenSubscription(t, src, req)
		rec.onEvent = func(_ int, event events.Event) {
			src.stream.tracePoint("frame:" + event.ID)
		}
		writtenStarted := make(chan struct{})
		releaseWritten := make(chan struct{})
		var mu sync.Mutex
		reportCalls := 0
		src.stream.onWritten = func(context.Context, []events.Event) {
			mu.Lock()
			reportCalls++
			call := reportCalls
			mu.Unlock()
			if call == 1 {
				close(writtenStarted)
				<-releaseWritten
			}
		}
		outcome := startSubscriptionRun(sub, context.Background())
		select {
		case <-writtenStarted:
		case res := <-outcome:
			t.Fatalf("the subscription ended before Written ran: refused=%v cause=%v", res.refused, res.cause)
		}
		synctest.Wait()
		if got := traceCount(src.stream.traceSnapshot(), "read"); got != 1 {
			t.Errorf("Read was called %d times while the first Written was running, want 1", got)
		}
		if overlap := src.stream.overlapDescription(); overlap != "" {
			t.Errorf("stream methods overlapped: %s", overlap)
		}
		close(releaseWritten)
		result := waitSubscription(t, outcome)
		if result.refused != nil || result.cause != nil {
			t.Fatalf("run returned (%v, %v)", result.refused, result.cause)
		}
		if overlap := src.stream.overlapDescription(); overlap != "" {
			t.Errorf("stream methods overlapped: %s", overlap)
		}
		calls := src.stream.writtenCalls()
		if len(calls) != 2 {
			t.Fatalf("Written was called %d times, want 2; trace %v", len(calls), src.stream.traceSnapshot())
		}
		if !reflect.DeepEqual(calls[0].events, []events.Event{evs[0]}) {
			t.Errorf("the first Written received %+v, want %v", calls[0].events, evs[0])
		}
		if !reflect.DeepEqual(calls[1].events, []events.Event{evs[1]}) {
			t.Errorf("the second Written received %+v, want %v", calls[1].events, evs[1])
		}
		trace := src.stream.traceSnapshot()
		firstWritten := traceIndex(trace, "written")
		secondRead := -1
		seeRead := 0
		for i, entry := range trace {
			if entry == "read" {
				seeRead++
				if seeRead == 2 {
					secondRead = i
					break
				}
			}
		}
		if firstWritten < 0 || secondRead < 0 || firstWritten > secondRead {
			t.Errorf("the first report is at %d and the second read at %d; trace %v",
				firstWritten, secondRead, trace)
		}
	})
}

// TestSubscriptionWrittenNextReadKeepsItsFullLimit checks that a Read queued
// behind Written receives its own 30-second limit after Written returns.
func TestSubscriptionWrittenNextReadKeepsItsFullLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		at := time.Now()
		src := newWrittenSource(makePageEvents("e", 2, at)...)
		src.setPageSize(1)
		var mu sync.Mutex
		var remaining []time.Duration
		src.setReadFunc(func(ctx context.Context, after string, notBefore time.Time) (events.Page, error) {
			deadline, _ := ctx.Deadline()
			mu.Lock()
			remaining = append(remaining, time.Until(deadline))
			mu.Unlock()
			return src.defaultRead(after, notBefore)
		})
		src.stream.onWritten = func(context.Context, []events.Event) {
			time.Sleep(25 * time.Second)
		}
		req := subscriptionRequest(t, pointer("0"))
		req.heartbeat = 40 * time.Second
		_, sub, _ := newWrittenSubscription(t, src, req)
		ctx, cancel := context.WithCancel(context.Background())
		outcome := startSubscriptionRun(sub, ctx)
		synctest.Wait()
		time.Sleep(26 * time.Second)
		synctest.Wait()
		mu.Lock()
		got := append([]time.Duration(nil), remaining...)
		mu.Unlock()
		if len(got) < 2 {
			t.Errorf("Read ran %d times, want at least 2", len(got))
		} else if got[1] != eventSourceCallLimit {
			t.Errorf("the read after Written had %v of its limit left, want %v",
				got[1], eventSourceCallLimit)
		}
		cancel()
		result := waitSubscription(t, outcome)
		if result.refused != nil || result.cause != nil {
			t.Errorf("run returned (%v, %v)", result.refused, result.cause)
		}
	})
}

// TestSubscriptionWrittenAtItsLimitDoesNotFailNextRead checks that a Written
// call that runs to its own limit still leaves the next Read its full limit.
func TestSubscriptionWrittenAtItsLimitDoesNotFailNextRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		at := time.Now()
		src := newWrittenSource(makePageEvents("e", 2, at)...)
		src.setPageSize(1)
		src.stream.onWritten = func(ctx context.Context, _ []events.Event) {
			<-ctx.Done()
		}
		req := subscriptionRequest(t, pointer("0"))
		req.heartbeat = 40 * time.Second
		rec, sub, _ := newWrittenSubscription(t, src, req)
		ctx, cancel := context.WithCancel(context.Background())
		outcome := startSubscriptionRun(sub, ctx)
		synctest.Wait()
		time.Sleep(31 * time.Second)
		synctest.Wait()
		var kinds []string
		for _, call := range rec.snapshot() {
			kinds = append(kinds, call.kind)
		}
		for _, kind := range kinds {
			if kind == "failed" {
				t.Errorf("a Written within its own limit made the next Read fail: %v", kinds)
				break
			}
		}
		if got, want := successfulEventIDs(rec), []string{"e1", "e2"}; !reflect.DeepEqual(got, want) {
			t.Errorf("the event frames wrote %v, want %v", got, want)
		}
		cancel()
		result := waitSubscription(t, outcome)
		if result.refused != nil || result.cause != nil {
			t.Errorf("run returned (%v, %v)", result.refused, result.cause)
		}
	})
}
