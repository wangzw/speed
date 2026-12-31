package manager

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"testing"
	"time"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/clock"
	"github.com/vislake/speed/pkg/clock/clocktest"
	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/tenant"
)

// stopRun is one run of a stop case. Under cut, a double's failure first
// cancels the run's context, as Stop cancels a round, and answers the
// context's error; otherwise the context stays live and the failure wraps
// context.Canceled.
type stopRun struct {
	cut    bool
	cancel context.CancelFunc
}

// fail is the failure a double answers in the run.
func (r stopRun) fail(ctx context.Context) error {
	if r.cut {
		r.cancel()
		return ctx.Err()
	}
	return fmt.Errorf("a call: %w", context.Canceled)
}

// stopLevels runs act once with the cut and once without, each on the manager
// build returns, and checks that each of msgs is logged once, at Debug under
// the cut and at live otherwise, and never at the other level.
func stopLevels(t *testing.T, build func(t *testing.T) *testManager, live slog.Level, msgs []string,
	act func(t *testing.T, tm *testManager, ctx context.Context, run stopRun),
) {
	t.Helper()
	for _, cut := range []bool{true, false} {
		tm := build(t)
		logs := &renewLogs{}
		tm.m.logger = slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
		ctx, cancel := context.WithCancel(t.Context())
		act(t, tm, ctx, stopRun{cut: cut, cancel: cancel})
		cancel()
		want, other := live, slog.LevelDebug
		if cut {
			want, other = slog.LevelDebug, live
		}
		for _, msg := range msgs {
			if got := logs.lines(want, msg); len(got) != 1 {
				t.Errorf("cut=%t: the lines at %v saying %q are %q, want one", cut, want, msg, got)
			}
			if got := logs.lines(other, msg); len(got) != 0 {
				t.Errorf("cut=%t: the lines at %v saying %q are %q, want none", cut, other, msg, got)
			}
		}
	}
}

// TestRenewLoopStopLogsNoError checks that stopping the module while the
// renewal round renews a value logs nothing at Error or Warn, the round's
// failure to read the renewal back being logged at Debug.
func TestRenewLoopStopLogsNoError(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		r := newRenewRig(t, e)
		r.seedCredential(t, renewTenant, "ph", renewPerHolderKind, nil)
		r.seedUse(t, renewTenant, renewHolder, "git", "ph", roundRequested(testEpoch))
		entered := make(chan struct{}, 1)
		r.perHolder.renewFn = func(ctx context.Context, _ credential.Support, _ map[string][]byte, _ map[string]string) (credential.Renewed, error) {
			select {
			case entered <- struct{}{}:
			default:
			}
			<-ctx.Done()
			return credential.Renewed{Fields: map[string][]byte{"token": []byte("issued")}}, nil
		}
		p := wrapManager(r.m, nil)
		t.Cleanup(func() { _ = p.stop(context.Background()) })
		if err := p.start(t.Context()); err != nil {
			t.Fatalf("start: %v", err)
		}
		renewAwait(t, entered, "the renewal of the round at start")
		if err := p.stop(context.Background()); err != nil {
			t.Fatalf("stop: %v", err)
		}

		for _, level := range []slog.Level{slog.LevelError, slog.LevelWarn} {
			if lines := r.logs.lines(level, ""); len(lines) != 0 {
				t.Errorf("the lines at %v are %q, want none: the module was stopping", level, lines)
			}
		}
		if lines := r.logs.lines(slog.LevelDebug, "the renewal round could not read a renewal back"); len(lines) != 1 {
			t.Errorf("the read-back lines at DEBUG are %q, want one", lines)
		}
	})
}

