package manager

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"testing"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/vislake/speed/pkg/sandbox"
	"github.com/vislake/speed/pkg/sandbox/internal/wire"
)

const (
	controlRunningID  = "11111111-1111-7111-8111-111111111111"
	controlTombID     = "22222222-2222-7222-8222-222222222222"
	controlOtherID    = "33333333-3333-7333-8333-333333333333"
	controlUnknownID  = "55555555-5555-7555-8555-555555555555"
	controlSuspendID  = "66666666-6666-7666-8666-666666666666"
	controlFinishedID = "77777777-7777-7777-8777-777777777777"
)

// controlFixture is a manager on a real database with a fake caller and a fake
// refresher, a meter that records to reader, and one running command in a
// running sandbox of tenant acme.
type controlFixture struct {
	commandsTestManager
	caller    *fakeCaller
	refresher *fakeRefresher
	reader    *sdkmetric.ManualReader
	ctx       context.Context
}

func newControlFixture(t *testing.T, e engine) controlFixture {
	t.Helper()
	database := openSandboxDatabase(t, e)
	reader, meter := readerFor(t)
	logs := &bytes.Buffer{}
	m, err := newManager(deps{
		DB:       database.DB(),
		Dialect:  database.Dialect(),
		Runtime:  &fakeRuntime{},
		Tunables: newFakeTunables(),
		Logger:   slog.New(slog.NewJSONHandler(logs, nil)),
		Catalog:  fakeCatalog{},
		Meter:    meter,
	})
	if err != nil {
		t.Fatalf("building the manager: %v", err)
	}
	base := commandsTestManager{m: m, database: database, logs: logs}
	f := controlFixture{
		commandsTestManager: base,
		caller:              &fakeCaller{Reply: controlReply(t, wire.CodeOK)},
		refresher:           &fakeRefresher{},
		reader:              reader,
	}
	m.caller = f.caller
	m.refresher = f.refresher
	f.seedCommand(t, "acme", "sbx-live", rowStateRunning, controlRunningID)
	f.seedCommand(t, "acme", "sbx-susp", rowStateSuspended, controlSuspendID)
	f.seedCommand(t, "acme", "sbx-tomb", rowStateDestroyed, controlTombID)
	f.seedCommand(t, "other", "sbx-other", rowStateRunning, controlOtherID)
	f.seedCommand(t, "acme", "sbx-fin", rowStateRunning, controlFinishedID)
	f.setCommand(t, controlFinishedID, "state", rowCommandFinished)
	f.ctx = database.enter(t, "acme")
	return f
}

func controlReply(t *testing.T, code wire.Code) []frame {
	t.Helper()
	return []frame{headerFrame(t, wire.SimpleResponse{Code: code}), {Kind: byte(wire.KindEnd)}}
}

func (f controlFixture) setCommand(t *testing.T, id, column string, value any) {
	t.Helper()
	err := f.database.session(t).Model(&commandRow{}).Where("id = ?", id).Update(column, value).Error
	if err != nil {
		t.Fatalf("updating command %s: %v", id, err)
	}
}

func (f controlFixture) setTTY(t *testing.T, id string) {
	t.Helper()
	text, err := encodeColumnValue("tty", sandbox.TerminalSize{Rows: 24, Cols: 80})
	if err != nil {
		t.Fatalf("encoding the terminal size: %v", err)
	}
	f.setCommand(t, id, "tty", text)
}

// operationCount returns how many calls of method the instrument counted with
// the given outcome.
func (f controlFixture) operationCount(t *testing.T, method, outcome string) int64 {
	t.Helper()
	sum, ok := collected(t, f.reader, "sandbox.operations").Data.(metricdata.Sum[int64])
	if !ok {
		t.Fatal("sandbox.operations is not an int64 sum")
	}
	var n int64
	for _, dp := range sum.DataPoints {
		op, _ := dp.Attributes.Value(operationAttribute)
		out, _ := dp.Attributes.Value(outcomeAttribute)
		if op.AsString() == method && out.AsString() == outcome {
			n += dp.Value
		}
	}
	return n
}

