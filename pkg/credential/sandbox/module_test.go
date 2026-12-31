package sandbox

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"github.com/vislake/speed/pkg/clock"
	"github.com/vislake/speed/pkg/clock/clocktest"
	hostconfig "github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/credential/delivery"
	"github.com/vislake/speed/pkg/credential/internal/helperwire"
	"github.com/vislake/speed/pkg/event"
	"github.com/vislake/speed/pkg/log"
	sbx "github.com/vislake/speed/pkg/sandbox"
	"github.com/vislake/speed/pkg/tenant"
)

// moduleTestLogger is a log.Logger that records the names it was asked for and
// logs into a logRecorder.
type moduleTestLogger struct {
	mu    sync.Mutex
	names []string
	logs  logRecorder
	named *slog.Logger
}

func (l *moduleTestLogger) Named(name string) *slog.Logger {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.names = append(l.names, name)
	l.named = l.logs.logger()
	return l.named
}

func (l *moduleTestLogger) Redaction() log.Redaction { return moduleNoRedaction{} }

type moduleNoRedaction struct{}

func (moduleNoRedaction) AddKeys(...string)              {}
func (moduleNoRedaction) AddPattern(string, log.Matcher) {}

// moduleRig holds the doubles an assembly was given.
type moduleRig struct {
	sandboxes  *fakeSandboxes
	deliveries *fakeDeliveries
	helpers    *fakeHelpers
	catalog    *fakeCatalog
	clock      *clocktest.Manual
	logger     *moduleTestLogger
	bus        *fakeBus
}

// moduleAssembly describes what a module case assembles around the module.
type moduleAssembly struct {
	// omit names a required capability to leave out: sandboxes, deliveries,
	// helpers or catalog.
	omit string
	// noOptionals leaves out the clock, the logger and the event bus.
	noOptionals bool
	// body is the configuration file body; empty means the default one.
	body string
}

func moduleStandIn(name string, instance any, token core.Token) core.Module {
	return core.Module{
		Name:     name,
		Provides: []core.Provision{{Token: token, Exclusive: true}},
		New:      func(context.Context, *core.Registry) (any, error) { return instance, nil },
	}
}

// moduleDrive assembles the module with stand-in providers, drives it to the
// init stage and runs action against the registry. Stop has run when it
// returns.
func moduleDrive(t *testing.T, a moduleAssembly, action func(ctx context.Context, reg *core.Registry) error) (*moduleRig, error) {
	t.Helper()
	rig := &moduleRig{
		sandboxes:  &fakeSandboxes{},
		deliveries: &fakeDeliveries{},
		helpers:    &fakeHelpers{},
		catalog:    &fakeCatalog{},
		clock:      clocktest.New(testStart),
		logger:     &moduleTestLogger{},
		bus:        &fakeBus{},
	}
	body := a.body
	if body == "" {
		body = moduleTestBody(t, testMountSource, true)
	}

	reg := core.New()
	reg.Register(hostconfig.Module())
	reg.Supply(moduleTestReader(t, body), hostconfig.ModuleName)
	reg.Register(Module())
	names := []string{ModuleName, hostconfig.ModuleName}
	standIns := []struct {
		omit     string
		optional bool
		module   core.Module
	}{
		{"sandboxes", false, moduleStandIn("stand-in.sandboxes", rig.sandboxes, (*sbx.Sandboxes)(nil))},
		{"deliveries", false, moduleStandIn("stand-in.deliveries", rig.deliveries, (*delivery.Deliveries)(nil))},
		{"helpers", false, moduleStandIn("stand-in.helpers", rig.helpers, (*delivery.Helpers)(nil))},
		{"catalog", false, moduleStandIn("stand-in.catalog", rig.catalog, (*tenant.Catalog)(nil))},
		{"clock", true, moduleStandIn("stand-in.clock", rig.clock, (*clock.Clock)(nil))},
		{"logger", true, moduleStandIn("stand-in.logger", rig.logger, (*log.Logger)(nil))},
		{"bus", true, moduleStandIn("stand-in.bus", rig.bus, (*event.Bus)(nil))},
	}
	for _, s := range standIns {
		if s.omit == a.omit || (s.optional && a.noOptionals) {
			continue
		}
		reg.Register(s.module)
		names = append(names, s.module.Name)
	}
	err := reg.Drive(t.Context(), core.Drive{
		Depth:        core.StageInit,
		Participants: names,
		Action:       action,
	})
	return rig, err
}

