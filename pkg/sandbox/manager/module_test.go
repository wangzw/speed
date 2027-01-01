package manager

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel/metric/noop"
	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/clock"
	"github.com/vislake/speed/pkg/clock/clocktest"
	hostconfig "github.com/vislake/speed/pkg/config"
	jsonformat "github.com/vislake/speed/pkg/config/format/json"
	filesource "github.com/vislake/speed/pkg/config/source/file"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/db"
	"github.com/vislake/speed/pkg/event"
	"github.com/vislake/speed/pkg/event/memory"
	"github.com/vislake/speed/pkg/event/outbox"
	"github.com/vislake/speed/pkg/i18n"
	"github.com/vislake/speed/pkg/log"
	"github.com/vislake/speed/pkg/observability"
	"github.com/vislake/speed/pkg/quiesce"
	"github.com/vislake/speed/pkg/sandbox"
	"github.com/vislake/speed/pkg/sandbox/internal/wire"
	"github.com/vislake/speed/pkg/settings"
	"github.com/vislake/speed/pkg/tenant"
	"github.com/vislake/speed/pkg/tenant/catalog"
)

// moduleAssembly describes the command a module case assembles around the
// manager's descriptor. A case that leaves section nil gets a valid one with
// reconciliation off, so no loop runs behind it.
type moduleAssembly struct {
	noRuntime bool
	noCatalog bool
	// section is the manager's configuration section; nil means a valid one
	// with reconciliation off.
	section map[string]any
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

// driveModule assembles the manager's descriptor with a fake runtime, the
// engine's database and the tenant roster, drives it to the start stage and
// runs action against the registry.
func driveModule(t *testing.T, e engine, a moduleAssembly, action func(ctx context.Context, reg *core.Registry) error) error {
	t.Helper()
	section := a.section
	if section == nil {
		section = validSection(t)
		section["reconcile-interval"] = "0s"
	}
	body, err := json.Marshal(map[string]any{
		"db": map[string]any{e.section: map[string]any{
			"dsn":            e.locate(t),
			"encryption-key": tablesTestKey,
		}},
		"sandbox": map[string]any{"manager": section},
	})
	if err != nil {
		t.Fatalf("encoding the configuration: %v", err)
	}
	locator := filepath.Join(t.TempDir(), "config.json")
	if err = os.WriteFile(locator, body, 0o600); err != nil {
		t.Fatalf("writing the primary config source: %v", err)
	}

	modules := []core.Module{e.module, Module()}
	if !a.noCatalog {
		modules = append(modules, catalog.Module())
	}
	if !a.noRuntime {
		modules = append(modules, moduleStandIn("stand-in.runtime", &fakeRuntime{}, (*sandbox.Runtime)(nil)))
	}
	modules = append(modules, a.extra...)

	loading := core.New()
	loading.Register(jsonformat.Module())
	loading.Register(filesource.Module())
	loading.Register(core.Module{
		Name: "host",
		Resources: []any{hostconfig.HostIdentity{
			Prefix:         "SPEEDSANDBOXMODULETEST",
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
	reader := loadHostConfig(t, loading)
	reg.Supply(reader, hostconfig.ModuleName)
	return reg.Drive(t.Context(), core.Drive{
		Depth:        core.StageStart,
		Participants: names,
		Action:       action,
	})
}

// TestModuleDescriptor checks the module descriptor: its name, required and
// optional capabilities, the two capabilities it provides, the four resources
// it ships and its Init callback.
func TestModuleDescriptor(t *testing.T) {
	m := Module()
	if m.Name != ModuleName {
		t.Errorf("Name = %q, want %q", m.Name, ModuleName)
	}
	if settingsNamespace != ModuleName {
		t.Errorf("settingsNamespace = %q, want %q", settingsNamespace, ModuleName)
	}

	required := map[string]core.Token{
		"Runtime":  (*sandbox.Runtime)(nil),
		"Database": (*db.Database)(nil),
		"Catalog":  (*tenant.Catalog)(nil),
	}
	optional := map[string]core.Token{
		"settings Store": (*settings.Store)(nil),
		"Clock":          (*clock.Clock)(nil),
		"MeterProvider":  (*observability.MeterProvider)(nil),
		"Logger":         (*log.Logger)(nil),
		"Outbox":         (*outbox.Outbox)(nil),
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

	if len(m.Provides) != 3 {
		t.Fatalf("Provides = %d entries, want 3", len(m.Provides))
	}
	for _, p := range m.Provides {
		switch p.Token.(type) {
		case *sandbox.Sandboxes:
			if !p.Exclusive {
				t.Error("Sandboxes is not provided exclusively")
			}
		case *sandbox.Pinger:
			if !p.Exclusive {
				t.Error("Pinger is not provided exclusively")
			}
		case *quiesce.Quiescer:
			if p.Exclusive {
				t.Error("Quiescer is provided exclusively")
			}
		default:
			t.Errorf("unexpected provision %T", p.Token)
		}
	}
	if got := descriptorResource[hostconfig.Schema](t, m).Namespace; got != ConfigNamespace {
		t.Errorf("the configuration schema is mounted at %q, want %q", got, ConfigNamespace)
	}
	if got := descriptorResource[settings.Schema](t, m).Namespace; got != settingsNamespace {
		t.Errorf("the settings schema is mounted at %q, want %q", got, settingsNamespace)
	}
	descriptorResource[i18n.Catalog](t, m)
	descriptorResource[db.Migrations](t, m)
	if m.Init == nil {
		t.Error("the descriptor has no Init callback")
	}
	if len(m.Resources) != 4 {
		t.Errorf("Resources = %d entries, want 4 (config schema, settings schema, messages, migrations)", len(m.Resources))
	}
}

// TestModuleAssembles checks that the module assembles around a runtime, the
// database and the tenant catalog, and provides the sandbox service, the
// backend probe and a quiescer.
func TestModuleAssembles(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		err := driveModule(t, e, moduleAssembly{}, func(_ context.Context, reg *core.Registry) error {
			sandboxes, err := core.Resolve[sandbox.Sandboxes](reg)
			if err != nil {
				return err
			}
			if _, ok := sandboxes.(*product); !ok {
				t.Errorf("Sandboxes is %T, want *product", sandboxes)
			}
			if _, err = core.Resolve[sandbox.Pinger](reg); err != nil {
				return err
			}
			if _, err = core.Resolve[quiesce.Quiescer](reg); err != nil {
				return err
			}
			return nil
		})
		if err != nil {
			t.Fatalf("assembling the module: %v", err)
		}
	})
}

// TestModuleRequiresProviders checks that assembly fails naming the missing
// capability when the runtime or the tenant catalog is absent, and with an
// invalid-config error when the manager's configuration section is empty.
func TestModuleRequiresProviders(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		noop := func(context.Context, *core.Registry) error { return nil }
		cases := []struct {
			name     string
			assembly moduleAssembly
			want     string
		}{
			{"runtime", moduleAssembly{noRuntime: true}, "Runtime"},
			{"catalog", moduleAssembly{noCatalog: true}, "Catalog"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				err := driveModule(t, e, tc.assembly, noop)
				if !errors.Is(err, core.ErrMissingProvider) {
					t.Fatalf("error = %v, want one wrapping ErrMissingProvider", err)
				}
				if !strings.Contains(err.Error(), tc.want) {
					t.Errorf("error %q does not name %q", err, tc.want)
				}
			})
		}

		t.Run("config", func(t *testing.T) {
			err := driveModule(t, e, moduleAssembly{section: map[string]any{}}, noop)
			if !errors.Is(err, sandbox.ErrInvalidConfig) {
				t.Fatalf("error = %v, want one wrapping ErrInvalidConfig", err)
			}
		})
	})
}

// TestModuleToleratesMissingOptionals checks that the module assembles and
// still reads the declared setting defaults with any of its optional
// capabilities absent.
func TestModuleToleratesMissingOptionals(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		check := func(t *testing.T, a moduleAssembly) {
			t.Helper()
			err := driveModule(t, e, a, func(ctx context.Context, reg *core.Registry) error {
				sandboxes, err := core.Resolve[sandbox.Sandboxes](reg)
				if err != nil {
					return err
				}
				p, ok := sandboxes.(*product)
				if !ok {
					t.Fatalf("Sandboxes is %T, want *product", sandboxes)
				}
				if got := p.tunables.leaseDuration(ctx); got != settingDefaults.LeaseDuration {
					t.Errorf("leaseDuration = %v, want the declared default %v", got, settingDefaults.LeaseDuration)
				}
				return nil
			})
			if err != nil {
				t.Fatalf("assembling the module: %v", err)
			}
		}
		t.Run("none", func(t *testing.T) { check(t, moduleAssembly{}) })
		optionals := []core.Module{
			log.Module(),
			moduleStandIn("stand-in.outbox", &fakeOutbox{}, (*outbox.Outbox)(nil)),
			moduleStandIn("stand-in.clock", clocktest.New(testEpoch), (*clock.Clock)(nil)),
			moduleStandIn("stand-in.meter", noop.NewMeterProvider(), (*observability.MeterProvider)(nil)),
		}
		t.Run("all but settings", func(t *testing.T) { check(t, moduleAssembly{extra: optionals}) })
		t.Run("all", func(t *testing.T) {
			check(t, moduleAssembly{extra: append([]core.Module{memory.Module(), settings.Module()}, optionals...)})
		})
	})
}