// TestStopLevelRenewRound checks that a row the renewal round cannot handle is
// logged at Debug once the round's context is canceled, and at Error while it
// is live, a cause wrapping context.Canceled included.
func TestStopLevelRenewRound(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		build := func(t *testing.T) *testManager {
			tm := newTestManager(t, e)
			tm.enter(t, renewTenant)
			row := renewCredentialRow(t, renewTenant, "d1", renewSharedKind)
			row.Deleting = true
			tablesMustCreate(t, tm.database, "credential d1", &row)
			return tm
		}
		stopLevels(t, build, slog.LevelError, []string{"the renewal round could not carry on a deletion"},
			func(t *testing.T, tm *testManager, ctx context.Context, run stopRun) {
				tm.deleter.deleteCredentialFn = func(ctx context.Context, _, _ string, _ deleteMode) error {
					return run.fail(ctx)
				}
				if err := tm.m.renewRound(ctx); (err != nil) != run.cut {
					t.Errorf("cut=%t: renewRound = %v", run.cut, err)
				}
			})
	})
}

// TestStopLevelDeleteDirectory checks that a directory a deletion cannot clear
// or remove is logged at Debug once the deletion's context is canceled, and at
// Warn while it is live or once its deadline has passed.
func TestStopLevelDeleteDirectory(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		build := func(t *testing.T) *testManager { return newTestManager(t, e) }
		msgs := []string{
			"the directory of a deleted credential could not be cleared",
			"the directory of a deleted credential could not be removed",
		}
		row := credentialRow{TenantID: renewTenant, ID: "d1", Form: string(credential.FormDirectory)}
		stopLevels(t, build, slog.LevelWarn, msgs, func(t *testing.T, tm *testManager, ctx context.Context, run stopRun) {
			tm.dirs.clearFn = func(ctx context.Context, _, _ string) error { return run.fail(ctx) }
			tm.dirs.removeFn = func(ctx context.Context, _, _ string) error { return run.fail(ctx) }
			if _, err := tm.m.credentialDeleteDirectory(ctx, tenant.CrossTenant(ctx), renewTenant, row, deletePersonal); err != nil {
				t.Errorf("cut=%t: credentialDeleteDirectory = %v", run.cut, err)
			}
		})

		tm := build(t)
		logs := &renewLogs{}
		tm.m.logger = slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
		ctx, cancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
		defer cancel()
		tm.dirs.clearFn = func(ctx context.Context, _, _ string) error { return ctx.Err() }
		tm.dirs.removeFn = func(ctx context.Context, _, _ string) error { return ctx.Err() }
		if _, err := tm.m.credentialDeleteDirectory(ctx, tenant.CrossTenant(t.Context()), renewTenant, row, deletePersonal); err != nil {
			t.Errorf("deadline passed: credentialDeleteDirectory = %v", err)
		}
		for _, msg := range msgs {
			if got := logs.lines(slog.LevelWarn, msg); len(got) != 1 {
				t.Errorf("deadline passed: the lines at WARN saying %q are %q, want one", msg, got)
			}
			if got := logs.lines(slog.LevelDebug, msg); len(got) != 0 {
				t.Errorf("deadline passed: the lines at DEBUG saying %q are %q, want none", msg, got)
			}
		}
	})
}

// TestStopLevelClearUnlocked checks that clearing a directory without the
// kind's lock is logged at Debug when the wait for the lock ends because the
// context is canceled, and at Warn while it is live.
func TestStopLevelClearUnlocked(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		var f *dirFixture
		build := func(t *testing.T) *testManager {
			f = newDirFixture(t, e)
			f.seed(t, dirTenant, "c1", dirKindName, nil)
			f.mustCreate(t, "c1")
			return f.tm
		}
		stopLevels(t, build, slog.LevelWarn, []string{"clearing a credential directory without the kind's lock"},
			func(t *testing.T, _ *testManager, ctx context.Context, run stopRun) {
				f.kind.lockFn = func(ctx context.Context, _ credential.Dir) (func(), error) { return nil, run.fail(ctx) }
				if err := f.store.clear(ctx, dirTenant, "c1"); err != nil {
					t.Errorf("cut=%t: clear = %v", run.cut, err)
				}
			})
	})
}

