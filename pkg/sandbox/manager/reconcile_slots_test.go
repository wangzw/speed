package manager

import (
	"context"
	"errors"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/sandbox"
	"github.com/vislake/speed/pkg/tenant"
)

// reconcileSeedSlotCounts writes the recorded running count of each scope.
func reconcileSeedSlotCounts(t *testing.T, tm *testManager, counts map[string]int64) {
	t.Helper()
	for scope, running := range counts {
		if err := tm.seeded(t).Create(&slotRow{Scope: scope, Running: running}).Error; err != nil {
			t.Fatalf("seeding the slot count of %q: %v", scope, err)
		}
	}
}

// reconcileSlotCounts reads every recorded count back.
func reconcileSlotCounts(t *testing.T, tm *testManager) map[string]int64 {
	t.Helper()
	var rows []slotRow
	if err := tm.seeded(t).Find(&rows).Error; err != nil {
		t.Fatalf("reading the slot counts: %v", err)
	}
	out := make(map[string]int64, len(rows))
	for _, row := range rows {
		out[row.Scope] = row.Running
	}
	return out
}

// reconcileSeedHeldSlotSandboxes seeds two running and one suspended row of acme, one
// running row and a tombstone of beta, each with a lease that has not ended so
// that no step but the count check touches them.
func reconcileSeedHeldSlotSandboxes(t *testing.T, tm *testManager) {
	t.Helper()
	for _, s := range []struct {
		tenantID tenant.ID
		id       string
		state    string
	}{
		{tablesTestTenant, "run-a1", rowStateRunning},
		{tablesTestTenant, "run-a2", rowStateRunning},
		{tablesTestTenant, "sus-a", rowStateSuspended},
		{reconcileOtherTenant, "run-b", rowStateRunning},
		{reconcileOtherTenant, "dead-b", rowStateDestroyed},
	} {
		seedReconcileSandbox(t, tm, s.tenantID, s.id, s.state)
		reconcileLeaseSandbox(t, tm, s.tenantID, s.id, time.Hour)
	}
}

// TestReconcileOnceCorrectsSlotCounts checks that a round rewrites the
// deployment-wide and per-tenant slot counts to the number of running sandboxes
// actually present and logs each correction as a warning.
func TestReconcileOnceCorrectsSlotCounts(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		h := newReconcileHarness(t, e)
		reconcileSeedHeldSlotSandboxes(t, h.testManager)
		reconcileSeedSlotCounts(t, h.testManager, map[string]int64{
			deploymentScope:              7,
			string(tablesTestTenant):     0,
			string(reconcileOtherTenant): 5,
		})

		if err := h.round(t); err != nil {
			t.Fatalf("reconcileOnce: %v", err)
		}
		want := map[string]int64{deploymentScope: 3, string(tablesTestTenant): 2, string(reconcileOtherTenant): 1}
		for scope, running := range reconcileSlotCounts(t, h.testManager) {
			if running != want[scope] {
				t.Errorf("slot count of %q = %d, want %d", scope, running, want[scope])
			}
		}
		lines := h.logs.withMessage(t, reconcileSlotsMessage)
		if len(lines) != 3 {
			t.Fatalf("got %d correction lines, want 3: %+v", len(lines), lines)
		}
		recorded := map[string]float64{deploymentScope: 7, string(tablesTestTenant): 0, string(reconcileOtherTenant): 5}
		for _, line := range lines {
			scope, _ := line.Fields["scope"].(string)
			if line.Level != "WARN" || line.Fields["recorded"] != recorded[scope] || line.Fields["actual"] != float64(want[scope]) {
				t.Errorf("correction line of %q = %+v, want WARN recorded %v actual %d", scope, line, recorded[scope], want[scope])
			}
		}
		if got := h.actionCount(t, reconcileStepSlotsCorrected); got != 3 {
			t.Errorf("slots-corrected actions = %d, want 3", got)
		}
	})
}

