package http

import (
	"context"
	nethttp "net/http"
)

// Dispatcher hands an in-process request to the listener an endpoint hangs on. It is
// delivered exclusively by this module, by the same instance as Router.
type Dispatcher interface {
	// Dispatch hands r to the listener endpoint hangs on and writes the answer to w; it
	// returns when the chain has finished. from is the context of the request the caller is
	// serving, and r inherits its entry endpoint with Derived true. An undeclared endpoint
	// is ErrUnknownEndpoint; a listener that is not accepting is ErrNotAccepting; neither
	// writes w. Dispatch is safe for concurrent use. A panic the endpoint's recovery layer
	// does not recover propagates to the caller.
	Dispatch(from context.Context, endpoint string, w nethttp.ResponseWriter, r *nethttp.Request) error
}

func (r *router) Dispatch(from context.Context, endpoint string, w nethttp.ResponseWriter, req *nethttp.Request) error {
	if _, err := r.Endpoint(endpoint); err != nil {
		return err
	}
	if from != nil {
		if entry, ok := EntryOf(from); ok {
			req = req.WithContext(withEntry(req.Context(), Entry{Endpoint: entry.Endpoint, Derived: true}))
		}
	}
	return r.endpoints[endpoint].listener.dispatch(w, req)
}
