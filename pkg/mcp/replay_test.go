package mcp

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	nethttp "net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/core/coretest"
	speedhttp "github.com/vislake/speed/pkg/http"
	"github.com/vislake/speed/pkg/mcp/manifest"
)

// buildRuntimeTools builds runtime tools through manifest.Build.
func buildRuntimeTools(t *testing.T, specs []core.Resource[speedhttp.Spec],
	opts manifest.Options,
) []*tool {
	t.Helper()
	servers, err := manifest.Build(specs, opts)
	if err != nil {
		t.Fatalf("building the manifest: %v", err)
	}
	var tools []*tool
	for _, s := range servers {
		for _, built := range s.Tools {
			tools = append(tools, runtimeTool(built))
		}
	}
	return tools
}

func runtimeToolNamed(t *testing.T, tools []*tool, name string) *tool {
	t.Helper()
	for _, built := range tools {
		if built.def.Name == name {
			return built
		}
	}
	t.Fatalf("no runtime tool %q", name)
	return nil
}

// fixtureTool builds one tool out of the shared fragment fixture.
func fixtureTool(t *testing.T, operationID string) *tool {
	t.Helper()
	spec := tasksSpec(t, "api", speedhttp.ScopeTenants)
	tools := buildRuntimeTools(t, []core.Resource[speedhttp.Spec]{
		{Module: "test.tasks", Value: spec},
	}, manifest.Options{DeclaredEndpoints: []string{"api"}, Servers: []string{"agent"}})
	for _, built := range tools {
		if built.def.Name == operationID {
			return built
		}
	}
	t.Fatalf("the fixture has no operation %q", operationID)
	return nil
}

func replayFrom(t *testing.T, ctx context.Context) *nethttp.Request {
	t.Helper()
	req := httptest.NewRequest(nethttp.MethodPost, "http://mcp.test/mcp/agent", strings.NewReader("{}"))
	req.RemoteAddr = "192.0.2.7:4321"
	req.Host = "mcp.test"
	return req.WithContext(ctx)
}

func arguments(t *testing.T, value map[string]any) json.RawMessage {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("encoding the arguments: %v", err)
	}
	return encoded
}

// TestArgumentCheckRefusesWhatTheInputSchemaDoesNotAdmit holds the argument
// check cases, each naming the argument at fault.
func TestArgumentCheckRefusesWhatTheInputSchemaDoesNotAdmit(t *testing.T) {
	built := fixtureTool(t, "tasks.get")
	cases := map[string]struct {
		args map[string]any
		arg  string
	}{
		"missing path argument":     {map[string]any{}, "task"},
		"unknown argument":          {map[string]any{"task": "42", "extra": "x"}, "extra"},
		"the caller names a tenant": {map[string]any{"task": "42", "tenant": "acme"}, "tenant"},
		"path argument an object":   {map[string]any{"task": map[string]any{"id": "42"}}, "task"},
		"path argument null":        {map[string]any{"task": nil}, "task"},
		"empty path argument":       {map[string]any{"task": ""}, "task"},
		"dot path argument":         {map[string]any{"task": "."}, "task"},
		"dot dot path argument":     {map[string]any{"task": ".."}, "task"},
		"slash path argument":       {map[string]any{"task": "a/b"}, "task"},
		"body the operation does not take": {map[string]any{
			"task": "42",
			"body": map[string]any{},
		}, "body"},
		"query argument an object": {map[string]any{
			"task":   "42",
			"fields": map[string]any{"a": "b"},
		}, "fields"},
		"query array carrying an object": {map[string]any{
			"task":   "42",
			"fields": []any{map[string]any{"a": "b"}},
		}, "fields"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := built.argumentValues(arguments(t, tc.args))
			if err == nil {
				t.Fatalf("the arguments %v were accepted, want a refusal", tc.args)
			}
			if !strings.Contains(err.Error(), fmt.Sprintf("%q", tc.arg)) {
				t.Errorf("the refusal does not name %q: %v", tc.arg, err)
			}
		})
	}
}

// TestArgumentsAcceptScalarsAndScalarArrays checks the values a call may carry:
// strings, numbers and booleans in the path, and a scalar or a scalar array in a
// query parameter.
func TestArgumentsAcceptScalarsAndScalarArrays(t *testing.T) {
	built := fixtureTool(t, "tasks.get")
	for name, args := range map[string]map[string]any{
		"string and scalar query": {"task": "42", "fields": "id"},
		"number path":             {"task": 42},
		"boolean path":            {"task": true},
		"array query":             {"task": "42", "fields": []any{"id", "title"}},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := built.argumentValues(arguments(t, args)); err != nil {
				t.Errorf("the arguments %v were refused: %v", args, err)
			}
		})
	}
}

