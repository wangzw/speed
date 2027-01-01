package db

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/event"
	"github.com/vislake/speed/pkg/jobs"
	"github.com/vislake/speed/pkg/log"
	"github.com/vislake/speed/pkg/settings"
	"github.com/vislake/speed/pkg/tenant"
)

// loud keeps the lines a jobs module logged at Warn or above; another module's
// records, such as the database's slow-statement warning, are not this test's.
func loud(lines []string) []string {
	var out []string
	for _, line := range lines {
		var record map[string]any
		if json.Unmarshal([]byte(line), &record) != nil {
			continue
		}
		module, _ := record[log.ModuleAttrKey].(string)
		level, _ := record[slog.LevelKey].(string)
		if strings.HasPrefix(module, "jobs.") && (strings.HasPrefix(level, "WARN") || strings.HasPrefix(level, "ERROR")) {
			out = append(out, line)
		}
	}
	return out
}

func capturing(buf *bytes.Buffer) *slog.Logger {
	return slog.New(slog.NewJSONHandler(buf, nil)).With(log.ModuleAttrKey, ModuleName)
}

type stubBus struct {
	event.Bus
	publish func(context.Context) error
}

func (b stubBus) Publish(ctx context.Context, _ event.Event) error { return b.publish(ctx) }

type cancellingRoster struct {
	tenant.Catalog
	cancel context.CancelFunc
}

func (r cancellingRoster) Enter(ctx context.Context, _ tenant.ID) (context.Context, error) {
	r.cancel()
	return ctx, ctx.Err()
}

// enteringRoster lets a tenant entry through and then reports what after
// returns, running after between the entry and the handler.
type enteringRoster struct {
	tenant.Catalog
	after func() error
}

func (r enteringRoster) Enter(ctx context.Context, id tenant.ID) (context.Context, error) {
	entered, err := r.Catalog.Enter(ctx, id)
	if err != nil {
		return entered, err
	}
	return entered, r.after()
}

type hookedStore struct {
	*queueStore
	key  string
	hook func()
}

func (s hookedStore) Get(layer settings.Layer, key string, target any) error {
	if key == s.key {
		s.hook()
	}
	return s.queueStore.Get(layer, key, target)
}

// TestAnExecutionTheStopCancelsIsGivenBack checks that an execution the stop
// cancels once its grace runs out is given back with its attempts unchanged, not
// dead-lettered and with no terminal event, logging nothing above Debug beyond
// the stop's own report of the grace running out.
func TestAnExecutionTheStopCancelsIsGivenBack(t *testing.T) {
	cases := []struct {
		name       string
		status     jobs.Status
		attempts   int
		maxRetries int
	}{
		{"a job that never ran, with no retries", jobs.StatusPending, 0, 0},
		{"a job that failed up to its retry limit", jobs.StatusRetrying, 2, 2},
	}
	for _, e := range engines {
		for _, tc := range cases {
			t.Run(e.name+"/"+tc.name, func(t *testing.T) {
				rec := &recorder{typ: jobType, hold: func(int) <-chan struct{} { return make(chan struct{}) }}
				events := &sink{}
				var logPath string
				e.on(t, host{
					bus:     true,
					jobs:    withJobs(map[string]any{workersItem: 1, shutdownGraceItem: "50ms"}),
					logFile: &logPath,
					extra:   []core.Module{consumer(rec), events.module()},
				}).drive(t, func(_ context.Context, reg *core.Registry) error {
					id, err := queueOf(t, reg).Enqueue(tenantCtx(t, reg, "acme"), jobs.Task{Type: jobType},
						jobs.WithScheduledAt(time.Now().Add(time.Hour)), jobs.WithMaxRetries(tc.maxRetries))
					if err != nil {
						t.Errorf("enqueuing the job: %v", err)
						return errCaseFailed
					}
					update(t, reg, "UPDATE jobs SET status = ?, attempts = ?, available_at = ? WHERE id = ?",
						string(tc.status), tc.attempts, dbNowMilli(t, reg), string(id))
					if !eventually(func() bool { return rec.called() == 1 }) {
						t.Errorf("the job was never handed to its handler")
						return errCaseFailed
					}
					if err := product(t, reg).stop(context.Background()); err != nil {
						t.Errorf("stopping the queue: %v", err)
					}
					got := stateOf(t, reg, id)
					if got.status != string(tc.status) || got.attempts != tc.attempts || got.claimedBy != "" ||
						got.available > dbNowMilli(t, reg) || got.published != nil {
						t.Errorf("the row is %+v, want it %s at %d attempts, unclaimed, due at once and owing "+
							"no event", got, tc.status, tc.attempts)
					}
					if n := len(events.events()); n != 0 {
						t.Errorf("the stop published %d terminal events, want none", n)
					}
					for _, line := range loud(logLines(t, logPath)) {
						if !strings.Contains(line, "grace ran out") {
							t.Errorf("the stop logged %s", line)
						}
					}
					return nil
				})
			})
		}
	}
}

