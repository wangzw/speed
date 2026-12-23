package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	nethttp "net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/authn/authntest"
	"github.com/vislake/speed/pkg/core/coretest"
	speedhttp "github.com/vislake/speed/pkg/http"
	"github.com/vislake/speed/pkg/tenant"
)

type guardReplayDispatcher struct {
	calls    int
	endpoint string
	replay   *nethttp.Request
	answer   func(nethttp.ResponseWriter, *nethttp.Request) error
}

func (d *guardReplayDispatcher) Dispatch(_ context.Context, endpoint string,
	w nethttp.ResponseWriter, r *nethttp.Request,
) error {
	d.calls++
	d.endpoint = endpoint
	d.replay = r
	if d.answer != nil {
		return d.answer(w, r)
	}
	w.WriteHeader(nethttp.StatusOK)
	return nil
}

func guardAuthedRequest(t *testing.T, ctx context.Context) *nethttp.Request {
	t.Helper()
	return replayFrom(t, authntest.Context(t, ctx, authntest.WithBoundTenant("tenant-id")))
}

// TestGuardStatusVerdicts checks that every guard answer status maps to its ruling verdict.
func TestGuardStatusVerdicts(t *testing.T) {
	const answerBody = `{"reason":"do-not-leak"}`
	cases := []struct {
		name    string
		status  int
		code    int64
		unauth  bool
		wantErr bool
	}{
		{name: "ok", status: nethttp.StatusOK},
		{name: "created", status: nethttp.StatusCreated},
		{name: "no content", status: nethttp.StatusNoContent},
		{name: "bad request", status: nethttp.StatusBadRequest, code: guardInvalidParamsCode},
		{name: "unauthorized", status: nethttp.StatusUnauthorized, code: guardForbiddenCode, unauth: true},
		{name: "forbidden", status: nethttp.StatusForbidden, code: guardForbiddenCode},
		{name: "not found", status: nethttp.StatusNotFound, code: guardForbiddenCode},
		{name: "gone", status: nethttp.StatusGone, code: guardForbiddenCode},
		{name: "unprocessable", status: nethttp.StatusUnprocessableEntity, code: guardInvalidParamsCode},
		{name: "redirect", status: nethttp.StatusFound, wantErr: true},
		{name: "too many requests", status: nethttp.StatusTooManyRequests, wantErr: true},
		{name: "server error", status: nethttp.StatusInternalServerError, wantErr: true},
		{name: "unavailable", status: nethttp.StatusServiceUnavailable, wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			guard := fixtureTool(t, "tasks.get")
			dispatcher := dispatchFunc(func(_ context.Context, _ string,
				w nethttp.ResponseWriter, _ *nethttp.Request,
			) error {
				w.WriteHeader(tc.status)
				if tc.status == nethttp.StatusNoContent {
					return nil
				}
				_, err := w.Write([]byte(answerBody))
				return err
			})
			guardFn := guard.makeGuard(guardTestEventName, dispatcher, &stubAddresser{addressable: true},
				stubNames{name: "acme"})
			ruling, err := guardFn(context.Background(),
				guardAuthedRequest(t, context.Background()), json.RawMessage(`{"task":"42"}`))
			if tc.wantErr {
				if err == nil {
					t.Fatalf("status %d returned no error", tc.status)
				}
				if ruling.refusal != nil || ruling.unauthenticated {
					t.Errorf("status %d returned verdict %+v, want no decision", tc.status, ruling)
				}
				if strings.Contains(err.Error(), "do-not-leak") {
					t.Errorf("the error carries the guard's body: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("status %d returned %v", tc.status, err)
			}
			if tc.code == 0 {
				if ruling.refusal != nil || ruling.unauthenticated {
					t.Errorf("status %d returned verdict %+v, want no refusal", tc.status, ruling)
				}
				return
			}
			if ruling.refusal == nil {
				t.Fatalf("status %d returned no refusal", tc.status)
			}
			if ruling.refusal.Code != tc.code {
				t.Errorf("status %d returned code %d, want %d",
					tc.status, ruling.refusal.Code, tc.code)
			}
			if ruling.unauthenticated != tc.unauth {
				t.Errorf("status %d marked unauthenticated %v, want %v",
					tc.status, ruling.unauthenticated, tc.unauth)
			}
			if ruling.refusal.Message == "" {
				t.Errorf("status %d returned a refusal with no message", tc.status)
			}
			if strings.Contains(ruling.refusal.Message, "do-not-leak") {
				t.Errorf("the refusal carries the guard's body: %s", ruling.refusal.Message)
			}
		})
	}
}

// TestGuardDiscardsABodyPastTheResultLimit checks that a guard answer longer than the result cap is accepted without an error.
func TestGuardDiscardsABodyPastTheResultLimit(t *testing.T) {
	guard := fixtureTool(t, "tasks.get")
	body := bytes.Repeat([]byte("x"), int(2*defaultMaxResultBytes))
	var dispatched int64
	dispatcher := dispatchFunc(func(_ context.Context, _ string,
		w nethttp.ResponseWriter, _ *nethttp.Request,
	) error {
		w.WriteHeader(nethttp.StatusOK)
		for _, chunk := range [][]byte{body[:len(body)/2], body[len(body)/2:]} {
			n, err := w.Write(chunk)
			if err != nil {
				return err
			}
			dispatched += int64(n)
		}
		return nil
	})
	ruling, err := guard.makeGuard(guardTestEventName, dispatcher, &stubAddresser{addressable: true},
		stubNames{name: "acme"})(context.Background(),
		guardAuthedRequest(t, context.Background()), json.RawMessage(`{"task":"42"}`))
	if err != nil {
		t.Fatalf("the guard run returned %v", err)
	}
	if ruling.refusal != nil {
		t.Fatalf("the guard refused a long answer: %+v", ruling.refusal)
	}
	if dispatched != int64(len(body)) {
		t.Errorf("the recorder accepted %d of %d body bytes", dispatched, len(body))
	}
}

// TestGuardSendsOnlyMatchingArguments checks that path, query and array parameters reach the guard as a tool call sends them, and other arguments do not.
func TestGuardSendsOnlyMatchingArguments(t *testing.T) {
	cases := []struct {
		name     string
		task     any
		wantPath string
	}{
		{name: "string path", task: "42", wantPath: "/api/v1/tenants/acme/tasks/42"},
		{name: "number path", task: 42, wantPath: "/api/v1/tenants/acme/tasks/42"},
		{name: "boolean path", task: true, wantPath: "/api/v1/tenants/acme/tasks/true"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			guard := scalarQueryTool(t)
			dispatcher := &guardReplayDispatcher{}
			guardFn := guard.makeGuard(guardTestEventName, dispatcher, &stubAddresser{addressable: true},
				stubNames{name: "acme"})
			ruling, err := guardFn(context.Background(),
				guardAuthedRequest(t, context.Background()), arguments(t, map[string]any{
					"task":      tc.task,
					"probe":     "east",
					"fields":    []any{"id", "title"},
					"tenant":    "other",
					"warehouse": "north",
				}))
			if err != nil {
				t.Fatalf("the guard run returned %v", err)
			}
			if ruling.refusal != nil {
				t.Fatalf("the guard refused: %+v", ruling.refusal)
			}
			if dispatcher.calls != 1 {
				t.Fatalf("the guard dispatched %d times, want once", dispatcher.calls)
			}
			if dispatcher.endpoint != "api" {
				t.Errorf("the replay targeted endpoint %q, want api", dispatcher.endpoint)
			}
			replay := dispatcher.replay
			if replay.URL.Path != tc.wantPath {
				t.Errorf("the replay path is %q, want %q", replay.URL.Path, tc.wantPath)
			}
			query := replay.URL.Query()
			if got := query["fields"]; !slices.Equal(got, []string{"id", "title"}) {
				t.Errorf("the fields query is %v, want [id title]", got)
			}
			if got := query["probe"]; !slices.Equal(got, []string{"east"}) {
				t.Errorf("the probe query is %v, want [east]", got)
			}
			for _, absent := range []string{"tenant", "warehouse"} {
				if _, present := query[absent]; present {
					t.Errorf("the replay carried the query %q: %v", absent, query[absent])
				}
			}
			if got := replay.Header.Get("X-Tenant"); got != "acme" {
				t.Errorf("the addressed tenant is %q, want acme", got)
			}
		})
	}
}

