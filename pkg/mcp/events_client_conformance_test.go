package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	nethttp "net/http"
	"net/http/httptest"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/mcp/events"
	"github.com/vislake/speed/pkg/mcp/eventsclient"
)

func eventsConformanceContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), coretest.Scale(15*time.Second))
	t.Cleanup(cancel)
	return ctx
}

func newEventsConformanceClient(t *testing.T, source *fakeSource,
	typ events.Type,
) *eventsclient.Client {
	t.Helper()
	s := serveTestServer(serveTestKind(t, typ, source, serveTestAllowGuard))
	server := httptest.NewServer(routeHandler(s))
	t.Cleanup(server.Close)
	return &eventsclient.Client{
		URL:  server.URL + s.path,
		HTTP: server.Client(),
		Info: eventsclient.Implementation{Name: "conformance", Version: "1"},
	}
}

type eventsConformancePipeAddr string

func (a eventsConformancePipeAddr) Network() string { return "pipe" }
func (a eventsConformancePipeAddr) String() string  { return string(a) }

type eventsConformancePipeListener struct {
	conns  chan net.Conn
	closed chan struct{}
	once   sync.Once
}

func newEventsConformancePipeListener(conn net.Conn) *eventsConformancePipeListener {
	conns := make(chan net.Conn, 1)
	conns <- conn
	return &eventsConformancePipeListener{conns: conns, closed: make(chan struct{})}
}

