//go:build linux

package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/vislake/speed/pkg/sandbox/internal/wire"
)

func init() { runSupervisorBody = superviseRun }

const (
	// superviseMarkerName names the environment entry that marks every process the command
	// starts, so the manager can find them by environment as well as by session.
	superviseMarkerName = "SPEED_SANDBOX_COMMAND"
	// superviseAbortWait bounds the wait for the first process to exit after a start was
	// given up.
	superviseAbortWait = 10 * time.Second
	// superviseReadSize is the size of one read from a command's output.
	superviseReadSize = 32 << 10
	// superviseDrainCap bounds the bytes taken from one stream when the output is drained, so a
	// process that keeps writing cannot hold the supervisor.
	superviseDrainCap = 8 << 20
)

// superviseBeforeClaim, when set, runs just before the claim is made. Tests use it to hold
// the start at that point.
var superviseBeforeClaim func()

// superviseStreams are the standard streams of one command. The child ends belong to the
// first process and are closed in the supervisor once it has started; the parent ends are the
// supervisor's.
type superviseStreams struct {
	// childIn is nil when standard input is the null device.
	childIn, childOut, childErr *os.File
	// input is the supervisor's write end of standard input, or the terminal's main side.
	// It is nil when the command has no input.
	input *os.File
	// out and errOut are the supervisor's read ends. errOut is nil with a terminal, whose
	// output is one stream.
	out, errOut *os.File
	// master is the terminal's main side, nil without a terminal.
	master *os.File

	childFiles  []*os.File
	parentFiles []*os.File
}

// supervisePrepareStreams makes the streams the request declares (step 2).
func supervisePrepareStreams(req wire.RunRequest) (*superviseStreams, error) {
	s := &superviseStreams{}
	var err error
	if req.TTY != nil {
		err = s.openTerminal(*req.TTY)
	} else {
		err = s.openPipes(req.Stdin)
	}
	if err != nil {
		s.closeAll()
		return nil, err
	}
	return s, nil
}

func (s *superviseStreams) openPipes(stdin bool) error {
	if stdin {
		r, w, err := os.Pipe()
		if err != nil {
			return err
		}
		s.childIn, s.input = r, w
		s.childFiles = append(s.childFiles, r)
		s.parentFiles = append(s.parentFiles, w)
	}
	var err error
	if s.out, s.childOut, err = s.pipe(); err != nil {
		return err
	}
	s.errOut, s.childErr, err = s.pipe()
	return err
}

// pipe returns a pipe's read end for the parent and its write end for the child.
func (s *superviseStreams) pipe() (parent, child *os.File, err error) {
	r, w, err := os.Pipe()
	if err != nil {
		return nil, nil, err
	}
	s.parentFiles = append(s.parentFiles, r)
	s.childFiles = append(s.childFiles, w)
	return r, w, nil
}

