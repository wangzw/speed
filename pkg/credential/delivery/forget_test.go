package delivery

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/credential"
)

// forgetCarrierCalls counts every call the carrier got.
func forgetCarrierCalls(td *testDeliveries) int {
	c := td.carrier
	return c.statCalls.count() + c.writeFileCalls.count() + c.removeFileCalls.count() + c.declareDirCalls.count() +
		c.checkDirCalls.count() + c.placeDirCalls.count() + c.unplaceDirCalls.count() + c.socketAddressCalls.count() +
		c.placeSocketCalls.count() + c.removeSocketCalls.count() + c.helperChannelCalls.count()
}

// wantNoPlanRow fails the case when env still has a plan row.
func wantNoPlanRow(t *testing.T, td *testDeliveries) {
	t.Helper()
	if _, found := applyRow(t, td, applyEnv); found {
		t.Error("the plan row remains, want it deleted")
	}
}

// unreleasableLease hands out a lease whose release fails with errFake.
func unreleasableLease(ctx context.Context, _ Environment, _ bool) (heldLease, error) {
	lease := newFakeLease(ctx)
	lease.releaseFn = func(context.Context) error { return errFake }
	return lease, nil
}

// wantReleaseWarning fails the case unless logs holds exactly one line, a
// warning that names the environment by its kind and ID and carries none of
// the content of the seeded plan and rows.
func wantReleaseWarning(t *testing.T, logs *lockedLog) {
	t.Helper()
	text := strings.TrimSpace(logs.String())
	warnings := linesAt(logs, "WARN")
	if len(warnings) != 1 || strings.Count(text, "\n") != 0 {
		t.Fatalf("log = %q, want exactly one warning line", text)
	}
	line := warnings[0]
	for _, want := range []string{"kind=" + applyEnv.Kind, "environment_id=" + applyEnv.ID} {
		if !strings.Contains(line, want) {
			t.Errorf("the warning %q does not carry %s", line, want)
		}
	}
	for _, content := range []string{planTextMarker, planParamsMarker, "digest:"} {
		if strings.Contains(line, content) {
			t.Errorf("the warning %q carries content %q", line, content)
		}
	}
}