func (f controlFixture) assertNoCall(t *testing.T) {
	t.Helper()
	if calls := f.caller.callsMade(); len(calls) != 0 {
		t.Errorf("%d supervisor calls, want none", len(calls))
	}
}

// TestCancelFinishedCommandIsNoop checks that cancelling a finished command
// succeeds in a running or a suspended sandbox without calling the
// supervisor or refreshing.
func TestCancelFinishedCommandIsNoop(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newControlFixture(t, e)
		if err := f.m.Cancel(f.ctx, controlFinishedID); err != nil {
			t.Fatalf("running sandbox: %v", err)
		}
		f.seedCommand(t, "acme", "sbx-susp-fin", rowStateSuspended, "88888888-8888-7888-8888-888888888888")
		f.setCommand(t, "88888888-8888-7888-8888-888888888888", "state", rowCommandFinished)
		if err := f.m.Cancel(f.ctx, "88888888-8888-7888-8888-888888888888"); err != nil {
			t.Fatalf("suspended sandbox: %v", err)
		}
		f.assertNoCall(t)
		if n := len(f.refresher.refreshCalls.all()); n != 0 {
			t.Errorf("%d refresh calls, want none", n)
		}
	})
}

// TestCancelRunningCommand checks that cancelling a running command sends
// one cancel request to the supervisor and then refreshes the command, and
// that a call error is returned unchanged without a refresh.
func TestCancelRunningCommand(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newControlFixture(t, e)
		f.refresher.refreshFn = func(context.Context, sandboxRow, []commandRow) ([]commandRow, error) {
			return nil, errors.New("status failed")
		}
		if err := f.m.Cancel(f.ctx, controlRunningID); err != nil {
			t.Fatalf("Cancel: %v", err)
		}
		calls := f.caller.callsMade()
		if len(calls) != 1 || calls[0].Call.Sub != "cancel" || calls[0].Call.CommandID != controlRunningID {
			t.Fatalf("calls = %+v, want one cancel of the command", calls)
		}
		if calls[0].Sandbox.ID != "sbx-live" || calls[0].Sandbox.Env != "" {
			t.Errorf("call sandbox = %q with env %q, want sbx-live without env", calls[0].Sandbox.ID, calls[0].Sandbox.Env)
		}
		want := encodedHeader(t, wire.CancelRequest{})
		if !bytes.Equal(calls[0].Sent, want) {
			t.Errorf("sent %q, want %q", calls[0].Sent, want)
		}
		refreshes := f.refresher.refreshCalls.all()
		if len(refreshes) != 1 || len(refreshes[0].Running) != 1 || refreshes[0].Running[0].ID != controlRunningID {
			t.Fatalf("refreshes = %+v, want one for the command", refreshes)
		}
		if n := f.operationCount(t, "Cancel", "ok"); n != 1 {
			t.Errorf("Cancel ok operations = %d, want 1", n)
		}

		boom := errors.New("backend down")
		f.caller.callFn = func(context.Context, sandboxRow, supervisorCall) error { return boom }
		if err := f.m.Cancel(f.ctx, controlRunningID); !errors.Is(err, boom) {
			t.Errorf("call error: got %v, want it returned unchanged", err)
		}
		if n := len(f.refresher.refreshCalls.all()); n != 1 {
			t.Errorf("%d refresh calls after a failed cancel, want still 1", n)
		}
	})
}

func encodedHeader(t *testing.T, m wire.Message) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := headerOnlySend(m)(t.Context(), &buf); err != nil {
		t.Fatalf("encoding the request: %v", err)
	}
	return buf.Bytes()
}

