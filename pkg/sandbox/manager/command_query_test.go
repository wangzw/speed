package manager

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"testing"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/vislake/speed/pkg/sandbox"
	"github.com/vislake/speed/pkg/tenant"
)

// commandQueryTestManager is a manager on a real database whose refresher is a
// fakeRefresher and whose meter is read by reader.
type commandQueryTestManager struct {
	m         *manager
	database  sandboxDatabase
	refresher *fakeRefresher
	reader    *sdkmetric.ManualReader
}

func newCommandQueryTestManager(t *testing.T, e engine) commandQueryTestManager {
	t.Helper()
	database := openSandboxDatabase(t, e)
	reader, meter := readerFor(t)
	m, err := newManager(deps{
		DB:       database.DB(),
		Dialect:  database.Dialect(),
		Runtime:  &fakeRuntime{},
		Tunables: newFakeTunables(),
		Logger:   slog.New(slog.DiscardHandler),
		Meter:    meter,
		Catalog:  fakeCatalog{},
	})
	if err != nil {
		t.Fatalf("building the manager: %v", err)
	}
	refresher := &fakeRefresher{}
	m.refresher = refresher
	return commandQueryTestManager{m: m, database: database, refresher: refresher, reader: reader}
}

// seedSandbox inserts a sandbox row of the tenant in the state.
func (q commandQueryTestManager) seedSandbox(t *testing.T, tenantID, sandboxID, state string) sandboxRow {
	t.Helper()
	sb := tablesSandboxRow(t, sandboxID, tablesDeclaration())
	sb.TenantID = tenant.ID(tenantID)
	sb.IdempotencyKey = nil
	sb.State = state
	if err := q.database.session(t).Create(&sb).Error; err != nil {
		t.Fatalf("seeding sandbox %s: %v", sandboxID, err)
	}
	return sb
}

// seedCommand inserts a command of the sandbox in the state.
func (q commandQueryTestManager) seedCommand(t *testing.T, sb sandboxRow, commandID, state string) commandRow {
	t.Helper()
	return q.seedKeyedCommand(t, sb, commandID, state, "")
}

// seedKeyedCommand inserts a command of the sandbox in the state, holding the
// idempotency key when it is not empty.
func (q commandQueryTestManager) seedKeyedCommand(t *testing.T, sb sandboxRow, commandID, state, key string) commandRow {
	t.Helper()
	cmd := tablesCommandRow(t, commandID, sb.ID,
		sandbox.CommandSpec{IdempotencyKey: key, Argv: []string{"echo", commandID}, Dir: "/work"})
	cmd.TenantID = sb.TenantID
	cmd.State = state
	if state == rowCommandFinished {
		finished := cmd.StartedAt + 1000
		cmd.FinishedAt = &finished
		cmd.Reason = string(sandbox.ReasonExited)
	}
	if err := q.database.session(t).Create(&cmd).Error; err != nil {
		t.Fatalf("seeding command %s: %v", commandID, err)
	}
	return cmd
}

// operations returns the count sandbox.operations holds for the method and
// outcome.
func (q commandQueryTestManager) operations(t *testing.T, method, outcome string) int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := q.reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("collecting metrics: %v", err)
	}
	var total int64
	for _, scope := range rm.ScopeMetrics {
		for _, metrics := range scope.Metrics {
			sum, ok := metrics.Data.(metricdata.Sum[int64])
			if metrics.Name != "sandbox.operations" || !ok {
				continue
			}
			for _, p := range sum.DataPoints {
				op, _ := p.Attributes.Value("operation")
				oc, _ := p.Attributes.Value("outcome")
				if op.AsString() == method && oc.AsString() == outcome {
					total += p.Value
				}
			}
		}
	}
	return total
}

func commandIDs(cmds []sandbox.Command) []string {
	ids := make([]string, len(cmds))
	for i, c := range cmds {
		ids[i] = c.ID
	}
	return ids
}

