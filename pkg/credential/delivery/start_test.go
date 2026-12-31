package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/metric/noop"

	"github.com/vislake/speed/pkg/clock"
	"github.com/vislake/speed/pkg/clock/clocktest"
	hostconfig "github.com/vislake/speed/pkg/config"
	jsonformat "github.com/vislake/speed/pkg/config/format/json"
	filesource "github.com/vislake/speed/pkg/config/source/file"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/db"
)

const startKeylessPrefix = "SPEEDDELIVERYSTARTKEYLESS"

// openKeylessDeliveryDatabase delivers the engine's database capability
// assembled without a field-encryption key.
func openKeylessDeliveryDatabase(t *testing.T, e engine) db.Database {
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
	reg := core.New()
	reg.Register(hostconfig.Module())
	loading.Register(e.module)
	reg.Register(e.module)
	reg.Supply(loadConfigQuietly(t, loading), hostconfig.ModuleName)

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

// loopTunables is a tunables whose values a case changes while the loops run.
type loopTunables struct {
	converge, lease, retry, liveness, write atomic.Int64
}

func newLoopTunables() *loopTunables {
	t := &loopTunables{}
	t.converge.Store(int64(settingDefaults.ConvergeInterval))
	t.lease.Store(int64(settingDefaults.LeaseDuration))
	t.retry.Store(int64(settingDefaults.HelperRetry))
	t.liveness.Store(int64(settingDefaults.LivenessInterval))
	t.write.Store(int64(settingDefaults.WriteTimeout))
	return t
}

func (t *loopTunables) convergeInterval(context.Context) time.Duration {
	return time.Duration(t.converge.Load())
}

func (t *loopTunables) leaseDuration(context.Context) time.Duration {
	return time.Duration(t.lease.Load())
}

func (t *loopTunables) helperRetry(context.Context) time.Duration {
	return time.Duration(t.retry.Load())
}

func (t *loopTunables) livenessInterval(context.Context) time.Duration {
	return time.Duration(t.liveness.Load())
}

func (t *loopTunables) writeTimeout(context.Context) time.Duration {
	return time.Duration(t.write.Load())
}

// countingQueue is a holderQueue that counts how often it is drained.
type countingQueue struct {
	drains atomic.Int32
}

func (*countingQueue) push(string, Environment) {}

func (q *countingQueue) drain(context.Context) error {
	q.drains.Add(1)
	return nil
}

// startFixture is a product on the engine's database with a manual clock,
// controllable settings, counting loop bodies and a captured log.
type startFixture struct {
	p      *product
	manual *clocktest.Manual
	logs   *lockedLog
	tun    *loopTunables

	converges, livenesses, drains atomic.Int32
	// failures is how many of the next convergence rounds fail.
	failures atomic.Int32
	// hold, when set before start, parks the convergence rounds until it is
	// closed.
	hold chan struct{}
}

func newStartFixtureOn(t *testing.T, database db.Database) *startFixture {
	t.Helper()
	logger, logs := newLockedLogger()
	f := &startFixture{manual: clocktest.New(shapeNow), tun: newLoopTunables(), logs: logs}
	d, err := newDelivery(deps{
		DB:       database.DB(),
		Dialect:  database.Dialect(),
		Tunables: f.tun,
		Clock:    f.manual,
		Logger:   logger,
	})
	if err != nil {
		t.Fatalf("newDelivery: %v", err)
	}
	f.p = &product{deliverer: d}
	f.p.convergeRun = func(ctx context.Context) error {
		f.converges.Add(1)
		if f.hold != nil {
			select {
			case <-f.hold:
			case <-ctx.Done():
			}
		}
		if f.failures.Add(-1) >= 0 {
			return errors.New("the round failed")
		}
		f.failures.Store(0)
		return nil
	}
	f.p.livenessRun = func(context.Context) error {
		f.livenesses.Add(1)
		return nil
	}
	f.p.queueRun = func(context.Context) error {
		f.drains.Add(1)
		return nil
	}
	t.Cleanup(func() {
		if err := f.p.stop(context.Background()); err != nil {
			t.Errorf("stopping the product: %v", err)
		}
	})
	return f
}

func newStartFixture(t *testing.T, e engine) *startFixture {
	t.Helper()
	return newStartFixtureOn(t, openDeliveryDatabase(t, e))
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

// startSettle gives a loop that must not run a moment to run anyway, so a
// count that stays put is evidence.
func startSettle() { time.Sleep(coretest.Scale(20 * time.Millisecond)) }

func (f *startFixture) waitCount(t *testing.T, what string, c *atomic.Int32, want int32) {
	t.Helper()
	startWaitFor(t, what, func() bool { return c.Load() == want })
}

// waitNextDeadline waits until the earliest timer of the manual clock is due
// in d, which is how a case sees the wait a loop armed.
func (f *startFixture) waitNextDeadline(t *testing.T, d time.Duration) {
	t.Helper()
	startWaitFor(t, "the next timer to be armed for "+d.String(), func() bool {
		next, ok := f.manual.NextDeadline()
		return ok && next.Equal(f.manual.Now().Add(d))
	})
}

// TestStartChecksEncryption checks that starting fails with an error naming
// the missing field-encryption key when the database has none, starts no loop,
// and succeeds when it has one. The error wraps no sentinel.
func TestStartChecksEncryption(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		keyed := newStartFixture(t, e)
		if err := keyed.p.start(t.Context()); err != nil {
			t.Fatalf("start on a database with a key: %v", err)
		}

		keyless := newStartFixtureOn(t, openKeylessDeliveryDatabase(t, e))
		err := keyless.p.start(t.Context())
		if err == nil {
			t.Fatal("start on a database without a key succeeded")
		}
		if !strings.Contains(err.Error(), "encryption key") || !strings.Contains(err.Error(), ModuleName) {
			t.Errorf("error %q does not name the missing key and the module", err)
		}
		for name, sentinel := range allSentinels() {
			if errors.Is(err, sentinel) {
				t.Errorf("the start error matches %s", name)
			}
		}
		if len(keyless.p.loops) != 0 || keyless.p.wakeTarget.Load() != nil {
			t.Error("a failed start left loops or a wake target behind")
		}
		startSettle()
		if got := keyless.converges.Load(); got != 0 {
			t.Errorf("rounds after a failed start = %d, want none", got)
		}
	})
}

