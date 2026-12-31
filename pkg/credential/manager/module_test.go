package manager

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"go.opentelemetry.io/otel/metric/noop"
	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/audit"
	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/clock"
	"github.com/vislake/speed/pkg/clock/clocktest"
	hostconfig "github.com/vislake/speed/pkg/config"
	jsonformat "github.com/vislake/speed/pkg/config/format/json"
	filesource "github.com/vislake/speed/pkg/config/source/file"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/db"
	"github.com/vislake/speed/pkg/event"
	"github.com/vislake/speed/pkg/event/memory"
	"github.com/vislake/speed/pkg/event/outbox"
	"github.com/vislake/speed/pkg/i18n"
	"github.com/vislake/speed/pkg/log"
	"github.com/vislake/speed/pkg/observability"
	"github.com/vislake/speed/pkg/settings"
	"github.com/vislake/speed/pkg/tenant"
	"github.com/vislake/speed/pkg/tenant/catalog"
)

const (
	moduleTestPrefix = "SPEEDCREDENTIALMODULETEST"
	moduleTestSecret = "module-test-client-secret-5c1e"
)

// moduleAssembly describes the command a module case assembles around the
// manager's descriptor: the engine's database and the tenant catalog unless a
// flag leaves one of the two catalogs out.
type moduleAssembly struct {
	// noCatalog and noTxCatalog replace the catalog module with a stand-in
	// that delivers only the other catalog.
	noCatalog   bool
	noTxCatalog bool
	// section is the manager's configuration section; nil means an empty one.
	section map[string]any
	// logPath, when set, configures the log module to write there.
	logPath string
	extra   []core.Module
	// start drives the assembly to the start stage instead of the init stage.
	start bool
	// wrap, when set, rewrites the manager's descriptor before it is
	// registered.
	wrap func(core.Module) core.Module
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

// listenerModule delivers a Listener beside the other modules that do.
func listenerModule(name string, l credential.Listener) core.Module {
	return core.Module{
		Name:     name,
		Provides: []core.Provision{{Token: (*credential.Listener)(nil)}},
		New:      func(context.Context, *core.Registry) (any, error) { return l, nil },
	}
}

// kindModule declares kinds as resources; with a reason it stands down.
func kindModule(name, disabledReason string, kinds ...credential.Kind) core.Module {
	m := core.Module{Name: name}
	for _, k := range kinds {
		m.Resources = append(m.Resources, k)
	}
	if disabledReason != "" {
		m.Prepare = func(context.Context, *core.Registry) (core.Enablement, error) {
			return core.Enablement{State: core.StateDisabled, Reason: disabledReason}, nil
		}
	}
	return m
}

type standInCatalog struct{ tenant.Catalog }

type standInTxCatalog struct{ catalog.TxCatalog }

type standInAccounts struct{ authn.Accounts }

type standInMemberships struct{ authn.Memberships }

type standInOutbox struct{}

func (*standInOutbox) Stage(*gorm.DB, event.Event) error { return nil }

// driveModule assembles the manager's descriptor as a describes, drives it to
// the init stage and runs action against the registry.
func driveModule(t *testing.T, e engine, a moduleAssembly, action func(ctx context.Context, reg *core.Registry) error) error {
	t.Helper()
	section := a.section
	if section == nil {
		section = map[string]any{}
	}
	document := map[string]any{
		"db": map[string]any{e.section: map[string]any{
			"dsn":            e.locate(t),
			"encryption-key": tablesTestKey,
		}},
		"credential": map[string]any{"manager": section},
	}
	if a.logPath != "" {
		document["log"] = map[string]any{"outputs": []any{
			map[string]any{"to": "file", "format": "json", "path": a.logPath},
		}}
	}
	body, err := json.Marshal(document)
	if err != nil {
		t.Fatalf("encoding the configuration: %v", err)
	}
	locator := filepath.Join(t.TempDir(), "config.json")
	if err = os.WriteFile(locator, body, 0o600); err != nil {
		t.Fatalf("writing the primary config source: %v", err)
	}

	descriptor := Module()
	if a.wrap != nil {
		descriptor = a.wrap(descriptor)
	}
	modules := []core.Module{e.module, descriptor}
	switch {
	case a.noCatalog:
		modules = append(modules,
			moduleStandIn("stand-in.tx-catalog", &standInTxCatalog{}, (*catalog.TxCatalog)(nil)))
	case a.noTxCatalog:
		modules = append(modules, moduleStandIn("stand-in.catalog", &standInCatalog{}, (*tenant.Catalog)(nil)))
	default:
		modules = append(modules, catalog.Module())
	}
	modules = append(modules, a.extra...)

	loading := core.New()
	loading.Register(jsonformat.Module())
	loading.Register(filesource.Module())
	loading.Register(core.Module{
		Name: "host",
		Resources: []any{hostconfig.HostIdentity{
			Prefix:         moduleTestPrefix,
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
	var diagnostics bytes.Buffer
	reader, err := hostconfig.LoadWith(t.Context(), loading, nil, hostconfig.LoadOptions{Stderr: &diagnostics})
	if err != nil {
		t.Fatalf("loading the configuration: %v", err)
	}
	for line := range strings.SplitSeq(diagnostics.String(), "\n") {
		if line != "" && !strings.HasPrefix(line, "config: sensitive item ") {
			t.Errorf("loading the configuration wrote the unexpected diagnostic %q", line)
		}
		if strings.Contains(line, moduleTestSecret) {
			t.Errorf("a diagnostic carries the client secret: %q", line)
		}
	}
	depth := core.StageInit
	if a.start {
		depth = core.StageStart
	}
	reg.Supply(reader, hostconfig.ModuleName)
	return reg.Drive(t.Context(), core.Drive{
		Depth:        depth,
		Participants: names,
		Action:       action,
	})
}

// productOf returns the product the assembly delivers as Credentials.
func productOf(t *testing.T, reg *core.Registry) *product {
	t.Helper()
	creds, err := core.Resolve[credential.Credentials](reg)
	if err != nil {
		t.Fatalf("resolving Credentials: %v", err)
	}
	p, ok := creds.(*product)
	if !ok {
		t.Fatalf("Credentials is %T, want *product", creds)
	}
	return p
}

// driveProduct assembles the module as a describes and runs check on the
// product it delivers.
func driveProduct(t *testing.T, e engine, a moduleAssembly, check func(ctx context.Context, p *product)) error {
	t.Helper()
	return driveModule(t, e, a, func(ctx context.Context, reg *core.Registry) error {
		check(ctx, productOf(t, reg))
		return nil
	})
}

// wrapNew rewrites a descriptor so that after it handed the product hook
// sees it.
func wrapNew(hook func(p *product)) func(core.Module) core.Module {
	return func(m core.Module) core.Module {
		build := m.New
		m.New = func(ctx context.Context, reg *core.Registry) (any, error) {
			instance, err := build(ctx, reg)
			if p, ok := instance.(*product); ok {
				hook(p)
			}
			return instance, err
		}
		return m
	}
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

func hasRequirement(m core.Module, token core.Token, optional bool) bool {
	for _, r := range m.Requires {
		if reflect.TypeOf(r.Token) == reflect.TypeOf(token) && r.Optional == optional {
			return true
		}
	}
	return false
}

// TestModuleDescriptor checks the descriptor's name, its required and optional
// capabilities, the five capabilities it provides and the resources it ships.
func TestModuleDescriptor(t *testing.T) {
	m := Module()
	if m.Name != ModuleName {
		t.Errorf("Name = %q, want %q", m.Name, ModuleName)
	}
	if settingsNamespace != ModuleName {
		t.Errorf("settingsNamespace = %q, want %q", settingsNamespace, ModuleName)
	}

	required := map[string]core.Token{
		"Database":  (*db.Database)(nil),
		"Catalog":   (*tenant.Catalog)(nil),
		"TxCatalog": (*catalog.TxCatalog)(nil),
	}
	optional := map[string]core.Token{
		"settings Store": (*settings.Store)(nil),
		"Clock":          (*clock.Clock)(nil),
		"MeterProvider":  (*observability.MeterProvider)(nil),
		"Logger":         (*log.Logger)(nil),
		"Accounts":       (*authn.Accounts)(nil),
		"Memberships":    (*authn.Memberships)(nil),
		"Bus":            (*event.Bus)(nil),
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
	for _, token := range []core.Token{(*credential.Runner)(nil), (*credential.Listener)(nil)} {
		if hasRequirement(m, token, false) || hasRequirement(m, token, true) {
			t.Errorf("%T is a requirement, want it taken up in Init only", token)
		}
	}

	wantProvided := map[reflect.Type]bool{
		reflect.TypeFor[*credential.Credentials]():    true,
		reflect.TypeFor[*credential.Uses]():           true,
		reflect.TypeFor[*credential.Authorizer]():     true,
		reflect.TypeFor[*authn.MembershipLifecycle](): false,
		reflect.TypeFor[*authn.AccountLifecycle]():    false,
	}
	if len(m.Provides) != len(wantProvided) {
		t.Errorf("Provides = %d entries, want %d", len(m.Provides), len(wantProvided))
	}
	for _, p := range m.Provides {
		exclusive, known := wantProvided[reflect.TypeOf(p.Token)]
		switch {
		case !known:
			t.Errorf("unexpected provision %T", p.Token)
		case p.Exclusive != exclusive:
			t.Errorf("%T is provided with Exclusive = %t, want %t", p.Token, p.Exclusive, exclusive)
		}
	}

	if got := descriptorResource[hostconfig.Schema](t, m).Namespace; got != ConfigNamespace {
		t.Errorf("the configuration schema is mounted at %q, want %q", got, ConfigNamespace)
	}
	if got := descriptorResource[settings.Schema](t, m).Namespace; got != settingsNamespace {
		t.Errorf("the settings schema is mounted at %q, want %q", got, settingsNamespace)
	}
	if got := descriptorResource[i18n.Catalog](t, m); got != messageCatalog {
		t.Errorf("the message catalog is %+v, want the package's", got)
	}
	if got := descriptorResource[db.Migrations](t, m); got.FS != migrations {
		t.Error("the migrations resource does not carry the package's migrations")
	}
	if got := descriptorResource[audit.Vocabulary](t, m); !reflect.DeepEqual(got, vocabulary()) {
		t.Errorf("the audit vocabulary is %+v, want %+v", got, vocabulary())
	}
	var kinds []credential.Kind
	for _, r := range m.Resources {
		if k, ok := r.(credential.Kind); ok {
			kinds = append(kinds, k)
		}
	}
	if !reflect.DeepEqual(kinds, builtinKinds()) {
		t.Errorf("the declared kinds are %+v, want the five built-in kinds", kinds)
	}
	if want := 5 + len(builtinKinds()); len(m.Resources) != want {
		t.Errorf("Resources = %d entries, want %d", len(m.Resources), want)
	}
	if m.Prepare == nil || m.New == nil || m.Init == nil || m.Start == nil || m.Stop == nil {
		t.Error("the descriptor lacks Prepare, New, Init, Start or Stop")
	}
}

// TestModuleStartsAndStopsLoops checks that driving the module to the start
// stage starts the product's loops on the assembled clock and that ending the
// drive stops them, leaving none of their timers armed.
func TestModuleStartsAndStopsLoops(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		manual := clocktest.New(testEpoch)
		var renews atomic.Int32
		// The loops' timers fall due one tick after start. The tenant
		// catalog's refresher arms a ticker on the same clock, due later.
		loopTimers := func() int {
			n := 0
			for _, d := range manual.Deadlines() {
				if d.Equal(testEpoch.Add(loopTick)) {
					n++
				}
			}
			return n
		}
		var p *product
		a := moduleAssembly{
			extra: []core.Module{moduleStandIn("stand-in.clock", manual, (*clock.Clock)(nil))},
			start: true,
			wrap: wrapNew(func(built *product) {
				built.renewRun = func(context.Context) error {
					renews.Add(1)
					return nil
				}
			}),
		}
		err := driveModule(t, e, a, func(_ context.Context, reg *core.Registry) error {
			p = productOf(t, reg)
			p.mu.Lock()
			running, loops := p.running, len(p.loops)
			p.mu.Unlock()
			if !running || loops != 2 {
				t.Errorf("at the start stage the product runs %t with %d loops, want true with 2", running, loops)
				return nil
			}
			startWaitFor(t, "the renewal round at start", func() bool { return renews.Load() == 1 })
			startWaitFor(t, "the loops to arm their timers", func() bool { return loopTimers() == 2 })
			return nil
		})
		if err != nil {
			t.Fatalf("assembling the module: %v", err)
		}
		if got := loopTimers(); got != 0 {
			t.Errorf("loop timers still armed after the drive = %d, want none", got)
		}
		p.mu.Lock()
		running := p.running
		p.mu.Unlock()
		if running {
			t.Error("the product still runs after the drive")
		}
	})
}

// TestModuleAssembles checks that the module assembles around the database and
// the tenant catalogs and that its one instance delivers all five
// capabilities.
func TestModuleAssembles(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		err := driveModule(t, e, moduleAssembly{}, func(_ context.Context, reg *core.Registry) error {
			p := productOf(t, reg)
			uses, err := core.Resolve[credential.Uses](reg)
			if err != nil {
				return err
			}
			authorizer, err := core.Resolve[credential.Authorizer](reg)
			if err != nil {
				return err
			}
			if uses != credential.Uses(p) || authorizer != credential.Authorizer(p) {
				t.Errorf("Uses is %v and Authorizer %v, want the product %p", uses, authorizer, p)
			}
			if !slices.Contains(core.ResolveAll[authn.MembershipLifecycle](reg), authn.MembershipLifecycle(p)) {
				t.Error("the product is not among the membership lifecycle hooks")
			}
			if !slices.Contains(core.ResolveAll[authn.AccountLifecycle](reg), authn.AccountLifecycle(p)) {
				t.Error("the product is not among the account lifecycle hooks")
			}
			return nil
		})
		if err != nil {
			t.Fatalf("assembling the module: %v", err)
		}
	})
}

// TestModuleHoldsWithParams checks that the manager the module assembles holds
// the database's blind index, so encoding the params of a Hold yields that
// database's digest instead of panicking.
func TestModuleHoldsWithParams(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		params := map[string]string{"scope": "repo"}
		err := driveModule(t, e, moduleAssembly{}, func(_ context.Context, reg *core.Registry) error {
			p := productOf(t, reg)
			if p.blindIndex == nil {
				return errors.New("the module delivered a manager without the blind index")
			}
			database, err := core.Resolve[db.Database](reg)
			if err != nil {
				return err
			}
			text, digest, err := p.holdParams(params)
			if err != nil {
				return err
			}
			if want := database.BlindIndex(text); digest == "" || digest != want {
				t.Errorf("params digest = %q, want the database's blind index %q", digest, want)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("assembling the module: %v", err)
		}
	})
}

// TestModuleRequiresCatalogs checks that the assembly fails naming the missing
// catalog when the tenant catalog or the transactional one is absent.
func TestModuleRequiresCatalogs(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		cases := []struct {
			name     string
			assembly moduleAssembly
			want     string
		}{
			{"catalog", moduleAssembly{noCatalog: true}, "tenant.Catalog"},
			{"tx catalog", moduleAssembly{noTxCatalog: true}, "catalog.TxCatalog"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				err := driveModule(t, e, tc.assembly, func(context.Context, *core.Registry) error { return nil })
				if !errors.Is(err, core.ErrMissingProvider) {
					t.Fatalf("error = %v, want one wrapping ErrMissingProvider", err)
				}
				if !strings.Contains(err.Error(), tc.want) {
					t.Errorf("error %q does not name %q", err, tc.want)
				}
			})
		}
	})
}

