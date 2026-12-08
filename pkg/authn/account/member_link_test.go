package account

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/vislake/speed/pkg/authn"
)

// LinkExternalForMember binds only an active member of the tenant and writes nothing for an
// account with no membership, a suspended one, one that only belongs to another tenant, or one
// suspended in the tenant after an active membership elsewhere.
func TestLinkExternalForMemberBindsOnlyAnActiveMember(t *testing.T) {
	forEachDialect(t, func(t *testing.T, h *harness) {
		ctx := context.Background()
		member := h.user("member", "")
		other := h.user("other", "")
		outsider := h.user("outsider", "")
		suspended := h.user("suspended", "")
		elsewhere := h.user("elsewhere", "")
		elsewhereThenSuspended := h.user("elsewhere-then-suspended", "")
		for _, m := range []authn.Membership{
			{Account: member, Tenant: "acme", Active: true, Source: "admin"},
			{Account: other, Tenant: "acme", Active: true, Source: "admin"},
			{Account: suspended, Tenant: "acme", Active: false, Source: "admin"},
			{Account: elsewhere, Tenant: "else", Active: true, Source: "admin"},
		} {
			if err := h.p.Put(ctx, m); err != nil {
				t.Fatalf("writing the membership: %v", err)
			}
		}
		// The other tenant's active row is written first, then the suspended row in acme.
		for _, m := range []authn.Membership{
			{Account: elsewhereThenSuspended, Tenant: "aaa", Active: true, Source: "admin"},
			{Account: elsewhereThenSuspended, Tenant: "acme", Active: false, Source: "admin"},
		} {
			if err := h.p.Put(ctx, m); err != nil {
				t.Fatalf("writing the membership: %v", err)
			}
		}
		link := func(subject string) authn.ExternalLink {
			return authn.ExternalLink{Provider: "oidc:idp", Subject: subject, Email: "ann@acme.com", EmailVerified: true}
		}

		if err := h.p.LinkExternalForMember(ctx, member, "acme", link("u1")); err != nil {
			t.Fatalf("binding a member: %v", err)
		}
		if got, err := h.p.ByExternal(ctx, "oidc:idp", "u1"); err != nil || got != member {
			t.Errorf("ByExternal = %q, %v, want %q", got, err, member)
		}
		moved := link("u1")
		moved.Email, moved.EmailVerified = "changed@acme.com", false
		if err := h.p.LinkExternalForMember(ctx, member, "acme", moved); err != nil {
			t.Fatalf("rewriting the same member's binding: %v", err)
		}
		if bound, err := h.p.Externals(ctx, member); err != nil || len(bound) != 1 ||
			bound[0].Email != "changed@acme.com" || bound[0].EmailVerified {
			t.Errorf("the binding is %+v, %v, want the display fields changed", bound, err)
		}
		if err := h.p.LinkExternalForMember(ctx, other, "acme", link("u1")); !errors.Is(err, authn.ErrBindingConflict) {
			t.Errorf("another member taking the key gave %v, want ErrBindingConflict", err)
		}

		for _, tc := range []struct {
			name    string
			subject string
			id      authn.AccountID
		}{
			{"no membership", "u2", outsider},
			{"a suspended membership", "u3", suspended},
			{"a membership only in another tenant", "u4", elsewhere},
			{"a suspended membership after an active one elsewhere", "u8", elsewhereThenSuspended},
		} {
			if err := h.p.LinkExternalForMember(ctx, tc.id, "acme", link(tc.subject)); !errors.Is(err, authn.ErrNotProvisioned) {
				t.Errorf("%s gave %v, want ErrNotProvisioned", tc.name, err)
			}
			if n := h.count(tableExternals, "provider = ? AND subject = ?", "oidc:idp", tc.subject); n != 0 {
				t.Errorf("%s left %d binding row(s), want none", tc.name, n)
			}
		}

		if err := h.p.LinkExternalForMember(ctx, member, "", link("u5")); !errors.Is(err, authn.ErrInvalidArgument) {
			t.Errorf("an empty tenant gave %v, want ErrInvalidArgument", err)
		}
		never := authn.AccountID("01a25560-27e8-7528-aa1d-1cbf3b82b7e2")
		if err := h.p.LinkExternalForMember(ctx, never, "acme", link("u6")); !errors.Is(err, authn.ErrAccountNotFound) {
			t.Errorf("an account that does not exist gave %v, want ErrAccountNotFound", err)
		}
		if err := h.p.LinkExternalForMember(ctx, "not an id", "acme", link("u7")); !errors.Is(err, authn.ErrInvalidAccountID) {
			t.Errorf("an invalid account id gave %v, want ErrInvalidAccountID", err)
		}
	})
}

// TestTwoMembersBindingOneIdentityLeaveOneBinding checks that a concurrent duplicate of one
// (provider, subject) leaves one binding and one ErrBindingConflict.
func TestTwoMembersBindingOneIdentityLeaveOneBinding(t *testing.T) {
	forEachDialect(t, func(t *testing.T, h *harness) {
		ctx := context.Background()
		ids := []authn.AccountID{h.user("first", ""), h.user("second", "")}
		for _, id := range ids {
			if err := h.p.Put(ctx, authn.Membership{Account: id, Tenant: "acme", Active: true, Source: "admin"}); err != nil {
				t.Fatalf("joining the tenant: %v", err)
			}
		}
		link := authn.ExternalLink{Provider: "oidc:idp", Subject: "u1"}
		errs := make([]error, len(ids))
		var wg sync.WaitGroup
		start := make(chan struct{})
		for i := range ids {
			wg.Go(func() {
				<-start
				errs[i] = h.p.LinkExternalForMember(ctx, ids[i], "acme", link)
			})
		}
		close(start)
		wg.Wait()
		won := 0
		for _, err := range errs {
			switch {
			case err == nil:
				won++
			case errors.Is(err, authn.ErrBindingConflict):
			default:
				t.Errorf("a loser got %v, want ErrBindingConflict", err)
			}
		}
		if won != 1 {
			t.Errorf("%d bindings won, want exactly one", won)
		}
		if n := h.count(tableExternals, "provider = ? AND subject = ?", "oidc:idp", "u1"); n != 1 {
			t.Errorf("%d binding rows, want one", n)
		}
	})
}
