package manager

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"maps"
	"reflect"
	"sync"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/event"
	"github.com/vislake/speed/pkg/sandbox"
	"github.com/vislake/speed/pkg/sandbox/internal/wire"
	"github.com/vislake/speed/pkg/tenant"
)

// reconcileDatabaseNow reads the database clock in epoch milliseconds.
func reconcileDatabaseNow(t *testing.T, tm *testManager) int64 {
	t.Helper()
	var now int64
	if err := tm.seeded(t).Raw(`SELECT ` + tm.m.stmts.Now).Scan(&now).Error; err != nil {
		t.Fatalf("reading the database clock: %v", err)
	}
	return now
}

// reconcileStoredSandbox reads one sandbox row back.
func reconcileStoredSandbox(t *testing.T, tm *testManager, tenantID tenant.ID, id string) sandboxRow {
	t.Helper()
	var row sandboxRow
	if err := tm.seeded(t).Where("tenant_id = ? AND id = ?", string(tenantID), id).Take(&row).Error; err != nil {
		t.Fatalf("reading sandbox %s: %v", id, err)
	}
	return row
}

// reconcileStoredCommand reads one command row back.
func reconcileStoredCommand(t *testing.T, tm *testManager, tenantID tenant.ID, id string) commandRow {
	t.Helper()
	var row commandRow
	if err := tm.seeded(t).Where("tenant_id = ? AND id = ?", string(tenantID), id).Take(&row).Error; err != nil {
		t.Fatalf("reading command %s: %v", id, err)
	}
	return row
}

// reconcileExec runs a statement with the test's cross-tenant handle.
func reconcileExec(t *testing.T, tm *testManager, query string, args ...any) {
	t.Helper()
	if err := tm.seeded(t).Exec(query, args...).Error; err != nil {
		t.Fatalf("running %q: %v", query, err)
	}
}

// reconcileFinishedCount returns what sandbox.commands.finished holds for reason.
func reconcileFinishedCount(t *testing.T, h *reconcileHarness, reason sandbox.Reason) int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := h.reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("collecting metrics: %v", err)
	}
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != commandsFinishedInstrument {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("%s is a %T, want a sum", m.Name, m.Data)
			}
			for _, point := range sum.DataPoints {
				if v, found := point.Attributes.Value(attribute.Key(reasonAttribute)); found && v.AsString() == string(reason) {
					return point.Value
				}
			}
		}
	}
	return 0
}

// reconcileLostLinesByCommand indexes the command-lost Warn lines by command id.
func reconcileLostLinesByCommand(t *testing.T, h *reconcileHarness) map[string]reconcileLine {
	t.Helper()
	out := map[string]reconcileLine{}
	for _, line := range h.logs.withMessage(t, commandLostMessage) {
		id, _ := line.Fields["command_id"].(string)
		out[id] = line
	}
	return out
}

// wantLostLine checks that exactly one of records names a command and that it
// is the lost-command Warn with the design's fields and nothing else.
func wantLostLine(t *testing.T, records []map[string]any, sandboxID, commandID, cause string) {
	t.Helper()
	var named []map[string]any
	for _, record := range records {
		if _, ok := record["command_id"]; ok {
			named = append(named, record)
		}
	}
	if len(named) != 1 {
		t.Fatalf("log lines naming a command = %v, want one", named)
	}
	got := maps.Clone(named[0])
	delete(got, "time")
	want := map[string]any{
		"level": "WARN", "msg": "sandbox.manager: a command was judged lost",
		"sandbox_id": sandboxID, "command_id": commandID, "cause": cause,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("lost line = %v, want %v", got, want)
	}
}

