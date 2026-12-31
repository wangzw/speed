package delivery

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/tenant"
)

// queueFailureLine is the message the queue logs for an environment that did
// not converge.
const queueFailureLine = `level=DEBUG msg="credential.delivery: a queued environment did not converge"`

// queueFixture is a delivery with the real holder queue, a fakeConverger and
// a wake target that counts its calls. When the case ends, every line the
// delivery logged must hold one of the substrings in allowed.
type queueFixture struct {
	td      *testDeliveries
	log     *leaseLog
	wakes   atomic.Int64
	allowed []string
}

// newQueueFixture builds the fixture; kept names further seam constructors
// whose real implementation the case uses.
func newQueueFixture(t *testing.T, e engine, kept ...string) *queueFixture {
	t.Helper()
	log := &leaseLog{}
	td := newTestDeliveries(t, e, withRealConstructors(append([]string{"newHolderQueue"}, kept...)...),
		withLogger(slog.New(slog.NewTextHandler(log, &slog.HandlerOptions{Level: slog.LevelDebug}))))
	f := &queueFixture{td: td, log: log}
	wake := func() { f.wakes.Add(1) }
	td.d.wakeTarget.Store(&wake)
	t.Cleanup(func() {
		for _, line := range log.lines() {
			if !slices.ContainsFunc(f.allowed, func(s string) bool { return strings.Contains(line, s) }) {
				t.Errorf("the delivery logged the unexpected line %q", line)
			}
		}
	})
	return f
}

// queueEnv returns the environment id of the fake carrier's kind.
func queueEnv(id string) Environment { return credential.Holder{Kind: fakeCarrierKind, ID: id} }

// plan inserts the plan row of env in tenantID at plan_version version; a
// positive version carries an empty plan.
func (f *queueFixture) plan(t *testing.T, tenantID tenant.ID, env Environment, version int64, withdrawn bool) {
	t.Helper()
	row := tablesBarePlanRow(tenantID, env.Kind, env.ID)
	if version > 0 {
		text, err := encodePlan(Plan{})
		if err != nil {
			t.Fatalf("encoding the plan: %v", err)
		}
		row.Plan = text
	}
	row.PlanVersion = version
	row.Withdrawn = withdrawn
	tablesMustCreate(t, f.td.database, "the plan row of "+env.ID, &row)
}

// drain drains the queue and fails the case unless it answers nil.
func (f *queueFixture) drain(t *testing.T) {
	t.Helper()
	if err := f.td.d.queue.drain(t.Context()); err != nil {
		t.Fatalf("drain = %v, want nil", err)
	}
}

// converged counts the converge calls the fakeConverger received.
func (f *queueFixture) converged() map[fakeConvergeCall]int {
	counts := map[fakeConvergeCall]int{}
	for _, c := range f.td.converger.convergeCalls.all() {
		counts[c]++
	}
	return counts
}

// expectConverged fails the case unless the converge calls are exactly want,
// each in the background way.
func (f *queueFixture) expectConverged(t *testing.T, want map[fakeConvergeCall]int) {
	t.Helper()
	got := f.converged()
	if len(got) != len(want) {
		t.Errorf("converge calls = %v, want %v", got, want)
		return
	}
	for call, n := range want {
		if got[call] != n {
			t.Errorf("converge calls = %v, want %v", got, want)
			return
		}
	}
}

func queueCall(tenantID tenant.ID, env Environment) fakeConvergeCall {
	return fakeConvergeCall{Tenant: string(tenantID), Env: env}
}

// queueReceive waits for a value on ch, failing the case after the scaled
// limit.
func queueReceive[T any](t *testing.T, ch <-chan T, what string) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(coretest.Scale(10 * time.Second)):
		t.Fatalf("timed out waiting for %s", what)
		var zero T
		return zero
	}
}

