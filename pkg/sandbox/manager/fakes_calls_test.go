package manager

import (
	"context"
	"io"
	"sync"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/sandbox"
	"github.com/vislake/speed/pkg/sandbox/internal/wire"
	"github.com/vislake/speed/pkg/tenant"
)

// passCatalog enters every tenant by returning the context unchanged.
type passCatalog struct{ tenant.Catalog }

func (passCatalog) EnterRegistered(ctx context.Context, _ tenant.ID) (context.Context, error) {
	return ctx, nil
}

// callsWait bounds every wait of the serve-calls cases.
func callsWait() time.Duration { return coretest.Scale(20 * time.Second) }

// serveConn is one serve-calls call as the sandbox side of it sees it: the test
// feeds it frames as the supervisor would write them, and reads what the
// manager wrote back.
type serveConn struct {
	t       *testing.T
	sandbox sandboxRow
	call    supervisorCall
	// ctx is the context the call ran under.
	ctx context.Context

	inbound  chan frame
	hangup   chan struct{}
	hungUp   sync.Once
	returned chan struct{}
	header   chan wire.ServeCallsRequest
	replies  chan wire.CallReply
}

// frameOf builds the frame the supervisor writes for a request.
func frameOf(t *testing.T, req wire.CallRequest) frame {
	t.Helper()
	payload, err := wire.EncodeCallRequest(req)
	if err != nil {
		t.Fatalf("encoding the request: %v", err)
	}
	return frame{Kind: byte(wire.KindCall), Payload: payload}
}

// deliver hands one frame to the call's Recv and returns once Recv took it.
func (c *serveConn) deliver(f frame) {
	c.t.Helper()
	select {
	case c.inbound <- f:
	case <-time.After(callsWait()):
		c.t.Fatal("timed out delivering a frame to the call")
	}
}

// request delivers a request frame with the given identifier.
func (c *serveConn) request(id uint64, service, body string) {
	c.t.Helper()
	c.deliver(frameOf(c.t, wire.CallRequest{ID: id, Service: service, Body: []byte(body)}))
}

// nextReply returns the next reply the manager wrote.
func (c *serveConn) nextReply() wire.CallReply {
	c.t.Helper()
	select {
	case r := <-c.replies:
		return r
	case <-time.After(callsWait()):
		c.t.Fatal("timed out waiting for a reply frame")
		return wire.CallReply{}
	}
}

// waitHeader returns the header frame the manager wrote first.
func (c *serveConn) waitHeader() wire.ServeCallsRequest {
	c.t.Helper()
	select {
	case h := <-c.header:
		return h
	case <-time.After(callsWait()):
		c.t.Fatal("timed out waiting for the header frame")
		return wire.ServeCallsRequest{}
	}
}

// hangUp ends the call as a closed connection does.
func (c *serveConn) hangUp() { c.hungUp.Do(func() { close(c.hangup) }) }

func (c *serveConn) waitReturned() {
	c.t.Helper()
	select {
	case <-c.returned:
	case <-time.After(callsWait()):
		c.t.Fatal("timed out waiting for the call to return")
	}
}

// readSent decodes what the manager writes to standard input: one header frame,
// then reply frames.
func (c *serveConn) readSent(r io.Reader) {
	first := true
	for {
		f, err := wire.ReadFrame(r, 1<<22)
		if err != nil {
			return
		}
		switch {
		case first && f.Kind == wire.KindHeader:
			var h wire.ServeCallsRequest
			if err = wire.DecodeMessage(f.Payload, &h); err != nil {
				c.t.Errorf("decoding the header frame: %v", err)
				return
			}
			c.header <- h
		case !first && f.Kind == wire.KindReply:
			reply, decodeErr := wire.DecodeCallReply(f.Payload)
			if decodeErr != nil {
				c.t.Errorf("decoding a reply frame: %v", decodeErr)
				return
			}
			c.replies <- reply
		default:
			c.t.Errorf("the manager wrote a %q frame (first frame: %v)", byte(f.Kind), first)
			return
		}
		first = false
	}
}

// fakeServe plays the supervisorCaller side of serve-calls: it publishes each
// call as a serveConn. Set the fields before the fake is shared.
type fakeServe struct {
	t     *testing.T
	conns chan *serveConn
	// failWith, when set, makes every call fail at once.
	failWith error
	// linger, when set, holds a call open after it has ended until it is closed.
	linger chan struct{}
}

func newFakeServe(t *testing.T) *fakeServe {
	t.Helper()
	return &fakeServe{t: t, conns: make(chan *serveConn, 16)}
}

// next returns the next call made.
func (s *fakeServe) next() *serveConn {
	s.t.Helper()
	select {
	case c := <-s.conns:
		return c
	case <-time.After(callsWait()):
		s.t.Fatal("timed out waiting for a serve-calls call")
		return nil
	}
}

