package manager

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/sandbox"
	"github.com/vislake/speed/pkg/tenant"
)

const reconcileOtherTenant tenant.ID = "beta"

// reconcileLogs collects the lines of a JSON slog handler. It is safe for
// concurrent use.
type reconcileLogs struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *reconcileLogs) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

// reconcileLine is one decoded log line.
type reconcileLine struct {
	Level  string
	Msg    string
	Fields map[string]any
}

// lines returns every line logged so far.
func (l *reconcileLogs) lines(t *testing.T) []reconcileLine {
	t.Helper()
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []reconcileLine
	for text := range strings.SplitSeq(strings.TrimSpace(l.buf.String()), "\n") {
		if text == "" {
			continue
		}
		var fields map[string]any
		if err := json.Unmarshal([]byte(text), &fields); err != nil {
			t.Fatalf("decoding the log line %q: %v", text, err)
		}
		line := reconcileLine{Fields: fields}
		line.Level, _ = fields["level"].(string)
		line.Msg, _ = fields["msg"].(string)
		out = append(out, line)
	}
	return out
}

// withMessage returns the lines whose message is msg.
func (l *reconcileLogs) withMessage(t *testing.T, msg string) []reconcileLine {
	t.Helper()
	var out []reconcileLine
	for _, line := range l.lines(t) {
		if line.Msg == msg {
			out = append(out, line)
		}
	}
	return out
}

// reconcileSQLErrors is a gorm logger that keeps the errors of failed
// statements instead of logging them, for a case that fails a statement on
// purpose and asserts the failure itself.
type reconcileSQLErrors struct {
	mu   sync.Mutex
	errs []error
}

func (l *reconcileSQLErrors) LogMode(logger.LogLevel) logger.Interface { return l }
func (l *reconcileSQLErrors) Info(context.Context, string, ...any)     {}
func (l *reconcileSQLErrors) Warn(context.Context, string, ...any)     {}
func (l *reconcileSQLErrors) Error(context.Context, string, ...any)    {}

func (l *reconcileSQLErrors) Trace(_ context.Context, _ time.Time, _ func() (string, int64), err error) {
	if err == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.errs = append(l.errs, err)
}

// failures returns the errors of the statements that failed so far.
func (l *reconcileSQLErrors) failures() []error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.errs)
}

// reconcileHarness is a test manager that logs into a buffer and reports to a
// manual metric reader.
type reconcileHarness struct {
	*testManager
	logs   *reconcileLogs
	reader *sdkmetric.ManualReader
}

// newReconcileHarness builds a manager on the engine whose logger and meter
// the test can read back.
func newReconcileHarness(t *testing.T, e engine, opts ...testOption) *reconcileHarness {
	t.Helper()
	reader, meter := readerFor(t)
	tm := newTestManager(t, e, append([]testOption{withMeter(meter)}, opts...)...)
	logs := &reconcileLogs{}
	tm.m.logger = slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	return &reconcileHarness{testManager: tm, logs: logs, reader: reader}
}

// round runs one round under the test's context.
func (h *reconcileHarness) round(t *testing.T) error {
	t.Helper()
	return h.m.reconcileOnce(t.Context())
}

// actionCount returns the value sandbox.reconcile.actions holds for action.
func (h *reconcileHarness) actionCount(t *testing.T, action string) int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := h.reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("collecting metrics: %v", err)
	}
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != reconcileActionsInstrument {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("%s is a %T, want a sum", m.Name, m.Data)
			}
			for _, point := range sum.DataPoints {
				if v, found := point.Attributes.Value(attribute.Key(reconcileActionAttribute)); found && v.AsString() == action {
					return point.Value
				}
			}
		}
	}
	return 0
}

// roundDurations returns the observations of sandbox.reconcile.duration.
func (h *reconcileHarness) roundDurations(t *testing.T) (count uint64, sum float64) {
	t.Helper()
	data, ok := collected(t, h.reader, reconcileDurationInstrument).Data.(metricdata.Histogram[float64])
	if !ok {
		t.Fatalf("%s is not a float histogram", reconcileDurationInstrument)
	}
	for _, point := range data.DataPoints {
		count += point.Count
		sum += point.Sum
	}
	return count, sum
}