// TestReplayRequestCarriesThePathQueryBodyAndHeaders checks the replay's path
// escaping, its query, its body and the header set it keeps and drops.
func TestReplayRequestCarriesThePathQueryBodyAndHeaders(t *testing.T) {
	built := fixtureTool(t, "tasks.patch")
	values := map[string]json.RawMessage{
		"task":   json.RawMessage(`"a b"`),
		"tenant": json.RawMessage(`"acme"`),
		"body":   json.RawMessage(`{"title":"x"}`),
	}
	req := replayFrom(t, context.Background())
	req.TLS = &tls.ConnectionState{}
	for name, value := range map[string]string{
		"Authorization":        "Bearer token",
		"Cookie":               "sid=1",
		"Accept-Language":      "zh-CN",
		"Origin":               "http://example.test",
		"X-Forwarded-For":      "203.0.113.9",
		"Content-Type":         "application/json",
		"Content-Length":       "2",
		"Content-Encoding":     "gzip",
		"Accept":               "application/json, text/event-stream",
		"Accept-Encoding":      "gzip",
		"Last-Event-ID":        "7",
		"Mcp-Session-Id":       "session",
		"Mcp-Protocol-Version": "2025-06-18",
		"Keep-Alive":           "timeout=5",
		"Proxy-Authenticate":   "Basic realm=x",
		"Proxy-Authorization":  "Basic x",
		"TE":                   "trailers",
		"Trailer":              "X-Checksum",
		"Transfer-Encoding":    "chunked",
		"Upgrade":              "h2c",
		"Connection":           "X-Hop",
		"X-Hop":                "drop",
	} {
		req.Header.Set(name, value)
	}

	replay, cancel, err := built.buildReplay(req, values, "acme")
	if err != nil {
		t.Fatalf("building the replay: %v", err)
	}
	defer cancel()

	if want := "/api/v1/tenants/acme/tasks/a b"; replay.URL.Path != want {
		t.Errorf("the replay path is %q, want %q", replay.URL.Path, want)
	}
	if want := "/api/v1/tenants/acme/tasks/a%20b"; replay.URL.EscapedPath() != want {
		t.Errorf("the escaped replay path is %q, want %q", replay.URL.EscapedPath(), want)
	}
	if got := replay.URL.Query()["fields"]; len(got) != 0 {
		t.Errorf("the replay carries the query fields %v", got)
	}
	for name, want := range map[string]string{
		"Authorization":   "Bearer token",
		"Cookie":          "sid=1",
		"Accept-Language": "zh-CN",
		"Origin":          "http://example.test",
		"X-Forwarded-For": "203.0.113.9",
	} {
		if got := replay.Header.Get(name); got != want {
			t.Errorf("the replay header %s is %q, want %q", name, got, want)
		}
	}
	for _, name := range []string{
		"Content-Length", "Content-Encoding",
		"Accept-Encoding", "Last-Event-ID", "Mcp-Session-Id", "Mcp-Protocol-Version",
		"Keep-Alive", "Proxy-Authenticate", "Proxy-Authorization", "TE", "Trailer",
		"Transfer-Encoding", "Upgrade", "Connection", "X-Hop",
	} {
		if got := replay.Header.Values(name); len(got) != 0 {
			t.Errorf("the replay keeps the MCP-message header %s: %v", name, got)
		}
	}
	if got := replay.Header.Get("Accept"); got != "application/json" {
		t.Errorf("Accept is %q, want application/json", got)
	}
	if got := replay.Header.Get("Content-Type"); got != "application/json" {
		t.Errorf("the body's Content-Type is %q, want application/json", got)
	}
	body, err := io.ReadAll(replay.Body)
	if err != nil {
		t.Fatalf("reading the replay body: %v", err)
	}
	if string(body) != `{"title":"x"}` {
		t.Errorf("the replay body is %q", body)
	}
	if replay.Method != nethttp.MethodPatch {
		t.Errorf("the replay method is %s, want PATCH", replay.Method)
	}
	if replay.Host != "mcp.test" {
		t.Errorf("the replay Host is %q, want mcp.test", replay.Host)
	}
	if replay.RemoteAddr != "192.0.2.7:4321" {
		t.Errorf("the replay RemoteAddr is %q", replay.RemoteAddr)
	}
	if replay.TLS != req.TLS {
		t.Error("the replay does not carry the MCP request's TLS state")
	}
	if replay.Proto != req.Proto || replay.ProtoMajor != req.ProtoMajor ||
		replay.ProtoMinor != req.ProtoMinor {
		t.Errorf("the replay protocol is %s, want %s", replay.Proto, req.Proto)
	}
}

// TestReplayPathDecodesTheValueAndEscapesItSegmentWise checks that a non-ASCII
// path value is kept decoded in URL.Path and percent-encoded in its escaped form.
func TestReplayPathDecodesTheValueAndEscapesItSegmentWise(t *testing.T) {
	built := fixtureTool(t, "tasks.get")
	values := map[string]json.RawMessage{"task": json.RawMessage(`"任务"`)}
	replay, cancel, err := built.buildReplay(replayFrom(t, context.Background()), values, "acme")
	if err != nil {
		t.Fatalf("building the replay: %v", err)
	}
	defer cancel()
	if want := "/api/v1/tenants/acme/tasks/任务"; replay.URL.Path != want {
		t.Errorf("the replay path is %q, want %q", replay.URL.Path, want)
	}
	if want := "/api/v1/tenants/acme/tasks/%E4%BB%BB%E5%8A%A1"; replay.URL.EscapedPath() != want {
		t.Errorf("the escaped replay path is %q, want %q", replay.URL.EscapedPath(), want)
	}
}

