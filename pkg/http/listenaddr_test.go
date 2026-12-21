package http

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	nethttp "net/http"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/log"
)

type routerWithAddresses struct {
	router    Router
	addresses ListenerAddresses
}

type listenAddrResult struct {
	name string
	addr string
	err  error
}

type requestAnswer struct {
	status int
	err    error
}

// bindGatedListener holds Addr until the test opens gate, so readers and start's bind
// writes enter the same window.
type bindGatedListener struct {
	net.Listener
	gate chan struct{}
}

func (g *bindGatedListener) Addr() net.Addr {
	<-g.gate
	return g.Listener.Addr()
}

func recvWithin[T any](t *testing.T, ch <-chan T, what string) T {
	t.Helper()
	limit := waitDeadline()
	select {
	case value := <-ch:
		return value
	case <-time.After(limit):
		t.Fatalf("timed out after %s waiting for %s", limit, what)
		var zero T
		return zero
	}
}

func listeningAttrs(t *testing.T, records *recordingHandler, listener string) map[string]string {
	t.Helper()
	records.mu.Lock()
	defer records.mu.Unlock()
	for _, r := range records.records {
		if r.Message != listeningMsg {
			continue
		}
		attrs := make(map[string]string)
		r.Attrs(func(a slog.Attr) bool {
			attrs[a.Key] = a.Value.String()
			return true
		})
		if attrs["listener"] == listener {
			return attrs
		}
	}
	t.Fatalf("no %q record was written for listener %q", listeningMsg, listener)
	return nil
}

func checkUnknownListener(t *testing.T, when, name, addr string, err error) {
	t.Helper()
	if addr != "" {
		t.Errorf("ListenAddr(%q) %s returned the address %q, want the empty string", name, when, addr)
	}
	if err == nil {
		t.Errorf("ListenAddr(%q) %s returned nil, want an error wrapping ErrUnknownListener", name, when)
		return
	}
	if !errors.Is(err, ErrUnknownListener) {
		t.Errorf("ListenAddr(%q) %s returned %v, which does not match ErrUnknownListener", name, when, err)
	}
	if errors.Is(err, ErrNotAccepting) {
		t.Errorf("ListenAddr(%q) %s also matches ErrNotAccepting: %v", name, when, err)
	}
	mustContain(t, err.Error(), strconv.Quote(name), "the requested listener name")
	mustContain(t, err.Error(), strconv.Quote("backend"), "a declared listener name")
}

func checkNotBound(t *testing.T, when, name, addr string, err error) {
	t.Helper()
	if addr != "" {
		t.Errorf("ListenAddr(%q) %s returned the address %q, want the empty string", name, when, addr)
	}
	if err == nil {
		t.Errorf("ListenAddr(%q) %s returned nil, want an error wrapping ErrNotAccepting", name, when)
		return
	}
	if !errors.Is(err, ErrNotAccepting) {
		t.Errorf("ListenAddr(%q) %s returned %v, which does not match ErrNotAccepting", name, when, err)
	}
	if errors.Is(err, ErrUnknownListener) {
		t.Errorf("ListenAddr(%q) %s also matches ErrUnknownListener: %v", name, when, err)
	}
}

