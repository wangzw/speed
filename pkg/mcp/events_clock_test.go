package mcp_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	nethttp "net/http"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"

	"github.com/vislake/speed/pkg/authz"
	"github.com/vislake/speed/pkg/authz/authztest"
	"github.com/vislake/speed/pkg/clock"
	"github.com/vislake/speed/pkg/clock/clocktest"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/mcp/events"
)

const clockEventName = "test.events.clock"

type clockEventStore struct {
	mu sync.Mutex

	openBlock, latestBlock, failNextRead bool
	opens, reads, closes                 int
	notBefores                           []time.Time

	openOnce, latestOnce sync.Once
	openStarted          chan struct{}
	latestStarted        chan struct{}
	changed              chan struct{}
}

func newClockEventStore() *clockEventStore {
	return &clockEventStore{
		openStarted:   make(chan struct{}),
		latestStarted: make(chan struct{}),
		changed:       make(chan struct{}),
	}
}

func (s *clockEventStore) Open(ctx context.Context, _ events.Caller,
	_ json.RawMessage,
) (events.Stream, error) {
	s.mu.Lock()
	s.opens++
	block := s.openBlock
	s.mu.Unlock()
	if block {
		s.openOnce.Do(func() { close(s.openStarted) })
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return s, nil
}

func (s *clockEventStore) Latest(ctx context.Context) (string, error) {
	s.mu.Lock()
	block := s.latestBlock
	s.mu.Unlock()
	if block {
		s.latestOnce.Do(func() { close(s.latestStarted) })
		<-ctx.Done()
		return "", ctx.Err()
	}
	return "0", nil
}

func (s *clockEventStore) Read(ctx context.Context, after string,
	notBefore time.Time,
) (events.Page, error) {
	s.mu.Lock()
	s.reads++
	if !notBefore.IsZero() {
		s.notBefores = append(s.notBefores, notBefore)
	}
	fail := s.failNextRead
	if fail {
		s.failNextRead = false
	}
	s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return events.Page{}, err
	}
	if fail {
		return events.Page{}, errors.New("the read failed")
	}
	return events.Page{Cursor: after}, nil
}

func (s *clockEventStore) recordedNotBefores() []time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]time.Time(nil), s.notBefores...)
}

func (s *clockEventStore) Changed() <-chan struct{} { return s.changed }

func (s *clockEventStore) Close() {
	s.mu.Lock()
	s.closes++
	s.mu.Unlock()
}

func (s *clockEventStore) readCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reads
}

func clockEventModule(source events.Source) core.Module {
	typ := events.Type{
		Name:        clockEventName,
		Title:       "A clocked notice",
		Description: "A notice for the clock tests.",
		Servers:     []string{"agent"},
		Arguments: json.RawMessage(
			`{"type":"object","properties":{"task":{"type":"string"}},"required":["task"]}`),
		Payload: json.RawMessage(`{"type":"object","properties":{"n":{"type":"number"}}}`),
		Guard:   "tasks.get",
	}
	return core.Module{
		Name:      "test.clockevents",
		Requires:  []core.Requirement{{Token: (*events.Registry)(nil), Optional: true}},
		Resources: []any{typ},
		Init: func(_ context.Context, reg *core.Registry, _ any) error {
			registry, err := core.Resolve[events.Registry](reg)
			if err != nil {
				if errors.Is(err, core.ErrMissingProvider) {
					return nil
				}
				return err
			}
			return registry.Register(clockEventName, source)
		},
	}
}

func waitClockDeadline(t *testing.T, manual *clocktest.Manual, want time.Time) {
	t.Helper()
	deadline := time.Now().Add(coretest.Scale(5 * time.Second))
	for {
		got, ok := manual.NextDeadline()
		if ok && got.Equal(want) {
			return
		}
		if !time.Now().Before(deadline) {
			t.Fatalf("timed out waiting for the manual clock's next deadline %v; it is %v (armed %v)",
				want, got, ok)
		}
		runtime.Gosched()
	}
}

func waitClockCondition(t *testing.T, what string, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(coretest.Scale(5 * time.Second))
	for {
		if condition() {
			return
		}
		if !time.Now().Before(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		runtime.Gosched()
	}
}

func waitClockSignal(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(coretest.Scale(5 * time.Second)):
		t.Fatalf("timed out waiting for %s", what)
	}
}