// TestReplayRefusesAPathValueWithASlash checks that a slash cannot become a
// segment boundary, so the replay is never built.
func TestReplayRefusesAPathValueWithASlash(t *testing.T) {
	built := fixtureTool(t, "tasks.get")
	for _, value := range []string{"a/b", "a b/c", "/"} {
		raw, err := json.Marshal(value)
		if err != nil {
			t.Fatalf("encoding the path value: %v", err)
		}
		_, _, err = built.buildReplay(replayFrom(t, context.Background()),
			map[string]json.RawMessage{"task": raw}, "acme")
		if err == nil || !strings.Contains(err.Error(), `"task"`) {
			t.Errorf("the path value %q returned %v, want a refusal naming task", value, err)
		}
	}
}

// TestAScalarQueryParameterRefusesAnArray checks that only a query parameter the
// input schema declares as an array takes one.
func TestAScalarQueryParameterRefusesAnArray(t *testing.T) {
	built := scalarQueryTool(t)
	_, err := built.argumentValues(arguments(t, map[string]any{
		"task": "42", "probe": []any{"a", "b"},
	}))
	if err == nil || !strings.Contains(err.Error(), `"probe"`) {
		t.Errorf("an array in the scalar query parameter returned %v, want a refusal naming probe",
			err)
	}
	if _, acceptErr := built.argumentValues(arguments(t, map[string]any{
		"task": "42", "probe": "x",
	})); acceptErr != nil {
		t.Errorf("a scalar in the scalar query parameter was refused: %v", acceptErr)
	}
	values := map[string]json.RawMessage{
		"task":  json.RawMessage(`"42"`),
		"probe": json.RawMessage(`["a","b"]`),
	}
	replay, cancel, err := built.buildReplay(replayFrom(t, context.Background()), values, "acme")
	if err != nil {
		t.Fatalf("building the replay: %v", err)
	}
	defer cancel()
	if got := replay.URL.Query()["probe"]; len(got) != 0 {
		t.Errorf("the replay wrote an array into the scalar query parameter: %v", got)
	}
}

// TestAScalarQueryParameterRefusesNull checks that a JSON null in a scalar query argument is
// refused with a message that names the null value.
func TestAScalarQueryParameterRefusesNull(t *testing.T) {
	built := scalarQueryTool(t)
	_, err := built.argumentValues(arguments(t, map[string]any{"task": "42", "probe": nil}))
	if err == nil {
		t.Fatal("a null in the scalar query parameter was accepted")
	}
	if !strings.Contains(err.Error(), `"probe"`) || !strings.Contains(err.Error(), "null") {
		t.Errorf("the null refusal reads %v, want it to name probe and null", err)
	}
}

// scalarQueryTool builds tasks.get with an added scalar query parameter.
func scalarQueryTool(t *testing.T) *tool {
	t.Helper()
	document := tasksDocumentWith(t, func(document map[string]any) {
		operation := fragmentOperationDocument(t, document, tasksPath, "get")
		parameters, _ := operation["parameters"].([]any)
		operation["parameters"] = append(parameters, map[string]any{
			"name": "probe", "in": "query", "schema": map[string]any{"type": "string"},
		})
	})
	spec := speedhttp.Spec{
		Endpoint: "api",
		Prefix:   "api",
		Version:  "v1",
		Scope:    speedhttp.ScopeTenants,
		Document: document,
	}
	tools := buildRuntimeTools(t, []core.Resource[speedhttp.Spec]{
		{Module: "test.tasks", Value: spec},
	}, manifest.Options{DeclaredEndpoints: []string{"api"}, Servers: []string{"agent"}})
	for _, built := range tools {
		if built.def.Name == "tasks.get" {
			return built
		}
	}
	t.Fatal("the mutated fragment has no tasks.get operation")
	return nil
}

// TestAReplayWithANullBodySendsNoBodyAndCarriesJSONContentType checks that a
// call whose body argument is null sends no body bytes while the replay still
// declares the operation's JSON request body.
func TestAReplayWithANullBodySendsNoBodyAndCarriesJSONContentType(t *testing.T) {
	built := fixtureTool(t, "tasks.patch")
	values := map[string]json.RawMessage{
		"task": json.RawMessage(`"42"`),
		"body": json.RawMessage(`null`),
	}
	replay, cancel, err := built.buildReplay(replayFrom(t, context.Background()), values, "acme")
	if err != nil {
		t.Fatalf("building the replay: %v", err)
	}
	defer cancel()
	if replay.Body != nil {
		t.Error("the replay has a body, and the call carried a null")
	}
	if got := replay.Header.Get("Content-Type"); got != "application/json" {
		t.Errorf("the replay's Content-Type is %q, want application/json", got)
	}
}

// TestAReplayWithoutABodyArgumentSendsNoBodyAndCarriesJSONContentType checks
// that a call omitting the body argument sends no body bytes while the replay
// declares the operation's JSON request body.
func TestAReplayWithoutABodyArgumentSendsNoBodyAndCarriesJSONContentType(t *testing.T) {
	built := fixtureTool(t, "tasks.patch")
	values := map[string]json.RawMessage{
		"task": json.RawMessage(`"42"`),
	}
	replay, cancel, err := built.buildReplay(replayFrom(t, context.Background()), values, "acme")
	if err != nil {
		t.Fatalf("building the replay: %v", err)
	}
	defer cancel()
	if replay.Body != nil {
		t.Error("the replay has a body, and the call carried none")
	}
	if got := replay.Header.Get("Content-Type"); got != "application/json" {
		t.Errorf("the replay's Content-Type is %q, want application/json", got)
	}
}

