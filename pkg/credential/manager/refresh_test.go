package manager

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/credential"
)

// refreshSeed seeds a valid directory credential id of kind in dirTenant,
// creates its directory and applies columns to the row.
func refreshSeed(t *testing.T, f *dirFixture, id, kind string, columns map[string]any) credentialRow {
	t.Helper()
	row := f.seed(t, dirTenant, id, kind, nil)
	f.mustCreate(t, id)
	if len(columns) > 0 {
		refreshSet(t, f, id, columns)
	}
	return row
}

// refreshSet writes columns on the credential row id of dirTenant.
func refreshSet(t *testing.T, f *dirFixture, id string, columns map[string]any) {
	t.Helper()
	err := f.tm.database.session(t).Model(&credentialRow{}).
		Where("tenant_id = ? AND id = ?", dirTenant, id).Updates(columns).Error
	if err != nil {
		t.Fatalf("updating credential %s: %v", id, err)
	}
}

// refreshDBNow reads the database's present instant in epoch milliseconds.
func refreshDBNow(t *testing.T, f *dirFixture) int64 {
	t.Helper()
	now, err := f.store.refreshNow(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return now
}

// refreshAgo returns the instant d before the database's present one.
func refreshAgo(t *testing.T, f *dirFixture, d time.Duration) int64 {
	t.Helper()
	return refreshDBNow(t, f) - d.Milliseconds()
}

// refreshRun refreshes row in mode and fails the test on an error.
func refreshRun(t *testing.T, f *dirFixture, row credentialRow, mode renewMode) {
	t.Helper()
	if err := f.store.refresh(t.Context(), row, mode); err != nil {
		t.Fatalf("refresh(%s, mode %d): %v", row.ID, mode, err)
	}
}

// refreshIdleConfig makes the fixture's kind go idle after d.
func refreshIdleConfig(f *dirFixture, d time.Duration) {
	f.tm.m.cfg.kinds = map[string]kindConfig{dirKindName: {idleAfter: d}}
}

// refreshStaleUntilRefreshed makes the fixture's kind report a stale login
// until its Refresh has been called once.
func refreshStaleUntilRefreshed(f *dirFixture) {
	var refreshed atomic.Bool
	f.kind.inspectFn = func(credential.Dir) (credential.DirState, error) {
		return credential.DirState{Login: credential.LoginUsable, Stale: !refreshed.Load()}, nil
	}
	f.kind.refreshFn = func(context.Context, credential.Support, credential.Dir, credential.Runner, credential.RunSpec) error {
		refreshed.Store(true)
		return nil
	}
}

// refreshOutcomes returns the credential.refreshes counts by outcome.
func refreshOutcomes(t *testing.T, reader *sdkmetric.ManualReader) map[string]int64 {
	t.Helper()
	got := map[string]int64{}
	sum, ok := collected(t, reader, refreshesInstrument).Data.(metricdata.Sum[int64])
	if !ok {
		t.Fatalf("%s is not an int64 sum", refreshesInstrument)
	}
	for _, dp := range sum.DataPoints {
		kind, _ := dp.Attributes.Value(kindAttribute)
		outcome, _ := dp.Attributes.Value(outcomeAttribute)
		if kind.AsString() != dirKindName {
			t.Errorf("a refresh was counted for kind %q, want %q", kind.AsString(), dirKindName)
		}
		got[outcome.AsString()] += dp.Value
	}
	return got
}

// TestRefreshDueByStale checks that a foreground refresh runs only when the
// kind reports the token stale, and that a background refresh ignores
// staleness.
func TestRefreshDueByStale(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newDirFixture(t, e)
		refreshIdleConfig(f, time.Hour)
		row := refreshSeed(t, f, "c1", dirKindName, map[string]any{"content_changed_at": refreshAgo(t, f, time.Minute)})

		refreshRun(t, f, row, renewForeground)
		if n := f.kind.refreshCalls.count(); n != 0 {
			t.Fatalf("a usable token was refreshed %d times in the foreground", n)
		}

		refreshStaleUntilRefreshed(f)
		refreshRun(t, f, row, renewBackground)
		if n := f.kind.refreshCalls.count(); n != 0 {
			t.Fatalf("a stale token of a directory that is not idle was refreshed %d times in the background", n)
		}
		refreshRun(t, f, row, renewForeground)
		if n := f.kind.refreshCalls.count(); n != 1 {
			t.Fatalf("a stale token was refreshed %d times in the foreground, want 1", n)
		}
		refreshRun(t, f, row, renewForeground)
		if n := f.kind.refreshCalls.count(); n != 1 {
			t.Errorf("a token the refresh made usable was refreshed again: %d calls, want 1", n)
		}
	})
}

