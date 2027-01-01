package manager

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/authn"
	hostconfig "github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/db"
	"github.com/vislake/speed/pkg/event"
	"github.com/vislake/speed/pkg/event/memory"
	"github.com/vislake/speed/pkg/tenant"
)

// memberEventBus is an event.Bus double that delivers a published event to its
// subscribers at once and answers the errors they returned, joined.
type memberEventBus struct {
	mu       sync.Mutex
	handlers map[string][]event.Handler
	// subscribed lists "type/name" for every Subscribe call.
	subscribed []string
}

var _ event.Bus = (*memberEventBus)(nil)

func (b *memberEventBus) Subscribe(eventType, name string, h event.Handler) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.handlers == nil {
		b.handlers = map[string][]event.Handler{}
	}
	b.handlers[eventType] = append(b.handlers[eventType], h)
	b.subscribed = append(b.subscribed, eventType+"/"+name)
}

func (b *memberEventBus) Publish(ctx context.Context, evt event.Event) error {
	b.mu.Lock()
	handlers := slices.Clone(b.handlers[evt.Type])
	b.mu.Unlock()
	var errs []error
	for _, h := range handlers {
		if err := h(ctx, evt); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// memberBusConfig is the decoded configuration the in-process bus is built
// from: one replica.
type memberBusConfig struct{}

func (memberBusConfig) Decode(_ string, target any) error {
	if cfg, ok := target.(*memory.Config); ok {
		cfg.Replicas = 1
	}
	return nil
}

// memberStartedBus builds the in-process bus, calls subscribe on it, and
// returns it once it has reached its start stage, which it keeps until the test
// ends.
func memberStartedBus(t *testing.T, subscribe func(event.Bus)) event.Bus {
	t.Helper()
	building := core.New()
	building.Register(hostconfig.Module())
	building.Supply(memberBusConfig{}, hostconfig.ModuleName)
	built, err := memory.Module().New(t.Context(), building)
	if err != nil {
		t.Fatalf("building the in-process event bus: %v", err)
	}
	bus, ok := built.(event.Bus)
	if !ok {
		t.Fatalf("the in-process event module built a %T, which is not a bus", built)
	}
	subscribe(bus)

	reg := core.New()
	reg.Register(memory.Module())
	reg.Supply(bus, memory.ModuleName)
	started := make(chan struct{})
	release := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- reg.Drive(context.Background(), core.Drive{
			Depth: core.StageStart,
			Action: func(context.Context, *core.Registry) error {
				close(started)
				<-release
				return nil
			},
		})
	}()
	select {
	case <-started:
	case driveErr := <-done:
		t.Fatalf("starting the in-process event bus: %v", driveErr)
	}
	t.Cleanup(func() {
		close(release)
		if driveErr := <-done; driveErr != nil {
			t.Errorf("stopping the in-process event bus: %v", driveErr)
		}
	})
	return bus
}

func memberMembershipEvent(tenantID string, id authn.AccountID, change string) event.Event {
	return event.Event{
		Type: authn.EventMembershipChanged, TenantID: tenantID,
		Payload: authn.MembershipChanged{AccountID: string(id), Change: change, Source: "admin"},
	}
}

func memberStatusEvent(id authn.AccountID, to string) event.Event {
	return event.Event{
		Type:    authn.EventAccountStatusChanged,
		Payload: authn.AccountStatusChanged{AccountID: string(id), From: "active", To: to, ReasonClass: authn.ReasonAdmin},
	}
}

func memberDeletedEvent(id authn.AccountID) event.Event {
	return event.Event{Type: authn.EventAccountDeleted, Payload: authn.AccountDeleted{AccountID: string(id)}}
}

// memberScriptedMembership is the state a memberFakeMemberships reads, which a
// case changes between events.
type memberScriptedMembership struct {
	found, active bool
	err           error
}

func (s *memberScriptedMembership) read(
	_ context.Context, tenantID string, id authn.AccountID,
) (authn.Membership, bool, error) {
	if s.err != nil {
		return authn.Membership{}, false, s.err
	}
	return authn.Membership{Account: id, Tenant: tenantID, Active: s.active}, s.found, nil
}

// memberScriptedAccount is the account a memberFakeAccounts reads, which a case
// changes between events.
type memberScriptedAccount struct {
	status authn.AccountStatus
	err    error
}

func (s *memberScriptedAccount) get(_ context.Context, id authn.AccountID) (authn.Account, error) {
	if s.err != nil {
		return authn.Account{}, s.err
	}
	return authn.Account{ID: id, Kind: authn.KindUser, Status: s.status}, nil
}

// memberEvents is a manager subscribed to a recording bus.
type memberEvents struct {
	tm   *testManager
	bus  *memberEventBus
	logs *bytes.Buffer
}

// memberSubscribe builds a manager with the doubles given, none for a nil one,
// and subscribes it to a recording bus.
func memberSubscribe(t *testing.T, e engine, accounts *memberFakeAccounts, memberships *memberFakeMemberships) memberEvents {
	t.Helper()
	tm := newTestManager(t, e)
	if accounts != nil {
		tm.m.accounts = accounts
	}
	if memberships != nil {
		tm.m.memberships = memberships
	}
	logs := &bytes.Buffer{}
	tm.m.logger = slog.New(slog.NewTextHandler(logs, nil))
	bus := &memberEventBus{}
	if err := tm.m.subscribeMembers(bus); err != nil {
		t.Fatalf("subscribeMembers = %v, want nil", err)
	}
	return memberEvents{tm: tm, bus: bus, logs: logs}
}

// publish delivers evt and fails the case when a handler answers an error.
func (v memberEvents) publish(t *testing.T, evt event.Event) {
	t.Helper()
	if err := v.bus.Publish(t.Context(), evt); err != nil {
		t.Fatalf("handling %s = %v, want nil", evt.Type, err)
	}
}

// TestSubscribeMembersWithoutBusDoesNothing checks that a manager with no bus
// subscribes to nothing and does not panic.
func TestSubscribeMembersWithoutBusDoesNothing(t *testing.T) {
	m, err := newManager(deps{Dialect: db.SQLite, BlindIndex: testBlindIndex})
	if err != nil {
		t.Fatalf("newManager: %v", err)
	}
	if err := m.subscribeMembers(nil); err != nil {
		t.Errorf("subscribeMembers(nil) = %v, want nil", err)
	}
}

// TestSubscribeMembersSubscribesToTheThreeAuthnEvents checks which events the
// module subscribes to and under which name.
func TestSubscribeMembersSubscribesToTheThreeAuthnEvents(t *testing.T) {
	m, err := newManager(deps{Dialect: db.SQLite, BlindIndex: testBlindIndex})
	if err != nil {
		t.Fatalf("newManager: %v", err)
	}
	bus := &memberEventBus{}
	if err := m.subscribeMembers(bus); err != nil {
		t.Fatalf("subscribeMembers = %v, want nil", err)
	}
	want := []string{
		authn.EventMembershipChanged + "/credential.manager",
		authn.EventAccountStatusChanged + "/credential.manager",
		authn.EventAccountDeleted + "/credential.manager",
	}
	if !slices.Equal(bus.subscribed, want) {
		t.Errorf("subscribeMembers subscribed %v, want %v", bus.subscribed, want)
	}
}

// TestRemovedEventPurgesWhenNoMembershipRemains checks that a removal event
// purges what the account owns in that tenant when the membership read now
// finds none, and that the subject of the static table is not looked at.
func TestRemovedEventPurgesWhenNoMembershipRemains(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		memberships := &memberFakeMemberships{}
		v := memberSubscribe(t, e, nil, memberships)
		tm := v.tm
		memberRegister(t, tm, memberOrgA, memberOrgA, tenant.StatusActive)
		memberRegister(t, tm, memberOrgB, memberOrgB, tenant.StatusActive)
		static := authn.AccountID(authn.StaticPrefix + "svc")
		memberSeedCredential(t, tm, memberOrgA, "a1", string(memberAlice))
		memberSeedCredential(t, tm, memberOrgA, "a2", string(memberBob))
		memberSeedCredential(t, tm, memberOrgA, "a3", "")
		memberSeedCredential(t, tm, memberOrgA, "a4", string(static))
		memberSeedCredential(t, tm, memberOrgB, "b1", string(memberAlice))
		memberSeedSession(t, tm, memberOrgA, "s1", string(memberAlice), credential.AuthPending)

		v.publish(t, memberMembershipEvent(memberOrgA, memberAlice, "removed"))
		memberCheckDeletes(t, tm, fakeDeleteCall{Tenant: memberOrgA, ID: "a1", Mode: deleteHook})
		memberCheckLeft(t, "the sessions", memberSessionsLeft(t, tm))
		wantRead := []memberMembershipCall{{Tenant: memberOrgA, Account: memberAlice}}
		if got := memberships.membershipCalls.all(); !slices.Equal(got, wantRead) {
			t.Errorf("the memberships were read as %v, want %v", got, wantRead)
		}
		if n := memberships.isMemberCalls.count(); n != 0 {
			t.Errorf("IsMember was called %d times, want none: it reads a suspended member as no member", n)
		}

		v.publish(t, memberMembershipEvent(memberOrgA, static, "removed"))
		memberCheckDeletes(t, tm, fakeDeleteCall{Tenant: memberOrgA, ID: "a1", Mode: deleteHook})
		if n := memberships.membershipCalls.count(); n != 1 {
			t.Errorf("the static subject's removal read the memberships, %d reads in all, want 1", n)
		}
	})
}

