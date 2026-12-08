package admin

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"github.com/vislake/speed/pkg/audit"
	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/authntest"
	"github.com/vislake/speed/pkg/authz"
	"github.com/vislake/speed/pkg/authz/authztest"
	"github.com/vislake/speed/pkg/authz/guard"
	"github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/core"
	speedhttp "github.com/vislake/speed/pkg/http"
	"github.com/vislake/speed/pkg/log"
	"github.com/vislake/speed/pkg/tenant"
)

const managementBody = `{"authz": {"admin": {"endpoints": ["public"]}}}`

func recordingModule(record *any) core.Module {
	m := Module()
	inner := m.New
	m.New = func(ctx context.Context, reg *core.Registry) (any, error) {
		instance, err := inner(ctx, reg)
		if err != nil {
			return nil, err
		}
		*record = instance
		return instance, nil
	}
	return m
}

type managementAssembly struct {
	body                                                              string
	noManager, noCatalog, noGuard, noAudit, noVerification, noSubject bool
	manager                                                           authz.Manager
	catalog                                                           authz.Catalog
	subject                                                           authz.SubjectPermissions
	verification                                                      authn.SignupVerification
	noRouter                                                          bool
	router                                                            speedhttp.Router
	gate                                                              authz.Gate
	writeGuard                                                        authz.WriteGuard
	identities                                                        authz.AccountIdentityReader
	roster                                                            tenant.Catalog
	logger                                                            *slog.Logger
	record                                                            *any
}

func (a managementAssembly) drive(t *testing.T, depth core.Stage, action func(ctx context.Context, reg *core.Registry) error) error {
	t.Helper()
	body := a.body
	if body == "" {
		body = managementBody
	}
	module := Module()
	if a.record != nil {
		module = recordingModule(a.record)
	}
	reader := authntest.ConfigReader(t, module, body)

	reg := core.New()
	reg.Register(config.Module())
	reg.Supply(reader, config.ModuleName)
	names := []string{ModuleName}
	reg.Register(module)

	if !a.noManager {
		m := a.manager
		if m == nil {
			m = &stubManager{}
		}
		reg.Register(standIn("stand-in.manager", m, (*authz.Manager)(nil)))
		names = append(names, "stand-in.manager")
	}
	if !a.noCatalog {
		c := a.catalog
		if c == nil {
			c = newStubCatalog()
		}
		reg.Register(standIn("stand-in.catalog", c, (*authz.Catalog)(nil)))
		names = append(names, "stand-in.catalog")
	}
	if !a.noGuard {
		reg.Register(standIn("stand-in.guard", &stubGuard{allow: true}, (*guard.Guard)(nil)))
		names = append(names, "stand-in.guard")
	}
	if !a.noAudit {
		reg.Register(standIn("stand-in.audit", &recordingAudit{}, (*audit.Audit)(nil)))
		names = append(names, "stand-in.audit")
	}
	if !a.noVerification {
		v := a.verification
		if v == nil {
			v = &fakeSignupVerification{}
		}
		reg.Register(standIn("stand-in.verification", v, (*authn.SignupVerification)(nil)))
		names = append(names, "stand-in.verification")
	}
	if !a.noSubject {
		s := a.subject
		if s == nil {
			s = &stubSubjectPermissions{}
		}
		reg.Register(standIn("stand-in.subject", s, (*authz.SubjectPermissions)(nil)))
		names = append(names, "stand-in.subject")
	}
	logger := a.logger
	if logger == nil {
		logger = (&logBuffer{}).logger()
	}
	reg.Register(standIn("stand-in.logger", loggerStub{logger: logger}, (*log.Logger)(nil)))
	names = append(names, "stand-in.logger")
	if !a.noRouter {
		router := a.router
		if router == nil {
			router = newStubRouter("public")
		}
		reg.Register(standIn("stand-in.router", router, (*speedhttp.Router)(nil)))
		names = append(names, "stand-in.router")
	}
	if a.gate != nil {
		reg.Register(standIn("stand-in.gate", a.gate, (*authz.Gate)(nil)))
		names = append(names, "stand-in.gate")
	}
	if a.writeGuard != nil {
		reg.Register(standIn("stand-in.write-guard", a.writeGuard, (*authz.WriteGuard)(nil)))
		names = append(names, "stand-in.write-guard")
	}
	if a.identities != nil {
		reg.Register(standIn("stand-in.identities", a.identities, (*authz.AccountIdentityReader)(nil)))
		names = append(names, "stand-in.identities")
	}
	if a.roster != nil {
		reg.Register(standIn("stand-in.roster", a.roster, (*tenant.Catalog)(nil)))
		names = append(names, "stand-in.roster")
	}
	if action == nil {
		action = func(context.Context, *core.Registry) error { return nil }
	}
	return reg.Drive(t.Context(), core.Drive{Depth: depth, Participants: names, Action: action})
}

