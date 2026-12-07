package http

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	nethttp "net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/core/coretest"
)

// TestTheBoundAddressIsReported pins the record a host reads the real address from.
func TestTheBoundAddressIsReported(t *testing.T) {
	logger, records := newRecordingLogger()
	_, addr := startTestEndpoint(t, testListener("public"), nethttp.NotFoundHandler(), logger)

	attrs, found := records.first(listeningMsg)
	if !found {
		t.Fatalf("binding a listener wrote no %q record; the records were %v",
			listeningMsg, records.at(slog.LevelInfo))
	}
	if attrs["listener"] != "public" {
		t.Errorf("the record names listener %q, want %q", attrs["listener"], "public")
	}
	if attrs["address"] != addr {
		t.Errorf("the record gives the address %q, want the one the socket bound, %q",
			attrs["address"], addr)
	}
	if attrs["configured"] != "127.0.0.1:0" {
		t.Errorf("the record gives the configured address %q, want %q", attrs["configured"], "127.0.0.1:0")
	}
	if _, port, err := net.SplitHostPort(attrs["address"]); err != nil || port == "0" {
		t.Errorf("the reported address %q carries no port a client could connect to", attrs["address"])
	}
}

type hijackingHandler struct {
	entered  chan struct{}
	release  chan struct{}
	finished chan struct{}
}

func newHijackingHandler(t *testing.T) *hijackingHandler {
	t.Helper()
	h := &hijackingHandler{
		entered:  make(chan struct{}, 1),
		release:  make(chan struct{}),
		finished: make(chan struct{}, 1),
	}
	t.Cleanup(h.letGo)
	return h
}

func (h *hijackingHandler) ServeHTTP(w nethttp.ResponseWriter, _ *nethttp.Request) {
	conn, _, err := nethttp.NewResponseController(w).Hijack()
	if err != nil {
		w.WriteHeader(nethttp.StatusInternalServerError)
		return
	}
	defer conn.Close()
	h.entered <- struct{}{}
	<-h.release
	h.finished <- struct{}{}
}

func (h *hijackingHandler) letGo() {
	select {
	case <-h.release:
	default:
		close(h.release)
	}
}

