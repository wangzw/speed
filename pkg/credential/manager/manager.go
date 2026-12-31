package manager

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/metric/noop"
	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/audit"
	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/clock"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/db"
	"github.com/vislake/speed/pkg/event"
	"github.com/vislake/speed/pkg/event/outbox"
	"github.com/vislake/speed/pkg/log"
	"github.com/vislake/speed/pkg/tenant"
	"github.com/vislake/speed/pkg/tenant/catalog"
)

var (
	_ credential.Credentials    = (*manager)(nil)
	_ credential.Uses           = (*manager)(nil)
	_ credential.Authorizer     = (*manager)(nil)
	_ authn.MembershipLifecycle = (*manager)(nil)
	_ authn.AccountLifecycle    = (*manager)(nil)
)

// background is what the module's Init and Start take up: the bodies of the
// loops, the gauge registration and the membership subscription.
type background interface {
	renewRound(ctx context.Context) error
	scanRound(ctx context.Context) error
	reconcileMembers(ctx context.Context) error
	registerGauges(meter metric.Meter) (metric.Registration, error)
	subscribeMembers(bus event.Bus) error
}

var _ background = (*manager)(nil)

// manager implements Credentials, Uses, Authorizer and the two authn hooks
// over the database.
type manager struct {
	db       *gorm.DB
	stmts    statements
	tunables tunables
	cfg      config
	clock    clock.Clock
	logger   *slog.Logger
	// kindLog is handed to kinds as Support.Log; it may be nil.
	kindLog log.Logger
	inst    instruments
	// catalog and txCatalog are required.
	catalog   tenant.Catalog
	txCatalog catalog.TxCatalog
	// accounts, memberships, bus, outbox and audit are optional; nil means the
	// assembly has none.
	accounts    authn.Accounts
	memberships authn.Memberships
	bus         event.Bus
	outbox      outbox.Outbox
	audit       audit.Audit
	// runner and listeners are taken up in Init; a nil runner means none.
	runner    credential.Runner
	listeners []credential.Listener

	kinds kinds
	// oauth, sshKey and sshAgent are the implementations of the built-in kinds
	// that the module declares without one.
	oauth    credential.Renewer
	sshKey   credential.Signer
	sshAgent credential.Signer
	renewer  renewer
	revoker  revoker
	changes  changes
	dirs     dirStore
	deleter  deleter

	// blindIndex is the database's keyed digest.
	blindIndex func(string) string
}

// deps is what newManager needs.
type deps struct {
	DB      *gorm.DB
	Dialect db.Dialect
	// BlindIndex is db.Database.BlindIndex of the database DB belongs to. It is
	// required.
	BlindIndex func(string) string
	// Tunables is built by the module's Init.
	Tunables tunables
	Config   config
	// Clock nil means the real clock.
	Clock clock.Clock
	// Logger nil means log.Default().
	Logger *slog.Logger
	Log    log.Logger
	// Meter nil means a no-op meter.
	Meter metric.Meter
	// Catalog and TxCatalog are required. The module descriptor guarantees
	// them, so newManager does not check.
	Catalog     tenant.Catalog
	TxCatalog   catalog.TxCatalog
	Accounts    authn.Accounts
	Memberships authn.Memberships
	Bus         event.Bus
	Outbox      outbox.Outbox
	Audit       audit.Audit
	Runner      credential.Runner
	Listeners   []credential.Listener
	// Kinds are the declared kinds that enabledKinds already filtered.
	Kinds []core.Resource[credential.Kind]
}

// newManager builds the manager and wires the seams through their
// constructors: the three built-in implementations first, then the kind
// registry, then the other seams. A missing BlindIndex, an unknown dialect or a
// kind declared twice is an error.
func newManager(d deps) (*manager, error) {
	if d.BlindIndex == nil {
		return nil, errors.New("credential.manager: deps.BlindIndex is required")
	}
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
		return nil, fmt.Errorf("credential.manager: %w", err)
	}
	m := &manager{
		db:          d.DB,
		blindIndex:  d.BlindIndex,
		stmts:       stmts,
		tunables:    d.Tunables,
		cfg:         d.Config,
		clock:       clk,
		logger:      logger,
		kindLog:     d.Log,
		inst:        inst,
		catalog:     d.Catalog,
		txCatalog:   d.TxCatalog,
		accounts:    d.Accounts,
		memberships: d.Memberships,
		bus:         d.Bus,
		outbox:      d.Outbox,
		audit:       d.Audit,
		runner:      d.Runner,
		listeners:   d.Listeners,
	}
	m.oauth = newOAuthRenewer(m)
	m.sshKey = newSSHKeySigner(m)
	m.sshAgent = newSSHAgentSigner(m)
	if m.kinds, err = newKindRegistry(m, d.Kinds); err != nil {
		return nil, err
	}
	m.renewer = newRenewer(m)
	m.revoker = newRevoker(m)
	m.changes = newChanges(m)
	m.dirs = newDirStore(m)
	m.deleter = newDeleter(m)
	return m, nil
}
