package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"testing"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/event"
)

// failureBus is an event.Bus that records what is published; publishFn
// answers instead of nil when it is set.
type failureBus struct {
	publishFn func(ctx context.Context, evt event.Event) error
	published fakeCalls[event.Event]
}

func (b *failureBus) Publish(ctx context.Context, evt event.Event) error {
	b.published.record(evt)
	if b.publishFn != nil {
		return b.publishFn(ctx, evt)
	}
	return nil
}

func (*failureBus) Subscribe(string, string, event.Handler) {}

// paths returns the Path of each failure published, in order.
func (b *failureBus) paths(t *testing.T) []string {
	t.Helper()
	var out []string
	for _, evt := range b.published.all() {
		out = append(out, decodeFailure(t, evt).Path)
	}
	return out
}

func decodeFailure(t *testing.T, evt event.Event) DeliveryFailed {
	t.Helper()
	var failure DeliveryFailed
	if err := event.DecodePayload(evt.Payload, &failure); err != nil {
		t.Fatalf("decoding the payload of %s: %v", evt.Type, err)
	}
	return failure
}

// failureOutboxTable is where a failureOutbox stages its events.
const failureOutboxTable = "credential_delivery_failure_outbox"

// failureOutbox is an outbox.Outbox that stages each event as a row of
// failureOutboxTable in the transaction it is given, so the row is there once
// that transaction commits and gone when it rolls back. It answers stageErr
// after writing the row, and records whether each tx was in a transaction.
type failureOutbox struct {
	stageErr error
	inTx     fakeCalls[bool]
}

func (o *failureOutbox) Stage(tx *gorm.DB, evt event.Event) error {
	_, inTx := tx.Statement.ConnPool.(gorm.TxCommitter)
	o.inTx.record(inTx)
	var failure DeliveryFailed
	if err := event.DecodePayload(evt.Payload, &failure); err != nil {
		return err
	}
	if err := tx.Exec(`INSERT INTO `+failureOutboxTable+` (event_type, tenant_id, path) VALUES (?, ?, ?)`,
		evt.Type, evt.TenantID, failure.Path).Error; err != nil {
		return err
	}
	return o.stageErr
}

// stagedFailures returns the rows of failureOutboxTable as type, tenant and
// path.
func (f *convergeFixture) stagedFailures(t *testing.T) [][3]string {
	t.Helper()
	var rows []struct{ EventType, TenantID, Path string }
	if err := f.td.database.session(t).Raw(`SELECT event_type, tenant_id, path FROM ` + failureOutboxTable).
		Scan(&rows).Error; err != nil {
		t.Fatalf("reading the staged events: %v", err)
	}
	out := make([][3]string, 0, len(rows))
	for _, r := range rows {
		out = append(out, [3]string{r.EventType, r.TenantID, r.Path})
	}
	return out
}

// newOutboxFixture is a convergence fixture whose assembly has a failureOutbox,
// with its table created, and a failureBus.
func newOutboxFixture(t *testing.T, e engine) (*convergeFixture, *failureOutbox, *failureBus) {
	t.Helper()
	box, bus := &failureOutbox{}, &failureBus{}
	f := newConvergeFixture(t, e, withOutbox(box), withBus(bus))
	if err := f.td.database.session(t).Exec(`CREATE TABLE ` + failureOutboxTable +
		` (event_type VARCHAR(100) NOT NULL, tenant_id VARCHAR(100) NOT NULL, path VARCHAR(200) NOT NULL)`).Error; err != nil {
		t.Fatalf("creating %s: %v", failureOutboxTable, err)
	}
	return f, box, bus
}

// errDiskFull is the failure the failure cases make WriteFile answer.
var errDiskFull = errors.New("disk full")

// TestFailedEventOnce checks that a row failing twice is reported once.
func TestFailedEventOnce(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		bus := &failureBus{}
		f := newConvergeFixture(t, e, withBus(bus))
		f.tokenValue("t")
		f.seedPlan(t, filesPlan("/f"), nil, nil)
		f.failWrites(errDiskFull, "/f")
		f.td.expectLogs(t, writeFailedLog("/f", errDiskFull, "WriteFile of /f answers disk full"))
		for range 2 {
			if err := f.converge(true); !errors.Is(err, errDiskFull) {
				t.Fatalf("converge = %v, want the write failure", err)
			}
		}
		if n := f.td.carrier.writeFileCalls.count(); n != 2 {
			t.Errorf("WriteFile was called %d times, want twice", n)
		}
		if got := bus.paths(t); !slices.Equal(got, []string{"/f"}) {
			t.Errorf("failure events = %v, want one for /f", got)
		}
		if row := f.fileRow(t, "/f"); !row.FailureNotified {
			t.Errorf("row = %+v, want the failure marked reported", row)
		}
	})
}