// TestReplayQueryRepeatsAnArrayParameter checks that an array argument writes one
// parameter per element.
func TestReplayQueryRepeatsAnArrayParameter(t *testing.T) {
	built := fixtureTool(t, "tasks.get")
	values := map[string]json.RawMessage{
		"task":   json.RawMessage(`"42"`),
		"fields": json.RawMessage(`["id","title"]`),
	}
	replay, cancel, err := built.buildReplay(replayFrom(t, context.Background()), values, "acme")
	if err != nil {
		t.Fatalf("building the replay: %v", err)
	}
	defer cancel()
	if got := replay.URL.Query()["fields"]; len(got) != 2 || got[0] != "id" || got[1] != "title" {
		t.Errorf("the query carries fields %v, want [id title]", got)
	}
}

// TestABodylessOperationReplayHasNoBodyAndNoContentType checks that an
// operation without a request body sends no body and sets no Content-Type,
// even when the incoming MCP request carried a Content-Type.
func TestABodylessOperationReplayHasNoBodyAndNoContentType(t *testing.T) {
	built := fixtureTool(t, "tasks.get")
	values := map[string]json.RawMessage{"task": json.RawMessage(`"42"`)}
	req := replayFrom(t, context.Background())
	req.Header.Set("Content-Type", "application/json")
	replay, cancel, err := built.buildReplay(req, values, "acme")
	if err != nil {
		t.Fatalf("building the replay: %v", err)
	}
	defer cancel()
	if replay.Body != nil {
		t.Error("the replay has a body, and the call carried none")
	}
	if got := replay.Header.Get("Content-Type"); got != "" {
		t.Errorf("the replay names the Content-Type %q, and it carries no body", got)
	}
}

// TestAPathScalarIsWrittenAsItsJSONLiteral checks that a number or boolean path
// argument fills the path with its JSON literal text.
func TestAPathScalarIsWrittenAsItsJSONLiteral(t *testing.T) {
	built := fixtureTool(t, "tasks.get")
	for _, c := range []struct{ value, want string }{
		{`42`, "/api/v1/tenants/acme/tasks/42"},
		{`true`, "/api/v1/tenants/acme/tasks/true"},
	} {
		values := map[string]json.RawMessage{"task": json.RawMessage(c.value)}
		replay, cancel, err := built.buildReplay(replayFrom(t, context.Background()), values, "acme")
		if err != nil {
			t.Fatalf("building the replay for %s: %v", c.value, err)
		}
		if got := replay.URL.Path; got != c.want {
			t.Errorf("the replay path for %s is %q, want %q", c.value, got, c.want)
		}
		cancel()
	}
}

// TestReplayContextFollowsTheMCPRequest checks that the replay's context keeps the
// MCP request's deadline and cancellation and exposes none of its values.
func TestReplayContextFollowsTheMCPRequest(t *testing.T) {
	built := fixtureTool(t, "tasks.get")
	deadline := time.Now().Add(time.Minute)
	parent, cancelParent := context.WithDeadline(context.Background(), deadline)
	defer cancelParent()
	parent = context.WithValue(parent, probeKey{}, "secret")

	values := map[string]json.RawMessage{"task": json.RawMessage(`"42"`)}
	replay, cancel, err := built.buildReplay(replayFrom(t, parent), values, "acme")
	if err != nil {
		t.Fatalf("building the replay: %v", err)
	}
	defer cancel()

	got, ok := replay.Context().Deadline()
	if !ok || !got.Equal(deadline) {
		t.Errorf("the replay deadline is %v (present %v), want %v", got, ok, deadline)
	}
	if value := replay.Context().Value(probeKey{}); value != nil {
		t.Errorf("the replay context exposes the MCP request's value %v", value)
	}
	cancelParent()
	select {
	case <-replay.Context().Done():
	case <-time.After(time.Second):
		t.Error("cancelling the MCP request left the replay's context live")
	}
}

type probeKey struct{}

// noDeadlineContext hides the deadline of the context it wraps.
type noDeadlineContext struct{ context.Context }

func (noDeadlineContext) Deadline() (time.Time, bool) { return time.Time{}, false }

