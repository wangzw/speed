package local

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/vislake/speed/pkg/credential/delivery"
	"github.com/vislake/speed/pkg/credential/internal/helperwire"
	"github.com/vislake/speed/pkg/tenant"
)

const (
	// helperSockReadTimeout bounds reading one request from a connection.
	helperSockReadTimeout = 30 * time.Second
	// helperSockWriteTimeout bounds writing one reply to a connection.
	helperSockWriteTimeout = 30 * time.Second
	// helperSockNameBytes is the random part of a socket name, in bytes.
	helperSockNameBytes = 8
	// helperSockSuffix ends every helper socket name.
	helperSockSuffix = ".sock"
	// helperSockAttempts is how many names are tried when one is taken.
	helperSockAttempts = 4
	// helperSockAcceptBackoffMax caps the pause after a failed accept.
	helperSockAcceptBackoffMax = time.Second
)

// helperSockServer is the helper socket of one environment: the listener, its
// accept loop and the connections being served.
type helperSockServer struct {
	c    *carrier
	key  envKey
	path string
	ln   net.Listener

	// release drops the listener's registration with the stop framework.
	release func()
	// ctx is the context the answers run under; cancel ends it.
	ctx    context.Context
	cancel context.CancelFunc

	closing   chan struct{}
	closeOnce sync.Once
	accepted  chan struct{}

	mu    sync.Mutex
	conns map[net.Conn]struct{}
	wg    sync.WaitGroup
}

// helperSockName returns a random socket name: the hexadecimal form of
// helperSockNameBytes random bytes and helperSockSuffix.
func helperSockName() (string, error) {
	var b [helperSockNameBytes]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("%s: choosing a helper socket name: %w", ModuleName, err)
	}
	return hex.EncodeToString(b[:]) + helperSockSuffix, nil
}

// helperSockOpen creates the helper socket of the environment key in
// socket-dir, registers its listener with the stop framework and starts
// serving it. It returns the socket's path and remove, which closes the
// listener, deletes the socket file and waits for the connections being served
// until ctx ends; remove may be called more than once. When no socket-dir is
// configured it does nothing and returns an empty path and a remove that does
// nothing.
func (c *carrier) helperSockOpen(key envKey) (path string, remove func(context.Context) error, err error) {
	if c.cfg.socketDir == "" {
		return "", func(context.Context) error { return nil }, nil
	}
	var ln net.Listener
	for range helperSockAttempts {
		var name string
		if name, err = helperSockName(); err != nil {
			return "", nil, err
		}
		path = filepath.Join(c.cfg.socketDir, name)
		if length := len(path); length > maxSocketPath {
			return "", nil, fmt.Errorf("%s: the helper socket %q would take %d bytes, over the platform's limit of %d",
				ModuleName, path, length, maxSocketPath)
		}
		if ln, err = net.Listen("unix", path); err == nil {
			break
		}
		if !errors.Is(err, syscall.EADDRINUSE) {
			return "", nil, fmt.Errorf("%s: listening on the helper socket of environment %s: %w", ModuleName, key.id, err)
		}
	}
	if err != nil {
		return "", nil, fmt.Errorf("%s: listening on the helper socket of environment %s: %w", ModuleName, key.id, err)
	}
	release, err := c.shutdown.addListener(ln, path)
	if err != nil {
		_ = ln.Close()
		return "", nil, fmt.Errorf("%s: opening the helper socket of environment %s: %w", ModuleName, key.id, err)
	}
	ctx, cancel := context.WithCancel(c.shutdown.answerContext())
	s := &helperSockServer{
		c:        c,
		key:      key,
		path:     path,
		ln:       ln,
		release:  release,
		ctx:      ctx,
		cancel:   cancel,
		closing:  make(chan struct{}),
		accepted: make(chan struct{}),
		conns:    map[net.Conn]struct{}{},
	}
	go s.acceptLoop()
	return path, s.remove, nil
}

// remove closes the listener, deletes the socket file and waits until the
// connections being served end. When ctx ends first it cancels their answers,
// closes them and answers ctx's error.
func (s *helperSockServer) remove(ctx context.Context) error {
	s.closeOnce.Do(func() {
		close(s.closing)
		s.release()
	})
	var errs []error
	if err := s.ln.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
		errs = append(errs, fmt.Errorf("%s: closing the helper socket of environment %s: %w", ModuleName, s.key.id, err))
	}
	if err := os.Remove(s.path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		errs = append(errs, fmt.Errorf("%s: removing the helper socket of environment %s: %w", ModuleName, s.key.id, err))
	}
	select {
	case <-s.accepted:
	case <-ctx.Done():
		return errors.Join(append(errs, s.abandon(ctx))...)
	}
	drained := make(chan struct{})
	go func() {
		s.wg.Wait()
		close(drained)
	}()
	select {
	case <-drained:
		s.cancel()
	case <-ctx.Done():
		errs = append(errs, s.abandon(ctx))
	}
	return errors.Join(errs...)
}

