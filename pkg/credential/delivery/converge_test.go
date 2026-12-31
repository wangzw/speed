package delivery

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/credential"
)

// expectUntouched fails the case unless the convergence reached neither the
// carrier, the core nor the leaser.
func (f *convergeFixture) expectUntouched(t *testing.T) {
	t.Helper()
	if n := f.carrierCalls(); n != 0 {
		t.Errorf("the carrier received %d calls, want none", n)
	}
	if n := f.usesCalls(); n != 0 {
		t.Errorf("the core received %d calls, want none", n)
	}
	if n := f.td.leases.acquireCalls.count(); n != 0 {
		t.Errorf("the lease was taken %d times, want never", n)
	}
}

// TestConvergeSkipsWithoutPlan checks that an environment without a plan row,
// or whose row has never held a plan, converges to nothing and reaches
// neither the carrier nor the core.
func TestConvergeSkipsWithoutPlan(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		t.Run("no row", func(t *testing.T) {
			f := newConvergeFixture(t, e)
			if err := f.converge(true); err != nil {
				t.Errorf("converge = %v, want nil", err)
			}
			f.expectUntouched(t)
		})
		t.Run("plan_version zero", func(t *testing.T) {
			f := newConvergeFixture(t, e)
			row := tablesBarePlanRow(tablesTestTenant, convergeEnv.Kind, convergeEnv.ID)
			tablesMustCreate(t, f.td.database, "the bare plan row", &row)
			if err := f.converge(false); err != nil {
				t.Errorf("converge = %v, want nil", err)
			}
			f.expectUntouched(t)
		})
	})
}

// TestConvergeSkipsWithdrawn checks that a withdrawn environment does not
// converge even when its row asks for it.
func TestConvergeSkipsWithdrawn(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newConvergeFixture(t, e)
		f.seedPlan(t, filePlan("/f", "${gh.token}", 0), nil, func(r *planRow) {
			r.Withdrawn, r.Rewrite = true, true
		})
		if err := f.converge(true); err != nil {
			t.Errorf("converge = %v, want nil", err)
		}
		f.expectUntouched(t)
	})
}

// TestConvergeNoopWhenCurrent checks that an environment none of whose
// conditions holds converges to nothing without the carrier or the lease.
func TestConvergeNoopWhenCurrent(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newConvergeFixture(t, e)
		f.td.uses.setSequence(9)
		f.setValue("gh", map[string]string{"token": "t"}, 1, nil)
		digest, err := f.td.d.configDigest(f.ctx)
		if err != nil {
			t.Fatal(err)
		}
		f.seedPlan(t, filePlan("/f", "${gh.token}", 0), nil, func(r *planRow) {
			r.Converged, r.ConfigDigest = new(int64(9)), digest
		})
		if err := f.converge(false); err != nil {
			t.Errorf("converge = %v, want nil", err)
		}
		if n := f.carrierCalls(); n != 0 {
			t.Errorf("the carrier received %d calls, want none", n)
		}
		if n := f.td.leases.acquireCalls.count(); n != 0 {
			t.Errorf("the lease was taken %d times, want never", n)
		}
		if n := f.td.uses.refreshCalls.count(); n != 0 {
			t.Errorf("Refresh was called %d times, want never", n)
		}
		if rows := f.rows(t, tablesTestTenant, convergeEnv); len(rows) != 0 {
			t.Errorf("the convergence recorded %v, want no row", rows)
		}
	})
}

// TestConvergeStatGoneForgets checks that an environment the carrier reports
// gone is handed to forget without a lease or an error.
func TestConvergeStatGoneForgets(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newConvergeFixture(t, e)
		f.td.carrier.statFn = func(context.Context, string) (CarrierInfo, error) {
			return CarrierInfo{}, fmt.Errorf("%w: destroyed", ErrGone)
		}
		f.seedPlan(t, filePlan("/f", "${gh.token}", 0), nil, nil)
		if err := f.converge(false); err != nil {
			t.Errorf("converge = %v, want nil", err)
		}
		if got := f.forgot.all(); !slices.Equal(got, []Environment{convergeEnv}) {
			t.Errorf("forget received %v, want %v", got, convergeEnv)
		}
		if n := f.td.leases.acquireCalls.count(); n != 0 {
			t.Errorf("the lease was taken %d times, want never", n)
		}
		if n := f.td.uses.refreshCalls.count(); n != 0 {
			t.Errorf("Refresh was called %d times, want never", n)
		}
	})
}

