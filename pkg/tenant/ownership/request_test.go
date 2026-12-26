package ownership_test

import (
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/notification"
	"github.com/vislake/speed/pkg/tenant"
	"github.com/vislake/speed/pkg/tenant/ownership"
)

// TestRequestTransferDoesNotChangeOwnership checks that a request records the
// pending row, notifies the target and changes no ownership.
func TestRequestTransferDoesNotChangeOwnership(t *testing.T) {
	withAssembly(t, func(t *testing.T, a *assembly) {
		owner := a.user(t, "alice")
		target := a.user(t, "bob")
		a.organization(t, "acme", "acme-org", owner)
		a.join(t, "acme", target)

		request, err := a.writer.RequestTransfer(t.Context(), "acme", target.ID.String(), "")
		if err != nil {
			t.Fatalf("requesting the transfer: %v", err)
		}
		if request.ID == "" || request.Status != tenant.TransferPending || request.From != owner.ID.String() ||
			request.To != target.ID.String() {
			t.Errorf("the request is %+v, want a pending request from %q to %q", request, owner.ID, target.ID)
		}
		if got := a.held(t, "acme").OwnerAccount; got != owner.ID.String() {
			t.Errorf("the owner changed to %q, want %q", got, owner.ID)
		}
		if bindings := a.bindingsOf(t, "acme", target); len(bindings) != 0 {
			t.Errorf("the request bound the target: %+v", bindings)
		}
		pending, found, err := a.writer.PendingTransfer(t.Context(), "acme")
		if err != nil || !found || pending.ID != request.ID {
			t.Fatalf("the pending read answered %+v found=%t err=%v, want the request", pending, found, err)
		}

		mine, err := a.target.PendingTransfersFor(t.Context(), target.ID.String())
		if err != nil || len(mine) != 1 || mine[0].ID != request.ID {
			t.Fatalf("the target's pending list is %+v err=%v, want the request", mine, err)
		}
		if others, err := a.target.PendingTransfersFor(t.Context(), owner.ID.String()); err != nil || len(others) != 0 {
			t.Errorf("the owner's pending list is %+v err=%v, want none", others, err)
		}

		dispatched := a.dispatcher.all()
		if len(dispatched) != 1 {
			t.Fatalf("the module dispatched %d notice(s), want one to the target", len(dispatched))
		}
		notice := dispatched[0]
		if notice.TypeKey != "tenant.owner.transfer_requested" ||
			notice.Recipient.Class != notificationRecipientUser || notice.Recipient.UserID != target.ID.String() {
			t.Errorf("the notice is %+v, want the request notice to the target", notice)
		}
		if notice.OccurrenceID != request.ID || notice.Params["request"] != request.ID {
			t.Errorf("the notice's occurrence is %+v, want the request identifier", notice)
		}
	})
}

const notificationRecipientUser = "user"

// A second request while one is pending is refused, and the pending one is not
// replaced.
func TestASecondRequestIsRefusedWhileOneIsPending(t *testing.T) {
	withAssembly(t, func(t *testing.T, a *assembly) {
		owner := a.user(t, "alice")
		target := a.user(t, "bob")
		third := a.user(t, "carol")
		a.organization(t, "acme", "acme-org", owner)
		a.join(t, "acme", target)
		a.join(t, "acme", third)

		first, err := a.writer.RequestTransfer(t.Context(), "acme", target.ID.String(), "")
		if err != nil {
			t.Fatalf("requesting the transfer: %v", err)
		}
		_, err = a.writer.RequestTransfer(t.Context(), "acme", third.ID.String(), "")
		if !errors.Is(err, tenant.ErrTransferAlreadyPending) {
			t.Fatalf("the second request gave %v, want ErrTransferAlreadyPending", err)
		}
		pending, found, err := a.writer.PendingTransfer(t.Context(), "acme")
		if err != nil || !found || pending.ID != first.ID || pending.To != target.ID.String() {
			t.Fatalf("the pending read answered %+v found=%t err=%v, want the first request unchanged", pending, found, err)
		}
	})
}