func productOfAssembly(t *testing.T, instance any) *product {
	t.Helper()
	p, ok := instance.(*product)
	if !ok || p == nil {
		t.Fatalf("the built instance is %T, not this module's product", instance)
	}
	return p
}

// TestTheAssemblyTakesUpItsDependenciesAtTheStageThatReadsThem checks that the assembly takes up its dependencies at the stage that reads them.
func TestTheAssemblyTakesUpItsDependenciesAtTheStageThatReadsThem(t *testing.T) {
	manager := &stubManager{}
	catalog := newStubCatalog(authz.PermissionRoleRead)
	gate := authztest.NewGate()
	logger := (&logBuffer{}).logger()

	t.Run("New takes the manager, the catalog and the subject read up", func(t *testing.T) {
		var instance any
		subject := &stubSubjectPermissions{}
		err := managementAssembly{
			manager: manager, catalog: catalog, subject: subject, record: &instance,
		}.drive(t, core.StageNew, nil)
		if err != nil {
			t.Fatalf("the drive failed: %v", err)
		}
		p := productOfAssembly(t, instance)
		if any(p.manager) != any(manager) {
			t.Errorf("New took up manager %v, want the delivered %v", p.manager, manager)
		}
		if any(p.catalog) != any(catalog) {
			t.Errorf("New took up catalog %v, want the delivered %v", p.catalog, catalog)
		}
		if any(p.subject) != any(subject) {
			t.Errorf("New took up the permission read %v, want the delivered %v", p.subject, subject)
		}
	})

	t.Run("Init takes the entry point and the optional surface up", func(t *testing.T) {
		router := newStubRouter("public")
		var instance any
		err := managementAssembly{
			manager: manager, catalog: catalog, router: router,
			gate: gate, logger: logger, record: &instance,
		}.drive(t, core.StageInit, nil)
		if err != nil {
			t.Fatalf("the drive failed: %v", err)
		}
		p := productOfAssembly(t, instance)
		if p.gate == nil || any(p.gate) != any(gate) {
			t.Errorf("Init took up the declaration surface %v, want the delivered %v", p.gate, gate)
		}
		if p.logger != logger {
			t.Errorf("Init took up logger %v, want the delivered %v", p.logger, logger)
		}
		if got := router.endpoint("public").registered(); len(got) == 0 {
			t.Error("Init mounted no route on the delivered entry point")
		}
	})

	t.Run("Init takes the optional account-identity reader up", func(t *testing.T) {
		reader := &stubIdentityReader{}
		var instance any
		err := managementAssembly{identities: reader, record: &instance}.drive(t, core.StageInit, nil)
		if err != nil {
			t.Fatalf("the drive failed: %v", err)
		}
		p := productOfAssembly(t, instance)
		if any(p.identities) != any(reader) {
			t.Errorf("Init took up identity reader %v, want the delivered %v", p.identities, reader)
		}
	})

	t.Run("the absent identity reader leaves the seam nil", func(t *testing.T) {
		var instance any
		err := managementAssembly{record: &instance}.drive(t, core.StageInit, nil)
		if err != nil {
			t.Fatalf("the drive failed: %v", err)
		}
		if p := productOfAssembly(t, instance); p.identities != nil {
			t.Errorf("the product holds an identity reader the assembly did not deliver: %v", p.identities)
		}
	})

	t.Run("the optional surface is not taken up before Init", func(t *testing.T) {
		var instance any
		err := managementAssembly{
			manager: manager, catalog: catalog, gate: gate, logger: logger, record: &instance,
		}.drive(t, core.StageNew, nil)
		if err != nil {
			t.Fatalf("the drive failed: %v", err)
		}
		p := productOfAssembly(t, instance)
		if p.gate != nil {
			t.Error("New took up the declaration surface: it is taken up at Init")
		}
		if p.logger == logger {
			t.Error("New took up the delivered logger: the logging capability is taken up at Init")
		}
	})
}

