package manager

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/clock/clocktest"
	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/event"
	"github.com/vislake/speed/pkg/sandbox"
	"github.com/vislake/speed/pkg/tenant"
)

const (
	suspendSeededGeneration = 4
	suspendSecret           = "suspend-secret-argv"
)

// suspendFixture is a manager over a real database whose seams are doubles.
type suspendFixture struct {
	m         *manager
	database  sandboxDatabase
	runtime   *fakeRuntime
	leaser    *fakeLeaser
	slots     *fakeSlots
	refresher *fakeRefresher
	reader    *metric.ManualReader
	manual    *clocktest.Manual
	logs      *bytes.Buffer
	ctx       context.Context
	other     context.Context
	next      int
}

func newSuspendFixture(t *testing.T, e engine) *suspendFixture {
	t.Helper()
	database := openSandboxDatabase(t, e)
	reader, meter := readerFor(t)
	logs := &bytes.Buffer{}
	f := &suspendFixture{
		database:  database,
		runtime:   &fakeRuntime{},
		slots:     &fakeSlots{},
		refresher: &fakeRefresher{},
		reader:    reader,
		manual:    clocktest.New(testEpoch),
		logs:      logs,
	}
	m, err := newManager(deps{
		DB:       database.DB(),
		Dialect:  database.Dialect(),
		Runtime:  f.runtime,
		Tunables: newFakeTunables(),
		Clock:    f.manual,
		Logger:   slog.New(slog.NewTextHandler(logs, nil)),
		Meter:    meter,
		Catalog:  database.roster,
	})
	if err != nil {
		t.Fatalf("building the manager: %v", err)
	}
	f.leaser = &fakeLeaser{db: m.db, lock: m.stmts.Lock != ""}
	m.leases = f.leaser
	m.slots = f.slots
	m.refresher = f.refresher
	f.m = m
	f.ctx = database.enter(t, string(tablesTestTenant))
	f.other = database.enter(t, string(queryOtherTenant))
	return f
}

func (f *suspendFixture) seedSandbox(t *testing.T, owner tenant.ID, edit func(*sandboxRow)) string {
	t.Helper()
	f.next++
	id := fmt.Sprintf("00000000-0000-4000-8000-%012d", f.next)
	row := tablesSandboxRow(t, id, tablesDeclaration())
	row.TenantID = owner
	row.IdempotencyKey = nil
	row.Generation = suspendSeededGeneration
	published := `[{"Port":8080,"Protocol":"tcp","Host":"127.0.0.1","HostPort":40001}]`
	row.Published = &published
	if edit != nil {
		edit(&row)
	}
	if err := f.database.session(t).Create(&row).Error; err != nil {
		t.Fatalf("seeding sandbox %s: %v", id, err)
	}
	return id
}

func (f *suspendFixture) seedCommand(t *testing.T, id, sandboxID string, edit func(*commandRow)) {
	t.Helper()
	row := tablesCommandRow(t, id, sandboxID, sandbox.CommandSpec{Argv: []string{"echo", suspendSecret}})
	if edit != nil {
		edit(&row)
	}
	if err := f.database.session(t).Create(&row).Error; err != nil {
		t.Fatalf("seeding command %s: %v", id, err)
	}
}

func (f *suspendFixture) stored(t *testing.T, id string) sandboxRow {
	t.Helper()
	var row sandboxRow
	if err := f.database.session(t).Where("id = ?", id).Take(&row).Error; err != nil {
		t.Fatalf("reading sandbox %s: %v", id, err)
	}
	return row
}

func (f *suspendFixture) command(t *testing.T, id string) commandRow {
	t.Helper()
	var row commandRow
	if err := f.database.session(t).Where("id = ?", id).Take(&row).Error; err != nil {
		t.Fatalf("reading command %s: %v", id, err)
	}
	return row
}

// suspendCount sums the data points of an int64 counter whose attributes
// include all of want.
func suspendCount(t *testing.T, f *suspendFixture, name string, want map[string]string) int64 {
	t.Helper()
	sum, ok := collected(t, f.reader, name).Data.(metricdata.Sum[int64])
	if !ok {
		t.Fatalf("%s is not an int64 sum", name)
	}
	var total int64
	for _, p := range sum.DataPoints {
		match := true
		for key, value := range want {
			got, _ := p.Attributes.Value(attribute.Key(key))
			if got.AsString() != value {
				match = false
			}
		}
		if match {
			total += p.Value
		}
	}
	return total
}

