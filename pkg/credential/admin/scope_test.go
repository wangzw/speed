package admin

import (
	"net/http"
	"slices"
	"testing"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/authntest"
	"github.com/vislake/speed/pkg/credential"
)

var (
	tenantOwned = credential.Owner{}
	memberOwned = credential.Owner{User: string(memberAccount)}
	otherOwned  = credential.Owner{User: string(otherAccount)}
)

// TestScopeHidesOtherOwners checks that a credential the path names outside the
// group's scope answers the same 404 not-found as one that does not exist, in
// both groups, and that one inside it reaches the handler.
func TestScopeHidesOtherOwners(t *testing.T) {
	for _, c := range []struct {
		name   string
		group  group
		owner  credential.Owner
		inside bool
	}{
		{"a tenant credential in the tenant group", tenantGroup, tenantOwned, true},
		{"the caller's own credential in the tenant group", tenantGroup, memberOwned, false},
		{"another user's credential in the tenant group", tenantGroup, otherOwned, false},
		{"the caller's own credential in the self-service group", selfGroup, memberOwned, true},
		{"another user's credential in the self-service group", selfGroup, otherOwned, false},
		{"a tenant credential in the self-service group", selfGroup, tenantOwned, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := ownerInScope(c.group, memberAccount, c.owner); got != c.inside {
				t.Errorf("ownerInScope = %t, want %t", got, c.inside)
			}

			absent := newAccessRig(t)
			absent.credentials.fail(credential.ErrNotFound)
			missing := absent.serveCredential(absent.as(), c.group, false)
			absent.wantRefused(missing, http.StatusNotFound, typeNotFound)

			r := newAccessRig(t)
			r.credentials.result = credential.Credential{ID: "c1", Owner: c.owner}
			w := r.serveCredential(r.as(), c.group, true)
			if got := r.credentials.recorded(); len(got) != 1 || got[0].op != "Get" || got[0].id != "c1" {
				t.Fatalf("the credentials were called %+v, want the one Get of c1", got)
			}
			if !c.inside {
				r.wantRefused(w, http.StatusNotFound, typeNotFound)
				if w.Body.String() != missing.Body.String() {
					t.Errorf("the answer %s differs from the answer for an absent credential %s",
						w.Body.String(), missing.Body.String())
				}
				return
			}
			r.wantReached(w)
			if !r.hadCredential || r.seenCredential.ID != "c1" || r.seenCredential.Owner != c.owner {
				t.Errorf("the handler saw the credential %+v (present %t), want c1 owned by %+v",
					r.seenCredential, r.hadCredential, c.owner)
			}
		})
	}

	t.Run("a self-service caller with no account", func(t *testing.T) {
		if ownerInScope(selfGroup, "", credential.Owner{}) {
			t.Error("an empty caller reaches a tenant credential in the self-service group")
		}
		if ownerInScope(group(0), memberAccount, tenantOwned) {
			t.Error("a route of no group reaches a credential")
		}
	})
}

// TestListDropsRowsOutsideScope checks that a listing asks the core for the
// group's owner and drops any returned row outside the group's scope.
func TestListDropsRowsOutsideScope(t *testing.T) {
	id, ok := authn.FromContext(authntest.Context(t, t.Context()))
	if !ok {
		t.Fatal("the test identity is missing from its context")
	}
	for _, c := range []struct {
		name      string
		group     group
		wantOwner credential.Owner
		wantIDs   []string
	}{
		{"the tenant group", tenantGroup, tenantOwned, []string{"t1"}},
		{"the self-service group", selfGroup, memberOwned, []string{"m1"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newProductRig()
			r.credentials.list = []credential.Credential{
				{ID: "t1", Owner: tenantOwned},
				{ID: "m1", Owner: memberOwned},
				{ID: "o1", Owner: otherOwned},
			}
			rows, err := r.p.listInScope(t.Context(), caller{identity: id, group: c.group}, "github")
			if err != nil {
				t.Fatalf("listInScope: %v", err)
			}
			ids := make([]string, len(rows))
			for i, row := range rows {
				ids[i] = row.ID
			}
			if !slices.Equal(ids, c.wantIDs) {
				t.Errorf("the listing kept %v, want %v", ids, c.wantIDs)
			}
			calls := r.credentials.recorded()
			if len(calls) != 1 || calls[0].op != "List" {
				t.Fatalf("the credentials were called %+v, want one List", calls)
			}
			q := calls[0].query
			if q.Owner == nil || *q.Owner != c.wantOwner || q.Kind != "github" {
				t.Errorf("the query was %+v (owner %+v), want the owner %+v and the kind github", q, q.Owner, c.wantOwner)
			}
		})
	}
}
