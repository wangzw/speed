package manager

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/sandbox"
	"github.com/vislake/speed/pkg/sandbox/internal/wire"
)

// blockingHandler answers "<service>:<request>" once release is closed and
// gives up when its context ends.
func blockingHandler(service string, release <-chan struct{}) *stubCallHandler {
	return &stubCallHandler{service: service, fn: func(ctx context.Context, _ string, req []byte) ([]byte, error) {
		select {
		case <-release:
			return append([]byte(service+":"), req...), nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}}
}

func waitHandled(t *testing.T, h *stubCallHandler, n int) {
	t.Helper()
	leaseEventually(t, "the handler to be called", func() bool { return len(h.calls()) >= n })
}

func waitDone(t *testing.T, ctx context.Context, what string) {
	t.Helper()
	select {
	case <-ctx.Done():
	case <-time.After(callsWait()):
		t.Fatalf("timed out waiting for %s", what)
	}
}

// stopWithin calls stopAll with a context that ends after callsWait and fails
// the test when stopAll was still waiting then.
func stopWithin(t *testing.T, s callsServer) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), callsWait())
	defer cancel()
	s.stopAll(ctx)
	if ctx.Err() != nil {
		t.Fatal("timed out waiting for stopAll")
	}
}

// stopInCleanup is stopWithin for a cleanup function: it fails the test with
// t.Error instead of stopping it.
func stopInCleanup(t *testing.T, s callsServer) {
	t.Helper()
	// t.Context has ended by the time a cleanup runs.
	ctx, cancel := context.WithTimeout(context.Background(), callsWait())
	defer cancel()
	s.stopAll(ctx)
	if ctx.Err() != nil {
		t.Error("timed out waiting for stopAll in cleanup")
	}
}

// callsLogLines returns the lines of the log at the given level.
func callsLogLines(logs *lockedBuffer, level string) []string {
	var lines []string
	for line := range strings.SplitSeq(logs.String(), "\n") {
		if strings.Contains(line, "level="+level+" ") {
			lines = append(lines, line)
		}
	}
	return lines
}

// TestServeCallsStartsAfterEnsure checks that start takes the mark and makes
// one serve-calls call whose header carries the call limit, capped at what the
// header holds, and whose frame limit follows it.
func TestServeCallsStartsAfterEnsure(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		for _, tc := range []struct {
			name           string
			configured, in int64
		}{
			{"the configured limit", 1 << 16, 1 << 16},
			{"a limit past what the header holds", 1 << 40, math.MaxUint32},
		} {
			t.Run(tc.name, func(t *testing.T) {
				rig := newCallsRig(t, e)
				rig.tm.tunables.CallLimit = tc.configured
				rig.server.start(callsTenant, "sbx-1")

				conn := rig.serve.next()
				if got := conn.waitHeader(); got.CallLimit != tc.in {
					t.Errorf("header call limit = %d, want %d", got.CallLimit, tc.in)
				}
				c := conn.call
				if c.Sub != string(wire.SubServeCalls) || !c.Streaming || !c.Serve {
					t.Errorf("call = %+v, want a streaming serve call of %q", c, wire.SubServeCalls)
				}
				if want := wire.CallFrameLimit(tc.in); c.FrameLimit != want {
					t.Errorf("frame limit = %d, want %d", c.FrameLimit, want)
				}
				if conn.sandbox.ID != "sbx-1" || string(conn.sandbox.TenantID) != callsTenant {
					t.Errorf("call was made for %s/%s", conn.sandbox.TenantID, conn.sandbox.ID)
				}
				row := rig.stored(t, "sbx-1")
				if row.CallsHolder == "" || row.CallsLeaseUntil == 0 {
					t.Errorf("calls mark = %q until %d, want it taken", row.CallsHolder, row.CallsLeaseUntil)
				}
				if n := rig.callsMade(); n != 1 {
					t.Errorf("%d calls made, want 1", n)
				}
			})
		}
	})
}

