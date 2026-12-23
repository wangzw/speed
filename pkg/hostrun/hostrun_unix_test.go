//go:build unix

package hostrun

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/core/coretest"
)

const (
	childModeEnv = "SPEED_HOSTRUN_CHILD"

	childDefaultSignals       = "default-signals"
	childDefaultInterrupt     = "default-interrupt"
	childUnwatchedSignal      = "unwatched-signal"
	childSecondSignal         = "second-signal"
	childSecondSignalFromDone = "second-signal-from-done"
	childStop                 = "stop"
	childParentCanceled       = "parent-canceled"

	readyReport  = "ready"
	canceledLine = "canceled: context canceled"
)

// TestFirstSignalCancelsContext checks that the first watched signal cancels the context with
// context.Canceled and leaves no goroutine behind.
func TestFirstSignalCancelsContext(t *testing.T) {
	warmSignalLoop()
	baseline := runtime.NumGoroutine()

	ctx, stop := SignalContext(context.Background(), syscall.SIGUSR1)
	defer stop()

	if err := ctx.Err(); err != nil {
		t.Fatalf("ctx.Err() = %v before the signal, want nil", err)
	}
	if err := syscall.Kill(os.Getpid(), syscall.SIGUSR1); err != nil {
		t.Fatalf("sending SIGUSR1 to the test process: %v", err)
	}
	awaitDone(t, ctx, context.Canceled, coretest.Scale(5*time.Second))
	awaitGoroutinesAtMost(t, baseline, coretest.Scale(5*time.Second))
	stop()
	if err := ctx.Err(); !errors.Is(err, context.Canceled) {
		t.Fatalf("ctx.Err() after stop = %v, want %v", err, context.Canceled)
	}
}

// TestSignalBeforeDoneReaderIsNotLost checks that a signal sent immediately after SignalContext
// returns cancels the context and stays cancelled for a reader that looks later.
func TestSignalBeforeDoneReaderIsNotLost(t *testing.T) {
	ctx, stop := SignalContext(context.Background(), syscall.SIGUSR2)
	defer stop()

	if err := syscall.Kill(os.Getpid(), syscall.SIGUSR2); err != nil {
		t.Fatalf("sending SIGUSR2 to the test process: %v", err)
	}
	limit := coretest.Scale(5 * time.Second)
	deadline := time.Now().Add(limit)
	pause := coretest.Scale(time.Millisecond)
	for ctx.Err() == nil {
		if time.Now().After(deadline) {
			t.Fatalf("the context was not cancelled within %s of SIGUSR2 with no reader on Done", limit)
		}
		time.Sleep(pause)
	}
	if err := ctx.Err(); !errors.Is(err, context.Canceled) {
		t.Fatalf("ctx.Err() = %v, want %v", err, context.Canceled)
	}
	select {
	case <-ctx.Done():
	default:
		t.Fatal("the context is cancelled but Done is not closed")
	}
}

// TestSignalContextChildProcess checks the behaviours that need a process of their own: the
// default signal set and a signal outside it, the second signal's default handling including a
// second signal sent as soon as Done is observed, and the default handling restored by stop and
// by a cancelled parent.
func TestSignalContextChildProcess(t *testing.T) {
	if mode := os.Getenv(childModeEnv); mode != "" {
		runSignalChild(t, mode)
		return
	}
	for _, scenario := range []struct {
		mode string
		run  func(*testing.T, time.Duration)
	}{
		{childDefaultSignals, runDefaultSignalsScenario},
		{childDefaultInterrupt, runDefaultInterruptScenario},
		{childUnwatchedSignal, runUnwatchedSignalScenario},
		{childSecondSignal, runSecondSignalScenario},
		{childSecondSignalFromDone, runSecondSignalFromDoneScenario},
		{childStop, runStopScenario},
		{childParentCanceled, runParentCanceledScenario},
	} {
		t.Run(scenario.mode, func(t *testing.T) {
			scenario.run(t, coretest.Scale(10*time.Second))
		})
	}
}