// TestStartDiagnostics checks that start logs exactly one Info line whose
// missing field names what the assembly lacks, and none when the helper
// programs and a carrier are both there.
func TestStartDiagnostics(t *testing.T) {
	withHelper := config{
		helpers:       map[string][]byte{"amd64": []byte("helper")},
		helperDigests: map[string]string{"amd64": "digest"},
	}
	oneCarrier := []Carrier{moduleCarrier{kind: "alpha"}}
	cases := []struct {
		name     string
		cfg      config
		carriers []Carrier
		missing  string
		says     string
	}{
		{"no helper", config{}, oneCarrier, "missing=helper ", "no helper program"},
		{"no carrier", withHelper, nil, "missing=carrier", "no carrier"},
		{"neither", config{}, nil, "missing=helper,carrier", "no helper program is configured"},
		{"both there", withHelper, oneCarrier, "", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			forEachEngine(t, func(t *testing.T, e engine) {
				f := newStartFixture(t, e)
				f.p.cfg = tc.cfg
				table, err := newCarrierTable(tc.carriers)
				if err != nil {
					t.Fatalf("newCarrierTable: %v", err)
				}
				f.p.carriers = table
				if err := f.p.start(t.Context()); err != nil {
					t.Fatalf("start: %v", err)
				}
				lines := linesAt(f.logs, "INFO")
				if tc.missing == "" {
					if len(lines) != 0 {
						t.Errorf("diagnostic lines = %q, want none", lines)
					}
					return
				}
				if len(lines) != 1 {
					t.Fatalf("diagnostic lines = %q, want exactly one", lines)
				}
				if !strings.Contains(lines[0], `msg="`+ModuleName+": ") ||
					!strings.Contains(lines[0]+" ", tc.missing) || !strings.Contains(lines[0], tc.says) {
					t.Errorf("line %q does not carry %q and %q after %q", lines[0], tc.missing, tc.says, ModuleName+": ")
				}
			})
		})
	}
}

