package sso

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/clock/clocktest"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/core/coretest"
)

func waitForSSOClock(what string, cond func() bool) error {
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

// TestTheSSOModuleTakesItsTimeFromTheClock checks that the SSO module built by
// the registry reads its times and sweep intervals from the supplied clock.
func TestTheSSOModuleTakesItsTimeFromTheClock(t *testing.T) {
	start := time.Date(2027, time.May, 6, 7, 8, 9, 0, time.UTC)
	manual := clocktest.New(start)
	err := (assembly{migrate: true, clock: manual}).drive(t, func(_ context.Context, reg *core.Registry) error {
		delivered, err := core.Resolve[authn.SSOProviders](reg)
		if err != nil {
			return err
		}
		p, _ := delivered.(*product)
		if p == nil {
			return fmt.Errorf("the delivered instance is not the SSO product")
		}
		if err := waitForSSOClock("the assertion sweep timer on the manual clock", func() bool {
			at, ok := manual.NextDeadline()
			return ok && at.Equal(start.Add(assertionsEvery))
		}); err != nil {
			return err
		}
		if got := p.clock.Now(); !got.Equal(start) {
			return fmt.Errorf("the product reads %v, want the manual clock's %v", got, start)
		}

		expired := start.Add(-time.Minute)
		if err := p.register.handle.Exec("INSERT INTO "+assertionTable+
			" (idp_id, assertion_id, not_on_or_after, seen_at) VALUES (?, ?, ?, ?)",
			"idp-1", "expired", expired, expired).Error; err != nil {
			return fmt.Errorf("seeding an expired assertion row: %w", err)
		}
		staleClaim := start.Add(-unverifiedClaimRetention - time.Hour)
		if err := p.register.handle.Exec("INSERT INTO "+domainTable+
			" (domain, idp_id, tenant_id, verify_token, verified_at, created_at) VALUES (?, ?, ?, ?, NULL, ?)",
			"stale.example.com", "idp-claims", "tenant-a", "t", staleClaim).Error; err != nil {
			return fmt.Errorf("seeding a stale unverified claim: %w", err)
		}
		claimCount := func() int64 {
			var n int64
			if err := p.register.handle.Table(domainTable).Where("domain = ?", "stale.example.com").Count(&n).Error; err != nil {
				return -1
			}
			return n
		}
		manual.Advance(assertionsEvery)
		if err := waitForSSOClock("the assertion sweep to delete the expired row", func() bool {
			var n int64
			if err := p.register.handle.Table(assertionTable).Where("assertion_id = ?", "expired").Count(&n).Error; err != nil {
				return false
			}
			return n == 0
		}); err != nil {
			return err
		}
		if got := claimCount(); got != 1 {
			return fmt.Errorf("the claims sweep ran before the clock reached its hour: %d claims, want 1", got)
		}
		manual.Advance(claimsEvery - assertionsEvery)
		return waitForSSOClock("the claims sweep to delete the stale unverified claim", func() bool {
			return claimCount() == 0
		})
	})
	if err != nil {
		t.Fatalf("the SSO clock case failed: %v", err)
	}
}
