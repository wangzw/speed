package manager

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"

	"github.com/vislake/speed/pkg/sandbox"
	"github.com/vislake/speed/pkg/tenant"
)

var reconcileRunningSupervisors = map[string][]byte{"amd64": []byte("supervisor-program")}

// reconcileMarkPending sets resume_pending of a seeded row.
func reconcileMarkPending(t *testing.T, tm *testManager, tenantID tenant.ID, id string) {
	t.Helper()
	err := tm.seeded(t).Exec(`UPDATE `+sandboxesTable+` SET resume_pending = ? WHERE tenant_id = ? AND id = ?`,
		true, string(tenantID), id).Error
	if err != nil {
		t.Fatalf("marking %s as resuming: %v", id, err)
	}
}

func newReconcileRunningHarness(t *testing.T, e engine) *reconcileHarness {
	t.Helper()
	return newReconcileHarness(t, e, withConfig(config{Supervisors: reconcileRunningSupervisors}))
}

// reconcileWritePublished stores the published column of a seeded row.
func reconcileWritePublished(t *testing.T, tm *testManager, tenantID tenant.ID, id, text string) {
	t.Helper()
	err := tm.seeded(t).Exec(`UPDATE `+sandboxesTable+` SET published = ? WHERE tenant_id = ? AND id = ?`,
		text, string(tenantID), id).Error
	if err != nil {
		t.Fatalf("writing published of %s: %v", id, err)
	}
}

// reconcileReloadSandbox reads a seeded row back.
func reconcileReloadSandbox(t *testing.T, tm *testManager, tenantID tenant.ID, id string) sandboxRow {
	t.Helper()
	var row sandboxRow
	if err := tm.seeded(t).Where("tenant_id = ? AND id = ?", string(tenantID), id).Take(&row).Error; err != nil {
		t.Fatalf("reading %s: %v", id, err)
	}
	return row
}

// TestReconcileOnceRefreshesRunningCommands checks that a round asks the
// refresher about running sandboxes that have running commands, without
// encrypted columns or a lease, and skips those without.
func TestReconcileOnceRefreshesRunningCommands(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		h := newReconcileRunningHarness(t, e)
		seedReconcileSandbox(t, h.testManager, tablesTestTenant, "with-cmds", rowStateRunning)
		seedReconcileSandbox(t, h.testManager, reconcileOtherTenant, "no-cmds", rowStateRunning)
		reconcileWritePublished(t, h.testManager, tablesTestTenant, "with-cmds", "[]")
		reconcileWritePublished(t, h.testManager, reconcileOtherTenant, "no-cmds", "[]")
		seedReconcileCommand(t, h.testManager, tablesTestTenant, "with-cmds", "cmd-1")
		seedReconcileCommand(t, h.testManager, tablesTestTenant, "with-cmds", "cmd-2")
		reconcileObserving(h.testManager, []string{"with-cmds", "no-cmds"})

		if err := h.round(t); err != nil {
			t.Fatalf("reconcileOnce: %v", err)
		}
		calls := h.refresher.refreshCalls.all()
		if len(calls) != 1 {
			t.Fatalf("refresh was called %d times, want once (a sandbox without running commands is not asked about)", len(calls))
		}
		got := calls[0]
		if got.Sandbox.ID != "with-cmds" || got.Sandbox.TenantID != tablesTestTenant || got.Sandbox.Generation != 3 {
			t.Errorf("refresh got sandbox %+v, want with-cmds of %s at generation 3", got.Sandbox, tablesTestTenant)
		}
		if got.Sandbox.Env != "" {
			t.Errorf("refresh got encrypted columns in the sandbox row: %+v", got.Sandbox)
		}
		var ids []string
		for _, c := range got.Running {
			ids = append(ids, c.ID)
			if c.Argv != "" || c.Dir != "" {
				t.Errorf("refresh got encrypted columns in command %s: %+v", c.ID, c)
			}
		}
		if !reflect.DeepEqual(ids, []string{"cmd-1", "cmd-2"}) {
			t.Errorf("refresh got commands %v, want cmd-1 and cmd-2", ids)
		}
		if got := len(h.leaser.acquireCalls.all()); got != 0 {
			t.Errorf("refreshing acquired %d leases, want none", got)
		}
	})
}

