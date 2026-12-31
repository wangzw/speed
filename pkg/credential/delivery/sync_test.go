package delivery

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/credential"
)

// syncSequence is the change sequence the Sync cases run at.
const syncSequence = 4

// seedSynced seeds convergeEnv's plan row holding a file per path, each with a
// row in line, converged at syncSequence with this replica's digest: nothing
// is left to converge but what a rewrite asks for.
func (f *convergeFixture) seedSynced(t *testing.T, dirs []dirRecord, paths ...string) {
	t.Helper()
	f.tokenValue("t")
	f.td.uses.setSequence(syncSequence)
	digest, err := f.td.d.configDigest(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	f.seedPlan(t, filesPlan(paths...), dirs, func(r *planRow) {
		r.Converged, r.ConfigDigest = new(int64(syncSequence)), digest
	})
	for _, path := range paths {
		f.seedRow(t, classFile, path, fileDigest("t"), fileDigest("t"), false)
	}
}

// sync runs Sync for convergeEnv in the fixture's tenant.
func (f *convergeFixture) sync() error { return f.td.d.Sync(f.ctx, convergeEnv) }

// TestSyncWithoutPlanIsNil checks that Sync of an environment without a plan
// row, or whose row has never held a plan, answers nil and does nothing.
func TestSyncWithoutPlanIsNil(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		t.Run("no row", func(t *testing.T) {
			f := newConvergeFixture(t, e)
			if err := f.sync(); err != nil {
				t.Errorf("Sync = %v, want nil", err)
			}
			f.expectUntouched(t)
		})
		t.Run("plan_version zero", func(t *testing.T) {
			f := newConvergeFixture(t, e)
			row := tablesBarePlanRow(tablesTestTenant, convergeEnv.Kind, convergeEnv.ID)
			tablesMustCreate(t, f.td.database, "the bare plan row", &row)
			if err := f.sync(); err != nil {
				t.Errorf("Sync = %v, want nil", err)
			}
			f.expectUntouched(t)
			if f.planRow(t).Rewrite {
				t.Error("Sync asked a plan row that never held a plan for a rewrite")
			}
		})
	})
}

// TestSyncSetsRewriteAndConverges checks that Sync sets rewrite before it
// converges, that the convergence rewrites an environment otherwise in line,
// and that it ends with rewrite cleared and converged at the current sequence.
func TestSyncSetsRewriteAndConverges(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newConvergeFixture(t, e)
		f.seedSynced(t, nil, "/f")
		var asked []bool
		f.td.uses.refreshFn = func(context.Context, credential.Holder) error {
			asked = append(asked, f.planRow(t).Rewrite)
			return nil
		}
		if err := f.sync(); err != nil {
			t.Fatalf("Sync = %v", err)
		}
		if !slices.Equal(asked, []bool{true}) {
			t.Errorf("rewrite when the convergence began = %v, want [true]", asked)
		}
		if got := f.writtenPaths(); !slices.Equal(got, []string{"/f"}) {
			t.Errorf("WriteFile paths = %v, want /f", got)
		}
		if row := f.planRow(t); row.Rewrite || row.Converged == nil || *row.Converged != syncSequence {
			t.Errorf("plan row = %+v, want rewrite cleared and converged %d", row, syncSequence)
		}
	})
}

// TestSyncRewritesEveryRow checks that Sync rewrites every row, those whose
// digests agree included, and places every directory again, as after the
// environment was rebuilt.
func TestSyncRewritesEveryRow(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newConvergeFixture(t, e)
		f.td.uses.directoryFn = func(context.Context, credential.Holder, string) (credential.DirRef, error) {
			return credential.DirRef{Credential: "c1", Path: "/srv/dirs/c1"}, nil
		}
		f.seedSynced(t, []dirRecord{{Alias: "open", Credential: "c1", Target: "/home/a/open", Placed: true}}, "/a", "/b")
		if err := f.sync(); err != nil {
			t.Fatalf("Sync = %v", err)
		}
		if got := f.writtenPaths(); !slices.Equal(got, []string{"/a", "/b"}) {
			t.Errorf("WriteFile paths = %v, want /a and /b", got)
		}
		if n := f.td.carrier.placeDirCalls.count(); n != 1 {
			t.Errorf("PlaceDir was called %d times, want once", n)
		}
		for _, path := range []string{"/a", "/b"} {
			if row := f.fileRow(t, path); row.Uncertain || row.WrittenDigest != fileDigest("t") {
				t.Errorf("row %s = %+v, want it rewritten and certain", path, row)
			}
		}
		if dir := f.dirs(t)[0]; !dir.Placed {
			t.Errorf("dir = %+v, want it placed again", dir)
		}
	})
}

