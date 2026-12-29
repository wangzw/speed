//go:build linux

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"math"
	"net"
	"os"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/sandbox/internal/wire"
)

// statusStdin serves a request and then blocks until closed, like a pipe the caller keeps open.
type statusStdin struct {
	r    *bytes.Reader
	done chan struct{}
	once sync.Once
}

func (s *statusStdin) Read(p []byte) (int, error) {
	if n, err := s.r.Read(p); n > 0 || err == nil {
		return n, nil
	}
	<-s.done
	return 0, io.EOF
}

func (s *statusStdin) Close() { s.once.Do(func() { close(s.done) }) }

func statusExited(exit int, stdout int64) wire.Status {
	return wire.Status{Reason: "exited", ExitCode: exit, FinishedAt: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC), StdoutLength: stdout}
}

func statusFastEnv() statusEnv {
	env := statusDefaultEnv
	env.timing = lostTiming{Total: coretest.Scale(30 * time.Second), Interval: coretest.Scale(5 * time.Millisecond)}
	return env
}

func statusFrames(t *testing.T, header []byte) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := wire.WriteFrame(&b, wire.Frame{Kind: wire.KindHeader, Payload: header}); err != nil {
		t.Fatal(err)
	}
	if err := wire.WriteFrame(&b, wire.Frame{Kind: wire.KindEnd}); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// statusCall runs one status call against root and returns the exit code and the answer.
func statusCall(t *testing.T, env statusEnv, root string, queries ...wire.StatusQuery) (int, wire.StatusResponse) {
	t.Helper()
	header, err := wire.EncodeMessage(wire.StatusRequest{Commands: queries})
	if err != nil {
		t.Fatal(err)
	}
	return statusCallRaw(t, env, root, statusFrames(t, header))
}

func statusCallRaw(t *testing.T, env statusEnv, root string, in []byte) (int, wire.StatusResponse) {
	t.Helper()
	stdin := &statusStdin{r: bytes.NewReader(in), done: make(chan struct{})}
	defer stdin.Close()
	var stdout, stderr bytes.Buffer
	code := statusRun(context.Background(), invocation{Root: root, Stdin: stdin, Stdout: &stdout, Stderr: &stderr}, env)
	var resp wire.StatusResponse
	if code != 0 {
		if stdout.Len() != 0 {
			t.Fatalf("a failed call wrote %d bytes to standard output", stdout.Len())
		}
		return code, resp
	}
	head, err := wire.ReadFrame(&stdout, wire.MaxHeaderPayload)
	if err != nil || head.Kind != wire.KindHeader {
		t.Fatalf("response header = %v, %v", head.Kind, err)
	}
	if err = wire.DecodeMessage(head.Payload, &resp); err != nil {
		t.Fatal(err)
	}
	if end, err := wire.ReadFrame(&stdout, 0); err != nil || end.Kind != wire.KindEnd {
		t.Fatalf("end frame = %v, %v", end.Kind, err)
	}
	if stdout.Len() != 0 || stderr.Len() != 0 {
		t.Fatalf("leftover output %d bytes, standard error %q", stdout.Len(), stderr.String())
	}
	return code, resp
}

func statusOne(t *testing.T, env statusEnv, root string, q wire.StatusQuery) wire.CommandStatus {
	t.Helper()
	code, resp := statusCall(t, env, root, q)
	if code != 0 || len(resp.Commands) != 1 || resp.Commands[0].ID != q.ID {
		t.Fatalf("code %d, response %+v", code, resp)
	}
	return resp.Commands[0]
}

func statusAssertNoCommandDir(t *testing.T, root, id string) {
	t.Helper()
	if _, err := os.Lstat(wire.CommandDir(root, id)); !os.IsNotExist(err) {
		t.Fatalf("command directory: %v", err)
	}
}

