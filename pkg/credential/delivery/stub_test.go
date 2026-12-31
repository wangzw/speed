package delivery

import (
	"errors"
	"fmt"
	"testing"

	"github.com/vislake/speed/pkg/db"
)

// placeholderDelivery builds a delivery with nothing but a dialect, so every
// seam and method is the placeholder.
func placeholderDelivery(t *testing.T) *deliverer {
	t.Helper()
	d, err := newDelivery(deps{Dialect: db.SQLite})
	if err != nil {
		t.Fatalf("newDelivery: %v", err)
	}
	return d
}

// TestNotImplementedIsInternal checks that the placeholder error is an
// internal error: it matches no sentinel of this package or of the root
// package, wrapped or not.
func TestNotImplementedIsInternal(t *testing.T) {
	wrapped := fmt.Errorf("apply: %w", errNotImplemented)
	for name, sentinel := range allSentinels() {
		if errors.Is(errNotImplemented, sentinel) {
			t.Errorf("errNotImplemented matches %s", name)
		}
		if errors.Is(wrapped, sentinel) {
			t.Errorf("a wrapped errNotImplemented matches %s", name)
		}
	}
	if !errors.Is(wrapped, errNotImplemented) {
		t.Error("a wrapped errNotImplemented no longer matches itself")
	}
}
