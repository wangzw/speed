package http

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	nethttp "net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/core/coretest"
)

func startTestEndpoint(t *testing.T, s listenerSettings, h nethttp.Handler, logger *slog.Logger) (*listener, string) {
	t.Helper()
	l := &listener{}
	if err := l.start(s, h, logger); err != nil {
		t.Fatalf("binding endpoint %q: %v", s.name, err)
	}
	t.Cleanup(func() { _ = l.close(context.Background()) })
	addr := l.addr()
	if addr == nil {
		t.Fatal("the endpoint bound without an address to connect to")
	}
	return l, addr.String()
}

func get(url string) error {
	req, err := nethttp.NewRequestWithContext(context.Background(), nethttp.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := nethttp.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return nil
}

// TestBindFailureIsStartupFailure pins the synchronous half of Serve: an address that cannot be
// bound comes back from the callback, so the startup ends there.
func TestBindFailureIsStartupFailure(t *testing.T) {
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("taking a port to collide with: %v", err)
	}
	defer taken.Close()

	s := testListener("public")
	s.address = taken.Addr().String()
	logger, _ := newRecordingLogger()

	var l listener
	err = l.start(s, nethttp.NotFoundHandler(), logger)
	if !errors.Is(err, ErrListen) {
		t.Fatalf("binding a taken address did not report ErrListen: %v", err)
	}
	mustContain(t, err.Error(), s.address, "the address that could not be bound")
	mustContain(t, err.Error(), `"public"`, "the endpoint that could not bind")
	if l.isAccepting() {
		t.Error("an endpoint that failed to bind reports that it is accepting requests")
	}
}

// TestBindFailureKeepsTheUnderlyingNetError pins the wrapping: %w all the way down, so a caller can
// still reach syscall.EADDRINUSE through the sentinel.
func TestBindFailureKeepsTheUnderlyingNetError(t *testing.T) {
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("taking a port to collide with: %v", err)
	}
	defer taken.Close()

	s := testListener("public")
	s.address = taken.Addr().String()
	logger, _ := newRecordingLogger()

	var l listener
	err = l.start(s, nethttp.NotFoundHandler(), logger)
	var opErr *net.OpError
	if !errors.As(err, &opErr) {
		t.Fatalf("the net error chain did not survive the wrapping: %v", err)
	}
	if opErr.Op != "listen" {
		t.Errorf("the underlying error is about %q, not about listening", opErr.Op)
	}
}

// TestTLSCertFailureIsSynchronous pins where a certificate is loaded.
func TestTLSCertFailureIsSynchronous(t *testing.T) {
	dir := t.TempDir()
	s := testListener("public")
	s.tlsCertFile = filepath.Join(dir, "absent.pem")
	s.tlsKeyFile = filepath.Join(dir, "absent-key.pem")
	logger, _ := newRecordingLogger()

	var l listener
	err := l.start(s, nethttp.NotFoundHandler(), logger)
	if !errors.Is(err, ErrListen) {
		t.Fatalf("a certificate that cannot be loaded did not fail the callback: %v", err)
	}
	mustContain(t, err.Error(), s.tlsCertFile, "the certificate path that could not be read")
	if l.isAccepting() {
		t.Error("an endpoint whose certificate failed to load reports that it is accepting requests")
	}
}

// TestCertificateFailureIsAListenFailure pins how the failure is classified.
func TestCertificateFailureIsAListenFailure(t *testing.T) {
	dir := t.TempDir()
	s := testListener("public")
	s.tlsCertFile = filepath.Join(dir, "absent.pem")
	s.tlsKeyFile = filepath.Join(dir, "absent-key.pem")
	logger, _ := newRecordingLogger()

	var l listener
	err := l.start(s, nethttp.NotFoundHandler(), logger)
	if !errors.Is(err, ErrListen) {
		t.Fatalf("a certificate that cannot be loaded was not reported as ErrListen: %v", err)
	}
	mustContain(t, err.Error(), s.tlsCertFile, "the certificate path")
	mustContain(t, err.Error(), s.tlsKeyFile, "the key path")
	mustContain(t, err.Error(), `"public"`, "the endpoint that did not come up")

	others := []struct {
		name     string
		sentinel error
	}{
		{"ErrUnknownEndpoint", ErrUnknownEndpoint},
		{"ErrRouteConflict", ErrRouteConflict},
		{"ErrMiddlewareCycle", ErrMiddlewareCycle},
		{"ErrInvalidSpec", ErrInvalidSpec},
		{"ErrDrainTimeout", ErrDrainTimeout},
	}
	for _, other := range others {
		if errors.Is(err, other.sentinel) {
			t.Errorf("a certificate failure also matches %s; it is a bind failure and "+
				"nothing else", other.name)
		}
	}
}

