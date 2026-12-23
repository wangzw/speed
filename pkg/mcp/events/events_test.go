package events_test

import (
	"errors"
	"fmt"
	"testing"

	"github.com/vislake/speed/pkg/mcp/events"
)

// TestEndedWrapsErrEnded checks that Ended wraps ErrEnded directly and through
// one more wrap, and that its text follows the reason.
func TestEndedWrapsErrEnded(t *testing.T) {
	for _, tc := range []struct {
		name   string
		reason string
		want   string
	}{
		{
			name:   "with a reason",
			reason: "taken-over",
			want:   events.ErrEnded.Error() + ": taken-over",
		},
		{
			name:   "with an empty reason",
			reason: "",
			want:   events.ErrEnded.Error(),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := events.Ended(tc.reason)
			if err == nil {
				t.Fatal("Ended returned nil")
			}
			if !errors.Is(err, events.ErrEnded) {
				t.Errorf("Ended(%q) does not match ErrEnded", tc.reason)
			}
			wrapped := fmt.Errorf("the source: %w", err)
			if !errors.Is(wrapped, events.ErrEnded) {
				t.Errorf("a wrapped Ended(%q) does not match ErrEnded", tc.reason)
			}
			if got := err.Error(); got != tc.want {
				t.Errorf("Ended(%q).Error() = %q, want %q", tc.reason, got, tc.want)
			}
		})
	}
}
