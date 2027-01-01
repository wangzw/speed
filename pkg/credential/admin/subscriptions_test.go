package admin

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/event"
	"github.com/vislake/speed/pkg/i18n"
	"github.com/vislake/speed/pkg/notification"
	"github.com/vislake/speed/pkg/tenant"
)

// notifyOnlyDispatch answers the one dispatch a case expects.
func notifyOnlyDispatch(t *testing.T, r *notifyRig) notifyDispatch {
	t.Helper()
	got := r.dispatcher.dispatched()
	if len(got) != 1 {
		t.Fatalf("the handler dispatched %d notices %+v, want one", len(got), got)
	}
	return got[0]
}

func notifyAssertNone(t *testing.T, r *notifyRig) {
	t.Helper()
	if got := r.dispatcher.dispatched(); len(got) != 0 {
		t.Fatalf("the handler dispatched %+v, want nothing", got)
	}
}

func notifyDeliver(t *testing.T, handler event.Handler, evt event.Event) {
	t.Helper()
	if err := handler(t.Context(), evt); err != nil {
		t.Fatalf("the handler returned %v, want nil", err)
	}
}

// TestInvalidatedNotifiesOwner checks that an invalidated user-level
// credential notifies its owning user in the owner's language, inside the
// event's tenant, with the reason translated into that language, and that a
// reason with no phrase goes out as itself.
func TestInvalidatedNotifiesOwner(t *testing.T) {
	phrases := notifyPhrases()
	for _, locale := range []i18n.Locale{"zh-CN", "en-US"} {
		t.Run(string(locale), func(t *testing.T) {
			r := newNotifyRig()
			r.holds(notifyUserCredential())
			r.resolver.locales[notifyOwner] = locale
			notifyDeliver(t, r.n.onInvalidated, notifyInvalidatedEvent("cred-1", "rejected"))

			got := notifyOnlyDispatch(t, r)
			key := i18n.Key(invalidationReasonKey("rejected"))
			want := notification.Dispatch{
				TypeKey:   NotificationInvalidated,
				Recipient: notification.Recipient{Class: notification.RecipientUser, UserID: notifyOwner},
				Locale:    string(locale),
				Params: map[string]any{
					"name":   notifyCredName,
					"reason": phrases[notifyTranslation{locale, key}],
				},
				OccurrenceID: notifyEventID,
			}
			if !reflect.DeepEqual(got.d, want) {
				t.Errorf("dispatched\n%+v\nwant\n%+v", got.d, want)
			}
			if notifyEnteredTenant(got.ctx) != notifyTenant {
				t.Errorf("the dispatch context belongs to tenant %q, want the entered %q", notifyEnteredTenant(got.ctx), notifyTenant)
			}
			if !slices.Equal(r.catalog.entered, []tenant.ID{notifyTenant}) {
				t.Errorf("entered %v, want the event's tenant once", r.catalog.entered)
			}
			asked := r.resolver.asked()
			if len(asked) != 1 || asked[0].account != notifyOwner || notifyEnteredTenant(asked[0].ctx) != notifyTenant {
				t.Errorf("the locale was asked as %+v, want once for the owner inside the tenant", asked)
			}
			if tr := r.localizer.translations(); !slices.Equal(tr, []notifyTranslation{{locale, key}}) {
				t.Errorf("translated %v, want the one reason key in %s", tr, locale)
			}
			if calls := r.credentials.recorded(); len(calls) != 1 || calls[0].op != "Get" || calls[0].id != "cred-1" {
				t.Errorf("the credentials were called as %+v, want one Get of cred-1", calls)
			}
			if len(r.memberships.questions) != 0 {
				t.Errorf("a user-level credential asked the membership %+v", r.memberships.questions)
			}
		})
	}

	fallbacks := map[string]struct {
		reason string
		setup  func(*notifyRig)
	}{
		"a reason outside the three":        {reason: "revoked"},
		"a catalog without the phrase":      {reason: "expired", setup: func(r *notifyRig) { r.localizer.phrases = nil }},
		"an assembly without the localizer": {reason: "logged-out", setup: func(r *notifyRig) { r.n.localizer = nil }},
	}
	for name, tc := range fallbacks {
		t.Run(name, func(t *testing.T) {
			r := newNotifyRig()
			r.holds(notifyUserCredential())
			if tc.setup != nil {
				tc.setup(r)
			}
			notifyDeliver(t, r.n.onInvalidated, notifyInvalidatedEvent("cred-1", tc.reason))
			if got := notifyOnlyDispatch(t, r).d.Params["reason"]; got != tc.reason {
				t.Errorf("the reason parameter is %q, want the reason itself %q", got, tc.reason)
			}
		})
	}
}