// TestStopClosesListenerSynchronously is the first of an endpoint's two steps: when stop returns,
// the endpoint has already stopped accepting and a new connection is refused.
func TestStopClosesListenerSynchronously(t *testing.T) {
	gate := newGateHandler(t)
	logger, _ := newRecordingLogger()
	l, addr := startTestEndpoint(t, testListener("public"), gate, logger)

	inFlight := make(chan error, 1)
	go func() { inFlight <- get("http://" + addr + "/") }()
	waitFor(t, gate.entered, "the request to reach the handler")

	// stop is called with a deadline of its own: an implementation that drained inside stop would otherwise park here until the whole binary times out, and this assertion tells the two shapes apart.
	stopped := make(chan error, 1)
	go func() { stopped <- l.stop(context.Background()) }()
	select {
	case err := <-stopped:
		if err != nil {
			t.Fatalf("Stop: %v", err)
		}
	case <-time.After(waitDeadline()):
		t.Fatal("stop did not return while a request was in flight; waiting for the drain " +
			"belongs to close, or the module's other endpoints go on accepting meanwhile")
	}

	if l.isAccepting() {
		t.Error("the endpoint still reports that it is accepting requests after Stop returned")
	}
	conn, err := net.DialTimeout("tcp", addr, waitDeadline())
	if err == nil {
		conn.Close()
		t.Error("a new connection was accepted after Stop returned, so the socket outlived the promise")
	}
	select {
	case <-gate.finished:
		t.Error("stop cut off a request that was in flight; the drain lets it finish")
	default:
	}

	gate.letGo()
	if err := <-inFlight; err != nil {
		t.Errorf("the in-flight request did not finish cleanly: %v", err)
	}
}

// TestCloseWaitsForDrain is the second step, and the two tests only tell the steps apart together.
func TestCloseWaitsForDrain(t *testing.T) {
	gate := newGateHandler(t)
	logger, _ := newRecordingLogger()
	l, addr := startTestEndpoint(t, testListener("public"), gate, logger)

	inFlight := make(chan error, 1)
	go func() { inFlight <- get("http://" + addr + "/") }()
	waitFor(t, gate.entered, "the request to reach the handler")

	if err := l.stop(context.Background()); err != nil {
		t.Fatalf("Stop: %v", err)
	}

	closed := make(chan error, 1)
	go func() { closed <- l.close(context.Background()) }()
	select {
	case err := <-closed:
		t.Fatalf("Close returned while a request was still in flight: %v", err)
	case <-time.After(100 * time.Millisecond):
	}

	gate.letGo()
	select {
	case err := <-closed:
		if err != nil {
			t.Errorf("Close reported a failure on a clean drain: %v", err)
		}
	case <-time.After(waitDeadline()):
		t.Fatal("Close did not return after the in-flight request finished")
	}
	if err := <-inFlight; err != nil {
		t.Errorf("the in-flight request did not finish cleanly: %v", err)
	}
}

