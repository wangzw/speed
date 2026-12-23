package http

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	nethttp "net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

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

type blockedWriteObserver struct {
	gin.ResponseWriter

	mu          sync.Mutex
	threshold   time.Duration
	writeSeq    uint64
	activeWrite uint64
	blocked     chan struct{}
	blockedOnce sync.Once
}

func newBlockedWriteObserver(threshold time.Duration) *blockedWriteObserver {
	return &blockedWriteObserver{
		threshold: threshold,
		blocked:   make(chan struct{}),
	}
}

func (w *blockedWriteObserver) Write(p []byte) (int, error) {
	w.mu.Lock()
	w.writeSeq++
	seq := w.writeSeq
	w.activeWrite = seq
	w.mu.Unlock()
	slow := time.AfterFunc(w.threshold, func() {
		w.mu.Lock()
		blocked := w.activeWrite == seq
		w.mu.Unlock()
		if blocked {
			w.blockedOnce.Do(func() { close(w.blocked) })
		}
	})
	n, err := w.ResponseWriter.Write(p)
	w.mu.Lock()
	if w.activeWrite == seq {
		w.activeWrite = 0
	}
	w.mu.Unlock()
	slow.Stop()
	return n, err
}

func (w *blockedWriteObserver) WriteString(s string) (int, error) {
	return w.Write([]byte(s))
}

func (w *blockedWriteObserver) Unwrap() nethttp.ResponseWriter {
	return w.ResponseWriter
}

// TestDrainingSSEStreamEndsWhenTheCallbackSetsAPastWriteDeadline checks that a draining SSE
// callback stops a Send blocked on a slow client by setting a past write deadline, so Stop
// finishes within the drain timeout instead of reporting ErrDrainTimeout.
func TestDrainingSSEStreamEndsWhenTheCallbackSetsAPastWriteDeadline(t *testing.T) {
	payload := bytes.Repeat([]byte("x"), 256*1024)
	observer := newBlockedWriteObserver(coretest.Scale(100 * time.Millisecond))

	operation := NewReplyOperation[struct{}]("the.module.drain", nethttp.MethodGet, "/events", "", "", nil,
		[]Response{{Status: nethttp.StatusOK, Description: "The events", Body: &Body{MediaType: "text/event-stream"}}})
	handler := operation.Handle(func(ctx context.Context, _ struct{}, _ *Meta) (Reply, error) {
		return SSEReply(nethttp.StatusOK, func(events *SSEWriter) error {
			done := make(chan struct{})
			defer close(done)
			go func() {
				select {
				case <-Draining(ctx):
					_ = events.SetWriteDeadline(time.Now().Add(-time.Second))
				case <-done:
				}
			}()
			for {
				if err := events.Send("tick", payload); err != nil {
					return err
				}
			}
		}), nil
	})

	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(func(c *gin.Context) {
		observer.ResponseWriter = c.Writer
		c.Writer = observer
		c.Next()
	})
	engine.Handle(nethttp.MethodGet, "/events", handler)

	logger, _ := newRecordingLogger()
	s := testListener("public")
	s.drainTimeout = coretest.Scale(2 * time.Second)
	l, addr := startTestEndpoint(t, s, engine, logger)

	conn, err := net.DialTimeout("tcp", addr, waitDeadline())
	if err != nil {
		t.Fatalf("dialling the endpoint: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if _, err := fmt.Fprintf(conn, "GET /events HTTP/1.1\r\nHost: %s\r\n\r\n", addr); err != nil {
		t.Fatalf("writing the request: %v", err)
	}
	if err := conn.SetReadDeadline(time.Now().Add(waitDeadline())); err != nil {
		t.Fatalf("setting the client read deadline: %v", err)
	}
	reader := bufio.NewReader(conn)
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatalf("reading the response headers: %v", err)
		}
		if line == "\r\n" {
			break
		}
	}
	// The client stops reading here, so the large events fill the socket buffers and block Send.
	if err := conn.SetReadDeadline(time.Time{}); err != nil {
		t.Fatalf("clearing the client read deadline: %v", err)
	}
	waitFor(t, observer.blocked, "an event write to block")

	if err := l.stop(context.Background()); err != nil {
		t.Fatalf("stop: %v", err)
	}
	closed := make(chan error, 1)
	go func() { closed <- l.close(context.Background()) }()
	select {
	case err := <-closed:
		if err != nil {
			if errors.Is(err, ErrDrainTimeout) {
				t.Fatalf("the drain ran out its timeout while an SSE Send was blocked: %v", err)
			}
			t.Fatalf("the SSE listener's drain returned %v, want nil", err)
		}
	case <-time.After(waitDeadline()):
		t.Fatal("the drain of the SSE listener did not end within the test wait")
	}
}

