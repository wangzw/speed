package http

import (
	"context"
	nethttp "net/http"
	"testing"
)

// TestRouteOperationRegistersSimpleOperation checks that a simple operation registered
// through RouteOperation answers at the resolved path with the declared method and 405
// and 404 elsewhere.
func TestRouteOperationRegistersSimpleOperation(t *testing.T) {
	const operationID = "the.module.read"
	operation := NewOperation[struct{}, struct{}](
		operationID, nethttp.MethodGet, "/items", "", "", nil,
		[]Response{{Status: nethttp.StatusNoContent, Description: "No content"}},
	)
	logger, _ := newRecordingLogger()
	assembled := mustAssemble(t, testSettings("public"), nil, logger, func(e Endpoint) {
		RouteOperation(e, Spec{}, operation, operation.Handle(func(context.Context, struct{}) (struct{}, error) {
			return struct{}{}, nil
		}))
	})

	if code := serveOnce(assembled, nethttp.MethodGet, "/items").Code; code != nethttp.StatusNoContent {
		t.Errorf("GET /items answered %d, want %d", code, nethttp.StatusNoContent)
	}
	if code := serveOnce(assembled, nethttp.MethodPost, "/items").Code; code != nethttp.StatusMethodNotAllowed {
		t.Errorf("POST /items answered %d, want %d", code, nethttp.StatusMethodNotAllowed)
	}
	if code := serveOnce(assembled, nethttp.MethodGet, "/nowhere").Code; code != nethttp.StatusNotFound {
		t.Errorf("GET /nowhere answered %d, want %d", code, nethttp.StatusNotFound)
	}
}

// TestRouteOperationRegistersReplyOperation checks that a reply operation registered
// through RouteOperation answers at the resolved path with the declared method and 405
// and 404 elsewhere.
func TestRouteOperationRegistersReplyOperation(t *testing.T) {
	const operationID = "the.module.reply"
	operation := NewReplyOperation[struct{}](
		operationID, nethttp.MethodGet, "/events", "", "", nil,
		[]Response{{Status: nethttp.StatusNoContent, Description: "No content"}},
	)
	logger, _ := newRecordingLogger()
	assembled := mustAssemble(t, testSettings("public"), nil, logger, func(e Endpoint) {
		RouteOperation(e, Spec{}, operation, operation.Handle(func(context.Context, struct{}, *Meta) (Reply, error) {
			return EmptyReply(nethttp.StatusNoContent), nil
		}))
	})

	if code := serveOnce(assembled, nethttp.MethodGet, "/events").Code; code != nethttp.StatusNoContent {
		t.Errorf("GET /events answered %d, want %d", code, nethttp.StatusNoContent)
	}
	if code := serveOnce(assembled, nethttp.MethodPost, "/events").Code; code != nethttp.StatusMethodNotAllowed {
		t.Errorf("POST /events answered %d, want %d", code, nethttp.StatusMethodNotAllowed)
	}
	if code := serveOnce(assembled, nethttp.MethodGet, "/nowhere").Code; code != nethttp.StatusNotFound {
		t.Errorf("GET /nowhere answered %d, want %d", code, nethttp.StatusNotFound)
	}
}

// TestRouteOperationRegistersTheDeclaredMethod checks that a POST operation is
// registered under POST: a POST request gets the declared status and a GET request
// gets 405.
func TestRouteOperationRegistersTheDeclaredMethod(t *testing.T) {
	const operationID = "the.module.create"
	operation := NewOperation[struct{}, struct{}](
		operationID, nethttp.MethodPost, "/items", "", "", nil,
		[]Response{{Status: nethttp.StatusNoContent, Description: "No content"}},
	)
	logger, _ := newRecordingLogger()
	assembled := mustAssemble(t, testSettings("public"), nil, logger, func(e Endpoint) {
		RouteOperation(e, Spec{}, operation, operation.Handle(func(context.Context, struct{}) (struct{}, error) {
			return struct{}{}, nil
		}))
	})

	if code := serveOnce(assembled, nethttp.MethodPost, "/items").Code; code != nethttp.StatusNoContent {
		t.Errorf("POST /items answered %d, want %d", code, nethttp.StatusNoContent)
	}
	if code := serveOnce(assembled, nethttp.MethodGet, "/items").Code; code != nethttp.StatusMethodNotAllowed {
		t.Errorf("GET /items answered %d, want %d: the route is registered under the declared POST method",
			code, nethttp.StatusMethodNotAllowed)
	}
}

