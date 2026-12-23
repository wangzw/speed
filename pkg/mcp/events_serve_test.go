package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	nethttp "net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"

	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/core/coretest"
	speedhttp "github.com/vislake/speed/pkg/http"
	"github.com/vislake/speed/pkg/mcp/events"
	"github.com/vislake/speed/pkg/mcp/eventsclient"
	"github.com/vislake/speed/pkg/mcp/manifest"
)

const serveTestEventName = "orders.order_shipped"

func serveTestKind(t *testing.T, typ events.Type, source events.Source,
	check func(context.Context, *nethttp.Request, json.RawMessage) (verdict, error),
) *eventType {
	t.Helper()
	return &eventType{
		declared:  typ,
		arguments: streamRequestTestSchema(t, string(typ.Arguments)),
		check:     check,
		source:    source,
	}
}

func serveTestAllowGuard(context.Context, *nethttp.Request, json.RawMessage) (verdict, error) {
	return verdict{}, nil
}

func serveTestType(name, title string) events.Type {
	return events.Type{
		Name:        name,
		Title:       title,
		Description: "The event " + name + ".",
		Servers:     []string{"agent"},
		Arguments:   json.RawMessage(`{"type":"object","properties":{"task":{"type":"string"}}}`),
		Payload:     json.RawMessage(`{"type":"object","properties":{"id":{"type":"string"}}}`),
		Guard:       "orders.listOrders",
	}
}

func serveTestServer(kinds ...*eventType) *server {
	return &server{
		name:          "agent",
		path:          "/mcp/agent",
		events:        kinds,
		maxEventBytes: defaultMaxEventBytes,
		guardEvery:    5 * time.Minute,
	}
}

func serveTestJSON(t *testing.T, value any) string {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("encoding the JSON-RPC message: %v", err)
	}
	return string(encoded)
}

func serveTestModernBody(t *testing.T, id any, method string, extra map[string]any,
	extraMeta map[string]any,
) string {
	t.Helper()
	meta := map[string]any{
		"io.modelcontextprotocol/protocolVersion":    "2026-07-28",
		"io.modelcontextprotocol/clientCapabilities": map[string]any{},
		"io.modelcontextprotocol/clientInfo":         map[string]any{"name": "test", "version": "1"},
	}
	for name, value := range extraMeta {
		meta[name] = value
	}
	params := map[string]any{"_meta": meta}
	for name, value := range extra {
		params[name] = value
	}
	message := map[string]any{
		"jsonrpc": "2.0",
		"method":  method,
		"params":  params,
	}
	if id != nil {
		message["id"] = id
	}
	return serveTestJSON(t, message)
}

func serveTestModernHeaders(method, name string) map[string]string {
	headers := map[string]string{
		"Mcp-Protocol-Version": "2026-07-28",
		"Mcp-Method":           method,
	}
	if name != "" {
		headers["Mcp-Name"] = name
	}
	return headers
}

func serveTestPost(t *testing.T, handler nethttp.Handler, body string,
	headers map[string]string,
) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(nethttp.MethodPost, "/mcp/agent", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, req)
	return recorder
}

func serveTestDecodeObject(t *testing.T, body []byte) map[string]any {
	t.Helper()
	var decoded map[string]any
	if err := json.Unmarshal(body, &decoded); err != nil {
		t.Fatalf("decoding the JSON answer %q: %v", body, err)
	}
	return decoded
}

func serveTestCapabilities(t *testing.T, body []byte) map[string]any {
	t.Helper()
	answer := serveTestDecodeObject(t, body)
	result, ok := answer["result"].(map[string]any)
	if !ok {
		t.Fatalf("the answer carries no result: %s", body)
	}
	capabilities, ok := result["capabilities"].(map[string]any)
	if !ok {
		t.Fatalf("the answer carries no capabilities: %s", body)
	}
	return capabilities
}

func serveTestExtensions(t *testing.T, capabilities map[string]any) map[string]any {
	t.Helper()
	raw, present := capabilities["extensions"]
	if !present {
		return nil
	}
	extensions, ok := raw.(map[string]any)
	if !ok {
		t.Fatalf("the extensions capability is %v, not an object", raw)
	}
	return extensions
}

// TestModernDiscoveryDeclaresTheEventsExtensionOnlyWhenOffered checks that
// server/discover at 2026-07-28 declares the extension with empty settings,
// while a legacy initialize and a server without event types do not.
func TestModernDiscoveryDeclaresTheEventsExtensionOnlyWhenOffered(t *testing.T) {
	t.Run("discover on a server with event types", func(t *testing.T) {
		kind := serveTestKind(t, serveTestType(serveTestEventName, ""), newFakeSource(), serveTestAllowGuard)
		s := serveTestServer(kind)
		recorder := serveTestPost(t, routeHandler(s),
			serveTestModernBody(t, 1, "server/discover", nil, nil),
			serveTestModernHeaders("server/discover", ""))
		if recorder.Code != nethttp.StatusOK {
			t.Fatalf("server/discover answered %d: %s", recorder.Code, recorder.Body.String())
		}
		extensions := serveTestExtensions(t, serveTestCapabilities(t, recorder.Body.Bytes()))
		settings, present := extensions[eventsclient.ExtensionID]
		if !present {
			t.Fatalf("the capabilities do not declare %s: %s", eventsclient.ExtensionID,
				recorder.Body.String())
		}
		object, ok := settings.(map[string]any)
		if !ok || len(object) != 0 {
			t.Errorf("the extension settings are %v, want an empty object", settings)
		}
	})

	t.Run("initialize at 2025-11-25 on a server with event types", func(t *testing.T) {
		kind := serveTestKind(t, serveTestType(serveTestEventName, ""), newFakeSource(), serveTestAllowGuard)
		s := serveTestServer(kind)
		body := serveTestJSON(t, map[string]any{
			"jsonrpc": "2.0", "id": 1, "method": "initialize",
			"params": map[string]any{
				"protocolVersion": "2025-11-25",
				"capabilities":    map[string]any{},
				"clientInfo":      map[string]any{"name": "test", "version": "1"},
			},
		})
		recorder := serveTestPost(t, routeHandler(s), body,
			map[string]string{"Mcp-Protocol-Version": "2025-11-25"})
		if recorder.Code != nethttp.StatusOK {
			t.Fatalf("initialize answered %d: %s", recorder.Code, recorder.Body.String())
		}
		extensions := serveTestExtensions(t, serveTestCapabilities(t, recorder.Body.Bytes()))
		if _, present := extensions[eventsclient.ExtensionID]; present {
			t.Errorf("the legacy initialize answer declares %s: %s", eventsclient.ExtensionID,
				recorder.Body.String())
		}
	})

	t.Run("discover on a server without event types", func(t *testing.T) {
		s := serveTestServer()
		recorder := serveTestPost(t, routeHandler(s),
			serveTestModernBody(t, 1, "server/discover", nil, nil),
			serveTestModernHeaders("server/discover", ""))
		if recorder.Code != nethttp.StatusOK {
			t.Fatalf("server/discover answered %d: %s", recorder.Code, recorder.Body.String())
		}
		extensions := serveTestExtensions(t, serveTestCapabilities(t, recorder.Body.Bytes()))
		if _, present := extensions[eventsclient.ExtensionID]; present {
			t.Errorf("a server without event types declares %s: %s", eventsclient.ExtensionID,
				recorder.Body.String())
		}
	})
}