// TestDrainTimeoutCutsInflight pins the end of the drain budget: the failure is reported, and the
// connections it was waiting for are really cut.
func TestDrainTimeoutCutsInflight(t *testing.T) {
	gate := newGateHandler(t)
	logger, _ := newRecordingLogger()
	s := testListener("public")
	s.drainTimeout = 100 * time.Millisecond
	l, addr := startTestEndpoint(t, s, gate, logger)

	inFlight := make(chan error, 1)
	go func() { inFlight <- get("http://" + addr + "/") }()
	waitFor(t, gate.entered, "the request to reach the handler")

	if err := l.stop(context.Background()); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	err := l.close(context.Background())
	if !errors.Is(err, ErrDrainTimeout) {
		t.Fatalf("a drain that ran out of time did not report ErrDrainTimeout: %v", err)
	}
	mustContain(t, err.Error(), `"public"`, "the endpoint that did not drain")
	mustContain(t, err.Error(), s.drainTimeout.String(), "the timeout that expired")

	select {
	case clientErr := <-inFlight:
		if clientErr == nil {
			t.Error("the client got a complete response, so the connection was not cut")
		}
	case <-time.After(waitDeadline()):
		t.Fatal("the client was left hanging, so the connection was not cut")
	}
}

type failingListener struct {
	err    error
	closed chan struct{}
}

func (f *failingListener) Accept() (net.Conn, error) { return nil, f.err }
func (f *failingListener) Addr() net.Addr            { return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)} }

func (f *failingListener) Close() error {
	select {
	case <-f.closed:
	default:
		close(f.closed)
	}
	return nil
}

// TestAcceptLoopAnomalyFlipsAccepting pins that the process stays up, the endpoint
// stops claiming it accepts requests, and the event is written down.
func TestAcceptLoopAnomalyFlipsAccepting(t *testing.T) {
	logger, records := newRecordingLogger()
	broken := &failingListener{err: errors.New("the socket is beyond repair"), closed: make(chan struct{})}
	l := &listener{listen: func(string, string) (net.Listener, error) { return broken, nil }}

	if err := l.start(testListener("public"), nethttp.NotFoundHandler(), logger); err != nil {
		t.Fatalf("the bind itself failed, so the accept loop never ran: %v", err)
	}
	t.Cleanup(func() { _ = l.close(context.Background()) })

	waitUntil(t, "the endpoint to stop reporting that it accepts requests", func() bool {
		return !l.isAccepting()
	})
	waitUntil(t, "the anomalous exit to be written down", func() bool {
		return len(records.at(slog.LevelError)) > 0
	})

	written := strings.Join(records.at(slog.LevelError), "\n")
	mustContain(t, written, "public", "the endpoint whose accept loop exited")
	mustContain(t, written, "beyond repair", "what the accept loop came back with")
}

// blockingErrorHandler holds the first error-level record inside Handle until released, so
// a test can observe what the rest of the module does while that record is still being
// written. Other records go straight to the recording handler.
type blockingErrorHandler struct {
	inner   *recordingHandler
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (h *blockingErrorHandler) Enabled(context.Context, slog.Level) bool { return true }

func (h *blockingErrorHandler) Handle(ctx context.Context, r slog.Record) error {
	if r.Level >= slog.LevelError {
		h.once.Do(func() { close(h.entered) })
		<-h.release
	}
	return h.inner.Handle(ctx, r)
}

func (h *blockingErrorHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *blockingErrorHandler) WithGroup(string) slog.Handler      { return h }

// TestListenAddrDoesNotWaitForTheAcceptExitRecord pins that the abnormal-exit record is
// written outside the listener mutex: a log handler blocked inside Handle must not keep
// ListenAddr from returning the bound address.
func TestListenAddrDoesNotWaitForTheAcceptExitRecord(t *testing.T) {
	records := &recordingHandler{}
	handler := &blockingErrorHandler{
		inner:   records,
		entered: make(chan struct{}),
		release: make(chan struct{}),
	}
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(handler.release) }) }
	broken := &failingListener{err: errors.New("the socket is beyond repair"), closed: make(chan struct{})}
	l := &listener{listen: func(string, string) (net.Listener, error) { return broken, nil }}
	if err := l.start(testListener("public"), nethttp.NotFoundHandler(), slog.New(handler)); err != nil {
		t.Fatalf("binding the listener: %v", err)
	}
	t.Cleanup(func() {
		unblock()
		_ = l.close(context.Background())
	})
	waitFor(t, handler.entered, "the abnormal-exit record to reach its handler")
	attrs, found := records.first(listeningMsg)
	if !found {
		t.Fatalf("binding the listener wrote no %q record", listeningMsg)
	}

	type outcome struct {
		addr string
		err  error
	}
	result := make(chan outcome, 1)
	go func() {
		addr, err := l.listenAddr("public")
		result <- outcome{addr: addr, err: err}
	}()
	limit := coretest.Scale(2 * time.Second)
	select {
	case got := <-result:
		if got.err != nil {
			t.Errorf("ListenAddr while the abnormal-exit record was being written returned %v", got.err)
		} else if got.addr != attrs["address"] {
			t.Errorf("ListenAddr while the abnormal-exit record was being written returned %q, want %q",
				got.addr, attrs["address"])
		}
	case <-time.After(limit):
		t.Fatalf("ListenAddr did not return within %s while the abnormal-exit record's handler was blocked",
			limit)
	}
}

