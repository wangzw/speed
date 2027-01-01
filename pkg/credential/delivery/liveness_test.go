package delivery

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/vislake/speed/pkg/tenant"
)

// goneBy makes the carrier report the environments for which gone is true as
// no longer existing and every other environment as running.
func goneBy(f *roundFixture, gone func(id string) bool) {
	f.td.carrier.statFn = func(_ context.Context, id string) (CarrierInfo, error) {
		if gone(id) {
			return CarrierInfo{}, fmt.Errorf("%w: destroyed", ErrGone)
		}
		return f.td.carrier.Info, nil
	}
}

// TestLivenessForgetsGoneEnvironments checks that every environment with a
// plan row is asked about once, whether its row holds a plan or is withdrawn,
// that only those the carrier reports gone are forgotten, inside their tenant,
// each with one Info line, and that the plan table is read across tenants
// without repeating or skipping a row at a page boundary.
func TestLivenessForgetsGoneEnvironments(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		t.Run("states", func(t *testing.T) {
			f := newLivenessFixture(t, e)
			f.register(t, tablesTestTenant)
			for id, edit := range map[string]func(*planRow){
				"gone-planned":   nil,
				"gone-never":     func(r *planRow) { r.PlanVersion = 0 },
				"gone-withdrawn": func(r *planRow) { r.Withdrawn = true },
				"stopped":        nil,
				"alive":          nil,
			} {
				f.seedPlan(t, tablesTestTenant, Environment{Kind: fakeCarrierKind, ID: id}, edit)
			}
			f.td.carrier.statFn = func(_ context.Context, id string) (CarrierInfo, error) {
				switch {
				case strings.HasPrefix(id, "gone"):
					return CarrierInfo{}, fmt.Errorf("%w: destroyed", ErrGone)
				case id == "stopped":
					return CarrierInfo{Running: false}, nil
				}
				return CarrierInfo{Running: true}, nil
			}

			if err := f.td.d.livenessRound(t.Context()); err != nil {
				t.Fatalf("livenessRound = %v, want nil", err)
			}
			want := []string{"acme/fake:gone-never", "acme/fake:gone-planned", "acme/fake:gone-withdrawn"}
			if got := f.forgotten(); !slices.Equal(got, want) {
				t.Errorf("forgotten %v, want %v", got, want)
			}
			if n := f.td.carrier.statCalls.count(); n != 5 {
				t.Errorf("the carrier was asked %d times, want once per environment, 5", n)
			}
			if n := f.td.carrier.writeFileCalls.count() + f.td.carrier.removeFileCalls.count(); n != 0 {
				t.Errorf("the liveness round wrote to the carrier %d times, want never", n)
			}
			for id, n := range map[string]int{"gone-planned": 1, "gone-never": 1, "gone-withdrawn": 1, "stopped": 0, "alive": 0} {
				lines := f.logLines("level=INFO", "the environment no longer exists", "kind=fake", "environment_id="+id)
				if len(lines) != n {
					t.Errorf("%s has %d lines saying the environment no longer exists, want %d: %q", id, len(lines), n, lines)
				}
			}
		})

		t.Run("pages", func(t *testing.T) {
			f := newLivenessFixture(t, e)
			f.register(t, tablesTestTenant, tablesOtherTenant)
			ids := func(n int) []string {
				out := make([]string, n)
				for i := range out {
					out[i] = fmt.Sprintf("env-%03d", i)
				}
				return out
			}
			f.seedPlans(t, tablesTestTenant, fakeCarrierKind, ids(70)...)
			f.seedPlans(t, tablesOtherTenant, fakeCarrierKind, ids(60)...)
			goneBy(f, func(string) bool { return true })

			if err := f.td.d.livenessRound(t.Context()); err != nil {
				t.Fatalf("livenessRound = %v, want nil", err)
			}
			var want []string
			for tenantID, n := range map[tenant.ID]int{tablesTestTenant: 70, tablesOtherTenant: 60} {
				for _, id := range ids(n) {
					want = append(want, fmt.Sprintf("%s/%s:%s", tenantID, fakeCarrierKind, id))
				}
			}
			slices.Sort(want)
			if got := f.forgotten(); !slices.Equal(got, want) {
				t.Errorf("forgot %d environments, want %d, each once", len(got), len(want))
			}
		})
	})
}

