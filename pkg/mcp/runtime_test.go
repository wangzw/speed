package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	nethttp "net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/core/coretest"
	speedhttp "github.com/vislake/speed/pkg/http"
	"github.com/vislake/speed/pkg/mcp/manifest"
)

// eventStreamOperationDocument is a fragment whose sole success response is an
// event stream, exported to a configured server.
const eventStreamOperationDocument = `{
  "openapi": "3.1.0",
  "info": {"title": "events", "version": "1.0.0"},
  "paths": {
    "/events": {
      "get": {
        "operationId": "events.stream",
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

// pingDocument is a fragment with one ordinary JSON operation for runtime tests.
const pingDocument = `{
  "openapi": "3.1.0",
  "info": {"title": "ping", "version": "1.0.0"},
  "paths": {
    "/ping": {
      "get": {
        "operationId": "ping",
        "responses": {
          "200": {
            "description": "The ping answer",
            "content": {"application/json": {"schema": {"type": "object", "properties": {"ok": {"type": "boolean"}}}}}
          }
        },
        "x-speed-mcp": {"servers": ["agent"], "read_only": true, "destructive": false, "idempotent": true}
      }
    }
  }
}`

// dispatchFunc lets a test answer a replay inline.
type dispatchFunc func(context.Context, string, nethttp.ResponseWriter, *nethttp.Request) error

func (f dispatchFunc) Dispatch(from context.Context, endpoint string,
	w nethttp.ResponseWriter, r *nethttp.Request,
) error {
	return f(from, endpoint, w, r)
}

// stubEndpointTenancy answers which endpoints resolve a tenant.
type stubEndpointTenancy map[string]bool

func (s stubEndpointTenancy) ResolvesTenant(endpoint string) bool { return s[endpoint] }

// testWaitLimit bounds how long a case driving the mounted route waits for a
// request to return.
func testWaitLimit() time.Duration { return coretest.Scale(60 * time.Second) }

func resultMessage(result *mcpsdk.CallToolResult) string {
	if len(result.Content) == 0 {
		return ""
	}
	if text, ok := result.Content[0].(*mcpsdk.TextContent); ok {
		return text.Text
	}
	return ""
}

func runtimeToolFromManifest(t *testing.T, module string, spec speedhttp.Spec, name string) *tool {
	t.Helper()
	tools := buildRuntimeTools(t, []core.Resource[speedhttp.Spec]{
		{Module: module, Value: spec},
	}, manifest.Options{DeclaredEndpoints: []string{"api"}, Servers: []string{"agent"}})
	for _, built := range tools {
		if built.def.Name == name {
			return built
		}
	}
	t.Fatalf("the fragment has no tool %q", name)
	return nil
}

// newOrdinaryTool builds a JSON tool whose replay answers the given dispatcher.
func newOrdinaryTool(t *testing.T, dispatcher speedhttp.Dispatcher) *tool {
	t.Helper()
	spec := speedhttp.Spec{
		Endpoint: "api", Prefix: "api", Version: "v1", Scope: speedhttp.ScopeSystem,
		Document: []byte(pingDocument),
	}
	built := runtimeToolFromManifest(t, "test.ping", spec, "ping")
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

// TestOrdinaryAnswersStayJSON checks that tools/list and an ordinary tool call
// answer application/json.
func TestOrdinaryAnswersStayJSON(t *testing.T) {
	ordinary := newOrdinaryTool(t, dispatchFunc(func(_ context.Context, _ string,
		w nethttp.ResponseWriter, _ *nethttp.Request,
	) error {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(nethttp.StatusOK)
		_, _ = io.WriteString(w, `{"ok":true}`)
		return nil
	}))
	s := &server{name: "agent", path: "/mcp/agent", tools: []*tool{ordinary}}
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
}

// TestAnEventStreamOperationExportedToAConfiguredServerFailsInit checks that
// Init refuses an operation that answers text/event-stream when a configured
// server offers it, naming the module, the operation and pkg/mcp/events.
func TestAnEventStreamOperationExportedToAConfiguredServerFailsInit(t *testing.T) {
	spec := speedhttp.Spec{
		Endpoint: "api", Prefix: "api", Version: "v1", Scope: speedhttp.ScopeSystem,
		Document: []byte(eventStreamOperationDocument),
	}
	a := newAssembly(t, apiSections())
	a.reg.Register(core.Module{Name: "test.events", Resources: []any{spec}})
	var offered []string
	err := a.drive(t, core.StageInit, withParticipants("test.events"), nil,
		func(_ context.Context, reg *core.Registry) error {
			p := eventProduct(t, reg)
			for _, tool := range p.servers["agent"].tools {
				offered = append(offered, tool.def.Name)
			}
			return nil
		})
	if err == nil {
		t.Fatalf("Init succeeded with an operation that answers text/event-stream, "+
			"and the server offers the tools %v", offered)
	}
	if !errors.Is(err, ErrUnsupportedOperation) {
		t.Fatalf("Init returned %v, want an error wrapping ErrUnsupportedOperation", err)
	}
	for _, want := range []string{"test.events", "events.stream", "pkg/mcp/events"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the error does not name %q: %v", want, err)
		}
	}
}

// TestAConfigurationWithTheEventCapStarts checks that a configuration setting
// mcp.max-event-bytes starts and passes the cap to its server.
func TestAConfigurationWithTheEventCapStarts(t *testing.T) {
	sections := workingSections(map[string]any{
		"agent": map[string]any{"endpoint": "mcp", "path": "/mcp/agent"},
	})
	sections["mcp"].(map[string]any)["max-event-bytes"] = 2048
	a := newAssemblyWithDocument(t, sections)
	err := a.drive(t, core.StageServe, nil, nil,
		func(_ context.Context, reg *core.Registry) error {
			p := eventProduct(t, reg)
			if got := p.servers["agent"].maxEventBytes; got != 2048 {
				t.Errorf("the server's event cap is %d, want 2048", got)
			}
			return nil
		})
	if err != nil {
		t.Fatalf("the assembly with mcp.max-event-bytes set failed: %v", err)
	}
}