// TestServeCallsSkipsWhenNotEligible checks that start makes no call for a
// sandbox without Calls, for one whose mark another replica holds, for one that
// is not running, for one this replica already serves, and after stopAll.
func TestServeCallsSkipsWhenNotEligible(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		heldUntil := time.Now().Add(time.Hour).UnixMilli()
		for _, tc := range []struct {
			name   string
			update map[string]any
		}{
			{"no Calls declared", map[string]any{"calls": false}},
			{"the mark is held by another replica", map[string]any{"calls_holder": "other", "calls_lease_until": heldUntil}},
			{"the sandbox is suspended", map[string]any{"state": rowStateSuspended}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				rig := newCallsRig(t, e)
				leaseUpdate(t, rig.tm, "sbx-1", tc.update)
				rig.server.start(callsTenant, "sbx-1")
				rig.waitIdle(t)
				if n := rig.callsMade(); n != 0 {
					t.Errorf("%d calls made, want none", n)
				}
			})
		}
		t.Run("a task already serves the sandbox", func(t *testing.T) {
			rig := newCallsRig(t, e)
			rig.server.start(callsTenant, "sbx-1")
			conn := rig.serve.next()
			ref := sandboxRef{TenantID: callsTenant, ID: "sbx-1"}
			holder := rig.stored(t, "sbx-1").CallsHolder
			task := rig.task(ref)
			rig.server.start(callsTenant, "sbx-1")
			if n := rig.callsMade(); n != 1 {
				t.Errorf("%d calls made after a second start, want 1", n)
			}
			if got := rig.task(ref); got != task || rig.tasksLeft() != 1 {
				t.Errorf("task table holds %p of %d tasks after a second start, want the first task %p alone",
					got, rig.tasksLeft(), task)
			}
			if got := rig.stored(t, "sbx-1").CallsHolder; got != holder {
				t.Errorf("calls holder changed from %q to %q", holder, got)
			}
			conn.hangUp()
			rig.waitIdle(t)
		})
		t.Run("after stopAll", func(t *testing.T) {
			rig := newCallsRig(t, e)
			stopWithin(t, rig.server)
			rig.server.start(callsTenant, "sbx-1")
			if n := rig.callsMade(); n != 0 || rig.tasksLeft() != 0 {
				t.Errorf("%d calls made and %d tasks held after stopAll, want none", n, rig.tasksLeft())
			}
			if holder := rig.stored(t, "sbx-1").CallsHolder; holder != "" {
				t.Errorf("calls holder = %q, want none", holder)
			}
		})
	})
}

// TestServeCallsRoundTripsParallelRequests checks that two requests in
// progress together are answered under their own identifiers, in the order the
// handlers finish, and that the handler gets the sandbox and the request body.
func TestServeCallsRoundTripsParallelRequests(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		release := make(chan struct{})
		slow := blockingHandler("slow", release)
		fast := &stubCallHandler{service: "fast", fn: func(_ context.Context, _ string, req []byte) ([]byte, error) {
			return append([]byte("fast:"), req...), nil
		}}
		rig := newCallsRig(t, e, slow, fast)
		rig.server.start(callsTenant, "sbx-1")
		conn := rig.serve.next()
		conn.waitHeader()

		conn.request(7, "slow", "a")
		waitHandled(t, slow, 1)
		conn.request(9, "fast", "b")

		first := conn.nextReply()
		if first.ID != 9 || first.Code != wire.CallCodeOK || string(first.Body) != "fast:b" {
			t.Errorf("first reply = %+v, want the fast answer of request 9", first)
		}
		close(release)
		second := conn.nextReply()
		if second.ID != 7 || second.Code != wire.CallCodeOK || string(second.Body) != "slow:a" {
			t.Errorf("second reply = %+v, want the slow answer of request 7", second)
		}
		if seen := slow.calls(); len(seen) != 1 || seen[0].sandboxID != "sbx-1" || string(seen[0].request) != "a" {
			t.Errorf("slow handler saw %+v, want one call for sbx-1 with body a", seen)
		}
	})
}

// TestServeCallsCapsInFlightRequests checks that the request past the limit on
// requests in progress is answered with code 1 at once and never reaches the
// handler, and that the ones within it are still answered.
func TestServeCallsCapsInFlightRequests(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		release := make(chan struct{})
		hold := blockingHandler("hold", release)
		rig := newCallsRig(t, e, hold)
		rig.server.start(callsTenant, "sbx-1")
		conn := rig.serve.next()
		conn.waitHeader()

		for id := uint64(1); id <= maxInFlightCalls; id++ {
			conn.request(id, "hold", "x")
		}
		waitHandled(t, hold, maxInFlightCalls)
		conn.request(maxInFlightCalls+1, "hold", "x")

		over := conn.nextReply()
		if over.ID != maxInFlightCalls+1 || over.Code != wire.CallCodeFailed || over.Cause != causeTooManyCalls {
			t.Errorf("reply past the limit = %+v, want code 1 with cause %q", over, causeTooManyCalls)
		}
		if n := len(hold.calls()); n != maxInFlightCalls {
			t.Errorf("handler called %d times, want %d", n, maxInFlightCalls)
		}

		close(release)
		answered := make(map[uint64]bool)
		for range maxInFlightCalls {
			r := conn.nextReply()
			if r.Code != wire.CallCodeOK {
				t.Errorf("reply %d has code %d, want 0", r.ID, r.Code)
			}
			answered[r.ID] = true
		}
		if len(answered) != maxInFlightCalls {
			t.Errorf("%d distinct requests answered, want %d", len(answered), maxInFlightCalls)
		}
	})
}

