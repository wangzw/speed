package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/credential/internal/helperwire"
)

// fakeCallEnv, when set, makes the test binary behave as a call program instead of running the
// tests: the first argument names the behaviour.
const fakeCallEnv = "HELPER_CHANNEL_FAKE_CALL"

// fakeStdout is written by the fake call program next to an exit code, to check that no error
// carries a call program's standard output.
const fakeStdout = "TOP-SECRET-STDOUT"

// echoExitCode is the exit code of the reply the echo behaviours give.
const echoExitCode = 3

func TestMain(m *testing.M) {
	if os.Getenv(fakeCallEnv) != "" {
		os.Exit(fakeCall(os.Args[1:]))
	}
	os.Exit(m.Run())
}

// fakeCall plays a call program and returns its exit code.
func fakeCall(args []string) int {
	if len(args) != 1 {
		return 2
	}
	behaviour := args[0]
	if code, ok := strings.CutPrefix(behaviour, "exit:"); ok {
		n, err := strconv.Atoi(code)
		if err != nil {
			return 2
		}
		_, _ = os.Stdout.WriteString(fakeStdout)
		return n
	}
	switch behaviour {
	case "echo":
		q, err := helperwire.DecodeRequest(os.Stdin)
		if err != nil {
			return 2
		}
		p, err := echoReply(q)
		if err != nil || helperwire.EncodeReply(os.Stdout, p) != nil {
			return 2
		}
	case "retry":
		if helperwire.EncodeReply(os.Stdout, helperwire.Reply{Retry: true}) != nil {
			return 2
		}
	case "garbage":
		_, _ = os.Stdout.WriteString("this is not json")
	case "empty":
	case "no exit code":
		_, _ = os.Stdout.WriteString(`{"stdout":""}`)
	case "oversize":
		_, _ = os.Stdout.WriteString(oversizeReply())
	case "kill":
		if p, err := os.FindProcess(os.Getpid()); err == nil {
			_ = p.Kill()
		}
		time.Sleep(time.Minute)
	default:
		return 2
	}
	return 0
}

// echoReply answers q with a reply whose Stdout is q in its wire form.
func echoReply(q helperwire.Request) (helperwire.Reply, error) {
	b, err := json.Marshal(q)
	if err != nil {
		return helperwire.Reply{}, err
	}
	return helperwire.Reply{Stdout: b, ExitCode: echoExitCode}, nil
}

// oversizeReply is a well-formed reply object larger than helperwire.MaxReply.
func oversizeReply() string {
	return `{"stdout":"` + strings.Repeat("a", helperwire.MaxReply) + `","exit_code":0}`
}

func sampleRequest() helperwire.Request {
	return helperwire.Request{
		Path:    "bin/git",
		Args:    []string{"get", "--verbose"},
		Stdin:   []byte("host=example.com\n"),
		HostKey: []byte{1, 2, 3},
	}
}

// fakeChannel returns a call channel whose program is this test binary playing behaviour.
func fakeChannel(t *testing.T, behaviour string) helperwire.Channel {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	t.Setenv(fakeCallEnv, "1")
	return helperwire.Channel{Kind: "call", Path: self, Service: behaviour}
}

// boundedContext returns a context that ends after the scaled wait limit, so a case that waits
// for something that never comes fails instead of hanging.
func boundedContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), coretest.Scale(5*time.Second))
	t.Cleanup(cancel)
	return ctx
}

