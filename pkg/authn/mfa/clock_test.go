package mfa

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/clock/clocktest"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/core/coretest"
)

func waitForMFAClock(what string, cond func() bool) error {
	stop := time.NewTimer(coretest.Scale(5 * time.Second))
	defer stop.Stop()
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	for {
		if cond() {
			return nil
		}
		select {
		case <-stop.C:
			return fmt.Errorf("timed out waiting for %s", what)
		case <-tick.C:
		}
	}
}

// TestTheMFAModuleTakesItsTimeFromTheClock checks that the multi-factor module
// built by the registry reads its sweep interval and times from the supplied
// clock.
func TestTheMFAModuleTakesItsTimeFromTheClock(t *testing.T) {
	start := time.Date(2027, time.May, 6, 7, 8, 9, 0, time.UTC)
	manual := clocktest.New(start)
	factor := newFactor(authn.FactorTOTP)
	var cleaned atomic.Int32
	factor.removeFn = func(context.Context, authn.AccountID, authn.FactorRecord) error {
		cleaned.Add(1)
		return nil
	}
	seed := func(t *testing.T, handle *gorm.DB, id string) {
		t.Helper()
		created := start.Add(-2 * time.Hour)
		if err := handle.Exec("INSERT INTO authn_factors "+
			"(id, account_id, kind, label, status, created_at, activated_at) VALUES (?, ?, ?, '', ?, ?, NULL)",
			id, string(acct), string(authn.FactorTOTP), int(authn.FactorPending), created).Error; err != nil {
			t.Fatalf("seeding a pending factor row: %v", err)
		}
	}

	err := (assembly{
		migrate: true,
		factors: []authn.Factor{factor},
		clock:   manual,
		seed: func(t *testing.T, handle *gorm.DB) {
			seed(t, handle, "initial-1")
		},
	}).drive(t, func(_ context.Context, reg *core.Registry) error {
		delivered, err := core.Resolve[authn.MFA](reg)
		if err != nil {
			return err
		}
		p, _ := delivered.(*product)
		if p == nil {
			return fmt.Errorf("the delivered instance is not the multi-factor product")
		}
		if err := waitForMFAClock("the initial sweep to clean its row", func() bool {
			return cleaned.Load() >= 1
		}); err != nil {
			return err
		}
		if err := waitForMFAClock("the sweep timer on the manual clock", func() bool {
			at, ok := manual.NextDeadline()
			return ok && at.Equal(start.Add(sweepInterval))
		}); err != nil {
			return err
		}
		if got := p.clock.Now(); !got.Equal(start) {
			return fmt.Errorf("the product reads %v, want the manual clock's %v", got, start)
		}

		before := cleaned.Load()
		seed(t, p.register.handle, "pending-1")
		manual.Advance(sweepInterval - time.Nanosecond)
		if at, ok := manual.NextDeadline(); !ok || !at.Equal(start.Add(sweepInterval)) {
			return fmt.Errorf("the sweep deadline moved before the interval passed: %v (present %v)", at, ok)
		}
		if got := cleaned.Load(); got != before {
			return fmt.Errorf("the sweep ran %d time(s) before the interval passed, want it to wait", got-before)
		}
		manual.Advance(time.Nanosecond)
		return waitForMFAClock("the sweep to clean the pending factor after the interval", func() bool {
			return cleaned.Load() > before
		})
	})
	if err != nil {
		t.Fatalf("the multi-factor clock case failed: %v", err)
	}
}