// TestStatusFinishedFromFile checks that a command with a status file is reported as finished with
// exactly that status and no lost cause.
func TestStatusFinishedFromFile(t *testing.T) {
	r := queryNewRecord(t, "c1")
	want := wire.Status{Reason: "exited", ExitCode: 3, FinishedAt: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC), StdoutLength: 7, StderrLength: 2}
	r.Claim()
	r.Status(want)
	got := statusOne(t, statusFastEnv(), r.Root, wire.StatusQuery{ID: "c1"})
	if got.Running || got.Status == nil || *got.Status != want || got.LostCause != "" {
		t.Fatalf("got %+v", got)
	}
}

// TestStatusSingleCommandErrorsStayRunning checks that a command whose record cannot be judged,
// because its status is a link or its process record does not decode, is reported as running
// without failing the call or the other commands in it.
func TestStatusSingleCommandErrorsStayRunning(t *testing.T) {
	bad := queryNewRecord(t, "bad")
	bad.Claim()
	if err := os.Symlink("/etc/hostname", bad.Path(wire.StatusFile)); err != nil {
		t.Fatal(err)
	}
	badProc := queryNewRecordAt(t, bad.Root, "badproc")
	badProc.Claim()
	badProc.write(wire.ProcFile, []byte("session=0\n"))
	queryRefusedSocket(t, badProc.Dir())
	done := queryNewRecordAt(t, bad.Root, "done")
	done.Status(statusExited(0, 0))

	code, resp := statusCall(t, statusFastEnv(), bad.Root,
		wire.StatusQuery{ID: "bad"}, wire.StatusQuery{ID: "badproc"}, wire.StatusQuery{ID: "done"})
	if code != 0 || len(resp.Commands) != 3 {
		t.Fatalf("code %d, response %+v", code, resp)
	}
	for _, c := range resp.Commands[:2] {
		if !c.Running || c.Status != nil || c.LostCause != "" {
			t.Fatalf("%s = %+v, want running", c.ID, c)
		}
	}
	if resp.Commands[2].Running || resp.Commands[2].Status == nil {
		t.Fatalf("done = %+v", resp.Commands[2])
	}
	if _, err := os.Lstat(badProc.Path(wire.StatusFile)); !os.IsNotExist(err) {
		t.Fatalf("status written with a proc file that does not decode: %v", err)
	}
}

// TestStatusRetryBudgetSharedPerCall checks that all commands of one status call share a single
// retry budget, so once the first command has used it up the next is reported running and left
// unwritten.
func TestStatusRetryBudgetSharedPerCall(t *testing.T) {
	root := t.TempDir()
	for _, id := range []string{"c1", "c2"} {
		r := queryNewRecordAt(t, root, id)
		r.Claim()
		r.Proc(lostGoneProc)
		queryRefusedSocket(t, r.Dir())
	}
	env := statusFastEnv()
	env.timing = lostTiming{Total: coretest.Scale(1500 * time.Millisecond), Interval: coretest.Scale(1000 * time.Millisecond)}
	code, resp := statusCall(t, env, root, wire.StatusQuery{ID: "c1"}, wire.StatusQuery{ID: "c2"})
	if code != 0 || len(resp.Commands) != 2 {
		t.Fatalf("code %d, response %+v", code, resp)
	}
	if first := resp.Commands[0]; first.Running || first.LostCause != wire.LostCauseSupervisorGone {
		t.Fatalf("first = %+v, want lost", first)
	}
	if second := resp.Commands[1]; !second.Running {
		t.Fatalf("second = %+v, want running once the shared budget is used up", second)
	}
	if _, err := os.Lstat(wire.CommandDir(root, "c2") + "/" + wire.StatusFile); !os.IsNotExist(err) {
		t.Fatalf("status of the second command: %v", err)
	}
}

// TestStatusRunningWhenCtlAccepts checks that a command whose ctl socket accepts connections is
// reported as running even past the grace period, and that no status is written for it.
func TestStatusRunningWhenCtlAccepts(t *testing.T) {
	r := queryNewRecord(t, "c1")
	r.Claim()
	ctl := queryListenCtl(t, r.Dir(), func(net.Conn) {})
	got := statusOne(t, statusFastEnv(), r.Root, wire.StatusQuery{ID: "c1", PastGrace: true})
	if !got.Running || got.Status != nil || got.LostCause != "" {
		t.Fatalf("got %+v", got)
	}
	deadline := time.Now().Add(coretest.Scale(10 * time.Second))
	for ctl.Accepted() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the ctl socket was not probed")
		}
		time.Sleep(time.Millisecond)
	}
	if _, err := os.Lstat(r.Path(wire.StatusFile)); !os.IsNotExist(err) {
		t.Fatalf("status written: %v", err)
	}
}

