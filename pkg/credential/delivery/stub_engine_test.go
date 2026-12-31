package delivery

import (
	"testing"

	"github.com/vislake/speed/pkg/credential"
)

// TestEnginePlaceholders checks that Sync answers errNotImplemented.
func TestEnginePlaceholders(t *testing.T) {
	d := placeholderDelivery(t)
	var api Deliveries = d
	expectNotImplemented(t, "Sync", api.Sync(t.Context(), credential.Holder{Kind: "sandbox", ID: "env-1"}))
}
