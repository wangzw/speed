package inbox

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/db"
	"github.com/vislake/speed/pkg/event"
	"github.com/vislake/speed/pkg/event/outbox"
	"github.com/vislake/speed/pkg/notification"
	"github.com/vislake/speed/pkg/notification/inboxtx"
	"github.com/vislake/speed/pkg/tenant"
)

type stepLog struct {
	mu    sync.Mutex
	steps []string
}

func (l *stepLog) add(step string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.steps = append(l.steps, step)
}

func (l *stepLog) list() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.steps...)
}

type recordingOutbox struct {
	mu     sync.Mutex
	staged []event.Event
	fail   error
	steps  *stepLog
}

func (o *recordingOutbox) Stage(_ *gorm.DB, evt event.Event) error {
	o.mu.Lock()
	fail := o.fail
	steps := o.steps
	o.mu.Unlock()
	if steps != nil {
		steps.add("stage")
	}
	if fail != nil {
		return fail
	}
	o.mu.Lock()
	o.staged = append(o.staged, evt)
	o.mu.Unlock()
	return nil
}

func (o *recordingOutbox) module() core.Module {
	return standIn("test.outbox", o, (*outbox.Outbox)(nil))
}

func (o *recordingOutbox) events() []event.Event {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]event.Event(nil), o.staged...)
}

func (o *recordingOutbox) failWith(err error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.fail = err
}

func (o *recordingOutbox) useSteps(steps *stepLog) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.steps = steps
}

func writerOf(t *testing.T, reg *core.Registry) inboxtx.Writer {
	t.Helper()
	writer, err := core.Resolve[inboxtx.Writer](reg)
	if err != nil {
		t.Fatalf("resolving the transactional writer: %v", err)
	}
	return writer
}

func writeTxOne(t *testing.T, tx *gorm.DB, writer inboxtx.Writer, recipient, dedupeKey string) notification.Message {
	t.Helper()
	m, err := writer.WriteTx(tx, recipient, sample(), dedupeKey)
	if err != nil {
		t.Errorf("writing the message in the transaction: %v", err)
	}
	return m
}

// TestWriteTxWritesRowRecordAndStagedEventOnCommit checks that a committed
// transaction lands the row, one change-log record with the ruled fields and
// one staged created event with no direct bus publish, staging before
// appending.
func TestWriteTxWritesRowRecordAndStagedEventOnCommit(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		recorder := &recordingOutbox{}
		steps := &stepLog{}
		recorder.useSteps(steps)
		sink := &sink{}
		e.on(t, host{bus: true, extra: []core.Module{sink.module(), recorder.module()}}).drive(
			t, func(_ context.Context, reg *core.Registry) error {
				s := product(t, reg)
				ctx := tenantCtx(t, reg, "acme")
				writer := writerOf(t, reg)
				onChangelogInsert(t, s, func() { steps.add("append") })

				var got notification.Message
				err := s.handle.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
					var writeErr error
					got, writeErr = writer.WriteTx(tx, "user-1", sample(), "key-1")
					return writeErr
				})
				if err != nil {
					t.Errorf("committing the transaction: %v", err)
					return errCaseFailed
				}
				if got.ID == "" || got.TypeKey != "billing.invoice_paid" {
					t.Errorf("the written message is %+v, want the sample written with an identifier", got)
				}
				if n := rowCount(t, s); n != 1 {
					t.Errorf("the table holds %d rows, want one", n)
				}

				entries := changelogEntries(t, s)
				if len(entries) != 1 {
					t.Errorf("the change log holds %d records, want one", len(entries))
					return errCaseFailed
				}
				entry := entries[0]
				if entry.Stream != ChangeStream || entry.Kind != EventInboxCreated ||
					entry.Key != got.ID || entry.Tenant != "acme" {
					t.Errorf("the record is %+v, want stream %q kind %q key %q tenant acme",
						entry, ChangeStream, EventInboxCreated, got.ID)
				}
				var recordPayload Created
				if err := json.Unmarshal(entry.Data, &recordPayload); err != nil {
					t.Errorf("decoding the record's data: %v", err)
				}
				want := Created{MessageID: got.ID, TenantID: "acme", RecipientUserID: "user-1", TypeKey: "billing.invoice_paid"}
				if recordPayload != want {
					t.Errorf("the record's data decodes to %+v, want %+v", recordPayload, want)
				}

				staged := recorder.events()
				if len(staged) != 1 {
					t.Errorf("the outbox holds %d staged events, want one", len(staged))
					return errCaseFailed
				}
				evt := staged[0]
				if evt.Type != EventInboxCreated || evt.TenantID != "acme" {
					t.Errorf("the staged event is %+v, want %q of acme", evt, EventInboxCreated)
				}
				var stagedPayload Created
				if err := event.DecodePayload(evt.Payload, &stagedPayload); err != nil {
					t.Errorf("decoding the staged payload: %v", err)
				}
				if stagedPayload != want {
					t.Errorf("the staged payload decodes to %+v, want %+v", stagedPayload, want)
				}
				if got := len(sink.events()); got != 0 {
					t.Errorf("the bus carries %d direct created events, want none", got)
				}
				if got, wanted := steps.list(), []string{"stage", "append"}; len(got) != 2 ||
					got[0] != wanted[0] || got[1] != wanted[1] {
					t.Errorf("the statements ran in order %v, want stage then append last", got)
				}
				return nil
			})
	})
}