// TestRefreshDueByIdle checks that a background refresh runs once the
// directory has been idle for the configured interval, or the kind's own one
// when none is configured, and that a foreground refresh ignores idleness.
func TestRefreshDueByIdle(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newDirFixture(t, e)
		refreshIdleConfig(f, time.Hour)
		busy := refreshSeed(t, f, "busy", dirKindName, map[string]any{"content_changed_at": refreshAgo(t, f, 10*time.Minute)})
		idle := refreshSeed(t, f, "idle", dirKindName, map[string]any{"content_changed_at": refreshAgo(t, f, 2*time.Hour)})

		refreshRun(t, f, busy, renewBackground)
		if n := f.kind.refreshCalls.count(); n != 0 {
			t.Fatalf("a directory idle for ten minutes of an hour was refreshed %d times", n)
		}
		refreshRun(t, f, idle, renewForeground)
		if n := f.kind.refreshCalls.count(); n != 0 {
			t.Fatalf("an idle directory with a usable token was refreshed %d times in the foreground", n)
		}
		refreshRun(t, f, idle, renewBackground)
		calls := f.kind.refreshCalls.all()
		if len(calls) != 1 || calls[0].Spec.Dir.Credential != "idle" {
			t.Fatalf("background refreshes = %+v, want one of the idle directory", calls)
		}

		f.tm.m.cfg.kinds = nil
		f.kind.idleAfter = 5 * time.Minute
		refreshRun(t, f, busy, renewBackground)
		if n := f.kind.refreshCalls.count(); n != 2 {
			t.Errorf("without idle-after configured, the kind's five minutes did not apply: %d calls, want 2", n)
		}
	})
}

// TestRefreshIdleCountsFromLaterOfChangeAndRenewal checks that idleness counts
// from the later of the last content change and the last successful refresh,
// so a directory just refreshed is not refreshed again.
func TestRefreshIdleCountsFromLaterOfChangeAndRenewal(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newDirFixture(t, e)
		refreshIdleConfig(f, time.Hour)
		old, recent := refreshAgo(t, f, 3*time.Hour), refreshAgo(t, f, 10*time.Minute)
		renewed := refreshSeed(t, f, "renewed", dirKindName, map[string]any{"content_changed_at": old, "renewed_at": recent})
		changed := refreshSeed(t, f, "changed", dirKindName, map[string]any{"content_changed_at": recent, "renewed_at": old})
		both := refreshSeed(t, f, "both", dirKindName, map[string]any{"content_changed_at": old, "renewed_at": old})

		refreshRun(t, f, renewed, renewBackground)
		refreshRun(t, f, changed, renewBackground)
		if n := f.kind.refreshCalls.count(); n != 0 {
			t.Fatalf("a directory changed or refreshed ten minutes ago was refreshed %d times", n)
		}
		refreshRun(t, f, both, renewBackground)
		if n := f.kind.refreshCalls.count(); n != 1 {
			t.Fatalf("a directory idle for three hours was refreshed %d times, want 1", n)
		}
		refreshRun(t, f, both, renewBackground)
		if n := f.kind.refreshCalls.count(); n != 1 {
			t.Errorf("a directory just refreshed was refreshed again: %d calls, want 1", n)
		}
	})
}

