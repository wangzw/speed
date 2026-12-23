package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	nethttp "net/http"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"

	"github.com/vislake/speed/pkg/authn/authntest"
	"github.com/vislake/speed/pkg/clock"
	"github.com/vislake/speed/pkg/clock/clocktest"
	"github.com/vislake/speed/pkg/core/coretest"
	speedhttp "github.com/vislake/speed/pkg/http"
	"github.com/vislake/speed/pkg/mcp/eventsclient"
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
		{name: "bad request", status: nethttp.StatusBadRequest, code: eventsclient.CodeInvalidParams},
		{name: "unauthorized", status: nethttp.StatusUnauthorized, code: eventsclient.CodeForbidden, unauth: true},
		{name: "forbidden", status: nethttp.StatusForbidden, code: eventsclient.CodeForbidden},
		{name: "not found", status: nethttp.StatusNotFound, code: eventsclient.CodeForbidden},
		{name: "gone", status: nethttp.StatusGone, code: eventsclient.CodeForbidden},
		{name: "unprocessable", status: nethttp.StatusUnprocessableEntity, code: eventsclient.CodeInvalidParams},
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

// TestGuardRecorderCachesOnlyQualifyingProblemAnswers checks that 2xx answers
// and answers outside the refusal statuses keep no body even when they are
// application/problem+json, while a qualifying problem answer is kept.
func TestGuardRecorderCachesOnlyQualifyingProblemAnswers(t *testing.T) {
	body := []byte(`{"type":"urn:test:kept"}`)
	cases := []struct {
		name        string
		status      int
		contentType string
		wantProblem bool
	}{
		{
			name: "ok", status: nethttp.StatusOK,
			contentType: "application/problem+json",
		},
		{
			name: "created", status: nethttp.StatusCreated,
			contentType: "application/problem+json",
		},
		{
			name: "no content", status: nethttp.StatusNoContent,
			contentType: "application/problem+json",
		},
		{
			name: "conflict", status: nethttp.StatusConflict,
			contentType: "application/problem+json",
		},
		{
			name: "too many requests", status: nethttp.StatusTooManyRequests,
			contentType: "application/problem+json",
		},
		{
			name: "service unavailable", status: nethttp.StatusServiceUnavailable,
			contentType: "application/problem+json",
		},
		{
			name: "forbidden", status: nethttp.StatusForbidden,
			contentType: "application/problem+json", wantProblem: true,
		},
		{
			name: "forbidden JSON", status: nethttp.StatusForbidden,
			contentType: "application/json",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			recorder := newGuardRecorder()
			recorder.Header().Set("Content-Type", tc.contentType)
			recorder.WriteHeader(tc.status)
			if _, err := recorder.Write(body); err != nil {
				t.Fatalf("writing the guard body: %v", err)
			}
			if recorder.problem != tc.wantProblem {
				t.Errorf("status %d with Content-Type %q set problem %v, want %v",
					tc.status, tc.contentType, recorder.problem, tc.wantProblem)
			}
			if tc.wantProblem {
				if !bytes.Equal(recorder.body, body) {
					t.Errorf("the recorder kept body %q, want %q", recorder.body, body)
				}
				return
			}
			if len(recorder.body) != 0 || recorder.overflow {
				t.Errorf("the recorder cached body %q with overflow %v, want neither",
					recorder.body, recorder.overflow)
			}
		})
	}
}

// TestGuardRecorderDiscardsTheBodyAfterTheRuling checks that reading the
// problem type leaves no buffered body behind.
func TestGuardRecorderDiscardsTheBodyAfterTheRuling(t *testing.T) {
	recorder := newGuardRecorder()
	recorder.Header().Set("Content-Type", "application/problem+json")
	recorder.WriteHeader(nethttp.StatusForbidden)
	if _, err := recorder.Write([]byte(
		`{"type":"urn:test:ruled","title":"SECRET-TITLE"}`)); err != nil {
		t.Fatalf("writing the guard body: %v", err)
	}
	reason, cause := recorder.problemReason()
	if reason != "urn:test:ruled" || cause != "" {
		t.Fatalf("problemReason returned (%q, %q), want (%q, \"\")",
			reason, cause, "urn:test:ruled")
	}
	if len(recorder.body) != 0 {
		t.Errorf("the recorder kept the body %q after the ruling", recorder.body)
	}
}

// TestGuardRecorderContentTypeAfterWriteHeader checks that the content type
// recorded with the status decides whether the answer is a problem document.
func TestGuardRecorderContentTypeAfterWriteHeader(t *testing.T) {
	recorder := newGuardRecorder()
	recorder.Header().Set("Content-Type", "application/json")
	recorder.WriteHeader(nethttp.StatusForbidden)
	recorder.Header().Set("Content-Type", "application/problem+json")
	if _, err := recorder.Write([]byte(`{"type":"urn:test:late"}`)); err != nil {
		t.Fatalf("writing the guard body: %v", err)
	}
	if recorder.problem {
		t.Error("a Content-Type changed after WriteHeader made the answer a problem document")
	}
	reason, cause := recorder.problemReason()
	if reason != "" || cause != "" {
		t.Errorf("problemReason returned (%q, %q), want empty", reason, cause)
	}
	if len(recorder.body) != 0 {
		t.Errorf("the recorder cached body %q for a non-problem answer", recorder.body)
	}
}

// TestGuardContentTypeChangedAfterWriteHeaderGivesNoReason checks through the
// guard that a Content-Type changed after WriteHeader gives no end reason.
func TestGuardContentTypeChangedAfterWriteHeaderGivesNoReason(t *testing.T) {
	guard := fixtureTool(t, "tasks.get")
	dispatcher := dispatchFunc(func(_ context.Context, _ string,
		w nethttp.ResponseWriter, _ *nethttp.Request,
	) error {
		w.WriteHeader(nethttp.StatusForbidden)
		w.Header().Set("Content-Type", "application/problem+json")
		_, err := w.Write([]byte(`{"type":"urn:test:late"}`))
		return err
	})
	ruling, err := guard.makeGuard(guardTestEventName, dispatcher, &stubAddresser{addressable: true},
		stubNames{name: "acme"})(context.Background(),
		guardAuthedRequest(t, context.Background()), json.RawMessage(`{"task":"42"}`))
	if err != nil {
		t.Fatalf("the guard run returned %v", err)
	}
	if ruling.refusal == nil || ruling.refusal.Code != eventsclient.CodeForbidden {
		t.Fatalf("the verdict is %+v, want the Forbidden refusal", ruling)
	}
	if ruling.reason != "" || ruling.reasonCause != "" {
		t.Errorf("the ruling carries reason (%q, %q), want none",
			ruling.reason, ruling.reasonCause)
	}
}