// runtimeCalls returns how many backend calls of op sandbox.runtime.duration
// recorded.
func (h *reconcileHarness) runtimeCalls(t *testing.T, op string) uint64 {
	t.Helper()
	data, ok := collected(t, h.reader, runtimeDurationInstrument).Data.(metricdata.Histogram[float64])
	if !ok {
		t.Fatalf("%s is not a float histogram", runtimeDurationInstrument)
	}
	var count uint64
	for _, point := range data.DataPoints {
		if v, found := point.Attributes.Value(attribute.Key(operationAttribute)); found && v.AsString() == op {
			count += point.Count
		}
	}
	return count
}

// seedReconcileSandbox inserts a sandbox row of the tenant in the given
// state, with no lease and no idempotency key, and returns it.
func seedReconcileSandbox(t *testing.T, tm *testManager, tenantID tenant.ID, id, state string) sandboxRow {
	t.Helper()
	row, err := newSandboxRow(tenantID, id, tablesDeclaration(), tablesEffectiveLimits(), 1_700_000_000_123)
	if err != nil {
		t.Fatalf("building the row of %s: %v", id, err)
	}
	row.IdempotencyKey = nil
	row.State = state
	row.Generation = 3
	if err = tm.seeded(t).Create(&row).Error; err != nil {
		t.Fatalf("seeding sandbox %s: %v", id, err)
	}
	return row
}

// seedReconcileCommand inserts a running command row of a sandbox.
func seedReconcileCommand(t *testing.T, tm *testManager, tenantID tenant.ID, sandboxID, id string) commandRow {
	t.Helper()
	row, err := newCommandRow(tenantID, id, sandboxID,
		sandbox.CommandSpec{Argv: []string{"sleep", "60"}, Dir: "/work"}, time.Minute, 1_700_000_001_000)
	if err != nil {
		t.Fatalf("building the command row %s: %v", id, err)
	}
	if err = tm.seeded(t).Create(&row).Error; err != nil {
		t.Fatalf("seeding command %s: %v", id, err)
	}
	return row
}

// reconcileLeaseSandbox sets the lease of a row to end offset after the database's own
// present reading; a negative offset is a lease that has ended.
func reconcileLeaseSandbox(t *testing.T, tm *testManager, tenantID tenant.ID, id string, offset time.Duration) {
	t.Helper()
	err := tm.seeded(t).Exec(fmt.Sprintf(`UPDATE %s SET lease_holder = 'someone', lease_until = %s + ? WHERE tenant_id = ? AND id = ?`,
		sandboxesTable, tm.m.stmts.Now), offset.Milliseconds(), string(tenantID), id).Error
	if err != nil {
		t.Fatalf("setting the lease of %s: %v", id, err)
	}
}

// reconcileObserving makes the fake runtime report the compute instances; those named
// in running are running and those in leftover are only a record directory.
func reconcileObserving(tm *testManager, running []string, leftover ...string) {
	tm.runtime.observeFn = func(context.Context) ([]sandbox.Observed, error) {
		var out []sandbox.Observed
		for _, id := range running {
			out = append(out, sandbox.Observed{SandboxID: id, Running: true})
		}
		for _, id := range leftover {
			out = append(out, sandbox.Observed{SandboxID: id})
		}
		return out, nil
	}
}

// reconcileRowByID finds a row among those one read returned.
func reconcileRowByID(t *testing.T, rows []reconcileRow, id string) reconcileRow {
	t.Helper()
	for _, row := range rows {
		if row.ID == id {
			return row
		}
	}
	t.Fatalf("the read returned no row of %s: %+v", id, rows)
	return reconcileRow{}
}