// TestGuardTenantComesFromTheToken checks that the guard's tenant path parameter is filled from the bound tenant, not from an argument of that name.
func TestGuardTenantComesFromTheToken(t *testing.T) {
	t.Run("an argument naming a tenant does not choose it", func(t *testing.T) {
		guard := fixtureTool(t, "tasks.get")
		dispatcher := &guardReplayDispatcher{}
		ruling, err := guard.makeGuard(guardTestEventName, dispatcher, &stubAddresser{addressable: true},
			stubNames{name: "acme"})(context.Background(),
			guardAuthedRequest(t, context.Background()),
			json.RawMessage(`{"tenant":"other","task":"42"}`))
		if err != nil {
			t.Fatalf("the guard run returned %v", err)
		}
		if ruling.refusal != nil {
			t.Fatalf("the guard refused: %+v", ruling.refusal)
		}
		replay := dispatcher.replay
		if want := "/api/v1/tenants/acme/tasks/42"; replay.URL.Path != want {
			t.Errorf("the replay path is %q, want %q", replay.URL.Path, want)
		}
		if got := replay.URL.RawQuery; got != "" {
			t.Errorf("the replay carries the query %q, want none", got)
		}
		if got := replay.Header.Get("X-Tenant"); got != "acme" {
			t.Errorf("the addressed tenant is %q, want acme", got)
		}
	})

	t.Run("an argument naming a tenant does not replace the bound tenant", func(t *testing.T) {
		guard := fixtureTool(t, "tasks.get")
		dispatcher := &guardReplayDispatcher{}
		ruling, err := guard.makeGuard(guardTestEventName, dispatcher, &stubAddresser{addressable: true},
			stubNames{name: "acme"})(context.Background(),
			replayFrom(t, context.Background()),
			json.RawMessage(`{"tenant":"other","task":"42"}`))
		if err != nil {
			t.Fatalf("the guard run returned %v", err)
		}
		if ruling.refusal == nil || ruling.refusal.Code != guardForbiddenCode {
			t.Fatalf("the verdict is %+v, want the Forbidden refusal", ruling)
		}
		if ruling.unauthenticated {
			t.Error("the missing bound tenant is marked unauthenticated")
		}
		if dispatcher.calls != 0 {
			t.Errorf("the guard dispatched %d times, want no request", dispatcher.calls)
		}
	})
}

