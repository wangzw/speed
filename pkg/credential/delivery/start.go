package delivery

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel/metric"
	gormschema "gorm.io/gorm/schema"

	"github.com/vislake/speed/pkg/clock"
	"github.com/vislake/speed/pkg/log"
	"github.com/vislake/speed/pkg/loop"
)

const (
	convergeLoopName = ModuleName + ".converge"
	livenessLoopName = ModuleName + ".liveness"
	queueLoopName    = ModuleName + ".queue"

	loopMinBackoff  = time.Second
	loopBackoffCeil = time.Minute

	encryptionProbeField   = "Secret"
	encryptionProbeContent = "credential-delivery-startup-probe"
)

// encryptionProbe is parsed, never migrated: it carries one encrypted field
// for the startup round trip.
type encryptionProbe struct {
	Secret string `gorm:"serializer:encrypted"`
}

// pacedLoop is a loop that runs when a timer fires. Each time the timer is
// armed the length of the wait is read from the settings again, so a changed
// interval takes effect after the wait already running. A pacedLoop without an
// interval has no timer and runs only when woken.
type pacedLoop struct {
	loop     *loop.Loop
	clock    clock.Clock
	interval func(context.Context) time.Duration
	ctx      context.Context

	mu    sync.Mutex
	timer clock.Timer
	// deadline is when the armed timer is due; it is zero while no timer is
	// armed and after stop.
	deadline time.Time
	stopped  bool
}

func (l *pacedLoop) arm() {
	if l.interval == nil {
		return
	}
	wait := l.interval(l.ctx)
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.stopped {
		return
	}
	l.deadline = l.clock.Now().Add(wait)
	l.timer = l.clock.AfterFunc(wait, l.fire)
}

// due reports whether the timer is due and the round it wakes has not been
// woken yet: between the deadline and the moment fire wakes the loop and arms
// the next timer.
func (l *pacedLoop) due() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return !l.stopped && !l.deadline.IsZero() && !l.deadline.After(l.clock.Now())
}

func (l *pacedLoop) fire() {
	l.loop.Wake()
	l.arm()
}

func (l *pacedLoop) stop(ctx context.Context) error {
	l.mu.Lock()
	l.stopped = true
	l.deadline = time.Time{}
	if l.timer != nil {
		l.timer.Stop()
	}
	l.mu.Unlock()
	return l.loop.Stop(ctx)
}

// start runs the startup checks and launches what the module keeps running:
// the encryption round trip, the diagnostics, the metric callbacks and the
// three loops. The convergence loop runs one round when it starts, so state
// left by a process that exited mid-operation is repaired at once. After a
// failed round a loop waits one second, doubling up to one minute; a timed
// loop's timer still wakes it every interval, so a timed loop retries at least
// that often.
func (p *product) start(ctx context.Context) error {
	if err := p.checkEncryption(ctx); err != nil {
		return err
	}
	p.logDiagnostics()

	var registration metric.Registration
	if p.meter != nil {
		register := p.gaugeRegistrar
		if register == nil {
			register = p.registerGauges
		}
		var err error
		if registration, err = register(p.meter); err != nil {
			return fmt.Errorf("%s: registering the observable gauges: %w", ModuleName, err)
		}
	}

	loopCtx := log.WithLogger(ctx, p.logger)
	converge := p.convergeRun
	if converge == nil {
		converge = p.convergeRound
	}
	liveness := p.livenessRun
	if liveness == nil {
		liveness = p.livenessRound
	}
	drain := p.queueRun
	if drain == nil {
		drain = func(ctx context.Context) error { return p.queue.drain(ctx) }
	}

	convergence := p.newPacedLoop(loopCtx, convergeLoopName, converge, true, p.tunables.convergeInterval)
	check := p.newPacedLoop(loopCtx, livenessLoopName, liveness, false, p.tunables.livenessInterval)
	queued := p.newPacedLoop(loopCtx, queueLoopName, drain, false, nil)

	loops := []*pacedLoop{convergence, check, queued}
	for _, l := range loops {
		l.loop.Start(loopCtx)
		l.arm()
	}
	wake := queued.loop.Wake
	p.wakeTarget.Store(&wake)

	p.mu.Lock()
	p.gauges = registration
	p.loops = loops
	p.mu.Unlock()
	return nil
}

