package log

import (
	"fmt"
	"slices"
	"testing"
)

// TestRedactWithMasksEveryMatcherSpanAndKeepsTheRest checks that RedactWith masks the spans of each
// given matcher and leaves the text between them.
func TestRedactWithMasksEveryMatcherSpanAndKeepsTheRest(t *testing.T) {
	const in = "head sk-live-one and other-two tail"
	got := RedactWith(in, prefixMatcher("sk-live-"), prefixMatcher("other-"))
	want := "head " + MaskedText + " and " + MaskedText + " tail"
	if got != want {
		t.Errorf("RedactWith(%q) returned %q, want %q", in, got, want)
	}
}

// TestRedactWithMergesOverlappingTouchingAndContainedSpans checks that overlapping, touching and
// contained spans leave one MaskedText, whether they come from one matcher or two.
func TestRedactWithMergesOverlappingTouchingAndContainedSpans(t *testing.T) {
	const value = "0123456789"
	want := "0" + MaskedText + "789"
	cases := []struct {
		name     string
		matchers []Matcher
	}{
		{
			name:     "overlapping within one matcher",
			matchers: []Matcher{fixedSpansMatcher(Span{Start: 1, End: 4}, Span{Start: 3, End: 7})},
		},
		{
			name: "overlapping across matchers",
			matchers: []Matcher{
				fixedSpansMatcher(Span{Start: 1, End: 4}),
				fixedSpansMatcher(Span{Start: 3, End: 7}),
			},
		},
		{
			name:     "touching",
			matchers: []Matcher{fixedSpansMatcher(Span{Start: 1, End: 4}, Span{Start: 4, End: 7})},
		},
		{
			name:     "contained",
			matchers: []Matcher{fixedSpansMatcher(Span{Start: 1, End: 7}, Span{Start: 3, End: 5})},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := RedactWith(value, c.matchers...); got != want {
				t.Errorf("RedactWith(%q) returned %q, want %q", value, got, want)
			}
		})
	}
}

// TestRedactWithIgnoresInvalidSpans checks that an invalid span changes nothing and does not
// suppress valid spans reported beside it.
func TestRedactWithIgnoresInvalidSpans(t *testing.T) {
	const value = "0123456789"
	t.Run("invalid only", func(t *testing.T) {
		match := fixedSpansMatcher(
			Span{Start: -3, End: 4},
			Span{Start: 2, End: len(value) + 5},
			Span{Start: 6, End: 6},
			Span{Start: 8, End: 3},
		)
		if got := RedactWith(value, match); got != value {
			t.Errorf("RedactWith(%q) returned %q for invalid spans only", value, got)
		}
	})
	t.Run("beside valid spans", func(t *testing.T) {
		match := fixedSpansMatcher(
			Span{Start: -3, End: 4},
			Span{Start: 2, End: 4},
			Span{Start: 8, End: 3},
			Span{Start: 7, End: 9},
			Span{Start: 5, End: len(value) + 5},
			Span{Start: 6, End: 6},
		)
		want := "01" + MaskedText + "456" + MaskedText + "9"
		if got := RedactWith(value, match); got != want {
			t.Errorf("RedactWith(%q) returned %q, want %q", value, got, want)
		}
	})
}

// TestRedactWithSkipsNilMatchers checks that a nil matcher is ignored while the matchers beside it
// still apply.
func TestRedactWithSkipsNilMatchers(t *testing.T) {
	const in = "a secret b"
	got := RedactWith(in, nil, fixedSpansMatcher(Span{Start: 2, End: 8}), nil)
	want := "a " + MaskedText + " b"
	if got != want {
		t.Errorf("RedactWith(%q) returned %q, want %q", in, got, want)
	}
}

// TestRedactWithLeavesUnmatchedInputAlone checks that input with no matcher to run or no valid span
// comes back unchanged.
func TestRedactWithLeavesUnmatchedInputAlone(t *testing.T) {
	t.Run("no matcher", func(t *testing.T) {
		if got := RedactWith("plain text"); got != "plain text" {
			t.Errorf("RedactWith returned %q with no matcher", got)
		}
	})
	t.Run("all matchers nil", func(t *testing.T) {
		if got := RedactWith("plain text", nil, nil); got != "plain text" {
			t.Errorf("RedactWith returned %q with only nil matchers", got)
		}
	})
	t.Run("empty string", func(t *testing.T) {
		match := fixedSpansMatcher(Span{Start: 0, End: 1})
		if got := RedactWith("", match); got != "" {
			t.Errorf("RedactWith(\"\") returned %q, want the empty string", got)
		}
	})
	t.Run("no valid span", func(t *testing.T) {
		match := func(string) []Span { return nil }
		if got := RedactWith("plain text", match); got != "plain text" {
			t.Errorf("RedactWith returned %q when the matcher reported no span", got)
		}
	})
}

// TestRedactWithIgnoresProcessRules checks that a pattern registered in the process rule set does
// not affect RedactWith, whether or not RedactWith is given a matcher of its own.
func TestRedactWithIgnoresProcessRules(t *testing.T) {
	isolateRules(t)
	const in = "a sk-registered-one b sk-call-two c"
	processRedaction.AddPattern("registered", prefixMatcher("sk-registered-"))

	if got := RedactWith(in); got != in {
		t.Errorf("RedactWith(%q) returned %q with no matcher, want the input unchanged", in, got)
	}
	got := RedactWith(in, prefixMatcher("sk-call-"))
	want := "a sk-registered-one b " + MaskedText + " c"
	if got != want {
		t.Errorf("RedactWith(%q) returned %q, want %q", in, got, want)
	}
}

