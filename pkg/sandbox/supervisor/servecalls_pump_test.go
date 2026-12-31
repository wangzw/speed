//go:build linux

package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/sandbox/internal/wire"
)

func init() {
	startHelperRoles["serve-calls-keepalive"] = func() int {
		serveCallsNewPeer = func(r *serveCallsRun) serveCallsPeer {
			return newServeCallsPump(r, serveCallsPumpConfig{Keepalive: 10 * time.Millisecond})
		}
		return serveCallsHandler(context.Background(), invocation{
			Root:   os.Getenv(serveCallsRootEnv),
			Stdin:  os.Stdin,
			Stdout: os.Stdout,
			Stderr: os.Stderr,
		})
	}
}

// serveCallsRig is serve-calls running the request round trip, with the test standing in for
// sandbox.manager on its standard input and output.
type serveCallsRig struct {
	t     *testing.T
	root  string
	proc  *serveCallsProc
	ready chan struct{}
	pump  *serveCallsPump
	reqs  chan wire.CallRequest
	keeps atomic.Int64
}

func serveCallsStartRig(t *testing.T, callLimit int64, cfg serveCallsPumpConfig) *serveCallsRig {
	t.Helper()
	out, w := io.Pipe()
	g := &serveCallsRig{t: t, root: t.TempDir(), ready: make(chan struct{}), reqs: make(chan wire.CallRequest, 256)}
	opts := serveCallsOptions{NewPeer: func(r *serveCallsRun) serveCallsPeer {
		g.pump = newServeCallsPump(r, cfg)
		close(g.ready)
		return g.pump
	}}
	g.proc = serveCallsStart(t, g.root, nil, opts, w)
	t.Cleanup(func() { _ = out.Close() })
	go g.readStdout(out, callLimit)
	g.proc.init(callLimit)
	select {
	case <-g.ready:
	case <-time.After(coretest.Scale(10 * time.Second)):
		t.Fatal("serve-calls did not start")
	}
	serveCallsWaitSocket(t, g.root)
	return g
}

func (g *serveCallsRig) readStdout(out io.Reader, callLimit int64) {
	for {
		f, err := wire.ReadFrame(out, wire.CallFrameLimit(callLimit))
		if err != nil {
			if !errors.Is(err, io.ErrClosedPipe) {
				g.t.Errorf("reading standard output: %v", err)
			}
			return
		}
		switch f.Kind {
		case wire.KindKeepalive:
			g.keeps.Add(1)
		case wire.KindCall:
			r, err := wire.DecodeCallRequest(f.Payload)
			if err != nil {
				g.t.Errorf("decoding a request frame: %v", err)
				return
			}
			g.reqs <- r
		default:
			g.t.Errorf("standard output carries a %q frame", byte(f.Kind))
			return
		}
	}
}

// next returns the next request frame on standard output.
func (g *serveCallsRig) next() wire.CallRequest {
	g.t.Helper()
	select {
	case r := <-g.reqs:
		return r
	case <-time.After(coretest.Scale(10 * time.Second)):
		g.t.Fatal("no request frame reached standard output")
		return wire.CallRequest{}
	}
}

func (g *serveCallsRig) reply(r wire.CallReply) {
	g.t.Helper()
	payload, err := wire.EncodeCallReply(r)
	if err != nil {
		g.t.Fatal(err)
	}
	g.proc.frame(wire.KindReply, payload)
}

func (g *serveCallsRig) waitKeepalives(n int64) {
	g.t.Helper()
	deadline := time.Now().Add(coretest.Scale(10 * time.Second))
	for g.keeps.Load() < n {
		if time.Now().After(deadline) {
			g.t.Fatalf("%d keepalive frames arrived, want %d", g.keeps.Load(), n)
		}
		time.Sleep(time.Millisecond)
	}
}

func (g *serveCallsRig) inFlight() (pending, active int) {
	g.pump.mu.Lock()
	defer g.pump.mu.Unlock()
	return len(g.pump.pending), g.pump.active
}

