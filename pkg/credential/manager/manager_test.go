package manager

import (
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel/metric/noop"

	"github.com/vislake/speed/pkg/audit"
	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/clock"
	"github.com/vislake/speed/pkg/clock/clocktest"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/db"
	"github.com/vislake/speed/pkg/event"
	"github.com/vislake/speed/pkg/event/outbox"
	"github.com/vislake/speed/pkg/log"
	"github.com/vislake/speed/pkg/tenant"
	"github.com/vislake/speed/pkg/tenant/catalog"
)

// testBlindIndex is the deterministic blind index of the cases that build a
// manager without a database.
func testBlindIndex(text string) string { return "blind:" + text }

func TestNewManagerFillsDefaults(t *testing.T) {
	for _, dialect := range []db.Dialect{db.SQLite, db.Postgres} {
		t.Run(string(dialect), func(t *testing.T) {
			m, err := newManager(deps{Dialect: dialect, BlindIndex: testBlindIndex})
			if err != nil {
				t.Fatalf("newManager: %v", err)
			}
			if m.clock != clock.Real() {
				t.Errorf("clock = %v, want the real clock", m.clock)
			}
			if m.logger != log.Default() {
				t.Errorf("logger = %v, want log.Default()", m.logger)
			}
			want, err := statementsFor(dialect)
			if err != nil {
				t.Fatalf("statementsFor: %v", err)
			}
			if m.stmts != want {
				t.Errorf("stmts = %+v, want %+v", m.stmts, want)
			}
			if m.inst.renewals == nil || m.inst.refreshes == nil || m.inst.signatures == nil || m.inst.renewalDuration == nil {
				t.Errorf("instruments are not all built: %+v", m.inst)
			}
			if m.kinds == nil || m.renewer == nil || m.revoker == nil || m.changes == nil || m.dirs == nil || m.deleter == nil {
				t.Errorf("seams are not all wired: kinds=%v renewer=%v revoker=%v changes=%v dirs=%v deleter=%v",
					m.kinds, m.renewer, m.revoker, m.changes, m.dirs, m.deleter)
			}
			if m.oauth == nil || m.sshKey == nil || m.sshAgent == nil {
				t.Errorf("built-in implementations are not all built: oauth=%v ssh-key=%v ssh-agent=%v",
					m.oauth, m.sshKey, m.sshAgent)
			}
		})
	}
}

// The values below stand in for dependencies; each embeds the interface it
// stands for, so only its identity matters.
type (
	stubTunables    struct{ tunables }
	stubCatalog     struct{ tenant.Catalog }
	stubTxCatalog   struct{ catalog.TxCatalog }
	stubAccounts    struct{ authn.Accounts }
	stubMemberships struct{ authn.Memberships }
	stubBus         struct{ event.Bus }
	stubOutbox      struct{ outbox.Outbox }
	stubRunner      struct{ credential.Runner }
	stubListener    struct{ credential.Listener }
	stubKindLog     struct{ log.Logger }
)

func TestNewManagerKeepsSuppliedDependencies(t *testing.T) {
	clk := clocktest.New(time.Unix(1_700_000_000, 0))
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	cfg := config{directoryRoot: "/var/credentials", providers: map[string]provider{"github": {name: "github"}}}
	sink := &auditSink{}
	d := deps{
		Dialect:     db.SQLite,
		BlindIndex:  testBlindIndex,
		Tunables:    stubTunables{},
		Config:      cfg,
		Clock:       clk,
		Logger:      logger,
		Log:         stubKindLog{},
		Meter:       noop.NewMeterProvider().Meter("elsewhere"),
		Catalog:     stubCatalog{},
		TxCatalog:   stubTxCatalog{},
		Accounts:    stubAccounts{},
		Memberships: stubMemberships{},
		Bus:         stubBus{},
		Outbox:      stubOutbox{},
		Audit:       sink,
		Runner:      stubRunner{},
		Listeners:   []credential.Listener{stubListener{}},
	}
	m, err := newManager(d)
	if err != nil {
		t.Fatalf("newManager: %v", err)
	}
	checks := []struct {
		name string
		kept bool
	}{
		{"clock", m.clock == clock.Clock(clk)},
		{"logger", m.logger == logger},
		{"kind logger", m.kindLog == d.Log},
		{"tunables", m.tunables == d.Tunables},
		{"catalog", m.catalog == d.Catalog},
		{"transactional catalog", m.txCatalog == d.TxCatalog},
		{"accounts", m.accounts == d.Accounts},
		{"memberships", m.memberships == d.Memberships},
		{"bus", m.bus == d.Bus},
		{"outbox", m.outbox == d.Outbox},
		{"audit", m.audit == audit.Audit(sink)},
		{"runner", m.runner == d.Runner},
		{"listeners", len(m.listeners) == 1 && m.listeners[0] == d.Listeners[0]},
		{"config", m.cfg.directoryRoot == cfg.directoryRoot && len(m.cfg.providers) == 1},
	}
	for _, c := range checks {
		if !c.kept {
			t.Errorf("%s was not kept", c.name)
		}
	}
}

// TestNewManagerRequiresBlindIndex checks that a manager without the
// database's blind index is refused at construction, not at the first Hold
// that carries params.
func TestNewManagerRequiresBlindIndex(t *testing.T) {
	m, err := newManager(deps{Dialect: db.SQLite})
	if err == nil {
		t.Fatalf("newManager accepted deps without BlindIndex and returned %v", m)
	}
	if m != nil {
		t.Errorf("newManager returned a manager together with the error %v", err)
	}
	if !strings.Contains(err.Error(), "BlindIndex") {
		t.Errorf("newManager = %q, want an error naming BlindIndex", err)
	}
}

func TestNewManagerRejectsUnknownDialect(t *testing.T) {
	m, err := newManager(deps{Dialect: db.Dialect("oracle"), BlindIndex: testBlindIndex})
	if err == nil {
		t.Fatalf("newManager accepted an unknown dialect and returned %v", m)
	}
	if m != nil {
		t.Errorf("newManager returned a manager together with the error %v", err)
	}
}

func TestNewManagerRejectsDuplicateKinds(t *testing.T) {
	declared := []core.Resource[credential.Kind]{
		{Module: "alpha", Value: credential.Kind{Name: "token"}},
		{Module: "beta", Value: credential.Kind{Name: "token"}},
	}
	m, err := newManager(deps{Dialect: db.SQLite, BlindIndex: testBlindIndex, Kinds: declared})
	if err == nil {
		t.Fatalf("newManager accepted a kind declared twice and returned %v", m)
	}
	if m != nil {
		t.Errorf("newManager returned a manager together with the error %v", err)
	}
	for _, name := range []string{"token", "alpha", "beta"} {
		if !strings.Contains(err.Error(), name) {
			t.Errorf("the error %q does not name %q", err, name)
		}
	}
}

func TestSeamModesAreDistinct(t *testing.T) {
	renew := []renewMode{renewForeground, renewBackground}
	for i, a := range renew {
		for _, b := range renew[i+1:] {
			if a == b {
				t.Errorf("two renew modes share the value %d", a)
			}
		}
	}
	remove := []deleteMode{deleteRequested, deleteRequestedForce, deleteHook, deletePersonal}
	for i, a := range remove {
		for _, b := range remove[i+1:] {
			if a == b {
				t.Errorf("two delete modes share the value %d", a)
			}
		}
	}
}
