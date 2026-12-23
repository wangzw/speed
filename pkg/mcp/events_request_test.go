package mcp

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	nethttp "net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"

	"github.com/vislake/speed/pkg/mcp/eventsclient"
)

const (
	streamRequestTestEventName  = "example.event"
	streamRequestTestBaseParams = `{"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28",` +
		`"io.modelcontextprotocol/clientCapabilities":{}},"name":"example.event"}`
)

type streamRequestTestID struct {
	name string
	raw  string
}

var streamRequestTestIDs = []streamRequestTestID{
	{name: "string id", raw: `"stream-1"`},
	{name: "integer id", raw: `42`},
}

func streamRequestTestParams(t *testing.T,
	editParams func(map[string]json.RawMessage),
	editMeta func(map[string]json.RawMessage),
) json.RawMessage {
	t.Helper()
	var params map[string]json.RawMessage
	if err := json.Unmarshal([]byte(streamRequestTestBaseParams), &params); err != nil {
		t.Fatalf("decoding the base params: %v", err)
	}
	if editMeta != nil {
		var meta map[string]json.RawMessage
		if err := json.Unmarshal(params["_meta"], &meta); err != nil {
			t.Fatalf("decoding the base _meta: %v", err)
		}
		editMeta(meta)
		encoded, err := json.Marshal(meta)
		if err != nil {
			t.Fatalf("encoding _meta: %v", err)
		}
		params["_meta"] = encoded
	}
	if editParams != nil {
		editParams(params)
	}
	encoded, err := json.Marshal(params)
	if err != nil {
		t.Fatalf("encoding params: %v", err)
	}
	return encoded
}

