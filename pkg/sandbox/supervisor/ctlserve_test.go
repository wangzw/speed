//go:build linux

package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/sandbox/internal/wire"
)

// ctlServeFake is a ctlServeControl that records what it is asked and answers fixed codes.
type ctlServeFake struct {
	mu         sync.Mutex
	inputCode  wire.Code
	closeCode  wire.Code
	resizeCode wire.Code
	input      [][]byte
	resized    []wire.TTYSize
	closes     int
	cancels    int
	discards   int

	// block, when set, makes Input wait for it to close (or for its context to end).
	block     chan struct{}
	started   chan struct{}
	abandoned chan struct{}
}

func newCtlServeFake() *ctlServeFake {
	return &ctlServeFake{inputCode: wire.CodeOK, closeCode: wire.CodeOK, resizeCode: wire.CodeOK}
}

func (f *ctlServeFake) Input(ctx context.Context, p []byte) (int, wire.Code) {
	f.mu.Lock()
	code, block := f.inputCode, f.block
	f.mu.Unlock()
	if len(p) == 0 || code != wire.CodeOK {
		return 0, code
	}
	if block != nil {
		f.started <- struct{}{}
		select {
		case <-ctx.Done():
			close(f.abandoned)
			return 0, wire.CodeOK
		case <-block:
		}
	}
	f.mu.Lock()
	f.input = append(f.input, bytes.Clone(p))
	f.mu.Unlock()
	return len(p), wire.CodeOK
}

func (f *ctlServeFake) CloseInput() wire.Code {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closes++
	return f.closeCode
}

func (f *ctlServeFake) Resize(size wire.TTYSize) wire.Code {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.resized = append(f.resized, size)
	return f.resizeCode
}

func (f *ctlServeFake) Cancel() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cancels++
}

func (f *ctlServeFake) Discard() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.discards++
}

func (f *ctlServeFake) counts() (closes, cancels, discards int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.closes, f.cancels, f.discards
}

