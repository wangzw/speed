package sms

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/db"
	"github.com/vislake/speed/pkg/sms/budget"
)

// TestSendVerifyAndVoidWorkOnEveryDialect checks that send, verify and void work on every dialect.
func TestSendVerifyAndVoidWorkOnEveryDialect(t *testing.T) {
	forEachDialect(t, func(t *testing.T, database db.Database, _ string) {
		r := newRig(t, database, newSender())
		r.allow()
		id, code := r.sentCode()
		if err := r.p.Verify(context.Background(), id, code); err != nil {
			t.Fatalf("Verify with the right code: %v", err)
		}
		if err := r.p.Verify(context.Background(), id, code); !errors.Is(err, authn.ErrInvalidCredentials) {
			t.Fatalf("the replay returned %v, want ErrInvalidCredentials", err)
		}
	})
}

// TestTheDeploymentBudgetCountsOnlyRealRowsOnEveryDialect checks that the deployment budget counts only real rows on every dialect.
func TestTheDeploymentBudgetCountsOnlyRealRowsOnEveryDialect(t *testing.T) {
	forEachDialect(t, func(t *testing.T, database db.Database, _ string) {
		r := newRig(t, database, newSender())
		r.allow()
		r.liftBudgets()
		r.store.set(resendIntervalPath, 30*time.Second)
		r.store.set(globalLoginPath, 1)

		if _, err := r.p.Send(context.Background(), authn.SendCode{
			Purpose: authn.SMSPurposeLogin, Phone: phone, Deliver: false,
		}); err != nil {
			t.Fatalf("the suppressed send: %v", err)
		}
		r.clock.advance(31 * time.Second)
		if _, err := r.p.Send(context.Background(), authn.SendCode{
			Purpose: authn.SMSPurposeLogin, Phone: "+8613800138001", Deliver: true,
		}); err != nil {
			t.Fatalf("the first real send returned %v, want success: the suppressed row spent the global budget", err)
		}
		r.clock.advance(31 * time.Second)
		if _, err := r.p.Send(context.Background(), authn.SendCode{
			Purpose: authn.SMSPurposeLogin, Phone: "+8613800138002", Deliver: true,
		}); !errors.Is(err, authn.ErrThrottled) {
			t.Fatalf("the second real send returned %v, want ErrThrottled: the first real send did not spend the budget", err)
		}
	})
}

const windowZoneChild = "SPEED_AUTHN_SMS_WINDOW_ZONE_CHILD"

// TestTheWindowCountingHoldsInAnotherLocalZone checks that window counting holds in another local zone.
// The zone comes from TZ in a child process that reruns the case: assigning time.Local here would race with
// the timers still running in this process.
func TestTheWindowCountingHoldsInAnotherLocalZone(t *testing.T) {
	if os.Getenv(windowZoneChild) == "" {
		rerunInAnotherLocalZone(t)
		return
	}
	if _, offset := time.Date(2026, time.January, 1, 12, 0, 0, 0, time.Local).Zone(); offset != -5*60*60 {
		t.Fatalf("the child's local zone is %d seconds from UTC in January, want -18000 (America/New_York)", offset)
	}

	r := newRig(t, openSQLite(t), newSender())
	r.allow()
	r.liftBudgets()
	r.store.set(resendIntervalPath, 30*time.Second)

	phoneMac := r.database.BlindIndex(phone)
	if _, sendErr := r.sendLogin(); sendErr != nil {
		t.Fatalf("Send: %v", sendErr)
	}
	window := func() int64 {
		return r.ledgerCount(budget.Query{
			Channel:           budget.ChannelAuthn,
			Dimension:         budget.DimensionDestination,
			Value:             phoneMac,
			Since:             r.clock.read().Add(-time.Hour),
			IncludeSuppressed: true,
		})
	}
	if n := window(); n != 1 {
		t.Errorf("a send made in another local zone counts as %d rows within the hour, want 1", n)
	}
	r.clock.advance(2 * time.Hour)
	if n := window(); n != 0 {
		t.Errorf("a row two hours old counts as %d rows within the hour, want 0", n)
	}
}

func rerunInAnotherLocalZone(t *testing.T) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("locating the test binary: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), coretest.Scale(time.Minute))
	defer cancel()
	child := exec.CommandContext(ctx, exe, "-test.run=^"+t.Name()+"$", "-test.count=1", "-test.v")
	child.Env = append(os.Environ(), "TZ=America/New_York", windowZoneChild+"=1")
	out, err := child.CombinedOutput()
	if err != nil {
		t.Fatalf("the case failed in a process whose local zone is America/New_York: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "--- PASS: "+t.Name()) {
		t.Fatalf("the child process did not run the case:\n%s", out)
	}
}

// TestTheBudgetComparesAcrossZones checks that the budget compares across zones.
func TestTheBudgetComparesAcrossZones(t *testing.T) {
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatalf("loading the zone: %v", err)
	}
	forEachDialect(t, func(t *testing.T, database db.Database, _ string) {
		r := newRig(t, database, newSender())
		r.allow()
		r.setClock(base.In(ny))
		r.store.set(resendIntervalPath, 60*time.Second)

		if _, err := r.sendLogin(); err != nil {
			t.Fatalf("the first Send: %v", err)
		}
		r.clock.advance(30 * time.Second)
		if _, err := r.sendLogin(); !errors.Is(err, authn.ErrThrottled) {
			t.Fatalf("a resend in another zone returned %v, want ErrThrottled", err)
		}
		r.clock.advance(31 * time.Second)
		if _, err := r.sendLogin(); err != nil {
			t.Fatalf("a send after the interval returned %v, want success", err)
		}
	})
}
