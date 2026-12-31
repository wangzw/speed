package admin

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/vislake/speed/pkg/audit"
	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/authntest"
	"github.com/vislake/speed/pkg/authz"
	"github.com/vislake/speed/pkg/authz/guard"
	"github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/event"
	"github.com/vislake/speed/pkg/feature"
	speedhttp "github.com/vislake/speed/pkg/http"
	"github.com/vislake/speed/pkg/i18n"
	"github.com/vislake/speed/pkg/log"
	"github.com/vislake/speed/pkg/notification"
	"github.com/vislake/speed/pkg/tenant"
)

// TestEndpointsMustBeGuarded checks that Init refuses to start unless every
// configured endpoint is declared by the entry point, resolves a tenant and
// is covered by the tenant admission layer, and names the endpoint and the
// missing layer.
func TestEndpointsMustBeGuarded(t *testing.T) {
	twoEndpoints := `{"credential": {"admin": {"endpoints": ["api", "admin"]}}}`
	both := map[string]bool{"api": true, "admin": true}
	onlyAPI := map[string]bool{"api": true}

	t.Run("both layers guarding every endpoint starts", func(t *testing.T) {
		err := assembly{
			body: twoEndpoints, router: newStubRouter("api", "admin"), resolving: both, covered: both,
		}.drive(t, core.StageStart)
		if err != nil {
			t.Fatalf("the drive failed: %v", err)
		}
	})

	for name, tc := range map[string]struct {
		a        assembly
		wantText []string
	}{
		"an endpoint the tenant resolution layer does not guard": {
			a: assembly{
				body: twoEndpoints, router: newStubRouter("api", "admin"), resolving: onlyAPI, covered: both,
			},
			wantText: []string{`"admin"`, "tenant resolution layer"},
		},
		"an endpoint the tenant admission layer does not cover": {
			a: assembly{
				body: twoEndpoints, router: newStubRouter("api", "admin"), resolving: both, covered: onlyAPI,
			},
			wantText: []string{`"admin"`, "tenant admission layer", "any signed-in user could create credentials in any tenant"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			err := tc.a.drive(t, core.StageInit)
			if !errors.Is(err, authn.ErrInvalidConfig) {
				t.Fatalf("the drive ended with %v, want authn.ErrInvalidConfig", err)
			}
			for _, want := range tc.wantText {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("the failure %q does not contain %q", err.Error(), want)
				}
			}
		})
	}

	t.Run("an endpoint the entry point does not declare", func(t *testing.T) {
		err := assembly{body: `{"credential": {"admin": {"endpoints": ["api", "ghost"]}}}`}.drive(t, core.StageInit)
		if !errors.Is(err, authz.ErrUnknownEndpoint) {
			t.Fatalf("the drive ended with %v, want authz.ErrUnknownEndpoint", err)
		}
		if !strings.Contains(err.Error(), "ghost") {
			t.Fatalf("the failure does not name the endpoint: %v", err)
		}
	})

	t.Run("no entry point", func(t *testing.T) {
		err := assembly{noRouter: true}.drive(t, core.StageInit)
		if !errors.Is(err, authz.ErrNoRouter) {
			t.Fatalf("the drive ended with %v, want authz.ErrNoRouter", err)
		}
		if !strings.Contains(err.Error(), ModuleName) {
			t.Fatalf("the failure does not name the module: %v", err)
		}
	})

	t.Run("no tenant administration guard", func(t *testing.T) {
		err := assembly{noRouteGuard: true}.drive(t, core.StageInit)
		if err == nil {
			t.Fatal("the drive started without the tenant administration guard")
		}
		if !strings.Contains(err.Error(), ModuleName) || !strings.Contains(err.Error(), "tenant administration guard") {
			t.Fatalf("the failure does not name the module and the missing guard: %v", err)
		}
	})
}

// tokenTypes names each token by its type: a token is a typed nil pointer,
// which %v prints as <nil>.
func tokenTypes(tokens []core.Token) []string {
	names := make([]string, len(tokens))
	for i, token := range tokens {
		names[i] = reflect.TypeOf(token).String()
	}
	return names
}

