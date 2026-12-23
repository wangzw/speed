package mcp_test

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	nethttp "net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authz"
	"github.com/vislake/speed/pkg/authz/authztest"
	"github.com/vislake/speed/pkg/core"
	speedhttp "github.com/vislake/speed/pkg/http"
	"github.com/vislake/speed/pkg/mcp"
	"github.com/vislake/speed/pkg/mcp/events"
)

const chainEventName = "test.events.notice"

type chainStoreEvent struct {
	id      string
	at      time.Time
	payload map[string]any
}

// chainEventStore is a small persistent store: positions are event indexes, a
// stream reads events after a position, and the store outlives an assembly.
type chainEventStore struct {
	mu        sync.Mutex
	events    []chainStoreEvent
	pageSize  int
	changed   chan struct{}
	opens     int
	closes    int
	callers   []events.Caller
	arguments []json.RawMessage
}

func newChainEventStore() *chainEventStore {
	return &chainEventStore{changed: make(chan struct{})}
}

func (s *chainEventStore) add(id string, payload map[string]any) {
	s.mu.Lock()
	s.events = append(s.events, chainStoreEvent{id: id, at: time.Now(), payload: payload})
	close(s.changed)
	s.changed = make(chan struct{})
	s.mu.Unlock()
}

func (s *chainEventStore) Open(_ context.Context, caller events.Caller,
	arguments json.RawMessage,
) (events.Stream, error) {
	s.mu.Lock()
	s.opens++
	s.callers = append(s.callers, caller)
	s.arguments = append(s.arguments, append(json.RawMessage(nil), arguments...))
	s.mu.Unlock()
	return s, nil
}

func (s *chainEventStore) Latest(ctx context.Context) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return strconv.Itoa(len(s.events)), nil
}

func (s *chainEventStore) Read(ctx context.Context, after string, notBefore time.Time) (events.Page, error) {
	if err := ctx.Err(); err != nil {
		return events.Page{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	start, err := strconv.Atoi(after)
	unknown := err != nil || start < 0 || start > len(s.events)
	if unknown {
		start = 0
	}
	position := start
	for position < len(s.events) && !notBefore.IsZero() && s.events[position].at.Before(notBefore) {
		position++
	}
	if unknown || position != start {
		return events.Page{Cursor: strconv.Itoa(position), Truncated: true}, nil
	}
	var out []events.Event
	for position < len(s.events) && (s.pageSize == 0 || len(out) < s.pageSize) {
		item := s.events[position]
		position++
		out = append(out, events.Event{
			ID: item.id, Cursor: strconv.Itoa(position), Time: item.at, Payload: item.payload,
		})
	}
	more := position < len(s.events)
	if len(out) == 0 {
		return events.Page{Cursor: strconv.Itoa(position), More: more}, nil
	}
	return events.Page{Events: out, Cursor: strconv.Itoa(position), More: more}, nil
}

func (s *chainEventStore) Changed() <-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.changed
}

func (s *chainEventStore) Close() {
	s.mu.Lock()
	s.closes++
	s.mu.Unlock()
}

func (s *chainEventStore) openCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.opens
}

func (s *chainEventStore) closeCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closes
}

func (s *chainEventStore) lastCaller() events.Caller {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.callers) == 0 {
		return events.Caller{}
	}
	return s.callers[len(s.callers)-1]
}

func (s *chainEventStore) lastArguments() json.RawMessage {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.arguments) == 0 {
		return nil
	}
	return append(json.RawMessage(nil), s.arguments[len(s.arguments)-1]...)
}

func chainEventModule(store *chainEventStore) core.Module {
	typ := events.Type{
		Name:        chainEventName,
		Title:       "A notice",
		Description: "A notice for the caller.",
		Servers:     []string{"agent"},
		Arguments: json.RawMessage(
			`{"type":"object","properties":{"task":{"type":"string"}},"required":["task"]}`),
		Payload: json.RawMessage(`{"type":"object","properties":{"n":{"type":"number"}}}`),
		Guard:   "tasks.get",
	}
	return core.Module{
		Name:      "test.events",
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
			return registry.Register(chainEventName, store)
		},
	}
}

type chainVerifier struct {
	mu   sync.Mutex
	deny bool
}

func (v *chainVerifier) Name() string { return "stub" }

func (v *chainVerifier) Accepts() authn.Accepts {
	return authn.Accepts{Schemes: []string{"bearer"}}
}