// TestCancelRequiresRunningSandbox checks that cancelling a command whose
// sandbox is suspended fails with a state conflict.
func TestCancelRequiresRunningSandbox(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newControlFixture(t, e)
		if err := f.m.Cancel(f.ctx, controlSuspendID); !errors.Is(err, sandbox.ErrStateConflict) {
			t.Errorf("err = %v, want ErrStateConflict", err)
		}
		f.assertNoCall(t)
		if n := f.operationCount(t, "Cancel", "ErrStateConflict"); n != 1 {
			t.Errorf("Cancel conflict operations = %d, want 1", n)
		}
	})
}

// TestCancelHidesInvisible checks that cancelling an unknown command, one of
// another tenant or one in a destroyed sandbox answers command not found.
func TestCancelHidesInvisible(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newControlFixture(t, e)
		for _, id := range []string{controlUnknownID, controlOtherID, controlTombID} {
			if err := f.m.Cancel(f.ctx, id); !errors.Is(err, sandbox.ErrCommandNotFound) {
				t.Errorf("%s: err = %v, want ErrCommandNotFound", id, err)
			}
		}
		f.assertNoCall(t)
		if n := f.operationCount(t, "Cancel", "ErrCommandNotFound"); n != 3 {
			t.Errorf("Cancel not-found operations = %d, want 3", n)
		}
	})
}

// TestResizeChecksBeforeCalling checks that Resize rejects a zero-sized
// terminal as invalid and a command without a terminal, a finished one or a
// suspended sandbox's as a conflict, without calling the supervisor.
func TestResizeChecksBeforeCalling(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newControlFixture(t, e)
		size := sandbox.TerminalSize{Rows: 24, Cols: 80}
		f.setTTY(t, controlFinishedID)
		f.setTTY(t, controlSuspendID)
		cases := []struct {
			name string
			id   string
			size sandbox.TerminalSize
			want error
		}{
			{"zero rows", controlRunningID, sandbox.TerminalSize{Cols: 80}, sandbox.ErrInvalidRequest},
			{"zero cols", controlRunningID, sandbox.TerminalSize{Rows: 24}, sandbox.ErrInvalidRequest},
			{"zero size of an unknown command", controlUnknownID, sandbox.TerminalSize{}, sandbox.ErrInvalidRequest},
			{"no terminal", controlRunningID, size, sandbox.ErrStateConflict},
			{"finished", controlFinishedID, size, sandbox.ErrStateConflict},
			{"suspended sandbox", controlSuspendID, size, sandbox.ErrStateConflict},
		}
		for _, c := range cases {
			if err := f.m.Resize(f.ctx, c.id, c.size); !errors.Is(err, c.want) {
				t.Errorf("%s: err = %v, want %v", c.name, err, c.want)
			}
		}
		f.assertNoCall(t)
	})
}

// TestResizeSendsSize checks that Resize sends the terminal size to the
// supervisor without refreshing, and maps the supervisor's reply codes to
// their errors.
func TestResizeSendsSize(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newControlFixture(t, e)
		f.setTTY(t, controlRunningID)
		size := sandbox.TerminalSize{Rows: 40, Cols: 132}
		if err := f.m.Resize(f.ctx, controlRunningID, size); err != nil {
			t.Fatalf("Resize: %v", err)
		}
		calls := f.caller.callsMade()
		if len(calls) != 1 || calls[0].Call.Sub != "resize" || calls[0].Call.CommandID != controlRunningID {
			t.Fatalf("calls = %+v, want one resize of the command", calls)
		}
		want := encodedHeader(t, wire.ResizeRequest{TTY: wire.TTYSize{Rows: 40, Cols: 132}})
		if !bytes.Equal(calls[0].Sent, want) {
			t.Errorf("sent %q, want %q", calls[0].Sent, want)
		}
		if n := len(f.refresher.refreshCalls.all()); n != 0 {
			t.Errorf("%d refresh calls, want none", n)
		}

		codes := map[wire.Code]error{
			wire.CodeNoTTY:    sandbox.ErrStateConflict,
			wire.CodeFinished: sandbox.ErrStateConflict,
			wire.CodeInvalid:  sandbox.ErrInvalidRequest,
			wire.CodeNotFound: sandbox.ErrRuntimeUnavailable,
			wire.CodeTooLarge: sandbox.ErrRuntimeUnavailable,
		}
		for code, want := range codes {
			f.caller.Reply = controlReply(t, code)
			if err := f.m.Resize(f.ctx, controlRunningID, size); !errors.Is(err, want) {
				t.Errorf("code %s: err = %v, want %v", code, err, want)
			}
		}
	})
}