// TestGuardRecorderCountsBodyBytesAcrossWrites checks that the 64 KiB limit
// counts the bytes of every Write together, not one Write at a time.
func TestGuardRecorderCountsBodyBytesAcrossWrites(t *testing.T) {
	const prefix = `{"type":"urn:test:chunked","pad":"`
	const suffix = `"}`
	const limit = 64 << 10
	writeChunks := func(t *testing.T, recorder *guardRecorder, body []byte) {
		t.Helper()
		const chunk = 16 << 10
		for start := 0; start < len(body); start += chunk {
			end := min(start+chunk, len(body))
			if _, err := recorder.Write(body[start:end]); err != nil {
				t.Fatalf("writing chunk at %d: %v", start, err)
			}
		}
	}
	t.Run("past the limit", func(t *testing.T) {
		body := []byte(prefix + strings.Repeat("x", limit+1-len(prefix)-len(suffix)) + suffix)
		recorder := newGuardRecorder()
		recorder.Header().Set("Content-Type", "application/problem+json")
		recorder.WriteHeader(nethttp.StatusForbidden)
		writeChunks(t, recorder, body)
		if !recorder.overflow {
			t.Error("a body past the limit written in chunks did not overflow")
		}
		if len(recorder.body) != 0 {
			t.Errorf("the recorder kept %d bytes after overflow, want none", len(recorder.body))
		}
		reason, cause := recorder.problemReason()
		if reason != "" || cause != "unreadable" {
			t.Errorf("problemReason returned (%q, %q), want (\"\", \"unreadable\")",
				reason, cause)
		}
	})
	t.Run("at the limit", func(t *testing.T) {
		body := []byte(prefix + strings.Repeat("y", limit-len(prefix)-len(suffix)) + suffix)
		if len(body) != limit {
			t.Fatalf("the body is %d bytes, want %d", len(body), limit)
		}
		recorder := newGuardRecorder()
		recorder.Header().Set("Content-Type", "application/problem+json")
		recorder.WriteHeader(nethttp.StatusForbidden)
		writeChunks(t, recorder, body)
		if recorder.overflow {
			t.Error("a body of exactly the limit written in chunks overflowed")
		}
		reason, cause := recorder.problemReason()
		if reason != "urn:test:chunked" || cause != "" {
			t.Errorf("problemReason returned (%q, %q), want (%q, \"\")",
				reason, cause, "urn:test:chunked")
		}
	})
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
		if ruling.refusal == nil || ruling.refusal.Code != eventsclient.CodeForbidden {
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
			if ruling.refusal == nil || ruling.refusal.Code != eventsclient.CodeInvalidParams {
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
		if ruling.refusal == nil || ruling.refusal.Code != eventsclient.CodeForbidden ||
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
		if ruling.refusal == nil || ruling.refusal.Code != eventsclient.CodeForbidden ||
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
		if ruling.refusal == nil || ruling.refusal.Code != eventsclient.CodeForbidden ||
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
		if ruling.refusal == nil || ruling.refusal.Code != eventsclient.CodeForbidden ||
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
		if ruling.refusal == nil || ruling.refusal.Code != eventsclient.CodeForbidden ||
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
		if ruling.refusal == nil || ruling.refusal.Code != eventsclient.CodeForbidden ||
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

// guardAnswering returns a guard function whose replay answers with status,
// contentType and body.
func guardAnswering(t *testing.T, status int, contentType, body string,
) func(context.Context, *nethttp.Request, json.RawMessage) (verdict, error) {
	t.Helper()
	guard := fixtureTool(t, "tasks.get")
	dispatcher := dispatchFunc(func(_ context.Context, _ string,
		w nethttp.ResponseWriter, _ *nethttp.Request,
	) error {
		if contentType != "" {
			w.Header().Set("Content-Type", contentType)
		}
		w.WriteHeader(status)
		if body != "" {
			_, err := w.Write([]byte(body))
			return err
		}
		return nil
	})
	return guard.makeGuard(guardTestEventName, dispatcher, &stubAddresser{addressable: true},
		stubNames{name: "acme"})
}

// subscriptionGuardAdapting hands the subscription's context to guardFn as a
// request carrying the test's bound tenant.
func subscriptionGuardAdapting(t *testing.T,
	guardFn func(context.Context, *nethttp.Request, json.RawMessage) (verdict, error),
	arguments json.RawMessage,
) func(context.Context) (verdict, error) {
	return func(ctx context.Context) (verdict, error) {
		return guardFn(ctx, guardAuthedRequest(t, ctx), arguments)
	}
}

func errorReasonData(t *testing.T, err *jsonrpc.Error) (map[string]any, bool) {
	t.Helper()
	if len(err.Data) == 0 {
		return nil, false
	}
	var data map[string]any
	if decodeErr := json.Unmarshal(err.Data, &data); decodeErr != nil {
		t.Fatalf("the error data is not a JSON object: %v: %s", decodeErr, err.Data)
	}
	return data, true
}

func assertNoReasonData(t *testing.T, err *jsonrpc.Error) {
	t.Helper()
	if len(err.Data) != 0 {
		t.Errorf("the error carries data %s, want none", err.Data)
	}
	encoded, marshalErr := json.Marshal(err)
	if marshalErr != nil {
		t.Fatalf("encoding the error: %v", marshalErr)
	}
	if strings.Contains(string(encoded), `"data"`) {
		t.Errorf("the encoded error carries a data member: %s", encoded)
	}
}

func requireEndReasonWarning(t *testing.T, logs *bytes.Buffer, from, cause string) {
	t.Helper()
	if got := countSubscriptionLogs(t, logs, "mcp: an end reason was left out", "WARN"); got != 1 {
		t.Fatalf("the end reason warning was logged %d times, want 1; logs:\n%s", got, logs.String())
	}
	warn := findSubscriptionLog(t, logs, "mcp: an end reason was left out", "WARN")
	if got, _ := warn["from"].(string); got != from {
		t.Errorf("the end reason warning names from %v, want %q", warn["from"], from)
	}
	if got, _ := warn["cause"].(string); got != cause {
		t.Errorf("the end reason warning names cause %v, want %q", warn["cause"], cause)
	}
}

// TestGuardProblemTypeIsTheOpeningRefusalReason checks that every status the
// guard answer table refuses carries the problem document's type as
// data.reason, and that nothing else of the document reaches the client or the
// log.
func TestGuardProblemTypeIsTheOpeningRefusalReason(t *testing.T) {
	cases := []struct {
		name        string
		status      int
		contentType string
		code        int64
	}{
		{
			name: "bad request", status: nethttp.StatusBadRequest,
			contentType: "application/problem+json", code: eventsclient.CodeInvalidParams,
		},
		{
			name: "unauthorized", status: nethttp.StatusUnauthorized,
			contentType: "application/problem+json", code: eventsclient.CodeForbidden,
		},
		{
			name: "forbidden", status: nethttp.StatusForbidden,
			contentType: "application/problem+json", code: eventsclient.CodeForbidden,
		},
		{
			name: "not found", status: nethttp.StatusNotFound,
			contentType: "application/problem+json", code: eventsclient.CodeForbidden,
		},
		{
			name: "gone", status: nethttp.StatusGone,
			contentType: "application/problem+json", code: eventsclient.CodeForbidden,
		},
		{
			name: "unprocessable entity", status: nethttp.StatusUnprocessableEntity,
			contentType: "application/problem+json", code: eventsclient.CodeInvalidParams,
		},
		{
			name: "media type with parameters and mixed case", status: nethttp.StatusForbidden,
			contentType: "Application/Problem+JSON; charset=utf-8", code: eventsclient.CodeForbidden,
		},
	}
	const (
		problemType  = "urn:test:problem-type"
		secretTitle  = "SECRET-TITLE"
		secretDetail = "SECRET-DETAIL"
		secretExtra  = "SECRET-EXTRA"
	)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body := fmt.Sprintf(`{"type":%q,"title":%q,"status":%d,"detail":%q,"extra":%q}`,
				problemType, secretTitle, tc.status, secretDetail, secretExtra)
			guardFn := guardAnswering(t, tc.status, tc.contentType, body)
			_, _, sub, logs := newSubscriptionFixture(t, nil, subscriptionRequest(t, nil))
			sub.guard = subscriptionGuardAdapting(t, guardFn, json.RawMessage(`{"task":"42"}`))
			result := waitSubscription(t, startSubscriptionRun(sub, context.Background()))
			if result.refused == nil {
				t.Fatal("the opening returned no refusal")
			}
			if result.refused.Code != tc.code {
				t.Errorf("the refusal code is %d, want %d", result.refused.Code, tc.code)
			}
			data, ok := errorReasonData(t, result.refused)
			if !ok {
				t.Fatalf("the refusal carries no data: %+v", result.refused)
			}
			if got, _ := data["reason"].(string); got != problemType {
				t.Errorf("the refusal data.reason is %q, want %q", got, problemType)
			}
			if len(data) != 1 {
				t.Errorf("the refusal data is %v, want only reason", data)
			}
			if got := countSubscriptionLogs(t, logs, "mcp: an end reason was left out", "WARN"); got != 0 {
				t.Errorf("the refusal logged %d end reason warnings, want none:\n%s", got, logs.String())
			}
			for _, secret := range []string{secretTitle, secretDetail, secretExtra} {
				if strings.Contains(string(result.refused.Data), secret) ||
					strings.Contains(result.refused.Message, secret) ||
					strings.Contains(logs.String(), secret) {
					t.Errorf("the refusal or its log carries %q", secret)
				}
			}
		})
	}
}

