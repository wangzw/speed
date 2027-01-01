package manager

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/vislake/speed/pkg/clock/clocktest"
	"github.com/vislake/speed/pkg/sandbox"
	"github.com/vislake/speed/pkg/sandbox/internal/wire"
	"github.com/vislake/speed/pkg/tenant"
)

const runSandboxID = "sbx-1"

// runFirstWriteProbe is a writer that runs onFirst before it takes the first
// write.
type runFirstWriteProbe struct {
	buf     bytes.Buffer
	onFirst func()
	wrote   bool
}

func (p *runFirstWriteProbe) Write(b []byte) (int, error) {
	if !p.wrote {
		p.wrote = true
		p.onFirst()
	}
	return p.buf.Write(b)
}

// runHarness is a manager on a real database with a scripted supervisor caller
// and a logger that writes JSON lines to logs.
type runHarness struct {
	m        *manager
	database sandboxDatabase
	logs     *bytes.Buffer
	caller   *fakeCaller
	tunables *fakeTunables
	reader   *sdkmetric.ManualReader
}

func newRunHarness(t *testing.T, e engine) runHarness {
	t.Helper()
	database := openSandboxDatabase(t, e)
	reader, meter := readerFor(t)
	logs := &bytes.Buffer{}
	tunables := newFakeTunables()
	m, err := newManager(deps{
		DB:       database.DB(),
		Dialect:  database.Dialect(),
		Runtime:  &fakeRuntime{},
		Tunables: tunables,
		Logger:   slog.New(slog.NewJSONHandler(logs, nil)),
		Meter:    meter,
		Catalog:  fakeCatalog{},
		// The clock is far from the present, so a timestamp the database
		// writes cannot be mistaken for one read from the manager's clock.
		Clock: clocktest.New(testEpoch),
	})
	if err != nil {
		t.Fatalf("building the manager: %v", err)
	}
	caller := &fakeCaller{Reply: runReply(t, wire.CodeOK)}
	m.caller = caller
	return runHarness{m: m, database: database, logs: logs, caller: caller, tunables: tunables, reader: reader}
}

func runReply(t *testing.T, code wire.Code) []frame {
	t.Helper()
	return []frame{headerFrame(t, wire.RunResponse{Code: code}), {Kind: byte(wire.KindEnd)}}
}

// seedSandbox inserts a sandbox of the tenant in the state, at generation 7.
func (h runHarness) seedSandbox(t *testing.T, tenantID, id, state string) {
	t.Helper()
	sb := tablesSandboxRow(t, id, tablesDeclaration())
	sb.TenantID = tenant.ID(tenantID)
	sb.IdempotencyKey = nil
	sb.State = state
	sb.Generation = 7
	if err := h.database.session(t).Create(&sb).Error; err != nil {
		t.Fatalf("seeding sandbox %s: %v", id, err)
	}
}

func (h runHarness) commands(t *testing.T, sandboxID string) []commandRow {
	t.Helper()
	var rows []commandRow
	err := h.database.session(t).Where("sandbox_id = ?", sandboxID).Order("id").Find(&rows).Error
	if err != nil {
		t.Fatalf("reading the commands of %s: %v", sandboxID, err)
	}
	return rows
}

func (h runHarness) setAttemptedAt(t *testing.T, commandID string, at int64) {
	t.Helper()
	err := h.database.session(t).Exec(`UPDATE `+commandsTable+` SET attempted_at = ? WHERE id = ?`, at, commandID).Error
	if err != nil {
		t.Fatalf("setting attempted_at: %v", err)
	}
}

func (h runHarness) attemptedAt(t *testing.T, commandID string) int64 {
	t.Helper()
	var row commandRow
	if err := h.database.session(t).Where("id = ?", commandID).Take(&row).Error; err != nil {
		t.Fatalf("reading command %s: %v", commandID, err)
	}
	return row.AttemptedAt
}

// operationCount returns how many Run calls ended with the outcome.
func (h runHarness) operationCount(t *testing.T, outcome string) int64 {
	t.Helper()
	sum, ok := collected(t, h.reader, "sandbox.operations").Data.(metricdata.Sum[int64])
	if !ok {
		t.Fatal("sandbox.operations is not an int64 sum")
	}
	var n int64
	for _, p := range sum.DataPoints {
		op, _ := p.Attributes.Value("operation")
		got, _ := p.Attributes.Value("outcome")
		if op.AsString() == "Run" && got.AsString() == outcome {
			n += p.Value
		}
	}
	return n
}

