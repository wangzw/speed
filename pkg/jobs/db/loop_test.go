package db

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/jobs"
	"github.com/vislake/speed/pkg/tenant"
)

// TestAJobRunsAndSettles checks that an enqueued job runs, settles as succeeded,
// and publishes its terminal event.
func TestAJobRunsAndSettles(t *testing.T) {
	for _, e := range engines {
		t.Run(e.name, func(t *testing.T) {
			rec := &recorder{typ: jobType}
			events := &sink{}
			e.on(t, host{
				bus:   true,
				jobs:  quickJobs(),
				extra: []core.Module{consumer(rec), events.module()},
			}).drive(t, func(_ context.Context, reg *core.Registry) error {
				q := queueOf(t, reg)
				acme := tenantCtx(t, reg, "acme")
				id, err := q.Enqueue(acme, jobs.Task{Type: jobType, Payload: []byte("hello")})
				if err != nil {
					t.Errorf("enqueuing the job: %v", err)
					return errCaseFailed
				}
				if !eventually(func() bool {
					return stateOf(t, reg, id).status == string(jobs.StatusSucceeded)
				}) {
					t.Errorf("the job is %q, want succeeded", stateOf(t, reg, id).status)
					return errCaseFailed
				}
				got := stateOf(t, reg, id)
				if got.attempts != 1 || got.result != "done" || got.claimedBy != "" {
					t.Errorf("the settled row is %+v, want one attempt, the handler's result and no claim", got)
				}
				if order := rec.order(); len(order) != 1 || order[0] != "acme" {
					t.Errorf("the handler ran under the tenants %v, want the job's own", order)
				}
				if !eventually(func() bool { return len(events.ofType(SucceededEventType)) == 1 }) {
					t.Errorf("the succeeded event never reached its subscriber")
					return errCaseFailed
				}
				for _, evt := range events.events() {
					if evt.Type == SucceededEventType && (evt.ID != string(id) || evt.TenantID != "acme") {
						t.Errorf("the succeeded event is %+v, want the job %s under its tenant", evt, id)
					}
				}
				return nil
			})
		})
	}
}

// TestALeftoverRunningJobIsTakenOverAfterItsClaimExpires checks that a running
// row whose claim expired is claimed and run.
func TestALeftoverRunningJobIsTakenOverAfterItsClaimExpires(t *testing.T) {
	for _, e := range engines {
		t.Run(e.name, func(t *testing.T) {
			rec := &recorder{typ: jobType}
			e.on(t, host{
				jobs: withJobs(map[string]any{
					workersItem:      1,
					pollIntervalItem: "20ms",
				}),
				extra: []core.Module{consumer(rec)},
			}).drive(t, func(_ context.Context, reg *core.Registry) error {
				q := queueOf(t, reg)
				acme := tenantCtx(t, reg, "acme")
				id, err := q.Enqueue(acme, jobs.Task{Type: jobType},
					jobs.WithScheduledAt(time.Now().Add(time.Hour)))
				if err != nil {
					t.Errorf("enqueuing the job: %v", err)
					return errCaseFailed
				}
				past := time.Now().Add(-time.Minute).UnixMilli()
				update(t, reg, "UPDATE jobs SET status = 'running', claimed_by = ?, claim_expires_at = ?, "+
					"available_at = ? WHERE id = ?", "dead-replica", past, past, string(id))
				if !eventually(func() bool {
					return stateOf(t, reg, id).status == string(jobs.StatusSucceeded)
				}) {
					t.Errorf("the leftover job is %q after %d runs, want it taken over and succeeded",
						stateOf(t, reg, id).status, rec.called())
					return errCaseFailed
				}
				if rec.called() != 1 {
					t.Errorf("the handler ran %d times, want the leftover job taken over once", rec.called())
				}
				if order := rec.order(); len(order) != 1 || order[0] != "acme" {
					t.Errorf("the takeover ran under the tenants %v, want the row's own", order)
				}
				return nil
			})
		})
	}
}