// TestADrainTimeoutWritesOneWarningRecord pins the record a drain that runs out of time leaves on
// the listener's logger, once, with the listener, the configured limit and the key to raise.
func TestADrainTimeoutWritesOneWarningRecord(t *testing.T) {
	gate := newGateHandler(t)
	logger, records := newRecordingLogger()
	s := testListener("public")
	s.drainTimeout = 100 * time.Millisecond
	l, addr := startTestEndpoint(t, s, gate, logger)

	inFlight := make(chan error, 1)
	go func() { inFlight <- get("http://" + addr + "/") }()
	waitFor(t, gate.entered, "the request to reach the handler")

	if err := l.stop(context.Background()); err != nil {
		t.Fatalf("stop: %v", err)
	}
	err := l.close(context.Background())
	gate.letGo()
	if !errors.Is(err, ErrDrainTimeout) {
		t.Fatalf("a drain that ran out of time came back as %v, not ErrDrainTimeout", err)
	}
	if err := l.close(context.Background()); err != nil {
		t.Fatalf("a second Close of the same listener reported %v, want nil", err)
	}
	select {
	case <-inFlight:
	case <-time.After(waitDeadline()):
		t.Fatal("the client did not return after the drain cut its connection")
	}

	warned := records.at(slog.LevelWarn)
	if len(warned) != 1 {
		t.Fatalf("a drain that ran out of time wrote %d Warn records, want one: %v", len(warned), warned)
	}
	mustContain(t, warned[0], drainTimeoutMsg, "the drain-timeout record's message")
	attrs, found := records.first(drainTimeoutMsg)
	if !found {
		t.Fatalf("no record carried %q; the Warn records were %v", drainTimeoutMsg, warned)
	}
	if len(attrs) != 3 {
		t.Errorf("the drain-timeout record carries attributes %v, want listener, drain-timeout and setting", attrs)
	}
	if got := attrs["listener"]; got != "public" {
		t.Errorf("the record names listener %q, want %q", got, "public")
	}
	if got := attrs["drain-timeout"]; got != s.drainTimeout.String() {
		t.Errorf("the record gives drain-timeout %q, want %q", got, s.drainTimeout.String())
	}
	if want := "http.listeners.public.drain-timeout"; attrs["setting"] != want {
		t.Errorf("the record gives setting %q, want %q", attrs["setting"], want)
	}
}

