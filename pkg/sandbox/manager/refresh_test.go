package manager

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/vislake/speed/pkg/clock/clocktest"
	"github.com/vislake/speed/pkg/sandbox"
	"github.com/vislake/speed/pkg/sandbox/internal/wire"
	"github.com/vislake/speed/pkg/tenant"
)

const (
	refreshSandboxID = "sbx-1"
	refreshCmdA      = "11111111-1111-7111-8111-111111111111"
	refreshCmdB      = "22222222-2222-7222-8222-222222222222"
)

// refreshHarness is a manager on a real database with a scripted caller, a
// JSON log and a metric reader; refresher is the real implementation.
type refreshHarness struct {
	m         *manager
	database  sandboxDatabase
	logs      *bytes.Buffer
	reader    *sdkmetric.ManualReader
	caller    *fakeCaller
	refresher commandRefresher
	tunables  *fakeTunables

	mu       sync.Mutex
	requests []wire.StatusRequest
}

func newRefreshHarness(t *testing.T, e engine) *refreshHarness {
	t.Helper()
	database := openSandboxDatabase(t, e)
	reader, meter := readerFor(t)
	h := &refreshHarness{database: database, logs: &bytes.Buffer{}, reader: reader, caller: &fakeCaller{}}
	h.tunables = newFakeTunables()
	h.tunables.StartGrace = 10 * time.Second
	h.tunables.ExecTimeout = 30 * time.Second
	m, err := newManager(deps{
		DB:       database.DB(),
		Dialect:  database.Dialect(),
		Runtime:  &fakeRuntime{},
		Tunables: h.tunables,
		Logger:   slog.New(slog.NewJSONHandler(h.logs, nil)),
		Meter:    meter,
		Catalog:  fakeCatalog{},
		// The clock is far from the present, so a timestamp the database
		// writes cannot be mistaken for one read from the manager's clock.
		Clock: clocktest.New(testEpoch),
	})
	if err != nil {
		t.Fatalf("building the manager: %v", err)
	}
	m.caller = h.caller
	h.m = m
	h.refresher = newCommandRefresher(m)
	return h
}

// seedSandbox inserts a sandbox of the tenant in the state and returns it as a
// caller without encrypted columns would hold it.
func (h *refreshHarness) seedSandbox(t *testing.T, tenantID, id, state string) sandboxRow {
	t.Helper()
	sb := tablesSandboxRow(t, id, tablesDeclaration())
	sb.TenantID = tenant.ID(tenantID)
	sb.IdempotencyKey = nil
	sb.State = state
	if err := h.database.session(t).Create(&sb).Error; err != nil {
		t.Fatalf("seeding sandbox %s: %v", id, err)
	}
	sb.Env = ""
	return sb
}

// seedCommands inserts running commands under the sandbox and returns them
// without their encrypted columns.
func (h *refreshHarness) seedCommands(t *testing.T, sb sandboxRow, ids ...string) []commandRow {
	t.Helper()
	full := make([]commandRow, len(ids))
	for i, id := range ids {
		full[i] = tablesCommandRow(t, id, sb.ID, sandbox.CommandSpec{Argv: []string{"echo", "secret-arg"}, Dir: "/work"})
		full[i].TenantID = sb.TenantID
	}
	if err := h.database.session(t).CreateInBatches(&full, 200).Error; err != nil {
		t.Fatalf("seeding commands: %v", err)
	}
	out := make([]commandRow, len(full))
	for i, row := range full {
		row.Argv, row.Dir = "", ""
		out[i] = row
	}
	return out
}

func (h *refreshHarness) stored(t *testing.T, id string) commandRow {
	t.Helper()
	var row commandRow
	if err := h.database.session(t).Where("id = ?", id).Take(&row).Error; err != nil {
		t.Fatalf("reading command %s: %v", id, err)
	}
	return row
}

func (h *refreshHarness) exec(t *testing.T, query string, args ...any) {
	t.Helper()
	if err := h.database.session(t).Exec(query, args...).Error; err != nil {
		t.Fatalf("%s: %v", query, err)
	}
}