func (f *suspendFixture) operations(t *testing.T, outcome string) int64 {
	t.Helper()
	return suspendCount(t, f, "sandbox.operations", map[string]string{"operation": "Suspend", "outcome": outcome})
}

func (f *suspendFixture) releaseDurations(t *testing.T, outcome string) uint64 {
	t.Helper()
	hist, ok := collected(t, f.reader, "sandbox.runtime.duration").Data.(metricdata.Histogram[float64])
	if !ok {
		t.Fatal("sandbox.runtime.duration is not a float64 histogram")
	}
	var total uint64
	for _, p := range hist.DataPoints {
		op, _ := p.Attributes.Value("operation")
		out, _ := p.Attributes.Value("outcome")
		if op.AsString() == "release" && out.AsString() == outcome {
			total += p.Count
		}
	}
	return total
}

func (f *suspendFixture) vacated() []fakeOccupyCall { return f.slots.vacateCalls.all() }

// TestSuspendRunningSandbox checks that suspending an idle running sandbox
// marks it suspended as requested, clears its published ports, frees its slot
// and releases the runtime instance.
func TestSuspendRunningSandbox(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newSuspendFixture(t, e)
		id := f.seedSandbox(t, tablesTestTenant, nil)

		if err := f.m.Suspend(f.ctx, id, sandbox.SuspendOptions{}); err != nil {
			t.Fatalf("Suspend = %v", err)
		}
		row := f.stored(t, id)
		if row.State != rowStateSuspended || row.SuspendReason != string(sandbox.SuspendRequested) {
			t.Errorf("state %q reason %q, want suspended requested", row.State, row.SuspendReason)
		}
		if row.SuspendedAt == nil || *row.SuspendedAt != testEpoch.UnixMilli() {
			t.Errorf("suspended_at = %v, want %d", row.SuspendedAt, testEpoch.UnixMilli())
		}
		if row.Published != nil {
			t.Errorf("published = %q, want NULL", *row.Published)
		}
		if row.Generation != suspendSeededGeneration+2 {
			t.Errorf("generation = %d, want %d", row.Generation, suspendSeededGeneration+2)
		}
		if got := f.vacated(); len(got) != 1 || got[0].TenantID != string(tablesTestTenant) {
			t.Errorf("vacate calls = %+v, want one for %s", got, tablesTestTenant)
		}
		if got := f.runtime.releaseCalls.all(); len(got) != 1 || got[0] != id {
			t.Errorf("Release calls = %v, want [%s]", got, id)
		}
		if n := len(f.refresher.refreshCalls.all()); n != 0 {
			t.Errorf("refresh calls = %d, want 0 without running commands", n)
		}
		if n := f.operations(t, "ok"); n != 1 {
			t.Errorf("Suspend ok operations = %d, want 1", n)
		}
		if n := f.releaseDurations(t, "ok"); n != 1 {
			t.Errorf("release durations = %d, want 1", n)
		}
	})
}

// TestSuspendRefusesRunningCommands checks that Suspend without force is
// refused with commands-running while the sandbox has running commands,
// changing nothing.
func TestSuspendRefusesRunningCommands(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newSuspendFixture(t, e)
		id := f.seedSandbox(t, tablesTestTenant, nil)
		f.seedCommand(t, "cmd-1", id, nil)

		err := f.m.Suspend(f.ctx, id, sandbox.SuspendOptions{})
		if !errors.Is(err, sandbox.ErrCommandsRunning) {
			t.Fatalf("Suspend = %v, want ErrCommandsRunning", err)
		}
		row := f.stored(t, id)
		if row.State != rowStateRunning || row.Published == nil || row.Generation != suspendSeededGeneration {
			t.Errorf("row changed: state %q published %v generation %d", row.State, row.Published, row.Generation)
		}
		if got := f.command(t, "cmd-1"); got.State != rowCommandRunning {
			t.Errorf("command state = %q, want running", got.State)
		}
		if n := len(f.vacated()); n != 0 {
			t.Errorf("vacate calls = %d, want 0", n)
		}
		if n := len(f.runtime.releaseCalls.all()); n != 0 {
			t.Errorf("Release calls = %d, want 0", n)
		}
		if n := f.operations(t, "ErrCommandsRunning"); n != 1 {
			t.Errorf("rejected operations = %d, want 1", n)
		}
	})
}