// TestGuardProblemTypeIsTheTerminationReason checks that a guard answer that
// ends an open subscription carries its problem type as data.reason, for both
// -32024 and -32602.
func TestGuardProblemTypeIsTheTerminationReason(t *testing.T) {
	cases := []struct {
		name   string
		status int
		code   int64
	}{
		{name: "bad request", status: nethttp.StatusBadRequest, code: eventsclient.CodeInvalidParams},
		{name: "forbidden", status: nethttp.StatusForbidden, code: eventsclient.CodeForbidden},
		{name: "not found", status: nethttp.StatusNotFound, code: eventsclient.CodeForbidden},
		{name: "gone", status: nethttp.StatusGone, code: eventsclient.CodeForbidden},
		{
			name: "unprocessable entity", status: nethttp.StatusUnprocessableEntity,
			code: eventsclient.CodeInvalidParams,
		},
	}
	const problemType = "urn:test:terminated"
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				const guardEvery = 10 * time.Second
				req := subscriptionRequest(t, nil)
				req.heartbeat = time.Hour
				_, rec, sub, logs := newSubscriptionFixture(t, nil, req)
				sub.guardEvery = guardEvery
				guard := fixtureTool(t, "tasks.get")
				calls := 0
				dispatcher := dispatchFunc(func(_ context.Context, _ string,
					w nethttp.ResponseWriter, _ *nethttp.Request,
				) error {
					calls++
					if calls == 1 {
						w.WriteHeader(nethttp.StatusOK)
						return nil
					}
					w.Header().Set("Content-Type", "application/problem+json")
					w.WriteHeader(tc.status)
					body := fmt.Sprintf(
						`{"type":%q,"title":"SECRET-TITLE","detail":"SECRET-DETAIL"}`,
						problemType)
					_, err := w.Write([]byte(body))
					return err
				})
				guardFn := guard.makeGuard(guardTestEventName, dispatcher,
					&stubAddresser{addressable: true}, stubNames{name: "acme"})
				sub.guard = subscriptionGuardAdapting(t, guardFn, json.RawMessage(`{"task":"42"}`))
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				outcome := startSubscriptionRun(sub, ctx)
				synctest.Wait()
				time.Sleep(guardEvery + time.Second)
				synctest.Wait()
				result := waitSubscription(t, outcome)
				if result.refused != nil || result.cause != nil {
					t.Fatalf("run returned (%v, %v)", result.refused, result.cause)
				}
				frames := requireFrames(t, rec, "active", "terminated", "end")
				terminated := frames[1].reason
				if terminated == nil {
					t.Fatal("the terminated notification carries no error")
				}
				if terminated.Code != tc.code {
					t.Errorf("the terminated code is %d, want %d", terminated.Code, tc.code)
				}
				data, ok := errorReasonData(t, terminated)
				if !ok {
					t.Fatalf("the terminated error carries no data: %+v", terminated)
				}
				if got, _ := data["reason"].(string); got != problemType {
					t.Errorf("the terminated data.reason is %q, want %q", got, problemType)
				}
				if len(data) != 1 {
					t.Errorf("the terminated data is %v, want only reason", data)
				}
				if got := countSubscriptionLogs(t, logs, "mcp: an end reason was left out", "WARN"); got != 0 {
					t.Errorf("the termination logged %d end reason warnings, want none:\n%s",
						got, logs.String())
				}
				if strings.Contains(logs.String(), "SECRET-TITLE") ||
					strings.Contains(logs.String(), "SECRET-DETAIL") {
					t.Errorf("the logs carry the problem document:\n%s", logs.String())
				}
				ended := findSubscriptionLog(t, logs, "mcp: an event subscription has ended", "INFO")
				wantEnd := "access_lost"
				if tc.code == eventsclient.CodeInvalidParams {
					wantEnd = "invalid_arguments"
				}
				if ended["reason"] != wantEnd {
					t.Errorf("the ended reason is %v, want %s", ended["reason"], wantEnd)
				}
			})
		})
	}
}

