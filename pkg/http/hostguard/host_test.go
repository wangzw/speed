package hostguard

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	nethttp "net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/vislake/speed/pkg/config"
	jsonformat "github.com/vislake/speed/pkg/config/format/json"
	filesource "github.com/vislake/speed/pkg/config/source/file"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/core/coretest"
	speedhttp "github.com/vislake/speed/pkg/http"
	"github.com/vislake/speed/pkg/log"
)

func waitLimit() time.Duration {
	return coretest.Scale(60 * time.Second)
}

const guardedEndpoint = "public"

const singleEndpoint = `{"public": {"listener": "backend"}}`

func hostDocument(endpoints, guardEndpoints string) string {
	return fmt.Sprintf(`{
		"http": {
			"listeners": {"backend": {"address": "127.0.0.1:0"}},
			"endpoints": %s
		},
		"http.hostguard": {"endpoints": %s}
	}`, endpoints, guardEndpoints)
}

func loadReader(t *testing.T, document string) config.Reader {
	t.Helper()

	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(document), 0o600); err != nil {
		t.Fatalf("writing the config document: %v", err)
	}
	reg := core.New()
	reg.Register(jsonformat.Module())
	reg.Register(filesource.Module())
	reg.Register(core.Module{
		Name:      "host",
		Resources: []any{config.HostIdentity{Prefix: "HOSTGUARDTEST", DefaultLocator: "file:" + path}},
	})
	reg.Register(core.Module{Name: speedhttp.ModuleName, Resources: speedhttp.Module().Resources})
	reg.Register(core.Module{Name: ModuleName, Resources: Module().Resources})

	reader, err := config.Load(t.Context(), reg, nil)
	if err != nil {
		t.Fatalf("loading the configuration: %v", err)
	}
	return reader
}

type assembly struct {
	reg  *core.Registry
	logs *entryRecorder
}

func newAssembly(t *testing.T, document string) assembly {
	t.Helper()
	logs := &entryRecorder{}
	reg := core.New()
	reg.Register(config.Module())
	reg.Supply(loadReader(t, document), config.ModuleName)
	reg.Register(speedhttp.Module())
	reg.Register(core.Module{
		Name:     "stand-in.logger",
		Provides: []core.Provision{{Token: (*log.Logger)(nil)}},
		New:      func(context.Context, *core.Registry) (any, error) { return standInLogger{logs: logs}, nil },
	})
	reg.Register(Module())
	return assembly{reg: reg, logs: logs}
}

type host struct {
	addr       string
	chain      string
	handlerRan atomic.Bool
}

func startHost(t *testing.T, document string, register func(speedhttp.Router) error) *host {
	t.Helper()
	return startHostWithEarly(t, document, nil, register)
}

func startHostWithEarly(t *testing.T, document string, early, register func(speedhttp.Router) error) *host {
	t.Helper()

	h := &host{}
	a := newAssembly(t, document)
	if early != nil {
		a.reg.Register(core.Module{
			Name: "early.registrant",
			Init: func(_ context.Context, reg *core.Registry, _ any) error {
				router, err := core.Resolve[speedhttp.Router](reg)
				if err != nil {
					return err
				}
				return early(router)
			},
		})
	}
	served := make(chan struct{})
	a.reg.Register(core.Module{
		Name:     "registrant",
		Requires: []core.Requirement{{Token: (*speedhttp.Router)(nil)}},
		Init: func(_ context.Context, reg *core.Registry, _ any) error {
			router, err := core.Resolve[speedhttp.Router](reg)
			if err != nil {
				return err
			}
			ep, err := router.Endpoint(guardedEndpoint)
			if err != nil {
				return err
			}
			ep.Route(nethttp.MethodGet, "/things", func(c *gin.Context) {
				h.handlerRan.Store(true)
				c.Status(nethttp.StatusNoContent)
			})
			if register != nil {
				return register(router)
			}
			return nil
		},
		Serve: func(context.Context, *core.Registry, any) error {
			close(served)
			return nil
		},
	})

	ctx, cancel := context.WithCancel(context.Background())
	var runErr error
	done := make(chan struct{})
	go func() {
		defer close(done)
		runErr = a.reg.Run(ctx)
	}()
	limit := waitLimit()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
			if runErr != nil {
				t.Errorf("the assembly did not stop cleanly: %v", runErr)
			}
		case <-time.After(limit):
			t.Errorf("the assembly did not stop within %s", limit)
		}
	})

	select {
	case <-served:
	case <-done:
		t.Fatalf("the assembly ended before it served: %v", runErr)
	case <-time.After(limit):
		t.Fatalf("the assembly did not reach Serve within %s", limit)
	}

	h.addr, h.chain = a.logs.listed()
	if h.addr == "" {
		t.Fatal("the entry point wrote no record of the address it bound")
	}
	return h
}

