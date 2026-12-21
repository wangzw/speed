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