// TestSuspendRefreshesBeforeTransaction checks that Suspend asks the supervisor
// about running commands before taking the lease, and that a failed ask leaves
// the stored rows to decide.
func TestSuspendRefreshesBeforeTransaction(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		t.Run("the finished command is stored first", func(t *testing.T) {
			f := newSuspendFixture(t, e)
			id := f.seedSandbox(t, tablesTestTenant, nil)
			f.seedCommand(t, "cmd-1", id, nil)
			f.refresher.refreshFn = func(_ context.Context, sb sandboxRow, running []commandRow) ([]commandRow, error) {
				if n := len(f.leaser.acquireCalls.all()); n != 0 {
					t.Errorf("refresh ran after %d acquire calls, want before", n)
				}
				if sb.ID != id || len(running) != 1 || running[0].ID != "cmd-1" {
					t.Errorf("refresh got sandbox %s and %d commands", sb.ID, len(running))
				}
				err := f.database.session(t).Model(&commandRow{}).Where("id = ?", "cmd-1").
					Updates(map[string]any{"state": rowCommandFinished, "reason": string(sandbox.ReasonExited)}).Error
				return nil, err
			}
			if err := f.m.Suspend(f.ctx, id, sandbox.SuspendOptions{}); err != nil {
				t.Fatalf("Suspend = %v", err)
			}
			if row := f.stored(t, id); row.State != rowStateSuspended {
				t.Errorf("state = %q, want suspended", row.State)
			}
			if n := len(f.refresher.refreshCalls.all()); n != 1 {
				t.Errorf("refresh calls = %d, want 1", n)
			}
		})
		t.Run("a failed ask leaves the stored rows to decide", func(t *testing.T) {
			f := newSuspendFixture(t, e)
			id := f.seedSandbox(t, tablesTestTenant, nil)
			f.seedCommand(t, "cmd-1", id, nil)
			f.refresher.refreshFn = func(context.Context, sandboxRow, []commandRow) ([]commandRow, error) {
				return nil, fmt.Errorf("asking: %w", sandbox.ErrSupervisorUnavailable)
			}
			err := f.m.Suspend(f.ctx, id, sandbox.SuspendOptions{})
			if !errors.Is(err, sandbox.ErrCommandsRunning) {
				t.Errorf("Suspend = %v, want ErrCommandsRunning from the stored row", err)
			}
		})
	})
}

// TestSuspendForceMarksCommandsLost checks that a forced suspend finishes the
// sandbox's running commands as lost, leaves finished ones alone, logs one
// warning per lost command without its command line and counts them.
func TestSuspendForceMarksCommandsLost(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newSuspendFixture(t, e)
		id := f.seedSandbox(t, tablesTestTenant, nil)
		f.seedCommand(t, "cmd-1", id, nil)
		f.seedCommand(t, "cmd-2", id, nil)
		f.seedCommand(t, "cmd-3", id, func(r *commandRow) {
			r.State = rowCommandFinished
			r.Reason = string(sandbox.ReasonExited)
		})

		if err := f.m.Suspend(f.ctx, id, sandbox.SuspendOptions{Force: true}); err != nil {
			t.Fatalf("Suspend = %v", err)
		}
		if row := f.stored(t, id); row.State != rowStateSuspended || row.SuspendReason != string(sandbox.SuspendForced) {
			t.Errorf("state %q reason %q, want suspended forced", row.State, row.SuspendReason)
		}
		for _, cmd := range []string{"cmd-1", "cmd-2"} {
			got := f.command(t, cmd)
			if got.State != rowCommandFinished || got.Reason != string(sandbox.ReasonLost) || got.FinishedAt == nil {
				t.Errorf("%s: state %q reason %q finished_at %v, want finished lost", cmd, got.State, got.Reason, got.FinishedAt)
			}
		}
		if got := f.command(t, "cmd-3"); got.Reason != string(sandbox.ReasonExited) {
			t.Errorf("cmd-3 reason = %q, want it untouched", got.Reason)
		}

		lines := strings.Split(strings.TrimSpace(f.logs.String()), "\n")
		if len(lines) != 2 {
			t.Fatalf("log has %d lines, want 2:\n%s", len(lines), f.logs.String())
		}
		for i, cmd := range []string{"cmd-1", "cmd-2"} {
			for _, want := range []string{"level=WARN", "sandbox_id=" + id, "command_id=" + cmd, "cause=forced-suspend"} {
				if !strings.Contains(lines[i], want) {
					t.Errorf("log line %d lacks %q: %s", i, want, lines[i])
				}
			}
		}
		if strings.Contains(f.logs.String(), suspendSecret) {
			t.Errorf("the log carries the command line:\n%s", f.logs.String())
		}
		if n := suspendCount(t, f, "sandbox.commands.finished", map[string]string{"reason": "lost"}); n != 2 {
			t.Errorf("commands finished as lost = %d, want 2", n)
		}
	})
}

