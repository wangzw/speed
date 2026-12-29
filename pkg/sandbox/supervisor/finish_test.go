//go:build linux

package main

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/sandbox/internal/wire"
)

func init() {
	startHelperRoles["finish-exit-now"] = func() int { return 0 }
	startHelperRoles["finish-ignore-term"] = func() int {
		signal.Ignore(syscall.SIGTERM)
		fmt.Println("ready")
		time.Sleep(time.Hour)
		return 0
	}
	// Starts a TERM-ignoring child in its own session and exits at once, so the session
	// keeps one process that the first process no longer parents.
	startHelperRoles["finish-leader-bg"] = func() int {
		exe, err := os.Executable()
		if err != nil {
			return 3
		}
		cmd := exec.Command(exe, "-test.run=^TestStartHelperProcess$")
		cmd.Env = append(os.Environ(), startHelperEnv+"=finish-ignore-term")
		cmd.Stdout = os.Stdout
		if err := cmd.Start(); err != nil {
			return 3
		}
		return 0
	}
	// Starts a child in a session of its own and never reaps it, so that session ends up
	// holding one zombie whose parent is alive.
	startHelperRoles["finish-zombie-parent"] = func() int {
		exe, err := os.Executable()
		if err != nil {
			return 3
		}
		cmd := exec.Command(exe, "-test.run=^TestStartHelperProcess$")
		cmd.Env = append(os.Environ(), startHelperEnv+"=finish-exit-now")
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		if err := cmd.Start(); err != nil {
			return 3
		}
		fmt.Println("pid", cmd.Process.Pid)
		for !finishStateIsZombie(cmd.Process.Pid) {
			time.Sleep(5 * time.Millisecond)
		}
		fmt.Println("ready")
		time.Sleep(time.Hour)
		return 0
	}
}

func finishStateIsZombie(pid int) bool {
	stat, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return false
	}
	s := string(stat)
	fields := strings.Fields(s[strings.LastIndexByte(s, ')')+1:])
	return len(fields) > 0 && fields[0] == "Z"
}

// finishPipe returns a pipe whose write end a helper process can use as its standard output.
func finishPipe(t *testing.T) (*bufio.Reader, *os.File, *os.File) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	t.Cleanup(func() {
		_ = r.Close()
		_ = w.Close()
	})
	return bufio.NewReader(r), r, w
}

func finishReadLine(t *testing.T, br *bufio.Reader, r *os.File) string {
	t.Helper()
	if err := r.SetReadDeadline(time.Now().Add(coretest.Scale(10 * time.Second))); err != nil {
		t.Fatalf("set read deadline: %v", err)
	}
	line, err := br.ReadString('\n')
	if err != nil {
		t.Fatalf("read helper line: %v", err)
	}
	return strings.TrimSpace(line)
}

// finishWaitLeader waits for the helper to exit and returns how it ended.
func finishWaitLeader(t *testing.T, p *startHelperProc) finishLeader {
	t.Helper()
	select {
	case <-p.done:
	case <-time.After(coretest.Scale(10 * time.Second)):
		t.Fatalf("helper %d did not exit", p.Pid)
	}
	return finishLeaderOf(p.Cmd.ProcessState.Sys().(syscall.WaitStatus), time.Now())
}

// finishClock is a clock that only moves when something waits.
type finishClock struct {
	mu sync.Mutex
	t  time.Time
}

func newFinishClock() *finishClock { return &finishClock{t: time.Unix(1_700_000_000, 0)} }

func (c *finishClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *finishClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

// finishSignalLog records the signals a finisher sends, with the fake time of each.
type finishSignalLog struct {
	mu    sync.Mutex
	clock *finishClock
	sent  []finishSent
}

type finishSent struct {
	Pid int
	Sig syscall.Signal
	At  time.Time
}

func (l *finishSignalLog) Signal(pid int, sig syscall.Signal) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.sent = append(l.sent, finishSent{pid, sig, l.clock.Now()})
	return nil
}

func (l *finishSignalLog) count(sig syscall.Signal) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := 0
	for _, s := range l.sent {
		if s.Sig == sig {
			n++
		}
	}
	return n
}

func (l *finishSignalLog) first(sig syscall.Signal) (finishSent, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, s := range l.sent {
		if s.Sig == sig {
			return s, true
		}
	}
	return finishSent{}, false
}