// TestReconcileOnceLeavesMatchingSlotCounts checks that slot counts already
// equal to the running sandboxes are left unchanged and not logged.
func TestReconcileOnceLeavesMatchingSlotCounts(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		h := newReconcileHarness(t, e)
		reconcileSeedHeldSlotSandboxes(t, h.testManager)
		counts := map[string]int64{deploymentScope: 3, string(tablesTestTenant): 2, string(reconcileOtherTenant): 1}
		reconcileSeedSlotCounts(t, h.testManager, counts)

		if err := h.round(t); err != nil {
			t.Fatalf("reconcileOnce: %v", err)
		}
		for scope, running := range reconcileSlotCounts(t, h.testManager) {
			if running != counts[scope] {
				t.Errorf("slot count of %q = %d, want %d unchanged", scope, running, counts[scope])
			}
		}
		if lines := h.logs.withMessage(t, reconcileSlotsMessage); len(lines) != 0 {
			t.Errorf("matching counts logged %+v", lines)
		}
		if got := h.actionCount(t, reconcileStepSlotsCorrected); got != 0 {
			t.Errorf("slots-corrected actions = %d, want 0", got)
		}
	})
}

// TestReconcileOnceLeavesMissingSlotRowsAlone checks that a scope with running
// sandboxes but no slot row gets no row created by the round.
func TestReconcileOnceLeavesMissingSlotRowsAlone(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		h := newReconcileHarness(t, e)
		reconcileSeedHeldSlotSandboxes(t, h.testManager)
		reconcileSeedSlotCounts(t, h.testManager, map[string]int64{string(tablesTestTenant): 2})

		if err := h.round(t); err != nil {
			t.Fatalf("reconcileOnce: %v", err)
		}
		if got := reconcileSlotCounts(t, h.testManager); len(got) != 1 || got[string(tablesTestTenant)] != 2 {
			t.Errorf("slot rows = %v, want only acme at 2", got)
		}
	})
}

// TestReconcileOnceChecksSlotsAfterDispositions checks that slot counts are
// compared after the round's other steps have run, so a sandbox suspended by an
// earlier step is not counted as running.
func TestReconcileOnceChecksSlotsAfterDispositions(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		h := newReconcileHarness(t, e)
		seedReconcileSandbox(t, h.testManager, tablesTestTenant, "run-a", rowStateRunning)
		reconcileLeaseSandbox(t, h.testManager, tablesTestTenant, "run-a", time.Hour)
		reconcileSeedSlotCounts(t, h.testManager, map[string]int64{deploymentScope: 1, string(tablesTestTenant): 1})

		// A disposition that suspends a sandbox without touching the slot
		// counts, as a real suspension does through the fake slot keeper.
		reconcileObserving(h.testManager, nil, "orphan")
		h.runtime.removeFn = func(context.Context, string) error {
			return h.seeded(t).Exec(`UPDATE `+sandboxesTable+` SET state = ? WHERE id = ?`,
				string(sandbox.StateSuspended), "run-a").Error
		}

		if err := h.round(t); err != nil {
			t.Fatalf("reconcileOnce: %v", err)
		}
		for scope, running := range reconcileSlotCounts(t, h.testManager) {
			if running != 0 {
				t.Errorf("slot count of %q = %d, want 0 after the suspension", scope, running)
			}
		}
		if got := h.actionCount(t, reconcileStepSlotsCorrected); got != 2 {
			t.Errorf("slots-corrected actions = %d, want 2", got)
		}
	})
}

// TestReconcileOnceReturnsSlotListingFailure checks that a failure to read the
// slot table fails the round with that error.
func TestReconcileOnceReturnsSlotListingFailure(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		h := newReconcileHarness(t, e)
		boom := errors.New("slot table unreadable")
		err := h.m.db.Callback().Query().Before("gorm:query").Register("test:fail-slot-listing", func(tx *gorm.DB) {
			if tx.Statement.Table == slotsTable {
				_ = tx.AddError(boom)
			}
		})
		if err != nil {
			t.Fatalf("registering the failing query callback: %v", err)
		}

		if err := h.round(t); !errors.Is(err, boom) {
			t.Fatalf("reconcileOnce = %v, want an error wrapping %v", err, boom)
		}
	})
}
