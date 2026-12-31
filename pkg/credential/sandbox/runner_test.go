package sandbox

import (
	"context"
	"errors"
	"fmt"
	"math"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/credential"
	sbx "github.com/vislake/speed/pkg/sandbox"
)

const (
	runnerTestSandbox = "sb-run"
	runnerTestCommand = "cmd-run"

	runnerOutputMarker = "out-marker-7Qz"
	runnerEnvMarker    = "env-marker-9Kp"
	runnerArgMarker    = "arg-marker-4Wd"
)

// runnerErrReader is an output stream whose reads fail with err.
type runnerErrReader struct{ err error }

func (r runnerErrReader) Read([]byte) (int, error) { return 0, r.err }
func (r runnerErrReader) Offset() int64            { return 0 }
func (r runnerErrReader) Close() error             { return nil }

func runnerTestSpec() credential.RunSpec {
	return credential.RunSpec{
		Image:   "tool:1",
		User:    credential.User{UID: 1000, GID: 1001},
		Dir:     credential.DirRef{Tenant: "t1", Credential: "c1", Path: "/srv/dirs/t1/c1"},
		Target:  "/work/cred",
		Argv:    []string{"tool", "refresh", runnerArgMarker},
		Env:     map[string]string{"TOOL_TOKEN": runnerEnvMarker},
		Timeout: time.Minute,
	}
}

func runnerTestCtx(t *testing.T) context.Context {
	t.Helper()
	return withTestTenant(t.Context(), "t1")
}

// runnerFieldDiff names the exported fields of the struct got that differ
// from those of want. It never prints a value: a declaration or a command spec
// carries the tool's environment and arguments.
func runnerFieldDiff[T any](got, want T) string {
	g, w := reflect.ValueOf(got), reflect.ValueOf(want)
	var names []string
	for i := range g.NumField() {
		if !reflect.DeepEqual(g.Field(i).Interface(), w.Field(i).Interface()) {
			names = append(names, g.Type().Field(i).Name)
		}
	}
	return strings.Join(names, ", ")
}

// runnerFinished is a command that finished for reason.
func runnerFinished(reason sbx.Reason, exitCode int) sbx.Command {
	return sbx.Command{
		ID: runnerTestCommand, SandboxID: runnerTestSandbox, State: sbx.CommandFinished,
		Reason: reason, ExitCode: exitCode,
	}
}

// runnerScript scripts s for a run that creates sandbox runnerTestSandbox,
// starts runnerTestCommand, streams runnerOutputMarker and ends as finished.
func runnerScript(s *fakeSandboxes, finished sbx.Command) {
	s.createFn = func(context.Context, sbx.Declaration) (sbx.Sandbox, error) {
		return sbx.Sandbox{ID: runnerTestSandbox, State: sbx.StateRunning}, nil
	}
	s.runFn = func(context.Context, string, sbx.CommandSpec) (sbx.Command, error) {
		return sbx.Command{ID: runnerTestCommand, SandboxID: runnerTestSandbox, State: sbx.CommandRunning}, nil
	}
	s.outputFn = func(context.Context, string, sbx.OutputQuery) (sbx.OutputReader, error) {
		return newOutputReader(0, runnerOutputMarker), nil
	}
	s.commandFn = func(context.Context, string) (sbx.Command, error) { return finished, nil }
}

// runnerExpectDestroyedOnce checks that s destroyed the temporary sandbox
// exactly once, with a context that had not ended and belonged to tenant t1.
func runnerExpectDestroyedOnce(t *testing.T, s *fakeSandboxes) {
	t.Helper()
	calls := s.destroyCalls.all()
	if len(calls) != 1 {
		t.Fatalf("Destroy called %d times, want once", len(calls))
	}
	if c := calls[0]; c.ID != runnerTestSandbox || c.Ended || c.Tenant != "t1" {
		t.Errorf("Destroy = %q, ended %v, tenant %q, want %q, not ended, t1", c.ID, c.Ended, c.Tenant, runnerTestSandbox)
	}
}

