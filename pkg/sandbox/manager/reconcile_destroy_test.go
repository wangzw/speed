package manager

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/sandbox"
	"github.com/vislake/speed/pkg/tenant"
)

// reconcileCatalog answers Get from a status table and counts the questions.
type reconcileCatalog struct {
	tenant.Catalog
	mu       sync.Mutex
	statuses map[tenant.ID]tenant.Status
	failing  map[tenant.ID]error
	asked    map[tenant.ID]int
}

func newReconcileCatalog(statuses map[tenant.ID]tenant.Status) *reconcileCatalog {
	return &reconcileCatalog{statuses: statuses, failing: map[tenant.ID]error{}, asked: map[tenant.ID]int{}}
}

func (c *reconcileCatalog) Get(_ context.Context, id tenant.ID) (tenant.Tenant, bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.asked[id]++
	if err := c.failing[id]; err != nil {
		return tenant.Tenant{}, false, err
	}
	status, ok := c.statuses[id]
	return tenant.Tenant{ID: id, Status: status}, ok, nil
}

func (c *reconcileCatalog) timesAsked(id tenant.ID) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.asked[id]
}

func reconcileSortedRefs(refs []sandboxRef) []sandboxRef {
	out := slices.Clone(refs)
	slices.SortFunc(out, func(a, b sandboxRef) int { return strings.Compare(a.ID, b.ID) })
	return out
}

// TestReconcileOnceDestroysSandboxesOfDeletedTenant checks that a round
// destroys the unleased sandboxes of a deleted tenant without leasing or
// refreshing them, and leaves a live tenant's alone.
func TestReconcileOnceDestroysSandboxesOfDeletedTenant(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		catalog := newReconcileCatalog(map[tenant.ID]tenant.Status{
			tablesTestTenant:     tenant.StatusActive,
			reconcileOtherTenant: tenant.StatusDeleted,
		})
		h := newReconcileHarness(t, e, withCatalog(catalog))
		seedReconcileSandbox(t, h.testManager, tablesTestTenant, "live-a", rowStateRunning)
		// live-a's addresses are written, so the live tenant's sandbox needs
		// nothing and takes no lease.
		if err := h.seeded(t).Exec(`UPDATE ` + sandboxesTable + ` SET published = '[]' WHERE id = 'live-a'`).Error; err != nil {
			t.Fatalf("writing the published addresses of live-a: %v", err)
		}
		seedReconcileSandbox(t, h.testManager, reconcileOtherTenant, "run-b", rowStateRunning)
		seedReconcileSandbox(t, h.testManager, reconcileOtherTenant, "sus-b", rowStateSuspended)
		seedReconcileSandbox(t, h.testManager, reconcileOtherTenant, "held-b", rowStateRunning)
		reconcileLeaseSandbox(t, h.testManager, reconcileOtherTenant, "held-b", time.Hour)
		seedReconcileCommand(t, h.testManager, reconcileOtherTenant, "run-b", "cmd-b")
		seedReconcileCommand(t, h.testManager, reconcileOtherTenant, "sus-b", "cmd-sus-b")
		// run-b's instance is gone and sus-b's is running: with a live tenant
		// they would be suspended and released.
		reconcileObserving(h.testManager, []string{"live-a", "sus-b", "held-b"})

		if err := h.round(t); err != nil {
			t.Fatalf("reconcileOnce: %v", err)
		}
		want := []sandboxRef{{string(reconcileOtherTenant), "run-b"}, {string(reconcileOtherTenant), "sus-b"}}
		if got := reconcileSortedRefs(h.destroyer.destroyCalls.all()); !slices.Equal(got, want) {
			t.Errorf("destroy calls = %+v, want %+v", got, want)
		}
		if got := catalog.timesAsked(reconcileOtherTenant); got != 1 {
			t.Errorf("the roster was asked about the deleted tenant %d times, want once", got)
		}
		if got := catalog.timesAsked(tablesTestTenant); got != 1 {
			t.Errorf("the roster was asked about the live tenant %d times, want once", got)
		}
		if got := len(h.leaser.acquireCalls.all()); got != 0 {
			t.Errorf("acquire was called %d times, want 0", got)
		}
		if got := len(h.refresher.refreshCalls.all()); got != 0 {
			t.Errorf("refresh was called %d times, want 0", got)
		}
		if got := h.actionCount(t, reconcileStepDestroyTenantDelete); got != 2 {
			t.Errorf("destroy-tenant-deleted actions = %d, want 2", got)
		}
		for _, step := range []string{reconcileStepSuspendLost, reconcileStepRelease, reconcileStepCommandsLost} {
			if got := h.actionCount(t, step); got != 0 {
				t.Errorf("%s actions = %d, want 0", step, got)
			}
		}
		infos := h.logs.withMessage(t, reconcileDeletedTenantMessage)
		if len(infos) != 2 {
			t.Fatalf("info lines = %+v, want two", infos)
		}
		ids := make([]string, 0, 2)
		for _, line := range infos {
			if line.Level != "INFO" || line.Fields["tenant_id"] != string(reconcileOtherTenant) {
				t.Errorf("info line = %+v, want Info with tenant_id %s", line, reconcileOtherTenant)
			}
			ids = append(ids, line.Fields["sandbox_id"].(string))
		}
		slices.Sort(ids)
		if !slices.Equal(ids, []string{"run-b", "sus-b"}) {
			t.Errorf("info lines name %v, want run-b and sus-b", ids)
		}
	})
}