// TestFailedEventAfterDeliveryReportsAgain checks that a delivery clears the
// report, so that the next failure is reported again. A delivered conf row
// deferred because the channel failed is reported once; the convergence after
// the channel is back clears its reason and its report mark and records the
// environment converged, and the next failure of the channel is reported
// again.
func TestFailedEventAfterDeliveryReportsAgain(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		t.Run("file row", func(t *testing.T) {
			bus := &failureBus{}
			f := newConvergeFixture(t, e, withBus(bus))
			f.tokenValue("t")
			f.seedPlan(t, filesPlan("/f"), nil, nil)
			f.failWrites(errDiskFull, "/f")
			f.td.expectLogs(t, writeFailedLog("/f", errDiskFull, "WriteFile of /f answers disk full"))
			if err := f.converge(true); !errors.Is(err, errDiskFull) {
				t.Fatalf("converge = %v, want the write failure", err)
			}
			f.td.carrier.writeFileFn = nil
			if err := f.converge(true); err != nil {
				t.Fatalf("converge = %v", err)
			}
			if row := f.fileRow(t, "/f"); row.FailureNotified || row.Reason != "" {
				t.Errorf("row = %+v, want the report cleared by the delivery", row)
			}
			f.failWrites(errDiskFull, "/f")
			f.setPlan(t, map[string]any{"rewrite": true})
			if err := f.converge(true); !errors.Is(err, errDiskFull) {
				t.Fatalf("converge = %v, want the write failure", err)
			}
			if got := bus.paths(t); !slices.Equal(got, []string{"/f", "/f"}) {
				t.Errorf("failure events = %v, want two for /f", got)
			}
		})
		t.Run("deferred conf row", func(t *testing.T) {
			bus := &failureBus{}
			f := newHelperFixture(t, e, withBus(bus))
			f.tokenValue("t")
			plan := helperPlan(helperTargetOf(protocolGit, helperPath, "gh"))
			f.seedFinish(t, plan, nil)
			for key, want := range f.desiredHelperRows(t, plan, map[string]credential.UseState{"gh": tokenState("t", 1)}) {
				f.seedRow(t, key.class, key.path, want.digest, want.digest, false)
			}
			conf := func() deliveryRow { return f.rows(t, tablesTestTenant, convergeEnv)[rowKey{classConf, confPath}] }
			channelDown := func(context.Context, string) ([]byte, error) { return nil, errDiskFull }
			f.td.expectLogs(t, writeFailedLog(confPath, errNoChannel, "HelperChannel answers disk full, which defers the conf row"))

			f.td.carrier.helperChannelFn = channelDown
			if err := f.converge(true); !errors.Is(err, errNoChannel) {
				t.Fatalf("converge with the channel down = %v, want the channel failure", err)
			}
			if row := conf(); row.Reason != reasonWriteFailed || !row.FailureNotified {
				t.Errorf("conf row with the channel down = %+v, want reason write-failed, reported", row)
			}
			if n := bus.published.count(); n != 1 {
				t.Errorf("%d failure events with the channel down, want 1", n)
			}

			f.td.carrier.helperChannelFn = nil
			if err := f.converge(true); err != nil {
				t.Fatalf("converge with the channel back = %v", err)
			}
			if row := conf(); row.Reason != "" || row.FailureNotified {
				t.Errorf("conf row with the channel back = %+v, want no reason and the report cleared", row)
			}
			f.expectFinished(t)

			f.td.uses.setSequence(finishSequence + 1)
			f.td.carrier.helperChannelFn = channelDown
			if err := f.converge(true); !errors.Is(err, errNoChannel) {
				t.Fatalf("converge with the channel down again = %v, want the channel failure", err)
			}
			if n := bus.published.count(); n != 2 {
				t.Errorf("%d failure events after the channel failed again, want 2", n)
			}
		})
	})
}

