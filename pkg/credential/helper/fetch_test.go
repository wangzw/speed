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
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/credential/internal/helperwire"
)

// fetchItemPath is the helper item's path the test conf files carry; it differs from the conf
// file's own name.
const fetchItemPath = "/opt/tools/git-credential-speed"

// fetchResult is what one fetch ended with.
type fetchResult struct {
	code   int
	stdout string
	stderr string
}

// fetchSummary describes r by its exit code and the sizes of its outputs, never their content.
func fetchSummary(r fetchResult) string {
	return fmt.Sprintf("exit code %d, %d bytes on standard output and %d on standard error",
		r.code, len(r.stdout), len(r.stderr))
}

// fetchRetryFor is the retry_for text of a conf for a window of d, scaled by coretest.Scale.
func fetchRetryFor(d time.Duration) string {
	return coretest.Scale(d).String()
}

// fetchCheckRequests fails the case unless got holds the requests of want, in order; the message
// counts the requests and names the fields that differ, never their content.
func fetchCheckRequests(t *testing.T, got, want []helperwire.Request) {
	t.Helper()
	if len(got) != len(want) {
		t.Errorf("the socket received %d requests, want %d", len(got), len(want))
		return
	}
	for i := range want {
		var differ []string
		if got[i].Path != want[i].Path {
			differ = append(differ, "path")
		}
		if !slices.Equal(got[i].Args, want[i].Args) {
			differ = append(differ, "args")
		}
		if !bytes.Equal(got[i].Stdin, want[i].Stdin) {
			differ = append(differ, "stdin")
		}
		if !bytes.Equal(got[i].HostKey, want[i].HostKey) {
			differ = append(differ, "host key")
		}
		if len(differ) > 0 {
			t.Errorf("request %d differs from the expected one in: %s", i, strings.Join(differ, ", "))
		}
	}
}

// fetchConfPath returns the path of a conf file in a new directory; the file is not created.
func fetchConfPath(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "helper.conf")
}

// fetchUnixConf is a conf naming a unix channel at socket.
func fetchUnixConf(socket, retryFor string) helperwire.Conf {
	return helperwire.Conf{
		Path:     fetchItemPath,
		Channel:  helperwire.Channel{Kind: "unix", Path: socket},
		RetryFor: retryFor,
	}
}

// fetchWriteConf writes c to path the way the platform writes a conf file. It reports a failure
// with Errorf, so that it can be called from a goroutine other than the case's.
func fetchWriteConf(t *testing.T, path string, c helperwire.Conf) {
	t.Helper()
	var b bytes.Buffer
	if err := helperwire.WriteConf(&b, c); err != nil {
		t.Errorf("helperwire.WriteConf: %v", err)
		return
	}
	if err := os.WriteFile(path, b.Bytes(), 0o600); err != nil {
		t.Errorf("write conf: %v", err)
	}
}

// fetchServeAt listens on path and serves one connection with each handler in turn, then stops
// accepting. It reports a failure with Errorf, so that it can be called from a goroutine other
// than the case's.
func fetchServeAt(t *testing.T, path string, handlers ...func(net.Conn)) {
	t.Helper()
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Errorf("net.Listen: %v", err)
		return
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for _, handle := range handlers {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			_ = conn.SetDeadline(time.Now().Add(coretest.Scale(5 * time.Second)))
			handle(conn)
			_ = conn.Close()
		}
	}()
	t.Cleanup(func() {
		_ = ln.Close()
		<-done
	})
}

// fetchRecorder records the requests its handlers receive.
type fetchRecorder struct {
	mu  sync.Mutex
	got []helperwire.Request
}

// answer returns a handler that records the request it reads and writes p back.
func (r *fetchRecorder) answer(t *testing.T, p helperwire.Reply) func(net.Conn) {
	return func(conn net.Conn) {
		q, err := helperwire.DecodeRequest(conn)
		if err != nil {
			t.Errorf("the socket could not decode the request: %v", err)
			return
		}
		r.mu.Lock()
		r.got = append(r.got, q)
		r.mu.Unlock()
		if err := helperwire.EncodeReply(conn, p); err != nil {
			t.Errorf("the socket could not write the reply: %v", err)
		}
	}
}