// TestCommandLostLinesShareOneMessage checks that a forced suspend, a refresh
// and a reconciliation round log a command they judge lost with one message
// and the fields sandbox_id, command_id and cause.
func TestCommandLostLinesShareOneMessage(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		t.Run("forced suspend", func(t *testing.T) {
			f := newSuspendFixture(t, e)
			logs := &bytes.Buffer{}
			f.m.logger = slog.New(slog.NewJSONHandler(logs, nil))
			id := f.seedSandbox(t, tablesTestTenant, nil)
			f.seedCommand(t, "cmd-forced", id, nil)
			if err := f.m.Suspend(f.ctx, id, sandbox.SuspendOptions{Force: true}); err != nil {
				t.Fatalf("Suspend: %v", err)
			}
			wantLostLine(t, logLines(t, logs), id, "cmd-forced", "forced-suspend")
		})
		t.Run("refresh", func(t *testing.T) {
			h := newRefreshHarness(t, e)
			sb := h.seedSandbox(t, "acme", refreshSandboxID, rowStateRunning)
			rows := h.seedCommands(t, sb, refreshCmdA)
			h.answering(t, func(req wire.StatusRequest) []wire.CommandStatus {
				lost := endedStatus(refreshCmdA, "lost", 0, time.Now())
				lost.LostCause = wire.LostCauseNotStarted
				return answerAll(req, map[string]wire.CommandStatus{refreshCmdA: lost})
			})
			if _, err := h.refresher.refresh(h.database.enter(t, "acme"), sb, rows); err != nil {
				t.Fatalf("refresh: %v", err)
			}
			wantLostLine(t, logLines(t, h.logs), refreshSandboxID, refreshCmdA, "not-started")
		})
		t.Run("reconciliation", func(t *testing.T) {
			h := newReconcileHarness(t, e)
			seedReconcileSandbox(t, h.testManager, tablesTestTenant, "gone", rowStateRunning)
			reconcileWritePublished(t, h.testManager, tablesTestTenant, "gone", "[]")
			seedReconcileCommand(t, h.testManager, tablesTestTenant, "gone", "cmd-gone")
			reconcileObserving(h.testManager, nil)
			if err := h.round(t); err != nil {
				t.Fatalf("reconcileOnce: %v", err)
			}
			var records []map[string]any
			for _, line := range h.logs.lines(t) {
				records = append(records, line.Fields)
			}
			wantLostLine(t, records, "gone", "cmd-gone", "instance-lost")
		})
	})
}

// TestReconcileOnceSuspendsRowWhoseInstanceIsGone checks that a round suspends
// a running sandbox whose instance is gone as instance-lost, freeing its slot
// and finishing its running commands as lost.
func TestReconcileOnceSuspendsRowWhoseInstanceIsGone(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		h := newReconcileHarness(t, e)
		seedReconcileSandbox(t, h.testManager, tablesTestTenant, "gone", rowStateRunning)
		reconcileExec(t, h.testManager, `UPDATE `+sandboxesTable+` SET published = '[]' WHERE id = 'gone'`)
		seedReconcileCommand(t, h.testManager, tablesTestTenant, "gone", "cmd-1")
		// A command that starts after the round read its rows is finished too.
		reconcileObserving(h.testManager, nil)
		h.runtime.observeFn = func(context.Context) ([]sandbox.Observed, error) {
			seedReconcileCommand(t, h.testManager, tablesTestTenant, "gone", "cmd-2")
			return nil, nil
		}
		before := reconcileDatabaseNow(t, h.testManager)

		if err := h.round(t); err != nil {
			t.Fatalf("reconcileOnce: %v", err)
		}
		after := reconcileDatabaseNow(t, h.testManager)

		row := reconcileStoredSandbox(t, h.testManager, tablesTestTenant, "gone")
		if row.State != rowStateSuspended || row.SuspendReason != string(sandbox.SuspendInstanceLost) ||
			row.Published != nil || row.Generation != 4 {
			t.Errorf("row = state %q reason %q published %v generation %d, want suspended, instance-lost, NULL, 4",
				row.State, row.SuspendReason, row.Published, row.Generation)
		}
		if row.SuspendedAt == nil || *row.SuspendedAt < before || *row.SuspendedAt > after {
			t.Errorf("suspended_at = %v, want a reading of the database clock between %d and %d", row.SuspendedAt, before, after)
		}
		vacated := h.slots.vacateCalls.all()
		if len(vacated) != 1 || vacated[0].TenantID != string(tablesTestTenant) {
			t.Errorf("vacate calls = %+v, want one for %s", vacated, tablesTestTenant)
		}
		for _, id := range []string{"cmd-1", "cmd-2"} {
			cmd := reconcileStoredCommand(t, h.testManager, tablesTestTenant, id)
			if cmd.State != rowCommandFinished || cmd.Reason != string(sandbox.ReasonLost) {
				t.Errorf("command %s = state %q reason %q, want finished and lost", id, cmd.State, cmd.Reason)
			}
			if cmd.FinishedAt == nil || *cmd.FinishedAt < before || *cmd.FinishedAt > after {
				t.Errorf("command %s finished_at = %v, want a reading of the database clock between %d and %d",
					id, cmd.FinishedAt, before, after)
			}
		}
		lines := reconcileLostLinesByCommand(t, h)
		for _, id := range []string{"cmd-1", "cmd-2"} {
			line, ok := lines[id]
			if !ok || line.Level != "WARN" || line.Fields["sandbox_id"] != "gone" || line.Fields["cause"] != "instance-lost" {
				t.Errorf("command %s line = %+v, want a Warn with sandbox_id gone and cause instance-lost", id, line)
			}
		}
		suspended := h.logs.withMessage(t, reconcileSuspendLostMessage)
		if len(suspended) != 1 || suspended[0].Level != "WARN" || suspended[0].Fields["sandbox_id"] != "gone" ||
			suspended[0].Fields["tenant_id"] != string(tablesTestTenant) {
			t.Errorf("suspend lines = %+v, want one Warn with sandbox_id and tenant_id", suspended)
		}
		if got := reconcileFinishedCount(t, h, sandbox.ReasonLost); got != 2 {
			t.Errorf("sandbox.commands.finished for lost = %d, want 2", got)
		}
		if got := h.actionCount(t, reconcileStepSuspendLost); got != 1 {
			t.Errorf("suspend-lost actions = %d, want 1", got)
		}
		if got := h.actionCount(t, reconcileStepCommandsLost); got != 0 {
			t.Errorf("commands-lost actions = %d, want 0: step 4 counts only suspend-lost", got)
		}
	})
}

