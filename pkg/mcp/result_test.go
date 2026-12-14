package mcp

import (
	"context"
	"encoding/json"
	nethttp "net/http"
	"strings"
	"sync"
	"testing"
	"time"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/vislake/speed/pkg/authn/authntest"
	speedhttp "github.com/vislake/speed/pkg/http"
)

// TestTheRecorderCapsTheResponseBody checks that the recorder keeps the body up
// to the cap and reports a write past it.
func TestTheRecorderCapsTheResponseBody(t *testing.T) {
	recorder := newResultRecorder(5)
	recorder.WriteHeader(nethttp.StatusOK)
	if _, err := recorder.Write([]byte("abc")); err != nil {
		t.Fatalf("writing within the cap: %v", err)
	}
	n, err := recorder.Write([]byte("def"))
	if err == nil {
		t.Fatal("writing past the cap was accepted")
	}
	if n != 2 {
		t.Errorf("the capped write accepted %d bytes, want the two that fit", n)
	}
	if got := recorder.body.String(); got != "abcde" {
		t.Errorf("the recorder holds %q, want abcde", got)
	}
	if !recorder.overflowed() {
		t.Error("the recorder does not report the overflow")
	}
}

// TestTheRecorderAcceptsABodyOfExactlyTheCap checks that a write of exactly the
// cap is not an overflow.
func TestTheRecorderAcceptsABodyOfExactlyTheCap(t *testing.T) {
	recorder := newResultRecorder(5)
	n, err := recorder.Write([]byte("abcde"))
	if err != nil {
		t.Fatalf("writing exactly the cap: %v", err)
	}
	if n != 5 {
		t.Errorf("the write accepted %d bytes, want 5", n)
	}
	if recorder.overflowed() {
		t.Error("the recorder reports an overflow at exactly the cap")
	}
	if got := recorder.body.String(); got != "abcde" {
		t.Errorf("the recorder holds %q, want abcde", got)
	}
}

// TestTheRecorderIsNotAFlusherOrHijacker checks that the writer offers neither
// streaming nor protocol upgrades.
func TestTheRecorderIsNotAFlusherOrHijacker(t *testing.T) {
	recorder := newResultRecorder(1 << 20)
	if _, ok := any(recorder).(nethttp.Flusher); ok {
		t.Error("the recorder implements Flusher")
	}
	if _, ok := any(recorder).(nethttp.Hijacker); ok {
		t.Error("the recorder implements Hijacker")
	}
}

func recorderWith(t *testing.T, status int, body string) *resultRecorder {
	t.Helper()
	recorder := newResultRecorder(1 << 20)
	recorder.WriteHeader(status)
	if body != "" {
		if _, err := recorder.Write([]byte(body)); err != nil {
			t.Fatalf("writing the recorded body: %v", err)
		}
	}
	return recorder
}