func (h *refreshHarness) requestsMade() []wire.StatusRequest {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]wire.StatusRequest(nil), h.requests...)
}

// answering makes the caller decode each status request, hand it to answer and
// deliver what answer returns as the reply.
func (h *refreshHarness) answering(t *testing.T, answer func(req wire.StatusRequest) []wire.CommandStatus) {
	t.Helper()
	h.caller.callFn = func(_ context.Context, _ sandboxRow, c supervisorCall) error {
		if c.Sub != string(wire.SubStatus) || c.CommandID != "" || c.Streaming {
			t.Errorf("call = %+v, want a short status call without a command", c)
		}
		var sent bytes.Buffer
		if err := c.Send(t.Context(), &sent); err != nil {
			return err
		}
		head, err := wire.ReadFrame(&sent, wire.MaxHeaderPayload)
		if err != nil || head.Kind != wire.KindHeader {
			t.Errorf("first frame = %+v, %v; want a header", head, err)
		}
		var req wire.StatusRequest
		if err = wire.DecodeMessage(head.Payload, &req); err != nil {
			t.Errorf("decoding the request: %v", err)
		}
		if end, endErr := wire.ReadFrame(&sent, wire.MaxHeaderPayload); endErr != nil || end.Kind != wire.KindEnd {
			t.Errorf("second frame = %+v, %v; want the end frame", end, endErr)
		}
		h.mu.Lock()
		h.requests = append(h.requests, req)
		h.mu.Unlock()
		payload, err := wire.EncodeMessage(wire.StatusResponse{Commands: answer(req)})
		if err != nil {
			t.Errorf("encoding the reply: %v", err)
		}
		if err = c.Recv(frame{Kind: byte(wire.KindHeader), Payload: payload}); err != nil {
			return err
		}
		return c.Recv(frame{Kind: byte(wire.KindEnd)})
	}
}

// deliverPayload makes the caller deliver payload as the header of its reply.
func (h *refreshHarness) deliverPayload(payload []byte) {
	h.caller.callFn = func(_ context.Context, _ sandboxRow, c supervisorCall) error {
		if err := c.Recv(frame{Kind: byte(wire.KindHeader), Payload: payload}); err != nil {
			return err
		}
		return c.Recv(frame{Kind: byte(wire.KindEnd)})
	}
}

func endedStatus(id, reason string, exitCode int, finishedAt time.Time) wire.CommandStatus {
	return wire.CommandStatus{ID: id, Status: &wire.Status{
		Reason: reason, ExitCode: exitCode, FinishedAt: finishedAt,
	}}
}

func stillRunning(id string) wire.CommandStatus { return wire.CommandStatus{ID: id, Running: true} }

// answerAll answers every queried command as still running, except those
// answer overrides.
func answerAll(req wire.StatusRequest, override map[string]wire.CommandStatus) []wire.CommandStatus {
	out := make([]wire.CommandStatus, len(req.Commands))
	for i, q := range req.Commands {
		if s, ok := override[q.ID]; ok {
			out[i] = s
		} else {
			out[i] = stillRunning(q.ID)
		}
	}
	return out
}

func finishedByReason(t *testing.T, reader *sdkmetric.ManualReader) map[string]int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("collecting metrics: %v", err)
	}
	out := map[string]int64{}
	for _, scope := range rm.ScopeMetrics {
		for _, metric := range scope.Metrics {
			if metric.Name != commandsFinishedInstrument {
				continue
			}
			sum, ok := metric.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("%s is a %T, want an int64 sum", metric.Name, metric.Data)
			}
			for _, point := range sum.DataPoints {
				reason, _ := point.Attributes.Value(attribute.Key(reasonAttribute))
				out[reason.AsString()] += point.Value
			}
		}
	}
	return out
}

func wantCounts(t *testing.T, reader *sdkmetric.ManualReader, want map[string]int64) {
	t.Helper()
	got := finishedByReason(t, reader)
	if len(got) != len(want) {
		t.Errorf("finished counts = %v, want %v", got, want)
		return
	}
	for reason, n := range want {
		if got[reason] != n {
			t.Errorf("finished counts = %v, want %v", got, want)
		}
	}
}

