package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	nethttp "net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/core/coretest"
	speedhttp "github.com/vislake/speed/pkg/http"
	"github.com/vislake/speed/pkg/tenant"
)

// pushEventDocument is a fragment whose sole success response is an event
// stream, for a module the assembly tests route on a target endpoint.
const pushEventDocument = `{
  "openapi": "3.1.0",
  "info": {"title": "events", "version": "1.0.0"},
  "paths": {
    "/events": {
      "get": {
        "operationId": "events.stream",
        "summary": "Stream events",
        "responses": {
          "200": {
            "description": "The event stream",
            "content": {"text/event-stream": {"schema": {"type": "string"}}}
          }
        },
        "x-speed-mcp": {"servers": ["agent"], "read_only": true, "destructive": false, "idempotent": true}
      }
    }
  }
}`

// pushFragment is an operation whose sole success response is an event stream.
func pushOperation() fragmentOperation {
	return fragmentOperation{
		OperationID: "events.stream",
		Method:      "get",
		Path:        "/events",
		Responses: map[string]fragmentResponse{
			"200": {Content: map[string]fragmentMediaType{
				"text/event-stream": {Schema: json.RawMessage(`{"type":"string"}`)},
			}},
		},
	}
}

var pushExtension = speedhttp.ToolExtension{
	Servers: []string{"agent"}, ReadOnly: true, Idempotent: true,
}

// TestSuccessShapeClassifiesPushResponses checks the acceptance rule: exactly
// one 2xx response whose sole media type is text/event-stream makes a push
// tool, and every other success shape is refused with a reason.
func TestSuccessShapeClassifiesPushResponses(t *testing.T) {
	push := func() fragmentOperation {
		return pushOperation()
	}
	cases := []struct {
		name   string
		op     func() fragmentOperation
		stream bool
		want   string
	}{
		{
			name:   "one SSE success response",
			op:     push,
			stream: true,
		},
		{
			name: "an SSE media type with parameters and another case",
			op: func() fragmentOperation {
				op := push()
				op.Responses["200"] = fragmentResponse{Content: map[string]fragmentMediaType{
					"Text/Event-Stream; Charset=UTF-8": {Schema: json.RawMessage(`{"type":"string"}`)},
				}}
				return op
			},
			stream: true,
		},
		{
			name: "two success statuses",
			op: func() fragmentOperation {
				op := push()
				op.Responses["201"] = op.Responses["200"]
				return op
			},
			want: "exactly one text/event-stream response",
		},
		{
			name: "SSE mixed with JSON in one response",
			op: func() fragmentOperation {
				op := push()
				op.Responses["200"] = fragmentResponse{Content: map[string]fragmentMediaType{
					"text/event-stream": {Schema: json.RawMessage(`{}`)},
					jsonMediaType:       {Schema: json.RawMessage(`{}`)},
				}}
				return op
			},
			want: "only text/event-stream",
		},
		{
			name: "a non-SSE success response",
			op: func() fragmentOperation {
				op := push()
				op.Responses["200"] = fragmentResponse{Content: map[string]fragmentMediaType{
					"text/html": {Schema: json.RawMessage(`{"type":"string"}`)},
				}}
				return op
			},
			want: "text/html",
		},
		{
			name: "no success response",
			op: func() fragmentOperation {
				op := push()
				op.Responses = map[string]fragmentResponse{"404": {}}
				return op
			},
			want: "no 2xx response",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			stream, reason := successShape(c.op())
			if c.want != "" {
				if reason == "" {
					t.Fatal("the shape was accepted, want a refusal")
				}
				if !strings.Contains(reason, c.want) {
					t.Errorf("the reason %q does not name %q", reason, c.want)
				}
				return
			}
			if reason != "" {
				t.Fatalf("the shape was refused: %s", reason)
			}
			if stream != c.stream {
				t.Errorf("stream is %v, want %v", stream, c.stream)
			}
		})
	}
}

// TestAPushToolHasNoOutputSchema checks that a push tool keeps the input schema
// and generates no output schema.
func TestAPushToolHasNoOutputSchema(t *testing.T) {
	spec := speedhttp.Spec{Endpoint: "api", Prefix: "api", Version: "v1", Scope: speedhttp.ScopeSystem}
	built, err := buildToolFor(pushOperation(), spec, "test.events", nil, pushExtension, false)
	if err != nil {
		t.Fatalf("building the push tool: %v", err)
	}
	if !built.target.stream {
		t.Error("the tool is not marked as a push tool")
	}
	if built.def.OutputSchema != nil {
		t.Errorf("the push tool has an output schema: %v", built.def.OutputSchema)
	}
	input, ok := built.def.InputSchema.(map[string]any)
	if !ok || input["type"] != "object" {
		t.Errorf("the input schema is %v", built.def.InputSchema)
	}
}

// TestPushCallRefusalNamesTheCondition checks the two gates a push call must
// satisfy before any replay.
func TestPushCallRefusalNamesTheCondition(t *testing.T) {
	cases := []struct {
		name     string
		version  string
		token    any
		wantText string
	}{
		{"a current protocol and a string token", pushProtocolVersion, "p1", ""},
		{"a later protocol and a number token", "2026-08-01", float64(7), ""},
		{"an older protocol", "2025-06-18", "p1", pushProtocolVersion},
		{"no protocol", "", "p1", pushProtocolVersion},
		{"no token", pushProtocolVersion, nil, "progress token"},
		{"a boolean token", pushProtocolVersion, true, "progress token"},
		{"an object token", pushProtocolVersion, map[string]any{}, "progress token"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			reason := pushCallRefusal(c.version, c.token)
			if c.wantText == "" {
				if reason != "" {
					t.Errorf("the call was refused: %s", reason)
				}
				return
			}
			if !strings.Contains(reason, c.wantText) {
				t.Errorf("the reason %q does not name %q", reason, c.wantText)
			}
		})
	}
}

// TestThePushGateRejectsBeforeTheReplay checks that the handler refuses an old
// protocol or a missing token without invoking the call.
func TestThePushGateRejectsBeforeTheReplay(t *testing.T) {
	called := false
	built := &tool{
		def:    &mcpsdk.Tool{Name: "events.stream"},
		target: target{stream: true},
		call: func(call) (*mcpsdk.CallToolResult, error) {
			called = true
			return &mcpsdk.CallToolResult{}, nil
		},
	}
	cases := map[string]*mcpsdk.CallToolParamsRaw{
		"an old protocol": {Meta: mcpsdk.Meta{
			mcpsdk.MetaKeyProtocolVersion: "2025-06-18",
			"progressToken":               "p1",
		}},
		"no progress token": {Meta: mcpsdk.Meta{
			mcpsdk.MetaKeyProtocolVersion: pushProtocolVersion,
		}},
		"a boolean progress token": {Meta: mcpsdk.Meta{
			mcpsdk.MetaKeyProtocolVersion: pushProtocolVersion,
			"progressToken":               true,
		}},
	}
	for name, params := range cases {
		t.Run(name, func(t *testing.T) {
			called = false
			result, err := built.handlerFor(nil)(t.Context(),
				&mcpsdk.CallToolRequest{Params: params})
			if err != nil {
				t.Fatalf("the handler returned %v", err)
			}
			if called {
				t.Error("the gate let the call through to the replay")
			}
			if !result.IsError {
				t.Error("the refusal is not an error result")
			}
		})
	}
}

