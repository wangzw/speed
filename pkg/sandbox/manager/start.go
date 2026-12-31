package manager

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"sync"
	"time"

	"go.opentelemetry.io/otel/metric"
	gormschema "gorm.io/gorm/schema"

	"github.com/vislake/speed/pkg/log"
	"github.com/vislake/speed/pkg/loop"
	"github.com/vislake/speed/pkg/sandbox"
)

const (
	reconcileLoopName      = ModuleName + ".reconcile"
	reconcileMinBackoff    = time.Second
	reconcileBackoffCeil   = time.Minute
	encryptionProbeField   = "Secret"
	encryptionProbeContent = "sandbox-manager-startup-probe"
)

// encryptionProbe is parsed, never migrated: it carries one encrypted field
// for the startup round trip.
type encryptionProbe struct {
	Secret string `gorm:"serializer:encrypted"`
}

// start runs the startup checks and launches what the module keeps running:
// the encryption round trip, the diagnostics, the metric callbacks and the
// reconciliation loop. The loop runs one round when it starts, so state left
// by a process that exited mid-operation is repaired at once. After a failed
// round it waits one second, doubling up to the smaller of the interval and
// one minute.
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

	var started *loop.Loop
	if interval := p.cfg.ReconcileInterval; interval > 0 {
		round := p.reconcileRound
		if round == nil {
			round = p.reconcileOnce
		}
		started = loop.New(round, loop.Options{
			Name:       reconcileLoopName,
			Interval:   interval,
			RunAtStart: true,
			MinBackoff: reconcileMinBackoff,
			MaxBackoff: min(interval, reconcileBackoffCeil),
			Clock:      p.clock,
		})
		started.Start(log.WithLogger(ctx, p.logger))
	}

	p.mu.Lock()
	p.gauges = registration
	p.reconcile = started
	p.mu.Unlock()
	return nil
}

// stop withdraws the metric callbacks, stops the reconciliation loop and then
// ends the serving of outbound calls, so a round that is stopping cannot start
// a serve-calls after they have ended. It withdraws and stops nothing before
// start or after a stop, but it asks the calls server to stop every time.
func (p *product) stop(ctx context.Context) error {
	p.mu.Lock()
	registration, running := p.gauges, p.reconcile
	p.gauges = nil
	p.mu.Unlock()

	var errs []error
	if registration != nil {
		errs = append(errs, registration.Unregister())
	}
	if running != nil {
		errs = append(errs, running.Stop(ctx))
	}
	p.calls.stopAll(ctx)
	return errors.Join(errs...)
}

// checkEncryption seals and opens one value through the database's field
// encryption, so a database assembled without a root key fails the start
// rather than the first create that stores an encrypted column.
func (p *product) checkEncryption(ctx context.Context) (err error) {
	missing := fmt.Errorf("%w: %s stores encrypted columns, and the database has no field-encryption "+
		"key. Set the key in the database module's configuration, or leave %s out of the command",
		sandbox.ErrInvalidConfig, ModuleName, ModuleName)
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
		return fmt.Errorf("%s: the encryption probe has no serializer: %w", ModuleName, sandbox.ErrInvalidConfig)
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
		return fmt.Errorf("%w: %s: the field-encryption round trip failed: %w",
			sandbox.ErrInvalidConfig, ModuleName, scanErr)
	}
	if opened.Secret != encryptionProbeContent {
		return fmt.Errorf("%w: %s: the field-encryption round trip returned a different value",
			sandbox.ErrInvalidConfig, ModuleName)
	}
	return nil
}

// logDiagnostics writes one Info line for each setting that changes what the
// module does without being wrong. It writes nothing when all is as designed.
func (p *product) logDiagnostics() {
	if p.cfg.ReconcileInterval <= 0 {
		p.logger.Info(ModuleName+": reconciliation is off; the sandboxes of deleted tenants stay until their callers destroy them",
			"setting", "reconcile-interval", "value", p.cfg.ReconcileInterval.String())
	}
	if p.cfg.AllowRoot {
		p.logger.Info(ModuleName+": sandboxes may run as root",
			"setting", "allow-root", "value", true)
	}
	capabilities := p.runtime.Capabilities()
	if !capabilities.DiskLimit {
		p.logger.Info(ModuleName+": the backend does not enforce a disk limit; Limits.DiskBytes has no effect",
			"setting", "runtime.disk-limit", "value", false)
	}
	if !capabilities.Isolation {
		p.logger.Info(ModuleName+": the backend does not isolate sandboxes; the Isolated option has no effect",
			"setting", "runtime.isolation", "value", false)
	}
	if p.outbox == nil {
		p.logger.Info(ModuleName+": the assembly has no transactional outbox; sandbox state changes publish no events",
			"setting", "outbox", "value", false)
	}
}
