package manager

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"

	"go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/vislake/speed/pkg/sandbox"
	"github.com/vislake/speed/pkg/tenant"
)

const queryOtherTenant tenant.ID = "globex"

// queryFixture is a manager over a real database whose runtime fails every
// call, so a query that reaches the backend shows up in the call records.
type queryFixture struct {
	m        *manager
	database sandboxDatabase
	runtime  *fakeRuntime
	reader   *metric.ManualReader
	ctx      context.Context
	other    context.Context
	next     int
}

func newQueryFixture(t *testing.T, e engine) *queryFixture {
	t.Helper()
	database := openSandboxDatabase(t, e)
	reader, meter := readerFor(t)
	failure := errors.New("the backend is down")
	runtime := &fakeRuntime{
		ensureFn: func(context.Context, sandbox.Instance) (sandbox.EnsureResult, error) {
			return sandbox.EnsureResult{}, failure
		},
		releaseFn: func(context.Context, string) error { return failure },
		removeFn:  func(context.Context, string) error { return failure },
		execFn:    func(context.Context, string, sandbox.ExecRequest) (int, error) { return 0, failure },
		observeFn: func(context.Context) ([]sandbox.Observed, error) { return nil, failure },
	}
	m, err := newManager(deps{
		DB:       database.DB(),
		Dialect:  database.Dialect(),
		Runtime:  runtime,
		Tunables: newFakeTunables(),
		Meter:    meter,
		Catalog:  database.roster,
	})
	if err != nil {
		t.Fatalf("building the manager: %v", err)
	}
	return &queryFixture{
		m:        m,
		database: database,
		runtime:  runtime,
		reader:   reader,
		ctx:      database.enter(t, string(tablesTestTenant)),
		other:    database.enter(t, string(queryOtherTenant)),
	}
}

// seed inserts a sandbox row of the tenant with the labels and returns its ID.
func (f *queryFixture) seed(t *testing.T, owner tenant.ID, labels map[string]string, edit func(*sandboxRow)) string {
	t.Helper()
	f.next++
	id := fmt.Sprintf("00000000-0000-4000-8000-%012d", f.next)
	d := tablesDeclaration()
	d.Labels = labels
	row := tablesSandboxRow(t, id, d)
	row.TenantID = owner
	row.IdempotencyKey = nil
	if edit != nil {
		edit(&row)
	}
	session := f.database.session(t)
	if err := session.Create(&row).Error; err != nil {
		t.Fatalf("seeding sandbox %s: %v", id, err)
	}
	if rows := newLabelRows(owner, id, labels); len(rows) > 0 {
		if err := session.Create(&rows).Error; err != nil {
			t.Fatalf("seeding the labels of %s: %v", id, err)
		}
	}
	return id
}

func (f *queryFixture) destroy(t *testing.T, id string) {
	t.Helper()
	err := f.database.session(t).Model(&sandboxRow{}).Where("id = ?", id).Update("state", rowStateDestroyed).Error
	if err != nil {
		t.Fatalf("destroying %s: %v", id, err)
	}
}

func (f *queryFixture) backendCalls() int {
	r := f.runtime
	return len(r.ensureCalls.all()) + len(r.releaseCalls.all()) + len(r.removeCalls.all()) +
		len(r.execCalls.all()) + len(r.observeCalls.all())
}

// operations returns the count recorded for one operation and outcome.
func (f *queryFixture) operations(t *testing.T, operation, outcome string) int64 {
	t.Helper()
	sum, ok := collected(t, f.reader, "sandbox.operations").Data.(metricdata.Sum[int64])
	if !ok {
		t.Fatal("sandbox.operations is not an int64 sum")
	}
	for _, p := range sum.DataPoints {
		op, _ := p.Attributes.Value("operation")
		out, _ := p.Attributes.Value("outcome")
		if op.AsString() == operation && out.AsString() == outcome {
			return p.Value
		}
	}
	return 0
}

func idsOf(list []sandbox.Sandbox) []string {
	ids := make([]string, len(list))
	for i, s := range list {
		ids[i] = s.ID
	}
	return ids
}