// runSignalChild executes the child-process side of the scenario named by mode.
func runSignalChild(t *testing.T, mode string) {
	t.Helper()
	switch mode {
	case childDefaultSignals, childDefaultInterrupt:
		ctx, stop := SignalContext(context.Background())
		defer stop()
		reportLine(readyReport)
		awaitChildCanceled(t, ctx)
		waitChildStdin(t)
	case childUnwatchedSignal:
		ctx, stop := SignalContext(context.Background())
		defer stop()
		reportLine(readyReport)
		<-ctx.Done()
		reportLine(canceledLine)
	case childSecondSignal:
		ctx, stop := SignalContext(context.Background(), syscall.SIGTERM)
		defer stop()
		reportLine(readyReport)
		awaitChildCanceled(t, ctx)
		waitChildStdin(t)
	case childSecondSignalFromDone:
		ctx, stop := SignalContext(context.Background(), syscall.SIGTERM)
		defer stop()
		releaseChildren := widenCancelWindow(ctx)
		defer releaseChildren()
		go func() {
			<-ctx.Done()
			_ = syscall.Kill(os.Getpid(), syscall.SIGTERM)
		}()
		reportLine(readyReport)
		waitChildStdin(t)
	case childStop:
		ctx, stop := SignalContext(context.Background(), syscall.SIGTERM)
		stop()
		if err := ctx.Err(); !errors.Is(err, context.Canceled) {
			t.Fatalf("ctx.Err() after stop = %v, want %v", err, context.Canceled)
		}
		reportLine(readyReport)
		waitChildStdin(t)
	case childParentCanceled:
		warmSignalLoop()
		parent, cancelParent := context.WithCancel(context.Background())
		ctx, stop := SignalContext(parent, syscall.SIGTERM)
		defer stop()
		baseline := runtime.NumGoroutine()
		cancelParent()
		<-ctx.Done()
		if err := ctx.Err(); !errors.Is(err, context.Canceled) {
			t.Fatalf("ctx.Err() after the parent ended = %v, want %v", err, context.Canceled)
		}
		awaitGoroutinesAtMost(t, baseline-1, coretest.Scale(5*time.Second))
		reportLine(readyReport)
		waitChildStdin(t)
	default:
		t.Fatalf("unknown child mode %q", mode)
	}
}

// widenCancelWindow derives many children from ctx so that a cancel performed
// before the signal registration is released spends time on them after Done
// closes, giving a reader of Done time to send its signal in that window.
func widenCancelWindow(ctx context.Context) func() {
	children := make([]context.CancelFunc, 0, 100000)
	for range 100000 {
		_, cancel := context.WithCancel(ctx)
		children = append(children, cancel)
	}
	return func() {
		for _, cancel := range children {
			cancel()
		}
	}
}

func reportLine(line string) {
	fmt.Println(line)
}

func awaitChildCanceled(t *testing.T, ctx context.Context) {
	t.Helper()
	limit := coretest.Scale(5 * time.Second)
	timer := time.NewTimer(limit)
	defer timer.Stop()
	select {
	case <-ctx.Done():
	case <-timer.C:
		t.Fatalf("the context was not cancelled within %s", limit)
	}
	reportLine("canceled: " + ctx.Err().Error())
}

func waitChildStdin(t *testing.T) {
	t.Helper()
	if _, err := io.Copy(io.Discard, os.Stdin); err != nil {
		t.Fatalf("reading standard input: %v", err)
	}
}

// runDefaultSignalsScenario checks that with no sigs SIGTERM cancels the context and the process
// survives.
func runDefaultSignalsScenario(t *testing.T, limit time.Duration) {
	runDefaultSignalScenario(t, childDefaultSignals, syscall.SIGTERM, limit)
}

// runDefaultInterruptScenario checks that with no sigs SIGINT cancels the context and the
// process survives.
func runDefaultInterruptScenario(t *testing.T, limit time.Duration) {
	runDefaultSignalScenario(t, childDefaultInterrupt, syscall.SIGINT, limit)
}

func runDefaultSignalScenario(t *testing.T, mode string, sig syscall.Signal, limit time.Duration) {
	p := startChild(t, mode)
	p.waitLine(t, readyReport, limit)
	p.signal(t, sig)
	p.waitLine(t, canceledLine, limit)
	select {
	case <-p.done:
		t.Fatalf("the child exited on %v instead of surviving: wait error %v; output:\n%s\nstderr:\n%s",
			sig, p.waitErr, p.stdout(), p.stderr())
	default:
	}
	if err := p.cmd.Process.Signal(syscall.Signal(0)); err != nil {
		t.Fatalf("the child did not survive %v: %v; output:\n%s\nstderr:\n%s", sig, err, p.stdout(), p.stderr())
	}
	if err := p.stdin.Close(); err != nil {
		t.Fatalf("closing the child's standard input: %v", err)
	}
	if err := p.waitExit(t, limit); err != nil {
		t.Fatalf("the child that survived %v exited with %v, want exit status 0; output:\n%s\nstderr:\n%s",
			sig, err, p.stdout(), p.stderr())
	}
}

// runUnwatchedSignalScenario checks that with no sigs SIGHUP keeps the operating system's
// default handling.
func runUnwatchedSignalScenario(t *testing.T, limit time.Duration) {
	p := startChild(t, childUnwatchedSignal)
	p.waitLine(t, readyReport, limit)
	p.signal(t, syscall.SIGHUP)
	p.requireKilledBySignal(t, syscall.SIGHUP, "SIGHUP", limit)
}

// runSecondSignalScenario checks that a second SIGTERM after the first cancels ends the child by
// the operating system's default handling.
func runSecondSignalScenario(t *testing.T, limit time.Duration) {
	p := startChild(t, childSecondSignal)
	p.waitLine(t, readyReport, limit)
	p.signal(t, syscall.SIGTERM)
	p.waitLine(t, canceledLine, limit)
	p.signal(t, syscall.SIGTERM)
	p.requireKilledBySIGTERM(t, limit)
}