// TestGuardArgumentRefusalIsInvalidParams checks that an argument refusal becomes the invalid-params refusal without a replay.
func TestGuardArgumentRefusalIsInvalidParams(t *testing.T) {
	cases := map[string]json.RawMessage{
		"missing path argument":   json.RawMessage(`{}`),
		"non-scalar query array":  json.RawMessage(`{"task":"42","fields":{"a":"b"}}`),
		"path value with a slash": json.RawMessage(`{"task":"a/b"}`),
	}
	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			guard := fixtureTool(t, "tasks.get")
			dispatcher := &guardReplayDispatcher{}
			ruling, err := guard.makeGuard(guardTestEventName, dispatcher, &stubAddresser{addressable: true},
				stubNames{name: "acme"})(context.Background(),
				guardAuthedRequest(t, context.Background()), raw)
			if err != nil {
				t.Fatalf("the guard run returned %v", err)
			}
			if ruling.refusal == nil || ruling.refusal.Code != guardInvalidParamsCode {
				t.Fatalf("the verdict is %+v, want the invalid-params refusal", ruling)
			}
			if ruling.unauthenticated {
				t.Error("an argument refusal is marked unauthenticated")
			}
			if dispatcher.calls != 0 {
				t.Errorf("the guard dispatched %d times, want no request", dispatcher.calls)
			}
		})
	}
}

