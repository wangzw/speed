package eventsclient_test

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/mcp/eventsclient"
)

func streamWait() time.Duration { return coretest.Scale(5 * time.Second) }

type capturedRequest struct {
	method string
	path   string
	header http.Header
	body   []byte
}

type wireRequest struct {
	JSONRPC string                     `json:"jsonrpc"`
	ID      string                     `json:"id"`
	Method  string                     `json:"method"`
	Params  map[string]json.RawMessage `json:"params"`
}

func captureRequest(r *http.Request) (capturedRequest, error) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return capturedRequest{}, err
	}
	return capturedRequest{
		method: r.Method,
		path:   r.URL.Path,
		header: r.Header.Clone(),
		body:   body,
	}, nil
}

func requestIDFromBody(body []byte) string {
	var envelope struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(body, &envelope)
	return envelope.ID
}

func decodeWireRequest(t *testing.T, body []byte) wireRequest {
	t.Helper()
	var request wireRequest
	if err := json.Unmarshal(body, &request); err != nil {
		t.Fatalf("decoding the request body %q: %v", body, err)
	}
	return request
}

func writeJSONResponse(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func writeListResult(w http.ResponseWriter, id string, result any) {
	writeJSONResponse(w, http.StatusOK, map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"result":  result,
	})
}

func writeSSEHeaders(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	if flusher, ok := w.(http.Flusher); ok {
		flusher.Flush()
	}
}

func writeSSEData(w http.ResponseWriter, data string) {
	_, _ = io.WriteString(w, "data: "+data+"\n\n")
	if flusher, ok := w.(http.Flusher); ok {
		flusher.Flush()
	}
}

func decodeObject(t *testing.T, raw json.RawMessage) map[string]json.RawMessage {
	t.Helper()
	var object map[string]json.RawMessage
	if err := json.Unmarshal(raw, &object); err != nil {
		t.Fatalf("decoding object %q: %v", raw, err)
	}
	return object
}

func decodeString(t *testing.T, raw json.RawMessage) string {
	t.Helper()
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		t.Fatalf("decoding string %q: %v", raw, err)
	}
	return value
}

func decodeInt64(t *testing.T, raw json.RawMessage) int64 {
	t.Helper()
	var value int64
	if err := json.Unmarshal(raw, &value); err != nil {
		t.Fatalf("decoding integer %q: %v", raw, err)
	}
	return value
}

func assertJSONEqual(t *testing.T, got []byte, want string) {
	t.Helper()
	var gotValue, wantValue any
	if err := json.Unmarshal(got, &gotValue); err != nil {
		t.Fatalf("decoding %q: %v", got, err)
	}
	if err := json.Unmarshal([]byte(want), &wantValue); err != nil {
		t.Fatalf("decoding expected %q: %v", want, err)
	}
	if !reflect.DeepEqual(gotValue, wantValue) {
		t.Errorf("JSON is %s, want %s", got, want)
	}
}

func singleHeader(t *testing.T, header http.Header, name string) string {
	t.Helper()
	values := header.Values(name)
	if len(values) != 1 {
		t.Fatalf("header %s has %d values %v, want one", name, len(values), values)
	}
	return values[0]
}

func decodeHeaderValue(value string) (string, bool) {
	if rest, ok := strings.CutPrefix(value, "=?base64?"); ok {
		if payload, ok := strings.CutSuffix(rest, "?="); ok {
			decoded, err := base64.StdEncoding.DecodeString(payload)
			if err != nil {
				return "", false
			}
			return string(decoded), true
		}
	}
	return value, true
}

func mustJSON(value any) string {
	encoded, err := json.Marshal(value)
	if err != nil {
		return ""
	}
	return string(encoded)
}

func wireNotification(id, method string, params map[string]any) string {
	copied := make(map[string]any, len(params)+1)
	for key, value := range params {
		copied[key] = value
	}
	copied["_meta"] = map[string]any{"io.modelcontextprotocol/subscriptionId": id}
	return mustJSON(map[string]any{
		"jsonrpc": "2.0",
		"method":  method,
		"params":  copied,
	})
}

func wireFinalWithMeta(id, resultType, metaID string) string {
	return mustJSON(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"result": map[string]any{
			"resultType": resultType,
			"_meta": map[string]any{
				"io.modelcontextprotocol/subscriptionId": metaID,
			},
		},
	})
}

func wireFinal(id, resultType string) string {
	return wireFinalWithMeta(id, resultType, id)
}

type readSignalTransport struct {
	base    http.RoundTripper
	reading chan struct{}
}

func (t *readSignalTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	base := t.base
	if base == nil {
		base = http.DefaultTransport
	}
	response, err := base.RoundTrip(request)
	if err != nil {
		return nil, err
	}
	response.Body = &readSignalBody{ReadCloser: response.Body, reading: t.reading}
	return response, nil
}

