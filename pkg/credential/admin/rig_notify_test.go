package admin

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/audit"
	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/authntest"
	"github.com/vislake/speed/pkg/authz/guard"
	"github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/event"
	speedhttp "github.com/vislake/speed/pkg/http"
	"github.com/vislake/speed/pkg/i18n"
	"github.com/vislake/speed/pkg/jobs"
	"github.com/vislake/speed/pkg/log"
	"github.com/vislake/speed/pkg/notification"
	"github.com/vislake/speed/pkg/tenant"
)

var (
	_ event.Bus               = (*notifyBus)(nil)
	_ notification.Dispatcher = (*notifyDispatcher)(nil)
	_ tenant.Catalog          = (*notifyCatalog)(nil)
	_ i18n.Resolver           = (*notifyResolver)(nil)
	_ i18n.Localizer          = (*notifyLocalizer)(nil)
)

type notifySubscription struct {
	eventType string
	name      string
	handler   event.Handler
}

// notifyBus records the subscriptions and publishes nothing.
type notifyBus struct {
	mu   sync.Mutex
	subs []notifySubscription
}

func (b *notifyBus) Publish(context.Context, event.Event) error { return nil }

func (b *notifyBus) Subscribe(eventType, name string, h event.Handler) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.subs = append(b.subs, notifySubscription{eventType: eventType, name: name, handler: h})
}

func (b *notifyBus) subscriptions() []notifySubscription {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]notifySubscription(nil), b.subs...)
}

type notifyDispatch struct {
	ctx context.Context
	d   notification.Dispatch
}

// notifyDispatcher records every dispatch with its context and answers with
// the error a case sets.
type notifyDispatcher struct {
	mu    sync.Mutex
	calls []notifyDispatch
	err   error
}

func (d *notifyDispatcher) Dispatch(ctx context.Context, dispatch notification.Dispatch) (jobs.JobID, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.calls = append(d.calls, notifyDispatch{ctx: ctx, d: dispatch})
	if d.err != nil {
		return "", d.err
	}
	return "job", nil
}

func (d *notifyDispatcher) dispatched() []notifyDispatch {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]notifyDispatch(nil), d.calls...)
}

type notifyTenantKey struct{}

// notifyEnteredTenant reports the tenant notifyCatalog.Enter put into ctx.
func notifyEnteredTenant(ctx context.Context) string {
	id, _ := ctx.Value(notifyTenantKey{}).(tenant.ID)
	return string(id)
}

// notifyCatalog enters a tenant by marking the context with it, or refuses
// with the error a case sets. Only Enter is served.
type notifyCatalog struct {
	tenant.Catalog

	mu      sync.Mutex
	entered []tenant.ID
	err     error
}

func (c *notifyCatalog) Enter(ctx context.Context, id tenant.ID) (context.Context, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entered = append(c.entered, id)
	if c.err != nil {
		return nil, c.err
	}
	return context.WithValue(ctx, notifyTenantKey{}, id), nil
}

type notifyLocaleQuestion struct {
	ctx     context.Context
	account string
}

// notifyResolver answers each account's locale from locales, en-US for any
// other. Only LocaleFor is served.
type notifyResolver struct {
	i18n.Resolver

	mu        sync.Mutex
	locales   map[string]i18n.Locale
	questions []notifyLocaleQuestion
}

func (r *notifyResolver) LocaleFor(ctx context.Context, account string) i18n.Locale {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.questions = append(r.questions, notifyLocaleQuestion{ctx: ctx, account: account})
	if locale, ok := r.locales[account]; ok {
		return locale
	}
	return "en-US"
}

func (r *notifyResolver) asked() []notifyLocaleQuestion {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]notifyLocaleQuestion(nil), r.questions...)
}

type notifyTranslation struct {
	locale i18n.Locale
	key    i18n.Key
}

