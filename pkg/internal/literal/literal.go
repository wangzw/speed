// Package literal builds the log-redaction rule for a secret a module holds as a configuration value.
package literal

import "github.com/vislake/speed/pkg/log"

// Register adds a rule that masks each of values under name, and does nothing when none of them is
// a value that could be matched.
func Register(rules log.Redaction, name string, values ...string) {
	if match := Matcher(values...); match != nil {
		rules.AddPattern(name, match)
	}
}

// Matcher reports the spans of a string that hold one of values, in the forms a log line may carry them, or nil when there is nothing to match.
func Matcher(values ...string) log.Matcher {
	return log.LiteralMatcher(values...)
}