// TestGuardTenantFailuresMakeNoRequest checks that a missing, unknown or deleted bound tenant refuses with Forbidden and a failing lookup decides nothing, both without a replay.
func TestGuardTenantFailuresMakeNoRequest(t *testing.T) {
	t.Run("no identity", func(t *testing.T) {
		guard := fixtureTool(t, "tasks.get")
		dispatcher := &guardReplayDispatcher{}
		ruling, err := guard.makeGuard(guardTestEventName, dispatcher, &stubAddresser{addressable: true},
			stubNames{name: "acme"})(context.Background(),
			replayFrom(t, context.Background()), json.RawMessage(`{"task":"42"}`))
		if err != nil {
			t.Fatalf("the guard run returned %v", err)
		}
		if ruling.refusal == nil || ruling.refusal.Code != guardForbiddenCode ||
			ruling.unauthenticated {
			t.Errorf("the verdict is %+v, want the Forbidden refusal", ruling)
		}
		if !strings.Contains(ruling.refusal.Message, "bound tenant") {
			t.Errorf("the refusal does not name the bound tenant: %s", ruling.refusal.Message)
		}
		if dispatcher.calls != 0 {
			t.Errorf("the guard dispatched %d times, want no request", dispatcher.calls)
		}
	})

	t.Run("no bound tenant", func(t *testing.T) {
		guard := fixtureTool(t, "tasks.get")
		dispatcher := &guardReplayDispatcher{}
		ruling, err := guard.makeGuard(guardTestEventName, dispatcher, &stubAddresser{addressable: true},
			stubNames{name: "acme"})(context.Background(),
			replayFrom(t, authntest.Context(t, context.Background())),
			json.RawMessage(`{"task":"42"}`))
		if err != nil {
			t.Fatalf("the guard run returned %v", err)
		}
		if ruling.refusal == nil || ruling.refusal.Code != guardForbiddenCode ||
			ruling.unauthenticated {
			t.Errorf("the verdict is %+v, want the Forbidden refusal", ruling)
		}
		if dispatcher.calls != 0 {
			t.Errorf("the guard dispatched %d times, want no request", dispatcher.calls)
		}
	})

	t.Run("unknown tenant name", func(t *testing.T) {
		guard := fixtureTool(t, "tasks.get")
		dispatcher := &guardReplayDispatcher{}
		ruling, err := guard.makeGuard(guardTestEventName, dispatcher, &stubAddresser{addressable: true},
			stubNames{})(context.Background(),
			guardAuthedRequest(t, context.Background()), json.RawMessage(`{"task":"42"}`))
		if err != nil {
			t.Fatalf("the guard run returned %v", err)
		}
		if ruling.refusal == nil || ruling.refusal.Code != guardForbiddenCode ||
			ruling.unauthenticated {
			t.Errorf("the verdict is %+v, want the Forbidden refusal", ruling)
		}
		if !strings.Contains(ruling.refusal.Message, "does not exist") {
			t.Errorf("the refusal does not name the gone tenant: %s", ruling.refusal.Message)
		}
		if dispatcher.calls != 0 {
			t.Errorf("the guard dispatched %d times, want no request", dispatcher.calls)
		}
	})

	t.Run("no name resolver", func(t *testing.T) {
		guard := fixtureTool(t, "tasks.get")
		dispatcher := &guardReplayDispatcher{}
		ruling, err := guard.makeGuard(guardTestEventName, dispatcher, &stubAddresser{addressable: true},
			nil)(context.Background(),
			guardAuthedRequest(t, context.Background()), json.RawMessage(`{"task":"42"}`))
		if err != nil {
			t.Fatalf("the guard run returned %v", err)
		}
		if ruling.refusal == nil || ruling.refusal.Code != guardForbiddenCode ||
			ruling.unauthenticated {
			t.Errorf("the verdict is %+v, want the Forbidden refusal", ruling)
		}
		if dispatcher.calls != 0 {
			t.Errorf("the guard dispatched %d times, want no request", dispatcher.calls)
		}
	})

	t.Run("unknown catalog row", func(t *testing.T) {
		guard := fixtureTool(t, "tasks.get")
		guard.catalog = &stubCatalog{found: false}
		dispatcher := &guardReplayDispatcher{}
		ruling, err := guard.makeGuard(guardTestEventName, dispatcher, &stubAddresser{addressable: true},
			stubNames{name: "acme"})(context.Background(),
			guardAuthedRequest(t, context.Background()), json.RawMessage(`{"task":"42"}`))
		if err != nil {
			t.Fatalf("the guard run returned %v", err)
		}
		if ruling.refusal == nil || ruling.refusal.Code != guardForbiddenCode ||
			ruling.unauthenticated {
			t.Errorf("the verdict is %+v, want the Forbidden refusal", ruling)
		}
		if dispatcher.calls != 0 {
			t.Errorf("the guard dispatched %d times, want no request", dispatcher.calls)
		}
	})

	t.Run("deleted bound tenant", func(t *testing.T) {
		guard := fixtureTool(t, "tasks.get")
		guard.catalog = &stubCatalog{
			row:   tenant.Tenant{ID: "tenant-id", Name: "gone", Status: tenant.StatusDeleted},
			found: true,
		}
		dispatcher := &guardReplayDispatcher{}
		ruling, err := guard.makeGuard(guardTestEventName, dispatcher, &stubAddresser{addressable: true},
			stubNames{name: "acme"})(context.Background(),
			guardAuthedRequest(t, context.Background()), json.RawMessage(`{"task":"42"}`))
		if err != nil {
			t.Fatalf("the guard run returned %v", err)
		}
		if ruling.refusal == nil || ruling.refusal.Code != guardForbiddenCode ||
			ruling.unauthenticated {
			t.Errorf("the verdict is %+v, want the Forbidden refusal", ruling)
		}
		if dispatcher.calls != 0 {
			t.Errorf("the guard dispatched %d times, want no request", dispatcher.calls)
		}
	})

	t.Run("a failing name lookup decides nothing", func(t *testing.T) {
		guard := fixtureTool(t, "tasks.get")
		dispatcher := &guardReplayDispatcher{}
		ruling, err := guard.makeGuard(guardTestEventName, dispatcher, &stubAddresser{addressable: true},
			stubNames{err: errNoName})(context.Background(),
			guardAuthedRequest(t, context.Background()), json.RawMessage(`{"task":"42"}`))
		if err == nil {
			t.Fatal("a name lookup error returned no error")
		}
		if ruling.refusal != nil || ruling.unauthenticated {
			t.Errorf("a name lookup error returned verdict %+v, want no decision", ruling)
		}
		if dispatcher.calls != 0 {
			t.Errorf("the guard dispatched %d times, want no request", dispatcher.calls)
		}
	})

	t.Run("a failing catalog read decides nothing", func(t *testing.T) {
		guard := fixtureTool(t, "tasks.get")
		guard.catalog = &stubCatalog{err: errNoName}
		dispatcher := &guardReplayDispatcher{}
		ruling, err := guard.makeGuard(guardTestEventName, dispatcher, &stubAddresser{addressable: true},
			stubNames{name: "acme"})(context.Background(),
			guardAuthedRequest(t, context.Background()), json.RawMessage(`{"task":"42"}`))
		if err == nil {
			t.Fatal("a catalog read error returned no error")
		}
		if ruling.refusal != nil || ruling.unauthenticated {
			t.Errorf("a catalog read error returned verdict %+v, want no decision", ruling)
		}
		if dispatcher.calls != 0 {
			t.Errorf("the guard dispatched %d times, want no request", dispatcher.calls)
		}
	})
}

