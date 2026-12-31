package manager

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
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
)

const (
	startKeylessPrefix = "SPEEDCREDENTIALSTARTKEYLESS"
	startDirectoryRoot = "/srv/credentials"
)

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
	loading.Register(e.module)
	reg := core.New()
	reg.Register(hostconfig.Module())
	reg.Register(e.module)
	var diagnostics bytes.Buffer
	reader, err := hostconfig.LoadWith(t.Context(), loading, nil, hostconfig.LoadOptions{Stderr: &diagnostics})
	if err != nil {
		t.Fatalf("loading the configuration: %v", err)
	}
	prefix := "db." + e.section + "."
	checkLoaderDiagnostics(t, diagnostics.String(), []string{
		sensitiveItemLine(prefix+"dsn", loadedFromPrimary),
		sensitiveItemLine(prefix+"encryption-key", loadedFromDefault),
		sensitiveItemLine(prefix+"encryption-retired-keys", loadedFromDefault),
	})
	reg.Supply(reader, hostconfig.ModuleName)

	delivered := make(chan db.Database, 1)
	release := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- reg.Drive(context.Background(), core.Drive{
			Depth:        core.StageStart,
			Participants: []string{e.module.Name},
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

// startTunables answers renew-interval and scan-interval from values a case
// may change while the loops run, and counts the reads.
type startTunables struct {
	*fakeTunables
	renewEvery atomic.Int64
	scanEvery  atomic.Int64
	renewReads atomic.Int32
	scanReads  atomic.Int32
}

func (s *startTunables) renewInterval(context.Context) time.Duration {
	s.renewReads.Add(1)
	return time.Duration(s.renewEvery.Load())
}

func (s *startTunables) scanInterval(context.Context) time.Duration {
	s.scanReads.Add(1)
	return time.Duration(s.scanEvery.Load())
}

type startFixture struct {
	p        *product
	tm       *testManager
	logs     *tunableLog
	tunables *startTunables

	renews     atomic.Int32
	scans      atomic.Int32
	reconciles atomic.Int32
	// scanErr and reconcileErr are what the counting bodies answer; set them
	// before start.
	scanErr      error
	reconcileErr error
}

// newStartProduct builds a product on the engine's keyed database with a
// manual clock, counting loop bodies, a captured log and nothing optional
// assembled.
func newStartProduct(t *testing.T, e engine) *startFixture {
	t.Helper()
	st := &startTunables{fakeTunables: newFakeTunables()}
	st.renewEvery.Store(int64(30 * time.Second))
	st.scanEvery.Store(int64(2 * time.Minute))
	tm := newTestManager(t, e, withTunables(st))
	logger, logs := newTunableLogger()
	tm.m.logger = logger
	f := &startFixture{p: wrapManager(tm.m, nil), tm: tm, logs: logs, tunables: st}
	f.p.renewRun = func(context.Context) error {
		f.renews.Add(1)
		return nil
	}
	f.p.scanRun = func(context.Context) error {
		f.scans.Add(1)
		return f.scanErr
	}
	f.p.reconcileRun = func(context.Context) error {
		f.reconciles.Add(1)
		return f.reconcileErr
	}
	t.Cleanup(func() {
		if err := f.p.stop(context.Background()); err != nil {
			t.Errorf("stopping the product: %v", err)
		}
	})
	return f
}

// complete assembles everything whose absence a diagnostic reports.
func (f *startFixture) complete() {
	f.p.runner = &fakeRunner{}
	f.p.outbox = &standInOutbox{}
	f.p.accounts = &standInAccounts{}
	f.p.memberships = &standInMemberships{}
	f.p.cfg.directoryRoot = startDirectoryRoot
	f.tm.dirs.rootMountedFn = func(context.Context) bool { return true }
}

// armed reports whether both loops have finished their round and wait on a
// timer.
func (f *startFixture) armed() bool { return f.tm.manual.Waiters() == 2 }

func startWaitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(coretest.Scale(5 * time.Second))
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

// TestStartFailsWithoutEncryptionKey checks that starting fails with an error
// wrapping ErrInvalidConfig that names the missing key when the database has
// no field-encryption key, and succeeds when it has one.
func TestStartFailsWithoutEncryptionKey(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		keyed := newStartProduct(t, e)
		if err := keyed.p.start(t.Context()); err != nil {
			t.Fatalf("start on a database with a key: %v", err)
		}

		keyless := newStartProduct(t, e)
		keyless.p.db = openKeylessDatabase(t, e).DB()
		err := keyless.p.start(t.Context())
		if !errors.Is(err, ErrInvalidConfig) {
			t.Fatalf("start on a database without a key = %v, want one wrapping ErrInvalidConfig", err)
		}
		if !strings.Contains(err.Error(), "no field-encryption key") {
			t.Errorf("error %q does not name the missing key", err)
		}
		if got := strings.Count(err.Error(), "invalid configuration"); got != 1 {
			t.Errorf("error %q carries the invalid-configuration prefix %d times, want once", err, got)
		}
		if got := keyless.renews.Load(); got != 0 {
			t.Errorf("a failed start ran %d renewal rounds, want none", got)
		}
	})
}

