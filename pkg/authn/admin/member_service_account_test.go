package admin

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/internal/mount"
)

const serviceMemberID = authn.AccountID("acct-service")

func addServiceMember(t *testing.T, r *rig, tenant string) {
	t.Helper()
	r.accounts.put(serviceMemberID, authn.Account{Kind: authn.KindService, Status: authn.StatusActive})
	r.members.put(authn.Membership{
		Account: serviceMemberID, Tenant: tenant, Active: true, Source: authn.ReasonAdmin,
	})
}

func TestTheMemberListReturnsOnlyUserAccounts(t *testing.T) {
	t.Run("first page", func(t *testing.T) {
		r := newRig(t)
		addServiceMember(t, r, tenantA)

		rec := r.do(http.MethodGet, "/api/v1/tenants/"+tenantA+"/members", nil, fresh()...)
		if rec.Code != http.StatusOK {
			t.Fatalf("listing members: status = %d, want 200; body %s", rec.Code, rec.Body.String())
		}
		page := readMemberPage(t, rec.Body.Bytes())
		if got := strings.Join(pageAccounts(page), ","); got != string(userID) {
			t.Errorf("the page holds %q, want the user account %q alone", got, userID)
		}
		for _, query := range r.members.queries {
			if query.Kind != authn.KindUser {
				t.Errorf("a membership read carried kind %q, want %q", query.Kind, authn.KindUser)
			}
		}
		if r.members.kinds[authn.KindUser] != len(r.members.queries) || r.members.kinds[""] != 0 {
			t.Errorf("the membership reads counted kinds %v, want every read with %q", r.members.kinds, authn.KindUser)
		}
	})

	t.Run("role filter", func(t *testing.T) {
		r := newRig(t)
		addServiceMember(t, r, tenantA)
		r.roles.roles = map[authn.AccountID][]string{
			userID:          {"admin"},
			serviceMemberID: {"admin"},
		}

		rec := r.do(http.MethodGet, "/api/v1/tenants/"+tenantA+"/members?role=admin", nil, fresh()...)
		if rec.Code != http.StatusOK {
			t.Fatalf("filtering by role: status = %d, want 200; body %s", rec.Code, rec.Body.String())
		}
		page := readMemberPage(t, rec.Body.Bytes())
		if got := strings.Join(pageAccounts(page), ","); got != string(userID) {
			t.Errorf("the role-filtered page holds %q, want the user account %q alone", got, userID)
		}
		if len(r.members.queries) == 0 {
			t.Fatal("the role filter made no membership read")
		}
		for _, query := range r.members.queries {
			if query.Kind != authn.KindUser {
				t.Errorf("a role-filtered membership read carried kind %q, want %q", query.Kind, authn.KindUser)
			}
		}
	})

	t.Run("page-ceiling probe", func(t *testing.T) {
		r := newRig(t)
		for i := 0; i <= authn.MaxPageLimit; i++ {
			id := authn.AccountID(fmt.Sprintf("member-%05d", i))
			r.members.put(authn.Membership{Account: id, Tenant: tenantB, Active: true, Source: authn.ReasonAdmin})
		}
		addServiceMember(t, r, tenantB)

		rec := r.do(http.MethodGet, fmt.Sprintf("/api/v1/tenants/%s/members?limit=%d", tenantB, authn.MaxPageLimit), nil, fresh()...)
		if rec.Code != http.StatusOK {
			t.Fatalf("listing members at the ceiling: status = %d, want 200; body %s", rec.Code, rec.Body.String())
		}
		page := readMemberPage(t, rec.Body.Bytes())
		if len(page.members) != authn.MaxPageLimit {
			t.Fatalf("the page holds %d members, want %d", len(page.members), authn.MaxPageLimit)
		}
		for _, account := range pageAccounts(page) {
			if account == string(serviceMemberID) {
				t.Errorf("the page carries the service account %q", account)
			}
		}
		if r.members.listCalls != 2 {
			t.Fatalf("the membership read ran %d time(s), want the page read and one probe", r.members.listCalls)
		}
		if r.members.kinds[authn.KindUser] != 2 || r.members.kinds[""] != 0 {
			t.Errorf("the membership reads counted kinds %v, want both reads with %q", r.members.kinds, authn.KindUser)
		}
		if got := r.members.queries[len(r.members.queries)-1].Kind; got != authn.KindUser {
			t.Errorf("the probe carried kind %q, want %q", got, authn.KindUser)
		}
	})
}

func TestMemberWritesRefuseAServiceAccount(t *testing.T) {
	cases := []struct {
		name   string
		method string
		path   string
		body   map[string]any
		action string
	}{
		{
			"put", http.MethodPut, "/api/v1/tenants/" + tenantA + "/members/" + string(serviceMemberID),
			map[string]any{"active": false},
			actionMembershipSet,
		},
		{
			"delete", http.MethodDelete, "/api/v1/tenants/" + tenantA + "/members/" + string(serviceMemberID),
			nil, actionMembershipRemove,
		},
		{
			"sso-exempt", http.MethodPut, "/api/v1/tenants/" + tenantA + "/members/" + string(serviceMemberID) + "/sso-exempt",
			map[string]any{"sso_exempt": true},
			actionMembershipSet,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := newRig(t)
			addServiceMember(t, r, tenantA)
			before := r.members.member[memKey(tenantA, serviceMemberID)]

			rec := r.do(c.method, c.path, c.body, fresh()...)
			if rec.Code != http.StatusConflict {
				t.Fatalf("%s: status = %d, want 409; body %s", c.name, rec.Code, rec.Body.String())
			}
			if got, want := problemType(t, rec.Body.String()), "urn:speed:authn:"+mount.CodeServiceAccountMembership; got != want {
				t.Errorf("%s: problem type = %q, want %q", c.name, got, want)
			}
			after, ok := r.members.member[memKey(tenantA, serviceMemberID)]
			if !ok || after != before {
				t.Errorf("%s: membership = %+v (found %v), want it unchanged at %+v", c.name, after, ok, before)
			}
			if len(r.members.puts) != 0 || r.members.rmd != 0 {
				t.Errorf("%s: the store recorded %d put(s) and %d remove(s), want none", c.name, len(r.members.puts), r.members.rmd)
			}
			rows := r.audit.entries()
			if len(rows) != 2 {
				t.Fatalf("%s: audit wrote %d row(s), want the mandatory row and the failed one", c.name, len(rows))
			}
			if rows[0].Action != c.action || rows[0].Outcome != outcomeSuccess {
				t.Errorf("%s: the first row is %+v, want a successful %q", c.name, rows[0], c.action)
			}
			if rows[1].Action != c.action || rows[1].Outcome != outcomeFailed {
				t.Errorf("%s: the second row is %+v, want a failed %q", c.name, rows[1], c.action)
			}
		})
	}
}
