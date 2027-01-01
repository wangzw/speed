package journal

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/audit"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/db"
	"github.com/vislake/speed/pkg/tenant"
	"github.com/vislake/speed/pkg/tenant/catalog"
)

func readHandle(t *testing.T) *gorm.DB {
	t.Helper()
	handle := sharedMemory(t)
	applyMigrations(t, handle, auditDialect)
	installTenancy(t, handle)
	return handle
}

// installTenancy installs the plugin the tenancy capability declares, taken from
// the module that declares it so that the case runs against the plugin an
// assembly installs and not a copy of it.
func installTenancy(t *testing.T, handle *gorm.DB) {
	t.Helper()
	for _, res := range catalog.Module().Resources {
		plugin, ok := res.(db.Plugin)
		if !ok {
			continue
		}
		if err := handle.Use(plugin.Plugin); err != nil {
			t.Fatalf("installing the tenancy plugin: %v", err)
		}
		return
	}
	t.Fatal("the tenancy module declares no database plugin")
}

func insertEntry(t *testing.T, handle *gorm.DB, e row) uint64 {
	t.Helper()
	if e.Source == "" {
		e.Source = string(audit.SourceSeam)
	}
	if e.Detail == "" {
		e.Detail = "{}"
	}
	if e.OccurredAt.IsZero() {
		e.OccurredAt = time.Now().UTC()
	}
	if err := handle.Create(&e).Error; err != nil {
		t.Fatalf("inserting an audit row: %v", err)
	}
	return e.ID
}

// Query reads newest first and pages by an opaque cursor.
func TestQueryReadsNewestFirstAndPagesByCursor(t *testing.T) {
	handle := readHandle(t)
	first := insertEntry(t, handle, row{Action: "a.create", Actor: "alice"})
	second := insertEntry(t, handle, row{Action: "a.update", Actor: "bob"})
	third := insertEntry(t, handle, row{Action: "a.remove", Actor: "carol"})
	journal := newTestJournal(handle, settings{})
	ctx := tenant.CrossTenant(t.Context())

	page, next, err := journal.Query(ctx, Query{Limit: 2})
	if err != nil {
		t.Fatalf("the first page failed: %v", err)
	}
	if len(page) != 2 {
		t.Fatalf("the first page holds %d rows, want 2", len(page))
	}
	if page[0].ID != third || page[1].ID != second {
		t.Errorf("the first page is %v, want the two newest rows %d then %d", []uint64{page[0].ID, page[1].ID}, third, second)
	}
	if next == "" {
		t.Fatalf("the first page carries no cursor, though a row follows it")
	}

	page, next, err = journal.Query(ctx, Query{Limit: 2, After: next})
	if err != nil {
		t.Fatalf("the second page failed: %v", err)
	}
	if len(page) != 1 || page[0].ID != first {
		t.Fatalf("the second page is %d row(s), want the one oldest row %d", len(page), first)
	}
	if next != "" {
		t.Errorf("the last page carries the cursor %q, want none", next)
	}
}

// The reader hands out a cursor it can read back, and refuses one it did not.
func TestQueryRefusesACursorItDidNotHandOut(t *testing.T) {
	handle := readHandle(t)
	insertEntry(t, handle, row{Action: "a.create"})
	journal := newTestJournal(handle, settings{})

	_, _, err := journal.Query(tenant.CrossTenant(t.Context()), Query{After: "not-a-cursor"})
	if !errors.Is(err, ErrInvalidQuery) {
		t.Fatalf("a cursor this read face never handed out gave %v, want ErrInvalidQuery", err)
	}
}

// A non-zero identifier reads exactly that row, which is how a route addresses
// one entry.
func TestQueryReadsOneRowByID(t *testing.T) {
	handle := readHandle(t)
	insertEntry(t, handle, row{Action: "a.create"})
	wanted := insertEntry(t, handle, row{Action: "a.update", Actor: "bob"})
	journal := newTestJournal(handle, settings{})
	ctx := tenant.CrossTenant(t.Context())

	page, next, err := journal.Query(ctx, Query{ID: wanted, Limit: 1})
	if err != nil {
		t.Fatalf("reading one row failed: %v", err)
	}
	if len(page) != 1 || page[0].ID != wanted {
		t.Fatalf("reading %d gave %d row(s), want the one row %d", wanted, len(page), wanted)
	}
	if next != "" {
		t.Errorf("reading one row carries the cursor %q, want none", next)
	}

	page, _, err = journal.Query(ctx, Query{ID: wanted + 1000, Limit: 1})
	if err != nil {
		t.Fatalf("reading a missing row failed: %v", err)
	}
	if len(page) != 0 {
		t.Fatalf("reading a missing row gave %d row(s), want none", len(page))
	}
}