// TestConvergeSkipsNotRunning checks that an environment that is not running
// is left for later: no lease, no prefetch, no row.
func TestConvergeSkipsNotRunning(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newConvergeFixture(t, e)
		f.td.carrier.Info.Running = false
		f.setValue("gh", map[string]string{"token": "t"}, 1, nil)
		f.seedPlan(t, filePlan("/f", "${gh.token}", 0), nil, nil)
		if err := f.converge(true); err != nil {
			t.Errorf("converge = %v, want nil", err)
		}
		if n := f.td.leases.acquireCalls.count(); n != 0 {
			t.Errorf("the lease was taken %d times, want never", n)
		}
		if n := f.td.uses.refreshCalls.count(); n != 0 {
			t.Errorf("Refresh was called %d times, want never", n)
		}
		if len(f.forgot.all()) != 0 {
			t.Errorf("forget was called for a stopped environment")
		}
		if rows := f.rows(t, tablesTestTenant, convergeEnv); len(rows) != 0 {
			t.Errorf("the convergence recorded %v, want no row", rows)
		}
	})
}

// convergeOrder records the order of calls across doubles.
type convergeOrder struct {
	mu    sync.Mutex
	calls []string
}

func (o *convergeOrder) add(call string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.calls = append(o.calls, call)
}

func (o *convergeOrder) all() []string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return slices.Clone(o.calls)
}

// convergeDirs are recorded directories in each state prefetching tells
// apart.
func convergeDirs() []dirRecord {
	return []dirRecord{
		{Alias: "open", Credential: "c1", Target: "/home/a/open"},
		{Alias: "placed", Credential: "c2", Target: "/home/a/placed", Placed: true},
		{Alias: "lost", Credential: "c3", Target: "/home/a/lost", Deleted: true},
	}
}

// TestConvergePrefetchesBeforeLease checks that Refresh and the Directory
// calls happen before the lease is taken, that only unplaced directories are
// fetched, every directory not lost when a rewrite is asked for, and never a
// lost one.
func TestConvergePrefetchesBeforeLease(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		for _, rewrite := range []bool{false, true} {
			t.Run(fmt.Sprintf("rewrite=%v", rewrite), func(t *testing.T) {
				f := newConvergeFixture(t, e)
				order := &convergeOrder{}
				f.td.uses.refreshFn = func(context.Context, credential.Holder) error {
					order.add("refresh")
					return nil
				}
				f.td.uses.directoryFn = func(_ context.Context, _ credential.Holder, alias string) (credential.DirRef, error) {
					order.add("directory " + alias)
					return credential.DirRef{Credential: alias, Path: "/srv/dirs/" + alias}, nil
				}
				f.td.leases.acquireFn = func(ctx context.Context, _ Environment, _ bool) (heldLease, error) {
					order.add("acquire")
					return newFakeLease(ctx), nil
				}
				f.seedPlan(t, Plan{}, convergeDirs(), func(r *planRow) { r.Rewrite = rewrite })
				if err := f.converge(true); err != nil {
					t.Fatalf("converge = %v", err)
				}
				want := []string{"refresh", "directory open", "acquire"}
				if rewrite {
					want = []string{"refresh", "directory open", "directory placed", "acquire"}
				}
				if got := order.all(); !slices.Equal(got, want) {
					t.Errorf("calls = %v, want %v", got, want)
				}
			})
		}
	})
}

// TestConvergePrefetchFailureStillConverges checks that a failing Refresh and
// Directory do not stop the convergence, and that the directory whose
// location could not be obtained counts against completion.
func TestConvergePrefetchFailureStillConverges(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newConvergeFixture(t, e)
		f.td.uses.refreshFn = func(context.Context, credential.Holder) error {
			return fmt.Errorf("%w: issuer down", credential.ErrUpstream)
		}
		f.td.uses.directoryFn = func(context.Context, credential.Holder, string) (credential.DirRef, error) {
			return credential.DirRef{}, errors.New("directory store unreachable")
		}
		f.setValue("gh", map[string]string{"token": "t"}, 1, nil)
		f.seedPlan(t, filePlan("/f", "${gh.token}", 0), convergeDirs(), nil)
		if err := f.converge(true); err != nil {
			t.Fatalf("converge = %v, want nil", err)
		}
		if row := f.fileRow(t, "/f"); row.DesiredDigest != contentDigest(defaultFileMode, []byte("t")) {
			t.Errorf("the file row's desired digest = %q, want the rendered content's", row.DesiredDigest)
		}
		got := f.engine.prefetch(f.ctx, convergeEnv, convergeDirs(), false)
		if !got.incomplete || len(got.refs) != 0 || len(got.unavailable) != 0 {
			t.Errorf("prefetch = %+v, want an incomplete result without locations", got)
		}
	})
}

