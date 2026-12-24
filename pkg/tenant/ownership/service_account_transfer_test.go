package ownership_test

import (
	"errors"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/tenant"
)

func TestTransferOwnerRefusesAServiceAccountTarget(t *testing.T) {
	withAssembly(t, func(t *testing.T, a *assembly) {
		owner := a.user(t, "alice")
		a.organization(t, "acme", "acme-org", owner)
		active := a.serviceAccount(t, "svc-active", "acme", authn.StatusActive)
		disabled := a.serviceAccount(t, "svc-disabled", "acme", authn.StatusDisabled)
		a.dispatcher.reset()

		for name, target := range map[string]authn.AccountID{"active": active, "disabled": disabled} {
			_, err := a.writer.RequestTransfer(t.Context(), "acme", target.String(), "")
			if !errors.Is(err, tenant.ErrOwnerNotUser) {
				t.Errorf("a transfer to the %s service account gave %v, want ErrOwnerNotUser", name, err)
			}
			if errors.Is(err, tenant.ErrOwnerInactive) {
				t.Errorf("a transfer to the %s service account is also ErrOwnerInactive, want the kind refusal alone", name)
			}
		}
		if got := a.held(t, "acme").OwnerAccount; got != owner.ID.String() {
			t.Errorf("the owner changed to %q, want %q", got, owner.ID)
		}
		if n := a.count(t, "tenant_owner_transfers", "tenant_id = ?", "acme"); n != 0 {
			t.Errorf("the refusals wrote %d transfer request row(s), want none", n)
		}
		if notices := a.dispatcher.all(); len(notices) != 0 {
			t.Errorf("the refusals sent %d notice(s), want none", len(notices))
		}
		for _, target := range []authn.AccountID{active, disabled} {
			if bindings := a.bindingsOf(t, "acme", authn.Account{ID: target}); len(bindings) != 0 {
				t.Errorf("the refused target %s holds bindings %+v, want none", target, bindings)
			}
		}
	})
}

func TestConfirmTransferRefusesAServiceAccountTarget(t *testing.T) {
	withAssembly(t, func(t *testing.T, a *assembly) {
		owner := a.user(t, "alice")
		a.organization(t, "acme", "acme-org", owner)
		target := a.serviceAccount(t, "svc-target", "acme", authn.StatusActive)
		now := time.Now().UTC()
		const requestID = "request-svc-target"
		if err := a.handle.Exec(
			"INSERT INTO tenant_owner_transfers (id, tenant_id, from_account, to_account, status, requested_at, expires_at) "+
				"VALUES (?, ?, ?, ?, 0, ?, ?)",
			requestID, "acme", owner.ID.String(), target.String(), now, now.Add(time.Hour)).Error; err != nil {
			t.Fatalf("inserting the pending request: %v", err)
		}
		a.dispatcher.reset()

		err := a.target.ConfirmTransfer(t.Context(), requestID, target.String())
		if !errors.Is(err, tenant.ErrOwnerNotUser) {
			t.Fatalf("confirming a transfer to a service account gave %v, want ErrOwnerNotUser", err)
		}
		if got := a.held(t, "acme").OwnerAccount; got != owner.ID.String() {
			t.Errorf("the owner changed to %q, want %q", got, owner.ID)
		}
		if n := a.count(t, "tenant_owner_transfers", "id = ? AND status = 0 AND resolved_at IS NULL", requestID); n != 1 {
			t.Errorf("the request is no longer pending after the refusal (%d pending row(s)), want it pending", n)
		}
		if bindings := a.bindingsOf(t, "acme", authn.Account{ID: target}); len(bindings) != 0 {
			t.Errorf("the refused target holds bindings %+v, want none", bindings)
		}
		if notices := a.dispatcher.all(); len(notices) != 0 {
			t.Errorf("the refused confirmation sent %d notice(s), want none", len(notices))
		}
	})
}