// TestReconcileOnceReadsAllRowsWithoutEncryptedColumns checks that a round
// reads all tenants' rows and running commands without the encrypted columns,
// so undecryptable rows are still reconciled, and records the per-state counts.
func TestReconcileOnceReadsAllRowsWithoutEncryptedColumns(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		h := newReconcileHarness(t, e)
		seedReconcileSandbox(t, h.testManager, tablesTestTenant, "run-a", rowStateRunning)
		seedReconcileSandbox(t, h.testManager, tablesTestTenant, "sus-a", rowStateSuspended)
		seedReconcileSandbox(t, h.testManager, reconcileOtherTenant, "run-b", rowStateRunning)
		seedReconcileSandbox(t, h.testManager, reconcileOtherTenant, "dead-b", rowStateDestroyed)
		seedReconcileCommand(t, h.testManager, tablesTestTenant, "run-a", "cmd-a")
		seedReconcileCommand(t, h.testManager, reconcileOtherTenant, "run-b", "cmd-b")
		// With their addresses written no step leases the running rows, which
		// would read the overwritten columns in full.
		if err := h.seeded(t).Exec(`UPDATE `+sandboxesTable+` SET published = '[]' WHERE state = ?`, rowStateRunning).Error; err != nil {
			t.Fatalf("writing the published addresses: %v", err)
		}

		sealed := func(sql string) {
			t.Helper()
			if err := h.seeded(t).Exec(sql, "not a ciphertext").Error; err != nil {
				t.Fatalf("overwriting a sealed column: %v", err)
			}
		}
		sealed(`UPDATE ` + sandboxesTable + ` SET env = ?`)
		sealed(`UPDATE ` + commandsTable + ` SET argv = ?`)
		sealed(`UPDATE ` + commandsTable + ` SET dir = ?`)

		rejected := &reconcileSQLErrors{}
		var control sandboxRow
		if err := h.seeded(t).Session(&gorm.Session{Logger: rejected}).Where("id = ?", "run-a").Take(&control).Error; err == nil {
			t.Fatal("a full read of the overwritten row succeeded, so the case proves nothing")
		}
		if got := rejected.failures(); len(got) != 1 {
			t.Fatalf("the full read of the overwritten row failed %d statements, want 1: %v", len(got), got)
		}

		ctx := tenant.CrossTenant(t.Context())
		round := &reconcileRound{m: h.m}
		rows, commands, err := round.readRows(ctx)
		if err != nil {
			t.Fatalf("readRows: %v", err)
		}
		if len(rows) != 4 {
			t.Fatalf("readRows returned %d rows, want 4: %+v", len(rows), rows)
		}
		for id, want := range map[string]struct{ tenant, state string }{
			"run-a": {string(tablesTestTenant), rowStateRunning}, "sus-a": {string(tablesTestTenant), rowStateSuspended},
			"run-b": {string(reconcileOtherTenant), rowStateRunning}, "dead-b": {string(reconcileOtherTenant), rowStateDestroyed},
		} {
			row := reconcileRowByID(t, rows, id)
			if row.TenantID != want.tenant || row.State != want.state || row.Generation != 3 {
				t.Errorf("row %s = %+v, want tenant %s state %s generation 3", id, row, want.tenant, want.state)
			}
		}
		for ref, id := range map[sandboxRef]string{
			{TenantID: string(tablesTestTenant), ID: "run-a"}:     "cmd-a",
			{TenantID: string(reconcileOtherTenant), ID: "run-b"}: "cmd-b",
		} {
			if got := commands[ref]; len(got) != 1 || got[0].ID != id || got[0].Argv != "" || got[0].Dir != "" {
				t.Errorf("running commands of %v = %+v, want only %s without its sealed columns", ref, got, id)
			}
		}

		reconcileObserving(h.testManager, []string{"run-a", "run-b"})
		if err = h.round(t); err != nil {
			t.Fatalf("reconcileOnce: %v", err)
		}
		if failures := h.logs.withMessage(t, reconcileFailureMessage); len(failures) != 0 {
			t.Errorf("failure lines = %+v, want none", failures)
		}
		counts, ok := h.m.recon.latestCounts()
		if !ok || counts != (reconcileCounts{Running: 2, Suspended: 1, Destroying: 1}) {
			t.Errorf("the counts of the round = %+v (read %v), want 2 running, 1 suspended, 1 destroying", counts, ok)
		}
	})
}

// TestReconcileOnceJudgesLeaseByDatabaseClock checks that a sandbox counts as
// leased by the database's clock and not the manager's, so a running lease is
// honoured and an ended or absent one is not.
func TestReconcileOnceJudgesLeaseByDatabaseClock(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		h := newReconcileHarness(t, e)
		h.manual.Set(time.Unix(4_000_000_000, 0))
		seedReconcileSandbox(t, h.testManager, tablesTestTenant, "held", rowStateRunning)
		seedReconcileSandbox(t, h.testManager, tablesTestTenant, "ended", rowStateRunning)
		seedReconcileSandbox(t, h.testManager, tablesTestTenant, "never", rowStateRunning)
		reconcileLeaseSandbox(t, h.testManager, tablesTestTenant, "held", time.Hour)
		reconcileLeaseSandbox(t, h.testManager, tablesTestTenant, "ended", -time.Hour)

		round := &reconcileRound{m: h.m}
		rows, _, err := round.readRows(tenant.CrossTenant(t.Context()))
		if err != nil {
			t.Fatalf("readRows: %v", err)
		}
		for id, want := range map[string]bool{"held": true, "ended": false, "never": false} {
			if got := reconcileRowByID(t, rows, id).Held; got != want {
				t.Errorf("row %s held = %v, want %v with the manager's clock far from the database's", id, got, want)
			}
		}
		reconcileObserving(h.testManager, nil)
		if err = h.round(t); err != nil {
			t.Fatalf("reconcileOnce: %v", err)
		}
	})
}

