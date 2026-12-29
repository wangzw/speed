package manager

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/clock/clocktest"
	"github.com/vislake/speed/pkg/sandbox"
	"github.com/vislake/speed/pkg/tenant"
)

// destroyEnv is a manager with the real leaser, slot keeper and destroyer,
// tenant contexts for two registered tenants and a metric reader.
type destroyEnv struct {
	*testManager
	own, other context.Context
	reader     *metric.ManualReader
	logs       *leaseLogs
}

func destroyManager(t *testing.T, e engine) *destroyEnv {
	t.Helper()
	database := openSandboxDatabase(t, e)
	reader, meter := readerFor(t)
	manual := clocktest.New(testEpoch)
	runtime := &fakeRuntime{}
	tunables := newFakeTunables()
	m, err := newManager(deps{
		DB: database.DB(), Dialect: database.Dialect(), Runtime: runtime, Tunables: tunables,
		Clock: manual, Catalog: database.roster, Meter: meter,
	})
	if err != nil {
		t.Fatalf("building the manager: %v", err)
	}
	logs := &leaseLogs{}
	m.logger = slog.New(slog.NewTextHandler(logs, nil))
	return &destroyEnv{
		testManager: &testManager{m: m, engine: e, clock: manual, manual: manual, runtime: runtime, tunables: tunables},
		own:         database.enter(t, string(tablesTestTenant)),
		other:       database.enter(t, "globex"),
		reader:      reader,
		logs:        logs,
	}
}

// destroySeed adds a sandbox with labels, one running and one finished command,
// and the slots a running sandbox holds.
func destroySeed(t *testing.T, env *destroyEnv, id string) {
	t.Helper()
	seedSandbox(t, env.testManager, id)
	leaseUpdate(t, env.testManager, id, map[string]any{"generation": 1})
	if err := env.seeded(t).Create(newLabelRows(tablesTestTenant, id, map[string]string{"team": "a"})).Error; err != nil {
		t.Fatalf("seeding labels: %v", err)
	}
	spec := sandbox.CommandSpec{Argv: []string{"sleep", "1"}}
	for _, cmd := range []string{id + "-run", id + "-done"} {
		row := tablesCommandRow(t, cmd, id, spec)
		if err := env.seeded(t).Create(&row).Error; err != nil {
			t.Fatalf("seeding command %s: %v", cmd, err)
		}
	}
	err := env.seeded(t).Table(commandsTable).Where("id = ?", id+"-done").
		Updates(map[string]any{"state": rowCommandFinished, "reason": string(sandbox.ReasonExited)}).Error
	if err != nil {
		t.Fatalf("finishing a command: %v", err)
	}
	if err = slotsOccupy(env.testManager, string(tablesTestTenant)); err != nil {
		t.Fatalf("occupying slots: %v", err)
	}
}

func destroyRows(t *testing.T, env *destroyEnv, table string) int64 {
	t.Helper()
	var n int64
	if err := env.seeded(t).Table(table).Count(&n).Error; err != nil {
		t.Fatalf("counting %s: %v", table, err)
	}
	return n
}

func destroyWantNoRows(t *testing.T, env *destroyEnv) {
	t.Helper()
	for _, table := range []string{sandboxesTable, labelsTable, commandsTable} {
		if n := destroyRows(t, env, table); n != 0 {
			t.Errorf("%s still holds %d rows", table, n)
		}
	}
}

func destroyWantSlots(t *testing.T, env *destroyEnv, want int64) {
	t.Helper()
	slotsWant(t, env.testManager, deploymentScope, want)
	slotsWant(t, env.testManager, string(tablesTestTenant), want)
}

func destroyRef(id string) sandboxRef { return leaseRef(id) }