// TestListenAddrReturnsTheBoundPortReachableOnLoopback pins that ListenAddr reports the
// address each listener bound, matching that listener's own record, and that a client
// reaches the handler at the reported address.
func TestListenAddrReturnsTheBoundPortReachableOnLoopback(t *testing.T) {
	logger, records := newRecordingLogger()
	captured := make(chan ListenerAddresses, 1)
	served := make(chan struct{})
	cfg := moduleConfig{
		Listeners: map[string]listenerConfig{
			"backend":  {Address: "127.0.0.1:0"},
			"frontend": {Address: "127.0.0.1:0"},
		},
		Endpoints: map[string]endpointConfig{
			"backend":  {Listener: "backend"},
			"frontend": {Listener: "frontend"},
		},
	}
	probe := &stageProbe{
		name:     "probe.registers-routes-and-reads-addresses",
		requires: requiresRouter(),
		onInit: inOrder(
			routeOn("backend", "GET", "/ping", filler),
			routeOn("frontend", "GET", "/ping", filler),
		),
		onServe: func(reg *core.Registry) error {
			delivered, err := core.Resolve[Router](reg)
			if err != nil {
				return err
			}
			addresses, ok := delivered.(ListenerAddresses)
			if !ok {
				return fmt.Errorf("the delivered Router %T does not implement ListenerAddresses", delivered)
			}
			captured <- addresses
			close(served)
			return nil
		},
	}
	logging := &stageProbe{
		name:     "probe.delivers-the-logger",
		provides: []core.Provision{{Token: (*log.Logger)(nil)}},
		product:  stubLogger{logger: logger},
	}
	a := startAssembly(t, cfg, Module(), logging.module(), probe.module())
	a.waitForOrEnd(t, served, "both endpoints to be served")
	addresses := recvWithin(t, captured, "the delivered ListenerAddresses")

	byListener := make(map[string]string, 2)
	for _, name := range []string{"backend", "frontend"} {
		addr, err := addresses.ListenAddr(name)
		if err != nil {
			t.Fatalf("ListenAddr(%q) on a bound listener returned %v", name, err)
		}
		byListener[name] = addr
		if addr == "" {
			t.Errorf("ListenAddr(%q) returned an empty address", name)
			continue
		}
		host, port, splitErr := net.SplitHostPort(addr)
		if splitErr != nil {
			t.Errorf("ListenAddr(%q) returned %q, which is not host:port: %v", name, addr, splitErr)
			continue
		}
		if host != "127.0.0.1" {
			t.Errorf("ListenAddr(%q) returned host %q, want %q", name, host, "127.0.0.1")
		}
		number, convErr := strconv.Atoi(port)
		if convErr != nil || number <= 0 {
			t.Errorf("ListenAddr(%q) returned port %q, want a non-zero port the OS assigned", name, port)
		}
	}
	if byListener["backend"] != "" && byListener["backend"] == byListener["frontend"] {
		t.Errorf("both listeners report the same bound address %q; each name must return its own listener's address",
			byListener["backend"])
	}

	attrs, found := records.first(listeningMsg)
	if !found {
		t.Fatalf("binding the listeners wrote no %q record; the records were %v", listeningMsg, records.at(slog.LevelInfo))
	}
	if attrs["listener"] != "backend" {
		t.Errorf("the first listening record names listener %q, want %q", attrs["listener"], "backend")
	}
	if attrs["address"] != byListener["backend"] {
		t.Errorf("the backend listening record gives address %q, and ListenAddr returned %q",
			attrs["address"], byListener["backend"])
	}
	frontendAttrs := listeningAttrs(t, records, "frontend")
	if frontendAttrs["address"] != byListener["frontend"] {
		t.Errorf("the frontend listening record gives address %q, and ListenAddr returned %q",
			frontendAttrs["address"], byListener["frontend"])
	}

	for _, name := range []string{"backend", "frontend"} {
		addr := byListener[name]
		if addr == "" {
			continue
		}
		status, err := getStatus(context.Background(), addr, "/ping")
		if err != nil {
			t.Errorf("request to %s listener at %q failed: %v", name, addr, err)
			continue
		}
		if status != nethttp.StatusNoContent {
			t.Errorf("request to %s listener at %q was answered %d, want %d", name, addr, status, nethttp.StatusNoContent)
		}
	}
}

// TestListenAddrUnknownListener pins that an undeclared name, including an endpoint name
// that is not a listener name, is refused with ErrUnknownListener before and after binding.
func TestListenAddrUnknownListener(t *testing.T) {
	cfg := moduleConfig{
		Listeners: map[string]listenerConfig{"backend": {Address: "127.0.0.1:0"}},
		Endpoints: map[string]endpointConfig{"public": {Listener: "backend"}},
	}
	captured := make(chan Router, 1)
	release := make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	served := make(chan struct{})
	probe := &stageProbe{
		name:     "probe.captures-the-router-before-binding",
		requires: requiresRouter(),
		onInit: func(reg *core.Registry) error {
			delivered, err := core.Resolve[Router](reg)
			if err != nil {
				return err
			}
			captured <- delivered
			<-release
			return nil
		},
		onServe: func(*core.Registry) error {
			close(served)
			return nil
		},
	}
	a := startAssembly(t, cfg, Module(), probe.module())
	t.Cleanup(unblock)
	delivered := recvWithin(t, captured, "the Router capability in Init")
	addresses, ok := delivered.(ListenerAddresses)
	if !ok {
		t.Fatalf("the delivered Router %T does not implement ListenerAddresses", delivered)
	}
	for _, name := range []string{"missing", "public"} {
		addr, err := addresses.ListenAddr(name)
		checkUnknownListener(t, "before binding", name, addr, err)
	}
	unblock()
	a.waitForOrEnd(t, served, "the listener to be served")
	for _, name := range []string{"missing", "public"} {
		addr, err := addresses.ListenAddr(name)
		checkUnknownListener(t, "after binding", name, addr, err)
	}
}

