package manager

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/tenant"
)

// The tenants of the scan and watch cases. The roster accepts only slugs of at
// least three characters.
const (
	scanTenantA    = "scan-a"
	scanTenantB    = "scan-b"
	scanTenantGone = "scan-gone"
)

// newScanFixture is newDirFixture whose watcher, once a scan round starts it,
// is stopped before the fixture is torn down.
func newScanFixture(t *testing.T, e engine, opts ...testOption) *dirFixture {
	t.Helper()
	f := newDirFixture(t, e, opts...)
	t.Cleanup(func() {
		if err := f.store.Close(); err != nil {
			t.Errorf("closing the directory store: %v", err)
		}
	})
	return f
}

// scanAdd registers the tenant, inserts a valid directory credential id of
// kind in it, creates its directory and writes files, each path relative to
// the directory with its content. It returns the directory's path.
func scanAdd(t *testing.T, f *dirFixture, tenantID, id, kind string, files map[string]string) string {
	t.Helper()
	f.tm.enter(t, tenantID)
	f.seed(t, tenantID, id, kind, nil)
	if err := f.store.create(t.Context(), tenantID, id); err != nil {
		t.Fatalf("create(%s/%s): %v", tenantID, id, err)
	}
	path := f.path(tenantID, id)
	for name, content := range files {
		dirWriteHostFile(t, filepath.Join(path, filepath.FromSlash(name)), content)
	}
	return path
}

// scanRowOf reads the credential row id of tenantID.
func scanRowOf(t *testing.T, f *dirFixture, tenantID, id string) credentialRow {
	t.Helper()
	var row credentialRow
	err := f.tm.database.session(t).Where("tenant_id = ? AND id = ?", tenantID, id).First(&row).Error
	if err != nil {
		t.Fatalf("reading credential %s/%s: %v", tenantID, id, err)
	}
	return row
}

// scanSet writes columns on the credential row id of tenantID.
func scanSet(t *testing.T, f *dirFixture, tenantID, id string, columns map[string]any) {
	t.Helper()
	err := f.tm.database.session(t).Model(&credentialRow{}).
		Where("tenant_id = ? AND id = ?", tenantID, id).Updates(columns).Error
	if err != nil {
		t.Fatalf("updating credential %s/%s: %v", tenantID, id, err)
	}
}

// scanRun runs one scan round and fails the case when it answers an error.
func scanRun(t *testing.T, f *dirFixture) {
	t.Helper()
	if err := f.tm.m.scanRound(t.Context()); err != nil {
		t.Fatalf("scanRound: %v", err)
	}
}

// scanInspected fails the case unless the row of id was inspected: it holds a
// digest and its version moved on.
func scanInspected(t *testing.T, f *dirFixture, tenantID, id string) {
	t.Helper()
	row := scanRowOf(t, f, tenantID, id)
	if row.ContentDigest == "" || row.Version != 2 {
		t.Errorf("credential %s/%s has digest %q and version %d, want it inspected once", tenantID, id, row.ContentDigest, row.Version)
	}
}

// scanNotInspected fails the case if the row of id was inspected.
func scanNotInspected(t *testing.T, f *dirFixture, tenantID, id string) {
	t.Helper()
	row := scanRowOf(t, f, tenantID, id)
	if row.ContentDigest != "" || row.Version != 1 {
		t.Errorf("credential %s/%s has digest %q and version %d, want it not inspected", tenantID, id, row.ContentDigest, row.Version)
	}
}