const (
	commandQueryCmdA = "11111111-1111-7111-8111-111111111111"
	commandQueryCmdB = "22222222-2222-7222-8222-222222222222"
	commandQueryCmdC = "33333333-3333-7333-8333-333333333333"
	commandQueryCmdD = "44444444-4444-7444-8444-444444444444"
)

// TestCommandReturnsStoredRow checks that Command returns the stored row of
// a finished command, with its argv decrypted, without asking the supervisor
// to refresh it.
func TestCommandReturnsStoredRow(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		q := newCommandQueryTestManager(t, e)
		sb := q.seedSandbox(t, "acme", "sbx-live", rowStateRunning)
		q.seedCommand(t, sb, commandQueryCmdA, rowCommandFinished)

		got, err := q.m.Command(q.database.enter(t, "acme"), commandQueryCmdA)
		if err != nil {
			t.Fatalf("Command: %v", err)
		}
		if got.ID != commandQueryCmdA || got.State != sandbox.CommandFinished || !slices.Equal(got.Argv, []string{"echo", commandQueryCmdA}) {
			t.Errorf("Command = %+v, want the finished command with its argv", got)
		}
		if n := len(q.refresher.refreshCalls.all()); n != 0 {
			t.Errorf("a finished command was refreshed %d times", n)
		}
		if n := q.operations(t, "Command", "ok"); n != 1 {
			t.Errorf("Command ok operations = %d, want 1", n)
		}
	})
}

// TestCommandRefreshesRunningRow checks that Command refreshes a running
// command through the supervisor and returns the refreshed row with its argv
// decrypted.
func TestCommandRefreshesRunningRow(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		q := newCommandQueryTestManager(t, e)
		sb := q.seedSandbox(t, "acme", "sbx-live", rowStateRunning)
		q.seedCommand(t, sb, commandQueryCmdA, rowCommandRunning)
		q.refresher.refreshFn = func(_ context.Context, _ sandboxRow, running []commandRow) ([]commandRow, error) {
			out := slices.Clone(running)
			out[0].State = rowCommandFinished
			out[0].ExitCode = 7
			return out, nil
		}

		got, err := q.m.Command(q.database.enter(t, "acme"), commandQueryCmdA)
		if err != nil {
			t.Fatalf("Command: %v", err)
		}
		if got.State != sandbox.CommandFinished || got.ExitCode != 7 || len(got.Argv) != 2 {
			t.Errorf("Command = %+v, want the refreshed row with its decrypted argv", got)
		}
		calls := q.refresher.refreshCalls.all()
		if len(calls) != 1 || calls[0].Sandbox.ID != "sbx-live" || len(calls[0].Running) != 1 || calls[0].Running[0].ID != commandQueryCmdA {
			t.Errorf("refresh calls = %+v, want one for sbx-live with the one command", calls)
		}
	})
}

// TestCommandKeepsStoredRowWhenRefreshFails checks that Command answers the
// stored row without an error when refreshing it fails, whatever the
// failure.
func TestCommandKeepsStoredRowWhenRefreshFails(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		for _, failure := range []error{sandbox.ErrSandboxBusy, sandbox.ErrRuntimeUnavailable} {
			t.Run(failure.Error(), func(t *testing.T) {
				q := newCommandQueryTestManager(t, e)
				sb := q.seedSandbox(t, "acme", "sbx-live", rowStateRunning)
				q.seedCommand(t, sb, commandQueryCmdA, rowCommandRunning)
				q.refresher.refreshFn = func(_ context.Context, _ sandboxRow, running []commandRow) ([]commandRow, error) {
					return running, fmt.Errorf("refresh: %w", failure)
				}

				got, err := q.m.Command(q.database.enter(t, "acme"), commandQueryCmdA)
				if err != nil {
					t.Fatalf("Command: %v, want the stored row without an error", err)
				}
				if got.State != sandbox.CommandRunning {
					t.Errorf("state = %q, want running", got.State)
				}
				if n := q.operations(t, "Command", "ok"); n != 1 {
					t.Errorf("Command ok operations = %d, want 1", n)
				}
			})
		}
	})
}