// TestEventsListReturnsEveryTypeInOnePage checks the fields of events/list, its
// name order, and its refusal of a page cursor.
func TestEventsListReturnsEveryTypeInOnePage(t *testing.T) {
	zeta := serveTestType("orders.zeta", "Zeta")
	alpha := serveTestType("orders.alpha", "")
	zeta.Arguments = json.RawMessage(`{"type":"object","properties":{"z":{"type":"string"}}}`)
	zeta.Payload = json.RawMessage(`{"type":"object","properties":{"id":{"type":"string"}}}`)
	alpha.Arguments = json.RawMessage(`{"type":"object","properties":{"a":{"type":"number"}}}`)
	alpha.Payload = json.RawMessage(`{"type":"object","properties":{"ok":{"type":"boolean"}}}`)
	s := serveTestServer(
		serveTestKind(t, zeta, newFakeSource(), serveTestAllowGuard),
		serveTestKind(t, alpha, newFakeSource(), serveTestAllowGuard),
	)

	t.Run("all types in name order", func(t *testing.T) {
		recorder := serveTestPost(t, routeHandler(s),
			serveTestModernBody(t, 7, eventsclient.MethodList, nil, nil),
			serveTestModernHeaders(eventsclient.MethodList, ""))
		if recorder.Code != nethttp.StatusOK {
			t.Fatalf("events/list answered %d: %s", recorder.Code, recorder.Body.String())
		}
		answer := serveTestDecodeObject(t, recorder.Body.Bytes())
		result, ok := answer["result"].(map[string]any)
		if !ok {
			t.Fatalf("events/list carries no result: %s", recorder.Body.String())
		}
		if result["resultType"] != "complete" {
			t.Errorf("events/list resultType is %v, want complete", result["resultType"])
		}
		if _, present := result["nextCursor"]; present {
			t.Errorf("events/list carries a nextCursor: %s", recorder.Body.String())
		}
		rawEvents, ok := result["events"].([]any)
		if !ok {
			t.Fatalf("events/list carries no events array: %s", recorder.Body.String())
		}
		if len(rawEvents) != 2 {
			t.Fatalf("events/list carries %d types, want 2", len(rawEvents))
		}
		first := rawEvents[0].(map[string]any)
		second := rawEvents[1].(map[string]any)
		if first["name"] != "orders.alpha" || second["name"] != "orders.zeta" {
			t.Errorf("events/list order is %v, %v, want orders.alpha then orders.zeta",
				first["name"], second["name"])
		}
		if _, present := first["title"]; present {
			t.Errorf("the type without a title carries one: %v", first["title"])
		}
		if second["title"] != "Zeta" {
			t.Errorf("the type's title is %v, want Zeta", second["title"])
		}
		if second["description"] != zeta.Description {
			t.Errorf("the type's description is %v, want %q", second["description"],
				zeta.Description)
		}
		if got := first["delivery"]; !reflect.DeepEqual(got, []any{"push"}) {
			t.Errorf("the type's delivery is %v, want [push]", got)
		}
		assertSchemaMatches := func(t *testing.T, label string, got any, want json.RawMessage) {
			t.Helper()
			gotJSON, err := json.Marshal(got)
			if err != nil {
				t.Fatalf("encoding %s: %v", label, err)
			}
			var gotValue, wantValue any
			if err := json.Unmarshal(gotJSON, &gotValue); err != nil {
				t.Fatalf("decoding %s: %v", label, err)
			}
			if err := json.Unmarshal(want, &wantValue); err != nil {
				t.Fatalf("decoding declared %s: %v", label, err)
			}
			if !reflect.DeepEqual(gotValue, wantValue) {
				t.Errorf("%s is %v, want %v", label, gotValue, wantValue)
			}
		}
		for index, kind := range []events.Type{alpha, zeta} {
			entry := rawEvents[index].(map[string]any)
			assertSchemaMatches(t, kind.Name+" inputSchema", entry["inputSchema"], kind.Arguments)
			assertSchemaMatches(t, kind.Name+" payloadSchema", entry["payloadSchema"], kind.Payload)
		}
	})

	t.Run("absent, null and empty cursor give the same page", func(t *testing.T) {
		var wantBody string
		for _, tc := range []struct {
			name      string
			cursor    any
			isPresent bool
		}{
			{name: "absent"},
			{name: "null", cursor: nil, isPresent: true},
			{name: "empty string", cursor: "", isPresent: true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				extra := map[string]any{}
				if tc.isPresent {
					extra["cursor"] = tc.cursor
				}
				recorder := serveTestPost(t, routeHandler(s),
					serveTestModernBody(t, 7, eventsclient.MethodList, extra, nil),
					serveTestModernHeaders(eventsclient.MethodList, ""))
				if recorder.Code != nethttp.StatusOK {
					t.Fatalf("events/list with a %s cursor answered %d: %s", tc.name,
						recorder.Code, recorder.Body.String())
				}
				if wantBody == "" {
					wantBody = recorder.Body.String()
					return
				}
				if got := recorder.Body.String(); got != wantBody {
					t.Errorf("events/list with a %s cursor answered %s, want %s", tc.name,
						got, wantBody)
				}
			})
		}
	})

	t.Run("another cursor is invalid params", func(t *testing.T) {
		for _, cursor := range []any{"page-2", 42} {
			t.Run(serveTestJSON(t, cursor), func(t *testing.T) {
				recorder := serveTestPost(t, routeHandler(s),
					serveTestModernBody(t, "page", eventsclient.MethodList,
						map[string]any{"cursor": cursor}, nil),
					serveTestModernHeaders(eventsclient.MethodList, ""))
				if recorder.Code != nethttp.StatusBadRequest {
					t.Fatalf("events/list with a cursor answered %d: %s", recorder.Code,
						recorder.Body.String())
				}
				answer := serveTestDecodeObject(t, recorder.Body.Bytes())
				if answer["id"] != "page" {
					t.Errorf("the refusal id is %v, want page", answer["id"])
				}
				errorObject, ok := answer["error"].(map[string]any)
				if !ok {
					t.Fatalf("the answer carries no error: %s", recorder.Body.String())
				}
				if code, _ := errorObject["code"].(float64); code != -32602 {
					t.Errorf("the cursor refusal code is %v, want -32602", errorObject["code"])
				}
			})
		}
	})
}

