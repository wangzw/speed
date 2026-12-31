package delivery

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

// shapeCarrier is a carrier that only has a kind.
type shapeCarrier struct {
	Carrier
	kind string
}

func (c shapeCarrier) Kind() string { return c.kind }

func kindsOf(cs []Carrier) []string {
	kinds := make([]string, len(cs))
	for i, c := range cs {
		kinds[i] = c.Kind()
	}
	return kinds
}

// TestCarrierTable checks that a carrier is found by its kind, that an unknown
// kind is not found, and that list returns every carrier ordered by kind and
// is a copy the caller may change.
func TestCarrierTable(t *testing.T) {
	local, sandbox, other := shapeCarrier{kind: "local"}, shapeCarrier{kind: "sandbox"}, shapeCarrier{kind: "other"}
	table, err := newCarrierTable([]Carrier{sandbox, local, other})
	if err != nil {
		t.Fatalf("newCarrierTable: %v", err)
	}
	for _, want := range []Carrier{local, sandbox, other} {
		got, ok := table.carrier(want.Kind())
		if !ok || got != want {
			t.Errorf("carrier(%q) = %v, %v, want %v", want.Kind(), got, ok, want)
		}
	}
	if got, ok := table.carrier("remote"); ok || got != nil {
		t.Errorf("carrier(%q) = %v, %v, want nothing", "remote", got, ok)
	}
	if got, want := kindsOf(table.list()), []string{"local", "other", "sandbox"}; !slices.Equal(got, want) {
		t.Errorf("list() kinds = %v, want %v", got, want)
	}
	listed := table.list()
	listed[0] = nil
	if got, want := kindsOf(table.list()), []string{"local", "other", "sandbox"}; !slices.Equal(got, want) {
		t.Errorf("list() after the caller changed a result = %v, want %v", got, want)
	}

	empty, err := newCarrierTable(nil)
	if err != nil {
		t.Fatalf("newCarrierTable(nil): %v", err)
	}
	if got := empty.list(); len(got) != 0 {
		t.Errorf("an empty table lists %v", kindsOf(got))
	}
	if _, ok := empty.carrier("local"); ok {
		t.Error("an empty table found a carrier")
	}
}

// TestCarrierTableRejectsEmptyKind checks that a carrier without a kind fails
// the table and the error is internal.
func TestCarrierTableRejectsEmptyKind(t *testing.T) {
	table, err := newCarrierTable([]Carrier{shapeCarrier{kind: "local"}, shapeCarrier{kind: ""}})
	if err == nil {
		t.Fatalf("newCarrierTable accepted an empty kind and built %v", table)
	}
	if !strings.Contains(err.Error(), `empty kind ""`) {
		t.Errorf("error %q does not name the empty kind", err)
	}
	for _, sentinel := range []error{ErrInvalidPlan, ErrUnsupported, ErrNotFound} {
		if errors.Is(err, sentinel) {
			t.Errorf("error %q wraps %v", err, sentinel)
		}
	}
}

// TestCarrierTableRejectsDuplicateKind checks that two carriers of the same
// kind fail the table and the error names the kind.
func TestCarrierTableRejectsDuplicateKind(t *testing.T) {
	table, err := newCarrierTable([]Carrier{
		shapeCarrier{kind: "local"}, shapeCarrier{kind: "sandbox"}, shapeCarrier{kind: "sandbox"},
	})
	if err == nil {
		t.Fatalf("newCarrierTable accepted a repeated kind and built %v", table)
	}
	if !strings.Contains(err.Error(), `"sandbox"`) {
		t.Errorf("error %q does not name the kind", err)
	}
}