// socketPath returns a socket path in a new directory with a short name, so that it fits the
// limit of a unix socket path. The directory is removed when the case ends.
func socketPath(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "ch")
	if err != nil {
		t.Fatalf("os.MkdirTemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	path := filepath.Join(dir, "s")
	limit := 107
	if runtime.GOOS == "darwin" {
		limit = 103
	}
	if len(path) > limit {
		t.Fatalf("the socket path %q is %d bytes, over the %d a unix socket path can hold on %s: "+
			"TMPDIR is %d bytes long; point TMPDIR at a shorter directory", path, len(path), limit,
			runtime.GOOS, len(os.TempDir()))
	}
	return path
}

// serveUnix listens on a new socket, runs handle on the first connection and returns the socket's
// path.
func serveUnix(t *testing.T, handle func(net.Conn)) string {
	t.Helper()
	path := socketPath(t)
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatalf("net.Listen: %v", err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		_ = conn.SetDeadline(time.Now().Add(coretest.Scale(5 * time.Second)))
		handle(conn)
	}()
	t.Cleanup(func() {
		_ = ln.Close()
		<-done
	})
	return path
}

// echoHandler answers the request it reads with echoReply.
func echoHandler(t *testing.T) func(net.Conn) {
	return func(conn net.Conn) {
		q, err := helperwire.DecodeRequest(conn)
		if err != nil {
			t.Errorf("the socket could not decode the request: %v", err)
			return
		}
		p, err := echoReply(q)
		if err != nil {
			t.Errorf("echoReply: %v", err)
			return
		}
		if err := helperwire.EncodeReply(conn, p); err != nil {
			t.Errorf("the socket could not write the reply: %v", err)
		}
	}
}

// replyHandler reads the request and writes raw back.
func replyHandler(raw string) func(net.Conn) {
	return func(conn net.Conn) {
		_, _ = helperwire.DecodeRequest(conn)
		_, _ = conn.Write([]byte(raw))
	}
}

func wantEcho(t *testing.T, p helperwire.Reply, q helperwire.Request) {
	t.Helper()
	if p.ExitCode != echoExitCode || p.Retry {
		t.Errorf("reply = %+v, want exit code %d and no retry", p, echoExitCode)
	}
	got, err := helperwire.DecodeRequest(strings.NewReader(string(p.Stdout)))
	if err != nil {
		t.Fatalf("the reply's stdout is not the echoed request: %v\n%s", err, p.Stdout)
	}
	if !reflect.DeepEqual(got, q) {
		t.Errorf("the request that arrived = %+v, want %+v", got, q)
	}
}

func wantUnreachable(t *testing.T, what string, err error) {
	t.Helper()
	if !errors.Is(err, errUnreachable) {
		t.Errorf("%s: error = %v, want one wrapping errUnreachable", what, err)
	}
}

func wantFailure(t *testing.T, what string, err error) {
	t.Helper()
	if err == nil {
		t.Errorf("%s: no error, want a failure", what)
		return
	}
	if errors.Is(err, errUnreachable) {
		t.Errorf("%s: error = %v, want one that does not wrap errUnreachable", what, err)
	}
}

// TestExchangeUnixRoundTrip checks that a request sent through a unix channel reaches the socket
// unchanged and the socket's reply comes back.
func TestExchangeUnixRoundTrip(t *testing.T) {
	q := sampleRequest()
	path := serveUnix(t, echoHandler(t))
	p, err := exchange(boundedContext(t), helperwire.Channel{Kind: "unix", Path: path}, q)
	if err != nil {
		t.Fatalf("exchange: %v", err)
	}
	wantEcho(t, p, q)
}

// TestExchangeCallRoundTrip checks that a request sent through a call channel reaches the program
// on its standard input, that the program is run with the service name as its argument and that
// the reply on its standard output comes back.
func TestExchangeCallRoundTrip(t *testing.T) {
	q := sampleRequest()
	p, err := exchange(boundedContext(t), fakeChannel(t, "echo"), q)
	if err != nil {
		t.Fatalf("exchange: %v", err)
	}
	wantEcho(t, p, q)
}

// TestExchangeCallExit69Unreachable checks that a call program that exits 69 is an unreachable
// channel and that its standard output is not part of the error.
func TestExchangeCallExit69Unreachable(t *testing.T) {
	p, err := exchange(boundedContext(t), fakeChannel(t, "exit:69"), sampleRequest())
	wantUnreachable(t, "exit 69", err)
	if err != nil && strings.Contains(err.Error(), fakeStdout) {
		t.Errorf("the error carries the program's standard output: %v", err)
	}
	if !reflect.DeepEqual(p, helperwire.Reply{}) {
		t.Errorf("reply = %+v, want the zero reply", p)
	}
}

// TestExchangeCallNotExecutableUnreachable checks that a call program that cannot be started is
// an unreachable channel, whether the file is missing, has no execute permission, is not a
// program or is a directory.
func TestExchangeCallNotExecutableUnreachable(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string, mode os.FileMode) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(content), mode); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
		return path
	}
	for name, path := range map[string]string{
		"missing":       filepath.Join(dir, "missing"),
		"no permission": write("plain", "#!/bin/sh\nexit 0\n", 0o644),
		"bad format":    write("junk", "not a program\n", 0o755),
		"directory":     dir,
	} {
		_, err := exchange(boundedContext(t), helperwire.Channel{Kind: "call", Path: path, Service: "svc"}, sampleRequest())
		wantUnreachable(t, name, err)
	}
}

