package manager

import (
	"fmt"
	"log/slog"

	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/metric/noop"
	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/clock"
	"github.com/vislake/speed/pkg/db"
	"github.com/vislake/speed/pkg/event/outbox"
	"github.com/vislake/speed/pkg/log"
	"github.com/vislake/speed/pkg/sandbox"
	"github.com/vislake/speed/pkg/tenant"
)

var _ sandbox.Sandboxes = (*manager)(nil)

// manager implements sandbox.Sandboxes over the database and a
// sandbox.Runtime.
type manager struct {
	db       *gorm.DB
	stmts    statements
	runtime  sandbox.Runtime
	tunables tunables
	cfg      config
	clock    clock.Clock
	logger   *slog.Logger
	inst     instruments
	catalog  tenant.Catalog
	// recon is what reconciliation keeps between rounds; its zero value is ready.
	recon reconcileState
	// outbox is nil when the assembly has no transactional outbox.
	outbox outbox.Outbox
	// callHandlers maps a service name to its handler. It is written only by
	// Init and read-only afterwards.
	callHandlers map[string]sandbox.CallHandler

	leases    leaser
	slots     slotKeeper
	destroyer destroyer
	refresher commandRefresher
	caller    supervisorCaller
	calls     callsServer
}

// deps is what newManager needs.
type deps struct {
	DB       *gorm.DB
	Dialect  db.Dialect
	Runtime  sandbox.Runtime
	Tunables tunables
	Config   config
	// Clock nil means the real clock.
	Clock clock.Clock
	// Logger nil means log.Default().
	Logger *slog.Logger
	// Meter nil means a no-op meter.
	Meter metric.Meter
	// Catalog is required. The module descriptor guarantees it, so newManager
	// does not check.
	Catalog tenant.Catalog
	// Outbox nil means the assembly has no transactional outbox.
	Outbox outbox.Outbox
}

// newManager builds the manager and wires the six seams through their
// constructors. A seam implementation reaches the others through the manager
// when it is called, not when it is built, so a test double swapped in after
// construction takes effect.
func newManager(d deps) (*manager, error) {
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
		return nil, fmt.Errorf("sandbox.manager: %w", err)
	}
	m := &manager{
		db:       d.DB,
		stmts:    stmts,
		runtime:  d.Runtime,
		tunables: d.Tunables,
		cfg:      d.Config,
		clock:    clk,
		logger:   logger,
		inst:     inst,
		catalog:  d.Catalog,
		outbox:   d.Outbox,
	}
	m.leases = newLeaser(m)
	m.slots = newSlotKeeper(m)
	m.destroyer = newDestroyer(m)
	m.refresher = newCommandRefresher(m)
	m.caller = newSupervisorCaller(m)
	m.calls = newCallsServer(m)
	return m, nil
}