// The time window is [Since, Until) and the action filter is a set; both are
// applied to the table, and a row outside the window or the set is left out.
func TestQueryNarrowsByTimeAndAction(t *testing.T) {
	handle := readHandle(t)
	base := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	early := insertEntry(t, handle, row{OccurredAt: base.Add(-2 * time.Hour), Action: "a.create"})
	middle := insertEntry(t, handle, row{OccurredAt: base, Action: "a.update"})
	late := insertEntry(t, handle, row{OccurredAt: base.Add(2 * time.Hour), Action: "a.create"})
	journal := newTestJournal(handle, settings{})
	ctx := tenant.CrossTenant(t.Context())

	since := base.Add(-time.Hour)
	until := base.Add(time.Hour)
	page, _, err := journal.Query(ctx, Query{Since: since, Until: until})
	if err != nil {
		t.Fatalf("the bounded read failed: %v", err)
	}
	if len(page) != 1 || page[0].ID != middle {
		t.Fatalf("the window read %d row(s), want only the row %d inside it", len(page), middle)
	}

	page, _, err = journal.Query(ctx, Query{Actions: []string{"a.create"}})
	if err != nil {
		t.Fatalf("the action-filtered read failed: %v", err)
	}
	got := map[uint64]bool{}
	for _, r := range page {
		got[r.ID] = true
	}
	if len(got) != 2 || !got[early] || !got[late] {
		t.Fatalf("the action filter read %v, want the two create rows %d and %d", got, early, late)
	}
}

// The outcome and actor filters are sets: a row outside the named set is left
// out, and each combines with the other and the action set.
func TestQueryNarrowsByOutcomeAndActor(t *testing.T) {
	handle := readHandle(t)
	okAlice := insertEntry(t, handle, row{Action: "a.create", Actor: "alice", Outcome: "ok"})
	failedAlice := insertEntry(t, handle, row{Action: "a.create", Actor: "alice", Outcome: "failed"})
	okBob := insertEntry(t, handle, row{Action: "a.update", Actor: "bob", Outcome: "ok"})
	system := insertEntry(t, handle, row{Action: "a.create", Actor: "", Outcome: "ok"})
	journal := newTestJournal(handle, settings{})
	ctx := tenant.CrossTenant(t.Context())

	ids := func(q Query) map[uint64]bool {
		t.Helper()
		page, _, err := journal.Query(ctx, q)
		if err != nil {
			t.Fatalf("query %+v failed: %v", q, err)
		}
		got := map[uint64]bool{}
		for _, r := range page {
			got[r.ID] = true
		}
		return got
	}
	same := func(got map[uint64]bool, want ...uint64) bool {
		if len(got) != len(want) {
			return false
		}
		for _, id := range want {
			if !got[id] {
				return false
			}
		}
		return true
	}

	if got := ids(Query{Outcomes: []string{"failed"}}); !same(got, failedAlice) {
		t.Errorf("the outcome filter read %v, want only the failed row %d", got, failedAlice)
	}
	if got := ids(Query{Outcomes: []string{"ok"}}); !same(got, okAlice, okBob, system) {
		t.Errorf("the outcome filter read %v, want the three ok rows", got)
	}
	if got := ids(Query{Actors: []string{"alice"}}); !same(got, okAlice, failedAlice) {
		t.Errorf("the actor filter read %v, want alice's two rows", got)
	}
	if got := ids(Query{Actors: []string{"bob", "carol"}}); !same(got, okBob) {
		t.Errorf("the actor set read %v, want only bob's row %d", got, okBob)
	}
	// An actor of the empty string is a row with no actor, so an empty item
	// selects exactly those rows; the management route refuses an empty item
	// before the read, so it is reachable through this read surface alone.
	if got := ids(Query{Actors: []string{""}}); !same(got, system) {
		t.Errorf("the actor filter read %v for an empty actor, want the row with no actor %d", got, system)
	}
	if got := ids(Query{Outcomes: []string{"failed"}, Actors: []string{"alice"}}); !same(got, failedAlice) {
		t.Errorf("the outcome and actor filters read %v, want only %d", got, failedAlice)
	}
	if got := ids(Query{Actions: []string{"a.update"}, Outcomes: []string{"ok"}, Actors: []string{"bob"}}); !same(got, okBob) {
		t.Errorf("the action, outcome and actor filters read %v, want only bob's update %d", got, okBob)
	}
	if got := ids(Query{Outcomes: []string{"panic"}, Actors: []string{"nobody"}}); len(got) != 0 {
		t.Errorf("a filter no row matches read %v, want nothing", got)
	}
}