type readSignalBody struct {
	io.ReadCloser
	reading chan struct{}
	once    sync.Once
}

func (b *readSignalBody) Read(p []byte) (int, error) {
	b.once.Do(func() { close(b.reading) })
	return b.ReadCloser.Read(p)
}

// TestListRequestCarriesExtensionHeadersAndMetadata checks the method, URL,
// extension headers, overridden user headers, metadata and cursor of events/list.
func TestListRequestCarriesExtensionHeadersAndMetadata(t *testing.T) {
	requests := make(chan capturedRequest, 4)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		captured, err := captureRequest(r)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		requests <- captured
		writeListResult(w, requestIDFromBody(captured.body), map[string]any{
			"events":     []any{},
			"resultType": "complete",
		})
	}))
	t.Cleanup(server.Close)

	client := &eventsclient.Client{
		URL: server.URL + "/mcp/agent",
		Header: http.Header{
			"Authorization":        {"Bearer token"},
			"X-Custom":             {"first", "second"},
			"content-type":         {"text/plain"},
			"accept":               {"text/plain"},
			"Mcp-Protocol-Version": {"1999-01-01"},
			"Mcp-Method":           {"wrong/method"},
		},
	}
	if _, err := client.List(t.Context(), ""); err != nil {
		t.Fatalf("List failed: %v", err)
	}
	first := <-requests
	if first.method != http.MethodPost {
		t.Errorf("request method is %q, want POST", first.method)
	}
	if first.path != "/mcp/agent" {
		t.Errorf("request path is %q, want /mcp/agent", first.path)
	}
	if got := singleHeader(t, first.header, "Content-Type"); got != "application/json" {
		t.Errorf("Content-Type is %q, want application/json", got)
	}
	if got := singleHeader(t, first.header, "Accept"); got != "application/json, text/event-stream" {
		t.Errorf("Accept is %q, want application/json, text/event-stream", got)
	}
	if got := singleHeader(t, first.header, "Mcp-Protocol-Version"); got != "2026-07-28" {
		t.Errorf("Mcp-Protocol-Version is %q, want 2026-07-28", got)
	}
	if got := singleHeader(t, first.header, "Mcp-Method"); got != "events/list" {
		t.Errorf("Mcp-Method is %q, want events/list", got)
	}
	if values := first.header.Values("Mcp-Name"); len(values) != 0 {
		t.Errorf("events/list carries Mcp-Name %v, want none", values)
	}
	if got := singleHeader(t, first.header, "Authorization"); got != "Bearer token" {
		t.Errorf("Authorization is %q, want Bearer token", got)
	}
	if got := first.header.Values("X-Custom"); !reflect.DeepEqual(got, []string{"first", "second"}) {
		t.Errorf("X-Custom is %v, want [first second]", got)
	}
	request := decodeWireRequest(t, first.body)
	if request.JSONRPC != "2.0" {
		t.Errorf("request jsonrpc is %q, want 2.0", request.JSONRPC)
	}
	if request.Method != "events/list" {
		t.Errorf("request method is %q, want events/list", request.Method)
	}
	if request.ID == "" {
		t.Error("request id is empty")
	}
	if _, present := request.Params["cursor"]; present {
		t.Errorf("request carries a cursor for an empty cursor argument: %s", first.body)
	}
	meta := decodeObject(t, request.Params["_meta"])
	if got := decodeString(t, meta["io.modelcontextprotocol/protocolVersion"]); got != "2026-07-28" {
		t.Errorf("metadata protocol version is %q, want 2026-07-28", got)
	}
	if got := string(meta["io.modelcontextprotocol/clientCapabilities"]); got != "{}" {
		t.Errorf("metadata clientCapabilities is %q, want {}", got)
	}
	if _, present := meta["io.modelcontextprotocol/clientInfo"]; present {
		t.Errorf("request carries client info without an implementation name: %s", first.body)
	}

	if _, err := client.List(t.Context(), "page-2"); err != nil {
		t.Fatalf("List with a cursor failed: %v", err)
	}
	second := decodeWireRequest(t, (<-requests).body)
	if second.ID == request.ID {
		t.Errorf("two requests of one Client share the id %q", second.ID)
	}
	if got := decodeString(t, second.Params["cursor"]); got != "page-2" {
		t.Errorf("second request cursor is %q, want page-2", got)
	}
}