// TestReplayContextEndsWithTheParentsError checks that a replay context ends
// with the error and cause of the MCP request that ended it, and exposes none
// of the request's values.
func TestReplayContextEndsWithTheParentsError(t *testing.T) {
	waitDone := func(t *testing.T, ctx context.Context) {
		t.Helper()
		select {
		case <-ctx.Done():
		case <-time.After(coretest.Scale(5 * time.Second)):
			t.Fatal("the replay context did not end")
		}
	}
	t.Run("parent ended with deadline exceeded and no reported deadline", func(t *testing.T) {
		ended, cancelEnded := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
		defer cancelEnded()
		if !errors.Is(ended.Err(), context.DeadlineExceeded) {
			t.Fatalf("the test parent ended with %v, want %v", ended.Err(), context.DeadlineExceeded)
		}
		ctx, release := replayContext(noDeadlineContext{ended})
		defer release()
		waitDone(t, ctx)
		if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
			t.Errorf("the replay context ended with %v, want %v", ctx.Err(), context.DeadlineExceeded)
		}
		if !errors.Is(context.Cause(ctx), context.DeadlineExceeded) {
			t.Errorf("the replay context's cause is %v, want %v", context.Cause(ctx),
				context.DeadlineExceeded)
		}
	})
	t.Run("parent canceled", func(t *testing.T) {
		parent, cancelParent := context.WithCancel(context.Background())
		ctx, release := replayContext(parent)
		defer release()
		cancelParent()
		waitDone(t, ctx)
		if !errors.Is(ctx.Err(), context.Canceled) {
			t.Errorf("the replay context ended with %v, want %v", ctx.Err(), context.Canceled)
		}
		if !errors.Is(context.Cause(ctx), context.Canceled) {
			t.Errorf("the replay context's cause is %v, want %v", context.Cause(ctx),
				context.Canceled)
		}
	})
	t.Run("parent ended with a cause", func(t *testing.T) {
		cause := errors.New("the request ended")
		parent, cancelParent := context.WithCancelCause(context.Background())
		ctx, release := replayContext(parent)
		defer release()
		cancelParent(cause)
		waitDone(t, ctx)
		if !errors.Is(ctx.Err(), context.Canceled) {
			t.Errorf("the replay context ended with %v, want %v", ctx.Err(), context.Canceled)
		}
		if !errors.Is(context.Cause(ctx), cause) {
			t.Errorf("the replay context's cause is %v, want %v", context.Cause(ctx), cause)
		}
	})
	t.Run("parent value is not visible", func(t *testing.T) {
		parent := context.WithValue(context.Background(), probeKey{}, "secret")
		ctx, release := replayContext(parent)
		defer release()
		if got := ctx.Value(probeKey{}); got != nil {
			t.Errorf("the replay context exposes the parent's value %v", got)
		}
	})
}

// goroutineBaseline returns the goroutine count after a collection and a short
// pause, which lets background goroutines settle.
func goroutineBaseline() int {
	runtime.GC()
	time.Sleep(20 * time.Millisecond)
	return runtime.NumGoroutine()
}

