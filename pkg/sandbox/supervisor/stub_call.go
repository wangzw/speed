//go:build linux

package main

import (
	"context"

	"github.com/vislake/speed/pkg/sandbox/internal/wire"
)

// callMain runs the call program. args are the arguments after the program's name.
func callMain(_ context.Context, _ []string, inv invocation) int {
	complain(inv.Stderr, "call: no request server in this build\n")
	return int(wire.CallCodeNoServer)
}