// TestNormalStopIsNotAnAnomalousExit is the other half of the same classification: a shutdown this
// module caused says nothing.
func TestNormalStopIsNotAnAnomalousExit(t *testing.T) {
	logger, records := newRecordingLogger()
	l, _ := startTestEndpoint(t, testListener("public"), nethttp.NotFoundHandler(), logger)

	if err := l.stop(context.Background()); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if err := l.close(context.Background()); err != nil {
		t.Fatalf("Close: %v", err)
	}
	// The accept loop returns on its own goroutine, and its done signal is what says the goroutine is over, so the absence below is observed after the last moment a record could be written rather than after an interval.
	waitFor(t, l.acceptDone, "the accept loop to return")

	if written := records.at(slog.LevelError); len(written) > 0 {
		t.Errorf("a clean stop was reported as an anomalous exit: %s", strings.Join(written, "\n"))
	}
}

// TestStopToleratesNeverBound pins the rollback path: a startup that fails part-way stops and
// closes every constructed instance, including the endpoints that never got as far as binding.
func TestStopToleratesNeverBound(t *testing.T) {
	var l listener
	if err := l.stop(context.Background()); err != nil {
		t.Errorf("Stop on an endpoint that never bound: %v", err)
	}
	if err := l.close(context.Background()); err != nil {
		t.Errorf("Close on an endpoint that never bound: %v", err)
	}
	if l.isAccepting() {
		t.Error("an endpoint that never bound reports that it is accepting requests")
	}
}

// TestStopIsIdempotent pins the repeated call.
func TestStopIsIdempotent(t *testing.T) {
	logger, _ := newRecordingLogger()
	l, _ := startTestEndpoint(t, testListener("public"), nethttp.NotFoundHandler(), logger)

	if err := l.stop(context.Background()); err != nil {
		t.Fatalf("the first Stop: %v", err)
	}
	if err := l.stop(context.Background()); err != nil {
		t.Errorf("the second Stop: %v", err)
	}
	if err := l.close(context.Background()); err != nil {
		t.Errorf("Close after two Stops: %v", err)
	}
}

// TestCloseWithoutStop pins the path a host driving the stages by hand takes.
func TestCloseWithoutStop(t *testing.T) {
	logger, _ := newRecordingLogger()
	l, addr := startTestEndpoint(t, testListener("public"), nethttp.NotFoundHandler(), logger)

	if err := l.close(context.Background()); err != nil {
		t.Fatalf("Close without a preceding Stop: %v", err)
	}
	if l.isAccepting() {
		t.Error("the endpoint still reports that it is accepting requests after Close")
	}
	conn, err := net.DialTimeout("tcp", addr, waitDeadline())
	if err == nil {
		conn.Close()
		t.Error("the socket was still open after Close")
	}
}

// TestDoubleCloseOfTheSocketIsNotAFailure pins the wrapper the socket is behind.
func TestDoubleCloseOfTheSocketIsNotAFailure(t *testing.T) {
	inner, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("opening a socket: %v", err)
	}
	once := &onceCloser{Listener: inner}

	if err := once.Close(); err != nil {
		t.Fatalf("the first close: %v", err)
	}
	if err := once.Close(); err != nil {
		t.Errorf("the second close reported %v, and a clean shutdown would carry it as a failure", err)
	}
}