func startupError(t *testing.T, document string) error {
	t.Helper()

	a := newAssembly(t, document)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	errCh := make(chan error, 1)
	go func() { errCh <- a.reg.Run(ctx) }()
	limit := waitLimit()
	select {
	case err := <-errCh:
		return err
	case <-time.After(limit):
		cancel()
		t.Fatalf("the assembly neither failed nor returned within %s", limit)
		return nil
	}
}

type response struct {
	status int
	header nethttp.Header
	body   string
}

func (h *host) send(t *testing.T, method, path, host string, header map[string]string) response {
	t.Helper()
	req, err := nethttp.NewRequestWithContext(t.Context(), method, "http://"+h.addr+path, nil)
	if err != nil {
		t.Fatalf("building the request: %v", err)
	}
	req.Host = host
	for k, v := range header {
		req.Header.Set(k, v)
	}
	client := &nethttp.Client{
		Timeout:   waitLimit(),
		Transport: &nethttp.Transport{DisableKeepAlives: true},
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("reading the response to %s %s: %v", method, path, err)
	}
	return response{status: resp.StatusCode, header: resp.Header, body: string(body)}
}

func assertProblem(t *testing.T, got response, wantType string) {
	t.Helper()
	if got.status != nethttp.StatusForbidden {
		t.Fatalf("the request was answered %d, want 403 (body %q)", got.status, got.body)
	}
	if ct := got.header.Get("Content-Type"); ct != "application/problem+json" {
		t.Errorf("Content-Type is %q, want application/problem+json", ct)
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(got.body), &doc); err != nil {
		t.Fatalf("the body is not JSON: %v (body %q)", err, got.body)
	}
	if doc["type"] != wantType {
		t.Errorf("the problem type is %v, want %s", doc["type"], wantType)
	}
	if doc["status"] != float64(nethttp.StatusForbidden) {
		t.Errorf("the problem status is %v, want 403", doc["status"])
	}
	if doc["title"] != "Forbidden" {
		t.Errorf("the problem title is %v, want Forbidden", doc["title"])
	}
	if _, ok := doc["detail"]; ok {
		t.Errorf("the problem carries a detail: %v", doc["detail"])
	}
}

// TestAnAllowedHostReachesTheHandler checks that a request whose host matches the policy reaches the route.
func TestAnAllowedHostReachesTheHandler(t *testing.T) {
	h := startHost(t, hostDocument(singleEndpoint, `{"public": {"allow-hosts": ["example.com"]}}`), nil)
	got := h.send(t, nethttp.MethodGet, "/things", "example.com", nil)
	if got.status != nethttp.StatusNoContent {
		t.Fatalf("an allowed host was answered %d, want 204 from the route (body %q)", got.status, got.body)
	}
	if !h.handlerRan.Load() {
		t.Error("the route handler did not run for an allowed host")
	}
}

// TestARefusedHostIsAnsweredWithTheProblem checks the refusal's problem document and that the route never runs.
func TestARefusedHostIsAnsweredWithTheProblem(t *testing.T) {
	h := startHost(t, hostDocument(singleEndpoint, `{"public": {"allow-hosts": ["example.com"]}}`), nil)
	got := h.send(t, nethttp.MethodGet, "/things", "evil.example", nil)
	assertProblem(t, got, TypeHostNotAllowed)
	if h.handlerRan.Load() {
		t.Error("the route handler ran for a refused host")
	}
}