// abandon ends the answers and the connections still being served and returns
// the error that made the removal stop waiting.
func (s *helperSockServer) abandon(ctx context.Context) error {
	s.cancel()
	s.mu.Lock()
	conns := make([]net.Conn, 0, len(s.conns))
	for conn := range s.conns {
		conns = append(conns, conn)
	}
	s.mu.Unlock()
	for _, conn := range conns {
		_ = conn.Close()
	}
	return fmt.Errorf("%s: waiting for the helper socket of environment %s to finish its connections: %w",
		ModuleName, s.key.id, ctx.Err())
}

// acceptLoop serves the listener until it is closed.
func (s *helperSockServer) acceptLoop() {
	defer close(s.accepted)
	var backoff time.Duration
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			select {
			case <-s.closing:
				return
			default:
			}
			backoff = min(max(2*backoff, 5*time.Millisecond), helperSockAcceptBackoffMax)
			s.c.logger.Warn("helper socket accept failed", "environment_id", s.key.id, "error", err)
			select {
			case <-time.After(backoff):
				continue
			case <-s.closing:
				return
			}
		}
		backoff = 0
		s.mu.Lock()
		s.conns[conn] = struct{}{}
		s.mu.Unlock()
		s.wg.Add(1)
		go s.serveConn(conn, s.c.shutdown.track(conn))
	}
}

// serveConn answers the one request of a connection and closes it. done ends
// the connection's registration with the stop framework.
func (s *helperSockServer) serveConn(conn net.Conn, done func()) {
	defer s.wg.Done()
	defer done()
	defer func() {
		s.mu.Lock()
		delete(s.conns, conn)
		s.mu.Unlock()
	}()
	defer func() { _ = conn.Close() }()

	_ = conn.SetReadDeadline(time.Now().Add(helperSockReadTimeout))
	req, err := helperwire.DecodeRequest(conn)
	if err != nil {
		return
	}
	reply, ok := s.answer(req)
	if !ok {
		return
	}
	_ = conn.SetWriteDeadline(time.Now().Add(helperSockWriteTimeout))
	if err = helperwire.EncodeReply(conn, reply); errors.Is(err, helperwire.ErrMalformed) {
		s.c.logger.Warn("helper socket reply not sent", "environment_id", s.key.id, "error", err)
	}
}

// answer produces the reply to req and reports false when the connection is
// to be closed without one. The tenant and the environment are the socket's
// own, never the request's.
func (s *helperSockServer) answer(req helperwire.Request) (helperwire.Reply, bool) {
	if s.c.shutdown.stopping() {
		return helperwire.Reply{Retry: true}, true
	}
	ctx, err := s.c.catalog.EnterRegistered(s.ctx, tenant.ID(s.key.tenant))
	if err != nil {
		s.c.logger.Log(s.ctx, stopLevel(s.ctx, slog.LevelWarn), "helper socket cannot enter the tenant",
			"environment_id", s.key.id, "error", err)
		return helperwire.Reply{}, false
	}
	got, err := s.c.helpers.Answer(ctx, delivery.Environment{Kind: Kind, ID: s.key.id}, delivery.HelperRequest{
		Path:    req.Path,
		Args:    req.Args,
		Stdin:   req.Stdin,
		HostKey: req.HostKey,
	})
	if err != nil {
		if s.c.shutdown.stopping() {
			return helperwire.Reply{Retry: true}, true
		}
		s.c.logger.Log(s.ctx, stopLevel(s.ctx, slog.LevelWarn), "helper socket answer failed",
			"environment_id", s.key.id, "error", err)
		return helperwire.Reply{}, false
	}
	return helperwire.Reply{Stdout: got.Stdout, ExitCode: got.ExitCode}, true
}

// HelperChannel returns the channel the helper programs of environment id
// reach the platform through: the environment's helper socket. A carrier
// without a socket-dir answers delivery.ErrUnsupported.
func (c *carrier) HelperChannel(ctx context.Context, id string) ([]byte, error) {
	key, err := keyOf(ctx, id)
	if err != nil {
		return nil, err
	}
	if c.cfg.socketDir == "" {
		return nil, fmt.Errorf("%w: %s is not configured, so environment %s has no helper socket",
			delivery.ErrUnsupported, socketDirKey, id)
	}
	if st, ok := c.held(key); ok && !st.closing && st.helperSocket != "" {
		return helperwire.EncodeChannel(helperwire.Channel{Kind: "unix", Path: st.helperSocket})
	}
	_, found, err := c.readEnvironment(ctx, key)
	if err != nil {
		return nil, err
	}
	if found {
		return nil, fmt.Errorf("%w: environment %s is not open in this process", delivery.ErrNotRunning, id)
	}
	return nil, fmt.Errorf("%w: environment %s has no record", delivery.ErrGone, id)
}