// TestListRequestClientInfoFollowsInfoName checks that client info is sent
// exactly when Implementation.Name is set.
func TestListRequestClientInfoFollowsInfoName(t *testing.T) {
	cases := []struct {
		label string
		info  eventsclient.Implementation
	}{
		{label: "name and version", info: eventsclient.Implementation{Name: "host-tests", Version: "1.2.3"}},
		{label: "name without version", info: eventsclient.Implementation{Name: "host-tests"}},
		{label: "version without name", info: eventsclient.Implementation{Version: "1.2.3"}},
	}
	for _, tc := range cases {
		t.Run(tc.label, func(t *testing.T) {
			requests := make(chan capturedRequest, 1)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				captured, err := captureRequest(r)
				if err != nil {
					http.Error(w, err.Error(), http.StatusInternalServerError)
					return
				}
				requests <- captured
				writeListResult(w, requestIDFromBody(captured.body), map[string]any{
					"events":     []any{},
					"resultType": "complete",
				})
			}))
			t.Cleanup(server.Close)

			client := &eventsclient.Client{URL: server.URL, Info: tc.info}
			if _, err := client.List(t.Context(), ""); err != nil {
				t.Fatalf("List failed: %v", err)
			}
			request := decodeWireRequest(t, (<-requests).body)
			meta := decodeObject(t, request.Params["_meta"])
			rawInfo, present := meta["io.modelcontextprotocol/clientInfo"]
			if tc.info.Name == "" {
				if present {
					t.Errorf("client info is present %s, want none", rawInfo)
				}
				return
			}
			if !present {
				t.Fatalf("client info is absent from %s", request.Params["_meta"])
			}
			var info struct {
				Name    string `json:"name"`
				Version string `json:"version"`
			}
			if err := json.Unmarshal(rawInfo, &info); err != nil {
				t.Fatalf("decoding client info %s: %v", rawInfo, err)
			}
			if info.Name != tc.info.Name || info.Version != tc.info.Version {
				t.Errorf("client info is %+v, want %+v", info, tc.info)
			}
		})
	}
}