// TestReconcileOnceSuspendRollsBackWhenVacateFails checks that a failed slot
// release rolls back the whole suspension of a lost instance, leaving the row
// and its commands unchanged and logging a failure.
func TestReconcileOnceSuspendRollsBackWhenVacateFails(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		h := newReconcileHarness(t, e)
		seedReconcileSandbox(t, h.testManager, tablesTestTenant, "gone", rowStateRunning)
		reconcileExec(t, h.testManager, `UPDATE `+sandboxesTable+` SET published = '[]' WHERE id = 'gone'`)
		seedReconcileCommand(t, h.testManager, tablesTestTenant, "gone", "cmd-1")
		reconcileObserving(h.testManager, nil)
		var seen string
		h.slots.vacateFn = func(tx *gorm.DB, _ string) error {
			// The write of the row is already in this transaction.
			if err := tx.Raw(`SELECT state FROM ` + sandboxesTable + ` WHERE id = 'gone'`).Scan(&seen).Error; err != nil {
				t.Errorf("reading the row through the transaction vacate was given: %v", err)
			}
			return errors.New("slot table unavailable")
		}

		if err := h.round(t); err != nil {
			t.Fatalf("reconcileOnce: %v", err)
		}

		if seen != rowStateSuspended {
			t.Errorf("vacate saw the row as %q through its transaction, want suspended", seen)
		}
		row := reconcileStoredSandbox(t, h.testManager, tablesTestTenant, "gone")
		if row.State != rowStateRunning || row.Generation != 3 || row.SuspendReason != "" || row.Published == nil {
			t.Errorf("row = state %q generation %d reason %q published %v, want it rolled back to running, 3, no reason, '[]'",
				row.State, row.Generation, row.SuspendReason, row.Published)
		}
		if cmd := reconcileStoredCommand(t, h.testManager, tablesTestTenant, "cmd-1"); cmd.State != rowCommandRunning {
			t.Errorf("command state = %q, want running", cmd.State)
		}
		if got := h.actionCount(t, reconcileStepSuspendLost); got != 0 {
			t.Errorf("suspend-lost actions = %d, want 0", got)
		}
		if got := reconcileFinishedCount(t, h, sandbox.ReasonLost); got != 0 {
			t.Errorf("sandbox.commands.finished for lost = %d, want 0", got)
		}
		for _, msg := range []string{reconcileSuspendLostMessage, commandLostMessage} {
			if lines := h.logs.withMessage(t, msg); len(lines) != 0 {
				t.Errorf("lines %q = %+v, want none", msg, lines)
			}
		}
		failures := h.logs.withMessage(t, reconcileFailureMessage)
		if len(failures) != 1 || failures[0].Level != "WARN" || failures[0].Fields["sandbox_id"] != "gone" ||
			failures[0].Fields["operation"] != reconcileStepSuspendLost {
			t.Errorf("failure lines = %+v, want one Warn for gone with operation suspend-lost", failures)
		}
	})
}