// TestConfirmTransferLandsTheTransfer checks the confirmed transfer's owner,
// bindings and previous-owner notice.
func TestConfirmTransferLandsTheTransfer(t *testing.T) {
	withAssembly(t, func(t *testing.T, a *assembly) {
		owner := a.user(t, "alice")
		target := a.user(t, "bob")
		a.organization(t, "acme", "acme-org", owner)
		a.join(t, "acme", target)
		a.dispatcher.reset()

		request, err := a.writer.RequestTransfer(t.Context(), "acme", target.ID.String(), "")
		if err != nil {
			t.Fatalf("requesting the transfer: %v", err)
		}
		if checkErr := a.target.ConfirmTransfer(t.Context(), request.ID, target.ID.String()); checkErr != nil {
			t.Fatalf("confirming the transfer: %v", checkErr)
		}

		if got := a.held(t, "acme").OwnerAccount; got != target.ID.String() {
			t.Errorf("the owner is %q, want %q", got, target.ID)
		}
		if bindings := a.bindingsOf(t, "acme", target); len(bindings) != 1 {
			t.Errorf("the target holds %+v, want tenant-admin", bindings)
		}
		if bindings := a.bindingsOf(t, "acme", owner); len(bindings) != 1 {
			t.Errorf("the previous owner holds %+v, want tenant-admin", bindings)
		}
		member, found, err := a.memberships.Membership(t.Context(), "acme", owner.ID)
		if err != nil || !found || !member.Active {
			t.Errorf("the previous owner's membership is %+v found=%t err=%v, want active", member, found, err)
		}
		dispatched := a.dispatcher.all()
		if len(dispatched) != 2 {
			t.Fatalf("the module dispatched %d notices, want the request and the result", len(dispatched))
		}
		result := dispatched[1]
		if result.TypeKey != "tenant.owner.transfer_confirmed" || result.Recipient.UserID != owner.ID.String() {
			t.Errorf("the result notice is %+v, want the confirmation to the previous owner", result)
		}
	})
}

// TestOnlyTheTargetActsOnARequest checks that another account gets
// ErrTransferNotTarget and a missing request ErrTransferNotFound.
func TestOnlyTheTargetActsOnARequest(t *testing.T) {
	withAssembly(t, func(t *testing.T, a *assembly) {
		owner := a.user(t, "alice")
		target := a.user(t, "bob")
		other := a.user(t, "carol")
		a.organization(t, "acme", "acme-org", owner)
		a.join(t, "acme", target)
		a.join(t, "acme", other)
		request, err := a.writer.RequestTransfer(t.Context(), "acme", target.ID.String(), "")
		if err != nil {
			t.Fatalf("requesting the transfer: %v", err)
		}

		if err := a.target.ConfirmTransfer(t.Context(), request.ID, other.ID.String()); !errors.Is(err, tenant.ErrTransferNotTarget) {
			t.Errorf("another account's confirmation gave %v, want ErrTransferNotTarget", err)
		}
		if err := a.target.DeclineTransfer(t.Context(), request.ID, other.ID.String()); !errors.Is(err, tenant.ErrTransferNotTarget) {
			t.Errorf("another account's decline gave %v, want ErrTransferNotTarget", err)
		}
		if _, err := a.target.TransferFor(t.Context(), "no-such-request", target.ID.String()); !errors.Is(err, tenant.ErrTransferNotFound) {
			t.Errorf("an unknown request gave %v, want ErrTransferNotFound", err)
		}
	})
}

