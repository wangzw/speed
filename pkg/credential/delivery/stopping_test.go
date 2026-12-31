package delivery

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"testing"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"

	"github.com/vislake/speed/pkg/clock"
)

// startLoops starts the loops of f's delivery as the module does and returns
// what stops them, which the case's cleanup calls too.
func (f *roundFixture) startLoops(t *testing.T) (stop func()) {
	t.Helper()
	p := &product{deliverer: f.td.d}
	if err := p.start(t.Context()); err != nil {
		t.Fatalf("start: %v", err)
	}
	stop = func() {
		if err := p.stop(context.Background()); err != nil {
			t.Errorf("stop: %v", err)
		}
	}
	t.Cleanup(stop)
	return stop
}

// TestConvergeRoundStopIsNotAFailure checks that a convergence the module's
// stop cuts short, and a tenant a round cannot read once its context is
// canceled, are neither logged at Warn nor counted as failed.
func TestConvergeRoundStopIsNotAFailure(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newRoundFixture(t, e)
		f.register(t, tablesTestTenant)
		env := Environment{Kind: fakeCarrierKind, ID: "stopping"}
		f.seedPlan(t, tablesTestTenant, env, nil)
		f.serve(holder(tablesTestTenant, env.Kind, env.ID, 1))
		entered := make(chan struct{}, 1)
		f.td.converger.convergeFn = func(ctx context.Context, _ Environment, _ bool) error {
			select {
			case entered <- struct{}{}:
			default:
			}
			<-ctx.Done()
			return fmt.Errorf("converging: %w", ctx.Err())
		}
		stop := f.startLoops(t)
		queueReceive(t, entered, "the convergence of the round at start")
		stop()

		canceled, cancel := context.WithCancel(f.td.enter(t, string(tablesTestTenant)))
		cancel()
		r := &convergeRun{d: f.td.d, scope: newTenantScope(f.td.d, true), pending: map[string]int64{}}
		r.converge(canceled, env)
		if err := r.consider(canceled, holder(tablesTestTenant, env.Kind, env.ID, 1)); err != nil {
			t.Errorf("consider with an unreadable tenant = %v, want nil", err)
		}
		if n := r.failed.Load(); n != 0 {
			t.Errorf("failed = %d once the round's context was canceled, want 0", n)
		}
		if lines := f.logLines("level=WARN", "converging an environment failed"); len(lines) != 0 {
			t.Errorf("warnings %q, want none: the module was stopping", lines)
		}
	})
}

// TestConvergeRoundCanceledCauseIsAFailure checks that, while the round's
// context is live, a failed convergence is logged at Warn and counted whether
// its cause is an ordinary error or one wrapping context.Canceled.
func TestConvergeRoundCanceledCauseIsAFailure(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newRoundFixture(t, e)
		f.register(t, tablesTestTenant)
		for _, id := range []string{"broken", "call-canceled"} {
			f.seedPlan(t, tablesTestTenant, Environment{Kind: fakeCarrierKind, ID: id}, nil)
			f.serve(holder(tablesTestTenant, fakeCarrierKind, id, 1))
		}
		f.td.converger.convergeFn = func(_ context.Context, env Environment, _ bool) error {
			if env.ID == "broken" {
				return errors.New("the carrier broke")
			}
			return fmt.Errorf("a carrier call: %w", context.Canceled)
		}

		if err := f.td.d.convergeRound(t.Context()); err != nil {
			t.Fatalf("convergeRound = %v, want nil", err)
		}
		if warned := f.logLines("level=WARN", "converging an environment failed"); len(warned) != 2 {
			t.Errorf("warnings %q, want one for each environment", warned)
		}
		if summary := f.logLines("a convergence round ended"); len(summary) != 1 || !containsAll(summary[0], "failed=2") {
			t.Errorf("summary %q, want failed=2", summary)
		}
	})
}

// TestLivenessStopIsNotAFailure checks that a check the module's stop cuts
// short is not logged at Warn.
func TestLivenessStopIsNotAFailure(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newLivenessFixture(t, e)
		f.register(t, tablesTestTenant)
		f.seedPlans(t, tablesTestTenant, fakeCarrierKind, "stopping")
		entered := make(chan struct{}, 1)
		f.td.carrier.statFn = func(ctx context.Context, _ string) (CarrierInfo, error) {
			select {
			case entered <- struct{}{}:
			default:
			}
			<-ctx.Done()
			return CarrierInfo{}, ctx.Err()
		}
		stop := f.startLoops(t)
		f.td.manual.Advance(f.td.tunables.LivenessInterval)
		queueReceive(t, entered, "the check of the liveness round")
		stop()

		if lines := f.logLines("level=WARN", "checking an environment failed"); len(lines) != 0 {
			t.Errorf("warnings %q, want none: the module was stopping", lines)
		}
	})
}

