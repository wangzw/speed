package db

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

	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/jobs"
	"github.com/vislake/speed/pkg/log"
)

// near reports whether the epoch-millisecond instant got is within five seconds
// of want: the delay is taken on the replica's clock and added to the
// database's, so the two instants differ by the time between and the skew.
func near(got int64, want time.Time) bool {
	d := got - want.UnixMilli()
	return d >= -5000 && d <= 5000
}

// unclaimedAfter waits until the handler has run calls times and the row is
// settled, neither running nor held.
func unclaimedAfter(t *testing.T, reg *core.Registry, rec *recorder, id jobs.JobID, calls int) (state, bool) {
	t.Helper()
	settled := eventually(func() bool {
		got := stateOf(t, reg, id)
		return rec.called() >= calls && got.claimedBy == "" && got.status != string(jobs.StatusRunning)
	})
	return stateOf(t, reg, id), settled
}

func debugCapturing(buf *bytes.Buffer) *slog.Logger {
	handler := slog.NewJSONHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug})
	return slog.New(handler).With(log.ModuleAttrKey, ModuleName)
}

// TestRetryAtReturnsAFirstRunToPendingKeepingZeroAttempts checks that a job that
// never failed and asks to run again at a time goes back to pending, due then,
// with no attempt counted and no error recorded.
func TestRetryAtReturnsAFirstRunToPendingKeepingZeroAttempts(t *testing.T) {
	for _, e := range engines {
		t.Run(e.name, func(t *testing.T) {
			at := time.Now().Add(time.Hour)
			rec := &recorder{typ: jobType, fail: func(int, *jobs.Job) error { return jobs.RetryAt(at) }}
			e.on(t, host{
				jobs:  withJobs(map[string]any{retryBaseItem: "1h", retryMaxItem: "1h"}),
				extra: []core.Module{consumer(rec)},
			}).drive(t, func(_ context.Context, reg *core.Registry) error {
				id, err := queueOf(t, reg).Enqueue(tenantCtx(t, reg, "acme"), jobs.Task{Type: jobType})
				if err != nil {
					t.Errorf("enqueuing the job: %v", err)
					return errCaseFailed
				}
				got, settled := unclaimedAfter(t, reg, rec, id, 1)
				if !settled {
					t.Errorf("the row is %+v after %d runs, want its execution settled", got, rec.called())
					return errCaseFailed
				}
				if got.status != string(jobs.StatusPending) || got.attempts != 0 || got.error != "" {
					t.Errorf("the row is %+v, want it pending at 0 attempts with no error", got)
				}
				if !near(got.available, at) {
					t.Errorf("the job is due at %d, want within 5s of %d", got.available, at.UnixMilli())
				}
				return nil
			})
		})
	}
}

// TestRetryAtReturnsAFailedRunToRetryingKeepingItsAttemptsAndError checks that a
// job that failed before and asks to run again at a time goes back to retrying,
// due then, keeping its attempts and its last failure.
func TestRetryAtReturnsAFailedRunToRetryingKeepingItsAttemptsAndError(t *testing.T) {
	for _, e := range engines {
		t.Run(e.name, func(t *testing.T) {
			at := time.Now().Add(time.Hour)
			rec := &recorder{typ: jobType, fail: func(call int, _ *jobs.Job) error {
				if call == 0 {
					return errors.New("the work failed")
				}
				return jobs.RetryAt(at)
			}}
			e.on(t, host{jobs: quickJobs(), extra: []core.Module{consumer(rec)}}).
				drive(t, func(_ context.Context, reg *core.Registry) error {
					id, err := queueOf(t, reg).Enqueue(tenantCtx(t, reg, "acme"), jobs.Task{Type: jobType})
					if err != nil {
						t.Errorf("enqueuing the job: %v", err)
						return errCaseFailed
					}
					got, settled := unclaimedAfter(t, reg, rec, id, 2)
					if !settled {
						t.Errorf("the row is %+v after %d runs, want its second execution settled", got, rec.called())
						return errCaseFailed
					}
					if got.status != string(jobs.StatusRetrying) || got.attempts != 1 || got.error != "the work failed" {
						t.Errorf("the row is %+v, want it retrying at 1 attempt with the first failure kept", got)
					}
					if !near(got.available, at) {
						t.Errorf("the job is due at %d, want within 5s of %d", got.available, at.UnixMilli())
					}
					return nil
				})
		})
	}
}