// TestTheToolResultTable holds one case per row of design-mcp.md "工具结果".
func TestTheToolResultTable(t *testing.T) {
	withOutput := fixtureTool(t, "tasks.get")
	withoutOutput := &tool{def: &mcpsdk.Tool{Name: "plain"}}

	t.Run("2xx with a JSON body and an output schema", func(t *testing.T) {
		result := withOutput.callResult(recorderWith(t, nethttp.StatusOK, `{"id":"42"}`))
		if result.IsError {
			t.Error("the result is an error")
		}
		if len(result.Content) != 1 {
			t.Fatalf("the result carries %d contents", len(result.Content))
		}
		if text, ok := result.Content[0].(*mcpsdk.TextContent); !ok || text.Text != `{"id":"42"}` {
			t.Errorf("the result text is %v", result.Content[0])
		}
		structured, ok := result.StructuredContent.(map[string]any)
		if !ok || structured["id"] != "42" {
			t.Errorf("the structured content is %v", result.StructuredContent)
		}
	})

	t.Run("2xx with a JSON body and no output schema", func(t *testing.T) {
		result := withoutOutput.callResult(recorderWith(t, nethttp.StatusOK, `{"id":"42"}`))
		if result.IsError {
			t.Error("the result is an error")
		}
		if result.StructuredContent != nil {
			t.Errorf("the result carries structured content %v without an output schema",
				result.StructuredContent)
		}
	})

	t.Run("2xx without a body", func(t *testing.T) {
		result := withoutOutput.callResult(recorderWith(t, nethttp.StatusNoContent, ""))
		if result.IsError {
			t.Error("the result is an error")
		}
		if len(result.Content) != 0 {
			t.Errorf("the result carries the contents %v", result.Content)
		}
	})

	t.Run("non-2xx with a body", func(t *testing.T) {
		result := withoutOutput.callResult(recorderWith(t, nethttp.StatusForbidden,
			`{"type":"about:blank","status":403}`))
		if !result.IsError {
			t.Fatal("the result is not an error")
		}
		text, _ := result.Content[0].(*mcpsdk.TextContent)
		if text == nil || text.Text != `{"type":"about:blank","status":403}` {
			t.Errorf("the result text is %v", result.Content[0])
		}
	})

	t.Run("non-2xx without a body", func(t *testing.T) {
		result := withoutOutput.callResult(recorderWith(t, nethttp.StatusNotFound, ""))
		if !result.IsError {
			t.Fatal("the result is not an error")
		}
		text, _ := result.Content[0].(*mcpsdk.TextContent)
		if text == nil || text.Text != "404 Not Found" {
			t.Errorf("the result text is %v", result.Content[0])
		}
	})

	t.Run("body past the cap", func(t *testing.T) {
		recorder := newResultRecorder(4)
		recorder.WriteHeader(nethttp.StatusOK)
		_, _ = recorder.Write([]byte("abcdef"))
		result := withoutOutput.callResult(recorder)
		if !result.IsError {
			t.Fatal("the result is not an error")
		}
		text, _ := result.Content[0].(*mcpsdk.TextContent)
		if text == nil || !strings.Contains(text.Text, "4") {
			t.Errorf("the result text does not name the cap: %v", result.Content[0])
		}
	})
}

// TestADispatchRefusalBecomesA503Problem checks that a refused dispatch gives an
// error result whose text is an English 503 problem document.
func TestADispatchRefusalBecomesA503Problem(t *testing.T) {
	for name, dispatchErr := range map[string]error{
		"not accepting":    speedhttp.ErrNotAccepting,
		"unknown endpoint": speedhttp.ErrUnknownEndpoint,
	} {
		t.Run(name, func(t *testing.T) {
			result := dispatchRefusalResult(dispatchErr)
			if !result.IsError {
				t.Fatal("the result is not an error")
			}
			text, _ := result.Content[0].(*mcpsdk.TextContent)
			if text == nil {
				t.Fatalf("the result carries %v", result.Content[0])
			}
			var problem struct {
				Type   string `json:"type"`
				Title  string `json:"title"`
				Status int    `json:"status"`
			}
			if err := json.Unmarshal([]byte(text.Text), &problem); err != nil {
				t.Fatalf("the refusal is not a JSON problem document: %v (%s)", err, text.Text)
			}
			if problem.Status != nethttp.StatusServiceUnavailable {
				t.Errorf("the problem status is %d, want 503", problem.Status)
			}
			if problem.Type != "about:blank" {
				t.Errorf("the problem type is %q, want about:blank", problem.Type)
			}
			if problem.Title != nethttp.StatusText(nethttp.StatusServiceUnavailable) {
				t.Errorf("the problem title is %q", problem.Title)
			}
		})
	}
}

// TestAReplayRefusalIsAnErrorResult checks that a refusal before any request
// becomes an error result carrying its text.
func TestAReplayRefusalIsAnErrorResult(t *testing.T) {
	result := errorResult("the argument \"task\" is missing")
	if !result.IsError {
		t.Fatal("the result is not an error")
	}
	text, _ := result.Content[0].(*mcpsdk.TextContent)
	if text == nil || text.Text != "the argument \"task\" is missing" {
		t.Errorf("the result text is %v", result.Content[0])
	}
}