func streamRequestTestFixture(t *testing.T, idRaw string, params json.RawMessage,
) (*nethttp.Request, *jsonrpc.Request) {
	t.Helper()
	if params == nil {
		params = streamRequestTestParams(t, nil, nil)
	}
	body := `{"jsonrpc":"2.0","id":` + idRaw + `,"method":"events/stream","params":` +
		string(params) + `}`
	decoded, err := jsonrpc.DecodeMessage([]byte(body))
	if err != nil {
		t.Fatalf("decoding the JSON-RPC request: %v", err)
	}
	message, ok := decoded.(*jsonrpc.Request)
	if !ok {
		t.Fatalf("decoded a %T, want a JSON-RPC request", decoded)
	}
	req := httptest.NewRequest(nethttp.MethodPost, "/mcp/agent", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Mcp-Protocol-Version", "2026-07-28")
	req.Header.Set("Mcp-Method", "events/stream")
	req.Header.Set("Mcp-Name", streamRequestTestEventName)
	return req, message
}

func streamRequestTestSchema(t *testing.T, schemaJSON string) *jsonschema.Resolved {
	t.Helper()
	var schema jsonschema.Schema
	if err := json.Unmarshal([]byte(schemaJSON), &schema); err != nil {
		t.Fatalf("decoding the schema: %v", err)
	}
	resolved, err := schema.Resolve(&jsonschema.ResolveOptions{ValidateDefaults: true})
	if err != nil {
		t.Fatalf("resolving the schema: %v", err)
	}
	return resolved
}

func streamRequestTestLookup(t *testing.T, schemas map[string]string,
) func(string) (*jsonschema.Resolved, bool) {
	t.Helper()
	resolved := make(map[string]*jsonschema.Resolved, len(schemas))
	for name, schemaJSON := range schemas {
		resolved[name] = streamRequestTestSchema(t, schemaJSON)
	}
	return func(name string) (*jsonschema.Resolved, bool) {
		schema, ok := resolved[name]
		return schema, ok
	}
}

func streamRequestTestDefaultLookup(t *testing.T) func(string) (*jsonschema.Resolved, bool) {
	t.Helper()
	return streamRequestTestLookup(t, map[string]string{
		streamRequestTestEventName: `{"type":"object"}`,
	})
}

func streamRequestTestJSONEqual(t *testing.T, got, want []byte) bool {
	t.Helper()
	var gotValue, wantValue any
	if err := json.Unmarshal(got, &gotValue); err != nil {
		t.Fatalf("decoding the actual JSON %q: %v", got, err)
	}
	if err := json.Unmarshal(want, &wantValue); err != nil {
		t.Fatalf("decoding the expected JSON %q: %v", want, err)
	}
	return reflect.DeepEqual(gotValue, wantValue)
}

func streamRequestTestAssertRefusal(t *testing.T, req *nethttp.Request, message *jsonrpc.Request,
	lookup func(string) (*jsonschema.Resolved, bool), wantStatus int, wantCode int64,
	wantData, wantText, idRaw string,
) {
	t.Helper()
	_, refusal := checkStreamRequest(req, message, lookup)
	if refusal == nil {
		t.Fatalf("checkStreamRequest accepted the request, want status %d", wantStatus)
	}
	recorder := httptest.NewRecorder()
	refusal.write(recorder, message.ID)
	if recorder.Code != wantStatus {
		t.Fatalf("the refusal answered status %d, want %d: %s",
			recorder.Code, wantStatus, recorder.Body.String())
	}
	if got := recorder.Header().Get("Content-Length"); got != strconv.Itoa(recorder.Body.Len()) {
		t.Errorf("the refusal answered Content-Length %q for a body of %d bytes",
			got, recorder.Body.Len())
	}
	if !recorder.Flushed {
		t.Error("the refusal did not flush")
	}
	if wantCode == 0 {
		if got := recorder.Header().Get("Content-Type"); !strings.HasPrefix(got, "text/plain") {
			t.Errorf("the refusal answered Content-Type %q, want text/plain", got)
		}
		if !strings.Contains(recorder.Body.String(), wantText) {
			t.Errorf("the refusal body %q does not name the check %q",
				recorder.Body.String(), wantText)
		}
		return
	}
	if got := recorder.Header().Get("Content-Type"); got != "application/json" {
		t.Errorf("the refusal answered Content-Type %q, want application/json", got)
	}
	var response struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Error   *struct {
			Code    int64           `json:"code"`
			Message string          `json:"message"`
			Data    json.RawMessage `json:"data"`
		} `json:"error"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatalf("decoding the JSON-RPC refusal %s: %v", recorder.Body.String(), err)
	}
	if response.JSONRPC != "2.0" {
		t.Errorf("the refusal carries jsonrpc %q, want 2.0", response.JSONRPC)
	}
	if got := string(bytes.TrimSpace(response.ID)); got != idRaw {
		t.Errorf("the refusal echoed id %s, want %s", got, idRaw)
	}
	if response.Error == nil {
		t.Fatalf("the refusal carries no JSON-RPC error: %s", recorder.Body.String())
	}
	if response.Error.Code != wantCode {
		t.Errorf("the refusal carries code %d, want %d: %s",
			response.Error.Code, wantCode, response.Error.Message)
	}
	if response.Error.Message == "" {
		t.Error("the refusal carries an empty message")
	}
	if wantText != "" && !strings.Contains(response.Error.Message, wantText) {
		t.Errorf("the refusal message %q does not name the check %q",
			response.Error.Message, wantText)
	}
	if wantData == "" {
		if len(response.Error.Data) != 0 {
			t.Errorf("the refusal carries data %s, want none", response.Error.Data)
		}
	} else if !streamRequestTestJSONEqual(t, response.Error.Data, []byte(wantData)) {
		t.Errorf("the refusal carries data %s, want %s", response.Error.Data, wantData)
	}
}

type streamRequestTestRefusalCase struct {
	name        string
	editHeaders func(*nethttp.Request)
	params      func(*testing.T) json.RawMessage
	schemas     map[string]string
	status      int
	code        int64
	data        string
	text        string
}

func streamRequestTestTableRefusals() []streamRequestTestRefusalCase {
	return []streamRequestTestRefusalCase{
		{
			name: "content type not JSON",
			editHeaders: func(r *nethttp.Request) {
				r.Header.Set("Content-Type", "text/plain")
			},
			status: nethttp.StatusUnsupportedMediaType,
			text:   "Content-Type",
		},
		{
			name: "accept misses the event stream",
			editHeaders: func(r *nethttp.Request) {
				r.Header.Set("Accept", "application/json")
			},
			status: nethttp.StatusBadRequest,
			text:   "Accept",
		},
		{
			name: "version header missing",
			editHeaders: func(r *nethttp.Request) {
				r.Header.Del("Mcp-Protocol-Version")
			},
			status: nethttp.StatusBadRequest,
			code:   -32020,
			text:   "Mcp-Protocol-Version",
		},
		{
			name: "version header repeated",
			editHeaders: func(r *nethttp.Request) {
				r.Header.Add("Mcp-Protocol-Version", "2026-07-28")
			},
			status: nethttp.StatusBadRequest,
			code:   -32020,
			text:   "Mcp-Protocol-Version",
		},
		{
			name: "meta protocol version missing",
			params: func(t *testing.T) json.RawMessage {
				return streamRequestTestParams(t, nil, func(meta map[string]json.RawMessage) {
					delete(meta, "io.modelcontextprotocol/protocolVersion")
				})
			},
			status: nethttp.StatusBadRequest,
			code:   -32602,
			text:   "protocolVersion",
		},
		{
			name: "meta protocol version not a string",
			params: func(t *testing.T) json.RawMessage {
				return streamRequestTestParams(t, nil, func(meta map[string]json.RawMessage) {
					meta["io.modelcontextprotocol/protocolVersion"] = json.RawMessage(`2026`)
				})
			},
			status: nethttp.StatusBadRequest,
			code:   -32602,
			text:   "protocolVersion",
		},
		{
			name: "version header and meta differ",
			params: func(t *testing.T) json.RawMessage {
				return streamRequestTestParams(t, nil, func(meta map[string]json.RawMessage) {
					meta["io.modelcontextprotocol/protocolVersion"] = json.RawMessage(`"2026-08-01"`)
				})
			},
			status: nethttp.StatusBadRequest,
			code:   -32020,
			text:   "does not match",
		},
		{
			name: "versions unsupported",
			editHeaders: func(r *nethttp.Request) {
				r.Header.Set("Mcp-Protocol-Version", "2026-08-01")
			},
			params: func(t *testing.T) json.RawMessage {
				return streamRequestTestParams(t, nil, func(meta map[string]json.RawMessage) {
					meta["io.modelcontextprotocol/protocolVersion"] = json.RawMessage(`"2026-08-01"`)
				})
			},
			status: nethttp.StatusBadRequest,
			code:   -32022,
			data:   `{"supported":["2026-07-28"],"requested":"2026-08-01"}`,
		},
		{
			name: "method header missing",
			editHeaders: func(r *nethttp.Request) {
				r.Header.Del("Mcp-Method")
			},
			status: nethttp.StatusBadRequest,
			code:   -32020,
			text:   "Mcp-Method",
		},
		{
			name: "method header repeated",
			editHeaders: func(r *nethttp.Request) {
				r.Header.Add("Mcp-Method", "events/stream")
			},
			status: nethttp.StatusBadRequest,
			code:   -32020,
			text:   "Mcp-Method",
		},
		{
			name: "method header differs",
			editHeaders: func(r *nethttp.Request) {
				r.Header.Set("Mcp-Method", "tools/call")
			},
			status: nethttp.StatusBadRequest,
			code:   -32020,
			text:   "Mcp-Method",
		},
		{
			name: "client capabilities missing",
			params: func(t *testing.T) json.RawMessage {
				return streamRequestTestParams(t, nil, func(meta map[string]json.RawMessage) {
					delete(meta, "io.modelcontextprotocol/clientCapabilities")
				})
			},
			status: nethttp.StatusBadRequest,
			code:   -32602,
			text:   "clientCapabilities",
		},
		{
			name: "client capabilities not an object",
			params: func(t *testing.T) json.RawMessage {
				return streamRequestTestParams(t, nil, func(meta map[string]json.RawMessage) {
					meta["io.modelcontextprotocol/clientCapabilities"] = json.RawMessage(`"none"`)
				})
			},
			status: nethttp.StatusBadRequest,
			code:   -32602,
			text:   "clientCapabilities",
		},
		{
			name: "client info not an object",
			params: func(t *testing.T) json.RawMessage {
				return streamRequestTestParams(t, nil, func(meta map[string]json.RawMessage) {
					meta["io.modelcontextprotocol/clientInfo"] = json.RawMessage(`[]`)
				})
			},
			status: nethttp.StatusBadRequest,
			code:   -32602,
			text:   "clientInfo",
		},
		{
			name: "name missing",
			params: func(t *testing.T) json.RawMessage {
				return streamRequestTestParams(t, func(params map[string]json.RawMessage) {
					delete(params, "name")
				}, nil)
			},
			status: nethttp.StatusBadRequest,
			code:   -32602,
			text:   "params.name",
		},
		{
			name: "name not a string",
			params: func(t *testing.T) json.RawMessage {
				return streamRequestTestParams(t, func(params map[string]json.RawMessage) {
					params["name"] = json.RawMessage(`42`)
				}, nil)
			},
			status: nethttp.StatusBadRequest,
			code:   -32602,
			text:   "params.name",
		},
		{
			name: "name header missing",
			editHeaders: func(r *nethttp.Request) {
				r.Header.Del("Mcp-Name")
			},
			status: nethttp.StatusBadRequest,
			code:   -32020,
			text:   "Mcp-Name",
		},
		{
			name: "name header differs",
			editHeaders: func(r *nethttp.Request) {
				r.Header.Set("Mcp-Name", "other.event")
			},
			status: nethttp.StatusBadRequest,
			code:   -32020,
			text:   "Mcp-Name",
		},
		{
			name: "name header repeated",
			editHeaders: func(r *nethttp.Request) {
				r.Header.Add("Mcp-Name", streamRequestTestEventName)
			},
			status: nethttp.StatusBadRequest,
			code:   -32020,
			text:   "Mcp-Name",
		},
		{
			name: "name header invalid base64",
			editHeaders: func(r *nethttp.Request) {
				r.Header.Set("Mcp-Name", "=?base64?%%%?=")
			},
			status: nethttp.StatusBadRequest,
			code:   -32020,
			text:   "Base64",
		},
		{
			name: "arguments not an object",
			params: func(t *testing.T) json.RawMessage {
				return streamRequestTestParams(t, func(params map[string]json.RawMessage) {
					params["arguments"] = json.RawMessage(`[]`)
				}, nil)
			},
			status: nethttp.StatusBadRequest,
			code:   -32602,
			text:   "arguments",
		},
		{
			name: "cursor not a string or null",
			params: func(t *testing.T) json.RawMessage {
				return streamRequestTestParams(t, func(params map[string]json.RawMessage) {
					params["cursor"] = json.RawMessage(`42`)
				}, nil)
			},
			status: nethttp.StatusBadRequest,
			code:   -32602,
			text:   "cursor",
		},
		{
			name: "maxAgeMs not an integer or absent",
			params: func(t *testing.T) json.RawMessage {
				return streamRequestTestParams(t, func(params map[string]json.RawMessage) {
					params["maxAgeMs"] = json.RawMessage(`"1000"`)
				}, nil)
			},
			status: nethttp.StatusBadRequest,
			code:   -32602,
			text:   "maxAgeMs",
		},
		{
			name: "maxAgeMs negative",
			params: func(t *testing.T) json.RawMessage {
				return streamRequestTestParams(t, func(params map[string]json.RawMessage) {
					params["maxAgeMs"] = json.RawMessage(`-1`)
				}, nil)
			},
			status: nethttp.StatusBadRequest,
			code:   -32602,
			text:   "maxAgeMs",
		},
		{
			name: "heartbeatMs zero",
			params: func(t *testing.T) json.RawMessage {
				return streamRequestTestParams(t, func(params map[string]json.RawMessage) {
					params["heartbeatMs"] = json.RawMessage(`0`)
				}, nil)
			},
			status: nethttp.StatusBadRequest,
			code:   -32602,
			text:   "heartbeatMs",
		},
		{
			name: "heartbeatMs fractional",
			params: func(t *testing.T) json.RawMessage {
				return streamRequestTestParams(t, func(params map[string]json.RawMessage) {
					params["heartbeatMs"] = json.RawMessage(`1.5`)
				}, nil)
			},
			status: nethttp.StatusBadRequest,
			code:   -32602,
			text:   "heartbeatMs",
		},
		{
			name: "event name not offered",
			editHeaders: func(r *nethttp.Request) {
				r.Header.Set("Mcp-Name", "missing.event")
			},
			params: func(t *testing.T) json.RawMessage {
				return streamRequestTestParams(t, func(params map[string]json.RawMessage) {
					params["name"] = json.RawMessage(`"missing.event"`)
				}, nil)
			},
			status: nethttp.StatusOK,
			code:   eventsclient.CodeNotFound,
			data:   `{"kind":"event"}`,
		},
		{
			name: "arguments violate the schema",
			params: func(t *testing.T) json.RawMessage {
				return streamRequestTestParams(t, func(params map[string]json.RawMessage) {
					params["arguments"] = json.RawMessage(`{"group":1}`)
				}, nil)
			},
			schemas: map[string]string{
				streamRequestTestEventName: `{"type":"object","required":["group"],` +
					`"properties":{"group":{"type":"string"}}}`,
			},
			status: nethttp.StatusBadRequest,
			code:   -32602,
			text:   "schema",
		},
		{
			name: "arguments carry a property differing only in case",
			params: func(t *testing.T) json.RawMessage {
				return streamRequestTestParams(t, func(params map[string]json.RawMessage) {
					params["arguments"] = json.RawMessage(`{"task":"mine","TASK":"theirs"}`)
				}, nil)
			},
			schemas: map[string]string{
				streamRequestTestEventName: `{"type":"object","properties":{"task":{"type":"string"}}}`,
			},
			status: nethttp.StatusBadRequest,
			code:   -32602,
			text:   "declare",
		},
		{
			name: "arguments carry an undeclared property",
			params: func(t *testing.T) json.RawMessage {
				return streamRequestTestParams(t, func(params map[string]json.RawMessage) {
					params["arguments"] = json.RawMessage(`{"task":"mine","probe":"own"}`)
				}, nil)
			},
			schemas: map[string]string{
				streamRequestTestEventName: `{"type":"object","properties":{"task":{"type":"string"}}}`,
			},
			status: nethttp.StatusBadRequest,
			code:   -32602,
			text:   "declare",
		},
	}
}

// TestStreamRequestRefusals checks every refusal row for status, code, data,
// text naming the check and echoed request id, with a string and an integer id.
func TestStreamRequestRefusals(t *testing.T) {
	for _, tc := range streamRequestTestTableRefusals() {
		for _, id := range streamRequestTestIDs {
			t.Run(tc.name+"/"+id.name, func(t *testing.T) {
				params := json.RawMessage(nil)
				if tc.params != nil {
					params = tc.params(t)
				}
				req, message := streamRequestTestFixture(t, id.raw, params)
				if tc.editHeaders != nil {
					tc.editHeaders(req)
				}
				lookup := streamRequestTestDefaultLookup(t)
				if tc.schemas != nil {
					lookup = streamRequestTestLookup(t, tc.schemas)
				}
				streamRequestTestAssertRefusal(t, req, message, lookup, tc.status, tc.code,
					tc.data, tc.text, id.raw)
			})
		}
	}
}

// TestStreamRequestRefusalOrder checks that an earlier row of the refusal
// table wins when a request also fails a later row.
func TestStreamRequestRefusalOrder(t *testing.T) {
	type orderCase struct {
		name   string
		edit   func(*nethttp.Request, *jsonrpc.Request, *testing.T)
		status int
		code   int64
		data   string
		text   string
	}
	cases := []orderCase{
		{
			name: "content type before accept",
			edit: func(r *nethttp.Request, m *jsonrpc.Request, t *testing.T) {
				r.Header.Set("Content-Type", "text/plain")
				r.Header.Set("Accept", "application/json")
			},
			status: nethttp.StatusUnsupportedMediaType,
			text:   "Content-Type",
		},
		{
			name: "accept before version header",
			edit: func(r *nethttp.Request, m *jsonrpc.Request, t *testing.T) {
				r.Header.Set("Accept", "application/json")
				r.Header.Del("Mcp-Protocol-Version")
			},
			status: nethttp.StatusBadRequest,
			text:   "Accept",
		},
		{
			name: "version header before meta protocol version",
			edit: func(r *nethttp.Request, m *jsonrpc.Request, t *testing.T) {
				r.Header.Del("Mcp-Protocol-Version")
				m.Params = streamRequestTestParams(t, nil, func(meta map[string]json.RawMessage) {
					delete(meta, "io.modelcontextprotocol/protocolVersion")
				})
			},
			status: nethttp.StatusBadRequest,
			code:   -32020,
			text:   "Mcp-Protocol-Version",
		},
		{
			name: "meta protocol version before equality",
			edit: func(r *nethttp.Request, m *jsonrpc.Request, t *testing.T) {
				m.Params = streamRequestTestParams(t, nil, func(meta map[string]json.RawMessage) {
					meta["io.modelcontextprotocol/protocolVersion"] = json.RawMessage(`42`)
				})
			},
			status: nethttp.StatusBadRequest,
			code:   -32602,
			text:   "protocolVersion",
		},
		{
			name: "equality before supported version",
			edit: func(r *nethttp.Request, m *jsonrpc.Request, t *testing.T) {
				m.Params = streamRequestTestParams(t, nil, func(meta map[string]json.RawMessage) {
					meta["io.modelcontextprotocol/protocolVersion"] = json.RawMessage(`"2026-08-01"`)
				})
			},
			status: nethttp.StatusBadRequest,
			code:   -32020,
			text:   "does not match",
		},
		{
			name: "supported version before method",
			edit: func(r *nethttp.Request, m *jsonrpc.Request, t *testing.T) {
				r.Header.Set("Mcp-Protocol-Version", "2026-08-01")
				m.Params = streamRequestTestParams(t, nil, func(meta map[string]json.RawMessage) {
					meta["io.modelcontextprotocol/protocolVersion"] = json.RawMessage(`"2026-08-01"`)
				})
				r.Header.Set("Mcp-Method", "tools/call")
			},
			status: nethttp.StatusBadRequest,
			code:   -32022,
			data:   `{"supported":["2026-07-28"],"requested":"2026-08-01"}`,
			text:   "not supported",
		},
		{
			name: "method before client capabilities",
			edit: func(r *nethttp.Request, m *jsonrpc.Request, t *testing.T) {
				r.Header.Del("Mcp-Method")
				m.Params = streamRequestTestParams(t, nil, func(meta map[string]json.RawMessage) {
					delete(meta, "io.modelcontextprotocol/clientCapabilities")
				})
			},
			status: nethttp.StatusBadRequest,
			code:   -32020,
			text:   "Mcp-Method",
		},
		{
			name: "client capabilities before name",
			edit: func(r *nethttp.Request, m *jsonrpc.Request, t *testing.T) {
				m.Params = streamRequestTestParams(t, func(params map[string]json.RawMessage) {
					params["name"] = json.RawMessage(`42`)
				}, func(meta map[string]json.RawMessage) {
					delete(meta, "io.modelcontextprotocol/clientCapabilities")
				})
			},
			status: nethttp.StatusBadRequest,
			code:   -32602,
			text:   "clientCapabilities",
		},
		{
			name: "name before name header",
			edit: func(r *nethttp.Request, m *jsonrpc.Request, t *testing.T) {
				r.Header.Set("Mcp-Name", "other.event")
				m.Params = streamRequestTestParams(t, func(params map[string]json.RawMessage) {
					params["name"] = json.RawMessage(`42`)
				}, nil)
			},
			status: nethttp.StatusBadRequest,
			code:   -32602,
			text:   "params.name",
		},
		{
			name: "name header before argument shapes",
			edit: func(r *nethttp.Request, m *jsonrpc.Request, t *testing.T) {
				r.Header.Set("Mcp-Name", "other.event")
				m.Params = streamRequestTestParams(t, func(params map[string]json.RawMessage) {
					params["cursor"] = json.RawMessage(`42`)
				}, nil)
			},
			status: nethttp.StatusBadRequest,
			code:   -32020,
			text:   "Mcp-Name",
		},
		{
			name: "argument shapes before offered name",
			edit: func(r *nethttp.Request, m *jsonrpc.Request, t *testing.T) {
				r.Header.Set("Mcp-Name", "missing.event")
				m.Params = streamRequestTestParams(t, func(params map[string]json.RawMessage) {
					params["name"] = json.RawMessage(`"missing.event"`)
					params["cursor"] = json.RawMessage(`42`)
				}, nil)
			},
			status: nethttp.StatusBadRequest,
			code:   -32602,
			text:   "cursor",
		},
		{
			name: "arguments before cursor within the shape row",
			edit: func(r *nethttp.Request, m *jsonrpc.Request, t *testing.T) {
				m.Params = streamRequestTestParams(t, func(params map[string]json.RawMessage) {
					params["arguments"] = json.RawMessage(`[]`)
					params["cursor"] = json.RawMessage(`42`)
				}, nil)
			},
			status: nethttp.StatusBadRequest,
			code:   -32602,
			text:   "arguments",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req, message := streamRequestTestFixture(t, `"order-1"`, nil)
			tc.edit(req, message, t)
			streamRequestTestAssertRefusal(t, req, message, streamRequestTestDefaultLookup(t),
				tc.status, tc.code, tc.data, tc.text, `"order-1"`)
		})
	}
}

// TestStreamRequestAcceptsTheBaseline checks that a valid request produces a
// stream request with the absent values and the default heartbeat.
func TestStreamRequestAcceptsTheBaseline(t *testing.T) {
	for _, id := range streamRequestTestIDs {
		t.Run(id.name, func(t *testing.T) {
			req, message := streamRequestTestFixture(t, id.raw, nil)
			got, refusal := checkStreamRequest(req, message, streamRequestTestDefaultLookup(t))
			if refusal != nil {
				t.Fatalf("checkStreamRequest refused the request: %+v", refusal)
			}
			if got.name != streamRequestTestEventName {
				t.Errorf("the request names %q, want %q", got.name, streamRequestTestEventName)
			}
			if string(got.arguments) != "{}" {
				t.Errorf("the request arguments are %s, want {}", got.arguments)
			}
			if got.cursor != nil {
				t.Errorf("the request cursor is %q, want nil", *got.cursor)
			}
			if got.maxAge != nil {
				t.Errorf("the request maxAge is %v, want nil", *got.maxAge)
			}
			if got.heartbeat != streamHeartbeatDefault {
				t.Errorf("the request heartbeat is %v, want %v", got.heartbeat, streamHeartbeatDefault)
			}
			if !reflect.DeepEqual(got.id.Raw(), message.ID.Raw()) {
				t.Errorf("the request id is %v, want %v", got.id.Raw(), message.ID.Raw())
			}
		})
	}
}

// TestStreamRequestNameHeader checks the Base64 form of Mcp-Name, a wrong
// value and a repeated header.
func TestStreamRequestNameHeader(t *testing.T) {
	const unicodeName = "café.event"
	t.Run("base64 name", func(t *testing.T) {
		encoded := "=?base64?" +
			base64.StdEncoding.EncodeToString([]byte(unicodeName)) + "?="
		req, message := streamRequestTestFixture(t, `"name-1"`, streamRequestTestParams(t,
			func(params map[string]json.RawMessage) {
				params["name"] = json.RawMessage(`"` + unicodeName + `"`)
			}, nil))
		req.Header.Set("Mcp-Name", encoded)
		lookup := streamRequestTestLookup(t, map[string]string{
			unicodeName: `{"type":"object"}`,
		})
		got, refusal := checkStreamRequest(req, message, lookup)
		if refusal != nil {
			t.Fatalf("checkStreamRequest refused the Base64 name: %+v", refusal)
		}
		if got.name != unicodeName {
			t.Errorf("the request name is %q, want %q", got.name, unicodeName)
		}
	})
	t.Run("base64 lookalike name", func(t *testing.T) {
		const lookalike = "=?base64?d29ya2Vycw==?="
		encoded := "=?base64?" + base64.StdEncoding.EncodeToString([]byte(lookalike)) + "?="
		req, message := streamRequestTestFixture(t, `"name-lookalike"`, streamRequestTestParams(t,
			func(params map[string]json.RawMessage) {
				params["name"] = json.RawMessage(strconv.Quote(lookalike))
			}, nil))
		req.Header.Set("Mcp-Name", encoded)
		lookup := streamRequestTestLookup(t, map[string]string{
			lookalike: `{"type":"object"}`,
		})
		got, refusal := checkStreamRequest(req, message, lookup)
		if refusal != nil {
			t.Fatalf("checkStreamRequest refused the Base64 lookalike name: %+v", refusal)
		}
		if got.name != lookalike {
			t.Errorf("the request name is %q, want %q", got.name, lookalike)
		}
	})
	t.Run("wrong base64 name", func(t *testing.T) {
		wrong := "=?base64?" + base64.StdEncoding.EncodeToString([]byte("other.event")) + "?="
		req, message := streamRequestTestFixture(t, `"name-2"`, nil)
		req.Header.Set("Mcp-Name", wrong)
		streamRequestTestAssertRefusal(t, req, message, streamRequestTestDefaultLookup(t),
			nethttp.StatusBadRequest, -32020, "", "Mcp-Name", `"name-2"`)
	})
	t.Run("repeated name header", func(t *testing.T) {
		req, message := streamRequestTestFixture(t, `"name-3"`, nil)
		req.Header.Add("Mcp-Name", streamRequestTestEventName)
		streamRequestTestAssertRefusal(t, req, message, streamRequestTestDefaultLookup(t),
			nethttp.StatusBadRequest, -32020, "", "repeated", `"name-3"`)
	})
}

// TestStreamRequestHeartbeat checks the granted heartbeat for an absent
// suggestion and for suggestions below, within and above its bounds.
func TestStreamRequestHeartbeat(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want time.Duration
	}{
		{name: "absent", raw: "", want: 30 * time.Second},
		{name: "1", raw: "1", want: 10 * time.Second},
		{name: "9999", raw: "9999", want: 10 * time.Second},
		{name: "10000", raw: "10000", want: 10 * time.Second},
		{name: "45000", raw: "45000", want: 45 * time.Second},
		{name: "60000", raw: "60000", want: 60 * time.Second},
		{name: "1e12", raw: "1000000000000", want: 60 * time.Second},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			params := streamRequestTestParams(t, nil, nil)
			if tc.raw != "" {
				params = streamRequestTestParams(t, func(params map[string]json.RawMessage) {
					params["heartbeatMs"] = json.RawMessage(tc.raw)
				}, nil)
			}
			req, message := streamRequestTestFixture(t, `"beat-1"`, params)
			got, refusal := checkStreamRequest(req, message, streamRequestTestDefaultLookup(t))
			if refusal != nil {
				t.Fatalf("checkStreamRequest refused heartbeatMs %s: %+v", tc.raw, refusal)
			}
			if got.heartbeat != tc.want {
				t.Errorf("heartbeatMs %s grants %v, want %v", tc.raw, got.heartbeat, tc.want)
			}
		})
	}
	for _, raw := range []string{`0`, `-1`, `1.5`, `"1000"`, `null`} {
		t.Run("invalid "+raw, func(t *testing.T) {
			req, message := streamRequestTestFixture(t, `"beat-2"`, streamRequestTestParams(t,
				func(params map[string]json.RawMessage) {
					params["heartbeatMs"] = json.RawMessage(raw)
				}, nil))
			streamRequestTestAssertRefusal(t, req, message, streamRequestTestDefaultLookup(t),
				nethttp.StatusBadRequest, -32602, "", "heartbeatMs", `"beat-2"`)
		})
	}
}

// TestStreamRequestAccept checks the Accept ranges that admit both media types and those that miss one.
func TestStreamRequestAccept(t *testing.T) {
	cases := []struct {
		name     string
		accept   string
		accepted bool
	}{
		{name: "wildcard accepts both", accept: "*/*", accepted: true},
		{name: "type wildcards accept both", accept: "application/*, text/*", accepted: true},
		{name: "event stream alone misses application/json", accept: "text/event-stream"},
		{name: "text wildcard alone misses application/json", accept: "text/*"},
		{name: "json alone misses text/event-stream", accept: "application/json"},
		{name: "application wildcard alone misses text/event-stream", accept: "application/*"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req, message := streamRequestTestFixture(t, `"accept-1"`, nil)
			req.Header.Set("Accept", tc.accept)
			if tc.accepted {
				if _, refusal := checkStreamRequest(req, message,
					streamRequestTestDefaultLookup(t)); refusal != nil {
					t.Fatalf("checkStreamRequest refused Accept %q: %+v", tc.accept, refusal)
				}
				return
			}
			streamRequestTestAssertRefusal(t, req, message, streamRequestTestDefaultLookup(t),
				nethttp.StatusBadRequest, 0, "", "Accept", `"accept-1"`)
		})
	}
}

// TestStreamRequestMaxAge checks maxAgeMs when absent, zero, an ordinary
// millisecond value and too large for a duration to hold.
func TestStreamRequestMaxAge(t *testing.T) {
	cases := []struct {
		name    string
		raw     string
		wantNil bool
		want    time.Duration
	}{
		{name: "absent", raw: "", wantNil: true},
		{name: "zero", raw: "0", want: 0},
		{name: "1000 ms", raw: "1000", want: time.Second},
		{name: "beyond duration", raw: "9223372036855", wantNil: true},
		{name: "beyond int64", raw: "10000000000000000000", wantNil: true},
		{name: "exponent beyond duration", raw: "1e19", wantNil: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			params := streamRequestTestParams(t, nil, nil)
			if tc.raw != "" {
				params = streamRequestTestParams(t, func(params map[string]json.RawMessage) {
					params["maxAgeMs"] = json.RawMessage(tc.raw)
				}, nil)
			}
			req, message := streamRequestTestFixture(t, `"age-1"`, params)
			got, refusal := checkStreamRequest(req, message, streamRequestTestDefaultLookup(t))
			if refusal != nil {
				t.Fatalf("checkStreamRequest refused maxAgeMs %s: %+v", tc.raw, refusal)
			}
			if tc.wantNil {
				if got.maxAge != nil {
					t.Errorf("maxAgeMs %s gives %v, want nil", tc.raw, *got.maxAge)
				}
				return
			}
			if got.maxAge == nil {
				t.Fatalf("maxAgeMs %s gives nil, want %v", tc.raw, tc.want)
			}
			if *got.maxAge != tc.want {
				t.Errorf("maxAgeMs %s gives %v, want %v", tc.raw, *got.maxAge, tc.want)
			}
		})
	}
	for _, raw := range []string{`-1`, `1.5`, `"1000"`, `null`} {
		t.Run("invalid "+raw, func(t *testing.T) {
			req, message := streamRequestTestFixture(t, `"age-2"`, streamRequestTestParams(t,
				func(params map[string]json.RawMessage) {
					params["maxAgeMs"] = json.RawMessage(raw)
				}, nil))
			streamRequestTestAssertRefusal(t, req, message, streamRequestTestDefaultLookup(t),
				nethttp.StatusBadRequest, -32602, "", "maxAgeMs", `"age-2"`)
		})
	}
}

// TestStreamRequestAbsentArguments checks absent arguments against a schema
// with a required property, and the same arguments when satisfied.
func TestStreamRequestAbsentArguments(t *testing.T) {
	schemas := map[string]string{
		streamRequestTestEventName: `{"type":"object","required":["group"],` +
			`"properties":{"group":{"type":"string"}}}`,
	}
	lookup := streamRequestTestLookup(t, schemas)
	t.Run("absent", func(t *testing.T) {
		req, message := streamRequestTestFixture(t, `"args-1"`, nil)
		streamRequestTestAssertRefusal(t, req, message, lookup, nethttp.StatusBadRequest,
			-32602, "", "schema", `"args-1"`)
	})
	t.Run("empty object", func(t *testing.T) {
		req, message := streamRequestTestFixture(t, `"args-2"`, streamRequestTestParams(t,
			func(params map[string]json.RawMessage) {
				params["arguments"] = json.RawMessage(`{}`)
			}, nil))
		streamRequestTestAssertRefusal(t, req, message, lookup, nethttp.StatusBadRequest,
			-32602, "", "schema", `"args-2"`)
	})
	t.Run("satisfied", func(t *testing.T) {
		req, message := streamRequestTestFixture(t, `"args-3"`, streamRequestTestParams(t,
			func(params map[string]json.RawMessage) {
				params["arguments"] = json.RawMessage(`{"group":"team"}`)
			}, nil))
		got, refusal := checkStreamRequest(req, message, lookup)
		if refusal != nil {
			t.Fatalf("checkStreamRequest refused valid arguments: %+v", refusal)
		}
		if !streamRequestTestJSONEqual(t, got.arguments, []byte(`{"group":"team"}`)) {
			t.Errorf("the request arguments are %s, want {\"group\":\"team\"}", got.arguments)
		}
	})
}

// TestStreamRequestUndeclaredArguments checks that a schema without properties
// takes only an empty object, that declared properties pass, and that the
// schema check runs before the declared-property check.
func TestStreamRequestUndeclaredArguments(t *testing.T) {
	t.Run("a schema without properties takes an empty object", func(t *testing.T) {
		lookup := streamRequestTestLookup(t, map[string]string{
			streamRequestTestEventName: `{"type":"object"}`,
		})
		req, message := streamRequestTestFixture(t, `"decl-1"`, streamRequestTestParams(t,
			func(params map[string]json.RawMessage) {
				params["arguments"] = json.RawMessage(`{}`)
			}, nil))
		if _, refusal := checkStreamRequest(req, message, lookup); refusal != nil {
			t.Fatalf("checkStreamRequest refused an empty object: %+v", refusal)
		}
		req, message = streamRequestTestFixture(t, `"decl-2"`, streamRequestTestParams(t,
			func(params map[string]json.RawMessage) {
				params["arguments"] = json.RawMessage(`{"probe":"own"}`)
			}, nil))
		streamRequestTestAssertRefusal(t, req, message, lookup, nethttp.StatusBadRequest,
			-32602, "", "declare", `"decl-2"`)
	})
	t.Run("declared properties pass", func(t *testing.T) {
		lookup := streamRequestTestLookup(t, map[string]string{
			streamRequestTestEventName: `{"type":"object","properties":{"task":{"type":"string"}}}`,
		})
		req, message := streamRequestTestFixture(t, `"decl-3"`, streamRequestTestParams(t,
			func(params map[string]json.RawMessage) {
				params["arguments"] = json.RawMessage(`{"task":"mine"}`)
			}, nil))
		got, refusal := checkStreamRequest(req, message, lookup)
		if refusal != nil {
			t.Fatalf("checkStreamRequest refused a declared property: %+v", refusal)
		}
		if !streamRequestTestJSONEqual(t, got.arguments, []byte(`{"task":"mine"}`)) {
			t.Errorf("the request arguments are %s, want {\"task\":\"mine\"}", got.arguments)
		}
	})
	t.Run("the schema check comes before the declared-property check", func(t *testing.T) {
		lookup := streamRequestTestLookup(t, map[string]string{
			streamRequestTestEventName: `{"type":"object","required":["task"],` +
				`"properties":{"task":{"type":"string"}}}`,
		})
		req, message := streamRequestTestFixture(t, `"decl-4"`, streamRequestTestParams(t,
			func(params map[string]json.RawMessage) {
				params["arguments"] = json.RawMessage(`{"task":1,"probe":"own"}`)
			}, nil))
		_, refusal := checkStreamRequest(req, message, lookup)
		if refusal == nil || refusal.err == nil {
			t.Fatal("checkStreamRequest accepted arguments failing the schema")
		}
		if !strings.Contains(refusal.err.Message, "schema") {
			t.Errorf("the refusal text %q does not name the schema check", refusal.err.Message)
		}
	})
}

// TestStreamRequestIsModern checks the protocol version rule for header and
// _meta values, including values sorting after 2026-07-28.
func TestStreamRequestIsModern(t *testing.T) {
	cases := []struct {
		name    string
		headers []string
		params  string
		want    bool
	}{
		{name: "header exact", headers: []string{"2026-07-28"}, want: true},
		{name: "header later", headers: []string{"2026-08-01"}, want: true},
		{name: "header older", headers: []string{"2025-11-25"}, want: false},
		{name: "header missing", want: false},
		{name: "header empty", headers: []string{""}, want: false},
		{
			name:    "header one modern among repeated",
			headers: []string{"2025-11-25", "2026-07-28"}, want: true,
		},
		{
			name: "header old meta exact", headers: []string{"2025-11-25"},
			params: `{"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28"}}`, want: true,
		},
		{
			name: "header exact meta old", headers: []string{"2026-07-28"},
			params: `{"_meta":{"io.modelcontextprotocol/protocolVersion":"2025-11-25"}}`, want: true,
		},
		{
			name:   "meta exact",
			params: `{"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28"}}`, want: true,
		},
		{
			name:   "meta later",
			params: `{"_meta":{"io.modelcontextprotocol/protocolVersion":"2027-01-01"}}`, want: true,
		},
		{
			name:   "meta older",
			params: `{"_meta":{"io.modelcontextprotocol/protocolVersion":"2025-11-25"}}`, want: false,
		},
		{
			name:   "meta not a string",
			params: `{"_meta":{"io.modelcontextprotocol/protocolVersion":20260728}}`, want: false,
		},
		{
			name:   "meta without protocol version",
			params: `{"_meta":{}}`, want: false,
		},
		{name: "params not an object", params: `[]`, want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(nethttp.MethodPost, "/mcp/agent", nil)
			for _, value := range tc.headers {
				req.Header.Add("Mcp-Protocol-Version", value)
			}
			params := tc.params
			if params == "" {
				params = `{}`
			}
			message := &jsonrpc.Request{Method: "events/stream", Params: json.RawMessage(params)}
			if got := isModern(req, message); got != tc.want {
				t.Errorf("isModern returned %v, want %v", got, tc.want)
			}
		})
	}
}

// TestStreamRequestRefusalForStatus checks that refusalFor gives each refusal
// code the status the refusal table names.
func TestStreamRequestRefusalForStatus(t *testing.T) {
	cases := []struct {
		code   int64
		status int
	}{
		{code: -32020, status: nethttp.StatusBadRequest},
		{code: -32022, status: nethttp.StatusBadRequest},
		{code: -32602, status: nethttp.StatusBadRequest},
		{code: -32023, status: nethttp.StatusOK},
		{code: -32024, status: nethttp.StatusOK},
		{code: -32603, status: nethttp.StatusOK},
	}
	for _, tc := range cases {
		refusal := refusalFor(&jsonrpc.Error{Code: tc.code, Message: "refused"})
		if refusal == nil {
			t.Fatalf("refusalFor(%d) returned nil", tc.code)
		}
		if refusal.status != tc.status {
			t.Errorf("refusalFor(%d) gives status %d, want %d",
				tc.code, refusal.status, tc.status)
		}
	}
	if refusalFor(nil) != nil {
		t.Error("refusalFor(nil) is not nil")
	}
}

// TestStreamRequestRefusalReturnsNameAndID checks that an unknown name and failing arguments return the request's name and id beside the refusal.
func TestStreamRequestRefusalReturnsNameAndID(t *testing.T) {
	for _, id := range streamRequestTestIDs {
		t.Run("unknown name/"+id.name, func(t *testing.T) {
			params := streamRequestTestParams(t, func(params map[string]json.RawMessage) {
				params["name"] = json.RawMessage(`"missing.event"`)
			}, nil)
			req, message := streamRequestTestFixture(t, id.raw, params)
			req.Header.Set("Mcp-Name", "missing.event")
			got, refusal := checkStreamRequest(req, message, streamRequestTestDefaultLookup(t))
			if refusal == nil || refusal.err == nil {
				t.Fatal("checkStreamRequest accepted an unknown name")
			}
			if refusal.err.Code != eventsclient.CodeNotFound {
				t.Errorf("the refusal code is %d, want %d", refusal.err.Code, eventsclient.CodeNotFound)
			}
			if got.name != "missing.event" {
				t.Errorf("the returned request names %q, want missing.event", got.name)
			}
			if !reflect.DeepEqual(got.id.Raw(), message.ID.Raw()) {
				t.Errorf("the returned request id is %v, want %v", got.id.Raw(), message.ID.Raw())
			}
		})
		t.Run("failing arguments/"+id.name, func(t *testing.T) {
			lookup := streamRequestTestLookup(t, map[string]string{
				streamRequestTestEventName: `{"type":"object","required":["group"],` +
					`"properties":{"group":{"type":"string"}}}`,
			})
			req, message := streamRequestTestFixture(t, id.raw, nil)
			got, refusal := checkStreamRequest(req, message, lookup)
			if refusal == nil || refusal.err == nil {
				t.Fatal("checkStreamRequest accepted arguments that fail the schema")
			}
			if refusal.err.Code != jsonrpc.CodeInvalidParams {
				t.Errorf("the refusal code is %d, want %d",
					refusal.err.Code, jsonrpc.CodeInvalidParams)
			}
			if got.name != streamRequestTestEventName {
				t.Errorf("the returned request names %q, want %q",
					got.name, streamRequestTestEventName)
			}
			if !reflect.DeepEqual(got.id.Raw(), message.ID.Raw()) {
				t.Errorf("the returned request id is %v, want %v", got.id.Raw(), message.ID.Raw())
			}
		})
	}
}

type unflushableResponseWriter struct {
	header nethttp.Header
	status int
	body   bytes.Buffer
}

func (w *unflushableResponseWriter) Header() nethttp.Header { return w.header }

func (w *unflushableResponseWriter) WriteHeader(status int) { w.status = status }

func (w *unflushableResponseWriter) Write(p []byte) (int, error) { return w.body.Write(p) }

// TestRefusalWriteAcceptsAWriterThatCannotFlush checks that writing a refusal to a writer without Flush still writes its status, length and body.
func TestRefusalWriteAcceptsAWriterThatCannotFlush(t *testing.T) {
	_, message := streamRequestTestFixture(t, `"refuse-1"`, nil)
	t.Run("plain text", func(t *testing.T) {
		writer := &unflushableResponseWriter{header: make(nethttp.Header)}
		(&refusal{status: nethttp.StatusBadRequest, text: "bad request"}).write(writer, message.ID)
		if writer.status != nethttp.StatusBadRequest {
			t.Errorf("the refusal answered status %d, want %d",
				writer.status, nethttp.StatusBadRequest)
		}
		if got := writer.header.Get("Content-Length"); got != strconv.Itoa(writer.body.Len()) {
			t.Errorf("the refusal answered Content-Length %q for a body of %d bytes",
				got, writer.body.Len())
		}
		if !strings.Contains(writer.body.String(), "bad request") {
			t.Errorf("the refusal body is %q, want it to name the check", writer.body.String())
		}
	})
	t.Run("JSON", func(t *testing.T) {
		writer := &unflushableResponseWriter{header: make(nethttp.Header)}
		refusalFor(&jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "bad arguments"}).
			write(writer, message.ID)
		if writer.status != nethttp.StatusBadRequest {
			t.Errorf("the refusal answered status %d, want %d",
				writer.status, nethttp.StatusBadRequest)
		}
		if got := writer.header.Get("Content-Length"); got != strconv.Itoa(writer.body.Len()) {
			t.Errorf("the refusal answered Content-Length %q for a body of %d bytes",
				got, writer.body.Len())
		}
		if got := writer.header.Get("Content-Type"); got != jsonMediaType {
			t.Errorf("the refusal answered Content-Type %q, want %q", got, jsonMediaType)
		}
	})
}