// TestStreamRequestCarriesExtensionHeadersAndParameters checks the headers,
// metadata and optional parameters of events/stream, including Mcp-Name encoding.
func TestStreamRequestCarriesExtensionHeadersAndParameters(t *testing.T) {
	t.Run("all parameters set", func(t *testing.T) {
		requests := make(chan capturedRequest, 1)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			captured, err := captureRequest(r)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			requests <- captured
			writeSSEHeaders(w)
		}))
		t.Cleanup(server.Close)

		client := &eventsclient.Client{
			URL: server.URL + "/mcp/agent",
			Header: http.Header{
				"Authorization":        {"Bearer token"},
				"X-Custom":             {"first", "second"},
				"content-type":         {"text/plain"},
				"accept":               {"text/plain"},
				"Mcp-Protocol-Version": {"1999-01-01"},
				"Mcp-Method":           {"wrong/method"},
				"Mcp-Name":             {"stale"},
			},
		}
		cursor := "100:evt"
		sub, err := client.Stream(t.Context(), eventsclient.StreamRequest{
			Name:      "orders.order_shipped",
			Arguments: json.RawMessage(`{"warehouse":"north"}`),
			Cursor:    &cursor,
			MaxAge:    5 * time.Second,
			Heartbeat: 15 * time.Second,
		})
		if err != nil {
			t.Fatalf("Stream failed: %v", err)
		}
		defer func() { _ = sub.Close() }()

		captured := <-requests
		if captured.method != http.MethodPost || captured.path != "/mcp/agent" {
			t.Errorf("request is %s %s, want POST /mcp/agent", captured.method, captured.path)
		}
		if got := singleHeader(t, captured.header, "Content-Type"); got != "application/json" {
			t.Errorf("Content-Type is %q, want application/json", got)
		}
		if got := singleHeader(t, captured.header, "Accept"); got != "application/json, text/event-stream" {
			t.Errorf("Accept is %q, want application/json, text/event-stream", got)
		}
		if got := singleHeader(t, captured.header, "Mcp-Protocol-Version"); got != "2026-07-28" {
			t.Errorf("Mcp-Protocol-Version is %q, want 2026-07-28", got)
		}
		if got := singleHeader(t, captured.header, "Mcp-Method"); got != "events/stream" {
			t.Errorf("Mcp-Method is %q, want events/stream", got)
		}
		if got := singleHeader(t, captured.header, "Mcp-Name"); got != "orders.order_shipped" {
			t.Errorf("Mcp-Name is %q, want orders.order_shipped", got)
		}
		if got := singleHeader(t, captured.header, "Authorization"); got != "Bearer token" {
			t.Errorf("Authorization is %q, want Bearer token", got)
		}
		if got := captured.header.Values("X-Custom"); !reflect.DeepEqual(got, []string{"first", "second"}) {
			t.Errorf("X-Custom is %v, want [first second]", got)
		}
		request := decodeWireRequest(t, captured.body)
		if request.JSONRPC != "2.0" || request.Method != "events/stream" {
			t.Errorf("request envelope is %s, want JSON-RPC 2.0 events/stream", captured.body)
		}
		if got := decodeString(t, request.Params["name"]); got != "orders.order_shipped" {
			t.Errorf("params.name is %q, want orders.order_shipped", got)
		}
		assertJSONEqual(t, request.Params["arguments"], `{"warehouse":"north"}`)
		if got := decodeString(t, request.Params["cursor"]); got != "100:evt" {
			t.Errorf("params.cursor is %q, want 100:evt", got)
		}
		if got := decodeInt64(t, request.Params["maxAgeMs"]); got != 5000 {
			t.Errorf("params.maxAgeMs is %d, want 5000", got)
		}
		if got := decodeInt64(t, request.Params["heartbeatMs"]); got != 15000 {
			t.Errorf("params.heartbeatMs is %d, want 15000", got)
		}
		meta := decodeObject(t, request.Params["_meta"])
		if got := decodeString(t, meta["io.modelcontextprotocol/protocolVersion"]); got != "2026-07-28" {
			t.Errorf("metadata protocol version is %q, want 2026-07-28", got)
		}
		if got := string(meta["io.modelcontextprotocol/clientCapabilities"]); got != "{}" {
			t.Errorf("metadata clientCapabilities is %q, want {}", got)
		}
		if _, present := meta["io.modelcontextprotocol/clientInfo"]; present {
			t.Errorf("request carries client info without an implementation name: %s", captured.body)
		}
	})

	t.Run("unset parameters are absent", func(t *testing.T) {
		requests := make(chan capturedRequest, 1)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			captured, err := captureRequest(r)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			requests <- captured
			writeSSEHeaders(w)
		}))
		t.Cleanup(server.Close)

		sub, err := (&eventsclient.Client{URL: server.URL}).Stream(t.Context(), eventsclient.StreamRequest{
			Name: "orders.order_shipped",
		})
		if err != nil {
			t.Fatalf("Stream failed: %v", err)
		}
		defer func() { _ = sub.Close() }()
		captured := <-requests
		if got := singleHeader(t, captured.header, "Mcp-Name"); got != "orders.order_shipped" {
			t.Errorf("Mcp-Name is %q, want orders.order_shipped", got)
		}
		request := decodeWireRequest(t, captured.body)
		if len(request.Params) != 2 {
			t.Errorf("params are %s, want only name and _meta", captured.body)
		}
		for _, name := range []string{"arguments", "cursor", "maxAgeMs", "heartbeatMs"} {
			if _, present := request.Params[name]; present {
				t.Errorf("params carry %s while it is unset: %s", name, captured.body)
			}
		}
	})

	t.Run("explicit empty cursor is sent", func(t *testing.T) {
		requests := make(chan capturedRequest, 1)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			captured, err := captureRequest(r)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			requests <- captured
			writeSSEHeaders(w)
		}))
		t.Cleanup(server.Close)

		cursor := ""
		sub, err := (&eventsclient.Client{URL: server.URL}).Stream(t.Context(), eventsclient.StreamRequest{
			Name:   "orders.order_shipped",
			Cursor: &cursor,
		})
		if err != nil {
			t.Fatalf("Stream failed: %v", err)
		}
		defer func() { _ = sub.Close() }()
		request := decodeWireRequest(t, (<-requests).body)
		raw, present := request.Params["cursor"]
		if !present {
			t.Fatalf("params carry no cursor for an explicit empty cursor: %s", request.Params)
		}
		if got := decodeString(t, raw); got != "" {
			t.Errorf("params.cursor is %q, want the empty string", got)
		}
	})

	t.Run("Mcp-Name encoding", func(t *testing.T) {
		cases := []struct {
			label   string
			name    string
			encoded bool
		}{
			{label: "plain ASCII", name: "orders.order_shipped"},
			{label: "interior space", name: "orders.order shipped"},
			{label: "non-ASCII", name: "orders.订单", encoded: true},
			{label: "leading space", name: " leading", encoded: true},
			{label: "trailing space", name: "trailing ", encoded: true},
			{label: "tab", name: "tab\tname", encoded: true},
			{label: "base64 sentinel lookalike", name: "=?base64?bm90LWEtbmFtZQ==?=", encoded: true},
			{label: "base64 prefix without suffix", name: "=?base64?plain"},
		}
		for _, tc := range cases {
			t.Run(tc.label, func(t *testing.T) {
				requests := make(chan capturedRequest, 1)
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					captured, err := captureRequest(r)
					if err != nil {
						http.Error(w, err.Error(), http.StatusInternalServerError)
						return
					}
					requests <- captured
					writeSSEHeaders(w)
				}))
				t.Cleanup(server.Close)

				sub, err := (&eventsclient.Client{URL: server.URL}).Stream(t.Context(), eventsclient.StreamRequest{
					Name: tc.name,
				})
				if err != nil {
					t.Fatalf("Stream failed: %v", err)
				}
				defer func() { _ = sub.Close() }()
				captured := <-requests
				raw := singleHeader(t, captured.header, "Mcp-Name")
				if tc.encoded {
					if !strings.HasPrefix(raw, "=?base64?") || !strings.HasSuffix(raw, "?=") {
						t.Errorf("Mcp-Name is %q, want the base64 sentinel form", raw)
					}
					if raw == tc.name {
						t.Errorf("Mcp-Name is the raw name %q, want the base64 sentinel form", raw)
					}
				} else if raw != tc.name {
					t.Errorf("Mcp-Name is %q, want plain %q", raw, tc.name)
				}
				decoded, ok := decodeHeaderValue(raw)
				if !ok || decoded != tc.name {
					t.Errorf("Mcp-Name %q decodes to %q (ok %v), want %q", raw, decoded, ok, tc.name)
				}
				request := decodeWireRequest(t, captured.body)
				if got := decodeString(t, request.Params["name"]); got != tc.name {
					t.Errorf("params.name is %q, want %q", got, tc.name)
				}
			})
		}
	})
}

