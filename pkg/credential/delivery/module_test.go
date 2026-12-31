package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"go.opentelemetry.io/otel/metric/noop"

	"github.com/vislake/speed/pkg/audit"
	"github.com/vislake/speed/pkg/clock"
	"github.com/vislake/speed/pkg/clock/clocktest"
	hostconfig "github.com/vislake/speed/pkg/config"
	jsonformat "github.com/vislake/speed/pkg/config/format/json"
	filesource "github.com/vislake/speed/pkg/config/source/file"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/db"
	"github.com/vislake/speed/pkg/event"
	"github.com/vislake/speed/pkg/event/outbox"
	"github.com/vislake/speed/pkg/i18n"
	"github.com/vislake/speed/pkg/log"
	"github.com/vislake/speed/pkg/observability"
	"github.com/vislake/speed/pkg/quiesce"
	"github.com/vislake/speed/pkg/settings"
	"github.com/vislake/speed/pkg/tenant"
	"github.com/vislake/speed/pkg/tenant/catalog"
)

// moduleCarrier is a carrier that only has a kind; no other method is called.
type moduleCarrier struct {
	Carrier
	kind string
}

func (c moduleCarrier) Kind() string { return c.kind }

// moduleAssembly describes the command a module case assembles around the
// descriptor.
type moduleAssembly struct {
	// section is the module's configuration section; nil means an empty one.
	section map[string]any
	// without lists the required capabilities the case leaves out.
	without []core.Token
	extra   []core.Module
}

func moduleStandIn(name string, instance any, tokens ...core.Token) core.Module {
	provides := make([]core.Provision, len(tokens))
	for i, tk := range tokens {
		provides[i] = core.Provision{Token: tk, Exclusive: true}
	}
	return core.Module{
		Name:     name,
		Provides: provides,
		New:      func(context.Context, *core.Registry) (any, error) { return instance, nil },
	}
}

func carrierStandIn(name, kind string) core.Module {
	return core.Module{
		Name:     name,
		Provides: []core.Provision{{Token: (*Carrier)(nil)}},
		New: func(context.Context, *core.Registry) (any, error) {
			return moduleCarrier{kind: kind}, nil
		},
	}
}

// driveModule assembles the descriptor with the engine's database, the tenant
// catalogs and stand-ins for the credential capabilities, drives it to the
// init stage and runs action against the registry.
func driveModule(t *testing.T, e engine, a moduleAssembly, action func(ctx context.Context, reg *core.Registry) error) error {
	t.Helper()
	section := a.section
	if section == nil {
		section = map[string]any{}
	}
	body, err := json.Marshal(map[string]any{
		"db": map[string]any{e.section: map[string]any{
			"dsn":            e.locate(t),
			"encryption-key": tablesTestKey,
		}},
		"credential": map[string]any{"delivery": section},
	})
	if err != nil {
		t.Fatalf("encoding the configuration: %v", err)
	}
	locator := filepath.Join(t.TempDir(), "config.json")
	if err = os.WriteFile(locator, body, 0o600); err != nil {
		t.Fatalf("writing the primary config source: %v", err)
	}

	modules := []core.Module{e.module, catalog.Module(), Module()}
	standIns := []struct {
		name     string
		token    core.Token
		instance any
	}{
		{"stand-in.uses", (*credential.Uses)(nil), &shapeUses{}},
		{"stand-in.credentials", (*credential.Credentials)(nil), &shapeCredentials{}},
		{"stand-in.authorizer", (*credential.Authorizer)(nil), &shapeAuthorizer{}},
	}
	for _, s := range standIns {
		if !slices.ContainsFunc(a.without, func(tk core.Token) bool {
			return reflect.TypeOf(tk) == reflect.TypeOf(s.token)
		}) {
			modules = append(modules, moduleStandIn(s.name, s.instance, s.token))
		}
	}
	modules = append(modules, a.extra...)

	loading := core.New()
	loading.Register(jsonformat.Module())
	loading.Register(filesource.Module())
	loading.Register(core.Module{
		Name: "host",
		Resources: []any{hostconfig.HostIdentity{
			Prefix:         "SPEEDDELIVERYMODULETEST",
			DefaultLocator: (&url.URL{Scheme: "file", Path: locator}).String(),
		}},
	})
	reg := core.New()
	reg.Register(hostconfig.Module())
	names := make([]string, 0, len(modules))
	for _, m := range modules {
		loading.Register(m)
		reg.Register(m)
		names = append(names, m.Name)
	}
	reg.Supply(loadConfigQuietly(t, loading), hostconfig.ModuleName)
	return reg.Drive(t.Context(), core.Drive{
		Depth:        core.StageInit,
		Participants: names,
		Action:       action,
	})
}