// TestModuleToleratesMissingOptionals checks that the module builds with none,
// some or all of its optional capabilities, takes each one delivered, and
// mounts settings whose domain the settings module enforces.
func TestModuleToleratesMissingOptionals(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		t.Run("none", func(t *testing.T) {
			err := driveProduct(t, e, moduleAssembly{}, func(ctx context.Context, p *product) {
				if p.accounts != nil || p.memberships != nil || p.bus != nil || p.outbox != nil ||
					p.audit != nil || p.kindLog != nil {
					t.Error("an optional dependency is set with none assembled")
				}
				if got := p.tunables.leaseDuration(ctx, 0); got != settingDefaults.LeaseDuration {
					t.Errorf("leaseDuration = %v, want the declared default %v", got, settingDefaults.LeaseDuration)
				}
			})
			if err != nil {
				t.Fatalf("assembling the module: %v", err)
			}
		})

		accounts := &standInAccounts{}
		memberships := &standInMemberships{}
		staging := &standInOutbox{}
		journal := &auditSink{}
		manual := clocktest.New(testEpoch)
		optionals := func() []core.Module {
			return []core.Module{
				log.Module(),
				memory.Module(),
				moduleStandIn("stand-in.accounts", accounts, (*authn.Accounts)(nil)),
				moduleStandIn("stand-in.memberships", memberships, (*authn.Memberships)(nil)),
				moduleStandIn("stand-in.outbox", staging, (*outbox.Outbox)(nil)),
				moduleStandIn("stand-in.audit", journal, (*audit.Audit)(nil)),
				moduleStandIn("stand-in.clock", manual, (*clock.Clock)(nil)),
				moduleStandIn("stand-in.meter", noop.NewMeterProvider(), (*observability.MeterProvider)(nil)),
			}
		}
		checkTaken := func(t *testing.T, p *product) {
			t.Helper()
			if p.accounts != authn.Accounts(accounts) || p.memberships != authn.Memberships(memberships) ||
				p.outbox != outbox.Outbox(staging) || p.audit != audit.Audit(journal) {
				t.Error("an assembled optional dependency did not reach the manager")
			}
			if p.clock != clock.Clock(manual) {
				t.Errorf("the manager's clock is %T, want the assembled one", p.clock)
			}
			if p.bus == nil || p.kindLog == nil {
				t.Error("the event bus or the logger did not reach the manager")
			}
		}

		t.Run("all but settings", func(t *testing.T) {
			a := moduleAssembly{logPath: filepath.Join(t.TempDir(), "log.json"), extra: optionals()}
			err := driveProduct(t, e, a, func(_ context.Context, p *product) { checkTaken(t, p) })
			if err != nil {
				t.Fatalf("assembling the module: %v", err)
			}
		})

		t.Run("all", func(t *testing.T) {
			a := moduleAssembly{
				logPath: filepath.Join(t.TempDir(), "log.json"),
				extra:   append(optionals(), settings.Module()),
				start:   true,
			}
			err := driveModule(t, e, a, func(ctx context.Context, reg *core.Registry) error {
				p := productOf(t, reg)
				checkTaken(t, p)
				store, err := core.Resolve[settings.Store](reg)
				if err != nil {
					return err
				}
				key := settingRenewBefore.path()
				write := func(value float64) error {
					return store.Set(ctx, settings.Write{Layer: settings.Global(), Key: key, Value: value, Actor: "test"})
				}
				for _, out := range []float64{0, 1} {
					if err := write(out); !errors.Is(err, settings.ErrInvalidValue) {
						t.Errorf("writing %s = %v returned %v, want ErrInvalidValue", key, out, err)
					}
				}
				if err := write(0.5); err != nil {
					t.Fatalf("writing %s = 0.5 was refused: %v", key, err)
				}
				if got := p.tunables.renewBefore(ctx); got != 0.5 {
					t.Errorf("after writing %s = 0.5 the tunables read %v", key, got)
				}
				return nil
			})
			if err != nil {
				t.Fatalf("assembling the module: %v", err)
			}
		})
	})
}