// Declining leaves the owner unchanged and tells the requester.
func TestDeclineLeavesTheOwnerUnchanged(t *testing.T) {
	withAssembly(t, func(t *testing.T, a *assembly) {
		owner := a.user(t, "alice")
		target := a.user(t, "bob")
		a.organization(t, "acme", "acme-org", owner)
		a.join(t, "acme", target)
		request, err := a.writer.RequestTransfer(t.Context(), "acme", target.ID.String(), "")
		if err != nil {
			t.Fatalf("requesting the transfer: %v", err)
		}
		a.dispatcher.reset()

		if checkErr := a.target.DeclineTransfer(t.Context(), request.ID, target.ID.String()); checkErr != nil {
			t.Fatalf("declining the transfer: %v", checkErr)
		}
		if got := a.held(t, "acme").OwnerAccount; got != owner.ID.String() {
			t.Errorf("the owner changed to %q, want %q", got, owner.ID)
		}
		if bindings := a.bindingsOf(t, "acme", target); len(bindings) != 0 {
			t.Errorf("the decline bound the target: %+v", bindings)
		}
		pending, found, err := a.writer.PendingTransfer(t.Context(), "acme")
		if err != nil || found {
			t.Errorf("the pending read answered %+v found=%t err=%v, want none", pending, found, err)
		}
		stored, err := a.target.TransferFor(t.Context(), request.ID, target.ID.String())
		if err != nil || stored.Status != tenant.TransferDeclined {
			t.Errorf("the stored request is %+v err=%v, want declined", stored, err)
		}
		if err := a.target.ConfirmTransfer(t.Context(), request.ID, target.ID.String()); !errors.Is(err, tenant.ErrTransferNotPending) {
			t.Errorf("confirming a declined request gave %v, want ErrTransferNotPending", err)
		}
		dispatched := a.dispatcher.all()
		if len(dispatched) != 1 || dispatched[0].TypeKey != "tenant.owner.transfer_declined" ||
			dispatched[0].Recipient.UserID != owner.ID.String() {
			t.Errorf("the notices are %+v, want the decline notice to the requester", dispatched)
		}
	})
}

// The requester cancels a pending request; an account that is not the owner it
// observed is refused with ErrOwnerChanged.
func TestCancelRequiresTheCurrentOwner(t *testing.T) {
	withAssembly(t, func(t *testing.T, a *assembly) {
		owner := a.user(t, "alice")
		target := a.user(t, "bob")
		other := a.user(t, "carol")
		a.organization(t, "acme", "acme-org", owner)
		a.join(t, "acme", target)

		request, err := a.writer.RequestTransfer(t.Context(), "acme", target.ID.String(), "")
		if err != nil {
			t.Fatalf("requesting the transfer: %v", err)
		}
		if checkErr := a.writer.CancelTransfer(t.Context(), "acme", request.ID, other.ID.String()); !errors.Is(checkErr, tenant.ErrOwnerChanged) {
			t.Errorf("a non-owner's cancellation gave %v, want ErrOwnerChanged", checkErr)
		}
		if checkErr := a.writer.CancelTransfer(t.Context(), "acme", request.ID, owner.ID.String()); checkErr != nil {
			t.Fatalf("the owner's cancellation: %v", checkErr)
		}
		if got := a.held(t, "acme").OwnerAccount; got != owner.ID.String() {
			t.Errorf("the owner changed to %q, want %q", got, owner.ID)
		}
		stored, err := a.target.TransferFor(t.Context(), request.ID, target.ID.String())
		if err != nil || stored.Status != tenant.TransferCancelled {
			t.Errorf("the stored request is %+v err=%v, want cancelled", stored, err)
		}
		if err := a.writer.CancelTransfer(t.Context(), "acme", request.ID, owner.ID.String()); !errors.Is(err, tenant.ErrTransferNotPending) {
			t.Errorf("cancelling a resolved request gave %v, want ErrTransferNotPending", err)
		}
	})
}