// newPacedLoop builds, without starting it, a loop whose body is run and whose
// interval is read through interval; a nil interval makes a loop that runs
// only when woken. The backoff after a failed round is capped at one minute.
func (p *product) newPacedLoop(ctx context.Context, name string, run func(context.Context) error, atStart bool,
	interval func(context.Context) time.Duration,
) *pacedLoop {
	return &pacedLoop{
		loop: loop.New(run, loop.Options{
			Name:       name,
			RunAtStart: atStart,
			MinBackoff: loopMinBackoff,
			MaxBackoff: loopBackoffCeil,
			Clock:      p.clock,
		}),
		clock:    p.clock,
		interval: interval,
		ctx:      context.WithoutCancel(ctx),
	}
}

// stop withdraws the wake target and the metric callbacks, and stops the
// timers and the three loops. It does nothing before start or after a stop.
func (p *product) stop(ctx context.Context) error {
	p.mu.Lock()
	registration, running := p.gauges, p.loops
	p.gauges = nil
	p.loops = nil
	p.mu.Unlock()

	p.wakeTarget.Store(nil)
	var errs []error
	for _, l := range running {
		errs = append(errs, l.stop(ctx))
	}
	if registration != nil {
		errs = append(errs, registration.Unregister())
	}
	return errors.Join(errs...)
}

// checkEncryption seals and opens one value through the database's field
// encryption, so a database assembled without a root key fails the start
// rather than the first plan that stores an encrypted column.
func (p *product) checkEncryption(ctx context.Context) (err error) {
	missing := fmt.Errorf("%s stores encrypted columns, and the database has no field-encryption "+
		"key. Set the key in the database module's configuration, or leave %s out of the command",
		ModuleName, ModuleName)
	defer func() {
		if recover() != nil {
			err = missing
		}
	}()

	parsed, parseErr := gormschema.Parse(&encryptionProbe{}, &sync.Map{}, p.db.NamingStrategy)
	if parseErr != nil {
		return fmt.Errorf("%s: parsing the encryption probe: %w", ModuleName, parseErr)
	}
	field := parsed.LookUpField(encryptionProbeField)
	if field == nil || field.Serializer == nil {
		return fmt.Errorf("%s: the encryption probe has no serializer", ModuleName)
	}
	// The handle's own statement context carries the key material.
	statementCtx := p.db.Statement.Context
	if statementCtx == nil {
		statementCtx = ctx
	}
	probe := encryptionProbe{}
	sealed, sealErr := field.Serializer.Value(statementCtx, field, reflect.ValueOf(&probe).Elem(), encryptionProbeContent)
	if sealErr != nil {
		return fmt.Errorf("%w: %w", missing, sealErr)
	}
	var opened encryptionProbe
	if scanErr := field.Serializer.Scan(statementCtx, field, reflect.ValueOf(&opened).Elem(), sealed); scanErr != nil {
		return fmt.Errorf("%s: the field-encryption round trip failed: %w", ModuleName, scanErr)
	}
	if opened.Secret != encryptionProbeContent {
		return fmt.Errorf("%s: the field-encryption round trip returned a different value", ModuleName)
	}
	return nil
}

// logDiagnostics writes one Info line naming what the assembly lacks and what
// that leaves out. It writes nothing when the helper programs and a carrier
// are both there.
func (p *product) logDiagnostics() {
	var missing, effects []string
	if len(p.cfg.helpers) == 0 {
		missing = append(missing, helperItem)
		effects = append(effects, "no helper program is configured, so a plan with a helper item is refused")
	}
	if len(p.carriers.list()) == 0 {
		missing = append(missing, "carrier")
		effects = append(effects, "no carrier is registered, so no environment can be delivered to")
	}
	if len(missing) == 0 {
		return
	}
	p.logger.Info(ModuleName+": "+strings.Join(effects, "; "),
		slog.String("missing", strings.Join(missing, ",")))
}
