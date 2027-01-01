package manager

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/vislake/speed/pkg/sandbox/internal/wire"
	"github.com/vislake/speed/pkg/tenant"
)

// maxInFlightCalls is how many requests of one sandbox may be in progress at
// once. A request past it is answered with code 1 without reaching a handler.
const maxInFlightCalls = 32

// Causes the sandbox sees, besides those of dispatchCall.
const (
	causeTooManyCalls = "too many requests are in progress"
	causeReplyLost    = "the answer could not be encoded"
)

// errCallsMarkLost is why a task gives up when its renewal finds the mark gone.
var errCallsMarkLost = errors.New("sandbox.manager: the calls mark changed hands or the sandbox left running")

// errRefusalNotQueued is why a connection fails when the code 1 reply to a
// request past the limit finds no room among the replies within call-timeout.
var errRefusalNotQueued = errors.New("sandbox.manager: the reply queue had no room within call-timeout for a refusal")

// callsTasks implements callsServer: one background task per sandbox this
// replica serves.
type callsTasks struct {
	m *manager
	// root is the parent of every task's context; stopAll cancels it.
	root     context.Context
	stopRoot context.CancelFunc

	mu      sync.Mutex
	stopped bool
	tasks   map[sandboxRef]*callsTask
}

// callsTask is one sandbox's task; done is closed after its mark is cleared and
// it has left the table.
type callsTask struct{ done chan struct{} }

func newCallsServer(m *manager) callsServer {
	root, stop := context.WithCancel(context.Background())
	return &callsTasks{m: m, root: root, stopRoot: stop, tasks: make(map[sandboxRef]*callsTask)}
}

func (s *callsTasks) start(tenantID, sandboxID string) {
	ref := sandboxRef{TenantID: tenantID, ID: sandboxID}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, running := s.tasks[ref]; running || s.stopped {
		return
	}
	task := &callsTask{done: make(chan struct{})}
	s.tasks[ref] = task
	go s.run(s.root, ref, task)
}

func (s *callsTasks) stopAll(ctx context.Context) {
	s.mu.Lock()
	s.stopped = true
	tasks := make([]*callsTask, 0, len(s.tasks))
	for _, task := range s.tasks {
		tasks = append(tasks, task)
	}
	s.mu.Unlock()
	s.stopRoot()
	for _, task := range tasks {
		select {
		case <-task.done:
		case <-ctx.Done():
			return
		}
	}
}

// run takes the mark, serves until one of the reasons to give up, then clears
// the mark if it is still this task's and leaves the table.
func (s *callsTasks) run(ctx context.Context, ref sandboxRef, task *callsTask) {
	m := s.m
	defer func() {
		s.mu.Lock()
		delete(s.tasks, ref)
		s.mu.Unlock()
		close(task.done)
	}()
	holder, ok, err := m.acquireCallsMark(ctx, ref)
	if err != nil {
		s.logEnd(ctx, ref, err)
		return
	}
	if !ok {
		return
	}
	err = s.serve(ctx, ref, holder)
	cleanup, cancel := m.cleanupContext(ctx)
	defer cancel()
	if releaseErr := m.releaseCallsMark(cleanup, ref, holder); releaseErr != nil {
		m.logger.WarnContext(cleanup, "sandbox calls mark not cleared", "sandbox_id", ref.ID, "cause", releaseErr.Error())
	}
	s.logEnd(ctx, ref, err)
}

// logEnd logs how a task ended. A task that ends because the server stops, so
// its context is cancelled, or because the connection closed, is not a
// failure; a passed deadline is.
func (s *callsTasks) logEnd(ctx context.Context, ref sandboxRef, err error) {
	if err == nil || errors.Is(ctx.Err(), context.Canceled) {
		s.m.logger.DebugContext(ctx, "sandbox serve-calls ended", "sandbox_id", ref.ID)
		return
	}
	s.m.logger.WarnContext(ctx, "sandbox serve-calls given up", "sandbox_id", ref.ID, "cause", err.Error())
}

// serve runs one serve-calls connection with its renewal loop and returns why
// it ended: nil when the connection closed or ctx ended, otherwise the failure.
// It returns after the in-flight handlers have.
func (s *callsTasks) serve(ctx context.Context, ref sandboxRef, holder string) error {
	m := s.m
	limit := min(m.tunables.callLimit(ctx), wire.MaxCallLimit)
	taskCtx, abandon := context.WithCancelCause(ctx)
	defer abandon(nil)
	conn := &callsConn{
		m:          m,
		ref:        ref,
		ctx:        taskCtx,
		limit:      limit,
		replies:    make(chan []byte, maxInFlightCalls),
		slots:      make(chan struct{}, maxInFlightCalls),
		senderGone: make(chan struct{}),
	}

	var renewal sync.WaitGroup
	renewal.Go(func() { s.renew(taskCtx, ref, holder, abandon) })
	sb := sandboxRow{TenantID: tenant.ID(ref.TenantID), ID: ref.ID}
	err := m.caller.call(taskCtx, sb, supervisorCall{
		Sub:        string(wire.SubServeCalls),
		Streaming:  true,
		Serve:      true,
		FrameLimit: wire.CallFrameLimit(limit),
		Send:       conn.send,
		Recv:       conn.recv,
	})
	if ctx.Err() == nil && taskCtx.Err() != nil {
		err = context.Cause(taskCtx)
	}
	abandon(nil)
	renewal.Wait()
	conn.handlers.Wait()
	return err
}