// TestGetReturnsView checks that Get returns the stored sandbox as a
// caller-facing view, with the published ports only for a running sandbox and
// the suspension details only for a suspended one.
func TestGetReturnsView(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newQueryFixture(t, e)
		published := `[{"Port":8080,"Protocol":"tcp","Host":"127.0.0.1","HostPort":40001}]`
		runningID := f.seed(t, tablesTestTenant, map[string]string{"job": "7"}, func(r *sandboxRow) {
			r.Published = &published
		})
		suspendedAt := int64(1_700_000_500_000)
		suspendedID := f.seed(t, tablesTestTenant, nil, func(r *sandboxRow) {
			r.State = rowStateSuspended
			r.SuspendReason = string(sandbox.SuspendForced)
			r.SuspendedAt = &suspendedAt
			r.Published = &published
		})

		running, err := f.m.Get(f.ctx, runningID)
		if err != nil {
			t.Fatalf("Get(running) = %v", err)
		}
		declared := tablesDeclaration()
		if running.ID != runningID || running.State != sandbox.StateRunning {
			t.Errorf("running sandbox = %q in state %q", running.ID, running.State)
		}
		if running.Image != declared.Image || running.User != declared.User || running.Isolated != declared.Isolated {
			t.Errorf("running image, user or isolation = %q %+v %v", running.Image, running.User, running.Isolated)
		}
		if !reflect.DeepEqual(running.Mounts, declared.Mounts) || !reflect.DeepEqual(running.Ports, declared.Ports) {
			t.Errorf("running mounts = %+v, ports = %+v", running.Mounts, running.Ports)
		}
		if running.Limits != tablesEffectiveLimits() {
			t.Errorf("running limits = %+v, want %+v", running.Limits, tablesEffectiveLimits())
		}
		if !reflect.DeepEqual(running.Labels, map[string]string{"job": "7"}) {
			t.Errorf("running labels = %v", running.Labels)
		}
		if len(running.Published) != 1 || running.Published[0].HostPort != 40001 {
			t.Errorf("running published = %+v", running.Published)
		}
		if running.SuspendedAt != nil || running.SuspendReason != "" {
			t.Errorf("running sandbox carries suspension details: %q %v", running.SuspendReason, running.SuspendedAt)
		}

		suspended, err := f.m.Get(f.ctx, suspendedID)
		if err != nil {
			t.Fatalf("Get(suspended) = %v", err)
		}
		if suspended.State != sandbox.StateSuspended || suspended.SuspendReason != sandbox.SuspendForced {
			t.Errorf("suspended state and reason = %q %q", suspended.State, suspended.SuspendReason)
		}
		if suspended.SuspendedAt == nil || !suspended.SuspendedAt.Equal(time.UnixMilli(suspendedAt)) {
			t.Errorf("suspended at = %v, want %v", suspended.SuspendedAt, time.UnixMilli(suspendedAt))
		}
		if !reflect.DeepEqual(suspended.Ports, declared.Ports) {
			t.Errorf("suspended ports = %+v, want the declared ports", suspended.Ports)
		}
		if suspended.Published != nil {
			t.Errorf("suspended published = %+v, want none", suspended.Published)
		}
		if suspended.Labels != nil {
			t.Errorf("suspended labels = %v, want none", suspended.Labels)
		}
	})
}

// TestSandboxViewCallsAndArch checks that Get and List read the calls and
// arch columns of running and suspended rows into Calls and Arch, and that a
// row holding the column defaults reads as no calls and an empty Arch.
func TestSandboxViewCallsAndArch(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newQueryFixture(t, e)
		running := f.seed(t, tablesTestTenant, nil, func(r *sandboxRow) {
			r.Calls = true
			r.Arch = "arm64"
		})
		suspended := f.seed(t, tablesTestTenant, nil, func(r *sandboxRow) {
			r.State = rowStateSuspended
			r.Calls = true
			r.Arch = "amd64"
		})
		plain := f.seed(t, tablesTestTenant, nil, nil)

		want := map[string]struct {
			calls bool
			arch  string
		}{running: {true, "arm64"}, suspended: {true, "amd64"}, plain: {false, ""}}
		for id, w := range want {
			got, err := f.m.Get(f.ctx, id)
			if err != nil {
				t.Fatalf("Get(%s) = %v", id, err)
			}
			if got.Calls != w.calls || got.Arch != w.arch {
				t.Errorf("Get(%s) has Calls = %v, Arch = %q, want %v and %q", id, got.Calls, got.Arch, w.calls, w.arch)
			}
		}
		list, err := f.m.List(f.ctx, sandbox.ListQuery{})
		if err != nil || len(list) != len(want) {
			t.Fatalf("List = %d sandboxes, %v, want %d", len(list), err, len(want))
		}
		for _, s := range list {
			w := want[s.ID]
			if s.Calls != w.calls || s.Arch != w.arch {
				t.Errorf("List has %s with Calls = %v, Arch = %q, want %v and %q", s.ID, s.Calls, s.Arch, w.calls, w.arch)
			}
		}
	})
}