// TestLivenessCanceledCauseIsAFailure checks that, while the round's context
// is live, a failed check is logged at Warn whether its cause is an ordinary
// error or one wrapping context.Canceled.
func TestLivenessCanceledCauseIsAFailure(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newLivenessFixture(t, e)
		f.register(t, tablesTestTenant)
		f.seedPlans(t, tablesTestTenant, fakeCarrierKind, "broken", "call-canceled")
		f.td.carrier.statFn = func(_ context.Context, id string) (CarrierInfo, error) {
			if id == "broken" {
				return CarrierInfo{}, errors.New("the daemon does not answer")
			}
			return CarrierInfo{}, fmt.Errorf("a carrier call: %w", context.Canceled)
		}

		if err := f.td.d.livenessRound(t.Context()); err != nil {
			t.Fatalf("livenessRound = %v, want nil", err)
		}
		if warned := f.logLines("level=WARN", "checking an environment failed"); len(warned) != 2 {
			t.Errorf("warnings %q, want one for each environment", warned)
		}
	})
}

// TestWriteCutByStopCountsCanceled checks that a carrier call cut short
// because the convergence's context ended, as the module's stop ends it,
// counts under the outcome canceled and not under failed.
func TestWriteCutByStopCountsCanceled(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		reader, meter := readerFor(t)
		f := newConvergeFixture(t, e, withRealConstructors("newLeaser"), withMeter(meter))
		f.tokenValue("t")
		f.seedPlan(t, filesPlan("/f"), nil, nil)
		ctx, stop := context.WithCancel(f.ctx)
		defer stop()
		f.td.carrier.writeFileFn = func(callCtx context.Context, _, _ string, _ fs.FileMode, _ []byte) error {
			stop()
			<-callCtx.Done()
			return callCtx.Err()
		}

		if err := f.td.d.converger.converge(ctx, convergeEnv, true); !errors.Is(err, context.Canceled) {
			t.Fatalf("converge = %v, want an error wrapping context.Canceled", err)
		}
		if got, want := deliveriesByOutcome(t, reader), map[string]int64{"canceled": 1}; !maps.Equal(got, want) {
			t.Errorf("credential.deliveries by outcome = %v, want %v", got, want)
		}
	})
}

// TestWriteTimeoutCountsFailed checks that a carrier call cut short by
// write-timeout while the convergence's context is live counts under the
// outcome failed and not under canceled.
func TestWriteTimeoutCountsFailed(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		reader, meter := readerFor(t)
		f := newConvergeFixture(t, e, withMeter(meter))
		f.tokenValue("t")
		f.seedPlan(t, filesPlan("/f"), nil, nil)
		entered := make(chan struct{}, 1)
		f.td.carrier.writeFileFn = func(ctx context.Context, _, _ string, _ fs.FileMode, _ []byte) error {
			entered <- struct{}{}
			<-ctx.Done()
			return ctx.Err()
		}
		f.td.expectLogs(t, writeFailedLog("/f", context.DeadlineExceeded, "WriteFile of /f outlasts write-timeout"))
		done := make(chan error, 1)
		go func() { done <- f.converge(true) }()
		queueReceive(t, entered, "the write")
		f.td.manual.Advance(f.td.tunables.WriteTimeout)

		if err := queueReceive(t, done, "the convergence"); err != nil {
			t.Fatalf("converge = %v", err)
		}
		if got, want := deliveriesByOutcome(t, reader), map[string]int64{"failed": 1}; !maps.Equal(got, want) {
			t.Errorf("credential.deliveries by outcome = %v, want %v", got, want)
		}
	})
}

// TestWriteCutByCallerDeadlineCountsFailed checks that a foreground carrier
// call cut short because the caller's deadline passed before write-timeout
// counts under the outcome failed and not under canceled.
func TestWriteCutByCallerDeadlineCountsFailed(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		reader, meter := readerFor(t)
		f := newConvergeFixture(t, e, withRealConstructors("newLeaser"), withMeter(meter))
		f.tokenValue("t")
		f.seedPlan(t, filesPlan("/f"), nil, nil)
		ctx, cancel := clock.WithTimeout(f.ctx, f.td.manual, f.td.tunables.WriteTimeout/2)
		defer cancel()
		entered := make(chan struct{}, 1)
		f.td.carrier.writeFileFn = func(callCtx context.Context, _, _ string, _ fs.FileMode, _ []byte) error {
			entered <- struct{}{}
			<-callCtx.Done()
			return callCtx.Err()
		}
		done := make(chan error, 1)
		go func() { done <- f.td.d.converger.converge(ctx, convergeEnv, true) }()
		queueReceive(t, entered, "the write")
		f.td.manual.Advance(f.td.tunables.WriteTimeout / 2)

		if err := queueReceive(t, done, "the convergence"); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("converge = %v, want an error wrapping context.DeadlineExceeded", err)
		}
		if got, want := deliveriesByOutcome(t, reader), map[string]int64{"failed": 1}; !maps.Equal(got, want) {
			t.Errorf("credential.deliveries by outcome = %v, want %v", got, want)
		}
	})
}

// deliveriesByOutcome returns the credential.deliveries count of each outcome.
func deliveriesByOutcome(t *testing.T, reader *sdkmetric.ManualReader) map[string]int64 {
	t.Helper()
	got := map[string]int64{}
	for _, p := range sumPoints(t, collected(t, reader, deliveriesInstrument)) {
		got[labelsOf(p.Attributes)[outcomeAttribute]] += p.Value
	}
	return got
}