// filterRows are the rows every engine's object and detail cases seed, under
// the names filterCases read them back by.
var filterRows = []struct {
	name, object, action string
	detail               map[string]string
}{
	{name: "account", object: "account:u1", action: "a.update"},
	{name: "account2", object: "account:u12", action: "a.create"},
	{name: "upper", object: "Account:u1", action: "a.update"},
	{name: "percent", object: `a%b:1`, action: "a.create"},
	{name: "underscore", object: `a_b:1`, action: "a.create"},
	{name: "backslash", object: `a\b:1`, action: "a.create"},
	{name: "decoy", object: `aXb:1`, action: "a.create"},
	{name: "noObject", object: "", action: "a.noop"},
	{name: "naive", object: "naïve:1", action: "a.create"},
	{
		name: "agentS1", object: "signature:1", action: "sig.made",
		detail: map[string]string{"holder_kind": "agent", "holder_id": "s1"},
	},
	{
		name: "agentS2", object: "signature:2", action: "sig.made",
		detail: map[string]string{"holder_kind": "agent", "holder_id": "s2"},
	},
	{
		name: "userS1", object: "signature:3", action: "sig.checked",
		detail: map[string]string{"holder_kind": "user", "holder_id": "s1"},
	},
	{name: "emptyValue", object: "note:1", action: "a.create", detail: map[string]string{"note": ""}},
	{
		name: "specialKeys", object: "note:2", action: "a.create",
		detail: map[string]string{"a.b": "dot", "it's": "quote", `say "x"`: "dq", "$.k": "dollar"},
	},
}

