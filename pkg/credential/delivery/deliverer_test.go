package delivery

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/audit"
	"github.com/vislake/speed/pkg/clock"
	"github.com/vislake/speed/pkg/clock/clocktest"
	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/db"
	"github.com/vislake/speed/pkg/event"
	"github.com/vislake/speed/pkg/event/outbox"
	"github.com/vislake/speed/pkg/log"
	"github.com/vislake/speed/pkg/tenant"
	"github.com/vislake/speed/pkg/tenant/catalog"
)

// allSentinels returns every sentinel of this package and of the root package,
// by name.
func allSentinels() map[string]error {
	return map[string]error{
		"delivery.ErrInvalidPlan": ErrInvalidPlan,
		"delivery.ErrUnsupported": ErrUnsupported,
		"delivery.ErrNotFound":    ErrNotFound,
		"delivery.ErrNotRunning":  ErrNotRunning,
		"delivery.ErrBusy":        ErrBusy,
		"delivery.ErrGone":        ErrGone,

		"credential.ErrNotFound":          credential.ErrNotFound,
		"credential.ErrInvalidUse":        credential.ErrInvalidUse,
		"credential.ErrInvalidSpec":       credential.ErrInvalidSpec,
		"credential.ErrNameTaken":         credential.ErrNameTaken,
		"credential.ErrUnknownKind":       credential.ErrUnknownKind,
		"credential.ErrNotPermitted":      credential.ErrNotPermitted,
		"credential.ErrUnavailable":       credential.ErrUnavailable,
		"credential.ErrInUse":             credential.ErrInUse,
		"credential.ErrQuotaExceeded":     credential.ErrQuotaExceeded,
		"credential.ErrAccountChange":     credential.ErrAccountChange,
		"credential.ErrUnsupported":       credential.ErrUnsupported,
		"credential.ErrPending":           credential.ErrPending,
		"credential.ErrAuthFailed":        credential.ErrAuthFailed,
		"credential.ErrUpstream":          credential.ErrUpstream,
		"credential.ErrAddressNotAllowed": credential.ErrAddressNotAllowed,
		"credential.ErrUnknownKey":        credential.ErrUnknownKey,
		"credential.ErrRejected":          credential.ErrRejected,
		"credential.ErrBadParams":         credential.ErrBadParams,
	}
}

// shapeNow is the instant the cases of the delivery structure start their
// clocks at.
var shapeNow = time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)

// The shapeX types are dependencies that only have an identity: a case checks
// that newDelivery keeps the very value it was given, and no method is called.
type (
	shapeCatalog     struct{ tenant.Catalog }
	shapeTxCatalog   struct{ catalog.TxCatalog }
	shapeUses        struct{ credential.Uses }
	shapeCredentials struct{ credential.Credentials }
	shapeAuthorizer  struct{ credential.Authorizer }
	shapeBus         struct{ event.Bus }
	shapeOutbox      struct{ outbox.Outbox }
	shapeAudit       struct{ audit.Audit }
	shapeTunables    struct{ tunables }
)

// TestNewDeliveryFillsDefaults checks that a delivery built from nothing but a
// dialect has the real clock, the default logger, the dialect's statements,
// working instruments, an empty carrier table and every seam wired.
func TestNewDeliveryFillsDefaults(t *testing.T) {
	d, err := newDelivery(deps{Dialect: db.SQLite})
	if err != nil {
		t.Fatalf("newDelivery: %v", err)
	}
	want, err := statementsFor(db.SQLite)
	if err != nil {
		t.Fatalf("statementsFor: %v", err)
	}
	if d.stmts != want {
		t.Errorf("stmts = %+v, want %+v", d.stmts, want)
	}
	if d.clock != clock.Real() {
		t.Errorf("clock = %v, want the real clock", d.clock)
	}
	if d.logger != log.Default() {
		t.Errorf("logger = %v, want log.Default()", d.logger)
	}
	if d.inst.deliveries == nil || d.inst.helperRequests == nil {
		t.Errorf("instruments are not all built: %+v", d.inst)
	}
	if d.carriers == nil {
		t.Fatal("the carrier table is nil, want an empty table")
	}
	if got := d.carriers.list(); len(got) != 0 {
		t.Errorf("the carrier table lists %d carriers, want none", len(got))
	}
	if c, ok := d.carriers.carrier("sandbox"); ok || c != nil {
		t.Errorf("an empty carrier table found %v", c)
	}
	seams := map[string]bool{
		"converger": d.converger != nil,
		"leases":    d.leases != nil,
		"queue":     d.queue != nil,
		"agent":     d.agent != nil,
		"answers":   d.answers != nil,
	}
	for name, wired := range seams {
		if !wired {
			t.Errorf("the %s seam is not wired", name)
		}
	}
	if d.bus != nil || d.outbox != nil || d.audit != nil {
		t.Errorf("optional dependencies were invented: bus %v, outbox %v, audit %v", d.bus, d.outbox, d.audit)
	}
}