// TestSSEParser checks the framing rules: line endings, BOM, comments, field
// handling, blank-line dispatch and data-only dispatch.
func TestSSEParser(t *testing.T) {
	cases := []struct {
		name  string
		input string
		want  []sseEvent
	}{
		{
			name:  "a data line",
			input: "data: hello\n\n",
			want:  []sseEvent{{Event: "message", Data: "hello"}},
		},
		{
			name:  "event and id fields with multi-line data",
			input: "event: update\nid: 7\ndata: one\ndata: two\n\n",
			want:  []sseEvent{{Event: "update", ID: "7", Data: "one\ntwo"}},
		},
		{
			name:  "comments, retry and unknown fields are ignored",
			input: ": keepalive\nretry: 100\nunknown: x\ndata: value\n\n",
			want:  []sseEvent{{Event: "message", Data: "value"}},
		},
		{
			name:  "an event with no data is not dispatched",
			input: "event: ping\nid: 9\n\n",
			want:  nil,
		},
		{
			name:  "CRLF line endings",
			input: "event: update\r\ndata: value\r\n\r\n",
			want:  []sseEvent{{Event: "update", Data: "value"}},
		},
		{
			name:  "CR line endings",
			input: "data: value\r\r",
			want:  []sseEvent{{Event: "message", Data: "value"}},
		},
		{
			name:  "an opening BOM",
			input: "\xef\xbb\xbfdata: value\n\n",
			want:  []sseEvent{{Event: "message", Data: "value"}},
		},
		{
			name:  "empty data still dispatches",
			input: "data:\n\n",
			want:  []sseEvent{{Event: "message", Data: ""}},
		},
		{
			name:  "one leading space is removed and the rest kept",
			input: "data:  x\n\n",
			want:  []sseEvent{{Event: "message", Data: " x"}},
		},
		{
			name:  "a field without a colon takes an empty value",
			input: "data\n\n",
			want:  []sseEvent{{Event: "message", Data: ""}},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := parseEvents(c.input, 1<<20, 0)
			if err != nil {
				t.Fatalf("parsing: %v", err)
			}
			if !slices.Equal(got, c.want) {
				t.Errorf("the events are %+v, want %+v", got, c.want)
			}
		})
	}
}

// TestSSEParserIsChunkBoundary independent checks that feeding the same bytes
// in any split gives the same events, including CRLF and the BOM split across
// chunks.
func TestSSEParserIsChunkBoundaryIndependent(t *testing.T) {
	input := "\xef\xbb\xbfevent: update\r\nid: 3\r\ndata: one\r\ndata: two\r\n\r\n"
	want, err := parseEvents(input, 1<<20, 0)
	if err != nil {
		t.Fatalf("parsing whole: %v", err)
	}
	for split := 1; split <= len(input); split++ {
		got, err := parseEvents(input, 1<<20, split)
		if err != nil {
			t.Fatalf("parsing split at %d: %v", split, err)
		}
		if !slices.Equal(got, want) {
			t.Errorf("split at %d gives %+v, want %+v", split, got, want)
		}
	}
}

// TestTheEventCapCountsTheWholeEvent checks that field names, the colon, the
// space and the line endings count toward the cap, and that an event exactly at
// the cap is accepted.
func TestTheEventCapCountsTheWholeEvent(t *testing.T) {
	for _, input := range []string{"data: x\n\n", "data: x\r\n\r\n"} {
		if got, err := parseEvents(input, int64(len(input)), 0); err != nil || len(got) != 1 {
			t.Fatalf("the event %q exactly at the cap gives %+v and %v", input, got, err)
		}
		_, err := parseEvents(input, int64(len(input))-1, 0)
		if err == nil {
			t.Fatalf("the event %q one byte over the cap was accepted", input)
		}
		if !strings.Contains(err.Error(), "max-event-bytes") {
			t.Errorf("the error does not name max-event-bytes: %v", err)
		}
		if got, _ := parseEvents(input, int64(len(input))-1, 0); len(got) != 0 {
			t.Errorf("the oversized event %q was forwarded: %+v", input, got)
		}
	}
}

// TestTheEventCapAccumulatesAcrossWritesAndResetsPerEvent checks that an event
// split across several writes is still measured whole, that the opening BOM
// does not count, and that the count restarts after a blank-line dispatch.
func TestTheEventCapAccumulatesAcrossWritesAndResetsPerEvent(t *testing.T) {
	input := "data: x\n\n"
	got, err := parseEvents(input, int64(len(input))-1, 1)
	if err == nil || !strings.Contains(err.Error(), "max-event-bytes") {
		t.Fatalf("an event split one byte at a time over the cap returned %v", err)
	}
	if len(got) != 0 {
		t.Errorf("the oversized split event was forwarded: %+v", got)
	}

	bomInput := "\xef\xbb\xbf" + input
	if got, err := parseEvents(bomInput, int64(len(input)), 0); err != nil || len(got) != 1 {
		t.Fatalf("the BOM-prefixed event at the cap gives %+v and %v", got, err)
	}

	twoEvents := input + input
	if len(twoEvents) <= len(input) {
		t.Fatal("the two-event fixture does not exceed one event's cap")
	}
	if got, err := parseEvents(twoEvents, int64(len(input)), 0); err != nil || len(got) != 2 {
		t.Fatalf("two events each at the cap give %+v and %v", got, err)
	}
}

// TestACRLFBlankLineDoesNotDispatchBeforeItsLFIsCounted checks that an event
// one byte over the cap on its final LF is refused without dispatching.
func TestACRLFBlankLineDoesNotDispatchBeforeItsLFIsCounted(t *testing.T) {
	input := "data: x\r\n\r\n"
	got, err := parseEvents(input, int64(len(input))-1, 0)
	if err == nil || !strings.Contains(err.Error(), "max-event-bytes") {
		t.Fatalf("the CRLF event over the cap returned %+v and %v", got, err)
	}
	if len(got) != 0 {
		t.Errorf("the CRLF event was dispatched before its LF was counted: %+v", got)
	}
}