// call is the callFn of a fakeCaller. It returns nil when the connection is
// hung up, Recv's error when Recv fails, and the context's error when the
// context ends.
func (s *fakeServe) call(ctx context.Context, sb sandboxRow, c supervisorCall) error {
	if s.failWith != nil {
		failed := &serveConn{t: s.t, sandbox: sb, call: c, ctx: ctx, returned: make(chan struct{})}
		close(failed.returned)
		s.conns <- failed
		return s.failWith
	}
	conn := &serveConn{
		t: s.t, sandbox: sb, call: c, ctx: ctx,
		inbound:  make(chan frame),
		hangup:   make(chan struct{}),
		returned: make(chan struct{}),
		header:   make(chan wire.ServeCallsRequest, 4),
		replies:  make(chan wire.CallReply, 256),
	}
	pr, pw := io.Pipe()
	attempt, endAttempt := context.WithCancel(ctx)
	defer endAttempt()
	var reading, sending sync.WaitGroup
	reading.Go(func() { conn.readSent(pr) })
	sendErr := make(chan error, 1)
	sending.Go(func() { sendErr <- c.Send(attempt, pw) })
	s.conns <- conn

	err := conn.pump(ctx, c.Recv, sendErr)
	endAttempt()
	sending.Wait()
	_ = pw.Close()
	reading.Wait()
	if s.linger != nil {
		<-s.linger
	}
	close(conn.returned)
	return err
}

func (c *serveConn) pump(ctx context.Context, recv func(frame) error, sendErr <-chan error) error {
	for {
		select {
		case f := <-c.inbound:
			if err := recv(f); err != nil {
				return err
			}
		case <-c.hangup:
			return nil
		case err := <-sendErr:
			return err
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// unreadInput is a standard input nobody reads: a write waits until ctx ends.
type unreadInput struct{ ctx context.Context }

func (w unreadInput) Write([]byte) (int, error) {
	<-w.ctx.Done()
	return 0, w.ctx.Err()
}

// callsRig is a manager with the real callsServer over a fakeCaller that plays
// serve-calls, one running sandbox "sbx-1" that serves calls and a log.
type callsRig struct {
	tm     *testManager
	serve  *fakeServe
	server *callsTasks
	logs   *lockedBuffer
}

const callsTenant = string(tablesTestTenant)

func newCallsRig(t *testing.T, e engine, handlers ...sandbox.CallHandler) *callsRig {
	t.Helper()
	tm := newTestManager(t, e, withRealSeam("calls"), withCatalog(passCatalog{}))
	logger, logs := newTunablesLogger()
	tm.m.logger = logger
	byService := make(map[string]sandbox.CallHandler, len(handlers))
	for _, h := range handlers {
		byService[h.Service()] = h
	}
	tm.m.callHandlers = byService
	r := &callsRig{tm: tm, serve: newFakeServe(t), logs: logs}
	r.server, _ = tm.m.calls.(*callsTasks)
	if r.server == nil {
		t.Fatalf("the manager's calls server is %T, want *callsTasks", tm.m.calls)
	}
	tm.caller.callFn = r.serve.call
	r.addSandbox(t, "sbx-1")
	t.Cleanup(func() { r.server.stopAll(context.Background()) })
	return r
}

// addSandbox inserts a running sandbox that serves calls.
func (r *callsRig) addSandbox(t *testing.T, id string) {
	t.Helper()
	seedSandbox(t, r.tm, id)
	leaseUpdate(t, r.tm, id, map[string]any{"calls": true})
}

// tasksLeft is how many sandboxes the server holds a task for.
func (r *callsRig) tasksLeft() int {
	r.server.mu.Lock()
	defer r.server.mu.Unlock()
	return len(r.server.tasks)
}

// task returns the task the server holds for ref, or nil.
func (r *callsRig) task(ref sandboxRef) *callsTask {
	r.server.mu.Lock()
	defer r.server.mu.Unlock()
	return r.server.tasks[ref]
}

// waitIdle waits until the server holds no task.
func (r *callsRig) waitIdle(t *testing.T) {
	t.Helper()
	leaseEventually(t, "the serve-calls tasks to end", func() bool { return r.tasksLeft() == 0 })
}

// waitTimer waits until a timer of the manual clock is due at the given offset
// from the clock's start, which is when a renewal is next due.
func (r *callsRig) waitTimer(t *testing.T, offset time.Duration) {
	t.Helper()
	leaseEventually(t, "the renewal timer", func() bool {
		next, ok := r.tm.manual.NextDeadline()
		return ok && next.Equal(testEpoch.Add(offset))
	})
}

func (r *callsRig) callsMade() int { return len(r.tm.caller.callsMade()) }

func (r *callsRig) stored(t *testing.T, id string) sandboxRow {
	t.Helper()
	return leaseStored(t, r.tm, id)
}

// wantMarkCleared checks that the sandbox's calls mark holds no holder.
func (r *callsRig) wantMarkCleared(t *testing.T, id string) {
	t.Helper()
	if row := r.stored(t, id); row.CallsHolder != "" || row.CallsLeaseUntil != 0 {
		t.Errorf("calls mark of %s = %q until %d, want it cleared", id, row.CallsHolder, row.CallsLeaseUntil)
	}
}