// runRequestSent decodes the frames a call's Send wrote: the run header and the
// end frame.
func runRequestSent(t *testing.T, sent []byte) wire.RunRequest {
	t.Helper()
	r := bytes.NewReader(sent)
	head, err := wire.ReadFrame(r, wire.MaxHeaderPayload)
	if err != nil || head.Kind != wire.KindHeader {
		t.Fatalf("first frame = %+v, %v; want a header", head, err)
	}
	var req wire.RunRequest
	if err = wire.DecodeMessage(head.Payload, &req); err != nil {
		t.Fatalf("decoding the run header: %v", err)
	}
	end, err := wire.ReadFrame(r, wire.MaxHeaderPayload)
	if err != nil || end.Kind != wire.KindEnd || r.Len() != 0 {
		t.Fatalf("second frame = %+v, %v with %d bytes left; want the end frame last", end, err, r.Len())
	}
	return req
}

// TestRunValidatesSpec checks that Run refuses a malformed command spec as an
// invalid request before any row is written or the supervisor is called.
func TestRunValidatesSpec(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		h := newRunHarness(t, e)
		h.seedSandbox(t, "acme", runSandboxID, rowStateRunning)
		ctx := h.database.enter(t, "acme")
		cases := map[string]sandbox.CommandSpec{
			"empty argv":             {},
			"zero rows":              {Argv: []string{"true"}, TTY: &sandbox.TerminalSize{Cols: 80}},
			"zero cols":              {Argv: []string{"true"}, TTY: &sandbox.TerminalSize{Rows: 24}},
			"negative":               {Argv: []string{"true"}, Timeout: -time.Second},
			"negative, no limit":     {Argv: []string{"true"}, Timeout: -time.Second, NoTimeout: true},
			"no limit and a timeout": {Argv: []string{"true"}, Timeout: time.Second, NoTimeout: true},
			"relative dir":           {Argv: []string{"true"}, Dir: "work"},
			"empty env name":         {Argv: []string{"true"}, Env: map[string]string{"": "x"}},
			"env name with =":        {Argv: []string{"true"}, Env: map[string]string{"A=B": "x"}},
			"empty program":          {Argv: []string{""}},
			"NUL in argv":            {Argv: []string{"true", "a\x00b"}},
			"NUL in dir":             {Argv: []string{"true"}, Dir: "/a\x00b"},
			"NUL in env":             {Argv: []string{"true"}, Env: map[string]string{"A": "a\x00b"}},
		}
		for name, spec := range cases {
			t.Run(name, func(t *testing.T) {
				_, err := h.m.Run(ctx, runSandboxID, spec)
				if !errors.Is(err, sandbox.ErrInvalidRequest) {
					t.Fatalf("err = %v, want ErrInvalidRequest", err)
				}
			})
		}
		if n := len(h.caller.callsMade()); n != 0 {
			t.Errorf("%d supervisor calls, want none", n)
		}
		if rows := h.commands(t, runSandboxID); len(rows) != 0 {
			t.Errorf("%d command rows, want none", len(rows))
		}
	})
}

// TestRunRejectsOversizeRequest checks that a command whose encoded request
// exceeds the header limit is refused as an invalid request without a row or a
// supervisor call.
func TestRunRejectsOversizeRequest(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		h := newRunHarness(t, e)
		h.seedSandbox(t, "acme", runSandboxID, rowStateRunning)
		ctx := h.database.enter(t, "acme")
		spec := sandbox.CommandSpec{Argv: []string{"true", strings.Repeat("a", wire.MaxHeaderPayload)}}
		if _, err := h.m.Run(ctx, runSandboxID, spec); !errors.Is(err, sandbox.ErrInvalidRequest) {
			t.Fatalf("err = %v, want ErrInvalidRequest", err)
		}
		if n := len(h.caller.callsMade()); n != 0 {
			t.Errorf("%d supervisor calls, want none", n)
		}
		if rows := h.commands(t, runSandboxID); len(rows) != 0 {
			t.Errorf("%d command rows, want none", len(rows))
		}
	})
}

