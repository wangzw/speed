package eventsgen_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/vislake/speed/pkg/internal/openapigen"
	"github.com/vislake/speed/pkg/mcp/eventsgen"
)

type orderShippedPayload struct {
	OrderID string `json:"order_id" required:"true" description:"The order that shipped."`
}

// TestSchemaForwardsToEventSchema checks that Schema returns the same bytes and
// errors as openapigen.EventSchema for the same type.
func TestSchemaForwardsToEventSchema(t *testing.T) {
	want, err := openapigen.EventSchema(orderShippedPayload{})
	if err != nil {
		t.Fatalf("generating the event schema: %v", err)
	}
	got, err := eventsgen.Schema(orderShippedPayload{})
	if err != nil {
		t.Fatalf("forwarding the event schema: %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("Schema returned\n%s\nwant\n%s", got, want)
	}
	if _, err := eventsgen.Schema([]string{"not", "a structure"}); err == nil {
		t.Fatal("Schema accepted a slice, want the generator's error")
	} else if !strings.Contains(err.Error(), "structure") {
		t.Errorf("Schema's error reads %v, want it to name the structure fault", err)
	}
}
