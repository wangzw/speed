//go:build linux

package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/sandbox/internal/wire"
)

// cancelTestTiming is the retry budget of the calls under test, scaled for a loaded host.
func cancelTestTiming() lostTiming {
	return lostTiming{Total: coretest.Scale(30 * time.Second), Interval: coretest.Scale(5 * time.Millisecond)}
}

// cancelTestShortTiming is a budget that a call whose state never settles uses up quickly.
func cancelTestShortTiming() lostTiming {
	return lostTiming{Total: coretest.Scale(150 * time.Millisecond), Interval: coretest.Scale(5 * time.Millisecond)}
}

func cancelTestHandler(timing lostTiming) handler {
	return func(ctx context.Context, inv invocation) int { return cancelRun(ctx, inv, timing) }
}

// cancelTestAnswer is what a cancel or discard call wrote.
type cancelTestAnswer struct {
	Exit   int
	Code   wire.Code
	Header bool
	End    bool
	Stderr string
}

// cancelTestCall runs handler h with an empty request header and an end frame on a standard input
// that stays open until the test ends, and parses its answer.
func cancelTestCall(t *testing.T, h handler, req wire.Message, root, id string) cancelTestAnswer {
	t.Helper()
	payload, err := wire.EncodeMessage(req)
	if err != nil {
		t.Fatal(err)
	}
	pr, pw := io.Pipe()
	t.Cleanup(func() { _ = pw.Close() })
	go func() {
		if wire.WriteFrame(pw, wire.Frame{Kind: wire.KindHeader, Payload: payload}) == nil {
			_ = wire.WriteFrame(pw, wire.Frame{Kind: wire.KindEnd})
		}
	}()
	var stdout, stderr bytes.Buffer
	exit := h(context.Background(), invocation{Root: root, CommandID: id, Stdin: pr, Stdout: &stdout, Stderr: &stderr})
	ans := cancelTestAnswer{Exit: exit, Stderr: stderr.String()}
	if f, err := wire.ReadFrame(&stdout, wire.MaxHeaderPayload); err == nil && f.Kind == wire.KindHeader {
		var resp wire.SimpleResponse
		if wire.DecodeMessage(f.Payload, &resp) == nil {
			ans.Header, ans.Code = true, resp.Code
		}
	}
	if f, err := wire.ReadFrame(&stdout, wire.MaxHeaderPayload); err == nil && f.Kind == wire.KindEnd {
		ans.End = true
	}
	return ans
}

func cancelTestWantOK(t *testing.T, ans cancelTestAnswer) {
	t.Helper()
	if ans.Exit != 0 || !ans.Header || ans.Code != wire.CodeOK || !ans.End {
		t.Fatalf("answer = %+v, want ok with an end frame", ans)
	}
}

func cancelTestStatus(t *testing.T, r *queryRecord) (wire.Status, bool) {
	t.Helper()
	p, err := os.ReadFile(r.Path(wire.StatusFile))
	if errors.Is(err, os.ErrNotExist) {
		return wire.Status{}, false
	}
	if err != nil {
		t.Fatal(err)
	}
	st, err := wire.DecodeStatus(p)
	if err != nil {
		t.Fatal(err)
	}
	return st, true
}

// cancelTestOps records the ops a fake ctl was asked for.
type cancelTestOps struct {
	mu  sync.Mutex
	ops []wire.CtlOp
}

func (o *cancelTestOps) add(op wire.CtlOp) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.ops = append(o.ops, op)
}

func (o *cancelTestOps) get() []wire.CtlOp {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]wire.CtlOp(nil), o.ops...)
}

// cancelTestListen starts a fake ctl that answers ok to every request and records its op before
// it answers.
func cancelTestListen(t *testing.T, r *queryRecord) *cancelTestOps {
	t.Helper()
	ops := &cancelTestOps{}
	queryListenCtl(t, r.Dir(), func(conn net.Conn) {
		ops.add(queryReadRequest(t, conn).Op)
		queryAnswer(t, conn, wire.CodeOK)
	})
	return ops
}