// TestStopLevelSweep checks that a failed sweep of the runner is logged at
// Debug once the scan round's context is canceled, and at Warn while it is
// live.
func TestStopLevelSweep(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		var runner *fakeRunner
		build := func(t *testing.T) *testManager {
			runner = &fakeRunner{}
			tm := newTestManager(t, e, withRunner(runner))
			tm.dirs.rootMountedFn = func(context.Context) bool { return true }
			return tm
		}
		stopLevels(t, build, slog.LevelWarn, []string{"sweeping the runner failed"},
			func(t *testing.T, tm *testManager, ctx context.Context, run stopRun) {
				runner.sweepFn = run.fail
				if err := tm.m.scanRound(ctx); (err != nil) != run.cut {
					t.Errorf("cut=%t: scanRound = %v", run.cut, err)
				}
			})
	})
}

// TestStopLevelReclaimEnter checks that a tenant whose reclaim rows cannot be
// worked off is logged at Debug once the context is canceled, and at Warn
// while it is live.
func TestStopLevelReclaimEnter(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		build := func(t *testing.T) *testManager { return newTestManager(t, e) }
		stopLevels(t, build, slog.LevelWarn, []string{"reclaim rows of a tenant could not be worked off"},
			func(t *testing.T, tm *testManager, ctx context.Context, run stopRun) {
				tm.m.txCatalog = &memberFakeTxCatalog{
					TxCatalog: tm.m.txCatalog,
					getTxFn: func(ctx context.Context, _ *gorm.DB, _ tenant.ID) (tenant.Tenant, bool, error) {
						return tenant.Tenant{}, false, run.fail(ctx)
					},
				}
				if entered := tm.m.reclaimEnter(ctx, renewTenant); entered != nil {
					t.Errorf("cut=%t: reclaimEnter entered a tenant it could not read", run.cut)
				}
			})
	})
}

// TestStopLevelReclaimRow checks that a reclaim row that cannot be worked off
// is logged at Debug once the context is canceled, and at Warn while it is
// live.
func TestStopLevelReclaimRow(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		build := func(t *testing.T) *testManager { return newTestManager(t, e) }
		stopLevels(t, build, slog.LevelWarn, []string{"a reclaim row could not be worked off"},
			func(_ *testing.T, tm *testManager, ctx context.Context, run stopRun) {
				tm.dirs.clearFn = func(ctx context.Context, _, _ string) error { return run.fail(ctx) }
				tm.m.reclaimOne(ctx, renewTenant, "d1")
			})
	})
}

// TestStopLevelReconcile checks that a user whose membership cannot be read is
// logged at Debug once the reconciliation's context is canceled, and at Warn
// while it is live.
func TestStopLevelReconcile(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		build := func(t *testing.T) *testManager { return newTestManager(t, e) }
		stopLevels(t, build, slog.LevelWarn, []string{"the membership or account of a user could not be read"},
			func(t *testing.T, tm *testManager, ctx context.Context, run stopRun) {
				_, memberships := reconcileInstall(tm, nil, nil)
				memberships.membershipFn = func(ctx context.Context, _ string, _ authn.AccountID) (authn.Membership, bool, error) {
					return authn.Membership{}, false, run.fail(ctx)
				}
				if err := tm.m.reconcileUser(ctx, memberOrgA, memberAlice); err != nil {
					t.Errorf("cut=%t: reconcileUser = %v, want nil", run.cut, err)
				}
			})
	})
}

// stopEnd is how a case ends the context of the work a double interrupts.
type stopEnd int

const (
	// stopLive keeps the context live; the double fails with an error wrapping
	// context.Canceled.
	stopLive stopEnd = iota
	// stopCanceled cancels the context, as Stop cancels a round; the double
	// fails with an error that wraps nothing.
	stopCanceled
	// stopExpired moves the manual clock past the context's deadline; the
	// double fails with the context's error.
	stopExpired
)

// stopEnds lists every stopEnd.
var stopEnds = []stopEnd{stopLive, stopCanceled, stopExpired}

func (s stopEnd) String() string { return [...]string{"live", "canceled", "expired"}[s] }