// TestConvergeLoopFollowsSetting checks that the convergence loop runs one
// round when it starts, runs again when the interval has passed, and reads the
// interval again after each wait so a changed setting takes effect from the
// next round.
func TestConvergeLoopFollowsSetting(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newStartFixture(t, e)
		if err := f.p.start(t.Context()); err != nil {
			t.Fatalf("start: %v", err)
		}
		f.waitCount(t, "the round at start", &f.converges, 1)

		f.tun.converge.Store(int64(10 * time.Second))
		f.manual.Advance(59 * time.Second)
		startSettle()
		if got := f.converges.Load(); got != 1 {
			t.Fatalf("rounds before the first interval = %d, want 1", got)
		}
		f.manual.Advance(time.Second)
		f.waitCount(t, "the round after the first interval", &f.converges, 2)
		f.waitNextDeadline(t, 10*time.Second)

		f.manual.Advance(9 * time.Second)
		startSettle()
		if got := f.converges.Load(); got != 2 {
			t.Fatalf("rounds before the changed interval = %d, want 2", got)
		}
		f.manual.Advance(time.Second)
		f.waitCount(t, "the round after the changed interval", &f.converges, 3)
		if got := f.livenesses.Load(); got != 0 {
			t.Errorf("liveness rounds = %d, want none yet", got)
		}
	})
}

// TestLivenessLoopFollowsSetting checks that the liveness loop does not run
// when it starts, runs when its interval has passed, and reads the interval
// again after each wait.
func TestLivenessLoopFollowsSetting(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newStartFixture(t, e)
		f.tun.converge.Store(int64(time.Hour))
		f.tun.liveness.Store(int64(time.Minute))
		if err := f.p.start(t.Context()); err != nil {
			t.Fatalf("start: %v", err)
		}
		f.waitCount(t, "the round at start", &f.converges, 1)
		startSettle()
		if got := f.livenesses.Load(); got != 0 {
			t.Fatalf("liveness rounds at start = %d, want none", got)
		}

		f.tun.liveness.Store(int64(5 * time.Minute))
		f.manual.Advance(59 * time.Second)
		startSettle()
		if got := f.livenesses.Load(); got != 0 {
			t.Fatalf("liveness rounds before the first interval = %d, want none", got)
		}
		f.manual.Advance(time.Second)
		f.waitCount(t, "the first liveness round", &f.livenesses, 1)
		f.waitNextDeadline(t, 5*time.Minute)

		f.manual.Advance(4*time.Minute + 59*time.Second)
		startSettle()
		if got := f.livenesses.Load(); got != 1 {
			t.Fatalf("liveness rounds before the changed interval = %d, want 1", got)
		}
		f.manual.Advance(time.Second)
		f.waitCount(t, "the liveness round after the changed interval", &f.livenesses, 2)
	})
}

// TestQueueLoopRunsOnWake checks that the queue loop drains the deliverer's
// queue once per wake, not at start and not when time passes, and that a wake
// before Start or after Stop runs nothing.
func TestQueueLoopRunsOnWake(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newStartFixture(t, e)
		queue := &countingQueue{}
		f.p.queueRun = nil
		f.p.queue = queue

		f.p.wakeQueue()
		startSettle()
		if got := queue.drains.Load(); got != 0 {
			t.Fatalf("drains before Start = %d, want none", got)
		}

		if err := f.p.start(t.Context()); err != nil {
			t.Fatalf("start: %v", err)
		}
		f.waitCount(t, "the round at start", &f.converges, 1)
		f.manual.Advance(30 * time.Second)
		startSettle()
		if got := queue.drains.Load(); got != 0 {
			t.Fatalf("drains without a wake = %d, want none", got)
		}

		f.p.wakeQueue()
		f.waitCount(t, "the first drain", &queue.drains, 1)
		f.p.wakeQueue()
		f.waitCount(t, "the second drain", &queue.drains, 2)

		if err := f.p.stop(t.Context()); err != nil {
			t.Fatalf("stop: %v", err)
		}
		f.p.wakeQueue()
		startSettle()
		if got := queue.drains.Load(); got != 2 {
			t.Errorf("drains after Stop = %d, want 2", got)
		}
	})
}

