package http

import (
	"context"
	"fmt"
	nethttp "net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/vislake/speed/pkg/core"
)

func stubGateway(c *gin.Context) {
	if c.Request.Method == nethttp.MethodGet && c.FullPath() == "/m/public" {
		return
	}
	c.Header("Vary", "Authorization, Cookie")
	c.Header("WWW-Authenticate", `Bearer realm="guarded"`)
	Fail(c, Problem{Status: nethttp.StatusUnauthorized})
}

const (
	topologyWithFallback    = "with a fallback"
	topologyWithoutFallback = "without a fallback"
)

type differentialAssembly struct {
	name   string
	routes [][2]string
}

var (
	differentialPaths = []string{
		"/m", "/m/", "/m/items", "/m/items/1", "/m/zz", "/m/deep/x/y", "/m/deep/zz",
		"/m/public", "/zz", "/o/zz", "/M/items",
	}
	differentialMethods = []string{
		nethttp.MethodGet, nethttp.MethodHead, nethttp.MethodPost,
		nethttp.MethodDelete, nethttp.MethodOptions,
	}
)

// differentialCredentials are the two ways an unauthenticated caller arrives:
// with no credential, and with a Bearer header no backend takes. Both are
// unauthenticated, so both must be answered by the gateway the same way.
var differentialCredentials = []struct {
	name   string
	header nethttp.Header
}{
	{"no credential", nil},
	{"Bearer zz", nethttp.Header{"Authorization": {"Bearer zz"}}},
}

type replyFingerprint struct {
	status  int
	headers string
	body    string
}

func (f replyFingerprint) String() string {
	return fmt.Sprintf("status %d, headers {%s}, body %q", f.status, f.headers, f.body)
}

func fingerprintOf(a answer) replyFingerprint {
	names := make([]string, 0, len(a.header))
	for name := range a.header {
		if nethttp.CanonicalHeaderKey(name) == "Date" {
			continue
		}
		names = append(names, name)
	}
	slices.Sort(names)
	lines := make([]string, 0, len(names))
	for _, name := range names {
		lines = append(lines, name+": "+strings.Join(a.header[name], "\x00"))
	}
	return replyFingerprint{status: a.status, headers: strings.Join(lines, "\n"), body: a.body}
}

// probeRig starts the differential assembly and takes out what both comparisons need: the
// Dispatcher and the address of the guarded listener, which is where every endpoint of the
// assembly hangs.
func probeRig(t *testing.T, topology string, v differentialAssembly) (Dispatcher, string, error) {
	t.Helper()

	var cfg moduleConfig
	steps := []func(*core.Registry) error{
		useLayer("guarded", Middleware{Name: "stub.gate", Stage: StageIdentify, Handler: stubGateway}),
	}
	switch topology {
	case topologyWithFallback:
		cfg = claimedConfig(map[string][]string{"guarded": {"/m"}, "web": {"/"}})
		steps = append(steps,
			routeOn("web", nethttp.MethodGet, "/*path", func(c *gin.Context) {
				c.String(nethttp.StatusOK, "web")
			}),
			routeOn("web", nethttp.MethodHead, "/*path", func(c *gin.Context) {
				c.Status(nethttp.StatusOK)
			}),
		)
	case topologyWithoutFallback:
		cfg = claimedConfig(map[string][]string{"guarded": {"/m"}, "other": {"/o"}})
		steps = append(steps, routeOn("other", nethttp.MethodGet, "/o/x", func(c *gin.Context) {
			c.String(nethttp.StatusOK, "other")
		}))
	default:
		return nil, "", fmt.Errorf("unknown topology %q", topology)
	}
	for _, r := range v.routes {
		steps = append(steps, routeOn("guarded", r[0], r[1], func(c *gin.Context) {
			c.String(nethttp.StatusOK, "handler")
		}))
	}

	serving := make(chan struct{}, 1)
	probe := &stageProbe{
		name:     "probe.claims-differential",
		requires: requiresRouter(),
		onInit:   inOrder(steps...),
		onServe: func(*core.Registry) error {
			serving <- struct{}{}
			return nil
		},
	}
	a := startAssembly(t, cfg, Module(), probe.module())
	select {
	case <-serving:
	case err := <-a.result:
		a.mu.Lock()
		a.finished, a.err = true, err
		a.mu.Unlock()
		return nil, "", err
	}
	r, err := routerFrom(a.reg)
	if err != nil {
		return nil, "", err
	}
	d, err := core.Resolve[Dispatcher](a.reg)
	if err != nil {
		return nil, "", fmt.Errorf("taking up the Dispatcher capability: %w", err)
	}
	addr, err := boundAddr(r, "guarded")
	if err != nil {
		return nil, "", err
	}
	return d, addr, nil
}

func probeAssembly(t *testing.T, topology string, v differentialAssembly) (map[string]replyFingerprint, error) {
	t.Helper()
	_, addr, err := probeRig(t, topology, v)
	if err != nil {
		return nil, err
	}

	out := make(map[string]replyFingerprint, len(differentialMethods)*len(differentialPaths)*len(differentialCredentials))
	for _, method := range differentialMethods {
		for _, path := range differentialPaths {
			for _, cred := range differentialCredentials {
				got, err := exchange(context.Background(), method, addr, path, cred.header)
				if err != nil {
					return nil, fmt.Errorf("%s %s with %s: %w", method, path, cred.name, err)
				}
				out[method+" "+path+" ("+cred.name+")"] = fingerprintOf(got)
			}
		}
	}
	return out, nil
}