// stopWork returns the context a case runs the work under, and the function a
// double calls with the context it was given: it ends the work's context as s
// says, waits until the double's context has ended too, and returns the
// failure the double answers.
func stopWork(t *testing.T, clk *clocktest.Manual, s stopEnd) (context.Context, func(given context.Context) error) {
	t.Helper()
	var ctx context.Context
	var cancel context.CancelFunc
	if s == stopExpired {
		ctx, cancel = clock.WithDeadline(t.Context(), clk, clk.Now().Add(time.Minute))
	} else {
		ctx, cancel = context.WithCancel(t.Context())
	}
	t.Cleanup(cancel)
	return ctx, func(given context.Context) error {
		switch s {
		case stopLive:
			return fmt.Errorf("a call: %w", context.Canceled)
		case stopCanceled:
			cancel()
		case stopExpired:
			clk.Advance(2 * time.Minute)
		}
		renewAwait(t, ctx.Done(), "the end of the work's context")
		renewAwait(t, given.Done(), "the end of the double's context")
		if s == stopCanceled {
			return errors.New("the call was cut short")
		}
		return ctx.Err()
	}
}

// stopMeter makes tm record its metrics to the reader it returns.
func stopMeter(t *testing.T, tm *testManager) *sdkmetric.ManualReader {
	t.Helper()
	reader, meter := readerFor(t)
	inst, err := newInstruments(meter)
	if err != nil {
		t.Fatalf("newInstruments: %v", err)
	}
	tm.m.inst = inst
	return reader
}

// stopOutcomes returns the counts of the counter name by outcome.
func stopOutcomes(t *testing.T, reader *sdkmetric.ManualReader, name string) map[string]int64 {
	t.Helper()
	got := map[string]int64{}
	for _, p := range counterPoints(t, reader, name) {
		outcome, _ := p.Attributes.Value(outcomeAttribute)
		got[outcome.AsString()] += p.Value
	}
	return got
}

// stopQuiet fails the case for each line logs holds at Warn or Error.
func stopQuiet(t *testing.T, logs *renewLogs) {
	t.Helper()
	for _, level := range []slog.Level{slog.LevelError, slog.LevelWarn} {
		if lines := logs.lines(level, ""); len(lines) != 0 {
			t.Errorf("the lines at %v are %q, want none: the work was interrupted", level, lines)
		}
	}
}

