package admin

import (
	"context"
	"errors"
	"log/slog"
	"slices"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/event"
	"github.com/vislake/speed/pkg/i18n"
	"github.com/vislake/speed/pkg/notification"
	"github.com/vislake/speed/pkg/tenant"
)

// notifier turns the credential events into notices to the credential's
// owner. localizer may be nil.
type notifier struct {
	credentials credential.Credentials
	memberships authn.Memberships
	dispatcher  notification.Dispatcher
	catalog     tenant.Catalog
	resolver    i18n.Resolver
	localizer   i18n.Localizer
	logger      *slog.Logger
}

// subscribeNotifications subscribes the owner notices when the assembly
// delivers the event bus, the dispatcher, the tenant catalog and the i18n
// resolver, and logs which are missing otherwise.
func (p *product) subscribeNotifications(reg *core.Registry) error {
	bus, hasBus, err := optional[event.Bus](reg, "the event bus")
	if err != nil {
		return err
	}
	dispatcher, hasDispatcher, err := optional[notification.Dispatcher](reg, "the notification dispatcher")
	if err != nil {
		return err
	}
	catalog, hasCatalog, err := optional[tenant.Catalog](reg, "the tenant catalog")
	if err != nil {
		return err
	}
	resolver, hasResolver, err := optional[i18n.Resolver](reg, "the i18n resolver")
	if err != nil {
		return err
	}
	localizer, _, err := optional[i18n.Localizer](reg, "the i18n localizer")
	if err != nil {
		return err
	}

	var missing []string
	for _, dep := range []struct {
		name  string
		found bool
	}{
		{"event.Bus", hasBus},
		{"notification.Dispatcher", hasDispatcher},
		{"tenant.Catalog", hasCatalog},
		{"i18n.Resolver", hasResolver},
	} {
		if !dep.found {
			missing = append(missing, dep.name)
		}
	}
	if len(missing) > 0 {
		p.logger.Info(ModuleName+": the owner notices are not subscribed; the assembly lacks what they need",
			"missing", missing)
		return nil
	}

	n := &notifier{
		credentials: p.credentials,
		memberships: p.memberships,
		dispatcher:  dispatcher,
		catalog:     catalog,
		resolver:    resolver,
		localizer:   localizer,
		logger:      p.logger,
	}
	bus.Subscribe(credential.EventCredentialInvalidated, ModuleName, n.onInvalidated)
	bus.Subscribe(credential.EventCredentialExpiring, ModuleName, n.onExpiring)
	return nil
}

// onInvalidated and onExpiring always return nil: a notice that cannot be
// sent is logged, never redelivered.
func (n *notifier) onInvalidated(ctx context.Context, evt event.Event) error {
	var payload credential.CredentialInvalidated
	if err := event.DecodePayload(evt.Payload, &payload); err != nil || payload.CredentialID == "" || evt.TenantID == "" {
		return nil
	}
	n.notify(ctx, evt, NotificationInvalidated, payload.CredentialID, func(c credential.Credential, locale i18n.Locale) map[string]any {
		return map[string]any{
			notifyParamName:   c.Name,
			notifyParamReason: n.reasonPhrase(locale, payload.Reason),
		}
	})
	return nil
}

func (n *notifier) onExpiring(ctx context.Context, evt event.Event) error {
	var payload credential.CredentialExpiring
	if err := event.DecodePayload(evt.Payload, &payload); err != nil || payload.CredentialID == "" || evt.TenantID == "" {
		return nil
	}
	n.notify(ctx, evt, NotificationExpiring, payload.CredentialID, func(c credential.Credential, _ i18n.Locale) map[string]any {
		return map[string]any{
			notifyParamName:     c.Name,
			notifyParamDeadline: payload.Deadline.UTC(),
		}
	})
	return nil
}

func (n *notifier) notify(ctx context.Context, evt event.Event, typeKey, id string,
	params func(credential.Credential, i18n.Locale) map[string]any,
) {
	entered, err := n.catalog.Enter(ctx, tenant.ID(evt.TenantID))
	if err != nil {
		n.logger.Log(ctx, stopLevel(ctx, slog.LevelWarn), ModuleName+": the credential's tenant could not be entered; the notice was not sent",
			"type", typeKey, "tenant", evt.TenantID, "cause", err.Error())
		return
	}
	c, err := n.credentials.Get(entered, id)
	if err != nil {
		if !errors.Is(err, credential.ErrNotFound) {
			n.logger.Log(ctx, stopLevel(ctx, slog.LevelError), ModuleName+": the credential could not be read; the notice was not sent",
				"type", typeKey, "tenant", evt.TenantID, "credential", id, "cause", err.Error())
		}
		return
	}
	recipient, ok := n.recipient(entered, evt.TenantID, typeKey, c)
	if !ok {
		return
	}
	locale := n.resolver.LocaleFor(entered, recipient)
	_, err = n.dispatcher.Dispatch(entered, notification.Dispatch{
		TypeKey:      typeKey,
		Recipient:    notification.Recipient{Class: notification.RecipientUser, UserID: recipient},
		Locale:       string(locale),
		Params:       params(c, locale),
		OccurrenceID: evt.ID,
	})
	if err != nil {
		n.logger.Log(ctx, stopLevel(ctx, slog.LevelError), ModuleName+": the notice could not be dispatched",
			"type", typeKey, "tenant", evt.TenantID, "credential", id, "cause", err.Error())
	}
}

// stopLevel returns the level of a failure logged under ctx: slog.LevelDebug
// once ctx is canceled, as the event bus's Stop cancels a delivery, and level
// otherwise. A passed deadline keeps level.
func stopLevel(ctx context.Context, level slog.Level) slog.Level {
	if errors.Is(ctx.Err(), context.Canceled) {
		return slog.LevelDebug
	}
	return level
}

// recipient answers the owning user of a user-level credential, and the
// creator of a tenant-level one while the creator is an active member of the
// tenant.
func (n *notifier) recipient(ctx context.Context, tenantID, typeKey string, c credential.Credential) (string, bool) {
	if c.Owner.User != "" {
		return c.Owner.User, true
	}
	account, err := authn.ParseAccountID(c.CreatedBy)
	if c.CreatedBy == "" || err != nil {
		n.logger.Debug(ModuleName+": the tenant credential has no creator to notify; the notice was not sent",
			"type", typeKey, "tenant", tenantID, "credential", c.ID)
		return "", false
	}
	member, present, err := n.memberships.Membership(ctx, tenantID, account)
	switch {
	case err != nil:
		n.logger.Log(ctx, stopLevel(ctx, slog.LevelError), ModuleName+": the creator's membership could not be read; the notice was not sent",
			"type", typeKey, "tenant", tenantID, "credential", c.ID, "cause", err.Error())
		return "", false
	case !present || !member.Active:
		n.logger.Debug(ModuleName+": the tenant credential's creator is no longer a member; the notice was not sent",
			"type", typeKey, "tenant", tenantID, "credential", c.ID)
		return "", false
	}
	return c.CreatedBy, true
}

// reasonPhrase answers the reason in the recipient's language, or the reason
// itself when there is no phrase for it.
func (n *notifier) reasonPhrase(locale i18n.Locale, reason string) string {
	if n.localizer == nil || !slices.Contains(invalidationReasons, reason) {
		return reason
	}
	if phrase, ok := n.localizer.Translate(locale, i18n.Key(invalidationReasonKey(reason)), nil); ok && phrase != "" {
		return phrase
	}
	return reason
}