// waitIdle waits until the pump holds no connection and no pending request.
func (g *serveCallsRig) waitIdle() {
	g.t.Helper()
	deadline := time.Now().Add(coretest.Scale(10 * time.Second))
	for {
		pending, active := g.inFlight()
		if pending == 0 && active == 0 {
			return
		}
		if time.Now().After(deadline) {
			g.t.Fatalf("after the wait the pump still holds %d pending requests and %d connections", pending, active)
		}
		time.Sleep(time.Millisecond)
	}
}

type serveCallsClientResult struct {
	raw []byte
	err error
}

// serveCallsExchange connects, runs write, and returns every byte the server sends until it
// closes the connection.
func serveCallsExchange(root string, write func(net.Conn) error) ([]byte, error) {
	conn, err := serveCallsDial(root)
	if err != nil {
		return nil, err
	}
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(coretest.Scale(20 * time.Second)))
	if err := write(conn); err != nil {
		return nil, err
	}
	return io.ReadAll(conn)
}

func serveCallsCall(root, service string, body []byte) ([]byte, error) {
	return serveCallsExchange(root, func(c net.Conn) error { return wire.WriteSocketRequest(c, service, body) })
}

func serveCallsCallAsync(root, service string, body []byte) <-chan serveCallsClientResult {
	ch := make(chan serveCallsClientResult, 1)
	go func() {
		raw, err := serveCallsCall(root, service, body)
		ch <- serveCallsClientResult{raw, err}
	}()
	return ch
}

func serveCallsAwait[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(coretest.Scale(20 * time.Second)):
		t.Fatal("a client did not finish")
		var zero T
		return zero
	}
}

// serveCallsWantAnswer checks the bytes of a socket reply: one byte of code, four bytes of
// payload length, the payload.
func serveCallsWantAnswer(t *testing.T, res serveCallsClientResult, code byte, payload string) {
	t.Helper()
	if res.err != nil {
		t.Fatalf("client: %v", res.err)
	}
	want := append(binary.BigEndian.AppendUint32([]byte{code}, uint32(len(payload))), payload...) //nolint:gosec // G115: test payloads are small.
	if !bytes.Equal(res.raw, want) {
		t.Fatalf("socket reply = % x, want % x", res.raw, want)
	}
}

// serveCallsSplitAnswer returns the code and the payload of a socket reply that must be whole.
func serveCallsSplitAnswer(t *testing.T, res serveCallsClientResult) (byte, string) {
	t.Helper()
	if res.err != nil {
		t.Fatalf("client: %v", res.err)
	}
	if len(res.raw) < 5 {
		t.Fatalf("socket reply = % x, want at least a code and a length", res.raw)
	}
	if n := binary.BigEndian.Uint32(res.raw[1:5]); int(n) != len(res.raw)-5 {
		t.Fatalf("socket reply declares %d payload bytes and carries %d", n, len(res.raw)-5)
	}
	return res.raw[0], string(res.raw[5:])
}

func serveCallsRawRequest(name []byte, bodyLen uint32, body []byte) []byte {
	b := binary.BigEndian.AppendUint32(nil, uint32(len(name))) //nolint:gosec // G115: test names are short.
	b = append(b, name...)
	b = binary.BigEndian.AppendUint32(b, bodyLen)
	return append(b, body...)
}

// canary runs one request through and fails when the request frame that arrives is not the
// canary's, which is what a frame forwarded earlier would look like.
func (g *serveCallsRig) canary() {
	g.t.Helper()
	res := serveCallsCallAsync(g.root, "canary", []byte("c"))
	r := g.next()
	if r.Service != "canary" {
		g.t.Fatalf("the next request frame is for %q, want the canary: a refused request was forwarded", r.Service)
	}
	g.reply(wire.CallReply{ID: r.ID, Code: wire.CallCodeOK, Body: []byte("ok")})
	serveCallsWantAnswer(g.t, serveCallsAwait(g.t, res), 0, "ok")
}