// TestLoopBacksOffAfterFailure checks that a round that returns an error is
// run again after one second, and a second failure after two, and that the
// failures are logged against the loop's name.
func TestLoopBacksOffAfterFailure(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newStartFixture(t, e)
		f.failures.Store(2)
		if err := f.p.start(t.Context()); err != nil {
			t.Fatalf("start: %v", err)
		}
		f.waitCount(t, "the failing round at start", &f.converges, 1)
		startWaitFor(t, "the first backoff timer", func() bool { return f.manual.Waiters() >= 3 })

		f.manual.Advance(999 * time.Millisecond)
		startSettle()
		if got := f.converges.Load(); got != 1 {
			t.Fatalf("rounds before the first backoff ended = %d, want 1", got)
		}
		f.manual.Advance(time.Millisecond)
		f.waitCount(t, "the retry after one second", &f.converges, 2)
		startWaitFor(t, "the second backoff timer", func() bool { return f.manual.Waiters() >= 3 })

		f.manual.Advance(time.Second)
		startSettle()
		if got := f.converges.Load(); got != 2 {
			t.Fatalf("rounds after only one second of the second backoff = %d, want 2", got)
		}
		f.manual.Advance(time.Second)
		f.waitCount(t, "the retry after two seconds", &f.converges, 3)

		lines := linesAt(f.logs, "WARN")
		if len(lines) != 2 {
			t.Fatalf("warning lines = %q, want one per failed round", lines)
		}
		for _, line := range lines {
			if !strings.Contains(line, "loop="+convergeLoopName) || !strings.Contains(line, "the round failed") {
				t.Errorf("line %q does not name the loop and the cause", line)
			}
		}
		f.manual.Advance(time.Hour)
		startWaitFor(t, "the interval rounds to go on after the recovery", func() bool { return f.converges.Load() >= 4 })
	})
}

// TestConvergeBackoffCeilingIsNotTheInterval checks that the backoff of the
// convergence loop is capped by the fixed one-minute ceiling, not by the
// interval it had when it was built: a round that keeps failing after the
// interval grew from ten seconds to thirty minutes waits sixteen seconds after
// its fifth failure.
func TestConvergeBackoffCeilingIsNotTheInterval(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newStartFixture(t, e)
		f.tun.converge.Store(int64(10 * time.Second))
		f.tun.liveness.Store(int64(time.Hour))
		f.failures.Store(1 << 20)
		if err := f.p.start(t.Context()); err != nil {
			t.Fatalf("start: %v", err)
		}
		f.waitCount(t, "the failing round at start", &f.converges, 1)
		f.waitNextDeadline(t, time.Second)
		f.tun.converge.Store(int64(30 * time.Minute))

		for i, wait := range []time.Duration{time.Second, 2 * time.Second, 4 * time.Second} {
			f.waitNextDeadline(t, wait)
			f.manual.Advance(wait)
			f.waitCount(t, "the retry after "+wait.String(), &f.converges, int32(i+2))
		}
		// The retry after the fourth failure is due in eight seconds; the
		// timer armed with the ten-second interval at start fires first.
		f.waitNextDeadline(t, 3*time.Second)
		f.manual.Advance(3 * time.Second)
		f.waitCount(t, "the round the ten-second timer woke", &f.converges, 5)
		f.waitNextDeadline(t, 16*time.Second)
	})
}

// TestPacedLoopStopClearsADueDeadline checks that a paced loop whose timer is
// due and has not fired yet is due no longer once it is stopped.
func TestPacedLoopStopClearsADueDeadline(t *testing.T) {
	manual := clocktest.New(shapeNow)
	held := &holdingClock{Manual: manual, gate: make(chan struct{})}
	t.Cleanup(func() { close(held.gate) })
	p := &product{deliverer: &deliverer{clock: held}}
	l := p.newPacedLoop(t.Context(), convergeLoopName, func(context.Context) error { return nil }, false,
		func(context.Context) time.Duration { return time.Minute })
	l.arm()
	manual.Advance(time.Minute)
	if !l.due() {
		t.Fatal("due() = false once the deadline has passed and the timer has not fired")
	}
	if err := l.stop(t.Context()); err != nil {
		t.Fatalf("stop: %v", err)
	}
	if l.due() {
		t.Error("due() = true after stop, with the deadline passed")
	}
}