// TestListenAddrBeforeBinding pins that a declared listener without a bound address
// reports ErrNotAccepting, including one whose bind failed or was never reached.
func TestListenAddrBeforeBinding(t *testing.T) {
	t.Run("never served", func(t *testing.T) {
		product := testProduct(t, oneEndpoint("public"))
		addresses, ok := Router(product).(ListenerAddresses)
		if !ok {
			t.Fatalf("the module product %T does not implement ListenerAddresses", product)
		}
		addr, err := addresses.ListenAddr("public")
		checkNotBound(t, "before Serve binds it", "public", addr, err)
	})

	t.Run("bind failure", func(t *testing.T) {
		taken, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("taking a port to collide with: %v", err)
		}
		defer taken.Close()
		cfg := moduleConfig{
			Listeners: map[string]listenerConfig{
				"a": {Address: taken.Addr().String()},
				"z": {Address: "127.0.0.1:0"},
			},
			Endpoints: map[string]endpointConfig{
				"a": {Listener: "a"},
				"z": {Listener: "z"},
			},
		}
		captured := make(chan Router, 1)
		probe := &stageProbe{
			name:     "probe.captures-the-router",
			requires: requiresRouter(),
			onInit: func(reg *core.Registry) error {
				delivered, err := core.Resolve[Router](reg)
				if err != nil {
					return err
				}
				captured <- delivered
				return nil
			},
		}
		a := startAssembly(t, cfg, Module(), probe.module())
		runErr := a.stop(t)
		if !errors.Is(runErr, ErrListen) {
			t.Fatalf("a startup whose first listener cannot bind came back with %v, want ErrListen", runErr)
		}
		delivered := recvWithin(t, captured, "the Router capability in Init")
		addresses, ok := delivered.(ListenerAddresses)
		if !ok {
			t.Fatalf("the delivered Router %T does not implement ListenerAddresses", delivered)
		}
		for _, name := range []string{"a", "z"} {
			addr, err := addresses.ListenAddr(name)
			checkNotBound(t, "after its bind failed or was never reached", name, addr, err)
		}
	})
}

// TestListenAddrSurvivesStop pins that after Stop and Close the last bound address is
// still returned with no error.
func TestListenAddrSurvivesStop(t *testing.T) {
	captured := make(chan routerWithAddresses, 1)
	served := make(chan struct{})
	probe := &stageProbe{
		name:     "probe.captures-the-router",
		requires: requiresRouter(),
		onInit:   routeOn("public", "GET", "/ping", filler),
		onServe: func(reg *core.Registry) error {
			delivered, err := core.Resolve[Router](reg)
			if err != nil {
				return err
			}
			addresses, ok := delivered.(ListenerAddresses)
			if !ok {
				return fmt.Errorf("the delivered Router %T does not implement ListenerAddresses", delivered)
			}
			captured <- routerWithAddresses{router: delivered, addresses: addresses}
			close(served)
			return nil
		},
	}
	a := startAssembly(t, oneEndpoint("public"), Module(), probe.module())
	a.waitForOrEnd(t, served, "the listener to be served")
	snapshot := recvWithin(t, captured, "the Router and ListenerAddresses")
	before, err := snapshot.addresses.ListenAddr("public")
	if err != nil {
		t.Fatalf("ListenAddr before Stop returned %v", err)
	}
	if stopErr := a.stop(t); stopErr != nil {
		t.Fatalf("stopping the assembly: %v", stopErr)
	}
	endpoint, err := snapshot.router.Endpoint("public")
	if err != nil {
		t.Fatalf("looking up the public endpoint: %v", err)
	}
	if endpoint.Accepting() {
		t.Error("the endpoint is still accepting after Stop and Close, so the check below proved nothing")
	}
	after, err := snapshot.addresses.ListenAddr("public")
	if err != nil {
		t.Errorf("ListenAddr after Stop returned %v, want the last bound address", err)
	}
	if after != before {
		t.Errorf("ListenAddr after Stop returned %q, want the address before Stop %q", after, before)
	}
}