// finishFake builds a finisher on a fake clock whose waits advance it.
func finishFake(t *testing.T, cfg finishConfig, members func() []int) (*finisher, *finishClock, *finishSignalLog) {
	t.Helper()
	clock := newFinishClock()
	log := &finishSignalLog{clock: clock}
	cfg.Now = clock.Now
	cfg.Wait = clock.Advance
	cfg.Signal = log.Signal
	cfg.Members = func(int) ([]int, error) { return members(), nil }
	if cfg.PollInterval == 0 {
		cfg.PollInterval = time.Second
	}
	if cfg.StatusPath == "" {
		cfg.StatusPath = filepath.Join(t.TempDir(), wire.StatusFile)
	}
	f := newFinisher(cfg)
	t.Cleanup(f.Stop)
	return f, clock, log
}

func finishNoHooks() finishHooks {
	return finishHooks{
		Drain:    func() {},
		Lengths:  func() (int64, int64) { return 0, 0 },
		CloseCtl: func() {},
	}
}

func finishWaitStatusOf(p *startHelperProc) syscall.WaitStatus {
	return p.Cmd.ProcessState.Sys().(syscall.WaitStatus)
}

// TestFinishTerminateEscalates checks that a cancel sends SIGTERM to the session first and SIGKILL
// only after the grace period for processes that ignore it, and that a process that obeys SIGTERM
// is not killed.
func TestFinishTerminateEscalates(t *testing.T) {
	grace := 300 * time.Millisecond

	t.Run("sigkill after the grace", func(t *testing.T) {
		br, r, w := finishPipe(t)
		p := startHelper(t, "finish-ignore-term", startHelperOptions{NewSession: true, Stdout: w})
		if got := finishReadLine(t, br, r); got != "ready" {
			t.Fatalf("helper said %q", got)
		}
		f := newFinisher(finishConfig{Session: p.Pid, Grace: grace})
		t.Cleanup(f.Stop)

		start := time.Now()
		f.Request(finishCancel)
		finishWaitLeader(t, p)
		if elapsed := time.Since(start); elapsed < grace {
			t.Fatalf("process killed after %v, before the %v grace", elapsed, grace)
		}
		if ws := finishWaitStatusOf(p); !ws.Signaled() || ws.Signal() != syscall.SIGKILL {
			t.Fatalf("wait status %v, want death by SIGKILL", ws)
		}
	})

	t.Run("sigterm is enough for a process that obeys it", func(t *testing.T) {
		p := startHelper(t, "start-sleep", startHelperOptions{NewSession: true})
		f := newFinisher(finishConfig{Session: p.Pid, Grace: coretest.Scale(time.Minute)})
		t.Cleanup(f.Stop)

		f.Request(finishCancel)
		finishWaitLeader(t, p)
		if ws := finishWaitStatusOf(p); !ws.Signaled() || ws.Signal() != syscall.SIGTERM {
			t.Fatalf("wait status %v, want death by SIGTERM", ws)
		}
	})
}

// TestFinishRepeatedCancelKeepsGrace checks that repeated cancel or timeout requests neither move
// the kill deadline nor send SIGTERM again.
func TestFinishRepeatedCancelKeepsGrace(t *testing.T) {
	f, clock, log := finishFake(t, finishConfig{Session: 1, Grace: 10 * time.Second}, func() []int { return []int{7} })

	f.Request(finishCancel)
	f.mu.Lock()
	first := f.killAt
	f.mu.Unlock()
	clock.Advance(4 * time.Second)
	f.Request(finishCancel)
	f.Request(finishTimeout)

	f.mu.Lock()
	second := f.killAt
	f.mu.Unlock()
	if !second.Equal(first) {
		t.Fatalf("kill deadline moved from %v to %v after a repeated request", first, second)
	}
	if n := log.count(syscall.SIGTERM); n != 1 {
		t.Fatalf("SIGTERM sent %d times, want once", n)
	}
}

