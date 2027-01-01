package delivery

import (
	"fmt"
	"log/slog"
	"sync/atomic"

	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/metric/noop"
	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/audit"
	"github.com/vislake/speed/pkg/clock"
	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/db"
	"github.com/vislake/speed/pkg/event"
	"github.com/vislake/speed/pkg/event/outbox"
	"github.com/vislake/speed/pkg/log"
	"github.com/vislake/speed/pkg/tenant"
	"github.com/vislake/speed/pkg/tenant/catalog"
)

var (
	_ Deliveries          = (*deliverer)(nil)
	_ Helpers             = (*deliverer)(nil)
	_ credential.Listener = (*deliverer)(nil)
)

// deliverer implements Deliveries, Helpers and credential.Listener over the
// database.
type deliverer struct {
	db       *gorm.DB
	stmts    statements
	tunables tunables
	cfg      config
	clock    clock.Clock
	logger   *slog.Logger
	inst     instruments
	// catalog, txCatalog, uses, creds and authorizer are required.
	catalog    tenant.Catalog
	txCatalog  catalog.TxCatalog
	uses       credential.Uses
	creds      credential.Credentials
	authorizer credential.Authorizer
	// bus, outbox and audit are optional; nil means the assembly has none.
	bus    event.Bus
	outbox outbox.Outbox
	audit  audit.Audit

	// carriers is the empty table until the module's Init replaces it.
	carriers  carriers
	converger converger
	leases    leaser
	queue     holderQueue
	agent     agentAnswerer
	answers   answerAudit

	// notes keeps the logs of failed ssh-agent requests bounded.
	notes failNotes

	// wakeTarget is what wakeQueue calls; the module's Start stores it and Stop
	// clears it.
	wakeTarget atomic.Pointer[func()]
}

// deps is what newDelivery needs.
type deps struct {
	DB      *gorm.DB
	Dialect db.Dialect
	// Tunables is built by the module's New from the settings store, an
	// optional dependency: without one every setting takes its default.
	Tunables tunables
	Config   config
	// Clock nil means the real clock.
	Clock clock.Clock
	// Logger nil means log.Default().
	Logger *slog.Logger
	// Meter nil means a no-op meter.
	Meter metric.Meter
	// Catalog, TxCatalog, Uses, Credentials and Authorizer are required. The
	// module descriptor guarantees them, so newDelivery does not check.
	Catalog     tenant.Catalog
	TxCatalog   catalog.TxCatalog
	Uses        credential.Uses
	Credentials credential.Credentials
	Authorizer  credential.Authorizer
	Bus         event.Bus
	Outbox      outbox.Outbox
	Audit       audit.Audit
}

// newDelivery builds the deliverer and wires the seams through their
// constructors. The carrier table starts empty. An unknown dialect is an
// error.
func newDelivery(d deps) (*deliverer, error) {
	stmts, err := statementsFor(d.Dialect)
	if err != nil {
		return nil, err
	}
	clk := d.Clock
	if clk == nil {
		clk = clock.Real()
	}
	logger := d.Logger
	if logger == nil {
		logger = log.Default()
	}
	meter := d.Meter
	if meter == nil {
		meter = noop.NewMeterProvider().Meter(meterName)
	}
	inst, err := newInstruments(meter)
	if err != nil {
		return nil, fmt.Errorf("credential.delivery: %w", err)
	}
	dl := &deliverer{
		db:         d.DB,
		stmts:      stmts,
		tunables:   d.Tunables,
		cfg:        d.Config,
		clock:      clk,
		logger:     logger,
		inst:       inst,
		catalog:    d.Catalog,
		txCatalog:  d.TxCatalog,
		uses:       d.Uses,
		creds:      d.Credentials,
		authorizer: d.Authorizer,
		bus:        d.Bus,
		outbox:     d.Outbox,
		audit:      d.Audit,
		carriers:   carrierTable{},
	}
	dl.converger = newConverger(dl)
	dl.leases = newLeaser(dl)
	dl.queue = newHolderQueue(dl)
	dl.agent = newAgentAnswerer(dl)
	dl.answers = newAnswerAudit(dl)
	return dl, nil
}

// wakeQueue wakes the loop that drains the holder queue. It does nothing
// before Start and after Stop, and may be called concurrently.
func (d *deliverer) wakeQueue() {
	if wake := d.wakeTarget.Load(); wake != nil {
		(*wake)()
	}
}
