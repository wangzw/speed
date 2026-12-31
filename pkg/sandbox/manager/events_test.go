package manager

import (
	"errors"
	"testing"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/event"
	"github.com/vislake/speed/pkg/event/outbox"
	"github.com/vislake/speed/pkg/sandbox"
)

// stageInTransaction stages one event in a transaction of tm's database and
// returns the error that ends it: the commit when the staging succeeded and
// commit is true, otherwise a rollback.
func stageInTransaction(t *testing.T, tm *testManager, commit bool, eventType, sandboxID string,
	reason sandbox.SuspendReason,
) error {
	t.Helper()
	errRollback := errors.New("rolled back by the test")
	err := tm.seeded(t).Transaction(func(tx *gorm.DB) error {
		if err := tm.m.stageStateEvent(tx, string(tablesTestTenant), eventType, sandboxID, reason); err != nil {
			return err
		}
		if !commit {
			return errRollback
		}
		return nil
	})
	if errors.Is(err, errRollback) {
		return nil
	}
	return err
}

// TestStageStateEvent checks that the method stages one event with the given
// type and tenant, whose payload decodes to a sandbox.StateChanged: the
// suspended event carries its reason, and the resumed and destroyed events
// encode no reason key even when handed one.
func TestStageStateEvent(t *testing.T) {
	cases := []struct {
		eventType  string
		reason     sandbox.SuspendReason
		wantReason sandbox.SuspendReason
	}{
		{sandbox.EventStateSuspended, sandbox.SuspendForced, sandbox.SuspendForced},
		{sandbox.EventStateResumed, sandbox.SuspendRequested, ""},
		{sandbox.EventStateDestroyed, "", ""},
	}
	forEachEngine(t, func(t *testing.T, e engine) {
		tm := newTestManager(t, e, withOutbox())
		if tm.m.outbox != outbox.Outbox(tm.outbox) {
			t.Fatal("withOutbox did not assemble the fake outbox")
		}
		for _, tc := range cases {
			if err := stageInTransaction(t, tm, true, tc.eventType, "sbx-1", tc.reason); err != nil {
				t.Fatalf("staging %s: %v", tc.eventType, err)
			}
		}

		staged := tm.outbox.staged(t)
		if len(staged) != len(cases) {
			t.Fatalf("staged %d events, want %d", len(staged), len(cases))
		}
		for i, tc := range cases {
			evt := staged[i]
			if evt.Type != tc.eventType || evt.TenantID != string(tablesTestTenant) {
				t.Errorf("event %d = type %q tenant %q, want %q and %q",
					i, evt.Type, evt.TenantID, tc.eventType, tablesTestTenant)
			}
			var got sandbox.StateChanged
			if err := event.DecodePayload(evt.Payload, &got); err != nil {
				t.Fatalf("decoding the payload of %s: %v", tc.eventType, err)
			}
			if want := (sandbox.StateChanged{SandboxID: "sbx-1", Reason: tc.wantReason}); got != want {
				t.Errorf("payload of %s = %+v, want %+v", tc.eventType, got, want)
			}
			fields, ok := event.PayloadFields(evt.Payload)
			if !ok {
				t.Fatalf("payload of %s has no fields", tc.eventType)
			}
			if _, has := fields["reason"]; has != (tc.wantReason != "") {
				t.Errorf("payload of %s has reason key = %v, want %v", tc.eventType, has, tc.wantReason != "")
			}
		}
	})
}

// TestStageStateEventRollsBack checks that an event staged in a transaction is
// visible to that transaction, is gone once it rolls back, and stays once it
// commits.
func TestStageStateEventRollsBack(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm := newTestManager(t, e, withOutbox())

		errRollback := errors.New("rolled back by the test")
		err := tm.seeded(t).Transaction(func(tx *gorm.DB) error {
			if err := tm.m.stageStateEvent(tx, string(tablesTestTenant), sandbox.EventStateDestroyed, "sbx-1", ""); err != nil {
				return err
			}
			if inside := tm.outbox.stagedIn(t, tx); len(inside) != 1 {
				t.Errorf("events visible inside the transaction = %d, want 1", len(inside))
			}
			return errRollback
		})
		if !errors.Is(err, errRollback) {
			t.Fatalf("transaction = %v, want the rollback error", err)
		}
		if after := tm.outbox.staged(t); len(after) != 0 {
			t.Fatalf("events after a rollback = %d, want none", len(after))
		}

		if err := stageInTransaction(t, tm, true, sandbox.EventStateDestroyed, "sbx-1", ""); err != nil {
			t.Fatalf("committing transaction: %v", err)
		}
		if after := tm.outbox.staged(t); len(after) != 1 || after[0].Type != sandbox.EventStateDestroyed {
			t.Fatalf("events after a commit = %+v, want the destroyed event", after)
		}
	})
}

