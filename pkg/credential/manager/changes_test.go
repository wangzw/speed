package manager

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/event"
	"github.com/vislake/speed/pkg/tenant"
)

var (
	changesAgentA = credential.Holder{Kind: "agent", ID: "a1"}
	changesAgentB = credential.Holder{Kind: "agent", ID: "a2"}
	changesToolA  = credential.Holder{Kind: "tool", ID: "a1"}
)

// errChangesRollback is what a case's transaction function answers to roll
// the transaction back.
var errChangesRollback = errors.New("roll the transaction back")

// newChangesManager builds a test manager that keeps the real changes seam.
func newChangesManager(t *testing.T, e engine, opts ...testOption) *testManager {
	t.Helper()
	return newTestManager(t, e, append([]testOption{withRealConstructors("newChanges")}, opts...)...)
}

// changesBump runs bump in a transaction transact opens on ctx, rolling it
// back when rollback is set.
func changesBump(ctx context.Context, tm *testManager, tenantID string, rollback bool, holders ...credential.Holder) error {
	return tm.m.transact(ctx, func(tx *gorm.DB) error {
		if err := tm.m.changes.bump(tx, tenantID, holders); err != nil {
			return err
		}
		if rollback {
			return errChangesRollback
		}
		return nil
	})
}

// changesLogs replaces the manager's logger with one that writes into the
// returned buffer.
func changesLogs(tm *testManager) *bytes.Buffer {
	var logs bytes.Buffer
	tm.m.logger = slog.New(slog.NewTextHandler(&logs, nil))
	return &logs
}

// changesOutbox is an outbox double that writes a reclaim row named after the
// event's ID through the transaction it is given, so a case sees whether the
// staging committed with that transaction. It answers err without writing.
type changesOutbox struct {
	err    error
	staged fakeCalls[event.Event]
}

func (o *changesOutbox) Stage(tx *gorm.DB, evt event.Event) error {
	o.staged.record(evt)
	if o.err != nil {
		return o.err
	}
	return tx.Create(&reclaimRow{TenantID: tenant.ID(evt.TenantID), CredentialID: evt.ID, RecordedAt: tablesNow}).Error
}

// changesPublication is one Publish call of a changesBus with the state of its
// context at the time of the call.
type changesPublication struct {
	Event event.Event
	Ctx   context.Context
}

// changesBus is an event bus double that records what is published and
// answers err.
type changesBus struct {
	event.Bus
	err       error
	published fakeCalls[changesPublication]
}

func (b *changesBus) Publish(ctx context.Context, evt event.Event) error {
	b.published.record(changesPublication{Event: evt, Ctx: ctx})
	return b.err
}

// changesReclaimIDs returns the credential IDs of the reclaim rows.
func changesReclaimIDs(t *testing.T, tm *testManager) []string {
	t.Helper()
	var rows []reclaimRow
	if err := tm.m.db.WithContext(tm.seeded(t)).Find(&rows).Error; err != nil {
		t.Fatalf("reading the reclaim rows: %v", err)
	}
	ids := make([]string, 0, len(rows))
	for _, r := range rows {
		ids = append(ids, r.CredentialID)
	}
	slices.Sort(ids)
	return ids
}

// TestChangesBumpAddsOne checks that bump adds one to each named holder of the
// tenant, once for a holder named twice, and leaves other holders and the
// same holder in another tenant unchanged.
func TestChangesBumpAddsOne(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm := newChangesManager(t, e)
		ctx := tm.enter(t, "acme")
		tm.enter(t, "globex")
		useSeedHolder(t, tm, "acme", changesAgentA, 3)
		useSeedHolder(t, tm, "acme", changesAgentB, 0)
		useSeedHolder(t, tm, "acme", changesToolA, 5)
		useSeedHolder(t, tm, "globex", changesAgentA, 7)

		if err := changesBump(ctx, tm, "acme", false, changesAgentA, changesToolA, changesAgentA); err != nil {
			t.Fatalf("bump: %v", err)
		}
		want := map[useHolderKey]int64{
			{"acme", "agent", "a1"}:   4,
			{"acme", "agent", "a2"}:   0,
			{"acme", "tool", "a1"}:    6,
			{"globex", "agent", "a1"}: 7,
		}
		if got := useHolderSequences(t, tm); !maps.Equal(got, want) {
			t.Errorf("sequences after bump = %v, want %v", got, want)
		}
	})
}

