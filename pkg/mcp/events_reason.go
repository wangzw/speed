package mcp

import (
	"encoding/json"
	"log/slog"
	"unicode/utf8"
)

const (
	maxEndReasonBytes = 256

	endReasonFromGuard  = "guard"
	endReasonFromSource = "source"

	endReasonLeftOutMessage = "mcp: an end reason was left out"
)

// endReasonData encodes reason as a JSON-RPC error's data member, or returns
// nil when nothing is sent. from is "guard" or "source"; a non-empty cause
// names why the guard's document could not be read and skips reason.
func endReasonData(logger *slog.Logger, from, reason, cause string) json.RawMessage {
	if cause == "" {
		cause = endReasonCause(reason)
	}
	if cause == "" {
		if reason == "" || reason == "about:blank" {
			return nil
		}
		data, err := json.Marshal(struct {
			Reason string `json:"reason"`
		}{Reason: reason})
		if err != nil {
			return nil
		}
		return data
	}
	logger.Warn(endReasonLeftOutMessage, "from", from, "cause", cause)
	return nil
}

func endReasonCause(reason string) string {
	switch {
	case reason == "" || reason == "about:blank":
		return ""
	case len(reason) > maxEndReasonBytes:
		return "too_long"
	case !utf8.ValidString(reason):
		return "not_utf8"
	case hasControlCharacter(reason):
		return "control_character"
	default:
		return ""
	}
}

func hasControlCharacter(value string) bool {
	for _, r := range value {
		if r <= 0x1f || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
			return true
		}
	}
	return false
}