// renew pushes the mark's expiry forward every quarter of lease-duration and
// abandons the connection when the mark is lost or cannot be renewed.
func (s *callsTasks) renew(ctx context.Context, ref sandboxRef, holder string, abandon context.CancelCauseFunc) {
	m := s.m
	timer := m.clock.NewTimer(m.tunables.leaseDuration(ctx) / 4)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C():
		}
		lost, err := m.renewCallsMark(ctx, ref, holder)
		switch {
		case ctx.Err() != nil:
			return
		case err != nil:
			abandon(err)
			return
		case lost:
			abandon(errCallsMarkLost)
			return
		}
		timer.Reset(m.tunables.leaseDuration(ctx) / 4)
	}
}

// callsConn is the state of one serve-calls connection.
type callsConn struct {
	m   *manager
	ref sandboxRef
	// ctx ends when the connection is abandoned; handlers run under it.
	ctx context.Context
	// limit is the call limit the connection was opened with.
	limit int64
	// replies carries the encoded reply payloads to send; slots holds one entry
	// for each request in progress.
	replies  chan []byte
	slots    chan struct{}
	handlers sync.WaitGroup

	// senderGone is closed when the Send of the current attempt returns; the
	// next Send replaces a closed one.
	mu         sync.Mutex
	senderGone chan struct{}
}

// send writes the header frame and then each reply as it is queued, until ctx
// ends.
func (c *callsConn) send(ctx context.Context, w io.Writer) error {
	defer close(c.openSender())
	header, err := wire.EncodeMessage(wire.ServeCallsRequest{CallLimit: c.limit})
	if err != nil {
		return err
	}
	if err = wire.WriteFrame(w, wire.Frame{Kind: wire.KindHeader, Payload: header}); err != nil {
		return err
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case payload := <-c.replies:
			if err = wire.WriteFrame(w, wire.Frame{Kind: wire.KindReply, Payload: payload}); err != nil {
				return err
			}
		}
	}
}

// recv takes one frame of the sandbox. Keep-alives are ignored and a request
// starts its own goroutine, so recv does not wait for a handler. Any other kind
// of frame, a request that does not decode, or a refusal that finds no room
// within call-timeout, fails the connection.
func (c *callsConn) recv(f frame) error {
	switch wire.Kind(f.Kind) {
	case wire.KindKeepalive:
		return nil
	case wire.KindCall:
		req, err := wire.DecodeCallRequest(f.Payload)
		if err != nil {
			return fmt.Errorf("sandbox.manager: serve-calls request: %w", err)
		}
		return c.accept(req)
	default:
		return fmt.Errorf("sandbox.manager: serve-calls wrote a frame of kind %q", f.Kind)
	}
}

func (c *callsConn) accept(req wire.CallRequest) error {
	select {
	case c.slots <- struct{}{}:
	default:
		return c.refuse(req.ID)
	}
	c.handlers.Go(func() {
		defer func() { <-c.slots }()
		payload, err := c.m.dispatchCall(c.ctx, c.ref, c.limit, req)
		if err != nil {
			c.m.logger.ErrorContext(c.ctx, "sandbox call reply not encoded", "sandbox_id", c.ref.ID, "cause", err.Error())
			payload = encodedReply(failedCall(req.ID, causeReplyLost))
		}
		c.queue(payload, nil)
	})
	return nil
}

// refuse queues the code 1 reply to a request past the limit. Recv runs it, so
// its wait for room ends after call-timeout: while Send is stuck writing, an
// endless wait here would stop the reading that lets Send return.
func (c *callsConn) refuse(id uint64) error {
	payload := encodedReply(failedCall(id, causeTooManyCalls))
	select {
	case c.replies <- payload:
		return nil
	default:
	}
	timer := c.m.clock.NewTimer(c.m.tunables.callTimeout(c.ctx))
	defer timer.Stop()
	if !c.queue(payload, timer.C()) {
		return fmt.Errorf("%w (request %d)", errRefusalNotQueued, id)
	}
	return nil
}

// openSender returns the channel this Send closes when it returns.
func (c *callsConn) openSender() chan struct{} {
	c.mu.Lock()
	defer c.mu.Unlock()
	select {
	case <-c.senderGone:
		c.senderGone = make(chan struct{})
	default:
	}
	return c.senderGone
}

// queue hands a reply to send, waiting for room. It drops the reply when the
// connection is abandoned, or when the replies are backed up and Send has
// returned, since nothing then takes them. It reports false, the reply not
// queued, when expire fires first; a nil expire never fires.
func (c *callsConn) queue(payload []byte, expire <-chan time.Time) bool {
	select {
	case c.replies <- payload:
		return true
	default:
	}
	c.mu.Lock()
	gone := c.senderGone
	c.mu.Unlock()
	select {
	case c.replies <- payload:
	case <-gone:
	case <-c.ctx.Done():
	case <-expire:
		return false
	}
	return true
}

// encodedReply encodes a reply that failedCall built, which cannot be invalid.
func encodedReply(r wire.CallReply) []byte {
	payload, _ := wire.EncodeCallReply(r)
	return payload
}