// TestRefreshSkipsWithoutRunnerOrImage checks that a kind that runs the
// official tool is not refreshed, and no error is answered, without a runner,
// without a configured image or without a recorded run identity.
func TestRefreshSkipsWithoutRunnerOrImage(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newDirFixture(t, e)
		f.kind.needsRunner = true
		refreshStaleUntilRefreshed(f)
		row := refreshSeed(t, f, "c1", dirKindName, map[string]any{"run_uid": 1000, "run_gid": 1000})
		runner := f.tm.m.runner

		f.tm.m.runner = nil
		f.tm.m.cfg.kinds = map[string]kindConfig{dirKindName: {image: "tool:1"}}
		refreshRun(t, f, row, renewForeground)
		f.tm.m.runner = runner
		f.tm.m.cfg.kinds = nil
		refreshRun(t, f, row, renewForeground)
		if n := f.kind.refreshCalls.count(); n != 0 {
			t.Fatalf("a kind that needs a runner was refreshed %d times without a runner or an image", n)
		}
		for _, cause := range []string{refreshBlockedRunner, refreshBlockedImage} {
			if lines := refreshDebugs(f, "credential_id=c1", "cause="+cause); len(lines) != 1 {
				t.Errorf("Debug lines with cause %s: %q, want one", cause, lines)
			}
		}

		noIdentity := refreshSeed(t, f, "c2", dirKindName, nil)
		f.tm.m.cfg.kinds = map[string]kindConfig{dirKindName: {image: "tool:1"}}
		refreshRun(t, f, noIdentity, renewForeground)
		if n := f.kind.refreshCalls.count(); n != 0 {
			t.Fatalf("a credential without a run identity was refreshed %d times", n)
		}
		refreshRun(t, f, row, renewForeground)
		if n := f.kind.refreshCalls.count(); n != 1 {
			t.Errorf("with the runner, the image and the identity the refresh ran %d times, want 1", n)
		}
	})
}

// refreshDebugs returns the Debug records that contain every one of parts.
func refreshDebugs(f *dirFixture, parts ...string) []string {
	var out []string
	for _, line := range f.logs.atLevel("DEBUG") {
		keep := true
		for _, p := range parts {
			keep = keep && strings.Contains(line, p)
		}
		if keep {
			out = append(out, line)
		}
	}
	return out
}

// TestRefreshBuildsRunSpec checks the RunSpec, runner and Support the kind's
// Refresh receives.
func TestRefreshBuildsRunSpec(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newDirFixture(t, e)
		f.kind.needsRunner = true
		refreshStaleUntilRefreshed(f)
		f.tm.m.cfg.kinds = map[string]kindConfig{dirKindName: {image: "registry.example/tool:2"}}
		row := refreshSeed(t, f, "c1", dirKindName, map[string]any{"run_uid": 1234, "run_gid": 5678})

		refreshRun(t, f, row, renewForeground)
		calls := f.kind.refreshCalls.all()
		if len(calls) != 1 {
			t.Fatalf("Refresh was called %d times, want 1", len(calls))
		}
		want := credential.RunSpec{
			Image:   "registry.example/tool:2",
			User:    credential.User{UID: 1234, GID: 5678},
			Dir:     credential.DirRef{Tenant: dirTenant, Credential: "c1", Path: f.path(dirTenant, "c1")},
			Timeout: f.tm.tunables.RefreshTimeout,
		}
		if !reflect.DeepEqual(calls[0].Spec, want) {
			t.Errorf("RunSpec = %+v, want %+v", calls[0].Spec, want)
		}
		if calls[0].Runner != credential.Runner(f.runner) {
			t.Errorf("Refresh got runner %v, want the manager's", calls[0].Runner)
		}
		if calls[0].Support.Tenant != dirTenant || calls[0].Dir == nil {
			t.Errorf("Refresh got Support for tenant %q and dir %v", calls[0].Support.Tenant, calls[0].Dir)
		}
	})
}