// TestStartDiagnostics checks that each absent part of a complete assembly
// gets exactly one Info line whose missing field names it.
func TestStartDiagnostics(t *testing.T) {
	cases := []struct {
		name    string
		remove  func(f *startFixture)
		missing string
		says    string
	}{
		{"no runner", func(f *startFixture) { f.p.runner = nil }, missingRunner, "not refreshed"},
		{"no outbox", func(f *startFixture) { f.p.outbox = nil }, missingOutbox, "lost"},
		{"no accounts", func(f *startFixture) { f.p.accounts = nil }, missingAccounts, "not reconciled"},
		{"no memberships", func(f *startFixture) { f.p.memberships = nil }, missingMemberships, "not reconciled"},
		{"no directory root", func(f *startFixture) { f.p.cfg.directoryRoot = "" }, missingRoot, "refused"},
		{"root not mounted", func(f *startFixture) {
			f.tm.dirs.rootMountedFn = func(context.Context) bool { return false }
		}, missingRootMarker, "not mounted"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			forEachEngine(t, func(t *testing.T, e engine) {
				f := newStartProduct(t, e)
				f.complete()
				tc.remove(f)
				if err := f.p.start(t.Context()); err != nil {
					t.Fatalf("start: %v", err)
				}
				lines := f.logs.lines("INFO")
				if len(lines) != 1 {
					t.Fatalf("diagnostic lines = %q, want exactly one", lines)
				}
				if !strings.Contains(lines[0], `msg="`+ModuleName+": ") {
					t.Errorf("line %q does not start its message with %q", lines[0], ModuleName+": ")
				}
				if !strings.Contains(lines[0], "missing="+tc.missing) {
					t.Errorf("line %q does not carry missing=%s", lines[0], tc.missing)
				}
				if !strings.Contains(lines[0], tc.says) {
					t.Errorf("line %q does not say %q", lines[0], tc.says)
				}
				if strings.Contains(lines[0], startDirectoryRoot) {
					t.Errorf("line %q carries the directory root", lines[0])
				}
			})
		})
	}
}

// TestStartQuietWhenFullyConfigured checks that a complete assembly starts
// without any diagnostic line.
func TestStartQuietWhenFullyConfigured(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newStartProduct(t, e)
		f.complete()
		if err := f.p.start(t.Context()); err != nil {
			t.Fatalf("start: %v", err)
		}
		if lines := f.logs.lines("INFO"); len(lines) != 0 {
			t.Errorf("diagnostic lines = %q, want none", lines)
		}
	})
}

// TestRenewLoopGatesOnSetting checks that the renewal loop runs a round at
// start, runs the next only once renew-interval has passed, and judges the
// round after a change of the setting by the new value.
func TestRenewLoopGatesOnSetting(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newStartProduct(t, e)
		if err := f.p.start(t.Context()); err != nil {
			t.Fatalf("start: %v", err)
		}
		startWaitFor(t, "the round at start", func() bool { return f.renews.Load() == 1 })
		startWaitFor(t, "the loops to arm their timers", f.armed)

		f.tm.manual.Advance(loopTick)
		startWaitFor(t, "the tick before the interval", func() bool { return f.tunables.renewReads.Load() == 1 })
		startWaitFor(t, "the loops to arm their timers", f.armed)
		if got := f.renews.Load(); got != 1 {
			t.Fatalf("rounds before renew-interval passed = %d, want 1", got)
		}

		f.tm.manual.Advance(30*time.Second - loopTick)
		startWaitFor(t, "the round after the interval", func() bool { return f.renews.Load() == 2 })
		startWaitFor(t, "the loops to arm their timers", f.armed)

		f.tunables.renewEvery.Store(int64(time.Minute))
		f.tm.manual.Advance(30 * time.Second)
		startWaitFor(t, "the tick after the old interval", func() bool { return f.tunables.renewReads.Load() == 3 })
		startWaitFor(t, "the loops to arm their timers", f.armed)
		if got := f.renews.Load(); got != 2 {
			t.Fatalf("rounds once the old interval passed = %d, want 2", got)
		}

		f.tm.manual.Advance(30 * time.Second)
		startWaitFor(t, "the round after the new interval", func() bool { return f.renews.Load() == 3 })
	})
}