// TestLivenessReleasesUsersWithoutPlan checks that a holder the core keeps for
// a carrier's kind that has no plan row in its tenant is asked about once, is
// forgotten when the carrier reports it gone, with one Info line, and is left
// alone when the carrier fails; and that a holder whose environment has a plan
// row is not asked about a second time.
func TestLivenessReleasesUsersWithoutPlan(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newLivenessFixture(t, e)
		f.register(t, tablesTestTenant, tablesOtherTenant)
		f.seedPlan(t, tablesTestTenant, Environment{Kind: fakeCarrierKind, ID: "p-1"}, nil)
		f.serve(
			holder(tablesTestTenant, fakeCarrierKind, "p-1", 1),
			holder(tablesOtherTenant, fakeCarrierKind, "p-1", 1),
			holder(tablesTestTenant, fakeCarrierKind, "u-gone", 1),
			holder(tablesTestTenant, fakeCarrierKind, "u-live", 1),
			holder(tablesTestTenant, fakeCarrierKind, "u-err", 1),
		)
		f.td.carrier.statFn = func(_ context.Context, id string) (CarrierInfo, error) {
			switch id {
			case "u-gone":
				return CarrierInfo{}, fmt.Errorf("%w: destroyed", ErrGone)
			case "u-err":
				return CarrierInfo{}, errors.New("the daemon does not answer")
			}
			return CarrierInfo{Running: true}, nil
		}

		if err := f.td.d.livenessRound(t.Context()); err != nil {
			t.Fatalf("livenessRound = %v, want nil", err)
		}
		if got, want := f.forgotten(), []string{"acme/fake:u-gone"}; !slices.Equal(got, want) {
			t.Errorf("forgotten %v, want %v", got, want)
		}
		asked := f.td.carrier.statCalls.all()
		slices.Sort(asked)
		if want := []string{"p-1", "p-1", "u-err", "u-gone", "u-live"}; !slices.Equal(asked, want) {
			t.Errorf("the carrier was asked about %v, want %v: p-1 once in each tenant", asked, want)
		}
		info := linesAt(f.logs, "INFO")
		var released []string
		for _, line := range info {
			if strings.Contains(line, "released a holder") {
				released = append(released, line)
			}
		}
		if len(released) != 1 || !containsAll(released[0], "kind=fake", "environment_id=u-gone") {
			t.Errorf("release lines %q, want one naming u-gone", released)
		}
		warned := linesAt(f.logs, "WARN")
		if len(warned) != 1 || !containsAll(warned[0], "environment_id=u-err", "the daemon does not answer") {
			t.Errorf("warnings %q, want one naming u-err and its cause", warned)
		}
	})
}

// TestLivenessPagesHoldersToTheEmptyPage checks that the liveness round
// follows the cursor of the holders' sequences from page to page and stops at
// the empty page past the last holder.
func TestLivenessPagesHoldersToTheEmptyPage(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newLivenessFixture(t, e)
		f.register(t, tablesTestTenant)
		for _, id := range []string{"u-1", "u-2", "u-3"} {
			f.serve(holder(tablesTestTenant, fakeCarrierKind, id, 1))
		}
		goneBy(f, func(string) bool { return false })

		if err := f.td.d.livenessRound(t.Context()); err != nil {
			t.Fatalf("livenessRound = %v, want nil", err)
		}
		var got []string
		for _, c := range f.td.uses.sequencesCalls.all() {
			got = append(got, string(c.After))
		}
		if want := []string{"", "2", "3"}; !slices.Equal(got, want) {
			t.Errorf("pages read after %q, want %q", got, want)
		}
	})
}

// TestLivenessSkipsDeletedTenants checks that neither a deleted tenant's plan
// rows nor its holders are asked about or cleaned up.
func TestLivenessSkipsDeletedTenants(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newLivenessFixture(t, e)
		f.register(t, tablesTestTenant, "gone")
		f.seedPlan(t, "gone", Environment{Kind: fakeCarrierKind, ID: "planned"}, nil)
		f.seedPlan(t, tablesTestTenant, Environment{Kind: fakeCarrierKind, ID: "live"}, nil)
		f.serve(holder("gone", fakeCarrierKind, "unplanned", 1))
		goneBy(f, func(string) bool { return true })
		if err := f.td.database.roster.Delete(t.Context(), "gone"); err != nil {
			t.Fatalf("deleting the tenant: %v", err)
		}

		if err := f.td.d.livenessRound(t.Context()); err != nil {
			t.Fatalf("livenessRound = %v, want nil", err)
		}
		if got, want := f.forgotten(), []string{"acme/fake:live"}; !slices.Equal(got, want) {
			t.Errorf("forgotten %v, want only the live tenant's environment %v", got, want)
		}
		if got, want := f.td.carrier.statCalls.all(), []string{"live"}; !slices.Equal(got, want) {
			t.Errorf("the carrier was asked about %v, want %v", got, want)
		}
		if row := f.planOf(t, "gone", Environment{Kind: fakeCarrierKind, ID: "planned"}); row.PlanVersion != 1 {
			t.Errorf("the plan row of the deleted tenant was changed: %+v", row)
		}
		if n := f.td.uses.releaseCalls.count(); n != 0 {
			t.Errorf("the core was asked to release %d holders, want none", n)
		}
	})
}

