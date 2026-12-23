// Package eventsgen exposes the event schema generator to hosts outside pkg.
package eventsgen

import (
	"encoding/json"

	"github.com/vislake/speed/pkg/internal/openapigen"
)

// Schema returns the JSON Schema an MCP event type carries as Arguments or
// Payload, generated from the structure v or a pointer to one. It returns an
// error when v is not a structure or a pointer to one, when a type reaches a
// pointer the response rules reject, or when two distinct types would share a
// $defs definition name. Named types that are inlined, such as named scalars
// and string enums, take no part in the conflict check.
func Schema(v any) (json.RawMessage, error) {
	return openapigen.EventSchema(v)
}