// TestSuspendForceWhenRefreshFails checks that a forced suspend still succeeds
// and marks the commands lost when the supervisor cannot be asked about them.
func TestSuspendForceWhenRefreshFails(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newSuspendFixture(t, e)
		id := f.seedSandbox(t, tablesTestTenant, nil)
		f.seedCommand(t, "cmd-1", id, nil)
		f.refresher.refreshFn = func(context.Context, sandboxRow, []commandRow) ([]commandRow, error) {
			return nil, fmt.Errorf("asking: %w", sandbox.ErrRuntimeUnavailable)
		}
		if err := f.m.Suspend(f.ctx, id, sandbox.SuspendOptions{Force: true}); err != nil {
			t.Fatalf("Suspend = %v", err)
		}
		if row := f.stored(t, id); row.State != rowStateSuspended || row.SuspendReason != string(sandbox.SuspendForced) {
			t.Errorf("state %q reason %q, want suspended forced", row.State, row.SuspendReason)
		}
		if got := f.command(t, "cmd-1"); got.Reason != string(sandbox.ReasonLost) {
			t.Errorf("command reason = %q, want lost", got.Reason)
		}
	})
}

// TestSuspendSuspendedReleasesAgain checks that suspending an already suspended
// sandbox keeps its row and suspension reason, releases the runtime instance
// again, and finishes leftover commands only when forced.
func TestSuspendSuspendedReleasesAgain(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newSuspendFixture(t, e)
		at := testEpoch.UnixMilli() - 5000
		id := f.seedSandbox(t, tablesTestTenant, func(r *sandboxRow) {
			r.State = rowStateSuspended
			r.SuspendReason = string(sandbox.SuspendRequested)
			r.SuspendedAt = &at
			r.Published = nil
		})

		for i, opts := range []sandbox.SuspendOptions{{}, {Force: true}} {
			if err := f.m.Suspend(f.ctx, id, opts); err != nil {
				t.Fatalf("Suspend %d = %v", i, err)
			}
			row := f.stored(t, id)
			if row.State != rowStateSuspended || row.SuspendReason != string(sandbox.SuspendRequested) ||
				row.SuspendedAt == nil || *row.SuspendedAt != at {
				t.Errorf("Suspend %d changed the row: %q %q %v", i, row.State, row.SuspendReason, row.SuspendedAt)
			}
			if got := len(f.runtime.releaseCalls.all()); got != i+1 {
				t.Errorf("Release calls after Suspend %d = %d, want %d", i, got, i+1)
			}
		}
		if n := len(f.vacated()); n != 0 {
			t.Errorf("vacate calls = %d, want 0", n)
		}

		// A forced suspend that did not get to record its commands is finished
		// by the next forced one; a plain one leaves them.
		f.seedCommand(t, "cmd-1", id, nil)
		if err := f.m.Suspend(f.ctx, id, sandbox.SuspendOptions{}); err != nil {
			t.Fatalf("Suspend = %v", err)
		}
		if got := f.command(t, "cmd-1"); got.State != rowCommandRunning {
			t.Errorf("a plain suspend changed the command to %q", got.State)
		}
		if err := f.m.Suspend(f.ctx, id, sandbox.SuspendOptions{Force: true}); err != nil {
			t.Fatalf("Suspend = %v", err)
		}
		if got := f.command(t, "cmd-1"); got.Reason != string(sandbox.ReasonLost) {
			t.Errorf("command reason = %q, want lost", got.Reason)
		}
		if row := f.stored(t, id); row.SuspendReason != string(sandbox.SuspendRequested) {
			t.Errorf("suspend reason = %q, want it unchanged", row.SuspendReason)
		}
	})
}