func logLines(t *testing.T, logs *bytes.Buffer) []map[string]any {
	t.Helper()
	var out []map[string]any
	for line := range strings.SplitSeq(strings.TrimSpace(logs.String()), "\n") {
		if line == "" {
			continue
		}
		var record map[string]any
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatalf("decoding the log line %q: %v", line, err)
		}
		out = append(out, record)
	}
	return out
}

func assertLostWarn(t *testing.T, record map[string]any, commandID, cause string) {
	t.Helper()
	for key := range record {
		switch key {
		case "time", "level", "msg", "sandbox_id", "command_id", "cause":
		default:
			t.Errorf("unexpected log field %q", key)
		}
	}
	if record["level"] != "WARN" || record["sandbox_id"] != refreshSandboxID ||
		record["command_id"] != commandID || record["cause"] != cause {
		t.Errorf("log record = %v, want a WARN for %s, %s, cause %s", record, refreshSandboxID, commandID, cause)
	}
}

// TestRefreshSkipsNonRunningSandbox checks that refresh returns the given rows
// untouched and does not call the supervisor for a sandbox that is not running
// or has no running commands.
func TestRefreshSkipsNonRunningSandbox(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		h := newRefreshHarness(t, e)
		suspended := h.seedSandbox(t, "acme", refreshSandboxID, rowStateSuspended)
		rows := h.seedCommands(t, suspended, refreshCmdA)
		ctx := h.database.enter(t, "acme")

		got, err := h.refresher.refresh(ctx, suspended, rows)
		if err != nil || len(got) != 1 || got[0].State != rowCommandRunning {
			t.Errorf("suspended sandbox: rows %+v, err %v; want the rows as given", got, err)
		}
		running := suspended
		running.State = rowStateRunning
		got, err = h.refresher.refresh(ctx, running, nil)
		if err != nil || len(got) != 0 {
			t.Errorf("no commands: rows %+v, err %v", got, err)
		}
		if n := len(h.caller.callsMade()); n != 0 {
			t.Errorf("the supervisor was called %d times, want none", n)
		}
	})
}

// TestRefreshLandsEndedCommands checks that commands the supervisor reports as
// ended are stored as finished with reason, exit code, OOM flag and finish
// time, and running ones are left running.
func TestRefreshLandsEndedCommands(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		h := newRefreshHarness(t, e)
		sb := h.seedSandbox(t, "acme", refreshSandboxID, rowStateRunning)
		rows := h.seedCommands(t, sb, refreshCmdA, refreshCmdB)
		ctx := h.database.enter(t, "acme")
		finishedAt := time.UnixMilli(1_700_000_005_000)
		h.answering(t, func(req wire.StatusRequest) []wire.CommandStatus {
			ended := endedStatus(refreshCmdA, "oom", 137, finishedAt)
			ended.Status.OOMKilled = true
			return answerAll(req, map[string]wire.CommandStatus{refreshCmdA: ended})
		})

		got, err := h.refresher.refresh(ctx, sb, rows)
		if err != nil {
			t.Fatalf("refresh: %v", err)
		}
		if len(got) != 2 {
			t.Fatalf("got %d rows, want 2", len(got))
		}
		a := got[0]
		if a.ID != refreshCmdA || a.State != rowCommandFinished || a.Reason != "oom" || a.ExitCode != 137 ||
			!a.OOMKilled || a.FinishedAt == nil || *a.FinishedAt != finishedAt.UnixMilli() {
			t.Errorf("returned row A = %+v", a)
		}
		if got[1].ID != refreshCmdB || got[1].State != rowCommandRunning || got[1].FinishedAt != nil {
			t.Errorf("returned row B = %+v, want it still running", got[1])
		}
		if a.Argv != "" || a.Dir != "" {
			t.Errorf("returned row A carries argv %q and dir %q, want the columns as passed in", a.Argv, a.Dir)
		}
		inDB := h.stored(t, refreshCmdA)
		if inDB.State != rowCommandFinished || inDB.Reason != "oom" || inDB.ExitCode != 137 || !inDB.OOMKilled {
			t.Errorf("stored row A = %+v", inDB)
		}
		if view, viewErr := inDB.view(); viewErr != nil || len(view.Argv) != 2 || view.Argv[1] != "secret-arg" || view.Dir != "/work" {
			t.Errorf("stored argv and dir after landing = %+v, %v; want the original values", view, viewErr)
		}
		wantCounts(t, h.reader, map[string]int64{"oom": 1})
		if n := len(h.caller.callsMade()); n != 1 {
			t.Errorf("%d supervisor calls, want 1", n)
		}
	})
}

