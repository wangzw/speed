package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/vislake/speed/pkg/credential/internal/helperwire"
)

const (
	// serveTempLen is the number of random characters after the dot of the temporary name serve
	// first listens on.
	serveTempLen = 6
	// serveTempTries bounds how many temporary names serve tries when the ones it picks are taken.
	serveTempTries = 16
	// serveAcceptRetryMin and serveAcceptRetryMax bound the wait after an accept error that may go
	// away by itself; the wait doubles from the first to the second.
	serveAcceptRetryMin = 5 * time.Millisecond
	serveAcceptRetryMax = time.Second
)

const serveTempAlphabet = "abcdefghijklmnopqrstuvwxyz0123456789"

// serveMain is the "serve" mode, the SSH agent of the signing entry. It takes no arguments, reads
// the conf file once and listens on its Socket, forwarding each agent message through the conf's
// channel and answering SSH_AGENT_FAILURE to a message the platform does not answer. It returns 0
// when ctx ends, and exitFailure after one line on inv.Stderr when it cannot start or cannot go on
// listening. It leaves the socket file in place when it returns.
func serveMain(ctx context.Context, args []string, inv invocation) int {
	return serveWith(ctx, args, inv, defaultRetryPause)
}

// serveWith is serveMain with the pause between two attempts to reach the platform given.
func serveWith(ctx context.Context, args []string, inv invocation, pause time.Duration) int {
	if len(args) > 0 {
		complain(inv.Stderr, "credential helper: serve takes no arguments, got %d\n", len(args))
		return exitFailure
	}
	conf, err := serveReadConf(inv.ConfPath)
	if err != nil {
		complain(inv.Stderr, "credential helper: serve: read %s: %v\n", inv.ConfPath, err)
		return exitFailure
	}
	if conf.Socket == "" {
		complain(inv.Stderr, "credential helper: serve: %s names no socket\n", inv.ConfPath)
		return exitFailure
	}
	limit, err := time.ParseDuration(conf.RetryFor)
	if err != nil {
		complain(inv.Stderr, "credential helper: serve: %s: retry_for: %v\n", inv.ConfPath, err)
		return exitFailure
	}
	ln, err := serveListen(conf.Socket, serveTempName)
	if err != nil {
		complain(inv.Stderr, "credential helper: serve: %v\n", err)
		return exitFailure
	}
	f := serveForwarder{path: conf.Path, channel: conf.Channel, limit: limit, pause: pause}
	if err := serveAccept(ctx, ln, f); err != nil {
		complain(inv.Stderr, "credential helper: serve: %v\n", err)
		return exitFailure
	}
	return 0
}

// serveReadConf reads the conf file at path.
func serveReadConf(path string) (helperwire.Conf, error) {
	f, err := os.Open(path) //nolint:gosec // G304: the path is the conf file beside the executable.
	if err != nil {
		return helperwire.Conf{}, err
	}
	defer func() { _ = f.Close() }()
	return helperwire.ReadConf(f)
}

// serveListen creates the missing parent directories of socket, listens on a temporary name in
// the same directory and renames it to socket, replacing whatever file socket names. Closing the
// returned listener removes no name.
func serveListen(socket string, tempName func() string) (*net.UnixListener, error) {
	dir := filepath.Dir(socket)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create %s: %w", dir, err)
	}
	ln, temp, err := serveListenTemp(dir, tempName)
	if err != nil {
		return nil, err
	}
	if err := os.Rename(temp, socket); err != nil {
		_ = ln.Close()
		return nil, fmt.Errorf("rename the socket to %s: %w", socket, err)
	}
	// Once renamed, Close must not unlink the temporary name: another process may have taken it.
	ln.SetUnlinkOnClose(false)
	return ln, nil
}

// serveListenTemp listens on dir joined with a name from tempName, picking another name while the
// one picked is taken, and returns the listener and the path it listens on. Closing the listener
// removes that path.
func serveListenTemp(dir string, tempName func() string) (*net.UnixListener, string, error) {
	var lastErr error
	for range serveTempTries {
		temp := filepath.Join(dir, tempName())
		ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: temp, Net: "unix"})
		if err == nil {
			return ln, temp, nil
		}
		if _, statErr := os.Lstat(temp); statErr != nil {
			return nil, "", fmt.Errorf("listen on %s: %w", temp, err)
		}
		lastErr = err
	}
	return nil, "", fmt.Errorf("listen in %s: every temporary name tried is taken: %w", dir, lastErr)
}