// TestFailedEventStagedInTransaction checks that with an outbox the failure is
// staged in the transaction that records it, instead of being published, and
// that it is not left behind when that transaction rolls back.
func TestFailedEventStagedInTransaction(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		t.Run("committed", func(t *testing.T) {
			f, box, bus := newOutboxFixture(t, e)
			f.tokenValue("t")
			f.seedPlan(t, filesPlan("/f"), nil, nil)
			f.failWrites(errDiskFull, "/f")
			f.td.expectLogs(t, writeFailedLog("/f", errDiskFull, "WriteFile of /f answers disk full"))
			if err := f.converge(true); !errors.Is(err, errDiskFull) {
				t.Fatalf("converge = %v, want the write failure", err)
			}
			if got := box.inTx.all(); !slices.Equal(got, []bool{true}) {
				t.Errorf("Stage was handed a transaction: %v, want one call inside one", got)
			}
			want := [3]string{EventDeliveryFailed, string(tablesTestTenant), "/f"}
			if got := f.stagedFailures(t); len(got) != 1 || got[0] != want {
				t.Errorf("staged events = %v, want %v", got, want)
			}
			if n := bus.published.count(); n != 0 {
				t.Errorf("%d events were published on the bus, want none beside the outbox", n)
			}
			if row := f.fileRow(t, "/f"); !row.FailureNotified || row.Reason != reasonWriteFailed {
				t.Errorf("row = %+v, want the failure recorded and reported", row)
			}
		})
		t.Run("rolled back", func(t *testing.T) {
			f, box, _ := newOutboxFixture(t, e)
			box.stageErr = errors.New("outbox full")
			f.tokenValue("t")
			f.seedPlan(t, filesPlan("/f"), nil, nil)
			f.failWrites(errDiskFull, "/f")
			f.td.expectLogs(t, writeFailedLog("/f", errDiskFull, "WriteFile of /f answers disk full"))
			if err := f.converge(true); !errors.Is(err, box.stageErr) {
				t.Fatalf("converge = %v, want the staging failure", err)
			}
			if got := f.stagedFailures(t); len(got) != 0 {
				t.Errorf("staged events = %v, want none after the rollback", got)
			}
			if row := f.fileRow(t, "/f"); row.FailureNotified || row.Reason != "" {
				t.Errorf("row = %+v, want the failure not recorded", row)
			}
		})
	})
}