// TestSyncMidwayFailureContinuesByLoop checks that a Sync that fails midway
// answers the failure and leaves converged NULL, so that a later background
// convergence finishes the rewrite.
func TestSyncMidwayFailureContinuesByLoop(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newConvergeFixture(t, e)
		f.seedSynced(t, nil, "/a", "/b")
		f.failWrites(errDiskFull, "/b")
		f.td.expectLogs(t, writeFailedLog("/b", errDiskFull, "WriteFile of /b answers disk full during the Sync"))
		if err := f.sync(); !errors.Is(err, errDiskFull) {
			t.Fatalf("Sync = %v, want the write failure", err)
		}
		digest, err := f.td.d.configDigest(f.ctx)
		if err != nil {
			t.Fatal(err)
		}
		row := f.planRow(t)
		if row.Rewrite || row.Converged != nil {
			t.Errorf("plan row = %+v, want rewrite cleared and converged NULL", row)
		}
		if !needsConvergence(row, syncSequence, f.td.clock.Now(), digest) {
			t.Error("the environment no longer needs to converge after a failed Sync")
		}
		if got := f.fileRow(t, "/b"); !got.Uncertain {
			t.Errorf("row /b = %+v, want it uncertain", got)
		}

		f.td.carrier.writeFileFn = nil
		if err = f.converge(false); err != nil {
			t.Fatalf("converge = %v", err)
		}
		if got := f.writtenPaths(); !slices.Equal(got, []string{"/a", "/b", "/b"}) {
			t.Errorf("WriteFile paths = %v, want /a and /b, then /b again", got)
		}
		if row = f.planRow(t); row.Converged == nil || *row.Converged != syncSequence {
			t.Errorf("plan row = %+v, want converged %d", row, syncSequence)
		}
	})
}

// TestSyncEndsWithContext checks that a Sync waiting for a lease another holder
// has returns the context's error when the context ends, leaving rewrite set
// for the convergence loop.
func TestSyncEndsWithContext(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newConvergeFixture(t, e, withRealConstructors("newLeaser"))
		f.tokenValue("t")
		f.seedPlan(t, filesPlan("/f"), nil, func(r *planRow) {
			r.LeaseHolder, r.LeaseUntil = "another-holder", new(time.Now().Add(time.Hour).UnixMilli())
		})
		refused := leaseCountRefusals(t, f.td.d.db)
		ctx, cancel := context.WithCancel(f.ctx)
		defer cancel()
		done := make(chan error, 1)
		go func() { done <- f.td.d.Sync(ctx, convergeEnv) }()
		leaseAwaitPause(t, f.td.d.db, refused, 1)
		cancel()
		if err := queueReceive(t, done, "Sync to return"); !errors.Is(err, context.Canceled) {
			t.Fatalf("Sync = %v, want an error wrapping context.Canceled", err)
		}
		if !f.planRow(t).Rewrite {
			t.Error("rewrite is no longer set after Sync gave up")
		}
		if n := f.td.carrier.writeFileCalls.count(); n != 0 {
			t.Errorf("WriteFile was called %d times, want never", n)
		}
	})
}

// TestSyncWithdrawnIsNil checks that Sync of a withdrawn environment answers
// nil without converging it.
func TestSyncWithdrawnIsNil(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newConvergeFixture(t, e)
		f.seedPlan(t, filesPlan("/f"), nil, func(r *planRow) { r.Withdrawn = true })
		if err := f.sync(); err != nil {
			t.Errorf("Sync = %v, want nil", err)
		}
		f.expectUntouched(t)
	})
}
