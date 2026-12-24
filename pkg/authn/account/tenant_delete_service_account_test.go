package account

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/provisioning"
	"github.com/vislake/speed/pkg/authn/provisioning/provisioningtest"
)

type committedDeleteHook struct {
	h     *harness
	calls []authn.AccountID
}

func (c *committedDeleteHook) AccountCreated(context.Context, authn.AccountID) error  { return nil }
func (c *committedDeleteHook) AccountDisabled(context.Context, authn.AccountID) error { return nil }
func (c *committedDeleteHook) AccountEnabled(context.Context, authn.AccountID) error  { return nil }
func (c *committedDeleteHook) AccountDeleted(_ context.Context, id authn.AccountID) error {
	c.calls = append(c.calls, id)
	if n := c.h.count(tableAccounts, "id = ? AND status = ?", id.String(), statusDeleted); n != 1 {
		c.h.t.Errorf("the deleted hook for %s saw %d committed tombstone(s), want one", id, n)
	}
	return nil
}

func (c *committedDeleteHook) ServiceSecretRevoked(context.Context, authn.AccountID, string) error {
	return nil
}

func (h *harness) accountRow(t *testing.T, id authn.AccountID) accountRow {
	t.Helper()
	var row accountRow
	if err := h.handle.Where("id = ?", id.String()).Take(&row).Error; err != nil {
		t.Fatalf("reading account %s: %v", id, err)
	}
	return row
}

func removeTenantInTransaction(t *testing.T, h *harness, tenant string) (func(context.Context) error, error) {
	t.Helper()
	var after func(context.Context) error
	err := h.handle.Transaction(func(tx *gorm.DB) error {
		var callErr error
		after, callErr = h.p.RemoveTenantMembershipsTx(context.Background(), tx, tenant)
		return callErr
	})
	return after, err
}

func TestRemoveTenantMembershipsTombstonesTheTenantsServiceAccounts(t *testing.T) {
	forEachDialect(t, func(t *testing.T, h *harness) {
		ctx := context.Background()
		h.withOutbox()
		user := h.user("human", "")
		if err := h.p.Put(ctx, authn.Membership{Account: user, Tenant: "acme", Active: true, Source: "admin"}); err != nil {
			t.Fatalf("joining the user: %v", err)
		}
		svcOne := h.serviceMember("alpha", "acme")
		svcTwo := h.serviceMember("beta", "acme")
		beforeUser := h.accountRow(t, user)
		beforeOne := h.accountRow(t, svcOne)
		beforeTwo := h.accountRow(t, svcTwo)
		seam := provisioningtest.New()
		h.p.provisioning = seam
		observer := &committedDeleteHook{h: h}
		h.p.hooks = append(h.p.hooks, observer)
		h.clock.advance(5 * time.Second)

		after, err := removeTenantInTransaction(t, h, "acme")
		if err != nil {
			t.Fatalf("RemoveTenantMembershipsTx: %v", err)
		}
		if after == nil {
			t.Fatal("RemoveTenantMembershipsTx returned no after closure")
		}
		if seen := h.hook.seen(); len(seen) != 0 {
			t.Errorf("the hooks ran before the after closure: %v", seen)
		}
		if err := after(ctx); err != nil {
			t.Fatalf("running the after closure: %v", err)
		}

		for _, id := range []authn.AccountID{svcOne, svcTwo} {
			got := h.accountRow(t, id)
			wantValidAfter := beforeOne.ValidAfter
			if id == svcTwo {
				wantValidAfter = beforeTwo.ValidAfter
			}
			if got.Status != statusDeleted || got.DisplayName != "" || got.Attributes != "{}" ||
				got.DeletedAt == nil || !got.ValidAfter.After(wantValidAfter) {
				t.Errorf("service account %s = %+v, want a tombstone with erased data and a later valid_after", id, got)
			}
			if n := h.count(tableMemberships, "account_id = ?", id.String()); n != 0 {
				t.Errorf("service account %s holds %d membership row(s), want none", id, n)
			}
		}
		if got := h.accountRow(t, user); got.Status != beforeUser.Status || got.DisplayName != beforeUser.DisplayName ||
			!got.ValidAfter.Equal(beforeUser.ValidAfter) {
			t.Errorf("the user account changed from %+v to %+v, want it untouched", beforeUser, got)
		}
		if n := h.count(tableMemberships, "account_id = ?", user.String()); n != 0 {
			t.Errorf("the user account holds %d membership row(s) after the tenant deletion, want none", n)
		}

		deleted := map[string]int{}
		removed := map[string]int{}
		for _, row := range h.staged() {
			switch row.Type {
			case authn.EventAccountDeleted:
				for _, id := range []authn.AccountID{svcOne, svcTwo} {
					if strings.Contains(row.Payload, id.String()) {
						deleted[id.String()]++
					}
				}
			case authn.EventMembershipChanged:
				if row.TenantID == "acme" && strings.Contains(row.Payload, "Change:removed") {
					for _, id := range []authn.AccountID{user, svcOne, svcTwo} {
						if strings.Contains(row.Payload, id.String()) {
							removed[id.String()]++
						}
					}
				}
			}
		}
		for _, id := range []authn.AccountID{svcOne, svcTwo} {
			if deleted[id.String()] != 1 {
				t.Errorf("service account %s has %d staged account.deleted event(s), want one", id, deleted[id.String()])
			}
			if removed[id.String()] != 1 {
				t.Errorf("service account %s has %d staged membership.removed event(s), want one", id, removed[id.String()])
			}
		}
		if removed[user.String()] != 1 {
			t.Errorf("the user account has %d staged membership.removed event(s), want one", removed[user.String()])
		}
		if deleted[user.String()] != 0 {
			t.Errorf("the user account has %d staged account.deleted event(s), want none", deleted[user.String()])
		}

		calls := seam.Deletions()
		if len(calls) != 2 {
			t.Fatalf("the provisioning seam saw %d deletion(s), want two", len(calls))
		}
		want := map[string]provisioning.AccountFacts{
			svcOne.String(): {ID: svcOne.String(), Kind: string(authn.KindService), Status: "active", DisplayName: "alpha"},
			svcTwo.String(): {ID: svcTwo.String(), Kind: string(authn.KindService), Status: "active", DisplayName: "beta"},
		}
		for _, facts := range calls {
			if want[facts.ID] != facts {
				t.Errorf("the provisioning seam was handed %+v, want %+v", facts, want[facts.ID])
			}
		}
		seen := h.hook.seen()
		if len(seen) != 2 {
			t.Errorf("the AccountDeleted hooks saw %v, want one call for each service account", seen)
		}
		for _, id := range []authn.AccountID{svcOne, svcTwo} {
			n := 0
			for _, call := range seen {
				if call == "deleted:"+id.String() {
					n++
				}
			}
			if n != 1 {
				t.Errorf("the AccountDeleted hook ran %d time(s) for %s, want once", n, id)
			}
		}
		if len(observer.calls) != 2 {
			t.Errorf("the committed-state hook saw %v, want both service accounts", observer.calls)
		}
	})
}

