//go:build linux

// Command supervisor is the program a sandbox runs inside its container to start, feed, observe
// and cancel commands. The manager calls it once per operation, as
// "<path> <version> <subcommand> [<command ID>]", and the idle process as "<path> idle". A process
// in the sandbox runs it under the name call, as "call <service>", to send a request out.
package main

import (
	"context"
	"os"
	"path/filepath"

	"github.com/vislake/speed/pkg/sandbox/internal/wire"
)

// entryFunc is a program entry that takes the arguments after the program's name.
type entryFunc func(ctx context.Context, args []string, inv invocation) int

// entryPoints are the two things the program can run as. The program's name picks one.
type entryPoints struct {
	// call runs when the program is named after wire.CallPath.
	call entryFunc
	// dispatch runs for every other name.
	dispatch entryFunc
}

// run starts call when the last element of argv[0] is that of wire.CallPath and dispatch
// otherwise, with the arguments after argv[0] in both cases. An empty argv runs dispatch.
func (e entryPoints) run(ctx context.Context, argv []string, inv invocation) int {
	if len(argv) == 0 {
		return e.dispatch(ctx, nil, inv)
	}
	if filepath.Base(argv[0]) == filepath.Base(wire.CallPath) {
		return e.call(ctx, argv[1:], inv)
	}
	return e.dispatch(ctx, argv[1:], inv)
}

func main() {
	entries := entryPoints{call: callMain, dispatch: dispatch}
	os.Exit(entries.run(context.Background(), os.Args, invocation{
		Root:   wire.RecordDir,
		Stdin:  os.Stdin,
		Stdout: os.Stdout,
		Stderr: os.Stderr,
	}))
}