// TestGuardProblemDocumentUsabilityBoundary checks which problem documents
// give a reason, that unusable ones are left out with one Warn and the
// matching cause, and that the value never reaches the log.
func TestGuardProblemDocumentUsabilityBoundary(t *testing.T) {
	const prefix = `{"type":"`
	const suffix = `"}`
	overLimit := prefix + strings.Repeat("a", (64<<10)+1-len(prefix)-len(suffix)) + suffix
	const atLimitPrefix = `{"type":"urn:test:limit","pad":"`
	atLimit := atLimitPrefix +
		strings.Repeat("e", (64<<10)-len(atLimitPrefix)-len(suffix)) + suffix
	long257 := "urn:" + strings.Repeat("b", 253)
	long300 := "urn:" + strings.Repeat("c", 296)
	allowed256 := "urn:" + strings.Repeat("d", 252)
	controlType := "urn:test:" + string(rune(0x85))
	statuses := []struct {
		name   string
		status int
		code   int64
	}{
		{name: "bad request", status: nethttp.StatusBadRequest, code: eventsclient.CodeInvalidParams},
		{name: "unauthorized", status: nethttp.StatusUnauthorized, code: eventsclient.CodeForbidden},
		{name: "forbidden", status: nethttp.StatusForbidden, code: eventsclient.CodeForbidden},
		{name: "not found", status: nethttp.StatusNotFound, code: eventsclient.CodeForbidden},
		{name: "gone", status: nethttp.StatusGone, code: eventsclient.CodeForbidden},
		{
			name: "unprocessable entity", status: nethttp.StatusUnprocessableEntity,
			code: eventsclient.CodeInvalidParams,
		},
	}
	cases := []struct {
		name        string
		contentType string
		body        string
		wantReason  string
		wantCause   string
	}{
		{
			name: "application json", contentType: "application/json",
			body: `{"type":"urn:test:json"}`,
		},
		{
			name: "no content type", body: `{"type":"urn:test:none"}`,
		},
		{
			name: "problem without a type", contentType: "application/problem+json",
			body: `{"title":"SECRET-TITLE"}`,
		},
		{
			name: "problem with about blank", contentType: "application/problem+json",
			body: `{"type":"about:blank"}`,
		},
		{
			name: "problem with an empty type", contentType: "application/problem+json",
			body: `{"type":""}`,
		},
		{
			name: "problem past 64 KiB", contentType: "application/problem+json",
			body: overLimit, wantCause: "unreadable",
		},
		{
			name: "problem of exactly 64 KiB", contentType: "application/problem+json",
			body: atLimit, wantReason: "urn:test:limit",
		},
		{
			name: "problem that is an array", contentType: "application/problem+json",
			body: `[]`, wantCause: "unreadable",
		},
		{
			name: "problem whose type is a number", contentType: "application/problem+json",
			body: `{"type":123}`, wantCause: "unreadable",
		},
		{
			name: "problem whose type is null", contentType: "application/problem+json",
			body: `{"type":null}`, wantCause: "unreadable",
		},
		{
			name: "problem that is not JSON", contentType: "application/problem+json",
			body: `{"type":`, wantCause: "unreadable",
		},
		{
			name: "problem with invalid UTF-8 in its type", contentType: "application/problem+json",
			body: "{\"type\":\"urn:test:\xff\"}", wantCause: "unreadable",
		},
		{
			name:        "problem with invalid UTF-8 beside a valid type",
			contentType: "application/problem+json",
			body:        "{\"type\":\"urn:test:SECRET-UTF8-BESIDE\",\"title\":\"\xff\"}",
			wantCause:   "unreadable",
		},
		{
			name: "reason of 257 bytes", contentType: "application/problem+json",
			body: fmt.Sprintf(`{"type":%q}`, long257), wantCause: "too_long",
		},
		{
			name: "reason of 300 bytes", contentType: "application/problem+json",
			body: fmt.Sprintf(`{"type":%q}`, long300), wantCause: "too_long",
		},
		{
			name: "reason with a control character", contentType: "application/problem+json",
			body: fmt.Sprintf(`{"type":%q}`, controlType), wantCause: "control_character",
		},
		{
			name: "reason of 256 bytes", contentType: "application/problem+json",
			body: fmt.Sprintf(`{"type":%q}`, allowed256), wantReason: allowed256,
		},
	}
	for _, tc := range cases {
		for _, st := range statuses {
			t.Run(tc.name+"/"+st.name, func(t *testing.T) {
				guardFn := guardAnswering(t, st.status, tc.contentType, tc.body)
				_, _, sub, logs := newSubscriptionFixture(t, nil, subscriptionRequest(t, nil))
				sub.guard = subscriptionGuardAdapting(t, guardFn, json.RawMessage(`{"task":"42"}`))
				result := waitSubscription(t, startSubscriptionRun(sub, context.Background()))
				if result.refused == nil {
					t.Fatal("the opening returned no refusal")
				}
				if result.refused.Code != st.code {
					t.Errorf("the refusal code is %d, want %d", result.refused.Code, st.code)
				}
				if tc.wantReason == "" {
					assertNoReasonData(t, result.refused)
				} else {
					data, ok := errorReasonData(t, result.refused)
					if !ok {
						t.Fatalf("the refusal carries no data: %+v", result.refused)
					}
					if got, _ := data["reason"].(string); got != tc.wantReason {
						t.Errorf("the refusal data.reason is %q, want %q", got, tc.wantReason)
					}
					if len(data) != 1 {
						t.Errorf("the refusal data is %v, want only reason", data)
					}
				}
				if tc.wantCause == "" {
					if got := countSubscriptionLogs(t, logs, "mcp: an end reason was left out",
						"WARN"); got != 0 {
						t.Errorf("the refusal logged %d end reason warnings, want none:\n%s",
							got, logs.String())
					}
				} else {
					requireEndReasonWarning(t, logs, "guard", tc.wantCause)
				}
				for value, name := range map[string]string{
					long257: "the 257-byte value", long300: "the 300-byte value",
					allowed256: "the 256-byte value", controlType: "the control-character value",
					"urn:test:SECRET-UTF8-BESIDE": "the type beside invalid UTF-8",
				} {
					if strings.Contains(logs.String(), value) {
						t.Errorf("the log carries %s", name)
					}
				}
				if strings.Contains(logs.String(), "SECRET-TITLE") {
					t.Error("the log carries the problem document's title")
				}
			})
		}
	}
}