// TestForgetReleasesThenDeletes checks that Forget releases the environment
// from the core before it deletes anything, that it then deletes the delivery
// rows and the plan row under the lease, and how it treats the lease.
func TestForgetReleasesThenDeletes(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		td, ctx := applyDeliveries(t, e)
		withdrawSeed(t, td)
		td.uses.setAlias(applyTenant, applyEnv, "tok", fakeAlias{})
		var planRows, deliveryRows int
		td.uses.releaseFn = func(context.Context, credential.Holder) error {
			_, found := applyRow(t, td, applyEnv)
			if found {
				planRows++
			}
			deliveryRows = len(statusRowsOf(t, td))
			return nil
		}
		if err := td.d.Forget(ctx, applyEnv); err != nil {
			t.Fatalf("Forget: %v", err)
		}
		if planRows != 1 || deliveryRows != 6 {
			t.Errorf("at Release the plan row and %d delivery rows were there (plan row %d), want the plan row and 6", deliveryRows, planRows)
		}
		if calls := td.uses.releaseCalls.all(); !reflect.DeepEqual(calls, []credential.Holder{applyEnv}) {
			t.Errorf("Release calls = %+v, want one for the environment", calls)
		}
		wantNoRows(t, td)
		wantNoPlanRow(t, td)
		wantAcquire := []fakeAcquireCall{{Tenant: applyTenant, Env: applyEnv, FG: true}}
		if got := td.leases.acquireCalls.all(); !reflect.DeepEqual(got, wantAcquire) {
			t.Errorf("acquire calls = %+v, want %+v", got, wantAcquire)
		}

		t.Run("a placeholder row", func(t *testing.T) {
			td, ctx := applyDeliveries(t, e)
			statusSeed(t, td, statusPlan(), false, nil,
				statusRow(classFile, statusFilePath, ""), statusPlaceholderRow(classHelper, planHelperPath))
			if err := td.d.Forget(ctx, applyEnv); err != nil {
				t.Fatalf("Forget with a placeholder row: %v", err)
			}
			wantNoRows(t, td)
			wantNoPlanRow(t, td)
		})
	})

	t.Run("waits for the lease", func(t *testing.T) {
		td, ctx := applyDeliveries(t, engines[0])
		withdrawSeed(t, td)
		entered := make(chan struct{})
		gate := make(chan struct{})
		td.leases.acquireFn = func(ctx context.Context, _ Environment, fg bool) (heldLease, error) {
			if !fg {
				t.Error("Forget took the lease in the background way")
			}
			close(entered)
			select {
			case <-gate:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			return newFakeLease(ctx), nil
		}
		done := make(chan error, 1)
		go func() { done <- td.d.Forget(ctx, applyEnv) }()
		limit := coretest.Scale(10 * time.Second)
		select {
		case <-entered:
		case <-time.After(limit):
			t.Fatalf("Forget did not ask for the lease within %v", limit)
		}
		select {
		case err := <-done:
			t.Fatalf("Forget returned %v before it had the lease", err)
		default:
		}
		if _, found := applyRow(t, td, applyEnv); !found || len(statusRowsOf(t, td)) != 6 {
			t.Error("Forget deleted rows before it had the lease")
		}
		close(gate)
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("Forget after the lease was taken: %v", err)
			}
		case <-time.After(limit):
			t.Fatalf("Forget did not return within %v of taking the lease", limit)
		}
		wantNoPlanRow(t, td)
	})

	t.Run("a lost lease", func(t *testing.T) {
		td, ctx := applyDeliveries(t, engines[0])
		withdrawSeed(t, td)
		td.leases.CheckErr = errLeaseLost
		err := td.d.Forget(ctx, applyEnv)
		if !errors.Is(err, errLeaseLost) {
			t.Fatalf("Forget when the lease is lost: err = %v, want errLeaseLost wrapped", err)
		}
		if _, found := applyRow(t, td, applyEnv); !found || len(statusRowsOf(t, td)) != 6 {
			t.Error("a lost lease did not keep the rows")
		}
	})

	t.Run("a lease that cannot be released", func(t *testing.T) {
		logger, logs := newLockedLogger()
		td, ctx := applyDeliveries(t, engines[0], withLogger(logger))
		withdrawSeed(t, td)
		td.leases.acquireFn = unreleasableLease
		if err := td.d.Forget(ctx, applyEnv); err != nil {
			t.Errorf("Forget when the lease cannot be released: %v", err)
		}
		wantNoRows(t, td)
		wantNoPlanRow(t, td)
		wantReleaseWarning(t, logs)
	})
}

// TestForgetNoPlanStillReleases checks that an environment with no plan row is
// released all the same and needs no lease, that a row that never held a plan
// is deleted, and that a context without a tenant is refused before anything.
func TestForgetNoPlanStillReleases(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		td, ctx := applyDeliveries(t, e)
		td.uses.setAlias(applyTenant, applyEnv, "tok", fakeAlias{})
		if err := td.d.Forget(ctx, applyEnv); err != nil {
			t.Fatalf("Forget with no row: %v", err)
		}
		if calls := td.uses.releaseCalls.all(); !reflect.DeepEqual(calls, []credential.Holder{applyEnv}) {
			t.Errorf("Release calls = %+v, want one for the environment", calls)
		}
		if n := td.leases.acquireCalls.count(); n != 0 {
			t.Errorf("the lease was taken %d times for an environment with no row, want never", n)
		}
		if _, err := td.uses.Snapshot(ctx, applyEnv); !errors.Is(err, credential.ErrNotFound) {
			t.Errorf("the core still knows the environment after Forget: err = %v", err)
		}

		if err := td.database.session(t).Create(&planRow{TenantID: applyTenant, Kind: applyEnv.Kind, ID: applyEnv.ID}).Error; err != nil {
			t.Fatalf("seeding an empty plan row: %v", err)
		}
		if err := td.d.Forget(ctx, applyEnv); err != nil {
			t.Fatalf("Forget with a row that never held a plan: %v", err)
		}
		wantNoPlanRow(t, td)

		before := td.uses.releaseCalls.count()
		if err := td.d.Forget(t.Context(), applyEnv); !errors.Is(err, ErrNotFound) {
			t.Errorf("Forget without a tenant: err = %v, want ErrNotFound", err)
		}
		if n := td.uses.releaseCalls.count(); n != before {
			t.Errorf("Forget without a tenant called Release %d times", n-before)
		}
		if err := td.d.Forget(ctx, Environment{Kind: "nowhere", ID: applyEnv.ID}); !errors.Is(err, ErrUnsupported) {
			t.Errorf("Forget of an unregistered kind: err = %v, want ErrUnsupported", err)
		}
		if n := td.uses.releaseCalls.count(); n != before {
			t.Errorf("Forget of an unregistered kind called Release %d times", n-before)
		}
	})
}

