package http

import (
	"context"
	"errors"
	"log/slog"
	nethttp "net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/log"
)

// dispatcherRig is one served assembly with this module's two capabilities taken out of the
// registry.
type dispatcherRig struct {
	router     *router
	dispatcher Dispatcher
}

func startDispatcherRig(t *testing.T, claims map[string][]string, steps ...func(*core.Registry) error) *dispatcherRig {
	t.Helper()
	return startDispatcherAssembly(t, claimedConfig(claims), steps...)
}

func startDispatcherAssembly(t *testing.T, cfg moduleConfig, steps ...func(*core.Registry) error) *dispatcherRig {
	t.Helper()
	serving := make(chan struct{}, 1)
	probe := &stageProbe{
		name:     "probe.registers-dispatcher-routes",
		requires: requiresRouter(),
		onInit:   inOrder(steps...),
		onServe: func(*core.Registry) error {
			serving <- struct{}{}
			return nil
		},
	}
	a := startAssembly(t, cfg, Module(), probe.module())
	a.waitForOrEnd(t, serving, "the endpoints to be served")
	r, err := routerFrom(a.reg)
	if err != nil {
		t.Fatalf("taking this module's product out of the registry: %v", err)
	}
	d, err := core.Resolve[Dispatcher](a.reg)
	if err != nil {
		t.Fatalf("taking up the Dispatcher capability: %v", err)
	}
	return &dispatcherRig{router: r, dispatcher: d}
}

func dispatchTo(t *testing.T, d Dispatcher, from context.Context, endpoint, method, path string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(method, path, nil)
	if err := d.Dispatch(from, endpoint, rec, req); err != nil {
		t.Fatalf("Dispatch(%q, %s): %v", endpoint, path, err)
	}
	return rec
}

// TestDispatchInheritsTheEntryRecord checks both halves of the rule: a request derived from
// one the listener handed to an endpoint inherits that request's entry endpoint with
// Derived true, and a request derived from a context with no record is recorded as a fresh
// entry by selection.
func TestDispatchInheritsTheEntryRecord(t *testing.T) {
	rig := startDispatcherRig(t, map[string][]string{"api": {"/api"}, "web": {"/"}},
		routeOn("api", nethttp.MethodGet, "/api/things", reportEntry),
		routeOn("web", nethttp.MethodGet, "/*path", reportEntry),
	)

	cases := []struct {
		name     string
		from     context.Context
		endpoint string
		path     string
		want     Entry
	}{
		{
			name:     "from records its own entry",
			from:     withEntry(context.Background(), Entry{Endpoint: "api"}),
			endpoint: "api",
			path:     "/web/page",
			want:     Entry{Endpoint: "api", Derived: true},
		},
		{
			name:     "from's entry differs from the target endpoint",
			from:     withEntry(context.Background(), Entry{Endpoint: "web"}),
			endpoint: "api",
			path:     "/api/things",
			want:     Entry{Endpoint: "web", Derived: true},
		},
		{
			name:     "from carries no record",
			from:     context.Background(),
			endpoint: "api",
			path:     "/api/things",
			want:     Entry{Endpoint: "api"},
		},
		{
			name:     "from is nil",
			from:     nil,
			endpoint: "api",
			path:     "/api/things",
			want:     Entry{Endpoint: "api"},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec := dispatchTo(t, rig.dispatcher, c.from, c.endpoint, nethttp.MethodGet, c.path)
			if rec.Code != nethttp.StatusOK {
				t.Fatalf("the dispatched request was answered %d, want %d", rec.Code, nethttp.StatusOK)
			}
			if got := rec.Header().Get("X-Entry-Present"); got != "true" {
				t.Errorf("the request carried no entry record; X-Entry-Present is %q", got)
			}
			got := Entry{
				Endpoint: rec.Header().Get("X-Entry-Endpoint"),
				Derived:  rec.Header().Get("X-Entry-Derived") == "true",
			}
			if got != c.want {
				t.Errorf("the dispatched request carries %+v, want %+v", got, c.want)
			}
		})
	}
}

