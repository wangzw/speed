//go:build linux

package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"time"

	"github.com/vislake/speed/pkg/sandbox/internal/wire"
)

// serveCallsNewPeer makes the peer of a run.
var serveCallsNewPeer = func(run *serveCallsRun) serveCallsPeer {
	return newServeCallsPump(run, serveCallsPumpConfig{})
}

const (
	// serveCallsMaxConns is the most connections serve-calls works on at once. A connection over
	// it is answered with code 1 and the cause "busy".
	serveCallsMaxConns = 64

	// serveCallsRequestTimeout is how long a connection has to deliver its request, and how long
	// writing its reply may go without progress, before serve-calls drops it.
	serveCallsRequestTimeout = 30 * time.Second

	// serveCallsWriteChunk is the most bytes of a reply written under one write deadline.
	serveCallsWriteChunk = 64 << 10
)

// serveCallsPumpConfig holds the limits of a serveCallsPump; a zero field takes the value
// serve-calls runs with.
type serveCallsPumpConfig struct {
	// Keepalive is the interval between keepalive frames on standard output. The default is
	// wire.KeepaliveInterval.
	Keepalive time.Duration
	// MaxConns is the most connections in flight. The default is serveCallsMaxConns.
	MaxConns int
	// Timeout bounds delivering a request and each step of writing a reply. The default is
	// serveCallsRequestTimeout.
	Timeout time.Duration
}

// serveCallsPump is the serveCallsPeer that carries requests from the socket to standard output
// and replies from standard input back to the socket. Each connection holds one request and
// gets one reply. The keepalive frames go out from the moment the pump is made until the run
// ends.
type serveCallsPump struct {
	run       *serveCallsRun
	cfg       serveCallsPumpConfig
	keepalive sync.WaitGroup

	mu      sync.Mutex
	nextID  uint64
	active  int
	pending map[uint64]chan wire.CallReply
}

// newServeCallsPump makes the pump of run and starts its keepalive frames.
func newServeCallsPump(run *serveCallsRun, cfg serveCallsPumpConfig) *serveCallsPump {
	if cfg.Keepalive <= 0 {
		cfg.Keepalive = wire.KeepaliveInterval
	}
	if cfg.MaxConns <= 0 {
		cfg.MaxConns = serveCallsMaxConns
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = serveCallsRequestTimeout
	}
	p := &serveCallsPump{run: run, cfg: cfg, pending: make(map[uint64]chan wire.CallReply)}
	p.keepalive.Go(p.keepAlive)
	return p
}

func (p *serveCallsPump) keepAlive() {
	t := time.NewTicker(p.cfg.Keepalive)
	defer t.Stop()
	for {
		select {
		case <-p.run.ctx.Done():
			return
		case <-t.C:
			if p.run.send(wire.Frame{Kind: wire.KindKeepalive}) != nil {
				return
			}
		}
	}
}

// serve reads the request on conn and forwards it as a request frame, then waits for the reply
// frame with the same ID and writes it back. A request with a malformed service name, with a
// body over the call limit, or beyond serveCallsMaxConns is answered with code 1 without being
// forwarded. A connection that stalls, or that closes either direction before the reply, is
// dropped, and a reply that arrives later is discarded.
func (p *serveCallsPump) serve(ctx context.Context, conn net.Conn) {
	if !p.admit() {
		p.answerEarly(conn, "busy: too many requests in flight")
		return
	}
	defer p.release()

	_ = conn.SetReadDeadline(time.Now().Add(p.cfg.Timeout))
	req, ok := p.readRequest(conn)
	if !ok {
		return
	}
	_ = conn.SetReadDeadline(time.Time{})

	id, replies := p.register()
	defer p.forget(id)
	req.ID = id
	payload, err := wire.EncodeCallRequest(req)
	if err != nil {
		p.run.fail(fmt.Errorf("encoding a request frame: %w", err))
		return
	}

	gone := make(chan struct{})
	go func() {
		defer close(gone)
		_, _ = io.Copy(io.Discard, conn)
	}()
	defer func() {
		_ = conn.Close()
		<-gone
	}()

	if p.run.send(wire.Frame{Kind: wire.KindCall, Payload: payload}) != nil {
		return
	}
	select {
	case r := <-replies:
		p.writeReply(conn, r)
	case <-gone:
	case <-ctx.Done():
	}
}

