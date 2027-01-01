package sqlite

import (
	"context"
	"slices"
	"sync"
	"time"
)

// writeGate lets the writers on one database through one at a time, in the
// order they entered. The order is kept by waiters: neither sync.Mutex nor a
// channel wakes the goroutines waiting on it in the order they arrived.
type writeGate struct {
	mu      sync.Mutex
	held    bool
	waiters []*gateWaiter
	// refs counts the connections registered on the gate; writeGates guards it.
	refs int
}

type gateWaiter struct {
	granted chan struct{}
	// handed is set under mu as granted is closed.
	handed bool
}

// enter takes the gate at once when it is free, reporting true, and otherwise
// queues a waiter behind the ones already waiting.
func (g *writeGate) enter() (*gateWaiter, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.held && len(g.waiters) == 0 {
		g.held = true
		return nil, true
	}
	w := &gateWaiter{granted: make(chan struct{})}
	g.waiters = append(g.waiters, w)
	return w, false
}

// wait waits until w is handed the gate, ctx ends or bound passes; a bound that
// is not positive does not block. It reports whether w holds the gate, or the
// context's error once ctx ended.
//
// A hand-over can coincide with the end of ctx or of bound, so the outcome is
// settled under mu by handed, not by the case select took: a waiter handed the
// gate as its context ended passes it on at once, so the gate is never held by
// nobody, and one handed the gate as its bound passed keeps it.
func (g *writeGate) wait(ctx context.Context, w *gateWaiter, bound time.Duration) (bool, error) {
	if bound > 0 {
		timer := time.NewTimer(bound)
		defer timer.Stop()
		select {
		case <-w.granted:
			return true, nil
		case <-ctx.Done():
		case <-timer.C:
		}
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	err := ctx.Err()
	if w.handed && err == nil {
		return true, nil
	}
	g.abandon(w)
	return false, err
}

// leave gives up w's place, passing the gate on when w was already handed it.
func (g *writeGate) leave(w *gateWaiter) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.abandon(w)
}

func (g *writeGate) abandon(w *gateWaiter) {
	if w.handed {
		g.handOn()
		return
	}
	if i := slices.Index(g.waiters, w); i >= 0 {
		g.waiters = slices.Delete(g.waiters, i, i+1)
	}
}

// release lets the first waiter through, or frees the gate when nobody waits.
func (g *writeGate) release() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.handOn()
}

// handOn hands the gate straight to the first waiter, so a writer entering
// later cannot take it first. mu must be held.
func (g *writeGate) handOn() {
	if len(g.waiters) == 0 {
		g.held = false
		return
	}
	next := g.waiters[0]
	g.waiters = slices.Delete(g.waiters, 0, 1)
	next.handed = true
	close(next.granted)
}

var writeGates = struct {
	sync.Mutex
	byKey map[string]*writeGate
}{byKey: make(map[string]*writeGate)}

// holdWriteGate returns the gate of the database key names, counting one more
// connection on it.
func holdWriteGate(key string) *writeGate {
	writeGates.Lock()
	defer writeGates.Unlock()
	g, ok := writeGates.byKey[key]
	if !ok {
		g = &writeGate{}
		writeGates.byKey[key] = g
	}
	g.refs++
	return g
}

// dropWriteGate counts one connection less on g, forgetting it with the last.
func dropWriteGate(key string, g *writeGate) {
	writeGates.Lock()
	defer writeGates.Unlock()
	if g.refs--; g.refs == 0 {
		delete(writeGates.byKey, key)
	}
}

// writeGateKey names the database a connection to dsn writes, and reports
// false for a connection that queues nothing: one whose locator cannot be
// read, whose database belongs to it alone, that is in shared-cache mode, or
// that cannot write. A file whose path does not resolve is named as written.
func writeGateKey(dsn string, l sqliteLocator, parsed bool) (string, bool) {
	switch {
	case !parsed, connectionScoped(dsn), l.sharedCache, l.readOnly, l.immutable:
		return "", false
	case l.vfs == memdbVFS:
		// connectionScoped has left out the memdb databases that are not shared.
		return "memdb:" + l.name, true
	}
	if resolved, err := resolveDatabasePath(l.name); err == nil {
		return "file:" + resolved, true
	}
	return "file:" + l.name, true
}