// moduleProduct resolves the delivered Deliveries from reg as the module's
// product.
func moduleProduct(t *testing.T, reg *core.Registry) *product {
	t.Helper()
	deliveries, err := core.Resolve[Deliveries](reg)
	if err != nil {
		t.Fatalf("resolving Deliveries: %v", err)
	}
	p, ok := deliveries.(*product)
	if !ok {
		t.Fatalf("Deliveries is %T, want *product", deliveries)
	}
	return p
}

func hasRequirement(m core.Module, token core.Token, optional bool) bool {
	for _, r := range m.Requires {
		if reflect.TypeOf(r.Token) == reflect.TypeOf(token) && r.Optional == optional {
			return true
		}
	}
	return false
}

// descriptorResource returns the one resource of type T the descriptor
// declares, and fails the case when there is none or more than one.
func descriptorResource[T any](t *testing.T, m core.Module) T {
	t.Helper()
	var found []T
	for _, r := range m.Resources {
		if v, ok := r.(T); ok {
			found = append(found, v)
		}
	}
	if len(found) != 1 {
		var zero T
		t.Fatalf("the descriptor declares %d resources of type %T, want exactly one", len(found), zero)
	}
	return found[0]
}

// TestModuleDescriptor checks the module descriptor: its name, required and
// optional capabilities, the four capabilities it provides and the five
// resources it ships.
func TestModuleDescriptor(t *testing.T) {
	m := Module()
	if m.Name != ModuleName || ModuleName != "credential.delivery" {
		t.Errorf("Name = %q, ModuleName = %q, want credential.delivery", m.Name, ModuleName)
	}
	if settingsNamespace != ModuleName || configNamespace != ModuleName {
		t.Errorf("the namespaces are %q and %q, want %q", settingsNamespace, configNamespace, ModuleName)
	}

	required := map[string]core.Token{
		"Database":    (*db.Database)(nil),
		"Catalog":     (*tenant.Catalog)(nil),
		"TxCatalog":   (*catalog.TxCatalog)(nil),
		"Uses":        (*credential.Uses)(nil),
		"Credentials": (*credential.Credentials)(nil),
		"Authorizer":  (*credential.Authorizer)(nil),
	}
	optional := map[string]core.Token{
		"settings Store": (*settings.Store)(nil),
		"Clock":          (*clock.Clock)(nil),
		"MeterProvider":  (*observability.MeterProvider)(nil),
		"Logger":         (*log.Logger)(nil),
		"event Bus":      (*event.Bus)(nil),
		"Outbox":         (*outbox.Outbox)(nil),
		"Audit":          (*audit.Audit)(nil),
	}
	gotRequired, gotOptional := 0, 0
	for _, r := range m.Requires {
		if r.Optional {
			gotOptional++
		} else {
			gotRequired++
		}
	}
	if gotRequired != len(required) || gotOptional != len(optional) {
		t.Errorf("requirements = %d required and %d optional, want %d and %d",
			gotRequired, gotOptional, len(required), len(optional))
	}
	for name, token := range required {
		if !hasRequirement(m, token, false) {
			t.Errorf("%s is not a required capability", name)
		}
	}
	for name, token := range optional {
		if !hasRequirement(m, token, true) {
			t.Errorf("%s is not an optional capability", name)
		}
	}
	for _, r := range m.Requires {
		if _, isCarrier := r.Token.(*Carrier); isCarrier {
			t.Error("Carrier is a requirement; Init takes the carriers instead")
		}
	}

	exclusive := map[string]bool{}
	for _, p := range m.Provides {
		switch p.Token.(type) {
		case *Deliveries:
			exclusive["Deliveries"] = p.Exclusive
		case *Helpers:
			exclusive["Helpers"] = p.Exclusive
		case *credential.Listener:
			exclusive["Listener"] = p.Exclusive
		case *quiesce.Quiescer:
			exclusive["Quiescer"] = p.Exclusive
		default:
			t.Errorf("unexpected provision %T", p.Token)
		}
	}
	wantExclusive := map[string]bool{"Deliveries": true, "Helpers": true, "Listener": false, "Quiescer": false}
	if !reflect.DeepEqual(exclusive, wantExclusive) || len(m.Provides) != 4 {
		t.Errorf("provisions (exclusive or not) = %v over %d entries, want %v over 4", exclusive, len(m.Provides), wantExclusive)
	}

	if got := descriptorResource[hostconfig.Schema](t, m).Namespace; got != configNamespace {
		t.Errorf("the configuration schema is mounted at %q, want %q", got, configNamespace)
	}
	if got := descriptorResource[settings.Schema](t, m).Namespace; got != settingsNamespace {
		t.Errorf("the settings schema is mounted at %q, want %q", got, settingsNamespace)
	}
	descriptorResource[i18n.Catalog](t, m)
	descriptorResource[db.Migrations](t, m)
	vocab := descriptorResource[audit.Vocabulary](t, m)
	if len(vocab.Actions) != 1 || vocab.Actions[0].Name != "credential.delivery.helper.answered" ||
		len(vocab.Outcomes) != 1 || vocab.Outcomes[0].Name != "no-credential" {
		t.Errorf("the vocabulary is %+v, want the answered action and the no-credential outcome", vocab)
	}
	if len(m.Resources) != 5 {
		t.Errorf("Resources = %d entries, want 5 (config schema, settings schema, messages, migrations, vocabulary)", len(m.Resources))
	}
}

