//go:build linux

package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/sandbox/internal/wire"
)

// serveCallsRootEnv names the record directory of a helper process.
const serveCallsRootEnv = "SPEED_SERVE_CALLS_TEST_ROOT"

func init() {
	startHelperRoles["serve-calls-threads"] = func() int {
		runtime.GOMAXPROCS(4)
		serveCallsHandler(context.Background(), invocation{
			Root:   os.Getenv(serveCallsRootEnv),
			Stdin:  bytes.NewReader(nil),
			Stdout: io.Discard,
			Stderr: os.Stderr,
		})
		// GOMAXPROCS returns the setting it replaces, which is the one the handler left.
		return runtime.GOMAXPROCS(4)
	}
}

// serveCallsFake is the peer the tests put in the place of the request round trip.
type serveCallsFake struct {
	name string
	// hold keeps serve running until serve-calls exits.
	hold    bool
	serveFn func(ctx context.Context, conn net.Conn)
	ran     chan *serveCallsRun
	run     *serveCallsRun

	mu      sync.Mutex
	replies []wire.CallReply
	closed  int
}

func serveCallsNewFake(name string, hold bool) *serveCallsFake {
	return &serveCallsFake{name: name, hold: hold, ran: make(chan *serveCallsRun, 1)}
}

func (p *serveCallsFake) serve(ctx context.Context, conn net.Conn) {
	if p.serveFn != nil {
		p.serveFn(ctx, conn)
		return
	}
	_, _ = conn.Write([]byte(p.name))
	if p.hold {
		<-ctx.Done()
	}
}

func (p *serveCallsFake) reply(r wire.CallReply) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.replies = append(p.replies, r)
}

func (p *serveCallsFake) close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closed++
}

func (p *serveCallsFake) snapshot() (replies []wire.CallReply, closed int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.replies), p.closed
}

// serveCallsProc is one serveCalls run with its standard input held by the test.
type serveCallsProc struct {
	t      *testing.T
	in     *io.PipeWriter
	stderr bytes.Buffer
	done   chan struct{}
	code   int
}

// serveCallsStart runs serveCalls on root with peer as its peer, unless opts names another.
// Standard output goes to stdout, or nowhere when that is nil.
func serveCallsStart(t *testing.T, root string, peer *serveCallsFake, opts serveCallsOptions, stdout io.Writer) *serveCallsProc {
	t.Helper()
	pr, pw := io.Pipe()
	p := &serveCallsProc{t: t, in: pw, done: make(chan struct{})}
	if stdout == nil {
		stdout = io.Discard
	}
	if opts.NewPeer == nil {
		opts.NewPeer = func(r *serveCallsRun) serveCallsPeer {
			peer.run = r
			peer.ran <- r
			return peer
		}
	}
	go func() {
		defer close(p.done)
		p.code = serveCalls(context.Background(), invocation{Root: root, Stdin: pr, Stdout: stdout, Stderr: &p.stderr}, opts)
		_ = pr.CloseWithError(io.ErrClosedPipe)
	}()
	t.Cleanup(func() {
		_ = pw.Close()
		select {
		case <-p.done:
		case <-time.After(coretest.Scale(10 * time.Second)):
			t.Error("serve-calls did not exit when the test ended")
		}
	})
	return p
}

// wait returns the exit code once serveCalls has returned.
func (p *serveCallsProc) wait() int {
	p.t.Helper()
	select {
	case <-p.done:
		return p.code
	case <-time.After(coretest.Scale(10 * time.Second)):
		p.t.Fatal("serve-calls did not exit")
		return -1
	}
}

func (p *serveCallsProc) init(callLimit int64) {
	p.t.Helper()
	payload, err := wire.EncodeMessage(wire.ServeCallsRequest{CallLimit: callLimit})
	if err != nil {
		p.t.Fatal(err)
	}
	p.frame(wire.KindHeader, payload)
}

func (p *serveCallsProc) frame(k wire.Kind, payload []byte) {
	p.t.Helper()
	if err := wire.WriteFrame(p.in, wire.Frame{Kind: k, Payload: payload}); err != nil {
		p.t.Fatalf("writing a %q frame: %v", byte(k), err)
	}
}

func (p *serveCallsProc) raw(b []byte) {
	p.t.Helper()
	if _, err := p.in.Write(b); err != nil {
		p.t.Fatalf("writing standard input: %v", err)
	}
}

