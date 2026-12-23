package ownership_test

import (
	"slices"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/clock"
	"github.com/vislake/speed/pkg/clock/clocktest"
	"github.com/vislake/speed/pkg/core"
	i18naccount "github.com/vislake/speed/pkg/i18n/account"
	i18ncatalog "github.com/vislake/speed/pkg/i18n/catalog"
	"github.com/vislake/speed/pkg/tenant"
	"github.com/vislake/speed/pkg/tenant/ownership"
)

// TestModuleDeclaresTheOptionalClock pins the optional clock requirement of the module descriptor.
func TestModuleDeclaresTheOptionalClock(t *testing.T) {
	want := core.Requirement{Token: (*clock.Clock)(nil), Optional: true}
	if !slices.Contains(ownership.Module().Requires, want) {
		t.Fatalf("the module requires %+v, want the optional clock requirement %+v", ownership.Module().Requires, want)
	}
}

func withAssemblyClock(t *testing.T, manual *clocktest.Manual, body func(t *testing.T, a *assembly)) {
	t.Helper()
	withI18n(t, []core.Module{i18ncatalog.Module(), i18naccount.Module()}, testDefaultLocale, body,
		standIn("stand-in.clock", manual, (*clock.Clock)(nil)))
}

const transferWindow = 7 * 24 * time.Hour

// TestATransferSettlesAsExpiredOnTheModuleClock checks that a transfer request
// carries the injected clock's times and settles as expired only once the clock
// passes its expiry.
func TestATransferSettlesAsExpiredOnTheModuleClock(t *testing.T) {
	manual := clocktest.New(time.Date(2031, time.April, 5, 12, 0, 0, 0, time.UTC))
	withAssemblyClock(t, manual, func(t *testing.T, a *assembly) {
		owner := a.user(t, "alice")
		target := a.user(t, "bob")
		a.organization(t, "acme", "acme-org", owner)
		a.join(t, "acme", target)

		request, err := a.writer.RequestTransfer(t.Context(), "acme", target.ID.String(), "")
		if err != nil {
			t.Fatalf("requesting the transfer: %v", err)
		}
		want := manual.Now().UTC()
		if !request.RequestedAt.Equal(want) {
			t.Errorf("the request time is %v, want the manual clock's %v", request.RequestedAt, want)
		}
		if !request.ExpiresAt.Equal(want.Add(transferWindow)) {
			t.Errorf("the expiry is %v, want %v", request.ExpiresAt, want.Add(transferWindow))
		}

		manual.Advance(transferWindow - time.Second)
		if pending, found, readErr := a.writer.PendingTransfer(t.Context(), "acme"); readErr != nil || !found || pending.ID != request.ID {
			t.Fatalf("before the expiry the pending read answered %+v found=%t err=%v, want the request", pending, found, readErr)
		}

		manual.Advance(time.Second)
		if pending, found, readErr := a.writer.PendingTransfer(t.Context(), "acme"); readErr != nil || found {
			t.Errorf("at the expiry the pending read answered %+v found=%t err=%v, want none", pending, found, readErr)
		}
		stored, err := a.target.TransferFor(t.Context(), request.ID, target.ID.String())
		if err != nil {
			t.Fatalf("reading the settled request: %v", err)
		}
		if stored.Status != tenant.TransferExpired {
			t.Errorf("the stored request is %s, want %s", stored.Status, tenant.TransferExpired)
		}
		if stored.ResolvedAt == nil || !stored.ResolvedAt.Equal(manual.Now().UTC()) {
			t.Errorf("the resolution time is %v, want the manual clock's %v", stored.ResolvedAt, manual.Now().UTC())
		}
	})
}