// TestStatusRereadsAfterCtlRefused checks that when the ctl socket refuses, the status file is read
// once more, so a status written in the meantime is reported as it is and not as lost.
func TestStatusRereadsAfterCtlRefused(t *testing.T) {
	r := queryNewRecord(t, "c1")
	r.Claim()
	want := statusExited(0, 4)
	env := statusFastEnv()
	env.probe = func(context.Context, *os.File) (bool, error) {
		r.Status(want)
		return false, nil
	}
	got := statusOne(t, env, r.Root, wire.StatusQuery{ID: "c1", PastGrace: true})
	if got.Running || got.Status == nil || *got.Status != want || got.LostCause != "" {
		t.Fatalf("got %+v", got)
	}
}

// TestStatusPastGraceClaimsLost checks that a command that never started and is past its grace
// period is claimed and settled as lost with the not-started cause, and that a second call returns
// the stored status without a cause.
func TestStatusPastGraceClaimsLost(t *testing.T) {
	root := t.TempDir()
	got := statusOne(t, statusFastEnv(), root, wire.StatusQuery{ID: "c1", PastGrace: true})
	if got.Running || got.Status == nil || got.Status.Reason != "lost" || got.LostCause != wire.LostCauseNotStarted {
		t.Fatalf("got %+v", got)
	}
	if st := got.Status; st.StdoutLength != 0 || st.StderrLength != 0 || st.ExitCode != 0 || st.OOMKilled || st.FinishedAt.IsZero() {
		t.Fatalf("status = %+v", st)
	}
	dir := wire.CommandDir(root, "c1")
	for _, name := range []string{wire.ClaimFile, wire.StatusFile} {
		if _, err := os.Lstat(dir + "/" + name); err != nil {
			t.Fatal(err)
		}
	}
	p, err := os.ReadFile(dir + "/" + wire.StatusFile)
	if err != nil {
		t.Fatal(err)
	}
	if st, err := wire.DecodeStatus(p); err != nil || st != *got.Status {
		t.Fatalf("status file = %+v, %v", st, err)
	}
	again := statusOne(t, statusFastEnv(), root, wire.StatusQuery{ID: "c1", PastGrace: true})
	if again.Status == nil || again.LostCause != "" {
		t.Fatalf("second call = %+v, want the stored lost status without a cause", again)
	}
}

// TestStatusWithinGraceLeavesNoTrace checks that a command that has not started, still within its
// grace period, is reported as running and leaves no command directory or claim behind.
func TestStatusWithinGraceLeavesNoTrace(t *testing.T) {
	root := t.TempDir()
	got := statusOne(t, statusFastEnv(), root, wire.StatusQuery{ID: "c1"})
	if !got.Running || got.Status != nil || got.LostCause != "" {
		t.Fatalf("got %+v", got)
	}
	statusAssertNoCommandDir(t, root, "c1")

	r := queryNewRecordAt(t, root, "c2")
	got = statusOne(t, statusFastEnv(), root, wire.StatusQuery{ID: "c2"})
	if !got.Running {
		t.Fatalf("a directory without a claim, got %+v", got)
	}
	if _, err := os.Lstat(r.Path(wire.ClaimFile)); !os.IsNotExist(err) {
		t.Fatalf("claim created: %v", err)
	}
}