func (v *chainVerifier) Verify(_ context.Context, c authn.Credential) authn.Verdict {
	v.mu.Lock()
	deny := v.deny
	v.mu.Unlock()
	if deny {
		return authn.Denied(nil)
	}
	var bound string
	switch c.Value {
	case "alice":
		bound = "acme"
	case "bob-globex":
		bound = "globex"
	default:
		return authn.Denied(nil)
	}
	account := authn.AccountID("alice")
	if c.Value == "bob-globex" {
		account = "bob"
	}
	return authn.Authenticated(authn.Principal{
		Account:     account,
		Methods:     []authn.Method{authn.MethodPassword},
		Assurance:   authn.AssuranceSingle,
		AuthTime:    time.Now(),
		BoundTenant: bound,
	})
}

func (v *chainVerifier) setDeny(deny bool) {
	v.mu.Lock()
	v.deny = deny
	v.mu.Unlock()
}

func chainStreamRequest(t *testing.T, address, token, id, name string,
	arguments map[string]any, cursor *string, heartbeatMs ...int,
) *nethttp.Request {
	t.Helper()
	params := map[string]any{
		"_meta": map[string]any{
			"io.modelcontextprotocol/protocolVersion":    "2026-07-28",
			"io.modelcontextprotocol/clientCapabilities": map[string]any{},
			"io.modelcontextprotocol/clientInfo":         map[string]any{"name": "test", "version": "1"},
		},
		"name":      name,
		"arguments": arguments,
	}
	if cursor != nil {
		params["cursor"] = *cursor
	}
	if len(heartbeatMs) > 0 {
		params["heartbeatMs"] = heartbeatMs[0]
	}
	body, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": id, "method": "events/stream", "params": params,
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

type chainSSEFrame struct {
	message map[string]any
	err     error
}

type chainSSE struct {
	resp      *nethttp.Response
	cancel    context.CancelFunc
	frames    chan chainSSEFrame
	closeOnce sync.Once
}

func openChainSSE(t *testing.T, address, token, id, name string, arguments map[string]any,
	cursor *string, heartbeatMs ...int,
) *chainSSE {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	req := chainStreamRequest(t, address, token, id, name, arguments, cursor, heartbeatMs...)
	req = req.WithContext(ctx)
	resp, err := nethttp.DefaultClient.Do(req)
	if err != nil {
		cancel()
		t.Fatalf("opening the event stream: %v", err)
	}
	if resp.StatusCode != nethttp.StatusOK {
		payload, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		cancel()
		t.Fatalf("the event stream answered %d: %s", resp.StatusCode, payload)
	}
	stream := &chainSSE{
		resp:   resp,
		cancel: cancel,
		frames: make(chan chainSSEFrame, 16),
	}
	go stream.read()
	t.Cleanup(stream.Close)
	return stream
}

func (s *chainSSE) read() {
	defer close(s.frames)
	reader := bufio.NewReader(s.resp.Body)
	for {
		message, err := readChainSSEFrame(reader)
		if err != nil {
			s.frames <- chainSSEFrame{err: err}
			return
		}
		s.frames <- chainSSEFrame{message: message}
	}
}

func readChainSSEFrame(reader *bufio.Reader) (map[string]any, error) {
	var data []string
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return nil, err
		}
		line = strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
		if line == "" {
			if len(data) == 0 {
				continue
			}
			var message map[string]any
			if err := json.Unmarshal([]byte(strings.Join(data, "\n")), &message); err != nil {
				return nil, err
			}
			return message, nil
		}
		if strings.HasPrefix(line, "data: ") {
			data = append(data, strings.TrimPrefix(line, "data: "))
		}
	}
}

func (s *chainSSE) next(t *testing.T) map[string]any {
	t.Helper()
	select {
	case frame, ok := <-s.frames:
		if !ok {
			t.Fatal("the event stream ended before a frame arrived")
		}
		if frame.err != nil {
			t.Fatalf("reading the event stream: %v", frame.err)
		}
		return frame.message
	case <-time.After(waitLimit()):
		t.Fatal("timed out waiting for an SSE frame")
		return nil
	}
}

func (s *chainSSE) remaining(t *testing.T) []map[string]any {
	t.Helper()
	var out []map[string]any
	timeout := time.NewTimer(waitLimit())
	defer timeout.Stop()
	for {
		select {
		case frame, ok := <-s.frames:
			if !ok {
				return out
			}
			if frame.err != nil {
				if errors.Is(frame.err, io.EOF) {
					return out
				}
				t.Fatalf("reading the event stream: %v", frame.err)
			}
			out = append(out, frame.message)
		case <-timeout.C:
			t.Fatalf("the event stream did not end; received %d frames", len(out))
			return nil
		}
	}
}

func (s *chainSSE) Close() {
	s.closeOnce.Do(func() {
		s.cancel()
		_ = s.resp.Body.Close()
	})
}