// TestConcurrentExecutorsClaimAJobOnce checks that executors claiming at the same
// instant take each due job once.
func TestConcurrentExecutorsClaimAJobOnce(t *testing.T) {
	for _, e := range engines {
		t.Run(e.name, func(t *testing.T) {
			rec := &recorder{typ: jobType}
			e.on(t, host{
				jobs: withJobs(map[string]any{
					workersItem:      4,
					claimBatchItem:   4,
					pollIntervalItem: "20ms",
				}),
				extra: []core.Module{consumer(rec)},
			}).drive(t, func(_ context.Context, reg *core.Registry) error {
				q := queueOf(t, reg)
				acme := tenantCtx(t, reg, "acme")
				at := time.Now().Add(300 * time.Millisecond)
				ids := make([]jobs.JobID, 0, 12)
				for i := 0; i < 12; i++ {
					id, err := q.Enqueue(acme, jobs.Task{Type: jobType}, jobs.WithScheduledAt(at))
					if err != nil {
						t.Errorf("enqueuing job %d: %v", i, err)
						return errCaseFailed
					}
					ids = append(ids, id)
				}
				if !eventually(func() bool { return rec.called() == len(ids) }) {
					t.Errorf("only %d of the %d jobs ran", rec.called(), len(ids))
					return errCaseFailed
				}
				time.Sleep(200 * time.Millisecond)
				for _, id := range ids {
					if n := rec.callsOf(id); n != 1 {
						t.Errorf("the job %s ran %d times, want once", id, n)
					}
					if got := stateOf(t, reg, id); got.status != string(jobs.StatusSucceeded) || got.attempts != 1 {
						t.Errorf("the job %s settled as %+v, want one attempt and succeeded", id, got)
					}
				}
				return nil
			})
		})
	}
}

// TestFailureBacksOffAndThenGoesToDeadLetter checks that a failed job backs off
// and retries until its retry limit sends it to dead_letter.
func TestFailureBacksOffAndThenGoesToDeadLetter(t *testing.T) {
	rec := &recorder{
		typ:  jobType,
		fail: func(int, *jobs.Job) error { return errors.New("the work failed") },
	}
	events := &sink{}
	e := engines[0]
	e.on(t, host{
		bus:   true,
		jobs:  withJobs(map[string]any{retryBaseItem: "1h", retryMaxItem: "1h"}),
		extra: []core.Module{consumer(rec), events.module()},
	}).drive(t, func(_ context.Context, reg *core.Registry) error {
		q := queueOf(t, reg)
		acme := tenantCtx(t, reg, "acme")
		retried, err := q.Enqueue(acme, jobs.Task{Type: jobType}, jobs.WithMaxRetries(3))
		if err != nil {
			t.Errorf("enqueuing the retried job: %v", err)
			return errCaseFailed
		}
		dead, err := q.Enqueue(acme, jobs.Task{Type: jobType}, jobs.WithMaxRetries(0))
		if err != nil {
			t.Errorf("enqueuing the job with no retries: %v", err)
			return errCaseFailed
		}
		if !eventually(func() bool {
			return stateOf(t, reg, retried).status == string(jobs.StatusRetrying) &&
				stateOf(t, reg, dead).status == string(jobs.StatusDeadLetter)
		}) {
			t.Errorf("the retried job is %q and the other is %q, want retrying and dead_letter",
				stateOf(t, reg, retried).status, stateOf(t, reg, dead).status)
			return errCaseFailed
		}
		backing := stateOf(t, reg, retried)
		if backing.attempts != 1 || backing.error == "" {
			t.Errorf("the retried row is %+v, want one attempt with the failure recorded", backing)
		}
		if backing.available < time.Now().Add(30*time.Minute).UnixMilli() {
			t.Errorf("the retried job is due at %d, want it held back by the backoff", backing.available)
		}
		gone := stateOf(t, reg, dead)
		if gone.attempts != 1 || gone.error == "" {
			t.Errorf("the dead-lettered row is %+v, want one attempt with the failure recorded", gone)
		}
		if !eventually(func() bool { return len(events.ofType(DeadLetterEventType)) == 1 }) {
			t.Errorf("the dead_letter event never reached its subscriber")
		}
		return nil
	})
}