// TestReconcileOnceLogsRefreshFailure checks that a failed command refresh is
// logged as a warning for its sandbox, while a busy answer is skipped quietly.
func TestReconcileOnceLogsRefreshFailure(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		h := newReconcileRunningHarness(t, e)
		for _, id := range []string{"down", "busy"} {
			seedReconcileSandbox(t, h.testManager, tablesTestTenant, id, rowStateRunning)
			reconcileWritePublished(t, h.testManager, tablesTestTenant, id, "[]")
			seedReconcileCommand(t, h.testManager, tablesTestTenant, id, "cmd-"+id)
		}
		reconcileObserving(h.testManager, []string{"down", "busy"})
		h.refresher.refreshFn = func(_ context.Context, sb sandboxRow, _ []commandRow) ([]commandRow, error) {
			if sb.ID == "down" {
				return nil, fmt.Errorf("asking: %w", sandbox.ErrRuntimeUnavailable)
			}
			return nil, fmt.Errorf("asking: %w", sandbox.ErrSandboxBusy)
		}

		if err := h.round(t); err != nil {
			t.Fatalf("reconcileOnce: %v", err)
		}
		failures := h.logs.withMessage(t, reconcileFailureMessage)
		if len(failures) != 1 {
			t.Fatalf("failure lines = %+v, want exactly one (a busy answer is skipped quietly)", failures)
		}
		line := failures[0]
		if line.Level != "WARN" || line.Fields["sandbox_id"] != "down" || line.Fields["operation"] != "refresh-commands" {
			t.Errorf("failure line = %+v, want a Warn for down, operation refresh-commands", line)
		}
	})
}

// TestReconcileOnceSkipsRefreshStateConflict checks that a refresh that fails
// with a state conflict is dropped silently and left for the next round.
func TestReconcileOnceSkipsRefreshStateConflict(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		h := newReconcileRunningHarness(t, e)
		seedReconcileSandbox(t, h.testManager, tablesTestTenant, "moved", rowStateRunning)
		reconcileWritePublished(t, h.testManager, tablesTestTenant, "moved", "[]")
		seedReconcileCommand(t, h.testManager, tablesTestTenant, "moved", "cmd-moved")
		reconcileObserving(h.testManager, []string{"moved"})
		h.refresher.refreshFn = func(context.Context, sandboxRow, []commandRow) ([]commandRow, error) {
			return nil, fmt.Errorf("refreshing under the lease: %w", sandbox.ErrStateConflict)
		}

		if err := h.round(t); err != nil {
			t.Fatalf("reconcileOnce: %v", err)
		}
		if n := len(h.refresher.refreshCalls.all()); n != 1 {
			t.Fatalf("refresh was called %d times, want once, or the case proves nothing", n)
		}
		if lines := h.logs.withMessage(t, reconcileFailureMessage); len(lines) != 0 {
			t.Errorf("failure lines = %+v, want none: a row that changed state is left for the next round", lines)
		}
		for _, line := range h.logs.lines(t) {
			if line.Level == "WARN" || line.Level == "ERROR" {
				t.Errorf("line %+v, want no Warn or Error", line)
			}
		}
	})
}

