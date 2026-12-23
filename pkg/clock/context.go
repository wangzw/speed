package clock

import (
	"context"
	"sync"
	"time"
)

// WithDeadline returns a context that ends when c reaches t, the parent ends,
// or cancel is called, whichever comes first. Reaching t ends it with
// context.DeadlineExceeded; a nil c is Real(). Deadline reports t, or the
// parent's earlier deadline. Call cancel when the operation completes.
func WithDeadline(ctx context.Context, c Clock, t time.Time) (context.Context, context.CancelFunc) {
	if c == nil {
		c = Real()
	}
	if c == Real() {
		return context.WithDeadline(ctx, t)
	}
	return withClockDeadline(ctx, c, t)
}

// WithTimeout returns WithDeadline(ctx, c, c.Now().Add(d)). A nil c is Real().
func WithTimeout(ctx context.Context, c Clock, d time.Duration) (context.Context, context.CancelFunc) {
	if c == nil {
		c = Real()
	}
	return WithDeadline(ctx, c, c.Now().Add(d))
}

// deadlineCtx cancels by the supplied clock. Its inner cancel context freezes
// the cause that context.Cause reads; the clock timer, parent cancellation and
// cancel function race through finish, and the first to arrive wins.
type deadlineCtx struct {
	inner       context.Context
	parent      context.Context
	innerCancel context.CancelCauseFunc
	deadline    time.Time
	done        chan struct{}

	mu         sync.Mutex
	err        error
	timer      Timer
	stopParent func() bool
}

func withClockDeadline(parent context.Context, c Clock, t time.Time) (context.Context, context.CancelFunc) {
	if parent == nil {
		panic("clock: cannot create a context from a nil parent")
	}
	inner, innerCancel := context.WithCancelCause(context.WithoutCancel(parent))
	d := &deadlineCtx{
		inner:       inner,
		parent:      parent,
		innerCancel: innerCancel,
		deadline:    t,
		done:        make(chan struct{}),
	}
	cancel := func() { d.finish(context.Canceled, context.Canceled) }

	if err := parent.Err(); err != nil {
		d.finish(err, context.Cause(parent))
		return d, cancel
	}

	now := c.Now()
	if !t.After(now) {
		d.finish(context.DeadlineExceeded, context.DeadlineExceeded)
		return d, cancel
	}

	if parent.Done() != nil {
		d.mu.Lock()
		d.stopParent = context.AfterFunc(parent, func() {
			d.finish(parent.Err(), context.Cause(parent))
		})
		d.mu.Unlock()
	}

	timer := c.AfterFunc(t.Sub(now), func() {
		d.finish(context.DeadlineExceeded, context.DeadlineExceeded)
	})
	d.mu.Lock()
	if d.err != nil {
		d.mu.Unlock()
		timer.Stop()
	} else {
		d.timer = timer
		d.mu.Unlock()
	}
	return d, cancel
}

func (d *deadlineCtx) Deadline() (time.Time, bool) {
	if parentDeadline, ok := d.parent.Deadline(); ok && parentDeadline.Before(d.deadline) {
		return parentDeadline, true
	}
	return d.deadline, true
}

func (d *deadlineCtx) Done() <-chan struct{} { return d.done }

func (d *deadlineCtx) Err() error {
	d.mu.Lock()
	err := d.err
	d.mu.Unlock()
	if err != nil {
		<-d.done
		return err
	}
	return nil
}

func (d *deadlineCtx) Value(key any) any { return d.inner.Value(key) }

func (d *deadlineCtx) finish(err, cause error) {
	d.mu.Lock()
	if d.err != nil {
		d.mu.Unlock()
		return
	}
	d.err = err
	timer := d.timer
	d.timer = nil
	stopParent := d.stopParent
	d.stopParent = nil
	d.mu.Unlock()

	if timer != nil {
		timer.Stop()
	}
	d.innerCancel(cause)
	close(d.done)
	if stopParent != nil {
		stopParent()
	}
}
