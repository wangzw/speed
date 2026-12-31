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
	"strings"
	"sync"
	"syscall"
	"testing"
	"testing/iotest"
	"time"

	"golang.org/x/sys/unix"

	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/sandbox/internal/wire"
)

func init() {
	startHelperRoles["call"] = func() int {
		return callMain(context.Background(), []string{"svc"}, invocation{
			Root:   os.Getenv(serveCallsRootEnv),
			Stdin:  os.Stdin,
			Stdout: os.Stdout,
			Stderr: os.Stderr,
		})
	}
}

// callServer stands in for serve-calls on the calls socket of a record directory.
type callServer struct {
	ln *net.UnixListener
	wg sync.WaitGroup

	mu       sync.Mutex
	accepted int
	conns    []net.Conn
}

func callBind(t *testing.T, root string) *net.UnixListener {
	t.Helper()
	dir, err := os.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = dir.Close() }()
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: lostPath(dir, wire.CallsSocket), Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	ln.SetUnlinkOnClose(false)
	return ln
}

// callListen listens on the socket in root and runs serve for every connection, under a deadline.
func callListen(t *testing.T, root string, serve func(net.Conn)) *callServer {
	t.Helper()
	s := &callServer{ln: callBind(t, root)}
	s.wg.Go(func() {
		for {
			conn, err := s.ln.Accept()
			if err != nil {
				return
			}
			s.mu.Lock()
			s.accepted++
			s.conns = append(s.conns, conn)
			s.mu.Unlock()
			s.wg.Go(func() {
				defer func() { _ = conn.Close() }()
				_ = conn.SetDeadline(time.Now().Add(coretest.Scale(20 * time.Second)))
				serve(conn)
			})
		}
	})
	t.Cleanup(func() {
		_ = s.ln.Close()
		s.mu.Lock()
		for _, c := range s.conns {
			_ = c.Close()
		}
		s.mu.Unlock()
		s.wg.Wait()
	})
	return s
}

func (s *callServer) Accepted() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.accepted
}

// callRefusedSocket leaves a socket file in root that nobody listens on.
func callRefusedSocket(t *testing.T, root string) {
	t.Helper()
	_ = callBind(t, root).Close()
}

// callReadRequest reads one socket request, body included.
func callReadRequest(t *testing.T, conn net.Conn) (string, []byte) {
	t.Helper()
	head, err := wire.ReadSocketRequestHead(conn)
	if err != nil {
		t.Errorf("fake serve-calls: reading a request head: %v", err)
		return "", nil
	}
	body := make([]byte, head.BodyLen)
	if _, err := io.ReadFull(conn, body); err != nil {
		t.Errorf("fake serve-calls: reading a request body: %v", err)
	}
	return head.Service, body
}

// callAnswerWith reads a request and answers it.
func callAnswerWith(t *testing.T, code wire.CallCode, payload string) func(net.Conn) {
	return func(conn net.Conn) {
		callReadRequest(t, conn)
		if err := wire.WriteSocketReply(conn, code, []byte(payload)); err != nil {
			t.Errorf("fake serve-calls: writing a reply: %v", err)
		}
	}
}

type callResult struct {
	code           int
	stdout, stderr string
}

// callExec runs callRun on root and returns what it exited with and wrote.
func callExec(root string, args []string, stdin io.Reader, opts callOptions) callResult {
	var out, errOut bytes.Buffer
	if opts.Wait == 0 {
		opts.Wait = coretest.Scale(10 * time.Second)
	}
	code := callRun(context.Background(), args, invocation{Root: root, Stdin: stdin, Stdout: &out, Stderr: &errOut}, opts)
	return callResult{code: code, stdout: out.String(), stderr: errOut.String()}
}

func callExecAsync(root string, args []string, stdin io.Reader, opts callOptions) <-chan callResult {
	ch := make(chan callResult, 1)
	go func() { ch <- callExec(root, args, stdin, opts) }()
	return ch
}

func callWant(t *testing.T, got callResult, code int, stdout, stderr string) {
	t.Helper()
	if got.code != code || got.stdout != stdout || got.stderr != stderr {
		t.Errorf("call exited %d with standard output %q and standard error %q; want %d, %q and %q",
			got.code, got.stdout, got.stderr, code, stdout, stderr)
	}
}

func callSocketReplyBytes(code byte, declared uint32, payload string) []byte {
	return append(binary.BigEndian.AppendUint32([]byte{code}, declared), payload...)
}