// TestRouteOperationComposesTheSpecRoot checks that Prefix, Version and Scope compose
// the registered path, and that an empty root leaves the declared path unchanged.
func TestRouteOperationComposesTheSpecRoot(t *testing.T) {
	for _, c := range []struct {
		name     string
		spec     Spec
		declared string
		path     string
	}{
		{
			name:     "a system-scoped spec",
			spec:     Spec{Endpoint: "public", Prefix: "api", Version: "v1", Scope: ScopeSystem},
			declared: "/things",
			path:     "/api/v1/system/things",
		},
		{
			name:     "a tenant-scoped spec",
			spec:     Spec{Endpoint: "public", Prefix: "api", Version: "v1", Scope: ScopeTenants},
			declared: "/{tenant}/members",
			path:     "/api/v1/tenants/{tenant}/members",
		},
		{
			name:     "an empty root",
			spec:     Spec{Endpoint: "public"},
			declared: "/things",
			path:     "/things",
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			operation := NewOperation[struct{}, struct{}](
				"the.module.read", nethttp.MethodGet, c.declared, "", "", nil,
				[]Response{{Status: nethttp.StatusNoContent, Description: "No content"}},
			)
			logger, _ := newRecordingLogger()
			assembled := mustAssemble(t, testSettings("public"), nil, logger, func(e Endpoint) {
				RouteOperation(e, c.spec, operation, operation.Handle(func(context.Context, struct{}) (struct{}, error) {
					return struct{}{}, nil
				}))
			})

			if code := serveOnce(assembled, nethttp.MethodGet, c.path).Code; code != nethttp.StatusNoContent {
				t.Errorf("GET %s answered %d, want %d", c.path, code, nethttp.StatusNoContent)
			}
			if c.path != c.declared {
				if code := serveOnce(assembled, nethttp.MethodGet, c.declared).Code; code != nethttp.StatusNotFound {
					t.Errorf("GET %s answered %d, want %d below the root", c.declared, code, nethttp.StatusNotFound)
				}
			}
		})
	}
}

// TestRouteOperationComparesNothingElse checks that a mismatched Spec.Endpoint, an
// unbound handler and an unregistered declared operation are not refused.
func TestRouteOperationComparesNothingElse(t *testing.T) {
	first := NewOperation[struct{}, struct{}](
		"the.module.first", nethttp.MethodGet, "/first", "", "", nil,
		[]Response{{Status: nethttp.StatusNoContent, Description: "No content"}},
	)
	second := NewOperation[struct{}, struct{}](
		"the.module.second", nethttp.MethodGet, "/second", "", "", nil,
		[]Response{{Status: nethttp.StatusNoContent, Description: "No content"}},
	)
	logger, _ := newRecordingLogger()
	assembled := mustAssemble(t, testSettings("public"), nil, logger, func(e Endpoint) {
		RouteOperation(e, Spec{Endpoint: "other", Prefix: "api"}, first, filler)
		_ = second
	})

	if code := serveOnce(assembled, nethttp.MethodGet, "/api/first").Code; code != nethttp.StatusNoContent {
		t.Errorf("GET /api/first answered %d, want %d", code, nethttp.StatusNoContent)
	}
}

// TestRouteOperationPanicsOnNilEndpointOrOperation checks that a nil endpoint and a nil
// operation panic.
func TestRouteOperationPanicsOnNilEndpointOrOperation(t *testing.T) {
	const operationID = "the.module.read"
	operation := NewOperation[struct{}, struct{}](
		operationID, nethttp.MethodGet, "/items", "", "", nil,
		[]Response{{Status: nethttp.StatusNoContent, Description: "No content"}},
	)
	r := testRouter("public")
	e := endpointOf(t, r, "public")
	r.open()

	text := wantPanic(t, "a nil endpoint", func() {
		RouteOperation(nil, Spec{}, operation, filler)
	})
	mustContain(t, text, operationID, "the operation ID")

	nilText := wantPanic(t, "a nil operation", func() {
		RouteOperation(e, Spec{}, nil, filler)
	})
	mustContain(t, nilText, "nil", "that the operation is nil")
	mustContain(t, nilText, "operation", "what is nil")
	mustContain(t, nilText, "no operation ID", "that a nil operation has no operation ID")
}

// TestRouteOperationPanicsOnEmptyMethodOrPath checks that a descriptor with an empty
// method or path panics and names the operation ID.
func TestRouteOperationPanicsOnEmptyMethodOrPath(t *testing.T) {
	for _, c := range []struct {
		name   string
		method string
		path   string
	}{
		{name: "empty method", method: "", path: "/items"},
		{name: "empty path", method: nethttp.MethodGet, path: ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			const operationID = "the.module.read"
			operation := NewOperation[struct{}, struct{}](
				operationID, c.method, c.path, "", "", nil,
				[]Response{{Status: nethttp.StatusNoContent, Description: "No content"}},
			)
			r := testRouter("public")
			e := endpointOf(t, r, "public")
			r.open()

			text := wantPanic(t, c.name, func() {
				RouteOperation(e, Spec{}, operation, filler)
			})
			mustContain(t, text, operationID, "the operation ID")
		})
	}
}

// TestRouteOperationKeepsRoutesOwnPanic checks that a path Route refuses still panics
// with Route's refusal.
func TestRouteOperationKeepsRoutesOwnPanic(t *testing.T) {
	operation := NewOperation[struct{}, struct{}](
		"the.module.read", nethttp.MethodGet, "/things//nested", "", "", nil,
		[]Response{{Status: nethttp.StatusNoContent, Description: "No content"}},
	)
	r := testRouter("public")
	e := endpointOf(t, r, "public")
	r.open()

	text := wantPanic(t, "a path Route refuses", func() {
		RouteOperation(e, Spec{}, operation, filler)
	})
	mustContain(t, text, "not in the form gin keeps it in", "Route's path refusal")
}