// TestRejectOriginRefusesRequestsCarryingOrigin checks that reject-origin refuses every presence of Origin and passes one without it.
func TestRejectOriginRefusesRequestsCarryingOrigin(t *testing.T) {
	h := startHost(t, hostDocument(singleEndpoint, `{"public": {"reject-origin": true}}`), nil)
	for _, origin := range []string{"https://evil.example", "null", ""} {
		got := h.send(t, nethttp.MethodGet, "/things", "example.com", map[string]string{"Origin": origin})
		assertProblem(t, got, TypeOriginRejected)
		if h.handlerRan.Load() {
			t.Fatalf("the route handler ran for an Origin header %q", origin)
		}
	}
	got := h.send(t, nethttp.MethodGet, "/things", "example.com", nil)
	if got.status != nethttp.StatusNoContent {
		t.Fatalf("a request without Origin was answered %d, want 204 (body %q)", got.status, got.body)
	}
	if !h.handlerRan.Load() {
		t.Error("the route handler did not run for a request without Origin")
	}
}

// TestAFailedHostTakesPrecedenceOverOrigin checks that a request failing both checks is answered with the host problem type.
func TestAFailedHostTakesPrecedenceOverOrigin(t *testing.T) {
	h := startHost(t, hostDocument(singleEndpoint,
		`{"public": {"allow-hosts": ["example.com"], "reject-origin": true}}`), nil)
	got := h.send(t, nethttp.MethodGet, "/things", "evil.example", map[string]string{"Origin": "https://evil.example"})
	assertProblem(t, got, TypeHostNotAllowed)
	if h.handlerRan.Load() {
		t.Error("the route handler ran for a request failing both checks")
	}
}

// TestAnUnlistedEndpointHasNoLayer checks that an endpoint absent from the guard's configuration is left unguarded.
func TestAnUnlistedEndpointHasNoLayer(t *testing.T) {
	endpoints := `{
		"public": {"listener": "backend"},
		"other": {"listener": "backend", "prefixes": ["/other"]}
	}`
	var otherRan atomic.Bool
	h := startHost(t, hostDocument(endpoints, `{"public": {"allow-hosts": ["example.com"]}}`),
		func(router speedhttp.Router) error {
			other, err := router.Endpoint("other")
			if err != nil {
				return err
			}
			other.Route(nethttp.MethodGet, "/other/things", func(c *gin.Context) {
				otherRan.Store(true)
				c.Status(nethttp.StatusNoContent)
			})
			return nil
		})

	refused := h.send(t, nethttp.MethodGet, "/things", "evil.example", nil)
	assertProblem(t, refused, TypeHostNotAllowed)
	if h.handlerRan.Load() {
		t.Error("the public endpoint's handler ran for a refused host")
	}

	passed := h.send(t, nethttp.MethodGet, "/other/things", "evil.example", nil)
	if passed.status != nethttp.StatusNoContent {
		t.Fatalf("an unlisted endpoint answered %d, want 204 (body %q)", passed.status, passed.body)
	}
	if !otherRan.Load() {
		t.Error("the unlisted endpoint's handler did not run")
	}
}

// TestAnUndeclaredEndpointFailsStartup checks that a configured endpoint the entry point never declared fails startup.
func TestAnUndeclaredEndpointFailsStartup(t *testing.T) {
	err := startupError(t, hostDocument(singleEndpoint,
		`{"missing": {"allow-hosts": ["example.com"]}}`))
	if !errors.Is(err, speedhttp.ErrUnknownEndpoint) {
		t.Fatalf("startup gave %v, want errors.Is(..., speedhttp.ErrUnknownEndpoint)", err)
	}
}

// TestAnInvalidPolicyFailsStartup checks that an invalid policy ends startup with ErrInvalidPolicy.
func TestAnInvalidPolicyFailsStartup(t *testing.T) {
	err := startupError(t, hostDocument(singleEndpoint, `{"public": {}}`))
	if !errors.Is(err, ErrInvalidPolicy) {
		t.Fatalf("startup gave %v, want ErrInvalidPolicy", err)
	}
	if !strings.Contains(err.Error(), "public") {
		t.Errorf("the startup failure does not name the endpoint: %v", err)
	}
}