func openHijackedConnection(t *testing.T, addr string) {
	t.Helper()
	conn, err := net.DialTimeout("tcp", addr, waitDeadline())
	if err != nil {
		t.Fatalf("dialling the endpoint: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if _, err := fmt.Fprintf(conn, "GET / HTTP/1.1\r\nHost: %s\r\n\r\n", addr); err != nil {
		t.Fatalf("writing the request: %v", err)
	}
}

// TestTheDrainWaitsForAHijackedConnectionsHandler pins that a request whose handler took its
// connection over is still in flight for the drain.
func TestTheDrainWaitsForAHijackedConnectionsHandler(t *testing.T) {
	h := newHijackingHandler(t)
	logger, _ := newRecordingLogger()
	l, addr := startTestEndpoint(t, testListener("public"), h, logger)

	openHijackedConnection(t, addr)
	waitFor(t, h.entered, "the handler to take the connection over")

	if err := l.stop(context.Background()); err != nil {
		t.Fatalf("stop: %v", err)
	}
	closed := make(chan error, 1)
	go func() { closed <- l.close(context.Background()) }()
	select {
	case err := <-closed:
		t.Fatalf("the drain ended while the handler of a hijacked connection was still running: %v", err)
	case <-time.After(200 * time.Millisecond):
	}

	h.letGo()
	select {
	case err := <-closed:
		if err != nil {
			t.Errorf("the drain reported a failure once the handler returned: %v", err)
		}
	case <-time.After(waitDeadline()):
		t.Fatal("the drain did not end after the handler of the hijacked connection returned")
	}
	select {
	case <-h.finished:
	default:
		t.Error("the drain ended before the handler of the hijacked connection finished")
	}
}

// TestAHijackedHandlerPastTheDrainTimeoutIsReported pins the other end: a handler of a hijacked
// connection that outlives the budget is a drain that ran out of time, reported as one.
func TestAHijackedHandlerPastTheDrainTimeoutIsReported(t *testing.T) {
	h := newHijackingHandler(t)
	logger, _ := newRecordingLogger()
	s := testListener("public")
	s.drainTimeout = 100 * time.Millisecond
	l, addr := startTestEndpoint(t, s, h, logger)

	openHijackedConnection(t, addr)
	waitFor(t, h.entered, "the handler to take the connection over")

	if err := l.stop(context.Background()); err != nil {
		t.Fatalf("stop: %v", err)
	}
	err := l.close(context.Background())
	if !errors.Is(err, ErrDrainTimeout) {
		t.Fatalf("a hijacked connection's handler still running past the drain-timeout came "+
			"back as %v, not ErrDrainTimeout", err)
	}
	mustContain(t, err.Error(), `"public"`, "the endpoint that did not drain")
}

type streamingHandler struct {
	entered   chan struct{}
	early     chan bool
	signalled chan bool
}

func newStreamingHandler() *streamingHandler {
	return &streamingHandler{
		entered:   make(chan struct{}, 1),
		early:     make(chan bool, 1),
		signalled: make(chan bool, 1),
	}
}

func (h *streamingHandler) ServeHTTP(w nethttp.ResponseWriter, r *nethttp.Request) {
	draining := Draining(r.Context())
	select {
	case <-draining:
		h.early <- true
	default:
		h.early <- false
	}
	w.WriteHeader(nethttp.StatusOK)
	_ = nethttp.NewResponseController(w).Flush()
	h.entered <- struct{}{}
	select {
	case <-draining:
		h.signalled <- true
	case <-time.After(waitDeadline()):
		h.signalled <- false
	}
}

// TestALongLivedHandlerLearnsTheDrainHasBegun pins the signal a stream needs to end on its own.
func TestALongLivedHandlerLearnsTheDrainHasBegun(t *testing.T) {
	h := newStreamingHandler()
	logger, _ := newRecordingLogger()
	l, addr := startTestEndpoint(t, testListener("public"), h, logger)

	go func() { _ = get("http://" + addr + "/") }()
	waitFor(t, h.entered, "the stream to begin")
	if <-h.early {
		t.Fatal("Draining reported the drain as begun while the endpoint was still accepting")
	}

	if err := l.stop(context.Background()); err != nil {
		t.Fatalf("stop: %v", err)
	}
	started := time.Now()
	if err := l.close(context.Background()); err != nil {
		t.Fatalf("the drain of an endpoint whose stream ends on the signal reported %v", err)
	}
	if !<-h.signalled {
		t.Fatal("the stream never learnt that the drain had begun")
	}
	if waited := time.Since(started); waited >= waitDeadline() {
		t.Errorf("the drain took %s, as long as the stream's own deadline, so the signal did not end it", waited)
	}
}

// TestDrainingOutsideAnEndpointNeverCloses pins the answer for a context no endpoint of this module
// created: a nil channel, which never becomes ready.
func TestDrainingOutsideAnEndpointNeverCloses(t *testing.T) {
	if ch := Draining(context.Background()); ch != nil {
		t.Fatalf("Draining on a context no endpoint created returned %v, want nil", ch)
	}
}

// TestADispatchUnderWayDelaysTheDrain checks that a dispatched request counts as in
// flight, so the drain waits for it to return.
func TestADispatchUnderWayDelaysTheDrain(t *testing.T) {
	gate := newGateHandler(t)
	logger, _ := newRecordingLogger()
	l, _ := startTestEndpoint(t, testListener("public"), gate, logger)

	served := make(chan error, 1)
	go func() {
		served <- l.dispatch(newSpyWriter(), httptest.NewRequest(nethttp.MethodGet, "/", nil))
	}()
	waitFor(t, gate.entered, "the dispatched request to reach the handler")

	if err := l.stop(context.Background()); err != nil {
		t.Fatalf("stop: %v", err)
	}
	closed := make(chan error, 1)
	go func() { closed <- l.close(context.Background()) }()
	select {
	case err := <-closed:
		t.Fatalf("the drain ended while a dispatched request was still in flight: %v", err)
	case <-time.After(coretest.Scale(100 * time.Millisecond)):
	}

	gate.letGo()
	select {
	case err := <-closed:
		if err != nil {
			t.Errorf("the drain reported a failure once the dispatch returned: %v", err)
		}
	case <-time.After(waitDeadline()):
		t.Fatal("the drain did not end after the dispatch returned")
	}
	if err := <-served; err != nil {
		t.Errorf("the admitted dispatch returned %v", err)
	}
}

// TestAStuckDispatchRunsOutTheDrainTimeout checks that a dispatched request still running
// at the drain limit is reported as ErrDrainTimeout.
func TestAStuckDispatchRunsOutTheDrainTimeout(t *testing.T) {
	gate := newGateHandler(t)
	logger, _ := newRecordingLogger()
	s := testListener("public")
	s.drainTimeout = 100 * time.Millisecond
	l, _ := startTestEndpoint(t, s, gate, logger)

	served := make(chan error, 1)
	go func() {
		served <- l.dispatch(newSpyWriter(), httptest.NewRequest(nethttp.MethodGet, "/", nil))
	}()
	waitFor(t, gate.entered, "the dispatched request to reach the handler")

	if err := l.stop(context.Background()); err != nil {
		t.Fatalf("stop: %v", err)
	}
	err := l.close(context.Background())
	if !errors.Is(err, ErrDrainTimeout) {
		t.Fatalf("a drain that ran out of time did not report ErrDrainTimeout: %v", err)
	}
	mustContain(t, err.Error(), `"public"`, "the listener that did not drain")

	gate.letGo()
	if err := <-served; err != nil {
		t.Errorf("the admitted dispatch returned %v", err)
	}
}

// TestTheDrainLeavesRequestContextsAlone pins why the signal is a channel of its own: the drain
// lets in-flight requests finish, so it does not cancel their contexts.
func TestTheDrainLeavesRequestContextsAlone(t *testing.T) {
	cancelled := make(chan bool, 1)
	entered := make(chan struct{}, 1)
	h := nethttp.HandlerFunc(func(_ nethttp.ResponseWriter, r *nethttp.Request) {
		entered <- struct{}{}
		select {
		case <-r.Context().Done():
			cancelled <- true
		case <-time.After(300 * time.Millisecond):
			cancelled <- false
		}
	})
	logger, _ := newRecordingLogger()
	l, addr := startTestEndpoint(t, testListener("public"), h, logger)

	go func() { _ = get("http://" + addr + "/") }()
	waitFor(t, entered, "the request to reach the handler")
	if err := l.stop(context.Background()); err != nil {
		t.Fatalf("stop: %v", err)
	}
	if err := l.close(context.Background()); err != nil {
		t.Fatalf("the drain reported %v", err)
	}
	if <-cancelled {
		t.Error("the drain cancelled the context of a request still in flight")
	}
}