// TestScanRoundInspectsEveryDirectoryCredential checks that a round inspects
// every directory credential of every tenant, of a DirKind or generic, and
// leaves a credential of another form alone.
func TestScanRoundInspectsEveryDirectoryCredential(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newScanFixture(t, e)
		scanAdd(t, f, scanTenantA, "c1", dirKindName, map[string]string{"auth.json": "a"})
		scanAdd(t, f, scanTenantA, "g1", dirGenericKindName, map[string]string{"config": "g"})
		scanAdd(t, f, scanTenantB, "c2", dirKindName, map[string]string{"auth.json": "b"})
		value := credentialRow{
			TenantID: scanTenantA, ID: "v1", Name: "v1", Kind: "test-value",
			Form: string(credential.FormValue), State: string(credential.StateValid),
			Version: 1, CreatedAt: tablesNow, UpdatedAt: tablesNow,
		}
		tablesMustCreate(t, f.tm.database, "a value credential", &value)

		scanRun(t, f)

		scanInspected(t, f, scanTenantA, "c1")
		scanInspected(t, f, scanTenantA, "g1")
		scanInspected(t, f, scanTenantB, "c2")
		if n := f.kind.inspectCalls.count(); n != 2 {
			t.Errorf("the DirKind was asked %d times, want once per credential of it", n)
		}
		if got := scanRowOf(t, f, scanTenantA, "v1"); got.Version != 1 || got.ContentDigest != "" {
			t.Errorf("the value credential has version %d and digest %q, want it untouched", got.Version, got.ContentDigest)
		}
		if _, err := os.Lstat(f.path(scanTenantA, "v1")); !os.IsNotExist(err) {
			t.Errorf("the value credential's directory answers %v, want none made", err)
		}
	})
}

// TestScanRoundSkipsUnmountedRoot checks that a round does nothing while the
// root is not mounted: no inspection, no watcher, no sweep and no reclaim.
func TestScanRoundSkipsUnmountedRoot(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newScanFixture(t, e)
		scanAdd(t, f, scanTenantA, "c1", dirKindName, map[string]string{"auth.json": "a"})
		reclaimed := scanAdd(t, f, scanTenantA, "gone", dirGenericKindName, nil)
		reclaimRecord(t, f, scanTenantA, "gone")
		f.unmount(t)

		scanRun(t, f)

		scanNotInspected(t, f, scanTenantA, "c1")
		if done := f.store.watchDone(); done != nil {
			t.Error("the round started the watcher while the root is not mounted")
		}
		if n := f.runner.sweepCalls.count(); n != 0 {
			t.Errorf("the runner was swept %d times, want none", n)
		}
		if _, err := os.Lstat(reclaimed); err != nil {
			t.Errorf("the directory of the reclaim row answers %v, want it left", err)
		}
		if got := reclaimPending(t, f); len(got) != 1 {
			t.Errorf("the reclaim rows are %q, want the row left", got)
		}
	})
}

// TestScanRoundSkipsDeletedTenants checks that the credentials of a deleted
// tenant are neither inspected nor watched, while a disabled tenant's are.
func TestScanRoundSkipsDeletedTenants(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newScanFixture(t, e)
		gone := scanAdd(t, f, scanTenantGone, "c1", dirKindName, map[string]string{"auth.json": "g"})
		scanAdd(t, f, scanTenantA, "c1", dirKindName, map[string]string{"auth.json": "a"})
		scanAdd(t, f, scanTenantB, "c1", dirKindName, map[string]string{"auth.json": "b"})
		if err := f.tm.m.catalog.Delete(t.Context(), scanTenantGone); err != nil {
			t.Fatalf("deleting the tenant: %v", err)
		}
		if err := f.tm.m.catalog.SetStatus(t.Context(), scanTenantB, tenant.StatusDisabled); err != nil {
			t.Fatalf("disabling the tenant: %v", err)
		}

		scanRun(t, f)

		scanNotInspected(t, f, scanTenantGone, "c1")
		scanInspected(t, f, scanTenantA, "c1")
		scanInspected(t, f, scanTenantB, "c1")
		w := f.store.watchRunning()
		if w == nil {
			t.Fatal("the watcher does not run after the round")
		}
		if slices.Contains(w.watched(), gone) {
			t.Errorf("the deleted tenant's directory is watched: %q", w.watched())
		}
	})
}

// TestScanRoundContinuesAfterOneFailure checks that a credential whose
// inspection fails is logged by a classified cause and does not keep the round
// from inspecting the next one or from answering nil.
func TestScanRoundContinuesAfterOneFailure(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newScanFixture(t, e)
		f.tm.enter(t, scanTenantA)
		// The directory is missing and its snapshot cannot be rebuilt, so the
		// inspection fails.
		f.seed(t, scanTenantA, "a-bad", dirKindName, []snapshotFile{{Path: "../outside", Mode: 0o600, Content: []byte("x")}})
		scanAdd(t, f, scanTenantA, "b-ok", dirKindName, map[string]string{"auth.json": "a"})

		scanRun(t, f)

		scanInspected(t, f, scanTenantA, "b-ok")
		warns := inspectWarnings(f, "credential_id=a-bad", "cause="+scanCauseInspect)
		if len(warns) != 1 {
			t.Errorf("the failure was logged as %q, want one warning with its classified cause", f.logs.atLevel("WARN"))
		}
		if _, err := os.Lstat(filepath.Join(f.root, "outside")); !os.IsNotExist(err) {
			t.Errorf("the failed rebuild wrote outside the directory: %v", err)
		}
	})
}