// TestDestroyRunning checks that Destroy of a running sandbox buries the
// row, releases its slots and finishes its running commands before the
// runtime removes the instance, then deletes the rows.
func TestDestroyRunning(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		env := destroyManager(t, e)
		destroySeed(t, env, "sbx-1")
		inRemove := false
		env.runtime.removeFn = func(context.Context, string) error {
			inRemove = true
			row := leaseStored(t, env.testManager, "sbx-1")
			if row.State != rowStateDestroyed || row.Published != nil {
				t.Errorf("during Remove state = %q, published = %v", row.State, row.Published)
			}
			destroyWantSlots(t, env, 0)
			var reasons []string
			env.seeded(t).Table(commandsTable).Where("state = ?", rowCommandFinished).
				Order("id").Pluck("reason", &reasons)
			if len(reasons) != 2 || reasons[0] != string(sandbox.ReasonExited) || reasons[1] != string(sandbox.ReasonDestroyed) {
				t.Errorf("command reasons during Remove = %v, want exited and destroyed", reasons)
			}
			return nil
		}
		if err := env.m.Destroy(env.own, "sbx-1"); err != nil {
			t.Fatalf("Destroy = %v", err)
		}
		if !inRemove || len(env.runtime.removeCalls.all()) != 1 {
			t.Errorf("Remove calls = %v", env.runtime.removeCalls.all())
		}
		destroyWantNoRows(t, env)
	})
}

// TestDestroySuspendedKeepsSlots checks that Destroy of a suspended sandbox
// removes the instance and the rows without releasing any slot, since a
// suspended sandbox holds none.
func TestDestroySuspendedKeepsSlots(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		env := destroyManager(t, e)
		destroySeed(t, env, "sbx-1")
		leaseUpdate(t, env.testManager, "sbx-1", map[string]any{"state": rowStateSuspended})
		if err := env.m.Destroy(env.own, "sbx-1"); err != nil {
			t.Fatalf("Destroy = %v", err)
		}
		destroyWantSlots(t, env, 1)
		destroyWantNoRows(t, env)
		if n := len(env.runtime.removeCalls.all()); n != 1 {
			t.Errorf("Remove calls = %d, want 1", n)
		}
	})
}

// TestDestroyInvisibleSandboxSucceeds checks that Destroy of an unknown
// sandbox, one of another tenant or one already destroyed succeeds without
// removing anything or touching the other tenant's row.
func TestDestroyInvisibleSandboxSucceeds(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		env := destroyManager(t, e)
		destroySeed(t, env, "sbx-1")
		theirs := tablesSandboxRow(t, "sbx-theirs", tablesDeclaration())
		theirs.TenantID = "globex"
		theirs.IdempotencyKey = nil
		if err := env.seeded(t).Create(&theirs).Error; err != nil {
			t.Fatal(err)
		}
		for _, id := range []string{"missing", "sbx-theirs"} {
			if err := env.m.Destroy(env.own, id); err != nil {
				t.Errorf("Destroy(%s) = %v, want nil", id, err)
			}
		}
		if err := env.m.Destroy(env.own, "sbx-1"); err != nil {
			t.Fatal(err)
		}
		if err := env.m.Destroy(env.own, "sbx-1"); err != nil {
			t.Errorf("second Destroy of a deleted sandbox = %v", err)
		}
		if calls := env.runtime.removeCalls.all(); len(calls) != 1 || calls[0] != "sbx-1" {
			t.Errorf("Remove calls = %v, want only sbx-1", calls)
		}
		var kept sandboxRow
		if err := env.seeded(t).Where("tenant_id = ? AND id = ?", "globex", "sbx-theirs").Take(&kept).Error; err != nil {
			t.Fatalf("the other tenant's row: %v", err)
		}
		if kept.State != rowStateRunning || kept.Generation != 0 || kept.LeaseHolder != "" {
			t.Errorf("the other tenant's row changed: %+v", kept)
		}
	})
}