// ctlServeDir returns a command directory whose absolute path is longer than a socket path
// may be.
func ctlServeDir(t *testing.T, deep bool) string {
	t.Helper()
	dir := t.TempDir()
	if deep {
		dir = filepath.Join(dir, strings.Repeat("a", 60), strings.Repeat("b", 60))
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func ctlServeStart(t *testing.T, dir string, fake *ctlServeFake) *ctlServe {
	t.Helper()
	s, err := ctlServeListen(dir)
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(s.close)
	if fake != nil {
		s.serve(fake)
	}
	return s
}

// ctlServeDial connects the way a caller does, through a descriptor of the command directory.
func ctlServeDial(t *testing.T, dir string) net.Conn {
	t.Helper()
	d, err := os.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	conn, err := net.Dial("unix", fmt.Sprintf("/proc/self/fd/%d/%s", d.Fd(), wire.CtlSocket))
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func ctlServeSendFrame(t *testing.T, conn net.Conn, f wire.Frame) {
	t.Helper()
	if err := wire.WriteFrame(conn, f); err != nil {
		t.Fatalf("write frame: %v", err)
	}
}

// ctlServeSendFrameUnlessClosed sends f and reports whether the server had already closed the
// connection. Any other write error fails the test.
func ctlServeSendFrameUnlessClosed(t *testing.T, conn net.Conn, f wire.Frame) (closed bool) {
	t.Helper()
	err := wire.WriteFrame(conn, f)
	if errors.Is(err, syscall.EPIPE) || errors.Is(err, syscall.ECONNRESET) {
		return true
	}
	if err != nil {
		t.Fatalf("write frame: %v", err)
	}
	return false
}

func ctlServeSendRequest(t *testing.T, conn net.Conn, req wire.CtlRequest) {
	t.Helper()
	p, err := wire.EncodeHeader(req)
	if err != nil {
		t.Fatal(err)
	}
	ctlServeSendFrame(t, conn, wire.Frame{Kind: wire.KindHeader, Payload: p})
}

func ctlServeReadFrame(t *testing.T, conn net.Conn) wire.Frame {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(coretest.Scale(10 * time.Second)))
	f, err := wire.ReadFrame(conn, wire.MaxHeaderPayload)
	if err != nil {
		t.Fatalf("read frame: %v", err)
	}
	return f
}

// ctlServeReadReply reads a reply header and its end frame.
func ctlServeReadReply(t *testing.T, conn net.Conn, op wire.CtlOp) wire.CtlResponse {
	t.Helper()
	f := ctlServeReadFrame(t, conn)
	if f.Kind != wire.KindHeader {
		t.Fatalf("reply starts with a %q frame", byte(f.Kind))
	}
	resp, err := wire.DecodeCtlResponse(f.Payload, op)
	if err != nil {
		t.Fatalf("decode reply: %v", err)
	}
	if end := ctlServeReadFrame(t, conn); end.Kind != wire.KindEnd {
		t.Fatalf("reply ends with a %q frame", byte(end.Kind))
	}
	return resp
}

// ctlServeCall sends a header-only request and an end frame and reads the reply.
func ctlServeCall(t *testing.T, dir string, req wire.CtlRequest) wire.CtlResponse {
	t.Helper()
	conn := ctlServeDial(t, dir)
	ctlServeSendRequest(t, conn, req)
	ctlServeSendFrame(t, conn, wire.Frame{Kind: wire.KindEnd})
	return ctlServeReadReply(t, conn, req.Op)
}

// TestCtlServeLongRecordPath checks that the ctl server listens on a socket under a record
// directory whose path exceeds the Unix socket path limit, and that a second listener on the same
// directory is refused.
func TestCtlServeLongRecordPath(t *testing.T) {
	dir := ctlServeDir(t, true)
	if len(dir) <= 108 {
		t.Fatalf("directory path is %d bytes, want over 108", len(dir))
	}
	ctlServeStart(t, dir, newCtlServeFake())
	if resp := ctlServeCall(t, dir, wire.CtlRequest{Op: wire.CtlCancel}); resp.Code != wire.CodeOK {
		t.Fatalf("cancel answered %q", resp.Code)
	}
	if _, err := ctlServeListen(dir); err == nil {
		t.Fatal("a second listener on the same directory succeeded")
	}
}

// TestCtlServeProbeConnection checks that a connection that sends nothing, whether it closes at
// once or stays open, neither reaches the control nor holds up other requests.
func TestCtlServeProbeConnection(t *testing.T) {
	dir := ctlServeDir(t, false)
	fake := newCtlServeFake()
	ctlServeStart(t, dir, fake)

	probe := ctlServeDial(t, dir)
	if err := probe.Close(); err != nil {
		t.Fatal(err)
	}
	// A connection that sends nothing and stays open does not hold the others up.
	ctlServeDial(t, dir)

	if resp := ctlServeCall(t, dir, wire.CtlRequest{Op: wire.CtlDiscard}); resp.Code != wire.CodeOK {
		t.Fatalf("discard answered %q", resp.Code)
	}
	if closes, cancels, discards := fake.counts(); closes != 0 || cancels != 0 || discards != 1 {
		t.Fatalf("control calls: close %d, cancel %d, discard %d; want only the discard", closes, cancels, discards)
	}
}

// TestCtlServeInputAcksEachFrame checks that an input call acknowledges every data frame with the
// running byte total, passes the data to the command's standard input in order, and replies with
// the total written once the end frame arrives.
func TestCtlServeInputAcksEachFrame(t *testing.T) {
	dir := ctlServeDir(t, false)
	fake := newCtlServeFake()
	ctlServeStart(t, dir, fake)

	for call := range 2 {
		conn := ctlServeDial(t, dir)
		ctlServeSendRequest(t, conn, wire.CtlRequest{Op: wire.CtlInput})
		var total int64
		for _, chunk := range []string{"hello ", "world", "!"} {
			ctlServeSendFrame(t, conn, wire.Frame{Kind: wire.KindData, Payload: []byte(chunk)})
			total += int64(len(chunk))
			ack := ctlServeReadFrame(t, conn)
			if ack.Kind != wire.KindAck {
				t.Fatalf("call %d: got a %q frame, want an ack", call, byte(ack.Kind))
			}
			got, err := wire.DecodeAck(ack.Payload)
			if err != nil || got != total {
				t.Fatalf("call %d: ack %d, %v; want %d", call, got, err, total)
			}
		}
		ctlServeSendFrame(t, conn, wire.Frame{Kind: wire.KindEnd})
		resp := ctlServeReadReply(t, conn, wire.CtlInput)
		if resp.Code != wire.CodeOK || resp.Written != total {
			t.Fatalf("call %d: reply %+v, want ok with %d written", call, resp, total)
		}
	}

	fake.mu.Lock()
	defer fake.mu.Unlock()
	var all []byte
	for _, p := range fake.input {
		all = append(all, p...)
	}
	if want := strings.Repeat("hello world!", 2); string(all) != want {
		t.Fatalf("standard input got %q, want %q", all, want)
	}
}

// TestCtlServeInputAbandonsOnDisconnect checks that an input write blocked on the command is
// abandoned when the client closes its side, and that the abandoned frame is neither recorded as
// written nor answered.
func TestCtlServeInputAbandonsOnDisconnect(t *testing.T) {
	dir := ctlServeDir(t, false)
	fake := newCtlServeFake()
	fake.block = make(chan struct{})
	fake.started = make(chan struct{}, 1)
	fake.abandoned = make(chan struct{})
	ctlServeStart(t, dir, fake)
	t.Cleanup(func() {
		select {
		case <-fake.abandoned:
		default:
			close(fake.block)
		}
	})

	conn := ctlServeDial(t, dir)
	ctlServeSendRequest(t, conn, wire.CtlRequest{Op: wire.CtlInput})
	ctlServeSendFrame(t, conn, wire.Frame{Kind: wire.KindData, Payload: []byte("pending")})
	wait := coretest.Scale(10 * time.Second)
	select {
	case <-fake.started:
	case <-time.After(wait):
		t.Fatal("the write did not start")
	}
	// Half-close, so that the absence of an answer can be observed.
	closer, ok := conn.(interface{ CloseWrite() error })
	if !ok {
		t.Fatalf("%T has no CloseWrite", conn)
	}
	if err := closer.CloseWrite(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-fake.abandoned:
	case <-time.After(wait):
		t.Fatal("the write was not abandoned after the connection closed")
	}
	_ = conn.SetReadDeadline(time.Now().Add(wait))
	if f, err := wire.ReadFrame(conn, wire.MaxHeaderPayload); !errors.Is(err, io.EOF) {
		t.Fatalf("after the abandoned write the server sent frame %q %q, error %v; want no frame and io.EOF", byte(f.Kind), f.Payload, err)
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if len(fake.input) != 0 {
		t.Fatalf("an abandoned frame was recorded as written: %q", fake.input)
	}
}

// TestCtlServeCodesPerOp checks that each ctl operation answers with the code its control returns,
// that a resize with a zero dimension is refused as invalid without reaching the control, and that
// cancel and discard are idempotent.
func TestCtlServeCodesPerOp(t *testing.T) {
	dir := ctlServeDir(t, false)
	fake := newCtlServeFake()
	ctlServeStart(t, dir, fake)

	set := func(f func()) {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		f()
	}
	size := wire.TTYSize{Rows: 30, Cols: 100}

	inputWith := func(data string) wire.CtlResponse {
		conn := ctlServeDial(t, dir)
		ctlServeSendRequest(t, conn, wire.CtlRequest{Op: wire.CtlInput})
		if data != "" {
			ctlServeSendFrame(t, conn, wire.Frame{Kind: wire.KindData, Payload: []byte(data)})
			if ack := ctlServeReadFrame(t, conn); ack.Kind != wire.KindAck {
				// An answer in place of the ack ends the call.
				resp, err := wire.DecodeCtlResponse(ack.Payload, wire.CtlInput)
				if err != nil {
					t.Fatal(err)
				}
				return resp
			}
		}
		ctlServeSendFrame(t, conn, wire.Frame{Kind: wire.KindEnd})
		return ctlServeReadReply(t, conn, wire.CtlInput)
	}

	for _, code := range []wire.Code{wire.CodeOK, wire.CodeNoInput, wire.CodeFinished} {
		set(func() { fake.inputCode = code })
		if got := inputWith("x"); got.Code != code {
			t.Errorf("input with data answered %q, want %q", got.Code, code)
		}
		if got := inputWith(""); got.Code != code || got.Written != 0 {
			t.Errorf("input without data answered %+v, want %q", got, code)
		}
	}
	for _, code := range []wire.Code{wire.CodeOK, wire.CodeNoInput, wire.CodeInvalid, wire.CodeFinished} {
		set(func() { fake.closeCode = code })
		if got := ctlServeCall(t, dir, wire.CtlRequest{Op: wire.CtlClose}); got.Code != code {
			t.Errorf("close answered %q, want %q", got.Code, code)
		}
	}
	for _, code := range []wire.Code{wire.CodeOK, wire.CodeNoTTY, wire.CodeFinished} {
		set(func() { fake.resizeCode = code })
		got := ctlServeCall(t, dir, wire.CtlRequest{Op: wire.CtlResize, TTY: size})
		if got.Code != code {
			t.Errorf("resize answered %q, want %q", got.Code, code)
		}
	}
	for _, zero := range []wire.TTYSize{{Rows: 0, Cols: 80}, {Rows: 24, Cols: 0}} {
		conn := ctlServeDial(t, dir)
		ctlServeSendRequest(t, conn, wire.CtlRequest{Op: wire.CtlResize, TTY: zero})
		// The server rejects the size from the header alone and may close before the end frame.
		ctlServeSendFrameUnlessClosed(t, conn, wire.Frame{Kind: wire.KindEnd})
		if got := ctlServeReadReply(t, conn, wire.CtlResize); got.Code != wire.CodeInvalid {
			t.Errorf("resize to %+v answered %q, want invalid", zero, got.Code)
		}
	}
	for range 2 {
		if got := ctlServeCall(t, dir, wire.CtlRequest{Op: wire.CtlCancel}); got.Code != wire.CodeOK {
			t.Errorf("cancel answered %q", got.Code)
		}
		if got := ctlServeCall(t, dir, wire.CtlRequest{Op: wire.CtlDiscard}); got.Code != wire.CodeOK {
			t.Errorf("discard answered %q", got.Code)
		}
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if len(fake.resized) != 3 || fake.resized[0] != size {
		t.Errorf("control saw resizes %v, want three of %+v and none of the zero sizes", fake.resized, size)
	}
	if fake.cancels != 2 || fake.discards != 2 {
		t.Errorf("control saw %d cancels and %d discards, want 2 and 2", fake.cancels, fake.discards)
	}
}

// TestCtlServeRejectsMalformedHeader checks that a request that is malformed, whether in its
// header, its frame kinds or its missing end frame, is answered as invalid and never reaches the
// control.
func TestCtlServeRejectsMalformedHeader(t *testing.T) {
	dir := ctlServeDir(t, false)
	fake := newCtlServeFake()
	ctlServeStart(t, dir, fake)

	for name, f := range map[string]wire.Frame{
		"not json":          {Kind: wire.KindHeader, Payload: []byte("{")},
		"unknown operation": {Kind: wire.KindHeader, Payload: []byte(`{"op":"reboot","tty":{"rows":0,"cols":0}}`)},
		"unknown field":     {Kind: wire.KindHeader, Payload: []byte(`{"op":"cancel","tty":{"rows":0,"cols":0},"x":1}`)},
		"size on cancel":    {Kind: wire.KindHeader, Payload: []byte(`{"op":"cancel","tty":{"rows":1,"cols":1}}`)},
		"trailing content":  {Kind: wire.KindHeader, Payload: []byte(`{"op":"cancel","tty":{"rows":0,"cols":0}} {}`)},
		"data first":        {Kind: wire.KindData, Payload: []byte("x")},
	} {
		conn := ctlServeDial(t, dir)
		ctlServeSendFrame(t, conn, f)
		fr := ctlServeReadFrame(t, conn)
		var resp wire.CtlResponse
		if err := wire.DecodeHeader(fr.Payload, &resp); err != nil || resp.Code != wire.CodeInvalid {
			t.Errorf("%s: reply %q, %v; want invalid", name, fr.Payload, err)
		}
	}
	// An unknown frame kind is not a frame at all.
	conn := ctlServeDial(t, dir)
	if _, err := conn.Write([]byte{'Z', 0, 0, 0, 0}); err != nil {
		t.Fatal(err)
	}
	fr := ctlServeReadFrame(t, conn)
	var resp wire.CtlResponse
	if err := wire.DecodeHeader(fr.Payload, &resp); err != nil || resp.Code != wire.CodeInvalid {
		t.Errorf("unknown kind: reply %q, %v; want invalid", fr.Payload, err)
	}
	// A request whose end frame is replaced by something else is invalid too.
	conn = ctlServeDial(t, dir)
	ctlServeSendRequest(t, conn, wire.CtlRequest{Op: wire.CtlCancel})
	ctlServeSendFrame(t, conn, wire.Frame{Kind: wire.KindData, Payload: []byte("x")})
	fr = ctlServeReadFrame(t, conn)
	if err := wire.DecodeHeader(fr.Payload, &resp); err != nil || resp.Code != wire.CodeInvalid {
		t.Errorf("missing end frame: reply %q, %v; want invalid", fr.Payload, err)
	}
	if closes, cancels, discards := fake.counts(); closes+cancels+discards != 0 {
		t.Fatalf("a rejected request reached the control: %d %d %d", closes, cancels, discards)
	}
}

// TestCtlServeOneRequestPerConnection checks that a connection serves exactly one request, so a
// second request sent on it is ignored and the connection is closed after the reply.
func TestCtlServeOneRequestPerConnection(t *testing.T) {
	dir := ctlServeDir(t, false)
	fake := newCtlServeFake()
	ctlServeStart(t, dir, fake)

	conn := ctlServeDial(t, dir)
	ctlServeSendRequest(t, conn, wire.CtlRequest{Op: wire.CtlCancel})
	ctlServeSendFrame(t, conn, wire.Frame{Kind: wire.KindEnd})
	// The server may already have answered and closed, which refuses this second request.
	discard, err := wire.EncodeHeader(wire.CtlRequest{Op: wire.CtlDiscard})
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []wire.Frame{{Kind: wire.KindHeader, Payload: discard}, {Kind: wire.KindEnd}} {
		if ctlServeSendFrameUnlessClosed(t, conn, f) {
			break
		}
	}
	if resp := ctlServeReadReply(t, conn, wire.CtlCancel); resp.Code != wire.CodeOK {
		t.Fatalf("cancel answered %q", resp.Code)
	}
	_ = conn.SetReadDeadline(time.Now().Add(coretest.Scale(10 * time.Second)))
	if _, err := conn.Read(make([]byte, 1)); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("the connection stayed open after its one reply: %v", err)
	}
	if _, cancels, discards := fake.counts(); cancels != 1 || discards != 0 {
		t.Fatalf("control saw %d cancels and %d discards, want 1 and 0", cancels, discards)
	}
}

// TestCtlServeQueuesUntilServing checks that connections made before the control is attached wait
// unanswered and are served once serving begins, and that closing the server without ever serving
// closes them unanswered.
func TestCtlServeQueuesUntilServing(t *testing.T) {
	dir := ctlServeDir(t, false)
	s := ctlServeStart(t, dir, nil)

	conn := ctlServeDial(t, dir)
	ctlServeSendRequest(t, conn, wire.CtlRequest{Op: wire.CtlCancel})
	ctlServeSendFrame(t, conn, wire.Frame{Kind: wire.KindEnd})
	_ = conn.SetReadDeadline(time.Now().Add(coretest.Scale(300 * time.Millisecond)))
	if _, err := conn.Read(make([]byte, 1)); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("the request was answered or dropped before serving began: %v", err)
	}

	fake := newCtlServeFake()
	s.serve(fake)
	if resp := ctlServeReadReply(t, conn, wire.CtlCancel); resp.Code != wire.CodeOK {
		t.Fatalf("queued cancel answered %q", resp.Code)
	}
	if _, cancels, _ := fake.counts(); cancels != 1 {
		t.Fatalf("control saw %d cancels, want 1", cancels)
	}

	// Closing without ever serving closes what is queued, unanswered.
	dir2 := ctlServeDir(t, false)
	s2 := ctlServeStart(t, dir2, nil)
	queued := ctlServeDial(t, dir2)
	ctlServeSendRequest(t, queued, wire.CtlRequest{Op: wire.CtlCancel})
	ctlServeSendFrame(t, queued, wire.Frame{Kind: wire.KindEnd})
	s2.close()
	_ = queued.SetReadDeadline(time.Now().Add(coretest.Scale(10 * time.Second)))
	if n, err := queued.Read(make([]byte, 1)); n != 0 || err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("the queued connection got %d bytes and %v, want it closed unanswered", n, err)
	}
}

// TestCtlServeCloseRemovesSocket checks that closing the ctl server twice removes the socket file,
// refuses further connections and frees the directory for a new listener.
func TestCtlServeCloseRemovesSocket(t *testing.T) {
	dir := ctlServeDir(t, false)
	s := ctlServeStart(t, dir, newCtlServeFake())
	sock := filepath.Join(dir, wire.CtlSocket)
	if info, err := os.Lstat(sock); err != nil || info.Mode().Type() != os.ModeSocket {
		t.Fatalf("socket file: %v, %v", info, err)
	}
	s.close()
	s.close()
	if _, err := os.Lstat(sock); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("socket file after close: %v", err)
	}
	d, err := os.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	_, err = net.Dial("unix", fmt.Sprintf("/proc/self/fd/%d/%s", d.Fd(), wire.CtlSocket))
	if !errors.Is(err, syscall.ENOENT) && !errors.Is(err, syscall.ECONNREFUSED) {
		t.Fatalf("dial after close: %v, want ENOENT or ECONNREFUSED", err)
	}
	// The directory is free again.
	again, err := ctlServeListen(dir)
	if err != nil {
		t.Fatalf("listen after close: %v", err)
	}
	again.close()
}