// TestChangesBumpSkipsMissingHolders checks that a holder without a row is
// neither an error nor inserted nor announced, and that an empty set writes
// and registers nothing.
func TestChangesBumpSkipsMissingHolders(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		listener := &fakeListener{}
		tm := newChangesManager(t, e, withListener(listener))
		ctx := tm.enter(t, "acme")
		useSeedHolder(t, tm, "acme", changesAgentA, 1)
		ghost := credential.Holder{Kind: "agent", ID: "ghost"}

		if err := changesBump(ctx, tm, "acme", false, ghost, changesAgentA); err != nil {
			t.Fatalf("bump with a missing holder: %v", err)
		}
		want := map[useHolderKey]int64{{"acme", "agent", "a1"}: 2}
		if got := useHolderSequences(t, tm); !maps.Equal(got, want) {
			t.Errorf("sequences = %v, want %v and no row for the missing holder", got, want)
		}
		wantCalls := []fakeHolderChange{{Tenant: "acme", Holder: changesAgentA}}
		if got := listener.holderChangedCalls.all(); !slices.Equal(got, wantCalls) {
			t.Errorf("listener calls = %v, want %v", got, wantCalls)
		}

		if err := changesBump(ctx, tm, "acme", false); err != nil {
			t.Errorf("bump of an empty set = %v, want nil", err)
		}
		if err := tm.m.changes.bump(nil, "acme", nil); err != nil {
			t.Errorf("bump of an empty set on no transaction = %v, want nil", err)
		}
		plain := tm.m.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			return tm.m.changes.bump(tx, "acme", []credential.Holder{})
		})
		if plain != nil {
			t.Errorf("bump of an empty set on a transaction transact did not open = %v, want nil", plain)
		}
		if got := useHolderSequences(t, tm); !maps.Equal(got, want) {
			t.Errorf("sequences after empty bumps = %v, want %v", got, want)
		}
		if n := listener.holderChangedCalls.count(); n != 1 {
			t.Errorf("listener calls after empty bumps = %d, want 1", n)
		}
	})
}