// TestDestroyTombstoneRemovesAgain checks that Destroy of a sandbox that is
// already a tombstone removes the instance again and then deletes the rows.
func TestDestroyTombstoneRemovesAgain(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		env := destroyManager(t, e)
		destroySeed(t, env, "sbx-1")
		leaseUpdate(t, env.testManager, "sbx-1", map[string]any{"state": rowStateDestroyed})
		if err := env.m.Destroy(env.own, "sbx-1"); err != nil {
			t.Fatalf("Destroy = %v", err)
		}
		destroyWantSlots(t, env, 1)
		destroyWantNoRows(t, env)
		if n := len(env.runtime.removeCalls.all()); n != 1 {
			t.Errorf("Remove calls = %d, want 1", n)
		}
	})
}

// TestDestroyRemoveFailureKeepsTombstone checks that when the runtime fails
// to remove the instance, Destroy fails as runtime unavailable and leaves a
// tombstone without a lease, which a second Destroy completes.
func TestDestroyRemoveFailureKeepsTombstone(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		env := destroyManager(t, e)
		destroySeed(t, env, "sbx-1")
		env.runtime.removeFn = func(context.Context, string) error { return errors.New("daemon down") }
		err := env.m.Destroy(env.own, "sbx-1")
		if !errors.Is(err, sandbox.ErrRuntimeUnavailable) {
			t.Fatalf("Destroy = %v, want ErrRuntimeUnavailable", err)
		}
		row := leaseStored(t, env.testManager, "sbx-1")
		if row.State != rowStateDestroyed || row.LeaseHolder != "" {
			t.Errorf("row state %q, holder %q, want a tombstone with no lease", row.State, row.LeaseHolder)
		}
		destroyWantSlots(t, env, 0)
		env.runtime.removeFn = nil
		if err = env.m.Destroy(env.own, "sbx-1"); err != nil {
			t.Fatalf("second Destroy = %v", err)
		}
		destroyWantNoRows(t, env)
		if n := len(env.runtime.removeCalls.all()); n != 2 {
			t.Errorf("Remove calls = %d, want 2", n)
		}
	})
}

// TestDestroyTakesOverHeldLease checks that Destroy takes over a lease
// another operation holds, whose holder then loses it and is warned.
func TestDestroyTakesOverHeldLease(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		env := destroyManager(t, e)
		destroySeed(t, env, "sbx-1")
		held, err := env.m.leases.acquire(env.own, destroyRef("sbx-1"), leaseExclusive, "Resume", nil)
		if err != nil {
			t.Fatal(err)
		}
		if err = env.m.Destroy(env.own, "sbx-1"); err != nil {
			t.Fatalf("Destroy = %v", err)
		}
		destroyWantNoRows(t, env)
		env.manual.Advance(env.tunables.LeaseDuration / 4)
		leaseDone(t, held.Context(), "the lost lease to cancel its context")
		if err = held.Release(env.own, nil); !errors.Is(err, sandbox.ErrSandboxBusy) {
			t.Errorf("Release = %v, want ErrSandboxBusy", err)
		}
		if n := leaseWarnCount(env.logs); n < 1 {
			t.Errorf("no warning for the lost lease:\n%s", env.logs.String())
		}
	})
}

// TestDestroyTakenOverByAnotherDestroy checks that a Destroy whose lease is
// taken over by a second Destroy still succeeds, with one warning for the
// lost lease.
func TestDestroyTakenOverByAnotherDestroy(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		env := destroyManager(t, e)
		destroySeed(t, env, "sbx-1")
		var calls atomic.Int32
		entered := make(chan struct{})
		proceed := make(chan struct{})
		var release sync.Once
		releaseFirst := func() { release.Do(func() { close(proceed) }) }
		t.Cleanup(releaseFirst)
		env.runtime.removeFn = func(context.Context, string) error {
			if calls.Add(1) == 1 {
				close(entered)
				<-proceed
			}
			return nil
		}
		first := make(chan error, 1)
		go func() { first <- env.m.Destroy(env.own, "sbx-1") }()
		<-entered
		if err := env.m.Destroy(env.own, "sbx-1"); err != nil {
			t.Fatalf("taking Destroy = %v", err)
		}
		releaseFirst()
		if err := <-first; err != nil {
			t.Errorf("taken-over Destroy = %v, want nil", err)
		}
		destroyWantNoRows(t, env)
		if n := leaseWarnCount(env.logs); n != 1 {
			t.Errorf("warnings = %d, want one for the taken-over lease:\n%s", n, env.logs.String())
		}
		if n := calls.Load(); n > 2 {
			t.Errorf("Remove calls = %d, want at most 2", n)
		}
	})
}