// TestListenAddrSurvivesTheAcceptLoopExitingOnItsOwn pins that an accept loop that
// exits on its own leaves the last bound address readable.
func TestListenAddrSurvivesTheAcceptLoopExitingOnItsOwn(t *testing.T) {
	logger, records := newRecordingLogger()
	broken := &failingListener{err: errors.New("the socket is beyond repair"), closed: make(chan struct{})}
	r := newRouter([]listenerSettings{testListener("public")}, nil)
	l := r.listeners["public"]
	l.listen = func(string, string) (net.Listener, error) { return broken, nil }
	if err := l.start(testListener("public"), nethttp.NotFoundHandler(), logger); err != nil {
		t.Fatalf("binding the listener: %v", err)
	}
	t.Cleanup(func() { _ = l.close(context.Background()) })
	waitFor(t, l.acceptDone, "the accept loop to exit on its own")
	attrs, found := records.first(listeningMsg)
	if !found {
		t.Fatalf("binding the listener wrote no %q record", listeningMsg)
	}
	addr, err := r.ListenAddr("public")
	if err != nil {
		t.Fatalf("ListenAddr after the accept loop exited on its own returned %v", err)
	}
	if addr != attrs["address"] {
		t.Errorf("ListenAddr after the accept loop exited on its own returned %q, want the listening record's address %q",
			addr, attrs["address"])
	}
	if l.isAccepting() {
		t.Error("the listener still reports accepting after its accept loop exited on its own")
	}
}

// TestListenAddrDoesNotWaitForInFlightRequests pins that calls return while a request
// is held in its handler.
func TestListenAddrDoesNotWaitForInFlightRequests(t *testing.T) {
	gate := newGateHandler(t)
	cfg := moduleConfig{
		Listeners: map[string]listenerConfig{"backend": {Address: "127.0.0.1:0"}},
		Endpoints: map[string]endpointConfig{"public": {Listener: "backend"}},
	}
	captured := make(chan routerWithAddresses, 1)
	served := make(chan struct{})
	probe := &stageProbe{
		name:     "probe.holds-a-request",
		requires: requiresRouter(),
		onInit:   routeOn("public", "GET", "/held", gate.gin),
		onServe: func(reg *core.Registry) error {
			delivered, err := core.Resolve[Router](reg)
			if err != nil {
				return err
			}
			addresses, ok := delivered.(ListenerAddresses)
			if !ok {
				return fmt.Errorf("the delivered Router %T does not implement ListenerAddresses", delivered)
			}
			captured <- routerWithAddresses{router: delivered, addresses: addresses}
			close(served)
			return nil
		},
	}
	a := startAssembly(t, cfg, Module(), probe.module())
	a.waitForOrEnd(t, served, "the listener to be served")
	snapshot := recvWithin(t, captured, "the Router and ListenerAddresses")
	addr, err := snapshot.addresses.ListenAddr("backend")
	if err != nil {
		t.Fatalf("ListenAddr(backend): %v", err)
	}
	answered := make(chan requestAnswer, 1)
	go func() {
		status, reqErr := getStatus(context.Background(), addr, "/held")
		answered <- requestAnswer{status: status, err: reqErr}
	}()
	waitFor(t, gate.entered, "the request to reach the held handler")
	const callers = 8
	results := make(chan listenAddrResult, callers)
	for i := 0; i < callers; i++ {
		go func() {
			got, err := snapshot.addresses.ListenAddr("backend")
			results <- listenAddrResult{name: "backend", addr: got, err: err}
		}()
	}
	for i := 0; i < callers; i++ {
		result := recvWithin(t, results, "a ListenAddr call while a request is in flight")
		if result.err != nil || result.addr != addr {
			t.Errorf("ListenAddr while a request was held returned (%q, %v), want (%q, nil)",
				result.addr, result.err, addr)
		}
	}
	select {
	case <-gate.finished:
		t.Fatal("the held handler finished before it was released, so the calls above did not run against an in-flight request")
	default:
	}
	gate.letGo()
	answer := recvWithin(t, answered, "the held request to be answered after release")
	if answer.err != nil {
		t.Errorf("the held request failed: %v", answer.err)
	} else if answer.status != nethttp.StatusNoContent {
		t.Errorf("the held request was answered %d, want %d", answer.status, nethttp.StatusNoContent)
	}
	waitFor(t, gate.finished, "the held handler to finish")
}