// TestClassifyForReconcile checks which disposition a round picks for chosen
// combinations of row state, instance presence, running commands, unwritten
// published list, held lease and deleted tenant.
func TestClassifyForReconcile(t *testing.T) {
	cases := []struct {
		name  string
		facts reconcileFacts
		want  reconcileDisposition
	}{
		{"running with its instance and nothing to do", reconcileFacts{State: rowStateRunning, InstanceRunning: true}, reconcileNothing},
		{"running without its instance", reconcileFacts{State: rowStateRunning}, reconcileSuspendLost},
		{"running without its instance and with commands", reconcileFacts{State: rowStateRunning, HasRunningCommands: true}, reconcileSuspendLost},
		{"running with commands", reconcileFacts{State: rowStateRunning, InstanceRunning: true, HasRunningCommands: true}, reconcileRunning},
		{"running with addresses unwritten", reconcileFacts{State: rowStateRunning, InstanceRunning: true, PublishedUnwritten: true}, reconcileRunning},
		{"running with a held lease and no instance", reconcileFacts{State: rowStateRunning, Held: true}, reconcileNothing},
		{"suspended without its instance", reconcileFacts{State: rowStateSuspended}, reconcileNothing},
		{"suspended with its instance", reconcileFacts{State: rowStateSuspended, InstanceRunning: true}, reconcileRelease},
		{"suspended with its instance and commands", reconcileFacts{State: rowStateSuspended, InstanceRunning: true, HasRunningCommands: true}, reconcileRelease},
		{"suspended with commands", reconcileFacts{State: rowStateSuspended, HasRunningCommands: true}, reconcileCommandsLost},
		{"suspended with unwritten addresses only", reconcileFacts{State: rowStateSuspended, PublishedUnwritten: true}, reconcileNothing},
		{"suspended with a held lease", reconcileFacts{State: rowStateSuspended, InstanceRunning: true, Held: true}, reconcileNothing},
		{"tombstone", reconcileFacts{State: rowStateDestroyed}, reconcileRemoveTombstone},
		{"tombstone with its instance", reconcileFacts{State: rowStateDestroyed, InstanceRunning: true}, reconcileRemoveTombstone},
		{"tombstone of a deleted tenant", reconcileFacts{State: rowStateDestroyed, TenantDeleted: true}, reconcileRemoveTombstone},
		{"held tombstone", reconcileFacts{State: rowStateDestroyed, Held: true}, reconcileNothing},
		{"running row of a deleted tenant", reconcileFacts{State: rowStateRunning, TenantDeleted: true}, reconcileDestroyTenantDeleted},
		{"running row of a deleted tenant without its instance", reconcileFacts{State: rowStateRunning, TenantDeleted: true, HasRunningCommands: true}, reconcileDestroyTenantDeleted},
		{"suspended row of a deleted tenant with its instance", reconcileFacts{State: rowStateSuspended, TenantDeleted: true, InstanceRunning: true}, reconcileDestroyTenantDeleted},
		{"held row of a deleted tenant", reconcileFacts{State: rowStateRunning, TenantDeleted: true, Held: true}, reconcileNothing},
		{"unknown state", reconcileFacts{State: "other", InstanceRunning: true}, reconcileNothing},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := classifyForReconcile(c.facts); got != c.want {
				t.Errorf("classifyForReconcile(%+v) = %d, want %d", c.facts, got, c.want)
			}
		})
	}
}