// TestReconcileOnceSuspendYieldsToNewerGeneration checks that a round leaves a
// sandbox alone when its row moved to a newer generation after the round read
// it, so a concurrent change wins over the lost-instance suspension.
func TestReconcileOnceSuspendYieldsToNewerGeneration(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		h := newReconcileHarness(t, e)
		seedReconcileSandbox(t, h.testManager, tablesTestTenant, "gone", rowStateRunning)
		seedReconcileCommand(t, h.testManager, tablesTestTenant, "gone", "cmd-1")
		h.runtime.observeFn = func(context.Context) ([]sandbox.Observed, error) {
			reconcileExec(t, h.testManager, `UPDATE `+sandboxesTable+` SET generation = generation + 1 WHERE id = 'gone'`)
			return nil, nil
		}

		if err := h.round(t); err != nil {
			t.Fatalf("reconcileOnce: %v", err)
		}
		row := reconcileStoredSandbox(t, h.testManager, tablesTestTenant, "gone")
		if row.State != rowStateRunning || row.Generation != 4 || row.SuspendReason != "" {
			t.Errorf("row = state %q generation %d reason %q, want it untouched at running, 4", row.State, row.Generation, row.SuspendReason)
		}
		if cmd := reconcileStoredCommand(t, h.testManager, tablesTestTenant, "cmd-1"); cmd.State != rowCommandRunning {
			t.Errorf("command state = %q, want running", cmd.State)
		}
		if n := len(h.slots.vacateCalls.all()); n != 0 {
			t.Errorf("vacate was called %d times, want none", n)
		}
		for _, msg := range []string{reconcileSuspendLostMessage, commandLostMessage, reconcileFailureMessage} {
			if lines := h.logs.withMessage(t, msg); len(lines) != 0 {
				t.Errorf("lines %q = %+v, want none", msg, lines)
			}
		}
		if got := h.actionCount(t, reconcileStepSuspendLost); got != 0 {
			t.Errorf("suspend-lost actions = %d, want 0", got)
		}
		if got := reconcileFinishedCount(t, h, sandbox.ReasonLost); got != 0 {
			t.Errorf("sandbox.commands.finished for lost = %d, want 0", got)
		}
	})
}

