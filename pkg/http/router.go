package http

import (
	"fmt"
	"log/slog"
	nethttp "net/http"
	pathpkg "path"
	"slices"
	"strings"
	"sync"

	"github.com/gin-gonic/gin"

	"github.com/vislake/speed/pkg/clock"
	"github.com/vislake/speed/pkg/i18n"
)

type phase int

const (
	phaseDeclared phase = iota
	phaseOpen
	phaseSealed
)

type router struct {
	mu            sync.Mutex
	phase         phase
	listeners     map[string]*listener
	endpoints     map[string]*endpoint
	listenerNames []string
	names         []string

	injected  *slog.Logger
	responder ErrorResponder
	grader    FailureGrader
	localizer i18n.Localizer
	resolver  i18n.Resolver
	// logger is where this module's own diagnostics go. Unlike injected it is never nil: with no Logger capability it is the process default.
	logger *slog.Logger
	clock  clock.Clock
}

var (
	_ Router            = (*router)(nil)
	_ Dispatcher        = (*router)(nil)
	_ ListenerAddresses = (*router)(nil)
)

func newRouter(listeners []listenerSettings, endpoints []endpointSettings) *router {
	setReleaseMode()
	r := &router{
		listeners: make(map[string]*listener, len(listeners)),
		endpoints: make(map[string]*endpoint, len(endpoints)),
	}
	for _, s := range listeners {
		r.listeners[s.name] = &listener{settings: s}
		r.listenerNames = append(r.listenerNames, s.name)
	}
	for _, s := range endpoints {
		l := r.listeners[s.listenerName]
		e := &endpoint{settings: s, gate: r, listener: l}
		r.endpoints[s.name] = e
		r.names = append(r.names, s.name)
		l.endpoints = append(l.endpoints, e)
	}
	return r
}

// Endpoint returns a declared endpoint. It is not behind the gate: a caller may look an
// endpoint up in any stage, and Accepting is readable throughout the run.
func (r *router) Endpoint(name string) (Endpoint, error) {
	e, ok := r.endpoints[name]
	if !ok {
		return nil, fmt.Errorf("%w: %q. The endpoints this assembly declares are %s. "+
			"Either register on one of them or add %q to %s.%s in the configuration",
			ErrUnknownEndpoint, name, r.declaredNames(), name, configNamespace, endpointsItem)
	}
	return e, nil
}

func (r *router) Endpoints() []string {
	return slices.Sorted(slices.Values(r.names))
}

// ListenAddr returns the address the listener named name actually bound. It reads the
// stored string under the listener's own mutex and waits on no in-flight request.
func (r *router) ListenAddr(name string) (string, error) {
	l, ok := r.listeners[name]
	if !ok {
		return "", fmt.Errorf("%w: %q. The listeners this assembly declares are %s. "+
			"Either ask for one of them or add %q under %s.%s in the configuration",
			ErrUnknownListener, name, declaredListeners(r.listenerNames), name, configNamespace, listenersItem)
	}
	return l.listenAddr(name)
}

func (r *router) declaredNames() string {
	if len(r.names) == 0 {
		return "none: the configuration declares no endpoint at all"
	}
	return quotedList(r.Endpoints())
}

func (r *router) open() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.phase = phaseOpen
}

func (r *router) seal() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.phase = phaseSealed
}

// write performs one registration behind the gate. A registration outside the open window panics rather than returning an error, for the reason the surface returns nothing at all: it is a wiring mistake at the call site, and a silently dropped registration shows up as a route nobody can reach.
func (r *router) write(endpoint, call string, record func()) {
	r.mu.Lock()
	defer r.mu.Unlock()
	switch r.phase {
	case phaseOpen:
		record()
	case phaseDeclared:
		panic(fmt.Sprintf("http: endpoint %q: %s was called before the registration gate "+
			"opened. The surface accepts writes from this module's Migrate callback until "+
			"its Start callback, a window that contains the whole Init stage. Move the call "+
			"into the module's Init callback: every instance exists by then, which is what "+
			"makes it the stage modules wire each other up in", endpoint, call))
	case phaseSealed:
		panic(fmt.Sprintf("http: endpoint %q: %s was called after the registration gate "+
			"closed. The surface accepts writes from this module's Migrate callback until "+
			"its Start callback, a window that contains the whole Init stage. The chain of "+
			"each endpoint is assembled once in Serve, so this registration would reach no "+
			"chain at all. Move the call into the module's Init callback", endpoint, call))
	}
}