// TestClassifyResumePending checks that a running row with its instance and a
// pending resume is ensured, that the mark changes nothing else, and that a
// row without its instance is still suspended as lost.
func TestClassifyResumePending(t *testing.T) {
	cases := []struct {
		name  string
		facts reconcileFacts
		want  reconcileDisposition
	}{
		{"running with its instance and a pending resume", reconcileFacts{State: rowStateRunning, InstanceRunning: true, ResumePending: true}, reconcileRunning},
		{"running with its instance and no mark", reconcileFacts{State: rowStateRunning, InstanceRunning: true}, reconcileNothing},
		{"running without its instance and a pending resume", reconcileFacts{State: rowStateRunning, ResumePending: true}, reconcileSuspendLost},
		{"running with a pending resume and a held lease", reconcileFacts{State: rowStateRunning, InstanceRunning: true, ResumePending: true, Held: true}, reconcileNothing},
		{"running with a pending resume of a deleted tenant", reconcileFacts{State: rowStateRunning, InstanceRunning: true, ResumePending: true, TenantDeleted: true}, reconcileDestroyTenantDeleted},
		{"suspended with its instance and a mark", reconcileFacts{State: rowStateSuspended, InstanceRunning: true, ResumePending: true}, reconcileRelease},
		{"suspended without its instance and a mark", reconcileFacts{State: rowStateSuspended, ResumePending: true}, reconcileNothing},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := classifyForReconcile(c.facts); got != c.want {
				t.Errorf("classifyForReconcile(%+v) = %d, want %d", c.facts, got, c.want)
			}
		})
	}
}

// TestReconcileOnceObserveFailureFailsRound checks that a failed observation
// fails the round with a runtime-unavailable error before any other backend
// call, and the round's duration is still recorded.
func TestReconcileOnceObserveFailureFailsRound(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		h := newReconcileHarness(t, e)
		seedReconcileSandbox(t, h.testManager, tablesTestTenant, "run-a", rowStateRunning)
		seedReconcileSandbox(t, h.testManager, tablesTestTenant, "dead-a", rowStateDestroyed)
		cause := errors.New("daemon unreachable")
		h.runtime.observeFn = func(context.Context) ([]sandbox.Observed, error) {
			h.manual.Advance(250 * time.Millisecond)
			return []sandbox.Observed{{SandboxID: "orphan", Running: true}}, cause
		}

		err := h.round(t)
		if !errors.Is(err, cause) || !errors.Is(err, sandbox.ErrRuntimeUnavailable) {
			t.Fatalf("reconcileOnce = %v, want an error wrapping the cause and ErrRuntimeUnavailable", err)
		}
		if got := len(h.runtime.removeCalls.all()) + len(h.runtime.releaseCalls.all()) + len(h.runtime.ensureCalls.all()); got != 0 {
			t.Errorf("the failed round made %d backend calls besides Observe", got)
		}
		if got := len(h.leaser.acquireCalls.all()) + len(h.destroyer.destroyCalls.all()) + len(h.refresher.refreshCalls.all()); got != 0 {
			t.Errorf("the failed round made %d seam calls", got)
		}
		if got := h.runtimeCalls(t, "observe"); got != 1 {
			t.Errorf("observe was recorded %d times, want 1", got)
		}
		count, sum := h.roundDurations(t)
		if count != 1 || sum != 0.25 {
			t.Errorf("round duration = %d observations summing to %v, want 1 of 0.25", count, sum)
		}
		ends := h.logs.withMessage(t, reconcileRoundMessage)
		if len(ends) != 1 || ends[0].Level != "DEBUG" || ends[0].Fields["duration_ms"] != float64(250) ||
			ends[0].Fields["sandboxes"] != float64(2) || ends[0].Fields["actions"] != float64(0) {
			t.Errorf("round end lines = %+v, want one Debug line with duration_ms 250, sandboxes 2, actions 0", ends)
		}
	})
}

// TestReconcileOnceRemovesOrphanInstances checks that a round removes every
// runtime instance, running or only a record directory, that has no sandbox
// row, without leasing, and logs each as a warning.
func TestReconcileOnceRemovesOrphanInstances(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		h := newReconcileHarness(t, e)
		reconcileObserving(h.testManager, []string{"orphan-1"}, "orphan-2")

		if err := h.round(t); err != nil {
			t.Fatalf("reconcileOnce: %v", err)
		}
		removed := h.runtime.removeCalls.all()
		slices.Sort(removed)
		if !slices.Equal(removed, []string{"orphan-1", "orphan-2"}) {
			t.Errorf("Remove was called for %v, want orphan-1 and orphan-2", removed)
		}
		if got := len(h.leaser.acquireCalls.all()); got != 0 {
			t.Errorf("removing orphans acquired %d leases, want none", got)
		}
		seen := map[string]bool{}
		for _, line := range h.logs.withMessage(t, reconcileOrphanMessage) {
			if line.Level != "WARN" {
				t.Errorf("orphan line level = %s, want WARN", line.Level)
			}
			id, _ := line.Fields["sandbox_id"].(string)
			seen[id] = true
		}
		if len(seen) != 2 || !seen["orphan-1"] || !seen["orphan-2"] {
			t.Errorf("orphan lines named %v, want orphan-1 and orphan-2", seen)
		}
		if got := h.actionCount(t, reconcileStepRemoveOrphan); got != 2 {
			t.Errorf("remove-orphan actions = %d, want 2", got)
		}
		if got := h.runtimeCalls(t, "remove"); got != 2 {
			t.Errorf("remove was recorded %d times, want 2", got)
		}
		ends := h.logs.withMessage(t, reconcileRoundMessage)
		if len(ends) != 1 || ends[0].Fields["actions"] != float64(2) {
			t.Errorf("round end lines = %+v, want one counting 2 actions", ends)
		}
	})
}

