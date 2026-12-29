//go:build linux

// Command supervisor is the program a sandbox runs inside its container to start, feed, observe
// and cancel commands. The manager calls it once per operation, as
// "<path> <version> <subcommand> [<command ID>]", and the idle process as "<path> idle".
package main

import (
	"context"
	"os"

	"github.com/vislake/speed/pkg/sandbox/internal/wire"
)

func main() {
	os.Exit(dispatch(context.Background(), os.Args[1:], invocation{
		Root:   wire.RecordDir,
		Stdin:  os.Stdin,
		Stdout: os.Stdout,
		Stderr: os.Stderr,
	}))
}