// TestTheLayerRunsAfterTheOutermostGuardLayerAndBeforeTheZeroOrderLayer checks the layer's position in the guard stage.
func TestTheLayerRunsAfterTheOutermostGuardLayerAndBeforeTheZeroOrderLayer(t *testing.T) {
	var outermost, zero atomic.Bool
	h := startHostWithEarly(t, hostDocument(singleEndpoint, `{"public": {"allow-hosts": ["example.com"]}}`),
		func(router speedhttp.Router) error {
			ep, err := router.Endpoint(guardedEndpoint)
			if err != nil {
				return err
			}
			ep.Use(speedhttp.Middleware{
				Name:  "stand-in.zero",
				Stage: speedhttp.StageGuard,
				Handler: func(c *gin.Context) {
					zero.Store(true)
					c.Next()
				},
			})
			return nil
		},
		func(router speedhttp.Router) error {
			ep, err := router.Endpoint(guardedEndpoint)
			if err != nil {
				return err
			}
			ep.Use(speedhttp.Middleware{
				Name:  "stand-in.outermost",
				Stage: speedhttp.StageGuard,
				Order: speedhttp.OrderOutermost,
				Handler: func(c *gin.Context) {
					outermost.Store(true)
					c.Next()
				},
			})
			return nil
		})
	if !strings.Contains(h.chain, "http.hostguard") {
		t.Fatalf("the chain %q does not name http.hostguard", h.chain)
	}

	refused := h.send(t, nethttp.MethodGet, "/things", "evil.example", nil)
	assertProblem(t, refused, TypeHostNotAllowed)
	if !outermost.Load() {
		t.Error("the outermost stand-in layer did not see the refused request")
	}
	if zero.Load() {
		t.Error("the zero-order stand-in layer was reached by a refused request")
	}
	if h.handlerRan.Load() {
		t.Error("the route handler ran for a refused request")
	}

	allowed := h.send(t, nethttp.MethodGet, "/things", "example.com", nil)
	if allowed.status != nethttp.StatusNoContent {
		t.Fatalf("an allowed host was answered %d, want 204 (body %q)", allowed.status, allowed.body)
	}
	if !zero.Load() {
		t.Error("the zero-order stand-in layer was not reached by an allowed request")
	}
	if !h.handlerRan.Load() {
		t.Error("the route handler did not run for an allowed request")
	}
}

type entryRecorder struct {
	mu    sync.Mutex
	addr  string
	chain string
}

func (*entryRecorder) Enabled(context.Context, slog.Level) bool { return true }

func (r *entryRecorder) Handle(_ context.Context, rec slog.Record) error {
	var key string
	switch rec.Message {
	case "an HTTP listener is listening":
		key = "address"
	case "an HTTP endpoint's chain is assembled":
		key = "chain"
	default:
		return nil
	}
	rec.Attrs(func(a slog.Attr) bool {
		if a.Key != key {
			return true
		}
		r.mu.Lock()
		defer r.mu.Unlock()
		if key == "address" {
			r.addr = a.Value.String()
		} else {
			r.chain = a.Value.String()
		}
		return true
	})
	return nil
}

func (r *entryRecorder) WithAttrs([]slog.Attr) slog.Handler { return r }
func (r *entryRecorder) WithGroup(string) slog.Handler      { return r }

func (r *entryRecorder) listed() (addr, chain string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.addr, r.chain
}

type standInLogger struct{ logs *entryRecorder }

func (l standInLogger) Named(string) *slog.Logger { return slog.New(l.logs) }
func (standInLogger) Redaction() log.Redaction    { return noRedaction{} }

var _ log.Logger = standInLogger{}

type noRedaction struct{}

func (noRedaction) AddKeys(...string)              {}
func (noRedaction) AddPattern(string, log.Matcher) {}
