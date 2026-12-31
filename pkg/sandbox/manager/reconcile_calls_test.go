package manager

import (
	"slices"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/tenant"
)

// seedReconcileCallsSandbox inserts a sandbox of the tenant in the given state
// that takes outbound calls, has a published address written and carries no
// calls mark.
func seedReconcileCallsSandbox(t *testing.T, tm *testManager, tenantID tenant.ID, id, state string) {
	t.Helper()
	seedReconcileSandbox(t, tm, tenantID, id, state)
	reconcileWritePublished(t, tm, tenantID, id, "[]")
	err := tm.seeded(t).Exec(`UPDATE `+sandboxesTable+` SET calls = ? WHERE tenant_id = ? AND id = ?`,
		true, string(tenantID), id).Error
	if err != nil {
		t.Fatalf("declaring calls on %s: %v", id, err)
	}
}

// reconcileCallsMarkSandbox gives a row a calls mark that ends offset after
// the database's own present reading; a negative offset is a mark that has
// ended.
func reconcileCallsMarkSandbox(t *testing.T, tm *testManager, tenantID tenant.ID, id string, offset time.Duration) {
	t.Helper()
	err := tm.seeded(t).Exec(`UPDATE `+sandboxesTable+` SET calls_holder = 'someone', calls_lease_until = `+
		tm.m.stmts.Now+` + ? WHERE tenant_id = ? AND id = ?`, offset.Milliseconds(), string(tenantID), id).Error
	if err != nil {
		t.Fatalf("setting the calls mark of %s: %v", id, err)
	}
}

// reconcileCallsStarted returns the sandboxes the fake callsServer was asked to
// serve, as "tenant/id" in sorted order.
func reconcileCallsStarted(tm *testManager) []string {
	var out []string
	for _, call := range tm.calls.startCalls.all() {
		out = append(out, call.TenantID+"/"+call.SandboxID)
	}
	slices.Sort(out)
	return out
}

// TestReconcileServesCalls checks that a round starts serve-calls once for each
// running sandbox that takes calls and has no valid mark, whichever tenant it
// belongs to, and counts one serve-calls action per start.
func TestReconcileServesCalls(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		h := newReconcileHarness(t, e)
		seedReconcileCallsSandbox(t, h.testManager, tablesTestTenant, "free", rowStateRunning)
		seedReconcileCallsSandbox(t, h.testManager, reconcileOtherTenant, "lapsed", rowStateRunning)
		reconcileCallsMarkSandbox(t, h.testManager, reconcileOtherTenant, "lapsed", -time.Minute)
		reconcileObserving(h.testManager, []string{"free", "lapsed"})

		if err := h.round(t); err != nil {
			t.Fatalf("reconcileOnce: %v", err)
		}
		want := []string{string(reconcileOtherTenant) + "/lapsed", string(tablesTestTenant) + "/free"}
		slices.Sort(want)
		if got := reconcileCallsStarted(h.testManager); !slices.Equal(got, want) {
			t.Errorf("serve-calls started for %v, want %v", got, want)
		}
		if got := len(h.calls.startCalls.all()); got != 2 {
			t.Errorf("start was called %d times, want once for each of the two sandboxes", got)
		}
		if got := h.actionCount(t, reconcileStepServeCalls); got != 2 {
			t.Errorf("serve-calls actions = %d, want 2", got)
		}
		if got := len(h.logs.withMessage(t, reconcileFailureMessage)); got != 0 {
			t.Errorf("%d failure lines, want none", got)
		}
	})
}

// TestReconcileSkipsHeldCalls checks that a round leaves alone every row that
// does not need serve-calls: one that does not take calls, one whose mark is
// still valid, a suspended one, one whose compute instance is not running and
// a tombstone.
func TestReconcileSkipsHeldCalls(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		h := newReconcileHarness(t, e)
		seedReconcileCallsSandbox(t, h.testManager, tablesTestTenant, "no-calls", rowStateRunning)
		if err := h.seeded(t).Exec(`UPDATE `+sandboxesTable+` SET calls = ? WHERE id = ?`, false, "no-calls").Error; err != nil {
			t.Fatalf("clearing calls: %v", err)
		}
		seedReconcileCallsSandbox(t, h.testManager, tablesTestTenant, "marked", rowStateRunning)
		reconcileCallsMarkSandbox(t, h.testManager, tablesTestTenant, "marked", time.Hour)
		seedReconcileCallsSandbox(t, h.testManager, tablesTestTenant, "asleep", rowStateSuspended)
		seedReconcileCallsSandbox(t, h.testManager, tablesTestTenant, "gone-instance", rowStateRunning)
		seedReconcileCallsSandbox(t, h.testManager, tablesTestTenant, "tomb", rowStateDestroyed)
		reconcileObserving(h.testManager, []string{"no-calls", "marked", "asleep"})

		if err := h.round(t); err != nil {
			t.Fatalf("reconcileOnce: %v", err)
		}
		if got := h.calls.startCalls.all(); len(got) != 0 {
			t.Errorf("start calls = %+v, want none", got)
		}
		if got := h.actionCount(t, reconcileStepServeCalls); got != 0 {
			t.Errorf("serve-calls actions = %d, want 0", got)
		}
		if got := h.actionCount(t, reconcileStepSuspendLost); got != 1 {
			t.Errorf("suspend-lost actions = %d, want 1 for gone-instance, which proves the row was reached", got)
		}
	})
}

// TestReconcileServesCallsAlongsideOtherSteps checks that serve-calls does not
// depend on the row's other disposition: a row whose address is unwritten gets
// both steps, and a row someone holds the lease of still gets serve-calls.
func TestReconcileServesCallsAlongsideOtherSteps(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		h := newReconcileRunningHarness(t, e)
		seedReconcileCallsSandbox(t, h.testManager, tablesTestTenant, "unpublished", rowStateRunning)
		seedReconcileCallsSandbox(t, h.testManager, tablesTestTenant, "leased", rowStateRunning)
		for _, id := range []string{"unpublished", "leased"} {
			if err := h.seeded(t).Exec(`UPDATE `+sandboxesTable+` SET published = NULL WHERE id = ?`, id).Error; err != nil {
				t.Fatalf("clearing published of %s: %v", id, err)
			}
		}
		reconcileLeaseSandbox(t, h.testManager, tablesTestTenant, "leased", time.Hour)
		reconcileObserving(h.testManager, []string{"unpublished", "leased"})

		if err := h.round(t); err != nil {
			t.Fatalf("reconcileOnce: %v", err)
		}
		want := []string{string(tablesTestTenant) + "/leased", string(tablesTestTenant) + "/unpublished"}
		if got := reconcileCallsStarted(h.testManager); !slices.Equal(got, want) {
			t.Errorf("serve-calls started for %v, want %v", got, want)
		}
		ensures := h.runtime.ensureCalls.all()
		if len(ensures) != 1 || ensures[0].SandboxID != "unpublished" {
			t.Errorf("Ensure calls = %+v, want only the unpublished sandbox", ensures)
		}
		if got := h.actionCount(t, reconcileStepEnsurePublished); got != 1 {
			t.Errorf("ensure-published actions = %d, want 1", got)
		}
		if got := h.actionCount(t, reconcileStepServeCalls); got != 2 {
			t.Errorf("serve-calls actions = %d, want 2", got)
		}
		if got := len(h.logs.withMessage(t, reconcileFailureMessage)); got != 0 {
			t.Errorf("%d failure lines, want none", got)
		}
	})
}
