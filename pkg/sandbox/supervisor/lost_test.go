//go:build linux

package main

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/sandbox/internal/wire"
)

const (
	queryHelperRole   = "SPEED_QUERY_HELPER"
	queryHelperMarker = "SPEED_QUERY_MARKER"
	// queryHelperMemberEnv carries the marker entry a leader gives to its member, not to itself.
	queryHelperMemberEnv = "SPEED_QUERY_MEMBER_ENV"
)

// TestQueryHelperProcess is not a test. The test binary runs it again as a helper process: as
// "leader" it starts a "member" whose environment holds the entry in queryHelperMemberEnv and
// prints the member's pid; both wait until their standard input closes.
func TestQueryHelperProcess(t *testing.T) {
	switch os.Getenv(queryHelperRole) {
	case "leader":
		env := slices.DeleteFunc(os.Environ(), func(e string) bool {
			return strings.HasPrefix(e, queryHelperMarker+"=") || strings.HasPrefix(e, queryHelperRole+"=") ||
				strings.HasPrefix(e, queryHelperMemberEnv+"=")
		})
		member := exec.Command(os.Args[0], "-test.run=^TestQueryHelperProcess$")
		member.Env = append(env, queryHelperRole+"=idle", os.Getenv(queryHelperMemberEnv))
		member.Stdin = os.Stdin
		if err := member.Start(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		go func() { _ = member.Wait() }()
		fmt.Println(member.Process.Pid)
		_, _ = io.Copy(io.Discard, os.Stdin)
		os.Exit(0)
	case "idle":
		_, _ = io.Copy(io.Discard, os.Stdin)
		os.Exit(0)
	}
}

// lostHelper is a helper process in a session of its own.
type lostHelper struct {
	pid, member int
	done        chan struct{}
}

// lostStartHelper starts a helper in a new session. The marker, the entry NAME=value that
// wire.Proc.Marker carries, goes into the environment of the "idle" helper itself and of the
// "leader"'s member, never of the leader.
func lostStartHelper(t *testing.T, role, marker string) *lostHelper {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestQueryHelperProcess$")
	cmd.Env = append(os.Environ(), queryHelperRole+"="+role)
	if role == "leader" {
		cmd.Env = append(cmd.Env, queryHelperMemberEnv+"="+marker)
	} else {
		cmd.Env = append(cmd.Env, marker)
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = cmd.Start(); err != nil {
		t.Fatalf("starting a helper in a new session: %v", err)
	}
	h := &lostHelper{pid: cmd.Process.Pid, done: make(chan struct{})}
	go func() {
		_ = cmd.Wait()
		close(h.done)
	}()
	t.Cleanup(func() {
		_ = stdin.Close()
		_ = cmd.Process.Kill()
		<-h.done
		if h.member != 0 {
			_ = syscall.Kill(h.member, syscall.SIGKILL)
		}
	})
	if role == "leader" {
		line := make(chan string, 1)
		go func() {
			s, _ := bufio.NewReader(stdout).ReadString('\n')
			line <- s
		}()
		select {
		case s := <-line:
			if h.member, err = strconv.Atoi(strings.TrimSpace(s)); err != nil {
				t.Fatalf("member pid %q: %v", s, err)
			}
		case <-time.After(coretest.Scale(20 * time.Second)):
			t.Fatal("the helper did not report its member's pid")
		}
	}
	return h
}

// lostAlive reports whether pid is a process that has not exited; a zombie is not.
func lostAlive(pid int) bool {
	stat, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return false
	}
	_, rest, _ := bytes.Cut(stat, []byte(") "))
	return len(rest) > 0 && rest[0] != 'Z'
}

func lostTestJudge(total time.Duration, probe func(context.Context, *os.File) (bool, error)) (lostJudge, func()) {
	b := lostNewBudget(context.Background(), lostTiming{Total: total, Interval: coretest.Scale(5 * time.Millisecond)})
	return lostJudge{Budget: b, Probe: probe}, b.Close
}

// lostDecideRecord judges r with the production probe and a generous budget.
func lostDecideRecord(t *testing.T, r *queryRecord) lostVerdict {
	t.Helper()
	j, closeBudget := lostTestJudge(coretest.Scale(30*time.Second), ctlCallProbe)
	defer closeBudget()
	return j.decide(context.Background(), r.Root, r.ID)
}

func lostStatusFileExists(r *queryRecord) bool {
	_, err := os.Lstat(r.Path(wire.StatusFile))
	return err == nil
}

// lostNoTempFiles fails when a temporary status file is left in the command directory.
func lostNoTempFiles(t *testing.T, r *queryRecord) {
	t.Helper()
	entries, err := os.ReadDir(r.Path())
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), wire.StatusFile+".") {
			t.Errorf("temporary file %q left behind", e.Name())
		}
	}
}