// TestAnExpiredRequestCannotBeConfirmed checks that a request past its window is
// settled as expired and cannot be confirmed.
func TestAnExpiredRequestCannotBeConfirmed(t *testing.T) {
	withAssembly(t, func(t *testing.T, a *assembly) {
		owner := a.user(t, "alice")
		target := a.user(t, "bob")
		a.organization(t, "acme", "acme-org", owner)
		a.join(t, "acme", target)
		request, err := a.writer.RequestTransfer(t.Context(), "acme", target.ID.String(), "")
		if err != nil {
			t.Fatalf("requesting the transfer: %v", err)
		}
		if checkErr := a.handle.Table("tenant_owner_transfers").
			Where("id = ?", request.ID).
			Update("expires_at", time.Now().UTC().Add(-time.Minute)).Error; checkErr != nil {
			t.Fatalf("moving the request's window into the past: %v", checkErr)
		}

		if checkErr := a.target.ConfirmTransfer(t.Context(), request.ID, target.ID.String()); !errors.Is(checkErr, tenant.ErrTransferExpired) {
			t.Fatalf("confirming an expired request gave %v, want ErrTransferExpired", checkErr)
		}
		if got := a.held(t, "acme").OwnerAccount; got != owner.ID.String() {
			t.Errorf("the expired request changed the owner to %q, want %q", got, owner.ID)
		}
		pending, found, err := a.writer.PendingTransfer(t.Context(), "acme")
		if err != nil || found {
			t.Errorf("the pending read answered %+v found=%t err=%v, want none", pending, found, err)
		}
		stored, err := a.target.TransferFor(t.Context(), request.ID, target.ID.String())
		if err != nil || stored.Status != tenant.TransferExpired {
			t.Errorf("the stored request is %+v err=%v, want expired", stored, err)
		}
		if list, err := a.target.PendingTransfersFor(t.Context(), target.ID.String()); err != nil || len(list) != 0 {
			t.Errorf("the target's pending list is %+v err=%v, want none", list, err)
		}
	})
}

// TestConfirmAfterTheTargetLeftTheTenantIsRefused checks that the target must
// still be an active member when the transfer is written.
func TestConfirmAfterTheTargetLeftTheTenantIsRefused(t *testing.T) {
	withAssembly(t, func(t *testing.T, a *assembly) {
		owner := a.user(t, "alice")
		target := a.user(t, "bob")
		a.organization(t, "acme", "acme-org", owner)
		a.join(t, "acme", target)
		request, err := a.writer.RequestTransfer(t.Context(), "acme", target.ID.String(), "")
		if err != nil {
			t.Fatalf("requesting the transfer: %v", err)
		}
		if err := a.memberships.Remove(t.Context(), target.ID, "acme"); err != nil {
			t.Fatalf("removing the target's membership: %v", err)
		}

		if err := a.target.ConfirmTransfer(t.Context(), request.ID, target.ID.String()); !errors.Is(err, tenant.ErrOwnerNotMember) {
			t.Fatalf("confirming after the target left gave %v, want ErrOwnerNotMember", err)
		}
		if got := a.held(t, "acme").OwnerAccount; got != owner.ID.String() {
			t.Errorf("the owner changed to %q, want %q", got, owner.ID)
		}
	})
}

// TestConfirmAfterTheTargetWasSuspendedIsRefused checks that the receiving
// account must be active at confirmation.
func TestConfirmAfterTheTargetWasSuspendedIsRefused(t *testing.T) {
	withAssembly(t, func(t *testing.T, a *assembly) {
		owner := a.user(t, "alice")
		target := a.user(t, "bob")
		a.organization(t, "acme", "acme-org", owner)
		a.join(t, "acme", target)
		request, err := a.writer.RequestTransfer(t.Context(), "acme", target.ID.String(), "")
		if err != nil {
			t.Fatalf("requesting the transfer: %v", err)
		}
		if err := a.admin.SetStatus(t.Context(), target.ID, authn.StatusDisabled, authn.ReasonAdmin); err != nil {
			t.Fatalf("suspending the target: %v", err)
		}

		if err := a.target.ConfirmTransfer(t.Context(), request.ID, target.ID.String()); !errors.Is(err, tenant.ErrOwnerInactive) {
			t.Fatalf("confirming after the target was suspended gave %v, want ErrOwnerInactive", err)
		}
		if got := a.held(t, "acme").OwnerAccount; got != owner.ID.String() {
			t.Errorf("the owner changed to %q, want %q", got, owner.ID)
		}
	})
}

