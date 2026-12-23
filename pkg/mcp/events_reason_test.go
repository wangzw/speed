package mcp

import (
	"strings"
	"testing"
)

const endReasonWarnMessage = "mcp: an end reason was left out"

// TestEndReasonDataValid checks that a usable reason is encoded as the data
// member's only member and that an absent or about:blank reason sends nothing.
func TestEndReasonDataValid(t *testing.T) {
	logger, logs := subscriptionTestLogger()
	for _, tc := range []struct {
		name   string
		reason string
		want   string
	}{
		{
			name:   "short code",
			reason: "taken-over",
			want:   `{"reason":"taken-over"}`,
		},
		{
			name:   "at the limit",
			reason: strings.Repeat("a", 256),
			want:   `{"reason":"` + strings.Repeat("a", 256) + `"}`,
		},
		{
			name:   "multibyte at the limit",
			reason: strings.Repeat("é", 128),
			want:   `{"reason":"` + strings.Repeat("é", 128) + `"}`,
		},
		{
			name:   "quoted value",
			reason: `a"b`,
			want:   `{"reason":"a\"b"}`,
		},
		{
			name:   "space U+0020",
			reason: "a b",
			want:   `{"reason":"a b"}`,
		},
		{
			name:   "tilde U+007E",
			reason: "a~b",
			want:   `{"reason":"a~b"}`,
		},
		{
			name:   "no-break space U+00A0",
			reason: "a b",
			want:   "{\"reason\":\"a b\"}",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := endReasonData(logger, endReasonFromSource, tc.reason, "")
			if string(data) != tc.want {
				t.Errorf("endReasonData(%q) = %s, want %s", tc.reason, data, tc.want)
			}
		})
	}
	for _, tc := range []struct {
		name   string
		reason string
	}{
		{name: "empty", reason: ""},
		{name: "about:blank", reason: "about:blank"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := endReasonData(logger, endReasonFromSource, tc.reason, "")
			if data != nil {
				t.Errorf("endReasonData(%q) = %s, want nil", tc.reason, data)
			}
		})
	}
	if got := countSubscriptionLogs(t, logs, endReasonWarnMessage, "WARN"); got != 0 {
		t.Errorf("usable or absent reasons wrote %d warnings, want 0:\n%s", got, logs.String())
	}
}

// TestEndReasonDataLeftOut checks each reason the rules leave out: no data is
// encoded and one warning names the side and the cause without the value.
func TestEndReasonDataLeftOut(t *testing.T) {
	cases := []struct {
		name     string
		from     string
		reason   string
		explicit string
		cause    string
	}{
		{
			name:   "one byte past the limit",
			from:   endReasonFromSource,
			reason: "SECRET" + strings.Repeat("a", 251),
			cause:  "too_long",
		},
		{
			name:   "multibyte past the limit",
			from:   endReasonFromSource,
			reason: strings.Repeat("é", 129),
			cause:  "too_long",
		},
		{
			name:   "invalid UTF-8",
			from:   endReasonFromSource,
			reason: "SECRET\xff",
			cause:  "not_utf8",
		},
		{
			name:   "NUL",
			from:   endReasonFromSource,
			reason: "SECRET\x00",
			cause:  "control_character",
		},
		{
			name:   "TAB",
			from:   endReasonFromSource,
			reason: "SECRET\t",
			cause:  "control_character",
		},
		{
			name:   "LF",
			from:   endReasonFromSource,
			reason: "SECRET\n",
			cause:  "control_character",
		},
		{
			name:   "unit separator",
			from:   endReasonFromSource,
			reason: "SECRET\x1f",
			cause:  "control_character",
		},
		{
			name:   "DEL",
			from:   endReasonFromSource,
			reason: "SECRET\x7f",
			cause:  "control_character",
		},
		{
			name:   "PAD",
			from:   endReasonFromSource,
			reason: "SECRET\u0080",
			cause:  "control_character",
		},
		{
			name:   "NEL",
			from:   endReasonFromSource,
			reason: "SECRET\u0085",
			cause:  "control_character",
		},
		{
			name:   "APC",
			from:   endReasonFromSource,
			reason: "SECRET\u009f",
			cause:  "control_character",
		},
		{
			name:     "unreadable guard document",
			from:     endReasonFromGuard,
			reason:   "SECRET",
			explicit: "unreadable",
			cause:    "unreadable",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			logger, logs := subscriptionTestLogger()
			data := endReasonData(logger, tc.from, tc.reason, tc.explicit)
			if data != nil {
				t.Errorf("endReasonData(%q) = %s, want nil", tc.reason, data)
			}
			if got := countSubscriptionLogs(t, logs, endReasonWarnMessage, "WARN"); got != 1 {
				t.Fatalf("endReasonData wrote %d warnings, want 1:\n%s", got, logs.String())
			}
			warn := findSubscriptionLog(t, logs, endReasonWarnMessage, "WARN")
			if warn["from"] != tc.from {
				t.Errorf("the warning from is %v, want %s", warn["from"], tc.from)
			}
			if warn["cause"] != tc.cause {
				t.Errorf("the warning cause is %v, want %s", warn["cause"], tc.cause)
			}
			if strings.Contains(logs.String(), "SECRET") ||
				strings.Contains(logs.String(), tc.reason) {
				t.Errorf("the warning carries the reason:\n%s", logs.String())
			}
		})
	}
}