// TestGuardAnswersThatDecideNothingSendNoReason checks that a successful
// answer and a status outside the answer table neither refuse nor read the
// problem document.
func TestGuardAnswersThatDecideNothingSendNoReason(t *testing.T) {
	const sentinel = "SECRET-PROBLEM-BODY"
	cases := []struct {
		name      string
		status    int
		wantError bool
	}{
		{name: "ok", status: nethttp.StatusOK},
		{name: "conflict", status: nethttp.StatusConflict, wantError: true},
		{name: "too many requests", status: nethttp.StatusTooManyRequests, wantError: true},
		{name: "service unavailable", status: nethttp.StatusServiceUnavailable, wantError: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body := fmt.Sprintf(`{"type":"urn:test:%s"}`, sentinel)
			guard := fixtureTool(t, "tasks.get")
			dispatcher := dispatchFunc(func(_ context.Context, _ string,
				w nethttp.ResponseWriter, _ *nethttp.Request,
			) error {
				w.Header().Set("Content-Type", "application/problem+json")
				w.WriteHeader(tc.status)
				_, err := w.Write([]byte(body))
				return err
			})
			ruling, err := guard.makeGuard(guardTestEventName, dispatcher,
				&stubAddresser{addressable: true}, stubNames{name: "acme"})(context.Background(),
				guardAuthedRequest(t, context.Background()), json.RawMessage(`{"task":"42"}`))
			if tc.wantError {
				if err == nil {
					t.Fatalf("status %d returned no error", tc.status)
				}
				if ruling.refusal != nil {
					t.Errorf("status %d returned refusal %+v, want none", tc.status, ruling.refusal)
				}
				if strings.Contains(err.Error(), sentinel) {
					t.Errorf("the error carries the problem body: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("status %d returned %v", tc.status, err)
			}
			if ruling.refusal != nil {
				t.Fatalf("status %d returned refusal %+v, want none", tc.status, ruling.refusal)
			}
		})
	}
}

// TestGuardRefusalsWithoutAReplayCarryNoReason checks that a refusal made
// before the guard returns an answer carries no data and logs no end reason
// warning.
func TestGuardRefusalsWithoutAReplayCarryNoReason(t *testing.T) {
	cases := []struct {
		name      string
		authed    bool
		arguments json.RawMessage
		wantCode  int64
	}{
		{
			name: "no bound tenant", authed: false,
			arguments: json.RawMessage(`{"task":"42"}`), wantCode: eventsclient.CodeForbidden,
		},
		{
			name: "arguments are not a JSON object", authed: true,
			arguments: json.RawMessage(`[]`), wantCode: eventsclient.CodeInvalidParams,
		},
		{
			name: "arguments miss the required path value", authed: true,
			arguments: json.RawMessage(`{}`), wantCode: eventsclient.CodeInvalidParams,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dispatched := 0
			guard := fixtureTool(t, "tasks.get")
			dispatcher := dispatchFunc(func(_ context.Context, _ string,
				w nethttp.ResponseWriter, _ *nethttp.Request,
			) error {
				dispatched++
				w.WriteHeader(nethttp.StatusForbidden)
				return nil
			})
			guardFn := guard.makeGuard(guardTestEventName, dispatcher,
				&stubAddresser{addressable: true}, stubNames{name: "acme"})
			_, _, sub, logs := newSubscriptionFixture(t, nil, subscriptionRequest(t, nil))
			sub.guard = func(ctx context.Context) (verdict, error) {
				var req *nethttp.Request
				if tc.authed {
					req = guardAuthedRequest(t, ctx)
				} else {
					req = replayFrom(t, ctx)
				}
				return guardFn(ctx, req, tc.arguments)
			}
			result := waitSubscription(t, startSubscriptionRun(sub, context.Background()))
			if result.refused == nil || result.refused.Code != tc.wantCode {
				t.Fatalf("the refusal is %+v, want code %d", result.refused, tc.wantCode)
			}
			assertNoReasonData(t, result.refused)
			if got := countSubscriptionLogs(t, logs, "mcp: an end reason was left out", "WARN"); got != 0 {
				t.Errorf("the refusal logged %d end reason warnings, want none:\n%s",
					got, logs.String())
			}
			if dispatched != 0 {
				t.Errorf("the guard dispatched %d times, want no replay", dispatched)
			}
		})
	}
}

// TestGuardUnauthorizedDuringSubscriptionDropsTheReason checks that a 401
// problem document on a later guard run ends the stream with the final result
// alone, sends no data and logs no end reason warning.
func TestGuardUnauthorizedDuringSubscriptionDropsTheReason(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const guardEvery = 10 * time.Second
		req := subscriptionRequest(t, nil)
		req.heartbeat = time.Hour
		_, rec, sub, logs := newSubscriptionFixture(t, nil, req)
		sub.guardEvery = guardEvery
		guard := fixtureTool(t, "tasks.get")
		calls := 0
		dispatcher := dispatchFunc(func(_ context.Context, _ string,
			w nethttp.ResponseWriter, _ *nethttp.Request,
		) error {
			calls++
			if calls == 1 {
				w.WriteHeader(nethttp.StatusOK)
				return nil
			}
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(nethttp.StatusUnauthorized)
			_, err := w.Write([]byte(`{"type":"urn:test:expired"}`))
			return err
		})
		guardFn := guard.makeGuard(guardTestEventName, dispatcher,
			&stubAddresser{addressable: true}, stubNames{name: "acme"})
		sub.guard = subscriptionGuardAdapting(t, guardFn, json.RawMessage(`{"task":"42"}`))
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		outcome := startSubscriptionRun(sub, ctx)
		synctest.Wait()
		time.Sleep(guardEvery + time.Second)
		synctest.Wait()
		result := waitSubscription(t, outcome)
		if result.refused != nil || result.cause != nil {
			t.Fatalf("run returned (%v, %v)", result.refused, result.cause)
		}
		requireFrames(t, rec, "active", "end")
		if got := countSubscriptionLogs(t, logs, "mcp: an end reason was left out", "WARN"); got != 0 {
			t.Errorf("the 401 logged %d end reason warnings, want none:\n%s", got, logs.String())
		}
		if strings.Contains(logs.String(), "urn:test:expired") {
			t.Error("the log carries the problem type")
		}
		ended := findSubscriptionLog(t, logs, "mcp: an event subscription has ended", "INFO")
		if ended["reason"] != "unauthenticated" {
			t.Errorf("the ended reason is %v, want unauthenticated", ended["reason"])
		}
	})
}