// TestModuleRequiresProviders checks that assembly fails naming the missing
// capability when any of the required credential capabilities is absent.
func TestModuleRequiresProviders(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		noopAction := func(context.Context, *core.Registry) error { return nil }
		cases := map[string]core.Token{
			"Uses":        (*credential.Uses)(nil),
			"Credentials": (*credential.Credentials)(nil),
			"Authorizer":  (*credential.Authorizer)(nil),
		}
		for want, token := range cases {
			t.Run(want, func(t *testing.T) {
				err := driveModule(t, e, moduleAssembly{without: []core.Token{token}}, noopAction)
				if !errors.Is(err, core.ErrMissingProvider) {
					t.Fatalf("error = %v, want one wrapping ErrMissingProvider", err)
				}
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q does not name %q", err, want)
				}
			})
		}
	})
}

// TestModuleToleratesMissingOptionals checks that the module assembles with
// none of its optional capabilities and with no carrier, reads the declared
// setting defaults, and hands the deliverer nil for what is absent.
func TestModuleToleratesMissingOptionals(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		err := driveModule(t, e, moduleAssembly{}, func(ctx context.Context, reg *core.Registry) error {
			p := moduleProduct(t, reg)
			if got := p.tunables.leaseDuration(ctx); got != settingDefaults.LeaseDuration {
				t.Errorf("leaseDuration = %v, want the declared default %v", got, settingDefaults.LeaseDuration)
			}
			if p.bus != nil || p.outbox != nil || p.audit != nil || p.meter != nil {
				t.Error("the deliverer holds an optional dependency that was not delivered")
			}
			if p.clock != clock.Real() {
				t.Errorf("clock = %v, want the real clock", p.clock)
			}
			if len(p.carriers.list()) != 0 {
				t.Errorf("carriers = %d, want none", len(p.carriers.list()))
			}
			if len(p.cfg.helpers) != 0 {
				t.Errorf("helpers = %d, want none", len(p.cfg.helpers))
			}
			return nil
		})
		if err != nil {
			t.Fatalf("assembling the module: %v", err)
		}
	})
}

