//go:build linux

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/vislake/speed/pkg/sandbox/internal/wire"
)

const (
	// callConnectWait is how long call keeps trying to connect to the socket.
	callConnectWait = 10 * time.Second

	// callRetryInterval is the pause between attempts to connect.
	callRetryInterval = 50 * time.Millisecond
)

// callOptions are the seams of callRun; a zero field takes the value call runs with.
type callOptions struct {
	// Wait is how long to keep trying to connect. The default is callConnectWait.
	Wait time.Duration
	// Retry is the pause between attempts to connect. The default is callRetryInterval.
	Retry time.Duration
}

// callMain runs the call program: it sends the request on standard input to serve-calls for the
// service named by the only argument and relays the answer. It exits with 0 when the answer was
// written to standard output, 1 when the answer is an error or the request could not be made, 68
// when no handler takes the service, and 69 when nothing took the request or the connection to it
// broke before the answer was whole; after 69 the request may have been handled. It ignores
// SIGPIPE, so a broken standard output ends it with 1.
func callMain(ctx context.Context, args []string, inv invocation) int {
	signal.Ignore(syscall.SIGPIPE)
	return callRun(ctx, args, inv, callOptions{})
}

// callRun is callMain with its timings given.
func callRun(ctx context.Context, args []string, inv invocation, opts callOptions) int {
	if len(args) != 1 {
		complain(inv.Stderr, "call: want one argument, the service name, got %d\n", len(args))
		return int(wire.CallCodeFailed)
	}
	service := args[0]
	if err := wire.ValidService(service); err != nil {
		complain(inv.Stderr, "call: %v\n", err)
		return int(wire.CallCodeFailed)
	}
	body, err := io.ReadAll(io.LimitReader(inv.Stdin, wire.MaxCallLimit+1))
	if err != nil {
		complain(inv.Stderr, "call: reading standard input: %v\n", err)
		return int(wire.CallCodeFailed)
	}
	if uint64(len(body)) > wire.MaxCallLimit {
		complain(inv.Stderr, "call: the request is over %d bytes\n", uint64(wire.MaxCallLimit))
		return int(wire.CallCodeFailed)
	}

	if opts.Wait <= 0 {
		opts.Wait = callConnectWait
	}
	if opts.Retry <= 0 {
		opts.Retry = callRetryInterval
	}
	conn, err := callConnect(ctx, inv.Root, opts.Wait, opts.Retry)
	if err != nil {
		complain(inv.Stderr, "call: nothing is taking requests: %v\n", err)
		return int(wire.CallCodeNoServer)
	}
	defer func() { _ = conn.Close() }()
	defer context.AfterFunc(ctx, func() { _ = conn.Close() })()

	// A request that fails to go out whole may have been answered early, so the answer is read
	// all the same.
	sendErr := wire.WriteSocketRequest(conn, service, body)
	return callAnswer(conn, inv, sendErr)
}

// callConnect connects to the socket in the record directory root, retrying every retry for at
// most wait while nothing is there to connect to. It returns the last error when the time is up.
func callConnect(ctx context.Context, root string, wait, retry time.Duration) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	for {
		conn, err := callDial(ctx, root)
		if err == nil {
			return conn, nil
		}
		if !callRetryable(err) {
			return nil, err
		}
		timer := time.NewTimer(retry)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, err
		case <-timer.C:
		}
	}
}

// callDial connects once. The path goes through the open record directory's descriptor, so a root
// longer than the socket path limit still works.
func callDial(ctx context.Context, root string) (net.Conn, error) {
	dir, err := os.OpenFile(root, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0) //nolint:gosec // G304: the caller names the record directory; the last component is guarded by O_NOFOLLOW.
	if err != nil {
		return nil, fmt.Errorf("opening the record directory: %w", err)
	}
	defer func() { _ = dir.Close() }()
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", lostPath(dir, wire.CallsSocket))
	if err != nil {
		return nil, fmt.Errorf("connecting: %w", err)
	}
	return conn, nil
}

// callRetryable reports whether a connection error means serve-calls is not there yet: no socket,
// a socket nobody listens on, or a listener whose queue is full.
func callRetryable(err error) bool {
	return errors.Is(err, syscall.ENOENT) || errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.EAGAIN)
}

// callAnswer reads the socket reply on conn and relays it, returning call's exit code. sendErr is
// the error of sending the request, which explains a connection that has nothing to read.
func callAnswer(conn net.Conn, inv invocation, sendErr error) int {
	head, err := wire.ReadSocketReplyHead(conn)
	if err != nil {
		if sendErr != nil {
			err = sendErr
		}
		return callLost(inv, err)
	}
	payload := io.LimitReader(conn, int64(head.PayloadLen))
	if head.Code == wire.CallCodeOK {
		out := &callSink{w: inv.Stdout}
		n, copyErr := io.Copy(out, payload)
		switch {
		case out.err != nil:
			complain(inv.Stderr, "call: writing standard output: %v\n", out.err)
			return int(wire.CallCodeFailed)
		case copyErr != nil:
			return callLost(inv, copyErr)
		case n != int64(head.PayloadLen):
			return callLost(inv, io.ErrUnexpectedEOF)
		}
		return int(wire.CallCodeOK)
	}

	out := &callSink{w: inv.Stderr, ignoreErr: true}
	n, copyErr := io.Copy(out, payload)
	if copyErr == nil && n != int64(head.PayloadLen) {
		copyErr = io.ErrUnexpectedEOF
	}
	if copyErr != nil {
		if n > 0 && out.last != '\n' {
			complain(inv.Stderr, "\n")
		}
		return callLost(inv, copyErr)
	}
	if out.last != '\n' {
		complain(inv.Stderr, "\n")
	}
	return int(head.Code)
}

// callLost reports that the answer did not arrive whole and returns the code for it.
func callLost(inv invocation, err error) int {
	complain(inv.Stderr, "call: the answer was lost: %v\n", err)
	return int(wire.CallCodeNoServer)
}

// callSink copies to w and remembers the last byte it wrote. A write error stops the copy unless
// ignoreErr is set, and is kept in err either way.
type callSink struct {
	w         io.Writer
	ignoreErr bool
	last      byte
	err       error
}

func (s *callSink) Write(p []byte) (int, error) {
	if s.err != nil {
		return len(p), nil
	}
	n, err := s.w.Write(p)
	if n > 0 {
		s.last = p[n-1]
	}
	if err != nil {
		s.err = err
		if s.ignoreErr {
			return len(p), nil
		}
	}
	return n, err
}