// TestAnExecutionPastItsTimeoutFails checks that an execution past the job's
// timeout is settled as a failure.
func TestAnExecutionPastItsTimeoutFails(t *testing.T) {
	rec := &recorder{typ: jobType, sleep: 300 * time.Millisecond}
	e := engines[0]
	e.on(t, host{
		jobs:  withJobs(map[string]any{retryBaseItem: "1h", retryMaxItem: "1h"}),
		extra: []core.Module{consumer(rec)},
	}).drive(t, func(_ context.Context, reg *core.Registry) error {
		q := queueOf(t, reg)
		acme := tenantCtx(t, reg, "acme")
		id, err := q.Enqueue(acme, jobs.Task{Type: jobType}, jobs.WithTimeout(50*time.Millisecond))
		if err != nil {
			t.Errorf("enqueuing the job: %v", err)
			return errCaseFailed
		}
		if !eventually(func() bool {
			return stateOf(t, reg, id).status == string(jobs.StatusRetrying)
		}) {
			t.Errorf("the job is %q after %d runs, want a time-out taken as a failure",
				stateOf(t, reg, id).status, rec.called())
			return errCaseFailed
		}
		got := stateOf(t, reg, id)
		if got.attempts != 1 || got.error == "" {
			t.Errorf("the timed-out row is %+v, want one failed attempt with its cause recorded", got)
		}
		return nil
	})
}

// TestStopGivesBackTheRowsAnExecutorHolds checks that the stop stage gives back
// every row an executor still holds.
func TestStopGivesBackTheRowsAnExecutorHolds(t *testing.T) {
	block := make(chan struct{})
	defer close(block)
	rec := &recorder{
		typ:  jobType,
		hold: func(int) <-chan struct{} { return block },
	}
	e := engines[0]
	e.on(t, host{
		jobs: withJobs(map[string]any{
			workersItem:       1,
			shutdownGraceItem: "200ms",
		}),
		extra: []core.Module{consumer(rec)},
	}).drive(t, func(_ context.Context, reg *core.Registry) error {
		q := queueOf(t, reg)
		acme := tenantCtx(t, reg, "acme")
		id, err := q.Enqueue(acme, jobs.Task{Type: jobType})
		if err != nil {
			t.Errorf("enqueuing the job: %v", err)
			return errCaseFailed
		}
		if !eventually(func() bool {
			return stateOf(t, reg, id).status == string(jobs.StatusRunning) && rec.called() == 1
		}) {
			t.Errorf("the job was never claimed")
			return errCaseFailed
		}
		if err := product(t, reg).stop(context.Background()); err != nil {
			t.Errorf("stopping the queue: %v", err)
		}
		if !eventually(func() bool { return stateOf(t, reg, id).claimedBy == "" }) {
			t.Errorf("the row is still held by %q after the stop stage", stateOf(t, reg, id).claimedBy)
			return errCaseFailed
		}
		given := stateOf(t, reg, id)
		if given.status != string(jobs.StatusPending) || given.available > dbNowMilli(t, reg) {
			t.Errorf("the given-back row is %+v, want it pending and due at once", given)
		}
		return nil
	})
}

// TestClaimsRotateAcrossTenants checks that claims rotate so one tenant's rows do
// not lead every batch.
func TestClaimsRotateAcrossTenants(t *testing.T) {
	for _, e := range engines {
		t.Run(e.name, func(t *testing.T) {
			rec := &recorder{typ: jobType}
			e.on(t, host{
				jobs: withJobs(map[string]any{
					workersItem:      1,
					claimBatchItem:   1,
					pollIntervalItem: "20ms",
				}),
				extra: []core.Module{consumer(rec)},
			}).drive(t, func(_ context.Context, reg *core.Registry) error {
				q := queueOf(t, reg)
				alpha := tenantCtx(t, reg, "alpha")
				beta := tenantCtx(t, reg, "beta")
				at := time.Now().Add(300 * time.Millisecond)
				for i := 0; i < 3; i++ {
					if _, err := q.Enqueue(alpha, jobs.Task{Type: jobType, Payload: []byte("alpha")},
						jobs.WithScheduledAt(at)); err != nil {
						t.Errorf("enqueuing an alpha job: %v", err)
						return errCaseFailed
					}
				}
				if _, err := q.Enqueue(beta, jobs.Task{Type: jobType, Payload: []byte("beta")},
					jobs.WithScheduledAt(at)); err != nil {
					t.Errorf("enqueuing the beta job: %v", err)
					return errCaseFailed
				}
				if !eventually(func() bool { return rec.called() == 4 }) {
					t.Errorf("only %d of the four jobs ran", rec.called())
					return errCaseFailed
				}
				order := rec.order()
				if len(order) < 2 || order[0] == order[1] {
					t.Errorf("the executions began %v, want the claims to move to another tenant rather than "+
						"lead with the same one", order)
				}
				return nil
			})
		})
	}
}