// TestAnUnauthenticatedAnswerDoesNotDependOnTheAssembledRoutes is the mechanism differential for
// the dispatch half of the promise: on a guarded endpoint.
func TestAnUnauthenticatedAnswerDoesNotDependOnTheAssembledRoutes(t *testing.T) {
	all := differentialAssembly{
		name: "all routes",
		routes: [][2]string{
			{nethttp.MethodGet, "/m/items"},
			{nethttp.MethodPost, "/m/items/:id"},
			{nethttp.MethodGet, "/m/public"},
			{nethttp.MethodGet, "/m/deep/x/y"},
		},
	}
	variants := []differentialAssembly{
		{name: "no routes"},
		{name: "one deep route", routes: [][2]string{{nethttp.MethodGet, "/m/deep/x/y"}}},
	}

	exemptRequest := func(key string) bool { return strings.HasPrefix(key, "GET /m/public (") }

	for _, topology := range []string{topologyWithFallback, topologyWithoutFallback} {
		for _, variant := range variants {
			t.Run(topology+"/"+variant.name, func(t *testing.T) {
				base, err := probeAssembly(t, topology, all)
				if err != nil {
					t.Fatalf("the assembly with %s did not start: %v", all.name, err)
				}
				got, err := probeAssembly(t, topology, variant)
				if err != nil {
					t.Fatalf("the assembly with %s did not start: %v", variant.name, err)
				}

				keys := make([]string, 0, len(base))
				for key := range base {
					keys = append(keys, key)
				}
				slices.Sort(keys)

				exempt := 0
				for _, key := range keys {
					if base[key] == got[key] {
						continue
					}
					if exemptRequest(key) {
						exempt++
						t.Logf("the exempt request changed, as it must: %s\n  %s: %s\n  %s: %s",
							key, all.name, base[key], variant.name, got[key])
						continue
					}
					t.Errorf("the answer to %s changed with the assembled routes; an unauthenticated "+
						"caller must not be able to tell them apart:\n  %s: %s\n  %s: %s",
						key, all.name, base[key], variant.name, got[key])
				}
				if exempt == 0 {
					t.Errorf("removing routes changed no answer at all, the exempt GET /m/public "+
						"included: the %s assembly is indistinguishable from %s, so this comparison "+
						"holds nothing", variant.name, all.name)
				}
			})
		}
	}
}

// transportHeaders are added by net/http as it writes a response on the wire and never by the
// layers or a recorder, so a socket response and a dispatched one are compared without them.
var transportHeaders = map[string]bool{
	"Date":           true,
	"Content-Length": true,
	"Connection":     true,
}

func comparableFingerprint(status int, header nethttp.Header, body string) replyFingerprint {
	names := make([]string, 0, len(header))
	for name := range header {
		if transportHeaders[nethttp.CanonicalHeaderKey(name)] {
			continue
		}
		names = append(names, name)
	}
	slices.Sort(names)
	lines := make([]string, 0, len(names))
	for _, name := range names {
		lines = append(lines, name+": "+strings.Join(header[name], "\x00"))
	}
	return replyFingerprint{status: status, headers: strings.Join(lines, "\n"), body: body}
}

// TestADispatchedRequestIsAnsweredLikeASocketRequest checks that the same request through the
// socket and through Dispatch gets the same answer from the same layers. HEAD is left out
// because net/http suppresses its body on the socket and a recorder does not.
func TestADispatchedRequestIsAnsweredLikeASocketRequest(t *testing.T) {
	all := differentialAssembly{
		name: "all routes",
		routes: [][2]string{
			{nethttp.MethodGet, "/m/items"},
			{nethttp.MethodPost, "/m/items/:id"},
			{nethttp.MethodGet, "/m/public"},
			{nethttp.MethodGet, "/m/deep/x/y"},
		},
	}
	methods := []string{
		nethttp.MethodGet, nethttp.MethodPost, nethttp.MethodDelete, nethttp.MethodOptions,
	}

	for _, topology := range []string{topologyWithFallback, topologyWithoutFallback} {
		t.Run(topology, func(t *testing.T) {
			dispatcher, addr, err := probeRig(t, topology, all)
			if err != nil {
				t.Fatalf("the %s assembly did not start: %v", topology, err)
			}
			for _, method := range methods {
				for _, path := range differentialPaths {
					for _, cred := range differentialCredentials {
						key := method + " " + path + " (" + cred.name + ")"

						overSocket, err := exchange(context.Background(), method, addr, path, cred.header)
						if err != nil {
							t.Fatalf("%s over the socket: %v", key, err)
						}

						req := httptest.NewRequest(method, path, nil)
						for name, values := range cred.header {
							for _, value := range values {
								req.Header.Add(name, value)
							}
						}
						rec := httptest.NewRecorder()
						if err := dispatcher.Dispatch(context.Background(), "guarded", rec, req); err != nil {
							t.Fatalf("%s through Dispatch: %v", key, err)
						}

						want := comparableFingerprint(overSocket.status, overSocket.header, overSocket.body)
						got := comparableFingerprint(rec.Code, rec.Header(), rec.Body.String())
						if got != want {
							t.Errorf("the answer to %s depends on how the request reached the "+
								"listener; the same request through Dispatch must be answered by the "+
								"same layers:\n  socket:   %s\n  dispatch: %s", key, want, got)
						}
					}
				}
			}
		})
	}
}