// TestAnExecutionTheStopCancelsAfterItsTenantEntryIsGivenBackUnrun checks that an
// execution whose work the stop cancels once its tenant entry succeeded is given
// back without a handler being called, whether its type has one or not, logging
// nothing above Debug, while on a live work context, on one past its deadline,
// or after an entry failing with an error that carries a cancellation the
// execution goes on to run or fail.
func TestAnExecutionTheStopCancelsAfterItsTenantEntryIsGivenBackUnrun(t *testing.T) {
	w := &worker{token: "this-executor"}
	row := claimed{ID: "j1", Tenant: "acme", Type: jobType, MaxRetries: 3, TimeoutMS: 300000}
	stop := func(p *queue) error { p.cancelWork(); return nil }
	live := func(*queue) error { return nil }
	givenBack := state{status: string(jobs.StatusPending)}
	failed := state{status: string(jobs.StatusRetrying), attempts: 1}
	cases := []struct {
		name    string
		handled bool
		after   func(p *queue) error
		calls   int
		want    state
	}{
		{"the stop cancels the work", true, stop, 0, givenBack},
		{"the stop cancels the work of a type with no handler", false, stop, 0, givenBack},
		{"the work stays live", true, live, 1, state{status: string(jobs.StatusSucceeded), attempts: 1}},
		{"the work stays live for a type with no handler", false, live, 0, failed},
		{"the work passes its deadline", true, func(p *queue) error {
			p.work, p.cancelWork = context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
			return nil
		}, 1, state{status: string(jobs.StatusRunning), claimedBy: w.token}},
		{"the entry fails with an error carrying a cancellation", true, func(*queue) error {
			return fmt.Errorf("the roster gave up: %w", context.Canceled)
		}, 0, failed},
	}
	for _, e := range engines {
		for _, tc := range cases {
			t.Run(e.name+"/"+tc.name, func(t *testing.T) {
				rec := &recorder{typ: jobType}
				var extra []core.Module
				if tc.handled {
					extra = append(extra, consumer(rec))
				}
				e.on(t, host{depth: core.StageInit, jobs: quickJobs(), extra: extra}).
					drive(t, func(_ context.Context, reg *core.Registry) error {
						p := product(t, reg)
						tenantCtx(t, reg, row.Tenant)
						insertJob(t, reg, row.ID, string(jobs.StatusRunning), w.token, 0)
						var logged bytes.Buffer
						p.logger = capturing(&logged)
						p.catalog = enteringRoster{p.catalog, func() error { return tc.after(p) }}
						p.execute(w, row)
						if n := rec.called(); n != tc.calls {
							t.Errorf("the handler was called %d times, want %d", n, tc.calls)
						}
						got := stateOf(t, reg, jobs.JobID(row.ID))
						if got.status != tc.want.status || got.attempts != tc.want.attempts ||
							got.claimedBy != tc.want.claimedBy {
							t.Errorf("the row is %+v, want it %s at %d attempts, claimed by %q", got, tc.want.status,
								tc.want.attempts, tc.want.claimedBy)
						}
						if tc.want.status != string(jobs.StatusPending) {
							return nil
						}
						for _, line := range loud(strings.Split(logged.String(), "\n")) {
							t.Errorf("the execution logged %s", line)
						}
						return nil
					})
			})
		}
	}
}

// TestAHandlerErrorWrappingCancellationIsAFailure checks that a handler error
// wrapping context.Canceled, returned while the execution's context is live, is
// settled as a failed attempt.
func TestAHandlerErrorWrappingCancellationIsAFailure(t *testing.T) {
	rec := &recorder{typ: jobType, fail: func(int, *jobs.Job) error {
		return fmt.Errorf("the upstream call gave up: %w", context.Canceled)
	}}
	engines[0].on(t, host{
		jobs:  withJobs(map[string]any{retryBaseItem: "1h", retryMaxItem: "1h"}),
		extra: []core.Module{consumer(rec)},
	}).drive(t, func(_ context.Context, reg *core.Registry) error {
		id, err := queueOf(t, reg).Enqueue(tenantCtx(t, reg, "acme"), jobs.Task{Type: jobType})
		if err != nil {
			t.Errorf("enqueuing the job: %v", err)
			return errCaseFailed
		}
		if !eventually(func() bool { return stateOf(t, reg, id).status == string(jobs.StatusRetrying) }) {
			t.Errorf("the job is %q, want the handler's error taken as a failure", stateOf(t, reg, id).status)
			return errCaseFailed
		}
		if got := stateOf(t, reg, id); got.attempts != 1 || !strings.Contains(got.error, "gave up") {
			t.Errorf("the row is %+v, want one failed attempt recording the handler's error", got)
		}
		return nil
	})
}