// TestStopRenewalNotCounted checks that a background renewal failing once its
// context is canceled counts no attempt, stages no failure, logs nothing above
// Debug and counts as canceled, an ErrRejected included, which leaves the
// credential valid; that a failure under a live context or a passed deadline,
// and a foreground one whose caller canceled, counts as before; and that a
// value and an original the renewer hands back after the cancel are written.
func TestStopRenewalNotCounted(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		rig := func(t *testing.T) (*renewRig, *sdkmetric.ManualReader) {
			r := newRenewRig(t, e)
			reader := stopMeter(t, r.testManager)
			r.seedCredential(t, renewTenant, "c1", renewSharedKind, nil)
			r.seedUse(t, renewTenant, renewHolder, "gh", "c1", nil)
			return r, reader
		}
		for _, end := range stopEnds {
			t.Run(end.String(), func(t *testing.T) {
				r, reader := rig(t)
				ctx, fail := stopWork(t, r.manual, end)
				r.shared.renewFn = func(ctx context.Context, _ credential.Support, _ map[string][]byte, _ map[string]string) (credential.Renewed, error) {
					return credential.Renewed{}, fail(ctx)
				}
				if err := r.m.renewer.renew(ctx, renewTargetOf("c1"), renewBackground); err != nil {
					t.Fatalf("renew = %v, want nil in the background", err)
				}

				row := r.credential(t, "c1")
				if row.LeaseHolder != "" || row.LeaseUntil != nil {
					t.Errorf("the lease is %q until %v, want it released", row.LeaseHolder, row.LeaseUntil)
				}
				staged := len(r.stagedOf(credential.EventRenewalFailed))
				outcomes := stopOutcomes(t, reader, renewalsInstrument)
				if end == stopCanceled {
					if row.Attempts != 0 || row.NextAttemptAt != nil || row.LastError != "" || row.FailureNotified || staged != 0 {
						t.Errorf("the interrupted renewal left attempts %d, next attempt %v, last_error %q, notified %t, %d staged failures; want none",
							row.Attempts, row.NextAttemptAt, row.LastError, row.FailureNotified, staged)
					}
					stopQuiet(t, r.logs)
					if want := map[string]int64{"canceled": 1}; !maps.Equal(outcomes, want) {
						t.Errorf("renewals by outcome = %v, want %v", outcomes, want)
					}
					return
				}
				if row.Attempts != 1 || row.NextAttemptAt == nil || row.LastError != renewCauseUpstream || !row.FailureNotified || staged != 1 {
					t.Errorf("the failure left attempts %d, next attempt %v, last_error %q, notified %t, %d staged failures; want 1, a backoff, upstream, notified, 1",
						row.Attempts, row.NextAttemptAt, row.LastError, row.FailureNotified, staged)
				}
				if lines := r.logs.lines(slog.LevelWarn, "a renewal failed"); len(lines) != 1 {
					t.Errorf("the failure Warns are %q, want one", lines)
				}
				if lines := r.logs.lines(slog.LevelError, "a value expired and could not be renewed"); len(lines) != 1 {
					t.Errorf("the expiry Errors are %q, want one", lines)
				}
				if want := map[string]int64{renewalRetry: 1}; !maps.Equal(outcomes, want) {
					t.Errorf("renewals by outcome = %v, want %v", outcomes, want)
				}
			})
		}

		t.Run("success after the cancel", func(t *testing.T) {
			r, reader := rig(t)
			ctx, fail := stopWork(t, r.manual, stopCanceled)
			r.shared.renewFn = func(ctx context.Context, _ credential.Support, _ map[string][]byte, _ map[string]string) (credential.Renewed, error) {
				_ = fail(ctx)
				return credential.Renewed{
					Fields: map[string][]byte{"token": []byte("fresh")},
					State:  map[string][]byte{"refresh": []byte("rotated")},
				}, nil
			}
			if err := r.m.renewer.renew(ctx, renewTargetOf("c1"), renewBackground); err != nil {
				t.Fatalf("renew = %v, want nil", err)
			}
			row := r.credential(t, "c1")
			if value, original := renewDecoded(t, row.Value)["token"], renewDecoded(t, row.Fields)["refresh"]; value != "fresh" || original != "rotated" {
				t.Errorf("the row holds the value %q and the original %q, want fresh and rotated", value, original)
			}
			if got, want := stopOutcomes(t, reader, renewalsInstrument), map[string]int64{renewalOK: 1}; !maps.Equal(got, want) {
				t.Errorf("renewals by outcome = %v, want %v", got, want)
			}
		})

		t.Run("rejected after the cancel", func(t *testing.T) {
			r, reader := rig(t)
			ctx, fail := stopWork(t, r.manual, stopCanceled)
			r.shared.renewFn = func(ctx context.Context, _ credential.Support, _ map[string][]byte, _ map[string]string) (credential.Renewed, error) {
				_ = fail(ctx)
				return credential.Renewed{}, fmt.Errorf("the provider refused the original: %w", credential.ErrRejected)
			}
			if err := r.m.renewer.renew(ctx, renewTargetOf("c1"), renewBackground); err != nil {
				t.Fatalf("renew = %v, want nil in the background", err)
			}
			row := r.credential(t, "c1")
			invalidated := len(r.stagedOf(credential.EventCredentialInvalidated))
			if row.State != string(credential.StateValid) || row.InvalidReason != "" || row.Attempts != 0 || invalidated != 0 {
				t.Errorf("the interrupted renewal left state %q, reason %q, attempts %d, %d staged invalidations; want valid and none",
					row.State, row.InvalidReason, row.Attempts, invalidated)
			}
			stopQuiet(t, r.logs)
			if got, want := stopOutcomes(t, reader, renewalsInstrument), map[string]int64{"canceled": 1}; !maps.Equal(got, want) {
				t.Errorf("renewals by outcome = %v, want %v", got, want)
			}
		})

		t.Run("foreground, caller canceled", func(t *testing.T) {
			r, reader := rig(t)
			ctx, fail := stopWork(t, r.manual, stopCanceled)
			r.shared.renewFn = func(ctx context.Context, _ credential.Support, _ map[string][]byte, _ map[string]string) (credential.Renewed, error) {
				return credential.Renewed{}, fail(ctx)
			}
			if err := r.m.renewer.renew(ctx, renewTargetOf("c1"), renewForeground); !errors.Is(err, credential.ErrUpstream) {
				t.Fatalf("renew = %v, want ErrUpstream in the foreground", err)
			}
			row := r.credential(t, "c1")
			if row.Attempts != 1 || row.NextAttemptAt == nil || row.LastError != renewCauseUpstream {
				t.Errorf("the failure left attempts %d, next attempt %v, last_error %q; want 1, a backoff, upstream",
					row.Attempts, row.NextAttemptAt, row.LastError)
			}
			if lines := r.logs.lines(slog.LevelWarn, "a renewal failed"); len(lines) != 1 {
				t.Errorf("the failure Warns are %q, want one", lines)
			}
			if got, want := stopOutcomes(t, reader, renewalsInstrument), map[string]int64{renewalRetry: 1}; !maps.Equal(got, want) {
				t.Errorf("renewals by outcome = %v, want %v", got, want)
			}
		})
	})
}