// TestWriteTxRollsBackWithTheCallersTransaction checks that a rolled-back
// transaction leaves no row and no committed record, while the recording outbox
// saw the stage and the bus got no event.
func TestWriteTxRollsBackWithTheCallersTransaction(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		recorder := &recordingOutbox{}
		sink := &sink{}
		e.on(t, host{bus: true, extra: []core.Module{sink.module(), recorder.module()}}).drive(
			t, func(_ context.Context, reg *core.Registry) error {
				s := product(t, reg)
				ctx := tenantCtx(t, reg, "acme")
				writer := writerOf(t, reg)
				abandoned := errors.New("abandoning the transaction")
				err := s.handle.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
					if _, writeErr := writer.WriteTx(tx, "user-1", sample(), "key-1"); writeErr != nil {
						return writeErr
					}
					return abandoned
				})
				if !errors.Is(err, abandoned) {
					t.Errorf("the transaction ended with %v, want the abandonment", err)
				}
				if n := rowCount(t, s); n != 0 {
					t.Errorf("the table holds %d rows after rollback, want none", n)
				}
				if entries := changelogEntries(t, s); len(entries) != 0 {
					t.Errorf("the change log holds %d committed records after rollback, want none", len(entries))
				}
				if latest := latestChangePosition(t, s); latest != 0 {
					t.Errorf("the stream's latest position is %d after rollback, want 0", latest)
				}
				if got := len(recorder.events()); got != 1 {
					t.Errorf("the recording outbox saw %d stages, want the one inside the rolled-back transaction", got)
				}
				if got := len(sink.events()); got != 0 {
					t.Errorf("the bus carries %d created events after rollback, want none", got)
				}
				return nil
			})
	})
}

// TestWriteTxConvergesOnOneDedupeKey checks that a dedupe key written twice in
// one transaction returns the first row's view with one record and one stage,
// and a key already committed returns the held row with nothing appended or
// staged.
func TestWriteTxConvergesOnOneDedupeKey(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		recorder := &recordingOutbox{}
		sink := &sink{}
		e.on(t, host{bus: true, extra: []core.Module{sink.module(), recorder.module()}}).drive(
			t, func(_ context.Context, reg *core.Registry) error {
				s := product(t, reg)
				ctx := tenantCtx(t, reg, "acme")
				writer := writerOf(t, reg)

				var first, second notification.Message
				err := s.handle.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
					first = writeTxOne(t, tx, writer, "user-1", "key-1")
					second = writeTxOne(t, tx, writer, "user-1", "key-1")
					return nil
				})
				if err != nil {
					t.Errorf("committing the transaction: %v", err)
					return errCaseFailed
				}
				if first.ID == "" || second.ID != first.ID {
					t.Errorf("the two writes returned %q and %q, want the same first row", first.ID, second.ID)
				}
				if n := rowCount(t, s); n != 1 {
					t.Errorf("the table holds %d rows, want one", n)
				}
				if entries := changelogEntries(t, s); len(entries) != 1 {
					t.Errorf("the change log holds %d records, want one", len(entries))
				}
				if got := len(recorder.events()); got != 1 {
					t.Errorf("the outbox holds %d staged events, want one", got)
				}

				var third notification.Message
				err = s.handle.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
					third = writeTxOne(t, tx, writer, "user-1", "key-1")
					return nil
				})
				if err != nil {
					t.Errorf("committing the repeat transaction: %v", err)
					return errCaseFailed
				}
				if third.ID != first.ID {
					t.Errorf("the repeat returned %q, want the held row %q", third.ID, first.ID)
				}
				if n := rowCount(t, s); n != 1 {
					t.Errorf("the table holds %d rows after the repeat, want one", n)
				}
				if entries := changelogEntries(t, s); len(entries) != 1 {
					t.Errorf("the change log holds %d records after the repeat, want one", len(entries))
				}
				if got := len(recorder.events()); got != 1 {
					t.Errorf("the outbox holds %d staged events after the repeat, want one", got)
				}
				return nil
			})
	})
}