// TestRemovedEventKeepsSuspendedMembersCredentials checks that a membership
// that is still there, suspended as it may be, keeps the credentials.
func TestRemovedEventKeepsSuspendedMembersCredentials(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		for _, active := range []bool{false, true} {
			name := "suspended"
			if active {
				name = "active"
			}
			t.Run(name, func(t *testing.T) {
				state := &memberScriptedMembership{found: true, active: active}
				v := memberSubscribe(t, e, nil, &memberFakeMemberships{membershipFn: state.read})
				memberRegister(t, v.tm, memberOrgA, memberOrgA, tenant.StatusActive)
				memberSeedCredential(t, v.tm, memberOrgA, "a1", string(memberAlice))
				memberSeedSession(t, v.tm, memberOrgA, "s1", string(memberAlice), credential.AuthPending)

				v.publish(t, memberMembershipEvent(memberOrgA, memberAlice, "removed"))
				memberCheckDeletes(t, v.tm)
				memberCheckLeft(t, "the sessions", memberSessionsLeft(t, v.tm), "org-a/s1")
			})
		}
	})
}

// TestRemovedEventKeepsCredentialsWhenMembershipReadFails checks that a read
// of the membership that fails deletes nothing, answers the error and logs a
// Warn.
func TestRemovedEventKeepsCredentialsWhenMembershipReadFails(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		readFailure := errors.New("the membership table cannot be read")
		state := &memberScriptedMembership{err: readFailure}
		v := memberSubscribe(t, e, nil, &memberFakeMemberships{membershipFn: state.read})
		memberRegister(t, v.tm, memberOrgA, memberOrgA, tenant.StatusActive)
		memberSeedCredential(t, v.tm, memberOrgA, "a1", string(memberAlice))

		err := v.bus.Publish(t.Context(), memberMembershipEvent(memberOrgA, memberAlice, "removed"))
		if !errors.Is(err, readFailure) {
			t.Fatalf("the handler answered %v, want it to carry %v", err, readFailure)
		}
		memberCheckDeletes(t, v.tm)
		if logs := v.logs.String(); !strings.Contains(logs, "level=WARN") || !strings.Contains(logs, "could not be handled") {
			t.Errorf("the failure was not logged as a Warn: %q", logs)
		}
	})
}

