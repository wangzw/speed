package mcp

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	nethttp "net/http"
	"net/http/httptest"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/gin-gonic/gin"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"

	speedlog "github.com/vislake/speed/pkg/log"
)

// inProcessTransport serves requests through a handler instead of a socket, so
// the tests exercise the protocol with httptest recorders and bind no port.
type inProcessTransport struct {
	handler nethttp.Handler

	mu         sync.Mutex
	sessionIDs []string
}

func (t *inProcessTransport) RoundTrip(r *nethttp.Request) (*nethttp.Response, error) {
	recorder := httptest.NewRecorder()
	t.handler.ServeHTTP(recorder, r)
	response := recorder.Result()
	response.Request = r
	t.mu.Lock()
	t.sessionIDs = append(t.sessionIDs, response.Header.Values("Mcp-Session-Id")...)
	t.mu.Unlock()
	return response, nil
}

func (t *inProcessTransport) seenSessionID() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.sessionIDs) > 0
}

func routeHandler(s *server) nethttp.Handler {
	return routeHandlerWithLogger(s, slog.New(slog.DiscardHandler))
}

func routeHandlerWithLogger(s *server, logger *slog.Logger) nethttp.Handler {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.POST(s.path, s.mount())
	return nethttp.HandlerFunc(func(w nethttp.ResponseWriter, r *nethttp.Request) {
		engine.ServeHTTP(w, r.WithContext(speedlog.WithLogger(r.Context(), logger)))
	})
}