// TestModulePrepareRejectsBadConfig checks that an invalid configuration fails
// the assembly in Prepare, before New runs, with ErrInvalidConfig.
func TestModulePrepareRejectsBadConfig(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		built := false
		a := moduleAssembly{
			section: map[string]any{"directory-root": "relative/root"},
			wrap:    wrapNew(func(*product) { built = true }),
		}
		err := driveModule(t, e, a, func(context.Context, *core.Registry) error { return nil })
		if !errors.Is(err, ErrInvalidConfig) {
			t.Fatalf("error = %v, want one wrapping ErrInvalidConfig", err)
		}
		if built {
			t.Error("New built the product although the configuration is invalid")
		}
	})
}

// redactingLog is a log.Logger whose bound loggers mask the values of the
// rules registered before they were bound, as the log module's do, and write
// every record to one buffer.
type redactingLog struct {
	mu       sync.Mutex
	patterns map[string]log.Matcher
	out      bytes.Buffer
}

func newRedactingLog() *redactingLog { return &redactingLog{patterns: map[string]log.Matcher{}} }

func (l *redactingLog) Named(name string) *slog.Logger {
	l.mu.Lock()
	rules := slices.Collect(maps.Values(l.patterns))
	l.mu.Unlock()
	return slog.New(&redactingHandler{log: l, rules: rules}).With(log.ModuleAttrKey, name)
}

