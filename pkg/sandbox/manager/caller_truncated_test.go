package manager

import (
	"context"
	"errors"
	"io"
	"sync"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/sandbox"
	"github.com/vislake/speed/pkg/sandbox/internal/wire"
)

const truncatedSandboxID = "00000000-0000-4000-8000-000000000996"

// newTruncatedHarness builds a manager with the real caller and the named real
// seams. Its supervisor writes first, if any, closes started and holds the
// reply open until stop, which the runtime's Release and Remove call, as
// stopping an instance cuts its execs; the reply then ends with no end frame.
func newTruncatedHarness(t *testing.T, e engine, first func(io.Writer) error, seams ...string) (
	h *reconcileHarness, started <-chan struct{}, stop func(),
) {
	t.Helper()
	opened, cut := make(chan struct{}), make(chan struct{})
	stop = sync.OnceFunc(func() { close(cut) })
	sup := newFakeSupervisor(callerAmd64)
	sup.handle = func(ctx context.Context, s *supervisorSession) error {
		if _, err := readRequest(s); err != nil {
			return err
		}
		if first != nil {
			if err := first(s.Out); err != nil {
				return err
			}
		}
		close(opened)
		select {
		case <-cut:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	stopped := func(context.Context, string) error { stop(); return nil }
	rt := &fakeRuntime{execFn: sup.exec, releaseFn: stopped, removeFn: stopped}
	h = newReconcileHarness(t, e, withRuntime(rt), withRealSeam(append(seams, "caller")...), withConfig(config{
		Supervisors:       reconcileRunningSupervisors,
		SupervisorDigests: map[string]string{"amd64": callerAmd64},
	}))
	return h, opened, stop
}

func truncatedAwait[T any](t *testing.T, what string, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(coretest.Scale(20 * time.Second)):
		t.Fatalf("timed out waiting for %s", what)
		var zero T
		return zero
	}
}

func truncatedWantLevel(t *testing.T, logs *reconcileLogs, level string) {
	t.Helper()
	lines := logs.withMessage(t, "sandbox supervisor reply is invalid")
	if len(lines) != 1 || lines[0].Level != level || lines[0].Fields["cause"] != "truncated" {
		t.Errorf("reply lines = %+v, want one at %s with cause truncated", lines, level)
	}
}

// TestTruncatedStatusReplyWarnsOnlyWhileRunning checks that a reconciliation
// round's status reply cut by destroying the sandbox is logged at Debug, while
// one cut with the sandbox still running is a Warn.
func TestTruncatedStatusReplyWarnsOnlyWhileRunning(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		for name, level := range map[string]string{"destroyed": "DEBUG", "running": "WARN"} {
			t.Run(name, func(t *testing.T) {
				h, started, stop := newTruncatedHarness(t, e, nil, "refresher", "destroyer")
				seedReconcileSandbox(t, h.testManager, tablesTestTenant, truncatedSandboxID, rowStateRunning)
				reconcileWritePublished(t, h.testManager, tablesTestTenant, truncatedSandboxID, "[]")
				seedReconcileCommand(t, h.testManager, tablesTestTenant, truncatedSandboxID, "cmd-cut")
				reconcileObserving(h.testManager, []string{truncatedSandboxID})
				round := make(chan error, 1)
				go func() { round <- h.m.reconcileOnce(t.Context()) }()
				truncatedAwait(t, "the status call", started)
				if name == "running" {
					stop()
				} else if err := h.m.Destroy(enteredContext(t, string(tablesTestTenant)), truncatedSandboxID); err != nil {
					t.Fatalf("Destroy: %v", err)
				}
				if err := truncatedAwait(t, "the round", round); err != nil {
					t.Fatalf("reconcileOnce: %v", err)
				}
				truncatedWantLevel(t, h.logs, level)
			})
		}
	})
}

// TestTruncatedOutputWarnsOnlyWhileRunning checks that a following Output cut
// by a forced Suspend still fails the Read with ErrRuntimeUnavailable but is
// logged at Debug, while one cut with the sandbox still running is a Warn.
func TestTruncatedOutputWarnsOnlyWhileRunning(t *testing.T) {
	prompt := func(w io.Writer) error {
		return wire.WriteFrame(w, wire.Frame{Kind: wire.KindData, Payload: wire.EncodeOutputChunk(0, []byte("$ "))})
	}
	forEachEngine(t, func(t *testing.T, e engine) {
		for name, level := range map[string]string{"force-suspended": "DEBUG", "running": "WARN"} {
			t.Run(name, func(t *testing.T) {
				h, _, stop := newTruncatedHarness(t, e, prompt)
				seedSandbox(t, h.testManager, truncatedSandboxID)
				cmd := tablesCommandRow(t, "cmd-cut", truncatedSandboxID, sandbox.CommandSpec{Argv: []string{"sh"}})
				if err := h.seeded(t).Create(&cmd).Error; err != nil {
					t.Fatalf("seeding the command: %v", err)
				}
				ctx := enteredContext(t, string(tablesTestTenant))
				r, err := h.m.Output(ctx, "cmd-cut", sandbox.OutputQuery{Stream: sandbox.Stdout, Follow: true})
				if err != nil {
					t.Fatalf("Output: %v", err)
				}
				t.Cleanup(func() { _ = r.Close() })
				buf := make([]byte, 16)
				read := make(chan error, 1)
				go func() { _, readErr := r.Read(buf); read <- readErr }()
				if err = truncatedAwait(t, "the first chunk", read); err != nil {
					t.Fatalf("reading the first chunk: %v", err)
				}
				if name == "running" {
					stop()
				} else if err = h.m.Suspend(ctx, truncatedSandboxID, sandbox.SuspendOptions{Force: true}); err != nil {
					t.Fatalf("Suspend: %v", err)
				}
				go func() { _, readErr := r.Read(buf); read <- readErr }()
				if err = truncatedAwait(t, "the read after the cut", read); !errors.Is(err, sandbox.ErrRuntimeUnavailable) {
					t.Fatalf("Read after the cut = %v, want ErrRuntimeUnavailable", err)
				}
				truncatedWantLevel(t, h.logs, level)
			})
		}
	})
}