// TestDrainsOfSeveralEndpointsRunTogether pins where the drain is started, which no single-endpoint
// assertion above can reach.
func TestDrainsOfSeveralEndpointsRunTogether(t *testing.T) {
	const budget = 300 * time.Millisecond
	const endpoints = 3

	gate := newGateHandler(t)
	logger, _ := newRecordingLogger()

	bound := make([]*listener, 0, endpoints)
	for i := range endpoints {
		s := testListener(fmt.Sprintf("endpoint-%d", i))
		s.drainTimeout = budget
		l, addr := startTestEndpoint(t, s, gate, logger)
		bound = append(bound, l)
		go func() { _ = get("http://" + addr + "/") }()
	}
	for range endpoints {
		waitFor(t, gate.entered, "a request to reach the handler")
	}

	starts := make([]chan time.Time, endpoints)
	ends := make([]chan time.Time, endpoints)
	for i, l := range bound {
		start, end := make(chan time.Time, 1), make(chan time.Time, 1)
		starts[i], ends[i] = start, end
		go func(l *listener, start, end chan<- time.Time) {
			<-l.drainBegan
			start <- time.Now()
			<-l.drained
			end <- time.Now()
		}(l, start, end)
	}

	for _, l := range bound {
		if err := l.stop(context.Background()); err != nil {
			t.Fatalf("Stop: %v", err)
		}
	}

	began, ended := make([]time.Time, 0, endpoints), make([]time.Time, 0, endpoints)
	limit := waitDeadline()
	for i := range bound {
		select {
		case at := <-ends[i]:
			ended = append(ended, at)
		case <-time.After(limit):
			t.Fatalf("the drain of endpoint-%d had not finished within %s of the endpoint "+
				"stopping, with no close called: each drain has to run from the moment its own "+
				"socket closed, not start when the caller waits", i, limit)
		}
		select {
		case at := <-starts[i]:
			began = append(began, at)
		case <-time.After(limit):
			t.Fatalf("the drain of endpoint-%d never began", i)
		}
	}

	lastBegan, earliestEnd := began[0], ended[0]
	for _, at := range began {
		if at.After(lastBegan) {
			lastBegan = at
		}
	}
	for _, at := range ended {
		if at.Before(earliestEnd) {
			earliestEnd = at
		}
	}
	if !lastBegan.Before(earliestEnd) {
		t.Errorf("the last drain began at %v and the first ended at %v: the drains ran one after "+
			"another, so a shutdown costs the sum of the budgets rather than the longest",
			lastBegan, earliestEnd)
	}

	for i, l := range bound {
		name := fmt.Sprintf("endpoint-%d", i)
		err := l.close(context.Background())
		if !errors.Is(err, ErrDrainTimeout) {
			t.Fatalf("the drain of %s ran out of time without reporting ErrDrainTimeout: %v", name, err)
		}
		mustContain(t, err.Error(), `"`+name+`"`, "the endpoint whose drain ran out of time")
	}
}

// TestTheServersOwnRecordsGoToTheModulesLogger pins what net/http writes for itself reaching the
// destinations this module's logger is configured with.
func TestTheServersOwnRecordsGoToTheModulesLogger(t *testing.T) {
	logger, records := newRecordingLogger()
	l, _ := startTestEndpoint(t, testListener("public"), nethttp.NotFoundHandler(), logger)

	if l.server == nil || l.server.ErrorLog == nil {
		t.Fatal("the listener's server was given no log of its own, so what net/http writes for " +
			"itself goes to the process default instead of the configured destinations")
	}
	l.server.ErrorLog.Print("net/http writing for itself")

	written := records.at(slog.LevelError)
	if len(written) != 1 {
		t.Fatalf("the server's own record produced %d entries on this module's logger, want one: %v",
			len(written), written)
	}
	mustContain(t, written[0], "net/http writing for itself", "the text net/http wrote")
}