// TestOlderProtocolsAndUnsupportedMethodsStayUnknown checks that the methods
// an older protocol never sees, and the delivery modes this server does not
// offer, get the same unknown-method answer as a server without event types.
func TestOlderProtocolsAndUnsupportedMethodsStayUnknown(t *testing.T) {
	offered := serveTestServer(serveTestKind(t, serveTestType(serveTestEventName, ""),
		newFakeSource(), serveTestAllowGuard))
	plain := serveTestServer()

	t.Run("extension methods at 2025-11-25", func(t *testing.T) {
		for _, method := range []string{
			eventsclient.MethodList, eventsclient.MethodStream, "events/poll",
			"events/subscribe", "events/unsubscribe",
		} {
			t.Run(method, func(t *testing.T) {
				params := map[string]any{}
				if method == eventsclient.MethodStream {
					params = map[string]any{
						"name":      serveTestEventName,
						"arguments": map[string]any{"task": "42"},
					}
				}
				body := serveTestJSON(t, map[string]any{
					"jsonrpc": "2.0", "id": 3, "method": method, "params": params,
				})
				headers := map[string]string{"Mcp-Protocol-Version": "2025-11-25"}
				want := serveTestPost(t, routeHandler(plain), body, headers)
				got := serveTestPost(t, routeHandler(offered), body, headers)
				if got.Code != want.Code || got.Body.String() != want.Body.String() ||
					!reflect.DeepEqual(got.Header(), want.Header()) {
					t.Errorf("the types server answered %d %q %v, and the plain server %d %q %v",
						got.Code, got.Body.String(), got.Header(), want.Code,
						want.Body.String(), want.Header())
				}
				if strings.Contains(got.Body.String(), "data:") {
					t.Errorf("the legacy %s request got an SSE answer: %s", method,
						got.Body.String())
				}
			})
		}
	})

	t.Run("unsupported events methods at 2026-07-28", func(t *testing.T) {
		for _, method := range []string{"events/poll", "events/subscribe", "events/unsubscribe"} {
			t.Run(method, func(t *testing.T) {
				body := serveTestModernBody(t, 4, method, map[string]any{
					"name": serveTestEventName, "arguments": map[string]any{"task": "42"},
				}, nil)
				headers := serveTestModernHeaders(method, serveTestEventName)
				want := serveTestPost(t, routeHandler(plain), body, headers)
				got := serveTestPost(t, routeHandler(offered), body, headers)
				if got.Code != want.Code || got.Body.String() != want.Body.String() ||
					!reflect.DeepEqual(got.Header(), want.Header()) {
					t.Errorf("the types server answered %d %q %v, and the plain server %d %q %v",
						got.Code, got.Body.String(), got.Header(), want.Code,
						want.Body.String(), want.Header())
				}
			})
		}
	})

	t.Run("events/list on a server without types", func(t *testing.T) {
		body := serveTestModernBody(t, 5, eventsclient.MethodList, nil, nil)
		headers := serveTestModernHeaders(eventsclient.MethodList, "")
		got := serveTestPost(t, routeHandler(plain), body, headers)
		if got.Code != nethttp.StatusNotFound {
			t.Errorf("events/list on a server without types answered %d, want 404: %s",
				got.Code, got.Body.String())
		}
		answer := serveTestDecodeObject(t, got.Body.Bytes())
		errorObject, ok := answer["error"].(map[string]any)
		if !ok {
			t.Fatalf(" events/list carries no error: %s", got.Body.String())
		}
		if code, _ := errorObject["code"].(float64); code != -32601 {
			t.Errorf("events/list on a server without types answered code %v, want -32601",
				errorObject["code"])
		}
	})

	t.Run("events/stream on a server without event types", func(t *testing.T) {
		body := serveTestModernBody(t, 6, eventsclient.MethodStream, map[string]any{
			"name": serveTestEventName, "arguments": map[string]any{"task": "42"},
		}, nil)
		headers := serveTestModernHeaders(eventsclient.MethodStream, serveTestEventName)
		got := serveTestPost(t, routeHandler(plain), body, headers)
		if got.Code != nethttp.StatusNotFound {
			t.Errorf("events/stream on a server without types answered %d, want 404: %s",
				got.Code, got.Body.String())
		}
		answer := serveTestDecodeObject(t, got.Body.Bytes())
		errorObject, ok := answer["error"].(map[string]any)
		if !ok {
			t.Fatalf("events/stream carries no error: %s", got.Body.String())
		}
		if code, _ := errorObject["code"].(float64); code != -32601 {
			t.Errorf("events/stream on a server without types answered code %v, want -32601",
				errorObject["code"])
		}
		if strings.Contains(got.Body.String(), "data:") {
			t.Errorf("events/stream on a server without event types got an SSE answer: %s",
				got.Body.String())
		}
	})
}

// TestEventsStreamWithoutAnIDIsLeftToTheSDK checks that a notification-shaped
// events/stream message is unknown exactly as a server without event types
// answers it.
func TestEventsStreamWithoutAnIDIsLeftToTheSDK(t *testing.T) {
	source := newFakeSource()
	offered := serveTestServer(serveTestKind(t, serveTestType(serveTestEventName, ""),
		source, serveTestAllowGuard))
	plain := serveTestServer()
	body := serveTestModernBody(t, nil, eventsclient.MethodStream, map[string]any{
		"name": serveTestEventName, "arguments": map[string]any{"task": "42"},
	}, nil)
	headers := serveTestModernHeaders(eventsclient.MethodStream, serveTestEventName)
	want := serveTestPost(t, routeHandler(plain), body, headers)
	got := serveTestPost(t, routeHandler(offered), body, headers)
	if got.Code != want.Code || got.Body.String() != want.Body.String() ||
		!reflect.DeepEqual(got.Header(), want.Header()) {
		t.Errorf("the types server answered %d %q %v, and the plain server %d %q %v",
			got.Code, got.Body.String(), got.Header(), want.Code, want.Body.String(),
			want.Header())
	}
	if strings.Contains(got.Body.String(), "data:") || source.openCount() != 0 {
		t.Errorf("events/stream without an id opened a stream: %s, opens %d",
			got.Body.String(), source.openCount())
	}
}

// TestOrdinaryAndStreamServeAtTheSameTime checks that an ordinary tool call and
// an event stream open work together on one server.
func TestOrdinaryAndStreamServeAtTheSameTime(t *testing.T) {
	releaseToolCalls := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releaseToolCalls) }) }
	toolCallsStarted := make(chan string, 1)
	dispatcher := dispatchFunc(func(_ context.Context, _ string, w nethttp.ResponseWriter,
		_ *nethttp.Request,
	) error {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(nethttp.StatusOK)
		_, _ = io.WriteString(w, `{"ok":true}`)
		toolCallsStarted <- "ordinary"
		<-releaseToolCalls
		return nil
	})
	source := newFakeSource()
	kind := serveTestKind(t, serveTestType(serveTestEventName, ""), source, serveTestAllowGuard)
	s := serveTestServer(kind)
	s.tools = []*tool{newOrdinaryTool(t, dispatcher)}
	server := httptest.NewServer(routeHandler(s))
	t.Cleanup(server.Close)
	t.Cleanup(release)

	streamCtx, cancelStream := context.WithTimeout(t.Context(), testWaitLimit())
	t.Cleanup(cancelStream)
	streamBody := serveTestModernBody(t, "stream-1", eventsclient.MethodStream, map[string]any{
		"name": serveTestEventName, "arguments": map[string]any{"task": "42"},
	}, nil)
	streamReq, err := nethttp.NewRequestWithContext(streamCtx, nethttp.MethodPost,
		server.URL+"/mcp/agent", strings.NewReader(streamBody))
	if err != nil {
		t.Fatalf("building the stream request: %v", err)
	}
	streamReq.Header.Set("Content-Type", "application/json")
	streamReq.Header.Set("Accept", "application/json, text/event-stream")
	for name, value := range serveTestModernHeaders(eventsclient.MethodStream, serveTestEventName) {
		streamReq.Header.Set(name, value)
	}
	streamResp, err := server.Client().Do(streamReq)
	if err != nil {
		t.Fatalf("opening the event stream: %v", err)
	}
	t.Cleanup(func() { _ = streamResp.Body.Close() })
	reader := bufio.NewReader(streamResp.Body)
	active := serveTestSSEFrameFromReader(t, reader)
	if active["method"] != "notifications/events/active" {
		t.Fatalf("the stream's first frame is %v, want active", active)
	}

	type rawResult struct {
		status int
		header nethttp.Header
		body   string
		err    error
	}
	results := make(chan rawResult, 1)
	go func() {
		ctx, cancel := context.WithTimeout(t.Context(), testWaitLimit())
		defer cancel()
		body := serveTestModernBody(t, "ordinary-id", "tools/call", map[string]any{
			"name": "ping", "arguments": map[string]any{},
		}, nil)
		req, err := nethttp.NewRequestWithContext(ctx, nethttp.MethodPost,
			server.URL+"/mcp/agent", strings.NewReader(body))
		if err != nil {
			results <- rawResult{err: err}
			return
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		for header, value := range serveTestModernHeaders("tools/call", "ping") {
			req.Header.Set(header, value)
		}
		resp, err := server.Client().Do(req)
		if err != nil {
			results <- rawResult{err: err}
			return
		}
		defer func() { _ = resp.Body.Close() }()
		payload, readErr := io.ReadAll(resp.Body)
		results <- rawResult{
			status: resp.StatusCode, header: resp.Header,
			body: string(payload), err: readErr,
		}
	}()

	select {
	case <-toolCallsStarted:
	case <-time.After(testWaitLimit()):
		t.Fatal("the ordinary tool call did not reach the dispatcher")
	}

	source.add(events.Event{ID: "evt-1", Time: time.Now(), Payload: map[string]any{"n": 1}})
	eventFrame := serveTestSSEFrameFromReader(t, reader)
	params, ok := eventFrame["params"].(map[string]any)
	notification, _ := eventFrame["method"].(string)
	if notification != "notifications/events/event" || !ok ||
		params["name"] != serveTestEventName {
		t.Errorf("the stream's event frame is %v", eventFrame)
	}
	release()

	var ordinary rawResult
	select {
	case ordinary = <-results:
		if ordinary.err != nil {
			t.Fatalf("the ordinary tool call failed: %v", ordinary.err)
		}
	case <-time.After(testWaitLimit()):
		t.Fatal("the ordinary tool call did not return")
	}
	if ordinary.status != nethttp.StatusOK ||
		!strings.Contains(ordinary.header.Get("Content-Type"), "application/json") {
		t.Errorf("the ordinary call answered %d %s", ordinary.status,
			ordinary.header.Get("Content-Type"))
	}
	ordinaryAnswer := serveTestDecodeObject(t, []byte(ordinary.body))
	if _, ok := ordinaryAnswer["result"].(map[string]any); !ok {
		t.Errorf("the ordinary call's answer is %s", ordinary.body)
	}
	cancelStream()
}