// TestJobsRunWithNoEventBus checks that without a bus the jobs still run and
// settle, with no event published.
func TestJobsRunWithNoEventBus(t *testing.T) {
	rec := &recorder{typ: jobType}
	e := engines[0]
	e.on(t, host{jobs: quickJobs(), extra: []core.Module{consumer(rec)}}).
		drive(t, func(_ context.Context, reg *core.Registry) error {
			q := queueOf(t, reg)
			acme := tenantCtx(t, reg, "acme")
			id, err := q.Enqueue(acme, jobs.Task{Type: jobType})
			if err != nil {
				t.Errorf("enqueuing the job: %v", err)
				return errCaseFailed
			}
			if !eventually(func() bool {
				return stateOf(t, reg, id).status == string(jobs.StatusSucceeded)
			}) {
				t.Errorf("the job is %q, want succeeded with no bus in the assembly",
					stateOf(t, reg, id).status)
				return errCaseFailed
			}
			if stateOf(t, reg, id).published != nil {
				t.Errorf("the row records a publish with no bus in the assembly")
			}
			return nil
		})
}

// TestAnUnpublishedTerminalEventIsPublishedAgain checks that a reopened publish
// obligation is taken up again by a later round.
func TestAnUnpublishedTerminalEventIsPublishedAgain(t *testing.T) {
	rec := &recorder{typ: jobType}
	events := &sink{}
	e := engines[0]
	e.on(t, host{
		bus:   true,
		jobs:  quickJobs(),
		extra: []core.Module{consumer(rec), events.module()},
	}).drive(t, func(_ context.Context, reg *core.Registry) error {
		q := queueOf(t, reg)
		acme := tenantCtx(t, reg, "acme")
		id, err := q.Enqueue(acme, jobs.Task{Type: jobType})
		if err != nil {
			t.Errorf("enqueuing the job: %v", err)
			return errCaseFailed
		}
		if !eventually(func() bool { return stateOf(t, reg, id).published != nil }) {
			t.Errorf("the job's terminal event was never published")
			return errCaseFailed
		}
		update(t, reg, "UPDATE jobs SET terminal_published_at = NULL WHERE id = ?", string(id))
		if !eventually(func() bool {
			return len(events.ofType(SucceededEventType)) >= 2 && stateOf(t, reg, id).published != nil
		}) {
			t.Errorf("the reopened event was published %d times and the row records %v, want it taken up "+
				"again", len(events.ofType(SucceededEventType)), stateOf(t, reg, id).published)
			return errCaseFailed
		}
		return nil
	})
}