// TestFinishTimeoutTerminates checks that an expired timeout terminates the session with SIGTERM
// and records the end as a timeout, and that a zero timeout arms no timer and sends no signal.
func TestFinishTimeoutTerminates(t *testing.T) {
	t.Run("expiry terminates the session", func(t *testing.T) {
		p := startHelper(t, "start-sleep", startHelperOptions{NewSession: true})
		f := newFinisher(finishConfig{Session: p.Pid, Grace: coretest.Scale(time.Minute), Timeout: 100 * time.Millisecond})
		t.Cleanup(f.Stop)

		f.Start()
		leader := finishWaitLeader(t, p)
		if leader.Signal != syscall.SIGTERM {
			t.Fatalf("leader ended with %+v, want SIGTERM", leader)
		}
		if reason, code := f.reason(leader, finishOOM{}); reason != "timeout" || code != 128+int(syscall.SIGTERM) {
			t.Fatalf("reason %q code %d, want timeout and 143", reason, code)
		}
	})

	t.Run("a zero timeout arms no timer", func(t *testing.T) {
		f, _, log := finishFake(t, finishConfig{Session: 1, Grace: time.Second}, func() []int { return []int{7} })
		f.Start()
		time.Sleep(coretest.Scale(100 * time.Millisecond))
		if f.timeoutTimer != nil {
			t.Fatal("a timer was armed for a zero timeout")
		}
		if n := len(log.sent); n != 0 {
			t.Fatalf("%d signals sent without a timeout or a request", n)
		}
	})
}

// TestFinishClearsSessionAfterLeader checks that after the leader exits the supervisor waits out
// the grace period, kills what remains of the session and records the leader's exit, and that only
// two consecutive empty looks at the session end the wait.
func TestFinishClearsSessionAfterLeader(t *testing.T) {
	t.Run("a background process is killed after the grace", func(t *testing.T) {
		grace := 300 * time.Millisecond
		br, r, w := finishPipe(t)
		p := startHelper(t, "finish-leader-bg", startHelperOptions{NewSession: true, Stdout: w})
		if got := finishReadLine(t, br, r); got != "ready" {
			t.Fatalf("helper said %q", got)
		}
		leader := finishWaitLeader(t, p)
		statusPath := filepath.Join(t.TempDir(), wire.StatusFile)
		f := newFinisher(finishConfig{Session: p.Pid, Grace: grace, StatusPath: statusPath, MemoryEvents: filepath.Join(t.TempDir(), "absent")})
		t.Cleanup(f.Stop)

		start := time.Now()
		f.Finish(leader, finishNoHooks())
		if elapsed := time.Since(start); elapsed < grace {
			t.Fatalf("session cleared after %v, before the %v grace", elapsed, grace)
		}
		if left, _ := finishLiveMembers(p.Pid); len(left) != 0 {
			t.Fatalf("processes left in the session: %v", left)
		}
		raw, err := os.ReadFile(statusPath)
		if err != nil {
			t.Fatalf("status not written: %v", err)
		}
		st, err := wire.DecodeStatus(raw)
		if err != nil || st.Reason != "exited" || st.ExitCode != 0 {
			t.Fatalf("status %+v, err %v; want exited with code 0", st, err)
		}
	})

	t.Run("two empty looks in a row are needed", func(t *testing.T) {
		looks := [][]int{{7}, {}, {7}, {}, {}}
		calls := 0
		f, _, log := finishFake(t, finishConfig{Session: 1, Grace: time.Hour}, func() []int {
			if calls >= len(looks) {
				t.Fatalf("session looked at %d times, want %d", calls+1, len(looks))
			}
			calls++
			return looks[calls-1]
		})
		f.Finish(finishLeader{At: time.Now()}, finishNoHooks())
		if calls != len(looks) {
			t.Fatalf("session looked at %d times, want %d", calls, len(looks))
		}
		if n := log.count(syscall.SIGKILL); n != 0 {
			t.Fatalf("SIGKILL sent %d times inside the grace", n)
		}
	})
}

// TestFinishSparesOtherSessions checks that ending one command's session leaves the processes of
// another session untouched.
func TestFinishSparesOtherSessions(t *testing.T) {
	brA, rA, wA := finishPipe(t)
	a := startHelper(t, "finish-leader-bg", startHelperOptions{NewSession: true, Stdout: wA})
	brB, rB, wB := finishPipe(t)
	b := startHelper(t, "finish-ignore-term", startHelperOptions{NewSession: true, Stdout: wB})
	finishReadLine(t, brA, rA)
	finishReadLine(t, brB, rB)

	f := newFinisher(finishConfig{
		Session: a.Pid, Grace: 200 * time.Millisecond,
		StatusPath: filepath.Join(t.TempDir(), wire.StatusFile), MemoryEvents: filepath.Join(t.TempDir(), "absent"),
	})
	t.Cleanup(f.Stop)
	f.Request(finishCancel)
	f.Finish(finishWaitLeader(t, a), finishNoHooks())

	if left, _ := finishLiveMembers(a.Pid); len(left) != 0 {
		t.Fatalf("session %d still holds %v", a.Pid, left)
	}
	select {
	case <-b.done:
		t.Fatalf("process %d of another session was ended", b.Pid)
	default:
	}
	if err := syscall.Kill(b.Pid, 0); err != nil {
		t.Fatalf("process %d of another session is gone: %v", b.Pid, err)
	}
}