// TestRefreshReinspectsAfterSuccess checks that what a successful refresh
// writes into the directory is recorded in the row's snapshot and digest and
// that renewed_at is set.
func TestRefreshReinspectsAfterSuccess(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newDirFixture(t, e)
		row := refreshSeed(t, f, "c1", dirKindName, nil)
		inspectRun(t, f, "c1")
		before := inspectRowOf(t, f, "c1")
		f.kind.inspectFn = func(credential.Dir) (credential.DirState, error) {
			return credential.DirState{Login: credential.LoginUsable, Stale: true}, nil
		}
		f.kind.refreshFn = func(_ context.Context, _ credential.Support, dir credential.Dir, _ credential.Runner, _ credential.RunSpec) error {
			return dir.WriteFile("auth.json", 0o600, []byte("fresh"))
		}
		start := refreshDBNow(t, f)

		refreshRun(t, f, row, renewForeground)
		got := inspectRowOf(t, f, "c1")
		want := []snapshotFile{{Path: "auth.json", Mode: 0o600, Content: []byte("fresh")}}
		if files := inspectFilesOf(t, got); !reflect.DeepEqual(files, want) {
			t.Errorf("snapshot = %+v, want %+v", files, want)
		}
		if got.ContentDigest != snapshotDigest(want) || got.Version != before.Version+1 {
			t.Errorf("digest %q, version %d; want %q and %d", got.ContentDigest, got.Version, snapshotDigest(want), before.Version+1)
		}
		if got.State != string(credential.StateValid) || got.RenewedAt == nil || *got.RenewedAt < start {
			t.Errorf("state %q, renewed_at %v; want valid and renewed_at from %d on", got.State, got.RenewedAt, start)
		}
	})
}

// TestRefreshInvalidatesWhenLoginDead checks that the inspection after a
// refresh, successful or failed, makes the credential invalid when the kind
// reports the login dead.
func TestRefreshInvalidatesWhenLoginDead(t *testing.T) {
	for _, failed := range []bool{false, true} {
		t.Run(fmt.Sprintf("failed=%v", failed), func(t *testing.T) {
			forEachEngine(t, func(t *testing.T, e engine) {
				f := newDirFixture(t, e)
				row := refreshSeed(t, f, "c1", dirKindName, nil)
				var dead atomic.Bool
				f.kind.inspectFn = func(credential.Dir) (credential.DirState, error) {
					if dead.Load() {
						return credential.DirState{Login: credential.LoginDead}, nil
					}
					return credential.DirState{Login: credential.LoginUsable, Stale: true}, nil
				}
				f.kind.refreshFn = func(_ context.Context, _ credential.Support, dir credential.Dir, _ credential.Runner, _ credential.RunSpec) error {
					dead.Store(true)
					if err := dir.WriteFile("auth.json", 0o600, []byte("revoked")); err != nil {
						return err
					}
					if failed {
						return errors.New("the tool exited with status 1")
					}
					return nil
				}

				err := f.store.refresh(t.Context(), row, renewForeground)
				if failed != (err != nil) {
					t.Fatalf("refresh = %v, want an error %v", err, failed)
				}
				got := inspectRowOf(t, f, "c1")
				if got.State != string(credential.StateInvalid) || got.InvalidReason != inspectReasonRejected || got.Snapshot != "" {
					t.Errorf("state %q, reason %q, snapshot %q; want invalid, rejected and none", got.State, got.InvalidReason, got.Snapshot)
				}
				if got.RenewedAt != nil {
					t.Errorf("renewed_at = %d after a refresh that left the login dead", *got.RenewedAt)
				}
				staged := f.tm.changes.stageCalls.all()
				if len(staged) != 1 || !reflect.DeepEqual(staged[0], inspectInvalidatedEvent("c1", inspectReasonRejected)) {
					t.Errorf("staged events = %+v, want one invalidation for rejected", staged)
				}
			})
		})
	}
}