// TestAJobOfADeletedTenantSettlesCancelled checks that a claimed job whose
// tenant has been deleted settles as cancelled without running its handler,
// backing off or going to dead_letter.
func TestAJobOfADeletedTenantSettlesCancelled(t *testing.T) {
	for _, e := range engines {
		t.Run(e.name, func(t *testing.T) {
			rec := &recorder{typ: jobType}
			events := &sink{}
			e.on(t, host{
				bus:   true,
				jobs:  quickJobs(),
				extra: []core.Module{consumer(rec), events.module()},
			}).drive(t, func(_ context.Context, reg *core.Registry) error {
				q := queueOf(t, reg)
				acme := tenantCtx(t, reg, "acme")
				if err := roster(t, reg).Delete(t.Context(), "acme"); err != nil {
					t.Errorf("deleting the tenant: %v", err)
					return errCaseFailed
				}
				noRetry, err := q.Enqueue(acme, jobs.Task{Type: jobType}, jobs.WithMaxRetries(0))
				if err != nil {
					t.Errorf("enqueuing the job with no retries: %v", err)
					return errCaseFailed
				}
				withRetry, err := q.Enqueue(acme, jobs.Task{Type: jobType})
				if err != nil {
					t.Errorf("enqueuing the job with the default retries: %v", err)
					return errCaseFailed
				}
				if !eventually(func() bool {
					return stateOf(t, reg, noRetry).status == string(jobs.StatusCancelled) &&
						stateOf(t, reg, withRetry).status == string(jobs.StatusCancelled)
				}) {
					t.Errorf("the deleted tenant's jobs are %q and %q, want both cancelled",
						stateOf(t, reg, noRetry).status, stateOf(t, reg, withRetry).status)
					return errCaseFailed
				}
				for _, id := range []jobs.JobID{noRetry, withRetry} {
					got := stateOf(t, reg, id)
					if got.attempts != 0 {
						t.Errorf("the job %s is at %d attempts, want none for a tenant that cannot be entered",
							id, got.attempts)
					}
					if !strings.Contains(got.error, tenant.ErrTenantDeleted.Error()) {
						t.Errorf("the job %s records %q, want the tenant's error", id, got.error)
					}
					if got.claimedBy != "" {
						t.Errorf("the job %s is still held by %q", id, got.claimedBy)
					}
					if got.result != "" {
						t.Errorf("the job %s carries the result %q, want none", id, got.result)
					}
				}
				if rec.called() != 0 {
					t.Errorf("the handler ran %d times, want none for a deleted tenant", rec.called())
				}
				if !eventually(func() bool { return len(events.ofType(CancelledEventType)) == 2 }) {
					t.Errorf("the cancelled event reached its subscriber %d times, want one per job",
						len(events.ofType(CancelledEventType)))
					return errCaseFailed
				}
				seen := map[string]int{}
				for _, eventID := range events.ofType(CancelledEventType) {
					seen[eventID]++
				}
				if seen[string(noRetry)] != 1 || seen[string(withRetry)] != 1 || len(seen) != 2 {
					t.Errorf("the cancelled events are %v, want one for %s and one for %s",
						events.ofType(CancelledEventType), noRetry, withRetry)
				}
				if n := len(events.ofType(DeadLetterEventType)); n != 0 {
					t.Errorf("the deleted tenant's jobs published %d dead_letter events, want none", n)
				}
				return nil
			})
		})
	}
}

// TestAJobOfADeletedTenantRecordsItsCompletionTime checks that the row settled
// cancelled for a deleted tenant carries a completion time.
func TestAJobOfADeletedTenantRecordsItsCompletionTime(t *testing.T) {
	for _, e := range engines {
		t.Run(e.name, func(t *testing.T) {
			rec := &recorder{typ: jobType}
			e.on(t, host{
				jobs:  quickJobs(),
				extra: []core.Module{consumer(rec)},
			}).drive(t, func(_ context.Context, reg *core.Registry) error {
				q := queueOf(t, reg)
				acme := tenantCtx(t, reg, "acme")
				if err := roster(t, reg).Delete(t.Context(), "acme"); err != nil {
					t.Errorf("deleting the tenant: %v", err)
					return errCaseFailed
				}
				id, err := q.Enqueue(acme, jobs.Task{Type: jobType})
				if err != nil {
					t.Errorf("enqueuing the job: %v", err)
					return errCaseFailed
				}
				if !eventually(func() bool {
					return stateOf(t, reg, id).status == string(jobs.StatusCancelled)
				}) {
					t.Errorf("the job is %q, want cancelled", stateOf(t, reg, id).status)
					return errCaseFailed
				}
				got, err := q.Get(acme, id)
				if err != nil {
					t.Errorf("reading the cancelled job back: %v", err)
					return errCaseFailed
				}
				if got.Status != jobs.StatusCancelled {
					t.Errorf("the job reads back as %q, want cancelled", got.Status)
				}
				if got.CompletedAt == nil {
					t.Errorf("the cancelled job has no completion time")
				}
				return nil
			})
		})
	}
}

