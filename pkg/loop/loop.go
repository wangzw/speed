// Package loop provides shared primitives for per-replica background work: a
// Loop a module holds, starts in its own Start and stops in its own Stop, and a
// Sequence goroutines wait on to learn that something changed in the process.
// The design is in docs/design/modules/design-loop.md.
package loop

import (
	"context"
	"fmt"
	"log/slog"
	"runtime/debug"
	"sync"
	"time"

	"github.com/vislake/speed/pkg/clock"
	"github.com/vislake/speed/pkg/log"
	"github.com/vislake/speed/pkg/quiesce"
)

var _ quiesce.Quiescer = (*Loop)(nil)

// Options configures a Loop.
type Options struct {
	// Name identifies the loop in its log records and stop errors. New panics
	// when Name is empty.
	Name string
	// Interval is the period between runs measured from each run's start. A
	// non-positive interval disables the interval schedule.
	Interval time.Duration
	// RunAtStart runs the function once as soon as Start is called.
	RunAtStart bool
	// MinBackoff is the delay after the first consecutive failed run. Backoff
	// is enabled only when MinBackoff and MaxBackoff are both positive.
	MinBackoff time.Duration
	// MaxBackoff caps the exponential backoff delay. A MinBackoff above
	// MaxBackoff uses MaxBackoff.
	MaxBackoff time.Duration
	// Clock provides the current time and timers. A nil Clock is clock.Real().
	Clock clock.Clock
}

// Loop runs one function repeatedly on an interval, on a coalesced wake and
// after failures, one run at a time. A panic in the run is recovered, logged at
// Error and counted as a failure. The loop's own failure and panic records go
// to the logger from log.FromContext of Start's context. It is safe for
// concurrent use.
type Loop struct {
	run         func(context.Context) error
	opts        Options
	backoffOn   bool
	wakeCh      chan struct{}
	stopCh      chan struct{}
	mu          sync.Mutex
	started     bool
	stopped     bool
	exited      bool
	running     bool
	wakePending bool
	failures    int
	hasDeadline bool
	deadline    time.Time
	logger      *slog.Logger
	runCtx      context.Context
	cancel      context.CancelFunc
	done        chan struct{}
}

// New returns a Loop that calls run according to opts. It starts no goroutine.
// It panics when run is nil or opts.Name is empty. A nil opts.Clock means
// clock.Real().
func New(run func(ctx context.Context) error, opts Options) *Loop {
	if run == nil {
		panic("loop: New called with a nil run function")
	}
	if opts.Name == "" {
		panic("loop: New called with an empty Name")
	}
	if opts.Clock == nil {
		opts.Clock = clock.Real()
	}
	l := &Loop{
		run:    run,
		opts:   opts,
		wakeCh: make(chan struct{}, 1),
		stopCh: make(chan struct{}),
	}
	if opts.MinBackoff > 0 && opts.MaxBackoff > 0 {
		l.backoffOn = true
		if l.opts.MinBackoff > l.opts.MaxBackoff {
			l.opts.MinBackoff = l.opts.MaxBackoff
		}
	}
	return l
}

// Start launches the loop in one goroutine and returns immediately. The run
// function's context carries the values of ctx, including its logger, but not
// its cancellation; only Stop cancels it. The loop's own failure and panic
// records go to log.FromContext of ctx, and a panic in the run is recovered,
// logged at Error and counted as a failure. Start panics when called a second
// time, whether or not Stop was called in between; a Stop before any Start makes
// a later Start do nothing.
func (l *Loop) Start(ctx context.Context) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.started {
		panic("loop: Start called twice")
	}
	l.started = true
	if l.stopped {
		return
	}
	runCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	l.runCtx = runCtx
	l.cancel = cancel
	l.logger = log.FromContext(ctx)
	l.done = make(chan struct{})

	var (
		timer      clock.Timer
		timerArmed bool
		armedFor   time.Time
	)
	now := l.opts.Clock.Now()
	switch {
	case l.opts.RunAtStart:
		l.wakePending = true
	case l.opts.Interval > 0:
		l.deadline = now.Add(l.opts.Interval)
		l.hasDeadline = true
		timer = l.opts.Clock.NewTimer(l.opts.Interval)
		timerArmed = true
		armedFor = l.deadline
	}
	go l.runLoop(timer, timerArmed, armedFor)
}

// Wake asks the loop to run once as soon as possible and never blocks. Wakes
// arriving before a run starts coalesce into one. It does nothing before Start
// and after Stop, and is safe to call concurrently with runs, including from
// inside the run function.
func (l *Loop) Wake() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.started || l.stopped || l.exited {
		return
	}
	l.wakePending = true
	select {
	case l.wakeCh <- struct{}{}:
	default:
	}
}

// Stop ends the loop and waits for its goroutine to exit. It schedules no new
// runs and cancels the context of a run in progress. An error a run returns
// after Stop canceled its context is not a failure: it is not logged and
// schedules no retry. Stop is idempotent and may be called before Start.
// Calling Stop from inside the loop's own run waits until the context passed to
// Stop ends, because it waits for that run to return. Stop returns nil once the
// goroutine has exited, even when ctx has already ended, or an error wrapping
// ctx.Err() whose text names the loop when ctx ends first; a later Stop waits
// again.
func (l *Loop) Stop(ctx context.Context) error {
	l.mu.Lock()
	if !l.stopped {
		l.stopped = true
		l.hasDeadline = false
		l.wakePending = false
		close(l.stopCh)
		if l.cancel != nil {
			l.cancel()
		}
	}
	done := l.done
	name := l.opts.Name
	l.mu.Unlock()
	if done == nil {
		return nil
	}
	select {
	case <-done:
		return nil
	default:
	}
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("loop: %s: stop: %w", name, ctx.Err())
	}
}