// TestRetryAtSpendsNoRetry checks that a job with no retries left asks to run
// again several times and still succeeds, each run handed no counted attempt.
func TestRetryAtSpendsNoRetry(t *testing.T) {
	for _, e := range engines {
		t.Run(e.name, func(t *testing.T) {
			rec := &recorder{typ: jobType, fail: func(call int, job *jobs.Job) error {
				if job.Attempts != 0 {
					t.Errorf("run %d was handed %d attempts, want none counted", call, job.Attempts)
				}
				if call < 3 {
					return jobs.RetryAt(time.Now())
				}
				return nil
			}}
			e.on(t, host{jobs: quickJobs(), extra: []core.Module{consumer(rec)}}).
				drive(t, func(_ context.Context, reg *core.Registry) error {
					id, err := queueOf(t, reg).Enqueue(tenantCtx(t, reg, "acme"), jobs.Task{Type: jobType},
						jobs.WithMaxRetries(0))
					if err != nil {
						t.Errorf("enqueuing the job: %v", err)
						return errCaseFailed
					}
					if !eventually(func() bool { return jobs.Status(stateOf(t, reg, id).status).Terminal() }) {
						t.Errorf("the row is %+v after %d runs, want it terminal", stateOf(t, reg, id), rec.called())
						return errCaseFailed
					}
					if got := stateOf(t, reg, id); got.status != string(jobs.StatusSucceeded) || got.attempts != 1 {
						t.Errorf("the row is %+v, want it succeeded at the one attempt its success counts", got)
					}
					if n := rec.called(); n != 4 {
						t.Errorf("the handler ran %d times, want three runs asking again and the success", n)
					}
					return nil
				})
		})
	}
}

// TestRetryAtInThePastOrZeroIsDueAtOnce checks that a time already past, or the
// zero time, makes the job run again at once rather than after a backoff.
func TestRetryAtInThePastOrZeroIsDueAtOnce(t *testing.T) {
	cases := []struct {
		name string
		at   time.Time
	}{
		{"the zero time", time.Time{}},
		{"a time in the past", time.Now().Add(-time.Hour)},
	}
	for _, e := range engines {
		for _, tc := range cases {
			t.Run(e.name+"/"+tc.name, func(t *testing.T) {
				rec := &recorder{typ: jobType, fail: func(call int, _ *jobs.Job) error {
					if call == 0 {
						return jobs.RetryAt(tc.at)
					}
					return nil
				}}
				e.on(t, host{
					jobs:  withJobs(map[string]any{retryBaseItem: "1h", retryMaxItem: "1h"}),
					extra: []core.Module{consumer(rec)},
				}).drive(t, func(_ context.Context, reg *core.Registry) error {
					id, err := queueOf(t, reg).Enqueue(tenantCtx(t, reg, "acme"), jobs.Task{Type: jobType})
					if err != nil {
						t.Errorf("enqueuing the job: %v", err)
						return errCaseFailed
					}
					if !eventually(func() bool {
						status := stateOf(t, reg, id).status
						return status == string(jobs.StatusSucceeded) || status == string(jobs.StatusRetrying)
					}) {
						t.Errorf("the row is %+v after %d runs, want it run again at once", stateOf(t, reg, id),
							rec.called())
						return errCaseFailed
					}
					if got := stateOf(t, reg, id); got.status != string(jobs.StatusSucceeded) || got.attempts != 1 {
						t.Errorf("the row is %+v, want it run again at once and succeeded at 1 attempt", got)
					}
					if n := rec.called(); n != 2 {
						t.Errorf("the handler ran %d times, want twice", n)
					}
					return nil
				})
			})
		}
	}
}

// TestRetryAtFarInTheFutureDoesNotOverflow checks that a time in the year 9999
// leaves the job pending and due far ahead rather than wrapping around.
func TestRetryAtFarInTheFutureDoesNotOverflow(t *testing.T) {
	for _, e := range engines {
		t.Run(e.name, func(t *testing.T) {
			at := time.Date(9999, time.December, 31, 23, 59, 59, 0, time.UTC)
			rec := &recorder{typ: jobType, fail: func(int, *jobs.Job) error { return jobs.RetryAt(at) }}
			e.on(t, host{
				jobs:  withJobs(map[string]any{retryBaseItem: "1h", retryMaxItem: "1h"}),
				extra: []core.Module{consumer(rec)},
			}).drive(t, func(_ context.Context, reg *core.Registry) error {
				id, err := queueOf(t, reg).Enqueue(tenantCtx(t, reg, "acme"), jobs.Task{Type: jobType})
				if err != nil {
					t.Errorf("enqueuing the job: %v", err)
					return errCaseFailed
				}
				got, settled := unclaimedAfter(t, reg, rec, id, 1)
				if !settled {
					t.Errorf("the row is %+v after %d runs, want its execution settled", got, rec.called())
					return errCaseFailed
				}
				if got.status != string(jobs.StatusPending) || got.attempts != 0 {
					t.Errorf("the row is %+v, want it pending at 0 attempts", got)
				}
				if yearOn := time.Now().AddDate(1, 0, 0).UnixMilli(); got.available <= yearOn {
					t.Errorf("the job is due at %d, want it later than a year from now, %d", got.available, yearOn)
				}
				return nil
			})
		})
	}
}