// TestACancelledMemberEventFailureIsLoggedAtDebug checks that a handler that
// fails under a cancelled delivery context logs the failure at Debug and still
// answers it, while a deadline, a failing account read and a cancellation
// error under a live context are still logged as a Warn. The account read
// fails before the handler reaches the database.
func TestACancelledMemberEventFailureIsLoggedAtDebug(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		check := func(ctx context.Context, fail error, level string) {
			t.Helper()
			accounts := &memberFakeAccounts{getFn: func(ctx context.Context, _ authn.AccountID) (authn.Account, error) {
				return authn.Account{}, cmp.Or(fail, ctx.Err())
			}}
			v := memberSubscribe(t, e, accounts, nil)
			var logs bytes.Buffer
			v.tm.m.logger = slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))

			err := v.bus.Publish(ctx, memberStatusEvent(memberAlice, authn.StatusDisabled.String()))
			if !errors.Is(err, cmp.Or(fail, ctx.Err())) {
				t.Errorf("the handler answered %v, want the failure", err)
			}
			if got := accounts.getCalls.count(); got != 1 {
				t.Errorf("the account was read %d times, want once", got)
			}
			var lines []string
			for line := range strings.Lines(logs.String()) {
				if strings.Contains(line, "could not be handled") {
					lines = append(lines, line)
				}
			}
			if len(lines) != 1 || !strings.Contains(lines[0], "level="+level) {
				t.Errorf("with %v and %v the failure lines are %q, want one at %s", ctx.Err(), fail, lines, level)
			}
		}
		cancelled, cancel := context.WithCancel(t.Context())
		cancel()
		expired, stop := context.WithDeadline(t.Context(), time.Unix(0, 0))
		defer stop()
		check(cancelled, nil, "DEBUG")
		check(expired, nil, "WARN")
		check(t.Context(), errors.New("the account table cannot be read"), "WARN")
		check(t.Context(), fmt.Errorf("an account read: %w", context.Canceled), "WARN")
	})
}