// TestFailedEventPublishedWithoutOutbox checks that without an outbox the
// failure is published on the bus after the transaction that records it
// commits, with the tenant and the payload, and that a publication that fails
// is only logged. The failure of a conf row, written or deferred for want of a
// channel, names the path of its helper item.
func TestFailedEventPublishedWithoutOutbox(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		t.Run("published", func(t *testing.T) {
			bus := &failureBus{}
			f := newConvergeFixture(t, e, withBus(bus))
			var committed []bool
			bus.publishFn = func(context.Context, event.Event) error {
				committed = append(committed, f.fileRow(t, "/f").FailureNotified)
				return nil
			}
			f.tokenValue("t")
			f.seedPlan(t, filesPlan("/f"), nil, nil)
			f.failWrites(errDiskFull, "/f")
			f.td.expectLogs(t, writeFailedLog("/f", errDiskFull, "WriteFile of /f answers disk full"))
			if err := f.converge(true); !errors.Is(err, errDiskFull) {
				t.Fatalf("converge = %v, want the write failure", err)
			}
			if !slices.Equal(committed, []bool{true}) {
				t.Errorf("the failure was committed when published: %v, want [true]", committed)
			}
			events := bus.published.all()
			if len(events) != 1 || events[0].Type != EventDeliveryFailed || events[0].TenantID != string(tablesTestTenant) {
				t.Fatalf("events = %+v, want one %s of tenant %s", events, EventDeliveryFailed, tablesTestTenant)
			}
			want := DeliveryFailed{Kind: convergeEnv.Kind, EnvironmentID: convergeEnv.ID, Path: "/f"}
			if got := decodeFailure(t, events[0]); got != want {
				t.Errorf("payload = %+v, want %+v", got, want)
			}
		})
		t.Run("publication fails", func(t *testing.T) {
			logs := &leaseLog{}
			bus := &failureBus{publishFn: func(context.Context, event.Event) error { return event.ErrClosed }}
			f := newConvergeFixture(t, e, withBus(bus), withLogger(slog.New(slog.NewJSONHandler(logs, nil))))
			f.tokenValue("t")
			f.seedPlan(t, filesPlan("/f"), nil, nil)
			f.failWrites(errDiskFull, "/f")
			err := f.converge(true)
			if !errors.Is(err, errDiskFull) || errors.Is(err, event.ErrClosed) {
				t.Fatalf("converge = %v, want only the write failure", err)
			}
			record := logRecord(t, logs, "credential.delivery: the delivery failure could not be published")
			want := map[string]string{"level": "WARN", "kind": convergeEnv.Kind, "environment_id": convergeEnv.ID, "path": "/f"}
			for key, value := range want {
				if record[key] != value {
					t.Errorf("log field %s = %v, want %q", key, record[key], value)
				}
			}
			if cause, _ := record["cause"].(string); !strings.Contains(cause, event.ErrClosed.Error()) {
				t.Errorf("log field cause = %v, want the publication's error", record["cause"])
			}
			if row := f.fileRow(t, "/f"); !row.FailureNotified {
				t.Errorf("row = %+v, want the failure recorded", row)
			}
		})
		t.Run("conf row write fails", func(t *testing.T) {
			bus := &failureBus{}
			f := newHelperFixture(t, e, withBus(bus))
			f.tokenValue("t")
			f.seedPlan(t, helperPlan(helperTargetOf(protocolGit, helperPath, "gh")), nil, nil)
			f.failWrites(errDiskFull, confPath)
			f.td.expectLogs(t, writeFailedLog(confPath, errDiskFull, "WriteFile of the conf file answers disk full"))
			if err := f.converge(true); !errors.Is(err, errDiskFull) {
				t.Fatalf("converge = %v, want the write failure", err)
			}
			if got := bus.paths(t); !slices.Equal(got, []string{helperPath}) {
				t.Errorf("failure events = %v, want one for the helper item's path %s", got, helperPath)
			}
		})
		t.Run("conf row channel unusable", func(t *testing.T) {
			bus := &failureBus{}
			f := newHelperFixture(t, e, withBus(bus))
			f.tokenValue("t")
			f.seedPlan(t, helperPlan(helperTargetOf(protocolGit, helperPath, "gh")), nil, nil)
			f.td.carrier.helperChannelFn = func(context.Context, string) ([]byte, error) { return nil, errDiskFull }
			f.td.expectLogs(t, writeFailedLog(confPath, errNoChannel, "HelperChannel answers disk full, which defers the conf row"))
			if err := f.converge(true); !errors.Is(err, errNoChannel) {
				t.Fatalf("converge = %v, want the channel failure", err)
			}
			if got := bus.paths(t); !slices.Equal(got, []string{helperPath}) {
				t.Errorf("failure events = %v, want one for the helper item's path %s", got, helperPath)
			}
		})
	})
}

// TestFailedEventWithoutBusOrOutbox checks that an assembly without a bus or an
// outbox still records the failure and answers nothing but the failure.
func TestFailedEventWithoutBusOrOutbox(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newConvergeFixture(t, e)
		f.tokenValue("t")
		f.seedPlan(t, filesPlan("/f"), nil, nil)
		f.failWrites(errDiskFull, "/f")
		f.td.expectLogs(t, writeFailedLog("/f", errDiskFull, "WriteFile of /f answers disk full"))
		if err := f.converge(true); !errors.Is(err, errDiskFull) {
			t.Fatalf("converge = %v, want the write failure", err)
		}
		if row := f.fileRow(t, "/f"); row.Reason != reasonWriteFailed || !row.FailureNotified {
			t.Errorf("row = %+v, want the failure recorded", row)
		}
	})
}

