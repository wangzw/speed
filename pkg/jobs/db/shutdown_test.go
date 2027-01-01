package db

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/db"
	"github.com/vislake/speed/pkg/jobs"
	"github.com/vislake/speed/pkg/jobs/txqueue"
)

const submittingType = "demo.submits"

// graceSubmitter is a handler whose job with the payload "first" waits for the
// queue's stop stage to begin and then submits another job on its own
// execution's context.
type graceSubmitter struct {
	queue    jobs.Queue
	stopping <-chan struct{}
	began    chan struct{}
	done     chan struct{}
	id       jobs.JobID
	err      error
}

func (h *graceSubmitter) Type() string { return submittingType }

func (h *graceSubmitter) Handle(ctx context.Context, job *jobs.Job, _ jobs.ProgressFn) (jobs.Result, error) {
	if string(job.Payload) != "first" {
		return jobs.Result{}, nil
	}
	defer close(h.done)
	close(h.began)
	select {
	case <-h.stopping:
	case <-ctx.Done():
		h.err = ctx.Err()
		return jobs.Result{}, ctx.Err()
	}
	h.id, h.err = h.queue.Enqueue(ctx, jobs.Task{Type: submittingType, Payload: []byte("next")})
	return jobs.Result{}, nil
}

func (h *graceSubmitter) module() core.Module {
	return core.Module{
		Name:     "test.consumer",
		Requires: []core.Requirement{{Token: (*jobs.Handlers)(nil)}, {Token: (*jobs.Queue)(nil)}},
		New:      func(context.Context, *core.Registry) (any, error) { return struct{}{}, nil },
		Init: func(_ context.Context, reg *core.Registry, _ any) error {
			q, err := core.Resolve[jobs.Queue](reg)
			if err != nil {
				return err
			}
			typed, ok := q.(*queue)
			if !ok {
				return fmt.Errorf("the queue is a %T, not this module's product", q)
			}
			h.queue, h.stopping = q, typed.stopping
			handlers, err := core.Resolve[jobs.Handlers](reg)
			if err != nil {
				return err
			}
			return handlers.Register(h)
		},
	}
}

// TestAModuleStoppingAfterTheQueueHasItsSubmissionWritten checks that a module
// the registry stops after the queue has what it submits on a live context during
// its own stop stage written, through the handle and in a transaction, and reads
// it back.
func TestAModuleStoppingAfterTheQueueHasItsSubmissionWritten(t *testing.T) {
	for _, e := range engines {
		t.Run(e.name, func(t *testing.T) {
			var (
				submit       jobs.Queue
				submitTx     txqueue.Queue
				database     db.Database
				acme         context.Context
				startedFirst bool
				stopped      bool
				enqueueErr   error
				enqueueTxErr error
				getErr       error
				fetched      *jobs.Job
				written      int64
			)
			submitter := core.Module{
				// A name sorting before the queue's and no Requires make the registry
				// construct this module first, so it stops after the queue.
				Name: "aa.submitter",
				Init: func(_ context.Context, reg *core.Registry, _ any) error {
					var err error
					if submit, err = core.Resolve[jobs.Queue](reg); err != nil {
						return err
					}
					if submitTx, err = core.Resolve[txqueue.Queue](reg); err != nil {
						return err
					}
					database, err = core.Resolve[db.Database](reg)
					return err
				},
				Start: func(ctx context.Context, _ *core.Registry, _ any) error {
					_, err := submit.Enqueue(ctx, jobs.Task{Type: jobType})
					startedFirst = errors.Is(err, jobs.ErrNotRunning)
					return nil
				},
				Stop: func(ctx context.Context, _ *core.Registry, _ any) error {
					stopped = true
					var id jobs.JobID
					id, enqueueErr = submit.Enqueue(acme, jobs.Task{Type: jobType, Payload: []byte("handle")})
					if enqueueErr == nil {
						fetched, getErr = submit.Get(acme, id)
					}
					enqueueTxErr = database.DB().WithContext(acme).Transaction(func(tx *gorm.DB) error {
						_, err := submitTx.EnqueueTx(tx, jobs.Task{Type: jobType, Payload: []byte("tx")})
						return err
					})
					return database.DB().WithContext(ctx).Raw("SELECT count(*) FROM jobs").Row().Scan(&written)
				},
			}
			rec := &recorder{typ: jobType}
			e.on(t, host{jobs: quickJobs(), extra: []core.Module{consumer(rec), submitter}}).
				drive(t, func(_ context.Context, reg *core.Registry) error {
					acme = tenantCtx(t, reg, "acme")
					return nil
				})
			if !startedFirst {
				t.Fatal("the queue accepted a submission in the submitter's Start, so the submitter neither starts " +
					"before the queue nor stops after it, and the case no longer exercises that order")
			}
			if !stopped {
				t.Fatal("the registry never ran the submitter's stop stage")
			}
			if enqueueErr != nil {
				t.Errorf("Enqueue during a later module's stop stage gave %v, want the job written", enqueueErr)
			} else if getErr != nil || fetched.Status != jobs.StatusPending {
				t.Errorf("Get of that job gave %+v, %v, want it pending", fetched, getErr)
			}
			if enqueueTxErr != nil {
				t.Errorf("EnqueueTx during a later module's stop stage gave %v, want the job committed", enqueueTxErr)
			}
			if written != 2 {
				t.Errorf("the job table holds %d row(s), want the two submitted during the stop stage", written)
			}
		})
	}
}