// TestServeCallsGivesUpOnDisconnect checks that a call that returns, by a
// closed connection or by an error, ends the task: the handler's context is
// canceled, the mark is cleared, the sandbox leaves the table, and nothing
// connects again.
func TestServeCallsGivesUpOnDisconnect(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		t.Run("the connection closes", func(t *testing.T) {
			hold := blockingHandler("hold", make(chan struct{}))
			rig := newCallsRig(t, e, hold)
			rig.server.start(callsTenant, "sbx-1")
			conn := rig.serve.next()
			conn.waitHeader()
			conn.request(1, "hold", "x")
			waitHandled(t, hold, 1)

			conn.hangUp()
			conn.waitReturned()
			waitDone(t, hold.calls()[0].ctx, "the handler's context to end")
			rig.waitIdle(t)
			rig.wantMarkCleared(t, "sbx-1")
			if n := rig.callsMade(); n != 1 {
				t.Errorf("%d calls made, want 1: the task must not reconnect", n)
			}
			if lines := callsLogLines(rig.logs, "WARN"); len(lines) != 0 {
				t.Errorf("a closed connection logged warnings: %v", lines)
			}
		})
		t.Run("the call fails", func(t *testing.T) {
			rig := newCallsRig(t, e)
			rig.serve.failWith = sandbox.ErrSandboxBusy
			rig.server.start(callsTenant, "sbx-1")
			rig.serve.next()
			rig.waitIdle(t)
			rig.wantMarkCleared(t, "sbx-1")
			if n := rig.callsMade(); n != 1 {
				t.Errorf("%d calls made, want 1", n)
			}
			lines := callsLogLines(rig.logs, "WARN")
			if len(lines) != 1 || !strings.Contains(lines[0], "sandbox_id=sbx-1") ||
				!strings.Contains(lines[0], "cause=") {
				t.Errorf("warnings = %v, want one naming the sandbox and a cause", lines)
			}
		})
	})
}

// TestServeCallsClearsMarkAfterHandlers checks that a task that gives up keeps
// its mark and its place in the table while a handler that ignores the
// cancellation is still running, and clears the mark only once it has returned.
func TestServeCallsClearsMarkAfterHandlers(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		release := make(chan struct{})
		var releasing sync.Once
		releaseHandler := func() { releasing.Do(func() { close(release) }) }
		stubborn := &stubCallHandler{service: "stubborn", fn: func(context.Context, string, []byte) ([]byte, error) {
			select {
			case <-release:
			case <-time.After(callsWait()):
			}
			return []byte("late"), nil
		}}
		rig := newCallsRig(t, e, stubborn)
		t.Cleanup(releaseHandler)
		rig.server.start(callsTenant, "sbx-1")
		conn := rig.serve.next()
		conn.waitHeader()
		conn.request(1, "stubborn", "x")
		waitHandled(t, stubborn, 1)

		conn.hangUp()
		conn.waitReturned()
		waitDone(t, stubborn.calls()[0].ctx, "the handler's context to end")
		if row := rig.stored(t, "sbx-1"); row.CallsHolder == "" || row.CallsLeaseUntil == 0 {
			t.Errorf("calls mark = %q until %d while a handler still runs, want it kept", row.CallsHolder, row.CallsLeaseUntil)
		}
		if n := rig.tasksLeft(); n != 1 {
			t.Errorf("%d tasks held while a handler still runs, want 1", n)
		}
		releaseHandler()
		rig.waitIdle(t)
		rig.wantMarkCleared(t, "sbx-1")
	})
}