// TestRecheckRefusalCarriesTheProblemType checks that a refusal from a recheck
// run ends the subscription with the problem document's type as data.reason.
func TestRecheckRefusalCarriesTheProblemType(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		req := subscriptionRequest(t, nil)
		req.heartbeat = time.Hour
		fake, rec, sub, logs := newSubscriptionFixture(t, nil, req)
		stream := newRecheckStream(fake, make(chan struct{}))
		attachRecheckStream(fake, stream)
		sub.guardEvery = time.Hour
		guard := fixtureTool(t, "tasks.get")
		calls := 0
		dispatcher := dispatchFunc(func(_ context.Context, _ string,
			w nethttp.ResponseWriter, _ *nethttp.Request,
		) error {
			calls++
			if calls == 1 {
				w.WriteHeader(nethttp.StatusOK)
				return nil
			}
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(nethttp.StatusForbidden)
			_, err := w.Write([]byte(`{"type":"urn:test:revoked-recheck"}`))
			return err
		})
		guardFn := guard.makeGuard(guardTestEventName, dispatcher,
			&stubAddresser{addressable: true}, stubNames{name: "acme"})
		sub.guard = subscriptionGuardAdapting(t, guardFn, json.RawMessage(`{"task":"42"}`))
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		outcome := startSubscriptionRun(sub, ctx)
		synctest.Wait()
		if got := stream.recheckCount(); got != 1 {
			t.Fatalf("Recheck was called %d times, want 1", got)
		}
		close(stream.channel(0))
		result := waitRecheckOutcome(t, outcome,
			"the subscription to end after the recheck refusal")
		if result.refused != nil || result.cause != nil {
			t.Fatalf("run returned (%v, %v)", result.refused, result.cause)
		}
		frames := requireFrames(t, rec, "active", "terminated", "end")
		terminated := frames[1].reason
		if terminated == nil || terminated.Code != eventsclient.CodeForbidden {
			t.Fatalf("the terminated error is %+v, want code %d", terminated, eventsclient.CodeForbidden)
		}
		data, ok := errorReasonData(t, terminated)
		if !ok {
			t.Fatalf("the terminated error carries no data: %+v", terminated)
		}
		if got, _ := data["reason"].(string); got != "urn:test:revoked-recheck" {
			t.Errorf("the terminated data.reason is %q, want urn:test:revoked-recheck", got)
		}
		if got := countSubscriptionLogs(t, logs, "mcp: an end reason was left out", "WARN"); got != 0 {
			t.Errorf("the recheck refusal logged %d end reason warnings, want none:\n%s",
				got, logs.String())
		}
	})
}

type guardReplayStart struct {
	deadline time.Time
	ok       bool
	err      error
}

// TestGuardReplayDeadlineFollowsTheClock checks that a guard replay runs until
// the manual clock reaches the guard's call deadline, then ends with it. The
// manual clock is tried far in the past and far in the future.
func TestGuardReplayDeadlineFollowsTheClock(t *testing.T) {
	starts := []struct {
		name  string
		start time.Time
	}{
		{name: "manual clock far in the past", start: time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)},
		{name: "manual clock far in the future", start: time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC)},
	}
	for _, sc := range starts {
		t.Run(sc.name, func(t *testing.T) {
			manual := clocktest.New(sc.start)
			guard := fixtureTool(t, "tasks.get")
			entered := make(chan guardReplayStart, 1)
			var replayEnd error
			dispatcher := dispatchFunc(func(_ context.Context, _ string, _ nethttp.ResponseWriter,
				r *nethttp.Request,
			) error {
				got, ok := r.Context().Deadline()
				entered <- guardReplayStart{deadline: got, ok: ok, err: r.Context().Err()}
				<-r.Context().Done()
				replayEnd = r.Context().Err()
				return replayEnd
			})
			guardFn := guard.makeGuard(guardTestEventName, dispatcher, &stubAddresser{addressable: true},
				stubNames{name: "acme"})
			base := withClock(context.Background(), manual)
			req := guardAuthedRequest(t, base)
			logger, _ := sourceCallsTestLogger()
			answer, returned := supervise(base, eventSourceCallLimit, logger,
				func(ctx context.Context) (verdict, error) {
					return guardFn(ctx, req, json.RawMessage(`{"task":"42"}`))
				})
			var got guardReplayStart
			select {
			case got = <-entered:
			case <-time.After(coretest.Scale(5 * time.Second)):
				t.Fatal("the guard replay did not start")
			}
			if got.err != nil {
				t.Fatalf("the replay context ended before the clock reached its deadline: %v", got.err)
			}
			if got.ok {
				t.Fatalf("the replay Deadline() = %v, %v, want none on a manual clock context", got.deadline, got.ok)
			}
			select {
			case out := <-answer:
				t.Fatalf("the guard run ended before the clock reached its deadline: %+v", out)
			default:
			}
			manual.Advance(eventSourceCallLimit)
			select {
			case out := <-answer:
				if !errors.Is(out.err, context.DeadlineExceeded) {
					t.Fatalf("the guard run ended with %v, want %v", out.err, context.DeadlineExceeded)
				}
				if out.value.refusal != nil || out.value.unauthenticated {
					t.Errorf("the expired guard run returned verdict %+v, want no decision", out.value)
				}
			case <-time.After(coretest.Scale(5 * time.Second)):
				t.Fatal("the guard run did not end when the clock passed its deadline")
			}
			select {
			case <-returned:
			case <-time.After(coretest.Scale(5 * time.Second)):
				t.Fatal("the guard call did not return after the clock passed its deadline")
			}
			if !errors.Is(replayEnd, context.DeadlineExceeded) {
				t.Errorf("the replayed request's context ended with %v, want %v",
					replayEnd, context.DeadlineExceeded)
			}
		})
	}
}

// heldAfterFuncClock runs the first AfterFunc armed on it as the manual clock
// does and holds every later one until release is closed.
type heldAfterFuncClock struct {
	*clocktest.Manual
	release chan struct{}
	mu      sync.Mutex
	armed   int
}

func (c *heldAfterFuncClock) AfterFunc(d time.Duration, f func()) clock.Timer {
	c.mu.Lock()
	c.armed++
	first := c.armed == 1
	c.mu.Unlock()
	if first {
		return c.Manual.AfterFunc(d, f)
	}
	return c.Manual.AfterFunc(d, func() {
		<-c.release
		f()
	})
}

// TestGuardReplayEndsWithTheSupervisedDeadlineBeforeItsOwnTimer checks that the
// guard replay ends with the supervised deadline when the guard call's timer
// runs before the replay's own timers for that instant.
func TestGuardReplayEndsWithTheSupervisedDeadlineBeforeItsOwnTimer(t *testing.T) {
	held := &heldAfterFuncClock{
		Manual:  clocktest.New(time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)),
		release: make(chan struct{}),
	}
	t.Cleanup(func() { close(held.release) })
	guard := fixtureTool(t, "tasks.get")
	entered := make(chan struct{}, 1)
	var replayEnd, callEnd error
	dispatcher := dispatchFunc(func(_ context.Context, _ string, _ nethttp.ResponseWriter,
		r *nethttp.Request,
	) error {
		entered <- struct{}{}
		<-r.Context().Done()
		replayEnd = r.Context().Err()
		return replayEnd
	})
	guardFn := guard.makeGuard(guardTestEventName, dispatcher, &stubAddresser{addressable: true},
		stubNames{name: "acme"})
	base := withClock(context.Background(), held)
	req := guardAuthedRequest(t, base)
	logger, _ := sourceCallsTestLogger()
	answer, returned := supervise(base, eventSourceCallLimit, logger,
		func(ctx context.Context) (verdict, error) {
			v, err := guardFn(ctx, req, json.RawMessage(`{"task":"42"}`))
			callEnd = err
			return v, err
		})
	select {
	case <-entered:
	case <-time.After(coretest.Scale(5 * time.Second)):
		t.Fatal("the guard replay did not start")
	}
	held.Advance(eventSourceCallLimit)
	select {
	case <-returned:
	case <-time.After(coretest.Scale(5 * time.Second)):
		t.Fatal("the guard call did not return after the clock passed its deadline")
	}
	out := <-answer
	if !errors.Is(replayEnd, context.DeadlineExceeded) {
		t.Errorf("the replayed request's context ended with %v, want %v", replayEnd,
			context.DeadlineExceeded)
	}
	if !errors.Is(callEnd, context.DeadlineExceeded) {
		t.Errorf("the guard returned %v, want %v", callEnd, context.DeadlineExceeded)
	}
	if !errors.Is(out.err, context.DeadlineExceeded) {
		t.Errorf("the guard run ended with %v, want %v", out.err, context.DeadlineExceeded)
	}
}