// TestRedactWithLeavesTheProcessRuleSetUnchanged checks that RedactWith neither replaces the rule
// snapshot nor changes what RedactString masks afterwards.
func TestRedactWithLeavesTheProcessRuleSetUnchanged(t *testing.T) {
	isolateRules(t)
	const in = "a sk-registered-one b sk-call-two c"
	processRedaction.AddPattern("registered", prefixMatcher("sk-registered-"))
	wantString := "a " + MaskedText + " b sk-call-two c"
	if got := RedactString(in); got != wantString {
		t.Fatalf("RedactString before RedactWith returned %q, want %q", in, got)
	}
	before := rules.Load()

	RedactWith(in, prefixMatcher("sk-call-"))

	if after := rules.Load(); after != before {
		t.Errorf("RedactWith replaced the rule set snapshot: before %p, after %p", before, after)
	}
	if got := RedactString(in); got != wantString {
		t.Errorf("RedactString after RedactWith returned %q, want %q", got, wantString)
	}
}

// TestRedactWithMatchesRedactStringForTheSameMatchers checks that RedactWith and RedactString
// produce the same text for the same matchers, pinning their shared span merge.
func TestRedactWithMatchesRedactStringForTheSameMatchers(t *testing.T) {
	cases := []struct {
		name     string
		value    string
		matchers []Matcher
	}{
		{
			name:     "single span",
			value:    "0123456789",
			matchers: []Matcher{fixedSpansMatcher(Span{Start: 3, End: 6})},
		},
		{
			name:  "separate spans from two matchers",
			value: "0123456789",
			matchers: []Matcher{
				fixedSpansMatcher(Span{Start: 1, End: 3}),
				fixedSpansMatcher(Span{Start: 5, End: 8}),
			},
		},
		{
			name:  "overlapping touching and contained",
			value: "0123456789",
			matchers: []Matcher{
				fixedSpansMatcher(Span{Start: 1, End: 4}, Span{Start: 3, End: 7}),
				fixedSpansMatcher(Span{Start: 7, End: 8}, Span{Start: 2, End: 3}, Span{Start: 5, End: 6}),
			},
		},
		{
			name:  "invalid beside valid",
			value: "0123456789",
			matchers: []Matcher{
				fixedSpansMatcher(
					Span{Start: -3, End: 4},
					Span{Start: 2, End: 5},
					Span{Start: 8, End: 3},
					Span{Start: 7, End: 20},
				),
			},
		},
		{
			name:     "no match",
			value:    "0123456789",
			matchers: []Matcher{fixedSpansMatcher()},
		},
		{
			name:     "empty value",
			value:    "",
			matchers: []Matcher{fixedSpansMatcher(Span{Start: 0, End: 1})},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			isolateRules(t)
			for i, matcher := range c.matchers {
				processRedaction.AddPattern(fmt.Sprintf("case-%d", i), matcher)
			}
			want := RedactString(c.value)
			got := RedactWith(c.value, c.matchers...)
			if got != want {
				t.Errorf("RedactWith(%q) returned %q, RedactString returned %q", c.value, got, want)
			}
		})
	}
}

// TestRedactStringAllocatesNothingWhenNoRuleMatches pins that RedactString allocates nothing on the
// logging hot path with no rule registered and with a registered rule that reports no span.
func TestRedactStringAllocatesNothingWhenNoRuleMatches(t *testing.T) {
	isolateRules(t)
	const in = "plain text that matches no rule"
	var out string
	if allocs := testing.AllocsPerRun(100, func() { out = RedactString(in) }); allocs != 0 {
		t.Errorf("RedactString with no rules allocated %v per run, want 0", allocs)
	}
	if out != in {
		t.Errorf("RedactString(%q) returned %q", in, out)
	}

	processRedaction.AddPattern("non-matching", prefixMatcher("sk-"))
	if allocs := testing.AllocsPerRun(100, func() { out = RedactString(in) }); allocs != 0 {
		t.Errorf("RedactString with a non-matching rule allocated %v per run, want 0", allocs)
	}
	if out != in {
		t.Errorf("RedactString(%q) returned %q with a non-matching rule", in, out)
	}
}

// TestRedactWithCallsMatchersInArgumentOrder checks that each non-nil matcher runs on the value in
// the order it was given.
func TestRedactWithCallsMatchersInArgumentOrder(t *testing.T) {
	const in = "value"
	var order []int
	var seen []string
	matcher := func(index int) Matcher {
		return func(value string) []Span {
			order = append(order, index)
			seen = append(seen, value)
			return nil
		}
	}

	got := RedactWith(in, matcher(0), nil, matcher(1), matcher(2))
	if got != in {
		t.Errorf("RedactWith(%q) returned %q with matchers that report nothing", in, got)
	}
	if !slices.Equal(order, []int{0, 1, 2}) {
		t.Errorf("the matchers ran in order %v, want [0 1 2]", order)
	}
	wantSeen := []string{in, in, in}
	if !slices.Equal(seen, wantSeen) {
		t.Errorf("the matchers received %q, want %q", seen, wantSeen)
	}
}

// TestRedactWithPropagatesAPanickingMatcher checks that a panic inside a matcher reaches the caller.
func TestRedactWithPropagatesAPanickingMatcher(t *testing.T) {
	defer func() {
		if got := recover(); got != "matcher panic" {
			t.Errorf("RedactWith recovered %v, want the matcher's panic to propagate", got)
		}
	}()
	RedactWith("value", func(string) []Span { panic("matcher panic") })
}

func fixedSpansMatcher(spans ...Span) Matcher {
	return func(string) []Span { return spans }
}