// TestExpiringNotifiesOwner checks that an expiring credential notifies its
// owner with the credential's name and the deadline in UTC.
func TestExpiringNotifiesOwner(t *testing.T) {
	r := newNotifyRig()
	r.holds(notifyUserCredential())
	deadline := time.Date(2027, 1, 2, 8, 30, 0, 0, time.FixedZone("UTC+8", 8*60*60))
	notifyDeliver(t, r.n.onExpiring, notifyExpiringEvent("cred-1", deadline))

	got := notifyOnlyDispatch(t, r)
	if got.d.TypeKey != NotificationExpiring || got.d.Recipient.UserID != notifyOwner || got.d.Locale != "en-US" {
		t.Errorf("dispatched %+v, want the expiring notice to the owner in en-US", got.d)
	}
	if notifyEnteredTenant(got.ctx) != notifyTenant {
		t.Errorf("the dispatch context belongs to tenant %q, want %q", notifyEnteredTenant(got.ctx), notifyTenant)
	}
	keys := slices.Sorted(maps.Keys(got.d.Params))
	if !slices.Equal(keys, []string{"deadline", "name"}) || got.d.Params["name"] != notifyCredName {
		t.Errorf("the parameters are %v, want name and deadline", got.d.Params)
	}
	at, ok := got.d.Params["deadline"].(time.Time)
	if !ok || !at.Equal(deadline) || at.Location() != time.UTC {
		t.Errorf("the deadline parameter is %#v, want %v in UTC", got.d.Params["deadline"], deadline.UTC())
	}
	if tr := r.localizer.translations(); len(tr) != 0 {
		t.Errorf("an expiring notice translated %v", tr)
	}
}

// TestTenantCredentialNotifiesCreator checks that a tenant-level credential
// notifies only the account that created it while it is an active member.
func TestTenantCredentialNotifiesCreator(t *testing.T) {
	for name, handler := range map[string]func(*notifyRig) event.Handler{
		"invalidated": func(r *notifyRig) event.Handler { return r.n.onInvalidated },
		"expiring":    func(r *notifyRig) event.Handler { return r.n.onExpiring },
	} {
		t.Run(name, func(t *testing.T) {
			r := newNotifyRig()
			r.holds(notifyTenantCredential())
			r.member(true, true)
			evt := notifyInvalidatedEvent("cred-2", "expired")
			if name == "expiring" {
				evt = notifyExpiringEvent("cred-2", time.Date(2027, 1, 2, 0, 0, 0, 0, time.UTC))
			}
			notifyDeliver(t, handler(r), evt)

			got := notifyOnlyDispatch(t, r)
			if got.d.Recipient != (notification.Recipient{Class: notification.RecipientUser, UserID: notifyCreator}) {
				t.Errorf("the notice went to %+v, want the creator alone", got.d.Recipient)
			}
			q := r.memberships.questions
			if len(q) != 1 || q[0].tenant != notifyTenant || string(q[0].account) != notifyCreator {
				t.Errorf("the membership was asked as %+v, want the creator in the event's tenant", q)
			}
		})
	}
}

// TestNoRecipientWhenCreatorLeft checks that a tenant-level credential whose
// creator is empty, no member, a suspended member or unreadable notifies
// nobody, and that a user-level credential still notifies its owner then.
func TestNoRecipientWhenCreatorLeft(t *testing.T) {
	cases := map[string]struct {
		setup     func(*notifyRig)
		noCreator bool
		level     string
	}{
		"no creator":           {noCreator: true, level: "level=DEBUG"},
		"no membership":        {setup: func(r *notifyRig) { r.member(false, false) }, level: "level=DEBUG"},
		"a suspended member":   {setup: func(r *notifyRig) { r.member(true, false) }, level: "level=DEBUG"},
		"an unreadable member": {setup: func(r *notifyRig) { r.memberships.err = errors.New("store down") }, level: "level=ERROR"},
	}
	for name, tc := range cases {
		t.Run("tenant-level/"+name, func(t *testing.T) {
			r := newNotifyRig()
			c := notifyTenantCredential()
			if tc.noCreator {
				c.CreatedBy = ""
			}
			r.holds(c)
			if tc.setup != nil {
				tc.setup(r)
			}
			notifyDeliver(t, r.n.onInvalidated, notifyInvalidatedEvent("cred-2", "rejected"))
			notifyAssertNone(t, r)
			logs := r.logs.String()
			if !strings.Contains(logs, tc.level) {
				t.Errorf("the log %q has no %s line", logs, tc.level)
			}
			if strings.Contains(logs, notifyCreator) {
				t.Errorf("the log names the creator: %q", logs)
			}
		})
		t.Run("user-level/"+name, func(t *testing.T) {
			r := newNotifyRig()
			r.holds(notifyUserCredential())
			if tc.setup != nil {
				tc.setup(r)
			}
			notifyDeliver(t, r.n.onInvalidated, notifyInvalidatedEvent("cred-1", "rejected"))
			if got := notifyOnlyDispatch(t, r); got.d.Recipient.UserID != notifyOwner {
				t.Errorf("the notice went to %+v, want the owner", got.d.Recipient)
			}
		})
	}
}

