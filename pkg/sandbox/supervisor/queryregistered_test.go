//go:build linux

package main

import (
	"testing"

	"github.com/vislake/speed/pkg/sandbox/internal/wire"
)

// TestQuerySubcommandsAreRegistered checks that every subcommand the manager calls to query or
// drive a command has a handler registered in the program's real table.
func TestQuerySubcommandsAreRegistered(t *testing.T) {
	for _, sub := range []wire.Subcommand{
		wire.SubStatus,
		wire.SubCancel,
		wire.SubOutput,
		wire.SubDiscard,
		wire.SubInput,
		wire.SubResize,
		wire.SubReadFile,
		wire.SubWriteFile,
		wire.SubRemoveFile,
	} {
		t.Run(string(sub), func(t *testing.T) {
			if !registered(sub) {
				t.Errorf("subcommand %q has no registered handler", sub)
			}
		})
	}
}