// TestCallExitCodes checks the exit code and the standard stream each answer of serve-calls ends
// in, and that call gives up with 69 after the time it was given when there is no socket.
func TestCallExitCodes(t *testing.T) {
	for _, tc := range []struct {
		name           string
		code           wire.CallCode
		payload        string
		wantExit       int
		wantOut, wantE string
	}{
		{"answer", wire.CallCodeOK, "the answer\n\x00", 0, "the answer\n\x00", ""},
		{"empty answer", wire.CallCodeOK, "", 0, "", ""},
		{"failed", wire.CallCodeFailed, "it broke", 1, "", "it broke\n"},
		{"failed with a newline", wire.CallCodeFailed, "it broke\n", 1, "", "it broke\n"},
		{"failed with no cause", wire.CallCodeFailed, "", 1, "", "\n"},
		{"no handler", wire.CallCodeNoHandler, "nothing takes svc", 68, "", "nothing takes svc\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			callListen(t, root, callAnswerWith(t, tc.code, tc.payload))
			got := callExec(root, []string{"svc"}, strings.NewReader("request"), callOptions{})
			callWant(t, got, tc.wantExit, tc.wantOut, tc.wantE)
		})
	}

	t.Run("no socket", func(t *testing.T) {
		const wait = 200 * time.Millisecond
		limit := coretest.DeclaredAgainst(t, wait, time.Second, callConnectWait)
		started := time.Now()
		got := callExec(t.TempDir(), []string{"svc"}, strings.NewReader("request"), callOptions{Wait: wait, Retry: 10 * time.Millisecond})
		took := time.Since(started)
		if got.code != 69 || got.stdout != "" {
			t.Errorf("call exited %d with standard output %q, want 69 and nothing", got.code, got.stdout)
		}
		entryOneLine(t, got.stderr)
		if took < wait || took > limit {
			t.Errorf("call gave up after %v, want between %v and %v", took, wait, limit)
		}
	})
}

// TestCallWaitsForSocket checks that call keeps trying while the socket or its directory is not
// there yet, and that it ends with 69 when the socket file stays without a listener.
func TestCallWaitsForSocket(t *testing.T) {
	t.Run("socket appears", func(t *testing.T) {
		root := t.TempDir()
		res := callExecAsync(root, []string{"svc"}, strings.NewReader("request"), callOptions{Retry: 5 * time.Millisecond})
		time.Sleep(coretest.Scale(100 * time.Millisecond))
		callListen(t, root, callAnswerWith(t, wire.CallCodeOK, "late"))
		callWant(t, serveCallsAwait(t, res), 0, "late", "")
	})

	t.Run("directory appears", func(t *testing.T) {
		root := filepath.Join(t.TempDir(), "later")
		res := callExecAsync(root, []string{"svc"}, strings.NewReader("request"), callOptions{Retry: 5 * time.Millisecond})
		time.Sleep(coretest.Scale(100 * time.Millisecond))
		if err := os.Mkdir(root, 0o755); err != nil {
			t.Fatal(err)
		}
		callListen(t, root, callAnswerWith(t, wire.CallCodeOK, "late"))
		callWant(t, serveCallsAwait(t, res), 0, "late", "")
	})

	t.Run("stale socket", func(t *testing.T) {
		root := t.TempDir()
		callRefusedSocket(t, root)
		const wait = 200 * time.Millisecond
		limit := coretest.DeclaredAgainst(t, wait, time.Second, callConnectWait)
		started := time.Now()
		got := callExec(root, []string{"svc"}, strings.NewReader("request"), callOptions{Wait: wait, Retry: 10 * time.Millisecond})
		took := time.Since(started)
		if got.code != 69 || got.stdout != "" {
			t.Errorf("call exited %d with standard output %q, want 69 and nothing", got.code, got.stdout)
		}
		entryOneLine(t, got.stderr)
		if took < wait || took > limit {
			t.Errorf("call gave up after %v, want between %v and %v", took, wait, limit)
		}
	})
}

