package manager

import (
	"errors"
	"fmt"
	"testing"
)

func TestNotImplementedIsInternal(t *testing.T) {
	for _, s := range sentinelOutcomes {
		if errors.Is(errNotImplemented, s.err) {
			t.Errorf("errNotImplemented matches %s", s.name)
		}
	}
	if got := outcomeOf(errNotImplemented); got != outcomeInternal {
		t.Errorf("outcomeOf(errNotImplemented) = %q, want %q", got, outcomeInternal)
	}
	if got := outcomeOf(fmt.Errorf("create: %w", errNotImplemented)); got != outcomeInternal {
		t.Errorf("outcomeOf(wrapped errNotImplemented) = %q, want %q", got, outcomeInternal)
	}
}
