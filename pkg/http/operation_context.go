package http

import (
	"context"
	nethttp "net/http"
	"sync/atomic"
)

// OperationOf returns the operation ID declared by the operation route serving the request
// ctx belongs to, and id is empty when ok is false. ok is false when ctx is not derived from
// a request handled by this module, when the request matched a plain route or no route, or
// when its operation handler has not yet written the ID; it is true for a written empty ID.
// A panic during request binding or inside the operation handler carries the ID, and a panic
// in a layer before the route does not.
func OperationOf(ctx context.Context) (id string, ok bool) {
	slot, found := ctx.Value(operationIDSlotKey{}).(*operationIDSlot)
	if !found || slot == nil {
		return "", false
	}
	return slot.read()
}

// Outcome is a summary of what a request came to by the time it is read.
type Outcome struct {
	// Problem is the Problem Fail wrote for the request; the zero value when no
	// error response was written.
	Problem Problem
	// Failed reports that Fail wrote an error response for the request.
	Failed bool
	// Panicked reports that the recovery layer handled the request as a defect.
	Panicked bool
}

// OutcomeOf returns the outcome of the request ctx belongs to so far. ok is
// false when ctx is not derived from a request handled by this module; a
// request that has not failed reads a zero Outcome. Safe for concurrent use.
func OutcomeOf(ctx context.Context) (o Outcome, ok bool) {
	slot, found := ctx.Value(outcomeSlotKey{}).(*outcomeSlot)
	if !found || slot == nil {
		return Outcome{}, false
	}
	return slot.read(), true
}

type outcomeSlotKey struct{}

type outcomeSlot struct {
	value atomic.Pointer[Outcome]
}

func (s *outcomeSlot) recordFailure(p Problem) {
	for {
		current := s.value.Load()
		next := Outcome{Problem: p, Failed: true}
		if current != nil {
			next.Panicked = current.Panicked
		}
		if s.value.CompareAndSwap(current, &next) {
			return
		}
	}
}

func (s *outcomeSlot) recordPanic() {
	for {
		current := s.value.Load()
		next := Outcome{Panicked: true}
		if current != nil {
			next = *current
			next.Panicked = true
		}
		if s.value.CompareAndSwap(current, &next) {
			return
		}
	}
}

func (s *outcomeSlot) read() Outcome {
	value := s.value.Load()
	if value == nil {
		return Outcome{}
	}
	return *value
}

func withOutcomeSlot(ctx context.Context, slot *outcomeSlot) context.Context {
	return context.WithValue(ctx, outcomeSlotKey{}, slot)
}

func withFreshOutcomeSlot(next nethttp.Handler) nethttp.Handler {
	return nethttp.HandlerFunc(func(w nethttp.ResponseWriter, r *nethttp.Request) {
		next.ServeHTTP(w, r.WithContext(withOutcomeSlot(r.Context(), new(outcomeSlot))))
	})
}

func recordOutcomeFailure(ctx context.Context, p Problem) {
	if slot, found := ctx.Value(outcomeSlotKey{}).(*outcomeSlot); found && slot != nil {
		slot.recordFailure(p)
	}
}

func recordOutcomePanic(ctx context.Context) {
	if slot, found := ctx.Value(outcomeSlotKey{}).(*outcomeSlot); found && slot != nil {
		slot.recordPanic()
	}
}

type operationIDSlotKey struct{}

type operationIDSlot struct {
	value atomic.Pointer[operationIDValue]
}

type operationIDValue struct {
	id string
}

func (s *operationIDSlot) write(id string) {
	s.value.Store(&operationIDValue{id: id})
}

func (s *operationIDSlot) read() (string, bool) {
	value := s.value.Load()
	if value == nil {
		return "", false
	}
	return value.id, true
}

func withOperationIDSlot(ctx context.Context, slot *operationIDSlot) context.Context {
	return context.WithValue(ctx, operationIDSlotKey{}, slot)
}

func withFreshOperationIDSlot(next nethttp.Handler) nethttp.Handler {
	return nethttp.HandlerFunc(func(w nethttp.ResponseWriter, r *nethttp.Request) {
		next.ServeHTTP(w, r.WithContext(withOperationIDSlot(r.Context(), new(operationIDSlot))))
	})
}

func writeOperationID(ctx context.Context, id string) {
	if slot, found := ctx.Value(operationIDSlotKey{}).(*operationIDSlot); found && slot != nil {
		slot.write(id)
	}
}