// TestRefreshPastGraceFromDatabase checks that a command counts as past its
// grace by the last-attempt time in the database against the larger of the
// start grace and the exec timeout, not by a stale row passed in.
func TestRefreshPastGraceFromDatabase(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		cases := []struct {
			name                 string
			startGrace, execTime time.Duration
			age                  time.Duration
			stale                bool
			want                 bool
		}{
			{"exec-timeout is larger, within it", 10 * time.Second, 30 * time.Second, 20 * time.Second, false, false},
			{"exec-timeout is larger, beyond it", 10 * time.Second, 30 * time.Second, 40 * time.Second, false, true},
			{"start-grace is larger, within it", 60 * time.Second, 5 * time.Second, 40 * time.Second, false, false},
			{"start-grace is larger, beyond it", 60 * time.Second, 5 * time.Second, 70 * time.Second, false, true},
			{"the passed row is stale", 10 * time.Second, 30 * time.Second, 1 * time.Second, true, false},
		}
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				h := newRefreshHarness(t, e)
				h.tunables.StartGrace, h.tunables.ExecTimeout = c.startGrace, c.execTime
				sb := h.seedSandbox(t, "acme", refreshSandboxID, rowStateRunning)
				rows := h.seedCommands(t, sb, refreshCmdA)
				h.exec(t, `UPDATE `+commandsTable+` SET attempted_at = ? WHERE id = ?`,
					time.Now().Add(-c.age).UnixMilli(), refreshCmdA)
				if !c.stale {
					rows[0].AttemptedAt = time.Now().Add(-c.age).UnixMilli()
				}
				h.answering(t, func(req wire.StatusRequest) []wire.CommandStatus { return answerAll(req, nil) })

				if _, err := h.refresher.refresh(h.database.enter(t, "acme"), sb, rows); err != nil {
					t.Fatalf("refresh: %v", err)
				}
				reqs := h.requestsMade()
				if len(reqs) != 1 || len(reqs[0].Commands) != 1 || reqs[0].Commands[0].PastGrace != c.want {
					t.Errorf("requests = %+v, want one query with PastGrace %v", reqs, c.want)
				}
			})
		}
	})
}

// TestRefreshCorrectsFinishedAt checks that a reported finish time before the
// command started or in the future is replaced by the database's time, while
// one in between is kept.
func TestRefreshCorrectsFinishedAt(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		h := newRefreshHarness(t, e)
		sb := h.seedSandbox(t, "acme", refreshSandboxID, rowStateRunning)
		ids := []string{refreshCmdA, refreshCmdB, "33333333-3333-7333-8333-333333333333"}
		rows := h.seedCommands(t, sb, ids...)
		startedAt := rows[0].StartedAt
		between := time.UnixMilli(startedAt + 10_000)
		before := time.Now().UnixMilli()
		h.answering(t, func(req wire.StatusRequest) []wire.CommandStatus {
			return answerAll(req, map[string]wire.CommandStatus{
				ids[0]: endedStatus(ids[0], "exited", 0, time.UnixMilli(startedAt-5_000)),
				ids[1]: endedStatus(ids[1], "exited", 0, time.Now().Add(time.Hour)),
				ids[2]: endedStatus(ids[2], "exited", 0, between),
			})
		})

		if _, err := h.refresher.refresh(h.database.enter(t, "acme"), sb, rows); err != nil {
			t.Fatalf("refresh: %v", err)
		}
		after := time.Now().UnixMilli()
		for _, id := range ids[:2] {
			at := h.stored(t, id).FinishedAt
			if at == nil || *at < before || *at > after {
				t.Errorf("command %s finished_at = %v, want the database's time within [%d, %d]", id, at, before, after)
			}
		}
		if at := h.stored(t, ids[2]).FinishedAt; at == nil || *at != between.UnixMilli() {
			t.Errorf("command in range finished_at = %v, want %d", at, between.UnixMilli())
		}
	})
}