// TestStatusLosesClaimRaceToStart checks that when a start claims the command while status is
// trying to, the command is reported as running and status writes nothing.
func TestStatusLosesClaimRaceToStart(t *testing.T) {
	r := queryNewRecord(t, "c1")
	var attempts int
	env := statusFastEnv()
	env.claim = func(root, id string) (*os.File, bool, error) {
		attempts++
		r.Claim()
		queryListenCtl(t, r.Dir(), func(net.Conn) {})
		return lostClaim(root, id)
	}
	got := statusOne(t, env, r.Root, wire.StatusQuery{ID: "c1", PastGrace: true})
	if !got.Running || got.Status != nil || got.LostCause != "" {
		t.Fatalf("got %+v, want running after the start won the claim", got)
	}
	if attempts != 1 {
		t.Fatalf("claim attempts = %d, want 1", attempts)
	}
	if _, err := os.Lstat(r.Path(wire.StatusFile)); !os.IsNotExist(err) {
		t.Fatalf("status written: %v", err)
	}
}

// TestStatusMonitorGone checks that a claimed command whose supervisor has vanished is reported as
// lost with the supervisor-gone cause and the stream lengths recorded so far.
func TestStatusMonitorGone(t *testing.T) {
	r := queryNewRecord(t, "c1")
	r.Claim()
	r.Proc(lostGoneProc)
	r.Segment(wire.StdoutDir, 0, []byte("hello"))
	r.Segment(wire.StderrDir, 0, []byte("ab"))
	queryRefusedSocket(t, r.Dir())
	got := statusOne(t, statusFastEnv(), r.Root, wire.StatusQuery{ID: "c1"})
	if got.Running || got.Status == nil || got.Status.Reason != "lost" || got.LostCause != wire.LostCauseSupervisorGone {
		t.Fatalf("got %+v", got)
	}
	if got.Status.StdoutLength != 5 || got.Status.StderrLength != 2 {
		t.Fatalf("lengths = %d, %d", got.Status.StdoutLength, got.Status.StderrLength)
	}
}

// TestStatusMonitorGoneWithoutProc checks that a claimed command with no process record is reported
// as lost with the supervisor-gone cause and that the same status is stored.
func TestStatusMonitorGoneWithoutProc(t *testing.T) {
	r := queryNewRecord(t, "c1")
	r.Claim()
	got := statusOne(t, statusFastEnv(), r.Root, wire.StatusQuery{ID: "c1"})
	if got.Running || got.Status == nil || got.Status.Reason != "lost" || got.LostCause != wire.LostCauseSupervisorGone {
		t.Fatalf("got %+v, want lost with cause %q", got, wire.LostCauseSupervisorGone)
	}
	p, err := os.ReadFile(r.Path(wire.StatusFile))
	if err != nil {
		t.Fatal(err)
	}
	if st, err := wire.DecodeStatus(p); err != nil || st != *got.Status {
		t.Fatalf("status file = %s: %+v, %v", p, st, err)
	}
}

// TestStatusSegmentEndOverflowCapped checks that a segment whose end would overflow 64 bits gives a
// lost status with the output length capped at the largest value.
func TestStatusSegmentEndOverflowCapped(t *testing.T) {
	r := queryNewRecord(t, "c1")
	r.Claim()
	r.Proc(lostGoneProc)
	r.Segment(wire.StdoutDir, math.MaxInt64, []byte("x"))
	got := statusOne(t, statusFastEnv(), r.Root, wire.StatusQuery{ID: "c1"})
	if got.Status == nil || got.Status.Reason != "lost" || got.Status.StdoutLength != math.MaxInt64 {
		t.Fatalf("got %+v, want lost with the stdout length capped", got)
	}
	p, err := os.ReadFile(r.Path(wire.StatusFile))
	if err != nil {
		t.Fatal(err)
	}
	if st, err := wire.DecodeStatus(p); err != nil || st != *got.Status {
		t.Fatalf("status file = %s: %+v, %v", p, st, err)
	}
}