// TestSuspendReleaseFailure checks that a failed release of the runtime
// instance is reported as runtime-unavailable while the sandbox stays suspended
// and the lease is handed back.
func TestSuspendReleaseFailure(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newSuspendFixture(t, e)
		id := f.seedSandbox(t, tablesTestTenant, nil)
		f.seedCommand(t, "cmd-1", id, nil)
		f.runtime.releaseFn = func(context.Context, string) error { return errors.New("the backend refused") }

		err := f.m.Suspend(f.ctx, id, sandbox.SuspendOptions{Force: true})
		if !errors.Is(err, sandbox.ErrRuntimeUnavailable) {
			t.Fatalf("Suspend = %v, want ErrRuntimeUnavailable", err)
		}
		row := f.stored(t, id)
		if row.State != rowStateSuspended || row.SuspendReason != string(sandbox.SuspendForced) {
			t.Errorf("state %q reason %q, want suspended forced", row.State, row.SuspendReason)
		}
		if got := f.command(t, "cmd-1"); got.State != rowCommandRunning {
			t.Errorf("command state = %q, want running", got.State)
		}
		if row.Generation != suspendSeededGeneration+2 {
			t.Errorf("generation = %d, want the lease handed back (%d)", row.Generation, suspendSeededGeneration+2)
		}
		if n := len(f.leaser.releaseCalls.all()); n != 1 {
			t.Errorf("lease Release calls = %d, want 1", n)
		}
		if n := f.releaseDurations(t, "ErrRuntimeUnavailable"); n != 1 {
			t.Errorf("failed release durations = %d, want 1", n)
		}
		if n := f.operations(t, "ErrRuntimeUnavailable"); n != 1 {
			t.Errorf("rejected operations = %d, want 1", n)
		}
	})
}

// TestSuspendBusyAndLeaseLost checks that a busy lease, or one taken over
// before it is handed back, is reported as sandbox-busy: a busy lease leaves
// the row alone, and a lost one leaves the commands running and logs none lost.
func TestSuspendBusyAndLeaseLost(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		t.Run("acquire answers busy", func(t *testing.T) {
			f := newSuspendFixture(t, e)
			id := f.seedSandbox(t, tablesTestTenant, nil)
			f.leaser.acquireFn = func(context.Context, sandboxRef, leaseMode, string,
				func(*gorm.DB, *sandboxRow) error,
			) (heldLease, error) {
				return nil, sandbox.ErrSandboxBusy
			}
			if err := f.m.Suspend(f.ctx, id, sandbox.SuspendOptions{}); !errors.Is(err, sandbox.ErrSandboxBusy) {
				t.Fatalf("Suspend = %v, want ErrSandboxBusy", err)
			}
			if row := f.stored(t, id); row.State != rowStateRunning || row.Generation != suspendSeededGeneration {
				t.Errorf("row changed: %q generation %d", row.State, row.Generation)
			}
			if n := len(f.runtime.releaseCalls.all()) + len(f.vacated()); n != 0 {
				t.Errorf("%d backend or slot calls, want none", n)
			}
		})
		t.Run("the lease was taken over before hand-back", func(t *testing.T) {
			f := newSuspendFixture(t, e)
			id := f.seedSandbox(t, tablesTestTenant, nil)
			f.seedCommand(t, "cmd-1", id, nil)
			f.leaser.releaseFn = func(context.Context, *fakeHeldLease, func(*gorm.DB, *sandboxRow) error) error {
				return sandbox.ErrSandboxBusy
			}
			if err := f.m.Suspend(f.ctx, id, sandbox.SuspendOptions{Force: true}); !errors.Is(err, sandbox.ErrSandboxBusy) {
				t.Fatalf("Suspend = %v, want ErrSandboxBusy", err)
			}
			if got := f.command(t, "cmd-1"); got.State != rowCommandRunning {
				t.Errorf("command state = %q, want running", got.State)
			}
			if strings.Contains(f.logs.String(), "forced-suspend") {
				t.Errorf("a lost command was logged:\n%s", f.logs.String())
			}
			if n := suspendCount(t, f, "sandbox.operations", map[string]string{"outcome": "ErrSandboxBusy"}); n != 1 {
				t.Errorf("busy operations = %d, want 1", n)
			}
		})
	})
}