var lostGoneProc = wire.Proc{SessionID: 4194000, Marker: queryHelperMarker + "=nobody"}

// TestLostDecisionTable checks the verdict on a command from its record: its status when there is
// one, running while its ctl socket accepts, not started without a claim, and lost with the stream
// lengths once its supervisor is gone, replacing a status that does not decode.
func TestLostDecisionTable(t *testing.T) {
	exited := wire.Status{Reason: "exited", ExitCode: 3, FinishedAt: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC), StdoutLength: 9}

	t.Run("status file is returned", func(t *testing.T) {
		r := queryNewRecord(t, "c1")
		r.Claim()
		r.Status(exited)
		v := lostDecideRecord(t, r)
		if v.Outcome != lostEnded || v.Status != exited || v.Cause != "" {
			t.Fatalf("verdict = %+v", v)
		}
	})

	t.Run("an accepting ctl means running", func(t *testing.T) {
		r := queryNewRecord(t, "c1")
		r.Claim()
		queryListenCtl(t, r.Dir(), func(net.Conn) {})
		v := lostDecideRecord(t, r)
		if v.Outcome != lostRunning || lostStatusFileExists(r) {
			t.Fatalf("verdict = %+v, status written %v", v, lostStatusFileExists(r))
		}
	})

	t.Run("status written while ctl closes is read again", func(t *testing.T) {
		r := queryNewRecord(t, "c1")
		r.Claim()
		j, closeBudget := lostTestJudge(coretest.Scale(30*time.Second), func(context.Context, *os.File) (bool, error) {
			r.Status(exited)
			return false, nil
		})
		defer closeBudget()
		v := j.decide(context.Background(), r.Root, r.ID)
		if v.Outcome != lostEnded || v.Status != exited || v.Cause != "" {
			t.Fatalf("verdict = %+v", v)
		}
	})

	t.Run("no claim means not started and leaves nothing", func(t *testing.T) {
		r := queryNewRecord(t, "c1")
		queryRefusedSocket(t, r.Dir())
		if v := lostDecideRecord(t, r); v.Outcome != lostNotStarted {
			t.Fatalf("verdict = %+v", v)
		}
		if lostStatusFileExists(r) {
			t.Fatal("a status was written")
		}
	})

	t.Run("no command directory means not started and none is made", func(t *testing.T) {
		r := &queryRecord{t: t, Root: t.TempDir(), ID: "c1"}
		if v := lostDecideRecord(t, r); v.Outcome != lostNotStarted {
			t.Fatalf("verdict = %+v", v)
		}
		if _, err := os.Lstat(r.Path()); !os.IsNotExist(err) {
			t.Fatalf("command directory: %v", err)
		}
	})

	t.Run("supervisor gone writes lost with the stream lengths", func(t *testing.T) {
		r := queryNewRecord(t, "c1")
		r.Claim()
		r.Proc(lostGoneProc)
		r.Segment(wire.StdoutDir, 0, []byte("12345"))
		r.Segment(wire.StdoutDir, 10, []byte("abc"))
		queryRefusedSocket(t, r.Dir())
		v := lostDecideRecord(t, r)
		if v.Outcome != lostEnded || v.Cause != wire.LostCauseSupervisorGone {
			t.Fatalf("verdict = %+v", v)
		}
		if v.Status.Reason != "lost" || v.Status.StdoutLength != 13 || v.Status.StderrLength != 0 {
			t.Fatalf("status = %+v", v.Status)
		}
		p, err := os.ReadFile(r.Path(wire.StatusFile))
		if err != nil {
			t.Fatal(err)
		}
		if st, err := wire.DecodeStatus(p); err != nil || st.Reason != "lost" || st.StdoutLength != 13 {
			t.Fatalf("status file = %s: %+v, %v", p, st, err)
		}
		lostNoTempFiles(t, r)
	})

	t.Run("a status that does not decode is replaced", func(t *testing.T) {
		r := queryNewRecord(t, "c1")
		r.Claim()
		r.Proc(lostGoneProc)
		if err := os.WriteFile(r.Path(wire.StatusFile), []byte("garbage"), 0o644); err != nil {
			t.Fatal(err)
		}
		v := lostDecideRecord(t, r)
		if v.Outcome != lostEnded || v.Status.Reason != "lost" || v.Cause != wire.LostCauseSupervisorGone {
			t.Fatalf("verdict = %+v", v)
		}
	})
}