// TestListenAddrIsSafeConcurrently pins that concurrent reads succeed while a request
// is in flight, while Stop drains, and after shutdown.
func TestListenAddrIsSafeConcurrently(t *testing.T) {
	gate := newGateHandler(t)
	captured := make(chan routerWithAddresses, 1)
	served := make(chan struct{})
	probe := &stageProbe{
		name:     "probe.holds-a-request",
		requires: requiresRouter(),
		onInit:   routeOn("public", "GET", "/held", gate.gin),
		onServe: func(reg *core.Registry) error {
			delivered, err := core.Resolve[Router](reg)
			if err != nil {
				return err
			}
			addresses, ok := delivered.(ListenerAddresses)
			if !ok {
				return fmt.Errorf("the delivered Router %T does not implement ListenerAddresses", delivered)
			}
			captured <- routerWithAddresses{router: delivered, addresses: addresses}
			close(served)
			return nil
		},
	}
	a := startAssembly(t, oneEndpoint("public"), Module(), probe.module())
	a.waitForOrEnd(t, served, "the listener to be served")
	snapshot := recvWithin(t, captured, "the Router and ListenerAddresses")
	addr, err := snapshot.addresses.ListenAddr("public")
	if err != nil {
		t.Fatalf("ListenAddr(public): %v", err)
	}
	answered := make(chan requestAnswer, 1)
	go func() {
		status, reqErr := getStatus(context.Background(), addr, "/held")
		answered <- requestAnswer{status: status, err: reqErr}
	}()
	waitFor(t, gate.entered, "the request to reach the held handler")

	product, err := routerFrom(a.reg)
	if err != nil {
		t.Fatal(err)
	}
	listener := product.listeners["public"]
	listener.mu.Lock()
	drainBegan := listener.drainBegan
	listener.mu.Unlock()
	if drainBegan == nil {
		t.Fatal("the listener has no drain-started channel after Serve returned")
	}

	const readers = 8
	started := make(chan struct{}, readers)
	afterShutdown := make(chan struct{})
	results := make(chan listenAddrResult, readers)
	var wg sync.WaitGroup
	for i := 0; i < readers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			first := true
			for {
				currentAddr, currentErr := snapshot.addresses.ListenAddr("public")
				if first {
					started <- struct{}{}
					first = false
				}
				if currentErr != nil || currentAddr != addr {
					results <- listenAddrResult{name: "public", addr: currentAddr, err: currentErr}
					return
				}
				select {
				case <-afterShutdown:
					finalAddr, finalErr := snapshot.addresses.ListenAddr("public")
					results <- listenAddrResult{name: "public", addr: finalAddr, err: finalErr}
					return
				default:
				}
			}
		}()
	}
	readersDone := make(chan struct{})
	go func() {
		wg.Wait()
		close(readersDone)
	}()
	var afterShutdownOnce sync.Once
	stopReaders := func() { afterShutdownOnce.Do(func() { close(afterShutdown) }) }
	t.Cleanup(func() {
		stopReaders()
		limit := waitDeadline()
		select {
		case <-readersDone:
		case <-time.After(limit):
			t.Errorf("the concurrent ListenAddr readers did not return within %s of the test ending", limit)
		}
	})
	for i := 0; i < readers; i++ {
		waitFor(t, started, "a concurrent ListenAddr reader to make its first call")
	}

	a.cancel()
	waitFor(t, drainBegan, "Stop to begin draining")
	drainResult := make(chan listenAddrResult, 1)
	go func() {
		got, callErr := snapshot.addresses.ListenAddr("public")
		drainResult <- listenAddrResult{name: "public", addr: got, err: callErr}
	}()
	result := recvWithin(t, drainResult, "a ListenAddr call while Stop was draining")
	if result.err != nil || result.addr != addr {
		t.Errorf("ListenAddr while Stop was draining returned (%q, %v), want (%q, nil)",
			result.addr, result.err, addr)
	}
	gate.letGo()
	if waitErr := a.wait(t); waitErr != nil {
		t.Fatalf("Run came back with %v after the held request was released", waitErr)
	}
	got, err := snapshot.addresses.ListenAddr("public")
	if err != nil || got != addr {
		t.Errorf("ListenAddr after shutdown returned (%q, %v), want (%q, nil)", got, err, addr)
	}
	stopReaders()
	for i := 0; i < readers; i++ {
		result := recvWithin(t, results, "a concurrent ListenAddr reader to finish")
		if result.err != nil || result.addr != addr {
			t.Errorf("a concurrent ListenAddr reader returned (%q, %v), want (%q, nil)",
				result.addr, result.err, addr)
		}
	}
	answer := recvWithin(t, answered, "the held request to be answered")
	if answer.err != nil {
		t.Errorf("the held request failed: %v", answer.err)
	} else if answer.status != nethttp.StatusNoContent {
		t.Errorf("the held request was answered %d, want %d", answer.status, nethttp.StatusNoContent)
	}
	waitFor(t, readersDone, "the concurrent ListenAddr readers to return")
}