// TestCallConnectionLostIs69 checks that an answer that does not arrive whole, or does not parse,
// is 69 with a line on standard error.
func TestCallConnectionLostIs69(t *testing.T) {
	for _, tc := range []struct {
		name    string
		body    []byte
		serve   func(t *testing.T, conn net.Conn)
		oneLine bool
	}{
		{"closed after the request", []byte("x"), func(t *testing.T, conn net.Conn) { callReadRequest(t, conn) }, true},
		{"closed without reading", []byte("x"), func(*testing.T, net.Conn) {}, true},
		{"closed inside a large body", bytes.Repeat([]byte("b"), 8<<20), func(t *testing.T, conn net.Conn) {
			if _, err := wire.ReadSocketRequestHead(conn); err != nil {
				t.Errorf("fake serve-calls: %v", err)
			}
		}, true},
		{"half an answer head", []byte("x"), func(t *testing.T, conn net.Conn) {
			callReadRequest(t, conn)
			_, _ = conn.Write([]byte{0, 0, 0})
		}, true},
		{"half an answer payload", []byte("x"), func(t *testing.T, conn net.Conn) {
			callReadRequest(t, conn)
			_, _ = conn.Write(callSocketReplyBytes(0, 10, "abc"))
		}, true},
		{"half a cause", []byte("x"), func(t *testing.T, conn net.Conn) {
			callReadRequest(t, conn)
			_, _ = conn.Write(callSocketReplyBytes(1, 10, "abc"))
		}, false},
		{"code outside the three", []byte("x"), func(t *testing.T, conn net.Conn) {
			callReadRequest(t, conn)
			_, _ = conn.Write(callSocketReplyBytes(7, 0, ""))
		}, true},
		{"code 69", []byte("x"), func(t *testing.T, conn net.Conn) {
			callReadRequest(t, conn)
			_, _ = conn.Write(callSocketReplyBytes(69, 0, ""))
		}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			callListen(t, root, func(conn net.Conn) { tc.serve(t, conn) })
			got := callExec(root, []string{"svc"}, bytes.NewReader(tc.body), callOptions{})
			if got.code != 69 {
				t.Errorf("call exited %d, want 69", got.code)
			}
			if tc.oneLine {
				entryOneLine(t, got.stderr)
			} else if !strings.HasPrefix(got.stderr, "abc\n") || !strings.HasSuffix(got.stderr, "\n") {
				t.Errorf("standard error = %q, want the half cause on a line of its own, then the report", got.stderr)
			}
		})
	}
}

// TestCallSendsRequestBytes checks the bytes call puts on the socket: the service name and the
// standard input as they are, in the frozen layout, and nothing more.
func TestCallSendsRequestBytes(t *testing.T) {
	big := make([]byte, 4<<20)
	for i := range big {
		big[i] = byte(i * 31)
	}
	for _, tc := range []struct {
		name, service string
		body          []byte
	}{
		{"empty input", "svc", nil},
		{"binary input", "svc", []byte{0, 0xff, 0xfe, 'a', 0, '\n', 0xc3}},
		{"larger than the socket buffer", "svc", big},
		{"service name with non-ASCII", "dir/svc-\u00fc", []byte("x")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			want := serveCallsRawRequest([]byte(tc.service), uint32(len(tc.body)), tc.body) //nolint:gosec // G115: test bodies are small.
			type seen struct{ got, extra []byte }
			done := make(chan seen, 1)
			root := t.TempDir()
			callListen(t, root, func(conn net.Conn) {
				var s seen
				s.got = make([]byte, len(want))
				if _, err := io.ReadFull(conn, s.got); err != nil {
					t.Errorf("fake serve-calls: reading the request: %v", err)
				}
				_ = wire.WriteSocketReply(conn, wire.CallCodeOK, []byte("ok"))
				s.extra, _ = io.ReadAll(conn)
				done <- s
			})
			callWant(t, callExec(root, []string{tc.service}, bytes.NewReader(tc.body), callOptions{}), 0, "ok", "")
			s := serveCallsAwait(t, done)
			if !bytes.Equal(s.got, want) {
				t.Errorf("request bytes differ from the frozen layout (%d bytes sent, %d expected)", len(s.got), len(want))
			}
			if len(s.extra) != 0 {
				t.Errorf("call sent %d bytes after the request", len(s.extra))
			}
		})
	}
}

// TestCallReadsStdinBeforeConnecting checks that call does not connect while its standard input
// is still open, and sends everything it read afterwards.
func TestCallReadsStdinBeforeConnecting(t *testing.T) {
	root := t.TempDir()
	srv := callListen(t, root, func(conn net.Conn) {
		_, body := callReadRequest(t, conn)
		_ = wire.WriteSocketReply(conn, wire.CallCodeOK, body)
	})
	pr, pw := io.Pipe()
	res := callExecAsync(root, []string{"svc"}, pr, callOptions{})
	if _, err := pw.Write([]byte("part")); err != nil {
		t.Fatal(err)
	}
	time.Sleep(coretest.Scale(200 * time.Millisecond))
	if n := srv.Accepted(); n != 0 {
		t.Errorf("call connected %d times before the end of its standard input", n)
	}
	if _, err := pw.Write([]byte("rest")); err != nil {
		t.Fatal(err)
	}
	_ = pw.Close()
	callWant(t, serveCallsAwait(t, res), 0, "partrest", "")
}

