package manager

import (
	"context"
	"fmt"
	"log/slog"
	"testing"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/authn"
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
// Warn while it is live.
func TestStopLevelDeleteDirectory(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		build := func(t *testing.T) *testManager { return newTestManager(t, e) }
		msgs := []string{
			"the directory of a deleted credential could not be cleared",
			"the directory of a deleted credential could not be removed",
		}
		stopLevels(t, build, slog.LevelWarn, msgs, func(t *testing.T, tm *testManager, ctx context.Context, run stopRun) {
			tm.dirs.clearFn = func(ctx context.Context, _, _ string) error { return run.fail(ctx) }
			tm.dirs.removeFn = func(ctx context.Context, _, _ string) error { return run.fail(ctx) }
			row := credentialRow{TenantID: renewTenant, ID: "d1", Form: string(credential.FormDirectory)}
			if _, err := tm.m.credentialDeleteDirectory(ctx, tenant.CrossTenant(ctx), renewTenant, row, deletePersonal); err != nil {
				t.Errorf("cut=%t: credentialDeleteDirectory = %v", run.cut, err)
			}
		})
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