var filterCases = []struct {
	name string
	q    Query
	want []string
}{
	{"an exact object", Query{Object: "account:u1"}, []string{"account"}},
	{"a prefix", Query{ObjectPrefix: "account:u1"}, []string{"account", "account2"}},
	{"a prefix is case-sensitive", Query{ObjectPrefix: "account:"}, []string{"account", "account2"}},
	{"a prefix's percent sign is literal", Query{ObjectPrefix: "a%b"}, []string{"percent"}},
	{"a prefix's underscore is literal", Query{ObjectPrefix: "a_b"}, []string{"underscore"}},
	{"a prefix's backslash is literal", Query{ObjectPrefix: `a\b`}, []string{"backslash"}},
	{"a prefix counts characters, not bytes", Query{ObjectPrefix: "naïve:"}, []string{"naive"}},
	{"an object and a prefix both apply", Query{Object: "account:u12", ObjectPrefix: "account:u1"}, []string{"account2"}},
	{"an object outside the prefix reads nothing", Query{Object: "account:u1", ObjectPrefix: "Account:"}, nil},
	{
		"an object set reads the rows of each object",
		Query{Objects: []string{"account:u1", "signature:1"}},
		[]string{"account", "agentS1"},
	},
	{"a one-item object set reads what Object reads", Query{Objects: []string{"account:u1"}}, []string{"account"}},
	{
		"an object set skips an object with no rows",
		Query{Objects: []string{"account:u1", "absent:1"}},
		[]string{"account"},
	},
	{"an object set of absent objects reads nothing", Query{Objects: []string{"absent:1", "absent:2"}}, nil},
	{
		"an object inside the set applies beside it",
		Query{Object: "account:u1", Objects: []string{"account:u1", "signature:1"}},
		[]string{"account"},
	},
	{
		"an object outside the set reads nothing",
		Query{Object: "account:u12", Objects: []string{"account:u1", "signature:1"}},
		nil,
	},
	{"an object set is case-sensitive", Query{Objects: []string{"Account:u1"}}, []string{"upper"}},
	{
		"an object set, a prefix and an action set all apply",
		Query{
			Objects: []string{"account:u1", "account:u12", "signature:1"}, ObjectPrefix: "account:",
			Actions: []string{"a.update"},
		},
		[]string{"account"},
	},
	{"an object set's percent sign is literal", Query{Objects: []string{"a%b:1"}}, []string{"percent"}},
	{"an object set's underscore is literal", Query{Objects: []string{"a_b:1"}}, []string{"underscore"}},
	{"an object set's backslash is literal", Query{Objects: []string{`a\b:1`}}, []string{"backslash"}},
	{"an empty item selects the rows with no object", Query{Objects: []string{""}}, []string{"noObject"}},
	{
		"an empty item reads beside a named object",
		Query{Objects: []string{"", "account:u1"}},
		[]string{"account", "noObject"},
	},
	{
		"an empty object set sets no condition",
		Query{Actions: []string{"a.update"}, Objects: []string{}},
		[]string{"account", "upper"},
	},
	{
		"a nil object set sets no condition",
		Query{Actions: []string{"a.update"}, Objects: nil},
		[]string{"account", "upper"},
	},
	{"a repeated item reads a row once", Query{Objects: []string{"account:u1", "account:u1"}}, []string{"account"}},
	{"one detail pair", Query{Detail: map[string]string{"holder_id": "s1"}}, []string{"agentS1", "userS1"}},
	{
		"every detail pair must match",
		Query{Detail: map[string]string{"holder_kind": "agent", "holder_id": "s1"}},
		[]string{"agentS1"},
	},
	{"a key the detail lacks matches nothing", Query{Detail: map[string]string{"absent": ""}}, nil},
	{
		"an empty value matches a key present and empty",
		Query{Detail: map[string]string{"note": ""}},
		[]string{"emptyValue"},
	},
	{"keys are matched as themselves", Query{Detail: map[string]string{
		"a.b": "dot", "it's": "quote", `say "x"`: "dq", "$.k": "dollar",
	}}, []string{"specialKeys"}},
	{"object and detail combine with the action set", Query{
		Actions: []string{"sig.made"}, ObjectPrefix: "signature:", Detail: map[string]string{"holder_id": "s1"},
	}, []string{"agentS1"}},
	{"empty filters set no condition", Query{
		Actions: []string{"a.update"}, Object: "", ObjectPrefix: "", Detail: map[string]string{},
	}, []string{"account", "upper"}},
}

func requireObjectAndDetailFilters(t *testing.T, handle *gorm.DB) {
	t.Helper()
	names := map[uint64]string{}
	for _, r := range filterRows {
		names[insertEntry(t, handle, row{Object: r.object, Action: r.action, Detail: encodeDetail(r.detail)})] = r.name
	}
	journal := newTestJournal(handle, settings{})
	ctx := tenant.CrossTenant(t.Context())
	for _, c := range filterCases {
		t.Run(c.name, func(t *testing.T) {
			page, _, err := journal.Query(ctx, c.q)
			if err != nil {
				t.Fatalf("query %+v failed: %v", c.q, err)
			}
			got := make([]string, 0, len(page))
			for _, r := range page {
				got = append(got, names[r.ID])
			}
			slices.Sort(got)
			if want := slices.Sorted(slices.Values(c.want)); !slices.Equal(got, want) {
				t.Errorf("query %+v read %v, want %v", c.q, got, want)
			}
		})
	}
}

// The object and detail filters read the rows the shared cases name on SQLite.
func TestQueryNarrowsByObjectAndDetail(t *testing.T) {
	requireObjectAndDetailFilters(t, readHandle(t))
}