func (l *redactingLog) Redaction() log.Redaction { return l }

func (l *redactingLog) AddKeys(...string) {}

func (l *redactingLog) AddPattern(name string, m log.Matcher) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.patterns[name] = m
}

func (l *redactingLog) written() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.out.String()
}

type redactingHandler struct {
	log   *redactingLog
	rules []log.Matcher
	attrs []slog.Attr
}

func (h *redactingHandler) Enabled(context.Context, slog.Level) bool { return true }

func (h *redactingHandler) Handle(ctx context.Context, r slog.Record) error {
	var line bytes.Buffer
	if err := slog.NewTextHandler(&line, nil).WithAttrs(h.attrs).Handle(ctx, r); err != nil {
		return err
	}
	text := line.String()
	for _, rule := range h.rules {
		spans := rule(text)
		slices.SortFunc(spans, func(a, b log.Span) int { return b.Start - a.Start })
		for _, s := range spans {
			text = text[:s.Start] + "[masked]" + text[s.End:]
		}
	}
	h.log.mu.Lock()
	defer h.log.mu.Unlock()
	h.log.out.WriteString(text)
	return nil
}

func (h *redactingHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return &redactingHandler{log: h.log, rules: h.rules, attrs: append(slices.Clone(h.attrs), attrs...)}
}