// TestHolderChangedQueuesAndWakes checks that a holder of a kind with a
// carrier is queued, wakes the queue loop and is converged in the background
// by the next drain.
func TestHolderChangedQueuesAndWakes(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newQueueFixture(t, e)
		ctx := f.td.enter(t, string(tablesTestTenant))
		env := queueEnv("env-1")
		f.plan(t, tablesTestTenant, env, 1, false)

		var listener credential.Listener = f.td.d
		listener.HolderChanged(ctx, string(tablesTestTenant), env)
		if n := f.wakes.Load(); n != 1 {
			t.Errorf("wakeQueue was called %d times, want 1", n)
		}
		if n := f.td.converger.convergeCalls.count(); n != 0 {
			t.Errorf("HolderChanged converged %d times itself, want none", n)
		}
		f.drain(t)
		f.expectConverged(t, map[fakeConvergeCall]int{queueCall(tablesTestTenant, env): 1})
	})
}

// TestHolderChangedIgnoresUnknownKind checks that a holder whose kind has no
// carrier is neither queued nor wakes the queue loop.
func TestHolderChangedIgnoresUnknownKind(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newQueueFixture(t, e)
		ctx := f.td.enter(t, string(tablesTestTenant))
		env := credential.Holder{Kind: "no-carrier", ID: "env-1"}
		f.plan(t, tablesTestTenant, env, 1, false)

		f.td.d.HolderChanged(ctx, string(tablesTestTenant), env)
		if n := f.wakes.Load(); n != 0 {
			t.Errorf("wakeQueue was called %d times, want none", n)
		}
		f.drain(t)
		f.expectConverged(t, map[fakeConvergeCall]int{})
	})
}

// TestQueueKeepsOneEntryPerEnvironment checks that an environment queued
// several times before a drain is converged once.
func TestQueueKeepsOneEntryPerEnvironment(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newQueueFixture(t, e)
		ctx := f.td.enter(t, string(tablesTestTenant))
		env := queueEnv("env-1")
		f.plan(t, tablesTestTenant, env, 1, false)

		for range 3 {
			f.td.d.HolderChanged(ctx, string(tablesTestTenant), env)
		}
		f.drain(t)
		f.drain(t)
		f.expectConverged(t, map[fakeConvergeCall]int{queueCall(tablesTestTenant, env): 1})
	})
}

// TestQueueKeysIncludeTenant checks that environments with the same kind and
// identifier in two tenants are two entries, each converged in its tenant.
func TestQueueKeysIncludeTenant(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newQueueFixture(t, e)
		f.td.enter(t, string(tablesTestTenant))
		f.td.enter(t, string(tablesOtherTenant))
		env := queueEnv("env-1")
		f.plan(t, tablesTestTenant, env, 1, false)
		f.plan(t, tablesOtherTenant, env, 1, false)

		f.td.d.queue.push(string(tablesTestTenant), env)
		f.td.d.queue.push(string(tablesOtherTenant), env)
		f.drain(t)
		f.expectConverged(t, map[fakeConvergeCall]int{
			queueCall(tablesTestTenant, env):  1,
			queueCall(tablesOtherTenant, env): 1,
		})
	})
}

// TestQueuePushDoesNotBlock checks that push returns while a drain is inside
// a convergence that does not return, and that what it pushed meanwhile waits
// for the next drain.
func TestQueuePushDoesNotBlock(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newQueueFixture(t, e)
		f.td.enter(t, string(tablesTestTenant))
		first, second := queueEnv("env-1"), queueEnv("env-2")
		f.plan(t, tablesTestTenant, first, 1, false)
		f.plan(t, tablesTestTenant, second, 1, false)

		entered := make(chan Environment, 4)
		release := make(chan struct{})
		var releaseOnce sync.Once
		unblock := func() { releaseOnce.Do(func() { close(release) }) }
		t.Cleanup(unblock)
		f.td.converger.convergeFn = func(_ context.Context, env Environment, _ bool) error {
			entered <- env
			<-release
			return nil
		}

		f.td.d.queue.push(string(tablesTestTenant), first)
		drained := make(chan error, 1)
		go func() { drained <- f.td.d.queue.drain(t.Context()) }()
		if got := queueReceive(t, entered, "the drain to enter converge"); got != first {
			t.Fatalf("the drain converged %v, want %v", got, first)
		}

		pushed := make(chan struct{})
		go func() {
			f.td.d.queue.push(string(tablesTestTenant), first)
			f.td.d.queue.push(string(tablesTestTenant), second)
			close(pushed)
		}()
		queueReceive(t, pushed, "push to return while converge is blocked")
		unblock()
		if err := queueReceive(t, drained, "the drain to return"); err != nil {
			t.Fatalf("drain = %v, want nil", err)
		}
		f.expectConverged(t, map[fakeConvergeCall]int{queueCall(tablesTestTenant, first): 1})

		f.drain(t)
		f.expectConverged(t, map[fakeConvergeCall]int{
			queueCall(tablesTestTenant, first):  2,
			queueCall(tablesTestTenant, second): 1,
		})
	})
}