// TestFinishKeepsEarlierKillDeadline checks that when the leader exits after a cancel the SIGKILL
// still comes at the deadline the cancel set, not a fresh grace period from the exit.
func TestFinishKeepsEarlierKillDeadline(t *testing.T) {
	killed := false
	var log *finishSignalLog
	f, clock, log := finishFake(t, finishConfig{Session: 1, Grace: 10 * time.Second}, func() []int {
		if killed || log.count(syscall.SIGKILL) > 0 {
			killed = true
			return nil
		}
		return []int{7}
	})

	start := clock.Now()
	f.Request(finishCancel)
	clock.Advance(time.Second)
	f.Finish(finishLeader{At: clock.Now()}, finishNoHooks())

	got, ok := log.first(syscall.SIGKILL)
	if !ok {
		t.Fatal("SIGKILL was never sent")
	}
	if want := start.Add(10 * time.Second); !got.At.Equal(want) {
		t.Fatalf("SIGKILL at +%v, want +10s, the deadline the cancel set", got.At.Sub(start))
	}
}

// TestFinishReasonTable checks how the end reason and exit code are derived from the leader's exit
// or signal, whether a timeout or cancel came first, and whether the out-of-memory counter rose.
func TestFinishReasonTable(t *testing.T) {
	at := time.Unix(1_700_000_000, 0)
	early, late := -time.Second, time.Second
	none := time.Duration(0)
	rose := [2]finishOOM{{Count: 1, Known: true}, {Count: 2, Known: true}}
	flat := [2]finishOOM{{Count: 2, Known: true}, {Count: 2, Known: true}}

	tests := []struct {
		name       string
		timeoutAt  time.Duration
		cancelAt   time.Duration
		leader     finishLeader
		oom        [2]finishOOM
		wantReason string
		wantCode   int
	}{
		{"plain exit", none, none, finishLeader{ExitCode: 3}, flat, "exited", 3},
		{"timeout before exit", early, none, finishLeader{ExitCode: 0}, flat, "timeout", 0},
		{"cancel before exit", none, early, finishLeader{ExitCode: 0}, flat, "cancelled", 0},
		{"timeout beats cancel", early, early, finishLeader{Signal: syscall.SIGTERM}, flat, "timeout", 143},
		{"signal gives 128 plus number", none, none, finishLeader{Signal: syscall.SIGSEGV}, flat, "exited", 139},
		{"late timeout changes nothing", late, none, finishLeader{ExitCode: 5}, flat, "exited", 5},
		{"late cancel changes nothing", none, late, finishLeader{ExitCode: 5}, flat, "exited", 5},
		{"late timeout, early cancel", late, early, finishLeader{Signal: syscall.SIGTERM}, flat, "cancelled", 143},
		{"oom needs sigkill and a rise", none, none, finishLeader{Signal: syscall.SIGKILL}, rose, "oom", 137},
		{"sigkill without a rise", none, none, finishLeader{Signal: syscall.SIGKILL}, flat, "exited", 137},
		{"rise without sigkill", none, none, finishLeader{ExitCode: 1}, rose, "exited", 1},
		{"cancel beats oom", none, early, finishLeader{Signal: syscall.SIGKILL}, rose, "cancelled", 137},
		{"counter unknown before", none, none, finishLeader{Signal: syscall.SIGKILL}, [2]finishOOM{{}, {Count: 2, Known: true}}, "exited", 137},
		{"counter unknown after", none, none, finishLeader{Signal: syscall.SIGKILL}, [2]finishOOM{{Count: 1, Known: true}, {}}, "exited", 137},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFinisher(finishConfig{OOMBefore: tt.oom[0], Members: func(int) ([]int, error) { return nil, nil }})
			if tt.timeoutAt != 0 {
				f.timeoutAt = at.Add(tt.timeoutAt)
			}
			if tt.cancelAt != 0 {
				f.cancelAt = at.Add(tt.cancelAt)
			}
			leader := tt.leader
			leader.At = at
			reason, code := f.reason(leader, tt.oom[1])
			if reason != tt.wantReason || code != tt.wantCode {
				t.Fatalf("reason %q code %d, want %q and %d", reason, code, tt.wantReason, tt.wantCode)
			}
		})
	}
}