// TestRefreshWarnsOnLost checks that a command reported lost is logged once as
// a warning without its command line and counted, and that nothing is logged
// when another writer had finished it.
func TestRefreshWarnsOnLost(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		t.Run("lands", func(t *testing.T) {
			h := newRefreshHarness(t, e)
			sb := h.seedSandbox(t, "acme", refreshSandboxID, rowStateRunning)
			rows := h.seedCommands(t, sb, refreshCmdA)
			h.answering(t, func(req wire.StatusRequest) []wire.CommandStatus {
				lost := endedStatus(refreshCmdA, "lost", 0, time.Now())
				lost.LostCause = wire.LostCauseNotStarted
				return answerAll(req, map[string]wire.CommandStatus{refreshCmdA: lost})
			})
			if _, err := h.refresher.refresh(h.database.enter(t, "acme"), sb, rows); err != nil {
				t.Fatalf("refresh: %v", err)
			}
			lines := logLines(t, h.logs)
			if len(lines) != 1 {
				t.Fatalf("%d log lines, want one: %q", len(lines), h.logs.String())
			}
			assertLostWarn(t, lines[0], refreshCmdA, wire.LostCauseNotStarted)
			if strings.Contains(h.logs.String(), "secret-arg") || strings.Contains(h.logs.String(), "echo") {
				t.Errorf("the log carries the command line: %q", h.logs.String())
			}
			wantCounts(t, h.reader, map[string]int64{"lost": 1})
		})
		t.Run("another source finished it first", func(t *testing.T) {
			h := newRefreshHarness(t, e)
			sb := h.seedSandbox(t, "acme", refreshSandboxID, rowStateRunning)
			rows := h.seedCommands(t, sb, refreshCmdA)
			h.answering(t, func(req wire.StatusRequest) []wire.CommandStatus {
				h.exec(t, `UPDATE `+commandsTable+` SET state = 'finished', reason = 'cancelled' WHERE id = ?`, refreshCmdA)
				lost := endedStatus(refreshCmdA, "lost", 0, time.Now())
				return answerAll(req, map[string]wire.CommandStatus{refreshCmdA: lost})
			})
			got, err := h.refresher.refresh(h.database.enter(t, "acme"), sb, rows)
			if err != nil {
				t.Fatalf("refresh: %v", err)
			}
			if lines := logLines(t, h.logs); len(lines) != 0 {
				t.Errorf("logged %v for a command another source finished", lines)
			}
			if got[0].Reason != "cancelled" {
				t.Errorf("returned reason = %q, want the stored cancelled", got[0].Reason)
			}
			wantCounts(t, h.reader, map[string]int64{})
		})
	})
}