// openTerminal opens a pseudo-terminal of the declared size. The main side is polled
// non-blocking; the subordinate side is every standard stream of the child.
func (s *superviseStreams) openTerminal(size wire.TTYSize) error {
	fd, err := unix.Open("/dev/ptmx", unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		return fmt.Errorf("open terminal: %w", err)
	}
	master := os.NewFile(uintptr(fd), "ptmx")
	s.parentFiles = append(s.parentFiles, master)
	if err = unix.IoctlSetPointerInt(fd, unix.TIOCSPTLCK, 0); err != nil {
		return fmt.Errorf("unlock terminal: %w", err)
	}
	n, err := unix.IoctlGetInt(fd, unix.TIOCGPTN)
	if err != nil {
		return fmt.Errorf("number terminal: %w", err)
	}
	if err = unix.IoctlSetWinsize(fd, unix.TIOCSWINSZ, &unix.Winsize{Row: size.Rows, Col: size.Cols}); err != nil {
		return fmt.Errorf("size terminal: %w", err)
	}
	sfd, err := unix.Open("/dev/pts/"+strconv.Itoa(n), unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	if err != nil {
		return fmt.Errorf("open terminal subordinate: %w", err)
	}
	slave := os.NewFile(uintptr(sfd), "pts")
	s.childFiles = append(s.childFiles, slave)
	s.childIn, s.childOut, s.childErr = slave, slave, slave
	s.master, s.input, s.out = master, master, master
	return nil
}

// closeChildEnds closes the descriptors only the first process needs.
func (s *superviseStreams) closeChildEnds() {
	for _, f := range s.childFiles {
		_ = f.Close()
	}
	s.childFiles = nil
}

// closeAll closes every descriptor still open. Closing twice is harmless.
func (s *superviseStreams) closeAll() {
	s.closeChildEnds()
	for _, f := range s.parentFiles {
		_ = f.Close()
	}
}

// superviseReader copies one stream into its segment writer until the stream ends.
type superviseReader struct {
	f     *os.File
	dst   io.Writer
	done  chan struct{}
	ended bool
}

func superviseStartReader(f *os.File, dst io.Writer) *superviseReader {
	r := &superviseReader{f: f, dst: dst, done: make(chan struct{})}
	go r.loop()
	return r
}

// loop reads until end of file, a hang-up of the terminal (EIO), any other error or the
// deadline drain sets. The writer never fails, so a slow or full record does not stop it.
func (r *superviseReader) loop() {
	defer close(r.done)
	buf := make([]byte, superviseReadSize)
	for {
		n, err := r.f.Read(buf)
		if n > 0 {
			_, _ = r.dst.Write(buf[:n])
		}
		if err != nil {
			r.ended = !errors.Is(err, os.ErrDeadlineExceeded)
			return
		}
	}
}

// drain stops the loop and copies what the stream holds right now, without waiting for
// its end: a process outside the session may still hold the write end.
func (r *superviseReader) drain() {
	_ = r.f.SetReadDeadline(time.Now())
	<-r.done
	if r.ended {
		return
	}
	_ = r.f.SetReadDeadline(time.Time{})
	rc, err := r.f.SyscallConn()
	if err != nil {
		return
	}
	buf := make([]byte, superviseReadSize)
	for total := 0; total < superviseDrainCap; {
		var n int
		var rerr error
		err := rc.Read(func(fd uintptr) bool {
			n, rerr = unix.Read(int(fd), buf)
			return true
		})
		if err != nil || rerr != nil || n <= 0 {
			return
		}
		_, _ = r.dst.Write(buf[:n])
		total += n
	}
}

// superviseControl is the command side of the ctl server.
//
// It reports whether the command declared Stdin or a TTY, whether standard input has been
// closed and whether the first process has exited. Once the first process has exited every
// operation but cancel and discard answers finished, whatever else is true.
type superviseControl struct {
	hasInput bool
	tty      bool
	input    *os.File
	master   *os.File
	fin      *finisher
	capture  *captureSet

	exited atomic.Bool

	mu     sync.Mutex
	closed bool
	// sem lets one input write run at a time, so the bytes of two calls never interleave.
	sem chan struct{}
}

func newSuperviseControl(req wire.RunRequest, streams *superviseStreams, fin *finisher, capture *captureSet) *superviseControl {
	return &superviseControl{
		hasInput: req.Stdin || req.TTY != nil,
		tty:      req.TTY != nil,
		input:    streams.input,
		master:   streams.master,
		fin:      fin,
		capture:  capture,
		sem:      make(chan struct{}, 1),
	}
}

func (c *superviseControl) markExited() { c.exited.Store(true) }

func (c *superviseControl) inputCode() wire.Code {
	if c.exited.Load() {
		return wire.CodeFinished
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.hasInput || c.closed {
		return wire.CodeNoInput
	}
	return wire.CodeOK
}

// Input implements ctlServeControl. The write is non-blocking and ends when ctx does.
func (c *superviseControl) Input(ctx context.Context, p []byte) (int, wire.Code) {
	if code := c.inputCode(); code != wire.CodeOK || len(p) == 0 {
		return 0, code
	}
	select {
	case c.sem <- struct{}{}:
		defer func() { <-c.sem }()
	case <-ctx.Done():
		return 0, wire.CodeOK
	}
	if code := c.inputCode(); code != wire.CodeOK {
		return 0, code
	}
	n, err := superviseWriteCtx(ctx, c.input, p)
	switch {
	case err == nil || ctx.Err() != nil:
		return n, wire.CodeOK
	case c.exited.Load():
		return n, wire.CodeFinished
	default:
		return n, wire.CodeNoInput
	}
}

// superviseWriteCtx writes p to f, which is polled non-blocking, and gives up when ctx ends.
func superviseWriteCtx(ctx context.Context, f *os.File, p []byte) (int, error) {
	var mu sync.Mutex
	over := false
	stop := context.AfterFunc(ctx, func() {
		mu.Lock()
		defer mu.Unlock()
		if !over {
			_ = f.SetWriteDeadline(time.Now())
		}
	})
	n, err := f.Write(p)
	stop()
	mu.Lock()
	over = true
	_ = f.SetWriteDeadline(time.Time{})
	mu.Unlock()
	return n, err
}

// CloseInput implements ctlServeControl.
func (c *superviseControl) CloseInput() wire.Code {
	if c.exited.Load() {
		return wire.CodeFinished
	}
	if c.tty {
		return wire.CodeInvalid
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.hasInput || c.closed {
		return wire.CodeNoInput
	}
	c.closed = true
	_ = c.input.Close()
	return wire.CodeOK
}

// Resize implements ctlServeControl. A terminal whose ioctl fails has hung up, which only
// happens once the command is over, so that answers finished.
func (c *superviseControl) Resize(size wire.TTYSize) wire.Code {
	if c.exited.Load() {
		return wire.CodeFinished
	}
	if !c.tty {
		return wire.CodeNoTTY
	}
	rc, err := c.master.SyscallConn()
	if err != nil {
		return wire.CodeFinished
	}
	var ioerr error
	if err := rc.Control(func(fd uintptr) {
		ioerr = unix.IoctlSetWinsize(int(fd), unix.TIOCSWINSZ, &unix.Winsize{Row: size.Rows, Col: size.Cols})
	}); err != nil || ioerr != nil {
		return wire.CodeFinished
	}
	return wire.CodeOK
}

// Cancel implements ctlServeControl.
func (c *superviseControl) Cancel() { c.fin.Request(finishCancel) }

// Discard implements ctlServeControl.
func (c *superviseControl) Discard() { c.capture.Discard() }

// superviseCommandEnv builds the command's environment: the environment the supervisor was
// started with, without the role variable, overridden by the request's entries in name
// order, and last the marker entry, which wins over a request entry of the same name.
func superviseCommandEnv(inherited []string, request map[string]string, marker string) []string {
	var env []string
	index := map[string]int{}
	set := func(entry string) {
		name, _, _ := strings.Cut(entry, "=")
		if i, ok := index[name]; ok {
			env[i] = entry
			return
		}
		index[name] = len(env)
		env = append(env, entry)
	}
	for _, entry := range inherited {
		if name, _, _ := strings.Cut(entry, "="); name == runRoleEnv {
			continue
		}
		set(entry)
	}
	keys := make([]string, 0, len(request))
	for k := range request {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		set(k + "=" + request[k])
	}
	set(marker)
	return env
}

// superviseNewMarker returns a fresh marker entry.
func superviseNewMarker() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return superviseMarkerName + "=" + hex.EncodeToString(b[:]), nil
}

// superviseRun is the supervisor process's body. It follows the order of the design: read the
// oom counter, prepare the streams, listen on ctl, start the first process, write proc, claim
// the command, release the first process and report, then record output and answer ctl until
// the first process exits, and finally empty the session and write status.
//
// A failure before the claim gives up without reporting, which run takes as a failed call.
// Losing the claim reports it as abandoned.
func superviseRun(_ context.Context, plan runSupervisorPlan, report func(runReport)) int {
	runtime.GOMAXPROCS(1)
	req := plan.Request
	cmdDir := wire.CommandDir(plan.Root, plan.CommandID)
	oomBefore := finishReadOOMKill(finishMemoryEventsPath)

	streams, err := supervisePrepareStreams(req)
	if err != nil {
		return runExitCallFailed
	}
	ctl, err := ctlServeListen(cmdDir)
	if err != nil {
		streams.closeAll()
		return runExitCallFailed
	}
	marker, err := superviseNewMarker()
	if err != nil {
		ctl.close()
		streams.closeAll()
		return runExitCallFailed
	}
	spec := runLeaderSpec{
		Argv: req.Argv,
		Env:  superviseCommandEnv(os.Environ(), req.Env, marker),
		Dir:  plan.Dir,
	}

	leaderR, leaderW, err := os.Pipe()
	if err != nil {
		ctl.close()
		streams.closeAll()
		return runExitCallFailed
	}
	cmd := plan.Self.command(runRoleLeader)
	cmd.Env = append(cmd.Env, marker)
	cmd.ExtraFiles = []*os.File{leaderR}
	if streams.childIn != nil {
		cmd.Stdin = streams.childIn
	}
	cmd.Stdout = streams.childOut
	cmd.Stderr = streams.childErr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if req.TTY != nil {
		cmd.SysProcAttr.Setctty = true
		cmd.SysProcAttr.Ctty = 0
	}
	err = cmd.Start()
	_ = leaderR.Close()
	streams.closeChildEnds()
	if err != nil {
		_ = leaderW.Close()
		ctl.close()
		streams.closeAll()
		return runExitCallFailed
	}

	release := make(chan bool, 1)
	go func() {
		defer func() { _ = leaderW.Close() }()
		if runSendLeaderSpec(leaderW, spec) == nil && <-release {
			_ = runReleaseLeader(leaderW)
		}
	}()
	exited := make(chan finishLeader, 1)
	go func() {
		_ = cmd.Wait()
		leader := finishLeader{ExitCode: 1, At: time.Now()}
		if cmd.ProcessState != nil {
			if ws, ok := cmd.ProcessState.Sys().(syscall.WaitStatus); ok {
				leader = finishLeaderOf(ws, leader.At)
			}
		}
		exited <- leader
	}()
	giveUp := func() {
		release <- false
		ctl.close()
		select {
		case <-exited:
		case <-time.After(superviseAbortWait):
		}
		streams.closeAll()
	}

	pid := cmd.Process.Pid
	if persistWriteFile(filepath.Join(cmdDir, wire.ProcFile), wire.EncodeProc(wire.Proc{SessionID: pid, Marker: marker})) != nil {
		giveUp()
		return runExitCallFailed
	}
	if superviseBeforeClaim != nil {
		superviseBeforeClaim()
	}
	outcome, _ := persistCreateExclusive(filepath.Join(cmdDir, wire.ClaimFile))
	switch outcome {
	case persistCreated:
	case persistExisted:
		giveUp()
		report(runReportAbandoned)
		return 0
	default:
		giveUp()
		return runExitCallFailed
	}

	release <- true
	capture := newCaptureSet(captureConfig{
		Root: plan.Root, CommandID: plan.CommandID, Limit: req.RecordLimit, NoOutput: req.NoOutput,
	})
	fin := newFinisher(finishConfig{
		Session:    pid,
		Grace:      req.CancelGrace,
		Timeout:    req.Timeout,
		OOMBefore:  oomBefore,
		StatusPath: filepath.Join(cmdDir, wire.StatusFile),
	})
	control := newSuperviseControl(req, streams, fin, capture)
	readers := []*superviseReader{superviseStartReader(streams.out, capture.Stdout)}
	if streams.errOut != nil {
		readers = append(readers, superviseStartReader(streams.errOut, capture.Stderr))
	}
	fin.Start()
	report(runReportStarted)
	ctl.serve(control)

	leader := <-exited
	control.markExited()
	fin.Finish(leader, finishHooks{
		Drain: func() {
			for _, r := range readers {
				r.drain()
			}
		},
		Lengths:  func() (int64, int64) { return capture.Stdout.Length(), capture.Stderr.Length() },
		CloseCtl: ctl.close,
	})
	capture.Close()
	streams.closeAll()
	return 0
}