// TestScanLoopGatesOnSetting checks that the scan loop runs a round at start,
// runs the next only once scan-interval has passed, and judges the round after
// a change of the setting by the new value. Each tick reads one interval per
// loop, so the case waits on the sum of the two read counts and then asserts
// which setting the scan loop read.
func TestScanLoopGatesOnSetting(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newStartProduct(t, e)
		f.complete()
		if err := f.p.start(t.Context()); err != nil {
			t.Fatalf("start: %v", err)
		}
		reads := func() int32 { return f.tunables.renewReads.Load() + f.tunables.scanReads.Load() }
		tick := func(d time.Duration, what string, wantReads int32) {
			t.Helper()
			f.tm.manual.Advance(d)
			startWaitFor(t, what, func() bool { return reads() == wantReads })
			startWaitFor(t, "the loops to arm their timers", f.armed)
			if got := f.tunables.scanReads.Load(); got != wantReads/2 {
				t.Fatalf("scan-interval reads after %s = %d, want %d", what, got, wantReads/2)
			}
		}
		rounds := func(what string, want int32) {
			t.Helper()
			if s, r := f.scans.Load(), f.reconciles.Load(); s != want || r != want {
				t.Fatalf("%s: scans %d and reconciliations %d, want %d each", what, s, r, want)
			}
		}
		startWaitFor(t, "the round at start", func() bool { return f.scans.Load() == 1 && f.reconciles.Load() == 1 })
		startWaitFor(t, "the loops to arm their timers", f.armed)

		tick(2*time.Minute-loopTick, "the tick before scan-interval", 2)
		rounds("before scan-interval passed", 1)

		tick(loopTick, "the tick at scan-interval", 4)
		rounds("once scan-interval passed", 2)

		f.tunables.scanEvery.Store(int64(4 * time.Minute))
		tick(2*time.Minute, "the tick after the old interval", 6)
		rounds("once the old interval passed", 2)

		tick(2*time.Minute, "the tick after the new interval", 8)
		rounds("once the new interval passed", 3)
	})
}

// TestScanLoopRunsBothBodies checks that a scan round scans the directories and
// reconciles the members, and that a failure of either does not keep the other
// from running.
func TestScanLoopRunsBothBodies(t *testing.T) {
	failure := errors.New("round failed")
	cases := []struct {
		name         string
		scanErr      error
		reconcileErr error
	}{
		{"both succeed", nil, nil},
		{"scan fails", failure, nil},
		{"reconcile fails", nil, failure},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			forEachEngine(t, func(t *testing.T, e engine) {
				f := newStartProduct(t, e)
				f.complete()
				f.scanErr, f.reconcileErr = tc.scanErr, tc.reconcileErr
				if err := f.p.start(t.Context()); err != nil {
					t.Fatalf("start: %v", err)
				}
				startWaitFor(t, "both bodies", func() bool {
					return f.scans.Load() == 1 && f.reconciles.Load() == 1
				})
				if tc.scanErr != nil || tc.reconcileErr != nil {
					startWaitFor(t, "the loop to log the failed round", func() bool {
						return len(f.logs.lines("WARN")) == 1
					})
				}
			})
		})
	}
}