type route struct {
	method   string
	path     string
	handlers []gin.HandlerFunc
}

func (r route) String() string { return r.method + " " + r.path }

type endpoint struct {
	settings endpointSettings
	gate     *router
	listener *listener

	routes []route
	layers []layer

	handler nethttp.Handler
}

var _ Endpoint = (*endpoint)(nil)

func (e *endpoint) Route(method, path string, handlers ...gin.HandlerFunc) {
	if len(handlers) == 0 {
		panic(fmt.Sprintf("http: endpoint %q: Route(%q, %q) has no handler to bind. "+
			"Pass the handler this route is served by", e.settings.name, method, path))
	}
	for i, h := range handlers {
		if h == nil {
			panic(fmt.Sprintf("http: endpoint %q: Route(%q, %q) was given a nil handler at "+
				"position %d, which gin accepts and which would crash when a request "+
				"reaches it. Pass a handler at every position", e.settings.name, method, path, i))
		}
	}
	if normal := ginPath(path); normal != path {
		panic(fmt.Sprintf("http: endpoint %q: Route(%q, %q) was given a path that is not in "+
			"the form gin keeps it in, which is %q. Context.FullPath reports that form, so a "+
			"layer comparing it with the registered path would never match this route. "+
			"Write the path as %q", e.settings.name, method, path, normal, normal))
	}
	if refused := routeRefusal(method, path, handlers); refused != nil {
		panic(fmt.Sprintf("http: endpoint %q: Route(%q, %q) was given a method or a path gin "+
			"refuses on its own: %v. The grammar is gin's, not this package's; correct it "+
			"at this call", e.settings.name, method, path, refused))
	}
	e.gate.write(e.settings.name, "Route", func() {
		e.routes = append(e.routes, route{method: method, path: path, handlers: slices.Clone(handlers)})
	})
}

func ginPath(path string) string {
	cleaned := pathpkg.Join("/", path)
	if strings.HasSuffix(path, "/") && !strings.HasSuffix(cleaned, "/") {
		cleaned += "/"
	}
	return cleaned
}

func routeRefusal(method, path string, handlers []gin.HandlerFunc) (raised any) {
	defer func() { raised = recover() }()
	gin.New().Handle(method, path, handlers...)
	return nil
}

// Use registers a middleware layer on this endpoint. The layer applies to every request
// on the endpoint, including one that matches no route; a layer that should apply to
// some routes only is passed as one of the handlers of those routes.
func (e *endpoint) Use(mw Middleware) {
	if mw.Handler == nil {
		panic(fmt.Sprintf("http: endpoint %q: Use registered middleware %q with a nil Handler, "+
			"so the layer would do nothing. Give Handler the gin handler this layer is made "+
			"of", e.settings.name, mw.Name))
	}
	if !validStage(mw.Stage) {
		panic(fmt.Sprintf("http: endpoint %q: Use registered middleware %q with Stage %d, which "+
			"is not a declared stage. A layer has to say which category it belongs to, and the "+
			"zero value is not one: write StageObserve, StageGuard, StageIdentify, StageThrottle, "+
			"StageRecord or StageAuthorize on the registration", e.settings.name, mw.Name, mw.Stage))
	}
	for j, token := range mw.Provides {
		capabilityKey(token, declarationSite(e.settings.name, mw.Name, "Provides", j))
	}
	for j, token := range mw.After {
		capabilityKey(token, declarationSite(e.settings.name, mw.Name, "After", j))
	}
	for j, token := range mw.Before {
		capabilityKey(token, declarationSite(e.settings.name, mw.Name, "Before", j))
	}
	e.gate.write(e.settings.name, "Use", func() {
		e.layers = append(e.layers, registeredLayer(mw))
	})
}

func registeredLayer(mw Middleware) layer {
	return layer{mw: mw, provides: mw.Provides}
}

func (e *endpoint) Accepting() bool { return e.listener.isAccepting() }