// TestReconcileDestroysDeletedTenantStagesEvent checks that the destroy a round
// performs for a deleted tenant stages one destroyed event per sandbox, carrying
// that tenant, and none for the sandbox of a live tenant.
func TestReconcileDestroysDeletedTenantStagesEvent(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		catalog := newReconcileCatalog(map[tenant.ID]tenant.Status{
			tablesTestTenant:     tenant.StatusActive,
			reconcileOtherTenant: tenant.StatusDeleted,
		})
		h := newReconcileHarness(t, e, withCatalog(catalog), withOutbox(), withRealSeam("leaser", "destroyer"))
		seedReconcileSandbox(t, h.testManager, tablesTestTenant, "live-a", rowStateRunning)
		if err := h.seeded(t).Exec(`UPDATE ` + sandboxesTable + ` SET published = '[]' WHERE id = 'live-a'`).Error; err != nil {
			t.Fatalf("writing the published addresses of live-a: %v", err)
		}
		seedReconcileSandbox(t, h.testManager, reconcileOtherTenant, "run-b", rowStateRunning)
		seedReconcileSandbox(t, h.testManager, reconcileOtherTenant, "sus-b", rowStateSuspended)
		reconcileObserving(h.testManager, []string{"live-a", "sus-b"})

		if err := h.round(t); err != nil {
			t.Fatalf("reconcileOnce: %v", err)
		}
		got := destroyStaged(t, h.outbox)
		slices.SortFunc(got, func(a, b destroyStagedEvent) int { return strings.Compare(a.SandboxID, b.SandboxID) })
		want := []destroyStagedEvent{
			{Type: sandbox.EventStateDestroyed, TenantID: string(reconcileOtherTenant), SandboxID: "run-b"},
			{Type: sandbox.EventStateDestroyed, TenantID: string(reconcileOtherTenant), SandboxID: "sus-b"},
		}
		if !slices.Equal(got, want) {
			t.Errorf("staged events = %+v, want %+v", got, want)
		}
		if got := h.actionCount(t, reconcileStepDestroyTenantDelete); got != 2 {
			t.Errorf("destroy-tenant-deleted actions = %d, want 2", got)
		}
	})
}

// TestTombstoneRemovalStagesNothing checks that a round which removes the
// leftovers of tombstones and deletes their rows stages no event.
func TestTombstoneRemovalStagesNothing(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		h := newReconcileHarness(t, e, withCatalog(newReconcileCatalog(nil)), withOutbox(), withRealSeam("leaser", "destroyer"))
		seedReconcileSandbox(t, h.testManager, tablesTestTenant, "tomb-a", rowStateDestroyed)
		seedReconcileSandbox(t, h.testManager, reconcileOtherTenant, "tomb-b", rowStateDestroyed)
		reconcileObserving(h.testManager, nil, "tomb-a")

		if err := h.round(t); err != nil {
			t.Fatalf("reconcileOnce: %v", err)
		}
		if got := h.actionCount(t, reconcileStepRemoveTombstone); got != 2 {
			t.Errorf("remove-tombstone actions = %d, want 2", got)
		}
		if got := len(h.runtime.removeCalls.all()); got != 2 {
			t.Errorf("Remove calls = %d, want 2", got)
		}
		var rows int64
		if err := h.seeded(t).Table(sandboxesTable).Count(&rows).Error; err != nil {
			t.Fatalf("counting the sandbox rows: %v", err)
		}
		if rows != 0 {
			t.Errorf("sandbox rows left = %d, want none", rows)
		}
		if got := h.outbox.staged(t); len(got) != 0 {
			t.Errorf("staged events = %+v, want none", got)
		}
	})
}

