package journal

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/audit"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/db"
	"github.com/vislake/speed/pkg/event"
)

// started returns a journal over a migrated database that the module's own Start
// has opened, with the module's descriptor and the registry it ran in.
func started(t *testing.T) (*journal, *gorm.DB, core.Module, *core.Registry) {
	t.Helper()
	handle := open(t)
	j := newJournal(settings{}, handle, slog.New(slog.NewTextHandler(io.Discard, nil)))
	j.signal = &signal{out: io.Discard}
	module, reg := Module(), core.New()
	if err := module.Start(context.Background(), reg, j); err != nil {
		t.Fatalf("Start: %v", err)
	}
	return j, handle, module, reg
}

// stopStage runs the stop stage the way the registry does: only a declared
// callback is called.
func stopStage(t *testing.T, module core.Module, reg *core.Registry, j *journal) {
	t.Helper()
	if module.Stop == nil {
		return
	}
	if err := module.Stop(context.Background(), reg, j); err != nil {
		t.Fatalf("Stop: %v", err)
	}
}

// A record handed over on a live context after the journal's stop stage, through
// the seam or an event, is written.
func TestTheStopStageLeavesTheJournalAccepting(t *testing.T) {
	ctx := context.Background()
	t.Run("the seam", func(t *testing.T) {
		j, handle, module, reg := started(t)
		stopStage(t, module, reg, j)
		if err := j.Record(ctx, audit.Entry{Action: "seam.after-stop"}); err != nil {
			t.Errorf("Record on a live context after the stop stage gave %v, want the entry written", err)
		}
		if rows := auditRows(t, handle); len(rows) != 1 || rows[0].Action != "seam.after-stop" {
			t.Errorf("want the one row recorded after the stop stage, got %+v", rows)
		}
	})
	t.Run("an event", func(t *testing.T) {
		j, handle, module, reg := started(t)
		stopStage(t, module, reg, j)
		_ = j.handlerFor("settings.changed")(ctx, event.Event{Type: "settings.changed", Payload: change{Key: "k"}})
		if rows := auditRows(t, handle); len(rows) != 1 || rows[0].Action != "settings.changed" {
			t.Errorf("want the one event row recorded after the stop stage, got %+v", rows)
		}
	})
}

// The journal's Close ends acceptance: the seam and an event are both refused
// with ErrNotAccepting and leave no row.
func TestCloseEndsTheJournalsAcceptance(t *testing.T) {
	ctx := context.Background()
	j, handle, module, reg := started(t)
	if err := module.Close(ctx, reg, j); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := j.Record(ctx, audit.Entry{Action: "seam.after-close"}); !errors.Is(err, audit.ErrNotAccepting) {
		t.Errorf("Record after Close gave %v, want ErrNotAccepting", err)
	}
	err := j.handlerFor("settings.changed")(ctx, event.Event{Type: "settings.changed", Payload: change{Key: "k"}})
	if !errors.Is(err, audit.ErrNotAccepting) {
		t.Errorf("an event after Close gave %v, want ErrNotAccepting", err)
	}
	if rows := auditRows(t, handle); len(rows) != 0 {
		t.Errorf("a closed journal wrote %+v", rows)
	}
}

// An event delivered after Close on a live context fails with ErrNotAccepting,
// naming its type, instead of being dropped without a word.
func TestAnEventDeliveredAfterCloseUnderALiveContextFails(t *testing.T) {
	ctx := context.Background()
	j, handle, module, reg := started(t)
	if err := module.Close(ctx, reg, j); err != nil {
		t.Fatalf("Close: %v", err)
	}
	err := j.handlerFor("settings.changed")(ctx, event.Event{Type: "settings.changed", Payload: change{Key: "k"}})
	if !errors.Is(err, audit.ErrNotAccepting) {
		t.Fatalf("an event delivered after Close on a live context gave %v, want ErrNotAccepting", err)
	}
	if !strings.Contains(err.Error(), `"settings.changed"`) {
		t.Errorf("the refusal %q does not name the event type", err)
	}
	if rows := auditRows(t, handle); len(rows) != 0 {
		t.Errorf("a closed journal wrote %+v", rows)
	}
}

// An event delivered after Close on a cancelled context is refused all the
// same: whether a refusal counts as a failure is the bus's to judge.
func TestAnEventDeliveredAfterCloseUnderACancelledContextStillRefuses(t *testing.T) {
	j, handle, module, reg := started(t)
	if err := module.Close(context.Background(), reg, j); err != nil {
		t.Fatalf("Close: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := j.handlerFor("settings.changed")(ctx, event.Event{Type: "settings.changed", Payload: change{Key: "k"}})
	if !errors.Is(err, audit.ErrNotAccepting) {
		t.Errorf("an event delivered after Close on a cancelled context gave %v, want ErrNotAccepting", err)
	}
	if rows := auditRows(t, handle); len(rows) != 0 {
		t.Errorf("a closed journal wrote %+v", rows)
	}
}

// A module that the registry stops after the journal has what it records on a
// live context during its own stop stage written.
func TestAModuleStoppingAfterTheJournalHasItsRecordWritten(t *testing.T) {
	const action = "executor.draining"
	var (
		seam         audit.Audit
		database     db.Database
		startedFirst bool
		stopped      bool
		recordErr    error
		written      int64
	)
	executor := core.Module{
		// A name sorting before the journal's and no Requires make the registry
		// construct this module first, so it stops after the journal.
		Name: "aa.executor",
		Init: func(_ context.Context, reg *core.Registry, _ any) error {
			var err error
			if seam, err = core.Resolve[audit.Audit](reg); err != nil {
				return err
			}
			database, err = core.Resolve[db.Database](reg)
			return err
		},
		Start: func(ctx context.Context, _ *core.Registry, _ any) error {
			startedFirst = errors.Is(seam.Record(ctx, audit.Entry{Action: "executor.starting"}), audit.ErrNotAccepting)
			return nil
		},
		Stop: func(ctx context.Context, _ *core.Registry, _ any) error {
			stopped = true
			recordErr = seam.Record(ctx, audit.Entry{Action: action})
			return database.DB().Model(&row{}).Where("action = ?", action).Count(&written).Error
		},
	}
	assembled(t, []core.Module{executor}, func(context.Context, *core.Registry) error { return nil })
	if !startedFirst {
		t.Fatal("the journal accepted a record in the executor's Start, so the executor neither starts " +
			"before the journal nor stops after it, and the case no longer exercises that order")
	}
	if !stopped {
		t.Fatal("the registry never ran the executor's stop stage")
	}
	if recordErr != nil {
		t.Errorf("Record during a later module's stop stage gave %v, want the entry written", recordErr)
	}
	if written != 1 {
		t.Errorf("the audit table holds %d row(s) for %q, want 1", written, action)
	}
}