// ctlServeAcceptError is the error a listener's Accept returns when accept4 fails with errno.
func ctlServeAcceptError(errno syscall.Errno) error {
	return &net.OpError{Op: "accept", Net: "unix", Err: os.NewSyscallError("accept4", errno)}
}

// TestCtlServeAcceptRetriesTransientErrors checks that transient accept errors such as running out
// of file descriptors are retried with a growing delay until a connection is served, and that
// closing the server does not wait out that delay.
func TestCtlServeAcceptRetriesTransientErrors(t *testing.T) {
	dir := ctlServeDir(t, false)
	s := ctlServeStart(t, dir, nil)
	injected := []error{
		ctlServeAcceptError(syscall.EMFILE),
		ctlServeAcceptError(syscall.ENOMEM),
		ctlServeAcceptError(syscall.EMFILE),
	}
	var calls int
	s.nextConn = func() (net.Conn, error) {
		if calls < len(injected) {
			calls++
			return nil, injected[calls-1]
		}
		return s.ln.Accept()
	}
	fake := newCtlServeFake()
	s.serve(fake)
	if resp := ctlServeCall(t, dir, wire.CtlRequest{Op: wire.CtlCancel}); resp.Code != wire.CodeOK {
		t.Fatalf("cancel after accept errors answered %q", resp.Code)
	}
	if _, cancels, _ := fake.counts(); cancels != 1 {
		t.Fatalf("control saw %d cancels, want 1", cancels)
	}

	// close does not wait out the retry delay. The listener keeps failing until the delay
	// between two attempts has grown past wrongAfter; a close that slept through the next
	// delay would take at least that long.
	const wrongAfter = 600 * time.Millisecond
	dir2 := ctlServeDir(t, false)
	s2 := ctlServeStart(t, dir2, nil)
	grown := make(chan time.Duration, 1)
	var last time.Time
	s2.nextConn = func() (net.Conn, error) {
		now := time.Now()
		if gap := now.Sub(last); !last.IsZero() && gap >= wrongAfter {
			select {
			case grown <- gap:
			default:
			}
		}
		last = now
		return nil, ctlServeAcceptError(syscall.EMFILE)
	}
	s2.serve(newCtlServeFake())
	var gap time.Duration
	select {
	case gap = <-grown:
	case <-time.After(coretest.Scale(10 * time.Second)):
		t.Fatalf("the delay between accept attempts never reached %v", wrongAfter)
	}
	bound := coretest.DeclaredAgainst(t, 0, 100*time.Millisecond, gap)
	start := time.Now()
	s2.close()
	if took := time.Since(start); took > bound {
		t.Fatalf("close took %v during the retry delay, want at most %v", took, bound)
	}
}