// TestReconcileOnceSparesTenantsNotDeleted checks that a round destroys nothing
// for a tenant the catalog does not know or cannot be asked about, and reports
// the failed lookup only for a sandbox that is not leased.
func TestReconcileOnceSparesTenantsNotDeleted(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		const unknownTenant tenant.ID = "gamma"
		const brokenTenant tenant.ID = "delta"
		catalog := newReconcileCatalog(map[tenant.ID]tenant.Status{
			tablesTestTenant: tenant.StatusActive,
			brokenTenant:     tenant.StatusDeleted,
		})
		catalog.failing[brokenTenant] = errors.New("roster is down")
		h := newReconcileHarness(t, e, withCatalog(catalog))
		seedReconcileSandbox(t, h.testManager, tablesTestTenant, "live-a", rowStateRunning)
		seedReconcileSandbox(t, h.testManager, unknownTenant, "unknown-c", rowStateRunning)
		seedReconcileSandbox(t, h.testManager, brokenTenant, "broken-d", rowStateRunning)
		seedReconcileSandbox(t, h.testManager, brokenTenant, "broken-held", rowStateRunning)
		reconcileLeaseSandbox(t, h.testManager, brokenTenant, "broken-held", time.Hour)
		reconcileObserving(h.testManager, []string{"live-a", "unknown-c", "broken-d", "broken-held"})

		if err := h.round(t); err != nil {
			t.Fatalf("reconcileOnce = %v, want nil", err)
		}
		if got := len(h.destroyer.destroyCalls.all()); got != 0 {
			t.Errorf("destroy was called %d times, want 0", got)
		}
		if got := h.actionCount(t, reconcileStepDestroyTenantDelete); got != 0 {
			t.Errorf("destroy-tenant-deleted actions = %d, want 0", got)
		}
		failures := h.logs.withMessage(t, reconcileFailureMessage)
		if len(failures) != 1 {
			t.Fatalf("failure lines = %+v, want exactly one (the held sandbox is not reported)", failures)
		}
		line := failures[0]
		cause, _ := line.Fields["cause"].(string)
		if line.Level != "WARN" || line.Fields["sandbox_id"] != "broken-d" ||
			line.Fields["operation"] != reconcileStepDestroyTenantDelete || !strings.Contains(cause, "roster is down") {
			t.Errorf("failure line = %+v, want a Warn for broken-d, operation destroy-tenant-deleted, cause containing the roster error", line)
		}
	})
}

// TestReconcileOnceRemovesTombstones checks that a round removes the leftovers
// of destroyed sandbox rows that no one holds a lease on, across tenants,
// without reporting a failure.
func TestReconcileOnceRemovesTombstones(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		h := newReconcileHarness(t, e, withCatalog(newReconcileCatalog(nil)))
		seedReconcileSandbox(t, h.testManager, tablesTestTenant, "tomb-a", rowStateDestroyed)
		seedReconcileSandbox(t, h.testManager, reconcileOtherTenant, "tomb-b", rowStateDestroyed)
		seedReconcileSandbox(t, h.testManager, reconcileOtherTenant, "tomb-held", rowStateDestroyed)
		reconcileLeaseSandbox(t, h.testManager, reconcileOtherTenant, "tomb-held", time.Hour)
		reconcileObserving(h.testManager, nil, "tomb-a")

		if err := h.round(t); err != nil {
			t.Fatalf("reconcileOnce: %v", err)
		}
		want := []sandboxRef{{string(tablesTestTenant), "tomb-a"}, {string(reconcileOtherTenant), "tomb-b"}}
		if got := reconcileSortedRefs(h.destroyer.destroyCalls.all()); !slices.Equal(got, want) {
			t.Errorf("destroy calls = %+v, want %+v", got, want)
		}
		if got := h.actionCount(t, reconcileStepRemoveTombstone); got != 2 {
			t.Errorf("remove-tombstone actions = %d, want 2", got)
		}
		if got := len(h.logs.withMessage(t, reconcileFailureMessage)) + len(h.logs.withMessage(t, reconcileTombstoneMessage)); got != 0 {
			t.Errorf("%d failure lines, want none", got)
		}
	})
}