// TestRunRequiresRunningSandbox checks that Run answers a state conflict for a
// suspended sandbox and not-found for an unknown, another tenant's or destroyed
// one, without creating a command row or calling the supervisor.
func TestRunRequiresRunningSandbox(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		h := newRunHarness(t, e)
		h.seedSandbox(t, "acme", "sbx-susp", rowStateSuspended)
		h.seedSandbox(t, "acme", "sbx-tomb", rowStateDestroyed)
		h.seedSandbox(t, "other", "sbx-other", rowStateRunning)
		ctx := h.database.enter(t, "acme")
		spec := sandbox.CommandSpec{Argv: []string{"true"}}
		for id, want := range map[string]error{
			"sbx-susp":    sandbox.ErrStateConflict,
			"sbx-unknown": sandbox.ErrSandboxNotFound,
			"sbx-other":   sandbox.ErrSandboxNotFound,
			"sbx-tomb":    sandbox.ErrSandboxNotFound,
		} {
			if _, err := h.m.Run(ctx, id, spec); !errors.Is(err, want) {
				t.Errorf("Run(%s) err = %v, want %v", id, err, want)
			}
			if rows := h.commands(t, id); len(rows) != 0 {
				t.Errorf("%s holds %d command rows, want none", id, len(rows))
			}
		}
		if n := len(h.caller.callsMade()); n != 0 {
			t.Errorf("%d supervisor calls, want none", n)
		}
	})
}

// TestRunStartsCommand checks that Run records a running command with a version
// 7 identifier, sends the supervisor a run request carrying the spec and the
// sandbox's generation, and returns the command.
func TestRunStartsCommand(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		h := newRunHarness(t, e)
		h.seedSandbox(t, "acme", runSandboxID, rowStateRunning)
		ctx := h.database.enter(t, "acme")
		spec := sandbox.CommandSpec{
			Argv:     []string{"sh", "-c", "echo hi"},
			Dir:      "/work",
			Env:      map[string]string{"MODE": "test"},
			Timeout:  2 * time.Minute,
			Stdin:    true,
			NoOutput: true,
			TTY:      &sandbox.TerminalSize{Rows: 24, Cols: 80},
		}
		// The call refreshes attempted_at, so the row is read before the
		// request is sent.
		var rows []commandRow
		h.caller.callFn = func(_ context.Context, _ sandboxRow, c supervisorCall) error {
			rows = h.commands(t, runSandboxID)
			var buf bytes.Buffer
			if err := c.Send(t.Context(), &buf); err != nil {
				return err
			}
			h.caller.mu.Lock()
			h.caller.calls[len(h.caller.calls)-1].Sent = buf.Bytes()
			h.caller.mu.Unlock()
			for _, f := range runReply(t, wire.CodeOK) {
				if err := c.Recv(f); err != nil {
					return err
				}
			}
			return nil
		}
		before := time.Now().UnixMilli()
		cmd, err := h.m.Run(ctx, runSandboxID, spec)
		after := time.Now().UnixMilli()
		if err != nil {
			t.Fatalf("Run: %v", err)
		}

		if len(rows) != 1 {
			t.Fatalf("%d command rows, want one", len(rows))
		}
		row := rows[0]
		if parsed, parseErr := uuid.Parse(row.ID); parseErr != nil || parsed.String() != row.ID || parsed.Version() != 7 {
			t.Errorf("command id %q is not a canonical version 7 UUID", row.ID)
		}
		if row.State != rowCommandRunning || row.StartedAt != row.AttemptedAt {
			t.Errorf("row = state %q started %d attempted %d; want running with equal instants",
				row.State, row.StartedAt, row.AttemptedAt)
		}
		if row.StartedAt < before-2000 || row.StartedAt > after+2000 {
			t.Errorf("started_at %d is not the database's present instant (%d to %d)", row.StartedAt, before, after)
		}
		if row.Timeout != 120_000 || row.DeclaredTimeout != 120_000 {
			t.Errorf("timeouts = %d and %d, want 120000", row.Timeout, row.DeclaredTimeout)
		}
		if cmd.ID != row.ID || cmd.State != sandbox.CommandRunning || cmd.SandboxID != runSandboxID ||
			len(cmd.Argv) != 3 || cmd.Dir != "/work" || !cmd.Stdin || !cmd.NoOutput || cmd.TTY == nil {
			t.Errorf("command = %+v, want the running command %s", cmd, row.ID)
		}

		calls := h.caller.callsMade()
		if len(calls) != 1 {
			t.Fatalf("%d supervisor calls, want one", len(calls))
		}
		c := calls[0]
		if c.Call.Sub != "run" || c.Call.CommandID != row.ID || c.Call.Streaming {
			t.Errorf("call = %+v, want a short run of %s", c.Call, row.ID)
		}
		if c.Sandbox.ID != runSandboxID || string(c.Sandbox.TenantID) != "acme" {
			t.Errorf("call sandbox = %s of %s", c.Sandbox.ID, c.Sandbox.TenantID)
		}
		req := runRequestSent(t, c.Sent)
		want := wire.RunRequest{
			Generation:  7,
			Argv:        spec.Argv,
			Dir:         "/work",
			Env:         map[string]string{"MODE": "test"},
			Timeout:     2 * time.Minute,
			CancelGrace: h.tunables.CancelGrace,
			RecordLimit: h.tunables.RecordLimit,
			NoOutput:    true,
			Stdin:       true,
			TTY:         &wire.TTYSize{Rows: 24, Cols: 80},
		}
		if fmt.Sprintf("%+v", req.TTY) != fmt.Sprintf("%+v", want.TTY) {
			t.Errorf("tty = %+v, want %+v", req.TTY, want.TTY)
		}
		req.TTY, want.TTY = nil, nil
		if fmt.Sprintf("%+v", req) != fmt.Sprintf("%+v", want) {
			t.Errorf("run header = %+v, want %+v", req, want)
		}
		if n := h.operationCount(t, "ok"); n != 1 {
			t.Errorf("sandbox.operations Run ok = %d, want 1", n)
		}
	})
}

