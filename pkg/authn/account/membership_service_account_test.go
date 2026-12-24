package account

import (
	"context"
	"errors"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/authn"
)

func membershipRowOf(t *testing.T, h *harness, id authn.AccountID, tenant string) membershipRow {
	t.Helper()
	var row membershipRow
	if err := h.handle.Where("tenant_id = ? AND account_id = ?", tenant, id.String()).Take(&row).Error; err != nil {
		t.Fatalf("reading the membership row: %v", err)
	}
	return row
}

func membershipRowUnchanged(t *testing.T, before, after membershipRow) {
	t.Helper()
	if before.Status != after.Status || before.Source != after.Source || before.SSOExempt != after.SSOExempt ||
		!before.UpdatedAt.Equal(after.UpdatedAt) {
		t.Errorf("the membership row changed from %+v to %+v, want it unchanged", before, after)
	}
}

func TestMembershipWritersRefuseAServiceAccount(t *testing.T) {
	forEachDialect(t, func(t *testing.T, h *harness) {
		ctx := context.Background()
		id := h.serviceMember("robot", "acme")
		before := membershipRowOf(t, h, id, "acme")
		m := authn.Membership{Account: id, Tenant: "acme", Active: false, Source: "invite"}

		calls := []struct {
			name string
			call func() error
		}{
			{"Put", func() error { return h.p.Put(ctx, m) }},
			{"PutJoining", func() error {
				_, err := h.p.PutJoining(ctx, authn.Membership{Account: id, Tenant: "acme", Active: true, Source: "invite"}, false)
				return err
			}},
			{"Remove", func() error { return h.p.Remove(ctx, id, "acme") }},
			{"PutMembershipTx", func() error {
				return h.handle.Transaction(func(tx *gorm.DB) error {
					_, err := h.p.PutMembershipTx(ctx, tx, m)
					return err
				})
			}},
			{"PutJoiningTx", func() error {
				return h.handle.Transaction(func(tx *gorm.DB) error {
					_, _, err := h.p.PutJoiningTx(ctx, tx,
						authn.Membership{Account: id, Tenant: "acme", Active: true, Source: "invite"}, false)
					return err
				})
			}},
			{"RemoveMembershipTx", func() error {
				return h.handle.Transaction(func(tx *gorm.DB) error {
					_, err := h.p.RemoveMembershipTx(ctx, tx, id, "acme")
					return err
				})
			}},
		}
		for _, c := range calls {
			h.clock.advance(time.Minute)
			err := c.call()
			if !errors.Is(err, authn.ErrServiceAccountMembership) {
				t.Errorf("%s on a service account gave %v, want ErrServiceAccountMembership", c.name, err)
			}
			if errors.Is(err, authn.ErrUnavailable) {
				t.Errorf("%s wrapped ErrServiceAccountMembership into ErrUnavailable", c.name)
			}
			membershipRowUnchanged(t, before, membershipRowOf(t, h, id, "acme"))
		}
		if n := h.count(tableMemberships, "account_id = ? AND tenant_id = ?", id.String(), "acme"); n != 1 {
			t.Errorf("the service account holds %d membership row(s) after the refusals, want one", n)
		}
		if events := h.bus.of(authn.EventMembershipChanged); len(events) != 0 {
			t.Errorf("the refusals published %d membership event(s), want none", len(events))
		}
	})
}

