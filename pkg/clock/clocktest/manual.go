// Package clocktest provides Manual, a clock that moves only when a test calls
// Advance or Set. Supplying one for the clock module lets a test drive timers
// and context deadlines deterministically. The design is in
// docs/design/modules/design-clock.md.
package clocktest

import (
	"cmp"
	"slices"
	"sync"
	"time"

	"github.com/vislake/speed/pkg/clock"
)

// Manual is a clock whose reading changes only when Advance or Set is called.
// All methods are safe for concurrent use.
type Manual struct {
	mu      sync.Mutex
	now     time.Time
	nextSeq uint64
	pending []*waiter
}

// waiter is an armed timer or ticker. pending keeps waiters ordered by
// deadline, then by the sequence number of arming.
type waiter struct {
	deadline time.Time
	seq      uint64
	timer    *manualTimer
	ticker   *manualTicker
}

// New returns a Manual clock whose reading starts at start.
func New(start time.Time) *Manual {
	return &Manual{now: start}
}

// Now returns the current reading.
func (m *Manual) Now() time.Time {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.now
}

// NewTimer returns a timer that fires after d. When d is not positive, the
// timer fires at arming, sending the reading at that moment.
func (m *Manual) NewTimer(d time.Duration) clock.Timer {
	t := &manualTimer{m: m, ch: make(chan time.Time, 1)}
	m.mu.Lock()
	if d <= 0 {
		t.ch <- m.now
	} else {
		m.armTimerLocked(t, m.now.Add(d))
	}
	m.mu.Unlock()
	return t
}

// NewTicker returns a ticker that fires every d. It panics when d is not
// positive.
func (m *Manual) NewTicker(d time.Duration) clock.Ticker {
	if d <= 0 {
		panic("clocktest: non-positive interval for NewTicker")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	t := &manualTicker{m: m, ch: make(chan time.Time, 1), period: d}
	m.armTickerLocked(t, d)
	return t
}

// AfterFunc returns a timer whose C is nil and which runs f in its own
// goroutine after d. When d is not positive, f starts at arming.
func (m *Manual) AfterFunc(d time.Duration, f func()) clock.Timer {
	t := &manualTimer{m: m, f: f}
	m.mu.Lock()
	immediate := d <= 0
	if !immediate {
		m.armTimerLocked(t, m.now.Add(d))
	}
	m.mu.Unlock()
	if immediate {
		go t.f()
	}
	return t
}

// Advance moves the reading by d and fires every waiter due at the new
// reading. It never blocks on a receiver or on an AfterFunc function.
func (m *Manual) Advance(d time.Duration) {
	m.mu.Lock()
	callbacks := m.setLocked(m.now.Add(d))
	m.mu.Unlock()
	startCallbacks(callbacks)
}

// Set moves the reading to t and fires every waiter due at t. Moving the
// reading backwards fires nothing. It never blocks on a receiver or on an
// AfterFunc function.
func (m *Manual) Set(t time.Time) {
	m.mu.Lock()
	callbacks := m.setLocked(t)
	m.mu.Unlock()
	startCallbacks(callbacks)
}

// Waiters returns the number of armed timers, AfterFuncs and running tickers
// that have neither fired nor been stopped.
func (m *Manual) Waiters() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.pending)
}

// NextDeadline returns the earliest deadline among the armed waiters, and
// whether there is one.
func (m *Manual) NextDeadline() (time.Time, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.pending) == 0 {
		return time.Time{}, false
	}
	return m.pending[0].deadline, true
}

// Deadlines returns the deadline of every waiter Waiters counts, in the
// order they fire: earliest first, waiters due at the same instant in the
// order they were armed. A running ticker contributes its next period
// point. The result is a new slice the caller may change; it is empty when
// nothing is armed.
func (m *Manual) Deadlines() []time.Time {
	m.mu.Lock()
	defer m.mu.Unlock()
	deadlines := make([]time.Time, len(m.pending))
	for i, w := range m.pending {
		deadlines[i] = w.deadline
	}
	return deadlines
}

func startCallbacks(callbacks []func()) {
	for _, f := range callbacks {
		go f()
	}
}

func (m *Manual) armTimerLocked(t *manualTimer, deadline time.Time) {
	w := &waiter{deadline: deadline, seq: m.armSeqLocked(), timer: t}
	t.waiter = w
	m.armLocked(w)
}