// fakeOutbox is an outbox.Outbox that stages nothing.
type fakeOutbox struct{}

func (*fakeOutbox) Stage(*gorm.DB, event.Event) error { return nil }

// fakeCallHandler is a sandbox.CallHandler that answers nothing.
type fakeCallHandler struct{ service string }

func (h *fakeCallHandler) Service() string { return h.service }

func (*fakeCallHandler) HandleCall(context.Context, string, []byte) ([]byte, error) { return nil, nil }

// callHandlerModule is a module that delivers a call handler for a service. The
// provision is not exclusive, so several of them can stand side by side.
func callHandlerModule(name string, handler sandbox.CallHandler) core.Module {
	return core.Module{
		Name:     name,
		Provides: []core.Provision{{Token: (*sandbox.CallHandler)(nil)}},
		New:      func(context.Context, *core.Registry) (any, error) { return handler, nil },
	}
}

// driveProduct assembles the module with extra modules and runs action on the
// product it delivers.
func driveProduct(t *testing.T, e engine, extra []core.Module, action func(p *product)) error {
	t.Helper()
	return driveModule(t, e, moduleAssembly{extra: extra}, func(_ context.Context, reg *core.Registry) error {
		sandboxes, err := core.Resolve[sandbox.Sandboxes](reg)
		if err != nil {
			return err
		}
		p, ok := sandboxes.(*product)
		if !ok {
			t.Fatalf("Sandboxes is %T, want *product", sandboxes)
		}
		action(p)
		return nil
	})
}