// TestStopRefreshNotCounted checks that a background refresh of an idle
// directory failing once its context is canceled counts no attempt, logs
// nothing above Debug and counts as canceled, and that a failure under a live
// context or a passed deadline, and a foreground one whose caller canceled,
// counts as before.
func TestStopRefreshNotCounted(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		rig := func(t *testing.T) (*renewRig, *sdkmetric.ManualReader) {
			r := newRenewRig(t, e, withConfig(config{directoryRoot: t.TempDir()}), withRealConstructors("newDirStore"))
			reader := stopMeter(t, r.testManager)
			r.dir.idleAfter = time.Hour
			r.seedCredential(t, renewTenant, "dir", renewDirKind, nil)
			return r, reader
		}
		for _, end := range stopEnds {
			t.Run(end.String(), func(t *testing.T) {
				r, reader := rig(t)
				ctx, fail := stopWork(t, r.manual, end)
				r.dir.refreshFn = func(ctx context.Context, _ credential.Support, _ credential.Dir, _ credential.Runner, _ credential.RunSpec) error {
					return fail(ctx)
				}
				if err := r.m.renewer.renew(ctx, renewTargetOf("dir"), renewBackground); err != nil {
					t.Fatalf("renew = %v, want nil in the background", err)
				}
				if n := r.dir.refreshCalls.count(); n != 1 {
					t.Fatalf("the directory kind was refreshed %d times, want once", n)
				}

				row := r.credential(t, "dir")
				if row.LeaseHolder != "" || row.LeaseUntil != nil {
					t.Errorf("the lease is %q until %v, want it released", row.LeaseHolder, row.LeaseUntil)
				}
				outcomes := stopOutcomes(t, reader, refreshesInstrument)
				if end == stopCanceled {
					if row.Attempts != 0 || row.NextAttemptAt != nil || row.LastError != "" {
						t.Errorf("the interrupted refresh left attempts %d, next attempt %v, last_error %q; want none",
							row.Attempts, row.NextAttemptAt, row.LastError)
					}
					stopQuiet(t, r.logs)
					if want := map[string]int64{"canceled": 1}; !maps.Equal(outcomes, want) {
						t.Errorf("refreshes by outcome = %v, want %v", outcomes, want)
					}
					return
				}
				if row.Attempts != 1 || row.NextAttemptAt == nil || row.LastError != renewCauseUpstream {
					t.Errorf("the failure left attempts %d, next attempt %v, last_error %q; want 1, a backoff, upstream",
						row.Attempts, row.NextAttemptAt, row.LastError)
				}
				if lines := r.logs.lines(slog.LevelWarn, "a directory credential could not be refreshed"); len(lines) != 1 {
					t.Errorf("the failure Warns are %q, want one", lines)
				}
				if want := map[string]int64{refreshOutcomeFailed: 1}; !maps.Equal(outcomes, want) {
					t.Errorf("refreshes by outcome = %v, want %v", outcomes, want)
				}
			})
		}

		t.Run("foreground, caller canceled", func(t *testing.T) {
			r, reader := rig(t)
			r.dir.inspectFn = func(credential.Dir) (credential.DirState, error) {
				return credential.DirState{Login: credential.LoginUsable, Stale: true}, nil
			}
			ctx, fail := stopWork(t, r.manual, stopCanceled)
			r.dir.refreshFn = func(ctx context.Context, _ credential.Support, _ credential.Dir, _ credential.Runner, _ credential.RunSpec) error {
				return fail(ctx)
			}
			if err := r.m.renewer.renew(ctx, renewTargetOf("dir"), renewForeground); err != nil {
				t.Fatalf("renew = %v, want nil", err)
			}
			row := r.credential(t, "dir")
			if row.Attempts != 1 || row.NextAttemptAt == nil || row.LastError != renewCauseUpstream {
				t.Errorf("the failure left attempts %d, next attempt %v, last_error %q; want 1, a backoff, upstream",
					row.Attempts, row.NextAttemptAt, row.LastError)
			}
			if lines := r.logs.lines(slog.LevelWarn, "a directory credential could not be refreshed"); len(lines) != 1 {
				t.Errorf("the failure Warns are %q, want one", lines)
			}
			if got, want := stopOutcomes(t, reader, refreshesInstrument), map[string]int64{refreshOutcomeFailed: 1}; !maps.Equal(got, want) {
				t.Errorf("refreshes by outcome = %v, want %v", got, want)
			}
		})
	})
}