// TestARetriedJobOfADeletedTenantSettlesCancelledKeepingItsAttempts checks that a
// job of a deleted tenant that had already failed settles as cancelled, keeping
// its attempt count and replacing its error with the tenant's.
func TestARetriedJobOfADeletedTenantSettlesCancelledKeepingItsAttempts(t *testing.T) {
	for _, e := range engines {
		t.Run(e.name, func(t *testing.T) {
			rec := &recorder{typ: jobType}
			events := &sink{}
			e.on(t, host{
				bus:   true,
				jobs:  quickJobs(),
				extra: []core.Module{consumer(rec), events.module()},
			}).drive(t, func(_ context.Context, reg *core.Registry) error {
				q := queueOf(t, reg)
				acme := tenantCtx(t, reg, "acme")
				id, err := q.Enqueue(acme, jobs.Task{Type: jobType},
					jobs.WithScheduledAt(time.Now().Add(time.Hour)))
				if err != nil {
					t.Errorf("enqueuing the job: %v", err)
					return errCaseFailed
				}
				update(t, reg, "UPDATE jobs SET status = 'retrying', attempts = 2, error = ?, "+
					"available_at = ? WHERE id = ?", "the earlier failure",
					time.Now().Add(time.Hour).UnixMilli(), string(id))
				if err := roster(t, reg).Delete(t.Context(), "acme"); err != nil {
					t.Errorf("deleting the tenant: %v", err)
					return errCaseFailed
				}
				update(t, reg, "UPDATE jobs SET available_at = ? WHERE id = ?", dbNowMilli(t, reg), string(id))
				if !eventually(func() bool {
					return stateOf(t, reg, id).status == string(jobs.StatusCancelled)
				}) {
					t.Errorf("the job is %q after %d runs, want cancelled",
						stateOf(t, reg, id).status, rec.called())
					return errCaseFailed
				}
				got := stateOf(t, reg, id)
				if got.attempts != 2 {
					t.Errorf("the cancelled job is at %d attempts, want the 2 it already had", got.attempts)
				}
				if !strings.Contains(got.error, tenant.ErrTenantDeleted.Error()) {
					t.Errorf("the cancelled job records %q, want the tenant's error", got.error)
				}
				if got.claimedBy != "" {
					t.Errorf("the cancelled job is still held by %q", got.claimedBy)
				}
				if rec.called() != 0 {
					t.Errorf("the handler ran %d times, want none for a deleted tenant", rec.called())
				}
				if !eventually(func() bool { return len(events.ofType(CancelledEventType)) == 1 }) {
					t.Errorf("the cancelled event reached its subscriber %d times, want once",
						len(events.ofType(CancelledEventType)))
				}
				if n := len(events.ofType(DeadLetterEventType)); n != 0 {
					t.Errorf("the job published %d dead_letter events, want none", n)
				}
				return nil
			})
		})
	}
}

