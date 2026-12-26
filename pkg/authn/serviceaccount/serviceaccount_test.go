package serviceaccount

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/vislake/speed/pkg/audit"
	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/internal/bearer"
	"github.com/vislake/speed/pkg/authn/internal/grant"
	"github.com/vislake/speed/pkg/authn/internal/mount"
	pkgclock "github.com/vislake/speed/pkg/clock"
	"github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/db"
	"github.com/vislake/speed/pkg/event"
	"github.com/vislake/speed/pkg/feature"
	speedhttp "github.com/vislake/speed/pkg/http"
	"github.com/vislake/speed/pkg/i18n"
	"github.com/vislake/speed/pkg/log"
	"github.com/vislake/speed/pkg/settings"
)

// TestTheDescriptorDeclaresTheModuleSurface checks the descriptor's name,
// requirements, provisions, resources and Prepare.
func TestTheDescriptorDeclaresTheModuleSurface(t *testing.T) {
	m := Module()
	if m.Name != "authn.serviceaccount" {
		t.Errorf("Module().Name = %q, want authn.serviceaccount", m.Name)
	}
	wantRequires := map[core.Token]bool{
		core.Token((*db.Database)(nil)):              false,
		core.Token((*mount.Mounter)(nil)):            false,
		core.Token((*authn.Accounts)(nil)):           false,
		core.Token((*authn.AccountAdmin)(nil)):       false,
		core.Token((*authn.Memberships)(nil)):        false,
		core.Token((*authn.Sessions)(nil)):           false,
		core.Token((*authn.Tokens)(nil)):             false,
		core.Token((*authn.Throttle)(nil)):           false,
		core.Token((*authn.SignupVerification)(nil)): false,
		core.Token((*audit.Audit)(nil)):              false,
		core.Token((*grant.Registrar)(nil)):          false,
		core.Token((*bearer.Registrar)(nil)):         false,
		core.Token((*settings.Store)(nil)):           true,
		core.Token((*event.Bus)(nil)):                true,
		core.Token((*log.Logger)(nil)):               true,
		core.Token((*pkgclock.Clock)(nil)):           true,
	}
	if len(m.Requires) != len(wantRequires) {
		t.Errorf("Module() has %d requirements, want %d", len(m.Requires), len(wantRequires))
	}
	for _, req := range m.Requires {
		optional, ok := wantRequires[req.Token]
		if !ok {
			t.Errorf("unexpected requirement %v", req.Token)
			continue
		}
		if req.Optional != optional {
			t.Errorf("requirement %v optional=%v, want %v", req.Token, req.Optional, optional)
		}
		delete(wantRequires, req.Token)
	}
	if len(wantRequires) != 0 {
		t.Errorf("missing requirements: %v", wantRequires)
	}
	if len(m.Provides) != 2 {
		t.Fatalf("Module() provides %d capabilities, want ServiceAccounts and AccountLifecycle", len(m.Provides))
	}
	for _, p := range m.Provides {
		switch p.Token {
		case core.Token((*authn.ServiceAccounts)(nil)):
			if !p.Exclusive {
				t.Error("ServiceAccounts is not delivered exclusively")
			}
		case core.Token((*authn.AccountLifecycle)(nil)):
			if p.Exclusive {
				t.Error("AccountLifecycle is delivered exclusively, want non-exclusive")
			}
		default:
			t.Errorf("unexpected provision %v", p.Token)
		}
	}
	var specs []speedhttp.Spec
	var features []feature.Spec
	hasSchema, hasSettings, hasMigrations := false, false, false
	for _, resource := range m.Resources {
		switch value := resource.(type) {
		case speedhttp.Spec:
			specs = append(specs, value)
		case feature.Spec:
			features = append(features, value)
		case config.Schema:
			hasSchema = value.Namespace == ModuleName
		case settings.Schema:
			hasSettings = value.Namespace == ModuleName
		case db.Migrations:
			hasMigrations = value.FS != nil
		case i18n.Catalog:
		case []byte:
			t.Errorf("Module() declares unexpected raw []byte resource")
		case audit.Vocabulary:
		default:
			t.Errorf("Module() declares a resource of unexpected type %T", resource)
		}
	}
	if !hasSchema || !hasSettings || !hasMigrations {
		t.Errorf("resources schema=%v settings=%v migrations=%v, want all three", hasSchema, hasSettings, hasMigrations)
	}
	if len(specs) != 2 {
		t.Fatalf("Module() declares %d specs, want the platform and tenant specs", len(specs))
	}
	wantSpecs := map[speedhttp.Scope]struct {
		endpoint string
		prefix   string
		version  string
		document []byte
	}{
		speedhttp.ScopeSystem:  {"admin", "api", "v1", platformFragment},
		speedhttp.ScopeTenants: {"api", "api", "v1", tenantsFragment},
	}
	for _, spec := range specs {
		want, ok := wantSpecs[spec.Scope]
		if !ok {
			t.Errorf("unofficial scope %v on a spec", spec.Scope)
			continue
		}
		if spec.Endpoint != want.endpoint || spec.Prefix != want.prefix || spec.Version != want.version {
			t.Errorf("the %v spec is endpoint=%q prefix=%q version=%q, want %q %q %q",
				spec.Scope, spec.Endpoint, spec.Prefix, spec.Version, want.endpoint, want.prefix, want.version)
		}
		if !slices.Equal(spec.Document, want.document) {
			t.Errorf("the %v spec does not embed its committed fragment", spec.Scope)
		}
	}
	if len(features) != 1 || features[0] != (feature.Spec{Name: "authn.serviceaccount"}) {
		t.Errorf("Module() declares features %+v, want the one static feature authn.serviceaccount", features)
	}
	if m.New == nil || m.Init == nil || m.Start == nil || m.Stop == nil {
		t.Error("Module() lacks a lifecycle stage")
	}
	if _, found := core.ProcessRegistry.Lookup("authn.serviceaccount"); !found {
		t.Error("the package did not register authn.serviceaccount in init")
	}
}

