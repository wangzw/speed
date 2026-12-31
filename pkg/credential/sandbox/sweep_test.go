package sandbox

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	sbx "github.com/vislake/speed/pkg/sandbox"
	"github.com/vislake/speed/pkg/tenant"
)

// sweepWorld serves the listings of the tenants' sandboxes as Sandboxes.List
// does: only the sandboxes whose labels match, by ID ascending, a page after
// the ID After names.
type sweepWorld struct {
	byTenant map[string][]sbx.Sandbox
	failFor  map[string]error
}

func (w *sweepWorld) list(ctx context.Context, q sbx.ListQuery) ([]sbx.Sandbox, error) {
	id, _ := testTenantOf(ctx)
	if err := w.failFor[string(id)]; err != nil {
		return nil, err
	}
	limit := q.Limit
	if limit == 0 {
		limit = 50
	}
	limit = min(limit, runnerSweepPage)
	var page []sbx.Sandbox
	for _, sb := range w.byTenant[string(id)] {
		if q.After != "" && sb.ID <= q.After {
			continue
		}
		matches := true
		for k, v := range q.Labels {
			matches = matches && sb.Labels[k] == v
		}
		if matches && len(page) < limit {
			page = append(page, sb)
		}
	}
	return page, nil
}

// sweepSandbox is a temporary sandbox whose deadline is the given time.
func sweepSandbox(id string, deadline time.Time) sbx.Sandbox {
	return sbx.Sandbox{ID: id, Labels: map[string]string{
		"credential.sandbox.runner":   "1",
		"credential.sandbox.deadline": strconv.FormatInt(deadline.UnixMilli(), 10),
	}}
}

// sweepRig is a test product whose catalog lists the tenants and whose
// sandboxes are those of world.
func sweepRig(t *testing.T, tenants []tenant.Tenant, world *sweepWorld, opts ...testOption) *testRig {
	t.Helper()
	r := newTestProduct(t, opts...)
	r.catalog.listFn = func(context.Context) ([]tenant.Tenant, error) { return tenants, nil }
	r.sandboxes.listFn = world.list
	return r
}

func sweepActive(ids ...string) []tenant.Tenant {
	var out []tenant.Tenant
	for _, id := range ids {
		out = append(out, tenant.Tenant{ID: tenant.ID(id), Status: tenant.StatusActive})
	}
	return out
}

// sweepDestroyed returns the sandboxes s was told to destroy as
// "<tenant>/<sandbox>", sorted.
func sweepDestroyed(s *fakeSandboxes) []string {
	var out []string
	for _, c := range s.destroyCalls.all() {
		out = append(out, c.Tenant+"/"+c.ID)
	}
	slices.Sort(out)
	return out
}

func TestSweepDestroysExpired(t *testing.T) {
	world := &sweepWorld{byTenant: map[string][]sbx.Sandbox{
		"t1": {
			sweepSandbox("sb-1", testStart.Add(-time.Millisecond)),
			sweepSandbox("sb-2", testStart.Add(-time.Hour)),
		},
	}}
	r := sweepRig(t, sweepActive("t1"), world)

	if err := r.p.Sweep(t.Context()); err != nil {
		t.Fatalf("Sweep = %v, want nil", err)
	}
	if got, want := sweepDestroyed(r.sandboxes), []string{"t1/sb-1", "t1/sb-2"}; !slices.Equal(got, want) {
		t.Errorf("destroyed %v, want %v", got, want)
	}
	for _, c := range r.sandboxes.destroyCalls.all() {
		if c.Ended {
			t.Errorf("Destroy of %s got an ended context", c.ID)
		}
	}
	lists := r.sandboxes.listCalls.all()
	if len(lists) != 1 {
		t.Fatalf("List called %d times, want once", len(lists))
	}
	wantQuery := sbx.ListQuery{Labels: map[string]string{"credential.sandbox.runner": "1"}, Limit: 200}
	if !reflect.DeepEqual(lists[0].Query, wantQuery) {
		t.Errorf("List query = %+v, want %+v", lists[0].Query, wantQuery)
	}
}

func TestSweepKeepsUnexpired(t *testing.T) {
	world := &sweepWorld{byTenant: map[string][]sbx.Sandbox{
		"t1": {
			sweepSandbox("sb-1", testStart.Add(time.Millisecond)),
			sweepSandbox("sb-2", testStart),
			sweepSandbox("sb-3", testStart.Add(time.Hour)),
		},
	}}
	r := sweepRig(t, sweepActive("t1"), world)

	if err := r.p.Sweep(t.Context()); err != nil {
		t.Fatalf("Sweep = %v, want nil", err)
	}
	if n := r.sandboxes.destroyCalls.count(); n != 0 {
		t.Fatalf("Destroy called %d times, want none: %v", n, sweepDestroyed(r.sandboxes))
	}

	r.clock.Advance(time.Second)
	if err := r.p.Sweep(t.Context()); err != nil {
		t.Fatalf("second Sweep = %v, want nil", err)
	}
	if got, want := sweepDestroyed(r.sandboxes), []string{"t1/sb-1", "t1/sb-2"}; !slices.Equal(got, want) {
		t.Errorf("destroyed %v after the clock moved, want %v", got, want)
	}
}