// TestReconcileOnceSkipsFailedRefreshOfRowThatLeftRunning checks that a command
// refresh that fails while its row is destroyed, removed or suspended is
// skipped without a log line, while one whose row still runs logs a Warn.
func TestReconcileOnceSkipsFailedRefreshOfRowThatLeftRunning(t *testing.T) {
	cases := map[string]struct {
		change string
		warn   bool
	}{
		"destroyed": {change: `UPDATE ` + sandboxesTable + ` SET state = '` + rowStateDestroyed + `' WHERE tenant_id = ? AND id = ?`},
		"removed":   {change: `DELETE FROM ` + sandboxesTable + ` WHERE tenant_id = ? AND id = ?`},
		"suspended": {change: `UPDATE ` + sandboxesTable + ` SET state = '` + rowStateSuspended + `' WHERE tenant_id = ? AND id = ?`},
		"running":   {warn: true},
	}
	forEachEngine(t, func(t *testing.T, e engine) {
		for name, tc := range cases {
			t.Run(name, func(t *testing.T) {
				h := newReconcileRunningHarness(t, e)
				seedReconcileSandbox(t, h.testManager, tablesTestTenant, "going", rowStateRunning)
				reconcileWritePublished(t, h.testManager, tablesTestTenant, "going", "[]")
				seedReconcileCommand(t, h.testManager, tablesTestTenant, "going", "cmd-going")
				reconcileObserving(h.testManager, []string{"going"})
				h.refresher.refreshFn = func(context.Context, sandboxRow, []commandRow) ([]commandRow, error) {
					if tc.change != "" {
						if err := h.testManager.seeded(t).Exec(tc.change, string(tablesTestTenant), "going").Error; err != nil {
							return nil, err
						}
					}
					return nil, fmt.Errorf("asking: %w", sandbox.ErrRuntimeUnavailable)
				}

				if err := h.round(t); err != nil {
					t.Fatalf("reconcileOnce: %v", err)
				}
				if n := len(h.refresher.refreshCalls.all()); n != 1 {
					t.Fatalf("refresh was called %d times, want once, or the case proves nothing", n)
				}
				failures := h.logs.withMessage(t, reconcileFailureMessage)
				if !tc.warn {
					if len(failures) != 0 {
						t.Errorf("failure lines = %+v, want none for a row that is no longer running", failures)
					}
					return
				}
				if len(failures) != 1 || failures[0].Level != "WARN" || failures[0].Fields["operation"] != "refresh-commands" {
					t.Errorf("failure lines = %+v, want one Warn with operation refresh-commands", failures)
				}
			})
		}
	})
}

// TestReconcileOnceEnsuresUnwrittenPublished checks that a round re-runs Ensure
// under an exclusive lease for a running sandbox whose published addresses were
// never written, and stores the ports it returns.
func TestReconcileOnceEnsuresUnwrittenPublished(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		h := newReconcileRunningHarness(t, e)
		seedReconcileSandbox(t, h.testManager, tablesTestTenant, "fresh", rowStateRunning)
		reconcileObserving(h.testManager, []string{"fresh"})
		ports := []sandbox.PublishedPort{{Port: 8080, Protocol: "tcp", Host: "127.0.0.1", HostPort: 40001}}
		h.runtime.ensureFn = func(context.Context, sandbox.Instance) (sandbox.EnsureResult, error) {
			return sandbox.EnsureResult{Ports: ports}, nil
		}

		if err := h.round(t); err != nil {
			t.Fatalf("reconcileOnce: %v", err)
		}
		acquires := h.leaser.acquireCalls.all()
		if len(acquires) != 1 || acquires[0].Mode != leaseExclusive || acquires[0].Op != reconcileStepEnsurePublished ||
			acquires[0].Ref != (sandboxRef{TenantID: string(tablesTestTenant), ID: "fresh"}) {
			t.Fatalf("acquire calls = %+v, want one exclusive ensure-published of fresh", acquires)
		}
		ensures := h.runtime.ensureCalls.all()
		if len(ensures) != 1 {
			t.Fatalf("Ensure was called %d times, want once", len(ensures))
		}
		if ensures[0].SandboxID != "fresh" || ensures[0].Generation != 4 ||
			!reflect.DeepEqual(ensures[0].Supervisor, reconcileRunningSupervisors) {
			t.Errorf("Ensure got %+v, want fresh at generation 4 with the configured supervisors", ensures[0])
		}
		row := reconcileReloadSandbox(t, h.testManager, tablesTestTenant, "fresh")
		if row.Published == nil {
			t.Fatal("published is still NULL")
		}
		decoded, err := decodeColumnValue[[]sandbox.PublishedPort]("fresh", "published", *row.Published)
		if err != nil || !reflect.DeepEqual(decoded, ports) {
			t.Errorf("published = %q (%v), want %+v", *row.Published, err, ports)
		}
		if row.Generation != 5 {
			t.Errorf("generation = %d, want 5 (acquire and release each add one)", row.Generation)
		}
		if got := h.actionCount(t, reconcileStepEnsurePublished); got != 1 {
			t.Errorf("ensure-published actions = %d, want 1", got)
		}
		if got := h.runtimeCalls(t, "ensure"); got != 1 {
			t.Errorf("ensure was recorded %d times, want 1", got)
		}
		if got := len(h.logs.withMessage(t, reconcileFailureMessage)); got != 0 {
			t.Errorf("%d failure lines, want none", got)
		}
	})
}