// TestReconcileOnceReleasesRunningInstanceOfSuspendedRow checks that a round
// releases the instance of a suspended sandbox under an exclusive lease, hands
// the lease back even on failure, and counts only successes.
func TestReconcileOnceReleasesRunningInstanceOfSuspendedRow(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		h := newReconcileHarness(t, e)
		seedReconcileSandbox(t, h.testManager, tablesTestTenant, "good", rowStateSuspended)
		seedReconcileSandbox(t, h.testManager, tablesTestTenant, "bad", rowStateSuspended)
		reconcileObserving(h.testManager, []string{"good", "bad"})
		var mu sync.Mutex
		releaseCtx := map[string]context.Context{}
		h.runtime.releaseFn = func(ctx context.Context, id string) error {
			mu.Lock()
			releaseCtx[id] = ctx
			mu.Unlock()
			if id == "bad" {
				return errors.New("daemon refused")
			}
			return nil
		}

		if err := h.round(t); err != nil {
			t.Fatalf("reconcileOnce: %v", err)
		}
		calls := map[string]fakeAcquireCall{}
		for _, c := range h.leaser.acquireCalls.all() {
			calls[c.Ref.ID] = c
		}
		for _, id := range []string{"good", "bad"} {
			want := fakeAcquireCall{Ref: sandboxRef{TenantID: string(tablesTestTenant), ID: id}, Mode: leaseExclusive, Op: "release"}
			if calls[id] != want {
				t.Errorf("acquire for %s = %+v, want %+v", id, calls[id], want)
			}
		}
		for _, lease := range h.leaser.leases() {
			id := lease.Row().ID
			mu.Lock()
			got := releaseCtx[id]
			mu.Unlock()
			if got != lease.Context() {
				t.Errorf("Release of %s ran under a context other than the lease's", id)
			}
			if n := len(lease.releaseCalls.all()); n != 1 {
				t.Errorf("lease of %s was handed back %d times, want once, also after a failed Release", id, n)
			}
		}
		if got := h.actionCount(t, reconcileStepRelease); got != 1 {
			t.Errorf("release actions = %d, want 1: only the successful release counts", got)
		}
		if got := h.runtimeCalls(t, "release"); got != 2 {
			t.Errorf("release was recorded %d times, want 2", got)
		}
		failures := h.logs.withMessage(t, reconcileFailureMessage)
		if len(failures) != 1 || failures[0].Level != "WARN" || failures[0].Fields["sandbox_id"] != "bad" ||
			failures[0].Fields["operation"] != reconcileStepRelease {
			t.Errorf("failure lines = %+v, want one Warn for bad with operation release", failures)
		}
	})
}

// TestReconcileOnceReleaseYieldsToChangedRow checks that releasing the instance
// of a suspended sandbox is skipped when its row changed since it was read, by
// a newer generation or by a resume.
func TestReconcileOnceReleaseYieldsToChangedRow(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		h := newReconcileHarness(t, e)
		seedReconcileSandbox(t, h.testManager, tablesTestTenant, "newer", rowStateSuspended)
		seedReconcileSandbox(t, h.testManager, tablesTestTenant, "resumed", rowStateSuspended)
		reconcileObserving(h.testManager, []string{"newer", "resumed"})
		observe := h.runtime.observeFn
		h.runtime.observeFn = func(ctx context.Context) ([]sandbox.Observed, error) {
			reconcileExec(t, h.testManager, `UPDATE `+sandboxesTable+` SET generation = generation + 1 WHERE id = 'newer'`)
			reconcileExec(t, h.testManager, `UPDATE `+sandboxesTable+` SET state = 'running' WHERE id = 'resumed'`)
			return observe(ctx)
		}

		if err := h.round(t); err != nil {
			t.Fatalf("reconcileOnce: %v", err)
		}
		if calls := h.runtime.releaseCalls.all(); len(calls) != 0 {
			t.Errorf("Release was called for %v, want no call", calls)
		}
		if n := len(h.leaser.leases()); n != 0 {
			t.Errorf("%d leases were handed out, want none: the acquire rolls back", n)
		}
		if lines := h.logs.withMessage(t, reconcileFailureMessage); len(lines) != 0 {
			t.Errorf("failure lines = %+v, want none", lines)
		}
		if got := h.actionCount(t, reconcileStepRelease); got != 0 {
			t.Errorf("release actions = %d, want 0", got)
		}
	})
}

