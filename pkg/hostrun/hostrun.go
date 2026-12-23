// Package hostrun turns a host process's exit signals into context cancellation.
package hostrun

import (
	"context"
	"os"
	"os/signal"
	"sync"
	"syscall"
)

// SignalContext returns a context derived from parent and a stop function that
// cancels the context and releases the signal registration. With no sigs it
// watches os.Interrupt and syscall.SIGTERM.
//
// The context is cancelled and the registration released by the first watched
// signal, by stop, or when parent ends. The registration is in force before
// SignalContext returns. ctx.Err is context.Canceled for a signal or stop, and
// parent's error when parent ends first. On the first signal the registration
// is released before the context is cancelled, so a later signal gets the
// operating system's default handling unless something else in the process
// still watches it. stop may be called repeatedly and concurrently.
func SignalContext(parent context.Context, sigs ...os.Signal) (context.Context, func()) {
	if len(sigs) == 0 {
		sigs = []os.Signal{os.Interrupt, syscall.SIGTERM}
	}
	ctx, cancel := context.WithCancel(parent)

	signals := make(chan os.Signal, 1)
	signal.Notify(signals, sigs...)

	var once sync.Once
	finished := make(chan struct{})
	finish := func(cancelContext bool) {
		once.Do(func() {
			signal.Stop(signals)
			if cancelContext {
				cancel()
			}
			close(finished)
		})
	}

	stop := func() { finish(true) }
	go func() {
		select {
		case <-signals:
			finish(true)
		case <-parent.Done():
			finish(false)
		case <-finished:
		}
	}()
	return ctx, stop
}
