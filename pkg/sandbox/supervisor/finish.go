//go:build linux

package main

import (
	"os"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/vislake/speed/pkg/sandbox/internal/wire"
)

// finishMemoryEventsPath is the cgroup v2 file that carries the oom_kill counter.
const finishMemoryEventsPath = "/sys/fs/cgroup/memory.events"

// finishMemoryEventsLimit bounds the memory.events read; the file holds a few short lines.
const finishMemoryEventsLimit = 4096

// finishKind says why a command is being terminated.
type finishKind int

const (
	// finishCancel is a cancel request.
	finishCancel finishKind = iota + 1
	// finishTimeout is the command's timeout expiring.
	finishTimeout
)

// finishOOM is one reading of the oom_kill counter. Known is false when the counter is
// unavailable, as under cgroup v1.
type finishOOM struct {
	Count int64
	Known bool
}

// finishReadOOMKill reads the oom_kill line of the memory.events file at path. A missing
// file, a missing line or an unparsable value gives an unknown reading.
func finishReadOOMKill(path string) finishOOM {
	p, err := persistReadSmall(path, finishMemoryEventsLimit)
	if err != nil {
		return finishOOM{}
	}
	for line := range strings.SplitSeq(string(p), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 || fields[0] != "oom_kill" {
			continue
		}
		n, err := strconv.ParseInt(fields[1], 10, 64)
		if err != nil || n < 0 {
			return finishOOM{}
		}
		return finishOOM{Count: n, Known: true}
	}
	return finishOOM{}
}

// finishLeader is how the command's first process ended.
type finishLeader struct {
	// ExitCode is the exit code; it means something only when Signal is zero.
	ExitCode int
	// Signal is the signal that killed the process, or zero.
	Signal syscall.Signal
	// At is when the process was seen to have exited.
	At time.Time
}

// finishLeaderOf converts a wait status into a finishLeader.
func finishLeaderOf(ws syscall.WaitStatus, at time.Time) finishLeader {
	if ws.Signaled() {
		return finishLeader{Signal: ws.Signal(), At: at}
	}
	return finishLeader{ExitCode: ws.ExitStatus(), At: at}
}

// finishProcessGone reports whether pid no longer counts as a live process: its stat file
// cannot be read, or its state is Z and it only waits to be reaped.
func finishProcessGone(pid int) bool {
	stat, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return true
	}
	_, rest, found := strings.CutLast(string(stat), ")")
	if !found {
		return false
	}
	fields := strings.Fields(rest)
	return len(fields) > 0 && fields[0] == "Z"
}

// finishLiveMembers returns the processes of session sid that are not zombies.
func finishLiveMembers(sid int) ([]int, error) {
	all, err := wire.SessionMembers(sid, "")
	if err != nil {
		return nil, err
	}
	live := all[:0]
	for _, pid := range all {
		if !finishProcessGone(pid) {
			live = append(live, pid)
		}
	}
	return live, nil
}

// finishConfig configures a finisher. Only MemoryEvents, PollInterval, RetryInterval and the
// function fields have defaults; every other field is used as given, so a zero Grace sends
// SIGKILL at once and an empty StatusPath is retried forever. Tests replace the clock, waits,
// signals and writes.
type finishConfig struct {
	// Session is the id of the command's session.
	Session int
	// Grace is the wait between SIGTERM and SIGKILL, and the longest wait for the session to
	// empty once the first process has exited.
	Grace time.Duration
	// Timeout starts a two-stage termination when it expires; zero means no timer.
	Timeout time.Duration
	// OOMBefore is the counter read before the command started; its zero value is an unknown
	// reading.
	OOMBefore finishOOM
	// MemoryEvents is the path of memory.events.
	MemoryEvents string
	// StatusPath is the path of the status file to write.
	StatusPath string
	// PollInterval is the wait between looks at the session.
	PollInterval time.Duration
	// RetryInterval is the wait between attempts to write the status file.
	RetryInterval time.Duration

	Now       func() time.Time
	Wait      func(time.Duration)
	Signal    func(pid int, sig syscall.Signal) error
	Members   func(sid int) ([]int, error)
	WriteFile func(path string, data []byte) error
}

// finisher terminates a command's session, empties it and writes the command's status.
type finisher struct {
	cfg finishConfig

	mu           sync.Mutex
	killAt       time.Time
	cancelAt     time.Time
	timeoutAt    time.Time
	killTimer    *time.Timer
	timeoutTimer *time.Timer
	stopped      bool
}