func TestRunCreatesLabelledSandbox(t *testing.T) {
	r := newTestProduct(t)
	runnerScript(r.sandboxes, runnerFinished(sbx.ReasonExited, 0))

	if _, err := r.p.Run(runnerTestCtx(t), runnerTestSpec()); err != nil {
		t.Fatalf("Run = %v, want nil", err)
	}

	creates := r.sandboxes.createCalls.all()
	if len(creates) != 1 {
		t.Fatalf("Create called %d times, want once", len(creates))
	}
	if creates[0].Tenant != "t1" {
		t.Errorf("Create ran in tenant %q, want t1", creates[0].Tenant)
	}
	deadline := testStart.Add(time.Minute + 5*time.Minute).UnixMilli()
	want := sbx.Declaration{
		Image:  "tool:1",
		User:   sbx.User{UID: 1000, GID: 1001},
		Mounts: []sbx.Mount{{Source: testMountSource, SubPath: "t1/c1", Target: "/work/cred"}},
		Labels: map[string]string{
			"credential.sandbox.runner":   "1",
			"credential.sandbox.deadline": strconv.FormatInt(deadline, 10),
		},
	}
	if diff := runnerFieldDiff(creates[0].Decl, want); diff != "" {
		t.Errorf("the Create declaration differs in %s", diff)
	}
	if got := creates[0].Decl; got.Calls || got.Isolated || got.Env != nil || got.Ports != nil || got.Limits != (sbx.Limits{}) || got.IdempotencyKey != "" {
		t.Error("the Create declaration sets Calls, Isolated, Env, Ports, Limits or an idempotency key, want none of them")
	}

	r.clock.Advance(time.Hour)
	runnerScript(r.sandboxes, runnerFinished(sbx.ReasonExited, 0))
	spec := runnerTestSpec()
	spec.Timeout = 90 * time.Second
	if _, err := r.p.Run(runnerTestCtx(t), spec); err != nil {
		t.Fatalf("second Run = %v, want nil", err)
	}
	later := r.sandboxes.createCalls.all()[1].Decl.Labels["credential.sandbox.deadline"]
	wantLater := strconv.FormatInt(testStart.Add(time.Hour+90*time.Second+5*time.Minute).UnixMilli(), 10)
	if later != wantLater {
		t.Errorf("deadline after the clock moved = %s, want %s", later, wantLater)
	}
}

func TestRunMountsDirectory(t *testing.T) {
	r := newTestProduct(t)
	runnerScript(r.sandboxes, runnerFinished(sbx.ReasonExited, 0))
	spec := runnerTestSpec()
	spec.Dir = credential.DirRef{Tenant: "t7", Credential: "c-9", Path: "/srv/dirs/t7/c-9"}
	spec.Target = "/home/tool/.config"

	if _, err := r.p.Run(withTestTenant(t.Context(), "t7"), spec); err != nil {
		t.Fatalf("Run = %v, want nil", err)
	}
	want := []sbx.Mount{{Source: testMountSource, SubPath: "t7/c-9", Target: "/home/tool/.config", ReadOnly: false}}
	if got := r.sandboxes.createCalls.all()[0].Decl.Mounts; !reflect.DeepEqual(got, want) {
		t.Errorf("mounts = %+v, want %+v", got, want)
	}
}