// TestDeleteCancelsThePendingRequest checks that a deleted organization cancels
// its pending request in the same transaction.
func TestDeleteCancelsThePendingRequest(t *testing.T) {
	withAssembly(t, func(t *testing.T, a *assembly) {
		owner := a.user(t, "alice")
		target := a.user(t, "bob")
		a.organization(t, "acme", "acme-org", owner)
		a.join(t, "acme", target)
		request, err := a.writer.RequestTransfer(t.Context(), "acme", target.ID.String(), "")
		if err != nil {
			t.Fatalf("requesting the transfer: %v", err)
		}
		if checkErr := a.writer.DeleteOrganization(t.Context(), "acme", ""); checkErr != nil {
			t.Fatalf("deleting the organization: %v", checkErr)
		}
		stored, err := a.target.TransferFor(t.Context(), request.ID, target.ID.String())
		if err != nil || stored.Status != tenant.TransferCancelled {
			t.Errorf("the stored request is %+v err=%v, want cancelled", stored, err)
		}
		if err := a.target.ConfirmTransfer(t.Context(), request.ID, target.ID.String()); !errors.Is(err, tenant.ErrTransferNotPending) {
			t.Errorf("confirming a cancelled request gave %v, want ErrTransferNotPending", err)
		}
	})
}

// A request for a tenant that has no owner is refused with ErrNoOwner; the
// platform's own tenant is the case that matters.
func TestRequestTransferRefusesATenantWithNoOwner(t *testing.T) {
	withAssembly(t, func(t *testing.T, a *assembly) {
		owner := a.user(t, "alice")
		target := a.user(t, "bob")
		if err := a.catalog.Create(t.Context(), tenant.Tenant{
			ID: "system", Name: "system", Status: tenant.StatusActive,
		}); err != nil {
			t.Fatalf("registering the system tenant: %v", err)
		}
		a.join(t, "system", target)
		a.join(t, "system", owner)

		_, err := a.writer.RequestTransfer(t.Context(), "system", target.ID.String(), "")
		if !errors.Is(err, tenant.ErrNoOwner) {
			t.Fatalf("requesting a transfer of an ownerless tenant gave %v, want ErrNoOwner", err)
		}
	})
}

func (a *assembly) namedUser(t *testing.T, username, displayName string) authn.Account {
	t.Helper()
	created := a.user(t, username)
	if displayName != username {
		if err := a.admin.SetDisplayName(t.Context(), created.ID, displayName); err != nil {
			t.Fatalf("setting the display name %q on %q: %v", displayName, username, err)
		}
		created.DisplayName = displayName
	}
	return created
}

func checkParamsDeclared(t *testing.T, notice notification.Dispatch) {
	t.Helper()
	for _, resource := range ownership.Module().Resources {
		spec, ok := resource.(notification.TypeSpec)
		if !ok || spec.Key != notice.TypeKey {
			continue
		}
		allowed := make(map[string]bool, len(spec.RecipientVisibleParams))
		for _, name := range spec.RecipientVisibleParams {
			allowed[name] = true
		}
		for name := range notice.Params {
			if !allowed[name] {
				t.Errorf("%s notice carries the undeclared parameter %q: %v", notice.TypeKey, name, notice.Params)
			}
		}
		return
	}
	t.Fatalf("the notice type %q is not declared", notice.TypeKey)
}