// TestModuleDescriptor checks what the descriptor requires, resources and
// delivers, how it prepares, and that every required capability is needed.
func TestModuleDescriptor(t *testing.T) {
	m := Module()
	if m.Name != ModuleName || ModuleName != "credential.admin" || ConfigNamespace != ModuleName {
		t.Errorf("module name %q, constants %q and %q, want credential.admin throughout",
			m.Name, ModuleName, ConfigNamespace)
	}
	if len(m.Provides) != 0 {
		t.Errorf("Provides = %+v, want none: this module delivers no capability", m.Provides)
	}

	wantRequired := []core.Token{
		(*credential.Credentials)(nil), (*credential.Authorizer)(nil), (*guard.Guard)(nil),
		(*authn.SignupVerification)(nil), (*authn.ScopeGuard)(nil), (*authn.Memberships)(nil),
		(*tenant.EndpointTenancy)(nil), (*audit.Audit)(nil), (*config.Reader)(nil),
	}
	var required, optional []core.Token
	for _, r := range m.Requires {
		if r.Optional {
			optional = append(optional, r.Token)
		} else {
			required = append(required, r.Token)
		}
	}
	if !slices.Equal(required, wantRequired) {
		t.Errorf("required = %v, want %v", tokenTypes(required), tokenTypes(wantRequired))
	}
	wantOptional := []core.Token{
		(*log.Logger)(nil),
		(*event.Bus)(nil), (*notification.Dispatcher)(nil), (*tenant.Catalog)(nil),
		(*i18n.Resolver)(nil), (*i18n.Localizer)(nil),
	}
	if !slices.Equal(optional, wantOptional) {
		t.Errorf("optional = %v, want the logger and the five notification seams %v",
			tokenTypes(optional), tokenTypes(wantOptional))
	}
	for _, r := range m.Requires {
		switch r.Token {
		case (*authz.Seeder)(nil), (*authz.Reconciler)(nil):
			t.Errorf("the descriptor requires %v: a management surface grants no permission to a role", r.Token)
		}
	}

	var scopes []speedhttp.Scope
	var operationSets int
	for _, r := range m.Resources {
		switch v := r.(type) {
		case speedhttp.Spec:
			scopes = append(scopes, v.Scope)
		case speedhttp.Operations:
			operationSets++
		}
	}
	slices.Sort(scopes)
	if !slices.Equal(scopes, []speedhttp.Scope{"", speedhttp.ScopeTenants}) || operationSets != 2 {
		t.Errorf("the descriptor carries specs of the scopes %q and %d operation sets, want one spec "+
			"each of the self-service (empty) and the tenants scope and two operation sets", scopes, operationSets)
	}

	t.Run("Prepare states enabled", func(t *testing.T) {
		reader := authntest.ConfigReader(t, m, endpointsBody)
		reg := core.New()
		reg.Register(config.Module())
		reg.Supply(reader, config.ModuleName)
		got, err := m.Prepare(t.Context(), reg)
		if err != nil {
			t.Fatalf("Prepare: %v", err)
		}
		if got != (core.Enablement{State: core.StateEnabled}) {
			t.Errorf("Prepare = %+v, want the enabled stance alone", got)
		}
	})

	t.Run("importing the package registers the module with the process", func(t *testing.T) {
		if _, ok := core.ProcessRegistry.Lookup(ModuleName); !ok {
			t.Fatalf("the process registry holds no module named %s", ModuleName)
		}
	})

	for name, missing := range map[string]assembly{
		"no credentials":  {noCredentials: true},
		"no authorizer":   {noAuthorizer: true},
		"no guard":        {noGuard: true},
		"no verification": {noVerification: true},
		"no scope guard":  {noScope: true},
		"no memberships":  {noMemberships: true},
		"no tenancy":      {noTenancy: true},
		"no audit":        {noAudit: true},
	} {
		t.Run("a missing capability fails resolution: "+name, func(t *testing.T) {
			var built any
			a := missing
			a.record = &built
			err := a.drive(t, core.StageNew)
			if !errors.Is(err, core.ErrMissingProvider) {
				t.Fatalf("the drive ended with %v, want ErrMissingProvider", err)
			}
			if built != nil {
				t.Error("an instance was constructed before resolution failed")
			}
		})
	}
}

