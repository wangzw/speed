package manager

import (
	"cmp"
	"context"
	"encoding/base64"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/tenant"
)

// sequenceCaseKind is the holder kind the cases page through.
const sequenceCaseKind = "agent"

// sequenceCaseRow is one holder row a case seeds.
type sequenceCaseRow struct {
	tenant   string
	kind     string
	id       string
	sequence int64
}

// sequenceCaseRows are seeded out of order: an ID that sorts first within its
// tenant belongs to a tenant that sorts later, and each tenant also holds a
// holder of another kind.
var sequenceCaseRows = []sequenceCaseRow{
	{"t-b", sequenceCaseKind, "h2", 7},
	{"t-a", sequenceCaseKind, "h3", 1},
	{"t-c", sequenceCaseKind, "h1", 4},
	{"t-b", "job", "h0", 9},
	{"t-a", sequenceCaseKind, "h1", 2},
	{"t-b", sequenceCaseKind, "h1", 5},
	{"t-a", "job", "h2", 8},
	{"t-c", sequenceCaseKind, "h4", 3},
	{"t-a", sequenceCaseKind, "h2", 6},
}

// newSequenceCaseManager builds a test manager and seeds sequenceCaseRows.
func newSequenceCaseManager(t *testing.T, e engine) *testManager {
	t.Helper()
	tm := newTestManager(t, e)
	for _, r := range sequenceCaseRows {
		useSeedHolder(t, tm, r.tenant, credential.Holder{Kind: r.kind, ID: r.id}, r.sequence)
	}
	return tm
}

// sequenceCaseWant is what Sequences answers for kind over the tenants in
// scope, every tenant when scope is empty, ordered by tenant and then ID.
func sequenceCaseWant(kind string, scope ...string) []credential.HolderSequence {
	var want []credential.HolderSequence
	for _, r := range sequenceCaseRows {
		if r.kind == kind && (len(scope) == 0 || slices.Contains(scope, r.tenant)) {
			want = append(want, credential.HolderSequence{
				Tenant: r.tenant, Holder: credential.Holder{Kind: r.kind, ID: r.id}, Sequence: r.sequence,
			})
		}
	}
	slices.SortFunc(want, func(a, b credential.HolderSequence) int {
		return cmp.Or(strings.Compare(a.Tenant, b.Tenant), strings.Compare(a.Holder.ID, b.Holder.ID))
	})
	return want
}

// sequenceCasePages reads every page of kind with limit from the start, and
// returns the rows in the order read with the cursor of the last page. It
// stops at the first empty page, which must hand back the cursor it was given.
func sequenceCasePages(t *testing.T, tm *testManager, ctx context.Context, kind string, limit int,
) []credential.HolderSequence {
	t.Helper()
	var all []credential.HolderSequence
	var after credential.Cursor
	for range len(sequenceCaseRows) + 2 {
		page, next, err := tm.m.Sequences(ctx, kind, after, limit)
		if err != nil {
			t.Fatalf("Sequences(%q, after %q, limit %d) = %v", kind, after, limit, err)
		}
		if len(page) > limit {
			t.Fatalf("Sequences(limit %d) answered %d rows", limit, len(page))
		}
		if len(page) == 0 {
			if next != after {
				t.Fatalf("an empty page answered cursor %q, want the cursor it was given %q", next, after)
			}
			return all
		}
		if next == after {
			t.Fatalf("a page of %d rows answered the cursor it was given", len(page))
		}
		all = append(all, page...)
		after = next
	}
	t.Fatalf("Sequences(limit %d) did not reach an empty page", limit)
	return nil
}

// TestSequencesPagesWithoutGapOrRepeat checks that paging across tenants with
// every page size reads each holder of the kind exactly once, in order.
func TestSequencesPagesWithoutGapOrRepeat(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm := newSequenceCaseManager(t, e)
		ctx := tenant.CrossTenant(t.Context())
		want := sequenceCaseWant(sequenceCaseKind)
		for limit := 1; limit <= len(want)+1; limit++ {
			if got := sequenceCasePages(t, tm, ctx, sequenceCaseKind, limit); !reflect.DeepEqual(got, want) {
				t.Errorf("pages of %d = %+v, want %+v", limit, got, want)
			}
		}
	})
}

// TestSequencesOrdersByTenantThenID checks that one page holds the holders in
// the order of tenant and then ID, whatever order they were written in.
func TestSequencesOrdersByTenantThenID(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm := newSequenceCaseManager(t, e)
		want := sequenceCaseWant(sequenceCaseKind)
		got, _, err := tm.m.Sequences(tenant.CrossTenant(t.Context()), sequenceCaseKind, "", len(sequenceCaseRows))
		if err != nil {
			t.Fatalf("Sequences = %v", err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("Sequences = %+v, want %+v", got, want)
		}
	})
}