// TestRefreshLogsLostCause checks that the lost cause is logged as not-started,
// supervisor-gone or unknown, and that a cause on a command that is not lost is
// rejected as a malformed reply.
func TestRefreshLogsLostCause(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		for _, c := range []struct{ given, logged string }{
			{wire.LostCauseNotStarted, "not-started"},
			{wire.LostCauseSupervisorGone, "supervisor-gone"},
			{"", "unknown"},
		} {
			t.Run(c.logged, func(t *testing.T) {
				h := newRefreshHarness(t, e)
				sb := h.seedSandbox(t, "acme", refreshSandboxID, rowStateRunning)
				rows := h.seedCommands(t, sb, refreshCmdA)
				h.answering(t, func(req wire.StatusRequest) []wire.CommandStatus {
					lost := endedStatus(refreshCmdA, "lost", 0, time.Now())
					lost.LostCause = c.given
					return answerAll(req, map[string]wire.CommandStatus{refreshCmdA: lost})
				})
				if _, err := h.refresher.refresh(h.database.enter(t, "acme"), sb, rows); err != nil {
					t.Fatalf("refresh: %v", err)
				}
				lines := logLines(t, h.logs)
				if len(lines) != 1 {
					t.Fatalf("%d log lines, want one: %q", len(lines), h.logs.String())
				}
				assertLostWarn(t, lines[0], refreshCmdA, c.logged)
			})
		}
		t.Run("cause on a command that is not lost", func(t *testing.T) {
			h := newRefreshHarness(t, e)
			sb := h.seedSandbox(t, "acme", refreshSandboxID, rowStateRunning)
			rows := h.seedCommands(t, sb, refreshCmdA)
			status := wire.Status{Reason: "exited", FinishedAt: time.Now()}
			payload, err := json.Marshal(map[string]any{"commands": []any{map[string]any{
				"id": refreshCmdA, "running": false, "status": json.RawMessage(wire.EncodeStatus(status)),
				"lost_cause": wire.LostCauseSupervisorGone,
			}}})
			if err != nil {
				t.Fatalf("encoding the reply: %v", err)
			}
			h.deliverPayload(payload)
			got, err := h.refresher.refresh(h.database.enter(t, "acme"), sb, rows)
			if !errors.Is(err, sandbox.ErrRuntimeUnavailable) {
				t.Errorf("err = %v, want ErrRuntimeUnavailable", err)
			}
			assertMalformedWarn(t, h.logs, "status")
			if got[0].State != rowCommandRunning || h.stored(t, refreshCmdA).State != rowCommandRunning {
				t.Errorf("the command was landed: %+v", got[0])
			}
		})
	})
}

// TestRefreshFirstLanderCounts checks that a command already finished by
// another writer keeps that result and is not counted again, and that a repeat
// refresh calls the supervisor no more once nothing is running.
func TestRefreshFirstLanderCounts(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		h := newRefreshHarness(t, e)
		sb := h.seedSandbox(t, "acme", refreshSandboxID, rowStateRunning)
		rows := h.seedCommands(t, sb, refreshCmdA, refreshCmdB)
		ctx := h.database.enter(t, "acme")
		h.answering(t, func(req wire.StatusRequest) []wire.CommandStatus {
			h.exec(t, `UPDATE `+commandsTable+` SET state = 'finished', reason = 'destroyed' WHERE id = ?`, refreshCmdA)
			return answerAll(req, map[string]wire.CommandStatus{
				refreshCmdA: endedStatus(refreshCmdA, "exited", 0, time.Now()),
				refreshCmdB: endedStatus(refreshCmdB, "exited", 0, time.Now()),
			})
		})

		got, err := h.refresher.refresh(ctx, sb, rows)
		if err != nil {
			t.Fatalf("refresh: %v", err)
		}
		if got[0].Reason != "destroyed" || got[1].Reason != "exited" {
			t.Errorf("reasons = %q and %q, want destroyed and exited", got[0].Reason, got[1].Reason)
		}
		wantCounts(t, h.reader, map[string]int64{"exited": 1})

		again, err := h.refresher.refresh(ctx, sb, rows)
		if err != nil {
			t.Fatalf("second refresh: %v", err)
		}
		if again[0].Reason != "destroyed" || again[1].Reason != "exited" {
			t.Errorf("second refresh reasons = %q and %q", again[0].Reason, again[1].Reason)
		}
		if n := len(h.caller.callsMade()); n != 1 {
			t.Errorf("%d supervisor calls, want 1: nothing was running the second time", n)
		}
		wantCounts(t, h.reader, map[string]int64{"exited": 1})
	})
}

// uuidLike returns a distinct valid command identifier for n.
func uuidLike(n int) string { return fmt.Sprintf("%08x-0000-7000-8000-000000000000", n) }

