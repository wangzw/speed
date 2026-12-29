//go:build integration

package docker

import (
	"bytes"
	"context"
	"errors"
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
