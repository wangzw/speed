//go:build linux

package main

import (
	"testing"

	"github.com/vislake/speed/pkg/sandbox/internal/wire"
)

// TestStartSubcommandsAreRegistered checks that the run and idle subcommands have handlers
// registered in the program's real table.
func TestStartSubcommandsAreRegistered(t *testing.T) {
	for _, sub := range []wire.Subcommand{wire.SubRun, wire.SubIdle} {
		if !registered(sub) {
			t.Errorf("subcommand %q is not registered", sub)
		}
	}
}