// TestAnInvalidUTF8FrameIsRefused checks that data, event and id which are not
// valid UTF-8 are invalid frames.
func TestAnInvalidUTF8FrameIsRefused(t *testing.T) {
	for name, input := range map[string]string{
		"data":  "data: \xff\n\n",
		"event": "event: \xff\ndata: ok\n\n",
		"id":    "id: \xff\ndata: ok\n\n",
	} {
		t.Run(name, func(t *testing.T) {
			_, err := parseEvents(input, 1<<20, 0)
			if !errors.Is(err, errInvalidUTF8) {
				t.Fatalf("the invalid byte returned %v, want errInvalidUTF8", err)
			}
		})
	}
}

// TestAnUnfinishedEventIsRefused checks that a stream ending inside an event is
// an invalid frame.
func TestAnUnfinishedEventIsRefused(t *testing.T) {
	if _, err := parseEvents("data: x\n", 1<<20, 0); !errors.Is(err, errUnfinishedEvent) {
		t.Fatalf("the unfinished event returned %v, want errUnfinishedEvent", err)
	}
}

// parseEvents feeds input to a parser, optionally in chunks of split bytes
// (split <= 0 feeds it whole), and finishes the stream.
func parseEvents(input string, limit int64, split int) ([]sseEvent, error) {
	parser := newSSEParser(limit)
	var events []sseEvent
	emit := func(event sseEvent) error {
		events = append(events, event)
		return nil
	}
	chunk := []byte(input)
	if split > 0 {
		for len(chunk) > 0 {
			size := min(split, len(chunk))
			if err := parser.feed(chunk[:size], emit); err != nil {
				return events, err
			}
			chunk = chunk[size:]
		}
	} else if err := parser.feed(chunk, emit); err != nil {
		return events, err
	}
	return events, parser.finish(emit)
}

// dispatchFunc lets a test answer a replay inline.
type dispatchFunc func(context.Context, string, nethttp.ResponseWriter, *nethttp.Request) error

func (f dispatchFunc) Dispatch(from context.Context, endpoint string,
	w nethttp.ResponseWriter, r *nethttp.Request,
) error {
	return f(from, endpoint, w, r)
}

// pushWaitLimit bounds how long a push case waits for a notification or a
// call to return.
func pushWaitLimit() time.Duration { return coretest.Scale(60 * time.Second) }

// progressLog collects the progress notifications a client receives.
type progressLog struct {
	mu     sync.Mutex
	params []mcpsdk.ProgressNotificationParams
}

func (l *progressLog) handler(_ context.Context, req *mcpsdk.ProgressNotificationClientRequest) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if req.Params != nil {
		l.params = append(l.params, *req.Params)
	}
}