// TestReconcileOnceKeepsInstancesWithRows checks that an instance whose sandbox
// row exists, in any state and even one created after the round read the table,
// is never removed as an orphan.
func TestReconcileOnceKeepsInstancesWithRows(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		h := newReconcileHarness(t, e)
		seedReconcileSandbox(t, h.testManager, tablesTestTenant, "plain", rowStateRunning)
		seedReconcileSandbox(t, h.testManager, tablesTestTenant, "held", rowStateRunning)
		reconcileLeaseSandbox(t, h.testManager, tablesTestTenant, "held", time.Hour)
		seedReconcileSandbox(t, h.testManager, reconcileOtherTenant, "dead", rowStateDestroyed)
		reconcileObserving(h.testManager, []string{"plain", "held", "dead", "late"})
		observe := h.runtime.observeFn
		h.runtime.observeFn = func(ctx context.Context) ([]sandbox.Observed, error) {
			seedReconcileSandbox(t, h.testManager, reconcileOtherTenant, "late", rowStateRunning)
			return observe(ctx)
		}

		if err := h.round(t); err != nil {
			t.Fatalf("reconcileOnce: %v", err)
		}
		if removed := h.runtime.removeCalls.all(); len(removed) != 0 {
			t.Errorf("Remove was called for %v, want no call: every instance has a row", removed)
		}
		if got := h.actionCount(t, reconcileStepRemoveOrphan); got != 0 {
			t.Errorf("remove-orphan actions = %d, want 0", got)
		}
		if lines := h.logs.withMessage(t, reconcileOrphanMessage); len(lines) != 0 {
			t.Errorf("orphan lines = %+v, want none", lines)
		}
	})
}

// TestReconcileOnceRunsDispositionsConcurrently checks that a round works on
// exactly the reconcile concurrency limit of sandboxes at the same time, no
// fewer and no more.
func TestReconcileOnceRunsDispositionsConcurrently(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		const orphans = 3 * reconcileConcurrency
		h := newReconcileHarness(t, e)
		ids := make([]string, orphans)
		for i := range ids {
			ids[i] = fmt.Sprintf("orphan-%02d", i)
		}
		reconcileObserving(h.testManager, ids)

		// A Remove returns only once reconcileConcurrency of them are under
		// way together, so a round that runs them one after another, or fewer
		// at a time, fails its Removes after the wait limit.
		var inflight, peak atomic.Int64
		var once sync.Once
		full := make(chan struct{})
		h.runtime.removeFn = func(ctx context.Context, _ string) error {
			now := inflight.Add(1)
			defer inflight.Add(-1)
			for {
				seen := peak.Load()
				if now <= seen || peak.CompareAndSwap(seen, now) {
					break
				}
			}
			if now >= reconcileConcurrency {
				once.Do(func() { close(full) })
			}
			select {
			case <-full:
				return nil
			case <-time.After(coretest.Scale(30 * time.Second)):
				return errors.New("the other removals did not start")
			case <-ctx.Done():
				return ctx.Err()
			}
		}

		if err := h.round(t); err != nil {
			t.Fatalf("reconcileOnce: %v", err)
		}
		if got := h.actionCount(t, reconcileStepRemoveOrphan); got != orphans {
			t.Errorf("remove-orphan actions = %d, want %d", got, orphans)
		}
		if got := peak.Load(); got != reconcileConcurrency {
			t.Errorf("at most %d removals ran together, want exactly %d", got, reconcileConcurrency)
		}
		if lines := h.logs.withMessage(t, reconcileFailureMessage); len(lines) != 0 {
			t.Errorf("failure lines = %+v, want none", lines)
		}
	})
}