// TestDestroyCallerContextCanceled checks that Destroy whose caller cancels
// during the removal returns the cancellation but still leaves a tombstone
// without a lease and no slots.
func TestDestroyCallerContextCanceled(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		env := destroyManager(t, e)
		destroySeed(t, env, "sbx-1")
		ctx, cancel := context.WithCancel(env.own)
		defer cancel()
		env.runtime.removeFn = func(c context.Context, _ string) error {
			cancel()
			<-c.Done()
			return c.Err()
		}
		err := env.m.Destroy(ctx, "sbx-1")
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Destroy = %v, want an error wrapping context.Canceled", err)
		}
		row := leaseStored(t, env.testManager, "sbx-1")
		if row.State != rowStateDestroyed || row.LeaseHolder != "" {
			t.Errorf("row state %q, holder %q, want a tombstone with no lease", row.State, row.LeaseHolder)
		}
		destroyWantSlots(t, env, 0)
	})
}

// TestDestroyIsAtomicWithSlots checks that a failure to release the slots
// rolls Destroy back completely, leaving the row, its running commands and
// its slots as they were and the instance in place.
func TestDestroyIsAtomicWithSlots(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		env := destroyManager(t, e)
		destroySeed(t, env, "sbx-1")
		boom := errors.New("vacate failed")
		env.m.slots = &fakeSlots{vacateFn: func(*gorm.DB, string) error { return boom }}
		if err := env.m.Destroy(env.own, "sbx-1"); !errors.Is(err, boom) {
			t.Fatalf("Destroy = %v, want the vacate error", err)
		}
		row := leaseStored(t, env.testManager, "sbx-1")
		if row.State != rowStateRunning || row.LeaseHolder != "" || row.Generation != 1 {
			t.Errorf("row after a failed Destroy: %+v", row)
		}
		var running int64
		env.seeded(t).Table(commandsTable).Where("state = ?", rowCommandRunning).Count(&running)
		if running != 1 {
			t.Errorf("running commands = %d, want 1", running)
		}
		destroyWantSlots(t, env, 1)
		if n := len(env.runtime.removeCalls.all()); n != 0 {
			t.Errorf("Remove calls = %d, want 0", n)
		}
	})
}

// destroyPoints reads the int64 sum points of a metric as count by the values
// of the named attributes, joined with "/" in the order named.
func destroyPoints(t *testing.T, reader *metric.ManualReader, name string, attrs ...string) map[string]int64 {
	t.Helper()
	sum, ok := collected(t, reader, name).Data.(metricdata.Sum[int64])
	if !ok {
		t.Fatalf("%s is not an int64 sum", name)
	}
	got := map[string]int64{}
	for _, p := range sum.DataPoints {
		values := make([]string, len(attrs))
		for i, attr := range attrs {
			v, _ := p.Attributes.Value(attribute.Key(attr))
			values[i] = v.AsString()
		}
		got[strings.Join(values, "/")] += p.Value
	}
	return got
}