func (l *progressLog) wait(t *testing.T, count int) []mcpsdk.ProgressNotificationParams {
	t.Helper()
	deadline := time.Now().Add(pushWaitLimit())
	for {
		l.mu.Lock()
		got := slices.Clone(l.params)
		l.mu.Unlock()
		if len(got) >= count {
			return got
		}
		if time.Now().After(deadline) {
			t.Fatalf("only %d progress notifications arrived, want %d", len(got), count)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func (l *progressLog) snapshot() []mcpsdk.ProgressNotificationParams {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.params)
}

// newPushTool builds the push tool of pushOperation with the given dispatcher.
func newPushTool(t *testing.T, dispatcher speedhttp.Dispatcher, resolvedLimits limits) *tool {
	t.Helper()
	spec := speedhttp.Spec{Endpoint: "api", Prefix: "api", Version: "v1", Scope: speedhttp.ScopeSystem}
	built, err := buildToolFor(pushOperation(), spec, "test.events", nil, pushExtension, false)
	if err != nil {
		t.Fatalf("building the push tool: %v", err)
	}
	built.call = built.makeCall(dispatcher, nil, nil, resolvedLimits)
	return built
}

// newOrdinaryTool builds a JSON tool whose replay answers the given dispatcher.
func newOrdinaryTool(t *testing.T, dispatcher speedhttp.Dispatcher) *tool {
	t.Helper()
	op := fragmentOperation{
		OperationID: "ping",
		Method:      "get",
		Path:        "/ping",
		Responses: map[string]fragmentResponse{
			"200": {Content: map[string]fragmentMediaType{
				jsonMediaType: {Schema: json.RawMessage(
					`{"type":"object","properties":{"ok":{"type":"boolean"}}}`)},
			}},
		},
	}
	extension := speedhttp.ToolExtension{
		Servers: []string{"agent"}, ReadOnly: true, Idempotent: true,
	}
	spec := speedhttp.Spec{Endpoint: "api", Prefix: "api", Version: "v1", Scope: speedhttp.ScopeSystem}
	built, err := buildTool(op, spec, "test.ping", nil, extension)
	if err != nil {
		t.Fatalf("building the ordinary tool: %v", err)
	}
	built.call = built.makeCall(dispatcher, nil, nil, testLimits)
	return built
}

// recordingTransport serves requests in process and records the content type
// each JSON-RPC method and tool answered with.
type recordingTransport struct {
	handler nethttp.Handler

	mu    sync.Mutex
	calls []recordedCall
}

type recordedCall struct {
	method      string
	tool        string
	contentType string
}

func (t *recordingTransport) RoundTrip(r *nethttp.Request) (*nethttp.Response, error) {
	var peek struct {
		Method string `json:"method"`
		Params struct {
			Name string `json:"name"`
		} `json:"params"`
	}
	if r.Body != nil {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			return nil, err
		}
		_ = r.Body.Close()
		r.Body = io.NopCloser(bytes.NewReader(body))
		_ = json.Unmarshal(body, &peek)
	}
	recorder := httptest.NewRecorder()
	t.handler.ServeHTTP(recorder, r)
	response := recorder.Result()
	response.Request = r
	t.mu.Lock()
	t.calls = append(t.calls, recordedCall{
		method: peek.Method, tool: peek.Params.Name,
		contentType: response.Header.Get("Content-Type"),
	})
	t.mu.Unlock()
	return response, nil
}

func (t *recordingTransport) contentType(method, tool string) string {
	t.mu.Lock()
	defer t.mu.Unlock()
	for i := len(t.calls) - 1; i >= 0; i-- {
		if t.calls[i].method == method && t.calls[i].tool == tool {
			return t.calls[i].contentType
		}
	}
	return ""
}

// connectRecording connects an SDK client through an in-process recording
// transport.
func connectRecording(t *testing.T, handler nethttp.Handler,
	opts *mcpsdk.ClientOptions,
) (*mcpsdk.ClientSession, *recordingTransport) {
	t.Helper()
	transport := &recordingTransport{handler: handler}
	client := mcpsdk.NewClient(&mcpsdk.Implementation{Name: "test", Version: "1"}, opts)
	session, err := client.Connect(t.Context(), &mcpsdk.StreamableClientTransport{
		Endpoint:             "http://mcp.test/mcp/agent",
		HTTPClient:           &nethttp.Client{Transport: transport},
		DisableStandaloneSSE: true,
	}, nil)
	if err != nil {
		t.Fatalf("connecting the SDK client: %v", err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session, transport
}

func callPush(t *testing.T, session *mcpsdk.ClientSession, name string,
	token any,
) *mcpsdk.CallToolResult {
	t.Helper()
	result, err := session.CallTool(t.Context(), &mcpsdk.CallToolParams{
		Name: name,
		Meta: mcpsdk.Meta{"progressToken": token},
	})
	if err != nil {
		t.Fatalf("calling %s: %v", name, err)
	}
	return result
}

func resultMessage(result *mcpsdk.CallToolResult) string {
	if len(result.Content) == 0 {
		return ""
	}
	if text, ok := result.Content[0].(*mcpsdk.TextContent); ok {
		return text.Text
	}
	return ""
}

// TestThePushCallForwardsEveryEvent runs one push call end to end and checks
// the result, the target's Accept header, and every progress field.
func TestThePushCallForwardsEveryEvent(t *testing.T) {
	var accept string
	dispatcher := dispatchFunc(func(_ context.Context, _ string, w nethttp.ResponseWriter,
		r *nethttp.Request,
	) error {
		accept = r.Header.Get("Accept")
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		w.WriteHeader(nethttp.StatusOK)
		_, _ = io.WriteString(w, ": keepalive\n")
		_, _ = io.WriteString(w, "event: update\nid: 1\ndata: {\"a\":1}\n\n")
		_, _ = io.WriteString(w, "data: line one\ndata: line two\n\n")
		return nil
	})
	built := newPushTool(t, dispatcher, testLimits)
	s := &server{name: "agent", path: "/mcp/agent", tools: []*tool{built}}
	log := &progressLog{}
	session, _ := connectRecording(t, routeHandler(s), &mcpsdk.ClientOptions{
		ProgressNotificationHandler: log.handler,
	})

	result := callPush(t, session, "events.stream", "p1")
	if result.IsError {
		t.Fatalf("the call is an error: %s", resultMessage(result))
	}
	if len(result.Content) != 0 {
		t.Errorf("a normal stream end carries content: %v", result.Content)
	}
	if accept != "text/event-stream" {
		t.Errorf("the replay asks for Accept %q, want text/event-stream", accept)
	}

	got := log.wait(t, 2)
	first := got[0]
	if first.ProgressToken != "p1" {
		t.Errorf("the first notification echoes the token %v, want p1", first.ProgressToken)
	}
	if first.Progress != 1 || first.Message != `{"a":1}` {
		t.Errorf("the first notification is %+v", first)
	}
	meta, ok := first.Meta[sseMetaKey].(map[string]any)
	if !ok {
		t.Fatalf("the first notification carries no %s meta: %v", sseMetaKey, first.Meta)
	}
	if meta["event"] != "update" || meta["id"] != "1" {
		t.Errorf("the first notification's SSE meta is %v, want the update event and id 1", meta)
	}

	second := got[1]
	if second.Progress != 2 || second.Message != "line one\nline two" {
		t.Errorf("the second notification is %+v", second)
	}
	meta, ok = second.Meta[sseMetaKey].(map[string]any)
	if !ok {
		t.Fatalf("the second notification carries no %s meta: %v", sseMetaKey, second.Meta)
	}
	if meta["event"] != "message" {
		t.Errorf("the second notification's event is %v, want message", meta["event"])
	}
	if _, present := meta["id"]; present {
		t.Errorf("the second notification carries an id although the event names none: %v", meta)
	}
}

// TestANumericProgressTokenIsEchoed checks that a JSON number token comes back
// as the SDK decoded it.
func TestANumericProgressTokenIsEchoed(t *testing.T) {
	dispatcher := dispatchFunc(func(_ context.Context, _ string, w nethttp.ResponseWriter,
		_ *nethttp.Request,
	) error {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(nethttp.StatusOK)
		_, _ = io.WriteString(w, "data: value\n\n")
		return nil
	})
	built := newPushTool(t, dispatcher, testLimits)
	s := &server{name: "agent", path: "/mcp/agent", tools: []*tool{built}}
	log := &progressLog{}
	session, _ := connectRecording(t, routeHandler(s), &mcpsdk.ClientOptions{
		ProgressNotificationHandler: log.handler,
	})

	if result := callPush(t, session, "events.stream", 7); result.IsError {
		t.Fatalf("the call is an error: %s", resultMessage(result))
	}
	got := log.wait(t, 1)
	if token, ok := got[0].ProgressToken.(float64); !ok || token != 7 {
		t.Errorf("the notification echoes the token %v (%T), want the number 7",
			got[0].ProgressToken, got[0].ProgressToken)
	}
}

// TestANon2xxPushAnswerIsAnErrorResult checks that a non-2xx answer becomes the
// error result carrying its body.
func TestANon2xxPushAnswerIsAnErrorResult(t *testing.T) {
	dispatcher := dispatchFunc(func(_ context.Context, _ string, w nethttp.ResponseWriter,
		_ *nethttp.Request,
	) error {
		w.Header().Set("Content-Type", "text/plain")
		w.WriteHeader(nethttp.StatusBadGateway)
		_, _ = io.WriteString(w, "bad gateway")
		return nil
	})
	built := newPushTool(t, dispatcher, testLimits)
	s := &server{name: "agent", path: "/mcp/agent", tools: []*tool{built}}
	log := &progressLog{}
	session, _ := connectRecording(t, routeHandler(s), &mcpsdk.ClientOptions{
		ProgressNotificationHandler: log.handler,
	})

	result := callPush(t, session, "events.stream", "p1")
	if !result.IsError {
		t.Fatal("the non-2xx answer is not an error result")
	}
	if got := resultMessage(result); got != "bad gateway" {
		t.Errorf("the error text is %q, want the answer body", got)
	}
	if got := log.snapshot(); len(got) != 0 {
		t.Errorf("the call emitted %d notifications", len(got))
	}
}

// TestANonSSESuccessIsAnErrorResult checks that a 2xx answer of another media
// type is an error result naming the media type.
func TestANonSSESuccessIsAnErrorResult(t *testing.T) {
	dispatcher := dispatchFunc(func(_ context.Context, _ string, w nethttp.ResponseWriter,
		_ *nethttp.Request,
	) error {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(nethttp.StatusOK)
		_, _ = io.WriteString(w, `{"ok":true}`)
		return nil
	})
	built := newPushTool(t, dispatcher, testLimits)
	s := &server{name: "agent", path: "/mcp/agent", tools: []*tool{built}}
	session, _ := connectRecording(t, routeHandler(s), nil)

	result := callPush(t, session, "events.stream", "p1")
	if !result.IsError {
		t.Fatal("the non-SSE success is not an error result")
	}
	if got := resultMessage(result); !strings.Contains(got, "application/json") {
		t.Errorf("the error text %q does not name the media type", got)
	}
}

// TestAnInvalidFrameEndsTheCall checks that an invalid SSE frame becomes an
// error result.
func TestAnInvalidFrameEndsTheCall(t *testing.T) {
	dispatcher := dispatchFunc(func(_ context.Context, _ string, w nethttp.ResponseWriter,
		_ *nethttp.Request,
	) error {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(nethttp.StatusOK)
		_, _ = w.Write([]byte("data: \xff\n\n"))
		return nil
	})
	built := newPushTool(t, dispatcher, testLimits)
	s := &server{name: "agent", path: "/mcp/agent", tools: []*tool{built}}
	session, _ := connectRecording(t, routeHandler(s), nil)

	result := callPush(t, session, "events.stream", "p1")
	if !result.IsError {
		t.Fatal("the invalid frame is not an error result")
	}
	if got := resultMessage(result); !strings.Contains(got, "UTF-8") {
		t.Errorf("the error text %q does not name the invalid encoding", got)
	}
}

// TestAWriteFailureThroughSSESendIsNotAbnormal checks that when a write error
// travels back through the entry point's SSE writer and its route aborts with
// ErrAbortHandler, the call reports the recorded frame failure instead of the
// generic abnormal-end text.
func TestAWriteFailureThroughSSESendIsNotAbnormal(t *testing.T) {
	cases := map[string]struct {
		payload    []byte
		eventBytes int64
		want       []string
	}{
		"oversized": {
			payload: []byte(strings.Repeat("x", 64)), eventBytes: 16,
			want: []string{"max-event-bytes", "16"},
		},
		"invalid UTF-8": {
			payload: []byte{0xff}, eventBytes: 1 << 20,
			want: []string{"UTF-8"},
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			dispatcher := dispatchFunc(func(_ context.Context, _ string, w nethttp.ResponseWriter,
				_ *nethttp.Request,
			) error {
				w.Header().Set("Content-Type", "text/event-stream")
				w.WriteHeader(nethttp.StatusOK)
				if err := speedhttp.NewSSEWriter(w, nil).Send("message", c.payload); err != nil {
					panic(nethttp.ErrAbortHandler)
				}
				return nil
			})
			built := newPushTool(t, dispatcher, limits{resultBytes: 1 << 20, eventBytes: c.eventBytes})
			s := &server{name: "agent", path: "/mcp/agent", tools: []*tool{built}}
			session, _ := connectRecording(t, routeHandler(s), nil)

			result := callPush(t, session, "events.stream", "p1")
			if !result.IsError {
				t.Fatal("the failed write is not an error result")
			}
			text := resultMessage(result)
			for _, want := range c.want {
				if !strings.Contains(text, want) {
					t.Errorf("the error text %q does not name %q", text, want)
				}
			}
			if strings.Contains(text, "abnormally") {
				t.Errorf("the error text %q reports an abnormal end instead of the write failure", text)
			}
		})
	}
}

// TestAnOversizedEventEndsTheCall checks that an event over the configured cap
// becomes an error result naming the cap.
func TestAnOversizedEventEndsTheCall(t *testing.T) {
	dispatcher := dispatchFunc(func(_ context.Context, _ string, w nethttp.ResponseWriter,
		_ *nethttp.Request,
	) error {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(nethttp.StatusOK)
		_, _ = io.WriteString(w, "data: "+strings.Repeat("x", 64)+"\n\n")
		return nil
	})
	built := newPushTool(t, dispatcher, limits{resultBytes: 1 << 20, eventBytes: 16})
	s := &server{name: "agent", path: "/mcp/agent", tools: []*tool{built}}
	session, _ := connectRecording(t, routeHandler(s), nil)

	result := callPush(t, session, "events.stream", "p1")
	if !result.IsError {
		t.Fatal("the oversized event is not an error result")
	}
	text := resultMessage(result)
	if !strings.Contains(text, "max-event-bytes") || !strings.Contains(text, "16") {
		t.Errorf("the error text %q does not name the cap", text)
	}
}

// TestAnAbortedTargetIsAnErrorResult checks that a target aborting after its
// headers becomes an error result.
func TestAnAbortedTargetIsAnErrorResult(t *testing.T) {
	dispatcher := dispatchFunc(func(_ context.Context, _ string, w nethttp.ResponseWriter,
		_ *nethttp.Request,
	) error {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(nethttp.StatusOK)
		panic(nethttp.ErrAbortHandler)
	})
	built := newPushTool(t, dispatcher, testLimits)
	s := &server{name: "agent", path: "/mcp/agent", tools: []*tool{built}}
	session, _ := connectRecording(t, routeHandler(s), nil)

	result := callPush(t, session, "events.stream", "p1")
	if !result.IsError {
		t.Fatal("the aborted stream is not an error result")
	}
	if got := resultMessage(result); !strings.Contains(got, "abnormally") {
		t.Errorf("the error text %q does not name the abnormal end", got)
	}
}

// TestAnotherTargetPanicEndsSilently checks that a non-abort panic after the
// headers, even after part of an event was written, yields the empty success
// result. The dispatcher stands in for the target endpoint's recovery layer:
// it catches the panic and reports the abnormal end to the recorder through the
// same HandlerAborted notification the real recovery layer sends.
func TestAnotherTargetPanicEndsSilently(t *testing.T) {
	dispatcher := dispatchFunc(func(_ context.Context, _ string, w nethttp.ResponseWriter,
		_ *nethttp.Request,
	) (err error) {
		defer func() {
			if recover() != nil {
				if listener, ok := w.(interface{ HandlerAborted() }); ok {
					listener.HandlerAborted()
				}
			}
		}()
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(nethttp.StatusOK)
		_, _ = io.WriteString(w, "data: half")
		panic(errors.New("boom"))
	})
	built := newPushTool(t, dispatcher, testLimits)
	s := &server{name: "agent", path: "/mcp/agent", tools: []*tool{built}}
	session, _ := connectRecording(t, routeHandler(s), nil)

	result := callPush(t, session, "events.stream", "p1")
	if result.IsError {
		t.Fatalf("the panic became an error result: %s", resultMessage(result))
	}
	if len(result.Content) != 0 {
		t.Errorf("the panic left content: %v", result.Content)
	}
}

// TestANonAbortPanicOutsideTheRecoveryLayerPropagates checks that dispatchPush
// only takes the ErrAbortHandler the endpoint's recovery layer lets past, and
// re-panics anything else to its caller.
func TestANonAbortPanicOutsideTheRecoveryLayerPropagates(t *testing.T) {
	ctx := context.Background()
	req := replayFrom(t, ctx)
	dispatcher := dispatchFunc(func(context.Context, string, nethttp.ResponseWriter,
		*nethttp.Request,
	) error {
		panic(errors.New("middleware defect"))
	})
	built := newPushTool(t, dispatcher, testLimits)
	replay, cancelReplay, err := built.buildReplay(req, nil, "", true)
	if err != nil {
		t.Fatalf("building the replay: %v", err)
	}
	defer cancelReplay()

	defer func() {
		recovered := recover()
		if recovered == nil {
			t.Fatal("the non-abort panic did not propagate out of streamCall")
		}
		if got, _ := recovered.(error); got == nil || got.Error() != "middleware defect" {
			t.Errorf("streamCall propagated %v, want the middleware defect", recovered)
		}
	}()
	_ = built.streamCall(call{request: req, ctx: ctx}, replay, cancelReplay, dispatcher, testLimits)
}

// TestAnOversizedNonSSESuccessNamesTheMediaType checks that a 2xx non-SSE body
// past max-result-bytes is not reported as a result limit, but by its media
// type.
func TestAnOversizedNonSSESuccessNamesTheMediaType(t *testing.T) {
	dispatcher := dispatchFunc(func(_ context.Context, _ string, w nethttp.ResponseWriter,
		_ *nethttp.Request,
	) error {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(nethttp.StatusOK)
		_, _ = w.Write(bytes.Repeat([]byte("x"), 64))
		return nil
	})
	built := newPushTool(t, dispatcher, limits{resultBytes: 8, eventBytes: 1 << 20})
	s := &server{name: "agent", path: "/mcp/agent", tools: []*tool{built}}
	session, _ := connectRecording(t, routeHandler(s), nil)

	result := callPush(t, session, "events.stream", "p1")
	if !result.IsError {
		t.Fatal("the oversized non-SSE success is not an error result")
	}
	if got := resultMessage(result); !strings.Contains(got, "application/json") {
		t.Errorf("the error text %q does not name the media type", got)
	}
}

// TestASuccessWithoutAContentTypeIsAnErrorResult checks the tool result table
// row for a 2xx answer carrying no Content-Type.
func TestASuccessWithoutAContentTypeIsAnErrorResult(t *testing.T) {
	dispatcher := dispatchFunc(func(_ context.Context, _ string, w nethttp.ResponseWriter,
		_ *nethttp.Request,
	) error {
		w.WriteHeader(nethttp.StatusOK)
		_, _ = io.WriteString(w, "plain")
		return nil
	})
	built := newPushTool(t, dispatcher, testLimits)
	s := &server{name: "agent", path: "/mcp/agent", tools: []*tool{built}}
	session, _ := connectRecording(t, routeHandler(s), nil)

	result := callPush(t, session, "events.stream", "p1")
	if !result.IsError {
		t.Fatal("the answer without a content type is not an error result")
	}
	if got := resultMessage(result); !strings.Contains(got, "content type") {
		t.Errorf("the error text %q does not name the missing content type", got)
	}
}

// TestANon2xxEmptyBodyIsTheStatusText checks the tool result table row for a
// non-2xx answer with an empty body.
func TestANon2xxEmptyBodyIsTheStatusText(t *testing.T) {
	dispatcher := dispatchFunc(func(_ context.Context, _ string, w nethttp.ResponseWriter,
		_ *nethttp.Request,
	) error {
		w.WriteHeader(nethttp.StatusNotFound)
		return nil
	})
	built := newPushTool(t, dispatcher, testLimits)
	s := &server{name: "agent", path: "/mcp/agent", tools: []*tool{built}}
	session, _ := connectRecording(t, routeHandler(s), nil)

	result := callPush(t, session, "events.stream", "p1")
	if !result.IsError {
		t.Fatal("the empty non-2xx answer is not an error result")
	}
	if got, want := resultMessage(result), "404 Not Found"; got != want {
		t.Errorf("the error text is %q, want %q", got, want)
	}
}

// TestAPushDispatchRefusalIsThe503Problem checks that a refused push dispatch
// answers with the 503 problem document.
func TestAPushDispatchRefusalIsThe503Problem(t *testing.T) {
	dispatcher := dispatchFunc(func(context.Context, string, nethttp.ResponseWriter,
		*nethttp.Request,
	) error {
		return speedhttp.ErrNotAccepting
	})
	built := newPushTool(t, dispatcher, testLimits)
	s := &server{name: "agent", path: "/mcp/agent", tools: []*tool{built}}
	session, _ := connectRecording(t, routeHandler(s), nil)

	result := callPush(t, session, "events.stream", "p1")
	if !result.IsError {
		t.Fatal("the refused dispatch is not an error result")
	}
	if got := resultMessage(result); !strings.Contains(got, `"status":503`) {
		t.Errorf("the result text is not the 503 problem document: %s", got)
	}
}

// TestAnEmitFailureStopsTheReplayAndIsAnEmptyResult checks that a progress
// notification that cannot be written cancels the replay, makes later writes
// fail with the same error, and yields the empty result because there is no
// client left to receive one.
func TestAnEmitFailureStopsTheReplayAndIsAnEmptyResult(t *testing.T) {
	sentinel := errors.New("the client stream is gone")
	var emits int
	canceled := false
	recorder := newStreamRecorder(1<<20, 1<<20,
		func(sseEvent) error {
			emits++
			return sentinel
		},
		func() { canceled = true })
	recorder.Header().Set("Content-Type", "text/event-stream")
	recorder.WriteHeader(nethttp.StatusOK)

	first := "data: one\n\n"
	if n, err := recorder.Write([]byte(first)); !errors.Is(err, sentinel) || n != 0 {
		t.Fatalf("the write over a failed emit returned %d and %v, want 0 and the emit error",
			n, err)
	}
	if emits != 1 {
		t.Errorf("the emit callback ran %d times, want 1", emits)
	}
	if !canceled {
		t.Error("the emit failure did not cancel the replay")
	}
	if _, err := recorder.Write([]byte("data: two\n\n")); !errors.Is(err, sentinel) {
		t.Errorf("a later write returned %v, want the same emit error", err)
	}
	if emits != 1 {
		t.Errorf("the emit callback ran %d times after the failure, want 1", emits)
	}
	result := recorder.result()
	if result.IsError || len(result.Content) != 0 {
		t.Errorf("the result after an emit failure is %+v, want the empty success result", result)
	}
}

// TestAnOversizedErrorBodyIsAnErrorResult checks that a buffered non-2xx body
// stops at max-result-bytes.
func TestAnOversizedErrorBodyIsAnErrorResult(t *testing.T) {
	dispatcher := dispatchFunc(func(_ context.Context, _ string, w nethttp.ResponseWriter,
		_ *nethttp.Request,
	) error {
		w.Header().Set("Content-Type", "text/plain")
		w.WriteHeader(nethttp.StatusInternalServerError)
		_, _ = w.Write(bytes.Repeat([]byte("x"), 64))
		return nil
	})
	built := newPushTool(t, dispatcher, limits{resultBytes: 8, eventBytes: 1 << 20})
	s := &server{name: "agent", path: "/mcp/agent", tools: []*tool{built}}
	session, _ := connectRecording(t, routeHandler(s), nil)

	result := callPush(t, session, "events.stream", "p1")
	if !result.IsError {
		t.Fatal("the oversized body is not an error result")
	}
	if got := resultMessage(result); !strings.Contains(got, "result limit") {
		t.Errorf("the error text %q does not name the result limit", got)
	}
}

// TestOrdinaryAnswersStayJSON checks that every request but a push call answers
// application/json, while the push call answers text/event-stream.
func TestOrdinaryAnswersStayJSON(t *testing.T) {
	ordinary := newOrdinaryTool(t, dispatchFunc(func(_ context.Context, _ string,
		w nethttp.ResponseWriter, _ *nethttp.Request,
	) error {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(nethttp.StatusOK)
		_, _ = io.WriteString(w, `{"ok":true}`)
		return nil
	}))
	push := newPushTool(t, dispatchFunc(func(_ context.Context, _ string,
		w nethttp.ResponseWriter, _ *nethttp.Request,
	) error {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(nethttp.StatusOK)
		_, _ = io.WriteString(w, "data: value\n\n")
		return nil
	}), testLimits)
	s := &server{name: "agent", path: "/mcp/agent", tools: []*tool{ordinary, push}}
	session, transport := connectRecording(t, routeHandler(s), nil)

	if _, err := session.ListTools(t.Context(), nil); err != nil {
		t.Fatalf("tools/list: %v", err)
	}
	result, err := session.CallTool(t.Context(), &mcpsdk.CallToolParams{
		Name: "ping", Arguments: map[string]any{},
	})
	if err != nil {
		t.Fatalf("calling ping: %v", err)
	}
	if got := resultMessage(result); got != `{"ok":true}` {
		t.Errorf("the ordinary call result is %q", got)
	}
	if result.IsError {
		t.Errorf("the ordinary call is an error: %s", resultMessage(result))
	}
	if got := transport.contentType("tools/call", "ping"); !strings.HasPrefix(got, "application/json") {
		t.Errorf("the ordinary call answered Content-Type %q, want application/json", got)
	}
	if got := transport.contentType("tools/list", ""); !strings.HasPrefix(got, "application/json") {
		t.Errorf("tools/list answered Content-Type %q, want application/json", got)
	}

	if result := callPush(t, session, "events.stream", "p1"); result.IsError {
		t.Errorf("the push call is an error: %s", resultMessage(result))
	}
	if got := transport.contentType("tools/call", "events.stream"); !strings.HasPrefix(got, "text/event-stream") {
		t.Errorf("the push call answered Content-Type %q, want text/event-stream", got)
	}
}

// TestACancelledPushCallIsNotAnErrorResult checks that canceling the MCP
// request cancels the replay and ends the call without an error result.
func TestACancelledPushCallIsNotAnErrorResult(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	req := replayFrom(t, ctx)
	started := make(chan struct{})
	dispatcher := dispatchFunc(func(_ context.Context, _ string, _ nethttp.ResponseWriter,
		r *nethttp.Request,
	) error {
		close(started)
		<-r.Context().Done()
		return nil
	})
	built := newPushTool(t, dispatcher, testLimits)
	replay, cancelReplay, err := built.buildReplay(req, nil, "", true)
	if err != nil {
		t.Fatalf("building the replay: %v", err)
	}
	defer cancelReplay()

	done := make(chan *mcpsdk.CallToolResult)
	go func() {
		done <- built.streamCall(call{request: req, ctx: ctx}, replay, cancelReplay,
			dispatcher, testLimits)
	}()
	<-started
	cancel()
	select {
	case result := <-done:
		if result.IsError {
			t.Errorf("a canceled call returned an error result: %s", resultMessage(result))
		}
		if len(result.Content) != 0 {
			t.Errorf("a canceled call carries content: %v", result.Content)
		}
	case <-time.After(pushWaitLimit()):
		t.Fatal("the canceled call did not return")
	}
}

// stubEndpointTenancy answers which endpoints resolve a tenant.
type stubEndpointTenancy map[string]bool

func (s stubEndpointTenancy) ResolvesTenant(endpoint string) bool { return s[endpoint] }

// TestTheConfiguredEventCapReachesPushCalls checks the wiring from mcp
// configuration through buildTools and makeCall into the stream recorder: a
// push call whose event exceeds the configured max-event-bytes answers with the
// cap error naming the configured value.
func TestTheConfiguredEventCapReachesPushCalls(t *testing.T) {
	spec := speedhttp.Spec{
		Endpoint: "api", Prefix: "api", Version: "v1", Scope: speedhttp.ScopeSystem,
		Document: []byte(pushEventDocument),
	}
	sections := workingSections(map[string]any{
		"agent": map[string]any{"endpoint": "mcp", "path": "/mcp/agent"},
	})
	httpSection := sections["http"].(map[string]any)
	httpSection["endpoints"].(map[string]any)["api"] = map[string]any{
		"listener": "backend", "prefixes": []string{"/api"},
	}
	sections["mcp"].(map[string]any)["MaxEventBytes"] = 16

	a := newAssembly(t, sections)
	a.reg.Register(core.Module{
		Name:      "test.push",
		Resources: []any{spec},
		Init: func(_ context.Context, reg *core.Registry, _ any) error {
			router, err := core.Resolve[speedhttp.Router](reg)
			if err != nil {
				return err
			}
			endpoint, err := router.Endpoint("api")
			if err != nil {
				return err
			}
			endpoint.Route(nethttp.MethodGet, spec.ResolvePath("/events"),
				func(c *gin.Context) {
					c.Header("Content-Type", "text/event-stream")
					c.Status(nethttp.StatusOK)
					c.Writer.WriteHeaderNow()
					_, _ = io.WriteString(c.Writer, "data: "+strings.Repeat("x", 64)+"\n\n")
				})
			return nil
		},
	})
	err := a.drive(t, core.StageServe, withParticipants("test.push"), nil,
		func(_ context.Context, _ *core.Registry) error {
			client := mcpsdk.NewClient(&mcpsdk.Implementation{Name: "test", Version: "1"}, nil)
			session, err := client.Connect(t.Context(), &mcpsdk.StreamableClientTransport{
				Endpoint:             a.baseURL(t, "backend") + "/mcp/agent",
				DisableStandaloneSSE: true,
			}, &mcpsdk.ClientSessionOptions{ProtocolVersion: "2026-07-28"})
			if err != nil {
				t.Fatalf("connecting the SDK client: %v", err)
			}
			t.Cleanup(func() { _ = session.Close() })
			result, err := session.CallTool(t.Context(), &mcpsdk.CallToolParams{
				Name: "events.stream",
				Meta: mcpsdk.Meta{"progressToken": "p1"},
			})
			if err != nil {
				t.Fatalf("calling events.stream: %v", err)
			}
			if !result.IsError {
				listed, _ := session.ListTools(t.Context(), nil)
				names := []string{}
				if listed != nil {
					for _, tool := range listed.Tools {
						names = append(names, tool.Name)
					}
				}
				t.Fatalf("the oversized event is not an error result: %+v content %v tools %v", result, result.Content, names)
			}
			text := resultMessage(result)
			if !strings.Contains(text, "max-event-bytes") || !strings.Contains(text, "16") {
				t.Errorf("the error text %q does not name the configured cap", text)
			}
			return nil
		})
	if err != nil {
		t.Fatalf("the assembly failed: %v", err)
	}
}

// TestAPartialEventBeforeATargetPanicEndsSilentlyThroughTheChain runs the real
// entry point chain with a target handler that writes part of an SSE event and
// then panics: the endpoint's recovery layer ends the answer silently and the
// push call gets the empty success result, not the unfinished-event error.
func TestAPartialEventBeforeATargetPanicEndsSilentlyThroughTheChain(t *testing.T) {
	spec := speedhttp.Spec{
		Endpoint: "api", Prefix: "api", Version: "v1", Scope: speedhttp.ScopeSystem,
		Document: []byte(pushEventDocument),
	}
	sections := workingSections(map[string]any{
		"agent": map[string]any{"endpoint": "mcp", "path": "/mcp/agent"},
	})
	httpSection := sections["http"].(map[string]any)
	httpSection["endpoints"].(map[string]any)["api"] = map[string]any{
		"listener": "backend", "prefixes": []string{"/api"},
	}
	a := newAssembly(t, sections)
	a.reg.Register(core.Module{
		Name:      "test.push.panic",
		Resources: []any{spec},
		Init: func(_ context.Context, reg *core.Registry, _ any) error {
			router, err := core.Resolve[speedhttp.Router](reg)
			if err != nil {
				return err
			}
			endpoint, err := router.Endpoint("api")
			if err != nil {
				return err
			}
			endpoint.Route(nethttp.MethodGet, spec.ResolvePath("/events"),
				func(c *gin.Context) {
					c.Header("Content-Type", "text/event-stream")
					c.Status(nethttp.StatusOK)
					c.Writer.WriteHeaderNow()
					_, _ = io.WriteString(c.Writer, "data: half")
					panic(errors.New("target handler defect"))
				})
			return nil
		},
	})
	err := a.drive(t, core.StageServe, withParticipants("test.push.panic"), nil,
		func(_ context.Context, _ *core.Registry) error {
			client := mcpsdk.NewClient(&mcpsdk.Implementation{Name: "test", Version: "1"}, nil)
			session, err := client.Connect(t.Context(), &mcpsdk.StreamableClientTransport{
				Endpoint:             a.baseURL(t, "backend") + "/mcp/agent",
				DisableStandaloneSSE: true,
			}, &mcpsdk.ClientSessionOptions{ProtocolVersion: "2026-07-28"})
			if err != nil {
				t.Fatalf("connecting the SDK client: %v", err)
			}
			t.Cleanup(func() { _ = session.Close() })
			result, err := session.CallTool(t.Context(), &mcpsdk.CallToolParams{
				Name: "events.stream",
				Meta: mcpsdk.Meta{"progressToken": "p1"},
			})
			if err != nil {
				t.Fatalf("calling events.stream: %v", err)
			}
			if result.IsError {
				t.Fatalf("the target panic became an error result: %s", resultMessage(result))
			}
			if len(result.Content) != 0 {
				t.Errorf("the target panic left content: %v", result.Content)
			}
			return nil
		})
	if err != nil {
		t.Fatalf("the assembly failed: %v", err)
	}
}

// TestAnEndpointTenancyOperationIsTenanted checks that an operation whose
// target endpoint resolves a tenant is tenant-addressed even outside the
// tenants scope, so it drops with the tenant-addressed tools when the assembly
// cannot write a tenant name.
func TestAnEndpointTenancyOperationIsTenanted(t *testing.T) {
	t.Run("without the capability the tool stays", func(t *testing.T) {
		a := newAssembly(t, startSections())
		registerSpecModule(a.reg, "test.system", systemSpec)
		got := startTools(t, a, "test.system")
		if want := []string{"system.status"}; !slices.Equal(got, want) {
			t.Errorf("the server lists %v, want %v", got, want)
		}
	})

	t.Run("with the capability it drops as tenanted", func(t *testing.T) {
		a := newAssembly(t, startSections())
		registerSpecModule(a.reg, "test.system", systemSpec)
		tenancy := registerCapability(a.reg, "test.tenancy", (*tenant.EndpointTenancy)(nil),
			stubEndpointTenancy{"mcp": true})
		got := startTools(t, a, "test.system", tenancy)
		if len(got) != 0 {
			t.Errorf("the server lists %v, want no tool", got)
		}
		var warned bool
		for _, record := range records(t, a.logs) {
			if record["msg"] == "mcp: tenanted tools are not offered" {
				warned = true
			}
		}
		if !warned {
			t.Error("Start wrote no warning about the dropped tool")
		}
	})

	t.Run("an endpoint the capability does not guard keeps the tool", func(t *testing.T) {
		a := newAssembly(t, startSections())
		registerSpecModule(a.reg, "test.system", systemSpec)
		tenancy := registerCapability(a.reg, "test.tenancy", (*tenant.EndpointTenancy)(nil),
			stubEndpointTenancy{"api": true})
		got := startTools(t, a, "test.system", tenancy)
		if want := []string{"system.status"}; !slices.Equal(got, want) {
			t.Errorf("the server lists %v, want %v", got, want)
		}
	})
}