// runSecondSignalFromDoneScenario checks that a SIGTERM sent as soon as Done closes ends the
// child, so the registration is released before the context is cancelled.
func runSecondSignalFromDoneScenario(t *testing.T, limit time.Duration) {
	p := startChild(t, childSecondSignalFromDone)
	p.waitLine(t, readyReport, limit)
	p.signal(t, syscall.SIGTERM)
	p.requireKilledBySIGTERM(t, coretest.Scale(2*time.Second))
}

// runStopScenario checks that one SIGTERM kills the child after it called stop.
func runStopScenario(t *testing.T, limit time.Duration) {
	p := startChild(t, childStop)
	p.waitLine(t, readyReport, limit)
	p.signal(t, syscall.SIGTERM)
	p.requireKilledBySIGTERM(t, limit)
}

// runParentCanceledScenario checks that one SIGTERM kills the child after its parent context was
// cancelled.
func runParentCanceledScenario(t *testing.T, limit time.Duration) {
	p := startChild(t, childParentCanceled)
	p.waitLine(t, readyReport, limit)
	p.signal(t, syscall.SIGTERM)
	p.requireKilledBySIGTERM(t, limit)
}

type childProcess struct {
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	lines   chan string
	done    chan struct{}
	waitErr error

	mu     sync.Mutex
	output []string
	diag   []string
}

func startChild(t *testing.T, mode string) *childProcess {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestSignalContextChildProcess$", "-test.count=1")
	cmd.Env = append(os.Environ(), childModeEnv+"="+mode)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("opening the child's standard output: %v", err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		t.Fatalf("opening the child's standard error: %v", err)
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatalf("opening the child's standard input: %v", err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("starting the %s child: %v", mode, err)
	}

	p := &childProcess{
		cmd:   cmd,
		stdin: stdin,
		lines: make(chan string, 64),
		done:  make(chan struct{}),
	}
	var readers sync.WaitGroup
	readers.Add(2)
	go func() {
		defer readers.Done()
		defer close(p.lines)
		scanner := bufio.NewScanner(stdout)
		for scanner.Scan() {
			line := scanner.Text()
			p.mu.Lock()
			p.output = append(p.output, line)
			p.mu.Unlock()
			p.lines <- line
		}
		_, _ = io.Copy(io.Discard, stdout)
	}()
	go func() {
		defer readers.Done()
		scanner := bufio.NewScanner(stderr)
		for scanner.Scan() {
			line := scanner.Text()
			p.mu.Lock()
			p.diag = append(p.diag, line)
			p.mu.Unlock()
		}
		_, _ = io.Copy(io.Discard, stderr)
	}()
	go func() {
		readers.Wait()
		p.waitErr = cmd.Wait()
		close(p.done)
	}()
	t.Cleanup(func() {
		_ = p.stdin.Close()
		select {
		case <-p.done:
		default:
			_ = p.cmd.Process.Kill()
			<-p.done
		}
	})
	return p
}

func (p *childProcess) waitLine(t *testing.T, want string, limit time.Duration) {
	t.Helper()
	timer := time.NewTimer(limit)
	defer timer.Stop()
	for {
		select {
		case line, ok := <-p.lines:
			if !ok {
				t.Fatalf("the child ended without writing %q; output:\n%s\nstderr:\n%s",
					want, p.stdout(), p.stderr())
			}
			if line == want {
				return
			}
		case <-timer.C:
			t.Fatalf("the child did not write %q within %s; output:\n%s\nstderr:\n%s",
				want, limit, p.stdout(), p.stderr())
		}
	}
}

func (p *childProcess) signal(t *testing.T, sig syscall.Signal) {
	t.Helper()
	if err := p.cmd.Process.Signal(sig); err != nil {
		t.Fatalf("sending %v to the child: %v; output:\n%s\nstderr:\n%s",
			sig, err, p.stdout(), p.stderr())
	}
}

func (p *childProcess) waitExit(t *testing.T, limit time.Duration) error {
	t.Helper()
	timer := time.NewTimer(limit)
	defer timer.Stop()
	select {
	case <-p.done:
		return p.waitErr
	case <-timer.C:
		_ = p.cmd.Process.Kill()
		<-p.done
		t.Fatalf("the child did not end within %s; output:\n%s\nstderr:\n%s",
			limit, p.stdout(), p.stderr())
		return nil
	}
}

func (p *childProcess) requireKilledBySIGTERM(t *testing.T, limit time.Duration) {
	t.Helper()
	p.requireKilledBySignal(t, syscall.SIGTERM, "SIGTERM", limit)
}

func (p *childProcess) requireKilledBySignal(t *testing.T, want syscall.Signal, name string, limit time.Duration) {
	t.Helper()
	err := p.waitExit(t, limit)
	status, ok := p.cmd.ProcessState.Sys().(syscall.WaitStatus)
	if !ok || !status.Signaled() || status.Signal() != want {
		t.Fatalf("the child ended with %v (wait error %v), want killed by %s; output:\n%s\nstderr:\n%s",
			p.cmd.ProcessState, err, name, p.stdout(), p.stderr())
	}
}

func (p *childProcess) stdout() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return strings.Join(p.output, "\n")
}

func (p *childProcess) stderr() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return strings.Join(p.diag, "\n")
}