func TestRunPassesCommand(t *testing.T) {
	r := newTestProduct(t)
	runnerScript(r.sandboxes, runnerFinished(sbx.ReasonExited, 0))
	spec := runnerTestSpec()

	if _, err := r.p.Run(runnerTestCtx(t), spec); err != nil {
		t.Fatalf("Run = %v, want nil", err)
	}
	runs := r.sandboxes.runCalls.all()
	if len(runs) != 1 {
		t.Fatalf("Run called %d times, want once", len(runs))
	}
	want := sbx.CommandSpec{Argv: spec.Argv, Env: spec.Env, Timeout: spec.Timeout}
	if runs[0].ID != runnerTestSandbox {
		t.Errorf("Run was asked of sandbox %q, want %q", runs[0].ID, runnerTestSandbox)
	}
	if diff := runnerFieldDiff(runs[0].Spec, want); diff != "" {
		t.Errorf("the command spec Run got differs in %s", diff)
	}
	outputs := r.sandboxes.outputCalls.all()
	if len(outputs) != 1 || outputs[0].CommandID != runnerTestCommand ||
		outputs[0].Query != (sbx.OutputQuery{Stream: sbx.Stdout, Offset: 0, Follow: true}) {
		t.Errorf("Output calls = %+v, want one following stdout of %s from 0", outputs, runnerTestCommand)
	}
	if got := r.sandboxes.commandCalls.all(); len(got) != 1 || got[0].CommandID != runnerTestCommand {
		t.Errorf("Command calls = %+v, want one for %s", got, runnerTestCommand)
	}
}

func TestRunReturnsExitCode(t *testing.T) {
	for _, code := range []int{0, 1, 3, 255} {
		t.Run(fmt.Sprintf("exit %d", code), func(t *testing.T) {
			r := newTestProduct(t)
			runnerScript(r.sandboxes, runnerFinished(sbx.ReasonExited, code))
			got, err := r.p.Run(runnerTestCtx(t), runnerTestSpec())
			if err != nil || got != code {
				t.Errorf("Run = %d, %v, want %d, nil", got, err, code)
			}
		})
	}

	t.Run("still running after the output", func(t *testing.T) {
		r := newTestProduct(t)
		runnerScript(r.sandboxes, runnerFinished(sbx.ReasonExited, 7))
		running := sbx.Command{ID: runnerTestCommand, State: sbx.CommandRunning}
		answers := []sbx.Command{running, running, runnerFinished(sbx.ReasonExited, 7)}
		r.sandboxes.commandFn = func(context.Context, string) (sbx.Command, error) {
			n := r.sandboxes.commandCalls.count()
			return answers[n-1], nil
		}
		ctx, cancel := context.WithCancel(runnerTestCtx(t))
		defer cancel()
		advanced := make(chan struct{})
		go func() {
			defer close(advanced)
			for range 2 {
				deadline := time.Now().Add(coretest.Scale(10 * time.Second))
				for r.clock.Waiters() == 0 && time.Now().Before(deadline) {
					time.Sleep(time.Millisecond)
				}
				if r.clock.Waiters() == 0 {
					t.Error("Run did not wait on the clock for the next poll")
					cancel()
					return
				}
				r.clock.Advance(runnerPollInterval)
			}
		}()
		got, err := r.p.Run(ctx, runnerTestSpec())
		<-advanced
		if err != nil || got != 7 {
			t.Fatalf("Run = %d, %v, want 7, nil", got, err)
		}
		if n := r.sandboxes.commandCalls.count(); n != 3 {
			t.Errorf("Command asked %d times, want 3", n)
		}
		runnerExpectDestroyedOnce(t, r.sandboxes)
	})
}

func TestRunFailsOnTimeoutLostOOM(t *testing.T) {
	for _, reason := range []sbx.Reason{sbx.ReasonTimeout, sbx.ReasonLost, sbx.ReasonOOM, sbx.ReasonCancelled, sbx.ReasonDestroyed} {
		t.Run(string(reason), func(t *testing.T) {
			r := newTestProduct(t)
			runnerScript(r.sandboxes, runnerFinished(reason, 0))
			got, err := r.p.Run(runnerTestCtx(t), runnerTestSpec())
			if err == nil {
				t.Fatalf("Run = %d, nil, want an error", got)
			}
			if msg := err.Error(); !strings.Contains(msg, string(reason)) || !strings.Contains(msg, runnerTestSandbox) {
				t.Errorf("error %q does not name the way it ended and the sandbox", msg)
			}
			for _, s := range sentinels {
				if errors.Is(err, s) {
					t.Errorf("error wraps %v", s)
				}
			}
			runnerExpectDestroyedOnce(t, r.sandboxes)
		})
	}
}