// TestReconcileOnceEnsureYieldsToChangedRow checks that the ensure step is
// skipped, without a failure log, when the row changed between being read and
// being leased.
func TestReconcileOnceEnsureYieldsToChangedRow(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		h := newReconcileRunningHarness(t, e)
		seedReconcileSandbox(t, h.testManager, tablesTestTenant, "moved", rowStateRunning)
		reconcileObserving(h.testManager, []string{"moved"})
		inner := h.runtime.observeFn
		h.runtime.observeFn = func(ctx context.Context) ([]sandbox.Observed, error) {
			err := h.seeded(t).Exec(`UPDATE `+sandboxesTable+` SET generation = 9 WHERE tenant_id = ? AND id = ?`,
				string(tablesTestTenant), "moved").Error
			if err != nil {
				return nil, err
			}
			return inner(ctx)
		}

		if err := h.round(t); err != nil {
			t.Fatalf("reconcileOnce: %v", err)
		}
		if got := len(h.runtime.ensureCalls.all()); got != 0 {
			t.Errorf("Ensure was called %d times for a row that changed, want none", got)
		}
		row := reconcileReloadSandbox(t, h.testManager, tablesTestTenant, "moved")
		if row.Published != nil || row.Generation != 9 {
			t.Errorf("row after the round = published %v, generation %d, want NULL and 9", row.Published, row.Generation)
		}
		if got := len(h.logs.withMessage(t, reconcileFailureMessage)); got != 0 {
			t.Errorf("%d failure lines, want none (a changed row is left for the next round)", got)
		}
		if got := h.actionCount(t, reconcileStepEnsurePublished); got != 0 {
			t.Errorf("ensure-published actions = %d, want 0", got)
		}
	})
}

// TestReconcileOnceEnsureFailureReleasesLease checks that a failed Ensure hands
// the lease back, leaves the published addresses unwritten and is logged as a
// warning without failing the round.
func TestReconcileOnceEnsureFailureReleasesLease(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		h := newReconcileRunningHarness(t, e)
		seedReconcileSandbox(t, h.testManager, tablesTestTenant, "broken", rowStateRunning)
		reconcileObserving(h.testManager, []string{"broken"})
		h.runtime.ensureFn = func(context.Context, sandbox.Instance) (sandbox.EnsureResult, error) {
			return sandbox.EnsureResult{}, errors.New("boom")
		}

		if err := h.round(t); err != nil {
			t.Fatalf("reconcileOnce = %v, want nil", err)
		}
		if got := len(h.leaser.releaseCalls.all()); got != 1 {
			t.Errorf("Release was called %d times, want once", got)
		}
		row := reconcileReloadSandbox(t, h.testManager, tablesTestTenant, "broken")
		if row.Published != nil {
			t.Errorf("published = %q, want NULL after a failed Ensure", *row.Published)
		}
		failures := h.logs.withMessage(t, reconcileFailureMessage)
		if len(failures) != 1 {
			t.Fatalf("failure lines = %+v, want one", failures)
		}
		line := failures[0]
		if line.Level != "WARN" || line.Fields["sandbox_id"] != "broken" || line.Fields["operation"] != reconcileStepEnsurePublished {
			t.Errorf("failure line = %+v, want a Warn for broken, operation ensure-published", line)
		}
		if got := h.actionCount(t, reconcileStepEnsurePublished); got != 0 {
			t.Errorf("ensure-published actions = %d, want 0", got)
		}
	})
}