// TestGuardTenantNameWriteFailuresAreErrors checks that a tenant name that cannot be written makes the guard run an error without a replay.
func TestGuardTenantNameWriteFailuresAreErrors(t *testing.T) {
	cases := []struct {
		name      string
		addresser tenant.Addresser
		names     tenant.NameResolver
	}{
		{name: "no addresser", addresser: nil, names: stubNames{name: "acme"}},
		{
			name:      "addresser refuses",
			addresser: &stubAddresser{err: errors.New("the extraction cannot write")},
			names:     stubNames{name: "acme"},
		},
		{
			name:      "tenant name is not a path segment",
			addresser: &stubAddresser{addressable: true},
			names:     stubNames{name: "a/b"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			guard := fixtureTool(t, "tasks.get")
			dispatcher := &guardReplayDispatcher{}
			ruling, err := guard.makeGuard(guardTestEventName, dispatcher, tc.addresser, tc.names)(
				context.Background(), guardAuthedRequest(t, context.Background()),
				json.RawMessage(`{"task":"42"}`))
			if err == nil {
				t.Fatal("the guard run returned no error")
			}
			if ruling.refusal != nil || ruling.unauthenticated {
				t.Errorf("the guard run returned verdict %+v, want no decision", ruling)
			}
			if dispatcher.calls != 0 {
				t.Errorf("the guard dispatched %d times, want no request", dispatcher.calls)
			}
		})
	}
}

