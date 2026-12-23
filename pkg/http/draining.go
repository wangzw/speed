package http

import (
	"context"
	nethttp "net/http"
)

// Draining returns a channel that is closed once the endpoint serving the request ctx
// belongs to has stopped accepting and begun to drain. A context not derived from a
// request returns nil, a channel that never becomes ready.
func Draining(ctx context.Context) <-chan struct{} {
	ch, _ := ctx.Value(drainingKey{}).(<-chan struct{})
	return ch
}

// DrainContext returns a context derived from ctx that is cancelled with ErrDraining as
// its cause once the endpoint serving the request ctx belongs to begins to drain. The
// returned context is already cancelled when the drain began before the call. A ctx that
// carries no draining signal yields a context that ends only with ctx or the returned
// CancelFunc. When ctx ends first, context.Cause of the returned context is ctx's own
// cause. No goroutine outlives the end of ctx or the call to the CancelFunc, which the
// caller still calls.
func DrainContext(ctx context.Context) (context.Context, context.CancelFunc) {
	derived, cancel, _ := drainContext(ctx)
	return derived, cancel
}

func drainContext(ctx context.Context) (context.Context, context.CancelFunc, <-chan struct{}) {
	derived, cancelCause := context.WithCancelCause(ctx)
	cancel := func() { cancelCause(context.Canceled) }
	done := make(chan struct{})
	draining := Draining(ctx)
	if draining == nil {
		close(done)
		return derived, cancel, done
	}
	select {
	case <-draining:
		cancelCause(ErrDraining)
		close(done)
		return derived, cancel, done
	default:
	}
	go func() {
		defer close(done)
		select {
		case <-draining:
			cancelCause(ErrDraining)
		case <-derived.Done():
		}
	}()
	return derived, cancel, done
}

type drainingError struct{}

func (drainingError) Error() string { return "http: the endpoint began to drain" }

func (drainingError) StatusCode() int { return nethttp.StatusServiceUnavailable }

func (drainingError) Problem() Problem {
	return Problem{Status: nethttp.StatusServiceUnavailable, Cause: ErrDraining}
}

type drainingKey struct{}

func withDraining(ctx context.Context, ch <-chan struct{}) context.Context {
	return context.WithValue(ctx, drainingKey{}, ch)
}