// TestStageWithoutOutbox checks that a manager without an outbox stages
// nothing and returns nil, with or without a transaction.
func TestStageWithoutOutbox(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm := newTestManager(t, e)
		if tm.m.outbox != nil || tm.outbox != nil {
			t.Fatal("newTestManager assembled an outbox without being asked to")
		}
		// A table nobody stages into proves that nothing was written.
		witness := newFakeTxOutbox(t, tm.m.db)

		for _, eventType := range []string{sandbox.EventStateSuspended, sandbox.EventStateResumed, sandbox.EventStateDestroyed} {
			if err := stageInTransaction(t, tm, true, eventType, "sbx-1", sandbox.SuspendRequested); err != nil {
				t.Errorf("staging %s in a transaction: %v", eventType, err)
			}
			if err := tm.m.stageStateEvent(tm.seeded(t), string(tablesTestTenant), eventType, "sbx-1", ""); err != nil {
				t.Errorf("staging %s outside a transaction: %v", eventType, err)
			}
		}
		if got := witness.staged(t); len(got) != 0 {
			t.Errorf("events left behind = %+v, want none", got)
		}
	})
}

// TestStageFailureFailsTransaction checks that an outbox that refuses the
// event makes the method return its error, wrapped and matching no sentinel,
// so that a transaction returning it rolls back the row change beside it.
func TestStageFailureFailsTransaction(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm := newTestManager(t, e, withOutbox())
		seeded := seedSandbox(t, tm, "sbx-1")
		refused := errors.New("outbox refused the event")
		tm.outbox.failWith(refused)

		err := tm.seeded(t).Transaction(func(tx *gorm.DB) error {
			update := tx.Exec("UPDATE sandboxes SET generation = ? WHERE tenant_id = ? AND id = ?",
				seeded.Generation+1, string(tablesTestTenant), seeded.ID)
			if update.Error != nil {
				return update.Error
			}
			return tm.m.stageStateEvent(tx, string(tablesTestTenant), sandbox.EventStateSuspended, seeded.ID, sandbox.SuspendRequested)
		})
		if !errors.Is(err, refused) {
			t.Fatalf("transaction = %v, want one wrapping the outbox's error", err)
		}
		if got := outcomeOf(err); got != outcomeInternal {
			t.Errorf("outcome of the error = %q, want %q: it must wrap no sentinel", got, outcomeInternal)
		}
		if got := tm.outbox.attempts.all(); len(got) != 1 {
			t.Errorf("staging attempts = %d, want 1", len(got))
		}
		if got := tm.outbox.staged(t); len(got) != 0 {
			t.Errorf("events staged = %+v, want none", got)
		}
		row, err := storedSandbox(t, tm, seeded.ID)
		if err != nil {
			t.Fatalf("reading the sandbox: %v", err)
		}
		if row.Generation != seeded.Generation {
			t.Errorf("generation = %d after the failed transaction, want %d: the row change was not rolled back",
				row.Generation, seeded.Generation)
		}
	})
}

// TestFakeOutboxRefusesSessionOutsideTransaction checks that the fake outbox
// answers outbox.ErrNoTransaction, and stores nothing, for a nil session, the
// database handle and a session derived from it, as the real outbox does.
func TestFakeOutboxRefusesSessionOutsideTransaction(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm := newTestManager(t, e, withOutbox())
		evt := event.Event{
			Type: sandbox.EventStateResumed, TenantID: string(tablesTestTenant),
			Payload: sandbox.StateChanged{SandboxID: "sbx-1"},
		}
		sessions := map[string]*gorm.DB{
			"nil":     nil,
			"handle":  tm.m.db,
			"derived": tm.m.db.Session(&gorm.Session{NewDB: true}),
		}
		for name, session := range sessions {
			if err := tm.outbox.Stage(session, evt); !errors.Is(err, outbox.ErrNoTransaction) {
				t.Errorf("Stage on the %s session = %v, want outbox.ErrNoTransaction", name, err)
			}
		}
		if got := tm.outbox.staged(t); len(got) != 0 {
			t.Errorf("events stored = %+v, want none", got)
		}
		if got := tm.outbox.attempts.all(); len(got) != 0 {
			t.Errorf("attempts recorded outside a transaction = %d, want 0", len(got))
		}
	})
}
