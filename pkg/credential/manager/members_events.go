package manager

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/event"
)

// memberSubscriber is the name the module subscribes under.
const memberSubscriber = "credential.manager"

// The changes of authn.MembershipChanged the module acts on; the others are
// ignored.
const (
	memberChangeRemoved   = "removed"
	memberChangeSuspended = "suspended"
	memberChangeResumed   = "resumed"
)

// subscribeMembers subscribes to the authn events that carry what the hooks
// act on, so that a hook that did not run to the end is made up for. It
// subscribes to nothing without a bus. An event is a hint: every handler acts
// on the state it reads now, and handling the same event twice is the same as
// handling it once. A handler that fails logs a Warn, a Debug once the delivery
// context is canceled, and returns the error; the bus does not redeliver, and
// the periodic reconciliation makes up for it.
func (m *manager) subscribeMembers(bus event.Bus) error {
	if bus == nil {
		return nil
	}
	bus.Subscribe(authn.EventMembershipChanged, memberSubscriber, m.memberHandler(m.onMembershipChanged))
	bus.Subscribe(authn.EventAccountStatusChanged, memberSubscriber, m.memberHandler(m.onAccountStatusChanged))
	bus.Subscribe(authn.EventAccountDeleted, memberSubscriber, m.memberHandler(m.onAccountDeleted))
	return nil
}

// memberHandler logs the error handle returns at the level stopLevel gives a
// Warn and returns it.
func (m *manager) memberHandler(handle event.Handler) event.Handler {
	return func(ctx context.Context, evt event.Event) error {
		err := handle(ctx, evt)
		if err != nil {
			m.logger.Log(ctx, stopLevel(ctx, slog.LevelWarn), "credential.manager: an authn event could not be handled",
				slog.String("event", evt.Type), slog.String("tenant_id", evt.TenantID),
				slog.String("cause", err.Error()))
		}
		return err
	}
}

// memberReadEvent decodes the payload of evt into payload and parses the
// account that accountOf reads from it. An event that cannot be read is logged
// and reported false; no retry would read it either.
func (m *manager) memberReadEvent(
	evt event.Event, payload any, accountOf func() string,
) (authn.AccountID, bool) {
	if err := event.DecodePayload(evt.Payload, payload); err != nil {
		m.logger.Warn("credential.manager: an authn event could not be read",
			slog.String("event", evt.Type), slog.String("cause", err.Error()))
		return "", false
	}
	id, err := authn.ParseAccountID(accountOf())
	if err != nil {
		m.logger.Warn("credential.manager: an authn event names an identifier that is not an account",
			slog.String("event", evt.Type))
		return "", false
	}
	return id, true
}

func (m *manager) onMembershipChanged(ctx context.Context, evt event.Event) error {
	var payload authn.MembershipChanged
	id, ok := m.memberReadEvent(evt, &payload, func() string { return payload.AccountID })
	if !ok || id.IsStatic() {
		return nil
	}
	switch payload.Change {
	case memberChangeRemoved:
		return m.memberOnRemoved(ctx, evt.TenantID, id)
	case memberChangeSuspended, memberChangeResumed:
		return m.memberOnSuspension(ctx, evt.TenantID, id, payload.Change == memberChangeSuspended)
	}
	return nil
}

// memberOnRemoved purges what id owns in tenantID unless the membership is
// back, suspended or not. The tenant is read from the roster table first: the
// replica's own view of the roster may predate the tenant's deletion, which is
// written in the same transaction as the removal of its memberships. Without
// authn.Memberships the event is the notice and the purge follows it.
func (m *manager) memberOnRemoved(ctx context.Context, tenantID string, id authn.AccountID) error {
	if _, live, err := m.memberEnterTenant(ctx, tenantID); err != nil || !live {
		return err
	}
	if m.memberships != nil {
		_, held, err := m.memberships.Membership(ctx, tenantID, id)
		if err != nil {
			return fmt.Errorf("credential.manager: reading the membership of %q in tenant %q: %w", id, tenantID, err)
		}
		if held {
			return nil
		}
	}
	return m.memberPurge(ctx, tenantID, id)
}

// memberOnSuspension sets membership_suspended on what id owns in tenantID. With
// authn.Memberships the membership read now decides, whatever the event said,
// and no membership leaves the credentials alone, as that is the removal's
// business; without it suspended, the event's own state, decides.
func (m *manager) memberOnSuspension(ctx context.Context, tenantID string, id authn.AccountID, suspended bool) error {
	if m.memberships != nil {
		held, found, err := m.memberships.Membership(ctx, tenantID, id)
		if err != nil {
			return fmt.Errorf("credential.manager: reading the membership of %q in tenant %q: %w", id, tenantID, err)
		}
		if !found {
			return nil
		}
		suspended = !held.Active
	}
	_, err := m.memberMark(ctx, tenantID, id, memberMarks{membershipSuspended: &suspended})
	return err
}

// onAccountStatusChanged follows the status the account has now. An account the
// account module no longer finds has been deleted. Without authn.Accounts the
// status the event names decides.
func (m *manager) onAccountStatusChanged(ctx context.Context, evt event.Event) error {
	var payload authn.AccountStatusChanged
	id, ok := m.memberReadEvent(evt, &payload, func() string { return payload.AccountID })
	if !ok {
		return nil
	}
	status := payload.To
	if m.accounts != nil {
		account, err := m.accounts.Get(ctx, id)
		switch {
		case errors.Is(err, authn.ErrAccountNotFound):
			status = authn.StatusDeleted.String()
		case err != nil:
			return fmt.Errorf("credential.manager: reading account %q: %w", id, err)
		default:
			status = account.Status.String()
		}
	}
	switch status {
	case authn.StatusDisabled.String():
		return m.AccountDisabled(ctx, id)
	case authn.StatusActive.String():
		return m.AccountEnabled(ctx, id)
	case authn.StatusDeleted.String():
		return m.AccountDeleted(ctx, id)
	}
	return nil
}

func (m *manager) onAccountDeleted(ctx context.Context, evt event.Event) error {
	var payload authn.AccountDeleted
	id, ok := m.memberReadEvent(evt, &payload, func() string { return payload.AccountID })
	if !ok {
		return nil
	}
	return m.AccountDeleted(ctx, id)
}