// TestGetHidesInvisible checks that Get answers not-found for another tenant's
// sandbox, a destroyed one and a malformed or unknown ID, and fails with an
// internal error when no tenant is bound.
func TestGetHidesInvisible(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newQueryFixture(t, e)
		own := f.seed(t, tablesTestTenant, nil, nil)
		foreign := f.seed(t, queryOtherTenant, nil, nil)
		tombstone := f.seed(t, tablesTestTenant, nil, func(r *sandboxRow) { r.State = rowStateDestroyed })

		for name, id := range map[string]string{
			"another tenant's": foreign,
			"tombstone":        tombstone,
			"unknown":          "00000000-0000-4000-8000-999999999999",
			"not a UUID":       "not-a-uuid",
			"empty":            "",
		} {
			if _, err := f.m.Get(f.ctx, id); !errors.Is(err, sandbox.ErrSandboxNotFound) {
				t.Errorf("Get(%s) = %v, want ErrSandboxNotFound", name, err)
			}
		}
		if _, err := f.m.Get(f.other, own); !errors.Is(err, sandbox.ErrSandboxNotFound) {
			t.Errorf("Get of the first tenant's sandbox by the other tenant = %v, want ErrSandboxNotFound", err)
		}
		if _, err := f.m.Get(f.ctx, own); err != nil {
			t.Errorf("Get(own) = %v", err)
		}
		if _, err := f.m.Get(t.Context(), own); err == nil || errors.Is(err, sandbox.ErrSandboxNotFound) {
			t.Errorf("Get without a tenant = %v, want an internal error", err)
		}
	})
}

// TestGetAndListIgnoreRuntime checks that Get and List are answered from the
// database alone, never calling the runtime backend, and are counted as
// operations by outcome.
func TestGetAndListIgnoreRuntime(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newQueryFixture(t, e)
		id := f.seed(t, tablesTestTenant, map[string]string{"job": "7"}, nil)

		if _, err := f.m.Get(f.ctx, id); err != nil {
			t.Errorf("Get with a failing backend = %v", err)
		}
		list, err := f.m.List(f.ctx, sandbox.ListQuery{})
		if err != nil || len(list) != 1 {
			t.Errorf("List with a failing backend = %d sandboxes, %v", len(list), err)
		}
		if n := f.backendCalls(); n != 0 {
			t.Errorf("the backend was called %d times", n)
		}

		if _, err = f.m.Get(f.ctx, "not-a-uuid"); err == nil {
			t.Fatal("Get of a bad ID succeeded")
		}
		if _, err = f.m.List(f.ctx, sandbox.ListQuery{Limit: -1}); err == nil {
			t.Fatal("List with a negative limit succeeded")
		}
		for _, c := range []struct {
			op, outcome string
			want        int64
		}{
			{"Get", "ok", 1},
			{"Get", "ErrSandboxNotFound", 1},
			{"List", "ok", 1},
			{"List", "ErrInvalidRequest", 1},
		} {
			if got := f.operations(t, c.op, c.outcome); got != c.want {
				t.Errorf("operations{%s, %s} = %d, want %d", c.op, c.outcome, got, c.want)
			}
		}
	})
}

// TestListFiltersByLabels checks that List returns the tenant's live sandboxes
// in either state, narrowed by every requested label, without other tenants' or
// destroyed ones.
func TestListFiltersByLabels(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newQueryFixture(t, e)
		a := f.seed(t, tablesTestTenant, map[string]string{"job": "7", "team": "a"}, nil)
		b := f.seed(t, tablesTestTenant, map[string]string{"job": "7"}, func(r *sandboxRow) {
			r.State = rowStateSuspended
			r.SuspendReason = string(sandbox.SuspendRequested)
		})
		f.seed(t, tablesTestTenant, map[string]string{"job": "8"}, nil)
		f.seed(t, tablesTestTenant, map[string]string{"job": "7"}, func(r *sandboxRow) { r.State = rowStateDestroyed })
		f.seed(t, queryOtherTenant, map[string]string{"job": "7"}, nil)
		bare := f.seed(t, tablesTestTenant, nil, nil)

		got, err := f.m.List(f.ctx, sandbox.ListQuery{Labels: map[string]string{"job": "7"}})
		if err != nil {
			t.Fatalf("List(job=7) = %v", err)
		}
		if want := []string{a, b}; !reflect.DeepEqual(idsOf(got), want) {
			t.Errorf("List(job=7) = %v, want %v", idsOf(got), want)
		}
		if got[1].State != sandbox.StateSuspended {
			t.Errorf("the suspended sandbox is listed in state %q", got[1].State)
		}
		if !reflect.DeepEqual(got[0].Labels, map[string]string{"job": "7", "team": "a"}) {
			t.Errorf("labels of the first sandbox = %v", got[0].Labels)
		}

		both, err := f.m.List(f.ctx, sandbox.ListQuery{Labels: map[string]string{"job": "7", "team": "a"}})
		if err != nil || !reflect.DeepEqual(idsOf(both), []string{a}) {
			t.Errorf("List(job=7, team=a) = %v, %v, want just %s", idsOf(both), err, a)
		}
		none, err := f.m.List(f.ctx, sandbox.ListQuery{Labels: map[string]string{"job": "9"}})
		if err != nil || len(none) != 0 {
			t.Errorf("List(job=9) = %v, %v, want nothing", idsOf(none), err)
		}

		all, err := f.m.List(f.ctx, sandbox.ListQuery{})
		if err != nil || len(all) != 4 {
			t.Fatalf("List() = %d sandboxes, %v, want 4", len(all), err)
		}
		for _, s := range all {
			if s.ID == bare && s.Labels != nil {
				t.Errorf("the unlabeled sandbox has labels %v", s.Labels)
			}
		}
	})
}

