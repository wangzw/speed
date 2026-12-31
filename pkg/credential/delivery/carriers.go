package delivery

import (
	"fmt"
	"slices"
	"strings"
)

// carrierTable is the carriers keyed by kind. Its zero value is an empty
// table.
type carrierTable struct {
	byKind map[string]Carrier
	sorted []Carrier
}

var _ carriers = carrierTable{}

// newCarrierTable keys the declared carriers by Kind. A carrier with an empty
// kind, or two with the same kind, is an error that names the kind.
func newCarrierTable(declared []Carrier) (carriers, error) {
	t := carrierTable{byKind: make(map[string]Carrier, len(declared))}
	for _, c := range declared {
		kind := c.Kind()
		if kind == "" {
			return nil, fmt.Errorf("credential.delivery: carrier %T has the empty kind %q", c, kind)
		}
		if _, dup := t.byKind[kind]; dup {
			return nil, fmt.Errorf("credential.delivery: more than one carrier has the kind %q", kind)
		}
		t.byKind[kind] = c
		t.sorted = append(t.sorted, c)
	}
	slices.SortFunc(t.sorted, func(a, b Carrier) int { return strings.Compare(a.Kind(), b.Kind()) })
	return t, nil
}

func (t carrierTable) carrier(kind string) (Carrier, bool) {
	c, ok := t.byKind[kind]
	return c, ok
}

func (t carrierTable) list() []Carrier { return slices.Clone(t.sorted) }