func (h *redactingHandler) WithGroup(string) slog.Handler { return h }

// TestModuleRegistersSecretRedaction checks that a provider's client secret is
// masked in what the manager's logger writes, and that an assembly without a
// logger still builds.
func TestModuleRegistersSecretRedaction(t *testing.T) {
	section := configProvidersSection(configProviderOf(map[string]any{"client-secret": moduleTestSecret}))
	forEachEngine(t, func(t *testing.T, e engine) {
		t.Run("logger", func(t *testing.T) {
			delivered := newRedactingLog()
			a := moduleAssembly{
				section: section,
				extra:   []core.Module{moduleStandIn("stand-in.log", delivered, (*log.Logger)(nil))},
			}
			err := driveProduct(t, e, a, func(_ context.Context, p *product) {
				p.logger.Info("the token request failed", slog.String("body", "client_secret="+moduleTestSecret))
			})
			if err != nil {
				t.Fatalf("assembling the module: %v", err)
			}
			out := delivered.written()
			if !strings.Contains(out, "the token request failed") {
				t.Fatalf("the manager's logger wrote %q, want the line", out)
			}
			if strings.Contains(out, moduleTestSecret) {
				t.Errorf("the manager's logger wrote the client secret: %q", out)
			}
		})
		t.Run("no logger", func(t *testing.T) {
			a := moduleAssembly{section: section}
			if err := driveModule(t, e, a, func(context.Context, *core.Registry) error { return nil }); err != nil {
				t.Fatalf("assembling the module without a logger: %v", err)
			}
		})
	})
}