func TestAFailingTenantDeleteHookLeavesTheTombstonesAndReportsIncomplete(t *testing.T) {
	forEachDialect(t, func(t *testing.T, h *harness) {
		ctx := context.Background()
		svcOne := h.serviceMember("failing", "acme")
		svcTwo := h.serviceMember("other", "acme")
		meters := h.withMeters()
		h.hook.fail("deleted:"+svcOne.String(), errors.New("the session store is down"))

		after, err := removeTenantInTransaction(t, h, "acme")
		if err != nil {
			t.Fatalf("RemoveTenantMembershipsTx: %v", err)
		}
		err = after(ctx)
		if !errors.Is(err, authn.ErrCleanupIncomplete) {
			t.Fatalf("the after closure gave %v, want ErrCleanupIncomplete", err)
		}
		for _, id := range []authn.AccountID{svcOne, svcTwo} {
			if got := h.accountRow(t, id).Status; got != statusDeleted {
				t.Errorf("service account %s has status %d after the failing hook, want deleted", id, got)
			}
		}
		seen := h.hook.seen()
		for _, id := range []authn.AccountID{svcOne, svcTwo} {
			found := false
			for _, call := range seen {
				if call == "deleted:"+id.String() {
					found = true
				}
			}
			if !found {
				t.Errorf("the AccountDeleted hook did not run for %s: %v", id, seen)
			}
		}
		if n := meters.counter(cleanupInstrument, nil); n < 1 {
			t.Errorf("the cleanup counter is %d, want at least one failed hook counted", n)
		}
		if lines := h.logs.lines("a lifecycle hook failed after the state changed"); len(lines) == 0 {
			t.Errorf("a failing hook wrote no warning: %s", h.logs.String())
		}
	})
}

func TestATenantDeleteProvisioningFailureRollsBackTheTombstones(t *testing.T) {
	forEachDialect(t, func(t *testing.T, h *harness) {
		ctx := context.Background()
		user := h.user("human", "")
		if err := h.p.Put(ctx, authn.Membership{Account: user, Tenant: "acme", Active: true, Source: "admin"}); err != nil {
			t.Fatalf("joining the user: %v", err)
		}
		svcOne := h.serviceMember("alpha", "acme")
		svcTwo := h.serviceMember("beta", "acme")
		h.withOutbox()
		createProvisioningProbe(t, h)
		seam := provisioningtest.New()
		seam.OnDelete = func(_ context.Context, tx *gorm.DB, facts provisioning.AccountFacts) error {
			return tx.Exec("INSERT INTO provisioning_probe (account_id) VALUES (?)", facts.ID).Error
		}
		seam.DeleteErr = errors.New("provisioning refused")
		h.p.provisioning = seam

		_, err := removeTenantInTransaction(t, h, "acme")
		if err == nil || !strings.Contains(err.Error(), "provisioning refused") {
			t.Fatalf("RemoveTenantMembershipsTx gave %v, want the provisioning refusal", err)
		}
		for _, id := range []authn.AccountID{svcOne, svcTwo} {
			got := h.accountRow(t, id)
			if got.Status != statusActive || got.DisplayName == "" || got.DeletedAt != nil {
				t.Errorf("service account %s = %+v after the rollback, want it live and untouched", id, got)
			}
			if n := h.count(tableMemberships, "account_id = ? AND tenant_id = ?", id.String(), "acme"); n != 1 {
				t.Errorf("service account %s holds %d membership row(s) after the rollback, want one", id, n)
			}
		}
		if n := h.count(tableMemberships, "account_id = ? AND tenant_id = ?", user.String(), "acme"); n != 1 {
			t.Errorf("the user account holds %d membership row(s) after the rollback, want one", n)
		}
		if n := h.count("provisioning_probe", ""); n != 0 {
			t.Errorf("the seam wrote %d probe row(s) after the rollback, want none", n)
		}
		if rows := h.staged(); len(rows) != 0 {
			t.Errorf("the rollback left %d staged event(s), want none", len(rows))
		}
		if calls := seam.Deletions(); len(calls) == 0 {
			t.Error("the provisioning seam was not reached before the failure")
		}
	})
}
