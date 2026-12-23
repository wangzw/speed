package admission

import (
	"context"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/authn/authntest"
	pkgclock "github.com/vislake/speed/pkg/clock"
	"github.com/vislake/speed/pkg/clock/clocktest"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/settings"
	"github.com/vislake/speed/pkg/tenant"
)

// TestTheDecisionCacheExpiresOnTheModuleClock checks that an admission decision
// stays cached until the injected clock passes check-ttl and is re-read after.
func TestTheDecisionCacheExpiresOnTheModuleClock(t *testing.T) {
	const ttl = 10 * time.Second
	manual := clocktest.New(time.Date(2031, time.March, 4, 5, 6, 7, 0, time.UTC))
	members := newMemberStub()
	members.add(alice, acme)
	store := newSettingsStub()
	store.set(settings.Global(), checkTTLKey, ttl)
	f := fixture{
		memberships: members,
		supplied: []supply{
			{"stand-in.clock", (*pkgclock.Clock)(nil), manual},
			{"stand-in.settings", (*settings.Store)(nil), store},
		},
	}
	var admissionLayer *layer
	err := f.drive(t, core.StageInit, func(_ context.Context, reg *core.Registry) error {
		anchor, err := core.Resolve[tenant.Admission](reg)
		if err != nil {
			return err
		}
		admissionLayer, _ = anchor.(*layer)
		return nil
	})
	if err != nil {
		t.Fatalf("the drive failed: %v", err)
	}
	if admissionLayer == nil {
		t.Fatal("the drive delivered no admission layer")
	}
	ctx := inTenant(authntest.Context(t, context.Background(), authntest.WithAccount(alice)), acme)

	serve := func() {
		t.Helper()
		if got := serveThrough(t, admissionLayer.middlewareFor("public").Handler, ctx); !got.reached() {
			t.Fatalf("the request was not admitted: status %d, body %q", got.status, got.body)
		}
	}
	sawReads := func(want int) {
		t.Helper()
		if isMember, _ := members.reads(); isMember != want {
			t.Fatalf("the membership was read %d time(s), want %d", isMember, want)
		}
	}

	serve()
	sawReads(1)
	serve()
	sawReads(1)
	manual.Advance(ttl - time.Second)
	serve()
	sawReads(1)
	manual.Advance(time.Second)
	serve()
	sawReads(2)
}