// TestLostSettlesWithoutProc checks that a claimed command with no process record is settled as
// lost with the supervisor-gone cause and its output length.
func TestLostSettlesWithoutProc(t *testing.T) {
	r := queryNewRecord(t, "c1")
	r.Claim()
	r.Segment(wire.StdoutDir, 0, []byte("abc"))
	v := lostDecideRecord(t, r)
	if v.Outcome != lostEnded || v.Status.Reason != "lost" || v.Cause != wire.LostCauseSupervisorGone {
		t.Fatalf("verdict = %+v, want lost with cause %q", v, wire.LostCauseSupervisorGone)
	}
	p, err := os.ReadFile(r.Path(wire.StatusFile))
	if err != nil {
		t.Fatal(err)
	}
	if st, err := wire.DecodeStatus(p); err != nil || st != v.Status || st.StdoutLength != 3 {
		t.Fatalf("status file = %s: %+v, %v", p, st, err)
	}
	lostNoTempFiles(t, r)
}

// TestLostWriteKeepsExistingStatus checks that writing the lost status keeps a status that decodes,
// replaces one that does not, and fails without touching a status that is a symbolic link.
func TestLostWriteKeepsExistingStatus(t *testing.T) {
	cancelled := wire.Status{Reason: "cancelled", FinishedAt: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)}

	t.Run("a status that decodes stays", func(t *testing.T) {
		r := queryNewRecord(t, "c1")
		r.Status(cancelled)
		st, wrote, err := lostWriteLost(r.Dir())
		if err != nil || wrote || st != cancelled {
			t.Fatalf("write = %+v, %v, %v, want the cancelled status kept", st, wrote, err)
		}
		if p, err := os.ReadFile(r.Path(wire.StatusFile)); err != nil || !bytes.Equal(p, wire.EncodeStatus(cancelled)) {
			t.Fatalf("status file = %s, %v", p, err)
		}
		lostNoTempFiles(t, r)
	})

	t.Run("a status that does not decode is replaced", func(t *testing.T) {
		r := queryNewRecord(t, "c1")
		r.write(wire.StatusFile, []byte("garbage"))
		st, wrote, err := lostWriteLost(r.Dir())
		if err != nil || !wrote || st.Reason != "lost" {
			t.Fatalf("write = %+v, %v, %v, want a lost status written", st, wrote, err)
		}
		p, err := os.ReadFile(r.Path(wire.StatusFile))
		if err != nil {
			t.Fatal(err)
		}
		if got, err := wire.DecodeStatus(p); err != nil || got != st {
			t.Fatalf("status file = %s: %+v, %v", p, got, err)
		}
		lostNoTempFiles(t, r)
	})

	t.Run("a status that is a link fails the write", func(t *testing.T) {
		r := queryNewRecord(t, "c1")
		if err := os.Symlink(r.Path("elsewhere"), r.Path(wire.StatusFile)); err != nil {
			t.Fatal(err)
		}
		if _, wrote, err := lostWriteLost(r.Dir()); err == nil || wrote {
			t.Fatalf("write = %v, %v, want an error", wrote, err)
		}
		if target, err := os.Readlink(r.Path(wire.StatusFile)); err != nil || target != r.Path("elsewhere") {
			t.Fatalf("status link = %q, %v", target, err)
		}
		lostNoTempFiles(t, r)
	})
}

// TestLostClaimDirMode checks that the commands directory and the command directory claiming
// creates grant no permission beyond 0750.
func TestLostClaimDirMode(t *testing.T) {
	root := t.TempDir()
	dir, created, err := lostClaim(root, "c1")
	if err != nil || !created {
		t.Fatalf("claim = %v, %v", created, err)
	}
	_ = dir.Close()
	for _, p := range []string{filepath.Join(root, wire.CommandsDir), wire.CommandDir(root, "c1")} {
		info, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if perm := info.Mode().Perm(); perm&^0o750 != 0 {
			t.Errorf("%s has mode %v, want no permission beyond 0750", p, perm)
		}
	}
}

