package personal

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/event"
	"github.com/vislake/speed/pkg/tenant"
)

type recordingBus struct {
	mu       sync.Mutex
	handlers map[string]event.Handler
}

func newRecordingBus() *recordingBus {
	return &recordingBus{handlers: make(map[string]event.Handler)}
}

func (*recordingBus) Publish(context.Context, event.Event) error { return nil }

func (b *recordingBus) Subscribe(eventType string, name string, h event.Handler) {
	if name == "" {
		panic("a subscription without a name")
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.handlers[eventType] = h
}

func (b *recordingBus) deliver(t *testing.T, evt event.Event) error {
	t.Helper()
	return b.deliverWithin(context.Background(), t, evt)
}

func (b *recordingBus) deliverWithin(ctx context.Context, t *testing.T, evt event.Event) error {
	t.Helper()
	b.mu.Lock()
	h, ok := b.handlers[evt.Type]
	b.mu.Unlock()
	if !ok {
		t.Fatalf("nothing is subscribed to %s", evt.Type)
	}
	return h(ctx, evt)
}

func (b *recordingBus) subscribed(eventType string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	_, ok := b.handlers[eventType]
	return ok
}

// The module subscribes both account events.
func TestTheModuleSubscribesTheAccountEvents(t *testing.T) {
	p, _, _, _, _ := unitProduct()
	bus := newRecordingBus()
	p.bus = bus
	p.subscribe()
	for _, eventType := range []string{authn.EventAccountStatusChanged, authn.EventAccountDeleted} {
		if !bus.subscribed(eventType) {
			t.Errorf("the module does not subscribe %s", eventType)
		}
	}
}

// A deletion event finishes the cleanup the synchronous hook did not.
func TestADeletedEventFinishesTheCleanup(t *testing.T) {
	p, roster, memberships, manager, auditor := seededPersonal(t)
	p.bus = newRecordingBus()
	p.subscribe()
	id := TenantID(unitAccount)

	if err := p.bus.(*recordingBus).deliver(t, event.Event{
		ID:      "evt-deleted",
		Type:    authn.EventAccountDeleted,
		Payload: authn.AccountDeleted{AccountID: unitAccount.String()},
	}); err != nil {
		t.Fatalf("the account-deleted event: %v", err)
	}
	if got := roster.rows[id].Status; got != tenant.StatusDeleted {
		t.Errorf("the tenant is %v after the event, want deleted", got)
	}
	if held := memberships.rows[unitAccount]; len(held) != 0 {
		t.Errorf("the account's membership survived the event: %v", held)
	}
	if held := manager.bindings[string(id)]; len(held) != 0 {
		t.Errorf("the tenant's bindings survived the event: %v", held)
	}
	if rows := entriesOfAction(auditor.rows(), personalDeleteAction); len(rows) != 1 {
		t.Errorf("the event wrote %d deletion audit row(s), want one", len(rows))
	}
}

// A deletion event whose context a stop cancelled logs the failed audit row at
// Debug and still returns the error, while a deadline, a failing audit and a
// cancellation error under a live context are still logged at Error.
func TestACancelledDeletedEventLogsItsAuditFailureAtDebug(t *testing.T) {
	check := func(ctx context.Context, fail error, level string) {
		t.Helper()
		p, roster, _, _, auditor := seededPersonal(t)
		auditor.err = fail
		var logs strings.Builder
		p.logger = slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
		p.bus = newRecordingBus()
		p.subscribe()
		err := p.bus.(*recordingBus).deliverWithin(ctx, t, event.Event{
			ID:      "evt-deleted",
			Type:    authn.EventAccountDeleted,
			Payload: authn.AccountDeleted{AccountID: unitAccount.String()},
		})
		if !errors.Is(err, cmp.Or(fail, ctx.Err())) {
			t.Errorf("the event returned %v, want the audit's error", err)
		}
		if got := roster.rows[TenantID(unitAccount)].Status; got == tenant.StatusDeleted {
			t.Errorf("the tenant was tombstoned although its audit row was not written")
		}
		if out := logs.String(); strings.Count(out, "\n") != 1 || !strings.Contains(out, "level="+level) {
			t.Errorf("with %v and %v the log is not one %s record:\n%s", ctx.Err(), fail, level, out)
		}
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	expired, stop := context.WithDeadline(context.Background(), time.Unix(0, 0))
	defer stop()
	check(cancelled, nil, "DEBUG")
	check(expired, nil, "ERROR")
	check(context.Background(), errors.New("the audit is down"), "ERROR")
	check(context.Background(), fmt.Errorf("an audit call: %w", context.Canceled), "ERROR")
}

// A status event acts on the account's current state, not the payload's target.
func TestAStatusEventUsesTheAccountsCurrentState(t *testing.T) {
	statusEvent := func(to string) event.Event {
		return event.Event{
			ID:      "evt-status-" + to,
			Type:    authn.EventAccountStatusChanged,
			Payload: authn.AccountStatusChanged{AccountID: unitAccount.String(), From: "active", To: to},
		}
	}

	t.Run("a stale disable leaves an active account's tenant active", func(t *testing.T) {
		p, roster, _, _, _ := seededPersonal(t)
		p.accounts = &fakeAccounts{status: authn.StatusActive}
		p.bus = newRecordingBus()
		p.subscribe()
		if err := p.bus.(*recordingBus).deliver(t, statusEvent(authn.StatusDisabled.String())); err != nil {
			t.Fatalf("the stale status event: %v", err)
		}
		if got := roster.rows[TenantID(unitAccount)].Status; got != tenant.StatusActive {
			t.Errorf("the tenant is %v, want active", got)
		}
	})

	t.Run("a current disable disables the tenant", func(t *testing.T) {
		p, roster, _, _, _ := seededPersonal(t)
		p.accounts = &fakeAccounts{status: authn.StatusDisabled}
		p.bus = newRecordingBus()
		p.subscribe()
		if err := p.bus.(*recordingBus).deliver(t, statusEvent(authn.StatusActive.String())); err != nil {
			t.Fatalf("the status event: %v", err)
		}
		if got := roster.rows[TenantID(unitAccount)].Status; got != tenant.StatusDisabled {
			t.Errorf("the tenant is %v, want disabled", got)
		}
	})
}

// One event delivered twice is acted on once.
func TestARepeatedEventIsHandledOnce(t *testing.T) {
	p, _, _, _, _ := seededPersonal(t)
	reader := &fakeAccounts{status: authn.StatusActive}
	p.accounts = reader
	p.bus = newRecordingBus()
	p.subscribe()

	evt := event.Event{
		ID:      "evt-repeated",
		Type:    authn.EventAccountStatusChanged,
		Payload: authn.AccountStatusChanged{AccountID: unitAccount.String(), To: authn.StatusActive.String()},
	}
	for range 2 {
		if err := p.bus.(*recordingBus).deliver(t, evt); err != nil {
			t.Fatalf("the repeated status event: %v", err)
		}
	}
	if reader.reads != 1 {
		t.Errorf("one event delivered twice read the account %d time(s), want once", reader.reads)
	}
}