// TestGuardRefusedDispatchIsAnError checks that a refused dispatch makes the guard run an error without a verdict.
func TestGuardRefusedDispatchIsAnError(t *testing.T) {
	guard := fixtureTool(t, "tasks.get")
	dispatcher := dispatchFunc(func(context.Context, string, nethttp.ResponseWriter,
		*nethttp.Request,
	) error {
		return speedhttp.ErrNotAccepting
	})
	ruling, err := guard.makeGuard(guardTestEventName, dispatcher, &stubAddresser{addressable: true},
		stubNames{name: "acme"})(context.Background(),
		guardAuthedRequest(t, context.Background()), json.RawMessage(`{"task":"42"}`))
	if err == nil {
		t.Fatal("a refused dispatch returned no error")
	}
	if !errors.Is(err, speedhttp.ErrNotAccepting) {
		t.Errorf("the error is %v, want the refused dispatch", err)
	}
	if ruling.refusal != nil || ruling.unauthenticated {
		t.Errorf("a refused dispatch returned verdict %+v, want no decision", ruling)
	}
}

// TestGuardReplayCarriesCredentialsAndDropsMCPHeaders checks that credentials and language travel with the guard replay while MCP headers do not.
func TestGuardReplayCarriesCredentialsAndDropsMCPHeaders(t *testing.T) {
	guard := fixtureTool(t, "tasks.get")
	dispatcher := &guardReplayDispatcher{}
	req := guardAuthedRequest(t, context.Background())
	for name, value := range map[string]string{
		"Authorization":        "Bearer token",
		"Cookie":               "sid=1",
		"Accept-Language":      "zh-CN",
		"Origin":               "http://example.test",
		"X-Forwarded-For":      "203.0.113.9",
		"Mcp-Protocol-Version": "2026-07-28",
		"Mcp-Method":           "events/stream",
		"Mcp-Name":             "orders",
		"Mcp-Session-Id":       "session",
		"Content-Type":         "application/json",
		"Accept":               "application/json, text/event-stream",
	} {
		req.Header.Set(name, value)
	}
	ruling, err := guard.makeGuard(guardTestEventName, dispatcher, &stubAddresser{addressable: true},
		stubNames{name: "acme"})(context.Background(), req, json.RawMessage(`{"task":"42"}`))
	if err != nil {
		t.Fatalf("the guard run returned %v", err)
	}
	if ruling.refusal != nil {
		t.Fatalf("the guard refused: %+v", ruling.refusal)
	}
	replay := dispatcher.replay
	for name, want := range map[string]string{
		"Authorization":   "Bearer token",
		"Cookie":          "sid=1",
		"Accept-Language": "zh-CN",
		"Origin":          "http://example.test",
		"X-Forwarded-For": "203.0.113.9",
		"Accept":          "application/json",
	} {
		if got := replay.Header.Get(name); got != want {
			t.Errorf("the replay header %s is %q, want %q", name, got, want)
		}
	}
	for name := range replay.Header {
		if strings.HasPrefix(strings.ToLower(name), "mcp-") {
			t.Errorf("the replay keeps the MCP header %s", name)
		}
	}
	for _, name := range []string{"Content-Type", "Content-Encoding", "Accept-Encoding"} {
		if got := replay.Header.Values(name); len(got) != 0 {
			t.Errorf("the replay keeps the MCP-message header %s: %v", name, got)
		}
	}
}

// TestGuardPanicsBecomeErrors checks that a guard run that panics becomes an error through supervise with one error record carrying the stack.
func TestGuardPanicsBecomeErrors(t *testing.T) {
	cases := map[string]func(){
		"abort handler": func() { panic(nethttp.ErrAbortHandler) },
		"another error": func() { panic(errors.New("the endpoint broke")) },
		"a value":       func() { panic("the endpoint broke") },
	}
	for name, panicFn := range cases {
		t.Run(name, func(t *testing.T) {
			guard := fixtureTool(t, "tasks.get")
			dispatcher := dispatchFunc(func(context.Context, string, nethttp.ResponseWriter,
				*nethttp.Request,
			) error {
				panicFn()
				return nil
			})
			guardFn := guard.makeGuard(guardTestEventName, dispatcher, &stubAddresser{addressable: true},
				stubNames{name: "acme"})
			req := guardAuthedRequest(t, context.Background())
			logger, logs := sourceCallsTestLogger()
			answer, returned := supervise(context.Background(), eventSourceCallLimit, logger,
				func(ctx context.Context) (verdict, error) {
					return guardFn(ctx, req, json.RawMessage(`{"task":"42"}`))
				})
			got := <-answer
			<-returned
			if got.err == nil {
				t.Fatal("the panic returned no error")
			}
			if got.value.refusal != nil || got.value.unauthenticated {
				t.Errorf("the panic returned verdict %+v, want no decision", got.value)
			}
			errorRecords := 0
			for _, record := range sourceCallsLogRecords(t, logs) {
				if record["level"] != "ERROR" {
					continue
				}
				errorRecords++
				if stack, _ := record["stack"].(string); stack == "" {
					t.Errorf("the panic log record carries no stack: %v", record)
				}
			}
			if errorRecords != 1 {
				t.Errorf("the panic wrote %d error records, want 1; logs:\n%s",
					errorRecords, logs.String())
			}
		})
	}
}