// TestConvergeDirectoryUnavailableIsNotFailure checks that a directory
// Directory answers credential.ErrUnavailable for gets no location without
// making the prefetch incomplete.
func TestConvergeDirectoryUnavailableIsNotFailure(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newConvergeFixture(t, e)
		dirs := []dirRecord{
			{Alias: "held", Credential: "c1", Target: "/home/a/held"},
			{Alias: "ready", Credential: "c2", Target: "/home/a/ready"},
		}
		f.td.uses.directoryFn = func(_ context.Context, _ credential.Holder, alias string) (credential.DirRef, error) {
			if alias == "held" {
				return credential.DirRef{}, fmt.Errorf("%w: the credential is disabled", credential.ErrUnavailable)
			}
			return credential.DirRef{Credential: "c2", Path: "/srv/dirs/c2"}, nil
		}
		got := f.engine.prefetch(f.ctx, convergeEnv, dirs, false)
		if got.incomplete || !got.unavailable["held"] || len(got.unavailable) != 1 {
			t.Errorf("prefetch = %+v, want held unavailable and the result complete", got)
		}
		if ref, ok := got.refs["ready"]; !ok || ref.Path != "/srv/dirs/c2" || len(got.refs) != 1 {
			t.Errorf("prefetch locations = %v, want only ready's", got.refs)
		}

		f.seedPlan(t, Plan{}, dirs, nil)
		if err := f.converge(true); err != nil {
			t.Errorf("converge = %v, want nil", err)
		}
	})
}

// TestConvergeRewriteMarksRowsUncertain checks step 1 under a rewrite: every
// delivery row of the environment turns uncertain, every directory loses its
// placed mark, converged and the request are cleared, all in one transaction.
func TestConvergeRewriteMarksRowsUncertain(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		other := credential.Holder{Kind: convergeEnv.Kind, ID: "env-2"}
		seed := func(t *testing.T, f *convergeFixture) {
			t.Helper()
			f.seedPlan(t, Plan{}, convergeDirs(), func(r *planRow) {
				r.Rewrite, r.Converged = true, new(int64(5))
			})
			f.seedRow(t, classFile, "/a", "da", "da", false)
			f.seedRow(t, classHelper, "/h", "dh", "dh", false)
			otherRow := tablesBareDeliveryRow(tablesTestTenant, other.Kind, other.ID, classFile, "/a")
			tablesMustCreate(t, f.td.database, "the other environment's row", &otherRow)
		}

		t.Run("marks", func(t *testing.T) {
			f := newConvergeFixture(t, e)
			seed(t, f)
			f.stopAtWrites()
			if err := f.converge(true); err != nil {
				t.Fatalf("converge = %v", err)
			}
			rows := f.rows(t, tablesTestTenant, convergeEnv)
			if len(rows) != 2 {
				t.Fatalf("the environment has %d delivery rows after the convergence, want the 2 seeded", len(rows))
			}
			for key, row := range rows {
				if !row.Uncertain {
					t.Errorf("row %v is certain after a rewrite", key)
				}
			}
			for _, row := range f.rows(t, tablesTestTenant, other) {
				if row.Uncertain {
					t.Errorf("the other environment's row %s turned uncertain", row.Path)
				}
			}
			for _, dir := range f.dirs(t) {
				if dir.Placed {
					t.Errorf("directory %s is still placed", dir.Alias)
				}
			}
			if row := f.planRow(t); row.Rewrite || row.Converged != nil {
				t.Errorf("rewrite = %v, converged = %v, want both cleared", row.Rewrite, row.Converged)
			}
		})

		t.Run("one transaction", func(t *testing.T) {
			f := newConvergeFixture(t, e)
			seed(t, f)
			errInjected := errors.New("injected plan row failure")
			if err := f.td.d.db.Callback().Update().Before("gorm:update").Register("test:fail-plan-update",
				func(tx *gorm.DB) {
					if tx.Statement.Table == plansTable {
						_ = tx.AddError(errInjected)
					}
				}); err != nil {
				t.Fatal(err)
			}
			if err := f.converge(true); !errors.Is(err, errInjected) {
				t.Fatalf("converge = %v, want the injected failure", err)
			}
			for key, row := range f.rows(t, tablesTestTenant, convergeEnv) {
				if row.Uncertain {
					t.Errorf("row %v turned uncertain although the plan row's update failed", key)
				}
			}
			if row := f.planRow(t); !row.Rewrite {
				t.Error("the rewrite request was cleared although the transaction failed")
			}
		})
	})
}