// TestFeatureDeclared checks that the module declares the credential.admin
// feature exactly once.
func TestFeatureDeclared(t *testing.T) {
	want := feature.Spec{Name: "credential.admin"}
	var got []feature.Spec
	for _, r := range Module().Resources {
		if s, ok := r.(feature.Spec); ok {
			got = append(got, s)
		}
	}
	if len(got) != 1 || got[0] != want {
		t.Fatalf("the module declares %+v, want exactly %+v", got, want)
	}
}

// TestMessageCatalogsAlign checks that every locale file carries the same
// keys, which are exactly the permission descriptions, the audit action titles
// and the notification texts this module declares, each with text.
func TestMessageCatalogsAlign(t *testing.T) {
	want := map[string]bool{}
	for _, key := range permissionSpec().DescriptionKeys {
		want[key] = true
	}
	for _, term := range vocabulary().Actions {
		want[term.TitleKey] = true
	}
	for _, key := range notificationMessageKeys() {
		want[key] = true
	}
	if len(want) != 21 {
		t.Fatalf("the module declares %d message keys, want 2 permission descriptions, 9 action titles "+
			"and 10 notification texts", len(want))
	}

	var catalogs []i18n.Catalog
	for _, r := range Module().Resources {
		if c, ok := r.(i18n.Catalog); ok {
			catalogs = append(catalogs, c)
		}
	}
	if len(catalogs) != 1 {
		t.Fatalf("the descriptor carries %d catalogs, want 1", len(catalogs))
	}
	names, err := fs.Glob(catalogs[0].FS, catalogs[0].Pattern)
	if err != nil {
		t.Fatalf("the catalog pattern %q is malformed: %v", catalogs[0].Pattern, err)
	}
	if !slices.Equal(names, []string{"locales/en-US.json", "locales/zh-CN.json"}) {
		t.Fatalf("the catalog holds %v, want en-US and zh-CN", names)
	}
	for _, name := range names {
		raw, err := fs.ReadFile(catalogs[0].FS, name)
		if err != nil {
			t.Fatalf("reading %s: %v", name, err)
		}
		var entries map[string]string
		if err := json.Unmarshal(raw, &entries); err != nil {
			t.Fatalf("%s is not a JSON object of message text: %v", name, err)
		}
		for key := range want {
			if strings.TrimSpace(entries[key]) == "" {
				t.Errorf("%s carries no text for %q", name, key)
			}
		}
		for key := range entries {
			if !want[key] {
				t.Errorf("%s carries %q, which this module declares no use for", name, key)
			}
		}
	}
}

// TestNoRoutesWithoutModule checks that an assembly holding the credential
// capabilities but not this module registers no credential route on the entry
// point.
func TestNoRoutesWithoutModule(t *testing.T) {
	router := newStubRouter("api")
	reg := core.New()
	reg.Register(standIn("stand-in.credentials", &stubCredentials{}, (*credential.Credentials)(nil)))
	reg.Register(standIn("stand-in.authorizer", &stubAuthorizer{}, (*credential.Authorizer)(nil)))
	reg.Register(standIn("stand-in.router", router, (*speedhttp.Router)(nil)))
	if _, ok := reg.Lookup(ModuleName); ok {
		t.Fatalf("the registry holds %s, want an assembly without it", ModuleName)
	}
	err := reg.Drive(t.Context(), core.Drive{
		Depth:        core.StageStart,
		Participants: []string{"stand-in.credentials", "stand-in.authorizer", "stand-in.router"},
		Action:       func(context.Context, *core.Registry) error { return nil },
	})
	if err != nil {
		t.Fatalf("the drive failed: %v", err)
	}
	if got := router.routesOnAny(); len(got) != 0 {
		t.Fatalf("the entry point carries %v, want no route without the module", got)
	}
}