// TestServeCallsParallelRequests checks that requests on many connections at once go out with
// distinct IDs counted from 1, and that replies in the opposite order each reach their own
// connection with the bytes the replier wrote.
func TestServeCallsParallelRequests(t *testing.T) {
	const n = 8
	g := serveCallsStartRig(t, 1<<20, serveCallsPumpConfig{})
	bodies := map[string][]byte{}
	results := map[string]<-chan serveCallsClientResult{}
	for i := range n {
		service := fmt.Sprintf("svc-%d", i)
		bodies[service] = bytes.Repeat([]byte{byte('a' + i)}, 1000+i)
		results[service] = serveCallsCallAsync(g.root, service, bodies[service])
	}
	var got []wire.CallRequest
	ids := map[uint64]bool{}
	for range n {
		r := g.next()
		if !bytes.Equal(r.Body, bodies[r.Service]) {
			t.Fatalf("request for %q carries %d bytes, want the %d the client wrote", r.Service, len(r.Body), len(bodies[r.Service]))
		}
		if r.ID < 1 || r.ID > n || ids[r.ID] {
			t.Fatalf("request for %q has ID %d, want a distinct one in 1..%d", r.Service, r.ID, n)
		}
		ids[r.ID] = true
		got = append(got, r)
	}
	for _, r := range slices.Backward(got) {
		g.reply(wire.CallReply{ID: r.ID, Code: wire.CallCodeOK, Body: []byte("re:" + r.Service + ":" + string(r.Body))})
	}
	for service, ch := range results {
		serveCallsWantAnswer(t, serveCallsAwait(t, ch), 0, "re:"+service+":"+string(bodies[service]))
	}
	g.proc.closeStdin()
	if code := g.proc.wait(); code != 0 {
		t.Fatalf("exit code = %d, want 0", code)
	}
}

// TestServeCallsRepliesCarryCodes checks the bytes a client reads for each result code.
func TestServeCallsRepliesCarryCodes(t *testing.T) {
	for _, tc := range []struct {
		name    string
		reply   wire.CallReply
		code    byte
		payload string
	}{
		{"ok with a body", wire.CallReply{Code: wire.CallCodeOK, Body: []byte("the answer\x00\xff")}, 0, "the answer\x00\xff"},
		{"ok without a body", wire.CallReply{Code: wire.CallCodeOK}, 0, ""},
		{"failed", wire.CallReply{Code: wire.CallCodeFailed, Cause: "the handler failed"}, 1, "the handler failed"},
		{"no handler", wire.CallReply{Code: wire.CallCodeNoHandler, Cause: "no handler for svc"}, 68, "no handler for svc"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := serveCallsStartRig(t, 1000, serveCallsPumpConfig{})
			res := serveCallsCallAsync(g.root, "svc", []byte("body"))
			r := g.next()
			tc.reply.ID = r.ID
			g.reply(tc.reply)
			serveCallsWantAnswer(t, serveCallsAwait(t, res), tc.code, tc.payload)
		})
	}
}

