package admin

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	"github.com/vislake/speed/pkg/authn"
)

type failingNames struct{ err error }

func (f failingNames) TenantNameOf(context.Context, string) (string, error) { return "", f.err }

func accountViewWire(t *testing.T, r *rig, id authn.AccountID) map[string]json.RawMessage {
	t.Helper()
	w := r.do(http.MethodGet, "/api/v1/system/auth/accounts/"+string(id), nil, fresh()...)
	if w.Code != http.StatusOK {
		t.Fatalf("reading the account: status = %d, want 200; body %s", w.Code, w.Body.String())
	}
	var got struct {
		Account map[string]json.RawMessage `json:"account"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("decoding the account envelope: %v", err)
	}
	return got.Account
}

func accountTenantOf(t *testing.T, view map[string]json.RawMessage) string {
	t.Helper()
	raw, ok := view["tenant"]
	if !ok {
		t.Fatal("the account view carries no tenant member")
	}
	var tenant string
	if err := json.Unmarshal(raw, &tenant); err != nil {
		t.Fatalf("the account view's tenant is not a string: %v", err)
	}
	return tenant
}

// TestTheAccountViewCarriesTheOwningTenantsName checks the service account's
// tenant name on get, list and a write envelope, and the empty tenant on a user
// account without a membership read.
func TestTheAccountViewCarriesTheOwningTenantsName(t *testing.T) {
	r := newRig(t)
	r.p.tenantNames = mappingNames{"tenant-acme": "Acme", "tenant-beta": "Beta"}
	serviceID := authn.AccountID("acct-service")
	r.accounts.put(serviceID, authn.Account{Kind: authn.KindService, Status: authn.StatusActive, DisplayName: "Robot"})
	r.members.put(authn.Membership{Account: serviceID, Tenant: "tenant-acme", Active: true, Source: authn.ReasonAdmin})
	deletedID := authn.AccountID("acct-deleted-service")
	r.accounts.put(deletedID, authn.Account{Kind: authn.KindService, Status: authn.StatusDeleted, DisplayName: "Old Robot"})
	r.members.put(authn.Membership{Account: deletedID, Tenant: "tenant-acme", Active: true, Source: authn.ReasonAdmin})

	get := accountViewWire(t, r, serviceID)
	if got := accountTenantOf(t, get); got != "Acme" {
		t.Errorf("get tenant = %q, want Acme", got)
	}

	w := r.do(http.MethodGet, "/api/v1/system/auth/accounts", nil, fresh()...)
	if w.Code != http.StatusOK {
		t.Fatalf("listing accounts: status = %d, want 200; body %s", w.Code, w.Body.String())
	}
	var list struct {
		Accounts []map[string]json.RawMessage `json:"accounts"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
		t.Fatalf("decoding the account list: %v", err)
	}
	seen := map[string]string{}
	for _, view := range list.Accounts {
		var id string
		if err := json.Unmarshal(view["id"], &id); err != nil {
			t.Fatalf("decoding an account id: %v", err)
		}
		seen[id] = accountTenantOf(t, view)
	}
	if seen[string(serviceID)] != "Acme" {
		t.Errorf("list tenant of the service account = %q, want Acme", seen[string(serviceID)])
	}
	if seen[string(userID)] != "" {
		t.Errorf("list tenant of the user account = %q, want empty", seen[string(userID)])
	}
	if tenant, present := seen[string(deletedID)]; !present || tenant != "" {
		t.Errorf("list tenant of the deleted service account = %q (present %v), want empty", tenant, present)
	}
	if seen[string(adminID)] != "" {
		t.Errorf("list tenant of the admin account = %q, want empty", seen[string(adminID)])
	}
	for _, read := range r.members.tenantsReads {
		if read != serviceID {
			t.Errorf("account %s had its memberships read, want only active service accounts", read)
		}
	}

	patch := r.do(http.MethodPatch, "/api/v1/system/auth/accounts/"+string(serviceID),
		map[string]any{"display_name": "New Robot"}, fresh()...)
	if patch.Code != http.StatusOK {
		t.Fatalf("patching the account: status = %d, want 200; body %s", patch.Code, patch.Body.String())
	}
	var envelope struct {
		Account map[string]json.RawMessage `json:"account"`
	}
	if err := json.Unmarshal(patch.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("decoding the patch envelope: %v", err)
	}
	if got := accountTenantOf(t, envelope.Account); got != "Acme" {
		t.Errorf("patch envelope tenant = %q, want Acme", got)
	}
}