func serveTestParseSSEBody(t *testing.T, body string) []map[string]any {
	t.Helper()
	var frames []map[string]any
	for _, block := range strings.Split(body, "\n\n") {
		var data []string
		for _, line := range strings.Split(block, "\n") {
			if strings.HasPrefix(line, "data: ") {
				data = append(data, strings.TrimPrefix(line, "data: "))
			}
		}
		if len(data) == 0 {
			continue
		}
		var frame map[string]any
		if err := json.Unmarshal([]byte(strings.Join(data, "\n")), &frame); err != nil {
			t.Fatalf("decoding the SSE data %q: %v", strings.Join(data, "\n"), err)
		}
		frames = append(frames, frame)
	}
	return frames
}

func serveTestSSEFrameFromReader(t *testing.T, reader *bufio.Reader) map[string]any {
	t.Helper()
	var data []string
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatalf("reading the SSE answer after %q: %v", strings.Join(data, "\n"), err)
		}
		line = strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
		if line == "" {
			if len(data) == 0 {
				continue
			}
			var frame map[string]any
			if err := json.Unmarshal([]byte(strings.Join(data, "\n")), &frame); err != nil {
				t.Fatalf("decoding the SSE data %q: %v", strings.Join(data, "\n"), err)
			}
			return frame
		}
		if strings.HasPrefix(line, "data: ") {
			data = append(data, strings.TrimPrefix(line, "data: "))
		}
	}
}

// TestEventTypesBindTheirGuardToTheAssembly checks that collecting declarations
// fills each type's bound guard check.
func TestEventTypesBindTheirGuardToTheAssembly(t *testing.T) {
	a := newAssembly(t, startSections())
	typ := eventTestValidType()
	registerEventOfferingModule(a.reg, "test.events", []events.Type{typ},
		[]eventTestRegistration{{name: typ.Name, source: &eventTestSource{}}},
		eventTestBaseSpec(t))
	err := a.drive(t, core.StageStart, withParticipants("test.events"), nil,
		func(_ context.Context, reg *core.Registry) error {
			p := eventProduct(t, reg)
			offered := p.servers["agent"].events
			if len(offered) != 1 {
				t.Fatalf("the server offers %d event types, want 1", len(offered))
			}
			if offered[0].check == nil {
				t.Error("the event type's guard is not bound to the assembly")
			}
			return nil
		})
	if err != nil {
		t.Fatalf("the assembly failed: %v", err)
	}
}

// TestEventCapDescriptionNamesTheSubscriptionLimit checks that the schema
// description of mcp.max-event-bytes is the wording of the subscription payload
// limit.
func TestEventCapDescriptionNamesTheSubscriptionLimit(t *testing.T) {
	item, ok := schema().Items[maxEventBytesItem]
	if !ok {
		t.Fatal("the configuration schema declares no max-event-bytes item")
	}
	const want = "the largest payload of one event a subscription sends, in bytes; leaving it out takes one mebibyte"
	if item.Description != want {
		t.Errorf("the description is %q, want %q", item.Description, want)
	}
}

type serveTestRecorder struct {
	mu      sync.Mutex
	header  nethttp.Header
	status  int
	body    bytes.Buffer
	flushed bool
}

func newServeTestRecorder() *serveTestRecorder {
	return &serveTestRecorder{header: make(nethttp.Header)}
}

func (r *serveTestRecorder) Header() nethttp.Header { return r.header }

func (r *serveTestRecorder) WriteHeader(status int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.status == 0 {
		r.status = status
	}
}

func (r *serveTestRecorder) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.status == 0 {
		r.status = nethttp.StatusOK
	}
	return r.body.Write(p)
}

func (r *serveTestRecorder) Flush() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.flushed = true
}

func (r *serveTestRecorder) snapshot() (status int, flushed bool, body string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.status, r.flushed, r.body.String()
}

type serveTestBlockingWriter struct {
	header      nethttp.Header
	started     chan struct{}
	release     chan struct{}
	writeOnce   sync.Once
	releaseOnce sync.Once
}

func newServeTestBlockingWriter() *serveTestBlockingWriter {
	return &serveTestBlockingWriter{
		header:  make(nethttp.Header),
		started: make(chan struct{}),
		release: make(chan struct{}),
	}
}

func (w *serveTestBlockingWriter) Header() nethttp.Header { return w.header }

func (w *serveTestBlockingWriter) WriteHeader(int) {}

func (w *serveTestBlockingWriter) Write(p []byte) (int, error) {
	w.writeOnce.Do(func() { close(w.started) })
	<-w.release
	return len(p), nil
}

func (w *serveTestBlockingWriter) Flush() {}

func (w *serveTestBlockingWriter) letGo() {
	w.releaseOnce.Do(func() { close(w.release) })
}

type serveTestDeadlineRecorder struct {
	mu             sync.Mutex
	header         nethttp.Header
	status         int
	body           bytes.Buffer
	deadline       time.Time
	writeDeadlines []time.Time
	flushDeadlines []time.Time
	blockWrite     bool
	writeStarted   chan struct{}
}

func newServeTestDeadlineRecorder(blockWrite bool) *serveTestDeadlineRecorder {
	return &serveTestDeadlineRecorder{
		header:       make(nethttp.Header),
		blockWrite:   blockWrite,
		writeStarted: make(chan struct{}, 1),
	}
}

func (r *serveTestDeadlineRecorder) Header() nethttp.Header { return r.header }

func (r *serveTestDeadlineRecorder) WriteHeader(status int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.status == 0 {
		r.status = status
	}
}

func (r *serveTestDeadlineRecorder) Write(p []byte) (int, error) {
	r.mu.Lock()
	deadline := r.deadline
	r.writeDeadlines = append(r.writeDeadlines, deadline)
	block := r.blockWrite
	r.mu.Unlock()
	if block {
		select {
		case r.writeStarted <- struct{}{}:
		default:
		}
		if deadline.IsZero() {
			return 0, errors.New("a blocked write has no deadline")
		}
		time.Sleep(time.Until(deadline))
		return 0, os.ErrDeadlineExceeded
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.body.Write(p)
}

func (r *serveTestDeadlineRecorder) Flush() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.flushDeadlines = append(r.flushDeadlines, r.deadline)
}

func (r *serveTestDeadlineRecorder) SetWriteDeadline(deadline time.Time) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.deadline = deadline
	return nil
}