// TestAMissingRequiredCapabilityFailsResolution checks that a missing required capability fails resolution.
func TestAMissingRequiredCapabilityFailsResolution(t *testing.T) {
	for name, missing := range map[string]managementAssembly{
		"no manager":      {noManager: true},
		"no catalog":      {noCatalog: true},
		"no guard":        {noGuard: true},
		"no audit":        {noAudit: true},
		"no verification": {noVerification: true},
		"no subject":      {noSubject: true},
	} {
		t.Run(name, func(t *testing.T) {
			var built any
			a := missing
			a.record = &built
			err := a.drive(t, core.StageNew, nil)
			if !errors.Is(err, core.ErrMissingProvider) {
				t.Fatalf("the drive ended with %v, want ErrMissingProvider", err)
			}
			if built != nil {
				t.Error("an instance was constructed before resolution failed")
			}
		})
	}
}

// TestNoEntryPointIsErrNoRouter checks that no entry point fails with ErrNoRouter.
func TestNoEntryPointIsErrNoRouter(t *testing.T) {
	err := managementAssembly{noRouter: true}.drive(t, core.StageInit, nil)
	if !errors.Is(err, authz.ErrNoRouter) {
		t.Fatalf("the drive ended with %v, want authz.ErrNoRouter", err)
	}
	if err == nil || !strings.Contains(err.Error(), ModuleName) {
		t.Fatalf("the failure does not name the module: %v", err)
	}
}

// TestAnUnknownEndpointIsErrUnknownEndpoint checks that an unknown endpoint fails with ErrUnknownEndpoint.
func TestAnUnknownEndpointIsErrUnknownEndpoint(t *testing.T) {
	body := `{"authz": {"admin": {"endpoints": ["public", "ghost"]}}}`
	err := managementAssembly{body: body}.drive(t, core.StageInit, nil)
	if !errors.Is(err, authz.ErrUnknownEndpoint) {
		t.Fatalf("the drive ended with %v, want authz.ErrUnknownEndpoint", err)
	}
	if err == nil || !strings.Contains(err.Error(), "ghost") {
		t.Fatalf("the failure does not name the endpoint: %v", err)
	}
}

// TestARealRegistryMountsEveryManagementRouteAndDeliversNothing checks that a real registry mounts every management route and delivers nothing.
func TestARealRegistryMountsEveryManagementRouteAndDeliversNothing(t *testing.T) {
	router := newStubRouter("public")
	gate := authztest.NewGate()
	if err := (managementAssembly{router: router, gate: gate}).drive(t, core.StageStart, nil); err != nil {
		t.Fatalf("the drive failed: %v", err)
	}
	if provides := Module().Provides; len(provides) != 0 {
		t.Errorf("Provides = %+v, want none: this module delivers no capability", provides)
	}

	want := map[mountedRoute]bool{
		{http.MethodGet, "/api/v1/system/permissions"}:                                       true,
		{http.MethodGet, "/api/v1/system/tenants/:tenant/roles"}:                             true,
		{http.MethodPut, "/api/v1/system/tenants/:tenant/roles/:role"}:                       true,
		{http.MethodDelete, "/api/v1/system/tenants/:tenant/roles/:role"}:                    true,
		{http.MethodGet, "/api/v1/system/tenants/:tenant/roles/:role/grants"}:                true,
		{http.MethodPut, "/api/v1/system/tenants/:tenant/roles/:role/grants/:permission"}:    true,
		{http.MethodDelete, "/api/v1/system/tenants/:tenant/roles/:role/grants/:permission"}: true,
		{http.MethodGet, "/api/v1/system/tenants/:tenant/bindings"}:                          true,
		{http.MethodGet, "/api/v1/system/tenants/:tenant/bindings/:account"}:                 true,
		{http.MethodPut, "/api/v1/system/tenants/:tenant/bindings/:account/:role"}:           true,
		{http.MethodDelete, "/api/v1/system/tenants/:tenant/bindings/:account/:role"}:        true,
	}
	got := router.endpoint("public").registered()
	if len(got) != len(want) {
		t.Fatalf("mounted %d routes (%v), want %d", len(got), got, len(want))
	}
	for _, r := range got {
		if !want[r] {
			t.Errorf("unexpected route %s %s", r.method, r.path)
		}
		if !gate.IsOpen(r.method, r.path) {
			t.Errorf("the route %s %s was not declared open", r.method, r.path)
		}
	}
}