// TestExchangeCallOtherExitFails checks that a call program that exits with any code but 0 and 69,
// or that a signal ends, is a failure that is not retried, with the exit code in the error and
// the program's standard output not in it.
func TestExchangeCallOtherExitFails(t *testing.T) {
	for _, code := range []int{1, 68, 70, 75} {
		name := fmt.Sprintf("exit %d", code)
		_, err := exchange(boundedContext(t), fakeChannel(t, "exit:"+strconv.Itoa(code)), sampleRequest())
		wantFailure(t, name, err)
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != code {
			t.Errorf("%s: error = %v, want the program's exit status %d", name, err, code)
		}
		if err != nil && (!strings.Contains(err.Error(), "exit status "+strconv.Itoa(code)) || strings.Contains(err.Error(), fakeStdout)) {
			t.Errorf("%s: error = %q, want the exit status and no standard output", name, err)
		}
	}
	_, err := exchange(boundedContext(t), fakeChannel(t, "kill"), sampleRequest())
	wantFailure(t, "killed", err)
}

// TestExchangeUnixDialFailureUnreachable checks that a unix socket that cannot be connected is an
// unreachable channel, whether the path does not exist, nobody listens or it is not a socket.
func TestExchangeUnixDialFailureUnreachable(t *testing.T) {
	missing := socketPath(t)

	stale := socketPath(t)
	ln, err := net.Listen("unix", stale)
	if err != nil {
		t.Fatalf("net.Listen: %v", err)
	}
	ln.(*net.UnixListener).SetUnlinkOnClose(false)
	if err := ln.Close(); err != nil {
		t.Fatalf("close listener: %v", err)
	}

	plain := socketPath(t)
	if err := os.WriteFile(plain, nil, 0o600); err != nil {
		t.Fatalf("write %s: %v", plain, err)
	}

	for name, path := range map[string]string{"missing": missing, "nobody listens": stale, "not a socket": plain} {
		_, err := exchange(boundedContext(t), helperwire.Channel{Kind: "unix", Path: path}, sampleRequest())
		wantUnreachable(t, name, err)
	}
}

// TestExchangeRetryReplyUnreachable checks that a reply with Retry set is an unreachable channel
// on both kinds of channel.
func TestExchangeRetryReplyUnreachable(t *testing.T) {
	retry := `{"stdout":"","exit_code":0,"retry":true}`
	for name, ch := range map[string]helperwire.Channel{
		"call": fakeChannel(t, "retry"),
		"unix": {Kind: "unix", Path: serveUnix(t, replyHandler(retry))},
	} {
		p, err := exchange(boundedContext(t), ch, sampleRequest())
		wantUnreachable(t, name, err)
		if !reflect.DeepEqual(p, helperwire.Reply{}) {
			t.Errorf("%s: reply = %+v, want the zero reply", name, p)
		}
	}
}

// TestExchangeMalformedReplyFails checks that a reply that cannot be decoded is a failure that is
// not retried, on both kinds of channel: not JSON, nothing at all, no exit code and a reply over
// the size limit.
func TestExchangeMalformedReplyFails(t *testing.T) {
	for name, tc := range map[string]struct{ behaviour, raw string }{
		"garbage":      {"garbage", "this is not json"},
		"empty":        {"empty", ""},
		"no exit code": {"no exit code", `{"stdout":""}`},
		"oversize":     {"oversize", oversizeReply()},
	} {
		for kind, ch := range map[string]helperwire.Channel{
			"call": fakeChannel(t, tc.behaviour),
			"unix": {Kind: "unix", Path: serveUnix(t, replyHandler(tc.raw))},
		} {
			_, err := exchange(boundedContext(t), ch, sampleRequest())
			wantFailure(t, kind+" "+name, err)
			if !errors.Is(err, helperwire.ErrMalformed) {
				t.Errorf("%s %s: error = %v, want one wrapping helperwire.ErrMalformed", kind, name, err)
			}
		}
	}
}

// TestExchangeUnknownKindFails checks that a channel of a kind the helper does not speak is a
// failure that is not retried.
func TestExchangeUnknownKindFails(t *testing.T) {
	_, err := exchange(boundedContext(t), helperwire.Channel{Kind: "tcp", Path: "127.0.0.1:1"}, sampleRequest())
	wantFailure(t, "unknown kind", err)
}