// contractOperation is one operation of the contract's route table.
type contractOperation struct {
	method string
	path   string
	id     string
}

var platformContractOperations = []contractOperation{
	{http.MethodGet, "/auth/service-accounts", "authn.serviceaccount.accounts.list"},
	{http.MethodPost, "/auth/service-accounts", "authn.serviceaccount.accounts.create"},
	{http.MethodGet, "/auth/service-accounts/{id}", "authn.serviceaccount.accounts.get"},
	{http.MethodPatch, "/auth/service-accounts/{id}", "authn.serviceaccount.accounts.patch"},
	{http.MethodDelete, "/auth/service-accounts/{id}", "authn.serviceaccount.accounts.delete"},
	{http.MethodPost, "/auth/service-accounts/{id}/status", "authn.serviceaccount.accounts.status"},
	{http.MethodGet, "/auth/service-accounts/{id}/secrets", "authn.serviceaccount.accounts.secrets.list"},
	{http.MethodPost, "/auth/service-accounts/{id}/secrets", "authn.serviceaccount.accounts.secrets.create"},
	{http.MethodDelete, "/auth/service-accounts/{id}/secrets/{secret}", "authn.serviceaccount.accounts.secrets.revoke"},
}

var tenantContractOperations = []contractOperation{
	{http.MethodGet, "/{tenant}/service-accounts", "authn.serviceaccount.tenant.accounts.list"},
	{http.MethodPost, "/{tenant}/service-accounts", "authn.serviceaccount.tenant.accounts.create"},
	{http.MethodGet, "/{tenant}/service-accounts/{id}", "authn.serviceaccount.tenant.accounts.get"},
	{http.MethodPatch, "/{tenant}/service-accounts/{id}", "authn.serviceaccount.tenant.accounts.patch"},
	{http.MethodDelete, "/{tenant}/service-accounts/{id}", "authn.serviceaccount.tenant.accounts.delete"},
	{http.MethodPost, "/{tenant}/service-accounts/{id}/status", "authn.serviceaccount.tenant.accounts.status"},
	{http.MethodGet, "/{tenant}/service-accounts/{id}/secrets", "authn.serviceaccount.tenant.accounts.secrets.list"},
	{http.MethodPost, "/{tenant}/service-accounts/{id}/secrets", "authn.serviceaccount.tenant.accounts.secrets.create"},
	{http.MethodDelete, "/{tenant}/service-accounts/{id}/secrets/{secret}", "authn.serviceaccount.tenant.accounts.secrets.revoke"},
}

