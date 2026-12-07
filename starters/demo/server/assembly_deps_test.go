package main

import (
	"reflect"
	"slices"
	"testing"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/authorize"
	"github.com/vislake/speed/pkg/authn/invite"
	authnworkload "github.com/vislake/speed/pkg/authn/workload"
	"github.com/vislake/speed/pkg/core"
	tenantcatalog "github.com/vislake/speed/pkg/tenant/catalog"
)

// TestTheDemoAssemblyProvidesWhatTheInvitationModuleRequires holds that the catalog module satisfies
// the invitation module's tenant description requirement.
func TestTheDemoAssemblyProvidesWhatTheInvitationModuleRequires(t *testing.T) {
	t.Parallel()
	invitation, ok := core.ProcessRegistry.Lookup(invite.ModuleName)
	if !ok {
		t.Fatalf("the demo build registers no %q", invite.ModuleName)
	}
	requires := false
	for _, requirement := range invitation.Requires {
		if requirement.Token == (*authn.TenantDescriptionResolver)(nil) && !requirement.Optional {
			requires = true
		}
	}
	if !requires {
		t.Fatalf("%q does not require authn.TenantDescriptionResolver", invite.ModuleName)
	}

	catalog, ok := core.ProcessRegistry.Lookup(tenantcatalog.ModuleName)
	if !ok {
		t.Fatalf("the demo build registers no %q", tenantcatalog.ModuleName)
	}
	provides := false
	for _, provision := range catalog.Provides {
		if provision.Token == (*authn.TenantDescriptionResolver)(nil) {
			provides = true
		}
	}
	if !provides {
		t.Errorf("%q does not deliver authn.TenantDescriptionResolver", tenantcatalog.ModuleName)
	}
	if !slices.Contains(baselineServe, invite.ModuleName) {
		t.Errorf("the serve roster does not name %q", invite.ModuleName)
	}
	if !slices.Contains(baselineServe, tenantcatalog.ModuleName) {
		t.Errorf("the serve roster does not name %q", tenantcatalog.ModuleName)
	}
}

// TestTheDemoAssemblyProvidesWhatTheWorkloadModuleRequires holds that the host resolver satisfies the
// workload exchange's required seam, and that the capability ceiling names both modules.
func TestTheDemoAssemblyProvidesWhatTheWorkloadModuleRequires(t *testing.T) {
	t.Parallel()
	exchange, ok := core.ProcessRegistry.Lookup(authnworkload.ModuleName)
	if !ok {
		t.Fatalf("the demo build registers no %q", authnworkload.ModuleName)
	}
	requires := false
	for _, requirement := range exchange.Requires {
		if requirement.Token == (*authn.WorkloadResolver)(nil) && !requirement.Optional {
			requires = true
		}
	}
	if !requires {
		t.Fatalf("%q does not require authn.WorkloadResolver", authnworkload.ModuleName)
	}

	resolver, ok := core.ProcessRegistry.Lookup(demoWorkloadModuleName)
	if !ok {
		t.Fatalf("the demo build registers no %q", demoWorkloadModuleName)
	}
	provides := false
	for _, provision := range resolver.Provides {
		if provision.Token == (*authn.WorkloadResolver)(nil) && provision.Exclusive {
			provides = true
		}
	}
	if !provides {
		t.Errorf("%q does not exclusively deliver authn.WorkloadResolver", demoWorkloadModuleName)
	}
	for _, name := range []string{authnworkload.ModuleName, demoWorkloadModuleName} {
		if !slices.Contains(capabilityModules, name) {
			t.Errorf("capabilityModules does not name %q", name)
		}
	}
}

// TestTheDemoAssemblyProvidesWhatTheAuthorizeModuleRequires holds that the
// serve assembly satisfies every required capability of authn.authorize,
// either through the baseline roster or through the stack's kv and event
// backends.
func TestTheDemoAssemblyProvidesWhatTheAuthorizeModuleRequires(t *testing.T) {
	t.Parallel()
	authorizeModule, ok := core.ProcessRegistry.Lookup(authorize.ModuleName)
	if !ok {
		t.Fatalf("the demo build registers no %q", authorize.ModuleName)
	}
	if !slices.Contains(baselineServe, authorize.ModuleName) {
		t.Fatalf("baselineServe does not name %q", authorize.ModuleName)
	}

	roster := slices.Clone(baselineServe)
	for _, stack := range stacks {
		roster = append(roster, stack.kv, stack.event)
	}
	type servedProvision struct {
		token  core.Token
		module string
	}
	var provided []servedProvision
	for _, name := range roster {
		module, ok := core.ProcessRegistry.Lookup(name)
		if !ok {
			t.Errorf("the serve roster names %q, which no module registers", name)
			continue
		}
		for _, provision := range module.Provides {
			provided = append(provided, servedProvision{token: provision.Token, module: name})
		}
	}
	provider := func(token core.Token) string {
		for _, entry := range provided {
			if reflect.DeepEqual(entry.token, token) {
				return entry.module
			}
		}
		return ""
	}

	for _, requirement := range authorizeModule.Requires {
		if requirement.Optional {
			continue
		}
		if provider(requirement.Token) == "" {
			t.Errorf("the serve assembly provides no %T, which %q requires", requirement.Token, authorize.ModuleName)
		}
	}
	memberships := provider((*authn.Memberships)(nil))
	if memberships == "" {
		t.Fatalf("the serve assembly provides no authn.Memberships, which %q requires for the consent tenants",
			authorize.ModuleName)
	}
	if !slices.Contains(baselineServe, memberships) {
		t.Errorf("authn.Memberships comes from %q, which baselineServe does not name: the demo is not "+
			"the platform baseline for this capability", memberships)
	}
}
