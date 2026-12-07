package http

import (
	"context"
	"fmt"
	nethttp "net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/vislake/speed/pkg/core"
)

func reportEntry(c *gin.Context) {
	e, ok := EntryOf(c.Request.Context())
	c.Header("X-Entry-Endpoint", e.Endpoint)
	c.Header("X-Entry-Derived", fmt.Sprintf("%t", e.Derived))
	c.Header("X-Entry-Present", fmt.Sprintf("%t", ok))
	c.String(nethttp.StatusOK, e.Endpoint)
}

func entryAssembly(t *testing.T, claims map[string][]string, steps ...func(*core.Registry) error) string {
	t.Helper()
	serving := make(chan struct{}, 1)
	probe := &stageProbe{
		name:     "probe.registers-entry-routes",
		requires: requiresRouter(),
		onInit:   inOrder(steps...),
		onServe: func(*core.Registry) error {
			serving <- struct{}{}
			return nil
		},
	}
	a := startAssembly(t, claimedConfig(claims), Module(), probe.module())
	a.waitForOrEnd(t, serving, "the endpoints to be served")
	r, err := routerFrom(a.reg)
	if err != nil {
		t.Fatalf("taking this module's product out of the registry: %v", err)
	}
	addr, err := boundAddr(r, "api")
	if err != nil {
		t.Fatalf("finding the address the listener bound: %v", err)
	}
	return addr
}

// TestEntryIsRecordedAtEndpointSelection checks that a socket request reaches the
// endpoint its claim selects with Entry{selected endpoint, false}, even when another
// endpoint on the listener also matches the path.
func TestEntryIsRecordedAtEndpointSelection(t *testing.T) {
	addr := entryAssembly(t, map[string][]string{"api": {"/api"}, "web": {"/"}},
		routeOn("api", nethttp.MethodGet, "/api/things", reportEntry),
		routeOn("web", nethttp.MethodGet, "/*path", reportEntry),
	)

	for _, c := range []struct{ path, endpoint string }{
		{"/api/things", "api"},
		{"/some/page", "web"},
	} {
		got, err := getResponse(context.Background(), addr, c.path)
		if err != nil {
			t.Fatalf("GET %s: %v", c.path, err)
		}
		if got.status != nethttp.StatusOK || got.body != c.endpoint {
			t.Errorf("%s answered %d %q, want 200 %q", c.path, got.status, got.body, c.endpoint)
		}
		if e := got.header.Get("X-Entry-Endpoint"); e != c.endpoint {
			t.Errorf("%s records entry endpoint %q, want %q", c.path, e, c.endpoint)
		}
		if d := got.header.Get("X-Entry-Derived"); d != "false" {
			t.Errorf("%s records derived %q, want false", c.path, d)
		}
		if p := got.header.Get("X-Entry-Present"); p != "true" {
			t.Errorf("%s records present %q, want true", c.path, p)
		}
	}
}

// TestEntryOfOutsideARequest checks that a context not derived from a request this
// module handed to an endpoint carries no entry record.
func TestEntryOfOutsideARequest(t *testing.T) {
	if e, ok := EntryOf(context.Background()); ok {
		t.Fatalf("EntryOf on a plain context returned %+v with ok true", e)
	}
}

// TestNoRequestInputWritesTheEntry checks that headers the sender controls do not write
// or change the entry record.
func TestNoRequestInputWritesTheEntry(t *testing.T) {
	addr := entryAssembly(t, map[string][]string{"api": {"/api"}, "web": {"/"}},
		routeOn("api", nethttp.MethodGet, "/api/things", reportEntry),
		routeOn("web", nethttp.MethodGet, "/*path", reportEntry),
	)
	header := nethttp.Header{
		"X-Entry-Endpoint": {"web"},
		"X-Entry-Derived":  {"true"},
		"Entry-Endpoint":   {"web"},
	}

	got, err := exchange(context.Background(), nethttp.MethodGet, addr, "/api/things", header)
	if err != nil {
		t.Fatalf("the request with entry headers failed: %v", err)
	}
	if body := got.body; body != "api" {
		t.Errorf("the request answered %q, want %q", body, "api")
	}
	if e := got.header.Get("X-Entry-Endpoint"); e != "api" {
		t.Errorf("the record carries endpoint %q after the request headers, want %q", e, "api")
	}
	if d := got.header.Get("X-Entry-Derived"); d != "false" {
		t.Errorf("the record carries derived %q after the request headers, want false", d)
	}
}

// TestSelectionDoesNotOverwriteAnEntry checks that a record already on the request is
// left as it is when the dispatch selects the endpoint.
func TestSelectionDoesNotOverwriteAnEntry(t *testing.T) {
	seen := make(chan Entry, 1)
	handler := nethttp.HandlerFunc(func(w nethttp.ResponseWriter, r *nethttp.Request) {
		e, _ := EntryOf(r.Context())
		seen <- e
		w.WriteHeader(nethttp.StatusNoContent)
	})
	api := &endpoint{settings: endpointSettings{name: "api", prefixes: []string{"/api"}}, handler: handler}
	web := &endpoint{settings: endpointSettings{name: "web", prefixes: []string{"/"}}, handler: handler}
	dispatchHandler, err := buildDispatch("backend", []*endpoint{api, web}, nil)
	if err != nil {
		t.Fatalf("building the dispatch: %v", err)
	}

	ctx := withEntry(context.Background(), Entry{Endpoint: "web", Derived: true})
	request := httptest.NewRequest(nethttp.MethodGet, "/api/things", nil).WithContext(ctx)
	dispatchHandler.ServeHTTP(httptest.NewRecorder(), request)

	select {
	case got := <-seen:
		want := Entry{Endpoint: "web", Derived: true}
		if got != want {
			t.Errorf("selection replaced the record with %+v, want the existing %+v", got, want)
		}
	default:
		t.Fatal("the selected endpoint's handler did not run")
	}
}