// TestResizeHidesInvisible checks that Resize of an unknown command, one of
// another tenant or one in a destroyed sandbox answers command not found.
func TestResizeHidesInvisible(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newControlFixture(t, e)
		size := sandbox.TerminalSize{Rows: 24, Cols: 80}
		for _, id := range []string{controlUnknownID, controlOtherID, controlTombID} {
			if err := f.m.Resize(f.ctx, id, size); !errors.Is(err, sandbox.ErrCommandNotFound) {
				t.Errorf("%s: err = %v, want ErrCommandNotFound", id, err)
			}
		}
		f.assertNoCall(t)
		if n := f.operationCount(t, "Resize", "ErrCommandNotFound"); n != 3 {
			t.Errorf("Resize not-found operations = %d, want 3", n)
		}
	})
}

// TestDiscardOutput checks that DiscardOutput sends a discard request to the
// supervisor for a running or a finished command, and can be repeated.
func TestDiscardOutput(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newControlFixture(t, e)
		for _, id := range []string{controlRunningID, controlFinishedID, controlRunningID} {
			if err := f.m.DiscardOutput(f.ctx, id); err != nil {
				t.Fatalf("DiscardOutput %s: %v", id, err)
			}
		}
		calls := f.caller.callsMade()
		if len(calls) != 3 {
			t.Fatalf("%d calls, want 3", len(calls))
		}
		want := encodedHeader(t, wire.DiscardRequest{})
		for i, id := range []string{controlRunningID, controlFinishedID, controlRunningID} {
			if calls[i].Call.Sub != "discard" || calls[i].Call.CommandID != id || !bytes.Equal(calls[i].Sent, want) {
				t.Errorf("call %d = %+v sent %q, want discard of %s", i, calls[i].Call, calls[i].Sent, id)
			}
		}
		if n := f.operationCount(t, "DiscardOutput", "ok"); n != 3 {
			t.Errorf("DiscardOutput ok operations = %d, want 3", n)
		}
	})
}

// TestDiscardOutputRequiresRunningSandbox checks that DiscardOutput fails
// with a state conflict when the sandbox is suspended, without calling the
// supervisor.
func TestDiscardOutputRequiresRunningSandbox(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newControlFixture(t, e)
		if err := f.m.DiscardOutput(f.ctx, controlSuspendID); !errors.Is(err, sandbox.ErrStateConflict) {
			t.Errorf("err = %v, want ErrStateConflict", err)
		}
		f.assertNoCall(t)
	})
}

// TestDiscardOutputHidesInvisible checks that DiscardOutput of an unknown
// command, one of another tenant or one in a destroyed sandbox answers
// command not found.
func TestDiscardOutputHidesInvisible(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newControlFixture(t, e)
		for _, id := range []string{controlUnknownID, controlOtherID, controlTombID} {
			if err := f.m.DiscardOutput(f.ctx, id); !errors.Is(err, sandbox.ErrCommandNotFound) {
				t.Errorf("%s: err = %v, want ErrCommandNotFound", id, err)
			}
		}
		f.assertNoCall(t)
		if n := f.operationCount(t, "DiscardOutput", "ErrCommandNotFound"); n != 3 {
			t.Errorf("DiscardOutput not-found operations = %d, want 3", n)
		}
	})
}