// TestRefreshFailureKeepsState checks that a failed refresh leaves the state
// as it is, answers a classified error without the tool's output and logs the
// cause.
func TestRefreshFailureKeepsState(t *testing.T) {
	cases := []struct {
		name     string
		err      error
		cause    string
		sentinel error
	}{
		{"plain", errors.New("tool output: SECRET-TOKEN-1"), refreshCauseFailed, nil},
		{"timeout", fmt.Errorf("tool output: SECRET-TOKEN-1: %w", context.DeadlineExceeded), refreshCauseTimeout, context.DeadlineExceeded},
		{"rejected", fmt.Errorf("tool output: SECRET-TOKEN-1: %w", credential.ErrRejected), refreshCauseRejected, credential.ErrRejected},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			forEachEngine(t, func(t *testing.T, e engine) {
				f := newDirFixture(t, e)
				row := refreshSeed(t, f, "c1", dirKindName, nil)
				dirWriteHostFile(t, filepath.Join(f.path(dirTenant, "c1"), "auth.json"), "token")
				f.kind.inspectFn = func(credential.Dir) (credential.DirState, error) {
					return credential.DirState{Login: credential.LoginUsable, Stale: true}, nil
				}
				inspectRun(t, f, "c1")
				before := inspectRowOf(t, f, "c1")
				f.kind.refreshFn = func(context.Context, credential.Support, credential.Dir, credential.Runner, credential.RunSpec) error {
					return tc.err
				}

				err := f.store.refresh(t.Context(), row, renewForeground)
				if err == nil || strings.Contains(err.Error(), "SECRET") || !strings.Contains(err.Error(), tc.cause) {
					t.Fatalf("refresh = %v, want an error naming %s without the tool's output", err, tc.cause)
				}
				if tc.sentinel != nil && !errors.Is(err, tc.sentinel) {
					t.Errorf("refresh = %v, which does not wrap %v", err, tc.sentinel)
				}
				got := inspectRowOf(t, f, "c1")
				inspectRequireUnchanged(t, got, before)
				if got.RenewedAt != nil {
					t.Errorf("renewed_at = %d after a failed refresh", *got.RenewedAt)
				}
				if lines := inspectWarnings(f, "credential_id=c1", "cause="+tc.cause); len(lines) != 0 {
					t.Errorf("Warn lines with cause %s: %q, want none: the renewal entry writes it", tc.cause, lines)
				}
				if lines := refreshDebugs(f, "credential_id=c1", "cause="+tc.cause); len(lines) != 1 {
					t.Errorf("Debug lines with cause %s: %q, want one", tc.cause, lines)
				}
				if strings.Contains(f.logs.text(), "SECRET") {
					t.Errorf("the log carries the tool's output:\n%s", f.logs.text())
				}
			})
		})
	}
}

// TestRefreshSkipsNonValidAndGenericKinds checks that empty, invalid and
// deleting credentials and credentials of a generic kind are not refreshed.
func TestRefreshSkipsNonValidAndGenericKinds(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newDirFixture(t, e)
		refreshStaleUntilRefreshed(f)
		refreshIdleConfig(f, time.Minute)
		rows := []credentialRow{
			refreshSeed(t, f, "empty", dirKindName, map[string]any{"state": string(credential.StateEmpty)}),
			refreshSeed(t, f, "invalid", dirKindName, map[string]any{
				"state": string(credential.StateInvalid), "invalid_reason": inspectReasonRejected,
			}),
			refreshSeed(t, f, "deleting", dirKindName, map[string]any{"deleting": true}),
			refreshSeed(t, f, "generic", dirGenericKindName, nil),
		}
		for _, row := range rows {
			for _, mode := range []renewMode{renewForeground, renewBackground} {
				refreshRun(t, f, row, mode)
			}
			if got := inspectRowOf(t, f, row.ID); got.RenewedAt != nil || got.Version != 1 {
				t.Errorf("%s: renewed_at %v, version %d; want neither written", row.ID, got.RenewedAt, got.Version)
			}
		}
		if n := f.kind.refreshCalls.count(); n != 0 {
			t.Errorf("Refresh was called %d times", n)
		}
		if n := f.runner.runCalls.count(); n != 0 {
			t.Errorf("the runner ran %d times", n)
		}
	})
}