// TestModuleInitTakesRunnerAndListeners checks that Init hands the manager the
// assembled Runner and every Listener, and that an assembly without a Runner
// leaves it nil.
func TestModuleInitTakesRunnerAndListeners(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		t.Run("present", func(t *testing.T) {
			runner := &fakeRunner{}
			first, second := &fakeListener{}, &fakeListener{}
			a := moduleAssembly{extra: []core.Module{
				moduleStandIn("stand-in.runner", runner, (*credential.Runner)(nil)),
				listenerModule("stand-in.listener-a", first),
				listenerModule("stand-in.listener-b", second),
			}}
			err := driveProduct(t, e, a, func(_ context.Context, p *product) {
				if p.runner != credential.Runner(runner) {
					t.Errorf("the manager's runner is %v, want the assembled one", p.runner)
				}
				want := []credential.Listener{first, second}
				if !slices.Equal(p.listeners, want) {
					t.Errorf("the manager's listeners are %v, want %v", p.listeners, want)
				}
			})
			if err != nil {
				t.Fatalf("assembling the module: %v", err)
			}
		})
		t.Run("absent", func(t *testing.T) {
			err := driveProduct(t, e, moduleAssembly{}, func(_ context.Context, p *product) {
				if p.runner != nil || len(p.listeners) != 0 {
					t.Errorf("the manager has runner %v and listeners %v, want none", p.runner, p.listeners)
				}
			})
			if err != nil {
				t.Fatalf("assembling the module without a runner: %v", err)
			}
		})
	})
}

