package mcp

import (
	"context"
	"encoding/json"
	"strconv"
	"sync"
	"time"

	"github.com/vislake/speed/pkg/mcp/events"
)

// fakeSource is an events.Source and events.Stream over a list of events whose
// positions are list indexes. Tests append events, withhold or release the
// Changed signal, expire positions and script the source's answers.
type fakeSource struct {
	mu sync.Mutex

	events    []events.Event
	firstKept int
	pageSize  int
	filter    func(events.Event) bool
	hold      bool
	ended     bool
	changed   chan struct{}
	endedCh   chan struct{}

	opens     int
	closes    int
	callers   []events.Caller
	arguments []json.RawMessage

	openFunc   func(context.Context, events.Caller, json.RawMessage) (events.Stream, error)
	latestFunc func(context.Context) (string, error)
	readFunc   func(context.Context, string, time.Time) (events.Page, error)
	readAfter  func()
	closeFunc  func()

	openErr, latestErr, readErr       error
	openPanic, latestPanic, readPanic any
	changedPanic, closePanic          any
	openBlock, latestBlock, readBlock bool
}

func newFakeSource(evs ...events.Event) *fakeSource {
	ended := make(chan struct{})
	close(ended)
	return &fakeSource{
		events:  append([]events.Event(nil), evs...),
		changed: make(chan struct{}),
		endedCh: ended,
	}
}

func (f *fakeSource) Open(ctx context.Context, caller events.Caller,
	arguments json.RawMessage,
) (events.Stream, error) {
	f.mu.Lock()
	f.opens++
	f.callers = append(f.callers, caller)
	f.arguments = append(f.arguments, append(json.RawMessage(nil), arguments...))
	block, panicValue, err := f.openBlock, f.openPanic, f.openErr
	fn := f.openFunc
	f.mu.Unlock()

	if block {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if panicValue != nil {
		panic(panicValue)
	}
	if err != nil {
		return nil, err
	}
	if fn != nil {
		return fn(ctx, caller, arguments)
	}
	return f, nil
}

func (f *fakeSource) Latest(ctx context.Context) (string, error) {
	f.mu.Lock()
	block, panicValue, err := f.latestBlock, f.latestPanic, f.latestErr
	fn := f.latestFunc
	f.mu.Unlock()

	if block {
		<-ctx.Done()
		return "", ctx.Err()
	}
	if panicValue != nil {
		panic(panicValue)
	}
	if err != nil {
		return "", err
	}
	if fn != nil {
		return fn(ctx)
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return strconv.Itoa(len(f.events)), nil
}

func (f *fakeSource) Read(ctx context.Context, after string,
	notBefore time.Time,
) (events.Page, error) {
	f.mu.Lock()
	block, panicValue, err := f.readBlock, f.readPanic, f.readErr
	fn, afterHook := f.readFunc, f.readAfter
	f.mu.Unlock()

	if block {
		<-ctx.Done()
		return events.Page{}, ctx.Err()
	}
	if panicValue != nil {
		panic(panicValue)
	}
	if err != nil {
		return events.Page{}, err
	}
	var page events.Page
	if fn != nil {
		page, err = fn(ctx, after, notBefore)
	} else {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return events.Page{}, ctxErr
		}
		page, err = f.defaultRead(after, notBefore)
	}
	if err != nil {
		return events.Page{}, err
	}
	if afterHook != nil {
		afterHook()
	}
	return page, nil
}

func (f *fakeSource) Changed() <-chan struct{} {
	f.mu.Lock()
	panicValue := f.changedPanic
	ended := f.ended
	changed := f.changed
	endedCh := f.endedCh
	f.mu.Unlock()
	if panicValue != nil {
		panic(panicValue)
	}
	if ended {
		return endedCh
	}
	return changed
}

func (f *fakeSource) Close() {
	f.mu.Lock()
	f.closes++
	fn, panicValue := f.closeFunc, f.closePanic
	f.mu.Unlock()
	if fn != nil {
		fn()
	}
	if panicValue != nil {
		panic(panicValue)
	}
}

func (f *fakeSource) defaultRead(after string, notBefore time.Time) (events.Page, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.readLocked(after, notBefore)
}

func (f *fakeSource) readLocked(after string, notBefore time.Time) (events.Page, error) {
	first := f.firstKept
	if first > len(f.events) {
		first = len(f.events)
	}
	start, err := strconv.Atoi(after)
	unknown := err != nil || start < first || start > len(f.events)
	if unknown {
		start = first
	}

	j := start
	if !notBefore.IsZero() {
		for j < len(f.events) && f.events[j].Time.Before(notBefore) {
			j++
		}
	}
	if unknown || j > start {
		return events.Page{Cursor: strconv.Itoa(j), Truncated: true}, nil
	}

	if start == len(f.events) {
		if f.ended {
			return events.Page{}, events.ErrEnded
		}
		return events.Page{Cursor: strconv.Itoa(start)}, nil
	}

	var out []events.Event
	pos := start
	for pos < len(f.events) {
		ev := f.events[pos]
		pos++
		if f.filter != nil && !f.filter(ev) {
			continue
		}
		ev.Cursor = strconv.Itoa(pos)
		out = append(out, ev)
		if f.pageSize > 0 && len(out) == f.pageSize {
			break
		}
	}
	more := pos < len(f.events)
	if f.ended && len(out) == 0 && !more {
		return events.Page{}, events.ErrEnded
	}
	return events.Page{Events: out, Cursor: strconv.Itoa(pos), More: more}, nil
}

func (f *fakeSource) add(evs ...events.Event) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.events = append(f.events, evs...)
	if !f.hold {
		f.signalLocked()
	}
}

func (f *fakeSource) holdSignal(on bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.hold = on
}

func (f *fakeSource) signalLocked() {
	close(f.changed)
	f.changed = make(chan struct{})
}

func (f *fakeSource) expireBefore(position int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.firstKept = position
}

func (f *fakeSource) setPageSize(n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pageSize = n
}

func (f *fakeSource) setFilter(fn func(events.Event) bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.filter = fn
}

func (f *fakeSource) setReadFunc(fn func(context.Context, string, time.Time) (events.Page, error)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.readFunc = fn
}

func (f *fakeSource) setReadAfter(fn func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.readAfter = fn
}

func (f *fakeSource) end() {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.ended {
		return
	}
	f.ended = true
	f.signalLocked()
}

func (f *fakeSource) openCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.opens
}

func (f *fakeSource) closeCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.closes
}

func (f *fakeSource) recorded() ([]events.Caller, []json.RawMessage) {
	f.mu.Lock()
	defer f.mu.Unlock()
	callers := append([]events.Caller(nil), f.callers...)
	args := make([]json.RawMessage, len(f.arguments))
	for i, arg := range f.arguments {
		args[i] = append(json.RawMessage(nil), arg...)
	}
	return callers, args
}