// TestAJobOfADeletedTenantWithNoHandlerSettlesCancelled checks that the tenant
// is entered before the handler is looked up, so a deleted tenant's job of a
// type with no registered handler settles cancelled instead of failing.
func TestAJobOfADeletedTenantWithNoHandlerSettlesCancelled(t *testing.T) {
	const missing = "demo.no_handler"
	for _, e := range engines {
		t.Run(e.name, func(t *testing.T) {
			rec := &recorder{typ: jobType}
			events := &sink{}
			e.on(t, host{
				bus:   true,
				jobs:  quickJobs(),
				extra: []core.Module{consumer(rec), events.module()},
			}).drive(t, func(_ context.Context, reg *core.Registry) error {
				q := queueOf(t, reg)
				acme := tenantCtx(t, reg, "acme")
				id, err := q.Enqueue(acme, jobs.Task{Type: jobType},
					jobs.WithScheduledAt(time.Now().Add(time.Hour)))
				if err != nil {
					t.Errorf("enqueuing the job: %v", err)
					return errCaseFailed
				}
				update(t, reg, "UPDATE jobs SET type = ? WHERE id = ?", missing, string(id))
				if err := roster(t, reg).Delete(t.Context(), "acme"); err != nil {
					t.Errorf("deleting the tenant: %v", err)
					return errCaseFailed
				}
				update(t, reg, "UPDATE jobs SET available_at = ? WHERE id = ?", dbNowMilli(t, reg), string(id))
				if !eventually(func() bool {
					return stateOf(t, reg, id).status == string(jobs.StatusCancelled)
				}) {
					t.Errorf("the job is %q after %d runs, want cancelled",
						stateOf(t, reg, id).status, rec.called())
					return errCaseFailed
				}
				got := stateOf(t, reg, id)
				if got.attempts != 0 {
					t.Errorf("the job is at %d attempts, want none", got.attempts)
				}
				if !strings.Contains(got.error, tenant.ErrTenantDeleted.Error()) {
					t.Errorf("the job records %q, want the tenant's error", got.error)
				}
				if strings.Contains(got.error, jobs.ErrNoHandler.Error()) {
					t.Errorf("the job records %q, want the tenant's error rather than the missing handler", got.error)
				}
				if got.claimedBy != "" {
					t.Errorf("the job is still held by %q", got.claimedBy)
				}
				if rec.called() != 0 {
					t.Errorf("the handler ran %d times, want none", rec.called())
				}
				if !eventually(func() bool { return len(events.ofType(CancelledEventType)) == 1 }) {
					t.Errorf("the cancelled event reached its subscriber %d times, want once",
						len(events.ofType(CancelledEventType)))
				}
				return nil
			})
		})
	}
}

// TestAJobOfADisabledTenantRetries checks that a disabled tenant's job backs off
// and retries rather than settling cancelled.
func TestAJobOfADisabledTenantRetries(t *testing.T) {
	for _, e := range engines {
		t.Run(e.name, func(t *testing.T) {
			rec := &recorder{typ: jobType}
			events := &sink{}
			e.on(t, host{
				bus:   true,
				jobs:  withJobs(map[string]any{retryBaseItem: "1h", retryMaxItem: "1h"}),
				extra: []core.Module{consumer(rec), events.module()},
			}).drive(t, func(_ context.Context, reg *core.Registry) error {
				q := queueOf(t, reg)
				acme := tenantCtx(t, reg, "acme")
				if err := roster(t, reg).SetStatus(t.Context(), "acme", tenant.StatusDisabled); err != nil {
					t.Errorf("disabling the tenant: %v", err)
					return errCaseFailed
				}
				id, err := q.Enqueue(acme, jobs.Task{Type: jobType})
				if err != nil {
					t.Errorf("enqueuing the job: %v", err)
					return errCaseFailed
				}
				if !eventually(func() bool {
					return stateOf(t, reg, id).status == string(jobs.StatusRetrying)
				}) {
					t.Errorf("the disabled tenant's job is %q after %d runs, want retrying",
						stateOf(t, reg, id).status, rec.called())
					return errCaseFailed
				}
				got := stateOf(t, reg, id)
				if got.attempts != 1 {
					t.Errorf("the job is at %d attempts, want one failed attempt", got.attempts)
				}
				if !strings.Contains(got.error, tenant.ErrTenantDisabled.Error()) {
					t.Errorf("the job records %q, want the disabled tenant's error", got.error)
				}
				if rec.called() != 0 {
					t.Errorf("the handler ran %d times, want none for a tenant that cannot be entered", rec.called())
				}
				if n := len(events.ofType(CancelledEventType)); n != 0 {
					t.Errorf("the job published %d cancelled events, want none", n)
				}
				return nil
			})
		})
	}
}