// TestDrainConvergesInBackground checks that a drain converges every queued
// environment in its tenant with fg false and leaves the queue empty.
func TestDrainConvergesInBackground(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newQueueFixture(t, e)
		f.td.enter(t, string(tablesTestTenant))
		want := map[fakeConvergeCall]int{}
		for _, id := range []string{"env-1", "env-2", "env-3"} {
			env := queueEnv(id)
			f.plan(t, tablesTestTenant, env, 1, false)
			f.td.d.queue.push(string(tablesTestTenant), env)
			want[queueCall(tablesTestTenant, env)] = 1
		}
		f.drain(t)
		f.expectConverged(t, want)
		f.drain(t)
		f.expectConverged(t, want)
	})
}

// TestDrainIgnoresMissingPlanWithdrawnAndDeletedTenant checks that a drain
// converges no environment without a plan row, with plan_version zero, with a
// withdrawn plan, in a deleted tenant or in a tenant no row carries.
func TestDrainIgnoresMissingPlanWithdrawnAndDeletedTenant(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newQueueFixture(t, e)
		f.td.enter(t, string(tablesTestTenant))
		f.td.enter(t, string(tablesOtherTenant))
		unplanned, zero, withdrawn, deleted := queueEnv("env-none"), queueEnv("env-zero"), queueEnv("env-withdrawn"), queueEnv("env-deleted")
		f.plan(t, tablesTestTenant, zero, 0, false)
		f.plan(t, tablesTestTenant, withdrawn, 1, true)
		f.plan(t, tablesOtherTenant, deleted, 1, false)
		if err := f.td.database.roster.Delete(t.Context(), tablesOtherTenant); err != nil {
			t.Fatalf("deleting tenant %q: %v", tablesOtherTenant, err)
		}

		for _, env := range []Environment{unplanned, zero, withdrawn} {
			f.td.d.queue.push(string(tablesTestTenant), env)
		}
		f.td.d.queue.push(string(tablesOtherTenant), deleted)
		f.td.d.queue.push("unregistered", queueEnv("env-1"))
		f.drain(t)
		f.expectConverged(t, map[fakeConvergeCall]int{})
	})
}

// TestDrainEntersDisabledTenant checks that an environment of a disabled
// tenant is still converged in that tenant.
func TestDrainEntersDisabledTenant(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newQueueFixture(t, e)
		f.td.enter(t, string(tablesOtherTenant))
		env := queueEnv("env-1")
		f.plan(t, tablesOtherTenant, env, 1, false)
		if err := f.td.database.roster.SetStatus(t.Context(), tablesOtherTenant, tenant.StatusDisabled); err != nil {
			t.Fatalf("disabling tenant %q: %v", tablesOtherTenant, err)
		}

		f.td.d.queue.push(string(tablesOtherTenant), env)
		f.drain(t)
		f.expectConverged(t, map[fakeConvergeCall]int{queueCall(tablesOtherTenant, env): 1})
	})
}