// notifyLocalizer translates from phrases and reports a miss for any other
// key. Only Translate is served.
type notifyLocalizer struct {
	i18n.Localizer

	mu      sync.Mutex
	phrases map[notifyTranslation]string
	asked   []notifyTranslation
}

func (l *notifyLocalizer) Translate(locale i18n.Locale, key i18n.Key, _ i18n.Args) (string, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	t := notifyTranslation{locale: locale, key: key}
	l.asked = append(l.asked, t)
	phrase, ok := l.phrases[t]
	return phrase, ok
}

func (l *notifyLocalizer) translations() []notifyTranslation {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]notifyTranslation(nil), l.asked...)
}

// notifyPhrases are the reason phrases notifyLocalizer carries, in both
// languages.
func notifyPhrases() map[notifyTranslation]string {
	return map[notifyTranslation]string{
		{"zh-CN", i18n.Key(invalidationReasonKey("rejected"))}:   "被提供方拒绝",
		{"en-US", i18n.Key(invalidationReasonKey("rejected"))}:   "refused by the provider",
		{"zh-CN", i18n.Key(invalidationReasonKey("logged-out"))}: "已登出",
		{"en-US", i18n.Key(invalidationReasonKey("logged-out"))}: "logged out",
		{"zh-CN", i18n.Key(invalidationReasonKey("expired"))}:    "已过期",
		{"en-US", i18n.Key(invalidationReasonKey("expired"))}:    "expired at the provider",
	}
}

const (
	notifyTenant   = "tenant-1"
	notifyOwner    = "acct-owner-7f3a"
	notifyCreator  = "acct-creator-2b9c"
	notifyEventID  = "evt-01"
	notifyCredName = "deploy key"
)

// notifyRig is a notifier built over the stand-ins with no registry; the
// credential and membership stand-ins are the ones of rig_test.go.
type notifyRig struct {
	n           *notifier
	credentials *stubCredentials
	memberships *stubMemberships
	dispatcher  *notifyDispatcher
	catalog     *notifyCatalog
	resolver    *notifyResolver
	localizer   *notifyLocalizer
	logs        *logBuffer
}

func newNotifyRig() *notifyRig {
	r := &notifyRig{
		credentials: &stubCredentials{},
		memberships: &stubMemberships{},
		dispatcher:  &notifyDispatcher{},
		catalog:     &notifyCatalog{},
		resolver:    &notifyResolver{locales: map[string]i18n.Locale{}},
		localizer:   &notifyLocalizer{phrases: notifyPhrases()},
		logs:        &logBuffer{},
	}
	r.n = &notifier{
		credentials: r.credentials,
		memberships: r.memberships,
		dispatcher:  r.dispatcher,
		catalog:     r.catalog,
		resolver:    r.resolver,
		localizer:   r.localizer,
		logger:      r.logs.logger(),
	}
	return r
}

// holds makes the credential stand-in answer c.
func (r *notifyRig) holds(c credential.Credential) {
	r.credentials.mu.Lock()
	defer r.credentials.mu.Unlock()
	r.credentials.result = c
}

// member makes the membership stand-in answer a membership of the creator in
// the tenant, active or suspended, or none when present is false.
func (r *notifyRig) member(present, active bool) {
	r.memberships.mu.Lock()
	defer r.memberships.mu.Unlock()
	r.memberships.present = present
	r.memberships.member = authn.Membership{Account: notifyCreator, Tenant: notifyTenant, Active: active}
}

func notifyUserCredential() credential.Credential {
	return credential.Credential{
		ID: "cred-1", Name: notifyCredName, Owner: credential.Owner{User: notifyOwner}, CreatedBy: notifyOwner,
	}
}

func notifyTenantCredential() credential.Credential {
	return credential.Credential{ID: "cred-2", Name: notifyCredName, CreatedBy: notifyCreator}
}