// TestCancelThroughCtl checks that a cancel call reaches a running command through its ctl socket,
// once per call and repeatably, and leaves the status file to the supervisor that owns the command.
func TestCancelThroughCtl(t *testing.T) {
	r := queryNewRecord(t, "c1")
	r.Claim()
	ops := cancelTestListen(t, r)

	for range 2 {
		cancelTestWantOK(t, cancelTestCall(t, cancelTestHandler(cancelTestTiming()), wire.CancelRequest{}, r.Root, r.ID))
	}
	if got := ops.get(); len(got) != 2 || got[0] != wire.CtlCancel || got[1] != wire.CtlCancel {
		t.Fatalf("ctl ops = %v, want two cancels", got)
	}
	if _, ok := cancelTestStatus(t, r); ok {
		t.Error("the supervisor program wrote a status for a command it reached through ctl")
	}
}

// TestCancelCtlDropsStatusPresent checks that a cancel call succeeds when the ctl connection is
// dropped after the command has already written its status.
func TestCancelCtlDropsStatusPresent(t *testing.T) {
	r := queryNewRecord(t, "c1")
	r.Claim()
	want := wire.Status{Reason: "exited", FinishedAt: time.Unix(1700000000, 0).UTC()}
	queryListenCtl(t, r.Dir(), func(conn net.Conn) {
		_ = queryFrames{conn}.read(t)
		r.Status(want)
	})

	cancelTestWantOK(t, cancelTestCall(t, cancelTestHandler(cancelTestTiming()), wire.CancelRequest{}, r.Root, r.ID))
}

// cancelTestDropper listens on r's ctl, reads each request and drops the connection. The status is
// written when the n-th connection has been read. A caller that gave up before sending is not a
// failure of the test, so a failed read is ignored.
func cancelTestDropper(t *testing.T, r *queryRecord, n int, status *wire.Status) *queryCtl {
	t.Helper()
	var mu sync.Mutex
	seen := 0
	return queryListenCtl(t, r.Dir(), func(conn net.Conn) {
		_, _ = wire.ReadFrame(conn, wire.MaxHeaderPayload)
		mu.Lock()
		seen++
		write := status != nil && seen == n
		mu.Unlock()
		if write {
			r.Status(*status)
		}
	})
}

// TestCancelCtlDropsStatusLater checks that a cancel call whose ctl connection keeps being dropped
// judges the command again after each drop and succeeds once the status appears.
func TestCancelCtlDropsStatusLater(t *testing.T) {
	r := queryNewRecord(t, "c1")
	r.Claim()
	want := wire.Status{Reason: "exited", FinishedAt: time.Unix(1700000000, 0).UTC()}
	srv := cancelTestDropper(t, r, 3, &want)

	cancelTestWantOK(t, cancelTestCall(t, cancelTestHandler(cancelTestTiming()), wire.CancelRequest{}, r.Root, r.ID))

	if n := srv.Accepted(); n != 3 {
		t.Errorf("connections = %d, want 3: the call judged the command again after each drop", n)
	}
}

// TestCancelCtlDropsWithoutStatusFailsAfterBudget checks that a cancel call whose ctl connection is
// dropped and never produces a status retries until its time budget is used up and then fails
// without writing any frame.
func TestCancelCtlDropsWithoutStatusFailsAfterBudget(t *testing.T) {
	r := queryNewRecord(t, "c1")
	r.Claim()
	srv := cancelTestDropper(t, r, 0, nil)

	ans := cancelTestCall(t, cancelTestHandler(cancelTestShortTiming()), wire.CancelRequest{}, r.Root, r.ID)

	if ans.Exit != cancelFailed || ans.Header || ans.End {
		t.Fatalf("answer = %+v, want a failed call with no frames", ans)
	}
	if n := srv.Accepted(); n < 2 {
		t.Errorf("connections = %d, want the call to judge again until its budget ran out", n)
	}
}

// TestCancelFinishedIsOK checks that cancelling a command that has already finished succeeds and
// leaves its recorded status unchanged.
func TestCancelFinishedIsOK(t *testing.T) {
	r := queryNewRecord(t, "c1")
	r.Claim()
	want := wire.Status{Reason: "exited", ExitCode: 3, FinishedAt: time.Unix(1700000000, 0).UTC(), StdoutLength: 5}
	r.Status(want)

	cancelTestWantOK(t, cancelTestCall(t, cancelTestHandler(cancelTestTiming()), wire.CancelRequest{}, r.Root, r.ID))

	got, ok := cancelTestStatus(t, r)
	if !ok || got != want {
		t.Fatalf("status = %+v (present %v), want it unchanged %+v", got, ok, want)
	}
}