// TestSuspendNotFound checks that suspending an unknown, malformed, another
// tenant's or destroyed sandbox answers not-found without leasing or releasing
// anything.
func TestSuspendNotFound(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newSuspendFixture(t, e)
		own := f.seedSandbox(t, tablesTestTenant, nil)
		tombstone := f.seedSandbox(t, tablesTestTenant, func(r *sandboxRow) { r.State = rowStateDestroyed })

		cases := map[string]struct {
			ctx context.Context
			id  string
		}{
			"unknown":          {f.ctx, "00000000-0000-4000-8000-999999999999"},
			"not a UUID":       {f.ctx, "not-a-uuid"},
			"another tenant's": {f.other, own},
			"tombstone":        {f.ctx, tombstone},
		}
		for name, c := range cases {
			if err := f.m.Suspend(c.ctx, c.id, sandbox.SuspendOptions{}); !errors.Is(err, sandbox.ErrSandboxNotFound) {
				t.Errorf("%s: Suspend = %v, want ErrSandboxNotFound", name, err)
			}
		}
		if row := f.stored(t, own); row.State != rowStateRunning {
			t.Errorf("the sandbox changed to %q", row.State)
		}
		if n := len(f.leaser.acquireCalls.all()) + len(f.runtime.releaseCalls.all()); n != 0 {
			t.Errorf("%d lease or backend calls, want none", n)
		}
		if n := f.operations(t, "ErrSandboxNotFound"); n != int64(len(cases)) {
			t.Errorf("not-found operations = %d, want %d", n, len(cases))
		}
	})
}

// TestSuspendInTxRejectsUnexpectedState checks that the in-transaction suspend
// step answers not-found for a destroyed row, writing nothing and freeing no
// slot.
func TestSuspendInTxRejectsUnexpectedState(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newSuspendFixture(t, e)
		id := f.seedSandbox(t, tablesTestTenant, nil)
		before := f.stored(t, id)

		constructed := before
		constructed.State = rowStateDestroyed
		err := f.database.session(t).Transaction(func(tx *gorm.DB) error {
			return f.m.suspendLockedRow(tx, &constructed, true)
		})
		if !errors.Is(err, sandbox.ErrSandboxNotFound) {
			t.Fatalf("suspendLockedRow = %v, want ErrSandboxNotFound", err)
		}
		after := f.stored(t, id)
		if after.State != before.State || after.SuspendReason != before.SuspendReason ||
			after.SuspendedAt != nil || after.Published == nil || after.UpdatedAt != before.UpdatedAt {
			t.Errorf("a column was written: before %+v after %+v", before, after)
		}
		if n := len(f.vacated()); n != 0 {
			t.Errorf("vacate calls = %d, want 0", n)
		}
	})
}

// TestSuspendReleasesWithCleanupContext checks that the lease is handed back
// under a fresh context that ends at the exec timeout even when the caller's
// context was cancelled during the release, so the suspend still completes.
func TestSuspendReleasesWithCleanupContext(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newSuspendFixture(t, e)
		id := f.seedSandbox(t, tablesTestTenant, nil)
		ctx, cancel := context.WithCancel(f.ctx)
		defer cancel()
		f.runtime.releaseFn = func(context.Context, string) error {
			cancel()
			return nil
		}
		var handedBack, endsAtTimeout bool
		var handBackErr error
		f.leaser.releaseFn = func(ctx context.Context, h *fakeHeldLease, inTx func(*gorm.DB, *sandboxRow) error) error {
			handedBack, handBackErr = true, ctx.Err()
			timeout := f.m.tunables.execTimeout(ctx)
			f.manual.Advance(timeout - 1)
			before := ctx.Err()
			f.manual.Advance(1)
			select {
			case <-ctx.Done():
				endsAtTimeout = before == nil && errors.Is(ctx.Err(), context.DeadlineExceeded)
			case <-time.After(coretest.Scale(5 * time.Second)):
			}
			return h.release(ctx, inTx)
		}

		if err := f.m.Suspend(ctx, id, sandbox.SuspendOptions{}); err != nil {
			t.Fatalf("Suspend = %v", err)
		}
		if !handedBack {
			t.Fatal("the lease was not handed back")
		}
		if handBackErr != nil {
			t.Errorf("the hand-back context was done: %v", handBackErr)
		}
		if !endsAtTimeout {
			t.Error("the hand-back context does not end at the exec-timeout")
		}
		if row := f.stored(t, id); row.Generation != suspendSeededGeneration+2 {
			t.Errorf("generation = %d, want %d: the hand-back did not complete", row.Generation, suspendSeededGeneration+2)
		}
	})
}

// suspendStagedEvent is one state event the fake outbox holds, with its
// payload decoded.
type suspendStagedEvent struct {
	Type     string
	TenantID string
	Payload  sandbox.StateChanged
}

// assembleOutbox gives the fixture's manager a fake outbox.
func (f *suspendFixture) assembleOutbox(t *testing.T) *fakeTxOutbox {
	t.Helper()
	outbox := newFakeTxOutbox(t, f.m.db)
	f.m.outbox = outbox
	return outbox
}