func notifyInvalidatedEvent(credentialID, reason string) event.Event {
	return event.Event{
		ID:       notifyEventID,
		Type:     credential.EventCredentialInvalidated,
		TenantID: notifyTenant,
		Payload:  credential.CredentialInvalidated{CredentialID: credentialID, Reason: reason},
	}
}

func notifyExpiringEvent(credentialID string, deadline time.Time) event.Event {
	return event.Event{
		ID:       notifyEventID,
		Type:     credential.EventCredentialExpiring,
		TenantID: notifyTenant,
		Payload:  credential.CredentialExpiring{CredentialID: credentialID, Deadline: deadline},
	}
}

type notifyDep struct {
	name     string
	token    core.Token
	instance any
}

// notifyAssembly is what driveNotifyAssembly reports: the stand-ins a case
// inspects after Init.
type notifyAssembly struct {
	bus         *notifyBus
	dispatcher  *notifyDispatcher
	credentials *stubCredentials
	memberships *stubMemberships
	logs        *logBuffer
}

// driveNotifyAssembly initializes the module over the required stand-ins, a
// recording bus and every notification dependency except those whose Go name
// is in absent.
func driveNotifyAssembly(t *testing.T, absent ...string) (notifyAssembly, error) {
	t.Helper()
	module := Module()
	reader := authntest.ConfigReader(t, module, endpointsBody)
	a := notifyAssembly{
		bus:         &notifyBus{},
		dispatcher:  &notifyDispatcher{},
		credentials: &stubCredentials{},
		memberships: &stubMemberships{},
		logs:        &logBuffer{},
	}

	reg := core.New()
	reg.Register(config.Module())
	reg.Supply(reader, config.ModuleName)
	reg.Register(module)
	names := []string{ModuleName, config.ModuleName}
	add := func(name string, instance any, token core.Token) {
		reg.Register(standIn(name, instance, token))
		names = append(names, name)
	}
	add("stand-in.credentials", a.credentials, (*credential.Credentials)(nil))
	add("stand-in.authorizer", &stubAuthorizer{}, (*credential.Authorizer)(nil))
	add("stand-in.guard", &stubGuard{allow: true}, (*guard.Guard)(nil))
	add("stand-in.verification", &stubVerification{}, (*authn.SignupVerification)(nil))
	add("stand-in.scope", &stubScope{covered: map[string]bool{"api": true}}, (*authn.ScopeGuard)(nil))
	add("stand-in.memberships", a.memberships, (*authn.Memberships)(nil))
	add("stand-in.tenancy", &stubTenancy{resolving: map[string]bool{"api": true}}, (*tenant.EndpointTenancy)(nil))
	add("stand-in.audit", &recordingAudit{}, (*audit.Audit)(nil))
	add("stand-in.logger", loggerStub{logger: a.logs.logger()}, (*log.Logger)(nil))
	add("stand-in.router", newStubRouter("api"), (*speedhttp.Router)(nil))
	add("stand-in.route-guard", stubRouteGuard{}, (*speedhttp.TenantAdminRouteGuard)(nil))
	for _, dep := range []notifyDep{
		{"event.Bus", (*event.Bus)(nil), a.bus},
		{"notification.Dispatcher", (*notification.Dispatcher)(nil), a.dispatcher},
		{"tenant.Catalog", (*tenant.Catalog)(nil), &notifyCatalog{}},
		{"i18n.Resolver", (*i18n.Resolver)(nil), &notifyResolver{locales: map[string]i18n.Locale{}}},
		{"i18n.Localizer", (*i18n.Localizer)(nil), &notifyLocalizer{phrases: notifyPhrases()}},
	} {
		if !slices.Contains(absent, dep.name) {
			add("stand-in."+dep.name, dep.instance, dep.token)
		}
	}

	err := reg.Drive(t.Context(), core.Drive{
		Depth:        core.StageInit,
		Participants: names,
		Action:       func(context.Context, *core.Registry) error { return nil },
	})
	return a, err
}