// TestDrainContinuesAfterFailure checks that one environment's failure is
// logged once at Debug and does not stop the others, and that a lost lease is
// not a failure.
func TestDrainContinuesAfterFailure(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newQueueFixture(t, e)
		f.allowed = []string{queueFailureLine}
		f.td.enter(t, string(tablesTestTenant))
		failing, lost, fine := queueEnv("env-1"), queueEnv("env-2"), queueEnv("env-3")
		f.td.converger.convergeFn = func(_ context.Context, env Environment, _ bool) error {
			switch env {
			case failing:
				return errors.New("the carrier refused")
			case lost:
				return fmt.Errorf("converging: %w", errLeaseLost)
			}
			return nil
		}
		want := map[fakeConvergeCall]int{}
		for _, env := range []Environment{failing, lost, fine} {
			f.plan(t, tablesTestTenant, env, 1, false)
			f.td.d.queue.push(string(tablesTestTenant), env)
			want[queueCall(tablesTestTenant, env)] = 1
		}
		f.drain(t)
		f.expectConverged(t, want)

		lines := f.log.lines()
		if len(lines) != 1 {
			t.Fatalf("the delivery logged %q, want one line", lines)
		}
		for _, field := range []string{
			queueFailureLine, "kind=" + fakeCarrierKind, "environment_id=env-1",
			`cause="the carrier refused"`,
		} {
			if !strings.Contains(lines[0], field) {
				t.Errorf("the failure line %q lacks %s", lines[0], field)
			}
		}
	})
}

// TestDrainEmptyReturnsNil checks that draining an empty queue answers nil
// and calls nothing.
func TestDrainEmptyReturnsNil(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newQueueFixture(t, e)
		f.drain(t)
		if n := f.td.converger.convergeCalls.count(); n != 0 {
			t.Errorf("converge was called %d times, want none", n)
		}
		if n := f.td.leases.acquireCalls.count(); n != 0 {
			t.Errorf("acquire was called %d times, want none", n)
		}
	})
}

// TestDrainDropsWhenLeaseHeld checks that an environment whose lease another
// holder has is dropped by the background convergence and not queued again.
func TestDrainDropsWhenLeaseHeld(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newQueueFixture(t, e, "newLeaser")
		f.td.enter(t, string(tablesTestTenant))
		env := queueEnv("env-1")
		f.plan(t, tablesTestTenant, env, 1, false)
		until := time.Now().Add(time.Hour).UnixMilli()
		if err := f.td.database.session(t).Exec(`UPDATE `+plansTable+` SET lease_holder = ?, lease_until = ?`+
			` WHERE tenant_id = ? AND kind = ? AND id = ?`, "apply", until, tablesTestTenant, env.Kind, env.ID).Error; err != nil {
			t.Fatalf("writing the lease of %s: %v", env.ID, err)
		}
		var handed atomic.Int64
		f.td.converger.convergeFn = func(ctx context.Context, env Environment, fg bool) error {
			lease, err := f.td.d.leases.acquire(ctx, env, fg)
			if err != nil || lease == nil {
				return err
			}
			handed.Add(1)
			return lease.release(ctx)
		}

		f.td.d.queue.push(string(tablesTestTenant), env)
		f.drain(t)
		f.drain(t)
		f.expectConverged(t, map[fakeConvergeCall]int{queueCall(tablesTestTenant, env): 1})
		if n := handed.Load(); n != 0 {
			t.Errorf("the background convergence took the held lease %d times, want none", n)
		}
		var row planRow
		if err := f.td.database.session(t).Where("tenant_id = ? AND kind = ? AND id = ?", tablesTestTenant, env.Kind, env.ID).
			Take(&row).Error; err != nil {
			t.Fatalf("reading the plan row: %v", err)
		}
		if row.LeaseHolder != "apply" {
			t.Errorf("lease_holder = %q, want the other holder's %q", row.LeaseHolder, "apply")
		}
	})
}