// TestTheTransferNoticesNameTheOrganizationAndThePeople checks that the request
// notice names the organization's display name and the owner, the confirmation
// and decline notices name the target member, and every parameter is declared.
func TestTheTransferNoticesNameTheOrganizationAndThePeople(t *testing.T) {
	withAssembly(t, func(t *testing.T, a *assembly) {
		owner := a.namedUser(t, "alice", "Alice Owner")
		target := a.namedUser(t, "bob", "Bob Member")
		a.organization(t, "acme", "acme-org", owner)
		a.join(t, "acme", target)
		if err := a.catalog.SetProfile(t.Context(), "acme", tenant.Profile{DisplayName: "Acme Studio"}); err != nil {
			t.Fatalf("setting the organization's display name: %v", err)
		}

		request, err := a.writer.RequestTransfer(t.Context(), "acme", target.ID.String(), "")
		if err != nil {
			t.Fatalf("requesting the transfer: %v", err)
		}
		notices := a.dispatcher.all()
		if len(notices) != 1 {
			t.Fatalf("the module dispatched %d notice(s), want the request notice", len(notices))
		}
		if notices[0].TypeKey != "tenant.owner.transfer_requested" ||
			notices[0].Params["organization"] != "Acme Studio" || notices[0].Params["owner"] != "Alice Owner" {
			t.Errorf("the request notice is %+v, want organization %q and owner %q",
				notices[0], "Acme Studio", "Alice Owner")
		}
		if notices[0].Params["tenant"] != "acme" {
			t.Errorf("the request notice's tenant param is %v, want the internal identifier", notices[0].Params["tenant"])
		}
		checkParamsDeclared(t, notices[0])

		a.dispatcher.reset()
		if declineErr := a.target.DeclineTransfer(t.Context(), request.ID, target.ID.String()); declineErr != nil {
			t.Fatalf("declining the transfer: %v", declineErr)
		}
		notices = a.dispatcher.all()
		if len(notices) != 1 || notices[0].TypeKey != "tenant.owner.transfer_declined" ||
			notices[0].Params["organization"] != "Acme Studio" || notices[0].Params["responder"] != "Bob Member" {
			t.Errorf("the decline notice is %+v, want organization %q and responder %q",
				notices, "Acme Studio", "Bob Member")
		}
		checkParamsDeclared(t, notices[0])

		a.dispatcher.reset()
		second, err := a.writer.RequestTransfer(t.Context(), "acme", target.ID.String(), "")
		if err != nil {
			t.Fatalf("requesting the second transfer: %v", err)
		}
		if confirmErr := a.target.ConfirmTransfer(t.Context(), second.ID, target.ID.String()); confirmErr != nil {
			t.Fatalf("confirming the transfer: %v", confirmErr)
		}
		notices = a.dispatcher.all()
		if len(notices) != 2 || notices[1].TypeKey != "tenant.owner.transfer_confirmed" ||
			notices[1].Params["organization"] != "Acme Studio" || notices[1].Params["responder"] != "Bob Member" {
			t.Errorf("the confirmation notice is %+v, want organization %q and responder %q",
				notices, "Acme Studio", "Bob Member")
		}
		checkParamsDeclared(t, notices[1])
	})
}

// TestTheTransferNoticeParamsFallBackToTheNameAndUsername checks that an empty
// organization display name falls back to the name and an empty person display
// name to the username.
func TestTheTransferNoticeParamsFallBackToTheNameAndUsername(t *testing.T) {
	withAssembly(t, func(t *testing.T, a *assembly) {
		owner := a.namedUser(t, "alice", "")
		target := a.namedUser(t, "bob", "")
		a.organization(t, "acme", "acme-org", owner)
		a.join(t, "acme", target)

		request, err := a.writer.RequestTransfer(t.Context(), "acme", target.ID.String(), "")
		if err != nil {
			t.Fatalf("requesting the transfer: %v", err)
		}
		notices := a.dispatcher.all()
		if len(notices) != 1 || notices[0].Params["organization"] != "acme-org" ||
			notices[0].Params["owner"] != "alice" {
			t.Errorf("the request notice is %+v, want organization %q and owner %q",
				notices, "acme-org", "alice")
		}

		a.dispatcher.reset()
		if confirmErr := a.target.ConfirmTransfer(t.Context(), request.ID, target.ID.String()); confirmErr != nil {
			t.Fatalf("confirming the transfer: %v", confirmErr)
		}
		notices = a.dispatcher.all()
		if len(notices) != 1 || notices[0].Params["organization"] != "acme-org" ||
			notices[0].Params["responder"] != "bob" {
			t.Errorf("the confirmation notice is %+v, want organization %q and responder %q",
				notices, "acme-org", "bob")
		}
	})
}