// TestStopRevocationNotCounted checks that a revocation failing once its
// context is canceled leaves its row as it was, one failure short of
// revoke-attempts included, and logs nothing above Debug, and that a failure
// under a live context or a passed deadline is counted, and given up at the
// limit, as before.
func TestStopRevocationNotCounted(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		for _, end := range stopEnds {
			t.Run(end.String(), func(t *testing.T) {
				for _, before := range []int64{0, 2} {
					t.Run(fmt.Sprintf("attempts %d", before), func(t *testing.T) {
						r := newRevokeRig(t, e)
						r.tunables.RevokeAttempts = 3
						r.seedCredential(t, renewTenant, "c1", renewPerHolderKind, nil)
						revokeSeed(t, r, renewTenant, "r1", "c1", renewHolder, func(row *revocationRow) { row.Attempts = before })
						ctx, fail := stopWork(t, r.manual, end)
						r.perHolder.revokeFn = func(ctx context.Context, _ credential.Support, _, _ map[string][]byte) error {
							return fail(ctx)
						}
						if err := r.m.revoker.revokeMarked(ctx, renewTenant, revokeSelector{credentialID: "c1"}); err != nil {
							t.Fatalf("revokeMarked = %v, want nil", err)
						}

						row, kept := revokeRows(t, r, renewTenant)["r1"]
						if end == stopCanceled {
							if !kept || row.Attempts != before || row.NextAttemptAt != nil {
								t.Errorf("the interrupted revocation left the row kept %t with attempts %d, next attempt %v; want it kept as it was",
									kept, row.Attempts, row.NextAttemptAt)
							}
							stopQuiet(t, r.logs)
							return
						}
						if lines := r.logs.lines(slog.LevelWarn, "a revocation failed"); len(lines) != 1 {
							t.Errorf("the failure Warns are %q, want one", lines)
						}
						givenUp := r.logs.lines(slog.LevelError, "given up")
						if before == 2 {
							if kept || len(givenUp) != 1 {
								t.Errorf("at the limit the row is kept %t and the give-up Errors are %q; want it dropped with one", kept, givenUp)
							}
							return
						}
						if !kept || row.Attempts != 1 || row.NextAttemptAt == nil || len(givenUp) != 0 {
							t.Errorf("the failure left the row kept %t with attempts %d, next attempt %v, give-up Errors %q; want it kept with 1 and a backoff",
								kept, row.Attempts, row.NextAttemptAt, givenUp)
						}
					})
				}
			})
		}
	})
}