// TestStatusClaimKeepsConcurrentStatus checks that a status another caller writes between the claim
// and the lost status is kept and reported, with no lost cause.
func TestStatusClaimKeepsConcurrentStatus(t *testing.T) {
	root := t.TempDir()
	cancelled := wire.Status{Reason: "cancelled", FinishedAt: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)}
	env := statusFastEnv()
	env.claim = func(root, id string) (*os.File, bool, error) {
		dir, created, err := lostClaim(root, id)
		if err == nil {
			// Someone else writes the status between the claim and the lost status.
			(&queryRecord{t: t, Root: root, ID: id}).Status(cancelled)
		}
		return dir, created, err
	}
	got := statusOne(t, env, root, wire.StatusQuery{ID: "c1", PastGrace: true})
	if got.Running || got.Status == nil || *got.Status != cancelled || got.LostCause != "" {
		t.Fatalf("got %+v, want the cancelled status without a cause", got)
	}
	p, err := os.ReadFile(wire.CommandDir(root, "c1") + "/" + wire.StatusFile)
	if err != nil {
		t.Fatal(err)
	}
	if st, err := wire.DecodeStatus(p); err != nil || st != cancelled {
		t.Fatalf("status file = %s: %+v, %v", p, st, err)
	}
}

// TestStatusStopsAfterHangup checks that a status call whose caller hangs up while a command is
// being judged fails without writing a response and does not examine the remaining commands.
func TestStatusStopsAfterHangup(t *testing.T) {
	root := t.TempDir()
	queryNewRecordAt(t, root, "first").Claim()
	header, err := wire.EncodeMessage(wire.StatusRequest{Commands: []wire.StatusQuery{{ID: "first"}, {ID: "never", PastGrace: true}}})
	if err != nil {
		t.Fatal(err)
	}
	stdin := &statusStdin{r: bytes.NewReader(statusFrames(t, header)), done: make(chan struct{})}
	defer stdin.Close()
	env := statusFastEnv()
	// The caller hangs up while the first command is judged.
	env.probe = func(ctx context.Context, _ *os.File) (bool, error) {
		stdin.Close()
		select {
		case <-ctx.Done():
		case <-time.After(coretest.Scale(10 * time.Second)):
			t.Error("the hangup did not end the call's context")
		}
		return false, nil
	}
	var stdout, stderr bytes.Buffer
	code := statusRun(context.Background(), invocation{Root: root, Stdin: stdin, Stdout: &stdout, Stderr: &stderr}, env)
	if code != statusFailed || stdout.Len() != 0 || stderr.Len() == 0 {
		t.Fatalf("code %d, stdout %d bytes, stderr %q, want a failed call", code, stdout.Len(), stderr.String())
	}
	statusAssertNoCommandDir(t, root, "never")
}

// TestStatusManyCommands checks that a status call answers several commands in the order asked,
// each with the running state and lost cause that fits its record, and leaves no directory for an
// unknown command.
func TestStatusManyCommands(t *testing.T) {
	root := t.TempDir()
	ended := queryNewRecordAt(t, root, "ended")
	ended.Status(statusExited(1, 0))
	running := queryNewRecordAt(t, root, "running")
	running.Claim()
	queryListenCtl(t, running.Dir(), func(net.Conn) {})
	gone := queryNewRecordAt(t, root, "gone")
	gone.Claim()
	gone.Proc(lostGoneProc)
	queryRefusedSocket(t, gone.Dir())

	code, resp := statusCall(t, statusFastEnv(), root,
		wire.StatusQuery{ID: "gone"}, wire.StatusQuery{ID: "never", PastGrace: true},
		wire.StatusQuery{ID: "running"}, wire.StatusQuery{ID: "ended"}, wire.StatusQuery{ID: "unknown"})
	if code != 0 || len(resp.Commands) != 5 {
		t.Fatalf("code %d, response %+v", code, resp)
	}
	wantCause := []string{wire.LostCauseSupervisorGone, wire.LostCauseNotStarted, "", "", ""}
	wantRunning := []bool{false, false, true, false, true}
	for i, id := range []string{"gone", "never", "running", "ended", "unknown"} {
		c := resp.Commands[i]
		if c.ID != id || c.Running != wantRunning[i] || c.LostCause != wantCause[i] {
			t.Fatalf("command %d = %+v, want %s running=%v cause=%q", i, c, id, wantRunning[i], wantCause[i])
		}
	}
	if resp.Commands[3].Status.ExitCode != 1 {
		t.Fatalf("ended = %+v", resp.Commands[3].Status)
	}
	statusAssertNoCommandDir(t, root, "unknown")
}