// objectsPageSequence reads every page of q at the given page size, following
// the cursors, and returns the row identifiers in the order read. It fails when
// a cursor is empty before the last page or present on it.
func objectsPageSequence(t *testing.T, journal *journal, q Query, pageSize int) []uint64 {
	t.Helper()
	ctx := tenant.CrossTenant(t.Context())
	q.Limit = pageSize
	var got []uint64
	for pages := 1; ; pages++ {
		if pages > 100 {
			t.Fatalf("the cursors never reached a last page after %d pages", pages-1)
		}
		page, next, err := journal.Query(ctx, q)
		if err != nil {
			t.Fatalf("page %d failed: %v", pages, err)
		}
		for _, r := range page {
			got = append(got, r.ID)
		}
		if next == "" {
			return got
		}
		if len(page) != pageSize {
			t.Fatalf("page %d holds %d row(s) yet carries the cursor %q, want a full page of %d", pages, len(page), next, pageSize)
		}
		q.After = next
	}
}

// requireObjectsPageAsOneSequence writes the rows of three objects interleaved,
// unequal in number, and checks that a query naming two of them reads them as
// one newest-first sequence however it is paged, with no row lost or repeated.
func requireObjectsPageAsOneSequence(t *testing.T, handle *gorm.DB) {
	t.Helper()
	var named []uint64
	for _, object := range []string{
		"sandbox:a", "sandbox:b", "sandbox:c", "sandbox:a", "sandbox:c", "sandbox:a", "sandbox:b",
		"sandbox:c", "sandbox:a", "sandbox:c", "sandbox:c", "sandbox:b", "sandbox:a",
	} {
		id := insertEntry(t, handle, row{Object: object, Action: "sandbox.used"})
		if object != "sandbox:c" {
			named = append(named, id)
		}
	}
	slices.Reverse(named)
	journal := newTestJournal(handle, settings{})
	q := Query{Objects: []string{"sandbox:a", "sandbox:b"}}

	whole := objectsPageSequence(t, journal, q, MaxPageSize)
	if !slices.Equal(whole, named) {
		t.Fatalf("one page of the two objects read %v, want every row of both, newest first: %v", whole, named)
	}
	for _, size := range []int{1, 2, 3, 4} {
		if got := objectsPageSequence(t, journal, q, size); !slices.Equal(got, whole) {
			t.Errorf("pages of %d read %v, want the sequence one page reads: %v", size, got, whole)
		}
	}

	// A row written while a reader is paging is newer than every cursor, so the
	// pages already read and the pages to read are not disturbed.
	ctx := tenant.CrossTenant(t.Context())
	first, next, err := journal.Query(ctx, Query{Objects: q.Objects, Limit: 2})
	if err != nil {
		t.Fatalf("the first page failed: %v", err)
	}
	insertEntry(t, handle, row{Object: "sandbox:a", Action: "sandbox.used"})
	insertEntry(t, handle, row{Object: "sandbox:c", Action: "sandbox.used"})
	got := []uint64{first[0].ID, first[1].ID}
	got = append(got, objectsPageSequence(t, journal, Query{Objects: q.Objects, After: next}, 2)...)
	if !slices.Equal(got, whole) {
		t.Errorf("paging across a write read %v, want the sequence before it: %v", got, whole)
	}
}

// A query naming several objects pages as one sequence on SQLite.
func TestQueryObjectsPageAsOneSequence(t *testing.T) {
	requireObjectsPageAsOneSequence(t, readHandle(t))
}

// requireObjectsLimit checks that MaxObjects objects read and one more is
// refused before the table is read.
func requireObjectsLimit(t *testing.T, handle *gorm.DB) {
	t.Helper()
	journal := newTestJournal(handle, settings{})
	ctx := tenant.CrossTenant(t.Context())
	objects := make([]string, 0, MaxObjects+1)
	for i := range MaxObjects {
		objects = append(objects, "sandbox:"+strconv.Itoa(i))
	}
	if _, _, err := journal.Query(ctx, Query{Objects: objects}); err != nil {
		t.Fatalf("%d objects failed: %v", MaxObjects, err)
	}
	objects = append(objects, "sandbox:over")
	_, _, err := journal.Query(ctx, Query{Objects: objects})
	if !errors.Is(err, ErrInvalidQuery) {
		t.Fatalf("%d objects gave %v, want ErrInvalidQuery", len(objects), err)
	}
}

// A query naming more than MaxObjects objects is refused on SQLite.
func TestQueryObjectsLimit(t *testing.T) {
	requireObjectsLimit(t, readHandle(t))
}