func serveTestRecordingRequest(t *testing.T, ctx context.Context, body string,
	headers map[string]string,
) *nethttp.Request {
	t.Helper()
	req := httptest.NewRequest(nethttp.MethodPost, "/mcp/agent", strings.NewReader(body))
	req = req.WithContext(ctx)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	return req
}

// TestEventStreamUndeclaredArgumentsAreRefusedBeforeGuard checks that through
// the production handler an undeclared argument is refused with invalid params
// before the guard runs and without opening the source.
func TestEventStreamUndeclaredArgumentsAreRefusedBeforeGuard(t *testing.T) {
	for _, raw := range []string{
		`{"task":"mine","TASK":"theirs"}`,
		`{"task":"mine","probe":"own"}`,
	} {
		t.Run(raw, func(t *testing.T) {
			guardCalls := 0
			source := newFakeSource()
			kind := serveTestKind(t, serveTestType(serveTestEventName, ""), source,
				func(context.Context, *nethttp.Request, json.RawMessage) (verdict, error) {
					guardCalls++
					return verdict{}, nil
				})
			s := serveTestServer(kind)
			body := serveTestModernBody(t, "undeclared-1", eventsclient.MethodStream, map[string]any{
				"name": serveTestEventName, "arguments": json.RawMessage(raw),
			}, nil)
			recorder := serveTestPost(t, routeHandler(s), body,
				serveTestModernHeaders(eventsclient.MethodStream, serveTestEventName))
			if recorder.Code != nethttp.StatusBadRequest {
				t.Fatalf("events/stream answered %d: %s", recorder.Code, recorder.Body.String())
			}
			answer := serveTestDecodeObject(t, recorder.Body.Bytes())
			errorObject, ok := answer["error"].(map[string]any)
			if !ok {
				t.Fatalf("the answer carries no error: %s", recorder.Body.String())
			}
			if code, _ := errorObject["code"].(float64); code != -32602 {
				t.Errorf("the refusal code is %v, want -32602", errorObject["code"])
			}
			if message, _ := errorObject["message"].(string); !strings.Contains(message, "declare") {
				t.Errorf("the refusal message %q does not name the declared-property check", message)
			}
			if guardCalls != 0 {
				t.Errorf("the guard ran %d times, want none", guardCalls)
			}
			if source.openCount() != 0 {
				t.Errorf("Open was called %d times, want none", source.openCount())
			}
		})
	}
}

// TestEventStreamDeclaredNonGuardArgumentReachesOpenOnly checks that a declared
// argument with no guard parameter reaches Open but is not sent to the guard.
func TestEventStreamDeclaredNonGuardArgumentReachesOpenOnly(t *testing.T) {
	built, err := manifest.BuildOperation([]core.Resource[speedhttp.Spec]{
		{Module: "test.orders", Value: eventTestBaseSpec(t)},
	}, "orders.listOrders", manifest.Options{DeclaredEndpoints: []string{"mcp"}})
	if err != nil {
		t.Fatalf("building the guard operation: %v", err)
	}
	guardTool := runtimeTool(built)
	dispatcher := &guardReplayDispatcher{}
	check := guardTool.makeGuard(serveTestEventName, dispatcher, &stubAddresser{addressable: true},
		stubNames{name: "acme"})
	source := newFakeSource()
	source.end()
	typ := serveTestType(serveTestEventName, "")
	typ.Arguments = json.RawMessage(
		`{"type":"object","properties":{"task":{"type":"string"},"group":{"type":"string"}}}`)
	kind := serveTestKind(t, typ, source,
		func(ctx context.Context, r *nethttp.Request, arguments json.RawMessage) (verdict, error) {
			return check(ctx, r, arguments)
		})
	s := serveTestServer(kind)
	body := serveTestModernBody(t, "declared-1", eventsclient.MethodStream, map[string]any{
		"name":      serveTestEventName,
		"arguments": map[string]any{"task": "42", "group": "north"},
	}, nil)
	recorder := serveTestPost(t, routeHandler(s), body,
		serveTestModernHeaders(eventsclient.MethodStream, serveTestEventName))
	if recorder.Code != nethttp.StatusOK {
		t.Fatalf("events/stream answered %d: %s", recorder.Code, recorder.Body.String())
	}
	if dispatcher.calls != 1 {
		t.Fatalf("the guard dispatched %d times, want once", dispatcher.calls)
	}
	query := dispatcher.replay.URL.Query()
	if got := query.Get("group"); got != "north" {
		t.Errorf("the guard query group is %q, want north", got)
	}
	if query.Has("task") {
		t.Errorf("the guard query carries the non-parameter argument task: %v", query)
	}
	_, arguments := source.recorded()
	if len(arguments) != 1 {
		t.Fatalf("Open was called %d times, want once", len(arguments))
	}
	var decoded map[string]any
	if err := json.Unmarshal(arguments[0], &decoded); err != nil {
		t.Fatalf("Open received arguments %s: %v", arguments[0], err)
	}
	if decoded["task"] != "42" || decoded["group"] != "north" {
		t.Errorf("Open received arguments %s, want task 42 and group north", arguments[0])
	}
}

// TestEventStreamServerMaxEventBytesReachesSubscription checks that the
// server's maxEventBytes skips an oversized event and delivers the rest.
func TestEventStreamServerMaxEventBytesReachesSubscription(t *testing.T) {
	now := time.Now()
	source := newFakeSource(
		events.Event{ID: "e1", Time: now, Payload: map[string]any{"n": 1}},
		events.Event{ID: "e2", Time: now, Payload: map[string]any{"text": strings.Repeat("x", 64)}},
		events.Event{ID: "e3", Time: now, Payload: map[string]any{"n": 3}},
	)
	source.end()
	kind := serveTestKind(t, serveTestType(serveTestEventName, ""), source, serveTestAllowGuard)
	s := serveTestServer(kind)
	oneData, err := json.Marshal(map[string]any{"n": 1})
	if err != nil {
		t.Fatalf("marshalling the small payload: %v", err)
	}
	s.maxEventBytes = int64(len(oneData))
	body := serveTestModernBody(t, "cap-1", eventsclient.MethodStream, map[string]any{
		"name": serveTestEventName, "arguments": map[string]any{"task": "42"}, "cursor": "0",
	}, nil)
	recorder := serveTestPost(t, routeHandler(s), body,
		serveTestModernHeaders(eventsclient.MethodStream, serveTestEventName))
	if recorder.Code != nethttp.StatusOK {
		t.Fatalf("events/stream answered %d: %s", recorder.Code, recorder.Body.String())
	}
	frames := serveTestParseSSEBody(t, recorder.Body.String())
	var eventIDs []string
	var truncatedCursor string
	for _, frame := range frames {
		params, _ := frame["params"].(map[string]any)
		switch frame["method"] {
		case "notifications/events/event":
			id, _ := params["eventId"].(string)
			eventIDs = append(eventIDs, id)
		case "notifications/events/active":
			if truncated, _ := params["truncated"].(bool); truncated {
				truncatedCursor, _ = params["cursor"].(string)
			}
		}
	}
	if got, want := strings.Join(eventIDs, ","), "e1,e3"; got != want {
		t.Errorf("the stream delivered events %q, want %q", got, want)
	}
	if truncatedCursor != "2" {
		t.Errorf("the truncated active cursor is %q, want 2", truncatedCursor)
	}
}