// TestRunDefaultTimeout checks that a command without a timeout gets the
// command-timeout setting as its effective timeout, and that an unreadable
// setting fails the run before anything is recorded.
func TestRunDefaultTimeout(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		h := newRunHarness(t, e)
		h.seedSandbox(t, "acme", runSandboxID, rowStateRunning)
		ctx := h.database.enter(t, "acme")
		spec := sandbox.CommandSpec{Argv: []string{"true"}}
		if _, err := h.m.Run(ctx, runSandboxID, spec); err != nil {
			t.Fatalf("Run: %v", err)
		}
		rows := h.commands(t, runSandboxID)
		if len(rows) != 1 || rows[0].Timeout != h.tunables.CommandTimeout.Milliseconds() || rows[0].DeclaredTimeout != 0 {
			t.Fatalf("rows = %+v, want one with the command-timeout setting and no declared timeout", rows)
		}
		if req := runRequestSent(t, h.caller.callsMade()[0].Sent); req.Timeout != h.tunables.CommandTimeout {
			t.Errorf("header timeout = %s, want %s", req.Timeout, h.tunables.CommandTimeout)
		}

		h.tunables.CommandTimeoutErr = errors.New("settings unreadable")
		spec.IdempotencyKey = "second"
		if _, err := h.m.Run(ctx, runSandboxID, spec); !errors.Is(err, sandbox.ErrRuntimeUnavailable) {
			t.Fatalf("err = %v, want ErrRuntimeUnavailable", err)
		}
		if n := len(h.commands(t, runSandboxID)); n != 1 {
			t.Errorf("%d command rows, want the first one only", n)
		}
		if n := len(h.caller.callsMade()); n != 1 {
			t.Errorf("%d supervisor calls, want one", n)
		}
	})
}

// TestRunNoTimeoutIgnoresCommandTimeout checks that a command declaring no
// time limit runs with none even when command-timeout is set: the command, its
// row and the request to the supervisor all carry zero, and the row records
// the declaration as -1.
func TestRunNoTimeoutIgnoresCommandTimeout(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		h := newRunHarness(t, e)
		h.seedSandbox(t, "acme", runSandboxID, rowStateRunning)
		ctx := h.database.enter(t, "acme")
		if h.tunables.CommandTimeout == 0 {
			t.Fatal("the harness's command-timeout is zero, so the case cannot tell the setting apart")
		}
		cmd, err := h.m.Run(ctx, runSandboxID, sandbox.CommandSpec{Argv: []string{"true"}, NoTimeout: true})
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if cmd.Timeout != 0 {
			t.Errorf("command timeout = %s, want 0, no limit", cmd.Timeout)
		}
		rows := h.commands(t, runSandboxID)
		if len(rows) != 1 || rows[0].Timeout != 0 || rows[0].DeclaredTimeout != -1 {
			t.Fatalf("rows = %+v, want one with timeout 0 and declared timeout -1", rows)
		}
		calls := h.caller.callsMade()
		if len(calls) != 1 {
			t.Fatalf("%d supervisor calls, want one", len(calls))
		}
		if req := runRequestSent(t, calls[0].Sent); req.Timeout != 0 {
			t.Errorf("header timeout = %s, want 0", req.Timeout)
		}
	})
}