// TestRemovedEventSkipsDeletedTenantDespiteStaleRoster checks that the tenant
// is read from the roster table before the membership: a deleted one is left
// alone, also when the roster's own view still serves it.
func TestRemovedEventSkipsDeletedTenantDespiteStaleRoster(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		for _, c := range []struct {
			name  string
			stale bool
		}{{name: "deleted"}, {name: "stale roster", stale: true}} {
			t.Run(c.name, func(t *testing.T) {
				memberships := &memberFakeMemberships{}
				v := memberSubscribe(t, e, nil, memberships)
				if c.stale {
					memberRegister(t, v.tm, memberOrgA, memberOrgA, tenant.StatusActive)
					v.tm.m.txCatalog = &memberFakeTxCatalog{
						TxCatalog: v.tm.m.txCatalog,
						getTxFn: func(_ context.Context, _ *gorm.DB, id tenant.ID) (tenant.Tenant, bool, error) {
							return tenant.Tenant{ID: id, Status: tenant.StatusDeleted}, true, nil
						},
					}
				} else {
					memberRegister(t, v.tm, memberOrgA, memberOrgA, tenant.StatusDeleted)
				}
				memberSeedCredential(t, v.tm, memberOrgA, "a1", string(memberAlice))
				memberSeedSession(t, v.tm, memberOrgA, "s1", string(memberAlice), credential.AuthPending)

				v.publish(t, memberMembershipEvent(memberOrgA, memberAlice, "removed"))
				memberCheckDeletes(t, v.tm)
				memberCheckLeft(t, "the sessions", memberSessionsLeft(t, v.tm), "org-a/s1")
				if n := memberships.membershipCalls.count(); n != 0 {
					t.Errorf("the memberships were read %d times for a deleted tenant, want none", n)
				}
			})
		}
	})
}