// TestModuleTakesCallHandlers checks that the handlers of all the assembled
// modules reach the table by service name, and that a module with none has an
// empty table.
func TestModuleTakesCallHandlers(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		first := &fakeCallHandler{service: "credential"}
		second := &fakeCallHandler{service: strings.Repeat("s", wire.MaxServiceLen)}
		err := driveProduct(t, e, []core.Module{
			callHandlerModule("stand-in.handler-a", first),
			callHandlerModule("stand-in.handler-b", second),
		}, func(p *product) {
			if len(p.callHandlers) != 2 {
				t.Errorf("the table holds %d handlers, want 2", len(p.callHandlers))
			}
			if got := p.callHandlers[first.service]; got != sandbox.CallHandler(first) {
				t.Errorf("the table maps %q to %v, want the first handler", first.service, got)
			}
			if got := p.callHandlers[second.service]; got != sandbox.CallHandler(second) {
				t.Errorf("the table maps the %d-byte name to %v, want the second handler", len(second.service), got)
			}
		})
		if err != nil {
			t.Fatalf("assembling the module with two handlers: %v", err)
		}

		err = driveProduct(t, e, nil, func(p *product) {
			if len(p.callHandlers) != 0 {
				t.Errorf("the table holds %v with no handler assembled, want none", p.callHandlers)
			}
		})
		if err != nil {
			t.Fatalf("assembling the module with no handler: %v", err)
		}
	})
}

// TestDuplicateCallServiceFailsStartup checks that two handlers reporting the
// same service name fail the assembly with an invalid-config error that names
// the service.
func TestDuplicateCallServiceFailsStartup(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		err := driveProduct(t, e, []core.Module{
			callHandlerModule("stand-in.handler-a", &fakeCallHandler{service: "credential"}),
			callHandlerModule("stand-in.handler-b", &fakeCallHandler{service: "credential"}),
		}, func(*product) { t.Error("the assembly started with a duplicate service name") })
		if !errors.Is(err, sandbox.ErrInvalidConfig) {
			t.Fatalf("error = %v, want one wrapping ErrInvalidConfig", err)
		}
		if !strings.Contains(err.Error(), `"credential"`) {
			t.Errorf("error %q does not name the service", err)
		}
	})
}

