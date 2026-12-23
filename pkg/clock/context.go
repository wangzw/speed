package clock

import (
	"context"
	"sync"
	"time"
)

// WithDeadline returns a context that ends when c reaches t, the parent ends,
// or cancel is called, whichever comes first. Reaching t ends it with
// context.DeadlineExceeded; a nil c is Real(). On Real() the result behaves as
// context.WithDeadline(ctx, t), Deadline included; on any other clock,
// Deadline reports only the parent's deadline and the clock deadline takes
// effect through Done alone. The deadline holds against the clock moving while
// WithDeadline runs as long as the reading only moves forward during the call:
// if the reading reaches t before WithDeadline returns, the returned context
// has already ended. A clock whose reading changes on every read may end the
// context late, by at most the movement between the last two reads, after
// eight re-arms. To wait until c reaches an absolute instant t, wait on Done
// of the context WithDeadline(ctx, c, t) returns and call its cancel. Call
// cancel when the operation completes.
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
		return d, cancel
	}
	d.timer = timer
	d.mu.Unlock()

	// An Advance between the read and the arming would push the timer past t.
	last := now
	for rearms := 0; ; {
		reading := c.Now()
		if !t.After(reading) {
			d.finish(context.DeadlineExceeded, context.DeadlineExceeded)
			return d, cancel
		}
		if reading.Equal(last) || rearms == maxDeadlineRearms {
			break
		}
		d.mu.Lock()
		ended := d.err != nil
		if !ended {
			timer.Reset(t.Sub(reading))
		}
		d.mu.Unlock()
		if ended {
			break
		}
		last = reading
		rearms++
	}
	return d, cancel
}

const maxDeadlineRearms = 8

// Deadline reports only the parent's deadline: code that reads Deadline
// understands it on the real clock, so a clock deadline is enforced through
// Done instead.
func (d *deadlineCtx) Deadline() (time.Time, bool) {
	return d.parent.Deadline()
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