// subscribeRecorder stands in for subscribeMembers and records each bus it is
// given.
type subscribeRecorder struct {
	mu   sync.Mutex
	got  []event.Bus
	fail error
}

func (r *subscribeRecorder) subscribe(bus event.Bus) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.got = append(r.got, bus)
	return r.fail
}

func (r *subscribeRecorder) buses() []event.Bus {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.got)
}

// subscriptionBus is an event bus stand-in that records what is subscribed on
// it.
type subscriptionBus struct {
	event.Bus
	subscribed []string
}

func (b *subscriptionBus) Subscribe(eventType, name string, _ event.Handler) {
	b.subscribed = append(b.subscribed, eventType+"/"+name)
}

// TestModuleInitSubscribesMembers checks that Init subscribes to the membership
// events exactly once, on the assembled event bus.
func TestModuleInitSubscribesMembers(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		bus := &subscriptionBus{}
		recorder := &subscribeRecorder{}
		a := moduleAssembly{
			extra: []core.Module{moduleStandIn("stand-in.bus", bus, (*event.Bus)(nil))},
			wrap:  wrapNew(func(p *product) { p.subscribe = recorder.subscribe }),
		}
		if err := driveModule(t, e, a, func(context.Context, *core.Registry) error { return nil }); err != nil {
			t.Fatalf("assembling the module: %v", err)
		}
		got := recorder.buses()
		if len(got) != 1 || got[0] != event.Bus(bus) {
			t.Errorf("subscribeMembers was given %v, want the assembled bus once", got)
		}
	})
}

// TestModuleInitFailsWhenSubscribeFails checks that a failed subscription
// fails Init naming the module, after the Runner and the Listeners were taken
// up.
func TestModuleInitFailsWhenSubscribeFails(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		bus := &subscriptionBus{}
		runner := &fakeRunner{}
		listener := &fakeListener{}
		recorder := &subscribeRecorder{fail: errors.New("the bus refused the subscription")}
		var built *product
		a := moduleAssembly{
			extra: []core.Module{
				moduleStandIn("stand-in.bus", bus, (*event.Bus)(nil)),
				moduleStandIn("stand-in.runner", runner, (*credential.Runner)(nil)),
				listenerModule("stand-in.listener", listener),
			},
			wrap: wrapNew(func(p *product) {
				built = p
				p.subscribe = recorder.subscribe
			}),
		}
		err := driveModule(t, e, a, func(context.Context, *core.Registry) error { return nil })
		if !errors.Is(err, recorder.fail) {
			t.Fatalf("error = %v, want one wrapping the subscription's", err)
		}
		if !strings.Contains(err.Error(), ModuleName) {
			t.Errorf("error %q does not name %s", err, ModuleName)
		}
		if built == nil {
			t.Fatal("New did not build the product")
		}
		if built.runner != credential.Runner(runner) ||
			!slices.Equal(built.listeners, []credential.Listener{listener}) {
			t.Error("the Runner and the Listener were not taken up before the subscription")
		}
	})
}