// TestEventStreamHeartbeatFromServerReachesSubscription checks through the
// production handler that the granted heartbeat, whether requested, clamped or
// the default, reaches the subscription and its active frame.
func TestEventStreamHeartbeatFromServerReachesSubscription(t *testing.T) {
	cases := []struct {
		name       string
		requested  any
		wantMillis int
	}{
		{name: "requested", requested: 45000, wantMillis: 45000},
		{name: "clamped low", requested: 1, wantMillis: 10000},
		{name: "clamped high", requested: 120000, wantMillis: 60000},
		{name: "default", wantMillis: 30000},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				source := newFakeSource()
				kind := serveTestKind(t, serveTestType(serveTestEventName, ""), source,
					serveTestAllowGuard)
				s := serveTestServer(kind)
				extra := map[string]any{
					"name": serveTestEventName, "arguments": map[string]any{"task": "42"},
				}
				if tc.requested != nil {
					extra["heartbeatMs"] = tc.requested
				}
				body := serveTestModernBody(t, "beat-1", eventsclient.MethodStream, extra, nil)
				ctx, cancel := context.WithCancel(context.Background())
				req := serveTestRecordingRequest(t, ctx, body,
					serveTestModernHeaders(eventsclient.MethodStream, serveTestEventName))
				recorder := newServeTestRecorder()
				done := make(chan struct{})
				go func() {
					routeHandler(s).ServeHTTP(recorder, req)
					close(done)
				}()
				synctest.Wait()
				time.Sleep(time.Duration(tc.wantMillis)*time.Millisecond + time.Second)
				synctest.Wait()
				cancel()
				<-done
				_, _, answer := recorder.snapshot()
				wantHeartbeat := fmt.Sprintf(`"heartbeatMs":%d`, tc.wantMillis)
				if !strings.Contains(answer, wantHeartbeat) {
					t.Errorf("the active frame does not carry the granted heartbeat %d: %s",
						tc.wantMillis, answer)
				}
				beats := 0
				for _, frame := range serveTestParseSSEBody(t, answer) {
					if frame["method"] == "notifications/events/heartbeat" {
						beats++
					}
				}
				if beats == 0 {
					t.Errorf("the stream wrote no heartbeat: %s", answer)
				}
			})
		})
	}
}

// TestEventStreamGuardNameReachesLaterWarning checks through the production
// handler that a later undecided guard check logs the declared operationId.
func TestEventStreamGuardNameReachesLaterWarning(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var logs syncBuffer
		logger := slog.New(slog.NewJSONHandler(&logs, nil))
		calls := 0
		source := newFakeSource()
		guard := func(context.Context, *nethttp.Request, json.RawMessage) (verdict, error) {
			calls++
			if calls == 1 {
				return verdict{}, nil
			}
			return verdict{}, errors.New("the guard endpoint answered 500")
		}
		typ := serveTestType(serveTestEventName, "")
		kind := serveTestKind(t, typ, source, guard)
		s := serveTestServer(kind)
		s.guardEvery = 10 * time.Second
		body := serveTestModernBody(t, "guard-1", eventsclient.MethodStream, map[string]any{
			"name": serveTestEventName, "arguments": map[string]any{"task": "42"},
			"heartbeatMs": 60000,
		}, nil)
		ctx, cancel := context.WithCancel(context.Background())
		req := serveTestRecordingRequest(t, ctx, body,
			serveTestModernHeaders(eventsclient.MethodStream, serveTestEventName))
		recorder := newServeTestRecorder()
		done := make(chan struct{})
		go func() {
			routeHandlerWithLogger(s, logger).ServeHTTP(recorder, req)
			close(done)
		}()
		synctest.Wait()
		time.Sleep(11 * time.Second)
		synctest.Wait()
		cancel()
		<-done
		var found bool
		for _, record := range records(t, &logs) {
			if record["msg"] != "mcp: the guard could not be checked" ||
				record["level"] != "WARN" {
				continue
			}
			found = true
			if got, _ := record["guard"].(string); got != typ.Guard {
				t.Errorf("the guard warning names %v, want %q", record["guard"], typ.Guard)
			}
			if record["error"] == nil {
				t.Errorf("the guard warning carries no error: %v", record)
			}
		}
		if !found {
			t.Fatalf("no guard warning was logged; logs:\n%s", logs.String())
		}
	})
}

// TestEventStreamRefusalRecords checks the warn record of a failed opening
// with its cause and the info record of a plain-text refusal.
func TestEventStreamRefusalRecords(t *testing.T) {
	t.Run("internal error warn carries the cause", func(t *testing.T) {
		var logs syncBuffer
		logger := slog.New(slog.NewJSONHandler(&logs, nil))
		const causeText = "the guard endpoint answered 500"
		source := newFakeSource()
		kind := serveTestKind(t, serveTestType(serveTestEventName, ""), source,
			func(context.Context, *nethttp.Request, json.RawMessage) (verdict, error) {
				return verdict{}, errors.New(causeText)
			})
		s := serveTestServer(kind)
		body := serveTestModernBody(t, "cause-1", eventsclient.MethodStream, map[string]any{
			"name": serveTestEventName, "arguments": map[string]any{"task": "42"},
		}, nil)
		recorder := serveTestPost(t, routeHandlerWithLogger(s, logger), body,
			serveTestModernHeaders(eventsclient.MethodStream, serveTestEventName))
		if recorder.Code != nethttp.StatusOK {
			t.Fatalf("the refusal answered %d: %s", recorder.Code, recorder.Body.String())
		}
		if strings.Contains(recorder.Body.String(), causeText) {
			t.Errorf("the refusal carries the cause: %s", recorder.Body.String())
		}
		answer := serveTestDecodeObject(t, recorder.Body.Bytes())
		errorObject, _ := answer["error"].(map[string]any)
		if code, _ := errorObject["code"].(float64); code != -32603 {
			t.Errorf("the refusal code is %v, want -32603", errorObject["code"])
		}
		var found bool
		for _, record := range records(t, &logs) {
			if record["msg"] != "mcp: an event subscription is refused" ||
				record["level"] != "WARN" {
				continue
			}
			found = true
			if code, _ := record["code"].(float64); code != -32603 {
				t.Errorf("the warn record code is %v, want -32603", record["code"])
			}
			if text, _ := record["error"].(string); !strings.Contains(text, causeText) {
				t.Errorf("the warn record error is %v, want it to carry the cause", record["error"])
			}
		}
		if !found {
			t.Fatalf("no refusal warning was logged; logs:\n%s", logs.String())
		}
	})

	t.Run("plain-text refusal is logged at info with its status", func(t *testing.T) {
		var logs syncBuffer
		logger := slog.New(slog.NewJSONHandler(&logs, nil))
		source := newFakeSource()
		kind := serveTestKind(t, serveTestType(serveTestEventName, ""), source, serveTestAllowGuard)
		s := serveTestServer(kind)
		body := serveTestModernBody(t, "plain-1", eventsclient.MethodStream, map[string]any{
			"name": serveTestEventName, "arguments": map[string]any{"task": "42"},
		}, nil)
		headers := serveTestModernHeaders(eventsclient.MethodStream, serveTestEventName)
		headers["Content-Type"] = "text/plain"
		recorder := serveTestPost(t, routeHandlerWithLogger(s, logger), body, headers)
		if recorder.Code != nethttp.StatusUnsupportedMediaType {
			t.Fatalf("events/stream with text/plain answered %d: %s", recorder.Code,
				recorder.Body.String())
		}
		var found bool
		for _, record := range records(t, &logs) {
			if record["msg"] != "mcp: an event subscription is refused" {
				continue
			}
			found = true
			if record["level"] != "INFO" {
				t.Errorf("the plain-text refusal record is at level %v, want INFO", record["level"])
			}
			if status, _ := record["status"].(float64); status != 415 {
				t.Errorf("the plain-text refusal record status is %v, want 415", record["status"])
			}
		}
		if !found {
			t.Fatalf("no plain-text refusal record was logged; logs:\n%s", logs.String())
		}
		if source.openCount() != 0 {
			t.Errorf("Open was called %d times, want none", source.openCount())
		}
	})
}