// TestDestroyMetrics checks that Destroy records its outcome in the
// operation counter, the runtime removal in the runtime duration histogram,
// and the destroyed commands in the finished-commands counter.
func TestDestroyMetrics(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		env := destroyManager(t, e)
		destroySeed(t, env, "sbx-1")
		destroySeed(t, env, "sbx-2")
		env.runtime.removeFn = func(_ context.Context, id string) error {
			if id == "sbx-2" {
				return errors.New("daemon down")
			}
			return nil
		}
		if err := env.m.Destroy(env.own, "sbx-1"); err != nil {
			t.Fatal(err)
		}
		if err := env.m.Destroy(env.own, "sbx-2"); !errors.Is(err, sandbox.ErrRuntimeUnavailable) {
			t.Fatal(err)
		}
		ops := destroyPoints(t, env.reader, "sandbox.operations", "operation", "outcome")
		if ops["Destroy/ok"] != 1 || ops["Destroy/ErrRuntimeUnavailable"] != 1 || len(ops) != 2 {
			t.Errorf("Destroy outcomes = %v", ops)
		}
		hist, ok := collected(t, env.reader, "sandbox.runtime.duration").Data.(metricdata.Histogram[float64])
		if !ok {
			t.Fatal("sandbox.runtime.duration is not a float64 histogram")
		}
		outcomes := map[string]uint64{}
		for _, p := range hist.DataPoints {
			if op, _ := p.Attributes.Value(attribute.Key("operation")); op.AsString() != "remove" {
				t.Errorf("runtime duration operation %q, want remove", op.AsString())
			}
			outcome, _ := p.Attributes.Value(attribute.Key("outcome"))
			outcomes[outcome.AsString()] += p.Count
		}
		if outcomes["ok"] != 1 || outcomes["ErrRuntimeUnavailable"] != 1 {
			t.Errorf("Remove outcomes = %v", outcomes)
		}
		if got := destroyPoints(t, env.reader, "sandbox.commands.finished", "reason"); got["destroyed"] != 2 {
			t.Errorf("commands finished = %v, want 2 destroyed", got)
		}
	})
}

// TestDestroyGoesThroughSeam checks that Destroy delegates to the destroyer
// seam with the sandbox reference and returns the seam's error.
func TestDestroyGoesThroughSeam(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		env := destroyManager(t, e)
		boom := errors.New("seam answer")
		fake := &fakeDestroyer{destroyFn: func(context.Context, sandboxRef) error { return boom }}
		env.m.destroyer = fake
		if err := env.m.Destroy(env.own, "sbx-1"); !errors.Is(err, boom) {
			t.Fatalf("Destroy = %v, want the seam's error", err)
		}
		if calls := fake.destroyCalls.all(); len(calls) != 1 || calls[0] != destroyRef("sbx-1") {
			t.Errorf("seam calls = %+v", calls)
		}
	})
}

// TestDestroyWithoutTenant checks that Destroy without a tenant in the
// context fails with an internal error and leaves the row and the instance
// alone.
func TestDestroyWithoutTenant(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		env := destroyManager(t, e)
		destroySeed(t, env, "sbx-1")
		err := env.m.Destroy(t.Context(), "sbx-1")
		if err == nil {
			t.Fatal("Destroy without a tenant answered nil")
		}
		for _, s := range tablesSentinels {
			if errors.Is(err, s) {
				t.Errorf("the error wraps the sentinel %v", s)
			}
		}
		if row := leaseStored(t, env.testManager, "sbx-1"); row.State != rowStateRunning {
			t.Errorf("row state %q", row.State)
		}
		if n := len(env.runtime.removeCalls.all()); n != 0 {
			t.Errorf("Remove calls = %d", n)
		}
	})
}

// TestDestroyCrossTenantContext checks that the destroyer works under a
// cross-tenant context, as the reconciler uses it, and releases the slots
// and deletes the rows.
func TestDestroyCrossTenantContext(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		env := destroyManager(t, e)
		destroySeed(t, env, "sbx-1")
		err := env.m.destroyer.destroy(tenant.CrossTenant(t.Context()), destroyRef("sbx-1"))
		if err != nil {
			t.Fatalf("destroy under CrossTenant = %v", err)
		}
		destroyWantSlots(t, env, 0)
		destroyWantNoRows(t, env)
	})
}