// TestSequencesFiltersKind checks that only the holders of the kind asked for
// are answered, and none for a kind no holder has.
func TestSequencesFiltersKind(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm := newSequenceCaseManager(t, e)
		ctx := tenant.CrossTenant(t.Context())
		if got, want := sequenceCasePages(t, tm, ctx, "job", 1), sequenceCaseWant("job"); !reflect.DeepEqual(got, want) {
			t.Errorf("holders of kind job = %+v, want %+v", got, want)
		}
		if got := sequenceCasePages(t, tm, ctx, "none", 3); len(got) != 0 {
			t.Errorf("holders of a kind nobody has = %+v, want none", got)
		}
	})
}

// TestSequencesScope checks that a cross-tenant context pages through every
// tenant, a context in a tenant through that tenant alone, and that a context
// that is neither answers ErrNotFound.
func TestSequencesScope(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm := newSequenceCaseManager(t, e)
		cross := tenant.CrossTenant(t.Context())
		if got, want := sequenceCasePages(t, tm, cross, sequenceCaseKind, 2), sequenceCaseWant(sequenceCaseKind); !reflect.DeepEqual(got, want) {
			t.Errorf("cross-tenant pages = %+v, want %+v", got, want)
		}
		for _, id := range []string{"t-a", "t-b", "t-d"} {
			ctx := tm.enter(t, id)
			if got, want := sequenceCasePages(t, tm, ctx, sequenceCaseKind, 2), sequenceCaseWant(sequenceCaseKind, id); !reflect.DeepEqual(got, want) {
				t.Errorf("pages in tenant %s = %+v, want %+v", id, got, want)
			}
		}
		page, next, err := tm.m.Sequences(t.Context(), sequenceCaseKind, "", 2)
		if !errors.Is(err, credential.ErrNotFound) || page != nil || next != "" {
			t.Errorf("Sequences without a tenant = %+v, %q, %v; want ErrNotFound", page, next, err)
		}
	})
}

// TestSequencesRejectsBadLimitAndCursor checks that a limit that is not
// positive and a cursor Sequences did not write answer ErrInvalidUse.
func TestSequencesRejectsBadLimitAndCursor(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm := newSequenceCaseManager(t, e)
		ctx := tenant.CrossTenant(t.Context())
		for _, limit := range []int{0, -1} {
			if _, _, err := tm.m.Sequences(ctx, sequenceCaseKind, "", limit); !errors.Is(err, credential.ErrInvalidUse) {
				t.Errorf("Sequences(limit %d) = %v, want ErrInvalidUse", limit, err)
			}
		}
		encode := func(s string) credential.Cursor {
			return credential.Cursor(base64.RawURLEncoding.EncodeToString([]byte(s)))
		}
		cursors := map[string]credential.Cursor{
			"not base64":     "!!!",
			"not json":       encode("ta/h1"),
			"one element":    encode(`["t-a"]`),
			"three elements": encode(`["t-a","h1","x"]`),
			"no tenant":      encode(`["","h1"]`),
			"not strings":    encode(`[1,2]`),
		}
		for name, c := range cursors {
			if _, _, err := tm.m.Sequences(ctx, sequenceCaseKind, c, 2); !errors.Is(err, credential.ErrInvalidUse) {
				t.Errorf("Sequences(cursor %s) = %v, want ErrInvalidUse", name, err)
			}
		}
	})
}

// TestSequencesEmptyPageKeepsCursor checks that the page after the last one is
// empty and hands back the cursor it was given, and that an empty first page
// hands back the empty cursor.
func TestSequencesEmptyPageKeepsCursor(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm := newSequenceCaseManager(t, e)
		ctx := tenant.CrossTenant(t.Context())
		want := sequenceCaseWant(sequenceCaseKind)
		page, last, err := tm.m.Sequences(ctx, sequenceCaseKind, "", len(want))
		if err != nil || len(page) != len(want) {
			t.Fatalf("Sequences = %d rows, %v; want %d rows", len(page), err, len(want))
		}
		for range 2 {
			after, next, afterErr := tm.m.Sequences(ctx, sequenceCaseKind, last, 3)
			if afterErr != nil || len(after) != 0 || next != last {
				t.Errorf("Sequences after the last page = %+v, %q, %v; want no rows and cursor %q", after, next, afterErr, last)
			}
		}
		none, next, err := tm.m.Sequences(ctx, "none", "", 3)
		if err != nil || len(none) != 0 || next != "" {
			t.Errorf("Sequences of a kind nobody has = %+v, %q, %v; want no rows and the empty cursor", none, next, err)
		}
	})
}