// TestListDecodesResultAndErrors checks the events/list result fields, JSON-RPC
// errors, non-JSON answers and malformed answers.
func TestListDecodesResultAndErrors(t *testing.T) {
	t.Run("decodes result", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			captured, err := captureRequest(r)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			writeListResult(w, requestIDFromBody(captured.body), map[string]any{
				"events": []any{
					map[string]any{
						"name":          "orders.order_shipped",
						"title":         "Order shipped",
						"description":   "An order left the warehouse.",
						"delivery":      []string{"push"},
						"inputSchema":   json.RawMessage(`{"type":"object","properties":{"warehouse":{"type":"string"}}}`),
						"payloadSchema": json.RawMessage(`{"type":"object","properties":{"id":{"type":"string"}}}`),
					},
					map[string]any{
						"name":        "orders.order_cancelled",
						"description": "An order was cancelled.",
						"delivery":    []string{"push"},
					},
				},
				"nextCursor": "cursor-2",
				"resultType": "complete",
			})
		}))
		t.Cleanup(server.Close)

		result, err := (&eventsclient.Client{URL: server.URL}).List(t.Context(), "")
		if err != nil {
			t.Fatalf("List failed: %v", err)
		}
		if result.ResultType != eventsclient.ResultTypeComplete {
			t.Errorf("resultType is %q, want complete", result.ResultType)
		}
		if result.NextCursor != "cursor-2" {
			t.Errorf("nextCursor is %q, want cursor-2", result.NextCursor)
		}
		if len(result.Events) != 2 {
			t.Fatalf("result carries %d event types, want 2", len(result.Events))
		}
		first := result.Events[0]
		if first.Name != "orders.order_shipped" || first.Title != "Order shipped" ||
			first.Description != "An order left the warehouse." {
			t.Errorf("first event type is %+v", first)
		}
		if !reflect.DeepEqual(first.Delivery, []string{"push"}) {
			t.Errorf("first delivery is %v, want [push]", first.Delivery)
		}
		assertJSONEqual(t, first.InputSchema, `{"type":"object","properties":{"warehouse":{"type":"string"}}}`)
		assertJSONEqual(t, first.PayloadSchema, `{"type":"object","properties":{"id":{"type":"string"}}}`)
		second := result.Events[1]
		if second.Name != "orders.order_cancelled" || second.Title != "" ||
			second.Description != "An order was cancelled." {
			t.Errorf("second event type is %+v", second)
		}
		if second.InputSchema != nil || second.PayloadSchema != nil {
			t.Errorf("second event type carries schemas %q and %q, want none", second.InputSchema, second.PayloadSchema)
		}
	})

	t.Run("JSON-RPC error at 400", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			captured, err := captureRequest(r)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			writeJSONResponse(w, http.StatusBadRequest, map[string]any{
				"jsonrpc": "2.0",
				"id":      requestIDFromBody(captured.body),
				"error": map[string]any{
					"code":    -32602,
					"message": "events/list does not take a page cursor",
					"data":    map[string]any{"cursor": "page-2"},
				},
			})
		}))
		t.Cleanup(server.Close)

		_, err := (&eventsclient.Client{URL: server.URL}).List(t.Context(), "page-2")
		var rpcErr *eventsclient.RPCError
		if !errors.As(err, &rpcErr) {
			t.Fatalf("List error is %v, want *RPCError", err)
		}
		if rpcErr.Status != http.StatusBadRequest || rpcErr.Code != -32602 {
			t.Errorf("RPC error is status %d code %d, want 400 and -32602", rpcErr.Status, rpcErr.Code)
		}
		if rpcErr.Message != "events/list does not take a page cursor" {
			t.Errorf("RPC error message is %q", rpcErr.Message)
		}
		assertJSONEqual(t, rpcErr.Data, `{"cursor":"page-2"}`)
		var httpErr *eventsclient.HTTPError
		if errors.As(err, &httpErr) {
			t.Errorf("List error is also *HTTPError %+v", httpErr)
		}
		if errors.Is(err, eventsclient.ErrMalformed) {
			t.Errorf("List error wraps ErrMalformed: %v", err)
		}
	})

	t.Run("application problem document at 401", func(t *testing.T) {
		const body = `{"type":"about:blank","title":"Unauthorized","status":401}`
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			w.Header().Set("Content-Type", "application/problem+json")
			w.Header().Set("X-Trace", "trace-1")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, body)
		}))
		t.Cleanup(server.Close)

		_, err := (&eventsclient.Client{URL: server.URL}).List(t.Context(), "")
		var httpErr *eventsclient.HTTPError
		if !errors.As(err, &httpErr) {
			t.Fatalf("List error is %v, want *HTTPError", err)
		}
		if httpErr.Status != http.StatusUnauthorized {
			t.Errorf("HTTP error status is %d, want 401", httpErr.Status)
		}
		if got := httpErr.Header.Get("Content-Type"); got != "application/problem+json" {
			t.Errorf("HTTP error Content-Type is %q, want application/problem+json", got)
		}
		if got := httpErr.Header.Get("X-Trace"); got != "trace-1" {
			t.Errorf("HTTP error X-Trace is %q, want trace-1", got)
		}
		if string(httpErr.Body) != body {
			t.Errorf("HTTP error body is %q, want %q", httpErr.Body, body)
		}
	})

	t.Run("plain text at 415", func(t *testing.T) {
		const body = "Content-Type must be 'application/json'\n"
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.WriteHeader(http.StatusUnsupportedMediaType)
			_, _ = io.WriteString(w, body)
		}))
		t.Cleanup(server.Close)

		_, err := (&eventsclient.Client{URL: server.URL}).List(t.Context(), "")
		var httpErr *eventsclient.HTTPError
		if !errors.As(err, &httpErr) {
			t.Fatalf("List error is %v, want *HTTPError", err)
		}
		if httpErr.Status != http.StatusUnsupportedMediaType {
			t.Errorf("HTTP error status is %d, want 415", httpErr.Status)
		}
		if got := httpErr.Header.Get("X-Content-Type-Options"); got != "nosniff" {
			t.Errorf("HTTP error X-Content-Type-Options is %q, want nosniff", got)
		}
		if string(httpErr.Body) != body {
			t.Errorf("HTTP error body is %q, want %q", httpErr.Body, body)
		}
	})

	t.Run("non-JSON body is kept up to 64 KiB", func(t *testing.T) {
		payload := strings.Repeat("x", (64<<10)+1024)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			w.Header().Set("Content-Type", "text/plain")
			w.WriteHeader(http.StatusBadGateway)
			_, _ = io.WriteString(w, payload)
		}))
		t.Cleanup(server.Close)

		_, err := (&eventsclient.Client{URL: server.URL}).List(t.Context(), "")
		var httpErr *eventsclient.HTTPError
		if !errors.As(err, &httpErr) {
			t.Fatalf("List error is %v, want *HTTPError", err)
		}
		if len(httpErr.Body) != 64<<10 {
			t.Errorf("HTTP error body is %d bytes, want 64 KiB", len(httpErr.Body))
		}
		if string(httpErr.Body) != strings.Repeat("x", 64<<10) {
			t.Error("HTTP error body does not hold the first 64 KiB of the answer")
		}
	})

	t.Run("JSON answer for another id", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			writeJSONResponse(w, http.StatusOK, map[string]any{
				"jsonrpc": "2.0",
				"id":      "another-id",
				"result":  map[string]any{"events": []any{}, "resultType": "complete"},
			})
		}))
		t.Cleanup(server.Close)

		_, err := (&eventsclient.Client{URL: server.URL}).List(t.Context(), "")
		if !errors.Is(err, eventsclient.ErrMalformed) {
			t.Fatalf("List error is %v, want ErrMalformed", err)
		}
		var rpcErr *eventsclient.RPCError
		if errors.As(err, &rpcErr) {
			t.Errorf("List error is also *RPCError %+v", rpcErr)
		}
	})

	t.Run("JSON-RPC version is not 2.0", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			captured, err := captureRequest(r)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			writeJSONResponse(w, http.StatusOK, map[string]any{
				"jsonrpc": "1.0",
				"id":      requestIDFromBody(captured.body),
				"result":  map[string]any{"events": []any{}, "resultType": "complete"},
			})
		}))
		t.Cleanup(server.Close)

		_, err := (&eventsclient.Client{URL: server.URL}).List(t.Context(), "")
		if !errors.Is(err, eventsclient.ErrMalformed) {
			t.Fatalf("List error is %v, want ErrMalformed", err)
		}
		var rpcErr *eventsclient.RPCError
		if errors.As(err, &rpcErr) {
			t.Errorf("List error is also *RPCError %+v", rpcErr)
		}
	})

	t.Run("event stream answer", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			writeSSEHeaders(w)
			writeSSEData(w, `{"jsonrpc":"2.0","method":"notifications/events/active","params":{}}`)
		}))
		t.Cleanup(server.Close)

		_, err := (&eventsclient.Client{URL: server.URL}).List(t.Context(), "")
		if !errors.Is(err, eventsclient.ErrMalformed) {
			t.Fatalf("List error is %v, want ErrMalformed", err)
		}
		var httpErr *eventsclient.HTTPError
		if errors.As(err, &httpErr) {
			t.Errorf("List event-stream error is also *HTTPError %+v", httpErr)
		}
	})

	t.Run("malformed JSON answer", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, `{"jsonrpc":"2.0"`)
		}))
		t.Cleanup(server.Close)

		_, err := (&eventsclient.Client{URL: server.URL}).List(t.Context(), "")
		if !errors.Is(err, eventsclient.ErrMalformed) {
			t.Fatalf("List error is %v, want ErrMalformed", err)
		}
	})
}