func (l *eventsConformancePipeListener) Accept() (net.Conn, error) {
	select {
	case conn := <-l.conns:
		return conn, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}

func (l *eventsConformancePipeListener) Close() error {
	l.once.Do(func() { close(l.closed) })
	return nil
}

func (l *eventsConformancePipeListener) Addr() net.Addr {
	return eventsConformancePipeAddr("pipe")
}

// newEventsConformancePipeClient serves the real handler over an in-process
// pipe so a synctest bubble can advance the server's heartbeat clock; the
// returned cleanup must run inside the bubble.
func newEventsConformancePipeClient(t *testing.T, source *fakeSource,
	typ events.Type,
) (*eventsclient.Client, func()) {
	t.Helper()
	s := serveTestServer(serveTestKind(t, typ, source, serveTestAllowGuard))
	clientConn, serverConn := net.Pipe()
	listener := newEventsConformancePipeListener(serverConn)
	httpServer := &nethttp.Server{Handler: routeHandler(s)}
	done := make(chan struct{})
	go func() {
		_ = httpServer.Serve(listener)
		close(done)
	}()
	transport := &nethttp.Transport{
		DialContext: func(context.Context, string, string) (net.Conn, error) {
			return clientConn, nil
		},
	}
	client := &eventsclient.Client{
		URL:  "http://pipe" + s.path,
		HTTP: &nethttp.Client{Transport: transport},
		Info: eventsclient.Implementation{Name: "conformance", Version: "1"},
	}
	cleanup := func() {
		_ = clientConn.Close()
		_ = listener.Close()
		_ = httpServer.Close()
		transport.CloseIdleConnections()
		<-done
	}
	return client, cleanup
}

func assertEventsConformanceJSON(t *testing.T, label string, got, want json.RawMessage) {
	t.Helper()
	var gotValue, wantValue any
	if err := json.Unmarshal(got, &gotValue); err != nil {
		t.Fatalf("decoding %s %s: %v", label, got, err)
	}
	if err := json.Unmarshal(want, &wantValue); err != nil {
		t.Fatalf("decoding the expected %s %s: %v", label, want, err)
	}
	if !reflect.DeepEqual(gotValue, wantValue) {
		t.Errorf("%s is %s, want %s", label, got, want)
	}
}

// TestEventsClientConstantsMatchTheSDK checks that the client's constants equal
// the values the official Go SDK defines for the same protocol fields.
func TestEventsClientConstantsMatchTheSDK(t *testing.T) {
	for _, tc := range []struct {
		name      string
		got, want any
	}{
		{
			"MetaProtocolVersion", eventsclient.MetaProtocolVersion,
			mcpsdk.MetaKeyProtocolVersion,
		},
		{"MetaClientInfo", eventsclient.MetaClientInfo, mcpsdk.MetaKeyClientInfo},
		{
			"MetaClientCapabilities", eventsclient.MetaClientCapabilities,
			mcpsdk.MetaKeyClientCapabilities,
		},
		{"MetaSubscriptionID", eventsclient.MetaSubscriptionID, mcpsdk.MetaKeySubscriptionID},
		{"CodeHeaderMismatch", eventsclient.CodeHeaderMismatch, mcpsdk.CodeHeaderMismatch},
		{
			"CodeUnsupportedVersion", eventsclient.CodeUnsupportedVersion,
			mcpsdk.CodeUnsupportedProtocolVersion,
		},
		{"CodeInvalidParams", eventsclient.CodeInvalidParams, jsonrpc.CodeInvalidParams},
		{"CodeInternalError", eventsclient.CodeInternalError, jsonrpc.CodeInternalError},
	} {
		if tc.got != tc.want {
			t.Errorf("%s is %v, and the SDK defines %v", tc.name, tc.got, tc.want)
		}
	}
}

// TestEventsClientConformanceList checks that the client lists a real server's
// declared event type with its delivery mode and schemas.
func TestEventsClientConformanceList(t *testing.T) {
	typ := serveTestType(serveTestEventName, "Order shipped")
	typ.Arguments = json.RawMessage(`{"type":"object","properties":{"task":{"type":"string"}}}`)
	typ.Payload = json.RawMessage(`{"type":"object","properties":{"id":{"type":"string"}}}`)
	client := newEventsConformanceClient(t, newFakeSource(), typ)

	result, err := client.List(eventsConformanceContext(t), "")
	if err != nil {
		t.Fatalf("events/list: %v", err)
	}
	if result.ResultType != eventsclient.ResultTypeComplete {
		t.Errorf("the result type is %q, want %q", result.ResultType,
			eventsclient.ResultTypeComplete)
	}
	if result.NextCursor != "" {
		t.Errorf("the next cursor is %q, want empty", result.NextCursor)
	}
	if len(result.Events) != 1 {
		t.Fatalf("events/list returned %d event types, want 1", len(result.Events))
	}
	got := result.Events[0]
	if got.Name != typ.Name || got.Title != typ.Title || got.Description != typ.Description {
		t.Errorf("the listed type is %+v, want %q %q %q", got, typ.Name, typ.Title,
			typ.Description)
	}
	if !reflect.DeepEqual(got.Delivery, []string{"push"}) {
		t.Errorf("the delivery is %v, want [push]", got.Delivery)
	}
	assertEventsConformanceJSON(t, "inputSchema", got.InputSchema, typ.Arguments)
	assertEventsConformanceJSON(t, "payloadSchema", got.PayloadSchema, typ.Payload)
}

// TestEventsClientConformanceStream checks that the client decodes an opening,
// an event, a termination, the final result and the end of a real server's stream.
func TestEventsClientConformanceStream(t *testing.T) {
	source := newFakeSource()
	client := newEventsConformanceClient(t, source, serveTestType(serveTestEventName, ""))
	ctx := eventsConformanceContext(t)

	sub, err := client.Stream(ctx, eventsclient.StreamRequest{Name: serveTestEventName})
	if err != nil {
		t.Fatalf("events/stream: %v", err)
	}
	defer func() { _ = sub.Close() }()

	frame, err := sub.Next()
	if err != nil {
		t.Fatalf("reading the opening frame: %v", err)
	}
	active, ok := frame.(eventsclient.Active)
	if !ok {
		t.Fatalf("the first frame is %T, want eventsclient.Active", frame)
	}
	if active.Cursor != "0" || active.Truncated {
		t.Errorf("the opening active is %+v, want cursor 0 and not truncated", active)
	}
	if active.Heartbeat != 30*time.Second {
		t.Errorf("the opening heartbeat is %s, want 30s", active.Heartbeat)
	}

	eventTime := time.Date(2026, 12, 23, 12, 34, 56, 789000000, time.UTC)
	source.add(events.Event{
		ID:      "evt-1",
		Time:    eventTime,
		Payload: map[string]any{"id": "order-1"},
	})
	frame, err = sub.Next()
	if err != nil {
		t.Fatalf("reading the event frame: %v", err)
	}
	event, ok := frame.(eventsclient.Event)
	if !ok {
		t.Fatalf("the second frame is %T, want eventsclient.Event", frame)
	}
	if event.ID != "evt-1" || event.Name != serveTestEventName || event.Cursor != "1" {
		t.Errorf("the event is %+v, want id evt-1, name %s, cursor 1", event,
			serveTestEventName)
	}
	if !event.Time.Equal(eventTime) || event.Time.Location() != time.UTC {
		t.Errorf("the event time is %s in %s, want %s in UTC", event.Time,
			event.Time.Location(), eventTime)
	}
	assertEventsConformanceJSON(t, "event data", event.Data,
		json.RawMessage(`{"id":"order-1"}`))

	source.end()
	frame, err = sub.Next()
	if err != nil {
		t.Fatalf("reading the terminated frame: %v", err)
	}
	terminated, ok := frame.(eventsclient.Terminated)
	if !ok {
		t.Fatalf("the third frame is %T, want eventsclient.Terminated", frame)
	}
	if terminated.Code != eventsclient.CodeNotFound {
		t.Errorf("the terminated code is %d, want %d", terminated.Code,
			eventsclient.CodeNotFound)
	}

	frame, err = sub.Next()
	if err != nil {
		t.Fatalf("reading the final frame: %v", err)
	}
	final, ok := frame.(eventsclient.Final)
	if !ok {
		t.Fatalf("the fourth frame is %T, want eventsclient.Final", frame)
	}
	if final.ResultType != "complete" {
		t.Errorf("the final result type is %q, want complete", final.ResultType)
	}
	if _, err := sub.Next(); !errors.Is(err, io.EOF) {
		t.Errorf("after the final result Next returned %v, want io.EOF", err)
	}
}

// TestEventsClientConformanceHeartbeatAndErrorFrames checks that the client
// decodes a heartbeat and an error notification written by the real server.
func TestEventsClientConformanceHeartbeatAndErrorFrames(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		source := newFakeSource()
		var readCalls atomic.Int32
		source.readFunc = func(_ context.Context, after string, _ time.Time) (events.Page, error) {
			if readCalls.Add(1) == 1 {
				return events.Page{}, errors.New("the event source failed once")
			}
			return events.Page{Cursor: after}, nil
		}
		client, cleanup := newEventsConformancePipeClient(t, source,
			serveTestType(serveTestEventName, ""))
		defer cleanup()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		sub, err := client.Stream(ctx, eventsclient.StreamRequest{
			Name:      serveTestEventName,
			Heartbeat: 10 * time.Second,
		})
		if err != nil {
			t.Fatalf("events/stream: %v", err)
		}
		defer func() { _ = sub.Close() }()

		frame, err := sub.Next()
		if err != nil {
			t.Fatalf("reading the opening frame: %v", err)
		}
		active, ok := frame.(eventsclient.Active)
		if !ok {
			t.Fatalf("the first frame is %T, want eventsclient.Active", frame)
		}
		if active.Heartbeat != 10*time.Second {
			t.Errorf("the opening heartbeat is %s, want 10s", active.Heartbeat)
		}

		frame, err = sub.Next()
		if err != nil {
			t.Fatalf("reading the error frame: %v", err)
		}
		streamError, ok := frame.(eventsclient.StreamError)
		if !ok {
			t.Fatalf("the second frame is %T, want eventsclient.StreamError", frame)
		}
		if streamError.Code != eventsclient.CodeInternalError {
			t.Errorf("the stream error code is %d, want %d", streamError.Code,
				eventsclient.CodeInternalError)
		}
		if streamError.Message != "the event source could not be read" {
			t.Errorf("the stream error message is %q", streamError.Message)
		}

		frame, err = sub.Next()
		if err != nil {
			t.Fatalf("reading the heartbeat frame: %v", err)
		}
		heartbeat, ok := frame.(eventsclient.Heartbeat)
		if !ok {
			t.Fatalf("the third frame is %T, want eventsclient.Heartbeat", frame)
		}
		if heartbeat.Cursor != "0" {
			t.Errorf("the heartbeat cursor is %q, want 0", heartbeat.Cursor)
		}
	})
}