func (r *fetchRecorder) requests() []helperwire.Request {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.got)
}

// fetchAttempts wraps exchange, recording the channel and the error of every attempt and calling
// after once each attempt has returned.
type fetchAttempts struct {
	channels []helperwire.Channel
	errs     []error
	after    func(n int)
}

func (a *fetchAttempts) send(ctx context.Context, ch helperwire.Channel, q helperwire.Request) (helperwire.Reply, error) {
	p, err := exchange(ctx, ch, q)
	a.channels = append(a.channels, ch)
	a.errs = append(a.errs, err)
	if a.after != nil {
		a.after(len(a.channels))
	}
	return p, err
}

// fetchRun runs fetchWith with the given pause and round trip, failing the case when it has not
// returned within coretest.Scale(5s).
func fetchRun(ctx context.Context, t *testing.T, pause time.Duration, send fetchExchange, confPath string, args []string, stdin io.Reader) fetchResult {
	t.Helper()
	var stdout, stderr bytes.Buffer
	done := make(chan int, 1)
	go func() {
		done <- fetchWith(ctx, args, invocation{ConfPath: confPath, Stdin: stdin, Stdout: &stdout, Stderr: &stderr}, pause, send)
	}()
	select {
	case code := <-done:
		return fetchResult{code: code, stdout: stdout.String(), stderr: stderr.String()}
	case <-time.After(coretest.Scale(5 * time.Second)):
		t.Fatalf("the fetch did not return within %v", coretest.Scale(5*time.Second))
		return fetchResult{}
	}
}

// fetchCall runs fetchMain itself.
func fetchCall(ctx context.Context, confPath string, args []string, stdin io.Reader) fetchResult {
	var stdout, stderr bytes.Buffer
	code := fetchMain(ctx, args, invocation{ConfPath: confPath, Stdin: stdin, Stdout: &stdout, Stderr: &stderr})
	return fetchResult{code: code, stdout: stdout.String(), stderr: stderr.String()}
}

// fetchWantEnded checks that a fetch ended with code, nothing on standard output and one line on
// standard error containing cause.
func fetchWantEnded(t *testing.T, what string, r fetchResult, code int, cause string) {
	t.Helper()
	if r.code != code {
		t.Errorf("%s: exit code = %d, want %d", what, r.code, code)
	}
	if r.stdout != "" {
		t.Errorf("%s: standard output is %d bytes, want empty", what, len(r.stdout))
	}
	if strings.Count(r.stderr, "\n") != 1 || !strings.HasSuffix(r.stderr, "\n") || !strings.Contains(r.stderr, cause) {
		t.Errorf("%s: standard error = %q, want one line containing %q", what, r.stderr, cause)
	}
}

// TestFetchAnswers checks that the reply's standard output and exit code come out unchanged,
// including a non-zero exit code together with a non-empty standard output.
func TestFetchAnswers(t *testing.T) {
	for name, p := range map[string]helperwire.Reply{
		"credential":           {Stdout: []byte("username=u\npassword=p\n"), ExitCode: 0},
		"docker no credential": {Stdout: []byte("credentials not found in native keychain\n"), ExitCode: 1},
		"empty and failing":    {ExitCode: 1},
		"empty and succeeding": {ExitCode: 0},
	} {
		var rec fetchRecorder
		conf := fetchConfPath(t)
		fetchWriteConf(t, conf, fetchUnixConf(serveUnix(t, rec.answer(t, p)), "0s"))
		r := fetchCall(boundedContext(t), conf, []string{"get"}, strings.NewReader(""))
		if r.code != p.ExitCode || r.stdout != string(p.Stdout) || r.stderr != "" {
			t.Errorf("%s: fetch ended with %s; want exit code %d, %d bytes of standard output (equal: %v) and nothing on standard error",
				name, fetchSummary(r), p.ExitCode, len(p.Stdout), r.stdout == string(p.Stdout))
		}
	}
}