// TestServeCallsEndsWithRepliesBackedUp checks that a connection that ends
// while its replies back up, because the sandbox does not read standard input
// and keeps sending requests, still ends the task: once Send has returned, every
// Recv returns and the replies left are dropped, so the call returns and the
// mark is cleared.
func TestServeCallsEndsWithRepliesBackedUp(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		const requests = 100
		answer := &stubCallHandler{service: "answer", fn: func(context.Context, string, []byte) ([]byte, error) {
			return []byte("ok"), nil
		}}
		rig := newCallsRig(t, e, answer)
		frames := make([]frame, requests)
		for i := range frames {
			frames[i] = frameOf(t, wire.CallRequest{ID: uint64(i + 1), Service: "answer"})
		}
		hangup := make(chan struct{})
		returned := make(chan struct{})
		rig.tm.caller.callFn = func(ctx context.Context, _ sandboxRow, c supervisorCall) error {
			defer close(returned)
			attempt, endAttempt := context.WithCancel(ctx)
			defer endAttempt()
			var sending, feeding sync.WaitGroup
			sending.Go(func() { _ = c.Send(attempt, unreadInput{attempt}) })
			feeding.Go(func() {
				for _, f := range frames {
					if err := c.Recv(f); err != nil {
						t.Errorf("Recv: %v", err)
						return
					}
				}
			})
			select {
			case <-hangup:
			case <-ctx.Done():
			}
			endAttempt()
			sending.Wait()
			feeding.Wait()
			return nil
		}

		rig.server.start(callsTenant, "sbx-1")
		waitHandled(t, answer, maxInFlightCalls)
		close(hangup)
		select {
		case <-returned:
		case <-time.After(callsWait()):
			t.Fatal("the call did not return after the connection ended with replies unsent")
		}
		rig.waitIdle(t)
		rig.wantMarkCleared(t, "sbx-1")
	})
}

// pausedFeed plays a serve-calls call that hands its request frames to Recv one
// after another, pausing before frame pauseAt until resume is closed. Once
// every frame was taken it ends the attempt when hold is closed; a Recv error
// ends it at once and is what the call returns.
type pausedFeed struct {
	frames   []frame
	pauseAt  int
	paused   chan struct{}
	resume   chan struct{}
	hold     chan struct{}
	returned chan struct{}
	// err is Recv's error; read it after returned is closed.
	err error
}

// newPausedFeed builds a feed of requests to service numbered from 1.
func newPausedFeed(t *testing.T, requests, pauseAt int, service string) *pausedFeed {
	t.Helper()
	p := &pausedFeed{
		frames: make([]frame, requests), pauseAt: pauseAt,
		paused: make(chan struct{}), resume: make(chan struct{}),
		hold: make(chan struct{}), returned: make(chan struct{}),
	}
	for i := range p.frames {
		p.frames[i] = frameOf(t, wire.CallRequest{ID: uint64(i + 1), Service: service, Body: []byte("x")})
	}
	return p
}

// callFn returns the callFn of the feed; Send writes to input(attempt).
func (p *pausedFeed) callFn(input func(context.Context) io.Writer) func(context.Context, sandboxRow, supervisorCall) error {
	return func(ctx context.Context, _ sandboxRow, c supervisorCall) error {
		defer close(p.returned)
		attempt, endAttempt := context.WithCancel(ctx)
		defer endAttempt()
		var sending, feeding sync.WaitGroup
		sending.Go(func() { _ = c.Send(attempt, input(attempt)) })
		feeding.Go(func() { p.err = p.feed(ctx, c.Recv) })
		feeding.Wait()
		if p.err == nil {
			select {
			case <-p.hold:
			case <-ctx.Done():
			}
		}
		endAttempt()
		sending.Wait()
		return p.err
	}
}