// TestOccurrenceIDIsEventID checks that every dispatch of one event carries
// the event's identifier as its occurrence, however often it is delivered.
func TestOccurrenceIDIsEventID(t *testing.T) {
	r := newNotifyRig()
	r.holds(notifyUserCredential())
	evt := notifyInvalidatedEvent("cred-1", "rejected")
	notifyDeliver(t, r.n.onInvalidated, evt)
	notifyDeliver(t, r.n.onInvalidated, evt)
	expiring := notifyExpiringEvent("cred-1", time.Date(2027, 1, 2, 0, 0, 0, 0, time.UTC))
	expiring.ID = "evt-02"
	notifyDeliver(t, r.n.onExpiring, expiring)

	got := r.dispatcher.dispatched()
	if len(got) != 3 {
		t.Fatalf("dispatched %d notices, want three", len(got))
	}
	for i, want := range []string{notifyEventID, notifyEventID, "evt-02"} {
		if got[i].d.OccurrenceID != want {
			t.Errorf("dispatch %d carries the occurrence %q, want the event identifier %q", i, got[i].d.OccurrenceID, want)
		}
	}
}

// TestNoSubscriptionWithoutNotificationDependencies checks that the module
// subscribes the two credential events under its name only when the bus, the
// dispatcher, the tenant catalog and the resolver are all assembled, and
// names the missing one otherwise.
func TestNoSubscriptionWithoutNotificationDependencies(t *testing.T) {
	for _, missing := range []string{"event.Bus", "notification.Dispatcher", "tenant.Catalog", "i18n.Resolver"} {
		t.Run("without "+missing, func(t *testing.T) {
			a, err := driveNotifyAssembly(t, missing)
			if err != nil {
				t.Fatalf("Init failed: %v", err)
			}
			if subs := a.bus.subscriptions(); len(subs) != 0 {
				t.Errorf("the module subscribed %+v", subs)
			}
			logs := a.logs.String()
			if !strings.Contains(logs, "level=INFO") || !strings.Contains(logs, "not subscribed") ||
				!strings.Contains(logs, missing) {
				t.Errorf("the log %q does not say %s is missing", logs, missing)
			}
		})
	}

	for name, absent := range map[string][]string{"with every dependency": nil, "without the localizer": {"i18n.Localizer"}} {
		t.Run(name, func(t *testing.T) {
			a, err := driveNotifyAssembly(t, absent...)
			if err != nil {
				t.Fatalf("Init failed: %v", err)
			}
			subs := a.bus.subscriptions()
			if len(subs) != 2 {
				t.Fatalf("the module subscribed %+v, want two", subs)
			}
			byType := map[string]event.Handler{}
			for _, s := range subs {
				if s.name != ModuleName {
					t.Errorf("the subscription to %q is named %q, want %q", s.eventType, s.name, ModuleName)
				}
				byType[s.eventType] = s.handler
			}
			a.credentials.result = notifyUserCredential()
			for eventType, want := range map[string]string{
				credential.EventCredentialInvalidated: NotificationInvalidated,
				credential.EventCredentialExpiring:    NotificationExpiring,
			} {
				handler, ok := byType[eventType]
				if !ok {
					t.Errorf("no subscription to %q", eventType)
					continue
				}
				evt := notifyInvalidatedEvent("cred-1", "rejected")
				if eventType == credential.EventCredentialExpiring {
					evt = notifyExpiringEvent("cred-1", time.Date(2027, 1, 2, 0, 0, 0, 0, time.UTC))
				}
				notifyDeliver(t, handler, evt)
				got := a.dispatcher.dispatched()
				if len(got) == 0 || got[len(got)-1].d.TypeKey != want {
					t.Errorf("the handler subscribed to %q dispatched %+v, want a %q notice", eventType, got, want)
				}
			}
		})
	}
}

