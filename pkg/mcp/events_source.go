package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/vislake/speed/pkg/clock"
	"github.com/vislake/speed/pkg/mcp/events"
)

const (
	eventSourceCallLimit = 30 * time.Second
	maxEventCursorBytes  = 4096
)

var (
	errSourceNotOpen  = errors.New("mcp: the event source is not open")
	errSourceNoStream = errors.New("mcp: the event source opened no stream")
	errSourceCursor   = errors.New("mcp: the event source returned an invalid cursor")
	errSourcePage     = errors.New("mcp: the event source returned an invalid page")
)

// result is one call's answer or its error.
type result[T any] struct {
	value T
	err   error
}

type clockContextKey struct{}

func withClock(ctx context.Context, c clock.Clock) context.Context {
	if c == nil {
		c = clock.Real()
	}
	return context.WithValue(ctx, clockContextKey{}, c)
}

func clockFromContext(ctx context.Context) clock.Clock {
	if c, ok := ctx.Value(clockContextKey{}).(clock.Clock); ok && c != nil {
		return c
	}
	return clock.Real()
}

type supervisedDeadlineKey struct{}

// supervisedDeadline is the deadline supervise computed for its call on the
// call's clock. It travels as a context value so callers that re-apply the
// deadline elsewhere (the guard's replay) have the instant without reading it
// from Deadline, which reports only the parent's real deadline.
type supervisedDeadline struct {
	clock    clock.Clock
	deadline time.Time
}

func withSupervisedDeadline(ctx context.Context, c clock.Clock, deadline time.Time) context.Context {
	return context.WithValue(ctx, supervisedDeadlineKey{}, supervisedDeadline{clock: c, deadline: deadline})
}

func supervisedDeadlineFromContext(ctx context.Context) (time.Time, clock.Clock, bool) {
	d, ok := ctx.Value(supervisedDeadlineKey{}).(supervisedDeadline)
	if !ok || d.clock == nil {
		return time.Time{}, nil, false
	}
	return d.deadline, d.clock, true
}

// supervise runs call in a goroutine of its own. Its answer is what call returned, or an
// error once ctx or the limit (0 is none) has ended it; a panic is an error. returned
// closes when call has returned, which may be later. Guard runs go through it too.
// The limit is measured on the clock ctx carries.
func supervise[T any](ctx context.Context, limit time.Duration, logger *slog.Logger,
	call func(context.Context) (T, error),
) (answer <-chan result[T], returned <-chan struct{}) {
	return superviseAfter(ctx, nil, limit, logger, nil, call)
}