func requireAMaskedValueNeverMatches(t *testing.T, handle *gorm.DB) {
	t.Helper()
	journal := newTestJournal(handle, settings{})
	if err := journal.Record(t.Context(), audit.Entry{
		Action: "a.login", Object: "session:1", Detail: map[string]string{"token": "raw", "note": "kept"},
	}); err != nil {
		t.Fatalf("recording through the seam: %v", err)
	}
	ctx := tenant.CrossTenant(t.Context())
	for _, c := range []struct {
		detail map[string]string
		want   int
	}{{map[string]string{"note": "kept"}, 1}, {map[string]string{"token": "raw"}, 0}} {
		page, _, err := journal.Query(ctx, Query{Detail: c.detail})
		if err != nil {
			t.Fatalf("query on %v failed: %v", c.detail, err)
		}
		if len(page) != c.want {
			t.Errorf("query on %v read %d row(s), want %d", c.detail, len(page), c.want)
		}
	}
}

// A masked detail key holds the masked text, so its original value matches no
// row.
func TestQueryDetailNeverMatchesAMaskedValue(t *testing.T) {
	requireAMaskedValueNeverMatches(t, readHandle(t))
}

// keepsTheTenantScope records a matching and a non-matching row in each of two
// tenants and checks that every object and detail filter reads the entered
// tenant's match alone, and both tenants' matches across tenants.
func keepsTheTenantScope(t *testing.T) func(ctx context.Context, reg *core.Registry) error {
	return func(ctx context.Context, reg *core.Registry) error {
		roster, err := core.Resolve[tenant.Catalog](reg)
		if err != nil {
			t.Errorf("resolving the tenant roster: %v", err)
			return errCaseFailed
		}
		recorder, err := core.Resolve[audit.Audit](reg)
		if err != nil {
			t.Errorf("resolving the audit capability: %v", err)
			return errCaseFailed
		}
		reader, err := core.Resolve[Reader](reg)
		if err != nil {
			t.Errorf("resolving the read face: %v", err)
			return errCaseFailed
		}
		var acme context.Context
		for _, registered := range []tenant.Tenant{
			{ID: "t_acme", Name: "acme", Status: tenant.StatusActive},
			{ID: "t_globex", Name: "globex", Status: tenant.StatusActive},
		} {
			id := registered.ID
			if putErr := roster.Put(ctx, registered); putErr != nil {
				t.Errorf("registering %s: %v", id, putErr)
				return errCaseFailed
			}
			at, enterErr := roster.Enter(ctx, id)
			if enterErr != nil {
				t.Errorf("entering %s: %v", id, enterErr)
				return errCaseFailed
			}
			if id == "t_acme" {
				acme = at
			}
			for _, holder := range []string{"s1", "s2"} {
				if recordErr := recorder.Record(at, audit.Entry{
					Action: "sig.made", Object: "sandbox:" + holder, Detail: map[string]string{"holder_id": holder},
				}); recordErr != nil {
					t.Errorf("recording in %s: %v", id, recordErr)
					return errCaseFailed
				}
			}
		}
		for _, q := range []Query{
			{Object: "sandbox:s1"},
			{ObjectPrefix: "sandbox:s1"},
			{Objects: []string{"sandbox:s1"}},
			{Detail: map[string]string{"holder_id": "s1"}},
		} {
			for _, c := range []struct {
				name string
				ctx  context.Context
				want []string
			}{
				{"in t_acme", acme, []string{"t_acme"}},
				{"across tenants", tenant.CrossTenant(ctx), []string{"t_acme", "t_globex"}},
			} {
				page, _, queryErr := reader.Query(c.ctx, q)
				if queryErr != nil {
					t.Errorf("query %+v %s failed: %v", q, c.name, queryErr)
					continue
				}
				got := make([]string, 0, len(page))
				for _, r := range page {
					got = append(got, r.Tenant)
				}
				slices.Sort(got)
				if !slices.Equal(got, c.want) {
					t.Errorf("query %+v %s read the tenants %v, want %v", q, c.name, got, c.want)
				}
			}
		}
		return nil
	}
}

