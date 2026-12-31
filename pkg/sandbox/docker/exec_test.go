package docker

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/client"

	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/sandbox"
)

// gatedStream is a connection stream that yields nothing until gate is closed and then reads from
// data.
type gatedStream struct {
	gate <-chan struct{}
	data io.Reader
}

func (g gatedStream) Read(p []byte) (int, error) {
	<-g.gate
	return g.data.Read(p)
}

// answerWith makes the daemon's attached exec use conn.
func answerWith(d *fakeDaemon, conn *fakeConn) {
	d.on("ExecAttach", func(fakeCall) (any, error) { return conn, nil })
}

// neverEnding is a standard input that does not reach its end until the test is over.
func neverEnding(t testing.TB) io.Reader {
	t.Helper()
	pr, pw := io.Pipe()
	t.Cleanup(func() { _ = pw.Close() })
	return pr
}

type execOutcome struct {
	code int
	err  error
}

// execAsync runs Exec in a goroutine and delivers its outcome.
func execAsync(ctx context.Context, r *dockerRuntime, req sandbox.ExecRequest) <-chan execOutcome {
	done := make(chan execOutcome, 1)
	go func() {
		code, err := r.Exec(ctx, testSandbox, req)
		done <- execOutcome{code, err}
	}()
	return done
}

func awaitExec(t testing.TB, done <-chan execOutcome) execOutcome {
	t.Helper()
	select {
	case out := <-done:
		return out
	case <-time.After(coretest.Scale(10 * time.Second)):
		t.Fatal("Exec did not return")
		return execOutcome{}
	}
}

func isClosed(c <-chan struct{}) bool {
	select {
	case <-c:
		return true
	default:
		return false
	}
}

// TestAnExecThatNeverStartedIsAnError checks that an exec whose process never started is an error
// rather than an exit code, does not wrap ErrSupervisorUnavailable for an exit code other than
// 127, and carries no text from the stream.
func TestAnExecThatNeverStartedIsAnError(t *testing.T) {
	t.Parallel()
	r, d, logs := newLifecycleRuntime(t)
	answerWith(d, newFakeConn(muxFrame(1, "OCI runtime exec failed: secret-detail")))
	d.on("ExecInspect", func(fakeCall) (any, error) { return client.ExecInspectResult{ExitCode: 1, PID: 0}, nil })
	var stdout bytes.Buffer
	code, err := r.Exec(t.Context(), testSandbox, sandbox.ExecRequest{Argv: []string{"/bin/x", "run"}, Stdout: &stdout})
	if err == nil {
		t.Fatalf("Exec returned the exit code %d and no error for a process that did not start", code)
	}
	if code != 0 {
		t.Errorf("the code with the error is %d", code)
	}
	if errors.Is(err, sandbox.ErrSupervisorUnavailable) {
		t.Errorf("an exit code other than 127 wraps ErrSupervisorUnavailable: %v", err)
	}
	if strings.Contains(err.Error(), "secret-detail") {
		t.Errorf("the stream's text was taken for the answer: %v", err)
	}
	if strings.Contains(logs.text(), "secret-detail") {
		t.Errorf("the records contain the stream's text: %s", logs.text())
	}
}

// TestAnExecThroughTheRuntimeRecordsOnlyTheSubcommand checks that the runtime creates the exec in
// the root directory with all streams attached and records only the supervisor subcommand and exit
// code, never the arguments.
func TestAnExecThroughTheRuntimeRecordsOnlyTheSubcommand(t *testing.T) {
	t.Parallel()
	r, d, logs := newLifecycleRuntime(t)
	answerWith(d, newFakeConn(nil))
	argv := []string{"/.speed-sandbox/ab12/supervisor", "run", "--token=argv-secret"}
	code, err := r.Exec(t.Context(), testSandbox, sandbox.ExecRequest{Argv: argv})
	if err != nil || code != 0 {
		t.Fatalf("Exec returned %d, %v", code, err)
	}
	creates := d.received("ExecCreate")
	if len(creates) != 1 {
		t.Fatalf("%d exec creations", len(creates))
	}
	opts := creates[0].Args[1].(client.ExecCreateOptions)
	if opts.WorkingDir != "/" || !opts.AttachStdin || !opts.AttachStdout || !opts.AttachStderr {
		t.Errorf("the exec was created with %+v", opts)
	}
	recs := logs.records(t)
	if len(recs) != 1 || recs[0]["operation"] != "exec" || recs[0]["subcommand"] != "run" || recs[0]["exit_code"] != float64(0) {
		t.Fatalf("the records are %s", logs.text())
	}
	for _, secret := range []string{"argv-secret", "/.speed-sandbox"} {
		if strings.Contains(logs.text(), secret) {
			t.Errorf("the records contain %q: %s", secret, logs.text())
		}
	}
}