// failingBackoff checks that a loop whose round keeps failing, and whose round
// count is runs, retries after 1s, 2s, 4s, 8s, 16s and 32s, and after one
// minute from then on.
func (f *startFixture) failingBackoff(t *testing.T, runs *atomic.Int32) {
	t.Helper()
	waits := []time.Duration{
		time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second,
		16 * time.Second, 32 * time.Second, time.Minute, time.Minute,
	}
	for i, wait := range waits {
		f.waitCount(t, fmt.Sprintf("failed round %d", i+1), runs, int32(i+1))
		f.waitNextDeadline(t, wait)
		f.manual.Advance(wait)
	}
	f.waitCount(t, "the round after the last backoff", runs, int32(len(waits)+1))
}

// TestQueueLoopBacksOffToOneMinute checks that a drain that keeps failing
// after one wake is run again with a backoff that doubles from one second up
// to one minute.
func TestQueueLoopBacksOffToOneMinute(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newStartFixture(t, e)
		f.tun.converge.Store(int64(time.Hour))
		f.tun.liveness.Store(int64(time.Hour))
		f.p.queueRun = func(context.Context) error {
			f.drains.Add(1)
			return errors.New("the drain failed")
		}
		if err := f.p.start(t.Context()); err != nil {
			t.Fatalf("start: %v", err)
		}
		f.waitCount(t, "the round at start", &f.converges, 1)
		f.p.wakeQueue()
		f.failingBackoff(t, &f.drains)
	})
}

// TestLivenessLoopBacksOffToOneMinute checks that a liveness round that keeps
// failing is run again with a backoff that doubles from one second up to one
// minute.
func TestLivenessLoopBacksOffToOneMinute(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newStartFixture(t, e)
		f.tun.converge.Store(int64(time.Hour))
		f.tun.liveness.Store(int64(10 * time.Minute))
		f.p.livenessRun = func(context.Context) error {
			f.livenesses.Add(1)
			return errors.New("the liveness round failed")
		}
		if err := f.p.start(t.Context()); err != nil {
			t.Fatalf("start: %v", err)
		}
		f.waitCount(t, "the round at start", &f.converges, 1)
		f.waitNextDeadline(t, 10*time.Minute)
		f.manual.Advance(10 * time.Minute)
		f.failingBackoff(t, &f.livenesses)
	})
}

// TestStopEndsLoops checks that Stop ends the three loops and their timers,
// withdraws the wake target, may be called before Start and more than once,
// and leaves the product quiescent.
func TestStopEndsLoops(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newStartFixture(t, e)
		if err := f.p.stop(t.Context()); err != nil {
			t.Fatalf("stop before start: %v", err)
		}
		if err := f.p.start(t.Context()); err != nil {
			t.Fatalf("start: %v", err)
		}
		if f.p.wakeTarget.Load() == nil {
			t.Error("start installed no wake target")
		}
		f.waitCount(t, "the round at start", &f.converges, 1)
		f.manual.Advance(10 * time.Minute)
		f.waitCount(t, "the convergence round the interval woke", &f.converges, 2)
		f.waitCount(t, "the liveness round", &f.livenesses, 1)
		f.p.wakeQueue()
		f.waitCount(t, "the drain", &f.drains, 1)

		if err := f.p.stop(t.Context()); err != nil {
			t.Fatalf("stop: %v", err)
		}
		if err := f.p.stop(t.Context()); err != nil {
			t.Fatalf("second stop: %v", err)
		}
		if f.p.wakeTarget.Load() != nil {
			t.Error("stop left the wake target installed")
		}
		if n := f.manual.Waiters(); n != 0 {
			t.Errorf("%d timers are armed after stop, want none", n)
		}
		f.manual.Advance(3 * time.Hour)
		f.p.wakeQueue()
		startSettle()
		if got := f.converges.Load(); got != 2 {
			t.Errorf("convergence rounds after stop = %d, want 2", got)
		}
		if got := f.livenesses.Load(); got != 1 {
			t.Errorf("liveness rounds after stop = %d, want 1", got)
		}
		if got := f.drains.Load(); got != 1 {
			t.Errorf("drains after stop = %d, want 1", got)
		}
		if !f.p.Quiescent() {
			t.Error("Quiescent() = false after stop")
		}
	})
}