// TestFinishOOMCount checks that the out-of-memory kill counter is read from the cgroup events file
// and is unknown when the file is missing or malformed, and that a rise marks the status
// OOM-killed, with reason oom only when the leader died of SIGKILL.
func TestFinishOOMCount(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	reads := []struct {
		name string
		path string
		want finishOOM
	}{
		{"line present", write("ok", "low 0\nhigh 0\nmax 0\noom 2\noom_kill 3\noom_group_kill 9\n"), finishOOM{Count: 3, Known: true}},
		{"zero", write("zero", "oom_kill 0\n"), finishOOM{Count: 0, Known: true}},
		{"file missing", filepath.Join(dir, "missing"), finishOOM{}},
		{"line missing", write("noline", "low 0\noom_group_kill 4\n"), finishOOM{}},
		{"value not a number", write("nan", "oom_kill many\n"), finishOOM{}},
		{"negative value", write("neg", "oom_kill -1\n"), finishOOM{}},
		{"empty file", write("empty", ""), finishOOM{}},
	}
	for _, tt := range reads {
		t.Run(tt.name, func(t *testing.T) {
			if got := finishReadOOMKill(tt.path); got != tt.want {
				t.Fatalf("read %+v, want %+v", got, tt.want)
			}
		})
	}

	finish := func(t *testing.T, leader finishLeader, afterCount string) wire.Status {
		t.Helper()
		events := write("events-"+t.Name()[strings.LastIndexByte(t.Name(), '/')+1:], "oom_kill "+afterCount+"\n")
		f, _, _ := finishFake(t, finishConfig{
			Session: 1, Grace: time.Second, OOMBefore: finishOOM{Count: 1, Known: true}, MemoryEvents: events,
		}, func() []int { return nil })
		leader.At = f.cfg.Now()
		return f.Finish(leader, finishNoHooks())
	}

	t.Run("sigkill and a rise is oom", func(t *testing.T) {
		st := finish(t, finishLeader{Signal: syscall.SIGKILL}, "2")
		if st.Reason != "oom" || !st.OOMKilled {
			t.Fatalf("status %+v, want oom with OOMKilled", st)
		}
	})
	t.Run("a normal exit with a rise only sets OOMKilled", func(t *testing.T) {
		st := finish(t, finishLeader{ExitCode: 1}, "2")
		if st.Reason != "exited" || !st.OOMKilled || st.ExitCode != 1 {
			t.Fatalf("status %+v, want exited, code 1, OOMKilled", st)
		}
	})
	t.Run("an unchanged counter is not oom", func(t *testing.T) {
		st := finish(t, finishLeader{Signal: syscall.SIGKILL}, "1")
		if st.Reason != "exited" || st.OOMKilled {
			t.Fatalf("status %+v, want exited without OOMKilled", st)
		}
	})
}

// TestFinishStatusRetriesUntilWritten checks that a status file that cannot be written is retried
// at the retry interval until it succeeds, and that the stored status equals the one returned.
func TestFinishStatusRetriesUntilWritten(t *testing.T) {
	statusPath := filepath.Join(t.TempDir(), wire.StatusFile)
	failures := 0
	var waits []time.Duration
	clock := newFinishClock()
	f := newFinisher(finishConfig{
		Session: 1, Grace: time.Second, StatusPath: statusPath, MemoryEvents: filepath.Join(t.TempDir(), "absent"),
		PollInterval: 3 * time.Millisecond, RetryInterval: 7 * time.Millisecond,
		Now:     clock.Now,
		Wait:    func(d time.Duration) { waits = append(waits, d); clock.Advance(d) },
		Members: func(int) ([]int, error) { return nil, nil },
		WriteFile: func(path string, data []byte) error {
			if failures < 3 {
				failures++
				return errors.New("injected write failure")
			}
			return persistWriteFile(path, data)
		},
	})
	st := f.Finish(finishLeader{ExitCode: 4, At: clock.Now()}, finishNoHooks())

	retries := 0
	for _, d := range waits {
		if d == 7*time.Millisecond {
			retries++
		}
	}
	if failures != 3 || retries != 3 {
		t.Fatalf("failures %d, retry waits %d, want 3 and 3", failures, retries)
	}
	raw, err := os.ReadFile(statusPath)
	if err != nil {
		t.Fatalf("status not written: %v", err)
	}
	got, err := wire.DecodeStatus(raw)
	if err != nil || got.ExitCode != 4 || got.Reason != "exited" || !got.FinishedAt.Equal(st.FinishedAt) {
		t.Fatalf("status %+v, err %v; want the returned %+v", got, err, st)
	}
}