// TestReconcileOnceLeavesWrittenPublishedAlone checks that a running sandbox
// whose published list is written, even if empty, is neither leased nor
// ensured.
func TestReconcileOnceLeavesWrittenPublishedAlone(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		h := newReconcileRunningHarness(t, e)
		seedReconcileSandbox(t, h.testManager, tablesTestTenant, "empty", rowStateRunning)
		reconcileWritePublished(t, h.testManager, tablesTestTenant, "empty", "[]")
		reconcileObserving(h.testManager, []string{"empty"})

		if err := h.round(t); err != nil {
			t.Fatalf("reconcileOnce: %v", err)
		}
		if got := len(h.leaser.acquireCalls.all()); got != 0 {
			t.Errorf("acquire was called %d times for an empty published list, want none", got)
		}
		if got := len(h.runtime.ensureCalls.all()); got != 0 {
			t.Errorf("Ensure was called %d times, want none", got)
		}
	})
}

// TestReconcileEnsureWritesArch checks that the Ensure a round runs for a
// running row whose addresses were never written stores the architecture it
// reports when the row has none, and keeps one that is there.
func TestReconcileEnsureWritesArch(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		h := newReconcileRunningHarness(t, e)
		seedReconcileSandbox(t, h.testManager, tablesTestTenant, "no-arch", rowStateRunning)
		seedReconcileSandbox(t, h.testManager, tablesTestTenant, "has-arch", rowStateRunning)
		err := h.seeded(t).Exec(`UPDATE `+sandboxesTable+` SET arch = ? WHERE tenant_id = ? AND id = ?`,
			"arm64", string(tablesTestTenant), "has-arch").Error
		if err != nil {
			t.Fatalf("setting the architecture: %v", err)
		}
		reconcileObserving(h.testManager, []string{"no-arch", "has-arch"})
		h.runtime.ensureFn = func(context.Context, sandbox.Instance) (sandbox.EnsureResult, error) {
			return sandbox.EnsureResult{Arch: "amd64"}, nil
		}

		if err = h.round(t); err != nil {
			t.Fatalf("reconcileOnce: %v", err)
		}
		if got := reconcileReloadSandbox(t, h.testManager, tablesTestTenant, "no-arch").Arch; got != "amd64" {
			t.Errorf("arch of the row without one = %q, want amd64", got)
		}
		if got := reconcileReloadSandbox(t, h.testManager, tablesTestTenant, "has-arch").Arch; got != "arm64" {
			t.Errorf("arch of the row that had one = %q, want arm64 kept", got)
		}
	})
}