// TestWriteTxRefusesASessionOutsideATransaction checks that the bare handle, a
// session derived from it outside a transaction and a nil session are refused
// with ErrNoTransaction and write nothing.
func TestWriteTxRefusesASessionOutsideATransaction(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		e.on(t, host{}).drive(t, func(_ context.Context, reg *core.Registry) error {
			s := product(t, reg)
			ctx := tenantCtx(t, reg, "acme")
			writer := writerOf(t, reg)
			handle := s.handle.WithContext(ctx)
			derived := handle.Session(&gorm.Session{})
			for name, tx := range map[string]*gorm.DB{
				"the handle itself": handle,
				"a derived session": derived,
				"a nil session":     nil,
			} {
				if _, err := writer.WriteTx(tx, "user-1", sample(), "key-1"); !errors.Is(err, inboxtx.ErrNoTransaction) {
					t.Errorf("WriteTx on %s gave %v, want ErrNoTransaction", name, err)
				}
			}
			if n := rowCount(t, s); n != 0 {
				t.Errorf("the table holds %d rows, want none", n)
			}
			if latest := latestChangePosition(t, s); latest != 0 {
				t.Errorf("the stream's latest position is %d, want 0", latest)
			}
			return nil
		})
	})
}

// TestWriteTxRefusesATransactionOnAnotherPool checks that a transaction begun
// on another connection pool is refused with ErrOtherDatabase and writes
// nothing.
func TestWriteTxRefusesATransactionOnAnotherPool(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		e.on(t, host{}).drive(t, func(_ context.Context, reg *core.Registry) error {
			s := product(t, reg)
			ctx := tenantCtx(t, reg, "acme")
			writer := writerOf(t, reg)
			database, err := core.Resolve[db.Database](reg)
			if err != nil {
				t.Errorf("resolving the database: %v", err)
				return errCaseFailed
			}
			other, err := database.Open(t.Context(), e.locate(t))
			if err != nil {
				t.Errorf("opening another pool: %v", err)
				return errCaseFailed
			}
			defer func() { _ = db.Close(other) }()
			err = other.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
				_, writeErr := writer.WriteTx(tx, "user-1", sample(), "key-1")
				return writeErr
			})
			if !errors.Is(err, inboxtx.ErrOtherDatabase) {
				t.Errorf("WriteTx on another pool gave %v, want ErrOtherDatabase", err)
			}
			if n := rowCount(t, s); n != 0 {
				t.Errorf("the table holds %d rows, want none", n)
			}
			if latest := latestChangePosition(t, s); latest != 0 {
				t.Errorf("the stream's latest position is %d, want 0", latest)
			}
			return nil
		})
	})
}

// TestWriteTxRefusesABusWithoutAnOutbox checks that an assembly with a bus and
// no outbox refuses WriteTx with ErrNoOutbox and writes nothing.
func TestWriteTxRefusesABusWithoutAnOutbox(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		e.on(t, host{bus: true}).drive(t, func(_ context.Context, reg *core.Registry) error {
			s := product(t, reg)
			ctx := tenantCtx(t, reg, "acme")
			writer := writerOf(t, reg)
			err := s.handle.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
				_, writeErr := writer.WriteTx(tx, "user-1", sample(), "key-1")
				return writeErr
			})
			if !errors.Is(err, inboxtx.ErrNoOutbox) {
				t.Errorf("WriteTx with a bus and no outbox gave %v, want ErrNoOutbox", err)
			}
			if n := rowCount(t, s); n != 0 {
				t.Errorf("the table holds %d rows, want none", n)
			}
			if latest := latestChangePosition(t, s); latest != 0 {
				t.Errorf("the stream's latest position is %d, want 0", latest)
			}
			return nil
		})
	})
}

// TestWriteTxWithoutABusOrOutboxWritesTheRowWithNoEvent checks that an assembly
// with neither a bus nor an outbox writes the row and its record and stages no
// event.
func TestWriteTxWithoutABusOrOutboxWritesTheRowWithNoEvent(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		e.on(t, host{}).drive(t, func(_ context.Context, reg *core.Registry) error {
			s := product(t, reg)
			ctx := tenantCtx(t, reg, "acme")
			writer := writerOf(t, reg)
			if s.bus != nil || s.outbox != nil {
				t.Errorf("the product resolved bus %v and outbox %v with neither assembled", s.bus, s.outbox)
			}
			var got notification.Message
			err := s.handle.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
				var writeErr error
				got, writeErr = writer.WriteTx(tx, "user-1", sample(), "key-1")
				return writeErr
			})
			if err != nil {
				t.Errorf("committing the transaction: %v", err)
				return errCaseFailed
			}
			if got.ID == "" {
				t.Error("the written message carries no identifier")
			}
			if n := rowCount(t, s); n != 1 {
				t.Errorf("the table holds %d rows, want one", n)
			}
			if entries := changelogEntries(t, s); len(entries) != 1 {
				t.Errorf("the change log holds %d records, want one", len(entries))
			}
			return nil
		})
	})
}