// TestReconcileOnceClosesCommandsLeftByForcedSuspend checks that a round
// finishes as lost the running commands of a suspended sandbox, leaving
// finished ones, rows no longer suspended and later commands alone.
func TestReconcileOnceClosesCommandsLeftByForcedSuspend(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		h := newReconcileHarness(t, e)
		seedReconcileSandbox(t, h.testManager, tablesTestTenant, "forced", rowStateSuspended)
		seedReconcileSandbox(t, h.testManager, tablesTestTenant, "drained", rowStateSuspended)
		seedReconcileSandbox(t, h.testManager, reconcileOtherTenant, "moved", rowStateSuspended)
		seedReconcileCommand(t, h.testManager, tablesTestTenant, "forced", "read-1")
		seedReconcileCommand(t, h.testManager, tablesTestTenant, "forced", "read-2")
		seedReconcileCommand(t, h.testManager, tablesTestTenant, "drained", "done-elsewhere")
		seedReconcileCommand(t, h.testManager, reconcileOtherTenant, "moved", "stays")
		reconcileObserving(h.testManager, nil)
		h.runtime.observeFn = func(context.Context) ([]sandbox.Observed, error) {
			reconcileExec(t, h.testManager, `UPDATE `+commandsTable+
				` SET state = 'finished', reason = 'exited', finished_at = 1 WHERE id = 'read-2' OR id = 'done-elsewhere'`)
			seedReconcileCommand(t, h.testManager, tablesTestTenant, "forced", "later")
			reconcileExec(t, h.testManager, `UPDATE `+sandboxesTable+` SET state = 'running' WHERE id = 'moved'`)
			return nil, nil
		}
		generation := reconcileStoredSandbox(t, h.testManager, tablesTestTenant, "forced").Generation
		before := reconcileDatabaseNow(t, h.testManager)

		if err := h.round(t); err != nil {
			t.Fatalf("reconcileOnce: %v", err)
		}
		after := reconcileDatabaseNow(t, h.testManager)

		first := reconcileStoredCommand(t, h.testManager, tablesTestTenant, "read-1")
		if first.State != rowCommandFinished || first.Reason != string(sandbox.ReasonLost) ||
			first.FinishedAt == nil || *first.FinishedAt < before || *first.FinishedAt > after {
			t.Errorf("read-1 = state %q reason %q finished_at %v, want finished, lost, a database clock reading",
				first.State, first.Reason, first.FinishedAt)
		}
		if second := reconcileStoredCommand(t, h.testManager, tablesTestTenant, "read-2"); second.Reason != "exited" {
			t.Errorf("read-2 reason = %q, want the exited an earlier writer stored", second.Reason)
		}
		if later := reconcileStoredCommand(t, h.testManager, tablesTestTenant, "later"); later.State != rowCommandRunning {
			t.Errorf("a command inserted after the read is %q, want running", later.State)
		}
		if stays := reconcileStoredCommand(t, h.testManager, reconcileOtherTenant, "stays"); stays.State != rowCommandRunning {
			t.Errorf("a command of a row that is no longer suspended is %q, want running", stays.State)
		}
		row := reconcileStoredSandbox(t, h.testManager, tablesTestTenant, "forced")
		if row.State != rowStateSuspended || row.Generation != generation {
			t.Errorf("sandbox row = state %q generation %d, want suspended and %d unchanged", row.State, row.Generation, generation)
		}
		lines := reconcileLostLinesByCommand(t, h)
		if len(lines) != 1 {
			t.Errorf("command lines = %+v, want one for read-1", lines)
		}
		if line := lines["read-1"]; line.Level != "WARN" || line.Fields["sandbox_id"] != "forced" || line.Fields["cause"] != "forced-suspend" {
			t.Errorf("read-1 line = %+v, want a Warn with sandbox_id forced and cause forced-suspend", line)
		}
		if got := reconcileFinishedCount(t, h, sandbox.ReasonLost); got != 1 {
			t.Errorf("sandbox.commands.finished for lost = %d, want 1", got)
		}
		if got := h.actionCount(t, reconcileStepCommandsLost); got != 1 {
			t.Errorf("commands-lost actions = %d, want 1: drained and moved rows count nothing", got)
		}
		if lines := h.logs.withMessage(t, reconcileFailureMessage); len(lines) != 0 {
			t.Errorf("failure lines = %+v, want none", lines)
		}
	})
}

