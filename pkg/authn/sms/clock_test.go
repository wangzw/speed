package sms

import (
	"context"
	"fmt"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/clock/clocktest"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/core/coretest"
)

func waitForSMSClock(what string, cond func() bool) error {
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

// TestTheSMSModuleTakesItsTimeFromTheClock checks that the SMS module built by
// the registry reads its times and sweep interval from the supplied clock.
func TestTheSMSModuleTakesItsTimeFromTheClock(t *testing.T) {
	start := time.Date(2027, time.May, 6, 7, 8, 9, 0, time.UTC)
	manual := clocktest.New(start)
	expires := start.Add(-sweepAfter + 5*time.Minute)
	err := (assembly{
		migrate:  true,
		registry: newRegistry(),
		sender:   newSender(),
		clock:    manual,
		seed: func(t *testing.T, handle *gorm.DB) {
			t.Helper()
			if err := handle.Exec("INSERT INTO "+challengeTable+
				" (id, purpose, phone_mac, account_id, suppressed, code_mac, attempts, max_attempts, created_at, expires_at, consumed_at) "+
				"VALUES (?, ?, ?, NULL, ?, ?, ?, ?, ?, ?, NULL)",
				"sweep-1", purposeLogin, "m", false, "mac", 0, 5, expires.Add(-5*time.Minute), expires).Error; err != nil {
				t.Fatalf("seeding a challenge row: %v", err)
			}
		},
	}).drive(t, func(_ context.Context, reg *core.Registry) error {
		delivered, err := core.Resolve[authn.SMSCodes](reg)
		if err != nil {
			return err
		}
		p, _ := delivered.(*product)
		if p == nil {
			return fmt.Errorf("the delivered instance is not the SMS product")
		}
		if err := waitForSMSClock("the sweep timer on the manual clock", func() bool {
			at, ok := manual.NextDeadline()
			return ok && at.Equal(start.Add(sweepInterval))
		}); err != nil {
			return err
		}
		if got := p.clock.Now(); !got.Equal(start) {
			return fmt.Errorf("the product reads %v, want the manual clock's %v", got, start)
		}
		manual.Advance(sweepInterval - time.Nanosecond)
		if at, ok := manual.NextDeadline(); !ok || !at.Equal(start.Add(sweepInterval)) {
			return fmt.Errorf("the sweep deadline moved before the interval passed: %v (present %v)", at, ok)
		}
		manual.Advance(time.Nanosecond)
		if err := waitForSMSClock("the sweep timer to re-arm for the next interval", func() bool {
			at, ok := manual.NextDeadline()
			return ok && at.Equal(start.Add(2*sweepInterval))
		}); err != nil {
			return err
		}
		return waitForSMSClock("the sweep to delete the expired challenge", func() bool {
			var n int64
			if err := p.handle.Table(challengeTable).Where("id = ?", "sweep-1").Count(&n).Error; err != nil {
				return false
			}
			return n == 0
		})
	})
	if err != nil {
		t.Fatalf("the SMS clock case failed: %v", err)
	}
}