// TestADrainingTargetGivesThe503Result checks the call path with a dispatcher
// that refuses: no replay is answered, and the refusal becomes the 503 result.
func TestADrainingTargetGivesThe503Result(t *testing.T) {
	built := fixtureTool(t, "tasks.get")
	built.call = built.makeCall(refusingDispatcher{err: speedhttp.ErrNotAccepting},
		&stubAddresser{addressable: true}, stubNames{name: "acme"}, testLimits)
	ctx := authntest.Context(t, context.Background(), authntest.WithBoundTenant("tenant-id"))
	req := replayFrom(t, ctx)
	result, err := built.call(call{request: req, args: json.RawMessage(`{"task":"42"}`)})
	if err != nil {
		t.Fatalf("the call returned %v", err)
	}
	if !result.IsError {
		t.Fatal("the result is not an error")
	}
	text, _ := result.Content[0].(*mcpsdk.TextContent)
	if text == nil || !strings.Contains(text.Text, `"status":503`) {
		t.Errorf("the result text is not the 503 problem document: %v", result.Content[0])
	}
}

// TestTheCallCancelsTheReplayWhenItReturns checks that the replay's context is
// canceled once the dispatcher has returned.
func TestTheCallCancelsTheReplayWhenItReturns(t *testing.T) {
	built := fixtureTool(t, "tasks.get")
	dispatcher := &capturingDispatcher{}
	built.call = built.makeCall(dispatcher, &stubAddresser{addressable: true},
		stubNames{name: "acme"}, testLimits)
	ctx := authntest.Context(t, context.Background(), authntest.WithBoundTenant("tenant-id"))
	if _, err := built.call(call{request: replayFrom(t, ctx), args: json.RawMessage(`{"task":"42"}`)}); err != nil {
		t.Fatalf("the call returned %v", err)
	}
	if dispatcher.replay == nil {
		t.Fatal("the dispatcher received no replay")
	}
	select {
	case <-dispatcher.replay.Context().Done():
	default:
		t.Error("the replay's context is live after the call returned")
	}
}

// testLimits is the cap pair a test call observes unless its case says otherwise.
var testLimits = limits{resultBytes: 1 << 20, eventBytes: 1 << 20}

type capturingDispatcher struct{ replay *nethttp.Request }

func (d *capturingDispatcher) Dispatch(_ context.Context, _ string,
	_ nethttp.ResponseWriter, r *nethttp.Request,
) error {
	d.replay = r
	return nil
}

type refusingDispatcher struct{ err error }

func (d refusingDispatcher) Dispatch(context.Context, string, nethttp.ResponseWriter,
	*nethttp.Request,
) error {
	return d.err
}

// TestTheCallCancelsTheReplayWithTheMCPRequest checks that cancelling the MCP
// request cancels the replay the dispatcher is serving.
func TestTheCallCancelsTheReplayWithTheMCPRequest(t *testing.T) {
	built := fixtureTool(t, "tasks.get")
	ctx, cancel := context.WithCancel(context.Background())
	ctx = authntest.Context(t, ctx, authntest.WithBoundTenant("tenant-id"))
	dispatcher := &cancellationDispatcher{
		started:  make(chan struct{}),
		canceled: make(chan struct{}),
	}
	built.call = built.makeCall(dispatcher, &stubAddresser{addressable: true},
		stubNames{name: "acme"}, testLimits)
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = built.call(call{request: replayFrom(t, ctx), args: json.RawMessage(`{"task":"42"}`)})
	}()
	<-dispatcher.started
	cancel()
	select {
	case <-dispatcher.canceled:
	case <-time.After(2 * time.Second):
		t.Fatal("the replay was not canceled with the MCP request")
	}
	<-done
}

type cancellationDispatcher struct {
	started  chan struct{}
	once     sync.Once
	canceled chan struct{}
}

func (d *cancellationDispatcher) Dispatch(_ context.Context, _ string, _ nethttp.ResponseWriter,
	r *nethttp.Request,
) error {
	d.once.Do(func() { close(d.started) })
	<-r.Context().Done()
	close(d.canceled)
	return context.Cause(r.Context())
}