func (p *pausedFeed) feed(ctx context.Context, recv func(frame) error) error {
	for i, f := range p.frames {
		if i == p.pauseAt {
			close(p.paused)
			select {
			case <-p.resume:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		if err := recv(f); err != nil {
			return err
		}
	}
	return nil
}

func (p *pausedFeed) waitPaused(t *testing.T) {
	t.Helper()
	select {
	case <-p.paused:
	case <-time.After(callsWait()):
		t.Fatalf("timed out waiting for Recv to take %d frames", p.pauseAt)
	}
}

func (p *pausedFeed) waitReturned(t *testing.T) {
	t.Helper()
	select {
	case <-p.returned:
	case <-time.After(callsWait()):
		t.Fatal("timed out waiting for the call to return")
	}
}

// gatedInput is a standard input that takes a write only once a permit
// arrives, then passes it to w; without one a write waits until ctx ends.
type gatedInput struct {
	ctx     context.Context
	permits <-chan struct{}
	w       io.Writer
}

func (g gatedInput) Write(p []byte) (int, error) {
	select {
	case <-g.permits:
		return g.w.Write(p)
	case <-g.ctx.Done():
		return 0, g.ctx.Err()
	}
}

// fillAndRefuse starts serve-calls over feed, whose handler holds every request
// and whose Send writes nothing yet, and returns once request
// 2*maxInFlightCalls+1 finds the slots and the reply queue full and its wait
// for room has a call-timeout timer armed on the manual clock. A timer that
// never appears fails the test without stopping it.
func fillAndRefuse(t *testing.T, rig *callsRig, feed *pausedFeed, hold *stubCallHandler) {
	t.Helper()
	rig.server.start(callsTenant, "sbx-1")
	feed.waitPaused(t)
	waitHandled(t, hold, maxInFlightCalls)
	// The handlers' call-timeout timers are due at the clock's start plus
	// call-timeout; moving the clock first keeps the refusal's timer apart.
	const apart = time.Second
	rig.tm.manual.Advance(apart)
	close(feed.resume)
	due := testEpoch.Add(apart + rig.tm.tunables.CallTimeout)
	deadline := time.Now().Add(callsWait())
	for !slices.ContainsFunc(rig.tm.manual.Deadlines(), due.Equal) {
		if time.Now().After(deadline) {
			t.Error("no call-timeout timer was armed for the refusal's wait for room")
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// TestServeCallsOverflowFailsAfterCallTimeout checks that a request past the
// limit on requests in progress, whose code 1 reply finds no room while Send is
// stuck writing, holds Recv for at most call-timeout: then the connection fails
// with one warning naming the request, the task ends and the mark is cleared.
func TestServeCallsOverflowFailsAfterCallTimeout(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		const requests = 100
		hold := blockingHandler("hold", make(chan struct{}))
		rig := newCallsRig(t, e, hold)
		feed := newPausedFeed(t, requests, 2*maxInFlightCalls, "hold")
		close(feed.hold)
		rig.tm.caller.callFn = feed.callFn(func(ctx context.Context) io.Writer { return unreadInput{ctx} })

		fillAndRefuse(t, rig, feed, hold)
		rig.tm.manual.Advance(rig.tm.tunables.CallTimeout)
		feed.waitReturned(t)
		if feed.err == nil || errors.Is(feed.err, context.Canceled) {
			t.Errorf("Recv error = %v, want the refusal's wait to fail the connection", feed.err)
		}
		rig.waitIdle(t)
		rig.wantMarkCleared(t, "sbx-1")
		lines := callsLogLines(rig.logs, "WARN")
		if len(lines) != 1 || !strings.Contains(lines[0], "sandbox_id=sbx-1") ||
			!strings.Contains(lines[0], "request 65") || !strings.Contains(lines[0], "call-timeout") {
			t.Errorf("warnings = %v, want one naming the sandbox, request 65 and call-timeout", lines)
		}
	})
}

// TestServeCallsOverflowWaitsForSlowSend checks that a burst of requests past
// the limit on requests in progress, while Send falls behind but keeps
// writing, gets every request answered, by its handler or with code 1, without
// failing the connection or warning.
func TestServeCallsOverflowWaitsForSlowSend(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		const requests = 100
		release := make(chan struct{})
		hold := blockingHandler("hold", release)
		rig := newCallsRig(t, e, hold)
		feed := newPausedFeed(t, requests, 2*maxInFlightCalls, "hold")
		permits := make(chan struct{})
		sent := &serveConn{t: t, header: make(chan wire.ServeCallsRequest, 1), replies: make(chan wire.CallReply, requests)}
		pr, pw := io.Pipe()
		t.Cleanup(func() { _ = pw.Close() })
		go sent.readSent(pr)
		rig.tm.caller.callFn = feed.callFn(func(ctx context.Context) io.Writer {
			return gatedInput{ctx: ctx, permits: permits, w: pw}
		})

		fillAndRefuse(t, rig, feed, hold)
		close(permits)
		close(release)
		answered := make(map[uint64]wire.CallReply, requests)
		for range requests {
			r := sent.nextReply()
			answered[r.ID] = r
		}
		// Once the handlers are released, a later request may take a freed slot.
		for id := uint64(1); id <= requests; id++ {
			r, ok := answered[id]
			handled := r.Code == wire.CallCodeOK && string(r.Body) == "hold:x"
			refused := r.Code == wire.CallCodeFailed && r.Cause == causeTooManyCalls
			switch {
			case !ok:
				t.Errorf("request %d was not answered", id)
			case id <= maxInFlightCalls && !handled:
				t.Errorf("reply to request %d = %+v, want the handler's answer", id, r)
			case id > maxInFlightCalls && id <= 2*maxInFlightCalls+1 && !refused:
				t.Errorf("reply to request %d = %+v, want code 1 with cause %q", id, r, causeTooManyCalls)
			case !handled && !refused:
				t.Errorf("reply to request %d = %+v, want the handler's answer or code 1", id, r)
			}
		}
		close(feed.hold)
		feed.waitReturned(t)
		if feed.err != nil {
			t.Errorf("Recv error = %v, want none", feed.err)
		}
		rig.waitIdle(t)
		rig.wantMarkCleared(t, "sbx-1")
		if lines := callsLogLines(rig.logs, "WARN"); len(lines) != 0 {
			t.Errorf("a burst Send kept up with logged warnings: %v", lines)
		}
	})
}

// TestServeCallsGivesUpOnLostRenewal checks that the renewal runs at a quarter
// of lease-duration on the manager's clock and keeps the task going, and that a
// renewal that finds the mark taken over, or the sandbox no longer running, ends
// the call and the task.
func TestServeCallsGivesUpOnLostRenewal(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		const quarter = 7500 * time.Millisecond
		t.Run("the mark is renewed", func(t *testing.T) {
			rig := newCallsRig(t, e)
			rig.server.start(callsTenant, "sbx-1")
			conn := rig.serve.next()
			conn.waitHeader()
			rig.waitTimer(t, quarter)
			leaseUpdate(t, rig.tm, "sbx-1", map[string]any{"calls_lease_until": 12345})

			rig.tm.manual.Advance(quarter)
			rig.waitTimer(t, 2*quarter)
			if until := rig.stored(t, "sbx-1").CallsLeaseUntil; until <= 12345 {
				t.Errorf("calls_lease_until = %d after the renewal, want it pushed forward", until)
			}
			if conn.ctx.Err() != nil {
				t.Error("the call was canceled by a successful renewal")
			}
			conn.hangUp()
			rig.waitIdle(t)
		})
		t.Run("the mark changed hands", func(t *testing.T) {
			rig := newCallsRig(t, e)
			rig.server.start(callsTenant, "sbx-1")
			conn := rig.serve.next()
			conn.waitHeader()
			rig.waitTimer(t, quarter)
			leaseUpdate(t, rig.tm, "sbx-1", map[string]any{"calls_holder": "other"})

			rig.tm.manual.Advance(quarter)
			conn.waitReturned()
			rig.waitIdle(t)
			if got := rig.stored(t, "sbx-1").CallsHolder; got != "other" {
				t.Errorf("calls holder = %q, want the other replica's mark left alone", got)
			}
			if lines := callsLogLines(rig.logs, "WARN"); len(lines) != 1 || !strings.Contains(lines[0], "calls mark") {
				t.Errorf("warnings = %v, want one about the calls mark", lines)
			}
		})
		t.Run("the sandbox left running", func(t *testing.T) {
			hold := blockingHandler("hold", make(chan struct{}))
			rig := newCallsRig(t, e, hold)
			rig.server.start(callsTenant, "sbx-1")
			conn := rig.serve.next()
			conn.waitHeader()
			conn.request(1, "hold", "x")
			waitHandled(t, hold, 1)
			rig.waitTimer(t, quarter)
			leaseUpdate(t, rig.tm, "sbx-1", map[string]any{"state": rowStateSuspended})

			rig.tm.manual.Advance(quarter)
			conn.waitReturned()
			waitDone(t, hold.calls()[0].ctx, "the handler's context to end")
			rig.waitIdle(t)
			rig.wantMarkCleared(t, "sbx-1")
		})
	})
}

