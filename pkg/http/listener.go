package http

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net"
	nethttp "net/http"
	"sync"
	"time"

	"github.com/vislake/speed/pkg/clock"
	"github.com/vislake/speed/pkg/log"
)

type listener struct {
	settings  listenerSettings
	endpoints []*endpoint

	mu           sync.Mutex
	name         string
	drainTimeout time.Duration
	clock        clock.Clock

	server *nethttp.Server
	socket net.Listener
	// handler is what dispatch serves: the handler start was given, without the socket-side
	// tracking track adds.
	handler nethttp.Handler

	// bound says the address was bound at least once. Stop and Close on a
	// listener that never got there return nil: a startup failure rolls back
	// every constructed instance whatever stage it reached.
	bound bool
	// address is what the bound socket reported once, stored under this mutex
	// so the listening record and ListenAddr agree and the value outlives the socket.
	address string
	// accepting is what Accepting reports. It goes false on Stop and on an
	// accept loop that exited on its own.
	accepting bool
	stopping  bool

	draining chan struct{}

	drainBegan chan struct{}
	// drained is closed when the background drain has finished, and drainErr holds what it
	// came back with. close waits on the channel rather than draining itself, because the
	// drain starts in stop.
	drained  chan struct{}
	drainErr error
	// acceptDone is closed when the accept loop returns. Nothing in the shutdown waits on it: it exists so a test proving what a clean stop did not write can wait for the goroutine to be over instead of for an interval.
	acceptDone chan struct{}
	reported   bool

	handlers inFlight

	logger *slog.Logger
	listen func(network, address string) (net.Listener, error)
}

const listeningMsg = "an HTTP listener is listening"

const drainTimeoutMsg = "an HTTP listener's drain timed out and its remaining connections were cut"

func (l *listener) start(s listenerSettings, h nethttp.Handler, logger *slog.Logger) error {
	if logger == nil {
		logger = log.Default()
	}
	var socket net.Listener
	var err error
	if s.inherited {
		socket, err = inheritListeningSocket(s.descriptor)
	} else {
		open := l.listen
		if open == nil {
			open = net.Listen
		}
		socket, err = open("tcp", s.address)
	}
	if err != nil {
		return fmt.Errorf("%w: listener %q on %q: %w", ErrListen, s.name, s.address, err)
	}
	if s.tls() {
		// A certificate that cannot be loaded joins ErrListen rather than adding a sentinel: a mistyped certificate path and an address already in use are both fixed by changing the configuration, so they are one class to act on, and the text carries which half failed and why.
		cert, certErr := tls.LoadX509KeyPair(s.tlsCertFile, s.tlsKeyFile)
		if certErr != nil {
			closeErr := socket.Close()
			return errors.Join(fmt.Errorf("%w: listener %q could not load the certificate %q "+
				"with the key %q: %w", ErrListen, s.name, s.tlsCertFile, s.tlsKeyFile, certErr), closeErr)
		}
		socket = tls.NewListener(socket, &tls.Config{
			Certificates: []tls.Certificate{cert},
			MinVersion:   tls.VersionTLS12,
			// The protocols net/http's own ServeTLS offers.
			NextProtos: []string{"h2", "http/1.1"},
		})
	}

	draining := make(chan struct{})
	server := &nethttp.Server{
		Addr:              s.address,
		Handler:           l.track(h),
		ReadHeaderTimeout: s.readHeaderTimeout,
		ReadTimeout:       s.readTimeout,
		WriteTimeout:      s.writeTimeout,
		IdleTimeout:       s.idleTimeout,
		HTTP2:             &nethttp.HTTP2Config{WriteByteTimeout: s.writeTimeout},
		// Every request context descends from this one, which is how the draining signal
		// reaches a handler without a layer of its own on the chain.
		BaseContext: func(net.Listener) context.Context {
			return withDraining(context.Background(), draining)
		},
		// What net/http writes for itself goes to this module's logger rather than the process default: a panic outside the request path and its own reports about a connection would otherwise be the only records missing the configured destinations. The wording is net/http's.
		ErrorLog: slog.NewLogLogger(logger.Handler(), slog.LevelError),
	}
	// The socket is wrapped so that closing it twice is closing it once.
	socket = &onceCloser{Listener: socket}
	address := socket.Addr().String()

	l.mu.Lock()
	l.settings = s
	l.name = s.name
	l.drainTimeout = s.drainTimeout
	l.server = server
	l.socket = socket
	l.handler = h
	l.bound = true
	l.address = address
	l.accepting = true
	l.draining = draining
	l.drainBegan = make(chan struct{})
	l.drained = make(chan struct{})
	l.acceptDone = make(chan struct{})
	l.logger = logger
	l.mu.Unlock()

	// The address is reported as the socket bound it, beside the one the configuration
	// gave: a listener on port 0 is handed a port by the operating system, and this record
	// is the one place outside the process that says which.
	logger.Info(listeningMsg,
		"listener", s.name,
		"address", address,
		"configured", s.address,
		"tls", s.tls(),
		"endpoints", l.endpointNames())

	go l.accept(server, socket)
	return nil
}