func (p *serveCallsProc) closeStdin() { _ = p.in.Close() }

func serveCallsDial(root string) (net.Conn, error) {
	dir, err := os.Open(root)
	if err != nil {
		return nil, err
	}
	defer func() { _ = dir.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), coretest.Scale(5*time.Second))
	defer cancel()
	var d net.Dialer
	return d.DialContext(ctx, "unix", lostPath(dir, wire.CallsSocket))
}

// serveCallsAnswer connects to the socket and returns the one byte the peer behind it writes, or
// the empty string when there is no connection or no byte.
func serveCallsAnswer(root string) string {
	conn, err := serveCallsDial(root)
	if err != nil {
		return ""
	}
	defer func() { _ = conn.Close() }()
	_ = conn.SetReadDeadline(time.Now().Add(coretest.Scale(5 * time.Second)))
	var b [1]byte
	if _, err := io.ReadFull(conn, b[:]); err != nil {
		return ""
	}
	return string(b[:])
}

func serveCallsWaitAnswer(t *testing.T, root, want string) {
	t.Helper()
	deadline := time.Now().Add(coretest.Scale(10 * time.Second))
	for serveCallsAnswer(root) != want {
		if time.Now().After(deadline) {
			t.Fatalf("no connection was answered by %q", want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func serveCallsList(t *testing.T, root string) []string {
	t.Helper()
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	names := []string{}
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func serveCallsDeepDir(t *testing.T) string {
	t.Helper()
	root := queryDeepRoot(t)
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	return root
}

// TestServeCallsReplacesSocket checks that a second serve-calls takes over the socket for every
// new connection, leaves the first one's open connections alone, and that neither exit removes
// the other's socket.
func TestServeCallsReplacesSocket(t *testing.T) {
	root := t.TempDir()
	a := serveCallsStart(t, root, serveCallsNewFake("A", true), serveCallsOptions{}, nil)
	a.init(1000)
	serveCallsWaitAnswer(t, root, "A")
	old, err := serveCallsDial(root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = old.Close() }()
	var b1 [1]byte
	_ = old.SetReadDeadline(time.Now().Add(coretest.Scale(5 * time.Second)))
	if _, err := io.ReadFull(old, b1[:]); err != nil || string(b1[:]) != "A" {
		t.Fatalf("first connection: read %q, %v; want A", b1[:], err)
	}

	b := serveCallsStart(t, root, serveCallsNewFake("B", false), serveCallsOptions{}, nil)
	b.init(1000)
	serveCallsWaitAnswer(t, root, "B")
	for range 5 {
		if got := serveCallsAnswer(root); got != "B" {
			t.Fatalf("a new connection after the replacement was answered by %q, want B", got)
		}
	}
	_ = old.SetReadDeadline(time.Now().Add(coretest.Scale(200 * time.Millisecond)))
	if _, err := old.Read(b1[:]); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("the open connection to the first serve-calls: read error %v, want it left open", err)
	}

	a.closeStdin()
	if code := a.wait(); code != 0 {
		t.Fatalf("first serve-calls exit code = %d, want 0", code)
	}
	_ = old.SetReadDeadline(time.Now().Add(coretest.Scale(5 * time.Second)))
	if _, err := old.Read(b1[:]); !errors.Is(err, io.EOF) {
		t.Errorf("the open connection after the first serve-calls exited: read error %v, want EOF", err)
	}
	if got := serveCallsAnswer(root); got != "B" {
		t.Fatalf("after the first serve-calls exited the socket is answered by %q, want B", got)
	}

	b.closeStdin()
	if code := b.wait(); code != 0 {
		t.Fatalf("second serve-calls exit code = %d, want 0", code)
	}
	if got := serveCallsList(t, root); len(got) != 0 {
		t.Errorf("record directory after both exited = %q, want empty", got)
	}
}

// TestServeCallsLeavesNoTempName checks that the name the socket is bound under is gone once the
// socket is in place, and after a failed bind, and that a file already at that name is not removed.
func TestServeCallsLeavesNoTempName(t *testing.T) {
	root := t.TempDir()
	a := serveCallsStart(t, root, serveCallsNewFake("A", false), serveCallsOptions{}, nil)
	a.init(1000)
	serveCallsWaitAnswer(t, root, "A")
	if got := serveCallsList(t, root); !slices.Equal(got, []string{wire.CallsSocket}) {
		t.Errorf("record directory while serving = %q, want only %q", got, wire.CallsSocket)
	}
	a.closeStdin()
	if code := a.wait(); code != 0 {
		t.Fatalf("exit code = %d, want 0", code)
	}
	if got := serveCallsList(t, root); len(got) != 0 {
		t.Errorf("record directory after exit = %q, want empty", got)
	}

	squatted := t.TempDir()
	if err := os.WriteFile(filepath.Join(squatted, "squat"), []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	b := serveCallsStart(t, squatted, serveCallsNewFake("B", false), serveCallsOptions{TempName: func() string { return "squat" }}, nil)
	b.init(1000)
	if code := b.wait(); code != 1 {
		t.Fatalf("exit code with the temporary name taken = %d, want 1", code)
	}
	entryOneLine(t, b.stderr.String())
	if got := serveCallsList(t, squatted); !slices.Equal(got, []string{"squat"}) {
		t.Errorf("record directory after the failed bind = %q, want only the file that was there", got)
	}
	if data, err := os.ReadFile(filepath.Join(squatted, "squat")); err != nil || string(data) != "mine" {
		t.Errorf("the file at the temporary name = %q, %v; want it untouched", data, err)
	}
}

// TestServeCallsRenameFailureExits1 checks that a directory in the place of the socket makes
// serve-calls exit with 1 and one line on standard error, and leaves neither a temporary name nor a
// change to that directory.
func TestServeCallsRenameFailureExits1(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, wire.CallsSocket), 0o755); err != nil {
		t.Fatal(err)
	}
	p := serveCallsStart(t, root, serveCallsNewFake("A", false), serveCallsOptions{}, nil)
	p.init(1000)
	if code := p.wait(); code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	entryOneLine(t, p.stderr.String())
	if !strings.Contains(p.stderr.String(), wire.CallsSocket) {
		t.Errorf("standard error %q does not name the socket", p.stderr.String())
	}
	if got := serveCallsList(t, root); !slices.Equal(got, []string{wire.CallsSocket}) {
		t.Errorf("record directory = %q, want only the directory that was there", got)
	}
	if info, err := os.Lstat(filepath.Join(root, wire.CallsSocket)); err != nil || !info.IsDir() {
		t.Errorf("the directory at the socket's place: %v, %v", info, err)
	}
}

// TestServeCallsDeepRoot checks that a record directory whose socket path is over the Unix path
// limit still gets a socket that can be connected to.
func TestServeCallsDeepRoot(t *testing.T) {
	root := serveCallsDeepDir(t)
	if n := len(filepath.Join(root, wire.CallsSocket)); n <= 107 {
		t.Fatalf("socket path is %d bytes, want one over the limit", n)
	}
	p := serveCallsStart(t, root, serveCallsNewFake("A", false), serveCallsOptions{}, nil)
	p.init(1000)
	serveCallsWaitAnswer(t, root, "A")
	p.closeStdin()
	if code := p.wait(); code != 0 {
		t.Fatalf("exit code = %d, want 0", code)
	}
}

// TestServeCallsExitsOnStdinClose checks that closing standard input ends serve-calls with 0,
// removes the socket, closes the connections still open and closes the peer.
func TestServeCallsExitsOnStdinClose(t *testing.T) {
	root := t.TempDir()
	peer := serveCallsNewFake("A", true)
	p := serveCallsStart(t, root, peer, serveCallsOptions{}, nil)
	p.init(1000)
	serveCallsWaitAnswer(t, root, "A")
	conn, err := serveCallsDial(root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	var b [1]byte
	_ = conn.SetReadDeadline(time.Now().Add(coretest.Scale(5 * time.Second)))
	if _, err := io.ReadFull(conn, b[:]); err != nil {
		t.Fatal(err)
	}

	p.closeStdin()
	if code := p.wait(); code != 0 {
		t.Fatalf("exit code = %d, want 0", code)
	}
	if p.stderr.Len() != 0 {
		t.Errorf("standard error = %q, want nothing", p.stderr.String())
	}
	if _, err := os.Lstat(filepath.Join(root, wire.CallsSocket)); !os.IsNotExist(err) {
		t.Errorf("socket after exit: %v, want it removed", err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(coretest.Scale(5 * time.Second)))
	if _, err := conn.Read(b[:]); !errors.Is(err, io.EOF) {
		t.Errorf("open connection after exit: read error %v, want EOF", err)
	}
	if _, closed := peer.snapshot(); closed != 1 {
		t.Errorf("peer closed %d times, want once", closed)
	}
}

// TestServeCallsRejectsBadInit checks that a standard input that ends before the initial frame is
// a clean exit, that any other initial frame that is missing or wrong ends serve-calls with 1 and one
// line on standard error, and that none of them leaves a socket.
func TestServeCallsRejectsBadInit(t *testing.T) {
	header := func(body string) func(p *serveCallsProc) {
		return func(p *serveCallsProc) { p.frame(wire.KindHeader, []byte(body)) }
	}
	head := func(kind wire.Kind, n uint32) []byte {
		return binary.BigEndian.AppendUint32([]byte{byte(kind)}, n)
	}
	for name, tc := range map[string]struct {
		send func(p *serveCallsProc)
		code int
	}{
		"closed before the frame": {func(*serveCallsProc) {}, 0},
		"call limit 0":            {header(`{"call_limit":0}`), 1},
		"call limit missing":      {header(`{}`), 1},
		"call limit over the max": {header(`{"call_limit":4294967296}`), 1},
		"unknown field":           {header(`{"call_limit":5,"x":1}`), 1},
		"not JSON":                {header(`call_limit=5`), 1},
		"a reply frame":           {func(p *serveCallsProc) { p.frame(wire.KindReply, make([]byte, 9)) }, 1},
		"an end frame":            {func(p *serveCallsProc) { p.frame(wire.KindEnd, nil) }, 1},
		"a truncated frame":       {func(p *serveCallsProc) { p.raw([]byte{byte(wire.KindHeader), 0, 0}) }, 1},
		"an unknown kind":         {func(p *serveCallsProc) { p.raw(head('X', 0)) }, 1},
		"an oversize header":      {func(p *serveCallsProc) { p.raw(head(wire.KindHeader, wire.MaxHeaderPayload+1)) }, 1},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			peer := serveCallsNewFake("A", false)
			p := serveCallsStart(t, root, peer, serveCallsOptions{}, nil)
			tc.send(p)
			p.closeStdin()
			if code := p.wait(); code != tc.code {
				t.Fatalf("exit code = %d, want %d", code, tc.code)
			}
			if tc.code == 1 {
				entryOneLine(t, p.stderr.String())
			} else if p.stderr.Len() != 0 {
				t.Errorf("standard error = %q, want nothing", p.stderr.String())
			}
			if got := serveCallsList(t, root); len(got) != 0 {
				t.Errorf("record directory = %q, want empty", got)
			}
			select {
			case <-peer.ran:
				t.Error("a peer was made although the initial frame was refused")
			default:
			}
		})
	}
}

// TestServeCallsFailsOnBadStandardInput checks that after the initial frame a frame that is not a
// reply, a reply that does not decode, a frame over the limit and a frame cut short each end
// serve-calls with 1 and one line on standard error, and take the socket away.
func TestServeCallsFailsOnBadStandardInput(t *testing.T) {
	const callLimit = 100
	head := func(kind wire.Kind, n uint32) []byte {
		return binary.BigEndian.AppendUint32([]byte{byte(kind)}, n)
	}
	for name, send := range map[string]func(p *serveCallsProc){
		"a data frame":      func(p *serveCallsProc) { p.frame(wire.KindData, []byte("x")) },
		"a keepalive frame": func(p *serveCallsProc) { p.frame(wire.KindKeepalive, nil) },
		"a second header":   func(p *serveCallsProc) { p.frame(wire.KindHeader, []byte(`{"call_limit":5}`)) },
		"a request frame":   func(p *serveCallsProc) { p.frame(wire.KindCall, make([]byte, 12)) },
		"a short reply":     func(p *serveCallsProc) { p.frame(wire.KindReply, []byte{1, 2, 3}) },
		"an unknown code":   func(p *serveCallsProc) { p.frame(wire.KindReply, append(make([]byte, 8), 7)) },
		"an oversize reply": func(p *serveCallsProc) { p.raw(head(wire.KindReply, uint32(wire.CallFrameLimit(callLimit))+1)) },
		"a truncated reply": func(p *serveCallsProc) { p.raw(append(head(wire.KindReply, 20), 1, 2)); p.closeStdin() },
		"an unknown kind":   func(p *serveCallsProc) { p.raw(head('X', 0)) },
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			p := serveCallsStart(t, root, serveCallsNewFake("A", false), serveCallsOptions{}, nil)
			p.init(callLimit)
			serveCallsWaitAnswer(t, root, "A")
			send(p)
			if code := p.wait(); code != 1 {
				t.Fatalf("exit code = %d, want 1", code)
			}
			entryOneLine(t, p.stderr.String())
			if got := serveCallsList(t, root); len(got) != 0 {
				t.Errorf("record directory = %q, want empty", got)
			}
		})
	}
}

// TestServeCallsDeliversReplies checks that every reply frame on standard input reaches the peer,
// decoded and in order, and that the exit after them is still a clean one.
func TestServeCallsDeliversReplies(t *testing.T) {
	root := t.TempDir()
	peer := serveCallsNewFake("A", false)
	p := serveCallsStart(t, root, peer, serveCallsOptions{}, nil)
	p.init(1000)
	want := []wire.CallReply{
		{ID: 1, Code: wire.CallCodeOK, Body: []byte("answer")},
		{ID: 2, Code: wire.CallCodeFailed, Cause: "handler failed"},
		{ID: 3, Code: wire.CallCodeNoHandler, Cause: "no handler"},
	}
	for _, r := range want {
		payload, err := wire.EncodeCallReply(r)
		if err != nil {
			t.Fatal(err)
		}
		p.frame(wire.KindReply, payload)
	}
	p.closeStdin()
	if code := p.wait(); code != 0 {
		t.Fatalf("exit code = %d, want 0", code)
	}
	if got, _ := peer.snapshot(); !reflect.DeepEqual(got, want) {
		t.Errorf("replies delivered = %+v, want %+v", got, want)
	}
}

// TestServeCallsExitsOnStdoutFailure checks that a failed write to standard output ends
// serve-calls with 1 and one line on standard error, and that writes after the end fail.
func TestServeCallsExitsOnStdoutFailure(t *testing.T) {
	root := t.TempDir()
	peer := serveCallsNewFake("A", false)
	peer.serveFn = func(_ context.Context, _ net.Conn) {
		_ = peer.run.send(wire.Frame{Kind: wire.KindKeepalive})
	}
	p := serveCallsStart(t, root, peer, serveCallsOptions{}, serveCallsBrokenWriter{})
	p.init(1000)
	run := <-peer.ran
	serveCallsWaitSocket(t, root)
	conn, err := serveCallsDial(root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	if code := p.wait(); code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	entryOneLine(t, p.stderr.String())
	if !strings.Contains(p.stderr.String(), "standard output") {
		t.Errorf("standard error %q does not name standard output", p.stderr.String())
	}
	if got := serveCallsList(t, root); len(got) != 0 {
		t.Errorf("record directory = %q, want empty", got)
	}
	if err := run.send(wire.Frame{Kind: wire.KindKeepalive}); err == nil {
		t.Error("send after the run ended succeeded")
	}
}

type serveCallsBrokenWriter struct{}

func (serveCallsBrokenWriter) Write([]byte) (int, error) { return 0, syscall.EPIPE }

func serveCallsWaitSocket(t *testing.T, root string) {
	t.Helper()
	deadline := time.Now().Add(coretest.Scale(10 * time.Second))
	for {
		if info, err := os.Lstat(filepath.Join(root, wire.CallsSocket)); err == nil && info.Mode()&os.ModeSocket != 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the socket did not appear")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestServeCallsSendKeepsFramesWhole checks that frames sent from many goroutines reach standard
// output one after the other, none cut by another.
func TestServeCallsSendKeepsFramesWhole(t *testing.T) {
	const senders, perSender, size = 8, 50, 3000
	root := t.TempDir()
	peer := serveCallsNewFake("A", false)
	out, w := io.Pipe()
	p := serveCallsStart(t, root, peer, serveCallsOptions{}, w)
	p.init(1000)
	run := <-peer.ran

	var wg sync.WaitGroup
	for i := range senders {
		wg.Go(func() {
			payload := bytes.Repeat([]byte{byte('a' + i)}, size)
			for range perSender {
				if err := run.send(wire.Frame{Kind: wire.KindCall, Payload: payload}); err != nil {
					t.Error(err)
					return
				}
			}
		})
	}
	counts := map[byte]int{}
	for range senders * perSender {
		f, err := wire.ReadFrame(out, size)
		if err != nil {
			t.Fatalf("reading a frame: %v", err)
		}
		if f.Kind != wire.KindCall || len(f.Payload) != size || len(bytes.Trim(f.Payload, string(f.Payload[:1]))) != 0 {
			t.Fatalf("frame of kind %q, %d bytes, is not one sender's frame", byte(f.Kind), len(f.Payload))
		}
		counts[f.Payload[0]]++
	}
	wg.Wait()
	for i := range senders {
		if got := counts[byte('a'+i)]; got != perSender {
			t.Errorf("frames from sender %d = %d, want %d", i, got, perSender)
		}
	}
	p.closeStdin()
	if code := p.wait(); code != 0 {
		t.Fatalf("exit code = %d, want 0", code)
	}
}

// TestServeCallsAcceptErrors checks that an accept error that may pass is retried, so that the
// connection after it is still answered, and that any other accept error ends serve-calls with 1.
func TestServeCallsAcceptErrors(t *testing.T) {
	t.Run("retryable", func(t *testing.T) {
		root := t.TempDir()
		var calls atomic.Int32
		opts := serveCallsOptions{Accept: func(ln net.Listener) (net.Conn, error) {
			if calls.Add(1) <= 3 {
				return nil, &net.OpError{Op: "accept", Err: os.NewSyscallError("accept", syscall.EMFILE)}
			}
			return ln.Accept()
		}}
		p := serveCallsStart(t, root, serveCallsNewFake("A", false), opts, nil)
		p.init(1000)
		serveCallsWaitAnswer(t, root, "A")
		if n := calls.Load(); n < 4 {
			t.Errorf("accept was called %d times, want at least 4", n)
		}
		p.closeStdin()
		if code := p.wait(); code != 0 {
			t.Fatalf("exit code = %d, want 0", code)
		}
	})
	t.Run("fatal", func(t *testing.T) {
		root := t.TempDir()
		opts := serveCallsOptions{Accept: func(net.Listener) (net.Conn, error) { return nil, errors.New("boom") }}
		p := serveCallsStart(t, root, serveCallsNewFake("A", false), opts, nil)
		p.init(1000)
		if code := p.wait(); code != 1 {
			t.Fatalf("exit code = %d, want 1", code)
		}
		entryOneLine(t, p.stderr.String())
		if !strings.Contains(p.stderr.String(), "boom") {
			t.Errorf("standard error %q does not carry the cause", p.stderr.String())
		}
		if got := serveCallsList(t, root); len(got) != 0 {
			t.Errorf("record directory = %q, want empty", got)
		}
	})
}

// TestServeCallsKeepsForeignEntry checks that at exit serve-calls leaves alone whatever has taken
// the place of its socket.
func TestServeCallsKeepsForeignEntry(t *testing.T) {
	root := t.TempDir()
	p := serveCallsStart(t, root, serveCallsNewFake("A", false), serveCallsOptions{}, nil)
	p.init(1000)
	serveCallsWaitAnswer(t, root, "A")
	path := filepath.Join(root, wire.CallsSocket)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	p.closeStdin()
	if code := p.wait(); code != 0 {
		t.Fatalf("exit code = %d, want 0", code)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "mine" {
		t.Errorf("entry at the socket's place = %q, %v; want it untouched", data, err)
	}
}

// TestServeCallsIsRegistered checks that serve-calls has a handler in the program's real table.
func TestServeCallsIsRegistered(t *testing.T) {
	if !registered(wire.SubServeCalls) {
		t.Errorf("subcommand %q is not registered", wire.SubServeCalls)
	}
}

// TestServeCallsKeepsOneThread checks that the registered handler limits the Go runtime to one
// processor, whatever it was set to before.
func TestServeCallsKeepsOneThread(t *testing.T) {
	p := startHelper(t, "serve-calls-threads", startHelperOptions{Env: []string{serveCallsRootEnv + "=" + t.TempDir()}})
	select {
	case <-p.done:
	case <-time.After(coretest.Scale(10 * time.Second)):
		t.Fatal("the helper did not exit")
	}
	if got := p.Cmd.ProcessState.ExitCode(); got != 1 {
		t.Errorf("GOMAXPROCS after the handler = %d, want 1", got)
	}
}