// TestUnusableCallServiceFailsStartup checks that a handler whose service name
// is empty, longer than 255 bytes, contains a NUL or is not valid UTF-8 fails
// the assembly with an invalid-config error that names the service.
func TestUnusableCallServiceFailsStartup(t *testing.T) {
	cases := []struct{ name, service string }{
		{"empty", ""},
		{"too long", strings.Repeat("s", wire.MaxServiceLen+1)},
		{"NUL", "cred\x00ential"},
		{"not UTF-8", "cred\xffential"},
	}
	forEachEngine(t, func(t *testing.T, e engine) {
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				err := driveProduct(t, e, []core.Module{
					callHandlerModule("stand-in.handler", &fakeCallHandler{service: tc.service}),
				}, func(*product) { t.Error("the assembly started with an unusable service name") })
				if !errors.Is(err, sandbox.ErrInvalidConfig) {
					t.Fatalf("error = %v, want one wrapping ErrInvalidConfig", err)
				}
				if !strings.Contains(err.Error(), fmt.Sprintf("%q", tc.service)) {
					t.Errorf("error %q does not name the service %q", err, tc.service)
				}
			})
		}
	})
}

// TestModulePassesOutbox checks that the outbox of the assembly reaches the
// manager, and that the module assembles without one.
func TestModulePassesOutbox(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		staging := &fakeOutbox{}
		err := driveProduct(t, e, []core.Module{
			moduleStandIn("stand-in.outbox", staging, (*outbox.Outbox)(nil)),
		}, func(p *product) {
			if p.outbox != outbox.Outbox(staging) {
				t.Errorf("manager.outbox = %v, want the assembled outbox", p.outbox)
			}
		})
		if err != nil {
			t.Fatalf("assembling the module with an outbox: %v", err)
		}

		err = driveProduct(t, e, nil, func(p *product) {
			if p.outbox != nil {
				t.Errorf("manager.outbox = %v with none assembled, want nil", p.outbox)
			}
		})
		if err != nil {
			t.Fatalf("assembling the module without an outbox: %v", err)
		}
	})
}

// settingCase is one setting as the module declares it: values its domain must
// refuse and admit, and the read that must answer an admitted value.
type settingCase struct {
	key  string
	out  []any
	in   []any
	read func(ctx context.Context, tun tunables) (any, error)
}

func settingCases() []settingCase {
	const ms = time.Millisecond
	return []settingCase{
		{
			maxSandboxesPath,
			[]any{int64(-1)},
			[]any{int64(0), int64(5)},
			func(ctx context.Context, tun tunables) (any, error) { return tun.maxSandboxes(ctx) },
		},
		{
			tenantMaxSandboxesPath,
			[]any{int64(-1)},
			[]any{int64(0), int64(7)},
			func(ctx context.Context, tun tunables) (any, error) { return tun.tenantMaxSandboxes(ctx, "acme") },
		},
		{
			defaultCPUMillisPath,
			[]any{int64(-1)},
			[]any{int64(0), int64(750)},
			func(ctx context.Context, tun tunables) (any, error) {
				limits, err := tun.defaultLimits(ctx)
				return limits.CPUMillis, err
			},
		},
		{
			defaultMemoryBytesPath,
			[]any{int64(-1)},
			[]any{int64(0), int64(1 << 28)},
			func(ctx context.Context, tun tunables) (any, error) {
				limits, err := tun.defaultLimits(ctx)
				return limits.MemoryBytes, err
			},
		},
		{
			defaultPIDsPath,
			[]any{int64(-1), int64(1), int64(8), int64(15)},
			[]any{int64(0), int64(16), int64(256)},
			func(ctx context.Context, tun tunables) (any, error) {
				limits, err := tun.defaultLimits(ctx)
				return limits.PIDs, err
			},
		},
		{
			commandTimeoutPath,
			[]any{-ms},
			[]any{time.Duration(0), 45 * time.Second},
			func(ctx context.Context, tun tunables) (any, error) { return tun.commandTimeout(ctx) },
		},
		{
			cancelGracePath,
			[]any{time.Second - ms, 5*time.Minute + ms},
			[]any{time.Second, 5 * time.Minute, 20 * time.Second},
			func(ctx context.Context, tun tunables) (any, error) { return tun.cancelGrace(ctx), nil },
		},
		{
			recordLimitPath,
			[]any{int64(0), int64(16<<20 - 1)},
			[]any{int64(16 << 20), int64(64 << 20)},
			func(ctx context.Context, tun tunables) (any, error) { return tun.recordLimit(ctx), nil },
		},
		{
			fileLimitPath,
			[]any{int64(-1), int64(0)},
			[]any{int64(1), int64(1 << 20)},
			func(ctx context.Context, tun tunables) (any, error) { return tun.fileLimit(ctx), nil },
		},
		{
			callLimitPath,
			[]any{int64(-1), int64(0)},
			[]any{int64(1), int64(1 << 22)},
			func(ctx context.Context, tun tunables) (any, error) { return tun.callLimit(ctx), nil },
		},
		{
			callTimeoutPath,
			[]any{time.Second - ms, 10*time.Minute + ms},
			[]any{time.Second, 10 * time.Minute, 5 * time.Second},
			func(ctx context.Context, tun tunables) (any, error) { return tun.callTimeout(ctx), nil },
		},
		{
			execTimeoutPath,
			[]any{time.Second - ms, 10*time.Minute + ms},
			[]any{time.Second, 10 * time.Minute, 5 * time.Second},
			func(ctx context.Context, tun tunables) (any, error) { return tun.execTimeout(ctx), nil },
		},
		{
			startGracePath,
			[]any{10*time.Second - ms, time.Hour + ms},
			[]any{10 * time.Second, time.Hour, 90 * time.Second},
			func(ctx context.Context, tun tunables) (any, error) { return tun.startGrace(ctx), nil },
		},
		{
			leaseDurationPath,
			[]any{10*time.Second - ms, time.Hour + ms},
			[]any{10 * time.Second, time.Hour, 3 * time.Minute},
			func(ctx context.Context, tun tunables) (any, error) { return tun.leaseDuration(ctx), nil },
		},
	}
}