// moduleProduct resolves the module's instance through the carrier capability.
func moduleProduct(t *testing.T, reg *core.Registry) *product {
	t.Helper()
	carrier, err := core.Resolve[delivery.Carrier](reg)
	if err != nil {
		t.Fatalf("resolving the carrier: %v", err)
	}
	p, ok := carrier.(*product)
	if !ok {
		t.Fatalf("the carrier is %T, want *product", carrier)
	}
	return p
}

// TestModuleDescriptor checks the descriptor: the name, the required and the
// optional capabilities, the three deliveries with their exclusiveness, the
// configuration schema, the callbacks it has and the registration in the
// process registry.
func TestModuleDescriptor(t *testing.T) {
	m := Module()
	if m.Name != ModuleName || ModuleName != "credential.sandbox" {
		t.Errorf("Name = %q, ModuleName = %q, want credential.sandbox", m.Name, ModuleName)
	}

	wantRequired := []core.Token{
		(*sbx.Sandboxes)(nil), (*delivery.Deliveries)(nil), (*delivery.Helpers)(nil), (*tenant.Catalog)(nil),
	}
	wantOptional := []core.Token{(*clock.Clock)(nil), (*log.Logger)(nil), (*event.Bus)(nil)}
	required := map[core.Token]bool{}
	optional := map[core.Token]bool{}
	for _, r := range m.Requires {
		if r.Optional {
			optional[r.Token] = true
		} else {
			required[r.Token] = true
		}
	}
	if len(m.Requires) != len(wantRequired)+len(wantOptional) {
		t.Errorf("Requires = %d entries, want %d", len(m.Requires), len(wantRequired)+len(wantOptional))
	}
	for _, token := range wantRequired {
		if !required[token] {
			t.Errorf("%T is not a required capability", token)
		}
	}
	for _, token := range wantOptional {
		if !optional[token] {
			t.Errorf("%T is not an optional capability", token)
		}
	}

	wantProvides := map[core.Token]bool{
		(*delivery.Carrier)(nil):  false,
		(*sbx.CallHandler)(nil):   false,
		(*credential.Runner)(nil): true,
	}
	if len(m.Provides) != len(wantProvides) {
		t.Fatalf("Provides = %d entries, want %d", len(m.Provides), len(wantProvides))
	}
	for _, p := range m.Provides {
		exclusive, ok := wantProvides[p.Token]
		if !ok {
			t.Errorf("unexpected provision %T", p.Token)
			continue
		}
		if p.Exclusive != exclusive {
			t.Errorf("%T: Exclusive = %v, want %v", p.Token, p.Exclusive, exclusive)
		}
	}

	if len(m.Resources) != 1 {
		t.Fatalf("Resources = %d entries, want the configuration schema alone", len(m.Resources))
	}
	schema, ok := m.Resources[0].(hostconfig.Schema)
	if !ok {
		t.Fatalf("Resources[0] is %T, want a configuration schema", m.Resources[0])
	}
	if schema.Namespace != ModuleName {
		t.Errorf("the schema is mounted at %q, want %q", schema.Namespace, ModuleName)
	}
	if _, ok := schema.Items["mount-source"]; !ok {
		t.Errorf("the schema declares no mount-source item: %v", schema.Items)
	}

	if m.Prepare == nil || m.New == nil || m.Init == nil || m.Stop == nil {
		t.Errorf("a callback is missing: Prepare %v, New %v, Init %v, Stop %v",
			m.Prepare != nil, m.New != nil, m.Init != nil, m.Stop != nil)
	}
	if m.Migrate != nil || m.Start != nil || m.Serve != nil || m.Close != nil {
		t.Errorf("a callback is set that the module does not have: Migrate %v, Start %v, Serve %v, Close %v",
			m.Migrate != nil, m.Start != nil, m.Serve != nil, m.Close != nil)
	}

	if _, ok := core.ProcessRegistry.Lookup(ModuleName); !ok {
		t.Errorf("%s is not in the process registry", ModuleName)
	}
}