func (l *listener) endpointNames() []string {
	names := make([]string, 0, len(l.endpoints))
	for _, e := range l.endpoints {
		names = append(names, e.settings.name)
	}
	return names
}

func (l *listener) accept(server *nethttp.Server, socket net.Listener) {
	defer close(l.acceptDone)
	err := server.Serve(socket)

	l.mu.Lock()
	l.accepting = false
	anomalous := !l.stopping && !errors.Is(err, nethttp.ErrServerClosed) && !errors.Is(err, net.ErrClosed)
	name, logger := l.name, l.logger
	l.mu.Unlock()
	if !anomalous {
		return
	}
	logger.Error("the accept loop of an HTTP listener exited on its own; "+
		"the listener no longer accepts requests and the process keeps running",
		"listener", name, "error", err)
}

func (l *listener) stop(ctx context.Context) error {
	l.mu.Lock()
	if !l.bound || l.stopping {
		// Never bound, or stopped already. Both are ordinary: rollback
		// stops instances that never served, and a host may stop twice.
		l.mu.Unlock()
		return nil
	}
	l.stopping = true
	l.accepting = false
	name, server, socket := l.name, l.server, l.socket
	draining, began, drained, timeout := l.draining, l.drainBegan, l.drained, l.drainTimeout
	clk := l.clock
	l.mu.Unlock()

	closeErr := socket.Close()
	// The signal goes out once the socket is closed, so a handler that ends
	// its response on it cannot be followed by a request the listener still
	// accepted.
	close(draining)
	go l.drain(ctx, clk, server, began, drained, timeout)
	if closeErr != nil {
		return fmt.Errorf("http: listener %q could not close its listening socket: %w", name, closeErr)
	}
	return nil
}

func (l *listener) drain(ctx context.Context, clk clock.Clock, server *nethttp.Server, began, drained chan struct{}, timeout time.Duration) {
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = clock.WithTimeout(ctx, clk, timeout)
		defer cancel()
	}

	// The drain begins here, where it starts waiting for the requests still in flight; a
	// test reads this to see whether several endpoints drained at once.
	close(began)
	err := server.Shutdown(ctx)
	if err == nil {
		// Shutdown has waited for every connection it still tracks, which leaves out the ones
		// a handler hijacked: their handlers can still be running, and a request is in flight
		// until its handler returns.
		select {
		case <-l.handlers.idle():
		case <-ctx.Done():
			err = ctx.Err()
		}
	}
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		// Shutdown gives up waiting but leaves the connections it was waiting for running. server.Close is what actually cuts them, and without it the caller is told the listener was cut while the requests carry on; a hijacked connection is not among them, as it belongs to its handler.
		cutErr := server.Close()
		l.mu.Lock()
		name, logger := l.name, l.logger
		l.mu.Unlock()
		logger.Warn(drainTimeoutMsg,
			"listener", name,
			"drain-timeout", timeout,
			"setting", fmt.Sprintf("%s.%s.%s.drain-timeout", configNamespace, listenersItem, name))
		err = fmt.Errorf("%w: listener %q still had requests in flight when its drain-timeout "+
			"of %s expired, and the connections still open were cut. Raise %s.%s.%s.drain-timeout "+
			"if the requests this listener serves legitimately take longer",
			ErrDrainTimeout, name, timeout, configNamespace, listenersItem, name)
		if cutErr != nil {
			err = errors.Join(err, fmt.Errorf(
				"http: listener %q could not cut its remaining connections: %w", name, cutErr))
		}
	case err != nil:
		err = fmt.Errorf("http: listener %q failed to drain: %w", l.name, err)
	}

	l.mu.Lock()
	l.drainErr = err
	l.mu.Unlock()
	close(drained)
}

