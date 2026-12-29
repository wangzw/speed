//go:build linux

package main

import (
	"context"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/sandbox/internal/wire"
)

var resizeTestSize = wire.TTYSize{Rows: 30, Cols: 100}

// TestResizeRelaysCodes checks that a resize call passes the new terminal size to the ctl socket
// and relays the code of its reply.
func TestResizeRelaysCodes(t *testing.T) {
	for _, code := range []wire.Code{wire.CodeOK, wire.CodeNoTTY, wire.CodeInvalid, wire.CodeFinished} {
		t.Run(string(code), func(t *testing.T) {
			r := queryNewRecord(t, "c1")
			r.Claim()
			// The handler answers before it hands the request over, so the call can return first.
			reqs := make(chan wire.CtlRequest, 1)
			queryListenCtl(t, r.Dir(), func(conn net.Conn) {
				req := queryReplyHeader(t, conn, code)
				select {
				case reqs <- req:
				default:
					t.Errorf("fake ctl: another request %+v", req)
				}
			})
			c := inputStart(t, inputTestResize, r)
			c.sendHeader(wire.ResizeRequest{TTY: resizeTestSize})
			c.send(wire.KindEnd, nil)
			resp, exit := c.finishSimple()
			if exit != 0 || resp.Code != code {
				t.Fatalf("answer = %+v, exit %d, want %q", resp, exit, code)
			}
			select {
			case got := <-reqs:
				if got.Op != wire.CtlResize || got.TTY != resizeTestSize {
					t.Fatalf("ctl request = %+v", got)
				}
			case <-time.After(coretest.Scale(10 * time.Second)):
				t.Fatal("the fake ctl never handed over its request")
			}
		})
	}
}

// TestResizeCtlDropsFinished checks that a resize whose ctl connection drops once the command has a
// status answers finished, and that without a status it fails after its time budget.
func TestResizeCtlDropsFinished(t *testing.T) {
	t.Run("status exists", func(t *testing.T) {
		r := queryNewRecord(t, "c1")
		r.Claim()
		queryListenCtl(t, r.Dir(), func(conn net.Conn) {
			q := queryFrames{conn}
			inputCtlRequest(t, q)
			q.read(t)
			r.Status(wire.Status{Reason: "exited", FinishedAt: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)})
		})
		c := inputStart(t, inputTestResize, r)
		c.sendHeader(wire.ResizeRequest{TTY: resizeTestSize})
		c.send(wire.KindEnd, nil)
		resp, exit := c.finishSimple()
		if exit != 0 || resp.Code != wire.CodeFinished {
			t.Fatalf("answer = %+v, exit %d", resp, exit)
		}
	})

	t.Run("no status fails the call after the budget", func(t *testing.T) {
		r := queryNewRecord(t, "c1")
		r.Claim()
		srv := resizeTestDropper(t, r, 0, nil)
		short := lostTiming{Total: coretest.Scale(150 * time.Millisecond), Interval: coretest.Scale(5 * time.Millisecond)}
		c := inputStart(t, func(ctx context.Context, inv invocation) int { return resizeRun(ctx, inv, short) }, r)
		c.sendHeader(wire.ResizeRequest{TTY: resizeTestSize})
		c.send(wire.KindEnd, nil)
		c.failed()
		if n := srv.Accepted(); n < 2 {
			t.Errorf("connections = %d, want the call to judge again until its budget ran out", n)
		}
	})
}

