package main

import (
	"slices"
	"testing"

	"github.com/vislake/speed/pkg/authn"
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
