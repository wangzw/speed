package ratelimit

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	nethttp "net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/config"
	jsonformat "github.com/vislake/speed/pkg/config/format/json"
	filesource "github.com/vislake/speed/pkg/config/source/file"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/core/coretest"
	speedhttp "github.com/vislake/speed/pkg/http"
	"github.com/vislake/speed/pkg/kv"
	"github.com/vislake/speed/pkg/log"
	"github.com/vislake/speed/pkg/settings"
	"github.com/vislake/speed/pkg/tenant"
	"github.com/vislake/speed/pkg/tenant/resolve"
)

func waitLimit() time.Duration {
	return coretest.Scale(60 * time.Second)
}

const guardedEndpoint = "public"

const anonymousHeader = "X-Anonymous"

type hostOptions struct {
	limiter        *limiter
	viaModule      bool
	responder      speedhttp.ErrorResponder
	routeStatus    int
	trustedProxies []string
	extraEndpoints []string
	register       func(name string, ep speedhttp.Endpoint, dispatch speedhttp.Dispatcher)
	tenantRoster   func(name string) (tenant.Tenant, bool)
}

type host struct {
	addr      string
	decisions *decisions
	reached   *counter
	chain     string
}

type decisions struct {
	mu   sync.Mutex
	list []decision
}

func (d *decisions) add(one decision) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.list = append(d.list, one)
}

func (d *decisions) all() []decision {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]decision(nil), d.list...)
}

type counter struct {
	mu sync.Mutex
	n  int
}

func (c *counter) inc() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.n++
}

func (c *counter) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.n
}