// TestExchangeEndedContext checks that an ended context is a failure that is not retried and
// wraps the context's error, on both kinds of channel.
func TestExchangeEndedContext(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for name, ch := range map[string]helperwire.Channel{
		"call": fakeChannel(t, "echo"),
		"unix": {Kind: "unix", Path: serveUnix(t, echoHandler(t))},
	} {
		_, err := exchange(ctx, ch, sampleRequest())
		wantFailure(t, name, err)
		if !errors.Is(err, context.Canceled) {
			t.Errorf("%s: error = %v, want one wrapping context.Canceled", name, err)
		}
	}
}

// retryWithin runs retryUnreachable in its own goroutine and returns its error, failing the case
// when it has not returned within coretest.Scale(5s). A loop that waits out a pause without
// watching ctx fails here instead of holding the case for the pause.
func retryWithin(ctx context.Context, t *testing.T, limit, pause time.Duration, attempt func(context.Context) (helperwire.Reply, error)) error {
	t.Helper()
	done := make(chan error, 1)
	go func() {
		_, err := retryUnreachable(ctx, limit, pause, attempt)
		done <- err
	}()
	select {
	case err := <-done:
		return err
	case <-time.After(coretest.Scale(5 * time.Second)):
		t.Fatalf("retryUnreachable did not return within %v of the context ending or the failure", coretest.Scale(5*time.Second))
		return nil
	}
}

// TestRetryUnreachableUntilRecovered checks that attempts go on while the channel is unreachable
// and the first success is returned.
func TestRetryUnreachableUntilRecovered(t *testing.T) {
	ctx := boundedContext(t)
	want := helperwire.Reply{Stdout: []byte("ok")}
	calls := 0
	got, err := retryUnreachable(ctx, coretest.Scale(5*time.Second), time.Millisecond, func(context.Context) (helperwire.Reply, error) {
		calls++
		if calls < 4 {
			return helperwire.Reply{}, fmt.Errorf("%w: attempt %d", errUnreachable, calls)
		}
		return want, nil
	})
	if err != nil {
		t.Fatalf("retryUnreachable: %v", err)
	}
	if calls != 4 || !reflect.DeepEqual(got, want) {
		t.Errorf("calls = %d, reply = %+v, want 4 calls and %+v", calls, got, want)
	}
}

// TestRetryUnreachableUntilLimit checks that attempts stop once the limit has passed since the
// first one and that the last attempt's error is returned.
func TestRetryUnreachableUntilLimit(t *testing.T) {
	ctx := boundedContext(t)
	limit := coretest.Scale(30 * time.Millisecond)
	calls := 0
	start := time.Now()
	_, err := retryUnreachable(ctx, limit, 2*time.Millisecond, func(context.Context) (helperwire.Reply, error) {
		calls++
		return helperwire.Reply{}, fmt.Errorf("%w: attempt %d", errUnreachable, calls)
	})
	elapsed := time.Since(start)
	wantUnreachable(t, "limit", err)
	if ctx.Err() != nil {
		t.Fatalf("the limit did not stop the attempts before the case's own bound: %v", ctx.Err())
	}
	if elapsed < limit {
		t.Errorf("returned after %v, before the %v limit", elapsed, limit)
	}
	if calls < 2 {
		t.Errorf("calls = %d, want the channel retried", calls)
	}
	if want := fmt.Sprintf("attempt %d", calls); err == nil || !strings.HasSuffix(err.Error(), want) {
		t.Errorf("error = %v, want the last attempt's (%q)", err, want)
	}
}

// TestRetryUnreachableStopsOnOtherError checks that an error that does not wrap errUnreachable is
// returned at once, without waiting for the pause. Where the failure comes on the first call the
// pause is an hour and the case fails when the error is not back within coretest.Scale(5s), so a
// loop that waits after every attempt is caught. The other case needs a retry and so a short pause.
func TestRetryUnreachableStopsOnOtherError(t *testing.T) {
	errOther := errors.New("other failure")
	for name, c := range map[string]struct {
		failAt int
		pause  time.Duration
	}{
		"first call":    {failAt: 1, pause: time.Hour},
		"after retries": {failAt: 3, pause: time.Millisecond},
	} {
		calls := 0
		err := retryWithin(t.Context(), t, 2*time.Hour, c.pause, func(context.Context) (helperwire.Reply, error) {
			calls++
			if calls < c.failAt {
				return helperwire.Reply{}, fmt.Errorf("%w: attempt %d", errUnreachable, calls)
			}
			return helperwire.Reply{}, errOther
		})
		if !errors.Is(err, errOther) || errors.Is(err, errUnreachable) {
			t.Errorf("%s: error = %v, want the other failure only", name, err)
		}
		if calls != c.failAt {
			t.Errorf("%s: calls = %d, want %d", name, calls, c.failAt)
		}
	}
}