// TestNewDeliveryKeepsSuppliedDependencies checks that every dependency the
// caller supplies is the one the delivery holds, the meter included.
func TestNewDeliveryKeepsSuppliedDependencies(t *testing.T) {
	reader, meter := readerFor(t)
	handle := &gorm.DB{}
	clk := clocktest.New(shapeNow)
	logger := slog.New(slog.DiscardHandler)
	catalogDep := &shapeCatalog{}
	txCatalogDep := &shapeTxCatalog{}
	usesDep := &shapeUses{}
	credsDep := &shapeCredentials{}
	authorizerDep := &shapeAuthorizer{}
	busDep := &shapeBus{}
	outboxDep := &shapeOutbox{}
	auditDep := &shapeAudit{}
	tunablesDep := &shapeTunables{}
	cfg := config{
		helpers:       map[string][]byte{"arm64": []byte("helper")},
		helperDigests: map[string]string{"arm64": "digest"},
	}

	d, err := newDelivery(deps{
		DB:          handle,
		Dialect:     db.Postgres,
		Tunables:    tunablesDep,
		Config:      cfg,
		Clock:       clk,
		Logger:      logger,
		Meter:       meter,
		Catalog:     catalogDep,
		TxCatalog:   txCatalogDep,
		Uses:        usesDep,
		Credentials: credsDep,
		Authorizer:  authorizerDep,
		Bus:         busDep,
		Outbox:      outboxDep,
		Audit:       auditDep,
	})
	if err != nil {
		t.Fatalf("newDelivery: %v", err)
	}
	want, err := statementsFor(db.Postgres)
	if err != nil {
		t.Fatalf("statementsFor: %v", err)
	}
	checks := []struct {
		name string
		ok   bool
	}{
		{"DB", d.db == handle},
		{"Dialect", d.stmts == want},
		{"Tunables", d.tunables == tunables(tunablesDep)},
		{"Config", string(d.cfg.helpers["arm64"]) == "helper" && d.cfg.helperDigests["arm64"] == "digest"},
		{"Clock", d.clock == clock.Clock(clk)},
		{"Logger", d.logger == logger},
		{"Catalog", d.catalog == tenant.Catalog(catalogDep)},
		{"TxCatalog", d.txCatalog == catalog.TxCatalog(txCatalogDep)},
		{"Uses", d.uses == credential.Uses(usesDep)},
		{"Credentials", d.creds == credential.Credentials(credsDep)},
		{"Authorizer", d.authorizer == credential.Authorizer(authorizerDep)},
		{"Bus", d.bus == event.Bus(busDep)},
		{"Outbox", d.outbox == outbox.Outbox(outboxDep)},
		{"Audit", d.audit == audit.Audit(auditDep)},
	}
	for _, c := range checks {
		if !c.ok {
			t.Errorf("newDelivery did not keep the supplied %s", c.name)
		}
	}
	d.recordDelivery(context.Background(), "sandbox", "file", "ok")
	got := collected(t, reader, deliveriesInstrument)
	if len(sumPoints(t, got)) != 1 {
		t.Errorf("the supplied meter did not receive the delivery that was recorded")
	}
}

// TestNewDeliveryRejectsUnknownDialect checks that a dialect with no
// statements fails the construction and the error names it.
func TestNewDeliveryRejectsUnknownDialect(t *testing.T) {
	d, err := newDelivery(deps{Dialect: db.Dialect("mysql")})
	if err == nil {
		t.Fatalf("newDelivery accepted an unknown dialect and built %v", d)
	}
	if !strings.Contains(err.Error(), "mysql") {
		t.Errorf("error %q does not name the dialect", err)
	}
	if d != nil {
		t.Errorf("newDelivery returned %v together with an error", d)
	}
}

// TestWakeQueueWithoutTarget checks that waking the queue before a target is
// installed, or after it is cleared, does nothing, that an installed target
// is called once per wake, and that concurrent wakes are safe.
func TestWakeQueueWithoutTarget(t *testing.T) {
	d, err := newDelivery(deps{Dialect: db.SQLite})
	if err != nil {
		t.Fatalf("newDelivery: %v", err)
	}
	d.wakeQueue()

	var mu sync.Mutex
	woken := 0
	wake := func() {
		mu.Lock()
		defer mu.Unlock()
		woken++
	}
	d.wakeTarget.Store(&wake)
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(d.wakeQueue)
	}
	wg.Wait()
	mu.Lock()
	if woken != 8 {
		t.Errorf("the target was called %d times for 8 wakes", woken)
	}
	mu.Unlock()

	d.wakeTarget.Store(nil)
	d.wakeQueue()
	mu.Lock()
	defer mu.Unlock()
	if woken != 8 {
		t.Errorf("the target was called after it was cleared: %d calls", woken)
	}
}

// TestErrLeaseLostIsInternal checks that the lease-lost error is an internal
// error: it matches no sentinel of this package or of the root package.
func TestErrLeaseLostIsInternal(t *testing.T) {
	wrapped := fmt.Errorf("write: %w", errLeaseLost)
	for name, sentinel := range allSentinels() {
		if errors.Is(wrapped, sentinel) {
			t.Errorf("a wrapped errLeaseLost matches %s", name)
		}
	}
	if !errors.Is(wrapped, errLeaseLost) {
		t.Error("a wrapped errLeaseLost no longer matches itself")
	}
}