// TestQueueConcurrentPushAndDrain checks that pushes racing with drains lose
// no entry and converge each push once, never more than queueDrainLimit at a
// time.
func TestQueueConcurrentPushAndDrain(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newQueueFixture(t, e)
		const pushers, perPusher = 4, 10
		tenants := []tenant.ID{tablesTestTenant, tablesOtherTenant}
		for _, id := range tenants {
			f.td.enter(t, string(id))
		}
		want := map[fakeConvergeCall]int{}
		batches := make([][]queueKey, pushers)
		for p := range pushers {
			for i := range perPusher {
				id := tenants[(p*perPusher+i)%len(tenants)]
				env := queueEnv(fmt.Sprintf("env-%d-%d", p, i))
				f.plan(t, id, env, 1, false)
				batches[p] = append(batches[p], queueKey{tenant: string(id), env: env})
				want[queueCall(id, env)] = 1
			}
		}
		var inFlight, peak atomic.Int64
		f.td.converger.convergeFn = func(context.Context, Environment, bool) error {
			n := inFlight.Add(1)
			for {
				old := peak.Load()
				if n <= old || peak.CompareAndSwap(old, n) {
					break
				}
			}
			inFlight.Add(-1)
			return nil
		}

		var group sync.WaitGroup
		for _, batch := range batches {
			group.Go(func() {
				for _, k := range batch {
					f.td.d.queue.push(k.tenant, k.env)
				}
			})
		}
		pushed := make(chan struct{})
		go func() {
			group.Wait()
			close(pushed)
		}()
		drained := make(chan error, 1)
		go func() {
			for {
				select {
				case <-pushed:
					drained <- f.td.d.queue.drain(t.Context())
					return
				default:
				}
				if err := f.td.d.queue.drain(t.Context()); err != nil {
					drained <- err
					return
				}
			}
		}()
		if err := queueReceive(t, drained, "the drains to finish"); err != nil {
			t.Fatalf("drain = %v, want nil", err)
		}
		f.expectConverged(t, want)
		if p := peak.Load(); p > queueDrainLimit {
			t.Errorf("%d convergences ran at once, want at most %d", p, queueDrainLimit)
		}
	})
}

// seedFilePlan inserts the plan row of env in tablesTestTenant holding a file
// at /f from alias gh's token, at plan_version 1, with edit applied last.
func (f *queueFixture) seedFilePlan(t *testing.T, env Environment, edit func(*planRow)) {
	t.Helper()
	row := tablesBarePlanRow(tablesTestTenant, env.Kind, env.ID)
	text, err := encodePlan(filesPlan("/f"))
	row.Plan = tablesMustEncode(t, text, err)
	row.PlanVersion = 1
	if edit != nil {
		edit(&row)
	}
	tablesMustCreate(t, f.td.database, "the plan row of "+env.ID, &row)
}

// convergedAt reads the converged column of env's plan row in
// tablesTestTenant.
func (f *queueFixture) convergedAt(t *testing.T, env Environment) *int64 {
	t.Helper()
	var row planRow
	if err := f.td.database.session(t).Where("tenant_id = ? AND kind = ? AND id = ?", tablesTestTenant, env.Kind, env.ID).
		Take(&row).Error; err != nil {
		t.Fatalf("reading the plan row of %s: %v", env.ID, err)
	}
	return row.Converged
}

// TestOwnNotificationDoesNotBlockOrRepeat checks, with the real converger, the
// notification an Apply causes: the core raises the sequence and notifies, the
// plan row is written with converged NULL and Apply converges in the
// foreground. Drained after that convergence, the queue finds nothing to do and
// does not reach the carrier; drained while Apply still holds the lease, it
// drops the environment, and Apply's convergence completes afterwards.
func TestOwnNotificationDoesNotBlockOrRepeat(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		apply := func(t *testing.T) (*queueFixture, context.Context, Environment) {
			t.Helper()
			f := newQueueFixture(t, e, "newConverger", "newLeaser")
			ctx := f.td.enter(t, string(tablesTestTenant))
			env := queueEnv("env-1")
			f.td.uses.setAlias(string(tablesTestTenant), env, "gh", fakeAlias{State: tokenState("t", 1)})
			f.td.uses.setSequence(1)
			f.td.d.HolderChanged(ctx, string(tablesTestTenant), env)
			f.seedFilePlan(t, env, nil)
			return f, ctx, env
		}
		expectConverged := func(t *testing.T, f *queueFixture, env Environment) {
			t.Helper()
			if at := f.convergedAt(t, env); at == nil || *at != 1 {
				t.Errorf("converged = %v, want 1", at)
			}
			if n := f.td.carrier.writeFileCalls.count(); n != 1 {
				t.Errorf("WriteFile was called %d times, want once", n)
			}
			if n := f.td.uses.holdCalls.count(); n != 0 {
				t.Errorf("Hold was called %d times, want never", n)
			}
		}

		t.Run("drained after Apply converged", func(t *testing.T) {
			f, ctx, env := apply(t)
			if err := f.td.d.converger.converge(ctx, env, true); err != nil {
				t.Fatalf("Apply's convergence = %v", err)
			}
			before := carrierCallCount(f.td.carrier)
			f.drain(t)
			if n := carrierCallCount(f.td.carrier) - before; n != 0 {
				t.Errorf("the drained convergence made %d carrier calls, want none", n)
			}
			expectConverged(t, f, env)
		})
		t.Run("drained while Apply holds the lease", func(t *testing.T) {
			f, ctx, env := apply(t)
			lease, err := f.td.d.leases.acquire(ctx, env, true)
			if err != nil || lease == nil {
				t.Fatalf("Apply's lease = %v, %v", lease, err)
			}
			f.drain(t)
			if n := f.td.carrier.writeFileCalls.count(); n != 0 {
				t.Errorf("the drained convergence wrote %d files under Apply's lease, want none", n)
			}
			if err = lease.release(ctx); err != nil {
				t.Fatalf("releasing Apply's lease: %v", err)
			}
			if err = f.td.d.converger.converge(ctx, env, true); err != nil {
				t.Fatalf("Apply's convergence = %v", err)
			}
			f.drain(t)
			expectConverged(t, f, env)
		})
	})
}