// TestReconcileOnceIsolatesAndLogsFailures checks that one sandbox's failed
// action neither stops the others nor fails the round and is logged as a
// warning, while a busy answer is skipped quietly.
func TestReconcileOnceIsolatesAndLogsFailures(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		h := newReconcileHarness(t, e)
		reconcileObserving(h.testManager, []string{"orphan-a", "orphan-b", "orphan-c", "orphan-d"})
		h.runtime.removeFn = func(_ context.Context, id string) error {
			switch id {
			case "orphan-b":
				return errors.New("boom")
			case "orphan-c":
				return fmt.Errorf("remove: %w", sandbox.ErrSandboxBusy)
			}
			return nil
		}

		if err := h.round(t); err != nil {
			t.Fatalf("reconcileOnce = %v, want nil: one sandbox's failure does not fail the round", err)
		}
		if got := len(h.runtime.removeCalls.all()); got != 4 {
			t.Errorf("Remove was called %d times, want 4", got)
		}
		if got := h.actionCount(t, reconcileStepRemoveOrphan); got != 2 {
			t.Errorf("remove-orphan actions = %d, want 2", got)
		}
		failures := h.logs.withMessage(t, reconcileFailureMessage)
		if len(failures) != 1 {
			t.Fatalf("failure lines = %+v, want exactly one (a busy answer is skipped quietly)", failures)
		}
		line := failures[0]
		cause, _ := line.Fields["cause"].(string)
		if line.Level != "WARN" || line.Fields["sandbox_id"] != "orphan-b" || line.Fields["operation"] != reconcileStepRemoveOrphan ||
			!strings.Contains(cause, "boom") {
			t.Errorf("failure line = %+v, want a Warn for orphan-b, operation remove-orphan, cause containing boom", line)
		}
		if got := h.runtimeCalls(t, "remove"); got != 4 {
			t.Errorf("remove was recorded %d times, want 4", got)
		}
	})
}

// TestReconcileOnceLogsAtDebugWhileStopping checks that an action cancelled
// because the loop is stopping is logged at debug level only, never as a
// warning or an error, and is not counted as done.
func TestReconcileOnceLogsAtDebugWhileStopping(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		h := newReconcileHarness(t, e)
		reconcileObserving(h.testManager, []string{"orphan-a"})
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		h.runtime.removeFn = func(ctx context.Context, _ string) error {
			cancel()
			<-ctx.Done()
			return ctx.Err()
		}

		if err := h.m.reconcileOnce(ctx); err != nil {
			t.Fatalf("reconcileOnce = %v, want nil", err)
		}
		failures := h.logs.withMessage(t, reconcileFailureMessage)
		if len(failures) != 1 || failures[0].Level != "DEBUG" || failures[0].Fields["sandbox_id"] != "orphan-a" ||
			failures[0].Fields["operation"] != reconcileStepRemoveOrphan {
			t.Errorf("failure lines = %+v, want one Debug line for orphan-a", failures)
		}
		for _, line := range h.logs.lines(t) {
			if line.Level == "WARN" || line.Level == "ERROR" {
				t.Errorf("a %s line was logged while stopping: %+v", line.Level, line)
			}
		}
		if got := h.actionCount(t, reconcileStepRemoveOrphan); got != 0 {
			t.Errorf("remove-orphan actions = %d, want 0", got)
		}
	})
}

// TestReconcileFailureIsDebugOnlyUnderACancelledRound checks that a failed
// disposition is logged at Debug when the round's context was cancelled, while
// a passed deadline, an action failing on its own and a cancellation error
// under a live context are still logged as a warning.
func TestReconcileFailureIsDebugOnlyUnderACancelledRound(t *testing.T) {
	check := func(ctx context.Context, err error, level string) {
		t.Helper()
		logs := &reconcileLogs{}
		r := &reconcileRound{m: &manager{logger: slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))}}
		r.failed(ctx, "orphan-a", reconcileStepRemoveOrphan, err)
		lines := logs.lines(t)
		if len(lines) != 1 || lines[0].Msg != reconcileFailureMessage || lines[0].Level != level {
			t.Errorf("with %v and %v the lines are %+v, want one %s failure line", ctx.Err(), err, lines, level)
		}
	}
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	expired, stop := context.WithDeadline(t.Context(), time.Unix(0, 0))
	defer stop()
	check(cancelled, context.Canceled, "DEBUG")
	check(expired, context.DeadlineExceeded, "WARN")
	check(t.Context(), errors.New("boom"), "WARN")
	check(t.Context(), fmt.Errorf("remove: %w", context.Canceled), "WARN")
}

