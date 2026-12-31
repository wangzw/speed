package manager

import (
	"io"
	"log/slog"
	"testing"
	"time"

	"go.opentelemetry.io/otel/metric/noop"

	"github.com/vislake/speed/pkg/clock"
	"github.com/vislake/speed/pkg/clock/clocktest"
	"github.com/vislake/speed/pkg/db"
	"github.com/vislake/speed/pkg/log"
)

// TestNewManagerFillsDefaults checks that a manager built from only a dialect
// gets the real clock, the default logger, that dialect's statements,
// instruments and every internal seam, for both dialects.
func TestNewManagerFillsDefaults(t *testing.T) {
	for _, dialect := range []db.Dialect{db.SQLite, db.Postgres} {
		t.Run(string(dialect), func(t *testing.T) {
			m, err := newManager(deps{Dialect: dialect})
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
			if m.inst.operations == nil || m.inst.commandsFinished == nil || m.inst.runtimeDuration == nil ||
				m.inst.reconcileDuration == nil || m.inst.reconcileActions == nil {
				t.Errorf("instruments are not all built: %+v", m.inst)
			}
			if m.leases == nil || m.slots == nil || m.destroyer == nil || m.refresher == nil || m.caller == nil ||
				m.calls == nil {
				t.Errorf("seams are not all wired: leases=%v slots=%v destroyer=%v refresher=%v caller=%v calls=%v",
					m.leases, m.slots, m.destroyer, m.refresher, m.caller, m.calls)
			}
			if want := newCallsServer(m); !sameKind(m.calls, want) {
				t.Errorf("calls is %T, want what newCallsServer builds (%T)", m.calls, want)
			}
			if m.outbox != nil || m.callHandlers != nil {
				t.Errorf("outbox = %v and callHandlers = %v, want both unset", m.outbox, m.callHandlers)
			}
		})
	}
}

// TestNewManagerKeepsSuppliedDependencies checks that a clock, logger and
// config the caller supplies are used as given and not replaced by defaults.
func TestNewManagerKeepsSuppliedDependencies(t *testing.T) {
	clk := clocktest.New(time.Unix(1_700_000_000, 0))
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	cfg := config{AllowRoot: true, ReconcileInterval: time.Minute}

	m, err := newManager(deps{
		Dialect: db.SQLite,
		Clock:   clk,
		Logger:  logger,
		Meter:   noop.NewMeterProvider().Meter("elsewhere"),
		Config:  cfg,
	})
	if err != nil {
		t.Fatalf("newManager: %v", err)
	}
	if m.clock != clock.Clock(clk) {
		t.Errorf("clock was replaced")
	}
	if m.logger != logger {
		t.Errorf("logger was replaced")
	}
	if m.cfg.AllowRoot != cfg.AllowRoot || m.cfg.ReconcileInterval != cfg.ReconcileInterval {
		t.Errorf("cfg = %+v, want %+v", m.cfg, cfg)
	}
}

// TestNewManagerRejectsUnknownDialect checks that building a manager for a
// dialect that has no statements fails with an error and returns no manager.
func TestNewManagerRejectsUnknownDialect(t *testing.T) {
	m, err := newManager(deps{Dialect: db.Dialect("oracle")})
	if err == nil {
		t.Fatalf("newManager accepted an unknown dialect and returned %v", m)
	}
	if m != nil {
		t.Errorf("newManager returned a manager together with the error %v", err)
	}
}