// TestResumePendingReplayedByReconcile checks that a round finishes a resume
// that died between taking and handing back the lease: it runs Ensure, stages
// the resumed event and clears the mark, whether the addresses were written or
// not, and leaves a running row without the mark alone.
func TestResumePendingReplayedByReconcile(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		h := newReconcileHarness(t, e, withConfig(config{Supervisors: reconcileRunningSupervisors}), withOutbox())
		seedReconcileSandbox(t, h.testManager, tablesTestTenant, "unwritten", rowStateRunning)
		seedReconcileSandbox(t, h.testManager, tablesTestTenant, "written", rowStateRunning)
		seedReconcileSandbox(t, h.testManager, reconcileOtherTenant, "settled", rowStateRunning)
		reconcileWritePublished(t, h.testManager, tablesTestTenant, "written", "[]")
		reconcileWritePublished(t, h.testManager, reconcileOtherTenant, "settled", "[]")
		reconcileMarkPending(t, h.testManager, tablesTestTenant, "unwritten")
		reconcileMarkPending(t, h.testManager, tablesTestTenant, "written")
		reconcileObserving(h.testManager, []string{"unwritten", "written", "settled"})
		ports := []sandbox.PublishedPort{{Port: 8080, Protocol: "tcp", Host: "127.0.0.1", HostPort: 40001}}
		h.runtime.ensureFn = func(context.Context, sandbox.Instance) (sandbox.EnsureResult, error) {
			return sandbox.EnsureResult{Ports: ports, Arch: "amd64"}, nil
		}

		if err := h.round(t); err != nil {
			t.Fatalf("reconcileOnce: %v", err)
		}
		if n := len(h.runtime.ensureCalls.all()); n != 2 {
			t.Errorf("Ensure was called %d times, want 2 (the settled row is left alone)", n)
		}
		wantResumedEvents(t, h.outbox, string(tablesTestTenant), "unwritten", "written")
		for _, id := range []string{"unwritten", "written"} {
			row := reconcileReloadSandbox(t, h.testManager, tablesTestTenant, id)
			if row.ResumePending || row.Arch != "amd64" || row.Published == nil || *row.Published == "[]" {
				t.Errorf("%s after the round: pending %v arch %q published %v; want cleared, amd64, the new addresses",
					id, row.ResumePending, row.Arch, row.Published)
			}
		}
		if got := h.actionCount(t, reconcileStepEnsurePublished); got != 2 {
			t.Errorf("ensure-published actions = %d, want 2", got)
		}

		if err := h.round(t); err != nil {
			t.Fatalf("second reconcileOnce: %v", err)
		}
		wantResumedEvents(t, h.outbox, string(tablesTestTenant), "unwritten", "written")
	})
}

// TestResumePendingReplayFailureKeepsMarker checks that a failed Ensure while
// finishing a resume leaves the mark and stages nothing, logs the failure, and
// that the next round that succeeds stages the event once.
func TestResumePendingReplayFailureKeepsMarker(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		h := newReconcileHarness(t, e, withConfig(config{Supervisors: reconcileRunningSupervisors}), withOutbox())
		seedReconcileSandbox(t, h.testManager, tablesTestTenant, "stuck", rowStateRunning)
		reconcileWritePublished(t, h.testManager, tablesTestTenant, "stuck", "[]")
		reconcileMarkPending(t, h.testManager, tablesTestTenant, "stuck")
		reconcileObserving(h.testManager, []string{"stuck"})
		h.runtime.ensureFn = func(context.Context, sandbox.Instance) (sandbox.EnsureResult, error) {
			return sandbox.EnsureResult{Arch: "amd64"}, errors.New("boom")
		}

		if err := h.round(t); err != nil {
			t.Fatalf("reconcileOnce = %v, want nil", err)
		}
		row := reconcileReloadSandbox(t, h.testManager, tablesTestTenant, "stuck")
		if !row.ResumePending || row.Arch != "" || row.State != rowStateRunning {
			t.Errorf("row after the failed round: pending %v arch %q state %q; want pending, no arch, running",
				row.ResumePending, row.Arch, row.State)
		}
		wantResumedEvents(t, h.outbox, string(tablesTestTenant))
		failures := h.logs.withMessage(t, reconcileFailureMessage)
		if len(failures) != 1 || failures[0].Level != "WARN" || failures[0].Fields["sandbox_id"] != "stuck" ||
			failures[0].Fields["operation"] != reconcileStepEnsurePublished {
			t.Errorf("failure lines = %+v, want one Warn for stuck, operation ensure-published", failures)
		}

		h.runtime.ensureFn = func(context.Context, sandbox.Instance) (sandbox.EnsureResult, error) {
			return sandbox.EnsureResult{Arch: "amd64"}, nil
		}
		if err := h.round(t); err != nil {
			t.Fatalf("second reconcileOnce: %v", err)
		}
		wantResumedEvents(t, h.outbox, string(tablesTestTenant), "stuck")
		if row = reconcileReloadSandbox(t, h.testManager, tablesTestTenant, "stuck"); row.ResumePending || row.Arch != "amd64" {
			t.Errorf("row after the second round: pending %v arch %q; want cleared and amd64", row.ResumePending, row.Arch)
		}
	})
}