// TestReconcileOnceCountsFailedTombstoneRemovals checks that a failed tombstone
// removal is logged as a warning with the number of consecutive failed rounds,
// which restarts after a success and is dropped once the tombstone is gone.
func TestReconcileOnceCountsFailedTombstoneRemovals(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		h := newReconcileHarness(t, e, withCatalog(newReconcileCatalog(nil)))
		seedReconcileSandbox(t, h.testManager, tablesTestTenant, "tomb-a", rowStateDestroyed)
		reconcileObserving(h.testManager, nil)
		var mu sync.Mutex
		fail := true
		h.destroyer.destroyFn = func(context.Context, sandboxRef) error {
			mu.Lock()
			defer mu.Unlock()
			if fail {
				return errors.New("daemon refused")
			}
			return nil
		}
		setFail := func(v bool) {
			mu.Lock()
			defer mu.Unlock()
			fail = v
		}
		attempts := func() []float64 {
			var out []float64
			for _, line := range h.logs.withMessage(t, reconcileTombstoneMessage) {
				if line.Level != "WARN" || line.Fields["sandbox_id"] != "tomb-a" ||
					!strings.Contains(line.Fields["cause"].(string), "daemon refused") {
					t.Errorf("tombstone line = %+v, want a Warn for tomb-a with the cause", line)
				}
				out = append(out, line.Fields["attempts"].(float64))
			}
			return out
		}

		for range 2 {
			if err := h.round(t); err != nil {
				t.Fatalf("reconcileOnce: %v", err)
			}
		}
		if got := attempts(); !slices.Equal(got, []float64{1, 2}) {
			t.Fatalf("attempts after two failed rounds = %v, want [1 2]", got)
		}
		if got := len(h.logs.withMessage(t, reconcileFailureMessage)); got != 0 {
			t.Errorf("%d generic failure lines, want none for a tombstone", got)
		}

		setFail(false)
		if err := h.round(t); err != nil {
			t.Fatalf("reconcileOnce: %v", err)
		}
		if got := h.actionCount(t, reconcileStepRemoveTombstone); got != 1 {
			t.Errorf("remove-tombstone actions = %d, want 1", got)
		}
		setFail(true)
		if err := h.round(t); err != nil {
			t.Fatalf("reconcileOnce: %v", err)
		}
		if got := attempts(); !slices.Equal(got, []float64{1, 2, 1}) {
			t.Errorf("attempts after a success and a failure = %v, want [1 2 1]", got)
		}

		if err := h.seeded(t).Where("id = ?", "tomb-a").Delete(&sandboxRow{}).Error; err != nil {
			t.Fatalf("deleting the tombstone: %v", err)
		}
		if err := h.round(t); err != nil {
			t.Fatalf("reconcileOnce: %v", err)
		}
		h.m.recon.mu.Lock()
		left := len(h.m.recon.tombstoneFailures)
		h.m.recon.mu.Unlock()
		if left != 0 {
			t.Errorf("%d failure counts kept for tombstones that are gone, want 0", left)
		}
	})
}

// TestReconcileOnceTombstoneFailureWhileStoppingIsQuiet checks that a tombstone
// removal that fails because the round is stopping is logged at debug level
// only and is not counted as a failed attempt.
func TestReconcileOnceTombstoneFailureWhileStoppingIsQuiet(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		h := newReconcileHarness(t, e, withCatalog(newReconcileCatalog(nil)))
		seedReconcileSandbox(t, h.testManager, tablesTestTenant, "tomb-a", rowStateDestroyed)
		reconcileObserving(h.testManager, nil)
		stopping := make(chan context.CancelFunc, 1)
		h.destroyer.destroyFn = func(ctx context.Context, _ sandboxRef) error {
			select {
			case cancel := <-stopping:
				cancel()
				<-ctx.Done()
				return ctx.Err()
			default:
				return errors.New("daemon refused")
			}
		}
		attempts := func() []float64 {
			var out []float64
			for _, line := range h.logs.withMessage(t, reconcileTombstoneMessage) {
				out = append(out, line.Fields["attempts"].(float64))
			}
			return out
		}

		if err := h.round(t); err != nil {
			t.Fatalf("reconcileOnce: %v", err)
		}
		if got := attempts(); !slices.Equal(got, []float64{1}) {
			t.Fatalf("attempts after a failed round = %v, want [1]", got)
		}

		before := len(h.logs.lines(t))
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		stopping <- cancel
		if err := h.m.reconcileOnce(ctx); err != nil {
			t.Fatalf("reconcileOnce = %v, want nil", err)
		}
		var debugs []reconcileLine
		for _, line := range h.logs.lines(t)[before:] {
			switch line.Level {
			case "WARN", "ERROR":
				t.Errorf("a %s line was logged while stopping: %+v", line.Level, line)
			case "DEBUG":
				if line.Msg == reconcileFailureMessage {
					debugs = append(debugs, line)
				}
			}
		}
		if len(debugs) != 1 || debugs[0].Fields["sandbox_id"] != "tomb-a" ||
			debugs[0].Fields["operation"] != reconcileStepRemoveTombstone {
			t.Errorf("stopping failure lines = %+v, want one Debug line for tomb-a", debugs)
		}

		if err := h.round(t); err != nil {
			t.Fatalf("reconcileOnce: %v", err)
		}
		if got := attempts(); !slices.Equal(got, []float64{1, 2}) {
			t.Errorf("attempts after the next failed round = %v, want [1 2]", got)
		}
	})
}