// suspendDecodeEvents decodes the payloads of events as state-change payloads.
func suspendDecodeEvents(t *testing.T, events []event.Event) []suspendStagedEvent {
	t.Helper()
	out := make([]suspendStagedEvent, 0, len(events))
	for _, evt := range events {
		var payload sandbox.StateChanged
		if err := event.DecodePayload(evt.Payload, &payload); err != nil {
			t.Fatalf("decoding the payload of %s: %v", evt.Type, err)
		}
		out = append(out, suspendStagedEvent{Type: evt.Type, TenantID: evt.TenantID, Payload: payload})
	}
	return out
}

// TestSuspendStagesEvent checks that a suspend of a running sandbox stages one
// suspended event carrying the reason it wrote, in the transaction that marks
// the row, so a failure in that transaction takes the event back.
func TestSuspendStagesEvent(t *testing.T) {
	cases := []struct {
		name   string
		force  bool
		reason sandbox.SuspendReason
	}{
		{"requested", false, sandbox.SuspendRequested},
		{"forced", true, sandbox.SuspendForced},
	}
	forEachEngine(t, func(t *testing.T, e engine) {
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				f := newSuspendFixture(t, e)
				outbox := f.assembleOutbox(t)
				id := f.seedSandbox(t, tablesTestTenant, nil)
				if tc.force {
					f.seedCommand(t, "cmd-1", id, nil)
				}
				var state string
				var inside []event.Event
				f.slots.vacateFn = func(tx *gorm.DB, _ string) error {
					if err := tx.Raw(`SELECT state FROM `+sandboxesTable+` WHERE id = ?`, id).Scan(&state).Error; err != nil {
						t.Errorf("reading the row through the transaction vacate was given: %v", err)
					}
					inside = outbox.stagedIn(t, tx)
					return nil
				}

				if err := f.m.Suspend(f.ctx, id, sandbox.SuspendOptions{Force: tc.force}); err != nil {
					t.Fatalf("Suspend = %v", err)
				}

				if state != rowStateSuspended || len(inside) != 1 {
					t.Errorf("the suspend transaction saw state %q and %d events, want suspended and 1", state, len(inside))
				}
				want := suspendStagedEvent{
					Type:     sandbox.EventStateSuspended,
					TenantID: string(tablesTestTenant),
					Payload:  sandbox.StateChanged{SandboxID: id, Reason: tc.reason},
				}
				got := suspendDecodeEvents(t, outbox.staged(t))
				if len(got) != 1 || got[0] != want {
					t.Errorf("staged events = %+v, want [%+v]", got, want)
				}
			})
		}

		t.Run("the event goes with the row when the transaction fails", func(t *testing.T) {
			f := newSuspendFixture(t, e)
			outbox := f.assembleOutbox(t)
			id := f.seedSandbox(t, tablesTestTenant, nil)
			f.slots.vacateFn = func(*gorm.DB, string) error { return errors.New("slot table unavailable") }

			if err := f.m.Suspend(f.ctx, id, sandbox.SuspendOptions{}); err == nil {
				t.Fatal("Suspend succeeded although the slot could not be given back")
			}
			if got := outbox.attempts.all(); len(got) != 1 {
				t.Errorf("staging attempts = %d, want 1: the event is staged before the slot is given back", len(got))
			}
			if got := outbox.staged(t); len(got) != 0 {
				t.Errorf("staged events = %+v, want none after the rollback", got)
			}
			if row := f.stored(t, id); row.State != rowStateRunning {
				t.Errorf("state = %q, want running after the rollback", row.State)
			}
		})

		t.Run("a refused event fails the suspend", func(t *testing.T) {
			f := newSuspendFixture(t, e)
			outbox := f.assembleOutbox(t)
			id := f.seedSandbox(t, tablesTestTenant, nil)
			refused := errors.New("outbox refused the event")
			outbox.failWith(refused)

			err := f.m.Suspend(f.ctx, id, sandbox.SuspendOptions{})
			if !errors.Is(err, refused) {
				t.Fatalf("Suspend = %v, want the outbox's error", err)
			}
			if row := f.stored(t, id); row.State != rowStateRunning || row.Published == nil {
				t.Errorf("row = state %q published %v, want it untouched", row.State, row.Published)
			}
			if n := len(f.runtime.releaseCalls.all()); n != 0 {
				t.Errorf("Release calls = %d, want 0", n)
			}
			if n := len(f.vacated()); n != 0 {
				t.Errorf("vacate calls = %d, want 0", n)
			}
		})
	})
}