// TestModulePassesOptionals checks that what the assembly delivers reaches the
// deliverer as the very same values, and that every carrier delivered is in
// the table the module's Init builds.
func TestModulePassesOptionals(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		bus := &shapeBus{}
		relay := &shapeOutbox{}
		journal := &shapeAudit{}
		store := newScriptedStore()
		manual := clocktest.New(shapeNow)
		extra := []core.Module{
			log.Module(),
			moduleStandIn("stand-in.clock", manual, (*clock.Clock)(nil)),
			moduleStandIn("stand-in.meter", noop.NewMeterProvider(), (*observability.MeterProvider)(nil)),
			moduleStandIn("stand-in.bus", bus, (*event.Bus)(nil)),
			moduleStandIn("stand-in.outbox", relay, (*outbox.Outbox)(nil)),
			moduleStandIn("stand-in.audit", journal, (*audit.Audit)(nil)),
			moduleStandIn("stand-in.settings", store, (*settings.Store)(nil)),
			carrierStandIn("stand-in.carrier-b", "bravo"),
			carrierStandIn("stand-in.carrier-a", "alpha"),
		}
		err := driveModule(t, e, moduleAssembly{extra: extra}, func(_ context.Context, reg *core.Registry) error {
			p := moduleProduct(t, reg)
			if p.bus != event.Bus(bus) {
				t.Errorf("bus = %v, want the delivered one", p.bus)
			}
			if p.outbox != outbox.Outbox(relay) {
				t.Errorf("outbox = %v, want the delivered one", p.outbox)
			}
			if p.audit != audit.Audit(journal) {
				t.Errorf("audit = %v, want the delivered one", p.audit)
			}
			if p.clock != clock.Clock(manual) {
				t.Errorf("clock = %v, want the delivered one", p.clock)
			}
			if p.meter == nil {
				t.Error("meter is nil with a meter provider delivered")
			}
			if tun, ok := p.tunables.(*settingsTunables); !ok || tun.store != settings.Store(store) {
				t.Errorf("tunables = %#v, want settings tunables over the delivered store", p.tunables)
			}
			if p.logger == log.Default() {
				t.Error("logger is the default logger with the logging module assembled")
			}
			var kinds []string
			for _, c := range p.carriers.list() {
				kinds = append(kinds, c.Kind())
			}
			if !slices.Equal(kinds, []string{"alpha", "bravo"}) {
				t.Errorf("carrier kinds = %v, want [alpha bravo]", kinds)
			}
			if c, ok := p.carriers.carrier("bravo"); !ok || c.Kind() != "bravo" {
				t.Errorf("carrier(bravo) = %v, %v", c, ok)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("assembling the module: %v", err)
		}
	})
}

// TestModuleDeliversItsCapabilities checks that one product answers for the
// four capabilities the descriptor provides.
func TestModuleDeliversItsCapabilities(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		err := driveModule(t, e, moduleAssembly{}, func(_ context.Context, reg *core.Registry) error {
			p := moduleProduct(t, reg)
			helpers, err := core.Resolve[Helpers](reg)
			if err != nil || helpers != Helpers(p) {
				t.Errorf("Helpers = %v, %v, want the product", helpers, err)
			}
			listeners := core.ResolveAll[credential.Listener](reg)
			if len(listeners) != 1 || listeners[0] != credential.Listener(p) {
				t.Errorf("Listeners = %v, want the product alone", listeners)
			}
			quiescer, err := core.Resolve[quiesce.Quiescer](reg)
			if err != nil || quiescer != quiesce.Quiescer(p) {
				t.Errorf("Quiescer = %v, %v, want the product", quiescer, err)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("assembling the module: %v", err)
		}
	})
}

// TestDuplicateCarrierKindFailsStartup checks that two carriers of one kind
// make Init fail with an error that names the kind.
func TestDuplicateCarrierKindFailsStartup(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		extra := []core.Module{carrierStandIn("stand-in.first", "twin"), carrierStandIn("stand-in.second", "twin")}
		err := driveModule(t, e, moduleAssembly{extra: extra}, func(context.Context, *core.Registry) error { return nil })
		if err == nil {
			t.Fatal("the assembly succeeded with two carriers of one kind")
		}
		if !strings.Contains(err.Error(), `"twin"`) || !strings.Contains(err.Error(), "more than one") {
			t.Errorf("error %q does not name the duplicated kind", err)
		}
	})
}