const guardTestEventName = "test.events.notice"

// TestGuardCheckOfBackground checks that a context with no guard replay mark reports "", false.
func TestGuardCheckOfBackground(t *testing.T) {
	event, ok := GuardCheckOf(context.Background())
	if event != "" || ok {
		t.Errorf("GuardCheckOf(context.Background()) is %q, %v, want \"\", false", event, ok)
	}
}

// TestGuardReplayMarksItsRequest checks that the guard replay handed to the dispatcher carries the event type's name while the request it came from does not.
func TestGuardReplayMarksItsRequest(t *testing.T) {
	guard := fixtureTool(t, "tasks.get")
	var gotEvent string
	var gotOK bool
	dispatcher := dispatchFunc(func(_ context.Context, _ string,
		w nethttp.ResponseWriter, r *nethttp.Request,
	) error {
		gotEvent, gotOK = GuardCheckOf(r.Context())
		w.WriteHeader(nethttp.StatusOK)
		return nil
	})
	req := guardAuthedRequest(t, context.Background())
	ruling, err := guard.makeGuard(guardTestEventName, dispatcher, &stubAddresser{addressable: true},
		stubNames{name: "acme"})(context.Background(), req, json.RawMessage(`{"task":"42"}`))
	if err != nil {
		t.Fatalf("the guard run returned %v", err)
	}
	if ruling.refusal != nil {
		t.Fatalf("the guard refused: %+v", ruling.refusal)
	}
	if gotEvent != guardTestEventName || !gotOK {
		t.Errorf("the guard replay recorded %q, %v, want %q, true", gotEvent, gotOK,
			guardTestEventName)
	}
	if event, ok := GuardCheckOf(req.Context()); event != "" || ok {
		t.Errorf("the original request recorded %q, %v, want \"\", false", event, ok)
	}
}

// TestGuardBlockedRunEndsWithItsContext checks that a guard run blocked in the replay returns with its context.
func TestGuardBlockedRunEndsWithItsContext(t *testing.T) {
	guard := fixtureTool(t, "tasks.get")
	started := make(chan struct{})
	dispatcher := dispatchFunc(func(_ context.Context, _ string, _ nethttp.ResponseWriter,
		r *nethttp.Request,
	) error {
		close(started)
		<-r.Context().Done()
		return r.Context().Err()
	})
	guardFn := guard.makeGuard(guardTestEventName, dispatcher, &stubAddresser{addressable: true},
		stubNames{name: "acme"})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req := guardAuthedRequest(t, context.Background())
	type outcome struct {
		verdict verdict
		err     error
	}
	done := make(chan outcome, 1)
	go func() {
		v, err := guardFn(ctx, req, json.RawMessage(`{"task":"42"}`))
		done <- outcome{verdict: v, err: err}
	}()
	select {
	case <-started:
	case <-time.After(coretest.Scale(5 * time.Second)):
		t.Fatal("the guard replay did not start")
	}
	cancel()
	select {
	case got := <-done:
		if got.err == nil {
			t.Fatal("the cancelled guard run returned no error")
		}
		if got.verdict.refusal != nil || got.verdict.unauthenticated {
			t.Errorf("the cancelled guard run returned verdict %+v, want no decision",
				got.verdict)
		}
	case <-time.After(coretest.Scale(5 * time.Second)):
		t.Fatal("the guard run did not end with its context")
	}
}
