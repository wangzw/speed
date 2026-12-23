package http

import "errors"

// The sentinel errors this module produces. A caller tells the classes apart with
// errors.Is, and the error text carries what is needed to locate the cause and states
// the fixing action.
var (
	// ErrUnknownEndpoint reports a lookup for an endpoint name configuration never declared. The text lists the names that do exist, because that is the fixing action; there is no fallback to a default endpoint.
	ErrUnknownEndpoint = errors.New("http: endpoint name was never declared")
	// ErrUnknownListener reports an endpoint that hangs on a listener name the configuration never declared, and a ListenAddr lookup of a listener name configuration never declared. The text names the endpoint or the requested name and the listeners that do exist, because picking one of them is the fixing action.
	ErrUnknownListener = errors.New("http: listener name was never declared")
	// ErrInvalidConfig reports a value error read out of configuration: an unknown key, a
	// missing address, a malformed fd:<n> address, two listeners naming the same descriptor,
	// an fd:<n> address on a platform without inheritance, the reserved endpoint name, a
	// duration an item refuses, a claim list or one of its prefixes that is not usable.
	ErrInvalidConfig = errors.New("http: invalid configuration value")
	// ErrClaimConflict reports two endpoints on one listener claiming the same path
	// prefix, the root "/" included: the listener selects an endpoint by the longest
	// prefix a request falls under, so one prefix belongs to one endpoint.
	ErrClaimConflict = errors.New("http: two endpoints on one listener claim the same prefix")
	// ErrUnclaimedRoute reports a route the listener's dispatch would never hand to the
	// endpoint that registered it: its literal leading path falls under another endpoint's
	// claimed prefix, or under none while the endpoint claims no root.
	ErrUnclaimedRoute = errors.New("http: route lies outside its endpoint's claimed prefixes")
	// ErrRouteConflict reports a routing clash gin refuses to mount: two routes on one
	// endpoint, or a route together with the endpoint's layers beyond the number of
	// handlers one gin chain holds.
	ErrRouteConflict = errors.New("http: two routes on one endpoint conflict")
	// ErrMiddlewareCycle reports that the After and Before constraints of an endpoint's
	// middleware form a cycle, so no order satisfies them.
	ErrMiddlewareCycle = errors.New("http: middleware constraints form a cycle")
	// ErrStageConflict reports an After or Before that points across stages in the
	// direction the stage order already forbids: a layer in an earlier stage declares
	// itself after a capability a later stage stands for, or the reverse.
	ErrStageConflict = errors.New("http: middleware constraint contradicts the stage order")
	// ErrInvalidSpec reports a declared OpenAPI fragment whose shape is not usable: empty,
	// not UTF-8, not JSON, not an object at the top level, or an object without an openapi
	// field.
	ErrInvalidSpec = errors.New("http: OpenAPI fragment has an unusable shape")
	// ErrListen reports that a listener could not bind its address or take up the listening
	// socket named by an fd:<n> address.
	ErrListen = errors.New("http: listener could not bind its address")
	// ErrDrainTimeout reports that a listener's in-flight requests had not finished when
	// its configured drain timeout expired.
	ErrDrainTimeout = errors.New("http: listener did not drain within its timeout")
	// ErrDraining is the reason a context derived by DrainContext is cancelled when the
	// endpoint serving the request begins to drain. It implements Failure with status 503
	// and carries a 503 Problem, so a handler returning it, or an error wrapping it, is
	// answered 503 when the operation declares that status and 500 otherwise.
	ErrDraining error = drainingError{}
	// ErrNotAccepting reports a dispatch to a listener that is not listening: before it bound
	// its address, while it drains, after it stops, or once its accept loop has exited on
	// its own. It also reports a ListenAddr lookup of a listener that has not bound an
	// address yet (after Stop, ListenAddr returns the last bound address, unlike Dispatch).
	ErrNotAccepting = errors.New("http: the listener is not accepting requests")
)