// TestCallRejectsBadArguments checks that call refuses anything but one valid service name with 1
// and a line on standard error, without touching the socket.
func TestCallRejectsBadArguments(t *testing.T) {
	root := t.TempDir()
	srv := callListen(t, root, func(net.Conn) {})
	for name, args := range map[string][]string{
		"no argument":    nil,
		"two arguments":  {"a", "b"},
		"empty":          {""},
		"256 bytes":      {strings.Repeat("s", 256)},
		"NUL":            {"sv\x00c"},
		"not valid UTF8": {"sv\xffc"},
	} {
		t.Run(name, func(t *testing.T) {
			got := callExec(root, args, strings.NewReader("request"), callOptions{})
			if got.code != 1 || got.stdout != "" {
				t.Errorf("call exited %d with standard output %q, want 1 and nothing", got.code, got.stdout)
			}
			entryOneLine(t, got.stderr)
		})
	}
	time.Sleep(coretest.Scale(100 * time.Millisecond))
	if n := srv.Accepted(); n != 0 {
		t.Errorf("call connected %d times for arguments it refuses", n)
	}
}

// TestCallOversizeAnswerIsRead checks that an answer written while the request body is still
// going out is read and its code used, whether or not the server keeps reading the body, and not
// reported as a lost connection.
func TestCallOversizeAnswerIsRead(t *testing.T) {
	body := bytes.Repeat([]byte("b"), 8<<20)
	for _, tc := range []struct {
		name  string
		drain bool
	}{
		{"server drains the body", true},
		{"server closes at once", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			callListen(t, root, func(conn net.Conn) {
				if _, err := wire.ReadSocketRequestHead(conn); err != nil {
					t.Errorf("fake serve-calls: %v", err)
				}
				_ = wire.WriteSocketReply(conn, wire.CallCodeFailed, []byte("request is over call-limit 100"))
				if tc.drain {
					_ = conn.(*net.UnixConn).CloseWrite()
					_, _ = io.Copy(io.Discard, conn)
				}
			})
			got := callExec(root, []string{"svc"}, bytes.NewReader(body), callOptions{})
			callWant(t, got, 1, "", "request is over call-limit 100\n")
		})
	}
}

// TestCallStandardStreamFailures checks that call exits with 1 when it cannot read its standard
// input or write the answer to standard output.
func TestCallStandardStreamFailures(t *testing.T) {
	t.Run("standard input", func(t *testing.T) {
		root := t.TempDir()
		srv := callListen(t, root, func(net.Conn) {})
		got := callExec(root, []string{"svc"}, iotest.ErrReader(errors.New("input broke")), callOptions{})
		if got.code != 1 || got.stdout != "" || !strings.Contains(got.stderr, "input broke") {
			t.Errorf("call exited %d with standard output %q and standard error %q, want 1, nothing and the cause", got.code, got.stdout, got.stderr)
		}
		entryOneLine(t, got.stderr)
		time.Sleep(coretest.Scale(100 * time.Millisecond))
		if n := srv.Accepted(); n != 0 {
			t.Errorf("call connected %d times without a request", n)
		}
	})

	t.Run("standard output", func(t *testing.T) {
		root := t.TempDir()
		callListen(t, root, callAnswerWith(t, wire.CallCodeOK, "answer"))
		var errOut bytes.Buffer
		code := callRun(context.Background(), []string{"svc"}, invocation{
			Root: root, Stdin: strings.NewReader("x"), Stdout: serveCallsBrokenWriter{}, Stderr: &errOut,
		}, callOptions{Wait: coretest.Scale(10 * time.Second)})
		if code != 1 {
			t.Errorf("call exited %d, want 1", code)
		}
		entryOneLine(t, errOut.String())
	})
}

// TestCallBrokenStdoutExits1 checks that call exits with 1, not by SIGPIPE, when the answer goes
// to a standard output that is a pipe nobody reads.
func TestCallBrokenStdoutExits1(t *testing.T) {
	root := t.TempDir()
	callListen(t, root, callAnswerWith(t, wire.CallCodeOK, "answer"))
	stdout := serveCallsBrokenPipe(t)
	var stderr bytes.Buffer
	p := startHelper(t, "call", startHelperOptions{
		Env:    []string{serveCallsRootEnv + "=" + root},
		Stdout: stdout,
		Stderr: &stderr,
	})
	_ = stdout.Close()
	serveCallsWantExit1(t, p, &stderr)
}