// The object and detail filters keep the tenant scope the context gives on
// SQLite.
func TestObjectAndDetailFiltersKeepTheTenantScope(t *testing.T) {
	assembled(t, []core.Module{catalog.Module()}, keepsTheTenantScope(t))
}

// A detail filter on an engine this read face has no detail reading for is
// refused rather than dropped.
func TestQueryRefusesADetailFilterOnAnotherEngine(t *testing.T) {
	_, err := applyDetail(sharedMemory(t), "mysql", map[string]string{"k": "v"})
	if !errors.Is(err, ErrInvalidQuery) {
		t.Fatalf("a detail filter on another engine gave %v, want ErrInvalidQuery", err)
	}
}

// A cross-tenant read reaches every tenant's rows and the rows that belong to
// no tenant, and a row written without a tenant reads back with an empty one.
func TestCrossTenantReadsEveryTenantAndNoTenant(t *testing.T) {
	handle := readHandle(t)
	alpha := insertEntry(t, handle, row{Action: "a.create", TenantID: new("alpha")})
	beta := insertEntry(t, handle, row{Action: "a.create", TenantID: new("beta")})
	none := insertEntry(t, handle, row{Action: "a.create"})
	journal := newTestJournal(handle, settings{})

	page, _, err := journal.Query(tenant.CrossTenant(t.Context()), Query{})
	if err != nil {
		t.Fatalf("the cross-tenant read failed: %v", err)
	}
	tenants := map[uint64]string{}
	for _, r := range page {
		tenants[r.ID] = r.Tenant
	}
	if len(tenants) != 3 {
		t.Fatalf("the cross-tenant read reached %d rows, want all three", len(tenants))
	}
	if tenants[alpha] != "alpha" || tenants[beta] != "beta" {
		t.Errorf("the named tenants read back as %q and %q, want alpha and beta", tenants[alpha], tenants[beta])
	}
	if tenants[none] != "" {
		t.Errorf("a row with no tenant read back as %q, want the empty string", tenants[none])
	}
}

// A read whose context neither carries a tenant nor crosses is refused by
// the tenancy capability.
func TestQueryWithoutATenantIsRefused(t *testing.T) {
	handle := readHandle(t)
	insertEntry(t, handle, row{Action: "a.create", TenantID: new("alpha")})
	journal := newTestJournal(handle, settings{})

	_, _, err := journal.Query(t.Context(), Query{})
	if !errors.Is(err, tenant.ErrNoTenantInContext) {
		t.Fatalf("a read with no tenant in its context gave %v, want the tenancy capability's refusal", err)
	}
}

// The page size takes the default when it is not asked for and is capped at the
// maximum when it is asked for too large.
func TestQueryPageLimitDefaultsAndCaps(t *testing.T) {
	t.Run("default", func(t *testing.T) {
		handle := readHandle(t)
		for i := 0; i <= DefaultPageSize; i++ {
			insertEntry(t, handle, row{Action: "a.create"})
		}
		journal := newTestJournal(handle, settings{})

		page, next, err := journal.Query(tenant.CrossTenant(t.Context()), Query{})
		if err != nil {
			t.Fatalf("the default read failed: %v", err)
		}
		if len(page) != DefaultPageSize {
			t.Fatalf("a query that asked for no page size read %d rows, want the default %d", len(page), DefaultPageSize)
		}
		if next == "" {
			t.Errorf("the page holds a full default page and more rows follow it, but carries no cursor")
		}
	})

	t.Run("cap", func(t *testing.T) {
		handle := readHandle(t)
		for i := 0; i <= MaxPageSize; i++ {
			insertEntry(t, handle, row{Action: "a.create"})
		}
		journal := newTestJournal(handle, settings{})

		page, next, err := journal.Query(tenant.CrossTenant(t.Context()), Query{Limit: MaxPageSize + 100})
		if err != nil {
			t.Fatalf("the capped read failed: %v", err)
		}
		if len(page) != MaxPageSize {
			t.Fatalf("a query that asked for more than the maximum read %d rows, want the maximum %d", len(page), MaxPageSize)
		}
		if next != "" && next != strconv.FormatUint(page[len(page)-1].ID, 10) {
			t.Errorf("the cursor %q is not the last row's identifier", next)
		}
	})
}