// TestTheTransferNoticeNamesAreEmptyWhenThePersonCannotBeResolved checks a
// static owner and a failed account read: the parameter is empty, the notice is
// still dispatched, and the failed read leaves one warning naming no account.
func TestTheTransferNoticeNamesAreEmptyWhenThePersonCannotBeResolved(t *testing.T) {
	t.Run("a static owner", func(t *testing.T) {
		withAssembly(t, func(t *testing.T, a *assembly) {
			owner := a.user(t, "alice")
			target := a.user(t, "bob")
			a.organization(t, "acme", "acme-org", owner)
			a.join(t, "acme", target)
			if err := a.catalog.SetOwner(t.Context(), "acme", "static.owner"); err != nil {
				t.Fatalf("setting the static owner: %v", err)
			}
			if _, err := a.writer.RequestTransfer(t.Context(), "acme", target.ID.String(), ""); err != nil {
				t.Fatalf("requesting the transfer: %v", err)
			}
			notices := a.dispatcher.all()
			if len(notices) != 1 {
				t.Fatalf("the module dispatched %d notice(s), want the request notice", len(notices))
			}
			if got := notices[0].Params["owner"]; got != "" {
				t.Errorf("the request notice's owner is %v, want an empty string for a static subject", got)
			}
		})
	})

	t.Run("a failed account read", func(t *testing.T) {
		withAssembly(t, func(t *testing.T, a *assembly) {
			owner := a.namedUser(t, "alice", "")
			target := a.namedUser(t, "bob", "Bob Member")
			a.organization(t, "acme", "acme-org", owner)
			a.join(t, "acme", target)
			if err := a.handle.Exec("ALTER TABLE authn_identifiers RENAME TO authn_identifiers_gone").Error; err != nil {
				t.Fatalf("making the identifier table unreadable: %v", err)
			}
			if _, err := a.writer.RequestTransfer(t.Context(), "acme", target.ID.String(), ""); err != nil {
				t.Fatalf("requesting the transfer: %v", err)
			}
			notices := a.dispatcher.all()
			if len(notices) != 1 {
				t.Fatalf("the module dispatched %d notice(s), want the request notice despite the failed read", len(notices))
			}
			if got := notices[0].Params["owner"]; got != "" {
				t.Errorf("the request notice's owner is %v, want an empty string after a failed read", got)
			}
			var warned []slog.Record
			for _, rec := range a.logs.atLevel(slog.LevelWarn) {
				if strings.Contains(rec.Message, "in a notice could not be read") {
					warned = append(warned, rec)
				}
			}
			if len(warned) != 1 {
				t.Fatalf("the failed account read wrote %d warning(s), want one", len(warned))
			}
			if got, _ := attr(warned[0], "type"); got != "tenant.owner.transfer_requested" {
				t.Errorf("the warning names type %q, want the notice's declared type", got)
			}
			warned[0].Attrs(func(attribute slog.Attr) bool {
				if strings.Contains(attribute.Value.String(), owner.ID.String()) ||
					strings.Contains(attribute.Value.String(), target.ID.String()) {
					t.Errorf("the warning's %q attribute carries an account identifier", attribute.Key)
				}
				return true
			})
		})
	})
}

func warnRecords(a *assembly, contains string) []slog.Record {
	var out []slog.Record
	for _, rec := range a.logs.atLevel(slog.LevelWarn) {
		if strings.Contains(rec.Message, contains) {
			out = append(out, rec)
		}
	}
	return out
}

func rejectIdentifiersInWarn(t *testing.T, rec slog.Record, ids ...authn.AccountID) {
	t.Helper()
	for _, id := range ids {
		if strings.Contains(rec.Message, id.String()) {
			t.Errorf("the warning's message carries the account identifier %q", id)
		}
		rec.Attrs(func(attribute slog.Attr) bool {
			if strings.Contains(attribute.Value.String(), id.String()) {
				t.Errorf("the warning's %q attribute carries the account identifier %q", attribute.Key, id)
			}
			return true
		})
	}
}