// TestCommandSkipsRefreshForSuspendedSandbox checks that Command answers the
// stored row of a command in a suspended sandbox without trying to refresh
// it.
func TestCommandSkipsRefreshForSuspendedSandbox(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		q := newCommandQueryTestManager(t, e)
		sb := q.seedSandbox(t, "acme", "sbx-susp", rowStateSuspended)
		q.seedCommand(t, sb, commandQueryCmdA, rowCommandRunning)

		got, err := q.m.Command(q.database.enter(t, "acme"), commandQueryCmdA)
		if err != nil || got.State != sandbox.CommandRunning {
			t.Fatalf("Command = %+v, %v; want the stored running row", got, err)
		}
		if n := len(q.refresher.refreshCalls.all()); n != 0 {
			t.Errorf("a suspended sandbox's command was refreshed %d times", n)
		}
	})
}

// TestCommandHidesInvisible checks that Command answers command not found
// for an unknown command, one in a destroyed sandbox or one of another
// tenant, without refreshing it.
func TestCommandHidesInvisible(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		q := newCommandQueryTestManager(t, e)
		live := q.seedSandbox(t, "acme", "sbx-live", rowStateRunning)
		tomb := q.seedSandbox(t, "acme", "sbx-tomb", rowStateDestroyed)
		other := q.seedSandbox(t, "other", "sbx-other", rowStateRunning)
		q.seedCommand(t, live, commandQueryCmdA, rowCommandRunning)
		q.seedCommand(t, tomb, commandQueryCmdB, rowCommandRunning)
		q.seedCommand(t, other, commandQueryCmdC, rowCommandRunning)

		ctx := q.database.enter(t, "acme")
		for name, id := range map[string]string{"unknown": commandQueryCmdD, "tombstone": commandQueryCmdB, "other tenant": commandQueryCmdC} {
			if _, err := q.m.Command(ctx, id); !errors.Is(err, sandbox.ErrCommandNotFound) {
				t.Errorf("%s: err = %v, want ErrCommandNotFound", name, err)
			}
		}
		if n := q.operations(t, "Command", "ErrCommandNotFound"); n != 3 {
			t.Errorf("Command ErrCommandNotFound operations = %d, want 3", n)
		}
		if n := len(q.refresher.refreshCalls.all()); n != 0 {
			t.Errorf("an invisible command was refreshed %d times", n)
		}
	})
}

// TestCommandsPages checks that Commands lists commands by ascending ID,
// pages through them with Limit and After, filters by state, and returns
// argv decrypted.
func TestCommandsPages(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		q := newCommandQueryTestManager(t, e)
		sb := q.seedSandbox(t, "acme", "sbx-susp", rowStateSuspended)
		other := q.seedSandbox(t, "acme", "sbx-else", rowStateSuspended)
		q.seedCommand(t, sb, commandQueryCmdC, rowCommandFinished)
		q.seedCommand(t, sb, commandQueryCmdA, rowCommandRunning)
		q.seedCommand(t, sb, commandQueryCmdD, rowCommandFinished)
		q.seedCommand(t, sb, commandQueryCmdB, rowCommandRunning)
		q.seedCommand(t, other, "55555555-5555-7555-8555-555555555555", rowCommandRunning)
		ctx := q.database.enter(t, "acme")

		list := func(query sandbox.CommandQuery) []string {
			t.Helper()
			got, err := q.m.Commands(ctx, "sbx-susp", query)
			if err != nil {
				t.Fatalf("Commands(%+v): %v", query, err)
			}
			return commandIDs(got)
		}
		if got := list(sandbox.CommandQuery{}); !slices.Equal(got, []string{commandQueryCmdA, commandQueryCmdB, commandQueryCmdC, commandQueryCmdD}) {
			t.Errorf("all = %v, want the four commands by ascending id", got)
		}
		if got := list(sandbox.CommandQuery{Limit: 2}); !slices.Equal(got, []string{commandQueryCmdA, commandQueryCmdB}) {
			t.Errorf("first page = %v", got)
		}
		if got := list(sandbox.CommandQuery{Limit: 2, After: commandQueryCmdB}); !slices.Equal(got, []string{commandQueryCmdC, commandQueryCmdD}) {
			t.Errorf("second page = %v", got)
		}
		if got := list(sandbox.CommandQuery{After: commandQueryCmdD}); len(got) != 0 {
			t.Errorf("page after the last = %v, want none", got)
		}
		if got := list(sandbox.CommandQuery{State: sandbox.CommandFinished}); !slices.Equal(got, []string{commandQueryCmdC, commandQueryCmdD}) {
			t.Errorf("finished = %v", got)
		}
		if got := list(sandbox.CommandQuery{State: sandbox.CommandRunning, Limit: 1, After: commandQueryCmdA}); !slices.Equal(got, []string{commandQueryCmdB}) {
			t.Errorf("running after A = %v", got)
		}
		got, err := q.m.Commands(ctx, "sbx-susp", sandbox.CommandQuery{Limit: 1})
		if err != nil || len(got) != 1 || len(got[0].Argv) != 2 {
			t.Errorf("Commands = %+v, %v; want decrypted argv", got, err)
		}
		if n := q.operations(t, "Commands", "ok"); n != 7 {
			t.Errorf("Commands ok operations = %d, want 7", n)
		}
	})
}