// TestRetryUnreachableZeroLimitOnce checks that a limit of 0 calls attempt once, and so does a
// negative one.
func TestRetryUnreachableZeroLimitOnce(t *testing.T) {
	for name, limit := range map[string]time.Duration{"zero": 0, "negative": -time.Second} {
		calls := 0
		_, err := retryUnreachable(boundedContext(t), limit, time.Millisecond, func(context.Context) (helperwire.Reply, error) {
			calls++
			return helperwire.Reply{}, fmt.Errorf("%w: attempt %d", errUnreachable, calls)
		})
		wantUnreachable(t, name, err)
		if calls != 1 {
			t.Errorf("%s: calls = %d, want 1", name, calls)
		}
	}
}

// TestRetryUnreachableStopsOnCancel checks that the attempts stop when the context ends, even
// while waiting out a long pause, and that the error wraps the context's error. The pause is an
// hour and the limit two, so the case fails when the error is not back within coretest.Scale(5s):
// a wait that does not watch the context cannot pass.
func TestRetryUnreachableStopsOnCancel(t *testing.T) {
	t.Run("while the pause is being waited out", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		attempted := make(chan struct{})
		go func() {
			select {
			case <-attempted:
			case <-ctx.Done():
				return
			}
			// Give the loop time to reach its wait before the context ends.
			time.Sleep(20 * time.Millisecond)
			cancel()
		}()
		calls := 0
		err := retryWithin(ctx, t, 2*time.Hour, time.Hour, func(context.Context) (helperwire.Reply, error) {
			calls++
			if calls == 1 {
				close(attempted)
			}
			return helperwire.Reply{}, fmt.Errorf("%w: attempt %d", errUnreachable, calls)
		})
		if !errors.Is(err, context.Canceled) {
			t.Errorf("error = %v, want the cancellation", err)
		}
		if calls != 1 {
			t.Errorf("calls = %d, want 1", calls)
		}
	})
	t.Run("by the attempt before the pause", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		calls := 0
		err := retryWithin(ctx, t, 2*time.Hour, time.Hour, func(context.Context) (helperwire.Reply, error) {
			calls++
			cancel()
			return helperwire.Reply{}, fmt.Errorf("%w: attempt %d", errUnreachable, calls)
		})
		if !errors.Is(err, context.Canceled) {
			t.Errorf("error = %v, want the cancellation", err)
		}
		if calls != 1 {
			t.Errorf("calls = %d, want 1", calls)
		}
	})
	t.Run("reported by the attempt", func(t *testing.T) {
		ctx, cancel := context.WithCancel(boundedContext(t))
		defer cancel()
		calls := 0
		_, err := retryUnreachable(ctx, time.Hour, time.Millisecond, func(ctx context.Context) (helperwire.Reply, error) {
			calls++
			if calls < 2 {
				return helperwire.Reply{}, fmt.Errorf("%w: attempt %d", errUnreachable, calls)
			}
			cancel()
			return helperwire.Reply{}, ctx.Err()
		})
		if !errors.Is(err, context.Canceled) {
			t.Errorf("error = %v, want the cancellation", err)
		}
		if calls != 2 {
			t.Errorf("calls = %d, want 2", calls)
		}
	})
}

// TestRetryUnreachableCancelIsNotUnreachable checks that when the last attempt reported an
// unreachable channel and the context then ends, the error is the cancellation and does not claim
// the channel was unreachable.
func TestRetryUnreachableCancelIsNotUnreachable(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	err := retryWithin(ctx, t, 2*time.Hour, time.Hour, func(context.Context) (helperwire.Reply, error) {
		cancel()
		return helperwire.Reply{}, fmt.Errorf("%w: attempt", errUnreachable)
	})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("error = %v, want the cancellation", err)
	}
	if errors.Is(err, errUnreachable) {
		t.Errorf("error = %v, must not wrap errUnreachable once the context has ended", err)
	}
}

// TestDefaultRetryPause checks that the default pause is one second, which keeps a retry loop
// from spinning and still lets a retry window of a few seconds make several attempts.
func TestDefaultRetryPause(t *testing.T) {
	if defaultRetryPause != time.Second {
		t.Errorf("defaultRetryPause = %v, want 1s", defaultRetryPause)
	}
}