func TestRunReopensOutputAfterDisconnect(t *testing.T) {
	t.Run("resumes at the offset", func(t *testing.T) {
		r := newTestProduct(t)
		runnerScript(r.sandboxes, runnerFinished(sbx.ReasonExited, 4))
		first, second, third := newBrokenOutputReader(0, "abc"), newBrokenOutputReader(3, "defg"), newOutputReader(7, "h")
		r.sandboxes.outputFn = outputSequence(first, second, third)

		got, err := r.p.Run(runnerTestCtx(t), runnerTestSpec())
		if err != nil || got != 4 {
			t.Fatalf("Run = %d, %v, want 4, nil", got, err)
		}
		var offsets []int64
		for _, c := range r.sandboxes.outputCalls.all() {
			if c.CommandID != runnerTestCommand || c.Query.Stream != sbx.Stdout || !c.Query.Follow {
				t.Errorf("Output call = %+v, want following stdout of %s", c, runnerTestCommand)
			}
			offsets = append(offsets, c.Query.Offset)
		}
		if want := []int64{0, 3, 7}; !reflect.DeepEqual(offsets, want) {
			t.Errorf("Output offsets = %v, want %v", offsets, want)
		}
		for i, reader := range []*fakeOutputReader{first, second, third} {
			if !reader.isClosed() {
				t.Errorf("output reader %d was not closed", i)
			}
		}
	})

	t.Run("gives up when no byte arrives", func(t *testing.T) {
		r := newTestProduct(t)
		runnerScript(r.sandboxes, runnerFinished(sbx.ReasonExited, 0))
		var readers []sbx.OutputReader
		for range runnerMaxStalledReads + 2 {
			readers = append(readers, newBrokenOutputReader(0, ""))
		}
		r.sandboxes.outputFn = outputSequence(readers...)

		_, err := r.p.Run(runnerTestCtx(t), runnerTestSpec())
		if !errors.Is(err, sbx.ErrRuntimeUnavailable) {
			t.Fatalf("Run = %v, want an error wrapping ErrRuntimeUnavailable", err)
		}
		if n := r.sandboxes.outputCalls.count(); n != runnerMaxStalledReads {
			t.Errorf("Output opened %d times, want %d", n, runnerMaxStalledReads)
		}
		runnerExpectDestroyedOnce(t, r.sandboxes)
	})
}