// TestAMissingExecutableWrapsSupervisorUnavailable checks that a process that never started with
// exit code 127 is ErrSupervisorUnavailable, while a started process exiting 127 and other refusals
// are not.
func TestAMissingExecutableWrapsSupervisorUnavailable(t *testing.T) {
	t.Parallel()
	t.Run("no process and 127", func(t *testing.T) {
		t.Parallel()
		r, d, _ := newLifecycleRuntime(t)
		d.on("ExecInspect", func(fakeCall) (any, error) { return client.ExecInspectResult{ExitCode: 127, PID: 0}, nil })
		_, err := r.Exec(t.Context(), testSandbox, sandbox.ExecRequest{Argv: []string{"/no/such", "run"}})
		if !errors.Is(err, sandbox.ErrSupervisorUnavailable) {
			t.Fatalf("Exec returned %v, want ErrSupervisorUnavailable", err)
		}
		if errors.Is(err, sandbox.ErrRuntimeUnavailable) {
			t.Errorf("the error also wraps ErrRuntimeUnavailable: %v", err)
		}
	})

	t.Run("a process that exits with 127 is an exit code", func(t *testing.T) {
		t.Parallel()
		r, d, _ := newLifecycleRuntime(t)
		d.on("ExecInspect", func(fakeCall) (any, error) { return client.ExecInspectResult{ExitCode: 127, PID: 31}, nil })
		code, err := r.Exec(t.Context(), testSandbox, sandbox.ExecRequest{Argv: []string{"/bin/sh", "-c", "exit 127"}})
		if err != nil || code != 127 {
			t.Fatalf("Exec returned %d, %v, want 127 and no error", code, err)
		}
	})

	t.Run("a refusal that is not a missing file does not use the sentinel", func(t *testing.T) {
		t.Parallel()
		r, d, _ := newLifecycleRuntime(t)
		d.fail("ExecAttach", fmt.Errorf("denied: %w", errdefs.ErrPermissionDenied))
		_, err := r.Exec(t.Context(), testSandbox, sandbox.ExecRequest{Argv: []string{"/bin/x", "run"}})
		if err == nil || errors.Is(err, sandbox.ErrSupervisorUnavailable) {
			t.Fatalf("Exec returned %v", err)
		}
	})
}

// TestExecOnAStoppedContainerIsRuntimeUnavailable checks that an exec the daemon refuses because
// the container is not running is ErrRuntimeUnavailable, is made in the sandbox's container and is
// never attached.
func TestExecOnAStoppedContainerIsRuntimeUnavailable(t *testing.T) {
	t.Parallel()
	r, d, _ := newLifecycleRuntime(t)
	d.fail("ExecCreate", fmt.Errorf("container is not running: %w", errdefs.ErrConflict))
	_, err := r.Exec(t.Context(), testSandbox, sandbox.ExecRequest{Argv: []string{"/bin/x", "run"}})
	if !errors.Is(err, sandbox.ErrRuntimeUnavailable) {
		t.Fatalf("Exec returned %v, want ErrRuntimeUnavailable", err)
	}
	if errors.Is(err, sandbox.ErrSupervisorUnavailable) {
		t.Errorf("the error wraps ErrSupervisorUnavailable: %v", err)
	}
	if got := d.received("ExecCreate")[0].Args[0]; got != containerName(lifecycleDeployment, testSandbox) {
		t.Errorf("the exec was created in %v", got)
	}
	if n := len(d.received("ExecAttach")); n != 0 {
		t.Errorf("a refused exec was attached %d times", n)
	}
}

// TestExecClosesStdinWhenTheContextEnds checks that ending the context closes the exec's standard
// input but not the connection, and that the output is still read to the end of the stream.
func TestExecClosesStdinWhenTheContextEnds(t *testing.T) {
	t.Parallel()
	r, d, _ := newLifecycleRuntime(t)
	conn := newFakeConn(nil)
	conn.out = gatedStream{gate: conn.writeClosed, data: bytes.NewReader(muxFrame(1, "after"))}
	answerWith(d, conn)
	d.on("ExecInspect", func(fakeCall) (any, error) { return client.ExecInspectResult{ExitCode: 0, PID: 8}, nil })

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var stdout bytes.Buffer
	done := execAsync(ctx, r, sandbox.ExecRequest{Argv: []string{"/bin/cat", "run"}, Stdin: neverEnding(t), Stdout: &stdout})

	eventually(t, coretest.Scale(10*time.Second), "the exec to be attached", func() bool { return len(d.received("ExecAttach")) == 1 })
	if isClosed(conn.writeClosed) {
		t.Fatal("the write end was closed before the context ended")
	}
	cancel()
	out := awaitExec(t, done)
	if out.err != nil || out.code != 0 {
		t.Fatalf("Exec returned %d, %v", out.code, out.err)
	}
	if !isClosed(conn.writeClosed) {
		t.Error("the write end was not closed when the context ended")
	}
	if stdout.String() != "after" {
		t.Errorf("the output read after the context ended is %q, want it read to the end of the stream", stdout.String())
	}
}