// TestCommandsPageLimits checks that Commands applies the default page size
// when Limit is zero and caps larger limits at the maximum.
func TestCommandsPageLimits(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		q := newCommandQueryTestManager(t, e)
		sb := q.seedSandbox(t, "acme", "sbx-susp", rowStateSuspended)
		for i := range maxPageLimit + 3 {
			q.seedCommand(t, sb, fmt.Sprintf("00000000-0000-7000-8000-%012d", i), rowCommandFinished)
		}
		ctx := q.database.enter(t, "acme")
		for name, tc := range map[string]struct{ limit, want int }{
			"default":               {limit: 0, want: defaultPageLimit},
			"within the maximum":    {limit: maxPageLimit - 1, want: maxPageLimit - 1},
			"the maximum":           {limit: maxPageLimit, want: maxPageLimit},
			"just over the maximum": {limit: maxPageLimit + 1, want: maxPageLimit},
			"far over the maximum":  {limit: 10 * maxPageLimit, want: maxPageLimit},
		} {
			got, err := q.m.Commands(ctx, "sbx-susp", sandbox.CommandQuery{Limit: tc.limit})
			if err != nil || len(got) != tc.want {
				t.Errorf("%s: Limit %d gave %d rows, %v; want %d", name, tc.limit, len(got), err, tc.want)
			}
		}
	})
}

// TestCommandsRejectsBadQuery checks that Commands rejects a negative limit,
// a malformed After cursor and an unknown state as an invalid request before
// it looks the sandbox up.
func TestCommandsRejectsBadQuery(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		q := newCommandQueryTestManager(t, e)
		ctx := q.database.enter(t, "acme")
		for name, query := range map[string]sandbox.CommandQuery{
			"negative limit": {Limit: -1},
			"bad after":      {After: "not-a-uuid"},
			"upper after":    {After: "AAAAAAAA-1111-7111-8111-111111111111"},
			"bad state":      {State: "lost"},
		} {
			// The sandbox does not exist: validation comes before the lookup.
			if _, err := q.m.Commands(ctx, "sbx-none", query); !errors.Is(err, sandbox.ErrInvalidRequest) {
				t.Errorf("%s: err = %v, want ErrInvalidRequest", name, err)
			}
		}
		if n := q.operations(t, "Commands", "ErrInvalidRequest"); n != 4 {
			t.Errorf("Commands ErrInvalidRequest operations = %d, want 4", n)
		}
	})
}