// TestSuspendRejectedStagesNothing checks that a suspend refused for running
// commands rolls back its transaction, event included.
func TestSuspendRejectedStagesNothing(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newSuspendFixture(t, e)
		outbox := f.assembleOutbox(t)
		id := f.seedSandbox(t, tablesTestTenant, nil)
		f.seedCommand(t, "cmd-1", id, nil)

		if err := f.m.Suspend(f.ctx, id, sandbox.SuspendOptions{}); !errors.Is(err, sandbox.ErrCommandsRunning) {
			t.Fatalf("Suspend = %v, want ErrCommandsRunning", err)
		}
		if got := outbox.attempts.all(); len(got) != 0 {
			t.Errorf("staging attempts = %+v, want none", got)
		}
		if got := outbox.staged(t); len(got) != 0 {
			t.Errorf("staged events = %+v, want none", got)
		}
	})
}

// TestSuspendReleaseFailureKeepsEvent checks that a failed release of the
// compute instance does not take the committed suspended event back.
func TestSuspendReleaseFailureKeepsEvent(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newSuspendFixture(t, e)
		outbox := f.assembleOutbox(t)
		id := f.seedSandbox(t, tablesTestTenant, nil)
		f.runtime.releaseFn = func(context.Context, string) error { return errors.New("the backend refused") }

		if err := f.m.Suspend(f.ctx, id, sandbox.SuspendOptions{}); !errors.Is(err, sandbox.ErrRuntimeUnavailable) {
			t.Fatalf("Suspend = %v, want ErrRuntimeUnavailable", err)
		}
		if row := f.stored(t, id); row.State != rowStateSuspended {
			t.Errorf("state = %q, want suspended", row.State)
		}
		got := suspendDecodeEvents(t, outbox.staged(t))
		if len(got) != 1 || got[0].Type != sandbox.EventStateSuspended || got[0].Payload.SandboxID != id {
			t.Errorf("staged events = %+v, want one suspended event for %s", got, id)
		}
	})
}

// TestRepeatSuspendNoEvent checks that suspending a suspended sandbox again,
// plain or forced, stages no event.
func TestRepeatSuspendNoEvent(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newSuspendFixture(t, e)
		outbox := f.assembleOutbox(t)
		id := f.seedSandbox(t, tablesTestTenant, nil)

		if err := f.m.Suspend(f.ctx, id, sandbox.SuspendOptions{}); err != nil {
			t.Fatalf("first Suspend = %v", err)
		}
		for i, opts := range []sandbox.SuspendOptions{{}, {Force: true}} {
			if err := f.m.Suspend(f.ctx, id, opts); err != nil {
				t.Fatalf("repeated Suspend %d = %v", i, err)
			}
		}
		if got := outbox.attempts.all(); len(got) != 1 {
			t.Errorf("staging attempts = %d, want 1: only the first suspend changes the state", len(got))
		}
		if got := outbox.staged(t); len(got) != 1 {
			t.Errorf("staged events = %d, want 1", len(got))
		}
	})
}

// TestSuspendClearsResumePending checks that a suspend of a row whose resume
// has not completed clears the mark, with or without an outbox, and stages the
// suspended event alone.
func TestSuspendClearsResumePending(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		for _, withOutboxCase := range []bool{true, false} {
			name := "without an outbox"
			if withOutboxCase {
				name = "with an outbox"
			}
			t.Run(name, func(t *testing.T) {
				f := newSuspendFixture(t, e)
				var outbox *fakeTxOutbox
				if withOutboxCase {
					outbox = f.assembleOutbox(t)
				}
				id := f.seedSandbox(t, tablesTestTenant, func(r *sandboxRow) { r.ResumePending = true })

				if err := f.m.Suspend(f.ctx, id, sandbox.SuspendOptions{}); err != nil {
					t.Fatalf("Suspend = %v", err)
				}
				if row := f.stored(t, id); row.State != rowStateSuspended || row.ResumePending {
					t.Errorf("row = state %q resume_pending %v, want suspended and false", row.State, row.ResumePending)
				}
				if outbox == nil {
					return
				}
				got := suspendDecodeEvents(t, outbox.staged(t))
				if len(got) != 1 || got[0].Type != sandbox.EventStateSuspended {
					t.Errorf("staged events = %+v, want the suspended event alone", got)
				}
			})
		}
	})
}