// TestStopEndsServeCalls checks that stopAll ends every call, cancels the
// handlers in progress, clears each mark and makes a later start do nothing,
// that it may be called again and before any start, and that it stops waiting
// when its context ends.
func TestStopEndsServeCalls(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		t.Run("every call ends", func(t *testing.T) {
			hold := blockingHandler("hold", make(chan struct{}))
			rig := newCallsRig(t, e, hold)
			rig.addSandbox(t, "sbx-2")
			rig.server.start(callsTenant, "sbx-1")
			rig.server.start(callsTenant, "sbx-2")
			conns := []*serveConn{rig.serve.next(), rig.serve.next()}
			for _, conn := range conns {
				conn.waitHeader()
				conn.request(1, "hold", "x")
			}
			waitHandled(t, hold, 2)

			stopWithin(t, rig.server)
			for _, conn := range conns {
				select {
				case <-conn.returned:
				default:
					t.Errorf("the call for %s was still open after stopAll", conn.sandbox.ID)
				}
			}
			for _, c := range hold.calls() {
				if c.ctx.Err() == nil {
					t.Error("a handler's context was not canceled")
				}
			}
			rig.wantMarkCleared(t, "sbx-1")
			rig.wantMarkCleared(t, "sbx-2")
			if n := rig.tasksLeft(); n != 0 {
				t.Errorf("%d tasks left after stopAll", n)
			}

			rig.server.start(callsTenant, "sbx-1")
			stopWithin(t, rig.server)
			if n := rig.callsMade(); n != 2 {
				t.Errorf("%d calls made, want the 2 from before stopAll", n)
			}
			if lines := callsLogLines(rig.logs, "WARN"); len(lines) != 0 {
				t.Errorf("stopAll logged warnings: %v", lines)
			}
		})
		t.Run("without a start", func(t *testing.T) {
			rig := newCallsRig(t, e)
			stopWithin(t, rig.server)
			stopWithin(t, rig.server)
			rig.server.start(callsTenant, "sbx-1")
			if n := rig.callsMade(); n != 0 {
				t.Errorf("%d calls made after stopAll, want none", n)
			}
		})
		t.Run("the context ends first", func(t *testing.T) {
			rig := newCallsRig(t, e)
			rig.serve.linger = make(chan struct{})
			var lingering sync.Once
			endLinger := func() { lingering.Do(func() { close(rig.serve.linger) }) }
			t.Cleanup(endLinger)
			rig.server.start(callsTenant, "sbx-1")
			conn := rig.serve.next()
			conn.waitHeader()

			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			stopped := make(chan struct{})
			go func() {
				rig.server.stopAll(ctx)
				close(stopped)
			}()
			select {
			case <-stopped:
			case <-time.After(callsWait()):
				t.Fatal("stopAll kept waiting after its context ended")
			}
			if n := rig.tasksLeft(); n != 1 {
				t.Errorf("%d tasks left, want the one still closing", n)
			}
			endLinger()
			rig.waitIdle(t)
			rig.wantMarkCleared(t, "sbx-1")
		})
	})
}