// TestTheAccountViewTenantIsEmptyWithoutAResolverOrMembership checks the empty
// tenant cases: no resolver, no membership and several memberships.
func TestTheAccountViewTenantIsEmptyWithoutAResolverOrMembership(t *testing.T) {
	t.Run("no resolver", func(t *testing.T) {
		r := newRig(t)
		r.p.tenantNames = nil
		serviceID := authn.AccountID("acct-service")
		r.accounts.put(serviceID, authn.Account{Kind: authn.KindService, Status: authn.StatusActive})
		r.members.put(authn.Membership{Account: serviceID, Tenant: "tenant-acme", Active: true, Source: authn.ReasonAdmin})
		if got := accountTenantOf(t, accountViewWire(t, r, serviceID)); got != "" {
			t.Errorf("tenant without a resolver = %q, want empty", got)
		}
	})

	t.Run("no membership", func(t *testing.T) {
		r := newRig(t)
		r.p.tenantNames = mappingNames{"tenant-acme": "Acme"}
		serviceID := authn.AccountID("acct-orphan")
		r.accounts.put(serviceID, authn.Account{Kind: authn.KindService, Status: authn.StatusActive})
		if got := accountTenantOf(t, accountViewWire(t, r, serviceID)); got != "" {
			t.Errorf("tenant of a service account with no membership = %q, want empty", got)
		}
	})

	t.Run("several memberships", func(t *testing.T) {
		r := newRig(t)
		r.p.tenantNames = mappingNames{"tenant-acme": "Acme", "tenant-beta": "Beta"}
		serviceID := authn.AccountID("acct-multi")
		r.accounts.put(serviceID, authn.Account{Kind: authn.KindService, Status: authn.StatusActive})
		r.members.put(authn.Membership{Account: serviceID, Tenant: "tenant-acme", Active: true, Source: authn.ReasonAdmin})
		r.members.put(authn.Membership{Account: serviceID, Tenant: "tenant-beta", Active: true, Source: authn.ReasonAdmin})
		if got := accountTenantOf(t, accountViewWire(t, r, serviceID)); got != "" {
			t.Errorf("tenant of a service account with two memberships = %q, want empty", got)
		}
	})

	t.Run("tombstone", func(t *testing.T) {
		r := newRig(t)
		r.p.tenantNames = mappingNames{"tenant-acme": "Acme"}
		serviceID := authn.AccountID("acct-gone")
		r.accounts.put(serviceID, authn.Account{Kind: authn.KindService, Status: authn.StatusDeleted})
		r.members.put(authn.Membership{Account: serviceID, Tenant: "tenant-acme", Active: true, Source: authn.ReasonAdmin})
		got, err := r.p.tenantNameOfAccount(context.Background(), authn.Account{
			ID: serviceID, Kind: authn.KindService, Status: authn.StatusDeleted,
		})
		if err != nil || got != "" {
			t.Errorf("tenant of a tombstone = %q (%v), want empty", got, err)
		}
		if r.members.tenantsCalls != 0 {
			t.Errorf("a tombstone read memberships %d time(s), want none", r.members.tenantsCalls)
		}
	})

	t.Run("user account", func(t *testing.T) {
		r := newRig(t)
		r.p.tenantNames = mappingNames{"tenant-acme": "Acme"}
		if got := accountTenantOf(t, accountViewWire(t, r, userID)); got != "" {
			t.Errorf("tenant of a user account = %q, want empty", got)
		}
		if r.members.tenantsCalls != 0 {
			t.Errorf("a user account read memberships %d time(s), want none", r.members.tenantsCalls)
		}
	})
}

// TestTheAccountViewAnswers503WhenTheTenantCannotBeRead checks both failed reads.
func TestTheAccountViewAnswers503WhenTheTenantCannotBeRead(t *testing.T) {
	t.Run("membership read fails", func(t *testing.T) {
		r := newRig(t)
		r.p.tenantNames = mappingNames{"tenant-acme": "Acme"}
		serviceID := authn.AccountID("acct-service")
		r.accounts.put(serviceID, authn.Account{Kind: authn.KindService, Status: authn.StatusActive})
		r.members.tenantsErr = errors.New("the membership table is down")
		if w := r.do(http.MethodGet, "/api/v1/system/auth/accounts/"+string(serviceID), nil, fresh()...); w.Code != http.StatusServiceUnavailable {
			t.Errorf("get status = %d, want 503; body %s", w.Code, w.Body.String())
		}
		if w := r.do(http.MethodGet, "/api/v1/system/auth/accounts", nil, fresh()...); w.Code != http.StatusServiceUnavailable {
			t.Errorf("list status = %d, want 503; body %s", w.Code, w.Body.String())
		}
	})

	t.Run("name read fails", func(t *testing.T) {
		r := newRig(t)
		r.p.tenantNames = failingNames{err: errors.New("the roster is down")}
		serviceID := authn.AccountID("acct-service")
		r.accounts.put(serviceID, authn.Account{Kind: authn.KindService, Status: authn.StatusActive})
		r.members.put(authn.Membership{Account: serviceID, Tenant: "tenant-acme", Active: true, Source: authn.ReasonAdmin})
		if w := r.do(http.MethodGet, "/api/v1/system/auth/accounts/"+string(serviceID), nil, fresh()...); w.Code != http.StatusServiceUnavailable {
			t.Errorf("get status = %d, want 503; body %s", w.Code, w.Body.String())
		}
		if w := r.do(http.MethodGet, "/api/v1/system/auth/accounts", nil, fresh()...); w.Code != http.StatusServiceUnavailable {
			t.Errorf("list status = %d, want 503; body %s", w.Code, w.Body.String())
		}
	})
}