// Quiescent reports whether no run is active, no wake is pending and the next
// deadline is absent or still in the future. It never waits for a run and is
// safe for concurrent use. It is true before Start and after the goroutine
// exits.
func (l *Loop) Quiescent() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.started || l.exited {
		return true
	}
	if l.running || l.wakePending {
		return false
	}
	if l.hasDeadline && !l.deadline.After(l.opts.Clock.Now()) {
		return false
	}
	return true
}

func (l *Loop) runLoop(timer clock.Timer, timerArmed bool, armedFor time.Time) {
	defer func() {
		if timer != nil {
			timer.Stop()
		}
		l.mu.Lock()
		l.running = false
		l.exited = true
		l.hasDeadline = false
		l.wakePending = false
		l.mu.Unlock()
		close(l.done)
	}()

	for {
		l.mu.Lock()
		if l.stopped {
			l.mu.Unlock()
			return
		}
		now := l.opts.Clock.Now()
		due := l.wakePending || (l.hasDeadline && !l.deadline.After(now))
		if !due {
			var timerC <-chan time.Time
			if l.hasDeadline {
				if !timerArmed || !armedFor.Equal(l.deadline) {
					delay := l.deadline.Sub(l.opts.Clock.Now())
					if delay <= 0 {
						l.mu.Unlock()
						continue
					}
					if timer == nil {
						timer = l.opts.Clock.NewTimer(delay)
					} else {
						timer.Reset(delay)
					}
					timerArmed = true
					armedFor = l.deadline
				}
				timerC = timer.C()
			}
			l.mu.Unlock()
			select {
			case <-l.stopCh:
				return
			case <-l.wakeCh:
				continue
			case <-timerC:
				timerArmed = false
				continue
			}
		}

		l.wakePending = false
		select {
		case <-l.wakeCh:
		default:
		}
		l.running = true
		start := l.opts.Clock.Now()
		if l.opts.Interval > 0 {
			l.deadline = start.Add(l.opts.Interval)
			l.hasDeadline = true
		} else {
			l.hasDeadline = false
		}
		if timer != nil {
			timer.Stop()
			timerArmed = false
		}
		l.mu.Unlock()

		panicked, recovered, stack, err := l.invoke()

		l.mu.Lock()
		stopping := l.stopped
		var (
			failures int
			retryIn  time.Duration
			hasRetry bool
			logIt    bool
		)
		switch {
		case panicked:
			l.failures++
			failures = l.failures
			logIt = true
			if l.backoffOn && !stopping {
				retryIn = l.retryDelay(failures)
				hasRetry = true
			}
		case err != nil:
			if !stopping {
				l.failures++
				failures = l.failures
				logIt = true
				if l.backoffOn {
					retryIn = l.retryDelay(failures)
					hasRetry = true
				}
			}
		default:
			l.failures = 0
		}
		if hasRetry {
			l.deadline = l.opts.Clock.Now().Add(retryIn)
			l.hasDeadline = true
		}
		logger := l.logger
		name := l.opts.Name
		l.mu.Unlock()

		if logIt {
			if panicked {
				attrs := []any{"loop", name, "panic", recovered, "stack", string(stack), "failures", failures}
				if hasRetry {
					attrs = append(attrs, "retry_in", retryIn)
				}
				logger.Error("loop: a run panicked", attrs...)
			} else {
				attrs := []any{"loop", name, "error", err, "failures", failures}
				if hasRetry {
					attrs = append(attrs, "retry_in", retryIn)
				}
				logger.Warn("loop: a run failed", attrs...)
			}
		}

		l.mu.Lock()
		if l.stopped {
			l.running = false
			l.hasDeadline = false
			l.wakePending = false
			l.mu.Unlock()
			return
		}
		immediate := l.wakePending || (l.hasDeadline && !l.deadline.After(l.opts.Clock.Now()))
		if immediate {
			l.running = false
			l.mu.Unlock()
			continue
		}
		if l.hasDeadline {
			delay := l.deadline.Sub(l.opts.Clock.Now())
			if delay > 0 {
				if timer == nil {
					timer = l.opts.Clock.NewTimer(delay)
				} else {
					timer.Reset(delay)
				}
				timerArmed = true
				armedFor = l.deadline
			}
		}
		l.running = false
		l.mu.Unlock()
	}
}

func (l *Loop) invoke() (panicked bool, recovered any, stack []byte, err error) {
	defer func() {
		if r := recover(); r != nil {
			panicked = true
			recovered = r
			stack = debug.Stack()
		}
	}()
	err = l.run(l.runCtx)
	return
}

func (l *Loop) retryDelay(failures int) time.Duration {
	delay := l.opts.MinBackoff
	for i := 1; i < failures && delay < l.opts.MaxBackoff; i++ {
		if delay > l.opts.MaxBackoff/2 {
			return l.opts.MaxBackoff
		}
		delay *= 2
	}
	return min(delay, l.opts.MaxBackoff)
}