// TestWorkTheStopCancelsLogsNoFailure checks that a step of an executor's pass
// failing because the stop cancelled the executors' work logs nothing above
// Debug, counts no failed pass and gives back the row it was executing unless
// another executor took it over.
func TestWorkTheStopCancelsLogsNoFailure(t *testing.T) {
	w := &worker{token: "this-executor"}
	row := claimed{ID: "j1", Tenant: "acme", Type: jobType, MaxRetries: 3, TimeoutMS: 300000}
	var cutDuringHandle func()
	rec := &recorder{typ: jobType, fail: func(int, *jobs.Job) error { cutDuringHandle(); return nil }}
	notFailed := func(t *testing.T, p *queue) {
		t.Helper()
		if _, failed := p.pass(w); failed {
			t.Errorf("the pass counted a failure")
		}
	}
	givenBack := func(t *testing.T, reg *core.Registry, p *queue) {
		t.Helper()
		p.execute(w, row)
		if got := stateOf(t, reg, jobs.JobID(row.ID)); got.status != string(jobs.StatusPending) || got.claimedBy != "" {
			t.Errorf("the row is %+v, want it given back as pending", got)
		}
	}
	cases := []struct {
		name string
		run  func(t *testing.T, reg *core.Registry, p *queue)
	}{
		{"reading when the next job falls due", func(t *testing.T, _ *core.Registry, p *queue) {
			p.cancelWork()
			notFailed(t, p)
		}},
		{"claiming the due jobs", func(t *testing.T, _ *core.Registry, p *queue) {
			p.tuned = newSettingsReader(hookedStore{newQueueStore(runtimeRows(t, quickJobs())), leasePath, p.cancelWork})
			notFailed(t, p)
		}},
		{"reading whether a claimed job was cancelled", func(t *testing.T, reg *core.Registry, p *queue) {
			p.cancelWork()
			givenBack(t, reg, p)
		}},
		{"entering the job's tenant", func(t *testing.T, reg *core.Registry, p *queue) {
			p.catalog = cancellingRoster{p.catalog, p.cancelWork}
			givenBack(t, reg, p)
		}},
		{"running the job's handler", func(t *testing.T, reg *core.Registry, p *queue) {
			tenantCtx(t, reg, row.Tenant)
			cutDuringHandle = p.cancelWork
			givenBack(t, reg, p)
		}},
		{"giving back a row another executor took over", func(t *testing.T, reg *core.Registry, p *queue) {
			p.catalog = cancellingRoster{p.catalog, func() {
				update(t, reg, "UPDATE jobs SET claimed_by = ? WHERE id = ?", "other-executor", row.ID)
				p.cancelWork()
			}}
			p.execute(w, row)
			if got := stateOf(t, reg, jobs.JobID(row.ID)); got.status != string(jobs.StatusRunning) ||
				got.claimedBy != "other-executor" {
				t.Errorf("the row is %+v, want it left with the executor that took it over", got)
			}
		}},
		{"recording a job's progress", func(_ *testing.T, _ *core.Registry, p *queue) {
			p.cancelWork()
			p.recordProgress(w, row.ID, 50, "half way")
		}},
		{"settling a job", func(_ *testing.T, _ *core.Registry, p *queue) {
			p.cancelWork()
			p.settleSucceeded(w, row, jobs.Result{Data: []byte("done")})
		}},
		{"reading the jobs owing a terminal event", func(_ *testing.T, _ *core.Registry, p *queue) {
			p.bus = stubBus{publish: func(context.Context) error { return nil }}
			p.cancelWork()
			p.republish()
		}},
		{"publishing a terminal event", func(_ *testing.T, _ *core.Registry, p *queue) {
			p.bus = stubBus{publish: func(ctx context.Context) error { return ctx.Err() }}
			p.cancelWork()
			p.publishTerminal(row, jobs.StatusSucceeded)
		}},
		{"recording that a terminal event was published", func(_ *testing.T, _ *core.Registry, p *queue) {
			p.bus = stubBus{publish: func(context.Context) error { p.cancelWork(); return nil }}
			p.publishTerminal(row, jobs.StatusSucceeded)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			engines[0].on(t, host{depth: core.StageInit, jobs: quickJobs(), extra: []core.Module{consumer(rec)}}).
				drive(t, func(_ context.Context, reg *core.Registry) error {
					p := product(t, reg)
					insertJob(t, reg, row.ID, string(jobs.StatusRunning), w.token, 0)
					var logged bytes.Buffer
					p.logger = capturing(&logged)
					tc.run(t, reg, p)
					for _, line := range loud(strings.Split(logged.String(), "\n")) {
						t.Errorf("the step logged %s", line)
					}
					return nil
				})
		})
	}
}

// TestAReadPastItsDeadlineStillFailsThePass checks that a pass whose read fails
// because the work's context passed a deadline, not because the stop cancelled
// it, is still logged at Error and counted as a failure.
func TestAReadPastItsDeadlineStillFailsThePass(t *testing.T) {
	engines[0].on(t, host{depth: core.StageInit, jobs: quickJobs()}).
		drive(t, func(_ context.Context, reg *core.Registry) error {
			p := product(t, reg)
			var logged bytes.Buffer
			p.logger = capturing(&logged)
			p.work, p.cancelWork = context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
			if _, failed := p.pass(&worker{token: "this-executor"}); !failed {
				t.Errorf("the pass counted no failure for a read past its deadline")
			}
			if lines := loud(strings.Split(logged.String(), "\n")); len(lines) != 1 ||
				!strings.Contains(lines[0], `"level":"ERROR"`) {
				t.Errorf("the pass logged %q, want one error", lines)
			}
			return nil
		})
}