// TestEmptyCarrierKindFailsStartup checks that a carrier with no kind makes
// Init fail.
func TestEmptyCarrierKindFailsStartup(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		extra := []core.Module{carrierStandIn("stand-in.nameless", "")}
		err := driveModule(t, e, moduleAssembly{extra: extra}, func(context.Context, *core.Registry) error { return nil })
		if err == nil {
			t.Fatal("the assembly succeeded with a carrier of no kind")
		}
		if !strings.Contains(err.Error(), "empty kind") {
			t.Errorf("error %q does not say the kind is empty", err)
		}
	})
}

// TestModuleHelperConfigFailsPrepare checks that a helper map the module
// cannot run on stops the assembly before anything is built.
func TestModuleHelperConfigFailsPrepare(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		missing := filepath.Join(t.TempDir(), "absent")
		section := map[string]any{"helper": map[string]string{"amd64": missing}}
		err := driveModule(t, e, moduleAssembly{section: section}, func(context.Context, *core.Registry) error {
			t.Error("the action ran although the configuration is invalid")
			return nil
		})
		if err == nil || !strings.Contains(err.Error(), missing) {
			t.Errorf("error = %v, want one naming %s", err, missing)
		}
	})
}

// TestModuleHelperConfigReachesDeliverer checks that a valid helper map is
// decoded in Prepare and the contents reach the deliverer's configuration.
func TestModuleHelperConfigReachesDeliverer(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		path := writeHelperFile(t, "helper", []byte("a helper"))
		section := map[string]any{"helper": map[string]string{"riscv64": path}}
		err := driveModule(t, e, moduleAssembly{section: section}, func(_ context.Context, reg *core.Registry) error {
			p := moduleProduct(t, reg)
			if string(p.cfg.helpers["riscv64"]) != "a helper" || len(p.cfg.helperDigests["riscv64"]) != 64 {
				t.Errorf("cfg = %+v, want the helper file and its digest", p.cfg)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("assembling the module: %v", err)
		}
	})
}

// TestModuleReadsHelperFilesOnce checks that New builds the product from the
// helper files Prepare read: a file removed after Prepare and before New does
// not fail the assembly, and its contents still reach the deliverer.
func TestModuleReadsHelperFilesOnce(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		path := writeHelperFile(t, "helper", []byte("a helper"))
		section := map[string]any{"helper": map[string]string{"arm64": path}}
		remover := core.Module{
			Name: "stand-in.remover",
			Prepare: func(context.Context, *core.Registry) (core.Enablement, error) {
				return core.Enablement{State: core.StateEnabled}, os.Remove(path)
			},
		}
		err := driveModule(t, e, moduleAssembly{section: section, extra: []core.Module{remover}},
			func(_ context.Context, reg *core.Registry) error {
				if _, statErr := os.Stat(path); !errors.Is(statErr, os.ErrNotExist) {
					t.Errorf("the helper file is still there after Prepare: %v", statErr)
				}
				p := moduleProduct(t, reg)
				if string(p.cfg.helpers["arm64"]) != "a helper" || len(p.cfg.helperDigests["arm64"]) != 64 {
					t.Errorf("cfg = %+v, want the contents Prepare read", p.cfg)
				}
				return nil
			})
		if err != nil {
			t.Fatalf("assembling the module after the helper file was removed: %v", err)
		}
	})
}

// TestModuleNewNeedsPrepare checks that New of a registry whose Prepare did
// not run fails rather than reading the configuration a second time.
func TestModuleNewNeedsPrepare(t *testing.T) {
	m := Module()
	_, err := m.New(t.Context(), core.New())
	if err == nil || !strings.Contains(err.Error(), ModuleName) || !strings.Contains(err.Error(), "Prepare") {
		t.Errorf("New without Prepare = %v, want an error naming %s and Prepare", err, ModuleName)
	}
}

// TestModuleStartRejectsAForeignInstance checks that the module's Start fails
// rather than panics when it is handed an instance that is not its product.
func TestModuleStartRejectsAForeignInstance(t *testing.T) {
	m := Module()
	if err := m.Start(t.Context(), nil, "not a product"); err == nil {
		t.Error("Start accepted a foreign instance")
	}
	if err := m.Stop(t.Context(), nil, "not a product"); err != nil {
		t.Errorf("Stop of a foreign instance = %v, want nil", err)
	}
	if err := m.Stop(t.Context(), nil, (*product)(nil)); err != nil {
		t.Errorf("Stop of a nil product = %v, want nil", err)
	}
}