// TestListPagesInIDOrder checks that List pages through a tenant's sandboxes in
// ID order with a limit and an after cursor, visiting each exactly once.
func TestListPagesInIDOrder(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newQueryFixture(t, e)
		var want []string
		for range 5 {
			want = append(want, f.seed(t, tablesTestTenant, map[string]string{"k": "v"}, nil))
		}
		f.seed(t, queryOtherTenant, nil, nil)

		var got []string
		after := ""
		for pages := 0; ; pages++ {
			if pages > len(want) {
				t.Fatal("paging does not end")
			}
			page, err := f.m.List(f.ctx, sandbox.ListQuery{Limit: 2, After: after})
			if err != nil {
				t.Fatalf("List(after %q) = %v", after, err)
			}
			if len(page) > 2 {
				t.Fatalf("a page of %d sandboxes with limit 2", len(page))
			}
			if len(page) == 0 {
				break
			}
			for _, s := range page {
				if s.Labels["k"] != "v" {
					t.Errorf("sandbox %s lost its labels in a page: %v", s.ID, s.Labels)
				}
			}
			got = append(got, idsOf(page)...)
			after = page[len(page)-1].ID
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("paged IDs = %v, want %v", got, want)
		}
	})
}

// TestListPagingSurvivesDestroyedAfter checks that listing after the ID of a
// sandbox that has since been destroyed still continues from that position,
// and that a cursor past the last sandbox returns an empty list.
func TestListPagingSurvivesDestroyedAfter(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newQueryFixture(t, e)
		var ids []string
		for range 5 {
			ids = append(ids, f.seed(t, tablesTestTenant, nil, nil))
		}
		first, err := f.m.List(f.ctx, sandbox.ListQuery{Limit: 2})
		if err != nil || !reflect.DeepEqual(idsOf(first), ids[:2]) {
			t.Fatalf("first page = %v, %v", idsOf(first), err)
		}
		f.destroy(t, ids[1])

		rest, err := f.m.List(f.ctx, sandbox.ListQuery{After: ids[1]})
		if err != nil {
			t.Fatalf("List after a tombstone = %v", err)
		}
		if !reflect.DeepEqual(idsOf(rest), ids[2:]) {
			t.Errorf("the rest = %v, want %v", idsOf(rest), ids[2:])
		}
		unknown, err := f.m.List(f.ctx, sandbox.ListQuery{After: "ffffffff-ffff-4fff-8fff-ffffffffffff"})
		if err != nil || len(unknown) != 0 {
			t.Errorf("List after a later unknown ID = %v, %v, want nothing", idsOf(unknown), err)
		}
	})
}

// TestListRejectsBadPage checks that List refuses a negative limit and a
// malformed after cursor as invalid requests, and fails differently when no
// tenant is bound.
func TestListRejectsBadPage(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newQueryFixture(t, e)
		f.seed(t, tablesTestTenant, nil, nil)
		for name, q := range map[string]sandbox.ListQuery{
			"negative limit":    {Limit: -1},
			"not a UUID":        {After: "abc"},
			"upper-case UUID":   {After: "00000000-0000-4000-8000-00000000000A"},
			"UUID without dash": {After: "00000000000040008000000000000001"},
		} {
			if _, err := f.m.List(f.ctx, q); !errors.Is(err, sandbox.ErrInvalidRequest) {
				t.Errorf("List(%s) = %v, want ErrInvalidRequest", name, err)
			}
		}
		if _, err := f.m.List(t.Context(), sandbox.ListQuery{}); err == nil || errors.Is(err, sandbox.ErrInvalidRequest) {
			t.Errorf("List without a tenant = %v, want an internal error", err)
		}
	})
}
