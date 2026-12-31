//go:build integration

package docker

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/sandbox"
)

// echoSignal is a writer that notes when the first bytes arrive.
type echoSignal struct {
	once sync.Once
	seen chan struct{}
	mu   sync.Mutex
	buf  bytes.Buffer
}

func newEchoSignal() *echoSignal { return &echoSignal{seen: make(chan struct{})} }

func (e *echoSignal) Write(p []byte) (int, error) {
	e.mu.Lock()
	e.buf.Write(p)
	e.mu.Unlock()
	e.once.Do(func() { close(e.seen) })
	return len(p), nil
}

func (e *echoSignal) String() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.buf.String()
}

// TestExecAgainstTheHostDaemon checks against the host daemon that exec returns exit codes from the
// root directory, feeds standard input to its end, maps a missing file to ErrSupervisorUnavailable
// and a stopped container to ErrRuntimeUnavailable, and keeps a detached process.
func TestExecAgainstTheHostDaemon(t *testing.T) {
	t.Parallel()
	h := newLifecycleHost(t)
	id := h.start(t)
	ctx, cancel := context.WithTimeout(t.Context(), coretest.Scale(2*time.Minute))
	defer cancel()
	run := func(stdin string, argv ...string) (int, string, error) {
		var out bytes.Buffer
		var in io.Reader
		if stdin != "" {
			in = strings.NewReader(stdin)
		}
		code, err := h.runtime.Exec(ctx, id, sandbox.ExecRequest{Argv: argv, Stdin: in, Stdout: &out})
		return code, out.String(), err
	}

	if code, _, err := run("", "/bin/sh", "-c", "exit 3"); err != nil || code != 3 {
		t.Errorf("exit 3 gave %d, %v", code, err)
	}
	if code, out, err := run("", "/bin/sh", "-c", "pwd"); err != nil || code != 0 || out != "/\n" {
		t.Errorf("pwd gave %d, %q, %v, want the working directory /", code, out, err)
	}
	if code, out, err := run("ping", "/bin/cat"); err != nil || code != 0 || out != "ping" {
		t.Errorf("cat gave %d, %q, %v, want it to read to the end of the standard input", code, out, err)
	}

	_, _, err := run("", "/no-such-binary", "run")
	if !errors.Is(err, sandbox.ErrSupervisorUnavailable) {
		t.Errorf("a missing file gave %v, want ErrSupervisorUnavailable", err)
	}

	if code, _, err := run("", "/bin/sh", "-c", "setsid sleep 297 </dev/null >/dev/null 2>&1 &"); err != nil || code != 0 {
		t.Fatalf("starting a background process gave %d, %v", code, err)
	}
	if code, out, err := run("", "/bin/sh", "-c", "ps | grep '[s]leep 297'"); err != nil || code != 0 {
		t.Errorf("the background process is gone after Exec returned: %d, %q, %v", code, out, err)
	}

	if err := h.runtime.Release(ctx, id); err != nil {
		t.Fatal(err)
	}
	if _, _, err := run("", "/bin/sh", "-c", "true"); !errors.Is(err, sandbox.ErrRuntimeUnavailable) {
		t.Errorf("an exec on a stopped container gave %v, want ErrRuntimeUnavailable", err)
	}
}

// TestExecThatDoesNotStartLeavesDaemonText checks against the host daemon that a process that does
// not start for a cause other than a missing file returns an error that does not wrap
// ErrSupervisorUnavailable, while the daemon's error text reaches Stdout.
func TestExecThatDoesNotStartLeavesDaemonText(t *testing.T) {
	t.Parallel()
	h := newLifecycleHost(t)
	id := h.start(t)
	ctx, cancel := context.WithTimeout(t.Context(), coretest.Scale(2*time.Minute))
	defer cancel()

	var out bytes.Buffer
	code, err := h.runtime.Exec(ctx, id, sandbox.ExecRequest{Argv: []string{"/etc/passwd", "status"}, Stdout: &out})
	t.Logf("Exec returned %d, %v with %q on Stdout", code, err, out.String())
	if err == nil || errors.Is(err, sandbox.ErrSupervisorUnavailable) {
		t.Errorf("a file that cannot be executed gave %d, %v, want an error without ErrSupervisorUnavailable", code, err)
	}
	if out.Len() == 0 {
		t.Error("the daemon wrote nothing to Stdout for a process that did not start")
	}
}

// TestExecReturnsAfterCancelWithTheExitCode checks against the host daemon that cancelling the
// context of a running exec makes it return the exit code of the process without an error, with the
// output produced so far kept.
func TestExecReturnsAfterCancelWithTheExitCode(t *testing.T) {
	t.Parallel()
	h := newLifecycleHost(t)
	id := h.start(t)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	pr, pw := io.Pipe()
	t.Cleanup(func() { _ = pw.Close() })
	out := newEchoSignal()
	type outcome struct {
		code int
		err  error
	}
	done := make(chan outcome, 1)
	go func() {
		code, err := h.runtime.Exec(ctx, id, sandbox.ExecRequest{Argv: []string{"/bin/cat"}, Stdin: pr, Stdout: out})
		done <- outcome{code, err}
	}()

	if _, err := pw.Write([]byte("hello\n")); err != nil {
		t.Fatal(err)
	}
	select {
	case <-out.seen:
	case <-time.After(coretest.Scale(time.Minute)):
		t.Fatal("cat did not echo its standard input")
	}
	cancel()
	select {
	case got := <-done:
		if got.err != nil || got.code != 0 {
			t.Fatalf("Exec returned %d, %v after the cancel, want 0 and no error", got.code, got.err)
		}
	case <-time.After(coretest.Scale(time.Minute)):
		t.Fatal("Exec did not return after its context was canceled")
	}
	if out.String() != "hello\n" {
		t.Errorf("the output is %q", out.String())
	}
}

