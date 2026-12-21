package log

import (
	"net/url"
	"slices"
	"strings"
)

// LiteralMatcher returns a Matcher reporting every occurrence of each value as an exact,
// case-sensitive byte substring in the forms a log line may carry it: the strings.TrimSpace'd
// value, its url.QueryEscape form, and its url.PathEscape form. Blank values are skipped, nil means
// no usable form remains, and the scan advances one byte after a match so overlapping occurrences
// are reported. It neither reads nor modifies the process-wide rule set; registration with
// AddPattern applies it.
func LiteralMatcher(values ...string) Matcher {
	var needles []string
	for _, value := range values {
		for _, form := range literalForms(value) {
			if !slices.Contains(needles, form) {
				needles = append(needles, form)
			}
		}
	}
	if len(needles) == 0 {
		return nil
	}
	return func(s string) []Span {
		var spans []Span
		for _, needle := range needles {
			for from := 0; from < len(s); {
				at := strings.Index(s[from:], needle)
				if at < 0 {
					break
				}
				at += from
				spans = append(spans, Span{Start: at, End: at + len(needle)})
				from = at + 1
			}
		}
		return spans
	}
}

func literalForms(value string) []string {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return nil
	}
	return []string{trimmed, url.QueryEscape(trimmed), url.PathEscape(trimmed)}
}