// TestStatusRejectsTooManyQueries checks that a status call is refused with a failure and no
// response when it asks about too many commands or none, sends a malformed header or lacks the end
// frame.
func TestStatusRejectsTooManyQueries(t *testing.T) {
	root := t.TempDir()
	var req wire.StatusRequest
	for i := range wire.MaxStatusCommands + 1 {
		req.Commands = append(req.Commands, wire.StatusQuery{ID: "c" + strconv.Itoa(i)})
	}
	header, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	for name, in := range map[string][]byte{
		"over the command limit": statusFrames(t, header),
		"no commands":            statusFrames(t, []byte(`{"commands":[]}`)),
		"not a header":           statusFrames(t, []byte(`nonsense`)),
		"no end frame":           nil,
	} {
		if name == "no end frame" {
			var b bytes.Buffer
			good, _ := wire.EncodeMessage(wire.StatusRequest{Commands: []wire.StatusQuery{{ID: "c1"}}})
			_ = wire.WriteFrame(&b, wire.Frame{Kind: wire.KindHeader, Payload: good})
			in = b.Bytes()
		}
		stdin := &statusStdin{r: bytes.NewReader(in), done: make(chan struct{})}
		stdin.Close()
		var stdout, stderr bytes.Buffer
		code := statusRun(context.Background(), invocation{Root: root, Stdin: stdin, Stdout: &stdout, Stderr: &stderr}, statusFastEnv())
		if code != statusFailed || stdout.Len() != 0 || stderr.Len() == 0 {
			t.Fatalf("%s: code %d, stdout %d bytes, stderr %q", name, code, stdout.Len(), stderr.String())
		}
	}
	statusAssertNoCommandDir(t, root, "c1")
}

// TestStatusReportsLostCause checks that the lost cause is set only for commands this call itself
// settled as lost, and not for running commands or for statuses that were already there or written
// in the meantime.
func TestStatusReportsLostCause(t *testing.T) {
	root := t.TempDir()
	rereads := queryNewRecordAt(t, root, "reread")
	rereads.Claim()
	env := statusFastEnv()
	// The command "reread" gets its status written by the supervisor between the probe and the reread.
	env.probe = func(ctx context.Context, dir *os.File) (bool, error) {
		if dir.Name() == wire.CommandDir(root, "reread") {
			rereads.Status(wire.Status{Reason: "lost", FinishedAt: time.Now().UTC()})
			return false, nil
		}
		return ctlCallProbe(ctx, dir)
	}
	existing := queryNewRecordAt(t, root, "existing")
	existing.Status(wire.Status{Reason: "lost", FinishedAt: time.Now().UTC()})
	running := queryNewRecordAt(t, root, "running")
	running.Claim()
	queryListenCtl(t, running.Dir(), func(net.Conn) {})
	gone := queryNewRecordAt(t, root, "gone")
	gone.Claim()
	gone.Proc(lostGoneProc)
	queryRefusedSocket(t, gone.Dir())

	code, resp := statusCall(t, env, root,
		wire.StatusQuery{ID: "never", PastGrace: true}, wire.StatusQuery{ID: "gone"},
		wire.StatusQuery{ID: "existing"}, wire.StatusQuery{ID: "running"}, wire.StatusQuery{ID: "reread"})
	if code != 0 || len(resp.Commands) != 5 {
		t.Fatalf("code %d, response %+v", code, resp)
	}
	want := []string{wire.LostCauseNotStarted, wire.LostCauseSupervisorGone, "", "", ""}
	for i, c := range resp.Commands {
		if c.LostCause != want[i] {
			t.Fatalf("%s: cause %q, want %q", c.ID, c.LostCause, want[i])
		}
	}
	if resp.Commands[3].Status != nil || !resp.Commands[3].Running {
		t.Fatalf("running = %+v", resp.Commands[3])
	}
	if resp.Commands[4].Status == nil || resp.Commands[4].Status.Reason != "lost" {
		t.Fatalf("reread = %+v", resp.Commands[4])
	}
}
