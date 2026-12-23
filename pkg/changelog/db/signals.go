package db

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"sync"
	"time"
)

const watchInitialDelay = 5 * time.Millisecond

var closedSignal = func() chan struct{} {
	ch := make(chan struct{})
	close(ch)
	return ch
}()

// signaler holds the channel each stream currently hands out. Closing a channel
// removes it, so the next Changed call creates a fresh one.
type signaler struct {
	mu       sync.Mutex
	channels map[string]chan struct{}
}

func newSignaler() *signaler {
	return &signaler{channels: make(map[string]chan struct{})}
}

func (s *signaler) changed(stream string) <-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ch, ok := s.channels[stream]; ok {
		return ch
	}
	ch := make(chan struct{})
	s.channels[stream] = ch
	return ch
}

func (s *signaler) fire(stream string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ch, ok := s.channels[stream]; ok {
		close(ch)
		delete(s.channels, stream)
	}
}

func (s *signaler) fireAll() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for stream, ch := range s.channels {
		close(ch)
		delete(s.channels, stream)
	}
}

// pendingWatch is one stream's pending wake for one appending transaction,
// waiting for the committed counter to reach its position.
type pendingWatch struct {
	stream   string
	owner    any
	position int64
	appended time.Time
	next     time.Time
	delay    time.Duration
}

// sameWatchOwner compares the transaction identity an append was queued under:
// the session's connection pool. Items of one transaction merge only when both
// connection pools are pointers to the same value; otherwise each append leaves
// an item of its own.
func sameWatchOwner(a, b any) bool {
	if a == nil || b == nil {
		return false
	}
	av, bv := reflect.ValueOf(a), reflect.ValueOf(b)
	if av.Kind() != reflect.Pointer || bv.Kind() != reflect.Pointer || av.Type() != bv.Type() {
		return false
	}
	return av.Pointer() == bv.Pointer()
}

// watcher queues pending items for the SQLite in-process watcher without making
// the appending transaction wait. Appends to one stream merge when they share a
// pointer connection pool, keeping the lowest position and restarting the
// backoff, so a long transaction's queue grows with open transactions, not with
// appends; an append whose connection pool is not a pointer keeps an item of
// its own. One commit never waits for a later transaction.
type watcher struct {
	mu      sync.Mutex
	items   []pendingWatch
	initial time.Duration
	wake    chan struct{}
}

func newWatcher(initial time.Duration) *watcher {
	if initial <= 0 {
		initial = watchInitialDelay
	}
	return &watcher{initial: initial, wake: make(chan struct{}, 1)}
}

func (w *watcher) enqueue(stream string, pos int64, appended time.Time, owner any) {
	w.mu.Lock()
	defer w.mu.Unlock()
	found := false
	for i := range w.items {
		item := &w.items[i]
		if item.stream != stream || !sameWatchOwner(item.owner, owner) {
			continue
		}
		if pos < item.position {
			item.position = pos
		}
		item.appended = appended
		item.next = appended
		item.delay = w.initial
		found = true
		break
	}
	if !found {
		w.items = append(w.items, pendingWatch{
			stream:   stream,
			owner:    owner,
			position: pos,
			appended: appended,
			next:     appended,
			delay:    w.initial,
		})
	}
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

func (w *watcher) takeDue(now time.Time) (due []pendingWatch, wait time.Duration, hasFuture bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	var earliest time.Time
	for _, item := range w.items {
		if !item.next.After(now) {
			due = append(due, item)
			continue
		}
		if !hasFuture || item.next.Before(earliest) {
			earliest = item.next
			hasFuture = true
		}
	}
	if !hasFuture {
		return due, 0, false
	}
	return due, earliest.Sub(now), true
}

// settleStream settles every pending item of a stream against one counter read:
// an item the read reached is dropped whether or not it was due, a due item the
// read did not reach is rescheduled, and an item not yet due is left untouched.
func (w *watcher) settleStream(stream string, last int64, readErr bool, now time.Time, poll time.Duration) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	fired := false
	kept := w.items[:0]
	for _, item := range w.items {
		if item.stream != stream {
			kept = append(kept, item)
			continue
		}
		if !readErr && last >= item.position {
			fired = true
			continue
		}
		if item.next.After(now) {
			kept = append(kept, item)
			continue
		}
		if next, keep := rescheduleWatch(item, now, poll); keep {
			kept = append(kept, next)
		}
	}
	w.items = kept
	return fired
}