// TestReconcileTombstoneFailureIsQuietOnlyUnderACancelledRound checks that a
// failed tombstone removal is a Debug failure line when the round's context was
// cancelled, while a passed deadline, a removal failing on its own and a
// cancellation error under a live context are still the counted tombstone
// warning.
func TestReconcileTombstoneFailureIsQuietOnlyUnderACancelledRound(t *testing.T) {
	check := func(ctx context.Context, err error, msg, level string) {
		t.Helper()
		logs := &reconcileLogs{}
		r := &reconcileRound{m: &manager{
			logger:    slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
			destroyer: &fakeDestroyer{destroyFn: func(context.Context, sandboxRef) error { return err }},
		}}
		if got := r.removeTombstone(ctx, reconcileRow{TenantID: string(tablesTestTenant), ID: "tomb-a", State: rowStateDestroyed}); got != nil {
			t.Fatalf("removeTombstone = %v, want nil: it reports its own failure", got)
		}
		lines := logs.lines(t)
		if len(lines) != 1 || lines[0].Msg != msg || lines[0].Level != level || lines[0].Fields["sandbox_id"] != "tomb-a" {
			t.Errorf("with %v and %v the lines are %+v, want one %s line %q for tomb-a", ctx.Err(), err, lines, level, msg)
		}
	}
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	expired, stop := context.WithDeadline(t.Context(), time.Unix(0, 0))
	defer stop()
	check(cancelled, context.Canceled, reconcileFailureMessage, "DEBUG")
	check(expired, context.DeadlineExceeded, reconcileTombstoneMessage, "WARN")
	check(t.Context(), errors.New("daemon refused"), reconcileTombstoneMessage, "WARN")
	check(t.Context(), fmt.Errorf("remove: %w", context.Canceled), reconcileTombstoneMessage, "WARN")
}

// TestReconcileOnceReportsFailedDestroyOfDeletedTenant checks that a failed
// destroy for a deleted tenant is logged as a warning and does not fail the
// round or count as an action.
func TestReconcileOnceReportsFailedDestroyOfDeletedTenant(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		catalog := newReconcileCatalog(map[tenant.ID]tenant.Status{tablesTestTenant: tenant.StatusDeleted})
		h := newReconcileHarness(t, e, withCatalog(catalog))
		seedReconcileSandbox(t, h.testManager, tablesTestTenant, "run-a", rowStateRunning)
		reconcileObserving(h.testManager, []string{"run-a"})
		h.destroyer.destroyFn = func(context.Context, sandboxRef) error { return errors.New("remove failed") }

		if err := h.round(t); err != nil {
			t.Fatalf("reconcileOnce = %v, want nil", err)
		}
		failures := h.logs.withMessage(t, reconcileFailureMessage)
		if len(failures) != 1 {
			t.Fatalf("failure lines = %+v, want one", failures)
		}
		line := failures[0]
		cause, _ := line.Fields["cause"].(string)
		if line.Level != "WARN" || line.Fields["sandbox_id"] != "run-a" ||
			line.Fields["operation"] != reconcileStepDestroyTenantDelete || !strings.Contains(cause, "remove failed") {
			t.Errorf("failure line = %+v, want a Warn for run-a, operation destroy-tenant-deleted", line)
		}
		if got := len(h.logs.withMessage(t, reconcileDeletedTenantMessage)); got != 0 {
			t.Errorf("%d info lines, want none after a failed destroy", got)
		}
		if got := h.actionCount(t, reconcileStepDestroyTenantDelete); got != 0 {
			t.Errorf("destroy-tenant-deleted actions = %d, want 0", got)
		}
	})
}