// TestExecInspectsWithALiveContextAfterCancel checks that the exit code is still read after the
// context ended, through an inspection whose context is live, time-limited and keeps the call's
// status holder.
func TestExecInspectsWithALiveContextAfterCancel(t *testing.T) {
	t.Parallel()
	r, d, logs := newLifecycleRuntime(t)
	gate := make(chan struct{})
	conn := newFakeConn(nil)
	conn.out = gatedStream{gate: gate, data: bytes.NewReader(nil)}
	answerWith(d, conn)
	var seen struct {
		err         error
		hasDeadline bool
	}
	d.on("ExecInspect", func(c fakeCall) (any, error) {
		seen.err = c.Ctx.Err()
		_, seen.hasDeadline = c.Ctx.Deadline()
		return client.ExecInspectResult{ExitCode: 7, PID: 8}, nil
	})

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := execAsync(ctx, r, sandbox.ExecRequest{Argv: []string{"/bin/x", "run"}})
	eventually(t, coretest.Scale(10*time.Second), "the exec to be attached", func() bool { return len(d.received("ExecAttach")) == 1 })
	cancel()
	close(gate)

	out := awaitExec(t, done)
	if out.err != nil || out.code != 7 {
		t.Fatalf("Exec returned %d, %v, want 7 after the context ended", out.code, out.err)
	}
	inspects := d.received("ExecInspect")
	if len(inspects) != 1 {
		t.Fatalf("%d inspections", len(inspects))
	}
	if seen.err != nil {
		t.Errorf("the inspection's context had ended with %v", seen.err)
	}
	if !seen.hasDeadline {
		t.Error("the inspection's context has no time limit")
	}
	if inspects[0].Ctx.Value(callStatusKey{}) == nil {
		t.Error("the inspection's context lost the call's status holder")
	}
	recs := logs.records(t)
	if len(recs) != 1 || recs[0]["operation"] != "exec" || recs[0]["outcome"] != "ok" || recs[0]["exit_code"] != float64(7) {
		t.Errorf("the records are %s", logs.text())
	}
}

// TestExecReturnsWhenTheProcessExitsBeforeStdinEnds checks that Exec returns the exit code once the
// process has exited even though its standard input never ends.
func TestExecReturnsWhenTheProcessExitsBeforeStdinEnds(t *testing.T) {
	t.Parallel()
	r, d, _ := newLifecycleRuntime(t)
	answerWith(d, newFakeConn(muxFrame(1, "bye")))
	d.on("ExecInspect", func(fakeCall) (any, error) { return client.ExecInspectResult{ExitCode: 5, PID: 9}, nil })
	var stdout bytes.Buffer
	done := execAsync(t.Context(), r, sandbox.ExecRequest{Argv: []string{"/bin/x", "run"}, Stdin: neverEnding(t), Stdout: &stdout})
	out := awaitExec(t, done)
	if out.err != nil || out.code != 5 {
		t.Fatalf("Exec returned %d, %v, want 5 and no error", out.code, out.err)
	}
	if stdout.String() != "bye" {
		t.Errorf("the output is %q", stdout.String())
	}
}