func assertDispatchRefused(t *testing.T, l *listener) {
	t.Helper()
	w := newSpyWriter()
	err := l.dispatch(w, httptest.NewRequest(nethttp.MethodGet, "/", nil))
	if !errors.Is(err, ErrNotAccepting) {
		t.Fatalf("dispatch returned %v, want ErrNotAccepting", err)
	}
	if w.wroteHeader || len(w.body) != 0 {
		t.Errorf("a refused dispatch wrote to the writer: status %d, body %q", w.status, w.body)
	}
	if header := w.Header(); len(header) != 0 {
		t.Errorf("a refused dispatch wrote headers: %v", header)
	}
}

// TestDispatchBeforeTheListenerIsBoundIsRefused checks that a listener that never served
// refuses dispatch with ErrNotAccepting and leaves the writer untouched.
func TestDispatchBeforeTheListenerIsBoundIsRefused(t *testing.T) {
	var l listener
	assertDispatchRefused(t, &l)
}

// TestDispatchAfterStopIsRefused checks that a stopped listener refuses dispatch with
// ErrNotAccepting and leaves the writer untouched.
func TestDispatchAfterStopIsRefused(t *testing.T) {
	logger, _ := newRecordingLogger()
	l, _ := startTestEndpoint(t, testListener("public"), nethttp.NotFoundHandler(), logger)

	if err := l.stop(context.Background()); err != nil {
		t.Fatalf("stop: %v", err)
	}
	assertDispatchRefused(t, l)
}

// TestDispatchAfterTheAcceptLoopExitedOnItsOwnIsRefused checks that a listener whose accept
// loop failed refuses dispatch once it no longer reports that it accepts requests.
func TestDispatchAfterTheAcceptLoopExitedOnItsOwnIsRefused(t *testing.T) {
	logger, _ := newRecordingLogger()
	broken := &failingListener{err: errors.New("the socket is beyond repair"), closed: make(chan struct{})}
	l := &listener{listen: func(string, string) (net.Listener, error) { return broken, nil }}
	if err := l.start(testListener("public"), nethttp.NotFoundHandler(), logger); err != nil {
		t.Fatalf("binding the listener: %v", err)
	}
	t.Cleanup(func() { _ = l.close(context.Background()) })

	waitUntil(t, "the listener to stop accepting requests", func() bool { return !l.isAccepting() })
	assertDispatchRefused(t, l)
}

// TestDispatchWhileTheListenerIsStoppingIsRefused checks that a dispatch arriving while the
// listener is draining is refused rather than added to the count the drain waits on.
func TestDispatchWhileTheListenerIsStoppingIsRefused(t *testing.T) {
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
	assertDispatchRefused(t, l)

	gate.letGo()
	if err := <-served; err != nil {
		t.Errorf("the admitted dispatch returned %v", err)
	}
	if err := l.close(context.Background()); err != nil {
		t.Errorf("close: %v", err)
	}
}

// TestADispatchSeesTheListenersDrainingChannel checks that a dispatched request carries this
// listener's Draining signal, which closes when Stop begins, and leaves the count at zero
// once it returns.
func TestADispatchSeesTheListenersDrainingChannel(t *testing.T) {
	seen := make(chan (<-chan struct{}), 1)
	h := nethttp.HandlerFunc(func(w nethttp.ResponseWriter, r *nethttp.Request) {
		seen <- Draining(r.Context())
		w.WriteHeader(nethttp.StatusNoContent)
	})
	logger, _ := newRecordingLogger()
	l, _ := startTestEndpoint(t, testListener("public"), h, logger)

	if err := l.dispatch(newSpyWriter(), httptest.NewRequest(nethttp.MethodGet, "/", nil)); err != nil {
		t.Fatalf("dispatch: %v", err)
	}
	got := <-seen
	if got == nil {
		t.Fatal("the dispatched request carries no draining channel")
	}
	l.mu.Lock()
	want := l.draining
	l.mu.Unlock()
	if got != want {
		t.Errorf("the dispatched request carries a draining channel that is not this listener's")
	}
	select {
	case <-got:
		t.Fatal("the draining channel was closed before Stop")
	default:
	}
	select {
	case <-l.handlers.idle():
	default:
		t.Error("the in-flight count was not zero after the dispatch returned")
	}

	if err := l.stop(context.Background()); err != nil {
		t.Fatalf("stop: %v", err)
	}
	select {
	case <-got:
	case <-time.After(waitDeadline()):
		t.Fatal("the draining channel did not close when Stop began")
	}
}

