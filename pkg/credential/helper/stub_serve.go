package main

import "context"

// serveMain is the "serve" mode: the SSH agent. It is not implemented yet: it writes one line to
// inv.Stderr and returns exitFailure.
func serveMain(_ context.Context, _ []string, inv invocation) int {
	complain(inv.Stderr, "credential helper: serve is not implemented\n")
	return exitFailure
}