// TestQuiescent checks that a product with no loop running is quiescent, is
// not while a convergence round or a drain is in progress, and is again when
// they end.
func TestQuiescent(t *testing.T) {
	if !(&product{}).Quiescent() {
		t.Error("a product with no loop is not quiescent")
	}
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newStartFixture(t, e)
		f.hold = make(chan struct{})
		release := make(chan struct{})
		var blocked atomic.Int32
		f.p.queueRun = func(ctx context.Context) error {
			blocked.Add(1)
			select {
			case <-release:
			case <-ctx.Done():
			}
			return nil
		}
		if err := f.p.start(t.Context()); err != nil {
			t.Fatalf("start: %v", err)
		}
		f.waitCount(t, "a convergence round in progress", &f.converges, 1)
		if f.p.Quiescent() {
			t.Error("Quiescent() = true during a convergence round")
		}
		close(f.hold)
		startWaitFor(t, "quiescence after the round", f.p.Quiescent)

		f.p.wakeQueue()
		f.waitCount(t, "a drain in progress", &blocked, 1)
		if f.p.Quiescent() {
			t.Error("Quiescent() = true during a drain")
		}
		close(release)
		startWaitFor(t, "quiescence after the drain", f.p.Quiescent)
	})
}

// holdingClock is a manual clock whose AfterFunc functions wait until gate is
// closed before they run, so a case sees a timer that is due and whose function
// has not run yet.
type holdingClock struct {
	*clocktest.Manual
	gate chan struct{}
}

func (c *holdingClock) AfterFunc(d time.Duration, f func()) clock.Timer {
	return c.Manual.AfterFunc(d, func() {
		<-c.gate
		f()
	})
}

// TestQuiescentCountsADueTimer checks that a timed loop whose timer is due and
// whose round has not been woken yet is not quiescent, and that the product is
// quiescent again once that round has run.
func TestQuiescentCountsADueTimer(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newStartFixture(t, e)
		held := &holdingClock{Manual: f.manual, gate: make(chan struct{})}
		release := sync.OnceFunc(func() { close(held.gate) })
		t.Cleanup(release)
		f.p.clock = held
		if err := f.p.start(t.Context()); err != nil {
			t.Fatalf("start: %v", err)
		}
		f.waitCount(t, "the round at start", &f.converges, 1)
		startWaitFor(t, "quiescence after the round at start", f.p.Quiescent)

		f.manual.Advance(settingDefaults.ConvergeInterval)
		if f.p.Quiescent() {
			t.Error("Quiescent() = true while the convergence timer is due and its round has not run")
		}
		release()
		f.waitCount(t, "the round the timer woke", &f.converges, 2)
		startWaitFor(t, "quiescence after the woken round", f.p.Quiescent)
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
// meter is present, returns a registration failure without starting a loop,
// and registers nothing without a meter.
func TestStartRegistersGauges(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newStartFixture(t, e)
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

		failing := newStartFixture(t, e)
		want := errors.New("registration refused")
		failing.p.meter = noop.NewMeterProvider().Meter(meterName)
		failing.p.gaugeRegistrar = func(metric.Meter) (metric.Registration, error) { return nil, want }
		if err := failing.p.start(t.Context()); !errors.Is(err, want) {
			t.Errorf("start with a refused registration = %v, want %v", err, want)
		}
		startSettle()
		if got := failing.converges.Load(); got != 0 {
			t.Errorf("rounds after a refused registration = %d, want none", got)
		}

		quiet := newStartFixture(t, e)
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
// once however often it is called, and tolerates the placeholder's nil
// registration.
func TestStopUnregistersGauges(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newStartFixture(t, e)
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

		placeholder := newStartFixture(t, e)
		placeholder.p.meter = noop.NewMeterProvider().Meter(meterName)
		if err := placeholder.p.start(t.Context()); err != nil {
			t.Fatalf("start with the placeholder registrar: %v", err)
		}
		if err := placeholder.p.stop(t.Context()); err != nil {
			t.Errorf("stop after a nil registration: %v", err)
		}
	})
}