// TestSuspendedAndResumedEventsFollowTheCurrentMembership checks that the
// marker follows the membership read now and not the event, that a membership
// that is not there leaves the marker alone, and that other tenants and other
// users are not touched.
func TestSuspendedAndResumedEventsFollowTheCurrentMembership(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		state := &memberScriptedMembership{}
		v := memberSubscribe(t, e, nil, &memberFakeMemberships{membershipFn: state.read})
		tm := v.tm
		memberRegister(t, tm, memberOrgA, memberOrgA, tenant.StatusActive)
		memberRegister(t, tm, memberOrgB, memberOrgB, tenant.StatusActive)
		memberSeedCredential(t, tm, memberOrgA, "a1", string(memberAlice))
		memberSeedCredential(t, tm, memberOrgA, "a2", string(memberBob))
		memberSeedCredential(t, tm, memberOrgA, "a3", "")
		memberSeedCredential(t, tm, memberOrgB, "b1", string(memberAlice))
		const column = "membership_suspended"

		*state = memberScriptedMembership{found: true, active: false}
		v.publish(t, memberMembershipEvent(memberOrgA, memberAlice, "suspended"))
		markerCheck(t, tm, column, "org-a/a1")

		v.publish(t, memberMembershipEvent(memberOrgA, memberAlice, "resumed"))
		markerCheck(t, tm, column, "org-a/a1")

		*state = memberScriptedMembership{found: true, active: true}
		v.publish(t, memberMembershipEvent(memberOrgA, memberAlice, "suspended"))
		markerCheck(t, tm, column)

		*state = memberScriptedMembership{found: true, active: false}
		v.publish(t, memberMembershipEvent(memberOrgA, memberAlice, "suspended"))
		markerCheck(t, tm, column, "org-a/a1")

		*state = memberScriptedMembership{}
		v.publish(t, memberMembershipEvent(memberOrgA, memberAlice, "resumed"))
		markerCheck(t, tm, column, "org-a/a1")
		memberCheckDeletes(t, tm)
	})
}

// TestMembershipEventOtherChangesAreIgnored checks that the changes other than
// removal, suspension and resumption read nothing and change nothing.
func TestMembershipEventOtherChangesAreIgnored(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		memberships := &memberFakeMemberships{}
		v := memberSubscribe(t, e, nil, memberships)
		memberRegister(t, v.tm, memberOrgA, memberOrgA, tenant.StatusActive)
		memberSeedCredential(t, v.tm, memberOrgA, "a1", string(memberAlice))
		memberSeedSession(t, v.tm, memberOrgA, "s1", string(memberAlice), credential.AuthPending)

		for _, change := range []string{"added", "sso-exempt-set", "sso-exempt-cleared", "something-new", ""} {
			v.publish(t, memberMembershipEvent(memberOrgA, memberAlice, change))
		}
		memberCheckDeletes(t, v.tm)
		markerCheck(t, v.tm, "membership_suspended")
		memberCheckLeft(t, "the sessions", memberSessionsLeft(t, v.tm), "org-a/s1")
		if n := memberships.membershipCalls.count(); n != 0 {
			t.Errorf("the memberships were read %d times, want none", n)
		}
	})
}

// TestAccountStatusEventFollowsTheCurrentStatus checks that account_disabled
// follows the status read now and not the one the event names.
func TestAccountStatusEventFollowsTheCurrentStatus(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		state := &memberScriptedAccount{}
		accounts := &memberFakeAccounts{getFn: state.get}
		v := memberSubscribe(t, e, accounts, nil)
		tm := v.tm
		memberRegister(t, tm, memberOrgA, memberOrgA, tenant.StatusActive)
		memberRegister(t, tm, memberOrgB, memberOrgB, tenant.StatusActive)
		memberSeedCredential(t, tm, memberOrgA, "a1", string(memberAlice))
		memberSeedCredential(t, tm, memberOrgA, "a2", string(memberBob))
		memberSeedCredential(t, tm, memberOrgB, "b1", string(memberAlice))
		const column = "account_disabled"

		state.status = authn.StatusDisabled
		v.publish(t, memberStatusEvent(memberAlice, "active"))
		markerCheck(t, tm, column, "org-a/a1", "org-b/b1")

		state.status = authn.StatusActive
		v.publish(t, memberStatusEvent(memberAlice, "disabled"))
		markerCheck(t, tm, column)

		state.status = authn.StatusDisabled
		v.publish(t, memberStatusEvent(memberAlice, "disabled"))
		markerCheck(t, tm, column, "org-a/a1", "org-b/b1")
		if n := accounts.getCalls.count(); n != 3 {
			t.Errorf("the account was read %d times, want 3", n)
		}
		memberCheckDeletes(t, tm)
	})
}