// TestRefreshInspectsUnderTheGate checks that the inspection after a refresh
// waits, at most renew-timeout, for an inspection of the same credential
// already under way, so that no two inspections of it run at once.
func TestRefreshInspectsUnderTheGate(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newDirFixture(t, e)
		f.tm.tunables.RenewTimeout = coretest.Scale(300 * time.Millisecond)
		refreshIdleConfig(f, time.Minute)
		row := refreshSeed(t, f, "c1", dirKindName, map[string]any{"content_changed_at": refreshAgo(t, f, time.Hour)})
		var running, most atomic.Int32
		var first atomic.Bool
		entered := make(chan struct{})
		release := make(chan struct{})
		f.kind.inspectFn = func(credential.Dir) (credential.DirState, error) {
			n := running.Add(1)
			defer running.Add(-1)
			for {
				m := most.Load()
				if n <= m || most.CompareAndSwap(m, n) {
					break
				}
			}
			if first.CompareAndSwap(false, true) {
				close(entered)
				select {
				case <-release:
				case <-time.After(coretest.Scale(10 * time.Second)):
				}
			}
			return credential.DirState{Login: credential.LoginUsable}, nil
		}
		ctx := t.Context()
		var other sync.WaitGroup
		f.kind.refreshFn = func(_ context.Context, _ credential.Support, dir credential.Dir, _ credential.Runner, _ credential.RunSpec) error {
			if err := dir.WriteFile("auth.json", 0o600, []byte("fresh")); err != nil {
				return err
			}
			other.Go(func() { _ = f.store.inspectSerial(ctx, dirTenant, "c1") })
			select {
			case <-entered:
			case <-time.After(coretest.Scale(10 * time.Second)):
				t.Error("the other inspection never reached the kind")
			}
			return nil
		}

		err := f.store.refresh(ctx, row, renewBackground)
		close(release)
		other.Wait()

		if n := most.Load(); n != 1 {
			t.Errorf("%d inspections of the credential ran at once, want 1", n)
		}
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("refresh = %v, want the wait for the other inspection bounded by renew-timeout", err)
		}
	})
}

// TestRefreshRecordsMetricAndAudit checks the outcome each refresh counts and
// that only a successful one writes the audit row.
func TestRefreshRecordsMetricAndAudit(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		sink := &auditSink{}
		f := newDirFixture(t, e, withAudit(sink))
		reader, meter := readerFor(t)
		in, err := newInstruments(meter)
		if err != nil {
			t.Fatal(err)
		}
		f.tm.m.inst = in
		var answer atomic.Pointer[credential.DirState]
		answer.Store(&credential.DirState{Login: credential.LoginUsable, Stale: true})
		f.kind.inspectFn = func(credential.Dir) (credential.DirState, error) {
			return *answer.Load(), nil
		}
		var fail atomic.Bool
		var written atomic.Int64
		f.kind.refreshFn = func(_ context.Context, _ credential.Support, dir credential.Dir, _ credential.Runner, _ credential.RunSpec) error {
			if err := dir.WriteFile("auth.json", 0o600, fmt.Appendf(nil, "token-%d", written.Add(1))); err != nil {
				return err
			}
			if fail.Load() {
				return errors.New("the tool exited with status 1")
			}
			return nil
		}
		ok := refreshSeed(t, f, "ok", dirKindName, nil)
		failing := refreshSeed(t, f, "failing", dirKindName, nil)
		dead := refreshSeed(t, f, "dead", dirKindName, nil)

		refreshRun(t, f, ok, renewForeground)
		fail.Store(true)
		if err := f.store.refresh(t.Context(), failing, renewForeground); err == nil {
			t.Fatalf("a failing refresh answered nil")
		}
		fail.Store(false)
		f.kind.refreshFn = func(_ context.Context, _ credential.Support, dir credential.Dir, _ credential.Runner, _ credential.RunSpec) error {
			answer.Store(&credential.DirState{Login: credential.LoginDead})
			return dir.WriteFile("auth.json", 0o600, []byte("revoked"))
		}
		refreshRun(t, f, dead, renewForeground)

		want := map[string]int64{refreshOutcomeOK: 1, refreshOutcomeFailed: 1, refreshOutcomeInvalid: 1}
		if got := refreshOutcomes(t, reader); !reflect.DeepEqual(got, want) {
			t.Errorf("refreshes by outcome = %v, want %v", got, want)
		}
		entries := sink.forAction(auditDirectoryRefreshed)
		if len(entries) != 1 || entries[0].Detail[auditCredentialIDKey] != "ok" {
			t.Errorf("refresh audit rows = %+v, want one for ok", entries)
		}
	})
}
