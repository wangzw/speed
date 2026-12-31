package manager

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
	"sync/atomic"
	"testing"
	"time"

	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/metric/noop"

	hostconfig "github.com/vislake/speed/pkg/config"
	jsonformat "github.com/vislake/speed/pkg/config/format/json"
	filesource "github.com/vislake/speed/pkg/config/source/file"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/db"
	"github.com/vislake/speed/pkg/sandbox"
)

const startKeylessPrefix = "SPEEDSANDBOXSTARTKEYLESS"

var startFullCapabilities = sandbox.Capabilities{DiskLimit: true, Isolation: true}

// openKeylessDatabase delivers the engine's database capability assembled
// without a field-encryption key.
func openKeylessDatabase(t *testing.T, e engine) db.Database {
	t.Helper()
	body, err := json.Marshal(map[string]any{
		"db": map[string]any{e.section: map[string]any{"dsn": e.locate(t)}},
	})
	if err != nil {
		t.Fatalf("encoding the configuration: %v", err)
	}
	locator := filepath.Join(t.TempDir(), "config.json")
	if err = os.WriteFile(locator, body, 0o600); err != nil {
		t.Fatalf("writing the primary config source: %v", err)
	}
	modules := []core.Module{e.module}
	loading := core.New()
	loading.Register(jsonformat.Module())
	loading.Register(filesource.Module())
	loading.Register(core.Module{
		Name: "host",
		Resources: []any{hostconfig.HostIdentity{
			Prefix:         startKeylessPrefix,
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

	delivered := make(chan db.Database, 1)
	release := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- reg.Drive(context.Background(), core.Drive{
			Depth:        core.StageStart,
			Participants: names,
			Action: func(_ context.Context, reg *core.Registry) error {
				database, resolveErr := core.Resolve[db.Database](reg)
				if resolveErr != nil {
					return resolveErr
				}
				delivered <- database
				<-release
				return nil
			},
		})
	}()
	select {
	case database := <-delivered:
		t.Cleanup(func() {
			close(release)
			if driveErr := <-done; driveErr != nil {
				t.Errorf("shutting the keyless assembly down: %v", driveErr)
			}
		})
		return database
	case driveErr := <-done:
		if driveErr == nil {
			driveErr = errors.New("the drive ended without delivering the capability")
		}
		t.Fatalf("delivering the keyless capability: %v", driveErr)
		return nil
	}
}

type startFixture struct {
	p       *product
	tm      *testManager
	logs    *lockedBuffer
	rounds  atomic.Int32
	release chan struct{}
}

// newStartProduct builds a product on the engine's keyed database with a
// manual clock, a fake outbox, a counting reconciliation round and a captured
// log.
func newStartProduct(t *testing.T, e engine, cfg config) *startFixture {
	t.Helper()
	tm := newTestManager(t, e, withConfig(cfg), withOutbox())
	tm.runtime.setCapabilities(startFullCapabilities)
	logger, logs := newTunablesLogger()
	tm.m.logger = logger
	f := &startFixture{p: &product{manager: tm.m}, tm: tm, logs: logs}
	f.p.reconcileRound = func(ctx context.Context) error {
		f.rounds.Add(1)
		if f.release != nil {
			select {
			case <-f.release:
			case <-ctx.Done():
			}
		}
		return nil
	}
	t.Cleanup(func() {
		if err := f.p.stop(context.Background()); err != nil {
			t.Errorf("stopping the product: %v", err)
		}
	})
	return f
}

func startWaitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(coretest.Scale(time.Second))
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

func infoLines(out *lockedBuffer) []string {
	var lines []string
	for line := range strings.SplitSeq(out.String(), "\n") {
		if strings.Contains(line, "level=INFO") {
			lines = append(lines, line)
		}
	}
	return lines
}

// TestStartFailsWithoutEncryptionKey checks that starting fails with an
// invalid-config error naming the missing encryption key when the database has
// none, and succeeds when it has one.
func TestStartFailsWithoutEncryptionKey(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		keyed := newStartProduct(t, e, config{})
		if err := keyed.p.start(t.Context()); err != nil {
			t.Fatalf("start on a database with a key: %v", err)
		}

		keyless := newStartProduct(t, e, config{})
		keyless.p.db = openKeylessDatabase(t, e).DB()
		err := keyless.p.start(t.Context())
		if !errors.Is(err, sandbox.ErrInvalidConfig) {
			t.Fatalf("start on a database without a key = %v, want one wrapping ErrInvalidConfig", err)
		}
		if !strings.Contains(err.Error(), "encryption key") {
			t.Errorf("error %q does not name the missing key", err)
		}
		if got := strings.Count(err.Error(), "invalid config"); got != 1 {
			t.Errorf("error %q carries the invalid-config prefix %d times, want once", err, got)
		}
	})
}

// TestStartDiagnostics checks that start logs exactly one informational line
// naming the setting concerned when reconciliation is off, root is allowed, or
// the runtime lacks disk limits or isolation.
func TestStartDiagnostics(t *testing.T) {
	cases := []struct {
		name    string
		cfg     config
		caps    sandbox.Capabilities
		setting string
		value   string
	}{
		{"reconcile off", config{}, startFullCapabilities, "reconcile-interval", "value=0s"},
		{"allow root", config{AllowRoot: true, ReconcileInterval: time.Minute}, startFullCapabilities, "allow-root", "value=true"},
		{"no disk limit", config{ReconcileInterval: time.Minute}, sandbox.Capabilities{Isolation: true}, "runtime.disk-limit", "value=false"},
		{"no isolation", config{ReconcileInterval: time.Minute}, sandbox.Capabilities{DiskLimit: true}, "runtime.isolation", "value=false"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			forEachEngine(t, func(t *testing.T, e engine) {
				f := newStartProduct(t, e, tc.cfg)
				f.tm.runtime.setCapabilities(tc.caps)
				if err := f.p.start(t.Context()); err != nil {
					t.Fatalf("start: %v", err)
				}
				lines := infoLines(f.logs)
				if len(lines) != 1 {
					t.Fatalf("diagnostic lines = %q, want exactly one", lines)
				}
				if !strings.Contains(lines[0], `msg="`+ModuleName+": ") {
					t.Errorf("line %q does not start its message with %q", lines[0], ModuleName+": ")
				}
				if !strings.Contains(lines[0], "setting="+tc.setting) || !strings.Contains(lines[0], tc.value) {
					t.Errorf("line %q does not carry setting=%s and %s", lines[0], tc.setting, tc.value)
				}
				if tc.setting == "reconcile-interval" && !strings.Contains(lines[0], "deleted tenants") {
					t.Errorf("line %q does not say what stays behind", lines[0])
				}
			})
		})
	}
}

