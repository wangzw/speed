package http

import (
	"context"
	"errors"
	nethttp "net/http"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

const routeMatchingUpdate = "route matching changed: update pkg/http/AGENTS.md and the route engine section of docs/design/modules/http/design-http.md"

// TestRouteMatchingAStaticSegmentWinsOverAParameter checks that a static
// segment answers its own value and every other value at that position goes
// to the parameter route.
func TestRouteMatchingAStaticSegmentWinsOverAParameter(t *testing.T) {
	addr, _ := serveRoutes(t, nil, func(e Endpoint) {
		e.Route(nethttp.MethodGet, "/trains/config", func(c *gin.Context) {
			c.String(nethttp.StatusOK, "handler=static-config")
		})
		e.Route(nethttp.MethodGet, "/trains/:target", func(c *gin.Context) {
			c.String(nethttp.StatusOK, "handler=param-target target="+c.Param("target"))
		})
	})

	checkRouteAnswer(t, nethttp.MethodGet, addr, "/trains/config", nethttp.StatusOK, "handler=static-config")
	checkRouteAnswer(t, nethttp.MethodGet, addr, "/trains/other", nethttp.StatusOK, "handler=param-target target=other")
}

// TestRouteMatchingACatchAllBesideAStaticSegmentOrParameterFailsStartup checks
// that a catch-all sharing a position with a static segment or a parameter is
// refused as ErrRouteConflict at Serve, in either registration order.
func TestRouteMatchingACatchAllBesideAStaticSegmentOrParameterFailsStartup(t *testing.T) {
	for _, c := range []struct {
		name          string
		first, second [2]string
	}{
		{"a catch-all after a static segment", [2]string{"GET", "/files/a"}, [2]string{"GET", "/files/*rest"}},
		{"a static segment after a catch-all", [2]string{"GET", "/files/*rest"}, [2]string{"GET", "/files/a"}},
		{"a catch-all after a parameter", [2]string{"GET", "/files/:name"}, [2]string{"GET", "/files/*rest"}},
		{"a parameter after a catch-all", [2]string{"GET", "/files/*rest"}, [2]string{"GET", "/files/:name"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			probe := &stageProbe{
				name:     "probe.registers-a-catch-all-clash",
				requires: requiresRouter(),
				onInit: inOrder(
					routeOn("public", c.first[0], c.first[1], filler),
					routeOn("public", c.second[0], c.second[1], filler),
				),
			}
			a := startAssembly(t, oneEndpoint("public"), Module(), probe.module())

			runErr := a.stop(t)
			if !errors.Is(runErr, ErrRouteConflict) {
				t.Fatalf("%s %s and %s %s started with %v, want ErrRouteConflict; %s",
					c.first[0], c.first[1], c.second[0], c.second[1], runErr, routeMatchingUpdate)
			}
		})
	}
}

// TestRouteMatchingIncompleteBacktrackingUnderAStaticBranch checks that gin
// does not fall back to the parameter route under a static segment with
// parameter children, while a static leaf still falls back.
func TestRouteMatchingIncompleteBacktrackingUnderAStaticBranch(t *testing.T) {
	addr, _ := serveRoutes(t, nil, func(e Endpoint) {
		e.Route(nethttp.MethodGet, "/trains/:target/status", func(c *gin.Context) {
			c.String(nethttp.StatusOK, "handler=param-status target="+c.Param("target"))
		})
		e.Route(nethttp.MethodGet, "/trains/config", func(c *gin.Context) {
			c.String(nethttp.StatusOK, "handler=static-config")
		})
		e.Route(nethttp.MethodGet, "/trains/segments/:id/detail", func(c *gin.Context) {
			c.String(nethttp.StatusOK, "handler=segment-detail id="+c.Param("id"))
		})
	})

	checkRouteAnswer(t, nethttp.MethodGet, addr, "/trains/segments/status", nethttp.StatusNotFound, "")
	checkRouteAnswer(t, nethttp.MethodGet, addr, "/trains/config/status", nethttp.StatusOK, "handler=param-status target=config")
	checkRouteAnswer(t, nethttp.MethodGet, addr, "/trains/seg/status", nethttp.StatusOK, "handler=param-status target=seg")
	checkRouteAnswer(t, nethttp.MethodGet, addr, "/trains/segmentsX/status", nethttp.StatusOK, "handler=param-status target=segmentsX")
	checkRouteAnswer(t, nethttp.MethodGet, addr, "/trains/segments/x/detail", nethttp.StatusOK, "handler=segment-detail id=x")

	t.Run("a control without parameter children answers from the parameter route", func(t *testing.T) {
		controlAddr, _ := serveRoutes(t, nil, func(e Endpoint) {
			e.Route(nethttp.MethodGet, "/trains/:target/status", func(c *gin.Context) {
				c.String(nethttp.StatusOK, "handler=param-status target="+c.Param("target"))
			})
			e.Route(nethttp.MethodGet, "/trains/config", func(c *gin.Context) {
				c.String(nethttp.StatusOK, "handler=static-config")
			})
		})

		checkRouteAnswer(t, nethttp.MethodGet, controlAddr, "/trains/segments/status", nethttp.StatusOK,
			"handler=param-status target=segments")
	})
}

// TestRouteMatchingTreesArePerMethod checks that a static segment registered
// under another method does not change which tree serves a request.
func TestRouteMatchingTreesArePerMethod(t *testing.T) {
	addr, _ := serveRoutes(t, nil, func(e Endpoint) {
		e.Route(nethttp.MethodGet, "/trains/:target/status", func(c *gin.Context) {
			c.String(nethttp.StatusOK, "handler=get-param-status target="+c.Param("target"))
		})
		e.Route(nethttp.MethodGet, "/trains/config", func(c *gin.Context) {
			c.String(nethttp.StatusOK, "handler=get-static-config")
		})
		e.Route(nethttp.MethodGet, "/trains/segments/:id/detail", func(c *gin.Context) {
			c.String(nethttp.StatusOK, "handler=get-segment-detail id="+c.Param("id"))
		})
		e.Route(nethttp.MethodPost, "/trains/submit", func(c *gin.Context) {
			c.String(nethttp.StatusOK, "handler=post-submit")
		})
		e.Route(nethttp.MethodPost, "/trains/:target/sync", func(c *gin.Context) {
			c.String(nethttp.StatusOK, "handler=post-param-sync target="+c.Param("target"))
		})
		e.Route(nethttp.MethodPost, "/trains/segments/:id/cancel", func(c *gin.Context) {
			c.String(nethttp.StatusOK, "handler=post-segment-cancel id="+c.Param("id"))
		})
	})

	checkRouteAnswer(t, nethttp.MethodGet, addr, "/trains/submit/status", nethttp.StatusOK,
		"handler=get-param-status target=submit")
	checkRouteAnswer(t, nethttp.MethodPost, addr, "/trains/segments/sync", nethttp.StatusNotFound, "")
}

func checkRouteAnswer(t *testing.T, method, addr, path string, wantStatus int, wantBody string) {
	t.Helper()
	got, err := routeAnswer(method, addr, path)
	if err != nil {
		t.Fatalf("%s %s failed: %v; %s", method, path, err, routeMatchingUpdate)
	}
	if got.status != wantStatus {
		t.Errorf("%s %s answered %d, want %d; %s", method, path, got.status, wantStatus, routeMatchingUpdate)
	}
	if wantBody != "" {
		if got.body != wantBody {
			t.Errorf("%s %s was answered by the wrong handler: body %q, want %q; %s",
				method, path, got.body, wantBody, routeMatchingUpdate)
		}
	} else if strings.Contains(got.body, "handler=") {
		t.Errorf("%s %s answered %d from a route handler with body %q, want no route to match; %s",
			method, path, got.status, got.body, routeMatchingUpdate)
	}
}

func routeAnswer(method, addr, path string) (answer, error) {
	if method == nethttp.MethodGet {
		return getResponse(context.Background(), addr, path)
	}
	return exchange(context.Background(), method, addr, path, nil)
}