// TestATimeoutBeatsRetryAt checks that an execution past its timeout is a
// failure even when its handler then returns RetryAt.
func TestATimeoutBeatsRetryAt(t *testing.T) {
	for _, e := range engines {
		t.Run(e.name, func(t *testing.T) {
			rec := &recorder{typ: jobType, sleep: 300 * time.Millisecond, fail: func(int, *jobs.Job) error {
				return jobs.RetryAt(time.Now())
			}}
			e.on(t, host{
				jobs:  withJobs(map[string]any{retryBaseItem: "1h", retryMaxItem: "1h"}),
				extra: []core.Module{consumer(rec)},
			}).drive(t, func(_ context.Context, reg *core.Registry) error {
				id, err := queueOf(t, reg).Enqueue(tenantCtx(t, reg, "acme"), jobs.Task{Type: jobType},
					jobs.WithTimeout(50*time.Millisecond))
				if err != nil {
					t.Errorf("enqueuing the job: %v", err)
					return errCaseFailed
				}
				if !eventually(func() bool {
					return stateOf(t, reg, id).status == string(jobs.StatusRetrying) || rec.called() > 1
				}) {
					t.Errorf("the row is %+v after %d runs, want the time-out taken as a failure",
						stateOf(t, reg, id), rec.called())
					return errCaseFailed
				}
				got := stateOf(t, reg, id)
				if got.status != string(jobs.StatusRetrying) || got.attempts != 1 || got.error == "" {
					t.Errorf("the row is %+v, want it retrying at 1 attempt with the time-out recorded", got)
				}
				if backoff := time.Now().Add(30 * time.Minute).UnixMilli(); got.available < backoff {
					t.Errorf("the job is due at %d, want it held back by the backoff past %d", got.available, backoff)
				}
				if n := rec.called(); n != 1 {
					t.Errorf("the handler ran %d times, want once", n)
				}
				return nil
			})
		})
	}
}

// TestACancellationRequestedWhileRunningSettlesCancelledAtTheNextClaim checks
// that a cancellation requested while the handler runs survives its RetryAt and
// settles the job cancelled at the next claim, without running it again.
func TestACancellationRequestedWhileRunningSettlesCancelledAtTheNextClaim(t *testing.T) {
	for _, e := range engines {
		t.Run(e.name, func(t *testing.T) {
			block := make(chan struct{})
			release := sync.OnceFunc(func() { close(block) })
			defer release()
			rec := &recorder{
				typ: jobType,
				hold: func(call int) <-chan struct{} {
					if call == 0 {
						return block
					}
					return nil
				},
				fail: func(call int, _ *jobs.Job) error {
					if call == 0 {
						return jobs.RetryAt(time.Now().Add(-time.Second))
					}
					return nil
				},
			}
			e.on(t, host{
				jobs:  withJobs(map[string]any{retryBaseItem: "1h", retryMaxItem: "1h"}),
				extra: []core.Module{consumer(rec)},
			}).drive(t, func(_ context.Context, reg *core.Registry) error {
				q := queueOf(t, reg)
				acme := tenantCtx(t, reg, "acme")
				id, err := q.Enqueue(acme, jobs.Task{Type: jobType})
				if err != nil {
					t.Errorf("enqueuing the job: %v", err)
					return errCaseFailed
				}
				if !eventually(func() bool { return rec.called() == 1 }) {
					t.Errorf("the job was never handed to its handler")
					return errCaseFailed
				}
				if cancelErr := q.Cancel(acme, id); cancelErr != nil {
					t.Errorf("cancelling the running job: %v", cancelErr)
					return errCaseFailed
				}
				if held := stateOf(t, reg, id); held.status != string(jobs.StatusRunning) || !held.cancel {
					t.Errorf("the row is %+v, want it running with the request recorded", held)
				}
				release()
				if !eventually(func() bool {
					status := stateOf(t, reg, id).status
					return status == string(jobs.StatusCancelled) || status == string(jobs.StatusRetrying)
				}) {
					t.Errorf("the row is %+v, want it settled cancelled at the next claim", stateOf(t, reg, id))
					return errCaseFailed
				}
				if got := stateOf(t, reg, id); got.status != string(jobs.StatusCancelled) || got.attempts != 0 {
					t.Errorf("the row is %+v, want it cancelled at 0 attempts", got)
				}
				if n := rec.called(); n != 1 {
					t.Errorf("the handler ran %d times, want once", n)
				}
				return nil
			})
		})
	}
}