// TestRefreshBatchesQueries checks that running commands are queried in batches
// of at most the wire maximum.
func TestRefreshBatchesQueries(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		h := newRefreshHarness(t, e)
		sb := h.seedSandbox(t, "acme", refreshSandboxID, rowStateRunning)
		ids := make([]string, wire.MaxStatusCommands+1)
		for i := range ids {
			ids[i] = uuidLike(i + 1)
		}
		rows := h.seedCommands(t, sb, ids...)
		h.answering(t, func(req wire.StatusRequest) []wire.CommandStatus { return answerAll(req, nil) })

		got, err := h.refresher.refresh(h.database.enter(t, "acme"), sb, rows)
		if err != nil || len(got) != len(rows) {
			t.Fatalf("refresh = %d rows, %v", len(got), err)
		}
		var sizes []int
		for _, req := range h.requestsMade() {
			sizes = append(sizes, len(req.Commands))
		}
		if len(sizes) != 2 || sizes[0] != wire.MaxStatusCommands || sizes[1] != 1 {
			t.Errorf("batch sizes = %v, want [%d 1]", sizes, wire.MaxStatusCommands)
		}
	})
}

// TestRefreshBatchFitsHeaderLimit checks that a full batch of status queries
// with the longest identifiers still fits in a header payload, and that one
// query more is refused by the encoder.
func TestRefreshBatchFitsHeaderLimit(t *testing.T) {
	longest := strings.Repeat("a", 255)
	full := wire.StatusRequest{Commands: make([]wire.StatusQuery, wire.MaxStatusCommands)}
	for i := range full.Commands {
		full.Commands[i] = wire.StatusQuery{ID: longest, PastGrace: true}
	}
	payload, err := wire.EncodeMessage(full)
	if err != nil {
		t.Fatalf("a full batch of the longest identifiers: %v", err)
	}
	if len(payload) > wire.MaxHeaderPayload {
		t.Errorf("a full batch encodes to %d bytes, over %d", len(payload), wire.MaxHeaderPayload)
	}
	over := wire.StatusRequest{Commands: append(full.Commands, wire.StatusQuery{ID: longest})}
	if _, err = wire.EncodeMessage(over); err == nil {
		t.Error("a batch one over the limit was encoded")
	}
}

// TestRefreshRejectsMismatchedReply checks that a reply with too few or too
// many answers, an unexpected identifier or a different order is rejected as
// runtime-unavailable, logged as malformed and lands nothing.
func TestRefreshRejectsMismatchedReply(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		cases := map[string]func(req wire.StatusRequest) []wire.CommandStatus{
			"too few answers": func(req wire.StatusRequest) []wire.CommandStatus {
				return []wire.CommandStatus{endedStatus(refreshCmdA, "exited", 0, time.Now())}
			},
			"too many answers": func(req wire.StatusRequest) []wire.CommandStatus {
				return append(answerAll(req, nil), stillRunning("44444444-4444-7444-8444-444444444444"))
			},
			"another identifier": func(req wire.StatusRequest) []wire.CommandStatus {
				return []wire.CommandStatus{
					endedStatus(refreshCmdA, "exited", 0, time.Now()),
					endedStatus("44444444-4444-7444-8444-444444444444", "exited", 0, time.Now()),
				}
			},
			"another order": func(req wire.StatusRequest) []wire.CommandStatus {
				return []wire.CommandStatus{
					endedStatus(refreshCmdB, "exited", 0, time.Now()),
					endedStatus(refreshCmdA, "exited", 0, time.Now()),
				}
			},
		}
		for name, answer := range cases {
			t.Run(name, func(t *testing.T) {
				h := newRefreshHarness(t, e)
				sb := h.seedSandbox(t, "acme", refreshSandboxID, rowStateRunning)
				rows := h.seedCommands(t, sb, refreshCmdA, refreshCmdB)
				h.answering(t, answer)
				got, err := h.refresher.refresh(h.database.enter(t, "acme"), sb, rows)
				if !errors.Is(err, sandbox.ErrRuntimeUnavailable) {
					t.Errorf("err = %v, want ErrRuntimeUnavailable", err)
				}
				assertMalformedWarn(t, h.logs, "status")
				for i, row := range got {
					if row.State != rowCommandRunning || h.stored(t, row.ID).State != rowCommandRunning {
						t.Errorf("row %d was landed: %+v", i, row)
					}
				}
				wantCounts(t, h.reader, map[string]int64{})
			})
		}
	})
}