// TestEventStreamSourceEndReasonIsNotLogged checks through the production
// handler that an opening Ended reason reaches error.data.reason and stays out
// of the logs.
func TestEventStreamSourceEndReasonIsNotLogged(t *testing.T) {
	var logs syncBuffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	source := newFakeSource()
	source.openErr = events.Ended("gone")
	kind := serveTestKind(t, serveTestType(serveTestEventName, ""), source, serveTestAllowGuard)
	s := serveTestServer(kind)
	body := serveTestModernBody(t, "ended-1", eventsclient.MethodStream, map[string]any{
		"name": serveTestEventName, "arguments": map[string]any{"task": "42"},
	}, nil)
	recorder := serveTestPost(t, routeHandlerWithLogger(s, logger), body,
		serveTestModernHeaders(eventsclient.MethodStream, serveTestEventName))
	if recorder.Code != nethttp.StatusOK {
		t.Fatalf("the refusal answered %d: %s", recorder.Code, recorder.Body.String())
	}
	answer := serveTestDecodeObject(t, recorder.Body.Bytes())
	errorObject, _ := answer["error"].(map[string]any)
	if code, _ := errorObject["code"].(float64); code != eventsclient.CodeNotFound {
		t.Errorf("the refusal code is %v, want %d", errorObject["code"], eventsclient.CodeNotFound)
	}
	data, _ := errorObject["data"].(map[string]any)
	if reason, _ := data["reason"].(string); reason != "gone" {
		t.Errorf("the refusal data.reason is %v, want gone", data["reason"])
	}
	if strings.Contains(logs.String(), "gone") {
		t.Errorf("the logs carry the end reason:\n%s", logs.String())
	}
}

// TestEventStreamGuardRefusalReasonIsNotLogged checks through the production
// handler that a guard refusal's problem type reaches error.data.reason and
// stays out of the logs.
func TestEventStreamGuardRefusalReasonIsNotLogged(t *testing.T) {
	const reason = "SECRET-GUARD-REASON"
	var logs syncBuffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	source := newFakeSource()
	guard := func(context.Context, *nethttp.Request, json.RawMessage) (verdict, error) {
		return verdict{
			refusal: &jsonrpc.Error{
				Code:    eventsclient.CodeForbidden,
				Message: "the guard endpoint refused the subscription",
			},
			reason: reason,
		}, nil
	}
	kind := serveTestKind(t, serveTestType(serveTestEventName, ""), source, guard)
	s := serveTestServer(kind)
	body := serveTestModernBody(t, "guard-reason-1", eventsclient.MethodStream, map[string]any{
		"name": serveTestEventName, "arguments": map[string]any{"task": "42"},
	}, nil)
	recorder := serveTestPost(t, routeHandlerWithLogger(s, logger), body,
		serveTestModernHeaders(eventsclient.MethodStream, serveTestEventName))
	if recorder.Code != nethttp.StatusOK {
		t.Fatalf("the refusal answered %d: %s", recorder.Code, recorder.Body.String())
	}
	answer := serveTestDecodeObject(t, recorder.Body.Bytes())
	errorObject, _ := answer["error"].(map[string]any)
	if code, _ := errorObject["code"].(float64); code != float64(eventsclient.CodeForbidden) {
		t.Errorf("the refusal code is %v, want %d", errorObject["code"], eventsclient.CodeForbidden)
	}
	data, _ := errorObject["data"].(map[string]any)
	if got, _ := data["reason"].(string); got != reason {
		t.Errorf("the refusal data.reason is %q, want %q", got, reason)
	}
	if strings.Contains(logs.String(), reason) {
		t.Errorf("the logs carry the guard refusal reason:\n%s", logs.String())
	}
	var found bool
	for _, record := range records(t, &logs) {
		if record["msg"] != "mcp: an event subscription is refused" {
			continue
		}
		found = true
		if _, present := record["reason"]; present {
			t.Errorf("the refusal record carries a reason member: %v", record)
		}
		if _, present := record["data"]; present {
			t.Errorf("the refusal record carries a data member: %v", record)
		}
	}
	if !found {
		t.Fatalf("no guard refusal record was logged; logs:\n%s", logs.String())
	}
	if source.openCount() != 0 {
		t.Errorf("Open was called %d times, want none", source.openCount())
	}
}

// TestEventStreamRefusalRecordIsWrittenBeforeTheAnswer checks that the refusal record is in the log while the answer write is blocked.
func TestEventStreamRefusalRecordIsWrittenBeforeTheAnswer(t *testing.T) {
	const causeText = "the guard endpoint answered 500"
	id, err := jsonrpc.MakeID("refusal-1")
	if err != nil {
		t.Fatalf("building the refusal id: %v", err)
	}
	cases := []struct {
		name    string
		refused *refusal
		cause   error
		check   func(t *testing.T, record map[string]any)
	}{
		{
			name: "code refusal",
			refused: &refusal{
				status: nethttp.StatusOK,
				err: &jsonrpc.Error{
					Code:    eventsclient.CodeForbidden,
					Message: "the guard refused",
				},
			},
			check: func(t *testing.T, record map[string]any) {
				if record["level"] != "INFO" {
					t.Errorf("the code refusal record is at level %v, want INFO", record["level"])
				}
				if code, _ := record["code"].(float64); code != -32024 {
					t.Errorf("the code refusal record code is %v, want -32024", record["code"])
				}
			},
		},
		{
			name: "plain-text refusal",
			refused: &refusal{
				status: nethttp.StatusUnsupportedMediaType,
				text:   "Content-Type must be 'application/json'",
			},
			check: func(t *testing.T, record map[string]any) {
				if record["level"] != "INFO" {
					t.Errorf("the plain-text refusal record is at level %v, want INFO",
						record["level"])
				}
				if status, _ := record["status"].(float64); status != 415 {
					t.Errorf("the plain-text refusal record status is %v, want 415",
						record["status"])
				}
			},
		},
		{
			name: "internal error",
			refused: &refusal{
				status: nethttp.StatusOK,
				err: &jsonrpc.Error{
					Code:    jsonrpc.CodeInternalError,
					Message: "internal error",
				},
			},
			cause: errors.New(causeText),
			check: func(t *testing.T, record map[string]any) {
				if record["level"] != "WARN" {
					t.Errorf("the internal error record is at level %v, want WARN",
						record["level"])
				}
				if code, _ := record["code"].(float64); code != jsonrpc.CodeInternalError {
					t.Errorf("the internal error record code is %v, want %d",
						record["code"], jsonrpc.CodeInternalError)
				}
				if text, _ := record["error"].(string); !strings.Contains(text, causeText) {
					t.Errorf("the internal error record error is %v, want it to carry the cause",
						record["error"])
				}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var logs syncBuffer
			logger := slog.New(slog.NewJSONHandler(&logs, nil))
			w := newServeTestBlockingWriter()
			defer w.letGo()
			done := make(chan struct{})
			go func() {
				writeEventRefusal(w, logger, tc.refused, id, tc.cause)
				close(done)
			}()
			select {
			case <-w.started:
			case <-time.After(coretest.Scale(5 * time.Second)):
				t.Fatal("the refusal write did not start")
			}
			var record map[string]any
			for _, candidate := range records(t, &logs) {
				if candidate["msg"] == "mcp: an event subscription is refused" {
					record = candidate
					break
				}
			}
			if record == nil {
				t.Errorf("no refusal record was logged while the answer write is blocked; log:\n%s",
					logs.String())
			} else {
				tc.check(t, record)
			}
			w.letGo()
			select {
			case <-done:
			case <-time.After(coretest.Scale(5 * time.Second)):
				t.Fatal("the refusal write did not finish after release")
			}
		})
	}
}