// superviseAfter is supervise for a call queued behind prev. The limit starts
// after prev closes, and a cancelled call still waits for prev before returned
// closes. An error answer carries partial() when partial is not nil.
func superviseAfter[T any](ctx context.Context, prev <-chan struct{}, limit time.Duration,
	logger *slog.Logger, partial func() T, call func(context.Context) (T, error),
) (answer <-chan result[T], returned <-chan struct{}) {
	if logger == nil {
		logger = slog.Default()
	}
	answerCh := make(chan result[T], 1)
	returnedCh := make(chan struct{})
	done := make(chan struct{})
	ready := make(chan context.Context, 1)
	watcherDone := make(chan struct{})
	var delivered atomic.Bool
	var cancel context.CancelFunc
	deliver := func(r result[T]) {
		if delivered.CompareAndSwap(false, true) {
			answerCh <- r
		}
	}
	errorResult := func(err error) result[T] {
		var res result[T]
		res.err = err
		if partial != nil {
			res.value = partial()
		}
		return res
	}

	go func() {
		defer close(watcherDone)
		var callCtx context.Context
		select {
		case <-done:
			return
		case <-ctx.Done():
			deliver(errorResult(ctx.Err()))
			return
		case callCtx = <-ready:
		}
		select {
		case <-done:
			return
		case <-callCtx.Done():
		}
		deliver(errorResult(callCtx.Err()))
	}()

	go func() {
		var res result[T]
		finished := false
		defer func() {
			if !finished {
				res = errorResult(errors.New("mcp: a supervised call ended its goroutine without returning"))
			}
			close(done)
			deliver(res)
			if cancel != nil {
				cancel()
			}
			<-watcherDone
			close(returnedCh)
		}()
		if prev != nil {
			select {
			case <-prev:
			case <-ctx.Done():
				<-prev
			}
		}
		if err := ctx.Err(); err != nil {
			res = errorResult(err)
			finished = true
			return
		}
		callCtx := ctx
		if limit > 0 {
			c := clockFromContext(ctx)
			deadline := c.Now().Add(limit)
			callCtx, cancel = clock.WithDeadline(ctx, c, deadline)
			callCtx = withSupervisedDeadline(callCtx, c, deadline)
		}
		func() {
			defer func() {
				if recovered := recover(); recovered != nil {
					logger.Error("mcp: a supervised call panicked",
						slog.Any("panic", recovered),
						slog.String("stack", string(debug.Stack())))
					res = errorResult(fmt.Errorf("mcp: a supervised call panicked: %v", recovered))
					finished = true
				}
			}()
			ready <- callCtx
			if err := callCtx.Err(); err != nil {
				res.err = err
				finished = true
				return
			}
			res.value, res.err = call(callCtx)
			finished = true
		}()
	}()

	return answerCh, returnedCh
}

// sourceCalls makes the calls into one source. The next one starts when idle is closed.
type sourceCalls struct {
	source events.Source
	logger *slog.Logger

	mu        sync.Mutex
	tail      <-chan struct{} // closes when the latest call has returned
	stream    events.Stream
	closeOnce sync.Once
	closeDone chan struct{}
}

type sourcePage struct {
	events.Page
	changed <-chan struct{} // taken before the page was read
	recheck <-chan struct{} // taken before the page was read when the stream implements events.Rechecker
}

func newSourceCalls(source events.Source, logger *slog.Logger) *sourceCalls {
	if logger == nil {
		logger = slog.Default()
	}
	idle := make(chan struct{})
	close(idle)
	return &sourceCalls{
		source:    source,
		logger:    logger,
		tail:      idle,
		closeDone: make(chan struct{}),
	}
}

func (c *sourceCalls) open(ctx context.Context, caller events.Caller,
	arguments json.RawMessage,
) <-chan result[struct{}] {
	c.mu.Lock()
	prev := c.tail
	answer, returned := superviseAfter(ctx, prev, 0, c.logger, nil,
		func(callCtx context.Context) (struct{}, error) {
			stream, err := c.source.Open(callCtx, caller, arguments)
			if err != nil {
				return struct{}{}, err
			}
			if err := callCtx.Err(); err != nil {
				if stream != nil {
					closeEventStream(stream, c.logger)
				}
				return struct{}{}, err
			}
			if stream == nil {
				return struct{}{}, errSourceNoStream
			}
			c.mu.Lock()
			c.stream = stream
			c.mu.Unlock()
			return struct{}{}, nil
		})
	c.tail = returned
	c.mu.Unlock()
	return answer
}

func (c *sourceCalls) latest(ctx context.Context) <-chan result[string] {
	c.mu.Lock()
	prev := c.tail
	answer, returned := superviseAfter(ctx, prev, eventSourceCallLimit, c.logger, nil,
		func(callCtx context.Context) (string, error) {
			stream := c.opened()
			if stream == nil {
				return "", errSourceNotOpen
			}
			cursor, err := stream.Latest(callCtx)
			if err != nil {
				return "", err
			}
			if err := checkEventCursor(cursor); err != nil {
				return "", err
			}
			return cursor, nil
		})
	c.tail = returned
	c.mu.Unlock()
	return answer
}