func TestSweepEntersEachTenantRegistered(t *testing.T) {
	tenants := []tenant.Tenant{
		{ID: "t1", Status: tenant.StatusActive},
		{ID: "t2", Status: tenant.StatusDisabled},
		{ID: "t3", Status: tenant.StatusDeleted},
	}
	world := &sweepWorld{}
	r := sweepRig(t, tenants, world)

	if err := r.p.Sweep(t.Context()); err != nil {
		t.Fatalf("Sweep = %v, want nil", err)
	}
	var entered []tenant.ID
	for _, c := range r.catalog.enterRegisteredCalls.all() {
		entered = append(entered, c.ID)
	}
	if want := []tenant.ID{"t1", "t2"}; !slices.Equal(entered, want) {
		t.Errorf("EnterRegistered for %v, want %v once each", entered, want)
	}
	if n := r.catalog.enterCalls.count(); n != 0 {
		t.Errorf("Enter called %d times, want none", n)
	}
	var listed []string
	for _, c := range r.sandboxes.listCalls.all() {
		listed = append(listed, c.Tenant)
	}
	if want := []string{"t1", "t2"}; !slices.Equal(listed, want) {
		t.Errorf("sandboxes listed in tenants %v, want %v", listed, want)
	}
	if n := r.catalog.listCalls.count(); n != 1 {
		t.Errorf("the tenants were listed %d times, want once", n)
	}
}

func TestSweepSkipsDeletedTenants(t *testing.T) {
	tenants := []tenant.Tenant{
		{ID: "t1", Status: tenant.StatusDeleted},
		{ID: "t2", Status: tenant.StatusActive},
	}
	world := &sweepWorld{byTenant: map[string][]sbx.Sandbox{
		"t1": {sweepSandbox("sb-gone", testStart.Add(-time.Hour))},
		"t2": {sweepSandbox("sb-kept", testStart.Add(-time.Hour))},
	}}
	r := sweepRig(t, tenants, world)

	if err := r.p.Sweep(t.Context()); err != nil {
		t.Fatalf("Sweep = %v, want nil", err)
	}
	if got, want := sweepDestroyed(r.sandboxes), []string{"t2/sb-kept"}; !slices.Equal(got, want) {
		t.Errorf("destroyed %v, want %v", got, want)
	}
	for _, c := range r.sandboxes.listCalls.all() {
		if c.Tenant == "t1" {
			t.Error("the deleted tenant's sandboxes were listed")
		}
	}
}

func TestSweepPages(t *testing.T) {
	for _, total := range []int{450, 400, 200, 1} {
		t.Run(fmt.Sprintf("%d sandboxes", total), func(t *testing.T) {
			var all []sbx.Sandbox
			for i := range total {
				all = append(all, sweepSandbox(fmt.Sprintf("sb-%03d", i), testStart.Add(-time.Hour)))
			}
			world := &sweepWorld{byTenant: map[string][]sbx.Sandbox{"t1": all}}
			r := sweepRig(t, sweepActive("t1"), world)

			if err := r.p.Sweep(t.Context()); err != nil {
				t.Fatalf("Sweep = %v, want nil", err)
			}
			if n := r.sandboxes.destroyCalls.count(); n != total {
				t.Errorf("destroyed %d sandboxes, want %d", n, total)
			}
			var afters []string
			for _, c := range r.sandboxes.listCalls.all() {
				if c.Query.Limit != 200 {
					t.Errorf("List limit = %d, want 200", c.Query.Limit)
				}
				afters = append(afters, c.Query.After)
			}
			want := []string{""}
			for i := runnerSweepPage; i <= total; i += runnerSweepPage {
				want = append(want, fmt.Sprintf("sb-%03d", i-1))
			}
			if !slices.Equal(afters, want) {
				t.Errorf("List After values = %q, want %q", afters, want)
			}
		})
	}
}