// TestModuleMountsItsSettings assembles the module with the settings module
// and checks, for each of the fourteen settings, that a value outside the domain
// the module declares is refused where it is written and that a value inside
// it is stored and read back through the module's tunables.
func TestModuleMountsItsSettings(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		a := moduleAssembly{extra: []core.Module{memory.Module(), settings.Module()}}
		err := driveModule(t, e, a, func(ctx context.Context, reg *core.Registry) error {
			sandboxes, err := core.Resolve[sandbox.Sandboxes](reg)
			if err != nil {
				return err
			}
			p, ok := sandboxes.(*product)
			if !ok {
				t.Fatalf("Sandboxes is %T, want *product", sandboxes)
			}
			store, err := core.Resolve[settings.Store](reg)
			if err != nil {
				return err
			}
			cases := settingCases()
			if len(cases) != 14 {
				t.Fatalf("the case table holds %d settings, want 14", len(cases))
			}
			for _, c := range cases {
				write := func(value any) error {
					return store.Set(ctx, settings.Write{Layer: settings.Global(), Key: c.key, Value: value, Actor: "test"})
				}
				for _, value := range c.out {
					if err := write(value); !errors.Is(err, settings.ErrInvalidValue) {
						t.Errorf("writing %s = %v returned %v, want ErrInvalidValue", c.key, value, err)
					}
				}
				for _, value := range c.in {
					if err := write(value); err != nil {
						t.Errorf("writing %s = %v was refused: %v", c.key, value, err)
						continue
					}
					got, err := c.read(ctx, p.tunables)
					if err != nil || got != value {
						t.Errorf("after writing %s = %v the tunables read %v, %v", c.key, value, got, err)
					}
				}
			}
			return nil
		})
		if err != nil {
			t.Fatalf("assembling the module: %v", err)
		}
	})
}

// TestQuiescentWhenReconcileOff checks that a product with reconciliation
// turned off reports itself quiescent, both bare and assembled.
func TestQuiescentWhenReconcileOff(t *testing.T) {
	p := &product{}
	if !p.Quiescent() {
		t.Error("a product with no reconciliation loop is not quiescent")
	}
	section := validSection(t)
	section["reconcile-interval"] = "0s"
	forEachEngine(t, func(t *testing.T, e engine) {
		err := driveModule(t, e, moduleAssembly{section: section}, func(_ context.Context, reg *core.Registry) error {
			q, err := core.Resolve[quiesce.Quiescer](reg)
			if err != nil {
				return err
			}
			if !q.Quiescent() {
				t.Error("Quiescent() = false with reconciliation turned off")
			}
			return nil
		})
		if err != nil {
			t.Fatalf("assembling the module: %v", err)
		}
	})
}

func hasRequirement(m core.Module, token core.Token, optional bool) bool {
	for _, r := range m.Requires {
		if reflect.TypeOf(r.Token) == reflect.TypeOf(token) && r.Optional == optional {
			return true
		}
	}
	return false
}
