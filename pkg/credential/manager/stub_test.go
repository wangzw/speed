package manager

import (
	"errors"
	"fmt"
	"testing"

	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/db"
	"github.com/vislake/speed/pkg/event"
)

// TestNotImplementedIsInternal checks that the placeholder error is an
// internal error: it matches no sentinel of the root package, wrapped or not.
func TestNotImplementedIsInternal(t *testing.T) {
	sentinels := map[string]error{
		"ErrNotFound":          credential.ErrNotFound,
		"ErrInvalidUse":        credential.ErrInvalidUse,
		"ErrInvalidSpec":       credential.ErrInvalidSpec,
		"ErrNameTaken":         credential.ErrNameTaken,
		"ErrUnknownKind":       credential.ErrUnknownKind,
		"ErrNotPermitted":      credential.ErrNotPermitted,
		"ErrUnavailable":       credential.ErrUnavailable,
		"ErrInUse":             credential.ErrInUse,
		"ErrQuotaExceeded":     credential.ErrQuotaExceeded,
		"ErrAccountChange":     credential.ErrAccountChange,
		"ErrUnsupported":       credential.ErrUnsupported,
		"ErrPending":           credential.ErrPending,
		"ErrAuthFailed":        credential.ErrAuthFailed,
		"ErrUpstream":          credential.ErrUpstream,
		"ErrAddressNotAllowed": credential.ErrAddressNotAllowed,
		"ErrUnknownKey":        credential.ErrUnknownKey,
		"ErrRejected":          credential.ErrRejected,
		"ErrBadParams":         credential.ErrBadParams,
	}
	wrapped := fmt.Errorf("create: %w", errNotImplemented)
	for name, sentinel := range sentinels {
		if errors.Is(errNotImplemented, sentinel) {
			t.Errorf("errNotImplemented matches %s", name)
		}
		if errors.Is(wrapped, sentinel) {
			t.Errorf("a wrapped errNotImplemented matches %s", name)
		}
	}
	if !errors.Is(wrapped, errNotImplemented) {
		t.Error("a wrapped errNotImplemented no longer matches itself")
	}
}

// subscriptionBus is an event bus that records what is subscribed on it.
type subscriptionBus struct {
	event.Bus
	subscribed []string
}

func (b *subscriptionBus) Subscribe(eventType, name string, _ event.Handler) {
	b.subscribed = append(b.subscribed, eventType+"/"+name)
}

// TestSubscribeMembersSubscribesToNothing checks the placeholder: it answers
// nil and registers no handler on the bus.
func TestSubscribeMembersSubscribesToNothing(t *testing.T) {
	m, err := newManager(deps{Dialect: db.SQLite})
	if err != nil {
		t.Fatalf("newManager: %v", err)
	}
	bus := &subscriptionBus{}
	if err := m.subscribeMembers(bus); err != nil {
		t.Errorf("subscribeMembers = %v, want nil", err)
	}
	if len(bus.subscribed) != 0 {
		t.Errorf("subscribeMembers subscribed %v, want nothing", bus.subscribed)
	}
}