func TestSweepMalformedDeadline(t *testing.T) {
	bad := func(id string, labels map[string]string) sbx.Sandbox { return sbx.Sandbox{ID: id, Labels: labels} }
	world := &sweepWorld{byTenant: map[string][]sbx.Sandbox{
		"t1": {
			bad("sb-1", map[string]string{"credential.sandbox.runner": "1"}),
			bad("sb-2", map[string]string{"credential.sandbox.runner": "1", "credential.sandbox.deadline": "tomorrow"}),
			bad("sb-3", map[string]string{"credential.sandbox.runner": "1", "credential.sandbox.deadline": ""}),
			bad("sb-4", map[string]string{"credential.sandbox.runner": "1", "credential.sandbox.deadline": "1.5e12"}),
			sweepSandbox("sb-5", testStart.Add(time.Hour)),
		},
	}}
	r := sweepRig(t, sweepActive("t1"), world)

	if err := r.p.Sweep(t.Context()); err != nil {
		t.Fatalf("Sweep = %v, want nil", err)
	}
	if got, want := sweepDestroyed(r.sandboxes), []string{"t1/sb-1", "t1/sb-2", "t1/sb-3", "t1/sb-4"}; !slices.Equal(got, want) {
		t.Errorf("destroyed %v, want %v", got, want)
	}
	logs := r.logs.String()
	if got := strings.Count(logs, "level=WARN"); got != 4 {
		t.Errorf("logged %d warnings, want 4: %q", got, logs)
	}
	for _, id := range []string{"sb-1", "sb-2", "sb-3", "sb-4"} {
		if !strings.Contains(logs, "sandbox_id="+id) {
			t.Errorf("logs do not name sandbox %s: %q", id, logs)
		}
	}
	if !strings.Contains(logs, "tenant_id=t1") {
		t.Errorf("logs do not name the tenant: %q", logs)
	}
}

func TestSweepContinuesAfterFailure(t *testing.T) {
	expired := testStart.Add(-time.Hour)
	tenants := sweepActive("t1", "t2", "t3", "t4")
	newWorld := func() *sweepWorld {
		return &sweepWorld{
			byTenant: map[string][]sbx.Sandbox{
				"t3": {sweepSandbox("sb-a", expired), sweepSandbox("sb-b", expired)},
				"t4": {sweepSandbox("sb-c", expired)},
			},
			failFor: map[string]error{"t2": errScripted},
		}
	}

	t.Run("a tenant, a listing and a sandbox fail", func(t *testing.T) {
		r := sweepRig(t, tenants, newWorld())
		r.catalog.enterRegisteredFn = func(_ context.Context, id tenant.ID) error {
			if id == "t1" {
				return errScripted
			}
			return nil
		}
		r.sandboxes.destroyFn = func(_ context.Context, id string) error {
			if id == "sb-a" {
				return errScripted
			}
			return nil
		}

		err := r.p.Sweep(t.Context())
		if !errors.Is(err, errScripted) {
			t.Fatalf("Sweep = %v, want an error wrapping the scripted failures", err)
		}
		for _, id := range []string{"t1", "t2", "t3", "sb-a"} {
			if !strings.Contains(err.Error(), id) {
				t.Errorf("error %q does not name %s", err, id)
			}
		}
		for _, id := range []string{"t4", "sb-b", "sb-c"} {
			if strings.Contains(err.Error(), id) {
				t.Errorf("error %q names %s, which did not fail", err, id)
			}
		}
		if got, want := sweepDestroyed(r.sandboxes), []string{"t3/sb-a", "t3/sb-b", "t4/sb-c"}; !slices.Equal(got, want) {
			t.Errorf("Destroy was asked for %v, want %v", got, want)
		}
	})

	t.Run("the tenants cannot be listed", func(t *testing.T) {
		r := sweepRig(t, tenants, newWorld())
		r.catalog.listFn = func(context.Context) ([]tenant.Tenant, error) { return nil, errScripted }
		if err := r.p.Sweep(t.Context()); !errors.Is(err, errScripted) {
			t.Errorf("Sweep = %v, want an error wrapping the scripted failure", err)
		}
		if n := r.catalog.enterRegisteredCalls.count(); n != 0 {
			t.Errorf("EnterRegistered called %d times, want none", n)
		}
	})

	t.Run("the context ended", func(t *testing.T) {
		r := sweepRig(t, tenants, newWorld())
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if err := r.p.Sweep(ctx); !errors.Is(err, context.Canceled) {
			t.Errorf("Sweep = %v, want an error wrapping context.Canceled", err)
		}
		if n := r.sandboxes.callCount(); n != 0 {
			t.Errorf("Sandboxes was called %d times, want none", n)
		}
	})
}

func TestSweepIgnoresAlreadyDestroyed(t *testing.T) {
	world := &sweepWorld{byTenant: map[string][]sbx.Sandbox{
		"t1": {sweepSandbox("sb-1", testStart.Add(-time.Hour)), sweepSandbox("sb-2", testStart.Add(-time.Hour))},
	}}
	r := sweepRig(t, sweepActive("t1"), world)
	r.sandboxes.destroyFn = func(context.Context, string) error {
		return fmt.Errorf("destroy: %w", sbx.ErrSandboxNotFound)
	}

	if err := r.p.Sweep(t.Context()); err != nil {
		t.Errorf("Sweep = %v, want nil", err)
	}
	if n := r.sandboxes.destroyCalls.count(); n != 2 {
		t.Errorf("Destroy called %d times, want 2", n)
	}
}