func TestMembershipWritersOnATombstonedServiceAccount(t *testing.T) {
	forEachDialect(t, func(t *testing.T, h *harness) {
		ctx := context.Background()
		id := h.serviceMember("gone", "acme")
		if err := h.p.Delete(ctx, id, authn.ReasonAdmin); err != nil {
			t.Fatalf("deleting the service account: %v", err)
		}
		m := authn.Membership{Account: id, Tenant: "acme", Active: true, Source: "admin"}
		if err := h.p.Put(ctx, m); !errors.Is(err, authn.ErrAccountNotFound) {
			t.Errorf("Put on a tombstoned service account gave %v, want ErrAccountNotFound", err)
		}
		if _, err := h.p.PutJoining(ctx, m, false); !errors.Is(err, authn.ErrAccountNotFound) {
			t.Errorf("PutJoining on a tombstoned service account gave %v, want ErrAccountNotFound", err)
		}
		if err := h.handle.Transaction(func(tx *gorm.DB) error {
			_, err := h.p.PutMembershipTx(ctx, tx, m)
			return err
		}); !errors.Is(err, authn.ErrAccountNotFound) {
			t.Errorf("PutMembershipTx on a tombstoned service account gave %v, want ErrAccountNotFound", err)
		}
		if err := h.handle.Transaction(func(tx *gorm.DB) error {
			_, _, err := h.p.PutJoiningTx(ctx, tx, m, false)
			return err
		}); !errors.Is(err, authn.ErrAccountNotFound) {
			t.Errorf("PutJoiningTx on a tombstoned service account gave %v, want ErrAccountNotFound", err)
		}
		if err := h.p.Remove(ctx, id, "acme"); err != nil {
			t.Errorf("Remove on a tombstoned service account gave %v, want nil", err)
		}
		if err := h.handle.Transaction(func(tx *gorm.DB) error {
			_, err := h.p.RemoveMembershipTx(ctx, tx, id, "acme")
			return err
		}); err != nil {
			t.Errorf("RemoveMembershipTx on a tombstoned service account gave %v, want nil", err)
		}
	})
}

func TestTheUnexportedMembershipWriterAcceptsAServiceAccount(t *testing.T) {
	forEachDialect(t, func(t *testing.T, h *harness) {
		ctx := context.Background()
		id := h.serviceMember("robot", "acme")
		var after func(context.Context) error
		if err := h.handle.Transaction(func(tx *gorm.DB) error {
			var err error
			after, err = h.p.writeNewAccountMembershipTx(tx,
				authn.Membership{Account: id, Tenant: "acme", Active: false, Source: "admin"})
			return err
		}); err != nil {
			t.Fatalf("the unexported writer refused a service account: %v", err)
		}
		if after == nil {
			t.Fatal("the unexported writer changed the row but returned no after closure")
		}
		if err := after(ctx); err != nil {
			t.Fatalf("running the after closure: %v", err)
		}
		got := membershipRowOf(t, h, id, "acme")
		if got.Status != membershipSuspended {
			t.Errorf("the membership status is %d, want suspended", got.Status)
		}
		found := false
		for _, evt := range h.bus.of(authn.EventMembershipChanged) {
			if payload, ok := evt.Payload.(authn.MembershipChanged); ok &&
				payload.AccountID == id.String() && payload.Change == changeSuspended {
				found = true
			}
		}
		if !found {
			t.Errorf("the write published no suspended event: %+v", h.bus.of(authn.EventMembershipChanged))
		}
	})
}

func TestCreateWithTheE3ShapeWritesOneMembership(t *testing.T) {
	forEachDialect(t, func(t *testing.T, h *harness) {
		ctx := context.Background()
		const id = authn.AccountID("svc-created-by-admin")
		created, err := h.p.Create(ctx, authn.CreateAccount{
			ID: id, Kind: authn.KindService, DisplayName: "Robot", Via: authn.ReasonAdmin,
			Membership: &authn.Membership{Tenant: "acme", Active: true, Source: authn.ReasonAdmin},
		})
		if err != nil {
			t.Fatalf("creating a service account through the E3 shape: %v", err)
		}
		if created.ID != id || created.Kind != authn.KindService {
			t.Errorf("created = %+v, want the given service account id", created)
		}
		if n := h.count(tableMemberships, "account_id = ?", id.String()); n != 1 {
			t.Errorf("the service account holds %d membership row(s), want one", n)
		}
		got := membershipRowOf(t, h, id, "acme")
		if got.Status != membershipActive || got.Source != authn.ReasonAdmin {
			t.Errorf("the membership is %+v, want an active admin membership", got)
		}
		if n := h.count(tableMemberships, ""); n != 1 {
			t.Errorf("the database holds %d membership row(s), want one", n)
		}
	})
}
