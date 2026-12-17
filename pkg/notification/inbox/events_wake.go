package inbox

import (
	"sync"
	"time"
)

type wakerKey struct {
	tenantID  string
	recipient string
}

// wakers holds this replica's open event subscriptions, grouped by tenant and
// recipient. The zero value is ready for use, and every method is safe for
// concurrent use.
type wakers struct {
	mu     sync.Mutex
	byPair map[wakerKey]map[*waker]struct{}
}

// waker wakes one open subscription. A wake closes the current channel and
// installs a fresh one, so a subscriber that takes the channel before reading
// still receives a wake that arrives before it waits. Safe for concurrent use.
type waker struct {
	registry *wakers
	key      wakerKey

	// Guarded by registry.mu.
	ch     chan struct{}
	timer  *time.Timer
	due    time.Time
	gen    uint64
	closed bool
}

func (w *wakers) open(tenantID, recipient string) *waker {
	w.mu.Lock()
	defer w.mu.Unlock()
	key := wakerKey{tenantID: tenantID, recipient: recipient}
	k := &waker{registry: w, key: key, ch: make(chan struct{})}
	if w.byPair == nil {
		w.byPair = make(map[wakerKey]map[*waker]struct{})
	}
	group := w.byPair[key]
	if group == nil {
		group = make(map[*waker]struct{})
		w.byPair[key] = group
	}
	group[k] = struct{}{}
	return k
}

func (w *wakers) wakeAfter(tenantID, recipient string, d time.Duration) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for k := range w.byPair[wakerKey{tenantID: tenantID, recipient: recipient}] {
		k.wakeAfterLocked(d)
	}
}

func (k *waker) changed() <-chan struct{} {
	k.registry.mu.Lock()
	defer k.registry.mu.Unlock()
	return k.ch
}

func (k *waker) wakeAfter(d time.Duration) {
	k.registry.mu.Lock()
	defer k.registry.mu.Unlock()
	k.wakeAfterLocked(d)
}

func (k *waker) close() {
	k.registry.mu.Lock()
	defer k.registry.mu.Unlock()
	if k.closed {
		return
	}
	k.closed = true
	k.resetTimerLocked()
	delete(k.registry.byPair[k.key], k)
	if len(k.registry.byPair[k.key]) == 0 {
		delete(k.registry.byPair, k.key)
	}
}

func (k *waker) wakeAfterLocked(d time.Duration) {
	if k.closed {
		return
	}
	if d <= 0 {
		k.resetTimerLocked()
		k.fireLocked()
		return
	}
	due := time.Now().Add(d)
	if k.timer != nil && !due.Before(k.due) {
		return
	}
	k.resetTimerLocked()
	k.due = due
	gen := k.gen
	k.timer = time.AfterFunc(d, func() { k.timerFired(gen) })
}

func (k *waker) timerFired(gen uint64) {
	k.registry.mu.Lock()
	defer k.registry.mu.Unlock()
	if k.closed || k.gen != gen || k.timer == nil {
		return
	}
	k.timer = nil
	k.due = time.Time{}
	k.fireLocked()
}

func (k *waker) resetTimerLocked() {
	k.gen++
	if k.timer != nil {
		k.timer.Stop()
		k.timer = nil
	}
	k.due = time.Time{}
}

func (k *waker) fireLocked() {
	close(k.ch)
	k.ch = make(chan struct{})
}