// TestTheDeclineNoticeLeavesTheOrganizationAndResponderOutWhenAReadFails checks
// the decline path's two failed reads: the roster and the responder's account.
func TestTheDeclineNoticeLeavesTheOrganizationAndResponderOutWhenAReadFails(t *testing.T) {
	t.Run("the roster read fails", func(t *testing.T) {
		withAssembly(t, func(t *testing.T, a *assembly) {
			checkDeclineWithUnreadableRoster(t, a, nil)
		})
	})

	t.Run("the roster read fails beside an unrelated warning", func(t *testing.T) {
		withAssembly(t, func(t *testing.T, a *assembly) {
			checkDeclineWithUnreadableRoster(t, a, func(a *assembly) {
				slog.New(a.logs).Warn("pkg/db: a statement crossed the slow-statement threshold",
					"table", "tenants")
			})
			if got := warnRecords(a, "slow-statement threshold"); len(got) != 1 {
				t.Fatalf("the unrelated warning reached the logger %d time(s), want one", len(got))
			}
		})
	})

	t.Run("the responder's account read fails", func(t *testing.T) {
		withAssembly(t, func(t *testing.T, a *assembly) {
			owner := a.namedUser(t, "alice", "Alice Owner")
			target := a.namedUser(t, "bob", "Bob Member")
			a.organization(t, "acme", "acme-org", owner)
			a.join(t, "acme", target)
			request := receiveOnDeclineUnready(t, a, target)
			if err := a.handle.Exec("ALTER TABLE authn_accounts RENAME TO authn_accounts_gone").Error; err != nil {
				t.Fatalf("making the account table unreadable: %v", err)
			}
			if err := a.target.DeclineTransfer(t.Context(), request.ID, target.ID.String()); err != nil {
				t.Fatalf("declining the transfer: %v", err)
			}
			notices := a.dispatcher.all()
			if len(notices) != 1 || notices[0].TypeKey != "tenant.owner.transfer_declined" ||
				notices[0].Params["organization"] != "acme-org" || notices[0].Params["responder"] != "" {
				t.Errorf("the decline notice is %+v, want organization %q and an empty responder",
					notices, "acme-org")
			}
			warns := warnRecords(a, "account named in a notice could not be read")
			if len(warns) != 1 {
				t.Fatalf("the failed account read wrote %d matching warning(s), want exactly one", len(warns))
			}
			rejectIdentifiersInWarn(t, warns[0], owner.ID, target.ID)
		})
	})
}

func checkDeclineWithUnreadableRoster(t *testing.T, a *assembly, writeNoise func(*assembly)) {
	t.Helper()
	owner := a.namedUser(t, "alice", "Alice Owner")
	target := a.namedUser(t, "bob", "Bob Member")
	a.organization(t, "acme", "acme-org", owner)
	a.join(t, "acme", target)
	request := receiveOnDeclineUnready(t, a, target)
	if writeNoise != nil {
		writeNoise(a)
	}
	if err := a.handle.Exec("ALTER TABLE tenants RENAME TO tenants_gone").Error; err != nil {
		t.Fatalf("making the roster table unreadable: %v", err)
	}
	if err := a.target.DeclineTransfer(t.Context(), request.ID, target.ID.String()); err != nil {
		t.Fatalf("declining the transfer: %v", err)
	}
	notices := a.dispatcher.all()
	if len(notices) != 1 || notices[0].TypeKey != "tenant.owner.transfer_declined" ||
		notices[0].Params["organization"] != "" {
		t.Errorf("the decline notice is %+v, want one notice with an empty organization", notices)
	}
	warns := warnRecords(a, "organization could not be read for a notice")
	if len(warns) != 1 {
		t.Fatalf("the failed roster read wrote %d warning(s), want exactly one", len(warns))
	}
	rejectIdentifiersInWarn(t, warns[0], owner.ID, target.ID)
}

// receiveOnDeclineUnready requests the transfer and leaves the decline to the
// case, which breaks a seam first.
func receiveOnDeclineUnready(t *testing.T, a *assembly, target authn.Account) tenant.TransferRequest {
	t.Helper()
	request, err := a.writer.RequestTransfer(t.Context(), "acme", target.ID.String(), "")
	if err != nil {
		t.Fatalf("requesting the transfer: %v", err)
	}
	a.dispatcher.reset()
	return request
}