func (l *listener) close(ctx context.Context) error {
	l.mu.Lock()
	bound, stopping := l.bound, l.stopping
	l.mu.Unlock()
	if !bound {
		return nil
	}

	var stopErr error
	if !stopping {
		stopErr = l.stop(ctx)
	}

	l.mu.Lock()
	drained := l.drained
	l.mu.Unlock()
	<-drained

	l.mu.Lock()
	defer l.mu.Unlock()
	if l.reported {
		return stopErr
	}
	l.reported = true
	return errors.Join(stopErr, l.drainErr)
}

func (l *listener) track(next nethttp.Handler) nethttp.Handler {
	return nethttp.HandlerFunc(func(w nethttp.ResponseWriter, r *nethttp.Request) {
		l.handlers.enter()
		defer l.handlers.leave()
		next.ServeHTTP(w, r)
	})
}

// dispatch serves r through the listener's handler with the listener's draining signal on
// its context, and returns ErrNotAccepting, without touching w, when the listener is not
// listening. The accepting check and the in-flight count are one critical section, so Stop
// cannot begin the drain between them.
func (l *listener) dispatch(w nethttp.ResponseWriter, r *nethttp.Request) error {
	l.mu.Lock()
	if !l.accepting || l.stopping {
		l.mu.Unlock()
		return ErrNotAccepting
	}
	l.handlers.enter()
	draining, handler := l.draining, l.handler
	l.mu.Unlock()

	defer l.handlers.leave()
	handler.ServeHTTP(w, r.WithContext(withDraining(r.Context(), draining)))
	return nil
}

// inFlight counts calls under way and tells a waiter when none is left. A sync.WaitGroup does not fit: the count may rise again after a waiter has begun, when a request read just before the socket closed reaches its handler, and a WaitGroup forbids an Add from zero concurrent with a Wait.
type inFlight struct {
	mu sync.Mutex
	n  int
	// zero is closed when the count falls to zero, and replaced by the next waiter that
	// finds calls under way.
	zero chan struct{}
}

func (f *inFlight) enter() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.n++
}

func (f *inFlight) leave() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.n--
	if f.n == 0 && f.zero != nil {
		close(f.zero)
		f.zero = nil
	}
}

func (f *inFlight) idle() <-chan struct{} {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.n == 0 {
		done := make(chan struct{})
		close(done)
		return done
	}
	if f.zero == nil {
		f.zero = make(chan struct{})
	}
	return f.zero
}

func (l *listener) isAccepting() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.accepting
}

// listenAddr returns the address start stored when the socket bound. It reads only the
// bound flag and that string under the listener mutex, so it never waits on a request.
func (l *listener) listenAddr(name string) (string, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.bound {
		return "", fmt.Errorf("%w: listener %q has not bound an address yet. "+
			"ListenAddr returns its last bound address once Serve binds it", ErrNotAccepting, name)
	}
	return l.address, nil
}

func (l *listener) addr() net.Addr {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.socket == nil {
		return nil
	}
	return l.socket.Addr()
}

// onceCloser closes the wrapped listener once and hands the same result back to every later call. Two closes race by construction here: stop closes the socket and starts the drain, and the drain's Shutdown closes every listener the server is still tracking, which this one is until the accept loop has returned.
type onceCloser struct {
	net.Listener
	once sync.Once
	err  error
}

func (o *onceCloser) Close() error {
	o.once.Do(func() { o.err = o.Listener.Close() })
	return o.err
}