// TestRenewalNotificationConvergesOnce checks that a renewal the convergence's
// own Refresh brings about, which raises the sequence and notifies, leads to
// exactly one more convergence that writes, after which the notification it
// queued finds nothing to do.
func TestRenewalNotificationConvergesOnce(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newQueueFixture(t, e, "newConverger", "newLeaser")
		ctx := f.td.enter(t, string(tablesTestTenant))
		env := queueEnv("env-1")
		expiring := f.td.clock.Now().Add(time.Minute)
		f.td.uses.setAlias(string(tablesTestTenant), env, "gh", fakeAlias{State: credential.UseState{
			Outcome: credential.OutcomeValue, Value: convergeValue(map[string]string{"token": "old"}, 1, &expiring),
		}})
		f.td.uses.setSequence(1)
		digest, err := f.td.d.configDigest(ctx)
		if err != nil {
			t.Fatal(err)
		}
		f.seedFilePlan(t, env, func(r *planRow) {
			r.Converged, r.ConfigDigest = new(int64(1)), digest
			r.ConvergeAt = new(f.td.clock.Now().UnixMilli())
		})
		written := tablesBareDeliveryRow(tablesTestTenant, env.Kind, env.ID, classFile, "/f")
		written.DesiredDigest, written.WrittenDigest = fileDigest("old"), fileDigest("old")
		tablesMustCreate(t, f.td.database, "the row of /f", &written)

		var renewed atomic.Bool
		f.td.uses.refreshFn = func(context.Context, credential.Holder) error {
			if renewed.CompareAndSwap(false, true) {
				f.td.uses.setAlias(string(tablesTestTenant), env, "gh", fakeAlias{State: tokenState("new", 2)})
				f.td.uses.setSequence(2)
				f.td.d.HolderChanged(ctx, string(tablesTestTenant), env)
			}
			return nil
		}

		f.td.d.HolderChanged(ctx, string(tablesTestTenant), env)
		for range 3 {
			f.drain(t)
		}
		calls := f.td.carrier.writeFileCalls.all()
		if len(calls) != 1 || calls[0].Path != "/f" || string(calls[0].Content) != "new" {
			t.Errorf("WriteFile calls = %+v, want one writing the renewed value", calls)
		}
		if n := f.td.uses.refreshCalls.count(); n != 1 {
			t.Errorf("Refresh was called %d times, want once", n)
		}
		if n := f.wakes.Load(); n != 2 {
			t.Errorf("wakeQueue was called %d times, want twice: the first notice and the renewal's", n)
		}
		if at := f.convergedAt(t, env); at == nil || *at != 2 {
			t.Errorf("converged = %v, want 2", at)
		}
	})
}
