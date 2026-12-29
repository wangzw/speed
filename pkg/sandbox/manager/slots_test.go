package manager

import (
	"context"
	"errors"
	"sync"
	"testing"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/sandbox"
	"github.com/vislake/speed/pkg/tenant"
)

func slotsManager(t *testing.T, e engine, opts ...testOption) *testManager {
	t.Helper()
	return newTestManager(t, e, append(opts, withRealSeam("slots"))...)
}

// slotsInTx runs fn in one transaction on the seeded handle and rolls it back
// when fn answers an error, as a caller of occupy does.
func slotsInTx(tm *testManager, fn func(tx *gorm.DB) error) error {
	return tm.m.db.WithContext(tenant.CrossTenant(context.Background())).Transaction(fn)
}

func slotsOccupy(tm *testManager, tenantID string) error {
	return slotsInTx(tm, func(tx *gorm.DB) error {
		return tm.m.slots.occupy(context.Background(), tx, tenantID)
	})
}

func slotsVacate(t *testing.T, tm *testManager, tenantID string) {
	t.Helper()
	err := slotsInTx(tm, func(tx *gorm.DB) error { return tm.m.slots.vacate(tx, tenantID) })
	if err != nil {
		t.Fatalf("vacate %q: %v", tenantID, err)
	}
}

// slotsCount returns the running count of a scope and whether its row exists.
func slotsCount(t *testing.T, tm *testManager, scope string) (int64, bool) {
	t.Helper()
	var rows []slotRow
	if err := tm.seeded(t).Where("scope = ?", scope).Find(&rows).Error; err != nil {
		t.Fatalf("reading the slot row of %q: %v", scope, err)
	}
	if len(rows) == 0 {
		return 0, false
	}
	return rows[0].Running, true
}

func slotsWant(t *testing.T, tm *testManager, scope string, want int64) {
	t.Helper()
	if got, _ := slotsCount(t, tm, scope); got != want {
		t.Errorf("scope %q counts %d running, want %d", scope, got, want)
	}
}

// TestOccupyAndVacate checks that occupying and vacating keep a deployment-wide
// and a per-tenant running count in step, creating rows on first use, never
// going below zero and never creating a row on vacate.
func TestOccupyAndVacate(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm := slotsManager(t, e)
		if _, ok := slotsCount(t, tm, deploymentScope); ok {
			t.Fatal("the deployment row exists before the first occupation")
		}
		for range 2 {
			if err := slotsOccupy(tm, "t-a"); err != nil {
				t.Fatalf("occupy: %v", err)
			}
		}
		if err := slotsOccupy(tm, "t-b"); err != nil {
			t.Fatalf("occupy: %v", err)
		}
		slotsWant(t, tm, deploymentScope, 3)
		slotsWant(t, tm, "t-a", 2)
		slotsWant(t, tm, "t-b", 1)

		slotsVacate(t, tm, "t-a")
		slotsWant(t, tm, deploymentScope, 2)
		slotsWant(t, tm, "t-a", 1)
		slotsWant(t, tm, "t-b", 1)

		// Each scope is lowered on its own, so a second vacate of t-b still
		// lowers the deployment and stops at zero in both.
		slotsVacate(t, tm, "t-b")
		slotsVacate(t, tm, "t-b")
		slotsWant(t, tm, "t-b", 0)
		slotsWant(t, tm, deploymentScope, 0)

		slotsVacate(t, tm, "t-a")
		slotsWant(t, tm, "t-a", 0)
		slotsWant(t, tm, deploymentScope, 0)

		slotsVacate(t, tm, "t-never")
		if _, ok := slotsCount(t, tm, "t-never"); ok {
			t.Error("vacate created a row for a scope that never held a slot")
		}
	})
}

// TestOccupyDeploymentLimit checks that an occupation beyond the
// deployment-wide limit is refused as capacity exceeded and counts nothing.
func TestOccupyDeploymentLimit(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm := slotsManager(t, e)
		tm.tunables.MaxSandboxes = 2
		tm.tunables.TenantMaxSandboxes = 0
		for _, id := range []string{"t-a", "t-b"} {
			if err := slotsOccupy(tm, id); err != nil {
				t.Fatalf("occupy %s: %v", id, err)
			}
		}
		err := slotsOccupy(tm, "t-c")
		if !errors.Is(err, sandbox.ErrCapacityExceeded) {
			t.Fatalf("occupy at the deployment limit answered %v, want ErrCapacityExceeded", err)
		}
		slotsWant(t, tm, deploymentScope, 2)
		slotsWant(t, tm, "t-c", 0)
	})
}

// TestOccupyTenantLimit checks that an occupation beyond a tenant's limit is
// refused as quota exceeded without leaving the deployment slot taken, and that
// other tenants are unaffected.
func TestOccupyTenantLimit(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm := slotsManager(t, e)
		tm.tunables.MaxSandboxes = 10
		tm.tunables.TenantMaxSandboxes = 1
		if err := slotsOccupy(tm, "t-a"); err != nil {
			t.Fatalf("occupy: %v", err)
		}
		err := slotsOccupy(tm, "t-a")
		if !errors.Is(err, sandbox.ErrQuotaExceeded) {
			t.Fatalf("occupy at the tenant limit answered %v, want ErrQuotaExceeded", err)
		}
		// The deployment slot taken before the tenant check rolled back with the
		// transaction.
		slotsWant(t, tm, deploymentScope, 1)
		slotsWant(t, tm, "t-a", 1)
		if err = slotsOccupy(tm, "t-b"); err != nil {
			t.Fatalf("another tenant is refused: %v", err)
		}
		slotsWant(t, tm, deploymentScope, 2)
	})
}