// TestAccountStatusEventForAMissingAccountPurges checks that an account the
// account module no longer finds is treated as deleted, whatever the event
// names, and that an account that cannot be read is left as it is.
func TestAccountStatusEventForAMissingAccountPurges(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		setup := func(t *testing.T, state *memberScriptedAccount) memberEvents {
			v := memberSubscribe(t, e, &memberFakeAccounts{getFn: state.get}, nil)
			memberRegister(t, v.tm, memberOrgA, memberOrgA, tenant.StatusActive)
			memberRegister(t, v.tm, memberPersonal, "alice-home", tenant.StatusDeleted)
			memberSeedCredential(t, v.tm, memberOrgA, "a1", string(memberAlice))
			memberSeedCredential(t, v.tm, memberPersonal, "p1", string(memberAlice))
			return v
		}

		t.Run("missing", func(t *testing.T) {
			v := setup(t, &memberScriptedAccount{err: authn.ErrAccountNotFound})
			v.publish(t, memberStatusEvent(memberAlice, "disabled"))
			memberCheckDeletes(t, v.tm,
				fakeDeleteCall{Tenant: memberOrgA, ID: "a1", Mode: deleteHook},
				fakeDeleteCall{Tenant: memberPersonal, ID: "p1", Mode: deletePersonal},
			)
		})
		t.Run("unreadable", func(t *testing.T) {
			readFailure := errors.New("the account table cannot be read")
			v := setup(t, &memberScriptedAccount{err: readFailure})
			if err := v.bus.Publish(t.Context(), memberStatusEvent(memberAlice, "deleted")); !errors.Is(err, readFailure) {
				t.Fatalf("the handler answered %v, want it to carry %v", err, readFailure)
			}
			memberCheckDeletes(t, v.tm)
			markerCheck(t, v.tm, "account_disabled")
			if !strings.Contains(v.logs.String(), "level=WARN") {
				t.Errorf("the failure was not logged as a Warn: %q", v.logs.String())
			}
		})
	})
}

// TestAccountDeletedEventPurges checks that the deletion event runs the purge of
// AccountDeleted without reading the account, and that an event that cannot be
// read is dropped.
func TestAccountDeletedEventPurges(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		accounts := &memberFakeAccounts{}
		v := memberSubscribe(t, e, accounts, nil)
		tm := v.tm
		memberRegister(t, tm, memberOrgA, memberOrgA, tenant.StatusActive)
		memberRegister(t, tm, memberPersonal, "alice-home", tenant.StatusDeleted)
		memberSeedCredential(t, tm, memberOrgA, "a1", string(memberAlice))
		memberSeedCredential(t, tm, memberOrgA, "a2", string(memberBob))
		memberSeedCredential(t, tm, memberPersonal, "p1", "")

		v.publish(t, event.Event{Type: authn.EventAccountDeleted, Payload: "not an object"})
		v.publish(t, memberDeletedEvent(""))
		v.publish(t, event.Event{Type: authn.EventAccountDeleted})
		memberCheckDeletes(t, tm)

		v.publish(t, memberDeletedEvent(memberAlice))
		memberCheckDeletes(t, tm,
			fakeDeleteCall{Tenant: memberOrgA, ID: "a1", Mode: deleteHook},
			fakeDeleteCall{Tenant: memberPersonal, ID: "p1", Mode: deletePersonal},
		)
		if n := accounts.getCalls.count(); n != 0 {
			t.Errorf("the account was read %d times, want none: a deleted account is final", n)
		}
	})
}