// TestConvergeMarksLostDirectory checks step 2: a directory whose alias the
// core reports deleted is marked lost, and a holder the core does not know is
// no error.
func TestConvergeMarksLostDirectory(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		dirs := []dirRecord{
			{Alias: "gone", Credential: "c1", Target: "/home/a/gone"},
			{Alias: "kept", Credential: "c2", Target: "/home/a/kept"},
		}
		t.Run("deleted", func(t *testing.T) {
			f := newConvergeFixture(t, e)
			f.setState("gone", credential.UseState{Outcome: credential.OutcomeNone, Reason: credential.ReasonDeleted})
			f.setState("kept", credential.UseState{Outcome: credential.OutcomeDirectory})
			f.seedPlan(t, Plan{}, dirs, nil)
			if err := f.converge(true); err != nil {
				t.Fatalf("converge = %v", err)
			}
			got := f.dirs(t)
			if len(got) != 2 || !got[0].Deleted || got[1].Deleted {
				t.Errorf("dirs = %+v, want only gone lost", got)
			}
		})
		t.Run("holder unknown", func(t *testing.T) {
			f := newConvergeFixture(t, e)
			f.seedPlan(t, Plan{}, dirs, nil)
			if err := f.converge(true); err != nil {
				t.Fatalf("converge = %v, want nil", err)
			}
			for _, dir := range f.dirs(t) {
				if dir.Deleted {
					t.Errorf("directory %s was marked lost", dir.Alias)
				}
			}
		})
	})
}

// TestConvergeAbandonsOnLeaseLost checks that when the lease is taken over
// before step 4, the convergence gives up with errLeaseLost and changes no
// row.
func TestConvergeAbandonsOnLeaseLost(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newConvergeFixture(t, e, withRealConstructors("newLeaser"))
		var snapshots int
		f.td.uses.snapshotFn = func(context.Context, credential.Holder) (credential.Snapshot, error) {
			snapshots++
			if snapshots == 2 {
				if err := f.td.database.session(t).Exec(`UPDATE `+plansTable+` SET lease_holder = ?`+
					` WHERE tenant_id = ? AND kind = ? AND id = ?`, "another-holder",
					tablesTestTenant, convergeEnv.Kind, convergeEnv.ID).Error; err != nil {
					t.Errorf("taking the lease over: %v", err)
				}
			}
			return credential.Snapshot{Sequence: 3, Uses: map[string]credential.UseState{
				"gh": {Outcome: credential.OutcomeValue, Value: convergeValue(map[string]string{"token": "new"}, 2, nil)},
			}}, nil
		}
		plan := Plan{Items: []Item{
			{File: &FileTarget{Path: "/a"}, Value: "${gh.token}"},
			{File: &FileTarget{Path: "/b"}, Value: "${gh.token}"},
		}}
		f.seedPlan(t, plan, nil, nil)
		before := f.seedRow(t, classFile, "/a", "old", "old", false)
		gone := f.seedRow(t, classFile, "/gone", "x", "x", false)
		f.td.expectLogs(t, leaseLostLog("the second Snapshot hands the plan row's lease to another holder"))

		err := f.converge(true)
		if !errors.Is(err, errLeaseLost) {
			t.Fatalf("converge = %v, want errLeaseLost", err)
		}
		rows := f.rows(t, tablesTestTenant, convergeEnv)
		if len(rows) != 2 || rows[rowKey{classFile, "/a"}] != before || rows[rowKey{classFile, "/gone"}] != gone {
			t.Errorf("rows = %+v, want them unchanged", rows)
		}
		if row := f.planRow(t); row.Converged != nil {
			t.Errorf("converged = %d, want NULL", *row.Converged)
		}
	})
}

// TestConvergeNeverHolds checks that a convergence through every step,
// rewrite and directories included, never calls Hold.
func TestConvergeNeverHolds(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newConvergeFixture(t, e)
		f.setValue("gh", map[string]string{"token": "t"}, 1, nil)
		f.setState("open", credential.UseState{Outcome: credential.OutcomeDirectory})
		f.seedPlan(t, filePlan("/f", "${gh.token}", 0), convergeDirs(), func(r *planRow) { r.Rewrite = true })
		f.seedRow(t, classFile, "/f", "old", "old", false)
		if err := f.converge(true); err != nil {
			t.Fatalf("converge = %v", err)
		}
		if n := f.td.uses.holdCalls.count(); n != 0 {
			t.Errorf("Hold was called %d times, want never", n)
		}
		if n := f.td.uses.snapshotCalls.count(); n != 2 {
			t.Errorf("Snapshot was called %d times, want twice: the decision and step 2", n)
		}
	})
}