// TestNotificationFailuresAreLoggedNotReturned checks that a payload that
// cannot be read, a tenant that cannot be entered, a deleted or unreadable
// credential and a failed dispatch all leave the handler returning nil, with
// the failures that matter in the log.
func TestNotificationFailuresAreLoggedNotReturned(t *testing.T) {
	cases := map[string]struct {
		setup      func(*notifyRig)
		evt        func(event.Event) event.Event
		level      string
		noLevel    string
		noEnter    bool
		dispatched bool
	}{
		"an unreadable payload": {
			evt:     func(e event.Event) event.Event { e.Payload = "not an object"; return e },
			noEnter: true,
		},
		"no payload": {
			evt:     func(e event.Event) event.Event { e.Payload = nil; return e },
			noEnter: true,
		},
		"no credential identifier": {
			evt:     func(e event.Event) event.Event { e.Payload = map[string]any{"credential_id": ""}; return e },
			noEnter: true,
		},
		"no tenant": {
			evt:     func(e event.Event) event.Event { e.TenantID = ""; return e },
			noEnter: true,
		},
		"a tenant that cannot be entered": {
			setup: func(r *notifyRig) { r.catalog.err = tenant.ErrTenantDisabled },
			level: "level=WARN",
		},
		"a deleted credential": {
			setup:   func(r *notifyRig) { r.credentials.fail(credential.ErrNotFound) },
			noLevel: "level=ERROR",
		},
		"an unreadable credential": {
			setup: func(r *notifyRig) { r.credentials.fail(errors.New("store down")) },
			level: "level=ERROR",
		},
		"a failed dispatch": {
			setup:      func(r *notifyRig) { r.dispatcher.err = errors.New("queue full") },
			level:      "level=ERROR",
			dispatched: true,
		},
	}
	handlers := map[string]struct {
		handler func(*notifyRig) event.Handler
		evt     event.Event
	}{
		"invalidated": {func(r *notifyRig) event.Handler { return r.n.onInvalidated }, notifyInvalidatedEvent("cred-1", "rejected")},
		"expiring": {
			func(r *notifyRig) event.Handler { return r.n.onExpiring },
			notifyExpiringEvent("cred-1", time.Date(2027, 1, 2, 0, 0, 0, 0, time.UTC)),
		},
	}
	for hname, h := range handlers {
		for name, tc := range cases {
			t.Run(hname+"/"+name, func(t *testing.T) {
				r := newNotifyRig()
				r.holds(notifyUserCredential())
				if tc.setup != nil {
					tc.setup(r)
				}
				evt := h.evt
				if tc.evt != nil {
					evt = tc.evt(evt)
				}
				notifyDeliver(t, h.handler(r), evt)

				if tc.noEnter && len(r.catalog.entered) != 0 {
					t.Errorf("entered %v for an event it cannot act on", r.catalog.entered)
				}
				if got := r.dispatcher.dispatched(); (len(got) != 0) != tc.dispatched {
					t.Errorf("dispatched %+v, want a dispatch=%t", got, tc.dispatched)
				}
				logs := r.logs.String()
				if tc.level != "" && !strings.Contains(logs, tc.level) {
					t.Errorf("the log %q has no %s line", logs, tc.level)
				}
				if tc.noLevel != "" && strings.Contains(logs, tc.noLevel) {
					t.Errorf("the log %q has a %s line", logs, tc.noLevel)
				}
			})
		}
	}
}