// TestRunNoTimeoutSkipsTheSettingRead checks that a command declaring no time
// limit runs when command-timeout cannot be read, since it does not need it.
func TestRunNoTimeoutSkipsTheSettingRead(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		h := newRunHarness(t, e)
		h.seedSandbox(t, "acme", runSandboxID, rowStateRunning)
		ctx := h.database.enter(t, "acme")
		h.tunables.CommandTimeoutErr = errors.New("settings unreadable")
		cmd, err := h.m.Run(ctx, runSandboxID, sandbox.CommandSpec{Argv: []string{"true"}, NoTimeout: true})
		if err != nil {
			t.Fatalf("Run with an unreadable command-timeout: %v", err)
		}
		if cmd.Timeout != 0 {
			t.Errorf("command timeout = %s, want 0", cmd.Timeout)
		}
		if n := len(h.commands(t, runSandboxID)); n != 1 {
			t.Errorf("%d command rows, want one", n)
		}
		if n := len(h.caller.callsMade()); n != 1 {
			t.Errorf("%d supervisor calls, want one", n)
		}
	})
}

// TestRunIdempotentTellsNoTimeoutApart checks that under one idempotency key
// a run declaring no time limit and one declaring none at all are different
// commands, even when command-timeout is zero and both would run unlimited,
// while two runs both declaring no limit are the same command.
func TestRunIdempotentTellsNoTimeoutApart(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		h := newRunHarness(t, e)
		h.seedSandbox(t, "acme", runSandboxID, rowStateRunning)
		ctx := h.database.enter(t, "acme")
		h.tunables.CommandTimeout = 0
		unlimited := sandbox.CommandSpec{IdempotencyKey: "unlimited", Argv: []string{"sleep", "9"}, NoTimeout: true}
		first, err := h.m.Run(ctx, runSandboxID, unlimited)
		if err != nil {
			t.Fatalf("first Run: %v", err)
		}
		if again, againErr := h.m.Run(ctx, runSandboxID, unlimited); againErr != nil || again.ID != first.ID {
			t.Errorf("repeat Run = %q, %v; want %q", again.ID, againErr, first.ID)
		}
		undeclared := unlimited
		undeclared.NoTimeout = false
		if _, err = h.m.Run(ctx, runSandboxID, undeclared); !errors.Is(err, sandbox.ErrIdempotencyConflict) {
			t.Errorf("the same key without NoTimeout: err = %v, want ErrIdempotencyConflict", err)
		}

		undeclared.IdempotencyKey = "default"
		if _, err = h.m.Run(ctx, runSandboxID, undeclared); err != nil {
			t.Fatalf("Run without NoTimeout: %v", err)
		}
		declared := undeclared
		declared.NoTimeout = true
		if _, err = h.m.Run(ctx, runSandboxID, declared); !errors.Is(err, sandbox.ErrIdempotencyConflict) {
			t.Errorf("the same key with NoTimeout: err = %v, want ErrIdempotencyConflict", err)
		}
		if n := len(h.commands(t, runSandboxID)); n != 2 {
			t.Errorf("%d command rows, want two", n)
		}
	})
}