// TestReconcileOnceLeavesConsistentSandboxesAlone checks that a round changes
// and logs nothing for a suspended sandbox without an instance and a running
// one whose instance and addresses exist.
func TestReconcileOnceLeavesConsistentSandboxesAlone(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		h := newReconcileHarness(t, e)
		seedReconcileSandbox(t, h.testManager, tablesTestTenant, "parked", rowStateSuspended)
		seedReconcileSandbox(t, h.testManager, tablesTestTenant, "live", rowStateRunning)
		reconcileExec(t, h.testManager, `UPDATE `+sandboxesTable+` SET published = '[]' WHERE id = 'live'`)
		reconcileObserving(h.testManager, []string{"live"})
		snapshot := func() []sandboxRow {
			return []sandboxRow{
				reconcileStoredSandbox(t, h.testManager, tablesTestTenant, "parked"),
				reconcileStoredSandbox(t, h.testManager, tablesTestTenant, "live"),
			}
		}
		want := snapshot()

		for round := 1; round <= 3; round++ {
			if err := h.round(t); err != nil {
				t.Fatalf("round %d: %v", round, err)
			}
			if got := snapshot(); !reflect.DeepEqual(got, want) {
				t.Fatalf("rows after round %d = %+v, want them unchanged: %+v", round, got, want)
			}
		}
		if n := len(h.leaser.acquireCalls.all()); n != 0 {
			t.Errorf("acquire was called %d times, want none", n)
		}
		if n := len(h.slots.vacateCalls.all()); n != 0 {
			t.Errorf("vacate was called %d times, want none", n)
		}
		for _, step := range []string{reconcileStepSuspendLost, reconcileStepRelease, reconcileStepCommandsLost} {
			if got := h.actionCount(t, step); got != 0 {
				t.Errorf("%s actions = %d, want 0", step, got)
			}
		}
		for _, line := range h.logs.lines(t) {
			if line.Msg != reconcileRoundMessage {
				t.Errorf("unexpected line %+v: a consistent sandbox is not logged about", line)
			}
		}
	})
}

// reconcileLostEvents decodes the state events the fake outbox holds.
func reconcileLostEvents(t *testing.T, tm *testManager) []suspendStagedEvent {
	t.Helper()
	return suspendDecodeEvents(t, tm.outbox.staged(t))
}

// TestReconcileLostStagesSuspended checks that suspending a row whose instance
// is gone stages one suspended event with the instance-lost reason, in the
// transaction that also gives the slot back and finishes the commands, so a
// failure there takes the event back.
func TestReconcileLostStagesSuspended(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		t.Run("the round commits the event", func(t *testing.T) {
			h := newReconcileHarness(t, e, withOutbox())
			seedReconcileSandbox(t, h.testManager, tablesTestTenant, "gone", rowStateRunning)
			seedReconcileCommand(t, h.testManager, tablesTestTenant, "gone", "cmd-1")
			reconcileObserving(h.testManager, nil)
			var state string
			var inside []event.Event
			h.slots.vacateFn = func(tx *gorm.DB, _ string) error {
				if err := tx.Raw(`SELECT state FROM ` + sandboxesTable + ` WHERE id = 'gone'`).Scan(&state).Error; err != nil {
					t.Errorf("reading the row through the transaction vacate was given: %v", err)
				}
				inside = h.outbox.stagedIn(t, tx)
				return nil
			}

			if err := h.round(t); err != nil {
				t.Fatalf("reconcileOnce: %v", err)
			}

			if state != rowStateSuspended || len(inside) != 1 {
				t.Errorf("the transaction saw state %q and %d events, want suspended and 1", state, len(inside))
			}
			want := suspendStagedEvent{
				Type:     sandbox.EventStateSuspended,
				TenantID: string(tablesTestTenant),
				Payload:  sandbox.StateChanged{SandboxID: "gone", Reason: sandbox.SuspendInstanceLost},
			}
			if got := reconcileLostEvents(t, h.testManager); len(got) != 1 || got[0] != want {
				t.Errorf("staged events = %+v, want [%+v]", got, want)
			}
			if cmd := reconcileStoredCommand(t, h.testManager, tablesTestTenant, "cmd-1"); cmd.State != rowCommandFinished {
				t.Errorf("command state = %q, want finished", cmd.State)
			}
		})

		t.Run("the event goes with the row when the transaction fails", func(t *testing.T) {
			h := newReconcileHarness(t, e, withOutbox())
			seedReconcileSandbox(t, h.testManager, tablesTestTenant, "gone", rowStateRunning)
			reconcileObserving(h.testManager, nil)
			h.slots.vacateFn = func(*gorm.DB, string) error { return errors.New("slot table unavailable") }

			if err := h.round(t); err != nil {
				t.Fatalf("reconcileOnce: %v", err)
			}
			if got := h.outbox.attempts.all(); len(got) != 1 {
				t.Errorf("staging attempts = %d, want 1: the event is staged before the slot is given back", len(got))
			}
			if got := reconcileLostEvents(t, h.testManager); len(got) != 0 {
				t.Errorf("staged events = %+v, want none after the rollback", got)
			}
			if row := reconcileStoredSandbox(t, h.testManager, tablesTestTenant, "gone"); row.State != rowStateRunning {
				t.Errorf("state = %q, want running after the rollback", row.State)
			}
		})

		t.Run("a refused event leaves the row running", func(t *testing.T) {
			h := newReconcileHarness(t, e, withOutbox())
			seedReconcileSandbox(t, h.testManager, tablesTestTenant, "gone", rowStateRunning)
			reconcileObserving(h.testManager, nil)
			h.outbox.failWith(errors.New("outbox refused the event"))

			if err := h.round(t); err != nil {
				t.Fatalf("reconcileOnce: %v", err)
			}
			if row := reconcileStoredSandbox(t, h.testManager, tablesTestTenant, "gone"); row.State != rowStateRunning {
				t.Errorf("state = %q, want running", row.State)
			}
			failures := h.logs.withMessage(t, reconcileFailureMessage)
			if len(failures) != 1 || failures[0].Fields["operation"] != reconcileStepSuspendLost {
				t.Errorf("failure lines = %+v, want one for operation suspend-lost", failures)
			}
			if n := len(h.slots.vacateCalls.all()); n != 0 {
				t.Errorf("vacate calls = %d, want 0", n)
			}
		})
	})
}