// TestDiagnosticNoOutbox checks that start logs one informational line naming
// the outbox setting when the manager has none, writes none for it when there
// is one, and leaves the other diagnostics as they are.
func TestDiagnosticNoOutbox(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		with := newStartProduct(t, e, config{ReconcileInterval: time.Minute})
		if err := with.p.start(t.Context()); err != nil {
			t.Fatalf("start with an outbox: %v", err)
		}
		if lines := infoLines(with.logs); len(lines) != 0 {
			t.Errorf("diagnostic lines with an outbox = %q, want none", lines)
		}

		without := newStartProduct(t, e, config{ReconcileInterval: time.Minute})
		without.p.outbox = nil
		if err := without.p.start(t.Context()); err != nil {
			t.Fatalf("start without an outbox: %v", err)
		}
		lines := infoLines(without.logs)
		if len(lines) != 1 {
			t.Fatalf("diagnostic lines without an outbox = %q, want exactly one", lines)
		}
		for _, want := range []string{`msg="` + ModuleName + ": ", "setting=outbox", "value=false", "publish no events"} {
			if !strings.Contains(lines[0], want) {
				t.Errorf("line %q does not carry %q", lines[0], want)
			}
		}

		others := newStartProduct(t, e, config{AllowRoot: true})
		others.p.outbox = nil
		others.tm.runtime.setCapabilities(sandbox.Capabilities{})
		if err := others.p.start(t.Context()); err != nil {
			t.Fatalf("start with every diagnostic: %v", err)
		}
		settings := make([]string, 0, 5)
		for _, line := range infoLines(others.logs) {
			for _, s := range []string{"reconcile-interval", "allow-root", "runtime.disk-limit", "runtime.isolation", "outbox"} {
				if strings.Contains(line, "setting="+s+" ") || strings.HasSuffix(line, "setting="+s) {
					settings = append(settings, s)
				}
			}
		}
		want := []string{"reconcile-interval", "allow-root", "runtime.disk-limit", "runtime.isolation", "outbox"}
		if !slices.Equal(settings, want) {
			t.Errorf("diagnostic settings = %q, want %q", settings, want)
		}
	})
}