// TestEventsClientConformanceRefusals checks that the client surfaces a real
// server's refusals as *RPCError with the HTTP status and JSON-RPC code.
func TestEventsClientConformanceRefusals(t *testing.T) {
	for _, tc := range []struct {
		name       string
		request    eventsclient.StreamRequest
		wantStatus int
		wantCode   int
	}{
		{
			name:       "unknown event name",
			request:    eventsclient.StreamRequest{Name: "orders.unknown"},
			wantStatus: nethttp.StatusOK,
			wantCode:   eventsclient.CodeNotFound,
		},
		{
			name: "undeclared argument",
			request: eventsclient.StreamRequest{
				Name:      serveTestEventName,
				Arguments: json.RawMessage(`{"bogus":"x"}`),
			},
			wantStatus: nethttp.StatusBadRequest,
			wantCode:   eventsclient.CodeInvalidParams,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := newEventsConformanceClient(t, newFakeSource(),
				serveTestType(serveTestEventName, ""))
			sub, err := client.Stream(eventsConformanceContext(t), tc.request)
			if err == nil {
				_ = sub.Close()
				t.Fatal("events/stream opened, want a refusal")
			}
			if sub != nil {
				t.Errorf("events/stream returned a subscription with the error")
			}
			var rpcErr *eventsclient.RPCError
			if !errors.As(err, &rpcErr) {
				t.Fatalf("events/stream returned %v (%T), want *eventsclient.RPCError",
					err, err)
			}
			if rpcErr.Status != tc.wantStatus || rpcErr.Code != tc.wantCode {
				t.Errorf("the refusal is status %d code %d, want status %d code %d",
					rpcErr.Status, rpcErr.Code, tc.wantStatus, tc.wantCode)
			}
		})
	}
}