// TestChangesBumpCallsListenersAfterCommit checks that every listener hears of
// every bumped holder once, only after the commit, and not at all on a
// rollback; bump outside transact is refused before writing.
func TestChangesBumpCallsListenersAfterCommit(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		first, second := &fakeListener{}, &fakeListener{}
		tm := newChangesManager(t, e, withListener(first), withListener(second))
		ctx := tm.enter(t, "acme")
		useSeedHolder(t, tm, "acme", changesAgentA, 0)
		useSeedHolder(t, tm, "acme", changesToolA, 0)

		var mu sync.Mutex
		seen := map[useHolderKey]int64{}
		first.holderChangedFn = func(_ context.Context, tenantID string, h credential.Holder) {
			seq := useHolderSequences(t, tm)[useHolderKey{tenantID, h.Kind, h.ID}]
			mu.Lock()
			defer mu.Unlock()
			seen[useHolderKey{tenantID, h.Kind, h.ID}] = seq
		}

		if err := changesBump(ctx, tm, "acme", true, changesAgentA, changesToolA); !errors.Is(err, errChangesRollback) {
			t.Fatalf("rolled-back bump = %v, want the rollback", err)
		}
		if n := first.holderChangedCalls.count() + second.holderChangedCalls.count(); n != 0 {
			t.Errorf("listeners were called %d times for a rolled-back bump", n)
		}
		zero := map[useHolderKey]int64{{"acme", "agent", "a1"}: 0, {"acme", "tool", "a1"}: 0}
		if got := useHolderSequences(t, tm); !maps.Equal(got, zero) {
			t.Errorf("sequences after a rollback = %v, want %v", got, zero)
		}

		err := tm.m.transact(ctx, func(tx *gorm.DB) error {
			if err := tm.m.changes.bump(tx, "acme", []credential.Holder{changesToolA, changesAgentA}); err != nil {
				return err
			}
			if n := first.holderChangedCalls.count() + second.holderChangedCalls.count(); n != 0 {
				t.Errorf("listeners were called %d times before the commit", n)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("bump: %v", err)
		}
		wantCalls := []fakeHolderChange{{Tenant: "acme", Holder: changesAgentA}, {Tenant: "acme", Holder: changesToolA}}
		for name, l := range map[string]*fakeListener{"first": first, "second": second} {
			if got := l.holderChangedCalls.all(); !slices.Equal(got, wantCalls) {
				t.Errorf("%s listener calls = %v, want %v", name, got, wantCalls)
			}
		}
		committed := map[useHolderKey]int64{{"acme", "agent", "a1"}: 1, {"acme", "tool", "a1"}: 1}
		if !maps.Equal(seen, committed) {
			t.Errorf("sequences a listener read = %v, want the committed %v", seen, committed)
		}

		plain := tm.m.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			return tm.m.changes.bump(tx, "acme", []credential.Holder{changesAgentA})
		})
		if !errors.Is(plain, errCommitActionOutsideTransact) {
			t.Errorf("bump on a transaction transact did not open = %v, want errCommitActionOutsideTransact", plain)
		}
		if got := useHolderSequences(t, tm); !maps.Equal(got, committed) {
			t.Errorf("sequences after a refused bump = %v, want %v", got, committed)
		}
	})
}

// TestChangesBumpListenerContextOutlivesCaller checks that the context a
// listener receives is not cancelled with the caller's and carries the
// holder's tenant, also when the caller crosses tenants; a tenant the roster
// does not know is logged and still announced.
func TestChangesBumpListenerContextOutlivesCaller(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		listener := &fakeListener{}
		tm := newChangesManager(t, e, withListener(listener))
		logs := changesLogs(tm)
		tenantCtx := tm.enter(t, "acme")
		useSeedHolder(t, tm, "acme", changesAgentA, 0)
		useSeedHolder(t, tm, "ghost", changesAgentA, 0)

		var received []context.Context
		listener.holderChangedFn = func(ctx context.Context, _ string, _ credential.Holder) {
			received = append(received, ctx)
		}
		callers := []struct {
			name   string
			base   context.Context
			tenant string
			want   string
		}{
			{"a caller in the tenant", tenantCtx, "acme", "acme"},
			{"a caller across tenants", tm.seeded(t), "acme", "acme"},
			{"a tenant the roster does not know", tm.seeded(t), "ghost", ""},
		}
		for _, c := range callers {
			received = nil
			caller, cancel := context.WithCancel(c.base)
			err := changesBump(caller, tm, c.tenant, false, changesAgentA)
			cancel()
			if err != nil {
				t.Fatalf("%s: bump: %v", c.name, err)
			}
			if len(received) != 1 {
				t.Fatalf("%s: the listener was called %d times, want 1", c.name, len(received))
			}
			ctx := received[0]
			if ctx.Err() != nil || ctx.Done() != nil {
				t.Errorf("%s: the listener's context ends with the caller's: err %v", c.name, ctx.Err())
			}
			got, _ := tenant.FromContext(ctx)
			if string(got) != c.want {
				t.Errorf("%s: the listener's context carries tenant %q, want %q", c.name, got, c.want)
			}
		}
		warned := logs.String()
		if strings.Count(warned, "level=WARN") != 1 || !strings.Contains(warned, "tenant_id=ghost") {
			t.Errorf("logs = %q, want one Warn naming tenant ghost", warned)
		}
	})
}

