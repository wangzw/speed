//go:build windows

package local

import (
	"errors"
	"testing"

	"github.com/vislake/speed/pkg/credential/delivery"
)

// TestOpenUnsupportedOnWindows checks that Open answers ErrUnsupported on a
// platform without local environments.
func TestOpenUnsupportedOnWindows(t *testing.T) {
	c := newCarrier(deps{Config: config{host: testHost}})
	if err := c.Open(t.Context(), "env", LocalSpec{Root: t.TempDir()}); !errors.Is(err, delivery.ErrUnsupported) {
		t.Errorf("Open = %v, want ErrUnsupported", err)
	}
}