func (c *sourceCalls) read(ctx context.Context, after string,
	notBefore time.Time,
) <-chan result[sourcePage] {
	c.mu.Lock()
	prev := c.tail
	var fetched atomic.Pointer[sourcePage]
	partial := func() sourcePage {
		if page := fetched.Load(); page != nil {
			return *page
		}
		return sourcePage{}
	}
	answer, returned := superviseAfter(ctx, prev, eventSourceCallLimit, c.logger, partial,
		func(callCtx context.Context) (sourcePage, error) {
			stream := c.opened()
			if stream == nil {
				return sourcePage{}, errSourceNotOpen
			}
			changed := stream.Changed()
			var recheck <-chan struct{}
			if rechecker, ok := stream.(events.Rechecker); ok {
				recheck = rechecker.Recheck()
			}
			carried := sourcePage{changed: changed, recheck: recheck}
			fetched.Store(&carried)
			page, err := stream.Read(callCtx, after, notBefore)
			if err != nil {
				return carried, err
			}
			if err := checkSourcePage(page, after); err != nil {
				return carried, err
			}
			return sourcePage{Page: page, changed: changed, recheck: recheck}, nil
		})
	c.tail = returned
	c.mu.Unlock()
	return answer
}

// written queues the report of the events written in one page; the next Read
// and Close wait for it to return.
func (c *sourceCalls) written(ctx context.Context, written []events.Event) {
	if len(written) == 0 {
		return
	}
	c.mu.Lock()
	reporter, ok := c.stream.(events.WriteReporter)
	if !ok {
		c.mu.Unlock()
		return
	}
	prev := c.tail
	_, returned := superviseAfter(ctx, prev, eventSourceCallLimit, c.logger, nil,
		func(callCtx context.Context) (struct{}, error) {
			reporter.Written(callCtx, written)
			return struct{}{}, nil
		})
	c.tail = returned
	c.mu.Unlock()
}

// idle reports when the running call has returned; a call past its limit still runs.
func (c *sourceCalls) idle() <-chan struct{} {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.tail
}

// close waits for the running call, then closes an opened stream.
func (c *sourceCalls) close() {
	c.closeOnce.Do(func() {
		defer close(c.closeDone)
		<-c.idle()
		c.mu.Lock()
		stream := c.stream
		c.stream = nil
		c.mu.Unlock()
		if stream != nil {
			closeEventStream(stream, c.logger)
		}
	})
	<-c.closeDone
}

func (c *sourceCalls) opened() events.Stream {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.stream
}

func (c *sourceCalls) reportsWrites() bool {
	_, ok := c.opened().(events.WriteReporter)
	return ok
}

func closeEventStream(stream events.Stream, logger *slog.Logger) {
	defer func() {
		if recovered := recover(); recovered != nil {
			logger.Error("mcp: closing an event source panicked",
				slog.Any("panic", recovered),
				slog.String("stack", string(debug.Stack())))
		}
	}()
	stream.Close()
}

func checkEventCursor(cursor string) error {
	switch {
	case cursor == "":
		return fmt.Errorf("%w: it is empty", errSourceCursor)
	case len(cursor) > maxEventCursorBytes:
		return fmt.Errorf("%w: it is longer than %d bytes", errSourceCursor, maxEventCursorBytes)
	case !utf8.ValidString(cursor):
		return fmt.Errorf("%w: it is not valid UTF-8", errSourceCursor)
	}
	return nil
}

func checkSourcePage(page events.Page, after string) error {
	if err := checkEventCursor(page.Cursor); err != nil {
		return err
	}
	for _, event := range page.Events {
		if err := checkEventCursor(event.Cursor); err != nil {
			return err
		}
	}
	if page.Truncated && len(page.Events) > 0 {
		return fmt.Errorf("%w: a truncated page carries events", errSourcePage)
	}
	if (page.Truncated || page.More) && page.Cursor == after {
		return fmt.Errorf("%w: it asks to be read again without moving the position", errSourcePage)
	}
	return nil
}