func newFinisher(cfg finishConfig) *finisher {
	if cfg.MemoryEvents == "" {
		cfg.MemoryEvents = finishMemoryEventsPath
	}
	if cfg.PollInterval <= 0 {
		cfg.PollInterval = 50 * time.Millisecond
	}
	if cfg.RetryInterval <= 0 {
		cfg.RetryInterval = time.Second
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Wait == nil {
		cfg.Wait = time.Sleep
	}
	if cfg.Signal == nil {
		cfg.Signal = func(pid int, sig syscall.Signal) error { return syscall.Kill(pid, sig) }
	}
	if cfg.Members == nil {
		cfg.Members = finishLiveMembers
	}
	if cfg.WriteFile == nil {
		cfg.WriteFile = persistWriteFile
	}
	return &finisher{cfg: cfg}
}

// Start arms the timeout timer when Timeout is not zero.
func (f *finisher) Start() {
	if f.cfg.Timeout <= 0 {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.stopped {
		return
	}
	f.timeoutTimer = time.AfterFunc(f.cfg.Timeout, func() { f.Request(finishTimeout) })
}

// Stop disarms both timers and ignores later requests. It is safe to call more than once.
func (f *finisher) Stop() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stopped = true
	if f.killTimer != nil {
		f.killTimer.Stop()
	}
	if f.timeoutTimer != nil {
		f.timeoutTimer.Stop()
	}
}

// Request starts the two-stage termination: SIGTERM to the session now and SIGKILL to what
// is left after Grace. A repeated request keeps the first deadline and sends nothing more;
// it is still recorded for the end reason.
func (f *finisher) Request(kind finishKind) {
	now := f.cfg.Now()
	f.mu.Lock()
	if f.stopped {
		f.mu.Unlock()
		return
	}
	switch kind {
	case finishCancel:
		if f.cancelAt.IsZero() {
			f.cancelAt = now
		}
	case finishTimeout:
		if f.timeoutAt.IsZero() {
			f.timeoutAt = now
		}
	}
	first := f.killAt.IsZero()
	if first {
		f.killAt = now.Add(f.cfg.Grace)
		f.killTimer = time.AfterFunc(f.cfg.Grace, func() { f.signalLive(syscall.SIGKILL) })
	}
	f.mu.Unlock()
	if first {
		f.signalLive(syscall.SIGTERM)
	}
}

// signalLive sends sig to every live process of the session and returns how many there were.
func (f *finisher) signalLive(sig syscall.Signal) int {
	pids, err := f.cfg.Members(f.cfg.Session)
	if err != nil {
		return 0
	}
	for _, pid := range pids {
		_ = f.cfg.Signal(pid, sig)
	}
	return len(pids)
}

// reason decides how the command ended and its exit code, from the requests that
// arrived no later than the first process's exit. Timeout comes before cancel, and an
// out-of-memory end needs SIGKILL and a counter that rose.
func (f *finisher) reason(leader finishLeader, after finishOOM) (string, int) {
	code := leader.ExitCode
	if leader.Signal != 0 {
		code = 128 + int(leader.Signal)
	}
	f.mu.Lock()
	timedOut := !f.timeoutAt.IsZero() && !f.timeoutAt.After(leader.At)
	cancelled := !f.cancelAt.IsZero() && !f.cancelAt.After(leader.At)
	f.mu.Unlock()
	switch {
	case timedOut:
		return "timeout", code
	case cancelled:
		return "cancelled", code
	case leader.Signal == syscall.SIGKILL && finishOOMRose(f.cfg.OOMBefore, after):
		return "oom", code
	}
	return "exited", code
}

// finishOOMRose reports whether the counter is known on both readings and grew.
func finishOOMRose(before, after finishOOM) bool {
	return before.Known && after.Known && after.Count > before.Count
}

// clearSession waits until the session has no live process on two looks in a row, and
// returns when that was confirmed. Once Grace has passed since start, or an earlier SIGKILL
// time set by a request has come, it sends SIGKILL to what remains on every look.
func (f *finisher) clearSession(start time.Time) time.Time {
	empties := 0
	for {
		now := f.cfg.Now()
		pids, err := f.cfg.Members(f.cfg.Session)
		switch {
		case err != nil:
			empties = 0
		case len(pids) == 0:
			empties++
			if empties == 2 {
				return now
			}
		default:
			empties = 0
			if !now.Before(f.killDeadline(start)) {
				for _, pid := range pids {
					_ = f.cfg.Signal(pid, syscall.SIGKILL)
				}
			}
		}
		f.cfg.Wait(f.cfg.PollInterval)
	}
}

// killDeadline is the time SIGKILL is due: Grace after start, or the deadline a request
// set when that is earlier.
func (f *finisher) killDeadline(start time.Time) time.Time {
	deadline := start.Add(f.cfg.Grace)
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.killAt.IsZero() && f.killAt.Before(deadline) {
		return f.killAt
	}
	return deadline
}

// finishHooks are the steps of the supervisor that surround writing the status.
type finishHooks struct {
	// Drain reads the bytes still in the pipes or the terminal into the segments.
	Drain func()
	// Lengths returns the total length of each stream.
	Lengths func() (stdout, stderr int64)
	// CloseCtl closes the ctl socket.
	CloseCtl func()
}

// Finish ends the command once its first process has exited. It empties the session, drains
// the output, writes the status file, retrying until it is written, and only then closes
// ctl. The status it wrote is returned.
func (f *finisher) Finish(leader finishLeader, hooks finishHooks) wire.Status {
	f.Stop()
	reason, code := f.reason(leader, finishReadOOMKill(f.cfg.MemoryEvents))
	confirmed := f.clearSession(f.cfg.Now())
	hooks.Drain()
	stdout, stderr := hooks.Lengths()
	status := wire.Status{
		Reason:       reason,
		ExitCode:     code,
		FinishedAt:   confirmed.UTC(),
		StdoutLength: stdout,
		StderrLength: stderr,
		OOMKilled:    finishOOMRose(f.cfg.OOMBefore, finishReadOOMKill(f.cfg.MemoryEvents)),
	}
	data := wire.EncodeStatus(status)
	for f.cfg.WriteFile(f.cfg.StatusPath, data) != nil {
		f.cfg.Wait(f.cfg.RetryInterval)
	}
	hooks.CloseCtl()
	return status
}