// TestLivenessSkipsKindsWithoutCarrier checks that plan rows and holders of a
// kind no carrier is registered for are neither read nor asked about.
func TestLivenessSkipsKindsWithoutCarrier(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newLivenessFixture(t, e)
		f.register(t, tablesTestTenant)
		f.seedPlan(t, tablesTestTenant, Environment{Kind: "elsewhere", ID: "e-1"}, nil)
		f.serve(holder(tablesTestTenant, "elsewhere", "e-2", 1))
		goneBy(f, func(string) bool { return true })

		if err := f.td.d.livenessRound(t.Context()); err != nil {
			t.Fatalf("livenessRound = %v, want nil", err)
		}
		if n := f.td.carrier.statCalls.count(); n != 0 {
			t.Errorf("the carrier was asked %d times, want never", n)
		}
		if got := f.forgot.count(); got != 0 {
			t.Errorf("%d environments were forgotten, want none", got)
		}
		for _, c := range f.td.uses.sequencesCalls.all() {
			if c.Kind != fakeCarrierKind {
				t.Errorf("sequences of kind %q were read, want only %q", c.Kind, fakeCarrierKind)
			}
		}
	})
}

// TestLivenessStatErrorDoesNotStopRound checks that an environment the carrier
// fails on is logged and left for the next round while the others are checked.
func TestLivenessStatErrorDoesNotStopRound(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newLivenessFixture(t, e)
		f.register(t, tablesTestTenant)
		f.seedPlans(t, tablesTestTenant, fakeCarrierKind, "a-gone", "b-broken", "c-gone")
		f.td.carrier.statFn = func(_ context.Context, id string) (CarrierInfo, error) {
			if id == "b-broken" {
				return CarrierInfo{}, errors.New("the daemon does not answer")
			}
			return CarrierInfo{}, fmt.Errorf("%w: destroyed", ErrGone)
		}

		if err := f.td.d.livenessRound(t.Context()); err != nil {
			t.Fatalf("livenessRound = %v, want nil", err)
		}
		if got, want := f.forgotten(), []string{"acme/fake:a-gone", "acme/fake:c-gone"}; !slices.Equal(got, want) {
			t.Errorf("forgotten %v, want %v", got, want)
		}
		warned := linesAt(f.logs, "WARN")
		if len(warned) != 1 || !containsAll(warned[0], "environment_id=b-broken", "the daemon does not answer") {
			t.Errorf("warnings %q, want one naming b-broken and its cause", warned)
		}
	})
}

// TestLivenessCoversStaticCredentials checks that an environment whose
// sequence never changes, which the convergence round never reaches, is asked
// about by the liveness round.
func TestLivenessCoversStaticCredentials(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newLivenessFixture(t, e)
		f.register(t, tablesTestTenant)
		env := Environment{Kind: fakeCarrierKind, ID: "static"}
		f.seedPlan(t, tablesTestTenant, env, f.upToDate(t, 4))
		f.serve(holder(tablesTestTenant, fakeCarrierKind, env.ID, 4))
		goneBy(f, func(string) bool { return true })

		if err := f.td.d.convergeRound(t.Context()); err != nil {
			t.Fatalf("convergeRound = %v, want nil", err)
		}
		if n := f.td.carrier.statCalls.count(); n != 0 {
			t.Fatalf("the convergence round asked the carrier %d times about an environment that needs nothing, want never", n)
		}
		if err := f.td.d.livenessRound(t.Context()); err != nil {
			t.Fatalf("livenessRound = %v, want nil", err)
		}
		if got, want := f.forgotten(), []string{"acme/fake:static"}; !slices.Equal(got, want) {
			t.Errorf("forgotten %v, want %v", got, want)
		}
	})
}