// readRequest reads one request off conn. It answers a request that must not be forwarded and
// reports false for that one and for a connection that ended or stalled first.
func (p *serveCallsPump) readRequest(conn net.Conn) (wire.CallRequest, bool) {
	head, err := wire.ReadSocketRequestHead(conn)
	if err != nil {
		if errors.Is(err, wire.ErrMalformed) {
			p.answerEarly(conn, "malformed request: the service name is not valid")
		}
		return wire.CallRequest{}, false
	}
	if int64(head.BodyLen) > p.run.callLimit {
		p.answerEarly(conn, fmt.Sprintf("request body is %d bytes, over call-limit %d", head.BodyLen, p.run.callLimit))
		return wire.CallRequest{}, false
	}
	var body bytes.Buffer
	body.Grow(int(min(head.BodyLen, 64<<10)))
	if _, err := io.CopyN(&body, conn, int64(head.BodyLen)); err != nil {
		return wire.CallRequest{}, false
	}
	return wire.CallRequest{Service: head.Service, Body: body.Bytes()}, true
}

// answerEarly answers a connection whose request is refused before it was read through. It
// closes the writing side and discards what the client still sends, so that the client's writes
// do not fail with EPIPE or ECONNRESET: a client that gives up at a write error would never read
// the answer.
func (p *serveCallsPump) answerEarly(conn net.Conn, cause string) {
	_ = conn.SetDeadline(time.Now().Add(p.cfg.Timeout))
	if wire.WriteSocketReply(conn, wire.CallCodeFailed, []byte(cause)) != nil {
		return
	}
	if c, ok := conn.(interface{ CloseWrite() error }); ok {
		_ = c.CloseWrite()
	}
	_, _ = io.Copy(io.Discard, conn)
}

// writeReply writes r back on conn. The write deadline moves on with every chunk written, so only
// a client that stops reading for p.cfg.Timeout is cut off.
func (p *serveCallsPump) writeReply(conn net.Conn, r wire.CallReply) {
	payload := r.Body
	if r.Code != wire.CallCodeOK {
		payload = []byte(r.Cause)
	}
	_ = wire.WriteSocketReply(serveCallsPacedWriter{conn: conn, timeout: p.cfg.Timeout}, r.Code, payload)
}

// serveCallsPacedWriter writes to conn in chunks of at most serveCallsWriteChunk bytes, each
// under a write deadline timeout from its start.
type serveCallsPacedWriter struct {
	conn    net.Conn
	timeout time.Duration
}

func (w serveCallsPacedWriter) Write(b []byte) (int, error) {
	written := 0
	for written < len(b) {
		end := min(len(b), written+serveCallsWriteChunk)
		_ = w.conn.SetWriteDeadline(time.Now().Add(w.timeout))
		n, err := w.conn.Write(b[written:end])
		written += n
		if err != nil {
			return written, err
		}
	}
	return written, nil
}

// reply hands r to the connection waiting for its ID. A reply no connection waits for is dropped.
func (p *serveCallsPump) reply(r wire.CallReply) {
	p.mu.Lock()
	ch, ok := p.pending[r.ID]
	delete(p.pending, r.ID)
	p.mu.Unlock()
	if ok {
		ch <- r
	}
}

// close waits for the keepalive frames to stop, which they do when the run ends.
func (p *serveCallsPump) close() { p.keepalive.Wait() }

func (p *serveCallsPump) admit() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.active >= p.cfg.MaxConns {
		return false
	}
	p.active++
	return true
}

func (p *serveCallsPump) release() {
	p.mu.Lock()
	p.active--
	p.mu.Unlock()
}

// register takes the next ID, from 1, and the channel its reply arrives on.
func (p *serveCallsPump) register() (uint64, <-chan wire.CallReply) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.nextID++
	ch := make(chan wire.CallReply, 1)
	p.pending[p.nextID] = ch
	return p.nextID, ch
}

func (p *serveCallsPump) forget(id uint64) {
	p.mu.Lock()
	delete(p.pending, id)
	p.mu.Unlock()
}