// TestCommandsRefreshesRunningFirst checks that Commands refreshes the
// running commands of a sandbox before it lists them, keeps the stored rows
// when the refresh fails, and does not refresh a suspended sandbox.
func TestCommandsRefreshesRunningFirst(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		q := newCommandQueryTestManager(t, e)
		sb := q.seedSandbox(t, "acme", "sbx-live", rowStateRunning)
		q.seedCommand(t, sb, commandQueryCmdA, rowCommandRunning)
		q.seedCommand(t, sb, commandQueryCmdB, rowCommandRunning)
		q.seedCommand(t, sb, commandQueryCmdC, rowCommandFinished)
		ctx := q.database.enter(t, "acme")

		// The refresher lands command A as finished in the database.
		q.refresher.refreshFn = func(ctx context.Context, _ sandboxRow, running []commandRow) ([]commandRow, error) {
			err := q.m.db.WithContext(tenant.CrossTenant(ctx)).Model(&commandRow{}).
				Where("id = ?", commandQueryCmdA).Update("state", rowCommandFinished).Error
			return running, err
		}
		got, err := q.m.Commands(ctx, "sbx-live", sandbox.CommandQuery{State: sandbox.CommandRunning})
		if err != nil || !slices.Equal(commandIDs(got), []string{commandQueryCmdB}) {
			t.Fatalf("running = %v, %v; want only B after the refresh", commandIDs(got), err)
		}
		calls := q.refresher.refreshCalls.all()
		if len(calls) != 1 || calls[0].Sandbox.ID != "sbx-live" || len(calls[0].Running) != 2 {
			t.Fatalf("refresh calls = %+v, want one call with both running commands", calls)
		}
		if calls[0].Running[0].ID != commandQueryCmdA || calls[0].Running[1].ID != commandQueryCmdB {
			t.Errorf("refresh got commands %s, %s; want A then B", calls[0].Running[0].ID, calls[0].Running[1].ID)
		}
		if calls[0].Running[0].Argv != "" || calls[0].Running[0].Dir != "" {
			t.Error("the rows handed to refresh carry encrypted columns")
		}
		if got, err = q.m.Commands(ctx, "sbx-live", sandbox.CommandQuery{State: sandbox.CommandFinished}); err != nil ||
			!slices.Equal(commandIDs(got), []string{commandQueryCmdA, commandQueryCmdC}) {
			t.Errorf("finished = %v, %v; want A and C", commandIDs(got), err)
		}

		// A failing refresh still returns the stored rows.
		q.refresher.refreshFn = func(_ context.Context, _ sandboxRow, running []commandRow) ([]commandRow, error) {
			return running, sandbox.ErrRuntimeUnavailable
		}
		if got, err = q.m.Commands(ctx, "sbx-live", sandbox.CommandQuery{State: sandbox.CommandRunning}); err != nil ||
			!slices.Equal(commandIDs(got), []string{commandQueryCmdB}) {
			t.Errorf("running after a failed refresh = %v, %v; want B", commandIDs(got), err)
		}

		// A suspended sandbox is not asked.
		susp := q.seedSandbox(t, "acme", "sbx-susp", rowStateSuspended)
		q.seedCommand(t, susp, commandQueryCmdD, rowCommandRunning)
		before := len(q.refresher.refreshCalls.all())
		if got, err = q.m.Commands(ctx, "sbx-susp", sandbox.CommandQuery{}); err != nil || len(got) != 1 {
			t.Errorf("suspended Commands = %v, %v; want one row", commandIDs(got), err)
		}
		if after := len(q.refresher.refreshCalls.all()); after != before {
			t.Errorf("a suspended sandbox was refreshed (%d calls, was %d)", after, before)
		}
	})
}

// TestCommandsHidesInvisibleSandbox checks that Commands answers sandbox not
// found for an unknown sandbox, a destroyed one or one of another tenant.
func TestCommandsHidesInvisibleSandbox(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		q := newCommandQueryTestManager(t, e)
		q.seedSandbox(t, "acme", "sbx-tomb", rowStateDestroyed)
		q.seedSandbox(t, "other", "sbx-other", rowStateRunning)
		ctx := q.database.enter(t, "acme")
		for name, id := range map[string]string{"unknown": "sbx-none", "tombstone": "sbx-tomb", "other tenant": "sbx-other"} {
			if _, err := q.m.Commands(ctx, id, sandbox.CommandQuery{}); !errors.Is(err, sandbox.ErrSandboxNotFound) {
				t.Errorf("%s: err = %v, want ErrSandboxNotFound", name, err)
			}
		}
		if n := q.operations(t, "Commands", "ErrSandboxNotFound"); n != 3 {
			t.Errorf("Commands ErrSandboxNotFound operations = %d, want 3", n)
		}
	})
}