// TestListenAddrIsSafeWhileStartBinds pins that ListenAddr may run concurrently with
// the bind writes start makes under the listener mutex: every read reports either
// ErrNotAccepting or the bound address and none races with the writes.
func TestListenAddrIsSafeWhileStartBinds(t *testing.T) {
	real, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("opening a socket: %v", err)
	}
	t.Cleanup(func() { _ = real.Close() })
	logger, _ := newRecordingLogger()
	gate := make(chan struct{})
	done := make(chan struct{})
	var gateOnce, doneOnce sync.Once
	openGate := func() { gateOnce.Do(func() { close(gate) }) }
	stopReaders := func() { doneOnce.Do(func() { close(done) }) }
	l := &listener{listen: func(string, string) (net.Listener, error) {
		return &bindGatedListener{Listener: real, gate: gate}, nil
	}}
	t.Cleanup(func() {
		openGate()
		stopReaders()
		_ = l.close(context.Background())
	})

	const readers = 8
	results := make(chan listenAddrResult, readers)
	var wg sync.WaitGroup
	for i := 0; i < readers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-gate
			var last listenAddrResult
			for {
				addr, listenErr := l.listenAddr("public")
				if listenErr != nil && !errors.Is(listenErr, ErrNotAccepting) {
					results <- listenAddrResult{name: "public", addr: addr, err: listenErr}
					return
				}
				last = listenAddrResult{name: "public", addr: addr, err: listenErr}
				select {
				case <-done:
					results <- last
					return
				default:
				}
			}
		}()
	}
	readersDone := make(chan struct{})
	go func() {
		wg.Wait()
		close(readersDone)
	}()

	started := make(chan error, 1)
	go func() {
		started <- l.start(testListener("public"), nethttp.NotFoundHandler(), logger)
	}()
	openGate()
	if startErr := recvWithin(t, started, "start to bind the listener"); startErr != nil {
		t.Fatalf("binding the listener: %v", startErr)
	}
	wantAddr, err := l.listenAddr("public")
	if err != nil {
		t.Fatalf("ListenAddr after start: %v", err)
	}
	stopReaders()
	waitFor(t, readersDone, "the concurrent ListenAddr readers to return")
	for i := 0; i < readers; i++ {
		result := recvWithin(t, results, "a concurrent ListenAddr reader result")
		if result.err != nil && !errors.Is(result.err, ErrNotAccepting) {
			t.Errorf("a concurrent ListenAddr reader returned %v, want nil or ErrNotAccepting", result.err)
		}
		if result.err == nil && result.addr != wantAddr {
			t.Errorf("a concurrent ListenAddr reader returned %q, want %q", result.addr, wantAddr)
		}
		if result.err != nil && result.addr != "" {
			t.Errorf("a concurrent ListenAddr reader returned address %q with error %v; want an empty address",
				result.addr, result.err)
		}
	}
}

// TestRouterPresetsNeedNoListenerAddresses pins that a host-supplied Router keeps
// working without ListenAddr while the module's own instance implements it.
func TestRouterPresetsNeedNoListenerAddresses(t *testing.T) {
	preset := &foreignRouter{label: "a host preset"}
	var asRouter Router = preset
	if _, ok := asRouter.(ListenerAddresses); ok {
		t.Error("a preset implementing only Router and Dispatcher asserts to ListenerAddresses")
	}
	entry := Module()
	reg := core.New()
	supplyConfig(reg, moduleConfig{})
	reg.Register(entry)
	reg.Supply(preset, entry.Name)

	product := testProduct(t, oneEndpoint("public"))
	var delivered Router = product
	if _, ok := delivered.(ListenerAddresses); !ok {
		t.Errorf("the module-delivered Router %T does not implement ListenerAddresses", delivered)
	}
}