// TestServeCallsRejectsOversize checks that a body over the call limit is answered with code 1
// naming the limit and is not forwarded, that the answer survives a client that keeps writing,
// and that a body of exactly the limit goes through.
func TestServeCallsRejectsOversize(t *testing.T) {
	const limit = 100

	t.Run("one byte over", func(t *testing.T) {
		g := serveCallsStartRig(t, limit, serveCallsPumpConfig{})
		code, cause := serveCallsSplitAnswer(t, <-serveCallsCallAsync(g.root, "svc", make([]byte, limit+1)))
		if code != 1 || !strings.Contains(cause, "call-limit") {
			t.Errorf("answer = code %d, %q; want code 1 naming call-limit", code, cause)
		}
		g.canary()
	})
	t.Run("client keeps writing", func(t *testing.T) {
		g := serveCallsStartRig(t, limit, serveCallsPumpConfig{})
		const size = 4 << 20
		raw, err := serveCallsExchange(g.root, func(c net.Conn) error {
			_, err := c.Write(serveCallsRawRequest([]byte("svc"), size, make([]byte, size)))
			return err
		})
		if err != nil {
			t.Fatalf("the client's write or read failed: %v", err)
		}
		code, cause := serveCallsSplitAnswer(t, serveCallsClientResult{raw: raw})
		if code != 1 || !strings.Contains(cause, "call-limit") {
			t.Errorf("answer = code %d, %q; want code 1 naming call-limit", code, cause)
		}
		g.canary()
	})
	t.Run("exactly the limit", func(t *testing.T) {
		g := serveCallsStartRig(t, limit, serveCallsPumpConfig{})
		body := bytes.Repeat([]byte("x"), limit)
		res := serveCallsCallAsync(g.root, "svc", body)
		r := g.next()
		if r.Service != "svc" || !bytes.Equal(r.Body, body) {
			t.Fatalf("forwarded request = %q with %d bytes, want svc with %d", r.Service, len(r.Body), limit)
		}
		g.reply(wire.CallReply{ID: r.ID, Code: wire.CallCodeOK, Body: []byte("done")})
		serveCallsWantAnswer(t, serveCallsAwait(t, res), 0, "done")
	})
}

// TestServeCallsRejectsBadServiceName checks that an empty, too long, NUL-holding or
// non-UTF-8 service name is answered with code 1 and not forwarded.
func TestServeCallsRejectsBadServiceName(t *testing.T) {
	for name, svc := range map[string][]byte{
		"empty":         {},
		"256 bytes":     bytes.Repeat([]byte("s"), wire.MaxServiceLen+1),
		"a NUL":         []byte("a\x00b"),
		"not UTF-8":     {'a', 0xff, 'b'},
		"far too large": bytes.Repeat([]byte("s"), 1<<16),
	} {
		t.Run(name, func(t *testing.T) {
			g := serveCallsStartRig(t, 1000, serveCallsPumpConfig{})
			raw, err := serveCallsExchange(g.root, func(c net.Conn) error {
				_, err := c.Write(serveCallsRawRequest(svc, 3, []byte("abc")))
				return err
			})
			if err != nil {
				t.Fatal(err)
			}
			code, cause := serveCallsSplitAnswer(t, serveCallsClientResult{raw: raw})
			if code != 1 || !strings.Contains(cause, "service name") {
				t.Errorf("answer = code %d, %q; want code 1 about the service name", code, cause)
			}
			g.canary()
		})
	}
}

// TestServeCallsKeepalive checks that keepalive frames come at the configured interval whether
// or not a request is in flight, and that the request and its reply are not disturbed.
func TestServeCallsKeepalive(t *testing.T) {
	g := serveCallsStartRig(t, 1000, serveCallsPumpConfig{Keepalive: 5 * time.Millisecond})
	g.waitKeepalives(3)

	res := serveCallsCallAsync(g.root, "svc", []byte("body"))
	r := g.next()
	g.waitKeepalives(g.keeps.Load() + 3)
	g.reply(wire.CallReply{ID: r.ID, Code: wire.CallCodeOK, Body: []byte("late")})
	serveCallsWantAnswer(t, serveCallsAwait(t, res), 0, "late")

	g.proc.closeStdin()
	if code := g.proc.wait(); code != 0 {
		t.Fatalf("exit code = %d, want 0", code)
	}
}

// TestServeCallsPumpDefaults checks that the peer serve-calls runs with takes the production
// limits.
func TestServeCallsPumpDefaults(t *testing.T) {
	ctx, cancel := context.WithCancelCause(context.Background())
	run := &serveCallsRun{ctx: ctx, cancel: cancel, callLimit: 10, stdout: io.Discard}
	peer := serveCallsNewPeer(run)
	pump, ok := peer.(*serveCallsPump)
	if !ok {
		t.Fatalf("serve-calls runs with %T, want *serveCallsPump", peer)
	}
	want := serveCallsPumpConfig{Keepalive: wire.KeepaliveInterval, MaxConns: 64, Timeout: 30 * time.Second}
	if pump.cfg != want {
		t.Errorf("limits = %+v, want %+v", pump.cfg, want)
	}
	cancel(nil)
	peer.close()
}