// TestScanRoundTriggersIdleRefresh checks that a round asks the renewer for a
// background refresh of a valid directory credential that has gone idle, and
// not of one that has not, of an empty or invalid one, or of a generic one.
func TestScanRoundTriggersIdleRefresh(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newScanFixture(t, e)
		f.tm.m.cfg.kinds = map[string]kindConfig{dirKindName: {idleAfter: time.Hour}}
		limit := f.tm.tunables.SnapshotLimit
		setUp := func(id, kind, state string, idleFor time.Duration) {
			path := scanAdd(t, f, scanTenantA, id, kind, map[string]string{"auth.json": id})
			// The recorded digest matches the directory, so the round's
			// inspection changes nothing and idleness is what is judged.
			scanSet(t, f, scanTenantA, id, map[string]any{
				"state":              state,
				"content_digest":     snapshotCollectFor(t, path, limit).digest,
				"content_changed_at": refreshAgo(t, f, idleFor),
			})
		}
		setUp("idle", dirKindName, string(credential.StateValid), 2*time.Hour)
		setUp("busy", dirKindName, string(credential.StateValid), 10*time.Minute)
		setUp("empty", dirKindName, string(credential.StateEmpty), 2*time.Hour)
		setUp("invalid", dirKindName, string(credential.StateInvalid), 2*time.Hour)
		setUp("generic", dirGenericKindName, string(credential.StateValid), 2*time.Hour)

		scanRun(t, f)

		want := []fakeRenewCall{{
			Target: renewTarget{tenant: scanTenantA, credentialID: "idle"},
			Mode:   renewBackground,
		}}
		if got := f.tm.renewer.renewCalls.all(); !slices.Equal(got, want) {
			t.Errorf("the round asked the renewer %+v, want %+v", got, want)
		}
	})
}

// TestScanRoundSweepsRunner checks that each round sweeps the runner once,
// that a failed sweep is logged and does not fail the round, and that a
// manager without a runner sweeps nothing.
func TestScanRoundSweepsRunner(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newScanFixture(t, e)
		scanAdd(t, f, scanTenantA, "c1", dirKindName, nil)

		scanRun(t, f)
		scanRun(t, f)
		if n := f.runner.sweepCalls.count(); n != 2 {
			t.Errorf("two rounds swept the runner %d times, want 2", n)
		}

		f.runner.sweepFn = func(context.Context) error { return errors.New("sweep failed at /host/path") }
		scanRun(t, f)
		warns := inspectWarnings(f, "cause="+scanCauseSweep)
		if len(warns) != 1 {
			t.Errorf("the failed sweep was logged as %q, want one warning", f.logs.atLevel("WARN"))
		}
		if strings.Contains(f.logs.text(), "/host/path") {
			t.Errorf("the log carries the sweep's error text: %s", f.logs.text())
		}

		without := newScanFixture(t, e, withRunner(nil))
		scanAdd(t, without, scanTenantA, "c1", dirKindName, nil)
		scanRun(t, without)
		if n := without.runner.sweepCalls.count(); n != 0 {
			t.Errorf("a manager without a runner swept %d times", n)
		}
	})
}

// TestScanRoundRunsReclaim checks that each round works off the reclaim
// table.
func TestScanRoundRunsReclaim(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newScanFixture(t, e)
		first := reclaimAdd(t, f, scanTenantA, "r1")

		scanRun(t, f)
		if _, err := os.Lstat(first); !os.IsNotExist(err) {
			t.Errorf("after the first round the reclaimed directory answers %v, want it removed", err)
		}

		second := reclaimAdd(t, f, scanTenantA, "r2")
		scanRun(t, f)
		if _, err := os.Lstat(second); !os.IsNotExist(err) {
			t.Errorf("after the second round the reclaimed directory answers %v, want it removed", err)
		}
		if got := reclaimPending(t, f); len(got) != 0 {
			t.Errorf("the reclaim rows are %q, want none", got)
		}
	})
}