// TestDeliveryMetricsRecorded checks that each carrier call of step 5 counts
// once under its carrier, form and outcome.
func TestDeliveryMetricsRecorded(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		reader, meter := readerFor(t)
		f := newHelperFixture(t, e, withMeter(meter))
		f.tokenValue("t")
		plan := filesPlan("/bad", "/new")
		plan.Items = append(plan.Items, Item{Helper: new(helperTargetOf(protocolGit, helperPath, "gh"))})
		f.seedPlan(t, plan, nil, nil)
		f.seedRow(t, classFile, "/gone", "x", "x", false)
		f.failWrites(errDiskFull, "/bad")
		f.td.expectLogs(t, writeFailedLog("/bad", errDiskFull, "WriteFile of /bad answers disk full"))
		if err := f.converge(true); !errors.Is(err, errDiskFull) {
			t.Fatalf("converge = %v, want the write failure", err)
		}
		got := map[[3]string]int64{}
		for _, p := range sumPoints(t, collected(t, reader, deliveriesInstrument)) {
			labels := labelsOf(p.Attributes)
			got[[3]string{labels[carrierAttribute], labels[formAttribute], labels[outcomeAttribute]}] += p.Value
		}
		want := map[[3]string]int64{
			{fakeCarrierKind, "file", outcomeWritten}:   1,
			{fakeCarrierKind, "file", outcomeRemoved}:   1,
			{fakeCarrierKind, "file", outcomeFailed}:    1,
			{fakeCarrierKind, "helper", outcomeWritten}: 2,
		}
		if !maps.Equal(got, want) {
			t.Errorf("credential.deliveries = %v, want %v", got, want)
		}
	})
}

// logRecord returns the one JSON record of logs whose message is msg.
func logRecord(t *testing.T, logs *leaseLog, msg string) map[string]any {
	t.Helper()
	var found []map[string]any
	for _, line := range logs.lines() {
		var record map[string]any
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatalf("the log line %q is not JSON: %v", line, err)
		}
		if record["msg"] == msg {
			found = append(found, record)
		}
	}
	if len(found) != 1 {
		t.Fatalf("the log holds %d records %q, want one", len(found), msg)
	}
	return found[0]
}

// expectLogFields fails the case unless record carries exactly the standard
// keys and fields, with want's values.
func expectLogFields(t *testing.T, record map[string]any, want map[string]string) {
	t.Helper()
	keys := slices.Sorted(maps.Keys(record))
	wantKeys := append([]string{"level", "msg", "time"}, slices.Collect(maps.Keys(want))...)
	wantKeys = slices.Compact(slices.Sorted(slices.Values(wantKeys)))
	if !slices.Equal(keys, wantKeys) {
		t.Errorf("log fields = %v, want %v", keys, wantKeys)
	}
	for key, value := range want {
		if got, _ := record[key].(string); got != value {
			t.Errorf("log field %s = %v, want %q", key, record[key], value)
		}
	}
}

// TestConvergeLogFields checks the line written for a delivery that cannot be
// written, a Warn with kind, environment_id, path and cause, and the line for
// an environment that no longer exists, an Info with kind and environment_id;
// neither carries the value.
func TestConvergeLogFields(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		t.Run("write failure", func(t *testing.T) {
			logs := &leaseLog{}
			f := newConvergeFixture(t, e, withLogger(slog.New(slog.NewJSONHandler(logs, nil))))
			f.tokenValue("s3cr3t-token")
			f.seedPlan(t, filesPlan("/f"), nil, nil)
			f.failWrites(errDiskFull, "/f")
			if err := f.converge(true); !errors.Is(err, errDiskFull) {
				t.Fatalf("converge = %v, want the write failure", err)
			}
			record := logRecord(t, logs, "credential.delivery: a delivery could not be written into the environment")
			expectLogFields(t, record, map[string]string{
				"level": "WARN", "kind": convergeEnv.Kind, "environment_id": convergeEnv.ID, "path": "/f",
				"cause": errDiskFull.Error(),
			})
			for _, line := range logs.lines() {
				if strings.Contains(line, "s3cr3t-token") {
					t.Errorf("the log line %q carries the value", line)
				}
			}
		})
		t.Run("environment gone", func(t *testing.T) {
			logs := &leaseLog{}
			f := newConvergeFixture(t, e, withLogger(slog.New(slog.NewJSONHandler(logs, nil))))
			f.tokenValue("t")
			f.seedPlan(t, filesPlan("/f"), nil, nil)
			f.failWrites(ErrGone, "/f")
			if err := f.converge(true); err != nil {
				t.Fatalf("converge = %v", err)
			}
			record := logRecord(t, logs, "credential.delivery: the environment no longer exists")
			expectLogFields(t, record, map[string]string{
				"level": "INFO", "kind": convergeEnv.Kind, "environment_id": convergeEnv.ID,
			})
		})
	})
}