// TestServeCallsGivesUpOnMalformedFrame checks that a frame of a kind serve-calls
// does not write, and a request that does not decode, end the call and the task
// with a warning, and clear the mark.
func TestServeCallsGivesUpOnMalformedFrame(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		for _, tc := range []struct {
			name  string
			frame frame
		}{
			{"a data frame", frame{Kind: byte(wire.KindData), Payload: []byte("x")}},
			{"a reply frame", frame{Kind: byte(wire.KindReply), Payload: make([]byte, 9)}},
			{"a request too short to decode", frame{Kind: byte(wire.KindCall), Payload: []byte{1, 2, 3}}},
			{"a request with an invalid service name", frame{Kind: byte(wire.KindCall), Payload: []byte{
				0, 0, 0, 0, 0, 0, 0, 1, 0, 0, 0, 1, 0, 'x',
			}}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				hold := blockingHandler("hold", make(chan struct{}))
				rig := newCallsRig(t, e, hold)
				rig.server.start(callsTenant, "sbx-1")
				conn := rig.serve.next()
				conn.waitHeader()
				conn.request(1, "hold", "x")
				waitHandled(t, hold, 1)

				conn.deliver(tc.frame)
				conn.waitReturned()
				waitDone(t, hold.calls()[0].ctx, "the handler's context to end")
				rig.waitIdle(t)
				rig.wantMarkCleared(t, "sbx-1")
				if n := rig.callsMade(); n != 1 {
					t.Errorf("%d calls made, want 1", n)
				}
				if lines := callsLogLines(rig.logs, "WARN"); len(lines) != 1 || !strings.Contains(lines[0], "sandbox_id=sbx-1") {
					t.Errorf("warnings = %v, want one naming the sandbox", lines)
				}
			})
		}
	})
}