// TestACancelledNotificationFailureIsLoggedAtDebug checks that each failure of
// a notice under a cancelled delivery context is logged at Debug, while a
// deadline, a failing dependency and a cancellation error under a live context
// keep the failure's own level.
func TestACancelledNotificationFailureIsLoggedAtDebug(t *testing.T) {
	stages := map[string]struct {
		fail  func(r *notifyRig, err error)
		held  credential.Credential
		level string
		msg   string
	}{
		"entering the tenant": {
			func(r *notifyRig, err error) { r.catalog.err = err }, notifyUserCredential(), "WARN", "tenant could not be entered",
		},
		"reading the credential": {
			func(r *notifyRig, err error) { r.credentials.fail(err) }, notifyUserCredential(), "ERROR", "credential could not be read",
		},
		"reading the creator's membership": {
			func(r *notifyRig, err error) { r.memberships.err = err }, notifyTenantCredential(), "ERROR", "membership could not be read",
		},
		"dispatching the notice": {
			func(r *notifyRig, err error) { r.dispatcher.err = err }, notifyUserCredential(), "ERROR", "could not be dispatched",
		},
	}
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	expired, stop := context.WithDeadline(t.Context(), time.Unix(0, 0))
	defer stop()
	runs := []struct {
		name string
		ctx  context.Context
		fail error
		cut  bool
	}{
		{"a cancelled context", cancelled, nil, true},
		{"a passed deadline", expired, nil, false},
		{"a failing dependency", t.Context(), errors.New("store down"), false},
		{"a cancellation error under a live context", t.Context(), fmt.Errorf("a call: %w", context.Canceled), false},
	}
	for sname, s := range stages {
		for _, run := range runs {
			t.Run(sname+"/"+run.name, func(t *testing.T) {
				r := newNotifyRig()
				r.holds(s.held)
				r.member(true, true)
				s.fail(r, cmp.Or(run.fail, run.ctx.Err()))
				if err := r.n.onInvalidated(run.ctx, notifyInvalidatedEvent(s.held.ID, "rejected")); err != nil {
					t.Fatalf("the handler returned %v, want nil", err)
				}
				want := s.level
				if run.cut {
					want = "DEBUG"
				}
				var lines []string
				for line := range strings.Lines(r.logs.String()) {
					if strings.Contains(line, s.msg) {
						lines = append(lines, line)
					}
				}
				if len(lines) != 1 || !strings.Contains(lines[0], "level="+want) {
					t.Errorf("the lines saying %q are %q, want one at %s", s.msg, lines, want)
				}
			})
		}
	}
}

// TestNotificationParamsCarryNoSecret checks that a notice carries exactly
// its type's visible parameters and nothing else of the credential, and that
// the log never names the recipient.
func TestNotificationParamsCarryNoSecret(t *testing.T) {
	const marker = "SECRET-MARK-9d1e"
	visible := map[string][]string{}
	for _, spec := range declaredNotificationTypes() {
		visible[spec.Key] = slices.Sorted(slices.Values(spec.RecipientVisibleParams))
	}
	marked := func(c credential.Credential) credential.Credential {
		c.Description, c.Account, c.Provider, c.LastError, c.InvalidReason = marker, marker, marker, marker, marker
		return c
	}

	r := newNotifyRig()
	r.holds(marked(notifyUserCredential()))
	notifyDeliver(t, r.n.onInvalidated, notifyInvalidatedEvent("cred-1", "rejected"))
	notifyDeliver(t, r.n.onExpiring, notifyExpiringEvent("cred-1", time.Date(2027, 1, 2, 0, 0, 0, 0, time.UTC)))
	for _, got := range r.dispatcher.dispatched() {
		keys := slices.Sorted(maps.Keys(got.d.Params))
		if !slices.Equal(keys, visible[got.d.TypeKey]) {
			t.Errorf("%s carries the parameters %v, want exactly %v", got.d.TypeKey, keys, visible[got.d.TypeKey])
		}
		for key, value := range got.d.Params {
			if strings.Contains(fmt.Sprint(value), marker) {
				t.Errorf("%s parameter %q carries a credential value: %v", got.d.TypeKey, key, value)
			}
		}
	}

	failing := map[string]func(*notifyRig){
		"a failed dispatch":       func(r *notifyRig) { r.dispatcher.err = errors.New("queue full") },
		"an unreadable member":    func(r *notifyRig) { r.memberships.err = errors.New("store down") },
		"a creator who left":      func(r *notifyRig) { r.member(false, false) },
		"a suspended creator":     func(r *notifyRig) { r.member(true, false) },
		"a tenant not entered":    func(r *notifyRig) { r.catalog.err = tenant.ErrTenantDisabled },
		"a credential unreadable": func(r *notifyRig) { r.credentials.fail(errors.New("store down")) },
	}
	for name, setup := range failing {
		for _, c := range []credential.Credential{notifyUserCredential(), notifyTenantCredential()} {
			t.Run(name+"/"+c.ID, func(t *testing.T) {
				r := newNotifyRig()
				r.holds(marked(c))
				setup(r)
				notifyDeliver(t, r.n.onInvalidated, notifyInvalidatedEvent(c.ID, "rejected"))
				logs := r.logs.String()
				for _, account := range []string{notifyOwner, notifyCreator, marker} {
					if strings.Contains(logs, account) {
						t.Errorf("the log carries %q: %q", account, logs)
					}
				}
			})
		}
	}
}
