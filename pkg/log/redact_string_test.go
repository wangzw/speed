package log

import (
	"net/url"
	"strings"
	"testing"
)

// TestRedactStringMasksEveryMatchedSpanAndKeepsTheRest pins that the helper applies the value-shape
// rules to a plain string the way record redaction does to an attribute value.
func TestRedactStringMasksEveryMatchedSpanAndKeepsTheRest(t *testing.T) {
	isolateRules(t)
	processRedaction.AddPattern("live-key", prefixMatcher("sk-live-"))

	got := RedactString("head sk-live-one middle sk-live-two tail")
	want := "head " + MaskedText + " middle " + MaskedText + " tail"
	if got != want {
		t.Errorf("RedactString returned %q, want %q", got, want)
	}
}

// TestRedactStringMergesOverlappingAndTouchingSpans pins that two rules or two spans covering a
// continuous region leave one mask rather than one mask per span.
func TestRedactStringMergesOverlappingAndTouchingSpans(t *testing.T) {
	isolateRules(t)
	processRedaction.AddPattern("left", func(string) []Span { return []Span{{Start: 5, End: 12}} })
	processRedaction.AddPattern("right", func(string) []Span { return []Span{{Start: 9, End: 19}} })
	processRedaction.AddPattern("touching", func(string) []Span { return []Span{{Start: 19, End: 20}} })

	const in = "head sensitive-part tail"
	got := RedactString(in)
	want := "head " + MaskedText + "tail"
	if got != want {
		t.Errorf("RedactString(%q) returned %q, want %q", in, got, want)
	}
}

// TestRedactStringMergesAContainedSpanIntoTheOuterOne pins that overlapping spans with one contained
// in the other mask only their union.
func TestRedactStringMergesAContainedSpanIntoTheOuterOne(t *testing.T) {
	isolateRules(t)
	processRedaction.AddPattern("outer", func(string) []Span { return []Span{{Start: 5, End: 19}} })
	processRedaction.AddPattern("inner", func(string) []Span { return []Span{{Start: 12, End: 15}} })

	const in = "head sensitive-part tail"
	got := RedactString(in)
	want := "head " + MaskedText + " tail"
	if got != want {
		t.Errorf("RedactString(%q) returned %q, want %q", in, got, want)
	}
}

// TestRedactStringIgnoresMalformedSpans pins that a bad span reported by a matcher is skipped rather
// than altering the string or panicking.
func TestRedactStringIgnoresMalformedSpans(t *testing.T) {
	isolateRules(t)
	const value = "0123456789"
	processRedaction.AddPattern("malformed", func(string) []Span {
		return []Span{
			{Start: -3, End: 4},
			{Start: 2, End: len(value) + 5},
			{Start: 6, End: 6},
			{Start: 8, End: 3},
		}
	})

	if got := RedactString(value); got != value {
		t.Errorf("RedactString(%q) returned %q for malformed spans only", value, got)
	}
}

// TestRedactStringIgnoresMalformedSpansFromAMatcherThatAlsoReportsValidOnes pins that invalid spans
// are dropped without suppressing a valid span from the same matcher.
func TestRedactStringIgnoresMalformedSpansFromAMatcherThatAlsoReportsValidOnes(t *testing.T) {
	isolateRules(t)
	const value = "0123456789"
	processRedaction.AddPattern("mixed", func(string) []Span {
		return []Span{
			{Start: -3, End: 4},
			{Start: 2, End: 4},
			{Start: 5, End: len(value) + 5},
			{Start: 6, End: 6},
			{Start: 8, End: 3},
			{Start: 7, End: 9},
		}
	})

	got := RedactString(value)
	want := "01" + MaskedText + "456" + MaskedText + "9"
	if got != want {
		t.Errorf("RedactString(%q) returned %q, want %q", value, got, want)
	}
}

// TestRedactStringLeavesUnmatchedTextAlone pins the cases where the helper returns its argument
// unchanged: no rule, no span, and the empty string.
func TestRedactStringLeavesUnmatchedTextAlone(t *testing.T) {
	t.Run("no registered pattern", func(t *testing.T) {
		isolateRules(t)
		if got := RedactString("plain text"); got != "plain text" {
			t.Errorf("RedactString returned %q with no rule registered", got)
		}
	})

	t.Run("no match", func(t *testing.T) {
		isolateRules(t)
		processRedaction.AddPattern("live-key", prefixMatcher("sk-live-"))
		if got := RedactString("nothing sensitive here"); got != "nothing sensitive here" {
			t.Errorf("RedactString returned %q, want the input unchanged", got)
		}
	})

	t.Run("empty string", func(t *testing.T) {
		isolateRules(t)
		processRedaction.AddPattern("empty-match", func(string) []Span { return []Span{{Start: 0, End: 0}} })
		if got := RedactString(""); got != "" {
			t.Errorf("RedactString(\"\") returned %q, want the empty string", got)
		}
	})
}

// TestRedactStringIgnoresKeyNames pins that a string has no key path: a key-name rule alone changes
// nothing, and adding one does not change which spans a value-shape rule masks.
func TestRedactStringIgnoresKeyNames(t *testing.T) {
	isolateRules(t)
	processRedaction.AddKeys("password")
	const in = "password=secret"

	if got := RedactString(in); got != in {
		t.Errorf("RedactString(%q) returned %q with only a key-name rule", in, got)
	}

	processRedaction.AddPattern("live-key", func(string) []Span { return []Span{{Start: 9, End: 15}} })
	want := "password=" + MaskedText
	if got := RedactString(in); got != want {
		t.Errorf("RedactString(%q) with a key name and a span rule returned %q, want %q", in, got, want)
	}
}

// TestRedactStringSeesRulesRegisteredAfterAnEarlierCall pins the append-only snapshot: a rule
// registered after one call applies to later calls while the earlier rule still applies.
func TestRedactStringSeesRulesRegisteredAfterAnEarlierCall(t *testing.T) {
	isolateRules(t)
	processRedaction.AddPattern("first", prefixMatcher("sk-first-"))

	const in = "a sk-first-one b sk-second-two c"
	wantEarlier := "a " + MaskedText + " b sk-second-two c"
	if got := RedactString(in); got != wantEarlier {
		t.Errorf("RedactString before the second rule returned %q, want %q", got, wantEarlier)
	}

	processRedaction.AddPattern("second", prefixMatcher("sk-second-"))
	wantLater := "a " + MaskedText + " b " + MaskedText + " c"
	if got := RedactString(in); got != wantLater {
		t.Errorf("RedactString after the second rule returned %q, want %q", got, wantLater)
	}
}

// TestRedactStringAppliesARegisteredLiteralMatcher pins the intended use of LiteralMatcher: once
// registered through AddPattern, RedactString masks the escaped form the matcher reports.
func TestRedactStringAppliesARegisteredLiteralMatcher(t *testing.T) {
	isolateRules(t)
	const secret = "pa ss/w+rd=1&2"
	match := LiteralMatcher(secret)
	if match == nil {
		t.Fatal("LiteralMatcher returned nil for a real secret")
	}
	processRedaction.AddPattern("literal", match)

	escaped := url.QueryEscape(secret)
	in := "GET https://api.example/?secret=" + escaped + " failed"
	got := RedactString(in)
	want := "GET https://api.example/?secret=" + MaskedText + " failed"
	if got != want {
		t.Errorf("RedactString(%q) returned %q, want %q", in, got, want)
	}
	if strings.Contains(got, escaped) {
		t.Errorf("RedactString(%q) still carries the escaped secret", in)
	}
}