// TestAJobOfADeletedTenantSettlesWithoutALogLine checks that settling a deleted
// tenant's job writes no warning or error about it.
func TestAJobOfADeletedTenantSettlesWithoutALogLine(t *testing.T) {
	for _, e := range engines {
		t.Run(e.name, func(t *testing.T) {
			rec := &recorder{typ: jobType}
			events := &sink{}
			var logPath string
			e.on(t, host{
				bus:     true,
				jobs:    quickJobs(),
				logFile: &logPath,
				extra:   []core.Module{consumer(rec), events.module()},
			}).drive(t, func(_ context.Context, reg *core.Registry) error {
				q := queueOf(t, reg)
				acme := tenantCtx(t, reg, "acme")
				if err := roster(t, reg).Delete(t.Context(), "acme"); err != nil {
					t.Errorf("deleting the tenant: %v", err)
					return errCaseFailed
				}
				id, err := q.Enqueue(acme, jobs.Task{Type: jobType})
				if err != nil {
					t.Errorf("enqueuing the job: %v", err)
					return errCaseFailed
				}
				if !eventually(func() bool {
					got := stateOf(t, reg, id)
					return got.status == string(jobs.StatusCancelled) && got.published != nil
				}) {
					t.Errorf("the job is %q with the publish time %v, want cancelled and published",
						stateOf(t, reg, id).status, stateOf(t, reg, id).published)
					return errCaseFailed
				}
				// The queue's single executor settles one more job after this one,
				// so anything the cancelled row's settlement logged is on disk.
				globex := tenantCtx(t, reg, "globex")
				next, err := q.Enqueue(globex, jobs.Task{Type: jobType})
				if err != nil {
					t.Errorf("enqueuing the follow-up job: %v", err)
					return errCaseFailed
				}
				if !eventually(func() bool {
					return stateOf(t, reg, next).status == string(jobs.StatusSucceeded)
				}) {
					t.Errorf("the follow-up job is %q, want succeeded", stateOf(t, reg, next).status)
					return errCaseFailed
				}
				for _, line := range logLines(t, logPath) {
					if !strings.Contains(line, string(id)) {
						continue
					}
					if strings.Contains(line, `"level":"WARN"`) || strings.Contains(line, `"level":"ERROR"`) {
						t.Errorf("the cancelled job's settlement logged %s", line)
					}
				}
				return nil
			})
		})
	}
}

// TestACancellationRequestBeatsADeletedTenant checks that a claimed job with a
// cancellation requested settles cancelled without the tenant's error, because
// the cancellation check comes before the tenant is entered.
func TestACancellationRequestBeatsADeletedTenant(t *testing.T) {
	for _, e := range engines {
		t.Run(e.name, func(t *testing.T) {
			rec := &recorder{typ: jobType}
			e.on(t, host{
				jobs:  quickJobs(),
				extra: []core.Module{consumer(rec)},
			}).drive(t, func(_ context.Context, reg *core.Registry) error {
				q := queueOf(t, reg)
				acme := tenantCtx(t, reg, "acme")
				id, err := q.Enqueue(acme, jobs.Task{Type: jobType},
					jobs.WithScheduledAt(time.Now().Add(time.Hour)))
				if err != nil {
					t.Errorf("enqueuing the job: %v", err)
					return errCaseFailed
				}
				if err := roster(t, reg).Delete(t.Context(), "acme"); err != nil {
					t.Errorf("deleting the tenant: %v", err)
					return errCaseFailed
				}
				update(t, reg, "UPDATE jobs SET cancel_requested = ?, available_at = ? WHERE id = ?",
					true, dbNowMilli(t, reg), string(id))
				if !eventually(func() bool {
					return stateOf(t, reg, id).status == string(jobs.StatusCancelled)
				}) {
					t.Errorf("the job is %q, want cancelled", stateOf(t, reg, id).status)
					return errCaseFailed
				}
				got := stateOf(t, reg, id)
				if got.error != "" {
					t.Errorf("the cancelled job records %q, want no tenant error for a cancellation request",
						got.error)
				}
				if got.attempts != 0 {
					t.Errorf("the cancelled job is at %d attempts, want none", got.attempts)
				}
				if rec.called() != 0 {
					t.Errorf("the handler ran %d times, want none", rec.called())
				}
				return nil
			})
		})
	}
}