// TestDispatchRacingStopIsAdmittedOrRefused checks that an admitted dispatch holds the drain
// open until its handler returns: a dispatch admitted without being counted would let the
// drain finish while its handler still runs.
func TestDispatchRacingStopIsAdmittedOrRefused(t *testing.T) {
	const (
		rounds      = 30
		dispatchers = 8
	)

	for round := range rounds {
		release := make(chan struct{})
		letGo := func() {
			select {
			case <-release:
			default:
				close(release)
			}
		}
		t.Cleanup(letGo)
		entered := make(chan struct{}, dispatchers)
		h := nethttp.HandlerFunc(func(w nethttp.ResponseWriter, _ *nethttp.Request) {
			entered <- struct{}{}
			<-release
			w.WriteHeader(nethttp.StatusNoContent)
		})
		logger, _ := newRecordingLogger()
		l, _ := startTestEndpoint(t, testListener("public"), h, logger)

		var admitted, refused int32
		var wg sync.WaitGroup
		for range dispatchers {
			wg.Add(1)
			go func() {
				defer wg.Done()
				err := l.dispatch(newSpyWriter(), httptest.NewRequest(nethttp.MethodGet, "/", nil))
				switch {
				case err == nil:
					atomic.AddInt32(&admitted, 1)
				case errors.Is(err, ErrNotAccepting):
					atomic.AddInt32(&refused, 1)
				default:
					t.Errorf("round %d: dispatch returned %v", round, err)
				}
			}()
		}
		// Let a dispatch reach the listener before Stop does, so a round exercises the window
		// in which a dispatch can already be admitted rather than only refusals.
		runtime.Gosched()
		if err := l.stop(context.Background()); err != nil {
			t.Fatalf("round %d: stop: %v", round, err)
		}

		allDone := make(chan struct{})
		go func() {
			wg.Wait()
			close(allDone)
		}()

		observed := false
		select {
		case <-entered:
			observed = true
		case <-allDone:
		case <-time.After(waitDeadline()):
			t.Fatalf("round %d: no dispatch was admitted and none came back", round)
		}
		if observed {
			// At least one admitted handler is running and blocked, so the drain must not
			// complete until it is released.
			select {
			case <-l.drained:
				t.Errorf("round %d: the drain completed while an admitted dispatch's handler "+
					"was still running", round)
			case <-time.After(coretest.Scale(20 * time.Millisecond)):
			}
		}

		letGo()
		<-allDone
		select {
		case <-l.drained:
		case <-time.After(waitDeadline()):
			t.Fatalf("round %d: the drain did not finish after the admitted handlers were released",
				round)
		}
		select {
		case <-l.handlers.idle():
		default:
			t.Errorf("round %d: the in-flight count did not return to zero", round)
		}
		if admitted+refused != dispatchers {
			t.Errorf("round %d: %d admitted and %d refused do not add up to %d",
				round, admitted, refused, dispatchers)
		}
	}
}

// TestADispatchWhoseHandlerPanicsLeavesTheCountBalanced checks that a panic out of a
// dispatched handler still leaves no request counted in flight, so the drain does not wait on
// a request that has failed.
func TestADispatchWhoseHandlerPanicsLeavesTheCountBalanced(t *testing.T) {
	h := nethttp.HandlerFunc(func(nethttp.ResponseWriter, *nethttp.Request) {
		panic("the handler failed")
	})
	logger, _ := newRecordingLogger()
	l, _ := startTestEndpoint(t, testListener("public"), h, logger)

	func() {
		defer func() {
			if recover() == nil {
				t.Error("a dispatched handler's panic did not reach the caller of dispatch")
			}
		}()
		_ = l.dispatch(newSpyWriter(), httptest.NewRequest(nethttp.MethodGet, "/", nil))
	}()

	select {
	case <-l.handlers.idle():
	default:
		t.Error("the in-flight count was not zero after a dispatched handler panicked")
	}
	if err := l.close(context.Background()); err != nil {
		t.Errorf("close after a dispatched handler panicked: %v", err)
	}
}