// TestACleanDrainWritesNoTimeoutWarning pins that a drain that finishes inside its limit writes no
// drain-timeout record.
func TestACleanDrainWritesNoTimeoutWarning(t *testing.T) {
	logger, records := newRecordingLogger()
	l, _ := startTestEndpoint(t, testListener("public"), nethttp.NotFoundHandler(), logger)

	if err := l.stop(context.Background()); err != nil {
		t.Fatalf("stop: %v", err)
	}
	if err := l.close(context.Background()); err != nil {
		t.Fatalf("a clean drain reported %v", err)
	}
	if warned := records.at(slog.LevelWarn); len(warned) != 0 {
		t.Fatalf("a clean drain wrote Warn records:\n%s", strings.Join(warned, "\n"))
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

type drainContextOutcome struct {
	cause      error
	requestErr error
	done       bool
	released   bool
}

func waitDrainContextOutcome(t *testing.T, ch <-chan drainContextOutcome) drainContextOutcome {
	t.Helper()
	limit := waitDeadline()
	select {
	case outcome := <-ch:
		return outcome
	case <-time.After(limit):
		t.Fatalf("timed out after %s waiting for a drain context outcome", limit)
		return drainContextOutcome{}
	}
}

// TestDrainContextCancelsWithErrDrainingWhenTheDrainBegins pins that a handler parked on a
// derived drain context learns the drain has begun through it, with ErrDraining as the cause,
// while the request's own context stays uncancelled.
func TestDrainContextCancelsWithErrDrainingWhenTheDrainBegins(t *testing.T) {
	entered := make(chan struct{}, 1)
	observed := make(chan drainContextOutcome, 1)
	release := make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }

	h := nethttp.HandlerFunc(func(w nethttp.ResponseWriter, r *nethttp.Request) {
		dctx, cancel := DrainContext(r.Context())
		defer cancel()
		entered <- struct{}{}
		select {
		case <-dctx.Done():
			observed <- drainContextOutcome{cause: context.Cause(dctx), requestErr: r.Context().Err(), done: true}
			return
		default:
		}
		select {
		case <-dctx.Done():
			observed <- drainContextOutcome{cause: context.Cause(dctx), requestErr: r.Context().Err(), done: true}
		case <-release:
			observed <- drainContextOutcome{released: true}
		}
		w.WriteHeader(nethttp.StatusOK)
	})
	logger, _ := newRecordingLogger()
	s := testListener("public")
	s.drainTimeout = coretest.Scale(2 * time.Second)
	l, addr := startTestEndpoint(t, s, h, logger)
	t.Cleanup(unblock)

	go func() { _ = get("http://" + addr + "/") }()
	waitFor(t, entered, "the request to reach the handler")
	select {
	case outcome := <-observed:
		t.Fatalf("the derived drain context ended before the drain began: %+v", outcome)
	default:
	}
	if err := l.stop(context.Background()); err != nil {
		t.Fatalf("stop: %v", err)
	}
	if err := l.close(context.Background()); err != nil {
		t.Fatalf("the drain of a handler waiting on its derived drain context failed: %v", err)
	}
	outcome := waitDrainContextOutcome(t, observed)
	if outcome.released {
		t.Fatal("the handler was released without the drain cancelling its derived context")
	}
	if !outcome.done {
		t.Fatal("the derived drain context did not end when the drain began")
	}
	if !errors.Is(outcome.cause, ErrDraining) {
		t.Errorf("context.Cause of the derived drain context is %v, want ErrDraining", outcome.cause)
	}
	if outcome.requestErr != nil {
		t.Errorf("the drain cancelled the request's own context: %v", outcome.requestErr)
	}
}

// TestDrainContextTakenAfterTheDrainBeganIsCancelledAtOnce pins that a drain context derived
// once the drain is already under way is cancelled immediately, with ErrDraining as its cause.
func TestDrainContextTakenAfterTheDrainBeganIsCancelledAtOnce(t *testing.T) {
	entered := make(chan struct{}, 1)
	proceed := make(chan struct{})
	var proceedOnce sync.Once
	release := func() { proceedOnce.Do(func() { close(proceed) }) }
	observed := make(chan drainContextOutcome, 1)

	h := nethttp.HandlerFunc(func(w nethttp.ResponseWriter, r *nethttp.Request) {
		entered <- struct{}{}
		<-proceed
		dctx, cancel := DrainContext(r.Context())
		defer cancel()
		outcome := drainContextOutcome{}
		select {
		case <-dctx.Done():
			outcome.done = true
			outcome.cause = context.Cause(dctx)
		default:
		}
		observed <- outcome
		w.WriteHeader(nethttp.StatusOK)
	})
	logger, _ := newRecordingLogger()
	l, addr := startTestEndpoint(t, testListener("public"), h, logger)
	t.Cleanup(release)

	go func() { _ = get("http://" + addr + "/") }()
	waitFor(t, entered, "the request to reach the handler")
	if err := l.stop(context.Background()); err != nil {
		t.Fatalf("stop: %v", err)
	}
	release()
	if err := l.close(context.Background()); err != nil {
		t.Fatalf("the drain of a handler deriving its context after the drain began failed: %v", err)
	}
	outcome := waitDrainContextOutcome(t, observed)
	if !outcome.done {
		t.Fatal("a drain context taken after the drain began was not cancelled at once")
	}
	if !errors.Is(outcome.cause, ErrDraining) {
		t.Errorf("context.Cause of the drain context taken after the drain began is %v, want ErrDraining",
			outcome.cause)
	}
}

// TestDrainContextFollowsTheRequestContextWhenTheClientGoesAway pins that a derived drain
// context ends with a cause other than ErrDraining when the client disconnects and the request
// context is cancelled.
func TestDrainContextFollowsTheRequestContextWhenTheClientGoesAway(t *testing.T) {
	entered := make(chan struct{}, 1)
	observed := make(chan drainContextOutcome, 1)
	h := nethttp.HandlerFunc(func(_ nethttp.ResponseWriter, r *nethttp.Request) {
		dctx, cancel := DrainContext(r.Context())
		defer cancel()
		entered <- struct{}{}
		select {
		case <-dctx.Done():
			observed <- drainContextOutcome{done: true, cause: context.Cause(dctx)}
		case <-time.After(waitDeadline()):
			observed <- drainContextOutcome{}
		}
	})
	logger, _ := newRecordingLogger()
	_, addr := startTestEndpoint(t, testListener("public"), h, logger)

	conn, err := net.DialTimeout("tcp", addr, waitDeadline())
	if err != nil {
		t.Fatalf("dialling the endpoint: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if _, err := fmt.Fprintf(conn, "GET / HTTP/1.1\r\nHost: %s\r\n\r\n", addr); err != nil {
		t.Fatalf("writing the request: %v", err)
	}
	waitFor(t, entered, "the request to reach the handler")
	_ = conn.Close()

	outcome := waitDrainContextOutcome(t, observed)
	if !outcome.done {
		t.Fatal("the derived drain context did not end when the client went away")
	}
	if errors.Is(outcome.cause, ErrDraining) {
		t.Error("a client that went away ended the derived drain context with ErrDraining")
	}
	if outcome.cause == nil {
		t.Error("the derived drain context ended with a nil cause when the client went away")
	}
}

type drainContextValueKey struct{}

// TestDrainContextOnAContextWithoutDrainingEndsOnlyWithItsCancelFunc pins the plain-context
// case: the derived context keeps the parent's values and is neither cancelled nor given a
// cause until its CancelFunc is called, which cancels it with context.Canceled.
func TestDrainContextOnAContextWithoutDrainingEndsOnlyWithItsCancelFunc(t *testing.T) {
	parent := context.WithValue(context.Background(), drainContextValueKey{}, "value")
	dctx, cancel := DrainContext(parent)
	defer cancel()
	select {
	case <-dctx.Done():
		t.Fatal("DrainContext on a context with no draining signal ended before its CancelFunc was called")
	default:
	}
	if got := dctx.Value(drainContextValueKey{}); got != "value" {
		t.Errorf("the derived context carries value %v, want the parent's value", got)
	}
	if cause := context.Cause(dctx); cause != nil {
		t.Errorf("the derived context already has cause %v before ending", cause)
	}
	cancel()
	select {
	case <-dctx.Done():
	default:
		t.Fatal("the derived context did not end after its CancelFunc was called")
	}
	if cause := context.Cause(dctx); !errors.Is(cause, context.Canceled) {
		t.Errorf("the CancelFunc cancelled the derived context with cause %v, want context.Canceled", cause)
	}
}

// TestDrainContextFollowsTheParentContextsCause pins that when ctx ends first, the derived
// context carries ctx's own cause rather than ErrDraining.
func TestDrainContextFollowsTheParentContextsCause(t *testing.T) {
	parentStopped := errors.New("the request stopped")
	parent, cancelParent := context.WithCancelCause(context.Background())
	dctx, cancel := DrainContext(parent)
	defer cancel()
	cancelParent(parentStopped)
	select {
	case <-dctx.Done():
	case <-time.After(waitDeadline()):
		t.Fatal("the derived context did not end when its parent ended")
	}
	if cause := context.Cause(dctx); !errors.Is(cause, parentStopped) {
		t.Errorf("the derived context ended with cause %v, want the parent's cause %v", cause, parentStopped)
	}
}

// TestDrainContextReleasesItsWatcherGoroutine pins that the goroutine watching the draining
// signal exits when the CancelFunc is called, when the parent context ends, and when the
// drain begins.
func TestDrainContextReleasesItsWatcherGoroutine(t *testing.T) {
	t.Run("cancel", func(t *testing.T) {
		draining := make(chan struct{})
		dctx, cancel, done := drainContext(withDraining(context.Background(), draining))
		select {
		case <-done:
			t.Fatal("the watcher was reported done while its draining signal was still open")
		default:
		}
		cancel()
		waitFor(t, done, "the watcher goroutine to exit after the CancelFunc was called")
		select {
		case <-dctx.Done():
		default:
			t.Fatal("the derived context did not end when the CancelFunc was called")
		}
		if cause := context.Cause(dctx); !errors.Is(cause, context.Canceled) {
			t.Errorf("the CancelFunc ended the derived context with cause %v, want context.Canceled", cause)
		}
	})
	t.Run("parent ends", func(t *testing.T) {
		draining := make(chan struct{})
		parentStopped := errors.New("the request ended")
		parent, cancelParent := context.WithCancelCause(context.Background())
		dctx, cancel, done := drainContext(withDraining(parent, draining))
		defer cancel()
		select {
		case <-done:
			t.Fatal("the watcher was reported done while neither the parent nor the drain had ended")
		default:
		}
		cancelParent(parentStopped)
		waitFor(t, done, "the watcher goroutine to exit after the parent context ended")
		if cause := context.Cause(dctx); !errors.Is(cause, parentStopped) {
			t.Errorf("the parent ended the derived context with cause %v, want %v", cause, parentStopped)
		}
	})
	t.Run("drain begins", func(t *testing.T) {
		draining := make(chan struct{})
		dctx, cancel, done := drainContext(withDraining(context.Background(), draining))
		defer cancel()
		select {
		case <-done:
			t.Fatal("the watcher was reported done before the drain began")
		default:
		}
		close(draining)
		waitFor(t, done, "the watcher goroutine to exit after the drain began")
		if cause := context.Cause(dctx); !errors.Is(cause, ErrDraining) {
			t.Errorf("the drain ended the derived context with cause %v, want ErrDraining", cause)
		}
	})
}

// TestAHandlerReturningTheDrainCauseIsAnsweredByTheOperationDeclaration pins the answer a
// handler gets when it returns context.Cause of its drain context during a real drain: 503
// when the operation declares 503, and 500 otherwise, directly or wrapped.
func TestAHandlerReturningTheDrainCauseIsAnsweredByTheOperationDeclaration(t *testing.T) {
	cases := []struct {
		name     string
		path     string
		declared bool
		wrap     bool
		want     int
	}{
		{name: "declared", path: "/declared", declared: true, want: nethttp.StatusServiceUnavailable},
		{name: "declared wrapped", path: "/declared-wrapped", declared: true, wrap: true, want: nethttp.StatusServiceUnavailable},
		{name: "undeclared", path: "/undeclared", want: nethttp.StatusInternalServerError},
		{name: "undeclared wrapped", path: "/undeclared-wrapped", wrap: true, want: nethttp.StatusInternalServerError},
	}

	logger, records := newRecordingLogger()
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	entered := make(chan struct{}, len(cases))
	release := make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }

	for _, tc := range cases {
		responses := Failures([]Response{{Status: nethttp.StatusNoContent, Description: "No content"}})
		if tc.declared {
			responses = Failures(responses, ProblemResponse(nethttp.StatusServiceUnavailable, "Draining"))
		}
		wrap := tc.wrap
		operation := NewOperation[struct{}, struct{}](
			"the.module.drain", nethttp.MethodGet, tc.path, "", "", nil, responses,
		)
		engine.Handle(nethttp.MethodGet, tc.path, operation.Handle(func(ctx context.Context, _ struct{}) (struct{}, error) {
			dctx, cancel := DrainContext(ctx)
			defer cancel()
			entered <- struct{}{}
			select {
			case <-dctx.Done():
				cause := context.Cause(dctx)
				if wrap {
					return struct{}{}, fmt.Errorf("the handler stopped: %w", cause)
				}
				return struct{}{}, cause
			case <-release:
				return struct{}{}, errors.New("the test released the handler before the drain began")
			}
		}))
	}

	s := testListener("public")
	s.drainTimeout = coretest.Scale(2 * time.Second)
	l, addr := startTestEndpoint(t, s, injectContext(engine, logger, nil, nil, nil), logger)
	t.Cleanup(unblock)

	type answer struct {
		path   string
		status int
		err    error
	}
	answers := make(chan answer, len(cases))
	for _, tc := range cases {
		path := tc.path
		go func() {
			got, err := getResponse(context.Background(), addr, path)
			if err != nil {
				answers <- answer{path: path, err: err}
				return
			}
			answers <- answer{path: path, status: got.status}
		}()
	}
	for range cases {
		waitFor(t, entered, "a request to reach its drain-aware handler")
	}
	if err := l.stop(context.Background()); err != nil {
		t.Fatalf("stop: %v", err)
	}
	if err := l.close(context.Background()); err != nil {
		t.Fatalf("the drain of operations whose handlers returned the drain cause failed: %v", err)
	}

	wantByPath := make(map[string]int, len(cases))
	for _, tc := range cases {
		wantByPath[tc.path] = tc.want
	}
	seen := make(map[string]bool, len(cases))
	for i := 0; i < len(cases); i++ {
		var got answer
		limit := waitDeadline()
		select {
		case got = <-answers:
		case <-time.After(limit):
			t.Fatalf("timed out after %s waiting for a response from a handler that returned the drain cause", limit)
		}
		if got.err != nil {
			t.Errorf("request to %s failed without a response: %v", got.path, got.err)
			continue
		}
		seen[got.path] = true
		if want := wantByPath[got.path]; got.status != want {
			t.Errorf("a handler returning the drain cause on %s was answered %d, want %d", got.path, got.status, want)
		}
	}
	for _, tc := range cases {
		if !seen[tc.path] {
			t.Errorf("no response arrived for %s", tc.path)
		}
	}

	debug := records.at(slog.LevelDebug)
	if len(debug) != 2 {
		t.Errorf("the 503 drain-cause requests wrote %d Debug records, want one each: %v", len(debug), debug)
	}
	for _, line := range debug {
		mustContain(t, line, returnedDrainingDebugMessage, "the declared drain-cause record's message")
		mustContain(t, line, "status=503", "the declared drain-cause record's status")
		mustContain(t, line, "operation=the.module.drain", "the declared drain-cause record's operation")
	}
	if written := records.at(slog.LevelWarn); len(written) != 0 {
		t.Errorf("the drain-cause requests wrote %d Warn records, want none: %v", len(written), written)
	}
	errorRecords := records.at(slog.LevelError)
	if len(errorRecords) != 2 {
		t.Errorf("the 500 drain-cause requests wrote %d Error records, want one each: %v", len(errorRecords), errorRecords)
	}
	for _, line := range errorRecords {
		mustContain(t, line, returnedFailureErrorMessage, "the undeclared drain-cause record's message")
		mustContain(t, line, "status=500", "the undeclared drain-cause record's status")
		mustContain(t, line, "operation=the.module.drain", "the undeclared drain-cause record's operation")
	}
}