// TestEventStreamRefusalIsWrittenBeforeRelease checks through the production
// handler that a refusal is written before release waits for a blocking call
// and that release closes an opened stream once.
func TestEventStreamRefusalIsWrittenBeforeRelease(t *testing.T) {
	t.Run("a guard that ignores its context", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			guardStarted := make(chan struct{})
			guardProceed := make(chan struct{})
			source := newFakeSource()
			kind := serveTestKind(t, serveTestType(serveTestEventName, ""), source,
				func(context.Context, *nethttp.Request, json.RawMessage) (verdict, error) {
					close(guardStarted)
					<-guardProceed
					return verdict{}, nil
				})
			s := serveTestServer(kind)
			body := serveTestModernBody(t, "order-1", eventsclient.MethodStream, map[string]any{
				"name": serveTestEventName, "arguments": map[string]any{"task": "42"},
			}, nil)
			req := serveTestRecordingRequest(t, context.Background(), body,
				serveTestModernHeaders(eventsclient.MethodStream, serveTestEventName))
			recorder := newServeTestRecorder()
			done := make(chan struct{})
			go func() {
				routeHandler(s).ServeHTTP(recorder, req)
				close(done)
			}()
			<-guardStarted
			time.Sleep(eventSourceCallLimit + time.Second)
			synctest.Wait()
			status, flushed, answer := recorder.snapshot()
			if status != nethttp.StatusOK {
				t.Errorf("the refusal answered status %d, want 200", status)
			}
			if !flushed {
				t.Error("the refusal was not flushed")
			}
			decoded := serveTestDecodeObject(t, []byte(answer))
			errorObject, _ := decoded["error"].(map[string]any)
			if code, _ := errorObject["code"].(float64); code != -32603 {
				t.Errorf("the refusal code is %v, want -32603: %s", errorObject["code"], answer)
			}
			select {
			case <-done:
				t.Fatal("the handler finished while the guard call blocked")
			default:
			}
			if source.openCount() != 0 || source.closeCount() != 0 {
				t.Errorf("Open was called %d times and Close %d, want 0 and 0",
					source.openCount(), source.closeCount())
			}
			close(guardProceed)
			<-done
		})
	})

	t.Run("an opened stream whose latest call ignores its context", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			latestStarted := make(chan struct{})
			latestProceed := make(chan struct{})
			source := newFakeSource()
			source.latestFunc = func(context.Context) (string, error) {
				close(latestStarted)
				<-latestProceed
				return "0", nil
			}
			kind := serveTestKind(t, serveTestType(serveTestEventName, ""), source,
				serveTestAllowGuard)
			s := serveTestServer(kind)
			body := serveTestModernBody(t, "order-2", eventsclient.MethodStream, map[string]any{
				"name": serveTestEventName, "arguments": map[string]any{"task": "42"},
			}, nil)
			req := serveTestRecordingRequest(t, context.Background(), body,
				serveTestModernHeaders(eventsclient.MethodStream, serveTestEventName))
			recorder := newServeTestRecorder()
			done := make(chan struct{})
			go func() {
				routeHandler(s).ServeHTTP(recorder, req)
				close(done)
			}()
			<-latestStarted
			time.Sleep(eventSourceCallLimit + time.Second)
			synctest.Wait()
			status, flushed, answer := recorder.snapshot()
			if status != nethttp.StatusOK {
				t.Errorf("the refusal answered status %d, want 200", status)
			}
			if !flushed {
				t.Error("the refusal was not flushed")
			}
			decoded := serveTestDecodeObject(t, []byte(answer))
			errorObject, _ := decoded["error"].(map[string]any)
			if code, _ := errorObject["code"].(float64); code != -32603 {
				t.Errorf("the refusal code is %v, want -32603: %s", errorObject["code"], answer)
			}
			select {
			case <-done:
				t.Fatal("the handler finished while the Latest call blocked")
			default:
			}
			if source.openCount() != 1 || source.closeCount() != 0 {
				t.Errorf("Open was called %d times and Close %d, want 1 and 0",
					source.openCount(), source.closeCount())
			}
			close(latestProceed)
			<-done
			if source.closeCount() != 1 {
				t.Errorf("Close was called %d times, want 1", source.closeCount())
			}
		})
	})
}

type panickingHeaderWriter struct{}

func (panickingHeaderWriter) Header() nethttp.Header { panic("the response writer panicked") }

func (panickingHeaderWriter) Write([]byte) (int, error) { return 0, nil }

func (panickingHeaderWriter) WriteHeader(int) {}

// TestEventStreamPanicReleasesStream checks that a panic inside run still reaches release and closes the opened stream once.
func TestEventStreamPanicReleasesStream(t *testing.T) {
	source := newFakeSource()
	kind := serveTestKind(t, serveTestType(serveTestEventName, ""), source, serveTestAllowGuard)
	s := serveTestServer(kind)
	body := serveTestModernBody(t, "panic-1", eventsclient.MethodStream, map[string]any{
		"name": serveTestEventName, "arguments": map[string]any{"task": "42"},
	}, nil)
	req := serveTestRecordingRequest(t, context.Background(), body,
		serveTestModernHeaders(eventsclient.MethodStream, serveTestEventName))
	func() {
		defer func() {
			if recovered := recover(); recovered == nil {
				t.Fatal("the handler did not propagate the panic")
			}
		}()
		routeHandler(s).ServeHTTP(panickingHeaderWriter{}, req)
	}()
	if source.openCount() != 1 {
		t.Errorf("Open was called %d times, want 1", source.openCount())
	}
	if source.closeCount() != 1 {
		t.Errorf("Close was called %d times, want 1", source.closeCount())
	}
}

// TestEventStreamRefusalWriteHasADeadline checks with a controlled clock that a
// refusal returned by run is written and flushed under a deadline and that the
// handler then releases the source stream.
func TestEventStreamRefusalWriteHasADeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		source := newFakeSource()
		source.latestErr = events.ErrEnded
		kind := serveTestKind(t, serveTestType(serveTestEventName, ""), source,
			serveTestAllowGuard)
		s := serveTestServer(kind)
		body := serveTestModernBody(t, "deadline-1", eventsclient.MethodStream, map[string]any{
			"name": serveTestEventName, "arguments": map[string]any{"task": "42"},
		}, nil)
		req := serveTestRecordingRequest(t, context.Background(), body,
			serveTestModernHeaders(eventsclient.MethodStream, serveTestEventName))
		recorder := newServeTestDeadlineRecorder(true)
		start := time.Now()
		done := make(chan struct{})
		go func() {
			routeHandler(s).ServeHTTP(recorder, req)
			close(done)
		}()
		select {
		case <-recorder.writeStarted:
		case <-time.After(time.Hour):
			t.Fatal("the refusal write did not start")
		}
		recorder.mu.Lock()
		if len(recorder.writeDeadlines) == 0 {
			recorder.mu.Unlock()
			t.Fatal("the refusal write recorded no deadline")
		}
		writeDeadline := recorder.writeDeadlines[0]
		recorder.mu.Unlock()
		wantDeadline := start.Add(streamMessageWriteTimeout)
		if !writeDeadline.Equal(wantDeadline) {
			t.Errorf("the refusal write deadline is %v, want %v", writeDeadline, wantDeadline)
		}
		time.Sleep(streamMessageWriteTimeout + time.Second)
		<-done
		recorder.mu.Lock()
		defer recorder.mu.Unlock()
		if len(recorder.flushDeadlines) == 0 {
			t.Fatal("the refusal flush recorded no deadline")
		}
		if got := recorder.flushDeadlines[len(recorder.flushDeadlines)-1]; !got.Equal(wantDeadline) {
			t.Errorf("the refusal flush deadline is %v, want %v", got, wantDeadline)
		}
		if source.closeCount() != 1 {
			t.Errorf("Close was called %d times, want 1", source.closeCount())
		}
	})
}