// waitGuardReplayEnd waits for a guard replay context to end.
func waitGuardReplayEnd(t *testing.T, ctx context.Context) {
	t.Helper()
	select {
	case <-ctx.Done():
	case <-time.After(coretest.Scale(5 * time.Second)):
		t.Fatal("the guard replay context did not end")
	}
}

// TestGuardReplayContextEndsWithTheEndOfItsParentOrCall checks that a guard
// replay context ends with the error and cause of the parent or supervised call
// that ended it, and that releasing it ends it canceled and stops its timer.
func TestGuardReplayContextEndsWithTheEndOfItsParentOrCall(t *testing.T) {
	start := time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)
	t.Run("call context canceled before the deadline", func(t *testing.T) {
		manual := clocktest.New(start)
		parent := withClock(context.Background(), manual)
		call, cancelCall := context.WithCancel(withClock(context.Background(), manual))
		call = withSupervisedDeadline(call, manual, manual.Now().Add(eventSourceCallLimit))
		ctx, release := guardReplayContext(parent, call)
		defer release()
		cancelCall()
		waitGuardReplayEnd(t, ctx)
		if !errors.Is(ctx.Err(), context.Canceled) {
			t.Errorf("the guard replay context ended with %v, want %v", ctx.Err(), context.Canceled)
		}
		if !errors.Is(context.Cause(ctx), context.Canceled) {
			t.Errorf("the guard replay context's cause is %v, want %v", context.Cause(ctx),
				context.Canceled)
		}
	})
	t.Run("parent canceled before the deadline", func(t *testing.T) {
		manual := clocktest.New(start)
		parent, cancelParent := context.WithCancel(withClock(context.Background(), manual))
		call := withSupervisedDeadline(withClock(context.Background(), manual),
			manual, manual.Now().Add(eventSourceCallLimit))
		ctx, release := guardReplayContext(parent, call)
		defer release()
		cancelParent()
		waitGuardReplayEnd(t, ctx)
		if !errors.Is(ctx.Err(), context.Canceled) {
			t.Errorf("the guard replay context ended with %v, want %v", ctx.Err(), context.Canceled)
		}
		if !errors.Is(context.Cause(ctx), context.Canceled) {
			t.Errorf("the guard replay context's cause is %v, want %v", context.Cause(ctx),
				context.Canceled)
		}
	})
	t.Run("call context ends with a cause", func(t *testing.T) {
		cause := errors.New("the guard call ended")
		call, cancelCall := context.WithCancelCause(context.Background())
		ctx, release := guardReplayContext(context.Background(), call)
		defer release()
		cancelCall(cause)
		waitGuardReplayEnd(t, ctx)
		if !errors.Is(ctx.Err(), context.Canceled) {
			t.Errorf("the guard replay context ended with %v, want %v", ctx.Err(), context.Canceled)
		}
		if !errors.Is(context.Cause(ctx), cause) {
			t.Errorf("the guard replay context's cause is %v, want %v", context.Cause(ctx), cause)
		}
	})
	t.Run("parent ends with a cause", func(t *testing.T) {
		cause := errors.New("the parent ended")
		parent, cancelParent := context.WithCancelCause(context.Background())
		ctx, release := guardReplayContext(parent, context.Background())
		defer release()
		cancelParent(cause)
		waitGuardReplayEnd(t, ctx)
		if !errors.Is(ctx.Err(), context.Canceled) {
			t.Errorf("the guard replay context ended with %v, want %v", ctx.Err(), context.Canceled)
		}
		if !errors.Is(context.Cause(ctx), cause) {
			t.Errorf("the guard replay context's cause is %v, want %v", context.Cause(ctx), cause)
		}
	})
	t.Run("release ends the replay canceled and stops its timer", func(t *testing.T) {
		manual := clocktest.New(start)
		parent := withClock(context.Background(), manual)
		call := withSupervisedDeadline(withClock(context.Background(), manual),
			manual, manual.Now().Add(eventSourceCallLimit))
		ctx, release := guardReplayContext(parent, call)
		if got := manual.Waiters(); got != 1 {
			t.Fatalf("the manual clock armed %d waiters, want 1", got)
		}
		release()
		waitGuardReplayEnd(t, ctx)
		if !errors.Is(ctx.Err(), context.Canceled) {
			t.Errorf("the released guard replay context ended with %v, want %v", ctx.Err(),
				context.Canceled)
		}
		if !errors.Is(context.Cause(ctx), context.Canceled) {
			t.Errorf("the released guard replay context's cause is %v, want %v", context.Cause(ctx),
				context.Canceled)
		}
		if got := manual.Waiters(); got != 0 {
			t.Errorf("the released guard replay left %d manual clock waiters, want 0", got)
		}
	})
}

