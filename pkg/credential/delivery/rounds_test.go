package delivery

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/tenant"
)

// TestConvergeRoundPagesSequencesPerCarrier checks that the round reads the
// sequences of each carrier's own kind, in the order of the kinds, follows the
// cursor from page to page without repeating or skipping a holder, stops at
// the empty page past the last holder, and asks for pages of the declared
// size.
func TestConvergeRoundPagesSequencesPerCarrier(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newRoundFixture(t, e, withCarriers(newFakeCarrier("beta"), newFakeCarrier("alpha")))
		f.register(t, tablesTestTenant)
		var want []string
		for kind, ids := range map[string][]string{"alpha": {"a1", "a2", "a3", "a4", "a5"}, "beta": {"b1", "b2", "b3"}} {
			for _, id := range ids {
				env := Environment{Kind: kind, ID: id}
				f.seedPlan(t, tablesTestTenant, env, nil)
				f.serve(holder(tablesTestTenant, kind, id, 1))
				want = append(want, fmt.Sprintf("%s/%s:%s", tablesTestTenant, kind, id))
			}
		}
		slices.Sort(want)

		if err := f.td.d.convergeRound(t.Context()); err != nil {
			t.Fatalf("convergeRound = %v, want nil", err)
		}
		if got := f.converged(); !slices.Equal(got, want) {
			t.Errorf("converged %v, want %v", got, want)
		}
		type page struct{ kind, after string }
		var got []page
		for _, c := range f.td.uses.sequencesCalls.all() {
			got = append(got, page{c.Kind, string(c.After)})
			if c.Limit != roundPageSize {
				t.Errorf("a page of %s was asked for with limit %d, want %d", c.Kind, c.Limit, roundPageSize)
			}
		}
		wantPages := []page{{"alpha", ""}, {"alpha", "2"}, {"alpha", "4"}, {"alpha", "5"}, {"beta", ""}, {"beta", "2"}, {"beta", "3"}}
		if !slices.Equal(got, wantPages) {
			t.Errorf("pages read %v, want %v", got, wantPages)
		}
	})
}

// TestConvergeRoundConvergesOnlyWhatNeedsIt checks that the round converges,
// in the background way, exactly the environments for which the need check
// says so, judging by the sequence the page carries.
func TestConvergeRoundConvergesOnlyWhatNeedsIt(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newRoundFixture(t, e)
		f.register(t, tablesTestTenant)
		current := f.upToDate(t, 7)
		cases := []struct {
			id       string
			sequence int64
			edit     func(*planRow)
			due      bool
		}{
			{"never-converged", 7, nil, true},
			{"current", 7, current, false},
			{"current-and-not-expired", 7, func(r *planRow) {
				current(r)
				r.ConvergeAt = new(tablesNow + 60_000)
			}, false},
			{"sequence-moved", 8, current, true},
			{"expired", 7, func(r *planRow) {
				current(r)
				r.ConvergeAt = new(tablesNow - 1)
			}, true},
			{"rewrite", 7, func(r *planRow) {
				current(r)
				r.Rewrite = true
			}, true},
			{"other-configuration", 7, func(r *planRow) {
				current(r)
				r.ConfigDigest = "another"
			}, true},
		}
		var want []string
		for _, tc := range cases {
			env := Environment{Kind: fakeCarrierKind, ID: tc.id}
			f.seedPlan(t, tablesTestTenant, env, tc.edit)
			f.serve(holder(tablesTestTenant, fakeCarrierKind, tc.id, tc.sequence))
			if tc.due {
				want = append(want, fmt.Sprintf("%s/%s:%s", tablesTestTenant, fakeCarrierKind, tc.id))
			}
		}
		slices.Sort(want)

		if err := f.td.d.convergeRound(t.Context()); err != nil {
			t.Fatalf("convergeRound = %v, want nil", err)
		}
		if got := f.converged(); !slices.Equal(got, want) {
			t.Errorf("converged %v, want %v", got, want)
		}
		for _, c := range f.td.converger.convergeCalls.all() {
			if c.FG {
				t.Errorf("%s was converged in the foreground way", c.Env.ID)
			}
		}
		if n := f.td.uses.snapshotCalls.count(); n != 0 {
			t.Errorf("the round read %d snapshots, want none: the sequence comes with the page", n)
		}
	})
}