func startHost(t *testing.T, opts hostOptions) *host {
	t.Helper()
	checkCallers(t)
	l := opts.limiter
	h := &host{decisions: &decisions{}, reached: &counter{}}
	logs := &entryRecorder{}
	served := make(chan struct{})

	reg := core.New()
	reg.Register(config.Module())
	reg.Supply(loadReader(t, opts), config.ModuleName)
	reg.Register(speedhttp.Module())
	if opts.tenantRoster != nil {
		reg.Register(resolve.Module())
		reg.Register(core.Module{
			Name:     "stand-in.tenant-catalog",
			Provides: []core.Provision{{Token: (*tenant.Catalog)(nil)}},
			New: func(context.Context, *core.Registry) (any, error) {
				return rosterStub{byName: opts.tenantRoster}, nil
			},
		})
	}
	reg.Register(core.Module{
		Name:     "stand-in.logger",
		Provides: []core.Provision{{Token: (*log.Logger)(nil)}},
		New:      func(context.Context, *core.Registry) (any, error) { return standInLogger{logs: logs}, nil },
	})
	if opts.responder != nil {
		reg.Register(core.Module{
			Name:     "stand-in.responder",
			Provides: []core.Provision{{Token: (*speedhttp.ErrorResponder)(nil)}},
			New:      func(context.Context, *core.Registry) (any, error) { return opts.responder, nil },
		})
	}
	if opts.viaModule {
		reg.Register(Module())
		reg.Supply(l, ModuleName)
		reg.Register(core.Module{
			Name:     "stand-in.settings",
			Provides: []core.Provision{{Token: (*settings.Store)(nil)}},
			New:      func(context.Context, *core.Registry) (any, error) { return l.store, nil },
		})
		reg.Register(core.Module{
			Name:     "stand-in.counters",
			Provides: []core.Provision{{Token: (*kv.KV)(nil)}},
			New:      func(context.Context, *core.Registry) (any, error) { return l.counters, nil },
		})
	}
	reg.Register(core.Module{
		Name:     "registrant",
		Requires: []core.Requirement{{Token: (*speedhttp.Router)(nil)}},
		Init: func(_ context.Context, reg *core.Registry, _ any) error {
			router, err := core.Resolve[speedhttp.Router](reg)
			if err != nil {
				return err
			}
			dispatch, err := core.Resolve[speedhttp.Dispatcher](reg)
			if err != nil {
				return err
			}
			install := func(name, route string) error {
				ep, err := router.Endpoint(name)
				if err != nil {
					return err
				}
				ep.Use(stampingLayer(t))
				if name == guardedEndpoint && !opts.viaModule {
					ep.Use(recordingLayer(l, h.decisions))
				}
				if opts.register != nil {
					opts.register(name, ep, dispatch)
				}
				status := opts.routeStatus
				if status == 0 {
					status = nethttp.StatusNoContent
				}
				ep.Route(nethttp.MethodGet, route, func(c *gin.Context) {
					h.reached.inc()
					c.Status(status)
				})
				return nil
			}
			if err := install(guardedEndpoint, "/things"); err != nil {
				return err
			}
			for _, name := range opts.extraEndpoints {
				if err := install(name, "/"+name+"/things"); err != nil {
					return err
				}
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
		runErr = reg.Run(ctx)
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

	h.addr, h.chain = logs.listed()
	if h.addr == "" {
		t.Fatal("the entry point wrote no record of the address it bound")
	}
	return h
}

func recordingLayer(l *limiter, made *decisions) speedhttp.Middleware {
	mw := l.middleware(guardedEndpoint)
	mw.Handler = func(c *gin.Context) {
		ctx := c.Request.Context()
		id, identified := authn.FromContext(ctx)
		entry, recorded := speedhttp.EntryOf(ctx)
		d := l.decide(c, guardedEndpoint, id, identified, entry, recorded)
		l.signal.settle(d)
		made.add(d)
	}
	return mw
}

func loadReader(t *testing.T, opts hostOptions) config.Reader {
	t.Helper()
	endpoint := map[string]any{"listener": guardedEndpoint}
	if len(opts.trustedProxies) > 0 {
		endpoint["trusted-proxies"] = opts.trustedProxies
	}
	endpoints := map[string]any{guardedEndpoint: endpoint}
	for _, name := range opts.extraEndpoints {
		endpoints[name] = map[string]any{"listener": guardedEndpoint, "prefixes": []string{"/" + name}}
	}
	body := map[string]any{
		"http": map[string]any{
			"listeners": map[string]any{guardedEndpoint: map[string]any{"address": "127.0.0.1:0"}},
			"endpoints": endpoints,
		},
	}
	var extra []core.Module
	if opts.tenantRoster != nil {
		body["tenant"] = map[string]any{"resolve": map[string]any{
			"endpoints": append([]string{guardedEndpoint}, opts.extraEndpoints...),
			"extractor": "header",
		}}
		extra = append(extra, resolve.Module())
	}
	document, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("marshalling the config document: %v", err)
	}
	return loadDocument(t, document, extra...)
}

func loadDocument(t *testing.T, document []byte, extra ...core.Module) config.Reader {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, document, 0o600); err != nil {
		t.Fatalf("writing the config document: %v", err)
	}
	reg := core.New()
	reg.Register(jsonformat.Module())
	reg.Register(filesource.Module())
	reg.Register(core.Module{
		Name:      "host",
		Resources: []any{config.HostIdentity{Prefix: "RATELIMITTEST", DefaultLocator: "file:" + path}},
	})
	reg.Register(core.Module{Name: speedhttp.ModuleName, Resources: speedhttp.Module().Resources})
	reg.Register(core.Module{Name: ModuleName, Resources: Module().Resources})
	for _, module := range extra {
		reg.Register(core.Module{Name: module.Name, Resources: module.Resources})
	}

	reader, err := config.Load(t.Context(), reg, nil)
	if err != nil {
		t.Fatalf("loading the configuration: %v", err)
	}
	return reader
}

type response struct {
	status int
	header nethttp.Header
	body   string
}

func (h *host) send(t *testing.T, method, path string, header map[string]string) response {
	t.Helper()
	req, err := nethttp.NewRequestWithContext(t.Context(), method, "http://"+h.addr+path, nil)
	if err != nil {
		t.Fatalf("building the request: %v", err)
	}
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

func (h *host) get(t *testing.T, path string) response {
	t.Helper()
	return h.send(t, nethttp.MethodGet, path, nil)
}

// dispatchTo is a handler that replays the request it is serving to another
// endpoint, as an MCP tool call does.
func dispatchTo(dispatch speedhttp.Dispatcher, endpoint, path string) gin.HandlerFunc {
	return func(c *gin.Context) {
		req := c.Request.Clone(c.Request.Context())
		req.URL = &url.URL{Path: path}
		if err := dispatch.Dispatch(c.Request.Context(), endpoint, c.Writer, req); err != nil {
			speedhttp.Fail(c, speedhttp.Problem{Status: nethttp.StatusInternalServerError})
		}
	}
}

// bufferedDispatch replays the request it is serving to another endpoint,
// discards the replay's answer and answers 200 itself, as an MCP tool call does.
func bufferedDispatch(dispatch speedhttp.Dispatcher, endpoint, path string) gin.HandlerFunc {
	return func(c *gin.Context) {
		req := c.Request.Clone(c.Request.Context())
		req.URL = &url.URL{Path: path}
		rec := httptest.NewRecorder()
		if err := dispatch.Dispatch(c.Request.Context(), endpoint, rec, req); err != nil {
			speedhttp.Fail(c, speedhttp.Problem{Status: nethttp.StatusInternalServerError})
			return
		}
		c.Status(nethttp.StatusOK)
	}
}

func requireProblem(t *testing.T, got response, status int) {
	t.Helper()
	if got.status != status {
		t.Fatalf("the response is %d, want %d (body %q)", got.status, status, got.body)
	}
	if ct := got.header.Get("Content-Type"); ct != "application/problem+json" {
		t.Fatalf("the response's media type is %q, want application/problem+json", ct)
	}
	var members map[string]any
	if err := json.Unmarshal([]byte(got.body), &members); err != nil {
		t.Fatalf("the response body %q is not a JSON object: %v", got.body, err)
	}
	want := map[string]any{
		"type":   "about:blank",
		"title":  nethttp.StatusText(status),
		"status": float64(status),
	}
	if len(members) != len(want) {
		t.Fatalf("the response body is %v, want exactly %v", members, want)
	}
	for k, v := range want {
		if members[k] != v {
			t.Fatalf("the response body is %v, want %s = %v", members, k, v)
		}
	}
}

func requireRetryAfter(t *testing.T, got response) int {
	t.Helper()
	raw := got.header.Get("Retry-After")
	seconds, err := strconv.Atoi(raw)
	if err != nil || seconds < 1 {
		t.Fatalf("Retry-After is %q, want a whole number of seconds, at least 1", raw)
	}
	return seconds
}

func requireThrottledProblem(t *testing.T, got response) {
	t.Helper()
	if got.status != nethttp.StatusTooManyRequests {
		t.Fatalf("the response is %d, want 429 (body %q)", got.status, got.body)
	}
	if ct := got.header.Get("Content-Type"); ct != "application/problem+json" {
		t.Fatalf("the response's media type is %q, want application/problem+json", ct)
	}
	var members map[string]any
	if err := json.Unmarshal([]byte(got.body), &members); err != nil {
		t.Fatalf("the response body %q is not a JSON object: %v", got.body, err)
	}
	want := map[string]any{
		"type":   typePrefix + "throttled",
		"title":  nethttp.StatusText(nethttp.StatusTooManyRequests),
		"status": float64(nethttp.StatusTooManyRequests),
	}
	if len(members) != len(want) {
		t.Fatalf("the response body is %v, want exactly %v", members, want)
	}
	for k, v := range want {
		if members[k] != v {
			t.Fatalf("the response body is %v, want %s = %v", members, k, v)
		}
	}
}

type capturingResponder struct {
	mu       sync.Mutex
	problems []speedhttp.Problem
}

const customMediaType = "application/x.test-error+json"

func (r *capturingResponder) RespondError(w nethttp.ResponseWriter, _ *nethttp.Request, p speedhttp.Problem) {
	r.mu.Lock()
	r.problems = append(r.problems, p)
	r.mu.Unlock()
	w.Header().Set("Content-Type", customMediaType)
	w.WriteHeader(p.Status)
	_, _ = w.Write([]byte(`{"code":` + strconv.Itoa(p.Status) + `}`))
}

func (r *capturingResponder) handed() []speedhttp.Problem {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]speedhttp.Problem(nil), r.problems...)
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

// rosterStub answers the one lookup the resolving layer makes on a request.
type rosterStub struct {
	tenant.Catalog
	byName func(string) (tenant.Tenant, bool)
}

func (s rosterStub) ByName(_ context.Context, name string) (tenant.Tenant, bool, error) {
	found, ok := s.byName(name)
	return found, ok, nil
}

type standInLogger struct{ logs *entryRecorder }

func (l standInLogger) Named(string) *slog.Logger { return slog.New(l.logs) }
func (standInLogger) Redaction() log.Redaction    { return noRedaction{} }

var _ log.Logger = standInLogger{}

type noRedaction struct{}

func (noRedaction) AddKeys(...string)              {}
func (noRedaction) AddPattern(string, log.Matcher) {}

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// TestADerivedRequestThroughAGuardedEntryEndpointReachesTheTarget checks that a
// replayed request whose entry endpoint is guarded is served by the target and
// counted once, under the entry endpoint.
func TestADerivedRequestThroughAGuardedEntryEndpointReachesTheTarget(t *testing.T) {
	counters := newFakeKV()
	l := pinned("mcp", "api")
	l.counters = counters
	l.store = &fakeStore{values: map[string]any{windowPath: time.Minute, limitPath: 10}}
	h := startHost(t, hostOptions{
		limiter:        l,
		viaModule:      true,
		extraEndpoints: []string{"mcp", "api"},
		register: func(name string, ep speedhttp.Endpoint, dispatch speedhttp.Dispatcher) {
			if name != "mcp" {
				return
			}
			ep.Route(nethttp.MethodGet, "/mcp/replay", dispatchTo(dispatch, "api", "/api/things"))
		},
	})

	if got := h.send(t, nethttp.MethodGet, "/mcp/replay", as(ordinaryCaller)); got.status != nethttp.StatusNoContent {
		t.Fatalf("the replayed request was answered %d, want the target route's 204 (body %q)", got.status, got.body)
	}
	key := callerKey(t, ordinaryCaller)
	if got := counters.value(countKey("mcp", "", key, windowIndex())); got != 1 {
		t.Errorf("the mcp window holds %v, want the one entry request", got)
	}
	if got := counters.value(countKey("api", "", key, windowIndex())); got != 0 {
		t.Errorf("the api window holds %v, want the replayed request to pass uncounted", got)
	}
	if got := counters.size(); got != 1 {
		t.Errorf("the store holds %d keys, want one", got)
	}
}

// TestAToolCallCountsOnceUnderItsEntryEndpoint checks that a replayed call with
// both endpoints guarded counts once under the entry endpoint and its tenant.
func TestAToolCallCountsOnceUnderItsEntryEndpoint(t *testing.T) {
	counters := newFakeKV()
	l := pinned("mcp", "api")
	l.counters = counters
	l.store = &fakeStore{values: map[string]any{windowPath: time.Minute, limitPath: 100}}
	h := startHost(t, hostOptions{
		limiter:        l,
		viaModule:      true,
		extraEndpoints: []string{"mcp", "api"},
		register: func(name string, ep speedhttp.Endpoint, dispatch speedhttp.Dispatcher) {
			if name == "mcp" {
				ep.Route(nethttp.MethodGet, "/mcp/replay", dispatchTo(dispatch, "api", "/api/things"))
			}
		},
	})

	if got := h.send(t, nethttp.MethodGet, "/mcp/replay", as(boundCaller)); got.status != nethttp.StatusNoContent {
		t.Fatalf("the tool call was answered %d, want the target route's 204 (body %q)", got.status, got.body)
	}
	key := callerKey(t, boundCaller)
	if got := counters.value(countKey("mcp", boundTenant, key, windowIndex())); got != 1 {
		t.Errorf("the (mcp, acme) window holds %v, want the one tool call, not two", got)
	}
	if got := counters.value(countKey("api", boundTenant, key, windowIndex())); got != 0 {
		t.Errorf("the (api, acme) window holds %v, want the replay to pass uncounted", got)
	}
	if got := counters.value(countKey("mcp", "", key, windowIndex())); got != 0 {
		t.Errorf("the (mcp, tenantless) window holds %v, want nothing", got)
	}
	if got := counters.size(); got != 1 {
		t.Errorf("the store holds %d keys, want one", got)
	}
}

// TestAReplayFromAnUnguardedEntryEndpointCountsUnderThatEndpoint checks the
// reverse case: the target's layer counts the replay once, under the entry
// endpoint's name and the replay's own tenant.
func TestAReplayFromAnUnguardedEntryEndpointCountsUnderThatEndpoint(t *testing.T) {
	counters := newFakeKV()
	l := pinned("api")
	l.counters = counters
	l.store = &fakeStore{values: map[string]any{windowPath: time.Minute, limitPath: 100}}
	h := startHost(t, hostOptions{
		limiter:        l,
		viaModule:      true,
		extraEndpoints: []string{"mcp", "api"},
		register: func(name string, ep speedhttp.Endpoint, dispatch speedhttp.Dispatcher) {
			if name == "mcp" {
				ep.Route(nethttp.MethodGet, "/mcp/replay", dispatchTo(dispatch, "api", "/api/things"))
			}
		},
	})

	if got := h.send(t, nethttp.MethodGet, "/mcp/replay", as(boundCaller)); got.status != nethttp.StatusNoContent {
		t.Fatalf("the replayed request was answered %d, want the target route's 204 (body %q)", got.status, got.body)
	}
	key := callerKey(t, boundCaller)
	if got := counters.value(countKey("mcp", boundTenant, key, windowIndex())); got != 1 {
		t.Errorf("the (mcp, acme) window holds %v, want the replay counted once under the entry endpoint", got)
	}
	if got := counters.value(countKey("api", boundTenant, key, windowIndex())); got != 0 {
		t.Errorf("the (api, acme) window holds %v, want nothing: the count follows the entry endpoint", got)
	}
	if got := counters.size(); got != 1 {
		t.Errorf("the store holds %d keys, want one", got)
	}
}