func chainStreamReply(t *testing.T, address, token, id, name string, arguments map[string]any,
	cursor *string,
) (int, nethttp.Header, string) {
	t.Helper()
	req := chainStreamRequest(t, address, token, id, name, arguments, cursor)
	req = req.WithContext(t.Context())
	client := &nethttp.Client{Timeout: waitLimit()}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("the events/stream request got no answer: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	payload, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("reading the events/stream answer: %v", err)
	}
	return resp.StatusCode, resp.Header, string(payload)
}

func chainFrameMethod(frame map[string]any) string {
	method, _ := frame["method"].(string)
	return method
}

func chainEventFrame(t *testing.T, frame map[string]any) (id, cursor string) {
	t.Helper()
	if chainFrameMethod(frame) != "notifications/events/event" {
		t.Fatalf("the frame is %v, want an event notification", frame)
	}
	params, _ := frame["params"].(map[string]any)
	id, _ = params["eventId"].(string)
	cursor, _ = params["cursor"].(string)
	if data, ok := params["data"].(map[string]any); !ok || data == nil {
		t.Fatalf("the event notification carries data %v", params["data"])
	}
	return id, cursor
}

func chainTerminatedCode(t *testing.T, frame map[string]any) float64 {
	t.Helper()
	if chainFrameMethod(frame) != "notifications/events/terminated" {
		t.Fatalf("the frame is %v, want a terminated notification", frame)
	}
	params, _ := frame["params"].(map[string]any)
	errorObject, _ := params["error"].(map[string]any)
	code, _ := errorObject["code"].(float64)
	return code
}

func chainFinalResult(t *testing.T, frame map[string]any, id string) {
	t.Helper()
	if got, _ := frame["id"].(string); got != id {
		t.Fatalf("the final result's id is %v, want %q", frame["id"], id)
	}
	result, ok := frame["result"].(map[string]any)
	if !ok {
		t.Fatalf("the final frame carries no result: %v", frame)
	}
	if result["resultType"] != "complete" {
		t.Errorf("the final result's resultType is %v, want complete", result["resultType"])
	}
}