// TestWriteTxRefusesAnEmptyRecipientDedupeKeyOrUnencodableParams checks the
// validation refusal comes before the outbox refusal and writes nothing.
func TestWriteTxRefusesAnEmptyRecipientDedupeKeyOrUnencodableParams(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		e.on(t, host{bus: true}).drive(t, func(_ context.Context, reg *core.Registry) error {
			s := product(t, reg)
			ctx := tenantCtx(t, reg, "acme")
			writer := writerOf(t, reg)
			badParams := sample()
			badParams.Params = map[string]any{"bad": func() {}}

			cases := []struct {
				name      string
				recipient string
				message   notification.Message
				dedupeKey string
			}{
				{"empty recipient", "", sample(), "key-1"},
				{"empty dedupe key", "user-1", sample(), ""},
				{"unencodable params", "user-1", badParams, "key-1"},
			}
			err := s.handle.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
				for _, c := range cases {
					_, writeErr := writer.WriteTx(tx, c.recipient, c.message, c.dedupeKey)
					if !errors.Is(writeErr, notification.ErrInvalidRequest) {
						t.Errorf("WriteTx with %s gave %v, want ErrInvalidRequest", c.name, writeErr)
					}
					if errors.Is(writeErr, inboxtx.ErrNoOutbox) {
						t.Errorf("WriteTx with %s answered ErrNoOutbox before validating", c.name)
					}
				}
				return nil
			})
			if err != nil {
				t.Errorf("committing the empty transaction: %v", err)
			}
			if n := rowCount(t, s); n != 0 {
				t.Errorf("the table holds %d rows, want none", n)
			}
			if latest := latestChangePosition(t, s); latest != 0 {
				t.Errorf("the stream's latest position is %d, want 0", latest)
			}
			return nil
		})
	})
}

// TestWriteTxRefusesAContextWithoutATenant checks that a transaction whose
// context carries no tenant is refused by the tenant filter and writes nothing.
func TestWriteTxRefusesAContextWithoutATenant(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		e.on(t, host{}).drive(t, func(_ context.Context, reg *core.Registry) error {
			s := product(t, reg)
			writer := writerOf(t, reg)
			err := s.handle.WithContext(context.Background()).Transaction(func(tx *gorm.DB) error {
				_, writeErr := writer.WriteTx(tx, "user-1", sample(), "key-1")
				return writeErr
			})
			if !errors.Is(err, tenant.ErrNoTenantInContext) {
				t.Errorf("WriteTx with no tenant gave %v, want ErrNoTenantInContext", err)
			}
			if n := rowCount(t, s); n != 0 {
				t.Errorf("the table holds %d rows, want none", n)
			}
			if latest := latestChangePosition(t, s); latest != 0 {
				t.Errorf("the stream's latest position is %d, want 0", latest)
			}
			return nil
		})
	})
}

// TestWriteTxReturnsAStageFailureWrapped checks that a failure staging the
// created event is returned wrapped with the outbox's sentinel and writes
// nothing further.
func TestWriteTxReturnsAStageFailureWrapped(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		recorder := &recordingOutbox{}
		sink := &sink{}
		e.on(t, host{bus: true, extra: []core.Module{sink.module(), recorder.module()}}).drive(
			t, func(_ context.Context, reg *core.Registry) error {
				s := product(t, reg)
				ctx := tenantCtx(t, reg, "acme")
				writer := writerOf(t, reg)
				recorder.failWith(outbox.ErrOtherDatabase)
				err := s.handle.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
					_, writeErr := writer.WriteTx(tx, "user-1", sample(), "key-1")
					return writeErr
				})
				if !errors.Is(err, outbox.ErrOtherDatabase) {
					t.Errorf("WriteTx with a failing stage gave %v, want a wrapped outbox.ErrOtherDatabase", err)
				}
				if n := rowCount(t, s); n != 0 {
					t.Errorf("the table holds %d rows, want none", n)
				}
				if entries := changelogEntries(t, s); len(entries) != 0 {
					t.Errorf("the change log saw %d records, want none after a failed stage", len(entries))
				}
				if got := len(sink.events()); got != 0 {
					t.Errorf("the bus carries %d created events, want none", got)
				}
				return nil
			})
	})
}