// TestGuardReplayContextEndsBeforeReturnWhenItsSourceAlreadyEnded checks that a
// guard replay context built on an ended parent or call is already ended when
// it is returned, with that source's error and cause.
func TestGuardReplayContextEndsBeforeReturnWhenItsSourceAlreadyEnded(t *testing.T) {
	cause := errors.New("the source ended")
	cases := []struct {
		name      string
		parent    context.Context
		call      context.Context
		wantErr   error
		wantCause error
	}{
		{
			name: "parent canceled",
			parent: func() context.Context {
				parent, cancel := context.WithCancel(context.Background())
				cancel()
				return parent
			}(),
			call:      context.Background(),
			wantErr:   context.Canceled,
			wantCause: context.Canceled,
		},
		{
			name: "parent ended with a cause",
			parent: func() context.Context {
				parent, cancel := context.WithCancelCause(context.Background())
				cancel(cause)
				return parent
			}(),
			call:      context.Background(),
			wantErr:   context.Canceled,
			wantCause: cause,
		},
		{
			name: "parent deadline passed",
			parent: func() context.Context {
				parent, cancel := context.WithDeadline(context.Background(),
					time.Now().Add(-time.Second))
				t.Cleanup(cancel)
				return parent
			}(),
			call:      context.Background(),
			wantErr:   context.DeadlineExceeded,
			wantCause: context.DeadlineExceeded,
		},
		{
			name:   "call canceled",
			parent: context.Background(),
			call: func() context.Context {
				call, cancel := context.WithCancel(context.Background())
				cancel()
				return call
			}(),
			wantErr:   context.Canceled,
			wantCause: context.Canceled,
		},
		{
			name:   "call ended with a cause",
			parent: context.Background(),
			call: func() context.Context {
				call, cancel := context.WithCancelCause(context.Background())
				cancel(cause)
				return call
			}(),
			wantErr:   context.Canceled,
			wantCause: cause,
		},
		{
			name:   "call deadline passed",
			parent: context.Background(),
			call: func() context.Context {
				call, cancel := context.WithDeadline(context.Background(),
					time.Now().Add(-time.Second))
				t.Cleanup(cancel)
				return call
			}(),
			wantErr:   context.DeadlineExceeded,
			wantCause: context.DeadlineExceeded,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for i := 0; i < 100; i++ {
				ctx, release := guardReplayContext(tc.parent, tc.call)
				err, gotCause := ctx.Err(), context.Cause(ctx)
				release()
				if err == nil {
					t.Fatalf("round %d: guardReplayContext returned a live context over an ended source",
						i)
				}
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("round %d: guard replay context ended with %v, want %v", i, err,
						tc.wantErr)
				}
				if !errors.Is(gotCause, tc.wantCause) {
					t.Fatalf("round %d: guard replay context cause is %v, want %v", i, gotCause,
						tc.wantCause)
				}
			}
		})
	}
}

// afterFuncerContext is the context interface context.WithCancel and
// context.WithDeadline use to register a child without a goroutine.
type afterFuncerContext interface {
	AfterFunc(func()) func() bool
}

// TestReplayContextsBuildOnAnAfterFuncContext checks that the context both
// replay contexts build their child on implements AfterFunc.
func TestReplayContextsBuildOnAnAfterFuncContext(t *testing.T) {
	start := time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)
	manual := clocktest.New(start)
	parent, cancelParent := context.WithCancel(withClock(context.Background(), manual))
	defer cancelParent()
	call := withSupervisedDeadline(withClock(context.Background(), manual),
		manual, start.Add(eventSourceCallLimit))
	cases := []struct {
		name string
		end  func() (context.Context, func())
	}{
		{
			name: "replayContext",
			end:  func() (context.Context, func()) { return endWith(context.Background(), parent) },
		},
		{
			name: "guardReplayContext",
			end:  func() (context.Context, func()) { return endWith(parent, parent, call) },
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			followed, stop := tc.end()
			defer stop()
			if _, ok := followed.(afterFuncerContext); !ok {
				t.Fatalf("%T does not implement AfterFunc", followed)
			}
		})
	}
}

// TestGuardReplayContextBuildsChildrenWithoutGoroutines checks that building
// and releasing guard replay contexts does not add goroutines to follow them.
func TestGuardReplayContextBuildsChildrenWithoutGoroutines(t *testing.T) {
	start := time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)
	cases := []struct {
		name  string
		build func(parent context.Context) (context.Context, context.CancelFunc)
	}{
		{
			name: "without a supervised deadline",
			build: func(parent context.Context) (context.Context, context.CancelFunc) {
				return guardReplayContext(parent, context.Background())
			},
		},
		{
			name: "with a supervised deadline",
			build: func(parent context.Context) (context.Context, context.CancelFunc) {
				manual := clocktest.New(start)
				call := withSupervisedDeadline(context.Background(), manual,
					start.Add(eventSourceCallLimit))
				return guardReplayContext(parent, call)
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			parent, cancelParent := context.WithCancel(context.Background())
			defer cancelParent()
			base := goroutineBaseline()
			const builds = 100
			releases := make([]context.CancelFunc, 0, builds)
			for i := 0; i < builds; i++ {
				_, release := tc.build(parent)
				releases = append(releases, release)
			}
			if got := runtime.NumGoroutine(); got > base+10 {
				t.Errorf("guardReplayContext's %d live contexts added %d goroutines, want none",
					builds, got-base)
			}
			for _, release := range releases {
				release()
			}
			waitForGoroutinesAtMost(t, base+10)
		})
	}
}

// TestGuardReplayKeepsARealRequestDeadline checks that a guard replay with a
// one-hour real request deadline and a manual clock far in the past or far in
// the future replays and keeps the request's deadline.
func TestGuardReplayKeepsARealRequestDeadline(t *testing.T) {
	starts := []struct {
		name  string
		start time.Time
	}{
		{name: "manual clock far in the past", start: time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)},
		{name: "manual clock far in the future", start: time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC)},
	}
	for _, sc := range starts {
		t.Run(sc.name, func(t *testing.T) {
			manual := clocktest.New(sc.start)
			guard := fixtureTool(t, "tasks.get")
			var got guardReplayStart
			dispatcher := dispatchFunc(func(_ context.Context, _ string,
				w nethttp.ResponseWriter, r *nethttp.Request,
			) error {
				deadline, ok := r.Context().Deadline()
				got = guardReplayStart{deadline: deadline, ok: ok, err: r.Context().Err()}
				w.WriteHeader(nethttp.StatusOK)
				return nil
			})
			guardFn := guard.makeGuard(guardTestEventName, dispatcher, &stubAddresser{addressable: true},
				stubNames{name: "acme"})
			reqCtx, cancelRequest := context.WithTimeout(withClock(context.Background(), manual), time.Hour)
			defer cancelRequest()
			wantDeadline, _ := reqCtx.Deadline()
			req := guardAuthedRequest(t, reqCtx)
			logger, _ := sourceCallsTestLogger()
			answer, returned := supervise(reqCtx, eventSourceCallLimit, logger,
				func(ctx context.Context) (verdict, error) {
					return guardFn(ctx, req, json.RawMessage(`{"task":"42"}`))
				})
			var out result[verdict]
			select {
			case out = <-answer:
			case <-time.After(coretest.Scale(5 * time.Second)):
				t.Fatal("the guard run with a real request deadline did not answer")
			}
			select {
			case <-returned:
			case <-time.After(coretest.Scale(5 * time.Second)):
				t.Fatal("the guard call did not return")
			}
			if out.err != nil {
				t.Fatalf("the guard run returned %v", out.err)
			}
			if out.value.refusal != nil || out.value.unauthenticated {
				t.Fatalf("the guard refused: %+v", out.value)
			}
			if got.err != nil {
				t.Fatalf("the replay context ended before dispatch: %v", got.err)
			}
			if !got.ok || !got.deadline.Equal(wantDeadline) {
				t.Fatalf("the replay Deadline() = %v, %v, want the request's %v, true",
					got.deadline, got.ok, wantDeadline)
			}
		})
	}
}