func chainWaitFor(t *testing.T, what string, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(waitLimit())
	for {
		if condition() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func chainEventArguments() map[string]any { return map[string]any{"task": "42"} }

// TestChainEventsOpenDeliverAndReconnect checks an opening, one event, and a
// reconnect with the last cursor after the assembly stopped and started again
// over the same store, replaying the missed events in order with the same ids.
func TestChainEventsOpenDeliverAndReconnect(t *testing.T) {
	store := newChainEventStore()
	lastCursor := ""
	assemblyWithSetup(t, chainSetup{modules: []core.Module{chainEventModule(store)}},
		func(t *testing.T, _ context.Context, _ *core.Registry, _, mcpAddress string, _ *syncBuffer) {
			stream := openChainSSE(t, mcpAddress, "alice", "sub-1", chainEventName,
				chainEventArguments(), nil)
			active := stream.next(t)
			if chainFrameMethod(active) != "notifications/events/active" {
				t.Fatalf("the first frame is %v, want active", active)
			}
			activeParams := active["params"].(map[string]any)
			if activeParams["cursor"] != "0" || activeParams["truncated"] != false {
				t.Errorf("the opening active is %v, want cursor 0 truncated false", activeParams)
			}
			store.add("evt-1", map[string]any{"n": 1})
			eventFrame := stream.next(t)
			id, cursor := chainEventFrame(t, eventFrame)
			if id != "evt-1" || cursor != "1" {
				t.Errorf("the first event is %s at %s, want evt-1 at 1", id, cursor)
			}
			lastCursor = cursor
			stream.Close()
		})

	store.add("evt-2", map[string]any{"n": 2})
	store.add("evt-3", map[string]any{"n": 3})
	assemblyWithSetup(t, chainSetup{modules: []core.Module{chainEventModule(store)}},
		func(t *testing.T, _ context.Context, _ *core.Registry, _, mcpAddress string, _ *syncBuffer) {
			stream := openChainSSE(t, mcpAddress, "alice", "sub-2", chainEventName,
				chainEventArguments(), &lastCursor)
			active := stream.next(t)
			activeParams := active["params"].(map[string]any)
			if activeParams["cursor"] != lastCursor || activeParams["truncated"] != false {
				t.Errorf("the resumed active is %v, want cursor %s truncated false", activeParams, lastCursor)
			}
			var ids []string
			for range 2 {
				id, _ := chainEventFrame(t, stream.next(t))
				ids = append(ids, id)
			}
			if len(ids) != 2 || ids[0] != "evt-2" || ids[1] != "evt-3" {
				t.Errorf("the replay delivered %v, want evt-2 then evt-3", ids)
			}
			stream.Close()
		})
}

// TestChainEventsReconnectAfterClientCut checks that reconnecting with the
// cursor of the first replayed event delivers the remaining missed events.
func TestChainEventsReconnectAfterClientCut(t *testing.T) {
	store := newChainEventStore()
	store.add("evt-1", map[string]any{"n": 1})
	store.add("evt-2", map[string]any{"n": 2})
	store.add("evt-3", map[string]any{"n": 3})
	assemblyWithSetup(t, chainSetup{modules: []core.Module{chainEventModule(store)}},
		func(t *testing.T, _ context.Context, _ *core.Registry, _, mcpAddress string, _ *syncBuffer) {
			start := "0"
			first := openChainSSE(t, mcpAddress, "alice", "cut-1", chainEventName,
				chainEventArguments(), &start)
			_ = first.next(t)
			firstID, firstCursor := chainEventFrame(t, first.next(t))
			if firstID != "evt-1" || firstCursor != "1" {
				t.Fatalf("the first stream delivered %s at %s, want evt-1 at 1",
					firstID, firstCursor)
			}
			first.Close()

			second := openChainSSE(t, mcpAddress, "alice", "cut-2", chainEventName,
				chainEventArguments(), &firstCursor)
			active := second.next(t)
			if params := active["params"].(map[string]any); params["cursor"] != "1" {
				t.Errorf("the resumed active cursor is %v, want 1", params["cursor"])
			}
			var ids []string
			for range 2 {
				id, _ := chainEventFrame(t, second.next(t))
				ids = append(ids, id)
			}
			if len(ids) != 2 || ids[0] != "evt-2" || ids[1] != "evt-3" {
				t.Errorf("the replay after the cut delivered %v, want evt-2 then evt-3", ids)
			}
			second.Close()
		})
}

// TestChainEventsRefusedGuardIsJSON checks that a caller the guard's endpoint
// refuses gets -32024 as JSON, without an SSE byte or an Open call.
func TestChainEventsRefusedGuardIsJSON(t *testing.T) {
	store := newChainEventStore()
	enforcer := authztest.NewEnforcer()
	enforcer.Answer(func(authz.Query) bool { return false })
	setup := chainSetup{
		modules:  []core.Module{chainEventModule(store)},
		enforcer: enforcer,
	}
	assemblyWithSetup(t, setup,
		func(t *testing.T, _ context.Context, _ *core.Registry, _, mcpAddress string, logs *syncBuffer) {
			status, header, body := chainStreamReply(t, mcpAddress, "alice", "refused-1",
				chainEventName, chainEventArguments(), nil)
			if status != nethttp.StatusOK {
				t.Errorf("the refusal answered %d, want 200: %s", status, body)
			}
			if got := header.Get("Content-Type"); got != "application/json" {
				t.Errorf("the refusal Content-Type is %q, want application/json", got)
			}
			if strings.Contains(body, "data:") {
				t.Errorf("the refusal carries an SSE byte: %s", body)
			}
			var answer map[string]any
			if err := json.Unmarshal([]byte(body), &answer); err != nil {
				t.Fatalf("the refusal is not JSON: %v: %s", err, body)
			}
			errorObject, _ := answer["error"].(map[string]any)
			if code, _ := errorObject["code"].(float64); code != -32024 {
				t.Errorf("the refusal code is %v, want -32024: %s", errorObject["code"], body)
			}
			if store.openCount() != 0 {
				t.Errorf("the source was opened %d times after a guard refusal", store.openCount())
			}
			var refused bool
			for _, record := range logRecords(t, logs) {
				if record["msg"] == "mcp: an event subscription is refused" &&
					record["level"] == "INFO" && record["server"] == "agent" &&
					record["event"] == chainEventName && record["code"] == float64(-32024) {
					refused = true
				}
			}
			if !refused {
				t.Errorf("the refusal wrote no matching record; log:\n%s", logs.String())
			}
		})
}

// TestChainEventsDeletedBoundTenantIsRefused checks that a token bound to a
// deleted tenant is refused with Forbidden before the guard is replayed and
// without opening the source.
func TestChainEventsDeletedBoundTenantIsRefused(t *testing.T) {
	store := newChainEventStore()
	assemblyWithSetup(t, chainSetup{modules: []core.Module{chainEventModule(store)}},
		func(t *testing.T, _ context.Context, _ *core.Registry, _, mcpAddress string, logs *syncBuffer) {
			status, header, body := chainStreamReply(t, mcpAddress, "alice-deleted", "deleted-1",
				chainEventName, chainEventArguments(), nil)
			if status != nethttp.StatusOK {
				t.Errorf("the refusal answered %d, want 200: %s", status, body)
			}
			if got := header.Get("Content-Type"); got != "application/json" {
				t.Errorf("the refusal Content-Type is %q, want application/json", got)
			}
			if strings.Contains(body, "data:") {
				t.Errorf("the refusal carries an SSE byte: %s", body)
			}
			var answer map[string]any
			if err := json.Unmarshal([]byte(body), &answer); err != nil {
				t.Fatalf("the refusal is not JSON: %v: %s", err, body)
			}
			errorObject, _ := answer["error"].(map[string]any)
			if code, _ := errorObject["code"].(float64); code != -32024 {
				t.Errorf("the refusal code is %v, want -32024: %s", errorObject["code"], body)
			}
			if store.openCount() != 0 {
				t.Errorf("the source was opened %d times after the refusal", store.openCount())
			}
			for _, record := range logRecords(t, logs) {
				if record["msg"] == "tenant: tenant.resolve: request refused" {
					t.Errorf("the guard reached the target endpoint: %v", record)
				}
				if record["msg"] == "an HTTP request was served" && record["endpoint"] == "api" {
					t.Errorf("the guard reached the api endpoint: %v", record)
				}
			}
		})
}

// TestChainEventsConfiguredMaxEventBytesSkipsAnEvent checks through the
// assembled configuration that mcp.max-event-bytes bounds an event payload and
// a larger event is skipped with a truncated active.
func TestChainEventsConfiguredMaxEventBytesSkipsAnEvent(t *testing.T) {
	store := newChainEventStore()
	setup := chainSetup{
		modules: []core.Module{chainEventModule(store)},
		mcp:     map[string]any{"max-event-bytes": int64(len(`{"n":1}`))},
	}
	assemblyWithSetup(t, setup,
		func(t *testing.T, _ context.Context, _ *core.Registry, _, mcpAddress string, _ *syncBuffer) {
			stream := openChainSSE(t, mcpAddress, "alice", "cap-1", chainEventName,
				chainEventArguments(), nil)
			_ = stream.next(t)
			store.add("small", map[string]any{"n": 1})
			store.add("big", map[string]any{"text": "0123456789"})
			first := stream.next(t)
			if id, cursor := chainEventFrame(t, first); id != "small" || cursor != "1" {
				t.Errorf("the first event is %s at %s, want small at 1", id, cursor)
			}
			second := stream.next(t)
			if chainFrameMethod(second) != "notifications/events/active" {
				t.Fatalf("the frame after the larger event is %v, want active", second)
			}
			params, _ := second["params"].(map[string]any)
			if params["cursor"] != "2" || params["truncated"] != true {
				t.Errorf("the active after the skipped event is %v, want cursor 2 truncated true",
					params)
			}
			stream.Close()
		})
}

// TestChainEventsCallerReachesTheSource checks that the identity's account and
// bound tenant reach the source's Open.
func TestChainEventsCallerReachesTheSource(t *testing.T) {
	store := newChainEventStore()
	assemblyWithSetup(t, chainSetup{modules: []core.Module{chainEventModule(store)}},
		func(t *testing.T, _ context.Context, _ *core.Registry, _, mcpAddress string, _ *syncBuffer) {
			stream := openChainSSE(t, mcpAddress, "bob-globex", "caller-1", chainEventName,
				chainEventArguments(), nil)
			_ = stream.next(t)
			got := store.lastCaller()
			if got.Account != "bob" || got.Tenant != "globex" {
				t.Errorf("the source's caller is %+v, want bob in globex", got)
			}
			if args := string(store.lastArguments()); args != `{"task":"42"}` {
				t.Errorf("the source's arguments are %s, want {\"task\":\"42\"}", args)
			}
			stream.Close()
		})
}

// TestChainEventsClientCloseCallsClose checks that a client closing its
// connection ends the subscription and calls the stream's Close once.
func TestChainEventsClientCloseCallsClose(t *testing.T) {
	store := newChainEventStore()
	assemblyWithSetup(t, chainSetup{modules: []core.Module{chainEventModule(store)}},
		func(t *testing.T, _ context.Context, _ *core.Registry, _, mcpAddress string, _ *syncBuffer) {
			stream := openChainSSE(t, mcpAddress, "alice", "close-1", chainEventName,
				chainEventArguments(), nil)
			_ = stream.next(t)
			stream.Close()
			chainWaitFor(t, "the source stream to close", func() bool {
				return store.closeCount() >= 1
			})
		})
	if got := store.closeCount(); got != 1 {
		t.Errorf("the source's Close was called %d times, want 1", got)
	}
}

// TestChainEventsStopEndsEveryStream checks that stopping the listener ends two
// open streams with the final result and no terminated, without a drain timeout.
func TestChainEventsStopEndsEveryStream(t *testing.T) {
	store := newChainEventStore()
	var logsSeen *syncBuffer
	assemblyWithSetup(t, chainSetup{modules: []core.Module{chainEventModule(store)}},
		func(t *testing.T, ctx context.Context, reg *core.Registry, _, mcpAddress string,
			logs *syncBuffer,
		) {
			logsSeen = logs
			first := openChainSSE(t, mcpAddress, "alice", "stop-1", chainEventName,
				chainEventArguments(), nil)
			second := openChainSSE(t, mcpAddress, "alice", "stop-2", chainEventName,
				chainEventArguments(), nil)
			_ = first.next(t)
			_ = second.next(t)

			router, err := core.Resolve[speedhttp.Router](reg)
			if err != nil {
				t.Fatalf("resolving the router: %v", err)
			}
			if err := speedhttp.Module().Stop(ctx, reg, router); err != nil {
				t.Errorf("stopping the listener: %v", err)
			}

			for name, stream := range map[string]*chainSSE{"first": first, "second": second} {
				wantID := "stop-1"
				if name == "second" {
					wantID = "stop-2"
				}
				frames := stream.remaining(t)
				if len(frames) != 1 {
					t.Errorf("%s stream ended with %d frames, want only the final result: %v",
						name, len(frames), frames)
					continue
				}
				if chainFrameMethod(frames[0]) != "" {
					t.Errorf("%s stream ended with %v, want the final result",
						name, frames[0])
					continue
				}
				chainFinalResult(t, frames[0], wantID)
			}
		})
	for _, record := range logRecords(t, logsSeen) {
		if text, _ := record["msg"].(string); strings.Contains(text, "drain") {
			t.Errorf("the listener reported a drain problem: %v", record)
		}
	}
}

// TestChainEventsAccessLogLogsEveryGuardRun checks that each guard run leaves
// one access-log line with the entry endpoint.
func TestChainEventsAccessLogLogsEveryGuardRun(t *testing.T) {
	store := newChainEventStore()
	enforcer := authztest.NewEnforcer()
	enforcer.Answer(func(q authz.Query) bool { return q.Action == "read" })
	guardEvery := 100 * time.Millisecond
	mcpModule := mcp.ModuleWithGuardEvery(guardEvery)
	setup := chainSetup{
		modules:   []core.Module{chainEventModule(store)},
		mcpModule: &mcpModule,
		enforcer:  enforcer,
	}
	assemblyWithSetup(t, setup,
		func(t *testing.T, _ context.Context, _ *core.Registry, _, mcpAddress string, logs *syncBuffer) {
			stream := openChainSSE(t, mcpAddress, "alice", "log-1", chainEventName,
				chainEventArguments(), nil)
			_ = stream.next(t)
			chainWaitFor(t, "three guard runs", func() bool {
				return len(enforcer.Asked()) >= 3
			})
			stream.Close()
			chainWaitFor(t, "the source stream to close", func() bool {
				return store.closeCount() >= 1
			})

			runs := len(enforcer.Asked())
			var accessLines []map[string]any
			for _, record := range logRecords(t, logs) {
				if record["msg"] != "an HTTP request was served" {
					continue
				}
				if record["endpoint"] == "api" && record["entry_endpoint"] == "mcp" {
					accessLines = append(accessLines, record)
				}
			}
			if runs < 3 {
				t.Errorf("only %d guard runs happened", runs)
			}
			if len(accessLines) != runs {
				t.Errorf("%d access-log lines name the api endpoint with the mcp entry, "+
					"want one for each of %d guard runs", len(accessLines), runs)
			}
			for _, record := range accessLines {
				if record["route"] != tasksRoute {
					t.Errorf("the guard run's access log names route %v, want %s",
						record["route"], tasksRoute)
				}
			}
		})
}

// TestChainEventsGuardRevocationEndsTheSubscription checks with a short guard
// interval that an event still arrives after several guard runs, then a guard
// refusal ends the stream with terminated -32024 and the final result, and an
// event stored afterwards is not sent.
func TestChainEventsGuardRevocationEndsTheSubscription(t *testing.T) {
	store := newChainEventStore()
	enforcer := authztest.NewEnforcer()
	enforcer.Answer(func(q authz.Query) bool { return q.Action == "read" })
	guardEvery := 100 * time.Millisecond
	mcpModule := mcp.ModuleWithGuardEvery(guardEvery)
	setup := chainSetup{
		modules:   []core.Module{chainEventModule(store)},
		mcpModule: &mcpModule,
		enforcer:  enforcer,
	}
	assemblyWithSetup(t, setup,
		func(t *testing.T, _ context.Context, _ *core.Registry, _, mcpAddress string, _ *syncBuffer) {
			stream := openChainSSE(t, mcpAddress, "alice", "guard-1", chainEventName,
				chainEventArguments(), nil)
			_ = stream.next(t)
			chainWaitFor(t, "several guard runs", func() bool {
				return len(enforcer.Asked()) >= 3
			})
			store.add("evt-open", map[string]any{"n": 1})
			if id, _ := chainEventFrame(t, stream.next(t)); id != "evt-open" {
				t.Errorf("the event after several guard runs is %s, want evt-open", id)
			}

			enforcer.Answer(func(authz.Query) bool { return false })
			terminated := stream.next(t)
			if code := chainTerminatedCode(t, terminated); code != -32024 {
				t.Errorf("the termination code is %v, want -32024", code)
			}
			store.add("evt-late", map[string]any{"n": 2})
			finalResult := stream.next(t)
			chainFinalResult(t, finalResult, "guard-1")
			if extra := stream.remaining(t); len(extra) != 0 {
				t.Errorf("the stream carried frames after the final result: %v", extra)
			}
			if store.closeCount() != 1 {
				t.Errorf("the source's Close was called %d times, want 1", store.closeCount())
			}
		})
}

// TestChainEventsExpiredTokenEndsTheStreamAlone checks with a short guard
// interval that a token the gateway starts to answer 401 ends the stream with
// the final result alone, and a new subscription with that token is refused.
func TestChainEventsExpiredTokenEndsTheStreamAlone(t *testing.T) {
	store := newChainEventStore()
	verifier := &chainVerifier{}
	enforcer := authztest.NewEnforcer()
	enforcer.Answer(func(q authz.Query) bool { return q.Action == "read" })
	guardEvery := 100 * time.Millisecond
	mcpModule := mcp.ModuleWithGuardEvery(guardEvery)
	setup := chainSetup{
		modules:   []core.Module{chainEventModule(store)},
		mcpModule: &mcpModule,
		verifier:  verifier,
		enforcer:  enforcer,
	}
	assemblyWithSetup(t, setup,
		func(t *testing.T, _ context.Context, _ *core.Registry, _, mcpAddress string, _ *syncBuffer) {
			stream := openChainSSE(t, mcpAddress, "alice", "token-1", chainEventName,
				chainEventArguments(), nil)
			_ = stream.next(t)
			chainWaitFor(t, "several guard runs", func() bool {
				return len(enforcer.Asked()) >= 3
			})
			store.add("evt-open", map[string]any{"n": 1})
			if id, _ := chainEventFrame(t, stream.next(t)); id != "evt-open" {
				t.Errorf("the event after several guard runs is %s, want evt-open", id)
			}

			verifier.setDeny(true)
			frames := stream.remaining(t)
			if len(frames) != 1 || chainFrameMethod(frames[0]) != "" {
				t.Errorf("the expired-token stream ended with %v, want only the final result",
					frames)
			} else {
				chainFinalResult(t, frames[0], "token-1")
			}
			opens := store.openCount()
			status, header, body := chainStreamReply(t, mcpAddress, "alice", "token-2",
				chainEventName, chainEventArguments(), nil)
			if status != nethttp.StatusUnauthorized {
				t.Errorf("a new subscription with the expired token answered %d, want 401: %s",
					status, body)
			}
			if strings.Contains(header.Get("Content-Type"), "text/event-stream") ||
				strings.Contains(body, "data:") {
				t.Errorf("a new subscription with the expired token got a stream: %s", body)
			}
			if store.openCount() != opens {
				t.Errorf("the refused subscription reopened the source")
			}
		})
}

func chainProblemType(t *testing.T, body string) string {
	t.Helper()
	var document map[string]any
	if err := json.Unmarshal([]byte(body), &document); err != nil {
		t.Fatalf("the problem answer is not JSON: %v: %s", err, body)
	}
	problemType, _ := document["type"].(string)
	if problemType == "" {
		t.Fatalf("the problem answer carries no type: %s", body)
	}
	return problemType
}

func chainErrorDataReason(t *testing.T, frame map[string]any) (map[string]any, string) {
	t.Helper()
	params, _ := frame["params"].(map[string]any)
	errorObject, _ := params["error"].(map[string]any)
	data, ok := errorObject["data"].(map[string]any)
	if !ok {
		t.Fatalf("the error carries no data object: %v", frame)
	}
	reason, _ := data["reason"].(string)
	return data, reason
}

// TestChainEventsGuardRefusalCarriesTheProblemType checks that a guard denied
// by the enforcer refuses the opening with -32024 and the problem type the
// guard endpoint wrote as data.reason.
func TestChainEventsGuardRefusalCarriesTheProblemType(t *testing.T) {
	store := newChainEventStore()
	enforcer := authztest.NewEnforcer()
	enforcer.Answer(func(authz.Query) bool { return false })
	setup := chainSetup{
		modules:  []core.Module{chainEventModule(store)},
		enforcer: enforcer,
	}
	assemblyWithSetup(t, setup,
		func(t *testing.T, _ context.Context, _ *core.Registry, apiAddress, mcpAddress string,
			_ *syncBuffer,
		) {
			directReply := direct(t, apiAddress, "/api/v1/tenants/acme/tasks/42", "alice", "acme")
			if directReply.status != nethttp.StatusForbidden {
				t.Fatalf("the direct request answered %d: %s",
					directReply.status, directReply.body)
			}
			problemType := chainProblemType(t, directReply.body)

			status, header, body := chainStreamReply(t, mcpAddress, "alice", "refused-reason-1",
				chainEventName, chainEventArguments(), nil)
			if status != nethttp.StatusOK {
				t.Errorf("the refusal answered %d, want 200: %s", status, body)
			}
			if got := header.Get("Content-Type"); got != "application/json" {
				t.Errorf("the refusal Content-Type is %q, want application/json", got)
			}
			var answer map[string]any
			if err := json.Unmarshal([]byte(body), &answer); err != nil {
				t.Fatalf("the refusal is not JSON: %v: %s", err, body)
			}
			errorObject, _ := answer["error"].(map[string]any)
			if code, _ := errorObject["code"].(float64); code != -32024 {
				t.Errorf("the refusal code is %v, want -32024: %s", errorObject["code"], body)
			}
			data, _ := errorObject["data"].(map[string]any)
			if got, _ := data["reason"].(string); got != problemType {
				t.Errorf("the refusal data.reason is %q, want %q: %s", got, problemType, body)
			}
			if len(data) != 1 {
				t.Errorf("the refusal data is %v, want only reason: %s", data, body)
			}
			if strings.Contains(body, `"title"`) || strings.Contains(body, `"detail"`) {
				t.Errorf("the refusal carries problem document members: %s", body)
			}
			if store.openCount() != 0 {
				t.Errorf("the source was opened %d times after a guard refusal", store.openCount())
			}
		})
}

// TestChainEventsGuardTerminationCarriesTheProblemType checks that a guard
// that starts refusing during a subscription writes terminated with the
// problem type the guard endpoint wrote as data.reason.
func TestChainEventsGuardTerminationCarriesTheProblemType(t *testing.T) {
	store := newChainEventStore()
	enforcer := authztest.NewEnforcer()
	enforcer.Answer(func(q authz.Query) bool { return q.Action == "read" })
	guardEvery := 100 * time.Millisecond
	mcpModule := mcp.ModuleWithGuardEvery(guardEvery)
	setup := chainSetup{
		modules:   []core.Module{chainEventModule(store)},
		mcpModule: &mcpModule,
		enforcer:  enforcer,
	}
	assemblyWithSetup(t, setup,
		func(t *testing.T, _ context.Context, _ *core.Registry, apiAddress, mcpAddress string,
			_ *syncBuffer,
		) {
			stream := openChainSSE(t, mcpAddress, "alice", "guard-reason-1", chainEventName,
				chainEventArguments(), nil)
			_ = stream.next(t)
			chainWaitFor(t, "several guard runs", func() bool {
				return len(enforcer.Asked()) >= 3
			})
			store.add("evt-open", map[string]any{"n": 1})
			if id, _ := chainEventFrame(t, stream.next(t)); id != "evt-open" {
				t.Errorf("the event after several guard runs is %s, want evt-open", id)
			}

			enforcer.Answer(func(authz.Query) bool { return false })
			directReply := direct(t, apiAddress, "/api/v1/tenants/acme/tasks/42", "alice", "acme")
			if directReply.status != nethttp.StatusForbidden {
				t.Fatalf("the direct request answered %d: %s",
					directReply.status, directReply.body)
			}
			problemType := chainProblemType(t, directReply.body)

			terminated := stream.next(t)
			if code := chainTerminatedCode(t, terminated); code != -32024 {
				t.Errorf("the termination code is %v, want -32024", code)
			}
			data, reason := chainErrorDataReason(t, terminated)
			if reason != problemType {
				t.Errorf("the termination data.reason is %q, want %q: %v",
					reason, problemType, terminated)
			}
			if len(data) != 1 {
				t.Errorf("the termination data is %v, want only reason", data)
			}
			finalResult := stream.next(t)
			chainFinalResult(t, finalResult, "guard-reason-1")
			if extra := stream.remaining(t); len(extra) != 0 {
				t.Errorf("the stream carried frames after the final result: %v", extra)
			}
			if store.closeCount() != 1 {
				t.Errorf("the source's Close was called %d times, want 1", store.closeCount())
			}
		})
}
