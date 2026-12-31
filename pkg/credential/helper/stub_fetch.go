package main

import "context"

// fetchMain is the default mode: one call for a credential. It is not implemented yet: it writes
// one line to inv.Stderr and returns exitFailure.
func fetchMain(_ context.Context, _ []string, inv invocation) int {
	complain(inv.Stderr, "credential helper: fetching a credential is not implemented\n")
	return exitFailure
}