// TestStreamRejectsInvalidParameters checks that negative durations and a
// sub-millisecond heartbeat fail without sending a request.
func TestStreamRejectsInvalidParameters(t *testing.T) {
	cases := []struct {
		label   string
		request eventsclient.StreamRequest
	}{
		{
			label:   "negative MaxAge",
			request: eventsclient.StreamRequest{Name: "orders.order_shipped", MaxAge: -time.Second},
		},
		{
			label:   "negative Heartbeat",
			request: eventsclient.StreamRequest{Name: "orders.order_shipped", Heartbeat: -time.Second},
		},
		{
			label:   "sub-millisecond Heartbeat",
			request: eventsclient.StreamRequest{Name: "orders.order_shipped", Heartbeat: 500 * time.Microsecond},
		},
	}
	for _, tc := range cases {
		t.Run(tc.label, func(t *testing.T) {
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				_, _ = io.Copy(io.Discard, r.Body)
				writeSSEHeaders(w)
			}))
			t.Cleanup(server.Close)

			sub, err := (&eventsclient.Client{URL: server.URL}).Stream(t.Context(), tc.request)
			if err == nil {
				_ = sub.Close()
				t.Fatal("Stream succeeded with an invalid request")
			}
			if sub != nil {
				t.Errorf("Stream returned a subscription with its error: %#v", sub)
			}
			if got := requests.Load(); got != 0 {
				t.Errorf("server received %d requests, want 0", got)
			}
		})
	}

	t.Run("one millisecond heartbeat is accepted", func(t *testing.T) {
		requests := make(chan capturedRequest, 1)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			captured, err := captureRequest(r)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			requests <- captured
			writeSSEHeaders(w)
		}))
		t.Cleanup(server.Close)

		sub, err := (&eventsclient.Client{URL: server.URL}).Stream(t.Context(), eventsclient.StreamRequest{
			Name:      "orders.order_shipped",
			Heartbeat: time.Millisecond,
		})
		if err != nil {
			t.Fatalf("Stream failed with a 1ms heartbeat: %v", err)
		}
		defer func() { _ = sub.Close() }()
		request := decodeWireRequest(t, (<-requests).body)
		if got := decodeInt64(t, request.Params["heartbeatMs"]); got != 1 {
			t.Errorf("params.heartbeatMs is %d, want 1", got)
		}
	})
}