// TestStartQuietWhenFullyConfigured checks that start logs no diagnostic when
// reconciliation is on, root is not allowed and the runtime supports disk
// limits and isolation.
func TestStartQuietWhenFullyConfigured(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newStartProduct(t, e, config{ReconcileInterval: time.Minute})
		if err := f.p.start(t.Context()); err != nil {
			t.Fatalf("start: %v", err)
		}
		if lines := infoLines(f.logs); len(lines) != 0 {
			t.Errorf("diagnostic lines = %q, want none", lines)
		}
	})
}

// TestReconcileLoopRunsAndStops checks that the reconcile loop runs a round at
// start and then once per interval, and that stop ends the rounds and may be
// called before start or repeatedly.
func TestReconcileLoopRunsAndStops(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		interval := time.Minute
		f := newStartProduct(t, e, config{ReconcileInterval: interval})
		if err := f.p.stop(t.Context()); err != nil {
			t.Fatalf("stop before start: %v", err)
		}
		if err := f.p.start(t.Context()); err != nil {
			t.Fatalf("start: %v", err)
		}
		startWaitFor(t, "the round at start", func() bool { return f.rounds.Load() == 1 })
		startWaitFor(t, "the loop to arm its timer", func() bool { return f.tm.manual.Waiters() > 0 })
		f.tm.manual.Advance(interval)
		startWaitFor(t, "the round after the interval", func() bool { return f.rounds.Load() == 2 })

		if err := f.p.stop(t.Context()); err != nil {
			t.Fatalf("stop: %v", err)
		}
		if err := f.p.stop(t.Context()); err != nil {
			t.Fatalf("second stop: %v", err)
		}
		f.tm.manual.Advance(2 * interval)
		time.Sleep(10 * time.Millisecond)
		if got := f.rounds.Load(); got != 2 {
			t.Errorf("rounds after stop = %d, want 2", got)
		}
	})
}

// TestReconcileOffStartsNoLoop checks that with reconciliation off start
// creates no loop and no round ever runs.
func TestReconcileOffStartsNoLoop(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newStartProduct(t, e, config{})
		if err := f.p.start(t.Context()); err != nil {
			t.Fatalf("start: %v", err)
		}
		f.tm.manual.Advance(time.Hour)
		time.Sleep(10 * time.Millisecond)
		if got := f.rounds.Load(); got != 0 {
			t.Errorf("rounds = %d, want none", got)
		}
		if f.p.reconcile != nil {
			t.Error("a loop exists with reconciliation off")
		}
	})
}

type countingRegistration struct {
	metric.Registration
	unregistered atomic.Int32
}

func (r *countingRegistration) Unregister() error {
	r.unregistered.Add(1)
	return nil
}

// TestStartRegistersGauges checks that start registers the gauges once when a
// meter is present, returns a registration failure, and registers nothing
// without a meter.
func TestStartRegistersGauges(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newStartProduct(t, e, config{})
		var calls atomic.Int32
		f.p.meter = noop.NewMeterProvider().Meter(meterName)
		f.p.gaugeRegistrar = func(metric.Meter) (metric.Registration, error) {
			calls.Add(1)
			return &countingRegistration{}, nil
		}
		if err := f.p.start(t.Context()); err != nil {
			t.Fatalf("start: %v", err)
		}
		if got := calls.Load(); got != 1 {
			t.Errorf("registrations = %d, want 1", got)
		}

		failing := newStartProduct(t, e, config{})
		want := errors.New("registration refused")
		failing.p.meter = noop.NewMeterProvider().Meter(meterName)
		failing.p.gaugeRegistrar = func(metric.Meter) (metric.Registration, error) { return nil, want }
		if err := failing.p.start(t.Context()); !errors.Is(err, want) {
			t.Errorf("start with a refused registration = %v, want %v", err, want)
		}

		quiet := newStartProduct(t, e, config{})
		quiet.p.gaugeRegistrar = func(metric.Meter) (metric.Registration, error) {
			t.Error("gauges registered without a meter")
			return nil, nil
		}
		if err := quiet.p.start(t.Context()); err != nil {
			t.Errorf("start without a meter: %v", err)
		}
	})
}