// TestRunRoundsTimeoutUpToMillisecond checks that a declared timeout is rounded
// up to whole milliseconds everywhere it is stored or sent, and that repeating
// the run with the rounded value is the same command.
func TestRunRoundsTimeoutUpToMillisecond(t *testing.T) {
	cases := map[string]struct {
		declared time.Duration
		want     time.Duration
	}{
		"under a millisecond":      {declared: 500 * time.Microsecond, want: time.Millisecond},
		"just over a millisecond":  {declared: time.Millisecond + time.Nanosecond, want: 2 * time.Millisecond},
		"a whole number of millis": {declared: 3 * time.Millisecond, want: 3 * time.Millisecond},
	}
	forEachEngine(t, func(t *testing.T, e engine) {
		for name, tc := range cases {
			t.Run(name, func(t *testing.T) {
				h := newRunHarness(t, e)
				h.seedSandbox(t, "acme", runSandboxID, rowStateRunning)
				ctx := h.database.enter(t, "acme")
				spec := sandbox.CommandSpec{IdempotencyKey: "key", Argv: []string{"true"}, Timeout: tc.declared}
				cmd, err := h.m.Run(ctx, runSandboxID, spec)
				if err != nil {
					t.Fatalf("Run: %v", err)
				}
				if cmd.Timeout != tc.want {
					t.Errorf("command timeout = %s, want %s", cmd.Timeout, tc.want)
				}
				calls := h.caller.callsMade()
				if len(calls) != 1 {
					t.Fatalf("%d supervisor calls, want one", len(calls))
				}
				if req := runRequestSent(t, calls[0].Sent); req.Timeout != tc.want {
					t.Errorf("header timeout = %s, want %s", req.Timeout, tc.want)
				}
				rows := h.commands(t, runSandboxID)
				if len(rows) != 1 || rows[0].Timeout != tc.want.Milliseconds() ||
					rows[0].DeclaredTimeout != tc.want.Milliseconds() {
					t.Fatalf("rows = %+v, want one with both timeouts %d ms", rows, tc.want.Milliseconds())
				}

				// A repeat whose timeout rounds to the same value is the same command.
				again := spec
				again.Timeout = tc.want
				if repeat, repeatErr := h.m.Run(ctx, runSandboxID, again); repeatErr != nil || repeat.ID != cmd.ID {
					t.Errorf("repeat Run = %q, %v; want %q", repeat.ID, repeatErr, cmd.ID)
				}
			})
		}
	})
}

// TestRunRefreshesAttemptedAtBeforeEachAttempt checks that the command's
// last-attempt time is set from the database clock just before the request is
// first written on every attempt, with the same generation each time.
func TestRunRefreshesAttemptedAtBeforeEachAttempt(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		h := newRunHarness(t, e)
		h.seedSandbox(t, "acme", runSandboxID, rowStateRunning)
		ctx := h.database.enter(t, "acme")
		var sent [2][]byte
		h.caller.callFn = func(_ context.Context, _ sandboxRow, c supervisorCall) error {
			rows := h.commands(t, runSandboxID)
			if len(rows) != 1 {
				t.Errorf("%d command rows during the call, want one", len(rows))
				return nil
			}
			id := rows[0].ID
			for attempt := range sent {
				h.setAttemptedAt(t, id, 1)
				before := time.Now().UnixMilli()
				var atFirstWrite int64
				probe := &runFirstWriteProbe{onFirst: func() { atFirstWrite = h.attemptedAt(t, id) }}
				if err := c.Send(t.Context(), probe); err != nil {
					return err
				}
				after := time.Now().UnixMilli()
				sent[attempt] = probe.buf.Bytes()
				if atFirstWrite < before-2000 || atFirstWrite > after+2000 {
					t.Errorf("attempt %d: attempted_at = %d when the header was first written, want the database's clock (%d to %d)",
						attempt, atFirstWrite, before, after)
				}
			}
			for _, f := range runReply(t, wire.CodeOK) {
				if err := c.Recv(f); err != nil {
					return err
				}
			}
			return nil
		}
		if _, err := h.m.Run(ctx, runSandboxID, sandbox.CommandSpec{Argv: []string{"true"}}); err != nil {
			t.Fatalf("Run: %v", err)
		}
		first, second := runRequestSent(t, sent[0]), runRequestSent(t, sent[1])
		if first.Generation != 7 || second.Generation != 7 {
			t.Errorf("generations = %d and %d, want 7 for both", first.Generation, second.Generation)
		}
	})
}