// TestForgetReleaseErrorKeepsRows checks that an error of Release is returned
// as it is and nothing is deleted, nor the lease taken.
func TestForgetReleaseErrorKeepsRows(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		td, ctx := applyDeliveries(t, e)
		withdrawSeed(t, td)
		refusal := fmt.Errorf("%w: scripted", credential.ErrUnavailable)
		td.uses.releaseFn = func(context.Context, credential.Holder) error { return refusal }
		if err := td.d.Forget(ctx, applyEnv); !returnedAsIs(err, refusal) {
			t.Errorf("Forget when Release fails: err = %v, want it as it is", err)
		}
		if _, found := applyRow(t, td, applyEnv); !found || len(statusRowsOf(t, td)) != 6 {
			t.Error("Forget deleted rows although Release failed")
		}
		if n := td.leases.acquireCalls.count(); n != 0 {
			t.Errorf("the lease was taken %d times after Release failed, want never", n)
		}

		td.uses.releaseFn = nil
		if err := td.d.Forget(ctx, applyEnv); err != nil {
			t.Fatalf("Forget once Release works: %v", err)
		}
		wantNoPlanRow(t, td)
	})
}

// TestForgetRowGoneMeanwhile checks that a plan row deleted by someone else
// between the read and the lease makes Forget return nil.
func TestForgetRowGoneMeanwhile(t *testing.T) {
	td, ctx := applyDeliveries(t, engines[0])
	withdrawSeed(t, td)
	td.leases.acquireFn = func(ctx context.Context, env Environment, _ bool) (heldLease, error) {
		if err := td.database.session(t).
			Where("tenant_id = ? AND kind = ? AND id = ?", applyTenant, env.Kind, env.ID).Delete(&planRow{}).Error; err != nil {
			t.Errorf("deleting the plan row: %v", err)
		}
		return nil, fmt.Errorf("%w: the plan row is gone", ErrNotFound)
	}
	if err := td.d.Forget(ctx, applyEnv); err != nil {
		t.Errorf("Forget when the row was deleted before the lease: %v", err)
	}
	if n := td.uses.releaseCalls.count(); n != 1 {
		t.Errorf("Release was called %d times, want once", n)
	}
}

// TestForgetIdempotent checks that Forget can be repeated: the second call
// releases again and finds nothing to delete.
func TestForgetIdempotent(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		td, ctx := applyDeliveries(t, e)
		withdrawSeed(t, td)
		for i := range 3 {
			if err := td.d.Forget(ctx, applyEnv); err != nil {
				t.Fatalf("Forget %d: %v", i+1, err)
			}
		}
		if n := td.uses.releaseCalls.count(); n != 3 {
			t.Errorf("Release was called %d times, want 3", n)
		}
		if n := td.leases.acquireCalls.count(); n != 1 {
			t.Errorf("the lease was taken %d times, want once, by the call that had a row", n)
		}
		wantNoPlanRow(t, td)
	})
}

// TestForgetDoesNotTouchCarrier checks that Forget never reaches the carrier:
// the environment is gone, so there is nothing to remove from it.
func TestForgetDoesNotTouchCarrier(t *testing.T) {
	td, ctx := applyDeliveries(t, engines[0])
	withdrawSeed(t, td)
	if err := td.d.Forget(ctx, applyEnv); err != nil {
		t.Fatalf("Forget: %v", err)
	}
	if n := forgetCarrierCalls(td); n != 0 {
		t.Errorf("Forget made %d calls to the carrier, want none", n)
	}
	if n := td.converger.convergeCalls.count(); n != 0 {
		t.Errorf("Forget converged %d times, want never", n)
	}
}