// TestModuleAssembles checks that the module assembles around stand-in
// providers, delivers its one instance as the carrier, the call handler and
// the runner, and builds it from the configuration and the optional
// providers.
func TestModuleAssembles(t *testing.T) {
	var seen *product
	rig, err := moduleDrive(t, moduleAssembly{}, func(_ context.Context, reg *core.Registry) error {
		seen = moduleProduct(t, reg)
		handler, resolveErr := core.Resolve[sbx.CallHandler](reg)
		if resolveErr != nil {
			return resolveErr
		}
		runner, resolveErr := core.Resolve[credential.Runner](reg)
		if resolveErr != nil {
			return resolveErr
		}
		if handler != sbx.CallHandler(seen) || runner != credential.Runner(seen) {
			t.Errorf("the capabilities are not one instance: carrier %T, handler %T, runner %T", seen, handler, runner)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("assembling the module: %v", err)
	}
	if seen == nil {
		t.Fatal("the action did not run")
	}
	if seen.Kind() != Kind || seen.Service() != serviceName {
		t.Errorf("Kind = %q, Service = %q, want %q and %q", seen.Kind(), seen.Service(), Kind, serviceName)
	}
	if seen.mountSource != testMountSource {
		t.Errorf("mountSource = %q, want %q", seen.mountSource, testMountSource)
	}
	if seen.sandboxes != sbx.Sandboxes(rig.sandboxes) || seen.deliveries != delivery.Deliveries(rig.deliveries) ||
		seen.helpers != delivery.Helpers(rig.helpers) || seen.catalog != tenant.Catalog(rig.catalog) {
		t.Error("the instance does not hold the providers the assembly gave it")
	}
	if seen.clock != clock.Clock(rig.clock) {
		t.Error("the instance does not hold the clock the assembly gave it")
	}
	if got := rig.logger.names; len(got) != 1 || got[0] != ModuleName {
		t.Errorf("the logger was asked for the names %v, want [%s]", got, ModuleName)
	}
	if seen.logger != rig.logger.named {
		t.Error("the instance does not hold the logger the assembly's logger named for it")
	}
}

// TestModuleRequiresProviders checks that assembly fails, naming the missing
// capability, when any one required provider is absent.
func TestModuleRequiresProviders(t *testing.T) {
	noop := func(context.Context, *core.Registry) error { return nil }
	for omit, want := range map[string]string{
		"sandboxes":  "Sandboxes",
		"deliveries": "Deliveries",
		"helpers":    "Helpers",
		"catalog":    "Catalog",
	} {
		t.Run(omit, func(t *testing.T) {
			_, err := moduleDrive(t, moduleAssembly{omit: omit}, noop)
			if !errors.Is(err, core.ErrMissingProvider) {
				t.Fatalf("error = %v, want one wrapping ErrMissingProvider", err)
			}
			if !strings.Contains(err.Error(), want) {
				t.Errorf("error %q does not name %q", err, want)
			}
		})
	}
}

// TestModuleToleratesMissingOptionals checks that the module assembles with
// no clock, logger or event bus, and then runs on the real clock and a
// logger that discards.
func TestModuleToleratesMissingOptionals(t *testing.T) {
	var seen *product
	rig, err := moduleDrive(t, moduleAssembly{noOptionals: true}, func(_ context.Context, reg *core.Registry) error {
		seen = moduleProduct(t, reg)
		return nil
	})
	if err != nil {
		t.Fatalf("assembling the module: %v", err)
	}
	if seen == nil || seen.clock == nil || seen.logger == nil {
		t.Fatalf("the instance is %+v, want one with a clock and a logger", seen)
	}
	if got := len(rig.logger.names); got != 0 {
		t.Errorf("the logger stand-in was asked %d times though it was left out", got)
	}
}

// TestModuleInitSubscribesWithBus checks that Init subscribes the instance to
// the resumed and destroyed events under the module's name, and to nothing
// else.
func TestModuleInitSubscribesWithBus(t *testing.T) {
	rig, err := moduleDrive(t, moduleAssembly{}, func(context.Context, *core.Registry) error { return nil })
	if err != nil {
		t.Fatalf("assembling the module: %v", err)
	}
	got := map[string]string{}
	for _, s := range rig.bus.subscribeCalls.all() {
		got[s.EventType] = s.Name
	}
	want := map[string]string{sbx.EventStateResumed: ModuleName, sbx.EventStateDestroyed: ModuleName}
	if n := rig.bus.subscribeCalls.count(); n != len(want) {
		t.Errorf("Subscribe was called %d times, want %d", n, len(want))
	}
	for eventType, name := range want {
		if got[eventType] != name {
			t.Errorf("event %q: subscriber %q, want %q", eventType, got[eventType], name)
		}
	}
}

// TestModuleInitWithoutBus checks that Init succeeds when the assembly has no
// event bus, and that the bus of another assembly is not touched.
func TestModuleInitWithoutBus(t *testing.T) {
	rig, err := moduleDrive(t, moduleAssembly{noOptionals: true}, func(context.Context, *core.Registry) error { return nil })
	if err != nil {
		t.Fatalf("assembling the module without a bus: %v", err)
	}
	if n := rig.bus.subscribeCalls.count(); n != 0 {
		t.Errorf("the bus left out of the assembly got %d subscriptions", n)
	}
}

// TestModuleInitIgnoresForeignInstance checks that Init answers nil and
// subscribes nothing when the instance is not the module's product, as a
// host-supplied stand-in instance is.
func TestModuleInitIgnoresForeignInstance(t *testing.T) {
	for name, instance := range map[string]any{"nil": nil, "nil product": (*product)(nil), "foreign": "not a product"} {
		t.Run(name, func(t *testing.T) {
			var initErr error
			var before, after int
			_, err := moduleDrive(t, moduleAssembly{}, func(ctx context.Context, reg *core.Registry) error {
				before = rigSubscribeCount(reg)
				initErr = Module().Init(ctx, reg, instance)
				after = rigSubscribeCount(reg)
				return nil
			})
			if err != nil {
				t.Fatalf("driving the module: %v", err)
			}
			if before != 2 {
				t.Fatalf("the module's own Init made %d subscriptions, want 2", before)
			}
			if initErr != nil {
				t.Errorf("Init = %v, want nil", initErr)
			}
			if after != before {
				t.Errorf("Init subscribed %d times for the instance, want none", after-before)
			}
		})
	}
}

// rigSubscribeCount reports how many subscriptions the event bus of reg has
// taken so far.
func rigSubscribeCount(reg *core.Registry) int {
	bus, err := core.Resolve[event.Bus](reg)
	if err != nil {
		return -1
	}
	fake, ok := bus.(*fakeBus)
	if !ok {
		return -1
	}
	return fake.subscribeCalls.count()
}

// moduleStopRequest is a valid request of the helper program.
func moduleStopRequest(t *testing.T) []byte {
	t.Helper()
	return handlerRequest(t, helperwire.Request{Path: "/.speed-scratch/helper", Args: []string{"get"}})
}

// TestModuleStopMarksStopping checks that after Stop the handler answers
// "retry" without calling the helper answerer, that a request before Stop is
// answered, and that Stop and concurrent requests do not race.
func TestModuleStopMarksStopping(t *testing.T) {
	t.Run("assembled", func(t *testing.T) {
		var seen *product
		request := moduleStopRequest(t)
		rig, err := moduleDrive(t, moduleAssembly{}, func(ctx context.Context, reg *core.Registry) error {
			seen = moduleProduct(t, reg)
			out, err := seen.HandleCall(withTestTenant(ctx, "t1"), "sb-1", request)
			if err != nil {
				return err
			}
			if r := handlerReply(t, out); r.Retry {
				t.Error("the handler asked for a retry before Stop")
			}
			return nil
		})
		if err != nil {
			t.Fatalf("driving the module: %v", err)
		}
		if got := rig.helpers.answerCalls.count(); got != 1 {
			t.Fatalf("Answer was called %d times before Stop, want once", got)
		}
		out, err := seen.HandleCall(withTestTenant(t.Context(), "t1"), "sb-1", request)
		if err != nil {
			t.Fatalf("HandleCall after Stop = %v, want nil", err)
		}
		if diff := handlerReplyDiff(handlerReply(t, out), helperwire.Reply{Retry: true}); diff != "" {
			t.Errorf("the reply after Stop differs from a plain retry in %s", diff)
		}
		if got := rig.helpers.answerCalls.count(); got != 1 {
			t.Errorf("Answer was called %d times in all, want the one before Stop", got)
		}
	})

	t.Run("concurrent", func(t *testing.T) {
		r := newTestProduct(t)
		request := moduleStopRequest(t)
		const callers = 16
		replies := make([]helperwire.Reply, callers)
		var started, done sync.WaitGroup
		started.Add(callers)
		done.Add(callers)
		release := make(chan struct{})
		for i := range callers {
			go func() {
				defer done.Done()
				started.Done()
				<-release
				out, err := r.p.HandleCall(withTestTenant(t.Context(), "t1"), "sb-1", request)
				if err != nil {
					t.Errorf("caller %d: HandleCall = %v", i, err)
					return
				}
				reply, err := helperwire.DecodeReply(bytes.NewReader(out))
				if err != nil {
					t.Errorf("caller %d: the reply of %d bytes does not decode", i, len(out))
					return
				}
				replies[i] = reply
			}()
		}
		started.Wait()
		close(release)
		if err := Module().Stop(t.Context(), nil, r.p); err != nil {
			t.Errorf("Stop = %v, want nil", err)
		}
		done.Wait()
		retried := 0
		for _, reply := range replies {
			if reply.Retry {
				retried++
			}
		}
		if answered := r.helpers.answerCalls.count(); answered+retried != callers {
			t.Errorf("%d requests were answered and %d asked to retry, want %d in all", answered, retried, callers)
		}
		out, err := r.p.HandleCall(withTestTenant(t.Context(), "t1"), "sb-1", request)
		if err != nil {
			t.Fatalf("HandleCall after Stop = %v", err)
		}
		if diff := handlerReplyDiff(handlerReply(t, out), helperwire.Reply{Retry: true}); diff != "" {
			t.Errorf("the reply after Stop differs from a plain retry in %s", diff)
		}
	})
}

// TestModuleStopBeforeInit checks that Stop does nothing, and reports
// nothing, for an instance that was never initialised: nil or of another
// type.
func TestModuleStopBeforeInit(t *testing.T) {
	for name, instance := range map[string]any{"nil": nil, "nil product": (*product)(nil), "foreign": "not a product"} {
		t.Run(name, func(t *testing.T) {
			if err := Module().Stop(t.Context(), nil, instance); err != nil {
				t.Errorf("Stop = %v, want nil", err)
			}
		})
	}
}