// TestConvergeRoundSkipsIneligibleEnvironments checks that an environment
// without a plan row, one whose row never held a plan, a withdrawn one, one of
// a deleted tenant and one of an unknown tenant are not converged, that a
// deleted tenant's rows stay where they are, and that none of it fails the
// round.
func TestConvergeRoundSkipsIneligibleEnvironments(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newRoundFixture(t, e)
		f.register(t, tablesTestTenant, "gone")
		serve := func(tenantID tenant.ID, id string) {
			f.serve(holder(tenantID, fakeCarrierKind, id, 1))
		}
		env := func(id string) Environment { return Environment{Kind: fakeCarrierKind, ID: id} }

		f.seedPlan(t, tablesTestTenant, env("ok"), nil)
		serve(tablesTestTenant, "ok")
		serve(tablesTestTenant, "no-row")
		f.seedPlan(t, tablesTestTenant, env("never-planned"), func(r *planRow) { r.PlanVersion = 0 })
		serve(tablesTestTenant, "never-planned")
		f.seedPlan(t, tablesTestTenant, env("withdrawn"), func(r *planRow) { r.Withdrawn = true })
		serve(tablesTestTenant, "withdrawn")
		f.seedPlan(t, "gone", env("in-deleted-tenant"), nil)
		serve("gone", "in-deleted-tenant")
		serve("nobody", "in-unknown-tenant")
		if err := f.td.database.roster.Delete(t.Context(), "gone"); err != nil {
			t.Fatalf("deleting the tenant: %v", err)
		}

		if err := f.td.d.convergeRound(t.Context()); err != nil {
			t.Fatalf("convergeRound = %v, want nil", err)
		}
		if got, want := f.converged(), []string{string(tablesTestTenant) + "/fake:ok"}; !slices.Equal(got, want) {
			t.Errorf("converged %v, want %v", got, want)
		}
		if lines := linesAt(f.logs, "WARN"); len(lines) != 0 {
			t.Errorf("the round warned %q, want nothing: skipping is not a failure", lines)
		}
		if row := f.planOf(t, "gone", env("in-deleted-tenant")); row.PlanVersion != 1 {
			t.Errorf("the plan row of the deleted tenant was changed: %+v", row)
		}
		if got := f.forgot.count(); got != 0 {
			t.Errorf("the round forgot %d environments, want none", got)
		}
	})
}

// TestConvergeRoundEntersDisabledTenant checks that an environment of a
// disabled tenant is still converged, inside its tenant.
func TestConvergeRoundEntersDisabledTenant(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newRoundFixture(t, e)
		f.register(t, "dim")
		if err := f.td.database.roster.SetStatus(t.Context(), "dim", tenant.StatusDisabled); err != nil {
			t.Fatalf("disabling the tenant: %v", err)
		}
		env := Environment{Kind: fakeCarrierKind, ID: "env-1"}
		f.seedPlan(t, "dim", env, nil)
		f.serve(holder("dim", env.Kind, env.ID, 1))

		if err := f.td.d.convergeRound(t.Context()); err != nil {
			t.Fatalf("convergeRound = %v, want nil", err)
		}
		if got, want := f.converged(), []string{"dim/fake:env-1"}; !slices.Equal(got, want) {
			t.Errorf("converged %v, want %v", got, want)
		}
	})
}

// TestConvergeRoundIsolatesFailures checks that an environment whose
// convergence fails does not stop the others, that the failure is logged and
// counted, and that losing the lease is neither.
func TestConvergeRoundIsolatesFailures(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newRoundFixture(t, e)
		f.register(t, tablesTestTenant)
		for _, id := range []string{"ok-1", "broken", "lease-lost", "ok-2"} {
			f.seedPlan(t, tablesTestTenant, Environment{Kind: fakeCarrierKind, ID: id}, nil)
			f.serve(holder(tablesTestTenant, fakeCarrierKind, id, 1))
		}
		f.td.converger.convergeFn = func(_ context.Context, env Environment, _ bool) error {
			switch env.ID {
			case "broken":
				return errors.New("the carrier broke")
			case "lease-lost":
				return fmt.Errorf("converging: %w", errLeaseLost)
			}
			return nil
		}

		if err := f.td.d.convergeRound(t.Context()); err != nil {
			t.Fatalf("convergeRound = %v, want nil", err)
		}
		if n := f.td.converger.convergeCalls.count(); n != 4 {
			t.Errorf("%d environments were converged, want all 4", n)
		}
		warned := linesAt(f.logs, "WARN")
		if len(warned) != 1 || !containsAll(warned[0], "environment_id=broken", "kind=fake", "the carrier broke") {
			t.Errorf("warnings %q, want one naming the broken environment and its cause", warned)
		}
		if summary := f.logLines("a convergence round ended"); len(summary) != 1 ||
			!containsAll(summary[0], "converged=2", "failed=1") {
			t.Errorf("summary %q, want converged=2 failed=1", summary)
		}
	})
}

