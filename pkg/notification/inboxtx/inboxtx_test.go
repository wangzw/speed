package inboxtx_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/vislake/speed/pkg/notification/inboxtx"
)

// TestSentinelsAreDistinctAndCarryTheirText checks each sentinel is non-nil,
// distinct, prefixed inboxtx: and carries the contract's message.
func TestSentinelsAreDistinctAndCarryTheirText(t *testing.T) {
	cases := []struct {
		name   string
		err    error
		expect string
	}{
		{"ErrNoTransaction", inboxtx.ErrNoTransaction, "inboxtx: the session is not in a transaction"},
		{"ErrOtherDatabase", inboxtx.ErrOtherDatabase, "inboxtx: the transaction is not on the delivered database"},
		{"ErrNoOutbox", inboxtx.ErrNoOutbox, "inboxtx: an event bus is assembled without an outbox, so the created event cannot follow the commit"},
	}
	seen := map[error]string{}
	for _, c := range cases {
		if c.err == nil {
			t.Errorf("%s is nil", c.name)
			continue
		}
		if got := c.err.Error(); got != c.expect {
			t.Errorf("%s text is %q, want %q", c.name, got, c.expect)
		}
		if !strings.HasPrefix(c.err.Error(), "inboxtx:") {
			t.Errorf("%s text %q does not carry the inboxtx: prefix", c.name, c.err.Error())
		}
		if prior, twice := seen[c.err]; twice {
			t.Errorf("%s and %s are the same sentinel", c.name, prior)
		}
		seen[c.err] = c.name
	}
	if len(seen) != len(cases) {
		t.Errorf("the sentinels are not distinct: %d identities for %d names", len(seen), len(cases))
	}
}

// TestErrorsIsIdentifiesEachSentinel checks a wrapped sentinel is recognised by
// its own identity and not another's.
func TestErrorsIsIdentifiesEachSentinel(t *testing.T) {
	sentinels := []error{inboxtx.ErrNoTransaction, inboxtx.ErrOtherDatabase, inboxtx.ErrNoOutbox}
	for i, target := range sentinels {
		wrapped := fmt.Errorf("write: %w", target)
		if !errors.Is(wrapped, target) {
			t.Errorf("a wrapped %v is not recognised by errors.Is", target)
		}
		for j, other := range sentinels {
			if j != i && errors.Is(wrapped, other) {
				t.Errorf("a wrapped %v matches %v", target, other)
			}
		}
	}
}