// TestStopUnregistersGauges checks that stop unregisters the gauges exactly
// once however often it is called, and tolerates a nil registration.
func TestStopUnregistersGauges(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newStartProduct(t, e, config{})
		registration := &countingRegistration{}
		f.p.meter = noop.NewMeterProvider().Meter(meterName)
		f.p.gaugeRegistrar = func(metric.Meter) (metric.Registration, error) { return registration, nil }
		if err := f.p.start(t.Context()); err != nil {
			t.Fatalf("start: %v", err)
		}
		for range 2 {
			if err := f.p.stop(t.Context()); err != nil {
				t.Fatalf("stop: %v", err)
			}
		}
		if got := registration.unregistered.Load(); got != 1 {
			t.Errorf("Unregister calls = %d, want 1", got)
		}

		placeholder := newStartProduct(t, e, config{})
		placeholder.p.meter = noop.NewMeterProvider().Meter(meterName)
		if err := placeholder.p.start(t.Context()); err != nil {
			t.Fatalf("start with the placeholder registrar: %v", err)
		}
		if err := placeholder.p.stop(t.Context()); err != nil {
			t.Errorf("stop after a nil registration: %v", err)
		}
	})
}

// TestQuiescentTracksARound checks that the product is not quiescent while a
// reconcile round is in progress and becomes quiescent when it ends.
func TestQuiescentTracksARound(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newStartProduct(t, e, config{ReconcileInterval: time.Minute})
		f.release = make(chan struct{})
		if err := f.p.start(t.Context()); err != nil {
			t.Fatalf("start: %v", err)
		}
		startWaitFor(t, "a round in progress", func() bool { return f.rounds.Load() == 1 })
		if f.p.Quiescent() {
			t.Error("Quiescent() = true during a round")
		}
		close(f.release)
		startWaitFor(t, "quiescence after the round", f.p.Quiescent)
	})
}

// TestStopEndsCalls checks that stop asks the calls server to stop once the
// reconciliation loop has stopped, so no later round starts a serve-calls, and
// that it does so when start never ran.
func TestStopEndsCalls(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		t.Run("after the loop", func(t *testing.T) {
			f := newStartProduct(t, e, config{ReconcileInterval: time.Minute})
			f.release = make(chan struct{})
			var loopQuiet []bool
			f.tm.calls.stopFn = func(context.Context) { loopQuiet = append(loopQuiet, f.p.Quiescent()) }
			if err := f.p.start(t.Context()); err != nil {
				t.Fatalf("start: %v", err)
			}
			startWaitFor(t, "a round in progress", func() bool { return f.rounds.Load() == 1 })
			if err := f.p.stop(t.Context()); err != nil {
				t.Fatalf("stop: %v", err)
			}
			if n := len(f.tm.calls.stopCalls.all()); n != 1 {
				t.Fatalf("stopAll was called %d times, want 1", n)
			}
			if !reflect.DeepEqual(loopQuiet, []bool{true}) {
				t.Errorf("the reconciliation loop was quiet at stopAll: %v, want [true]", loopQuiet)
			}
		})
		t.Run("without start", func(t *testing.T) {
			f := newStartProduct(t, e, config{ReconcileInterval: time.Minute})
			if err := f.p.stop(t.Context()); err != nil {
				t.Fatalf("stop: %v", err)
			}
			if n := len(f.tm.calls.stopCalls.all()); n != 1 {
				t.Errorf("stopAll was called %d times without start, want 1", n)
			}
			if started := f.tm.calls.startCalls.all(); len(started) != 0 {
				t.Errorf("stop called start: %+v", started)
			}
		})
	})
}