// TestLongExecSurvivesIdle checks against the host daemon that an exec the caller never writes to
// is not ended by the backend or the daemon while it idles for longer than execInspectTimeout, the
// longest time the backend sets anywhere in a call. One process prints a small frame every second
// and another prints nothing; both end on their own with their exit codes.
func TestLongExecSurvivesIdle(t *testing.T) {
	t.Parallel()
	h := newLifecycleHost(t)
	id := h.start(t)
	ctx, cancel := context.WithTimeout(t.Context(), coretest.Scale(2*time.Minute))
	defer cancel()

	idle := execInspectTimeout + 2*time.Second
	seconds := int(idle / time.Second)
	ticker := fmt.Sprintf("i=0; while [ $i -lt %d ]; do echo tick; sleep 1; i=$((i+1)); done; echo done; exit 4", seconds)
	silent := fmt.Sprintf("sleep %d", seconds)

	type outcome struct {
		code    int
		out     string
		err     error
		elapsed time.Duration
	}
	run := func(script string) outcome {
		var out bytes.Buffer
		started := time.Now()
		code, err := h.runtime.Exec(ctx, id, sandbox.ExecRequest{Argv: []string{"/bin/sh", "-c", script}, Stdin: neverEnding(t), Stdout: &out})
		return outcome{code: code, out: out.String(), err: err, elapsed: time.Since(started)}
	}
	var ticking, quiet outcome
	var wg sync.WaitGroup
	wg.Go(func() { ticking = run(ticker) })
	wg.Go(func() { quiet = run(silent) })
	wg.Wait()

	if ticking.err != nil || ticking.code != 4 {
		t.Errorf("the exec that printed frames returned %d, %v, want 4 and no error", ticking.code, ticking.err)
	}
	if want := strings.Repeat("tick\n", seconds) + "done\n"; ticking.out != want {
		t.Errorf("the exec that printed frames gave %q, want %q", ticking.out, want)
	}
	if quiet.err != nil || quiet.code != 0 {
		t.Errorf("the silent exec returned %d, %v, want 0 and no error", quiet.code, quiet.err)
	}
	for name, o := range map[string]outcome{"printing": ticking, "silent": quiet} {
		if o.elapsed <= execInspectTimeout {
			t.Errorf("the %s exec returned after %v, which is not longer than execInspectTimeout", name, o.elapsed)
		}
	}
}

// TestLongExecEndsOnRelease checks against the host daemon that an exec that never ends on its own
// returns within a bounded time when its container is released or removed, with its standard input
// open and with it closed, and that what it returns is the code 137 of a killed process after a
// release, and after a remove that code or an error wrapping ErrRuntimeUnavailable.
func TestLongExecEndsOnRelease(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		remove    bool
		stdinOpen bool
	}{
		{"release with standard input open", false, true},
		{"release with standard input closed", false, false},
		{"remove with standard input open", true, true},
		{"remove with standard input closed", true, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := newLifecycleHost(t)
			id := h.start(t)
			ctx, cancel := context.WithTimeout(t.Context(), coretest.Scale(2*time.Minute))
			defer cancel()

			var stdin io.Reader
			if tc.stdinOpen {
				stdin = neverEnding(t)
			}
			out := newEchoSignal()
			type outcome struct {
				code int
				err  error
			}
			done := make(chan outcome, 1)
			go func() {
				code, err := h.runtime.Exec(ctx, id, sandbox.ExecRequest{
					Argv:   []string{"/bin/sh", "-c", "while true; do echo tick; sleep 1; done"},
					Stdin:  stdin,
					Stdout: out,
				})
				done <- outcome{code, err}
			}()
			select {
			case <-out.seen:
			case <-time.After(coretest.Scale(time.Minute)):
				t.Fatal("the process did not print")
			}

			limit := coretest.DeclaredAgainst(t, 0, 2*time.Second, execInspectTimeout)
			ended := time.Now()
			var err error
			if tc.remove {
				err = h.runtime.Remove(ctx, id)
			} else {
				err = h.runtime.Release(ctx, id)
			}
			if err != nil {
				t.Fatal(err)
			}
			select {
			case got := <-done:
				t.Logf("Exec returned %d, %v after %v", got.code, got.err, time.Since(ended))
				if took := time.Since(ended); took > limit {
					t.Errorf("Exec returned %v after the container was ended, want within %v", took, limit)
				}
				switch {
				case !tc.remove:
					if got.err != nil || got.code != 137 {
						t.Errorf("Exec returned %d, %v after the release, want 137 and no error", got.code, got.err)
					}
				case got.err == nil && got.code != 137:
					t.Errorf("Exec returned %d and no error, want the code 137 of a killed process", got.code)
				case got.err != nil && !errors.Is(got.err, sandbox.ErrRuntimeUnavailable):
					t.Errorf("Exec returned %v, want an error wrapping ErrRuntimeUnavailable", got.err)
				}
			case <-time.After(coretest.Scale(time.Minute)):
				t.Fatal("Exec did not return after its container was ended")
			}
		})
	}
}
