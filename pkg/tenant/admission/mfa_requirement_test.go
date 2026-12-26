package admission

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/settings"
)

// TestRequiresMFAAnswersPerActiveMembership checks that requires-MFA is true when
// any tenant the account is an active member of has it in force.
func TestRequiresMFAAnswersPerActiveMembership(t *testing.T) {
	cases := []struct {
		name        string
		platform    bool
		tenantRows  map[string]bool
		memberships []authn.Membership
		want        bool
	}{
		{
			name:        "no membership requires anything",
			memberships: []authn.Membership{{Account: alice, Tenant: acme}},
			want:        false,
		},
		{
			name:        "an active membership of a requiring tenant",
			tenantRows:  map[string]bool{acme: true},
			memberships: []authn.Membership{{Account: alice, Tenant: acme, Active: true}},
			want:        true,
		},
		{
			name:        "one requiring tenant among several",
			tenantRows:  map[string]bool{acme: true},
			memberships: []authn.Membership{{Account: alice, Tenant: globex, Active: true}, {Account: alice, Tenant: acme, Active: true}},
			want:        true,
		},
		{
			name:        "the platform floor applies to every tenant",
			platform:    true,
			memberships: []authn.Membership{{Account: alice, Tenant: acme, Active: true}},
			want:        true,
		},
		{
			name:        "a tenant row of false does not lower the platform floor",
			platform:    true,
			tenantRows:  map[string]bool{acme: false},
			memberships: []authn.Membership{{Account: alice, Tenant: acme, Active: true}},
			want:        true,
		},
		{
			name:        "a suspended membership is not counted",
			tenantRows:  map[string]bool{acme: true},
			memberships: []authn.Membership{{Account: alice, Tenant: acme}},
			want:        false,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := newRig(t)
			store := r.withSettings()
			if c.platform {
				store.set(settings.Global(), requireMFAKey, true)
			}
			for tenantID, value := range c.tenantRows {
				store.set(settings.ForTenant(tenantID), requireMFAKey, value)
			}
			for _, m := range c.memberships {
				r.members.setRow(m)
			}
			got, err := r.l.RequiresMFA(context.Background(), alice)
			if err != nil {
				t.Fatalf("RequiresMFA: %v", err)
			}
			if got != c.want {
				t.Errorf("RequiresMFA = %v, want %v", got, c.want)
			}
		})
	}
}

// TestTenantsRequiringMFAListsTheRequiringTenants checks the list a login reads
// for an enrollment and whether it comes from the platform layer: when the
// platform floor applies, Platform reports the platform requirement even though
// the list holds every active membership, and RequiresMFA agrees with the list
// in every case.
func TestTenantsRequiringMFAListsTheRequiringTenants(t *testing.T) {
	cases := []struct {
		name         string
		platform     bool
		tenantRows   map[string]bool
		memberships  []authn.Membership
		want         []string
		wantPlatform bool
	}{
		{
			name:        "no membership requires anything",
			memberships: []authn.Membership{{Account: alice, Tenant: acme}},
			want:        nil,
		},
		{
			name: "no membership at all",
			want: nil,
		},
		{
			name:        "an active membership of a requiring tenant",
			tenantRows:  map[string]bool{acme: true},
			memberships: []authn.Membership{{Account: alice, Tenant: acme, Active: true}},
			want:        []string{acme},
		},
		{
			name:       "only the requiring tenants among several, in membership order",
			tenantRows: map[string]bool{acme: true, globex: true},
			memberships: []authn.Membership{
				{Account: alice, Tenant: acme, Active: true},
				{Account: alice, Tenant: globex, Active: true},
			},
			want: []string{acme, globex},
		},
		{
			name:         "the platform floor lists every active membership and skips suspended ones",
			platform:     true,
			memberships:  []authn.Membership{{Account: alice, Tenant: acme, Active: true}, {Account: alice, Tenant: globex}},
			want:         []string{acme},
			wantPlatform: true,
		},
		{
			name:         "a tenant row of false does not lower the platform floor",
			platform:     true,
			tenantRows:   map[string]bool{acme: false},
			memberships:  []authn.Membership{{Account: alice, Tenant: acme, Active: true}},
			want:         []string{acme},
			wantPlatform: true,
		},
		{
			name:        "the platform floor with no active membership answers an empty origin",
			platform:    true,
			memberships: []authn.Membership{{Account: alice, Tenant: acme}},
			want:        nil,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := newRig(t)
			store := r.withSettings()
			if c.platform {
				store.set(settings.Global(), requireMFAKey, true)
			}
			for tenantID, value := range c.tenantRows {
				store.set(settings.ForTenant(tenantID), requireMFAKey, value)
			}
			for _, m := range c.memberships {
				r.members.setRow(m)
			}
			got, err := r.l.TenantsRequiringMFA(context.Background(), alice)
			if err != nil {
				t.Fatalf("TenantsRequiringMFA: %v", err)
			}
			if !slices.Equal(got.Tenants, c.want) {
				t.Errorf("TenantsRequiringMFA.Tenants = %v, want %v", got.Tenants, c.want)
			}
			if got.Platform != c.wantPlatform {
				t.Errorf("TenantsRequiringMFA.Platform = %v, want %v", got.Platform, c.wantPlatform)
			}
			required, err := r.l.RequiresMFA(context.Background(), alice)
			if err != nil {
				t.Fatalf("RequiresMFA: %v", err)
			}
			if required != (len(c.want) > 0) {
				t.Errorf("RequiresMFA = %v, want %v for the list %v", required, len(c.want) > 0, got)
			}
		})
	}
}