// TestRunReturnsCommandWithError checks that when the supervisor call fails or
// answers outside the accepted codes, Run returns the error together with the
// still-running command it recorded.
func TestRunReturnsCommandWithError(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		cases := map[string]struct {
			callErr error
			reply   []frame
			want    error
		}{
			"runtime unavailable":    {callErr: sandbox.ErrRuntimeUnavailable, want: sandbox.ErrRuntimeUnavailable},
			"supervisor unavailable": {callErr: sandbox.ErrSupervisorUnavailable, want: sandbox.ErrSupervisorUnavailable},
			"sandbox busy":           {callErr: sandbox.ErrSandboxBusy, want: sandbox.ErrSandboxBusy},
			"context ended":          {callErr: fmt.Errorf("call: %w", context.Canceled), want: context.Canceled},
			"code outside the set":   {reply: runReply(t, wire.CodeNotFound), want: sandbox.ErrRuntimeUnavailable},
		}
		for name, c := range cases {
			t.Run(name, func(t *testing.T) {
				h := newRunHarness(t, e)
				h.seedSandbox(t, "acme", runSandboxID, rowStateRunning)
				ctx := h.database.enter(t, "acme")
				if c.callErr != nil {
					h.caller.callFn = func(context.Context, sandboxRow, supervisorCall) error { return c.callErr }
				} else {
					h.caller.Reply = c.reply
				}
				cmd, err := h.m.Run(ctx, runSandboxID, sandbox.CommandSpec{Argv: []string{"true"}})
				if !errors.Is(err, c.want) {
					t.Fatalf("err = %v, want %v", err, c.want)
				}
				rows := h.commands(t, runSandboxID)
				if len(rows) != 1 || rows[0].State != rowCommandRunning || cmd.ID != rows[0].ID ||
					cmd.State != sandbox.CommandRunning {
					t.Errorf("command = %+v with rows %+v, want the running command", cmd, rows)
				}
			})
		}
	})
}

// TestRunStaleGeneration checks that a stale-generation answer from the
// supervisor is reported as runtime-unavailable together with the running
// command, and is not logged.
func TestRunStaleGeneration(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		h := newRunHarness(t, e)
		h.seedSandbox(t, "acme", runSandboxID, rowStateRunning)
		h.caller.Reply = runReply(t, wire.CodeStaleGeneration)
		ctx := h.database.enter(t, "acme")
		cmd, err := h.m.Run(ctx, runSandboxID, sandbox.CommandSpec{Argv: []string{"true"}})
		if !errors.Is(err, sandbox.ErrRuntimeUnavailable) {
			t.Fatalf("err = %v, want ErrRuntimeUnavailable", err)
		}
		rows := h.commands(t, runSandboxID)
		if len(rows) != 1 || rows[0].State != rowCommandRunning || cmd.ID != rows[0].ID {
			t.Errorf("command = %+v with rows %+v, want the running command", cmd, rows)
		}
		if h.logs.Len() != 0 {
			t.Errorf("a refused run logged %q", h.logs.String())
		}
	})
}

// TestRunIdempotent checks that repeating a run with the same idempotency key
// returns the same command, re-sending a running one, and that any difference
// other than the environment is an idempotency conflict.
func TestRunIdempotent(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		h := newRunHarness(t, e)
		h.seedSandbox(t, "acme", runSandboxID, rowStateRunning)
		ctx := h.database.enter(t, "acme")
		spec := sandbox.CommandSpec{
			IdempotencyKey: "key-1",
			Argv:           []string{"sleep", "9"},
			Dir:            "/work",
			Env:            map[string]string{"A": "1"},
			Stdin:          true,
			TTY:            &sandbox.TerminalSize{Rows: 24, Cols: 80},
		}
		first, err := h.m.Run(ctx, runSandboxID, spec)
		if err != nil {
			t.Fatalf("first Run: %v", err)
		}
		h.setAttemptedAt(t, first.ID, 1)

		// A running command is started again; the environment does not
		// take part, and the declared timeout is compared as declared.
		again := spec
		again.Env = map[string]string{"A": "2"}
		h.tunables.CommandTimeout = 20 * time.Minute
		second, err := h.m.Run(ctx, runSandboxID, again)
		if err != nil || second.ID != first.ID {
			t.Fatalf("second Run = %q, %v; want %q", second.ID, err, first.ID)
		}
		if n := len(h.commands(t, runSandboxID)); n != 1 {
			t.Errorf("%d command rows, want one", n)
		}
		calls := h.caller.callsMade()
		if len(calls) != 2 || calls[1].Call.CommandID != first.ID {
			t.Fatalf("%d supervisor calls, want two for %s", len(calls), first.ID)
		}
		if got := h.attemptedAt(t, first.ID); got <= 1 {
			t.Errorf("attempted_at = %d after the repeat, want it refreshed", got)
		}
		if req := runRequestSent(t, calls[1].Sent); req.Env["A"] != "2" || req.Generation != 7 {
			t.Errorf("repeated header = env %v generation %d, want env A=2 and generation 7", req.Env, req.Generation)
		}

		// A finished command is returned as stored and the supervisor is
		// not asked.
		err = h.database.session(t).Exec(`UPDATE `+commandsTable+
			` SET state = 'finished', reason = 'exited' WHERE id = ?`, first.ID).Error
		if err != nil {
			t.Fatalf("finishing the command: %v", err)
		}
		third, err := h.m.Run(ctx, runSandboxID, spec)
		if err != nil || third.ID != first.ID || third.State != sandbox.CommandFinished {
			t.Fatalf("third Run = %+v, %v; want the finished command", third, err)
		}
		if n := len(h.caller.callsMade()); n != 2 {
			t.Errorf("%d supervisor calls, want two", n)
		}

		// Any other difference conflicts.
		differs := map[string]func(*sandbox.CommandSpec){
			"argv":     func(s *sandbox.CommandSpec) { s.Argv = []string{"sleep", "8"} },
			"dir":      func(s *sandbox.CommandSpec) { s.Dir = "/other" },
			"timeout":  func(s *sandbox.CommandSpec) { s.Timeout = 20 * time.Minute },
			"stdin":    func(s *sandbox.CommandSpec) { s.Stdin = false },
			"tty":      func(s *sandbox.CommandSpec) { s.TTY = nil },
			"tty size": func(s *sandbox.CommandSpec) { s.TTY = &sandbox.TerminalSize{Rows: 25, Cols: 80} },
			"output":   func(s *sandbox.CommandSpec) { s.NoOutput = true },
		}
		for name, change := range differs {
			other := spec
			change(&other)
			if _, err = h.m.Run(ctx, runSandboxID, other); !errors.Is(err, sandbox.ErrIdempotencyConflict) {
				t.Errorf("a different %s: err = %v, want ErrIdempotencyConflict", name, err)
			}
		}
		if n := len(h.commands(t, runSandboxID)); n != 1 {
			t.Errorf("%d command rows, want one", n)
		}
	})
}