// TestReconcileSlotsLeftUncheckedOnlyUnderACancelledRound checks that step 11
// is skipped, or its failure logged at Debug, only when the round's context was
// cancelled, while a passed deadline, a failing slot table and a cancellation
// error under a live context still fail the step.
func TestReconcileSlotsLeftUncheckedOnlyUnderACancelledRound(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		check := func(ctx context.Context, fail func() error, runs bool, want error, debugs int) {
			t.Helper()
			h := newReconcileHarness(t, e)
			h.m.db = h.m.db.Session(&gorm.Session{Logger: &reconcileSQLErrors{}})
			listed := false
			if err := h.m.db.Callback().Query().Before("gorm:query").Register("test:slot-listing", func(tx *gorm.DB) {
				if tx.Statement.Table == slotsTable {
					listed = true
					if fail != nil {
						_ = tx.AddError(fail())
					}
				}
			}); err != nil {
				t.Fatalf("registering the slot listing callback: %v", err)
			}
			err := (&reconcileRound{m: h.m}).correctSlots(ctx)
			stopped := h.logs.withMessage(t, reconcileSlotsStopped)
			if listed != runs || !errors.Is(err, want) || len(stopped) != debugs || (debugs > 0 && stopped[0].Level != "DEBUG") {
				t.Errorf("with %v: listed %v, correctSlots = %v, stopped lines %+v; want listed %v, %v and %d Debug line(s)",
					ctx.Err(), listed, err, stopped, runs, want, debugs)
			}
		}
		cancelled, cancel := context.WithCancel(t.Context())
		cancel()
		stopping, stop := context.WithCancel(t.Context())
		defer stop()
		expired, release := context.WithDeadline(t.Context(), time.Unix(0, 0))
		defer release()
		boom := errors.New("slot table unreadable")
		check(cancelled, nil, false, nil, 0)
		check(stopping, func() error { stop(); return stopping.Err() }, true, nil, 1)
		check(expired, nil, true, context.DeadlineExceeded, 0)
		check(t.Context(), func() error { return boom }, true, boom, 0)
		check(t.Context(), func() error { return fmt.Errorf("listing: %w", context.Canceled) }, true, context.Canceled, 0)
	})
}

// TestReconcileOnceRecordsRoundEnd checks that a finished round records its
// duration in the histogram and logs a debug line with the duration, the
// sandbox count and the number of actions taken.
func TestReconcileOnceRecordsRoundEnd(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		h := newReconcileHarness(t, e)
		seedReconcileSandbox(t, h.testManager, tablesTestTenant, "run-a", rowStateRunning)
		seedReconcileSandbox(t, h.testManager, reconcileOtherTenant, "run-b", rowStateRunning)
		seedReconcileSandbox(t, h.testManager, reconcileOtherTenant, "sus-b", rowStateSuspended)
		// With their addresses written the running rows are consistent, so the
		// orphan's removal is the round's only action.
		if err := h.seeded(t).Exec(`UPDATE `+sandboxesTable+` SET published = '[]' WHERE state = ?`, rowStateRunning).Error; err != nil {
			t.Fatalf("writing the published addresses: %v", err)
		}
		reconcileObserving(h.testManager, []string{"run-a", "run-b", "orphan"})
		h.runtime.removeFn = func(context.Context, string) error {
			h.manual.Advance(1500 * time.Millisecond)
			return nil
		}

		if err := h.round(t); err != nil {
			t.Fatalf("reconcileOnce: %v", err)
		}
		count, sum := h.roundDurations(t)
		if count != 1 || sum != 1.5 {
			t.Errorf("round duration = %d observations summing to %v, want 1 of 1.5", count, sum)
		}
		ends := h.logs.withMessage(t, reconcileRoundMessage)
		if len(ends) != 1 {
			t.Fatalf("round end lines = %+v, want one", ends)
		}
		fields := ends[0].Fields
		if ends[0].Level != "DEBUG" || fields["duration_ms"] != float64(1500) || fields["sandboxes"] != float64(3) ||
			fields["actions"] != float64(1) {
			t.Errorf("round end line = %+v, want Debug with duration_ms 1500, sandboxes 3, actions 1", ends[0])
		}
	})
}