// TestFetchSendsConfPathArgsAndStdin checks that the request carries the conf file's path rather
// than the program's name, and the arguments and standard input unchanged.
func TestFetchSendsConfPathArgsAndStdin(t *testing.T) {
	var rec fetchRecorder
	conf := fetchConfPath(t)
	fetchWriteConf(t, conf, fetchUnixConf(serveUnix(t, rec.answer(t, helperwire.Reply{ExitCode: 0})), "0s"))
	args := []string{"get", "--verbose", ""}
	stdin := "protocol=https\nhost=example.com\n\n"
	r := fetchCall(boundedContext(t), conf, args, strings.NewReader(stdin))
	if r.code != 0 {
		t.Fatalf("fetch ended with %s, want exit code 0", fetchSummary(r))
	}
	fetchCheckRequests(t, rec.requests(), []helperwire.Request{{Path: fetchItemPath, Args: args, Stdin: []byte(stdin)}})
}

// TestFetchWaitsForSocket checks that a socket that is missing at the first attempt and appears
// within the retry window answers the call.
func TestFetchWaitsForSocket(t *testing.T) {
	var rec fetchRecorder
	sock := socketPath(t)
	conf := fetchConfPath(t)
	fetchWriteConf(t, conf, fetchUnixConf(sock, fetchRetryFor(time.Hour)))
	a := &fetchAttempts{after: func(n int) {
		if n == 1 {
			fetchServeAt(t, sock, rec.answer(t, helperwire.Reply{Stdout: []byte("ok"), ExitCode: 0}))
		}
	}}
	r := fetchRun(boundedContext(t), t, time.Millisecond, a.send, conf, []string{"get"}, strings.NewReader(""))
	if r.code != 0 || r.stdout != "ok" {
		t.Errorf("fetch ended with %s, want exit code 0 and 2 bytes of standard output (equal: %v)",
			fetchSummary(r), r.stdout == "ok")
	}
	if len(a.errs) != 2 || !errors.Is(a.errs[0], errUnreachable) {
		t.Errorf("attempt errors = %v, want an unreachable first attempt and a second one", a.errs)
	}
}

// TestFetchRereadsConfEachAttempt checks that every retry rereads the conf file and uses the
// channel it names then, while the request keeps the path of the first read.
func TestFetchRereadsConfEachAttempt(t *testing.T) {
	var rec fetchRecorder
	gone := socketPath(t)
	live := serveUnix(t, rec.answer(t, helperwire.Reply{Stdout: []byte("ok"), ExitCode: 0}))
	conf := fetchConfPath(t)
	fetchWriteConf(t, conf, fetchUnixConf(gone, fetchRetryFor(time.Hour)))
	a := &fetchAttempts{after: func(n int) {
		if n == 1 {
			moved := fetchUnixConf(live, fetchRetryFor(time.Hour))
			moved.Path = "/elsewhere/helper"
			fetchWriteConf(t, conf, moved)
		}
	}}
	r := fetchRun(boundedContext(t), t, time.Millisecond, a.send, conf, []string{"get"}, strings.NewReader(""))
	if r.code != 0 || r.stdout != "ok" {
		t.Errorf("fetch ended with %s, want exit code 0 and 2 bytes of standard output (equal: %v)",
			fetchSummary(r), r.stdout == "ok")
	}
	want := []helperwire.Channel{{Kind: "unix", Path: gone}, {Kind: "unix", Path: live}}
	if !reflect.DeepEqual(a.channels, want) {
		t.Errorf("channels = %+v, want %+v", a.channels, want)
	}
	if got := rec.requests(); len(got) != 1 || got[0].Path != fetchItemPath {
		t.Errorf("the socket received %d requests, want one with the conf file's first path", len(got))
	}
}