// TestCallRetriesFullQueue checks that call keeps trying while the listener's queue is full and
// connects once the queue has room.
func TestCallRetriesFullQueue(t *testing.T) {
	root := t.TempDir()
	dir, err := os.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = dir.Close() }()
	fd, err := unix.Socket(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	f := os.NewFile(uintptr(fd), wire.CallsSocket)
	defer func() { _ = f.Close() }()
	if err = unix.Bind(fd, &unix.SockaddrUnix{Name: lostPath(dir, wire.CallsSocket)}); err != nil {
		t.Fatal(err)
	}
	if err = unix.Listen(fd, 0); err != nil {
		t.Fatal(err)
	}
	fl, err := net.FileListener(f)
	if err != nil {
		t.Fatal(err)
	}
	ln := fl.(*net.UnixListener)
	defer func() { _ = ln.Close() }()
	_ = ln.SetDeadline(time.Now().Add(coretest.Scale(10 * time.Second)))

	filler, err := callDial(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = filler.Close() }()
	if c, dialErr := callDial(context.Background(), root); !errors.Is(dialErr, syscall.EAGAIN) {
		if c != nil {
			_ = c.Close()
		}
		t.Fatalf("connecting beyond the full queue: %v, want EAGAIN", dialErr)
	}

	res := callExecAsync(root, []string{"svc"}, strings.NewReader("request"), callOptions{Retry: 5 * time.Millisecond})
	time.Sleep(coretest.Scale(100 * time.Millisecond))
	select {
	case got := <-res:
		t.Fatalf("call ended while the queue was full: exit %d, standard error %q", got.code, got.stderr)
	default:
	}
	first, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	_ = first.Close()
	conn, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(coretest.Scale(10 * time.Second)))
	callAnswerWith(t, wire.CallCodeOK, "queued")(conn)
	callWant(t, serveCallsAwait(t, res), 0, "queued", "")
}

// TestCallThroughServeCalls checks the two programs against each other: call's request comes out
// of serve-calls as a request frame, the answer frame comes back as call's output and exit code,
// and once serve-calls has exited call finds nobody and ends with 69.
func TestCallThroughServeCalls(t *testing.T) {
	g := serveCallsStartRig(t, 1<<20, serveCallsPumpConfig{})

	for _, tc := range []struct {
		name, service, body string
		reply               func(r wire.CallRequest) wire.CallReply
		wantExit            int
		wantOut, wantErr    string
	}{
		{
			"answer", "echo", "hello",
			func(r wire.CallRequest) wire.CallReply {
				return wire.CallReply{ID: r.ID, Code: wire.CallCodeOK, Body: []byte(r.Service + "|" + string(r.Body))}
			},
			0, "echo|hello", "",
		},
		{
			"no handler", "nosuch", "x",
			func(r wire.CallRequest) wire.CallReply {
				return wire.CallReply{ID: r.ID, Code: wire.CallCodeNoHandler, Cause: "no handler for " + r.Service}
			},
			68, "", "no handler for nosuch\n",
		},
		{
			"failure", "fail", "x",
			func(r wire.CallRequest) wire.CallReply {
				return wire.CallReply{ID: r.ID, Code: wire.CallCodeFailed, Cause: "handler failed"}
			},
			1, "", "handler failed\n",
		},
	} {
		res := callExecAsync(g.root, []string{tc.service}, strings.NewReader(tc.body), callOptions{})
		r := g.next()
		if r.Service != tc.service || string(r.Body) != tc.body {
			t.Fatalf("%s: request frame is for %q with body %q, want %q and %q", tc.name, r.Service, r.Body, tc.service, tc.body)
		}
		g.reply(tc.reply(r))
		callWant(t, serveCallsAwait(t, res), tc.wantExit, tc.wantOut, tc.wantErr)
	}

	g.proc.closeStdin()
	if code := g.proc.wait(); code != 0 {
		t.Fatalf("serve-calls exited %d, want 0", code)
	}
	const wait = 200 * time.Millisecond
	limit := coretest.DeclaredAgainst(t, wait, time.Second, callConnectWait)
	started := time.Now()
	got := callExec(g.root, []string{"echo"}, strings.NewReader("late"), callOptions{Wait: wait, Retry: 10 * time.Millisecond})
	if took := time.Since(started); got.code != 69 || took < wait || took > limit {
		t.Errorf("after serve-calls exited, call exited %d after %v, want 69 after between %v and %v", got.code, took, wait, limit)
	}
}
