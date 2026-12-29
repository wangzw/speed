//go:build linux

package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"syscall"

	"github.com/vislake/speed/pkg/sandbox/internal/wire"
)

var (
	// errCtlCallUnreachable means the command has no ctl socket or nobody accepts on it.
	errCtlCallUnreachable = errors.New("ctl: nobody is accepting")
	// errCtlCallBroken means the connection failed after it was made: the peer went away or a read
	// or write failed. A reply that breaks the protocol is not this error.
	errCtlCallBroken = errors.New("ctl: connection broken")
)

// ctlCallConn is one connection to a command's ctl socket. A connection carries one request.
type ctlCallConn struct {
	conn net.Conn
	r    *bufio.Reader
	stop func() bool
}

// ctlCallDial connects to the ctl socket of the command whose directory is dir. The path goes
// through the open directory descriptor, so it stays short and a symbolic link swapped in for the
// directory does not matter. ENOENT and ECONNREFUSED answer errCtlCallUnreachable.
func ctlCallDial(ctx context.Context, dir *os.File) (*ctlCallConn, error) {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", lostPath(dir, wire.CtlSocket))
	if err != nil {
		if errors.Is(err, syscall.ENOENT) || errors.Is(err, syscall.ECONNREFUSED) {
			return nil, fmt.Errorf("%w: %w", errCtlCallUnreachable, err)
		}
		return nil, fmt.Errorf("ctl: connecting: %w", err)
	}
	return &ctlCallConn{
		conn: conn,
		r:    bufio.NewReader(conn),
		stop: context.AfterFunc(ctx, func() { _ = conn.Close() }),
	}, nil
}

// Close ends the connection.
func (c *ctlCallConn) Close() error {
	c.stop()
	return c.conn.Close()
}

// send writes one frame.
func (c *ctlCallConn) send(f wire.Frame) error {
	if err := wire.WriteFrame(c.conn, f); err != nil {
		return fmt.Errorf("%w: %w", errCtlCallBroken, err)
	}
	return nil
}

// recv reads one frame whose payload is at most limit bytes. A read that fails, including an end
// of file where a frame was due, is errCtlCallBroken; a frame that breaks the framing is not.
func (c *ctlCallConn) recv(limit int) (wire.Frame, error) {
	f, err := wire.ReadFrame(c.r, limit)
	switch {
	case err == nil:
		return f, nil
	case errors.Is(err, wire.ErrOversize), errors.Is(err, wire.ErrMalformed):
		return wire.Frame{}, fmt.Errorf("ctl: bad frame: %w", err)
	}
	return wire.Frame{}, fmt.Errorf("%w: %w", errCtlCallBroken, err)
}

// response reads the reply to op: a header frame whose code the table of op allows, then an end
// frame.
func (c *ctlCallConn) response(op wire.CtlOp) (wire.CtlResponse, error) {
	f, err := c.recv(wire.MaxHeaderPayload)
	if err != nil {
		return wire.CtlResponse{}, err
	}
	if f.Kind != wire.KindHeader {
		return wire.CtlResponse{}, fmt.Errorf("ctl: reply starts with a %q frame", byte(f.Kind))
	}
	resp, err := wire.DecodeCtlResponse(f.Payload, op)
	if err != nil {
		return wire.CtlResponse{}, fmt.Errorf("ctl: %w", err)
	}
	end, err := c.recv(wire.MaxHeaderPayload)
	if err != nil {
		return wire.CtlResponse{}, err
	}
	if end.Kind != wire.KindEnd {
		return wire.CtlResponse{}, fmt.Errorf("ctl: reply ends with a %q frame", byte(end.Kind))
	}
	return resp, nil
}

// ctlCallOpen connects and sends the request header, leaving the connection to the caller, which
// sends what the operation needs next (data frames or the end frame) and reads the reply.
func ctlCallOpen(ctx context.Context, dir *os.File, req wire.CtlRequest) (*ctlCallConn, error) {
	if err := req.Validate(); err != nil {
		return nil, err
	}
	payload, err := wire.EncodeHeader(req)
	if err != nil {
		return nil, err
	}
	c, err := ctlCallDial(ctx, dir)
	if err != nil {
		return nil, err
	}
	if err := c.send(wire.Frame{Kind: wire.KindHeader, Payload: payload}); err != nil {
		_ = c.Close()
		return nil, err
	}
	return c, nil
}

// ctlCall sends a request that has no data frames (every operation but input) and returns the reply.
func ctlCall(ctx context.Context, dir *os.File, req wire.CtlRequest) (wire.CtlResponse, error) {
	c, err := ctlCallOpen(ctx, dir, req)
	if err != nil {
		return wire.CtlResponse{}, err
	}
	defer func() { _ = c.Close() }()
	if err := c.send(wire.Frame{Kind: wire.KindEnd}); err != nil {
		return wire.CtlResponse{}, err
	}
	return c.response(req.Op)
}

// ctlCallProbe reports whether someone accepts connections on the ctl socket. It connects and
// closes without sending anything. An unreachable socket answers false with no error; any other
// failure is an error.
func ctlCallProbe(ctx context.Context, dir *os.File) (bool, error) {
	c, err := ctlCallDial(ctx, dir)
	if err != nil {
		if errors.Is(err, errCtlCallUnreachable) {
			return false, nil
		}
		return false, err
	}
	_ = c.Close()
	return true, nil
}