// TestOccupyZeroLimitIsUnlimited checks that a limit of zero means no limit, at
// both the deployment and the tenant level.
func TestOccupyZeroLimitIsUnlimited(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm := slotsManager(t, e)
		tm.tunables.MaxSandboxes = 0
		tm.tunables.TenantMaxSandboxes = 0
		for range 5 {
			if err := slotsOccupy(tm, "t-a"); err != nil {
				t.Fatalf("occupy: %v", err)
			}
		}
		slotsWant(t, tm, deploymentScope, 5)
		slotsWant(t, tm, "t-a", 5)
	})
}

// TestOccupySettingErrorIsRuntimeUnavailable checks that a failure to read a
// limit setting is reported as runtime-unavailable wrapping the read error and
// takes no slot.
func TestOccupySettingErrorIsRuntimeUnavailable(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		boom := errors.New("settings store down")
		for name, set := range map[string]func(f *fakeTunables){
			"deployment": func(f *fakeTunables) { f.MaxSandboxesErr = boom },
			"tenant":     func(f *fakeTunables) { f.TenantMaxSandboxesErr = boom },
		} {
			t.Run(name, func(t *testing.T) {
				tm := slotsManager(t, e)
				set(tm.tunables)
				err := slotsOccupy(tm, "t-a")
				if !errors.Is(err, sandbox.ErrRuntimeUnavailable) || !errors.Is(err, boom) {
					t.Fatalf("occupy answered %v, want ErrRuntimeUnavailable wrapping the read error", err)
				}
				slotsWant(t, tm, deploymentScope, 0)
				slotsWant(t, tm, "t-a", 0)
			})
		}
	})
}

// TestOccupyLoweredLimitKeepsRunning checks that lowering a limit below the
// current count refuses new occupations but leaves the sandboxes already
// counted as running.
func TestOccupyLoweredLimitKeepsRunning(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm := slotsManager(t, e)
		tm.tunables.MaxSandboxes = 10
		tm.tunables.TenantMaxSandboxes = 10
		for range 3 {
			if err := slotsOccupy(tm, "t-a"); err != nil {
				t.Fatalf("occupy: %v", err)
			}
		}
		tm.tunables.MaxSandboxes = 1
		if err := slotsOccupy(tm, "t-a"); !errors.Is(err, sandbox.ErrCapacityExceeded) {
			t.Fatalf("occupy under a lowered deployment limit answered %v", err)
		}
		tm.tunables.MaxSandboxes = 10
		tm.tunables.TenantMaxSandboxes = 2
		if err := slotsOccupy(tm, "t-a"); !errors.Is(err, sandbox.ErrQuotaExceeded) {
			t.Fatalf("occupy under a lowered tenant limit answered %v", err)
		}
		slotsWant(t, tm, deploymentScope, 3)
		slotsWant(t, tm, "t-a", 3)
	})
}

// TestOccupyConcurrentNeverExceedsLimit checks that concurrent occupations
// across tenants never exceed the deployment limit, with exactly that many
// succeeding.
func TestOccupyConcurrentNeverExceedsLimit(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		const (
			limit   = 4
			workers = 12
		)
		tm := slotsManager(t, e)
		tm.tunables.MaxSandboxes = limit
		tm.tunables.TenantMaxSandboxes = 0
		tenants := []string{"t-a", "t-b"}
		errs := make(chan error, workers)
		start := make(chan struct{})
		var wg sync.WaitGroup
		for i := range workers {
			wg.Go(func() {
				<-start
				errs <- slotsOccupy(tm, tenants[i%len(tenants)])
			})
		}
		close(start)
		wg.Wait()
		close(errs)
		var won int
		for err := range errs {
			switch {
			case err == nil:
				won++
			case !errors.Is(err, sandbox.ErrCapacityExceeded):
				t.Errorf("a losing occupation answered %v, want ErrCapacityExceeded", err)
			}
		}
		if won != limit {
			t.Errorf("%d occupations won, want %d", won, limit)
		}
		slotsWant(t, tm, deploymentScope, limit)
		a, _ := slotsCount(t, tm, "t-a")
		b, _ := slotsCount(t, tm, "t-b")
		if a+b != limit {
			t.Errorf("tenant counts sum to %d, want %d", a+b, limit)
		}
	})
}

// TestOccupyCountedAcrossManagers checks that two managers on the same database
// share the slot counts, so the deployment limit holds across them.
func TestOccupyCountedAcrossManagers(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		first := slotsManager(t, e)
		first.tunables.MaxSandboxes = 2
		first.tunables.TenantMaxSandboxes = 0
		second := &testManager{m: &manager{db: first.m.db, tunables: first.tunables}}
		second.m.slots = newSlotKeeper(second.m)
		if err := slotsOccupy(first, "t-a"); err != nil {
			t.Fatalf("first manager: %v", err)
		}
		if err := slotsOccupy(second, "t-a"); err != nil {
			t.Fatalf("second manager: %v", err)
		}
		slotsWant(t, first, deploymentScope, 2)
		if err := slotsOccupy(second, "t-b"); !errors.Is(err, sandbox.ErrCapacityExceeded) {
			t.Fatalf("a third occupation across both managers answered %v", err)
		}
		if err := slotsOccupy(first, "t-b"); !errors.Is(err, sandbox.ErrCapacityExceeded) {
			t.Fatalf("a third occupation across both managers answered %v", err)
		}
	})
}