// TestServeCallsIgnoresUnmatchedReplies checks that a reply for an unknown ID, for an ID already
// answered and for a connection that has gone is dropped without reaching another connection or
// ending serve-calls.
func TestServeCallsIgnoresUnmatchedReplies(t *testing.T) {
	g := serveCallsStartRig(t, 1000, serveCallsPumpConfig{})

	res := serveCallsCallAsync(g.root, "a", []byte("1"))
	a := g.next()
	g.reply(wire.CallReply{ID: 999, Code: wire.CallCodeOK, Body: []byte("unknown")})
	g.reply(wire.CallReply{ID: a.ID, Code: wire.CallCodeOK, Body: []byte("first")})
	serveCallsWantAnswer(t, serveCallsAwait(t, res), 0, "first")

	res = serveCallsCallAsync(g.root, "c", []byte("2"))
	c := g.next()
	g.reply(wire.CallReply{ID: a.ID, Code: wire.CallCodeOK, Body: []byte("again")})
	g.reply(wire.CallReply{ID: c.ID, Code: wire.CallCodeOK, Body: []byte("own")})
	serveCallsWantAnswer(t, serveCallsAwait(t, res), 0, "own")

	conn, err := serveCallsDial(g.root)
	if err != nil {
		t.Fatal(err)
	}
	if err := wire.WriteSocketRequest(conn, "gone", nil); err != nil {
		t.Fatal(err)
	}
	gone := g.next()
	_ = conn.Close()
	g.waitIdle()
	g.reply(wire.CallReply{ID: gone.ID, Code: wire.CallCodeOK, Body: []byte("too late")})

	g.canary()
	g.proc.closeStdin()
	if code := g.proc.wait(); code != 0 {
		t.Fatalf("exit code = %d, want 0", code)
	}
	if g.proc.stderr.Len() != 0 {
		t.Errorf("standard error = %q, want nothing", g.proc.stderr.String())
	}
}

// TestServeCallsMalformedReplyExits1 checks that a reply frame that does not decode ends
// serve-calls with 1 and drops the connections in flight.
func TestServeCallsMalformedReplyExits1(t *testing.T) {
	for name, send := range map[string]func(g *serveCallsRig){
		"an unknown code": func(g *serveCallsRig) { g.proc.frame(wire.KindReply, append(make([]byte, 8), 7)) },
		"a short payload": func(g *serveCallsRig) { g.proc.frame(wire.KindReply, []byte{1, 2, 3}) },
		"a data frame":    func(g *serveCallsRig) { g.proc.frame(wire.KindData, []byte("x")) },
	} {
		t.Run(name, func(t *testing.T) {
			g := serveCallsStartRig(t, 1000, serveCallsPumpConfig{})
			res := serveCallsCallAsync(g.root, "svc", nil)
			g.next()
			send(g)
			if code := g.proc.wait(); code != 1 {
				t.Fatalf("exit code = %d, want 1", code)
			}
			entryOneLine(t, g.proc.stderr.String())
			if got := serveCallsAwait(t, res); len(got.raw) != 0 {
				t.Errorf("the connection in flight read % x, want it dropped", got.raw)
			}
		})
	}
}