// TestChangesStageUsesOutbox checks that with an outbox the event is staged in
// the caller's transaction, is gone with a rollback, publishes nothing on the
// bus, and that the outbox's error comes back as it is.
func TestChangesStageUsesOutbox(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		box := &changesOutbox{}
		tm := newChangesManager(t, e, withOutbox(box))
		bus := &changesBus{}
		tm.m.bus = bus
		ctx := tm.enter(t, "acme")
		stage := func(id string, rollback bool) error {
			return tm.m.transact(ctx, func(tx *gorm.DB) error {
				if err := tm.m.changes.stage(tx, event.Event{ID: id, Type: credential.EventCredentialInvalidated, TenantID: "acme"}); err != nil {
					return err
				}
				if rollback {
					return errChangesRollback
				}
				return nil
			})
		}

		if err := stage("kept", false); err != nil {
			t.Fatalf("stage: %v", err)
		}
		if err := stage("dropped", true); !errors.Is(err, errChangesRollback) {
			t.Fatalf("rolled-back stage = %v, want the rollback", err)
		}
		if got := changesReclaimIDs(t, tm); !slices.Equal(got, []string{"kept"}) {
			t.Errorf("staged rows = %v, want only the committed one", got)
		}
		if n := box.staged.count(); n != 2 {
			t.Errorf("the outbox staged %d events, want 2", n)
		}
		if n := bus.published.count(); n != 0 {
			t.Errorf("the bus published %d events beside the outbox", n)
		}

		refusal := errors.New("the outbox refuses")
		box.err = refusal
		if err := stage("refused", false); err != refusal { //nolint:errorlint // the error must come back unwrapped
			t.Errorf("stage with a failing outbox = %v, want the outbox's error itself", err)
		}
		if got := changesReclaimIDs(t, tm); !slices.Equal(got, []string{"kept"}) {
			t.Errorf("staged rows after a refusal = %v, want only the committed one", got)
		}
	})
}

// TestChangesStagePublishesAfterCommit checks that without an outbox the event
// is published on the bus once after the commit, on a context the caller's
// cancellation does not end, not at all on a rollback, and that a failed
// publication is logged and not returned.
func TestChangesStagePublishesAfterCommit(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm := newChangesManager(t, e)
		bus := &changesBus{}
		tm.m.bus = bus
		logs := changesLogs(tm)
		tenantCtx := tm.enter(t, "acme")
		evt := event.Event{ID: "e1", Type: credential.EventCredentialInvalidated, TenantID: "acme"}
		stage := func(rollback bool) error {
			caller, cancel := context.WithCancel(tenantCtx)
			defer cancel()
			before := bus.published.count()
			return tm.m.transact(caller, func(tx *gorm.DB) error {
				if err := tm.m.changes.stage(tx, evt); err != nil {
					return err
				}
				if n := bus.published.count() - before; n != 0 {
					t.Errorf("the bus published %d events before the commit", n)
				}
				if rollback {
					return errChangesRollback
				}
				return nil
			})
		}

		if err := stage(true); !errors.Is(err, errChangesRollback) {
			t.Fatalf("rolled-back stage = %v, want the rollback", err)
		}
		if n := bus.published.count(); n != 0 {
			t.Errorf("the bus published %d events for a rolled-back stage", n)
		}

		if err := stage(false); err != nil {
			t.Fatalf("stage: %v", err)
		}
		published := bus.published.all()
		if len(published) != 1 || published[0].Event.ID != evt.ID {
			t.Fatalf("published = %v, want the event once", published)
		}
		if ctx := published[0].Ctx; ctx.Err() != nil || ctx.Done() != nil {
			t.Errorf("the publication's context ends with the caller's: err %v", ctx.Err())
		}

		bus.err = errors.New("the bus is down")
		if err := stage(false); err != nil {
			t.Errorf("stage with a failing bus = %v, want nil", err)
		}
		if n := bus.published.count(); n != 2 {
			t.Errorf("the bus was asked %d times, want 2", n)
		}
		warned := logs.String()
		if strings.Count(warned, "level=WARN") != 1 ||
			!strings.Contains(warned, "event="+credential.EventCredentialInvalidated) || !strings.Contains(warned, "tenant_id=acme") {
			t.Errorf("logs = %q, want one Warn naming the event and the tenant", warned)
		}

		plain := tm.m.db.WithContext(tenantCtx).Transaction(func(tx *gorm.DB) error {
			return tm.m.changes.stage(tx, evt)
		})
		if !errors.Is(plain, errCommitActionOutsideTransact) {
			t.Errorf("stage on a transaction transact did not open = %v, want errCommitActionOutsideTransact", plain)
		}
		if n := bus.published.count(); n != 2 {
			t.Errorf("the bus was asked %d times after a refused stage, want 2", n)
		}
	})
}