type clockOpeningReply struct {
	status int
	body   string
	err    error
}

func startClockOpening(t *testing.T, ctx context.Context, address, id string) <-chan clockOpeningReply {
	t.Helper()
	req := chainStreamRequest(t, address, "alice", id, clockEventName, chainEventArguments(), nil)
	req = req.WithContext(ctx)
	replies := make(chan clockOpeningReply, 1)
	go func() {
		resp, err := nethttp.DefaultClient.Do(req)
		if err != nil {
			replies <- clockOpeningReply{err: err}
			return
		}
		defer func() { _ = resp.Body.Close() }()
		body, readErr := io.ReadAll(resp.Body)
		replies <- clockOpeningReply{status: resp.StatusCode, body: string(body), err: readErr}
	}()
	return replies
}

func receiveClockOpening(t *testing.T, replies <-chan clockOpeningReply) clockOpeningReply {
	t.Helper()
	select {
	case reply := <-replies:
		return reply
	case <-time.After(coretest.Scale(5 * time.Second)):
		t.Fatal("timed out waiting for the events/stream answer")
		return clockOpeningReply{}
	}
}

func requireClockOpeningLimited(t *testing.T, reply clockOpeningReply, wantMessage string) {
	t.Helper()
	if reply.err != nil {
		t.Fatalf("reading the opening answer: %v", reply.err)
	}
	if reply.status != nethttp.StatusOK {
		t.Fatalf("the opening answered %d: %s", reply.status, reply.body)
	}
	var decoded struct {
		Error *struct {
			Code    int64  `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(reply.body), &decoded); err != nil {
		t.Fatalf("decoding the opening answer %q: %v", reply.body, err)
	}
	if decoded.Error == nil {
		t.Fatalf("the opening answered %q, want a JSON-RPC error", reply.body)
	}
	if decoded.Error.Code != jsonrpc.CodeInternalError {
		t.Errorf("the opening error code is %d, want %d", decoded.Error.Code,
			jsonrpc.CodeInternalError)
	}
	if decoded.Error.Message != wantMessage {
		t.Errorf("the opening error message is %q, want %q", decoded.Error.Message, wantMessage)
	}
}

func clockResumeRequest(t *testing.T, address, token, id, name, cursor string,
	maxAgeMs int,
) *nethttp.Request {
	t.Helper()
	body, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": id, "method": "events/stream",
		"params": map[string]any{
			"_meta": map[string]any{
				"io.modelcontextprotocol/protocolVersion":    "2026-07-28",
				"io.modelcontextprotocol/clientCapabilities": map[string]any{},
				"io.modelcontextprotocol/clientInfo":         map[string]any{"name": "test", "version": "1"},
			},
			"name":        name,
			"arguments":   chainEventArguments(),
			"cursor":      cursor,
			"maxAgeMs":    maxAgeMs,
			"heartbeatMs": 60000,
		},
	})
	if err != nil {
		t.Fatalf("encoding the events/stream request: %v", err)
	}
	req, err := nethttp.NewRequest(nethttp.MethodPost, "http://"+address+agentURL,
		strings.NewReader(string(body)))
	if err != nil {
		t.Fatalf("building the events/stream request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Mcp-Protocol-Version", "2026-07-28")
	req.Header.Set("Mcp-Method", "events/stream")
	req.Header.Set("Mcp-Name", name)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	return req
}

// TestSubscriptionOpeningTimeLowerBoundFollowsTheClock checks that a resume's
// maxAge floor is computed from the manual clock's opening instant.
func TestSubscriptionOpeningTimeLowerBoundFollowsTheClock(t *testing.T) {
	starts := []struct {
		name  string
		start time.Time
	}{
		{name: "manual clock far in the past", start: time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)},
		{name: "manual clock far in the future", start: time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC)},
	}
	for _, sc := range starts {
		t.Run(sc.name, func(t *testing.T) {
			manual := clocktest.New(sc.start)
			store := newClockEventStore()
			setup := chainSetup{modules: []core.Module{clockEventModule(store)}, clock: manual}
			assemblyWithSetup(t, setup,
				func(t *testing.T, _ context.Context, _ *core.Registry, _, mcpAddress string,
					_ *syncBuffer,
				) {
					ctx, cancel := context.WithCancel(t.Context())
					defer cancel()
					req := clockResumeRequest(t, mcpAddress, "alice", "lower-bound-1",
						clockEventName, "0", 1000)
					resp, err := nethttp.DefaultClient.Do(req.WithContext(ctx))
					if err != nil {
						t.Fatalf("opening the event stream: %v", err)
					}
					stream := &chainSSE{
						resp:   resp,
						cancel: cancel,
						frames: make(chan chainSSEFrame, 16),
					}
					go stream.read()
					t.Cleanup(stream.Close)
					active := stream.next(t)
					if method := chainFrameMethod(active); method != "notifications/events/active" {
						t.Fatalf("the first frame is %v, want active", active)
					}
					got := store.recordedNotBefores()
					if len(got) == 0 {
						t.Fatal("the source's Read received no lower bound")
					}
					want := sc.start.Add(-time.Second)
					if !got[0].Equal(want) {
						t.Errorf("the opening lower bound is %v, want %v from the manual clock",
							got[0], want)
					}
					stream.Close()
				})
		})
	}
}

// TestSubscriptionHeartbeatFollowsTheClock checks that an open subscription
// writes no heartbeat until the manual clock reaches the heartbeat interval.
func TestSubscriptionHeartbeatFollowsTheClock(t *testing.T) {
	start := time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)
	manual := clocktest.New(start)
	store := newClockEventStore()
	setup := chainSetup{modules: []core.Module{clockEventModule(store)}, clock: manual}
	assemblyWithSetup(t, setup,
		func(t *testing.T, _ context.Context, _ *core.Registry, _, mcpAddress string,
			_ *syncBuffer,
		) {
			stream := openChainSSE(t, mcpAddress, "alice", "heartbeat-1", clockEventName,
				chainEventArguments(), nil, 10000)
			active := stream.next(t)
			if method := chainFrameMethod(active); method != "notifications/events/active" {
				t.Fatalf("the first frame is %v, want active", active)
			}
			waitClockDeadline(t, manual, start.Add(10*time.Second))
			select {
			case frame := <-stream.frames:
				t.Fatalf("the stream wrote %v before the clock advanced", frame.message)
			default:
			}
			manual.Advance(10 * time.Second)
			beat := stream.next(t)
			if method := chainFrameMethod(beat); method != "notifications/events/heartbeat" {
				t.Errorf("the frame after advancing the clock is %v, want a heartbeat", beat)
			}
			stream.Close()
		})
}

// TestSubscriptionGuardFollowsTheClock checks that an open subscription runs
// the guard again only after the manual clock passes five minutes.
func TestSubscriptionGuardFollowsTheClock(t *testing.T) {
	start := time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)
	manual := clocktest.New(start)
	store := newClockEventStore()
	enforcer := authztest.NewEnforcer()
	enforcer.Answer(func(q authz.Query) bool { return q.Action == "read" })
	setup := chainSetup{
		modules:  []core.Module{clockEventModule(store)},
		enforcer: enforcer,
		clock:    manual,
	}
	assemblyWithSetup(t, setup,
		func(t *testing.T, _ context.Context, _ *core.Registry, _, mcpAddress string,
			_ *syncBuffer,
		) {
			stream := openChainSSE(t, mcpAddress, "alice", "guard-clock-1", clockEventName,
				chainEventArguments(), nil, 10000)
			active := stream.next(t)
			if method := chainFrameMethod(active); method != "notifications/events/active" {
				t.Fatalf("the first frame is %v, want active", active)
			}
			if got := len(enforcer.Asked()); got != 1 {
				t.Fatalf("the guard ran %d times at opening, want 1", got)
			}
			waitClockDeadline(t, manual, start.Add(10*time.Second))
			manual.Advance(5*time.Minute - time.Second)
			beat := stream.next(t)
			if method := chainFrameMethod(beat); method != "notifications/events/heartbeat" {
				t.Fatalf("the frame after advancing is %v, want a heartbeat", beat)
			}
			waitClockDeadline(t, manual, start.Add(5*time.Minute))
			if got := len(enforcer.Asked()); got != 1 {
				t.Fatalf("the guard ran %d times before five minutes had passed", got)
			}
			manual.Advance(time.Second)
			waitClockCondition(t, "the guard to run again", func() bool {
				return len(enforcer.Asked()) >= 2
			})
			stream.Close()
		})
}

// TestSubscriptionReadRetryFollowsTheClock checks that after a failed read the
// next read starts only when the manual clock reaches the retry delay.
func TestSubscriptionReadRetryFollowsTheClock(t *testing.T) {
	start := time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)
	manual := clocktest.New(start)
	store := newClockEventStore()
	store.failNextRead = true
	setup := chainSetup{modules: []core.Module{clockEventModule(store)}, clock: manual}
	assemblyWithSetup(t, setup,
		func(t *testing.T, _ context.Context, _ *core.Registry, _, mcpAddress string,
			_ *syncBuffer,
		) {
			stream := openChainSSE(t, mcpAddress, "alice", "retry-clock-1", clockEventName,
				chainEventArguments(), nil)
			active := stream.next(t)
			if method := chainFrameMethod(active); method != "notifications/events/active" {
				t.Fatalf("the first frame is %v, want active", active)
			}
			failed := stream.next(t)
			if method := chainFrameMethod(failed); method != "notifications/events/error" {
				t.Fatalf("the frame after the failed read is %v, want an error", failed)
			}
			waitClockDeadline(t, manual, start.Add(time.Second))
			if got := store.readCount(); got != 1 {
				t.Fatalf("the source was read %d times before the retry became due, want 1", got)
			}
			manual.Advance(time.Second)
			waitClockCondition(t, "the retried read", func() bool {
				return store.readCount() >= 2
			})
			stream.Close()
		})
}

// TestSubscriptionOpeningLimitsFollowTheClock checks that the source call
// limit and the opening limit end an opening only when the manual clock
// advances past them.
func TestSubscriptionOpeningLimitsFollowTheClock(t *testing.T) {
	start := time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)

	t.Run("a Latest that never returns ends at its call limit", func(t *testing.T) {
		manual := clocktest.New(start)
		store := newClockEventStore()
		store.latestBlock = true
		setup := chainSetup{modules: []core.Module{clockEventModule(store)}, clock: manual}
		assemblyWithSetup(t, setup,
			func(t *testing.T, _ context.Context, _ *core.Registry, _, mcpAddress string,
				_ *syncBuffer,
			) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				replies := startClockOpening(t, ctx, mcpAddress, "latest-limit-1")
				waitClockSignal(t, store.latestStarted, "the source's Latest call")
				waitClockDeadline(t, manual, start.Add(30*time.Second))
				select {
				case reply := <-replies:
					t.Fatalf("the opening ended before the clock advanced: %+v", reply)
				default:
				}
				manual.Advance(30 * time.Second)
				reply := receiveClockOpening(t, replies)
				requireClockOpeningLimited(t, reply,
					"the event source could not report its latest position")
			})
	})

	t.Run("an Open that never returns ends at the opening limit", func(t *testing.T) {
		manual := clocktest.New(start)
		store := newClockEventStore()
		store.openBlock = true
		setup := chainSetup{modules: []core.Module{clockEventModule(store)}, clock: manual}
		assemblyWithSetup(t, setup,
			func(t *testing.T, _ context.Context, _ *core.Registry, _, mcpAddress string,
				_ *syncBuffer,
			) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				replies := startClockOpening(t, ctx, mcpAddress, "open-limit-1")
				waitClockSignal(t, store.openStarted, "the source's Open call")
				waitClockDeadline(t, manual, start.Add(60*time.Second))
				manual.Advance(59 * time.Second)
				select {
				case reply := <-replies:
					t.Fatalf("the opening ended before sixty seconds: %+v", reply)
				default:
				}
				manual.Advance(time.Second)
				reply := receiveClockOpening(t, replies)
				requireClockOpeningLimited(t, reply,
					"the event subscription could not be opened")
			})
	})
}

type loopClock struct {
	*clocktest.Manual
	mu        sync.Mutex
	afterNow  func()
	armWhen   func(time.Duration) bool
	beforeArm func()
}

func (c *loopClock) setAfterNow(f func()) {
	c.mu.Lock()
	c.afterNow = f
	c.mu.Unlock()
}

func (c *loopClock) setBeforeArm(when func(time.Duration) bool, f func()) {
	c.mu.Lock()
	c.armWhen = when
	c.beforeArm = f
	c.mu.Unlock()
}

func (c *loopClock) Now() time.Time {
	now := c.Manual.Now()
	c.mu.Lock()
	f := c.afterNow
	c.afterNow = nil
	c.mu.Unlock()
	if f != nil {
		f()
	}
	return now
}

func (c *loopClock) takeArm(d time.Duration) func() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.beforeArm != nil && c.armWhen(d) {
		f := c.beforeArm
		c.beforeArm = nil
		return f
	}
	return nil
}

func (c *loopClock) NewTimer(d time.Duration) clock.Timer {
	if f := c.takeArm(d); f != nil {
		f()
	}
	return &loopTimer{c: c, inner: c.Manual.NewTimer(d)}
}

type loopTimer struct {
	c     *loopClock
	inner clock.Timer
}

func (t *loopTimer) C() <-chan time.Time { return t.inner.C() }

func (t *loopTimer) Stop() bool { return t.inner.Stop() }

func (t *loopTimer) Reset(d time.Duration) bool {
	if f := t.c.takeArm(d); f != nil {
		f()
	}
	return t.inner.Reset(d)
}

// TestSubscriptionHeartbeatAfterAdvanceDuringLoopRead checks that an advance
// right after the loop reads the clock still lets the heartbeat it makes due
// be written.
func TestSubscriptionHeartbeatAfterAdvanceDuringLoopRead(t *testing.T) {
	start := time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)
	manual := clocktest.New(start)
	lc := &loopClock{Manual: manual}
	store := newClockEventStore()
	setup := chainSetup{modules: []core.Module{clockEventModule(store)}, clock: lc}
	assemblyWithSetup(t, setup,
		func(t *testing.T, _ context.Context, _ *core.Registry, _, mcpAddress string,
			_ *syncBuffer,
		) {
			stream := openChainSSE(t, mcpAddress, "alice", "advance-after-read-1", clockEventName,
				chainEventArguments(), nil, 10000)
			active := stream.next(t)
			if method := chainFrameMethod(active); method != "notifications/events/active" {
				t.Fatalf("the first frame is %v, want active", active)
			}
			waitClockDeadline(t, manual, start.Add(10*time.Second))
			waitClockCondition(t, "the first read", func() bool { return store.readCount() >= 1 })
			time.Sleep(coretest.Scale(200 * time.Millisecond))
			lc.setAfterNow(func() { manual.Advance(10 * time.Second) })
			close(store.changed)
			beat := stream.next(t)
			if method := chainFrameMethod(beat); method != "notifications/events/heartbeat" {
				t.Fatalf("the frame after the advance is %v, want a heartbeat", beat)
			}
			stream.Close()
		})
}

// TestSubscriptionReadRetryAfterAdvanceDuringLoopArming checks that an advance
// between the loop's clock reading and its arming of the retry timer still
// starts the retry at the retry deadline.
func TestSubscriptionReadRetryAfterAdvanceDuringLoopArming(t *testing.T) {
	start := time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)
	manual := clocktest.New(start)
	lc := &loopClock{Manual: manual}
	lc.setBeforeArm(func(d time.Duration) bool { return d == time.Second },
		func() { manual.Advance(time.Second) })
	store := newClockEventStore()
	store.failNextRead = true
	setup := chainSetup{modules: []core.Module{clockEventModule(store)}, clock: lc}
	assemblyWithSetup(t, setup,
		func(t *testing.T, _ context.Context, _ *core.Registry, _, mcpAddress string,
			_ *syncBuffer,
		) {
			stream := openChainSSE(t, mcpAddress, "alice", "advance-before-arm-1", clockEventName,
				chainEventArguments(), nil)
			active := stream.next(t)
			if method := chainFrameMethod(active); method != "notifications/events/active" {
				t.Fatalf("the first frame is %v, want active", active)
			}
			failed := stream.next(t)
			if method := chainFrameMethod(failed); method != "notifications/events/error" {
				t.Fatalf("the frame after the failed read is %v, want an error", failed)
			}
			waitClockCondition(t, "the retried read", func() bool {
				return store.readCount() >= 2
			})
			stream.Close()
		})
}