// TestServeCallsCapsConnections checks that a connection beyond the limit is answered with code
// 1 and "busy", takes no place in the pending table and sends no frame, and that the requests in
// flight are answered as usual.
func TestServeCallsCapsConnections(t *testing.T) {
	const limit = 3
	g := serveCallsStartRig(t, 1000, serveCallsPumpConfig{MaxConns: limit})
	var results []<-chan serveCallsClientResult
	var reqs []wire.CallRequest
	for i := range limit {
		results = append(results, serveCallsCallAsync(g.root, fmt.Sprintf("svc-%d", i), nil))
		reqs = append(reqs, g.next())
	}

	code, cause := serveCallsSplitAnswer(t, <-serveCallsCallAsync(g.root, "over", nil))
	if code != 1 || !strings.Contains(cause, "busy") {
		t.Errorf("answer beyond the limit = code %d, %q; want code 1 and busy", code, cause)
	}
	if pending, active := g.inFlight(); pending != limit || active != limit {
		t.Errorf("pending = %d, connections = %d; want %d each", pending, active, limit)
	}

	for i, r := range reqs {
		g.reply(wire.CallReply{ID: r.ID, Code: wire.CallCodeOK, Body: fmt.Appendf(nil, "r%d", i)})
	}
	for i, ch := range results {
		serveCallsWantAnswer(t, serveCallsAwait(t, ch), 0, fmt.Sprintf("r%d", i))
	}
	g.waitIdle()
	g.canary()
}

// TestServeCallsDropsStalledRequest checks that a connection that sends nothing, part of a head
// or part of a body is closed once the request timeout has passed, and that other connections
// are served in the meantime.
func TestServeCallsDropsStalledRequest(t *testing.T) {
	g := serveCallsStartRig(t, 1000, serveCallsPumpConfig{Timeout: coretest.Scale(300 * time.Millisecond)})
	stalls := map[string][]byte{
		"nothing":       nil,
		"half a head":   {0, 0, 0, 5, 'a', 'b'},
		"a short body":  serveCallsRawRequest([]byte("svc"), 10, []byte("abc")),
		"no body bytes": serveCallsRawRequest([]byte("svc"), 1, nil),
	}
	results := map[string]<-chan serveCallsClientResult{}
	for name, b := range stalls {
		ch := make(chan serveCallsClientResult, 1)
		results[name] = ch
		go func() {
			raw, err := serveCallsExchange(g.root, func(c net.Conn) error {
				_, err := c.Write(b)
				return err
			})
			ch <- serveCallsClientResult{raw, err}
		}()
	}
	g.canary()
	for name, ch := range results {
		res := serveCallsAwait(t, ch)
		if res.err != nil || len(res.raw) != 0 {
			t.Errorf("stalled connection %q read % x, %v; want it closed with nothing", name, res.raw, res.err)
		}
	}
	g.waitIdle()
}