func TestRunDestroysSandbox(t *testing.T) {
	cases := []struct {
		name    string
		script  func(s *fakeSandboxes)
		wantErr error
	}{
		{"success", func(*fakeSandboxes) {}, nil},
		{"command exits non-zero", func(s *fakeSandboxes) {
			s.commandFn = func(context.Context, string) (sbx.Command, error) { return runnerFinished(sbx.ReasonExited, 9), nil }
		}, nil},
		{"command fails", func(s *fakeSandboxes) {
			s.commandFn = func(context.Context, string) (sbx.Command, error) { return runnerFinished(sbx.ReasonTimeout, 0), nil }
		}, nil},
		{"Run fails", func(s *fakeSandboxes) {
			s.runFn = func(context.Context, string, sbx.CommandSpec) (sbx.Command, error) {
				return sbx.Command{}, sbx.ErrStateConflict
			}
		}, sbx.ErrStateConflict},
		{"Output fails", func(s *fakeSandboxes) {
			s.outputFn = func(context.Context, string, sbx.OutputQuery) (sbx.OutputReader, error) {
				return nil, sbx.ErrSandboxBusy
			}
		}, sbx.ErrSandboxBusy},
		{"Command fails", func(s *fakeSandboxes) {
			s.commandFn = func(context.Context, string) (sbx.Command, error) { return sbx.Command{}, sbx.ErrRuntimeUnavailable }
		}, sbx.ErrRuntimeUnavailable},
		{"Create fails after the sandbox exists", func(s *fakeSandboxes) {
			s.createFn = func(context.Context, sbx.Declaration) (sbx.Sandbox, error) {
				return sbx.Sandbox{ID: runnerTestSandbox}, sbx.ErrRuntimeUnavailable
			}
		}, sbx.ErrRuntimeUnavailable},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := newTestProduct(t)
			runnerScript(r.sandboxes, runnerFinished(sbx.ReasonExited, 0))
			c.script(r.sandboxes)
			_, err := r.p.Run(runnerTestCtx(t), runnerTestSpec())
			if c.wantErr != nil && !errors.Is(err, c.wantErr) {
				t.Errorf("Run = %v, want an error wrapping %v", err, c.wantErr)
			}
			runnerExpectDestroyedOnce(t, r.sandboxes)
			if got := r.logs.String(); strings.Contains(got, "level=WARN") {
				t.Errorf("a successful Destroy logged %q", got)
			}
		})
	}

	t.Run("nothing to destroy when Create made no sandbox", func(t *testing.T) {
		r := newTestProduct(t)
		r.sandboxes.createFn = func(context.Context, sbx.Declaration) (sbx.Sandbox, error) {
			return sbx.Sandbox{}, sbx.ErrQuotaExceeded
		}
		if _, err := r.p.Run(runnerTestCtx(t), runnerTestSpec()); !errors.Is(err, sbx.ErrQuotaExceeded) {
			t.Fatalf("Run = %v, want ErrQuotaExceeded", err)
		}
		if n := r.sandboxes.destroyCalls.count(); n != 0 {
			t.Errorf("Destroy called %d times, want none", n)
		}
	})

	t.Run("an already destroyed sandbox is not a failure", func(t *testing.T) {
		r := newTestProduct(t)
		runnerScript(r.sandboxes, runnerFinished(sbx.ReasonExited, 5))
		r.sandboxes.destroyFn = func(context.Context, string) error { return fmt.Errorf("gone: %w", sbx.ErrSandboxNotFound) }
		got, err := r.p.Run(runnerTestCtx(t), runnerTestSpec())
		if err != nil || got != 5 {
			t.Errorf("Run = %d, %v, want 5, nil", got, err)
		}
		if logs := r.logs.String(); strings.Contains(logs, "level=WARN") {
			t.Errorf("ErrSandboxNotFound from Destroy logged %q", logs)
		}
	})

	t.Run("a Destroy failure is only logged", func(t *testing.T) {
		r := newTestProduct(t)
		runnerScript(r.sandboxes, runnerFinished(sbx.ReasonExited, 5))
		r.sandboxes.destroyFn = func(context.Context, string) error { return errScripted }
		got, err := r.p.Run(runnerTestCtx(t), runnerTestSpec())
		if err != nil || got != 5 {
			t.Errorf("Run = %d, %v, want 5, nil", got, err)
		}
		logs := r.logs.String()
		if strings.Count(logs, "level=WARN") != 1 || !strings.Contains(logs, "sandbox_id="+runnerTestSandbox) ||
			!strings.Contains(logs, "cause=") {
			t.Errorf("logs = %q, want one Warn naming the sandbox and the cause", logs)
		}
	})
}

func TestRunDestroysAfterCancel(t *testing.T) {
	t.Run("while reading the output", func(t *testing.T) {
		r := newTestProduct(t)
		runnerScript(r.sandboxes, runnerFinished(sbx.ReasonExited, 0))
		ctx, cancel := context.WithCancel(runnerTestCtx(t))
		defer cancel()
		r.sandboxes.outputFn = func(context.Context, string, sbx.OutputQuery) (sbx.OutputReader, error) {
			cancel()
			return runnerErrReader{err: context.Canceled}, nil
		}
		_, err := r.p.Run(ctx, runnerTestSpec())
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Run = %v, want an error wrapping context.Canceled", err)
		}
		runnerExpectDestroyedOnce(t, r.sandboxes)
	})

	t.Run("while waiting for the command", func(t *testing.T) {
		r := newTestProduct(t)
		runnerScript(r.sandboxes, runnerFinished(sbx.ReasonExited, 0))
		r.sandboxes.commandFn = func(context.Context, string) (sbx.Command, error) {
			return sbx.Command{ID: runnerTestCommand, State: sbx.CommandRunning}, nil
		}
		ctx, cancel := context.WithCancel(runnerTestCtx(t))
		defer cancel()
		go func() {
			deadline := time.Now().Add(coretest.Scale(10 * time.Second))
			for r.clock.Waiters() == 0 && time.Now().Before(deadline) {
				time.Sleep(time.Millisecond)
			}
			if r.clock.Waiters() == 0 {
				t.Error("Run did not wait on the clock for the next poll")
			}
			cancel()
		}()
		_, err := r.p.Run(ctx, runnerTestSpec())
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Run = %v, want an error wrapping context.Canceled", err)
		}
		runnerExpectDestroyedOnce(t, r.sandboxes)
	})
}

