//go:build linux

package main

import (
	"context"
	"io"
)

// cancelOnStdinHangup returns a context derived from ctx that is cancelled when r reaches the end
// or fails. A subcommand calls it after reading the request's end frame, so a manager that dies
// or closes the pipe stops the work. Bytes that arrive after the end frame are not part of the
// protocol and are discarded. The goroutine reading r ends when r does; stop cancels the context
// early but cannot unblock a read in progress, which the program's exit ends. The idle process
// and the process that `run` starts do not use it: they outlive the call that started them.
func cancelOnStdinHangup(ctx context.Context, r io.Reader) (context.Context, context.CancelFunc) {
	ctx, stop := context.WithCancel(ctx)
	go func() {
		_, _ = io.Copy(io.Discard, r)
		stop()
	}()
	return ctx, stop
}