// TestDispatchAnswersWithTheEndpointThePathSelects checks that the endpoint named to Dispatch
// only finds the listener: the path's claim still selects the endpoint that answers, even
// when it is another endpoint on that listener.
func TestDispatchAnswersWithTheEndpointThePathSelects(t *testing.T) {
	rig := startDispatcherRig(t, map[string][]string{"api": {"/api"}, "web": {"/"}},
		routeOn("api", nethttp.MethodGet, "/api/things", reportEntry),
		routeOn("web", nethttp.MethodGet, "/*path", reportEntry),
	)

	for _, c := range []struct {
		endpoint string
		path     string
		want     string
	}{
		{endpoint: "api", path: "/web/page", want: "web"},
		{endpoint: "web", path: "/api/things", want: "api"},
	} {
		t.Run(c.endpoint+" -> "+c.want, func(t *testing.T) {
			rec := dispatchTo(t, rig.dispatcher, context.Background(), c.endpoint, nethttp.MethodGet, c.path)
			if rec.Code != nethttp.StatusOK || rec.Body.String() != c.want {
				t.Fatalf("%s %s answered %d %q, want 200 %q",
					c.endpoint, c.path, rec.Code, rec.Body.String(), c.want)
			}
		})
	}
}

// TestDispatchHandsToTheEndpointListener checks that the endpoint named to Dispatch selects the
// listener that endpoint hangs on: the second listener answers, carries its own draining signal,
// and goes on serving after the first listener is stopped.
func TestDispatchHandsToTheEndpointListener(t *testing.T) {
	reported := make(chan (<-chan struct{}), 2)
	report := func(c *gin.Context) {
		reported <- Draining(c.Request.Context())
		c.Status(nethttp.StatusNoContent)
	}
	cfg := moduleConfig{
		Listeners: map[string]listenerConfig{
			"api-listener": {Address: "127.0.0.1:0"},
			"web-listener": {Address: "127.0.0.1:0"},
		},
		Endpoints: map[string]endpointConfig{
			"api": {Listener: "api-listener", Prefixes: []string{"/api"}},
			"web": {Listener: "web-listener", Prefixes: []string{"/"}},
		},
	}
	rig := startDispatcherAssembly(t, cfg,
		routeOn("api", nethttp.MethodGet, "/api/things", report),
		routeOn("web", nethttp.MethodGet, "/*path", report),
	)
	second := rig.router.endpoints["web"].listener

	check := func() {
		t.Helper()
		rec := dispatchTo(t, rig.dispatcher, context.Background(), "web", nethttp.MethodGet, "/web/page")
		if rec.Code != nethttp.StatusNoContent {
			t.Fatalf("the dispatch to the second listener answered %d, want %d",
				rec.Code, nethttp.StatusNoContent)
		}
		got := <-reported
		if got != second.draining {
			t.Errorf("the dispatched request carries draining %v, want the second listener's %v",
				got, second.draining)
		}
		select {
		case <-got:
			t.Error("the dispatched request's draining signal was already closed")
		default:
		}
	}

	check()
	if err := rig.router.endpoints["api"].listener.stop(context.Background()); err != nil {
		t.Fatalf("stopping the first listener: %v", err)
	}
	check()
}

// mixedLoggerResponder is one instance delivering both optional capabilities, which a single
// probe module has to hand back.
type mixedLoggerResponder struct {
	stubLogger
	*recordingResponder
}