// TestServeCallsDropsUnreadReply checks that a client that does not read a large reply is
// dropped after the timeout and gives its place up.
func TestServeCallsDropsUnreadReply(t *testing.T) {
	const size = 8 << 20
	g := serveCallsStartRig(t, size, serveCallsPumpConfig{MaxConns: 1, Timeout: coretest.Scale(300 * time.Millisecond)})
	conn, err := serveCallsDial(g.root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	if err := wire.WriteSocketRequest(conn, "svc", nil); err != nil {
		t.Fatal(err)
	}
	r := g.next()
	g.reply(wire.CallReply{ID: r.ID, Code: wire.CallCodeOK, Body: make([]byte, size)})
	g.waitIdle()
	g.canary()
}

// TestServeCallsSlowReaderGetsWholeReply checks that a client reading a large reply slowly but
// steadily gets all of it, although taking it lasts many times the timeout.
func TestServeCallsSlowReaderGetsWholeReply(t *testing.T) {
	const size, piece = 8 << 20, 256 << 10
	g := serveCallsStartRig(t, size, serveCallsPumpConfig{Timeout: coretest.Scale(300 * time.Millisecond)})
	conn, err := serveCallsDial(g.root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	if err := wire.WriteSocketRequest(conn, "svc", nil); err != nil {
		t.Fatal(err)
	}
	r := g.next()
	body := bytes.Repeat([]byte("0123456789abcdef"), size/16)
	g.reply(wire.CallReply{ID: r.ID, Code: wire.CallCodeOK, Body: body})

	_ = conn.SetReadDeadline(time.Now().Add(coretest.Scale(60 * time.Second)))
	var got []byte
	buf := make([]byte, piece)
	for {
		time.Sleep(100 * time.Millisecond)
		n, err := conn.Read(buf)
		got = append(got, buf[:n]...)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("reading the reply after %d bytes: %v", len(got), err)
		}
	}
	want := append(binary.BigEndian.AppendUint32([]byte{0}, size), body...)
	if len(got) != len(want) {
		t.Fatalf("the client read %d bytes of the reply, want %d", len(got), len(want))
	}
	if !bytes.Equal(got, want) {
		t.Fatal("the reply the client read differs from the one sent")
	}
}

// serveCallsBrokenPipe returns the writing end of a pipe whose reading end is closed.
func serveCallsBrokenPipe(t *testing.T) *os.File {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	_ = r.Close()
	t.Cleanup(func() { _ = w.Close() })
	return w
}

// serveCallsWantExit1 waits for p to end and checks that it exited with 1, not by a signal, after
// one line on standard error that names standard output.
func serveCallsWantExit1(t *testing.T, p *startHelperProc, stderr *bytes.Buffer) {
	t.Helper()
	select {
	case <-p.done:
	case <-time.After(coretest.Scale(10 * time.Second)):
		t.Fatal("the helper did not exit")
	}
	if ws, ok := p.Cmd.ProcessState.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
		t.Fatalf("the helper was killed by %v, want exit code 1; standard error %q", ws.Signal(), stderr.String())
	}
	if got := p.Cmd.ProcessState.ExitCode(); got != 1 {
		t.Fatalf("exit code = %d, want 1; standard error %q", got, stderr.String())
	}
	entryOneLine(t, stderr.String())
	if !strings.Contains(stderr.String(), "standard output") {
		t.Errorf("standard error %q does not name standard output", stderr.String())
	}
}

// TestServeCallsBrokenStdoutExits1 checks that serve-calls exits with 1, not by SIGPIPE, when its
// standard output is a pipe nobody reads, and removes its socket.
func TestServeCallsBrokenStdoutExits1(t *testing.T) {
	root := t.TempDir()
	in, inW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = inW.Close() })
	payload, err := wire.EncodeMessage(wire.ServeCallsRequest{CallLimit: 1000})
	if err != nil {
		t.Fatal(err)
	}
	if err := wire.WriteFrame(inW, wire.Frame{Kind: wire.KindHeader, Payload: payload}); err != nil {
		t.Fatal(err)
	}
	stdout := serveCallsBrokenPipe(t)
	var stderr bytes.Buffer
	p := startHelper(t, "serve-calls-keepalive", startHelperOptions{
		Env:    []string{serveCallsRootEnv + "=" + root},
		Stdin:  in,
		Stdout: stdout,
		Stderr: &stderr,
	})
	_ = in.Close()
	_ = stdout.Close()
	serveCallsWantExit1(t, p, &stderr)
	if got := serveCallsList(t, root); len(got) != 0 {
		t.Errorf("record directory = %q, want empty", got)
	}
}

// TestServeCallsStdinCloseDropsPending checks that closing standard input drops the connections
// in flight without an answer.
func TestServeCallsStdinCloseDropsPending(t *testing.T) {
	g := serveCallsStartRig(t, 1000, serveCallsPumpConfig{})
	var results []<-chan serveCallsClientResult
	for i := range 2 {
		results = append(results, serveCallsCallAsync(g.root, fmt.Sprintf("svc-%d", i), nil))
		g.next()
	}
	g.proc.closeStdin()
	if code := g.proc.wait(); code != 0 {
		t.Fatalf("exit code = %d, want 0", code)
	}
	for i, ch := range results {
		if res := serveCallsAwait(t, ch); res.err != nil || len(res.raw) != 0 {
			t.Errorf("client %d read % x, %v; want the connection closed with nothing", i, res.raw, res.err)
		}
	}
}