// TestCreateStartsRealServeCalls checks that, with the real callsServer, Create
// starts serve-calls after Ensure has succeeded and the lease is handed back.
func TestCreateStartsRealServeCalls(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newCreateFixture(t, e)
		serve := newFakeServe(t)
		seen := make(chan callsStartSnapshot, 1)
		f.m.caller = &fakeCaller{callFn: func(ctx context.Context, sb sandboxRow, c supervisorCall) error {
			seen <- callsStartSnapshot{
				ensures:  len(f.runtime.ensureCalls.all()),
				releases: len(f.leaser.releaseCalls.all()),
			}
			return serve.call(ctx, sb, c)
		}}
		server := newCallsServer(f.m)
		f.m.calls = server
		t.Cleanup(func() { stopInCleanup(t, server) })
		f.runtime.ensureFn = func(context.Context, sandbox.Instance) (sandbox.EnsureResult, error) {
			err := f.database.session(t).Table(sandboxesTable).Where("tenant_id = ?", callsTenant).
				Update("calls", true).Error
			return sandbox.EnsureResult{}, err
		}

		got, err := f.m.Create(f.ctx, createDeclaration())
		if err != nil {
			t.Fatalf("Create failed: %v", err)
		}
		conn := serve.next()
		conn.waitHeader()
		if conn.sandbox.ID != got.ID || string(conn.sandbox.TenantID) != callsTenant {
			t.Errorf("serve-calls started for %s/%s, want %s/%s", conn.sandbox.TenantID, conn.sandbox.ID, callsTenant, got.ID)
		}
		select {
		case snapshot := <-seen:
			if snapshot != (callsStartSnapshot{ensures: 1, releases: 1}) {
				t.Errorf("serve-calls started after %+v, want one Ensure and one hand-back", snapshot)
			}
		case <-time.After(callsWait()):
			t.Fatal("timed out waiting for the start snapshot")
		}
		if holder := f.stored(t, got.ID).CallsHolder; holder == "" {
			t.Error("the mark was not taken")
		}
	})
}

// TestStopCallsStopAllAfterReconcileLoop checks that Stop ends a running
// serve-calls only once the reconciliation loop is quiet, so that a round that
// is stopping cannot start another one, and that it clears the mark.
func TestStopCallsStopAllAfterReconcileLoop(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newStartProduct(t, e, config{ReconcileInterval: time.Minute})
		f.release = make(chan struct{})
		server := newCallsServer(f.tm.m)
		f.tm.m.calls = server
		seedSandbox(t, f.tm, "sbx-1")
		leaseUpdate(t, f.tm, "sbx-1", map[string]any{"calls": true})
		quiet := make(chan bool, 1)
		f.tm.caller.callFn = func(ctx context.Context, _ sandboxRow, _ supervisorCall) error {
			<-ctx.Done()
			quiet <- f.p.Quiescent()
			return ctx.Err()
		}

		server.start(callsTenant, "sbx-1")
		leaseEventually(t, "serve-calls to start", func() bool { return len(f.tm.caller.callsMade()) == 1 })
		if err := f.p.start(t.Context()); err != nil {
			t.Fatalf("start: %v", err)
		}
		startWaitFor(t, "a round in progress", func() bool { return f.rounds.Load() == 1 })
		stopCtx, cancelStop := context.WithTimeout(t.Context(), callsWait())
		defer cancelStop()
		if err := f.p.stop(stopCtx); err != nil {
			t.Fatalf("stop: %v", err)
		}
		if stopCtx.Err() != nil {
			t.Fatal("timed out waiting for stop")
		}
		select {
		case got := <-quiet:
			if !got {
				t.Error("the reconciliation loop was still running when serve-calls ended")
			}
		default:
			t.Error("stop returned before serve-calls ended")
		}
		if row := leaseStored(t, f.tm, "sbx-1"); row.CallsHolder != "" {
			t.Errorf("calls holder = %q after stop, want it cleared", row.CallsHolder)
		}
	})
}

// TestCallsTaskEndIsDebugOnlyUnderACancelledContext checks that a task ending
// with an error logs at Debug when its context was cancelled, while a passed
// deadline, a failure under a live context and a cancellation error under a
// live context are still the Warn that the task gave up.
func TestCallsTaskEndIsDebugOnlyUnderACancelledContext(t *testing.T) {
	check := func(ctx context.Context, err error, msg, level string) {
		t.Helper()
		logs := &reconcileLogs{}
		s := &callsTasks{m: &manager{logger: slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))}}
		s.logEnd(ctx, sandboxRef{TenantID: string(tablesTestTenant), ID: "sbx-1"}, err)
		lines := logs.lines(t)
		if len(lines) != 1 || lines[0].Msg != msg || lines[0].Level != level || lines[0].Fields["sandbox_id"] != "sbx-1" {
			t.Errorf("with %v and %v the lines are %+v, want one %s line %q", ctx.Err(), err, lines, level, msg)
		}
	}
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	expired, stop := context.WithDeadline(t.Context(), time.Unix(0, 0))
	defer stop()
	check(cancelled, context.Canceled, "sandbox serve-calls ended", "DEBUG")
	check(expired, context.DeadlineExceeded, "sandbox serve-calls given up", "WARN")
	check(t.Context(), errCallsMarkLost, "sandbox serve-calls given up", "WARN")
	check(t.Context(), fmt.Errorf("renewing the calls mark: %w", context.Canceled), "sandbox serve-calls given up", "WARN")
}