// TestDispatchCarriesTheListenerRequestContext checks that a dispatched request is built the
// way a socket request is: the injected logger and ErrorResponder are in its context, and the
// draining signal is the target listener's own.
func TestDispatchCarriesTheListenerRequestContext(t *testing.T) {
	logger, _ := newRecordingLogger()
	responder := &recordingResponder{}
	delivered := mixedLoggerResponder{stubLogger: stubLogger{logger: logger}, recordingResponder: responder}

	var got struct {
		logger    *slog.Logger
		responder ErrorResponder
		draining  <-chan struct{}
	}
	serving := make(chan struct{}, 1)
	deliver := &stageProbe{
		name:     "probe.delivers-logger-and-responder",
		provides: []core.Provision{{Token: (*log.Logger)(nil)}, {Token: (*ErrorResponder)(nil)}},
		product:  delivered,
	}
	register := &stageProbe{
		name:     "probe.registers-context-route",
		requires: requiresRouter(),
		onInit: func(reg *core.Registry) error {
			e, err := endpointFrom(reg, "api")
			if err != nil {
				return err
			}
			e.Route(nethttp.MethodGet, "/api/context", func(c *gin.Context) {
				ctx := c.Request.Context()
				got.logger = log.FromContext(ctx)
				got.responder = responderFrom(ctx)
				got.draining = Draining(ctx)
				c.Status(nethttp.StatusNoContent)
			})
			return nil
		},
		onServe: func(*core.Registry) error {
			serving <- struct{}{}
			return nil
		},
	}
	a := startAssembly(t, claimedConfig(map[string][]string{"api": {"/api"}}),
		Module(), deliver.module(), register.module())
	a.waitForOrEnd(t, serving, "the endpoints to be served")
	r, err := routerFrom(a.reg)
	if err != nil {
		t.Fatalf("taking this module's product out of the registry: %v", err)
	}
	d, err := core.Resolve[Dispatcher](a.reg)
	if err != nil {
		t.Fatalf("taking up the Dispatcher capability: %v", err)
	}

	rec := dispatchTo(t, d, context.Background(), "api", nethttp.MethodGet, "/api/context")
	if rec.Code != nethttp.StatusNoContent {
		t.Fatalf("the dispatched request was answered %d, want %d", rec.Code, nethttp.StatusNoContent)
	}
	if got.logger != logger {
		t.Errorf("the dispatched request carries logger %p, want the injected %p", got.logger, logger)
	}
	if got.responder != ErrorResponder(delivered) {
		t.Errorf("the dispatched request carries ErrorResponder %T, want the delivered one", got.responder)
	}
	if want := r.endpoints["api"].listener.draining; got.draining != want {
		t.Errorf("the dispatched request carries draining %v, want the target listener's %v",
			got.draining, want)
	}
}

// TestDispatchRefusalsLeaveTheWriterUntouched checks both refusals: the caller's writer is
// untouched, so the caller decides how to answer its own request.
func TestDispatchRefusalsLeaveTheWriterUntouched(t *testing.T) {
	rig := startDispatcherRig(t, map[string][]string{"api": {"/api"}})

	t.Run("undeclared endpoint", func(t *testing.T) {
		w := newSpyWriter()
		err := rig.dispatcher.Dispatch(context.Background(), "missing", w,
			httptest.NewRequest(nethttp.MethodGet, "/api/things", nil))
		if !errors.Is(err, ErrUnknownEndpoint) {
			t.Fatalf("Dispatch returned %v, want ErrUnknownEndpoint", err)
		}
		mustContain(t, err.Error(), `"api"`, "the endpoint the configuration does declare")
		assertWriterUntouched(t, w)
	})

	t.Run("listener not accepting", func(t *testing.T) {
		product := testProduct(t, claimedConfig(map[string][]string{"api": {"/api"}}))
		w := newSpyWriter()
		err := product.Dispatch(context.Background(), "api", w,
			httptest.NewRequest(nethttp.MethodGet, "/api/things", nil))
		if !errors.Is(err, ErrNotAccepting) {
			t.Fatalf("Dispatch on a listener that never bound returned %v, want ErrNotAccepting", err)
		}
		assertWriterUntouched(t, w)
	})
}

func assertWriterUntouched(t *testing.T, w *spyWriter) {
	t.Helper()
	if w.wroteHeader {
		t.Errorf("the refusal wrote a status %d", w.status)
	}
	if len(w.header) != 0 {
		t.Errorf("the refusal wrote headers %v", w.header)
	}
	if len(w.body) != 0 {
		t.Errorf("the refusal wrote body %q", w.body)
	}
}

// TestTheModuleDeliversItsRouterAsTheDispatcher checks that the capability comes from the same
// instance the Router does, which is what makes the dispatch reach the listeners this module
// assembled.
func TestTheModuleDeliversItsRouterAsTheDispatcher(t *testing.T) {
	rig := startDispatcherRig(t, map[string][]string{"api": {"/api"}})
	if d, ok := rig.dispatcher.(*router); !ok || d != rig.router {
		t.Errorf("the Dispatcher capability is delivered by %T, not by this module's router", rig.dispatcher)
	}
}