func (r *store) watchLoop(ctx context.Context) {
	w := r.watch
	timer := time.NewTimer(time.Hour)
	if !timer.Stop() {
		<-timer.C
	}
	defer timer.Stop()
	for {
		if ctx.Err() != nil {
			return
		}
		due, wait, hasFuture := w.takeDue(time.Now())
		if len(due) > 0 {
			r.watchDue(ctx, due)
			continue
		}
		if !hasFuture {
			select {
			case <-ctx.Done():
				return
			case <-w.wake:
			}
			continue
		}
		if wait <= 0 {
			continue
		}
		timer.Reset(wait)
		select {
		case <-ctx.Done():
			stopTimer(timer)
			return
		case <-w.wake:
			stopTimer(timer)
		case <-timer.C:
		}
	}
}

func stopTimer(timer *time.Timer) {
	if !timer.Stop() {
		select {
		case <-timer.C:
		default:
		}
	}
}

func (r *store) watchDue(ctx context.Context, due []pendingWatch) {
	poll := r.set.pollInterval
	seen := make(map[string]bool)
	streams := make([]string, 0, len(due))
	for _, item := range due {
		if !seen[item.stream] {
			seen[item.stream] = true
			streams = append(streams, item.stream)
		}
	}
	for _, stream := range streams {
		if ctx.Err() != nil {
			return
		}
		last, err := r.committedLast(ctx, stream)
		if ctx.Err() != nil {
			return
		}
		now := time.Now()
		if err != nil {
			r.logger.Warn("changelog.db: reading a stream's counter after an append failed; the poll "+
				"wakes readers at its next interval", "stream", stream, "error", err)
			r.watch.settleStream(stream, 0, true, now, poll)
			continue
		}
		if r.watch.settleStream(stream, last, false, now, poll) {
			r.sig.fire(stream)
		}
	}
}

func rescheduleWatch(item pendingWatch, now time.Time, poll time.Duration) (pendingWatch, bool) {
	deadline := item.appended.Add(poll)
	if !now.Before(deadline) {
		return pendingWatch{}, false
	}
	item.next = now.Add(item.delay)
	if item.next.After(deadline) {
		item.next = deadline
	}
	item.delay = min(item.delay*2, poll)
	return item, true
}

func (r *store) readCounters(ctx context.Context) (map[string]int64, error) {
	qctx, cancel := context.WithTimeout(ctx, statementTimeout)
	defer cancel()
	rows, err := r.handle.WithContext(qctx).Raw(r.sql.counters).Rows()
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := make(map[string]int64)
	for rows.Next() {
		var (
			stream string
			last   int64
		)
		if err := rows.Scan(&stream, &last); err != nil {
			return nil, err
		}
		out[stream] = last
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (r *store) committedLast(ctx context.Context, stream string) (int64, error) {
	qctx, cancel := context.WithTimeout(ctx, statementTimeout)
	defer cancel()
	var last int64
	err := r.handle.WithContext(qctx).Raw(r.sql.latest, stream).Row().Scan(&last)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return last, err
}

func (r *store) pollLoop(ctx context.Context, previous map[string]int64) {
	ticker := time.NewTicker(r.set.pollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		current, err := r.readCounters(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			r.logger.Warn("changelog.db: reading the stream counters failed; the poll retries at the next "+
				"interval", "error", err)
			continue
		}
		for stream, last := range current {
			if prev, ok := previous[stream]; !ok || prev != last {
				r.sig.fire(stream)
			}
		}
		previous = current
	}
}