func TestRunRejectsSpec(t *testing.T) {
	cases := []struct {
		name   string
		change func(*credential.RunSpec)
	}{
		{"zero timeout", func(s *credential.RunSpec) { s.Timeout = 0 }},
		{"negative timeout", func(s *credential.RunSpec) { s.Timeout = -time.Second }},
		{"negative UID", func(s *credential.RunSpec) { s.User.UID = -1 }},
		{"negative GID", func(s *credential.RunSpec) { s.User.GID = -1 }},
		{"UID beyond uint32", func(s *credential.RunSpec) { s.User.UID = math.MaxUint32 + 1 }},
		{"GID beyond uint32", func(s *credential.RunSpec) { s.User.GID = math.MaxUint32 + 1 }},
		{"empty tenant", func(s *credential.RunSpec) { s.Dir.Tenant = "" }},
		{"empty credential", func(s *credential.RunSpec) { s.Dir.Credential = "" }},
		{"credential with a slash", func(s *credential.RunSpec) { s.Dir.Credential = "a/b" }},
		{"credential dot dot", func(s *credential.RunSpec) { s.Dir.Credential = ".." }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := newTestProduct(t)
			runnerScript(r.sandboxes, runnerFinished(sbx.ReasonExited, 0))
			spec := runnerTestSpec()
			c.change(&spec)
			if _, err := r.p.Run(runnerTestCtx(t), spec); err == nil {
				t.Error("Run = nil, want an error")
			}
			if n := r.sandboxes.callCount(); n != 0 {
				t.Errorf("Sandboxes was called %d times, want none", n)
			}
		})
	}

	t.Run("the largest IDs are accepted", func(t *testing.T) {
		r := newTestProduct(t)
		runnerScript(r.sandboxes, runnerFinished(sbx.ReasonExited, 0))
		spec := runnerTestSpec()
		spec.User = credential.User{UID: math.MaxUint32, GID: math.MaxUint32}
		if _, err := r.p.Run(runnerTestCtx(t), spec); err != nil {
			t.Fatalf("Run = %v, want nil", err)
		}
		if got := r.sandboxes.createCalls.all()[0].Decl.User; got != (sbx.User{UID: math.MaxUint32, GID: math.MaxUint32}) {
			t.Errorf("user = %+v, want the largest IDs", got)
		}
	})
}

func TestRunWithoutMountSource(t *testing.T) {
	r := newTestProduct(t, withoutMountSource())
	runnerScript(r.sandboxes, runnerFinished(sbx.ReasonExited, 0))
	_, err := r.p.Run(runnerTestCtx(t), runnerTestSpec())
	if !errors.Is(err, credential.ErrUnsupported) {
		t.Errorf("Run = %v, want an error wrapping credential.ErrUnsupported", err)
	}
	if n := r.sandboxes.callCount(); n != 0 {
		t.Errorf("Sandboxes was called %d times, want none", n)
	}
}