// TestReconcileLostRowChangedStagesNothing checks that a row that changed
// after the round read it gets no suspended event.
func TestReconcileLostRowChangedStagesNothing(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		h := newReconcileHarness(t, e, withOutbox())
		seedReconcileSandbox(t, h.testManager, tablesTestTenant, "gone", rowStateRunning)
		h.runtime.observeFn = func(context.Context) ([]sandbox.Observed, error) {
			reconcileExec(t, h.testManager, `UPDATE `+sandboxesTable+` SET generation = generation + 1 WHERE id = 'gone'`)
			return nil, nil
		}

		if err := h.round(t); err != nil {
			t.Fatalf("reconcileOnce: %v", err)
		}
		if row := reconcileStoredSandbox(t, h.testManager, tablesTestTenant, "gone"); row.State != rowStateRunning {
			t.Errorf("state = %q, want running", row.State)
		}
		if got := h.outbox.attempts.all(); len(got) != 0 {
			t.Errorf("staging attempts = %+v, want none", got)
		}
		if got := reconcileLostEvents(t, h.testManager); len(got) != 0 {
			t.Errorf("staged events = %+v, want none", got)
		}
	})
}

// TestReconcileLostClearsResumePending checks that suspending a lost instance
// clears the resume mark of the row, with or without an outbox, and stages the
// suspended event alone.
func TestReconcileLostClearsResumePending(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		for _, withEvents := range []bool{true, false} {
			name := "without an outbox"
			var opts []testOption
			if withEvents {
				name = "with an outbox"
				opts = append(opts, withOutbox())
			}
			t.Run(name, func(t *testing.T) {
				h := newReconcileHarness(t, e, opts...)
				seedReconcileSandbox(t, h.testManager, tablesTestTenant, "gone", rowStateRunning)
				reconcileExec(t, h.testManager, `UPDATE `+sandboxesTable+` SET resume_pending = ? WHERE id = 'gone'`, true)
				reconcileObserving(h.testManager, nil)

				if err := h.round(t); err != nil {
					t.Fatalf("reconcileOnce: %v", err)
				}
				row := reconcileStoredSandbox(t, h.testManager, tablesTestTenant, "gone")
				if row.State != rowStateSuspended || row.ResumePending {
					t.Errorf("row = state %q resume_pending %v, want suspended and false", row.State, row.ResumePending)
				}
				if !withEvents {
					return
				}
				got := reconcileLostEvents(t, h.testManager)
				if len(got) != 1 || got[0].Type != sandbox.EventStateSuspended {
					t.Errorf("staged events = %+v, want the suspended event alone", got)
				}
			})
		}
	})
}