// TestCancelBeforeStartWritesCancelled checks that cancelling a command that never started claims
// it and records a cancelled status, so a later start cannot run it, and that repeating the cancel
// is still successful.
func TestCancelBeforeStartWritesCancelled(t *testing.T) {
	for name, withDir := range map[string]bool{"no command directory": false, "directory without claim": true} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			r := &queryRecord{t: t, Root: root, ID: "c1"}
			if withDir {
				r = queryNewRecordAt(t, root, "c1")
			}
			before := time.Now().UTC().Add(-time.Second)

			cancelTestWantOK(t, cancelTestCall(t, cancelTestHandler(cancelTestTiming()), wire.CancelRequest{}, r.Root, r.ID))

			st, ok := cancelTestStatus(t, r)
			if !ok {
				t.Fatal("no status written")
			}
			if st.Reason != "cancelled" || st.ExitCode != 0 || st.StdoutLength != 0 || st.StderrLength != 0 || st.OOMKilled ||
				st.FinishedAt.Before(before) || st.FinishedAt.Location() != time.UTC {
				t.Fatalf("status = %+v", st)
			}
			if _, err := os.Lstat(r.Path(wire.ClaimFile)); err != nil {
				t.Fatalf("claim: %v", err)
			}
			lostNoTempFiles(t, r)

			dir, created, err := lostClaim(r.Root, r.ID)
			if err != nil {
				t.Fatal(err)
			}
			_ = dir.Close()
			if created {
				t.Error("a later start could still claim the command")
			}
			cancelTestWantOK(t, cancelTestCall(t, cancelTestHandler(cancelTestTiming()), wire.CancelRequest{}, r.Root, r.ID))
		})
	}
}

// TestCancelLosesClaimRace checks that a cancel which loses the claim to a starting run delivers
// the cancel through that run's ctl socket and writes no status itself.
func TestCancelLosesClaimRace(t *testing.T) {
	root := t.TempDir()
	r := &queryRecord{t: t, Root: root, ID: "c1"}
	var ops *cancelTestOps
	claims := 0
	job := cancelJob{Root: root, ID: "c1", Claim: func(root, id string) (*os.File, bool, error) {
		claims++
		// A run starts first: it makes the directory and the claim, and its ctl comes up.
		rr := queryNewRecordAt(t, root, id)
		rr.Claim()
		ops = cancelTestListen(t, rr)
		return lostClaim(root, id)
	}}
	b := cancelTestBudget(t)

	if err := job.run(context.Background(), b); err != nil {
		t.Fatalf("run: %v", err)
	}
	if claims != 1 {
		t.Errorf("claim attempts = %d, want 1", claims)
	}
	if got := ops.get(); len(got) != 1 || got[0] != wire.CtlCancel {
		t.Errorf("ctl ops = %v, want one cancel", got)
	}
	if _, ok := cancelTestStatus(t, r); ok {
		t.Error("a status was written although the start won the claim")
	}
}

// TestCancelMonitorGoneWritesLost checks that cancelling a command whose supervisor process has
// vanished settles it as lost with the output length recorded so far.
func TestCancelMonitorGoneWritesLost(t *testing.T) {
	r := queryNewRecord(t, "c1")
	r.Claim()
	r.Proc(lostGoneProc)
	r.Segment(wire.StdoutDir, 0, []byte("hello"))

	cancelTestWantOK(t, cancelTestCall(t, cancelTestHandler(cancelTestTiming()), wire.CancelRequest{}, r.Root, r.ID))

	st, ok := cancelTestStatus(t, r)
	if !ok || st.Reason != "lost" || st.StdoutLength != 5 {
		t.Fatalf("status = %+v (present %v), want lost with stdout length 5", st, ok)
	}
}

func cancelTestBudget(t *testing.T) *lostBudget {
	t.Helper()
	b := lostNewBudget(context.Background(), cancelTestTiming())
	t.Cleanup(b.Close)
	return b
}