func TestRunRejectsOtherTenant(t *testing.T) {
	for name, ctx := range map[string]context.Context{
		"another tenant": withTestTenant(t.Context(), "t2"),
		"no tenant":      t.Context(),
	} {
		t.Run(name, func(t *testing.T) {
			r := newTestProduct(t)
			runnerScript(r.sandboxes, runnerFinished(sbx.ReasonExited, 0))
			_, err := r.p.Run(ctx, runnerTestSpec())
			if err == nil {
				t.Fatal("Run = nil, want an error")
			}
			if !strings.Contains(err.Error(), `"t1"`) {
				t.Errorf("error %q does not name the directory's tenant", err)
			}
			if n := r.sandboxes.callCount(); n != 0 {
				t.Errorf("Sandboxes was called %d times, want none", n)
			}
		})
	}
}

func TestRunCreateFailure(t *testing.T) {
	for _, want := range []error{sbx.ErrQuotaExceeded, sbx.ErrCapacityExceeded, sbx.ErrImageNotAllowed, sbx.ErrMountNotAllowed} {
		t.Run(want.Error(), func(t *testing.T) {
			r := newTestProduct(t)
			r.sandboxes.createFn = func(context.Context, sbx.Declaration) (sbx.Sandbox, error) {
				return sbx.Sandbox{}, fmt.Errorf("backend said no: %w", want)
			}
			got, err := r.p.Run(runnerTestCtx(t), runnerTestSpec())
			if !errors.Is(err, want) || got != 0 {
				t.Errorf("Run = %d, %v, want 0 and an error wrapping %v", got, err, want)
			}
			for _, s := range sentinels {
				if errors.Is(err, s) {
					t.Errorf("error wraps %v", s)
				}
			}
			if n := r.sandboxes.runCalls.count(); n != 0 {
				t.Errorf("Run was called %d times after the failed Create", n)
			}
		})
	}
}

func TestRunKeepsOutputOutOfLogsAndErrors(t *testing.T) {
	check := func(t *testing.T, r *testRig, err error) {
		t.Helper()
		texts := map[string]string{"the logs": r.logs.String()}
		if err != nil {
			texts["the error"] = err.Error()
		}
		for what, text := range texts {
			for _, marker := range []string{runnerOutputMarker, runnerEnvMarker, runnerArgMarker} {
				if strings.Contains(text, marker) {
					t.Errorf("%s hold the marker %s", what, marker)
				}
			}
		}
	}

	t.Run("a command that failed and a Destroy that failed", func(t *testing.T) {
		r := newTestProduct(t)
		runnerScript(r.sandboxes, runnerFinished(sbx.ReasonTimeout, 0))
		r.sandboxes.destroyFn = func(context.Context, string) error { return errScripted }
		_, err := r.p.Run(runnerTestCtx(t), runnerTestSpec())
		if err == nil || !strings.Contains(r.logs.String(), "level=WARN") {
			t.Fatalf("Run failed: %t, a Warn was logged: %t, want both", err != nil, strings.Contains(r.logs.String(), "level=WARN"))
		}
		check(t, r, err)
	})

	t.Run("a stream that broke and a Run that failed", func(t *testing.T) {
		r := newTestProduct(t)
		runnerScript(r.sandboxes, runnerFinished(sbx.ReasonExited, 0))
		r.sandboxes.outputFn = outputSequence(
			newBrokenOutputReader(0, runnerOutputMarker),
			runnerErrReader{err: sbx.ErrStateConflict},
		)
		_, err := r.p.Run(runnerTestCtx(t), runnerTestSpec())
		if !errors.Is(err, sbx.ErrStateConflict) {
			t.Fatalf("Run = %v, want ErrStateConflict", err)
		}
		check(t, r, err)
	})

	t.Run("a start that failed", func(t *testing.T) {
		r := newTestProduct(t)
		runnerScript(r.sandboxes, runnerFinished(sbx.ReasonExited, 0))
		r.sandboxes.runFn = func(context.Context, string, sbx.CommandSpec) (sbx.Command, error) {
			return sbx.Command{}, sbx.ErrInvalidRequest
		}
		_, err := r.p.Run(runnerTestCtx(t), runnerTestSpec())
		if err == nil {
			t.Fatal("Run = nil, want an error")
		}
		check(t, r, err)
	})
}