// TestConvergeRoundConcurrencyLimit checks that environments converge at the
// same time up to the limit and no further, and that a full limit holds the
// rest back instead of dropping it.
func TestConvergeRoundConcurrencyLimit(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newRoundFixture(t, e)
		f.register(t, tablesTestTenant)
		total := 3 * roundConcurrency
		for i := range total {
			id := fmt.Sprintf("env-%02d", i)
			f.seedPlan(t, tablesTestTenant, Environment{Kind: fakeCarrierKind, ID: id}, nil)
			f.serve(holder(tablesTestTenant, fakeCarrierKind, id, 1))
		}
		var inFlight, peak atomic.Int64
		release := make(chan struct{})
		f.td.converger.convergeFn = func(ctx context.Context, _ Environment, _ bool) error {
			n := inFlight.Add(1)
			for p := peak.Load(); n > p && !peak.CompareAndSwap(p, n); p = peak.Load() {
			}
			select {
			case <-release:
			case <-ctx.Done():
			}
			inFlight.Add(-1)
			return nil
		}

		done := make(chan error, 1)
		go func() { done <- f.td.d.convergeRound(t.Context()) }()
		startWaitFor(t, "the limit of convergences in flight", func() bool { return inFlight.Load() == roundConcurrency })
		startSettle()
		if got := inFlight.Load(); got != roundConcurrency {
			t.Errorf("%d convergences in flight while the limit is full, want %d", got, roundConcurrency)
		}
		close(release)
		if err := <-done; err != nil {
			t.Fatalf("convergeRound = %v, want nil", err)
		}
		if got := peak.Load(); got != roundConcurrency {
			t.Errorf("peak of convergences in flight = %d, want %d", got, roundConcurrency)
		}
		if n := f.td.converger.convergeCalls.count(); n != total {
			t.Errorf("%d environments were converged, want %d", n, total)
		}
	})
}

// TestConvergeRoundSequencesFailureFailsRound checks that a failure to read
// the sequences, and one to read a plan row, end the round with an error
// instead of being counted as an environment's failure, and leave the tally of
// the earlier round as it was.
func TestConvergeRoundSequencesFailureFailsRound(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newRoundFixture(t, e)
		f.register(t, tablesTestTenant)
		for _, id := range []string{"e1", "e2", "e3"} {
			f.seedPlan(t, tablesTestTenant, Environment{Kind: fakeCarrierKind, ID: id}, nil)
			f.serve(holder(tablesTestTenant, fakeCarrierKind, id, 1))
		}
		tallied := f.tallying()
		unavailable := errors.New("the core is unavailable")

		serve := f.td.uses.sequencesFn
		f.td.uses.sequencesFn = func(ctx context.Context, kind string, after credential.Cursor, limit int) ([]credential.HolderSequence, credential.Cursor, error) {
			if after != "" {
				return nil, "", unavailable
			}
			return serve(ctx, kind, after, limit)
		}
		if err := f.td.d.convergeRound(t.Context()); !errors.Is(err, unavailable) {
			t.Errorf("convergeRound with a failing second page = %v, want an error wrapping %v", err, unavailable)
		}
		if _, ran := tallied.keep.latest(); ran {
			t.Error("a round that failed left a tally")
		}
		f.td.uses.sequencesFn = serve

		var failReads atomic.Bool
		tableDown := errors.New("the plan table is unavailable")
		if err := f.td.d.db.Callback().Query().Before("gorm:query").Register("test:plan-reads", func(tx *gorm.DB) {
			if failReads.Load() && tx.Statement.Table == plansTable {
				_ = tx.AddError(tableDown)
			}
		}); err != nil {
			t.Fatalf("registering the failing callback: %v", err)
		}
		failReads.Store(true)
		if err := f.td.d.convergeRound(t.Context()); !errors.Is(err, tableDown) {
			t.Errorf("convergeRound with a failing plan read = %v, want an error wrapping %v", err, tableDown)
		}
		if _, ran := tallied.keep.latest(); ran {
			t.Error("a round that failed left a tally")
		}
		if lines := linesAt(f.logs, "WARN"); len(lines) != 0 {
			t.Errorf("a failed read was logged as an environment's failure: %q", lines)
		}
	})
}

// TestConvergeRoundLogsSummary checks that a round ends with one Debug line
// whose duration comes from the deliverer's clock and whose counts are the
// environments that converged and the ones that failed.
func TestConvergeRoundLogsSummary(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newRoundFixture(t, e)
		f.register(t, tablesTestTenant)
		for _, id := range []string{"slow", "ok", "broken", "lease-lost"} {
			f.seedPlan(t, tablesTestTenant, Environment{Kind: fakeCarrierKind, ID: id}, nil)
			f.serve(holder(tablesTestTenant, fakeCarrierKind, id, 1))
		}
		f.td.converger.convergeFn = func(_ context.Context, env Environment, _ bool) error {
			switch env.ID {
			case "slow":
				f.td.manual.Advance(250 * time.Millisecond)
			case "broken":
				return errors.New("the carrier broke")
			case "lease-lost":
				return errLeaseLost
			}
			return nil
		}

		if err := f.td.d.convergeRound(t.Context()); err != nil {
			t.Fatalf("convergeRound = %v, want nil", err)
		}
		lines := f.logLines("a convergence round ended")
		if len(lines) != 1 {
			t.Fatalf("summary lines %q, want exactly one", lines)
		}
		if !containsAll(lines[0], "level=DEBUG", "duration_ms=250", "converged=2", "failed=1") {
			t.Errorf("summary %q, want level DEBUG, duration_ms=250, converged=2 and failed=1", lines[0])
		}
	})
}