// TestFetchGivesUpWithUnreachable checks that a channel unreachable for the whole retry window
// ends with exitUnreachable, nothing on standard output and one line on standard error.
func TestFetchGivesUpWithUnreachable(t *testing.T) {
	conf := fetchConfPath(t)
	fetchWriteConf(t, conf, fetchUnixConf(socketPath(t), fetchRetryFor(30*time.Millisecond)))
	a := &fetchAttempts{}
	r := fetchRun(boundedContext(t), t, time.Millisecond, a.send, conf, []string{"get"}, strings.NewReader(""))
	fetchWantEnded(t, "unreachable", r, exitUnreachable, "cannot reach the platform")
	if len(a.errs) < 2 {
		t.Errorf("attempts = %d, want the channel retried", len(a.errs))
	}
}

// TestFetchZeroRetryForTriesOnce checks that a retry_for of 0s makes one attempt and ends with
// exitUnreachable.
func TestFetchZeroRetryForTriesOnce(t *testing.T) {
	conf := fetchConfPath(t)
	fetchWriteConf(t, conf, fetchUnixConf(socketPath(t), "0s"))
	a := &fetchAttempts{}
	r := fetchRun(boundedContext(t), t, time.Hour, a.send, conf, []string{"get"}, strings.NewReader(""))
	fetchWantEnded(t, "zero retry_for", r, exitUnreachable, "cannot reach the platform")
	if len(a.errs) != 1 {
		t.Errorf("attempts = %d, want 1", len(a.errs))
	}
}

// TestFetchRetriesOnRetryReply checks that a reply with Retry set is retried and that every
// attempt sends the same request, standard input included.
func TestFetchRetriesOnRetryReply(t *testing.T) {
	var rec fetchRecorder
	sock := socketPath(t)
	fetchServeAt(t, sock,
		rec.answer(t, helperwire.Reply{Retry: true}),
		rec.answer(t, helperwire.Reply{Stdout: []byte("ok"), ExitCode: 0}))
	conf := fetchConfPath(t)
	fetchWriteConf(t, conf, fetchUnixConf(sock, fetchRetryFor(time.Hour)))
	a := &fetchAttempts{}
	r := fetchRun(boundedContext(t), t, time.Millisecond, a.send, conf, []string{"get"}, strings.NewReader("host=example.com\n"))
	if r.code != 0 || r.stdout != "ok" {
		t.Errorf("fetch ended with %s, want exit code 0 and 2 bytes of standard output (equal: %v)",
			fetchSummary(r), r.stdout == "ok")
	}
	want := helperwire.Request{Path: fetchItemPath, Args: []string{"get"}, Stdin: []byte("host=example.com\n")}
	fetchCheckRequests(t, rec.requests(), []helperwire.Request{want, want})
}