// waitForGoroutinesAtMost waits for the goroutine count to fall to limit or
// below.
func waitForGoroutinesAtMost(t *testing.T, limit int) {
	t.Helper()
	deadline := time.Now().Add(coretest.Scale(5 * time.Second))
	for {
		runtime.GC()
		if runtime.NumGoroutine() <= limit {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("goroutines %d after release, want at most %d", runtime.NumGoroutine(), limit)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestReplayContextEndsBeforeReturnWhenItsParentAlreadyEnded checks that a
// replay context built on an ended MCP request is already ended when it is
// returned, with the request's error and cause.
func TestReplayContextEndsBeforeReturnWhenItsParentAlreadyEnded(t *testing.T) {
	cause := errors.New("the request ended")
	cases := []struct {
		name      string
		parent    func(t *testing.T) context.Context
		wantErr   error
		wantCause error
	}{
		{
			name: "parent canceled",
			parent: func(*testing.T) context.Context {
				parent, cancel := context.WithCancel(context.Background())
				cancel()
				return parent
			},
			wantErr:   context.Canceled,
			wantCause: context.Canceled,
		},
		{
			name: "parent ended with a cause",
			parent: func(*testing.T) context.Context {
				parent, cancel := context.WithCancelCause(context.Background())
				cancel(cause)
				return parent
			},
			wantErr:   context.Canceled,
			wantCause: cause,
		},
		{
			name: "parent deadline passed",
			parent: func(t *testing.T) context.Context {
				parent, cancel := context.WithDeadline(context.Background(),
					time.Now().Add(-time.Second))
				t.Cleanup(cancel)
				return parent
			},
			wantErr:   context.DeadlineExceeded,
			wantCause: context.DeadlineExceeded,
		},
		{
			name: "parent deadline passed without a reported deadline",
			parent: func(t *testing.T) context.Context {
				parent, cancel := context.WithDeadline(context.Background(),
					time.Now().Add(-time.Second))
				t.Cleanup(cancel)
				return noDeadlineContext{parent}
			},
			wantErr:   context.DeadlineExceeded,
			wantCause: context.DeadlineExceeded,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			parent := tc.parent(t)
			for i := 0; i < 100; i++ {
				ctx, release := replayContext(parent)
				err, gotCause := ctx.Err(), context.Cause(ctx)
				release()
				if err == nil {
					t.Fatalf("round %d: replayContext returned a live context over an ended parent", i)
				}
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("round %d: replay context ended with %v, want %v", i, err, tc.wantErr)
				}
				if !errors.Is(gotCause, tc.wantCause) {
					t.Fatalf("round %d: replay context cause is %v, want %v", i, gotCause,
						tc.wantCause)
				}
			}
		})
	}
}

// TestReplayContextBuildsChildrenWithoutGoroutines checks that building and
// releasing replay contexts does not add goroutines to follow their parents.
func TestReplayContextBuildsChildrenWithoutGoroutines(t *testing.T) {
	parent, cancelParent := context.WithCancel(context.Background())
	defer cancelParent()
	base := goroutineBaseline()
	const builds = 100
	releases := make([]context.CancelFunc, 0, builds)
	for i := 0; i < builds; i++ {
		_, release := replayContext(parent)
		releases = append(releases, release)
	}
	if got := runtime.NumGoroutine(); got > base+10 {
		t.Errorf("replayContext's %d live contexts added %d goroutines, want none", builds,
			got-base)
	}
	for _, release := range releases {
		release()
	}
	waitForGoroutinesAtMost(t, base+10)
}

// remainderFragment exports one operation whose trailing path parameter carries
// the path-remainder marker, matching a generated fragment.
const remainderFragment = `{
  "openapi": "3.1.0",
  "info": {"title": "files", "version": "1.0.0"},
  "paths": {
    "/files/{target}": {
      "get": {
        "operationId": "files.read",
        "summary": "Read a file",
        "parameters": [
          {"name": "target", "in": "path", "required": true, "schema": {"type": "string"}, "x-speed-path-remainder": true}
        ],
        "responses": {"200": {"description": "The file", "content": {"application/json": {"schema": {"type": "object", "properties": {"target": {"type": "string"}}}}}}},
        "x-speed-mcp": {"servers": ["agent"], "read_only": true, "destructive": false, "idempotent": true}
      }
    }
  }
}`

// remainderTool builds the runtime tool of an operation whose trailing path
// parameter carries the path-remainder marker.
func remainderTool(t *testing.T) *tool {
	t.Helper()
	spec := speedhttp.Spec{
		Endpoint: "api", Prefix: "api", Version: "v1", Scope: speedhttp.ScopeSystem,
		Document: []byte(remainderFragment),
	}
	tools := buildRuntimeTools(t, []core.Resource[speedhttp.Spec]{
		{Module: "test.files", Value: spec},
	}, manifest.Options{DeclaredEndpoints: []string{"api"}, Servers: []string{"agent"}})
	return runtimeToolNamed(t, tools, "files.read")
}

// remainderTenantFragment exports one tenant-addressed operation whose trailing
// path parameter carries the path-remainder marker.
const remainderTenantFragment = `{
  "openapi": "3.1.0",
  "info": {"title": "files", "version": "1.0.0"},
  "paths": {
    "/{tenant}/files/{target}": {
      "get": {
        "operationId": "files.read",
        "summary": "Read a file",
        "parameters": [
          {"name": "tenant", "in": "path", "required": true, "schema": {"type": "string"}},
          {"name": "target", "in": "path", "required": true, "schema": {"type": "string"}, "x-speed-path-remainder": true}
        ],
        "responses": {"200": {"description": "The file", "content": {"application/json": {"schema": {"type": "object", "properties": {"target": {"type": "string"}}}}}}},
        "x-speed-mcp": {"servers": ["agent"], "read_only": true, "destructive": false, "idempotent": true}
      }
    }
  }
}`

// remainderTenantTool builds the runtime tool of a tenant-addressed operation
// whose trailing path parameter carries the path-remainder marker.
func remainderTenantTool(t *testing.T) *tool {
	t.Helper()
	spec := speedhttp.Spec{
		Endpoint: "api", Prefix: "api", Version: "v1", Scope: speedhttp.ScopeTenants,
		Document: []byte(remainderTenantFragment),
	}
	tools := buildRuntimeTools(t, []core.Resource[speedhttp.Spec]{
		{Module: "test.files", Value: spec},
	}, manifest.Options{DeclaredEndpoints: []string{"api"}, Servers: []string{"agent"}})
	return runtimeToolNamed(t, tools, "files.read")
}

// TestATenantNameStillFillsOneSegmentWithATrailingRemainder checks that a
// tenant-addressed tool's resolved tenant name keeps the one-segment rule while
// its marked remainder parameter accepts slashes.
func TestATenantNameStillFillsOneSegmentWithATrailingRemainder(t *testing.T) {
	built := remainderTenantTool(t)
	values := map[string]json.RawMessage{"target": json.RawMessage(`"feature/x"`)}
	replay, cancel, err := built.buildReplay(replayFrom(t, context.Background()), values, "acme")
	if err != nil {
		t.Fatalf("building the replay: %v", err)
	}
	if want := "/api/v1/tenants/acme/files/feature/x"; replay.URL.Path != want {
		t.Errorf("the replay path is %q, want %q", replay.URL.Path, want)
	}
	cancel()
	for _, name := range []string{"", "a/b", ".."} {
		_, _, err := built.buildReplay(replayFrom(t, context.Background()), values, name)
		if err == nil || !strings.Contains(err.Error(), "tenant name") {
			t.Errorf("the tenant name %q returned %v, want a refusal naming the tenant", name, err)
		}
	}
}

// remainderMixedFragment exports one operation with an ordinary path parameter
// before a trailing path parameter that carries the path-remainder marker.
const remainderMixedFragment = `{
  "openapi": "3.1.0",
  "info": {"title": "repos", "version": "1.0.0"},
  "paths": {
    "/repos/{repo}/{target}": {
      "get": {
        "operationId": "repos.read",
        "summary": "Read a repository file",
        "parameters": [
          {"name": "repo", "in": "path", "required": true, "schema": {"type": "string"}},
          {"name": "target", "in": "path", "required": true, "schema": {"type": "string"}, "x-speed-path-remainder": true}
        ],
        "responses": {"200": {"description": "The file", "content": {"application/json": {"schema": {"type": "object", "properties": {"target": {"type": "string"}}}}}}},
        "x-speed-mcp": {"servers": ["agent"], "read_only": true, "destructive": false, "idempotent": true}
      }
    }
  }
}`

// remainderMixedTool builds the runtime tool of an operation with an ordinary
// path parameter and a trailing path parameter carrying the path-remainder
// marker.
func remainderMixedTool(t *testing.T) *tool {
	t.Helper()
	spec := speedhttp.Spec{
		Endpoint: "api",
		Document: []byte(remainderMixedFragment),
	}
	tools := buildRuntimeTools(t, []core.Resource[speedhttp.Spec]{
		{Module: "test.repos", Value: spec},
	}, manifest.Options{DeclaredEndpoints: []string{"api"}, Servers: []string{"agent"}})
	return runtimeToolNamed(t, tools, "repos.read")
}

// TestReplayFillsTheTemplateOnceWithoutSearchingValues checks that a path
// argument value carrying a placeholder is written as data: each placeholder in
// the template is filled once, and the value is never searched for placeholders.
func TestReplayFillsTheTemplateOnceWithoutSearchingValues(t *testing.T) {
	built := remainderMixedTool(t)
	if _, err := built.argumentValues(arguments(t, map[string]any{
		"repo": "{target}", "target": "x/y",
	})); err != nil {
		t.Fatalf("the arguments were refused: %v", err)
	}
	values := map[string]json.RawMessage{
		"repo":   json.RawMessage(`"{target}"`),
		"target": json.RawMessage(`"x/y"`),
	}
	replay, cancel, err := built.buildReplay(replayFrom(t, context.Background()), values, "")
	if err != nil {
		t.Fatalf("building the replay: %v", err)
	}
	defer cancel()
	if want := "/repos/{target}/x/y"; replay.URL.Path != want {
		t.Errorf("the replay path is %q, want %q", replay.URL.Path, want)
	}
	if want := "/repos/%7Btarget%7D/x/y"; replay.URL.RawPath != want {
		t.Errorf("the escaped replay path is %q, want %q", replay.URL.RawPath, want)
	}
}

// TestAMixedToolRefusesASlashInAnOrdinaryPathArgument checks that a tool with
// an ordinary and a remainder path parameter still refuses a slash in the
// ordinary argument in both the argument check and the replay builder.
func TestAMixedToolRefusesASlashInAnOrdinaryPathArgument(t *testing.T) {
	built := remainderMixedTool(t)
	_, argErr := built.argumentValues(arguments(t, map[string]any{"repo": "a/b", "target": "x/y"}))
	if argErr == nil || !strings.Contains(argErr.Error(), `"repo"`) ||
		!strings.Contains(argErr.Error(), "slash") {
		t.Errorf("argumentValues returned %v for repo a/b, want a refusal naming repo with a slash", argErr)
	}
	values := map[string]json.RawMessage{
		"repo":   json.RawMessage(`"a/b"`),
		"target": json.RawMessage(`"x/y"`),
	}
	_, _, replayErr := built.buildReplay(replayFrom(t, context.Background()), values, "")
	if replayErr == nil || !strings.Contains(replayErr.Error(), `"repo"`) ||
		!strings.Contains(replayErr.Error(), "slash") {
		t.Errorf("buildReplay returned %v for repo a/b, want a refusal naming repo with a slash", replayErr)
	}
}

// TestReplayFillsATrailingRemainderSegmentWise checks that the marked trailing
// path parameter accepts a slash-holding value and escapes each segment on its
// own without encoding the separating slashes.
func TestReplayFillsATrailingRemainderSegmentWise(t *testing.T) {
	built := remainderTool(t)
	for _, value := range []string{"feature/x", "v1..v2/.x"} {
		if _, err := built.argumentValues(arguments(t, map[string]any{"target": value})); err != nil {
			t.Fatalf("a valid trailing argument %q was refused: %v", value, err)
		}
	}
	for _, c := range []struct{ value, path, escaped string }{
		{"feature/x", "/api/v1/system/files/feature/x", "/api/v1/system/files/feature/x"},
		{"feature/a b", "/api/v1/system/files/feature/a b", "/api/v1/system/files/feature/a%20b"},
		{"100%/x", "/api/v1/system/files/100%/x", "/api/v1/system/files/100%25/x"},
		{"report.txt", "/api/v1/system/files/report.txt", "/api/v1/system/files/report.txt"},
		{"v1..v2/.x", "/api/v1/system/files/v1..v2/.x", "/api/v1/system/files/v1..v2/.x"},
	} {
		raw, err := json.Marshal(c.value)
		if err != nil {
			t.Fatalf("encoding the path value: %v", err)
		}
		replay, cancel, err := built.buildReplay(replayFrom(t, context.Background()),
			map[string]json.RawMessage{"target": raw}, "")
		if err != nil {
			t.Fatalf("building the replay for %q: %v", c.value, err)
		}
		if replay.URL.Path != c.path {
			t.Errorf("the replay path for %q is %q, want %q", c.value, replay.URL.Path, c.path)
		}
		if replay.URL.RawPath != c.escaped {
			t.Errorf("the escaped replay path for %q is %q, want %q", c.value, replay.URL.RawPath,
				c.escaped)
		}
		if got := replay.URL.EscapedPath(); got != c.escaped {
			t.Errorf("the replay's EscapedPath for %q is %q, want %q", c.value, got, c.escaped)
		}
		cancel()
	}
}

// partialSegmentFragment exports one operation whose path parameter sits inside
// a segment next to a literal suffix, matching a generated fragment.
const partialSegmentFragment = `{
  "openapi": "3.1.0",
  "info": {"title": "files", "version": "1.0.0"},
  "paths": {
    "/files/{target}.json": {
      "get": {
        "operationId": "files.read_json",
        "summary": "Read a JSON file",
        "parameters": [
          {"name": "target", "in": "path", "required": true, "schema": {"type": "string"}}
        ],
        "responses": {"200": {"description": "The file", "content": {"application/json": {"schema": {"type": "object", "properties": {"target": {"type": "string"}}}}}}},
        "x-speed-mcp": {"servers": ["agent"], "read_only": true, "destructive": false, "idempotent": true}
      }
    }
  }
}`

// partialSegmentTool builds the runtime tool of an operation whose path
// parameter sits inside a segment next to a literal suffix.
func partialSegmentTool(t *testing.T) *tool {
	t.Helper()
	spec := speedhttp.Spec{
		Endpoint: "api", Prefix: "api", Version: "v1", Scope: speedhttp.ScopeSystem,
		Document: []byte(partialSegmentFragment),
	}
	tools := buildRuntimeTools(t, []core.Resource[speedhttp.Spec]{
		{Module: "test.files", Value: spec},
	}, manifest.Options{DeclaredEndpoints: []string{"api"}, Servers: []string{"agent"}})
	return runtimeToolNamed(t, tools, "files.read_json")
}

// TestReplayFillsAPlaceholderInsideASegmentOnce checks that a placeholder that
// is part of a template segment is filled from the template, that its value is
// escaped, and that a value carrying a placeholder is not expanded.
func TestReplayFillsAPlaceholderInsideASegmentOnce(t *testing.T) {
	built := partialSegmentTool(t)
	for _, c := range []struct{ value, path, escaped string }{
		{"abc", "/api/v1/system/files/abc.json", "/api/v1/system/files/abc.json"},
		{"a b", "/api/v1/system/files/a b.json", "/api/v1/system/files/a%20b.json"},
		{"{x}", "/api/v1/system/files/{x}.json", "/api/v1/system/files/%7Bx%7D.json"},
		{
			"{target}", "/api/v1/system/files/{target}.json",
			"/api/v1/system/files/%7Btarget%7D.json",
		},
	} {
		t.Run(c.value, func(t *testing.T) {
			if _, err := built.argumentValues(arguments(t, map[string]any{
				"target": c.value,
			})); err != nil {
				t.Fatalf("the path argument %q was refused: %v", c.value, err)
			}
			raw, err := json.Marshal(c.value)
			if err != nil {
				t.Fatalf("encoding the path value: %v", err)
			}
			replay, cancel, err := built.buildReplay(replayFrom(t, context.Background()),
				map[string]json.RawMessage{"target": raw}, "")
			if err != nil {
				t.Fatalf("building the replay for %q: %v", c.value, err)
			}
			defer cancel()
			if replay.URL.Path != c.path {
				t.Errorf("the replay path for %q is %q, want %q", c.value, replay.URL.Path, c.path)
			}
			if replay.URL.RawPath != c.escaped {
				t.Errorf("the escaped replay path for %q is %q, want %q", c.value,
					replay.URL.RawPath, c.escaped)
			}
			if got := replay.URL.EscapedPath(); got != c.escaped {
				t.Errorf("the replay's EscapedPath for %q is %q, want %q", c.value, got,
					c.escaped)
			}
		})
	}
}

// TestARemainderPathArgumentRefusesEmptyAndDirectorySegments checks that the
// marked trailing path parameter is refused before any replay when its value is
// empty or has an empty, "." or ".." segment.
func TestARemainderPathArgumentRefusesEmptyAndDirectorySegments(t *testing.T) {
	built := remainderTool(t)
	for _, value := range []string{"", "a//b", "/a", "a/", "./a", "a/.", "a/..", ".", "..", "a/../b"} {
		t.Run(fmt.Sprintf("%q", value), func(t *testing.T) {
			raw, err := json.Marshal(value)
			if err != nil {
				t.Fatalf("encoding the path value: %v", err)
			}
			_, argErr := built.argumentValues(arguments(t, map[string]any{"target": value}))
			if argErr == nil || !strings.Contains(argErr.Error(), `"target"`) ||
				!strings.Contains(argErr.Error(), "empty segment") {
				t.Errorf("argumentValues on %q returned %v, want a refusal naming target with "+
					"an empty segment or a directory step", value, argErr)
			}
			_, _, replayErr := built.buildReplay(replayFrom(t, context.Background()),
				map[string]json.RawMessage{"target": raw}, "")
			if replayErr == nil || !strings.Contains(replayErr.Error(), `"target"`) ||
				!strings.Contains(replayErr.Error(), "empty segment") {
				t.Errorf("buildReplay on %q returned %v, want a refusal naming target with "+
					"an empty segment or a directory step", value, replayErr)
			}
		})
	}
}