var contractComponentNames = []string{
	"AuthnServiceAccount",
	"AuthnServiceAccountCreate",
	"AuthnServiceAccountPage",
	"AuthnServiceAccountPatch",
	"AuthnServiceAccountSecret",
	"AuthnServiceAccountSecretCreate",
	"AuthnServiceAccountSecretIssued",
	"AuthnServiceAccountSecretList",
	"AuthnServiceAccountStatus",
}

type fragmentDocument struct {
	Paths map[string]map[string]struct {
		OperationID string `json:"operationId"`
	} `json:"paths"`
	Components struct {
		Schemas map[string]json.RawMessage `json:"schemas"`
	} `json:"components"`
}

func decodeFragment(t *testing.T, what string, raw []byte) fragmentDocument {
	t.Helper()
	var doc fragmentDocument
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("decoding the %s fragment: %v", what, err)
	}
	return doc
}

// TestTheDeclaredOperationsCarryTheDesignedIDs holds each fragment's operation
// identifiers, HTTP methods and paths to the contract's route table.
func TestTheDeclaredOperationsCarryTheDesignedIDs(t *testing.T) {
	for _, group := range []struct {
		name string
		raw  []byte
		want []contractOperation
	}{
		{"platform", platformFragment, platformContractOperations},
		{"tenant", tenantsFragment, tenantContractOperations},
	} {
		doc := decodeFragment(t, group.name, group.raw)
		got := map[string]contractOperation{}
		for path, methods := range doc.Paths {
			for method, operation := range methods {
				got[operation.OperationID] = contractOperation{method: strings.ToUpper(method), path: path, id: operation.OperationID}
			}
		}
		if len(got) != len(group.want) {
			t.Errorf("%s fragment declares %d operations, want %d", group.name, len(got), len(group.want))
		}
		for _, want := range group.want {
			have, ok := got[want.id]
			if !ok {
				t.Errorf("%s fragment declares no operation %q", group.name, want.id)
				continue
			}
			if have.method != want.method || have.path != want.path {
				t.Errorf("%s operation %q is %s %s, want %s %s",
					group.name, want.id, have.method, have.path, want.method, want.path)
			}
		}
	}
}

// TestTheViewComponentNamesCarryTheModulePrefix holds both fragments' schema
// names to the nine contract component names, besides the shared Problem schema.
func TestTheViewComponentNamesCarryTheModulePrefix(t *testing.T) {
	want := slices.Sorted(slices.Values(contractComponentNames))
	for _, group := range []struct {
		name string
		raw  []byte
	}{
		{"platform", platformFragment},
		{"tenant", tenantsFragment},
	} {
		doc := decodeFragment(t, group.name, group.raw)
		got := make([]string, 0, len(doc.Components.Schemas))
		for name := range doc.Components.Schemas {
			if name == "Problem" {
				continue
			}
			got = append(got, name)
		}
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Errorf("%s fragment components = %v, want %v", group.name, got, want)
		}
	}
}

// TestEveryTenantOperationDeclaresAnEmpty404 checks that every tenant-group
// operation declares a 404 answer with no body.
func TestEveryTenantOperationDeclaresAnEmpty404(t *testing.T) {
	for _, operation := range tenantOperations {
		descriptor := operation.Descriptor()
		found := false
		for _, response := range descriptor.Responses {
			if response.Status != http.StatusNotFound {
				continue
			}
			found = true
			if response.Body != nil {
				t.Errorf("tenant operation %q declares a 404 with a body, want an empty 404", descriptor.ID)
			}
		}
		if !found {
			t.Errorf("tenant operation %q declares no 404 answer", descriptor.ID)
		}
	}
}