// TestFetchOtherFailuresExitOne checks that a reply that cannot be decoded, a conf file that is
// missing or invalid at the first read or at a reread, a standard input over the limit and an
// ended context each end with exitFailure without a retry, nothing on standard output and the
// cause on standard error.
func TestFetchOtherFailuresExitOne(t *testing.T) {
	type failure struct {
		conf     func(t *testing.T, conf string)
		after    func(t *testing.T, conf string, cancel context.CancelFunc)
		stdin    io.Reader
		pause    time.Duration
		cause    string
		attempts int
	}
	unreachable := func(t *testing.T, conf string) {
		fetchWriteConf(t, conf, fetchUnixConf(socketPath(t), fetchRetryFor(time.Hour)))
	}
	for name, f := range map[string]failure{
		"malformed reply": {
			conf: func(t *testing.T, conf string) {
				fetchWriteConf(t, conf, fetchUnixConf(serveUnix(t, replyHandler("this is not json")), fetchRetryFor(time.Hour)))
			},
			cause:    "decode reply",
			attempts: 1,
		},
		"conf missing": {
			conf:  func(*testing.T, string) {},
			cause: "read conf",
		},
		"conf invalid": {
			conf: func(t *testing.T, conf string) {
				if err := os.WriteFile(conf, []byte(`{"path":"/opt/tools/x"}`), 0o600); err != nil {
					t.Fatalf("write conf: %v", err)
				}
			},
			cause: "read conf",
		},
		"conf missing at reread": {
			conf: unreachable,
			after: func(t *testing.T, conf string, _ context.CancelFunc) {
				if err := os.Remove(conf); err != nil {
					t.Errorf("remove conf: %v", err)
				}
			},
			cause:    "read conf",
			attempts: 1,
		},
		"conf invalid at reread": {
			conf: unreachable,
			after: func(t *testing.T, conf string, _ context.CancelFunc) {
				if err := os.WriteFile(conf, []byte("not json"), 0o600); err != nil {
					t.Errorf("write conf: %v", err)
				}
			},
			cause:    "read conf",
			attempts: 1,
		},
		"standard input over the limit": {
			conf:  unreachable,
			stdin: strings.NewReader(strings.Repeat("a", helperwire.MaxRequest+1)),
			cause: "standard input exceeds",
		},
		"context ended while retrying": {
			conf:     unreachable,
			after:    func(_ *testing.T, _ string, cancel context.CancelFunc) { cancel() },
			pause:    time.Hour,
			cause:    "context canceled",
			attempts: 1,
		},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(boundedContext(t))
			defer cancel()
			conf := fetchConfPath(t)
			f.conf(t, conf)
			a := &fetchAttempts{after: func(int) {
				if f.after != nil {
					f.after(t, conf, cancel)
				}
			}}
			stdin := f.stdin
			if stdin == nil {
				stdin = strings.NewReader("")
			}
			pause := f.pause
			if pause == 0 {
				pause = time.Millisecond
			}
			r := fetchRun(ctx, t, pause, a.send, conf, []string{"get"}, stdin)
			fetchWantEnded(t, name, r, exitFailure, f.cause)
			if len(a.errs) != f.attempts {
				t.Errorf("attempts = %d, want %d", len(a.errs), f.attempts)
			}
		})
	}
}

// fetchUnreadable is a standard input that records whether it was read.
type fetchUnreadable struct{ read bool }

func (u *fetchUnreadable) Read([]byte) (int, error) {
	u.read = true
	return 0, errors.New("standard input must not be read")
}

// TestFetchStdin checks that standard input is read to its end, that an empty one sends no
// standard input, and that a conf file with no_stdin set leaves standard input unread and sends
// none.
func TestFetchStdin(t *testing.T) {
	run := func(t *testing.T, c func(sock string) helperwire.Conf, stdin io.Reader) []helperwire.Request {
		t.Helper()
		var rec fetchRecorder
		conf := fetchConfPath(t)
		fetchWriteConf(t, conf, c(serveUnix(t, rec.answer(t, helperwire.Reply{ExitCode: 0}))))
		if r := fetchCall(boundedContext(t), conf, []string{"get"}, stdin); r.code != 0 || r.stderr != "" {
			t.Fatalf("fetch ended with %s, want exit code 0 and nothing on standard error", fetchSummary(r))
		}
		return rec.requests()
	}
	plain := func(sock string) helperwire.Conf { return fetchUnixConf(sock, "0s") }

	t.Run("read to the end", func(t *testing.T) {
		in := strings.Repeat("host=example.com\n", 4096)
		got := run(t, plain, io.MultiReader(strings.NewReader(in[:10]), strings.NewReader(in[10:])))
		if len(got) != 1 || string(got[0].Stdin) != in {
			t.Errorf("requests = %d, want one carrying the %d bytes of standard input", len(got), len(in))
		}
	})
	t.Run("empty", func(t *testing.T) {
		got := run(t, plain, strings.NewReader(""))
		if len(got) != 1 || got[0].Stdin != nil {
			t.Errorf("the socket received %d requests, want one without standard input", len(got))
		}
	})
	t.Run("no_stdin", func(t *testing.T) {
		in := &fetchUnreadable{}
		got := run(t, func(sock string) helperwire.Conf {
			c := plain(sock)
			c.NoStdin = true
			return c
		}, in)
		if in.read {
			t.Errorf("standard input was read although the conf file sets no_stdin")
		}
		if len(got) != 1 || got[0].Stdin != nil {
			t.Errorf("the socket received %d requests, want one without standard input", len(got))
		}
	})
}