// TestRefreshKeepsRowsWhenCallFails checks that a failed supervisor call
// returns its error unchanged and keeps the stored rows as they were, with
// batches answered before the failure staying landed.
func TestRefreshKeepsRowsWhenCallFails(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		for name, failure := range map[string]error{
			"busy":        fmt.Errorf("lease: %w", sandbox.ErrSandboxBusy),
			"runtime":     fmt.Errorf("exec: %w", sandbox.ErrRuntimeUnavailable),
			"supervisor":  fmt.Errorf("exec: %w", sandbox.ErrSupervisorUnavailable),
			"call failed": errors.New("not a sentinel"),
		} {
			t.Run(name, func(t *testing.T) {
				h := newRefreshHarness(t, e)
				sb := h.seedSandbox(t, "acme", refreshSandboxID, rowStateRunning)
				rows := h.seedCommands(t, sb, refreshCmdA)
				h.caller.callFn = func(context.Context, sandboxRow, supervisorCall) error { return failure }
				got, err := h.refresher.refresh(h.database.enter(t, "acme"), sb, rows)
				if !errors.Is(err, failure) {
					t.Errorf("err = %v, want the call's error unchanged", err)
				}
				if len(got) != 1 || got[0].State != rowCommandRunning {
					t.Errorf("rows = %+v, want the stored rows", got)
				}
			})
		}
		t.Run("earlier batches stay landed", func(t *testing.T) {
			h := newRefreshHarness(t, e)
			sb := h.seedSandbox(t, "acme", refreshSandboxID, rowStateRunning)
			ids := make([]string, wire.MaxStatusCommands+1)
			for i := range ids {
				ids[i] = uuidLike(i + 1)
			}
			rows := h.seedCommands(t, sb, ids...)
			failure := fmt.Errorf("second batch: %w", sandbox.ErrRuntimeUnavailable)
			h.answering(t, func(req wire.StatusRequest) []wire.CommandStatus {
				return answerAll(req, map[string]wire.CommandStatus{ids[0]: endedStatus(ids[0], "exited", 0, time.Now())})
			})
			answer := h.caller.callFn
			var calls int
			h.caller.callFn = func(ctx context.Context, sb sandboxRow, c supervisorCall) error {
				calls++
				if calls == 2 {
					return failure
				}
				return answer(ctx, sb, c)
			}
			got, err := h.refresher.refresh(h.database.enter(t, "acme"), sb, rows)
			if !errors.Is(err, failure) {
				t.Errorf("err = %v, want the second call's error", err)
			}
			if got[0].State != rowCommandFinished || got[len(got)-1].State != rowCommandRunning {
				t.Errorf("states = %q first and %q last, want finished and running", got[0].State, got[len(got)-1].State)
			}
		})
	})
}

// TestRefreshAcrossTenants checks that refresh lands ended commands whatever
// tenant context the caller has: cross-tenant, none or another tenant's.
func TestRefreshAcrossTenants(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		contexts := map[string]func(h *refreshHarness) context.Context{
			"cross tenant": func(h *refreshHarness) context.Context { return tenant.CrossTenant(t.Context()) },
			"no tenant":    func(h *refreshHarness) context.Context { return t.Context() },
			"other tenant": func(h *refreshHarness) context.Context { return h.database.enter(t, "other") },
		}
		for name, contextOf := range contexts {
			t.Run(name, func(t *testing.T) {
				h := newRefreshHarness(t, e)
				sb := h.seedSandbox(t, "acme", refreshSandboxID, rowStateRunning)
				rows := h.seedCommands(t, sb, refreshCmdA)
				h.answering(t, func(req wire.StatusRequest) []wire.CommandStatus {
					return answerAll(req, map[string]wire.CommandStatus{
						refreshCmdA: endedStatus(refreshCmdA, "exited", 7, time.Now()),
					})
				})
				got, err := h.refresher.refresh(contextOf(h), sb, rows)
				if err != nil {
					t.Fatalf("refresh: %v", err)
				}
				if got[0].State != rowCommandFinished || got[0].ExitCode != 7 {
					t.Errorf("returned row = %+v, want finished with exit code 7", got[0])
				}
				if stored := h.stored(t, refreshCmdA); stored.State != rowCommandFinished || stored.ExitCode != 7 {
					t.Errorf("stored row = %+v", stored)
				}
			})
		}
	})
}