// TestRetryAtPublishesNoEventAndLogsNoWarning checks that settling a RetryAt
// publishes no terminal event, logs nothing at Warn or above, and logs one
// Debug line carrying the time asked for.
func TestRetryAtPublishesNoEventAndLogsNoWarning(t *testing.T) {
	for _, e := range engines {
		t.Run(e.name, func(t *testing.T) {
			at := time.Now().Add(time.Hour)
			rec := &recorder{typ: jobType, fail: func(int, *jobs.Job) error {
				return fmt.Errorf("the upstream asked to wait: %w", jobs.RetryAt(at))
			}}
			events := &sink{}
			e.on(t, host{
				bus:   true,
				jobs:  quickJobs(),
				extra: []core.Module{consumer(rec), events.module()},
			}).drive(t, func(_ context.Context, reg *core.Registry) error {
				p := product(t, reg)
				if stopErr := p.stop(context.Background()); stopErr != nil {
					t.Errorf("stopping the queue: %v", stopErr)
					return errCaseFailed
				}
				tenantCtx(t, reg, "acme")
				w := &worker{token: "this-executor"}
				row := claimed{ID: "j1", Tenant: "acme", Type: jobType, MaxRetries: 3, TimeoutMS: 300000}
				insertJob(t, reg, row.ID, string(jobs.StatusRunning), w.token, 0)
				var logged bytes.Buffer
				p.logger = debugCapturing(&logged)
				p.execute(w, row)
				got := stateOf(t, reg, jobs.JobID(row.ID))
				if got.status != string(jobs.StatusPending) || got.attempts != 0 || !near(got.available, at) {
					t.Errorf("the row is %+v, want it pending at 0 attempts and due within 5s of %d", got,
						at.UnixMilli())
				}
				if n := len(events.events()); n != 0 {
					t.Errorf("the settlement published %d terminal events, want none", n)
				}
				lines := strings.Split(logged.String(), "\n")
				for _, line := range loud(lines) {
					t.Errorf("the settlement logged %s", line)
				}
				debug := 0
				for _, line := range lines {
					if strings.Contains(line, `"level":"DEBUG"`) && strings.Contains(line, `"job_id":"j1"`) &&
						strings.Contains(line, fmt.Sprintf(`"retry_at":%d`, at.UnixMilli())) {
						debug++
					}
				}
				if debug != 1 {
					t.Errorf("the settlement logged %d Debug lines with the time asked for, want one:\n%s", debug,
						logged.String())
				}
				return nil
			})
		})
	}
}

// TestARetryAtSettleByAnExecutorThatLostTheClaimWritesNothing checks that a
// RetryAt settlement by an executor that no longer holds the row writes nothing
// and is reported as a lost retry_at settlement.
func TestARetryAtSettleByAnExecutorThatLostTheClaimWritesNothing(t *testing.T) {
	for _, e := range engines {
		t.Run(e.name, func(t *testing.T) {
			e.on(t, host{depth: core.StageInit, jobs: quickJobs()}).
				drive(t, func(_ context.Context, reg *core.Registry) error {
					p := product(t, reg)
					insertJob(t, reg, "j1", string(jobs.StatusRunning), "other-executor", 0)
					before := stateOf(t, reg, jobs.JobID("j1"))
					var logged bytes.Buffer
					p.logger = debugCapturing(&logged)
					at := time.Now().Add(time.Hour)
					p.settleRetryAt(&worker{token: "this-executor"}, claimed{ID: "j1", Type: jobType, MaxRetries: 3},
						at, jobs.RetryAt(at))
					if got := stateOf(t, reg, jobs.JobID("j1")); got != before {
						t.Errorf("the row is %+v, want it left as the executor holding it found it, %+v", got, before)
					}
					if !strings.Contains(logged.String(), `"settle":"retry_at"`) {
						t.Errorf("the lost settlement logged %q, want it named retry_at", logged.String())
					}
					return nil
				})
		})
	}
}