// TestAHandlerRunningInTheStopGraceCanSubmit checks that a handler the stop stage
// is waiting for has the job it submits on its live execution context written,
// left pending for another replica or the next start.
func TestAHandlerRunningInTheStopGraceCanSubmit(t *testing.T) {
	for _, e := range engines {
		t.Run(e.name, func(t *testing.T) {
			h := &graceSubmitter{began: make(chan struct{}), done: make(chan struct{})}
			e.on(t, host{
				jobs:  withJobs(map[string]any{shutdownGraceItem: coretest.Scale(settle).String()}),
				extra: []core.Module{h.module()},
			}).drive(t, func(_ context.Context, reg *core.Registry) error {
				acme := tenantCtx(t, reg, "acme")
				task := jobs.Task{Type: submittingType, Payload: []byte("first")}
				if _, err := queueOf(t, reg).Enqueue(acme, task); err != nil {
					t.Errorf("enqueuing the first job: %v", err)
					return errCaseFailed
				}
				select {
				case <-h.began:
				case <-time.After(coretest.Scale(settle)):
					t.Errorf("the first job was never handed to its handler")
					return errCaseFailed
				}
				if err := product(t, reg).stop(t.Context()); err != nil {
					t.Errorf("stopping the queue: %v", err)
					return errCaseFailed
				}
				select {
				case <-h.done:
				default:
					t.Errorf("the handler was still running when the stop stage returned")
					return errCaseFailed
				}
				if h.err != nil {
					t.Errorf("a handler submitting in the stop stage's grace gave %v, want the job written", h.err)
					return errCaseFailed
				}
				got, err := queueOf(t, reg).Get(acme, h.id)
				if err != nil {
					t.Errorf("reading back the job submitted in the grace: %v", err)
					return errCaseFailed
				}
				if got.Status != jobs.StatusPending {
					t.Errorf("the job submitted in the grace is %s, want it pending", got.Status)
				}
				if n := rowCount(t, reg); n != 2 {
					t.Errorf("the job table holds %d row(s), want the first job and the one submitted in the grace", n)
				}
				return nil
			})
		})
	}
}

// TestCloseEndsTheQueuesAcceptance checks that after the queue's Close every
// method refuses with jobs.ErrNotRunning and leaves the job table as it was,
// while the database is still open.
func TestCloseEndsTheQueuesAcceptance(t *testing.T) {
	for _, e := range engines {
		t.Run(e.name, func(t *testing.T) {
			var (
				submit       jobs.Queue
				submitTx     txqueue.Queue
				database     db.Database
				acme         context.Context
				held         jobs.JobID
				startedFirst bool
				closed       bool
				enqueueErr   error
				enqueueTxErr error
				getErr       error
				cancelErr    error
				written      int64
				status       string
			)
			closer := core.Module{
				// Requiring only the database and a name sorting before the queue's
				// make the registry construct this module between the two, so it
				// closes after the queue and before the database.
				Name:     "aa.closer",
				Requires: []core.Requirement{{Token: (*db.Database)(nil)}},
				Init: func(_ context.Context, reg *core.Registry, _ any) error {
					var err error
					if submit, err = core.Resolve[jobs.Queue](reg); err != nil {
						return err
					}
					if submitTx, err = core.Resolve[txqueue.Queue](reg); err != nil {
						return err
					}
					database, err = core.Resolve[db.Database](reg)
					return err
				},
				Start: func(ctx context.Context, _ *core.Registry, _ any) error {
					_, err := submit.Enqueue(ctx, jobs.Task{Type: jobType})
					startedFirst = errors.Is(err, jobs.ErrNotRunning)
					return nil
				},
				Close: func(ctx context.Context, _ *core.Registry, _ any) error {
					closed = true
					_, enqueueErr = submit.Enqueue(acme, jobs.Task{Type: jobType})
					enqueueTxErr = database.DB().WithContext(acme).Transaction(func(tx *gorm.DB) error {
						_, err := submitTx.EnqueueTx(tx, jobs.Task{Type: jobType})
						return err
					})
					_, getErr = submit.Get(acme, held)
					cancelErr = submit.Cancel(acme, held)
					session := database.DB().WithContext(ctx)
					if err := session.Raw("SELECT count(*) FROM jobs").Row().Scan(&written); err != nil {
						return err
					}
					return session.Raw("SELECT status FROM jobs WHERE id = ?", string(held)).Row().Scan(&status)
				},
			}
			rec := &recorder{typ: jobType}
			e.on(t, host{jobs: quickJobs(), extra: []core.Module{consumer(rec), closer}}).
				drive(t, func(_ context.Context, reg *core.Registry) error {
					acme = tenantCtx(t, reg, "acme")
					var err error
					held, err = queueOf(t, reg).Enqueue(acme, jobs.Task{Type: jobType}, jobs.WithDelay(time.Hour))
					if err != nil {
						t.Errorf("enqueuing the job the closed queue is asked about: %v", err)
						return errCaseFailed
					}
					return nil
				})
			if !startedFirst {
				t.Fatal("the queue accepted a submission in the closer's Start, so the closer neither starts " +
					"before the queue nor closes after it, and the case no longer exercises that order")
			}
			if !closed {
				t.Fatal("the registry never ran the closer's Close")
			}
			for name, err := range map[string]error{
				"Enqueue": enqueueErr, "EnqueueTx": enqueueTxErr, "Get": getErr, "Cancel": cancelErr,
			} {
				if !errors.Is(err, jobs.ErrNotRunning) {
					t.Errorf("%s after the queue's Close gave %v, want ErrNotRunning", name, err)
				}
			}
			if written != 1 || status != string(jobs.StatusPending) {
				t.Errorf("the job table holds %d row(s) with the held job %q, want only the held job, still pending",
					written, status)
			}
		})
	}
}