// serveTempName returns a dot followed by serveTempLen random lower-case letters and digits.
func serveTempName() string {
	b := make([]byte, serveTempLen)
	_, _ = rand.Read(b)
	for i := range b {
		b[i] = serveTempAlphabet[int(b[i])%len(serveTempAlphabet)]
	}
	return "." + string(b)
}

// serveAccept serves each connection ln accepts in its own goroutine until ctx ends, then closes
// ln and every connection and waits for the goroutines. It returns nil when ctx ended and the
// accept error when ln failed for a reason that does not go away by itself.
func serveAccept(ctx context.Context, ln net.Listener, f serveForwarder) error {
	stop := context.AfterFunc(ctx, func() { _ = ln.Close() })
	defer stop()
	var conns sync.WaitGroup
	defer conns.Wait()
	connCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	delay := serveAcceptRetryMin
	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			if !serveAcceptRetryable(err) {
				_ = ln.Close()
				return fmt.Errorf("accept connections: %w", err)
			}
			timer := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return nil
			case <-timer.C:
			}
			delay = min(2*delay, serveAcceptRetryMax)
			continue
		}
		delay = serveAcceptRetryMin
		conns.Go(func() { f.serveConn(connCtx, conn) })
	}
}

// serveAcceptRetryable reports whether an accept error may go away by itself.
func serveAcceptRetryable(err error) bool {
	for _, errno := range []error{syscall.EMFILE, syscall.ENFILE, syscall.ENOBUFS, syscall.ENOMEM, syscall.ECONNABORTED, syscall.EINTR, syscall.EAGAIN} {
		if errors.Is(err, errno) {
			return true
		}
	}
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

// serveForwarder forwards agent messages to the platform for one serve run.
type serveForwarder struct {
	// path is the helper item's path in the plan, sent as Request.Path.
	path    string
	channel helperwire.Channel
	// limit is how long one message is retried while the channel is unreachable.
	limit time.Duration
	pause time.Duration
}

// serveConn answers the agent messages on conn one after another until the peer closes it, a
// message is too long to find the next frame after, a write fails or ctx ends, and then closes
// conn. The host key of the last session-bind@openssh.com extension on conn goes with that message
// and every later one.
func (f serveForwarder) serveConn(ctx context.Context, conn net.Conn) {
	defer func() { _ = conn.Close() }()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()

	var hostKey []byte
	for {
		msg, err := serveReadMessage(conn)
		if err != nil {
			if errors.Is(err, helperwire.ErrMalformed) {
				_ = helperwire.WriteAgentMessage(conn, helperwire.Failure())
			}
			return
		}
		reply := helperwire.Failure()
		if msg != nil {
			if key, ok := helperwire.ParseSessionBind(msg); ok {
				hostKey = key
			}
			reply = f.forward(ctx, msg, hostKey)
		}
		if err := helperwire.WriteAgentMessage(conn, reply); err != nil {
			return
		}
	}
}

// serveReadMessage reads one agent message from r. A message of length zero gives a nil message
// and a nil error; a message over helperwire.MaxAgentMessage gives an error wrapping
// helperwire.ErrMalformed with its body left unread.
func serveReadMessage(r io.Reader) ([]byte, error) {
	var prefix [4]byte
	if _, err := io.ReadFull(r, prefix[:]); err != nil {
		return nil, err
	}
	if binary.BigEndian.Uint32(prefix[:]) == 0 {
		return nil, nil
	}
	return helperwire.ReadAgentMessage(io.MultiReader(bytes.NewReader(prefix[:]), r), helperwire.MaxAgentMessage)
}

// forward sends msg with hostKey to the platform and returns the reply message, or
// SSH_AGENT_FAILURE when the channel stays unreachable for f.limit, fails otherwise, or answers
// with a non-zero exit code or an empty or overlong message.
func (f serveForwarder) forward(ctx context.Context, msg, hostKey []byte) []byte {
	q := helperwire.Request{Path: f.path, Stdin: msg, HostKey: hostKey}
	p, err := retryUnreachable(ctx, f.limit, f.pause, func(ctx context.Context) (helperwire.Reply, error) {
		return exchange(ctx, f.channel, q)
	})
	if err != nil || p.ExitCode != 0 || len(p.Stdout) == 0 || len(p.Stdout) > helperwire.MaxAgentMessage {
		return helperwire.Failure()
	}
	return p.Stdout
}
