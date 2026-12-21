package log

import (
	"net/url"
	"slices"
	"strings"
	"testing"
)

func maskedBySpans(s string, spans []Span) string {
	covered := make([]bool, len(s))
	for _, span := range spans {
		for i := span.Start; i < span.End; i++ {
			covered[i] = true
		}
	}
	var b strings.Builder
	for i := range len(s) {
		if covered[i] {
			b.WriteByte('#')
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// TestLiteralMatcherMasksEveryFormOfTheValue pins the three forms a log line may carry for one
// literal secret: the trimmed value, and its URL query and URL path escapes.
func TestLiteralMatcherMasksEveryFormOfTheValue(t *testing.T) {
	const secret = " pa ss/w+rd=1&2\n"
	trimmed := strings.TrimSpace(secret)
	match := LiteralMatcher(secret)
	if match == nil {
		t.Fatal("LiteralMatcher returned nil for a real secret")
	}

	for _, form := range []string{trimmed, url.QueryEscape(trimmed), url.PathEscape(trimmed)} {
		t.Run(form, func(t *testing.T) {
			in := "before " + form + " after"
			got := maskedBySpans(in, match(in))
			want := "before " + strings.Repeat("#", len(form)) + " after"
			if got != want {
				t.Errorf("%q is masked as %q, want %q", in, got, want)
			}
		})
	}

	t.Run("as written inside surrounding text", func(t *testing.T) {
		in := "error: " + secret + " rejected"
		got := maskedBySpans(in, match(in))
		want := "error:  " + strings.Repeat("#", len(trimmed)) + "\n rejected"
		if got != want {
			t.Errorf("%q is masked as %q, want %q", in, got, want)
		}
	})

	t.Run("the untrimmed value escaped for a query", func(t *testing.T) {
		in := "q=" + url.QueryEscape(secret)
		got := maskedBySpans(in, match(in))
		want := "q=+" + strings.Repeat("#", len(url.QueryEscape(trimmed))) + "%0A"
		if got != want {
			t.Errorf("%q is masked as %q, want %q", in, got, want)
		}
	})
}

// TestLiteralMatcherMasksSeveralValues pins that one matcher covers every value it is given.
func TestLiteralMatcherMasksSeveralValues(t *testing.T) {
	match := LiteralMatcher("first-secret", "second-secret")
	const in = "a first-secret b second-secret c"
	got := maskedBySpans(in, match(in))
	want := "a " + strings.Repeat("#", len("first-secret")) + " b " + strings.Repeat("#", len("second-secret")) + " c"
	if got != want {
		t.Errorf("%q is masked as %q, want %q", in, got, want)
	}
}

// TestLiteralMatcherReportsExactSpansForMultipleValuesAndForms pins that the reported span sequence
// keeps the first copy of each form in trimmed, query-escaped, path-escaped order and scans each
// form left to right.
func TestLiteralMatcherReportsExactSpansForMultipleValuesAndForms(t *testing.T) {
	match := LiteralMatcher("x y", "x+y")
	if match == nil {
		t.Fatal("LiteralMatcher returned nil for real values")
	}
	const in = "x+y x y x%20y x%2By x+y"
	got := match(in)
	want := []Span{
		{Start: 4, End: 7},
		{Start: 0, End: 3},
		{Start: 20, End: 23},
		{Start: 8, End: 13},
		{Start: 14, End: 19},
	}
	if !slices.Equal(got, want) {
		t.Errorf("spans are %v, want %v", got, want)
	}
}

// TestLiteralMatcherReportsByteSpansForMultibyteValues pins that spans are byte offsets and that
// overlapping occurrences of a multibyte value are all reported.
func TestLiteralMatcherReportsByteSpansForMultibyteValues(t *testing.T) {
	match := LiteralMatcher("éé")
	if match == nil {
		t.Fatal("LiteralMatcher returned nil for a real value")
	}
	got := match("ééé")
	want := []Span{{Start: 0, End: 4}, {Start: 2, End: 6}}
	if !slices.Equal(got, want) {
		t.Errorf("spans are %v, want %v", got, want)
	}
}

// TestLiteralMatcherLeavesItsValuesSliceUnchanged pins that building and applying a matcher does
// not mutate the caller's slice.
func TestLiteralMatcherLeavesItsValuesSliceUnchanged(t *testing.T) {
	values := []string{" first-secret ", "second-secret", " first-secret "}
	before := slices.Clone(values)
	match := LiteralMatcher(values...)
	if match == nil {
		t.Fatal("LiteralMatcher returned nil for real values")
	}
	_ = match("first-secret and second-secret")
	if !slices.Equal(values, before) {
		t.Errorf("values slice is %v after LiteralMatcher, want %v", values, before)
	}
}

// TestLiteralMatcherCoversOverlappingOccurrences pins that scanning advances one byte after a match
// so an occurrence starting inside another is reported too.
func TestLiteralMatcherCoversOverlappingOccurrences(t *testing.T) {
	match := LiteralMatcher("abab")
	if match == nil {
		t.Fatal("LiteralMatcher returned nil for a real value")
	}
	got := match("ababab")
	want := []Span{{Start: 0, End: 4}, {Start: 2, End: 6}}
	if !slices.Equal(got, want) {
		t.Errorf("spans are %v, want %v", got, want)
	}
	if masked := maskedBySpans("ababab", got); masked != "######" {
		t.Errorf("ababab is masked as %q, want every byte masked", masked)
	}
}

// TestLiteralMatcherMasksOnlyExactCaseSensitiveOccurrences pins that a case variant, prefix or
// suffix is not the value, and that a string with no occurrence yields no spans.
func TestLiteralMatcherMasksOnlyExactCaseSensitiveOccurrences(t *testing.T) {
	match := LiteralMatcher("s3cr3t-Value")
	if match == nil {
		t.Fatal("LiteralMatcher returned nil for a real value")
	}
	for _, in := range []string{
		"S3CR3T-VALUE",
		"s3cr3t-Valu",
		"3cr3t-Value",
		"nothing to hide here",
		"",
	} {
		if spans := match(in); len(spans) != 0 {
			t.Errorf("%q yielded spans %v, want none", in, spans)
		}
		if got := maskedBySpans(in, match(in)); got != in {
			t.Errorf("%q is masked as %q, want it unchanged", in, got)
		}
	}
}

// TestLiteralMatcherReturnsNilForNoUsableValue pins the answer for nothing to match, which
// AddPattern would reject if passed, so the caller checks for nil first.
func TestLiteralMatcherReturnsNilForNoUsableValue(t *testing.T) {
	for _, c := range []struct {
		name   string
		values []string
	}{
		{"no value", nil},
		{"an empty value", []string{""}},
		{"only whitespace", []string{" \t\n"}},
		{"several blank values", []string{"", " ", ""}},
	} {
		t.Run(c.name, func(t *testing.T) {
			if match := LiteralMatcher(c.values...); match != nil {
				t.Errorf("LiteralMatcher(%q) is a matcher, want nil", c.values)
			}
		})
	}
}

// TestLiteralMatcherSkipsAnEmptyValueBesideARealOne pins that a blank entry among others costs
// nothing and does not match the empty string everywhere.
func TestLiteralMatcherSkipsAnEmptyValueBesideARealOne(t *testing.T) {
	match := LiteralMatcher("", "real-secret")
	if match == nil {
		t.Fatal("LiteralMatcher returned nil for a value beside an empty one")
	}
	const in = "x real-secret y"
	spans := match(in)
	wantSpans := []Span{{Start: 2, End: 13}}
	if !slices.Equal(spans, wantSpans) {
		t.Errorf("spans for %q are %v, want %v", in, spans, wantSpans)
	}
	got := maskedBySpans(in, spans)
	want := "x " + strings.Repeat("#", len("real-secret")) + " y"
	if got != want {
		t.Errorf("%q is masked as %q, want %q", in, got, want)
	}
	if spans := match(""); len(spans) != 0 {
		t.Errorf("the empty string yielded spans %v, want none", spans)
	}
}

// TestLiteralMatcherDoesNotChangeTheRuleSet pins that building a matcher has no effect until the
// caller registers it through AddPattern.
func TestLiteralMatcherDoesNotChangeTheRuleSet(t *testing.T) {
	isolateRules(t)
	match := LiteralMatcher("unregistered-secret")
	if match == nil {
		t.Fatal("LiteralMatcher returned nil for a real value")
	}
	const in = "carries unregistered-secret"
	if got := RedactString(in); got != in {
		t.Errorf("RedactString(%q) returned %q before the matcher was registered", in, got)
	}
	if got := len(currentRules().patterns); got != 0 {
		t.Errorf("building a matcher registered %d patterns, want none", got)
	}
}