// TestCancelClaimWithoutStatusLaterLost checks that a command which was claimed but whose cancelled
// status could not be written is later reported as lost because its supervisor is gone.
func TestCancelClaimWithoutStatusLaterLost(t *testing.T) {
	root := t.TempDir()
	r := &queryRecord{t: t, Root: root, ID: "c1"}
	job := cancelJob{Root: root, ID: "c1", Claim: func(root, id string) (*os.File, bool, error) {
		dir, created, err := lostClaim(root, id)
		if err != nil {
			return nil, false, err
		}
		_ = dir.Close()
		// The claim file is no directory, so nothing can be created under it and the status
		// cannot be written.
		f, err := os.Open(r.Path(wire.ClaimFile))
		return f, created, err
	}}
	if err := job.run(context.Background(), cancelTestBudget(t)); err == nil {
		t.Fatal("run succeeded although the cancelled status could not be written")
	}
	if _, ok := cancelTestStatus(t, r); ok {
		t.Fatal("a status was written")
	}

	got := statusOne(t, statusFastEnv(), root, wire.StatusQuery{ID: "c1"})
	if got.Running || got.Status == nil || got.Status.Reason != "lost" || got.LostCause != wire.LostCauseSupervisorGone {
		t.Fatalf("status = %+v, want lost with cause %q", got, wire.LostCauseSupervisorGone)
	}
	if st, ok := cancelTestStatus(t, r); !ok || st != *got.Status {
		t.Fatalf("status file = %+v (present %v), want %+v", st, ok, *got.Status)
	}
}

// TestCancelBeforeStartKeepsExistingStatus checks that a cancel never overwrites a status that
// another caller settled between the claim and the cancelled status.
func TestCancelBeforeStartKeepsExistingStatus(t *testing.T) {
	root := t.TempDir()
	r := &queryRecord{t: t, Root: root, ID: "c1"}
	lost := wire.Status{Reason: "lost", FinishedAt: time.Unix(1700000000, 0).UTC(), StdoutLength: 3}
	job := cancelJob{Root: root, ID: "c1", Claim: func(root, id string) (*os.File, bool, error) {
		dir, created, err := lostClaim(root, id)
		if err == nil {
			// A status call settles the command between the claim and the cancelled status.
			r.Status(lost)
		}
		return dir, created, err
	}}
	if err := job.run(context.Background(), cancelTestBudget(t)); err != nil {
		t.Fatalf("run: %v", err)
	}
	if got, ok := cancelTestStatus(t, r); !ok || got != lost {
		t.Fatalf("status = %+v (present %v), want it unchanged %+v", got, ok, lost)
	}
	lostNoTempFiles(t, r)
}

// TestCancelUnconfirmedFailsCall checks that a cancel call that cannot confirm the command's state
// fails with a one-line error that does not name the record, and writes no status.
func TestCancelUnconfirmedFailsCall(t *testing.T) {
	r := queryNewRecord(t, "c1")
	r.Claim()
	r.write(wire.ProcFile, []byte("session=0\n"))

	ans := cancelTestCall(t, cancelTestHandler(cancelTestTiming()), wire.CancelRequest{}, r.Root, r.ID)

	if ans.Exit != cancelFailed || ans.Header || ans.End {
		t.Fatalf("answer = %+v, want a failed call with no frames", ans)
	}
	if ans.Stderr == "" || bytes.Contains([]byte(ans.Stderr), []byte(filepath.Base(r.Root))) {
		t.Errorf("stderr = %q, want one line that does not name the record", ans.Stderr)
	}
	if _, ok := cancelTestStatus(t, r); ok {
		t.Error("a status was written for a state that could not be confirmed")
	}
}

// TestCancelRejectsBadRequest checks that a cancel call whose request header cannot be decoded
// fails without writing any output.
func TestCancelRejectsBadRequest(t *testing.T) {
	var stdout, stderr bytes.Buffer
	exit := cancelHandler(context.Background(), invocation{
		Root: t.TempDir(), CommandID: "c1", Stdin: bytes.NewReader([]byte("x")), Stdout: &stdout, Stderr: &stderr,
	})
	if exit != cancelFailed || stdout.Len() != 0 {
		t.Fatalf("exit = %d, stdout = %q", exit, stdout.Bytes())
	}
}