// TestCommandsByKeyReturnsTheHolder checks that Commands with an idempotency
// key returns only the command of the sandbox that holds it, with Limit and
// After still applied.
func TestCommandsByKeyReturnsTheHolder(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		q := newCommandQueryTestManager(t, e)
		sb := q.seedSandbox(t, "acme", "sbx-susp", rowStateSuspended)
		q.seedKeyedCommand(t, sb, commandQueryCmdA, rowCommandFinished, "key-a")
		q.seedKeyedCommand(t, sb, commandQueryCmdB, rowCommandRunning, "key-b")
		q.seedCommand(t, sb, commandQueryCmdC, rowCommandRunning)
		ctx := q.database.enter(t, "acme")

		got, err := q.m.Commands(ctx, "sbx-susp", sandbox.CommandQuery{IdempotencyKey: "key-b"})
		if err != nil || !slices.Equal(commandIDs(got), []string{commandQueryCmdB}) {
			t.Fatalf("by key-b = %v, %v; want only B", commandIDs(got), err)
		}
		if got[0].IdempotencyKey != "key-b" || len(got[0].Argv) != 2 {
			t.Errorf("by key-b = %+v, want B's key and decrypted argv", got[0])
		}
		if got, err = q.m.Commands(ctx, "sbx-susp", sandbox.CommandQuery{IdempotencyKey: "key-b", After: commandQueryCmdB}); err != nil || len(got) != 0 {
			t.Errorf("by key-b after B = %v, %v; want none", commandIDs(got), err)
		}
		if got, err = q.m.Commands(ctx, "sbx-susp", sandbox.CommandQuery{IdempotencyKey: "key-a", Limit: 1}); err != nil ||
			!slices.Equal(commandIDs(got), []string{commandQueryCmdA}) {
			t.Errorf("by key-a = %v, %v; want only A", commandIDs(got), err)
		}
	})
}

// TestCommandsByKeyAnswersEmptyWhenNoneHoldsIt checks that Commands with a key
// no command of the sandbox holds returns an empty list and no error, even
// when a command of another sandbox holds that key.
func TestCommandsByKeyAnswersEmptyWhenNoneHoldsIt(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		q := newCommandQueryTestManager(t, e)
		sb := q.seedSandbox(t, "acme", "sbx-susp", rowStateSuspended)
		other := q.seedSandbox(t, "acme", "sbx-else", rowStateSuspended)
		q.seedKeyedCommand(t, sb, commandQueryCmdA, rowCommandFinished, "key-a")
		q.seedKeyedCommand(t, other, commandQueryCmdB, rowCommandFinished, "key-elsewhere")
		ctx := q.database.enter(t, "acme")

		for _, key := range []string{"key-unheld", "key-elsewhere"} {
			got, err := q.m.Commands(ctx, "sbx-susp", sandbox.CommandQuery{IdempotencyKey: key})
			if err != nil || len(got) != 0 {
				t.Errorf("by %s = %v, %v; want an empty list and no error", key, commandIDs(got), err)
			}
		}
	})
}