// TestScanLoopSkipsWhatIsNotConfigured checks that a scan round does not scan
// without directory-root and does not reconcile without both the accounts and
// the memberships.
func TestScanLoopSkipsWhatIsNotConfigured(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		t.Run("no directory root", func(t *testing.T) {
			f := newStartProduct(t, e)
			f.complete()
			f.p.cfg.directoryRoot = ""
			if err := f.p.start(t.Context()); err != nil {
				t.Fatalf("start: %v", err)
			}
			startWaitFor(t, "the reconciliation", func() bool { return f.reconciles.Load() == 1 })
			if got := f.scans.Load(); got != 0 {
				t.Errorf("scans without directory-root = %d, want none", got)
			}
		})
		for name, remove := range map[string]func(f *startFixture){
			"no accounts":    func(f *startFixture) { f.p.accounts = nil },
			"no memberships": func(f *startFixture) { f.p.memberships = nil },
		} {
			t.Run(name, func(t *testing.T) {
				f := newStartProduct(t, e)
				f.complete()
				remove(f)
				if err := f.p.start(t.Context()); err != nil {
					t.Fatalf("start: %v", err)
				}
				startWaitFor(t, "the scan", func() bool { return f.scans.Load() == 1 })
				startWaitFor(t, "the loops to arm their timers", f.armed)
				if got := f.reconciles.Load(); got != 0 {
					t.Errorf("reconciliations = %d, want none", got)
				}
			})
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

// TestStartRegistersGauges checks that start registers the gauges once when
// there is a meter, fails when the registration fails, and registers nothing
// without a meter.
func TestStartRegistersGauges(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newStartProduct(t, e)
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

		failing := newStartProduct(t, e)
		want := errors.New("registration refused")
		failing.p.meter = noop.NewMeterProvider().Meter(meterName)
		failing.p.gaugeRegistrar = func(metric.Meter) (metric.Registration, error) { return nil, want }
		if err := failing.p.start(t.Context()); !errors.Is(err, want) {
			t.Errorf("start with a refused registration = %v, want %v", err, want)
		}

		quiet := newStartProduct(t, e)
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
// once however often it is called, and tolerates a registrar that answers a nil
// registration.
func TestStopUnregistersGauges(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newStartProduct(t, e)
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

		empty := newStartProduct(t, e)
		empty.p.meter = noop.NewMeterProvider().Meter(meterName)
		empty.p.gaugeRegistrar = func(metric.Meter) (metric.Registration, error) { return nil, nil }
		if err := empty.p.start(t.Context()); err != nil {
			t.Fatalf("start with a registrar that answers no registration: %v", err)
		}
		if err := empty.p.stop(t.Context()); err != nil {
			t.Errorf("stop after a nil registration: %v", err)
		}
	})
}

// closingDirStore is a directory store that is also an io.Closer.
type closingDirStore struct {
	*fakeDirStore
	closed atomic.Int32
}

func (d *closingDirStore) Close() error {
	d.closed.Add(1)
	return nil
}

// TestStopClosesDirStore checks that stop closes a directory store that is an
// io.Closer exactly once, and stops cleanly when it is not one.
func TestStopClosesDirStore(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newStartProduct(t, e)
		store := &closingDirStore{fakeDirStore: f.tm.dirs}
		f.p.dirs = store
		if err := f.p.start(t.Context()); err != nil {
			t.Fatalf("start: %v", err)
		}
		for range 2 {
			if err := f.p.stop(t.Context()); err != nil {
				t.Fatalf("stop: %v", err)
			}
		}
		if got := store.closed.Load(); got != 1 {
			t.Errorf("Close calls = %d, want 1", got)
		}

		plain := newStartProduct(t, e)
		if err := plain.p.start(t.Context()); err != nil {
			t.Fatalf("start: %v", err)
		}
		if err := plain.p.stop(t.Context()); err != nil {
			t.Errorf("stop with a directory store that is not a closer: %v", err)
		}
	})
}

// TestStopBeforeStartAndTwice checks that stop before start and a second stop
// are harmless, that stop leaves no loop timer armed, and that no loop body
// runs after stop.
func TestStopBeforeStartAndTwice(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newStartProduct(t, e)
		f.complete()
		store := &closingDirStore{fakeDirStore: f.tm.dirs}
		f.p.dirs = store
		if err := f.p.stop(t.Context()); err != nil {
			t.Fatalf("stop before start: %v", err)
		}
		if got := store.closed.Load(); got != 0 {
			t.Errorf("stop before start closed the directory store %d times, want none", got)
		}
		if err := f.p.start(t.Context()); err != nil {
			t.Fatalf("start: %v", err)
		}
		startWaitFor(t, "the first rounds", func() bool {
			return f.renews.Load() == 1 && f.scans.Load() == 1 && f.reconciles.Load() == 1
		})
		startWaitFor(t, "the loops to arm their timers", f.armed)
		for range 2 {
			if err := f.p.stop(t.Context()); err != nil {
				t.Fatalf("stop: %v", err)
			}
		}
		if got := f.tm.manual.Waiters(); got != 0 {
			t.Errorf("timers still armed after stop = %d, want none", got)
		}
		f.tm.manual.Advance(time.Hour)
		if f.renews.Load() != 1 || f.scans.Load() != 1 || f.reconciles.Load() != 1 {
			t.Errorf("after stop the bodies ran: renewals %d, scans %d, reconciliations %d, want 1 each",
				f.renews.Load(), f.scans.Load(), f.reconciles.Load())
		}
	})
}