// resizeTestDropper listens on r's ctl, reads each resize request and drops the connection. The
// status is written when the n-th connection has been read. A caller that gave up before sending is
// not a failure of the test, so a failed read is ignored.
func resizeTestDropper(t *testing.T, r *queryRecord, n int, status *wire.Status) *queryCtl {
	t.Helper()
	var mu sync.Mutex
	seen := 0
	return queryListenCtl(t, r.Dir(), func(conn net.Conn) {
		if f, err := wire.ReadFrame(conn, wire.MaxHeaderPayload); err == nil {
			var req wire.CtlRequest
			if f.Kind != wire.KindHeader {
				t.Errorf("fake ctl: first frame is %q", byte(f.Kind))
			}
			if err := wire.DecodeHeader(f.Payload, &req); err != nil {
				t.Errorf("fake ctl: %v", err)
			}
		}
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

// TestResizeCtlDropsStatusLater checks that a resize whose ctl connection keeps being dropped
// judges the command again after each drop and answers finished once the status appears.
func TestResizeCtlDropsStatusLater(t *testing.T) {
	r := queryNewRecord(t, "c1")
	r.Claim()
	srv := resizeTestDropper(t, r, 3, &wire.Status{Reason: "exited", FinishedAt: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)})
	c := inputStart(t, inputTestResize, r)
	c.sendHeader(wire.ResizeRequest{TTY: resizeTestSize})
	c.send(wire.KindEnd, nil)

	resp, exit := c.finishSimple()

	if exit != 0 || resp.Code != wire.CodeFinished {
		t.Fatalf("answer = %+v, exit %d, want finished", resp, exit)
	}
	if n := srv.Accepted(); n != 3 {
		t.Errorf("connections = %d, want 3: the call judged the command again after each drop", n)
	}
}

// TestResizeStopsOnStdinDisconnect checks that a resize call waiting for the ctl reply closes the
// connection and fails when its caller disconnects.
func TestResizeStopsOnStdinDisconnect(t *testing.T) {
	r := queryNewRecord(t, "c1")
	r.Claim()
	got := make(chan struct{})
	res := make(chan error, 1)
	queryListenCtl(t, r.Dir(), func(conn net.Conn) {
		q := queryFrames{conn}
		inputCtlRequest(t, q)
		q.read(t)
		close(got)
		inputExpectEOF(conn, res)
	})
	c := inputStart(t, inputTestResize, r)
	c.sendHeader(wire.ResizeRequest{TTY: resizeTestSize})
	c.send(wire.KindEnd, nil)
	inputWaitClosed(t, got)
	_ = c.stdin.Close()
	c.failed()
	inputWantEOF(t, res)
}

// TestResizeDialStopsOnStdinDisconnect checks that a resize call still waiting to reach the ctl
// socket stops and fails when its caller disconnects.
func TestResizeDialStopsOnStdinDisconnect(t *testing.T) {
	r := inputUnsettledRecord(t)
	c := inputStart(t, inputTestResize, r)
	c.sendHeader(wire.ResizeRequest{TTY: resizeTestSize})
	c.send(wire.KindEnd, nil)
	_ = c.stdin.Close()
	c.failed()
}

// TestResizeWithoutCtl checks that when the ctl socket cannot be reached a resize call answers from
// the record: finished for a command with a status or a vanished supervisor, which it also settles
// as lost, and no-TTY for one that was never claimed or never existed.
func TestResizeWithoutCtl(t *testing.T) {
	exited := wire.Status{Reason: "exited", FinishedAt: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)}
	for name, tc := range map[string]struct {
		setup func(*queryRecord)
		want  wire.Code
		lost  bool
	}{
		"status exists":   {func(r *queryRecord) { r.Claim(); r.Status(exited) }, wire.CodeFinished, false},
		"supervisor gone": {func(r *queryRecord) { r.Claim(); r.Proc(lostGoneProc) }, wire.CodeFinished, true},
		"never claimed":   {func(*queryRecord) {}, wire.CodeNoTTY, false},
		"no directory":    {nil, wire.CodeNoTTY, false},
	} {
		t.Run(name, func(t *testing.T) {
			r := queryNewRecord(t, "c1")
			if tc.setup == nil {
				r = &queryRecord{t: t, Root: t.TempDir(), ID: "c1"}
			} else {
				tc.setup(r)
			}
			c := inputStart(t, inputTestResize, r)
			c.sendHeader(wire.ResizeRequest{TTY: resizeTestSize})
			c.send(wire.KindEnd, nil)
			resp, exit := c.finishSimple()
			if exit != 0 || resp.Code != tc.want {
				t.Fatalf("answer = %+v, exit %d, want %q", resp, exit, tc.want)
			}
			if tc.lost {
				if _, ok, err := lostReadStatus(r.Dir()); err != nil || !ok {
					t.Fatalf("the lost status was not written: %v", err)
				}
			}
		})
	}
}

// TestResizeUnsettledFailsWithinInjectedBudget checks that a resize call for a command whose state
// never settles fails once the injected time budget is used up, not after the default one.
func TestResizeUnsettledFailsWithinInjectedBudget(t *testing.T) {
	r := inputUnsettledRecord(t)
	timing := lostTiming{Total: coretest.Scale(50 * time.Millisecond), Interval: coretest.Scale(5 * time.Millisecond)}
	started := time.Now()
	c := inputStart(t, func(ctx context.Context, inv invocation) int { return resizeRun(ctx, inv, timing) }, r)
	c.sendHeader(wire.ResizeRequest{TTY: resizeTestSize})
	c.send(wire.KindEnd, nil)
	c.failed()
	if took, limit := time.Since(started), coretest.DeclaredAgainst(t, 0, 2*time.Second, lostDefaultTiming.Total); took > limit {
		t.Errorf("the call took %v, want it to end with the injected budget within %v", took, limit)
	}
}

// TestResizeRejectsBadRequest checks that a resize call whose request is followed by a frame other
// than the end frame fails.
func TestResizeRejectsBadRequest(t *testing.T) {
	r := queryNewRecord(t, "c1")
	c := inputStart(t, inputTestResize, r)
	c.sendHeader(wire.ResizeRequest{TTY: resizeTestSize})
	c.send(wire.KindData, nil)
	c.failed()
}