// tenantReadFailure fails every read of a tenant layer and leaves the global
// layer alone, so a tenant-layer failure is reached after the platform read.
type tenantReadFailure struct {
	settings.Store
	err error
}

func (s tenantReadFailure) Get(layer settings.Layer, key string, target any) error {
	if layer != settings.Global() {
		return s.err
	}
	return s.Store.Get(layer, key, target)
}

// TestRequiresMFAFailsClosed holds the failure direction: a read that fails is an
// error the caller refuses on, never an answer of "not required".
func TestRequiresMFAFailsClosed(t *testing.T) {
	t.Run("a settings read that fails is an error", func(t *testing.T) {
		r := newRig(t)
		store := r.withSettings()
		r.members.setRow(authn.Membership{Account: alice, Tenant: acme, Active: true})
		store.failKey(requireMFAKey, errors.New("settings unavailable"))
		got, err := r.l.RequiresMFA(context.Background(), alice)
		if err == nil {
			t.Fatalf("RequiresMFA = %v, nil, want an error", got)
		}
		if got {
			t.Errorf("the answer beside the error is %v, want false", got)
		}
		tenants, err := r.l.TenantsRequiringMFA(context.Background(), alice)
		if err == nil {
			t.Fatalf("TenantsRequiringMFA = %+v, nil, want an error", tenants)
		}
		if len(tenants.Tenants) != 0 || tenants.Platform {
			t.Errorf("the answer beside the error is %+v, want empty", tenants)
		}
	})

	t.Run("a tenant settings read that fails is an error", func(t *testing.T) {
		r := newRig(t)
		store := r.withSettings()
		r.members.setRow(authn.Membership{Account: alice, Tenant: acme, Active: true})
		r.l.store = tenantReadFailure{Store: store, err: errors.New("settings unavailable")}
		got, err := r.l.RequiresMFA(context.Background(), alice)
		if err == nil {
			t.Fatalf("RequiresMFA = %v, nil, want an error", got)
		}
		if got {
			t.Errorf("the answer beside the error is %v, want false", got)
		}
		tenants, err := r.l.TenantsRequiringMFA(context.Background(), alice)
		if err == nil {
			t.Fatalf("TenantsRequiringMFA = %+v, nil, want an error", tenants)
		}
		if len(tenants.Tenants) != 0 || tenants.Platform {
			t.Errorf("the answer beside the error is %+v, want empty", tenants)
		}
	})

	t.Run("a membership read that fails is an error", func(t *testing.T) {
		r := newRig(t)
		r.withSettings()
		r.members.failTenants(errors.New("database unavailable"))
		got, err := r.l.RequiresMFA(context.Background(), alice)
		if err == nil {
			t.Fatalf("RequiresMFA = %v, nil, want an error", got)
		}
		if got {
			t.Errorf("the answer beside the error is %v, want false", got)
		}
		tenants, err := r.l.TenantsRequiringMFA(context.Background(), alice)
		if err == nil {
			t.Fatalf("TenantsRequiringMFA = %+v, nil, want an error", tenants)
		}
		if len(tenants.Tenants) != 0 || tenants.Platform {
			t.Errorf("the answer beside the error is %+v, want empty", tenants)
		}
	})

	t.Run("no settings store has no requirement it could turn on", func(t *testing.T) {
		r := newRig(t)
		r.members.setRow(authn.Membership{Account: alice, Tenant: acme, Active: true})
		got, err := r.l.RequiresMFA(context.Background(), alice)
		if err != nil || got {
			t.Errorf("RequiresMFA = %v, %v, want false and no error", got, err)
		}
		tenants, err := r.l.TenantsRequiringMFA(context.Background(), alice)
		if err != nil || len(tenants.Tenants) != 0 || tenants.Platform {
			t.Errorf("TenantsRequiringMFA = %+v, %v, want empty and no error", tenants, err)
		}
	})
}