// TestCommandsByKeyCombinesWithState checks that a key and a state filter
// both apply: the holder is returned only when it is in the state asked for.
func TestCommandsByKeyCombinesWithState(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		q := newCommandQueryTestManager(t, e)
		sb := q.seedSandbox(t, "acme", "sbx-susp", rowStateSuspended)
		q.seedKeyedCommand(t, sb, commandQueryCmdA, rowCommandFinished, "key-a")
		q.seedCommand(t, sb, commandQueryCmdB, rowCommandRunning)
		q.seedCommand(t, sb, commandQueryCmdC, rowCommandFinished)
		ctx := q.database.enter(t, "acme")

		got, err := q.m.Commands(ctx, "sbx-susp", sandbox.CommandQuery{IdempotencyKey: "key-a", State: sandbox.CommandRunning})
		if err != nil || len(got) != 0 {
			t.Errorf("by key-a, running = %v, %v; want none", commandIDs(got), err)
		}
		got, err = q.m.Commands(ctx, "sbx-susp", sandbox.CommandQuery{IdempotencyKey: "key-a", State: sandbox.CommandFinished})
		if err != nil || !slices.Equal(commandIDs(got), []string{commandQueryCmdA}) {
			t.Errorf("by key-a, finished = %v, %v; want only A", commandIDs(got), err)
		}
	})
}

// TestCommandsByKeyRefreshesOnlyTheMatch checks that Commands with a key on a
// running sandbox asks the supervisor only about the running command that
// holds the key, and asks nothing when no running command holds it.
func TestCommandsByKeyRefreshesOnlyTheMatch(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		q := newCommandQueryTestManager(t, e)
		sb := q.seedSandbox(t, "acme", "sbx-live", rowStateRunning)
		q.seedKeyedCommand(t, sb, commandQueryCmdA, rowCommandRunning, "key-a")
		q.seedKeyedCommand(t, sb, commandQueryCmdB, rowCommandRunning, "key-b")
		q.seedKeyedCommand(t, sb, commandQueryCmdC, rowCommandFinished, "key-c")
		ctx := q.database.enter(t, "acme")

		got, err := q.m.Commands(ctx, "sbx-live", sandbox.CommandQuery{IdempotencyKey: "key-b"})
		if err != nil || !slices.Equal(commandIDs(got), []string{commandQueryCmdB}) {
			t.Fatalf("by key-b = %v, %v; want only B", commandIDs(got), err)
		}
		calls := q.refresher.refreshCalls.all()
		if len(calls) != 1 || len(calls[0].Running) != 1 || calls[0].Running[0].ID != commandQueryCmdB {
			t.Fatalf("refresh calls = %+v, want one call with only B", calls)
		}

		for _, key := range []string{"key-c", "key-unheld"} {
			if _, err = q.m.Commands(ctx, "sbx-live", sandbox.CommandQuery{IdempotencyKey: key}); err != nil {
				t.Fatalf("by %s: %v", key, err)
			}
		}
		if n := len(q.refresher.refreshCalls.all()); n != 1 {
			t.Errorf("refresh calls = %d after keys no running command holds, want still 1", n)
		}
	})
}

// TestCommandsByKeyStartsNothing checks that a query by a key, held or not,
// on a running sandbox calls no backend Exec and adds no command row.
func TestCommandsByKeyStartsNothing(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		q := newCommandQueryTestManager(t, e)
		sb := q.seedSandbox(t, "acme", "sbx-live", rowStateRunning)
		q.seedKeyedCommand(t, sb, commandQueryCmdA, rowCommandRunning, "key-a")
		ctx := q.database.enter(t, "acme")
		count := func() int64 {
			t.Helper()
			var n int64
			if err := q.database.session(t).Model(&commandRow{}).Count(&n).Error; err != nil {
				t.Fatalf("counting command rows: %v", err)
			}
			return n
		}
		before := count()

		for _, key := range []string{"key-a", "key-unheld"} {
			if _, err := q.m.Commands(ctx, "sbx-live", sandbox.CommandQuery{IdempotencyKey: key}); err != nil {
				t.Fatalf("by %s: %v", key, err)
			}
		}
		if calls := q.m.runtime.(*fakeRuntime).execCalls.all(); len(calls) != 0 {
			t.Errorf("the queries made %d Exec calls, want none", len(calls))
		}
		if after := count(); after != before {
			t.Errorf("command rows = %d after the queries, want %d", after, before)
		}
	})
}