func (m *Manual) armTickerLocked(t *manualTicker, period time.Duration) {
	w := &waiter{deadline: m.now.Add(period), seq: m.armSeqLocked(), ticker: t}
	t.waiter = w
	m.armLocked(w)
}

func (m *Manual) armSeqLocked() uint64 {
	m.nextSeq++
	return m.nextSeq
}

func (m *Manual) armLocked(w *waiter) {
	i, _ := slices.BinarySearchFunc(m.pending, w, compareWaiters)
	m.pending = slices.Insert(m.pending, i, w)
}

func (m *Manual) removeLocked(w *waiter) {
	for i, pending := range m.pending {
		if pending == w {
			m.pending = slices.Delete(m.pending, i, i+1)
			return
		}
	}
}

func compareWaiters(a, b *waiter) int {
	if c := a.deadline.Compare(b.deadline); c != 0 {
		return c
	}
	return cmp.Compare(a.seq, b.seq)
}

func (m *Manual) dueLocked(now time.Time) []*waiter {
	i := 0
	for i < len(m.pending) && !m.pending[i].deadline.After(now) {
		i++
	}
	return slices.Clone(m.pending[:i])
}

func (m *Manual) setLocked(now time.Time) []func() {
	m.now = now
	due := m.dueLocked(now)
	if len(due) == 0 {
		return nil
	}
	m.pending = slices.Delete(m.pending, 0, len(due))
	var callbacks []func()
	for _, w := range due {
		switch {
		case w.timer != nil:
			t := w.timer
			t.waiter = nil
			if t.ch == nil {
				callbacks = append(callbacks, t.f)
				continue
			}
			select {
			case t.ch <- w.deadline:
			default:
			}
		case w.ticker != nil:
			t := w.ticker
			last := w.deadline.Add((now.Sub(w.deadline) / t.period) * t.period)
			w.deadline = last.Add(t.period)
			m.armLocked(w)
			select {
			case t.ch <- last:
			default:
			}
		}
	}
	return callbacks
}

type manualTimer struct {
	m      *Manual
	ch     chan time.Time
	f      func()
	waiter *waiter
}

func (t *manualTimer) C() <-chan time.Time { return t.ch }

func (t *manualTimer) Stop() bool {
	m := t.m
	m.mu.Lock()
	defer m.mu.Unlock()
	active := t.waiter != nil
	if active {
		m.removeLocked(t.waiter)
		t.waiter = nil
	}
	pending := drain(t.ch)
	return active || pending
}

func (t *manualTimer) Reset(d time.Duration) bool {
	m := t.m
	m.mu.Lock()
	wasActive := t.waiter != nil
	if wasActive {
		m.removeLocked(t.waiter)
		t.waiter = nil
	}
	pending := drain(t.ch)
	runFunc := false
	if d <= 0 {
		if t.ch == nil {
			runFunc = true
		} else {
			t.ch <- m.now
		}
	} else {
		m.armTimerLocked(t, m.now.Add(d))
	}
	m.mu.Unlock()
	if runFunc {
		go t.f()
	}
	return wasActive || pending
}

type manualTicker struct {
	m      *Manual
	ch     chan time.Time
	period time.Duration
	waiter *waiter
}

func (t *manualTicker) C() <-chan time.Time { return t.ch }

func (t *manualTicker) Stop() {
	m := t.m
	m.mu.Lock()
	defer m.mu.Unlock()
	if t.waiter != nil {
		m.removeLocked(t.waiter)
		t.waiter = nil
	}
	drain(t.ch)
}

func (t *manualTicker) Reset(d time.Duration) {
	if d <= 0 {
		panic("clocktest: non-positive interval for NewTicker")
	}
	m := t.m
	m.mu.Lock()
	defer m.mu.Unlock()
	if t.waiter != nil {
		m.removeLocked(t.waiter)
		t.waiter = nil
	}
	drain(t.ch)
	t.period = d
	m.armTickerLocked(t, d)
}

func drain(ch chan time.Time) bool {
	if ch == nil {
		return false
	}
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

var (
	_ clock.Clock  = (*Manual)(nil)
	_ clock.Timer  = (*manualTimer)(nil)
	_ clock.Ticker = (*manualTicker)(nil)
)