// TestFinishClosesCtlAfterStatus checks that finishing drains the output, takes the stream lengths,
// writes the status and only then closes the ctl socket, so no caller sees a closed socket without
// a status.
func TestFinishClosesCtlAfterStatus(t *testing.T) {
	var events []string
	statusPath := filepath.Join(t.TempDir(), wire.StatusFile)
	f, _, _ := finishFake(t, finishConfig{Session: 1, Grace: time.Second, StatusPath: statusPath}, func() []int { return nil })
	f.cfg.WriteFile = func(path string, data []byte) error {
		events = append(events, "write")
		return persistWriteFile(path, data)
	}
	f.Finish(finishLeader{At: f.cfg.Now()}, finishHooks{
		Drain: func() { events = append(events, "drain") },
		Lengths: func() (int64, int64) {
			events = append(events, "lengths")
			return 11, 22
		},
		CloseCtl: func() {
			events = append(events, "close")
			raw, err := os.ReadFile(statusPath)
			if err != nil {
				t.Errorf("ctl closed before the status was there: %v", err)
				return
			}
			if st, err := wire.DecodeStatus(raw); err != nil || st.StdoutLength != 11 || st.StderrLength != 22 {
				t.Errorf("status %+v, err %v; want lengths 11 and 22", st, err)
			}
		},
	})
	if want := []string{"drain", "lengths", "write", "close"}; !slices.Equal(events, want) {
		t.Fatalf("steps %v, want %v", events, want)
	}
}

// TestLiveSessionMembersSkipsZombies checks that a zombie does not count as a live member of its
// session, so a session holding only a zombie ends at once without a wait or a SIGKILL, while a
// running process still counts.
func TestLiveSessionMembersSkipsZombies(t *testing.T) {
	br, r, w := finishPipe(t)
	parent := startHelper(t, "finish-zombie-parent", startHelperOptions{NewSession: true, Stdout: w})
	var zombie int
	if _, err := fmt.Sscanf(finishReadLine(t, br, r), "pid %d", &zombie); err != nil || zombie <= 0 {
		t.Fatalf("helper did not report the child: %v", err)
	}
	if got := finishReadLine(t, br, r); got != "ready" {
		t.Fatalf("helper said %q", got)
	}

	all, err := wire.SessionMembers(zombie, "")
	if err != nil || !slices.Contains(all, zombie) {
		t.Fatalf("fixture: session %d members %v (err %v) lack the zombie", zombie, all, err)
	}
	live, err := finishLiveMembers(zombie)
	if err != nil || len(live) != 0 {
		t.Fatalf("live members of the zombie's session = %v (err %v), want none", live, err)
	}

	// The same scan still counts a process that is running.
	live, err = finishLiveMembers(parent.Pid)
	if err != nil || !slices.Equal(live, []int{parent.Pid}) {
		t.Fatalf("live members of session %d = %v (err %v), want [%d]", parent.Pid, live, err, parent.Pid)
	}

	// A session holding only a zombie counts as empty at once: no wait for the grace
	// and no SIGKILL.
	var killed []int
	f := newFinisher(finishConfig{
		Session: zombie, Grace: coretest.Scale(time.Hour), PollInterval: time.Millisecond,
		StatusPath: filepath.Join(t.TempDir(), wire.StatusFile), MemoryEvents: filepath.Join(t.TempDir(), "absent"),
		Signal: func(pid int, _ syscall.Signal) error { killed = append(killed, pid); return nil },
	})
	t.Cleanup(f.Stop)
	f.Finish(finishLeader{At: time.Now()}, finishNoHooks())
	if len(killed) != 0 {
		t.Fatalf("signalled %v although the session held only a zombie", killed)
	}
}