// TestChangesStageWithoutBusOrOutbox checks that with neither an outbox nor a
// bus stage does nothing and answers nil.
func TestChangesStageWithoutBusOrOutbox(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm := newChangesManager(t, e)
		ctx := tm.enter(t, "acme")
		evt := event.Event{ID: "e1", Type: credential.EventCredentialInvalidated, TenantID: "acme"}

		if err := tm.m.changes.stage(nil, evt); err != nil {
			t.Errorf("stage on no transaction = %v, want nil", err)
		}
		plain := tm.m.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			return tm.m.changes.stage(tx, evt)
		})
		if plain != nil {
			t.Errorf("stage on a transaction transact did not open = %v, want nil", plain)
		}
		var actions int
		err := tm.m.transact(ctx, func(tx *gorm.DB) error {
			if err := tm.m.changes.stage(tx, evt); err != nil {
				return err
			}
			collected, _ := tx.Statement.Context.Value(commitActionsKey{}).(*commitActions)
			if collected == nil {
				t.Fatal("the transaction carries no collector")
			}
			collected.mu.Lock()
			defer collected.mu.Unlock()
			actions = len(collected.actions)
			return nil
		})
		if err != nil {
			t.Fatalf("stage: %v", err)
		}
		if actions != 0 {
			t.Errorf("stage registered %d actions, want none", actions)
		}
		if got := changesReclaimIDs(t, tm); len(got) != 0 {
			t.Errorf("stage wrote rows %v, want none", got)
		}
	})
}

// TestChangesAfterCommitRunsOnceInOrder checks that afterCommit's functions
// run after the commit, once each and in registration order, never on a
// rollback, and are refused on a transaction transact did not open.
func TestChangesAfterCommitRunsOnceInOrder(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm := newChangesManager(t, e)
		ctx := tm.enter(t, "acme")
		var ran []string
		register := func(rollback bool, labels ...string) error {
			return tm.m.transact(ctx, func(tx *gorm.DB) error {
				for _, label := range labels {
					if err := tm.m.changes.afterCommit(tx, func() { ran = append(ran, label) }); err != nil {
						return err
					}
				}
				if len(ran) != 0 {
					t.Errorf("functions ran before the commit: %v", ran)
				}
				if rollback {
					return errChangesRollback
				}
				return nil
			})
		}

		if err := register(true, "dropped"); !errors.Is(err, errChangesRollback) {
			t.Fatalf("rolled-back registration = %v, want the rollback", err)
		}
		if len(ran) != 0 {
			t.Errorf("functions ran after a rollback: %v", ran)
		}
		if err := register(false, "first", "second", "third"); err != nil {
			t.Fatalf("registration: %v", err)
		}
		if want := []string{"first", "second", "third"}; !slices.Equal(ran, want) {
			t.Errorf("ran %v, want %v", ran, want)
		}

		plain := tm.m.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			return tm.m.changes.afterCommit(tx, func() { ran = append(ran, "plain") })
		})
		if !errors.Is(plain, errCommitActionOutsideTransact) {
			t.Errorf("afterCommit on a transaction transact did not open = %v, want errCommitActionOutsideTransact", plain)
		}
		if want := []string{"first", "second", "third"}; !slices.Equal(ran, want) {
			t.Errorf("ran %v after a refused registration, want %v", ran, want)
		}
	})
}