// TestRunConcurrentIdempotentInsert checks that concurrent runs with the same
// idempotency key all return the one command that was inserted.
func TestRunConcurrentIdempotentInsert(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		h := newRunHarness(t, e)
		h.seedSandbox(t, "acme", runSandboxID, rowStateRunning)
		ctx := h.database.enter(t, "acme")
		spec := sandbox.CommandSpec{IdempotencyKey: "same", Argv: []string{"true"}}
		const callers = 4
		ids := make([]string, callers)
		errs := make([]error, callers)
		var wg sync.WaitGroup
		for i := range callers {
			wg.Go(func() {
				var cmd sandbox.Command
				cmd, errs[i] = h.m.Run(ctx, runSandboxID, spec)
				ids[i] = cmd.ID
			})
		}
		wg.Wait()
		for i := range callers {
			if errs[i] != nil {
				t.Errorf("caller %d: %v", i, errs[i])
			}
			if ids[i] != ids[0] {
				t.Errorf("caller %d got %q, caller 0 got %q", i, ids[i], ids[0])
			}
		}
		if rows := h.commands(t, runSandboxID); len(rows) != 1 || rows[0].ID != ids[0] {
			t.Errorf("rows = %+v, want one row with id %q", rows, ids[0])
		}
	})
}

// TestRunLogsNoCommandContent checks that logging a malformed supervisor reply
// never includes the command's program, arguments, directory or environment.
func TestRunLogsNoCommandContent(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		h := newRunHarness(t, e)
		h.seedSandbox(t, "acme", runSandboxID, rowStateRunning)
		h.caller.Reply = []frame{{Kind: byte(wire.KindData), Payload: []byte("x")}}
		ctx := h.database.enter(t, "acme")
		spec := sandbox.CommandSpec{
			Argv: []string{"secret-program", "secret-argument"},
			Dir:  "/secret-dir",
			Env:  map[string]string{"TOKEN": "secret-value"},
		}
		if _, err := h.m.Run(ctx, runSandboxID, spec); !errors.Is(err, sandbox.ErrRuntimeUnavailable) {
			t.Fatalf("err = %v, want ErrRuntimeUnavailable", err)
		}
		assertMalformedWarn(t, h.logs, "run")
		for _, secret := range []string{"secret-program", "secret-argument", "secret-dir", "TOKEN", "secret-value"} {
			if strings.Contains(h.logs.String(), secret) {
				t.Errorf("the log contains %q: %s", secret, h.logs.String())
			}
		}
	})
}