// TestStreamRefusalsAndJSONResults checks that stream refusals become *RPCError
// or *HTTPError, that a JSON result is malformed, and that a text/event-stream
// answer yields a subscription regardless of status.
func TestStreamRefusalsAndJSONResults(t *testing.T) {
	t.Run("JSON-RPC error at 400", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			captured, err := captureRequest(r)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			writeJSONResponse(w, http.StatusBadRequest, map[string]any{
				"jsonrpc": "2.0",
				"id":      requestIDFromBody(captured.body),
				"error": map[string]any{
					"code":    -32602,
					"message": "the subscription arguments do not satisfy the event type's schema",
					"data":    map[string]any{"kind": "arguments"},
				},
			})
		}))
		t.Cleanup(server.Close)

		sub, err := (&eventsclient.Client{URL: server.URL}).Stream(t.Context(), eventsclient.StreamRequest{
			Name: "orders.order_shipped",
		})
		if sub != nil {
			t.Errorf("Stream returned a subscription with its error: %#v", sub)
		}
		var rpcErr *eventsclient.RPCError
		if !errors.As(err, &rpcErr) {
			t.Fatalf("Stream error is %v, want *RPCError", err)
		}
		if rpcErr.Status != http.StatusBadRequest || rpcErr.Code != -32602 {
			t.Errorf("RPC error is status %d code %d, want 400 and -32602", rpcErr.Status, rpcErr.Code)
		}
		assertJSONEqual(t, rpcErr.Data, `{"kind":"arguments"}`)
	})

	t.Run("JSON-RPC error at 200", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			captured, err := captureRequest(r)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			writeJSONResponse(w, http.StatusOK, map[string]any{
				"jsonrpc": "2.0",
				"id":      requestIDFromBody(captured.body),
				"error": map[string]any{
					"code":    -32023,
					"message": "the server does not offer the event type",
				},
			})
		}))
		t.Cleanup(server.Close)

		_, err := (&eventsclient.Client{URL: server.URL}).Stream(t.Context(), eventsclient.StreamRequest{
			Name: "orders.missing",
		})
		var rpcErr *eventsclient.RPCError
		if !errors.As(err, &rpcErr) {
			t.Fatalf("Stream error is %v, want *RPCError", err)
		}
		if rpcErr.Status != http.StatusOK || rpcErr.Code != -32023 {
			t.Errorf("RPC error is status %d code %d, want 200 and -32023", rpcErr.Status, rpcErr.Code)
		}
	})

	t.Run("JSON result instead of error", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			captured, err := captureRequest(r)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			writeJSONResponse(w, http.StatusOK, map[string]any{
				"jsonrpc": "2.0",
				"id":      requestIDFromBody(captured.body),
				"result":  map[string]any{"resultType": "complete"},
			})
		}))
		t.Cleanup(server.Close)

		_, err := (&eventsclient.Client{URL: server.URL}).Stream(t.Context(), eventsclient.StreamRequest{
			Name: "orders.order_shipped",
		})
		if !errors.Is(err, eventsclient.ErrMalformed) {
			t.Fatalf("Stream error is %v, want ErrMalformed", err)
		}
	})

	t.Run("application problem document at 401", func(t *testing.T) {
		const body = `{"type":"about:blank","title":"Unauthorized","status":401}`
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			w.Header().Set("Content-Type", "application/problem+json")
			w.Header().Set("WWW-Authenticate", "Bearer")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, body)
		}))
		t.Cleanup(server.Close)

		_, err := (&eventsclient.Client{URL: server.URL}).Stream(t.Context(), eventsclient.StreamRequest{
			Name: "orders.order_shipped",
		})
		var httpErr *eventsclient.HTTPError
		if !errors.As(err, &httpErr) {
			t.Fatalf("Stream error is %v, want *HTTPError", err)
		}
		if httpErr.Status != http.StatusUnauthorized {
			t.Errorf("HTTP error status is %d, want 401", httpErr.Status)
		}
		if got := httpErr.Header.Get("WWW-Authenticate"); got != "Bearer" {
			t.Errorf("HTTP error WWW-Authenticate is %q, want Bearer", got)
		}
		if string(httpErr.Body) != body {
			t.Errorf("HTTP error body is %q, want %q", httpErr.Body, body)
		}
	})

	t.Run("JSON-RPC error for another id", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			writeJSONResponse(w, http.StatusOK, map[string]any{
				"jsonrpc": "2.0",
				"id":      "another-id",
				"error":   map[string]any{"code": -32023, "message": "missing"},
			})
		}))
		t.Cleanup(server.Close)

		_, err := (&eventsclient.Client{URL: server.URL}).Stream(t.Context(), eventsclient.StreamRequest{
			Name: "orders.order_shipped",
		})
		if !errors.Is(err, eventsclient.ErrMalformed) {
			t.Fatalf("Stream error is %v, want ErrMalformed", err)
		}
	})

	t.Run("text/event-stream at 401 yields a subscription", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusUnauthorized)
			if flusher, ok := w.(http.Flusher); ok {
				flusher.Flush()
			}
		}))
		t.Cleanup(server.Close)

		sub, err := (&eventsclient.Client{URL: server.URL}).Stream(t.Context(), eventsclient.StreamRequest{
			Name: "orders.order_shipped",
		})
		if err != nil {
			t.Fatalf("Stream failed: %v", err)
		}
		if sub == nil {
			t.Fatal("Stream returned no subscription")
		}
		if closeErr := sub.Close(); closeErr != nil {
			t.Errorf("Close returned %v, want nil", closeErr)
		}
	})
}