// TestExecLongCallNotTimed checks that the backend sets no time limit of its own on an exec whose
// stream stays open: the exec is created and attached under the caller's context alone, standard
// input stays open and nothing is inspected until the stream ends, and only the inspection that
// follows is bounded by execInspectTimeout.
func TestExecLongCallNotTimed(t *testing.T) {
	t.Parallel()
	r, d, _ := newLifecycleRuntime(t)
	gate := make(chan struct{})
	conn := newFakeConn(nil)
	conn.out = gatedStream{gate: gate, data: bytes.NewReader(muxFrame(1, "late"))}
	answerWith(d, conn)
	var inspectDeadline time.Time
	var inspectHasDeadline bool
	d.on("ExecInspect", func(c fakeCall) (any, error) {
		inspectDeadline, inspectHasDeadline = c.Ctx.Deadline()
		return client.ExecInspectResult{ExitCode: 0, PID: 8}, nil
	})

	var stdout bytes.Buffer
	done := execAsync(t.Context(), r, sandbox.ExecRequest{Argv: []string{"/bin/x", "run"}, Stdin: neverEnding(t), Stdout: &stdout})
	eventually(t, coretest.Scale(10*time.Second), "the exec to be attached", func() bool { return len(d.received("ExecAttach")) == 1 })

	for _, method := range []string{"ExecCreate", "ExecAttach"} {
		if deadline, ok := d.received(method)[0].Ctx.Deadline(); ok {
			t.Errorf("the %s call was made under a context with the deadline %v", method, deadline)
		}
	}
	select {
	case out := <-done:
		t.Fatalf("Exec returned %d, %v while its stream was open", out.code, out.err)
	case <-time.After(coretest.Declared(200 * time.Millisecond)):
	}
	if n := len(d.received("ExecInspect")); n != 0 {
		t.Errorf("%d inspections were made while the stream was open", n)
	}
	if isClosed(conn.writeClosed) {
		t.Error("the write end was closed while the stream was open")
	}

	streamEndsAt := time.Now()
	close(gate)
	out := awaitExec(t, done)
	if out.err != nil || out.code != 0 {
		t.Fatalf("Exec returned %d, %v", out.code, out.err)
	}
	if stdout.String() != "late" {
		t.Errorf("the output is %q", stdout.String())
	}
	if !inspectHasDeadline || inspectDeadline.Before(streamEndsAt.Add(execInspectTimeout)) {
		t.Errorf("the inspection's deadline is %v (set: %v), want it to run execInspectTimeout from after the stream ended", inspectDeadline, inspectHasDeadline)
	}
}

// TestExecReturnsWhenTheStreamBreaksWithTheContainerGone checks that an exec whose container is
// stopped or removed returns as soon as the daemon ends its stream, with the exit code when the
// daemon can still report it and otherwise with ErrRuntimeUnavailable, without waiting out
// execInspectTimeout.
func TestExecReturnsWhenTheStreamBreaksWithTheContainerGone(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		inspect  fakeHandler
		wantCode int
		wantGone bool
	}{
		{
			name: "the daemon still reports the exit code",
			inspect: func(fakeCall) (any, error) {
				return client.ExecInspectResult{ExitCode: 137, PID: 12}, nil
			},
			wantCode: 137,
		},
		{
			name: "the exec is no longer known",
			inspect: func(fakeCall) (any, error) {
				return nil, fmt.Errorf("No such exec instance: %w", errdefs.ErrNotFound)
			},
			wantGone: true,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r, d, logs := newLifecycleRuntime(t)
			gate := make(chan struct{})
			conn := newFakeConn(nil)
			conn.out = gatedStream{gate: gate, data: bytes.NewReader(nil)}
			answerWith(d, conn)
			d.on("ExecInspect", tc.inspect)

			done := execAsync(t.Context(), r, sandbox.ExecRequest{Argv: []string{"/bin/x", "run"}, Stdin: neverEnding(t)})
			eventually(t, coretest.Scale(10*time.Second), "the exec to be attached", func() bool { return len(d.received("ExecAttach")) == 1 })

			limit := coretest.DeclaredAgainst(t, 0, 2*time.Second, execInspectTimeout)
			streamEndsAt := time.Now()
			close(gate)
			out := awaitExec(t, done)
			if took := time.Since(streamEndsAt); took > limit {
				t.Errorf("Exec returned %v after the stream ended, want within %v", took, limit)
			}
			if n := len(d.received("ExecInspect")); n != 1 {
				t.Errorf("%d inspections, want the one that follows the end of the stream", n)
			}
			if len(logs.records(t)) != 1 {
				t.Errorf("the records are %s", logs.text())
			}
			if !tc.wantGone {
				if out.err != nil || out.code != tc.wantCode {
					t.Fatalf("Exec returned %d, %v, want %d and no error", out.code, out.err, tc.wantCode)
				}
				return
			}
			if !errors.Is(out.err, sandbox.ErrRuntimeUnavailable) || !errdefs.IsNotFound(out.err) {
				t.Fatalf("Exec returned %d, %v, want an ErrRuntimeUnavailable that keeps the daemon's not-found", out.code, out.err)
			}
			if errors.Is(out.err, sandbox.ErrSupervisorUnavailable) {
				t.Errorf("the error wraps ErrSupervisorUnavailable: %v", out.err)
			}
			if out.code != 0 {
				t.Errorf("the code with the error is %d", out.code)
			}
		})
	}
}