// TestModuleInitWithoutBusSkipsSubscribe checks that Init does not subscribe
// and succeeds when the assembly has no event bus.
func TestModuleInitWithoutBusSkipsSubscribe(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		recorder := &subscribeRecorder{}
		a := moduleAssembly{wrap: wrapNew(func(p *product) { p.subscribe = recorder.subscribe })}
		if err := driveModule(t, e, a, func(context.Context, *core.Registry) error { return nil }); err != nil {
			t.Fatalf("assembling the module: %v", err)
		}
		if got := recorder.buses(); len(got) != 0 {
			t.Errorf("subscribeMembers was called %d times without a bus, want none", len(got))
		}
	})
}

// TestModuleRejectsDuplicateKinds checks that another enabled module declaring
// a built-in kind's name fails the assembly naming both modules.
func TestModuleRejectsDuplicateKinds(t *testing.T) {
	const other = "credential.duplicate-kinds"
	forEachEngine(t, func(t *testing.T, e engine) {
		a := moduleAssembly{extra: []core.Module{
			kindModule(other, "", credential.Kind{Name: kindStatic, Form: credential.FormValue, FreeForm: true}),
		}}
		err := driveModule(t, e, a, func(context.Context, *core.Registry) error { return nil })
		if err == nil {
			t.Fatal("the assembly succeeded with two modules declaring the kind static")
		}
		for _, want := range []string{`"` + kindStatic + `"`, `"` + ModuleName + `"`, `"` + other + `"`} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("error %q does not name %s", err, want)
			}
		}
	})
}

// TestModuleSkipsDisabledModuleKinds checks that the kinds of a module that
// stood down are not in the registry while those of an enabled one are.
func TestModuleSkipsDisabledModuleKinds(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		a := moduleAssembly{extra: []core.Module{
			kindModule("credential.standby-kinds", "switched off for this case",
				credential.Kind{Name: "standby", Form: credential.FormValue, FreeForm: true}),
			kindModule("credential.extra-kinds", "",
				credential.Kind{Name: "extra", Form: credential.FormValue, FreeForm: true}),
		}}
		err := driveProduct(t, e, a, func(_ context.Context, p *product) {
			if _, ok := p.kinds.lookup("standby"); ok {
				t.Error("the kind of the module that stood down is in the registry")
			}
			if _, ok := p.kinds.lookup("extra"); !ok {
				t.Error("the kind of the enabled module is not in the registry")
			}
		})
		if err != nil {
			t.Fatalf("assembling the module: %v", err)
		}
	})
}

// TestModuleKeepsSSHAgentWithoutAgents checks that the ssh-agent kind is in
// the registry when the configuration declares no agent.
func TestModuleKeepsSSHAgentWithoutAgents(t *testing.T) {
	sections := map[string]map[string]any{
		"no kinds":     {},
		"empty agents": configAgentsSection(map[string]any{}),
	}
	forEachEngine(t, func(t *testing.T, e engine) {
		for name, section := range sections {
			t.Run(name, func(t *testing.T) {
				err := driveProduct(t, e, moduleAssembly{section: section}, func(_ context.Context, p *product) {
					if _, ok := p.kinds.lookup(kindSSHAgent); !ok {
						t.Error("the ssh-agent kind is not in the registry")
					}
				})
				if err != nil {
					t.Fatalf("assembling the module: %v", err)
				}
			})
		}
	})
}