// TestLostKillsTaggedSession checks that settling a command as lost kills the processes of its
// recorded session that carry its marker, and spares unmarked processes of that session and marked
// processes of other sessions.
func TestLostKillsTaggedSession(t *testing.T) {
	marker := queryHelperMarker + "=tagged"
	leader := lostStartHelper(t, "leader", marker)
	other := lostStartHelper(t, "idle", marker)

	r := queryNewRecord(t, "c1")
	r.Claim()
	r.Proc(wire.Proc{SessionID: leader.pid, Marker: marker})
	if !lostAlive(leader.pid) || !lostAlive(leader.member) || !lostAlive(other.pid) {
		t.Fatal("a helper is not running")
	}

	v := lostDecideRecord(t, r)
	if v.Outcome != lostEnded || v.Status.Reason != "lost" || v.Cause != wire.LostCauseSupervisorGone {
		t.Fatalf("verdict = %+v", v)
	}
	deadline := time.Now().Add(coretest.Scale(10 * time.Second))
	for lostAlive(leader.member) && time.Now().Before(deadline) {
		time.Sleep(coretest.Scale(5 * time.Millisecond))
	}
	if lostAlive(leader.member) {
		t.Fatal("the marked process of the session survived")
	}
	if !lostAlive(leader.pid) {
		t.Error("a process of the session without the marker was killed")
	}
	if !lostAlive(other.pid) {
		t.Error("a marked process of another session was killed")
	}
	if !lostStatusFileExists(r) {
		t.Error("no status written")
	}
}

// TestLostUnconfirmedWritesNothing checks that a command whose supervisor cannot be confirmed gone,
// because of an exhausted budget, an unreadable or linked process record, or a claim or status that
// cannot be opened, is judged running and gets no status.
func TestLostUnconfirmedWritesNothing(t *testing.T) {
	cases := map[string]func(t *testing.T, r *queryRecord) time.Duration{
		"budget used up without a proc": func(*testing.T, *queryRecord) time.Duration { return 0 },
		"proc garbage": func(t *testing.T, r *queryRecord) time.Duration {
			if err := os.WriteFile(r.Path(wire.ProcFile), []byte("session=0\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			return coretest.Scale(30 * time.Second)
		},
		"budget used up": func(t *testing.T, r *queryRecord) time.Duration {
			r.Proc(lostGoneProc)
			return 0
		},
		"proc is a link": func(t *testing.T, r *queryRecord) time.Duration {
			r.Proc(lostGoneProc)
			if err := os.Rename(r.Path(wire.ProcFile), r.Path("real-proc")); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(r.Path("real-proc"), r.Path(wire.ProcFile)); err != nil {
				t.Fatal(err)
			}
			return coretest.Scale(30 * time.Second)
		},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			r := queryNewRecord(t, "c1")
			r.Claim()
			total := setup(t, r)
			j, closeBudget := lostTestJudge(total, ctlCallProbe)
			defer closeBudget()
			if v := j.decide(context.Background(), r.Root, r.ID); v.Outcome != lostRunning || v.Cause != "" {
				t.Fatalf("verdict = %+v, want running", v)
			}
			if lostStatusFileExists(r) {
				t.Error("a status was written")
			}
			lostNoTempFiles(t, r)
		})
	}

	t.Run("status and claim that cannot be opened", func(t *testing.T) {
		r := queryNewRecord(t, "c1")
		r.Claim()
		if err := os.Mkdir(r.Path(wire.StatusFile), 0o755); err != nil {
			t.Fatal(err)
		}
		if v := lostDecideRecord(t, r); v.Outcome != lostRunning {
			t.Fatalf("status is a directory: verdict = %+v", v)
		}

		r2 := queryNewRecord(t, "c2")
		if err := os.Symlink(r2.Path("elsewhere"), r2.Path(wire.ClaimFile)); err != nil {
			t.Fatal(err)
		}
		if v := lostDecideRecord(t, r2); v.Outcome != lostRunning {
			t.Fatalf("claim is a link: verdict = %+v", v)
		}
		if lostStatusFileExists(r2) {
			t.Error("a status was written")
		}
	})
}