// TestMembersEventsTrustTheEventWithoutAccountsAndMemberships checks that an
// assembly that has neither authn.Accounts nor authn.Memberships acts on what
// the events say.
func TestMembersEventsTrustTheEventWithoutAccountsAndMemberships(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		v := memberSubscribe(t, e, nil, nil)
		tm := v.tm
		memberRegister(t, tm, memberOrgA, memberOrgA, tenant.StatusActive)
		memberRegister(t, tm, memberOrgB, memberOrgB, tenant.StatusActive)
		memberSeedCredential(t, tm, memberOrgA, "a1", string(memberAlice))
		memberSeedCredential(t, tm, memberOrgA, "a2", string(memberBob))
		memberSeedCredential(t, tm, memberOrgB, "b1", string(memberAlice))
		memberDeleterRemovesRows(t, tm, nil)

		v.publish(t, memberMembershipEvent(memberOrgA, memberAlice, "suspended"))
		markerCheck(t, tm, "membership_suspended", "org-a/a1")
		v.publish(t, memberMembershipEvent(memberOrgA, memberAlice, "resumed"))
		markerCheck(t, tm, "membership_suspended")

		v.publish(t, memberStatusEvent(memberAlice, "disabled"))
		markerCheck(t, tm, "account_disabled", "org-a/a1", "org-b/b1")
		v.publish(t, memberStatusEvent(memberAlice, "active"))
		markerCheck(t, tm, "account_disabled")
		v.publish(t, memberStatusEvent(memberAlice, "unknown"))
		markerCheck(t, tm, "account_disabled")

		v.publish(t, memberMembershipEvent(memberOrgA, memberAlice, "removed"))
		memberCheckDeletes(t, tm, fakeDeleteCall{Tenant: memberOrgA, ID: "a1", Mode: deleteHook})
		v.publish(t, memberStatusEvent(memberAlice, "deleted"))
		memberCheckDeletes(t, tm,
			fakeDeleteCall{Tenant: memberOrgA, ID: "a1", Mode: deleteHook},
			fakeDeleteCall{Tenant: memberOrgB, ID: "b1", Mode: deleteHook},
		)
	})
}

// TestMembersEventsAreRedeliverable checks, over the in-process bus, that the
// same event delivered twice leaves what it delivered once leaves.
func TestMembersEventsAreRedeliverable(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm := newTestManager(t, e)
		state := &memberScriptedMembership{found: true, active: false}
		tm.m.memberships = &memberFakeMemberships{membershipFn: state.read}
		memberRegister(t, tm, memberOrgA, memberOrgA, tenant.StatusActive)
		memberSeedCredential(t, tm, memberOrgA, "a1", string(memberAlice))
		markerSeedUse(t, tm, memberOrgA, "a1", "sandbox", "s1", "token")
		memberDeleterRemovesRows(t, tm, nil)
		bus := memberStartedBus(t, func(bus event.Bus) {
			if err := tm.m.subscribeMembers(bus); err != nil {
				t.Fatalf("subscribeMembers = %v, want nil", err)
			}
		})

		for range 2 {
			if err := bus.Publish(t.Context(), memberMembershipEvent(memberOrgA, memberAlice, "suspended")); err != nil {
				t.Fatalf("publishing the suspension: %v", err)
			}
		}
		markerCheck(t, tm, "membership_suspended", "org-a/a1")
		if n := tm.changes.bumpCalls.count(); n != 1 {
			t.Errorf("two deliveries of the suspension bumped %d times, want once", n)
		}

		*state = memberScriptedMembership{}
		for range 2 {
			if err := bus.Publish(t.Context(), memberMembershipEvent(memberOrgA, memberAlice, "removed")); err != nil {
				t.Fatalf("publishing the removal: %v", err)
			}
		}
		memberCheckDeletes(t, tm, fakeDeleteCall{Tenant: memberOrgA, ID: "a1", Mode: deleteHook})
		memberCheckLeft(t, "the credentials", memberCredentialsLeft(t, tm))
	})
}