func sdkSession(t *testing.T, handler nethttp.Handler) (*mcpsdk.ClientSession, *inProcessTransport) {
	t.Helper()
	transport := &inProcessTransport{handler: handler}
	client := mcpsdk.NewClient(&mcpsdk.Implementation{Name: "test", Version: "1"}, nil)
	session, err := client.Connect(t.Context(), &mcpsdk.StreamableClientTransport{
		Endpoint:             "http://mcp.test" + "/mcp/agent",
		HTTPClient:           &nethttp.Client{Transport: transport},
		DisableStandaloneSSE: true,
	}, nil)
	if err != nil {
		t.Fatalf("connecting the SDK client: %v", err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session, transport
}

// TestAnSDKClientListsAnEmptyToolSet checks that an SDK client initializes, lists no
// tools, and receives no session id.
func TestAnSDKClientListsAnEmptyToolSet(t *testing.T) {
	s := &server{name: "agent", path: "/mcp/agent"}
	session, transport := sdkSession(t, routeHandler(s))

	tools, err := session.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatalf("tools/list: %v", err)
	}
	if len(tools.Tools) != 0 {
		t.Errorf("tools/list returned %d tools, want none", len(tools.Tools))
	}
	if transport.seenSessionID() {
		t.Error("an answer carried Mcp-Session-Id, and a stateless server sends none")
	}
}

// TestTheInitializeAnswerCarriesTheInstructions checks that the initialize answer
// carries the merged instructions, and none when there are none.
func TestTheInitializeAnswerCarriesTheInstructions(t *testing.T) {
	for name, want := range map[string]string{
		"present": "Use these tools together.",
		"absent":  "",
	} {
		t.Run(name, func(t *testing.T) {
			s := &server{name: "agent", path: "/mcp/agent", instructions: want}
			session, _ := sdkSession(t, routeHandler(s))
			if got := session.InitializeResult().Instructions; got != want {
				t.Errorf("the initialize answer carries instructions %q, want %q", got, want)
			}
		})
	}
}

// TestABatchBodyIsRefusedBeforeTheSDK checks that a batch body gets a 400 problem
// document before the SDK sees it.
func TestABatchBodyIsRefusedBeforeTheSDK(t *testing.T) {
	s := &server{name: "agent", path: "/mcp/agent"}
	body := `[{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}]`
	req := httptest.NewRequest(nethttp.MethodPost, "/mcp/agent", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	recorder := httptest.NewRecorder()

	routeHandler(s).ServeHTTP(recorder, req)

	if recorder.Code != nethttp.StatusBadRequest {
		t.Fatalf("a batch answered %d, want %d", recorder.Code, nethttp.StatusBadRequest)
	}
	if got := recorder.Header().Get("Content-Type"); !strings.HasPrefix(got, "application/problem+json") {
		t.Errorf("a batch answered Content-Type %q, want the problem document", got)
	}
	if got := recorder.Header().Get("Mcp-Session-Id"); got != "" {
		t.Errorf("a batch answered with Mcp-Session-Id %q", got)
	}
	payload, _ := io.ReadAll(recorder.Result().Body)
	if !strings.Contains(string(payload), `"status":400`) {
		t.Errorf("the batch refusal is not the problem document: %s", payload)
	}
}

// TestALoopbackRequestWithANonLoopbackHostIsServed checks that a loopback request
// with a non-loopback Host is served.
func TestALoopbackRequestWithANonLoopbackHostIsServed(t *testing.T) {
	s := &server{name: "agent", path: "/mcp/agent"}
	body := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{` +
		`"protocolVersion":"2025-06-18","capabilities":{},` +
		`"clientInfo":{"name":"test","version":"1"}}}`
	req := httptest.NewRequest(nethttp.MethodPost, "/mcp/agent", strings.NewReader(body))
	req.Host = "service.example.com"
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req = req.WithContext(context.WithValue(req.Context(), nethttp.LocalAddrContextKey,
		&loopbackAddr{}))
	recorder := httptest.NewRecorder()

	routeHandler(s).ServeHTTP(recorder, req)

	if recorder.Code != nethttp.StatusOK {
		t.Fatalf("a loopback request with a non-loopback host answered %d, want %d: %s",
			recorder.Code, nethttp.StatusOK, recorder.Body.String())
	}
}

type loopbackAddr struct{}

func (*loopbackAddr) Network() string { return "tcp" }
func (*loopbackAddr) String() string  { return "127.0.0.1:8080" }

// TestASingleMessageReachesTheSDKIntact checks that one message reaches the SDK
// unaltered.
func TestASingleMessageReachesTheSDKIntact(t *testing.T) {
	s := &server{name: "agent", path: "/mcp/agent"}
	body := `{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}`
	req := httptest.NewRequest(nethttp.MethodPost, "/mcp/agent", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	recorder := httptest.NewRecorder()

	routeHandler(s).ServeHTTP(recorder, req)

	if recorder.Code != nethttp.StatusOK {
		t.Fatalf("tools/list answered %d, want %d: %s", recorder.Code, nethttp.StatusOK,
			recorder.Body.String())
	}
	if payload := recorder.Body.String(); !strings.Contains(payload, `"tools":[]`) {
		t.Errorf("the SDK did not receive the message intact; it answered %s", payload)
	}
}

// TestABatchBodyAfterLeadingWhitespaceIsRefused checks that a batch body is refused
// after any leading whitespace.
func TestABatchBodyAfterLeadingWhitespaceIsRefused(t *testing.T) {
	s := &server{name: "agent", path: "/mcp/agent"}
	body := " \t\r\n" + `[{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}]`
	req := httptest.NewRequest(nethttp.MethodPost, "/mcp/agent", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	recorder := httptest.NewRecorder()

	routeHandler(s).ServeHTTP(recorder, req)

	assertProblem(t, recorder, nethttp.StatusBadRequest)
}

// TestTheInitializeAnswerDeclaresOnlyTools checks that the server declares only the
// tools capability, without list-changed notifications.
func TestTheInitializeAnswerDeclaresOnlyTools(t *testing.T) {
	s := &server{name: "agent", path: "/mcp/agent"}
	session, _ := sdkSession(t, routeHandler(s))

	caps := session.InitializeResult().Capabilities
	if caps == nil {
		t.Fatal("the initialize answer declares no capabilities")
	}
	raw, err := json.Marshal(caps)
	if err != nil {
		t.Fatalf("encoding the capabilities: %v", err)
	}
	var declared map[string]json.RawMessage
	if err := json.Unmarshal(raw, &declared); err != nil {
		t.Fatalf("decoding the capabilities: %v", err)
	}
	tools, ok := declared["tools"]
	if !ok {
		t.Fatal("the initialize answer declares no tools capability")
	}
	for _, unwanted := range []string{"resources", "prompts", "logging"} {
		if _, ok := declared[unwanted]; ok {
			t.Errorf("the initialize answer declares %s, want only tools", unwanted)
		}
	}
	var toolCaps map[string]json.RawMessage
	if err := json.Unmarshal(tools, &toolCaps); err != nil {
		t.Fatalf("decoding the tools capability: %v", err)
	}
	if _, ok := toolCaps["listChanged"]; ok {
		t.Error("the tools capability declares list-changed notifications")
	}
}

// TestTheSDKLogsBelowWarnAtDebug checks that the SDK's per-request lifecycle
// lines are written at Debug through the request's logger, while an SDK Error
// keeps its level.
func TestTheSDKLogsBelowWarnAtDebug(t *testing.T) {
	logs := &syncBuffer{}
	logger := slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	// The invalid tool name makes the SDK log an Error while it builds the
	// server for the request.
	s := &server{
		name: "agent", path: "/mcp/agent",
		tools: []*tool{{def: &mcpsdk.Tool{
			Name:        "not a tool name",
			InputSchema: map[string]any{"type": "object"},
		}}},
	}
	sdkSession(t, routeHandlerWithLogger(s, logger))

	var debugged, errored bool
	for _, record := range records(t, logs) {
		if record["level"] == "INFO" {
			t.Errorf("the SDK wrote an Info line through the request logger: %v", record)
		}
		if record["level"] == "DEBUG" {
			debugged = true
		}
		if msg, _ := record["msg"].(string); record["level"] == "ERROR" &&
			strings.Contains(msg, "AddTool") {
			errored = true
		}
	}
	if !debugged {
		t.Errorf("the SDK wrote no Debug line through the request logger; its log is:\n%s",
			logs.String())
	}
	if !errored {
		t.Errorf("an SDK Error did not arrive at Error; its log is:\n%s", logs.String())
	}
}

// TestTheServerVersionIsTheMainModuleVersion checks that the initialize answer
// reports the host's main module version.
func TestTheServerVersionIsTheMainModuleVersion(t *testing.T) {
	want := "(devel)"
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" {
		want = info.Main.Version
	}
	s := &server{name: "agent", path: "/mcp/agent"}
	session, _ := sdkSession(t, routeHandler(s))

	if got := session.InitializeResult().ServerInfo.Version; got != want {
		t.Errorf("the server reports version %q, want the main module version %q", got, want)
	}
}

// TestAnOverlongBodyIsRefusedWith413 checks that a body over the endpoint's limit
// answers 413 with a problem document.
func TestAnOverlongBodyIsRefusedWith413(t *testing.T) {
	s := &server{name: "agent", path: "/mcp/agent"}
	recorder := httptest.NewRecorder()
	req := httptest.NewRequest(nethttp.MethodPost, "/mcp/agent",
		strings.NewReader(strings.Repeat("a", 64)))
	req.Body = nethttp.MaxBytesReader(recorder, req.Body, 16)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")

	routeHandler(s).ServeHTTP(recorder, req)

	assertProblem(t, recorder, nethttp.StatusRequestEntityTooLarge)
}

func assertProblem(t *testing.T, recorder *httptest.ResponseRecorder, status int) {
	t.Helper()
	if recorder.Code != status {
		t.Fatalf("the request answered %d, want %d: %s", recorder.Code, status,
			recorder.Body.String())
	}
	if got := recorder.Header().Get("Content-Type"); !strings.HasPrefix(got, "application/problem+json") {
		t.Errorf("the refusal answered Content-Type %q, want the problem document", got)
	}
	payload, _ := io.ReadAll(recorder.Result().Body)
	if !strings.Contains(string(payload), `"status":`+strconv.Itoa(status)) {
		t.Errorf("the refusal is not the problem document: %s", payload)
	}
}