// TestLostStatusMatchesWireFormat checks that the lost status file has the exact wire encoding with
// an exit code of zero, the recorded stream lengths, a UTC finish time of now and mode 0644
// whatever the umask.
func TestLostStatusMatchesWireFormat(t *testing.T) {
	writeFileTestUmask(t, 0o022)
	r := queryNewRecord(t, "c1")
	r.Claim()
	r.Proc(lostGoneProc)
	r.Segment(wire.StdoutDir, 0, []byte("12345"))
	r.Segment(wire.StderrDir, 0, []byte("xy"))
	before := time.Now().UTC().Add(-time.Second)
	v := lostDecideRecord(t, r)
	if v.Outcome != lostEnded {
		t.Fatalf("verdict = %+v", v)
	}
	p, err := os.ReadFile(r.Path(wire.StatusFile))
	if err != nil {
		t.Fatal(err)
	}
	st, err := wire.DecodeStatus(p)
	if err != nil {
		t.Fatal(err)
	}
	if st.ExitCode != 0 || st.OOMKilled || st.StdoutLength != 5 || st.StderrLength != 2 || st.Reason != "lost" {
		t.Fatalf("status = %+v", st)
	}
	if st.FinishedAt.Before(before) || st.FinishedAt.After(time.Now().Add(time.Second)) || st.FinishedAt.Location() != time.UTC {
		t.Fatalf("finished at %v, want about now in UTC", st.FinishedAt)
	}
	if !bytes.Equal(p, wire.EncodeStatus(st)) {
		t.Fatalf("file %s is not the wire encoding of its own content", p)
	}
	prefix := `{"reason":"lost","exit_code":0,"finished_at":"`
	suffix := `","stdout_length":5,"stderr_length":2,"oom_killed":false}`
	if s := string(p); !strings.HasPrefix(s, prefix) || !strings.HasSuffix(s, suffix) || !strings.HasSuffix(strings.TrimSuffix(s, suffix), "Z") {
		t.Fatalf("file = %s", p)
	}
	if v.Status != st {
		t.Fatalf("returned status %+v differs from the file's %+v", v.Status, st)
	}
	info, err := os.Stat(r.Path(wire.StatusFile))
	if err != nil || info.Mode().Perm() != 0o644 {
		t.Fatalf("mode = %v, %v", info, err)
	}
	lostNoTempFiles(t, r)
}

// TestLostClaimIsExclusive checks that only the first claim of a command creates it and a later
// claim is told it already exists.
func TestLostClaimIsExclusive(t *testing.T) {
	root := t.TempDir()
	dir, created, err := lostClaim(root, "c1")
	if err != nil || !created {
		t.Fatalf("first claim = %v, %v", created, err)
	}
	_ = dir.Close()
	if _, err = os.Lstat(wire.CommandDir(root, "c1") + "/" + wire.ClaimFile); err != nil {
		t.Fatal(err)
	}
	dir, created, err = lostClaim(root, "c1")
	if err != nil || created {
		t.Fatalf("second claim = %v, %v, want false, nil", created, err)
	}
	_ = dir.Close()
}

// TestLostDefaultTimingFitsExecTimeout checks that the default time budget for judging a command
// ends before the 30-second exec timeout of the call that carries it.
func TestLostDefaultTimingFitsExecTimeout(t *testing.T) {
	const execTimeout = 30 * time.Second
	if lostDefaultTiming.Total <= 0 || lostDefaultTiming.Total >= execTimeout || lostDefaultTiming.Interval <= 0 ||
		lostDefaultTiming.Interval >= lostDefaultTiming.Total {
		t.Fatalf("timing = %+v, want a total under %v and an interval under the total", lostDefaultTiming, execTimeout)
	}
}

// TestLostDecideUsesCtlProbe checks that with the default timing a command whose ctl socket accepts
// connections is judged running.
func TestLostDecideUsesCtlProbe(t *testing.T) {
	r := queryNewRecord(t, "c1")
	r.Claim()
	queryListenCtl(t, r.Dir(), func(net.Conn) {})
	b := lostNewBudget(context.Background(), lostDefaultTiming)
	defer b.Close()
	if v := lostDecide(context.Background(), b, r.Root, r.ID); v.Outcome != lostRunning {
		t.Fatalf("verdict = %+v", v)
	}
}
