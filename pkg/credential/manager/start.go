package manager

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"reflect"
	"sync"
	"time"

	"go.opentelemetry.io/otel/metric"
	gormschema "gorm.io/gorm/schema"

	"github.com/vislake/speed/pkg/clock"
	"github.com/vislake/speed/pkg/log"
	"github.com/vislake/speed/pkg/loop"
)

const (
	renewLoopName = ModuleName + ".renew"
	scanLoopName  = ModuleName + ".scan"

	// loopTick is the lower bound of renew-interval and scan-interval, so a
	// round is never later than one tick after its setting makes it due.
	loopTick = 10 * time.Second

	encryptionProbeField   = "Secret"
	encryptionProbeContent = "credential-manager-startup-probe"
)

// The values of the missing field of the startup diagnostics.
const (
	missingRunner      = "runner"
	missingOutbox      = "outbox"
	missingAccounts    = "accounts"
	missingMemberships = "memberships"
	missingRoot        = "directory-root"
	missingRootMarker  = "directory-root-marker"
)

// encryptionProbe is parsed, never migrated: it carries one encrypted field
// for the startup round trip.
type encryptionProbe struct {
	Secret string `gorm:"serializer:encrypted"`
}

// pacedRound runs round only when interval, read anew at every call, has
// passed since the start of the last round it ran; the first call always
// runs. A loop calls it one call at a time.
type pacedRound struct {
	clock    clock.Clock
	interval func(context.Context) time.Duration
	round    func(context.Context) error

	last time.Time
	ran  bool
}

func (r *pacedRound) run(ctx context.Context) error {
	now := r.clock.Now()
	if r.ran && now.Sub(r.last) < r.interval(ctx) {
		return nil
	}
	r.ran, r.last = true, now
	return r.round(ctx)
}

// start runs the encryption round trip, writes the diagnostics, registers the
// metric callbacks when there is a meter and starts the renewal and scan
// loops, stopping at the first error. Each loop runs a round when it starts.
func (p *product) start(ctx context.Context) error {
	if err := p.checkEncryption(ctx); err != nil {
		return err
	}
	p.logDiagnostics(ctx)

	var registration metric.Registration
	if p.meter != nil {
		var err error
		if registration, err = p.gaugeRegistrar(p.meter); err != nil {
			return fmt.Errorf("%s: registering the observable gauges: %w", ModuleName, err)
		}
	}

	renew := &pacedRound{clock: p.clock, interval: p.tunables.renewInterval, round: p.renewRun}
	scan := &pacedRound{clock: p.clock, interval: p.tunables.scanInterval, round: p.scanBody}
	loops := []*loop.Loop{p.newLoop(renewLoopName, renew.run), p.newLoop(scanLoopName, scan.run)}
	loopCtx := log.WithLogger(ctx, p.logger)
	for _, l := range loops {
		l.Start(loopCtx)
	}

	p.mu.Lock()
	p.gauges = registration
	p.loops = loops
	p.running = true
	p.mu.Unlock()
	return nil
}

// newLoop builds, without starting it, a loop that ticks every loopTick and
// does not back off after a failed round.
func (p *product) newLoop(name string, run func(context.Context) error) *loop.Loop {
	return loop.New(run, loop.Options{
		Name:       name,
		Interval:   loopTick,
		RunAtStart: true,
		Clock:      p.clock,
	})
}

// scanBody scans the directories when directory-root is configured, then
// reconciles the members when the accounts and the memberships are both
// assembled. A failure of one does not keep the other from running; their
// errors are joined.
func (p *product) scanBody(ctx context.Context) error {
	var errs []error
	if p.cfg.directoryRoot != "" {
		errs = append(errs, p.scanRun(ctx))
	}
	if p.accounts != nil && p.memberships != nil {
		errs = append(errs, p.reconcileRun(ctx))
	}
	return errors.Join(errs...)
}

// stop unregisters the metric callbacks, stops the two loops and closes the
// directory store when it is an io.Closer, joining the errors. It does nothing
// before start or after a stop.
func (p *product) stop(ctx context.Context) error {
	p.mu.Lock()
	if !p.running {
		p.mu.Unlock()
		return nil
	}
	registration, running := p.gauges, p.loops
	p.gauges, p.loops, p.running = nil, nil, false
	p.mu.Unlock()

	var errs []error
	if registration != nil {
		if err := registration.Unregister(); err != nil {
			errs = append(errs, fmt.Errorf("%s: unregistering the observable gauges: %w", ModuleName, err))
		}
	}
	for _, l := range running {
		errs = append(errs, l.Stop(ctx))
	}
	if closer, ok := p.dirs.(io.Closer); ok {
		if err := closer.Close(); err != nil {
			errs = append(errs, fmt.Errorf("%s: closing the directory store: %w", ModuleName, err))
		}
	}
	return errors.Join(errs...)
}

// checkEncryption seals and opens one value through the database's field
// encryption without touching a table. A database without a field-encryption
// key answers an error wrapping ErrInvalidConfig.
func (p *product) checkEncryption(ctx context.Context) (err error) {
	missing := fmt.Errorf("%w: the database has no field-encryption key, and %s stores encrypted "+
		"columns. Set the key in the database module's configuration, or leave %s out of the command",
		ErrInvalidConfig, ModuleName, ModuleName)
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
		return fmt.Errorf("%w: the encryption probe has no serializer", ErrInvalidConfig)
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
		return fmt.Errorf("%w: the field-encryption round trip failed: %w", ErrInvalidConfig, scanErr)
	}
	if opened.Secret != encryptionProbeContent {
		return fmt.Errorf("%w: the field-encryption round trip returned a different value", ErrInvalidConfig)
	}
	return nil
}

// logDiagnostics writes one Info line, with the field missing, for each part
// of a complete assembly that is absent. It writes nothing when the assembly
// is complete.
func (p *product) logDiagnostics(ctx context.Context) {
	diagnose := func(missing, effect string) {
		p.logger.Info(ModuleName+": "+effect, slog.String("missing", missing))
	}
	if p.runner == nil {
		diagnose(missingRunner, "no credential runner is assembled, so the directory kinds that need "+
			"their official tool to refresh are not refreshed")
	}
	if p.outbox == nil {
		diagnose(missingOutbox, "no transactional outbox is assembled, so events are published after "+
			"the commit and are lost when the process exits in between")
	}
	if p.accounts == nil {
		diagnose(missingAccounts, "authn.Accounts is not assembled, so the members are not reconciled "+
			"and a missed membership or account event is never made up")
	}
	if p.memberships == nil {
		diagnose(missingMemberships, "authn.Memberships is not assembled, so the members are not "+
			"reconciled and a missed membership or account event is never made up")
	}
	switch {
	case p.cfg.directoryRoot == "":
		diagnose(missingRoot, "directory-root is not configured, so directory kinds are refused")
	case !p.dirs.rootMounted(ctx):
		diagnose(missingRootMarker, "the directory root is not mounted or its marker file is missing "+
			"or different, so no directory is watched, scanned, restored or created")
	}
}
