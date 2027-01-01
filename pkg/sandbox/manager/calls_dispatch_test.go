package manager

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/vislake/speed/pkg/clock/clocktest"
	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/sandbox"
	"github.com/vislake/speed/pkg/sandbox/internal/wire"
	"github.com/vislake/speed/pkg/tenant"
)

// handledCall is what a stubCallHandler saw in one call.
type handledCall struct {
	ctx       context.Context
	sandboxID string
	request   []byte
}

// stubCallHandler is a sandbox.CallHandler that records its calls and answers
// with fn.
type stubCallHandler struct {
	service string
	fn      func(ctx context.Context, sandboxID string, request []byte) ([]byte, error)

	mu   sync.Mutex
	seen []handledCall
}

func (h *stubCallHandler) Service() string { return h.service }

func (h *stubCallHandler) HandleCall(ctx context.Context, sandboxID string, request []byte) ([]byte, error) {
	h.mu.Lock()
	h.seen = append(h.seen, handledCall{ctx: ctx, sandboxID: sandboxID, request: request})
	h.mu.Unlock()
	if h.fn == nil {
		return nil, nil
	}
	return h.fn(ctx, sandboxID, request)
}

func (h *stubCallHandler) calls() []handledCall {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]handledCall(nil), h.seen...)
}

// enterCatalog delegates to a real catalog, records each EnterRegistered and
// fails it when fail is set.
type enterCatalog struct {
	tenant.Catalog
	mu      sync.Mutex
	fail    error
	entered []tenant.ID
}

func (c *enterCatalog) EnterRegistered(ctx context.Context, id tenant.ID) (context.Context, error) {
	c.mu.Lock()
	c.entered = append(c.entered, id)
	fail := c.fail
	c.mu.Unlock()
	if fail != nil {
		return ctx, fail
	}
	return c.Catalog.EnterRegistered(ctx, id)
}

func (c *enterCatalog) enteredIDs() []tenant.ID {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]tenant.ID(nil), c.entered...)
}

// dispatchRig is a manager with just what dispatchCall reads, over a real
// tenant catalog with the tenant of ref registered.
type dispatchRig struct {
	m       *manager
	tun     *fakeTunables
	manual  *clocktest.Manual
	logs    *leaseLogs
	catalog *enterCatalog
	roster  tenant.Catalog
	ref     sandboxRef
}

func newDispatchRig(t *testing.T, handlers ...sandbox.CallHandler) *dispatchRig {
	t.Helper()
	database := openSandboxDatabase(t, engines[0])
	database.enter(t, string(tablesTestTenant))
	r := &dispatchRig{
		tun:     newFakeTunables(),
		manual:  clocktest.New(testEpoch),
		logs:    &leaseLogs{},
		catalog: &enterCatalog{Catalog: database.roster},
		roster:  database.roster,
		ref:     sandboxRef{TenantID: string(tablesTestTenant), ID: "sbx-1"},
	}
	byService := make(map[string]sandbox.CallHandler, len(handlers))
	for _, h := range handlers {
		byService[h.Service()] = h
	}
	r.m = &manager{
		tunables:     r.tun,
		clock:        r.manual,
		logger:       slog.New(slog.NewTextHandler(r.logs, nil)),
		catalog:      r.catalog,
		callHandlers: byService,
	}
	return r
}

// dispatch sends one request through dispatchCall and decodes the reply, which
// must carry the request's ID.
func (r *dispatchRig) dispatch(t *testing.T, callLimit int64, req wire.CallRequest) wire.CallReply {
	t.Helper()
	return r.dispatchWith(t, t.Context(), callLimit, req)
}

func (r *dispatchRig) dispatchWith(t *testing.T, ctx context.Context, callLimit int64,
	req wire.CallRequest,
) wire.CallReply {
	t.Helper()
	payload, err := r.m.dispatchCall(ctx, r.ref, callLimit, req)
	if err != nil {
		t.Fatalf("dispatchCall: %v", err)
	}
	reply, err := wire.DecodeCallReply(payload)
	if err != nil {
		t.Fatalf("decoding the reply: %v", err)
	}
	if reply.ID != req.ID {
		t.Fatalf("reply ID = %d, want %d", reply.ID, req.ID)
	}
	return reply
}

func echoHandler(service string) *stubCallHandler {
	return &stubCallHandler{service: service, fn: func(_ context.Context, _ string, request []byte) ([]byte, error) {
		return request, nil
	}}
}

// TestCallDispatchCarriesSandboxAndTenant checks that the handler gets the
// sandbox the call came from, never one named in the request body, a context
// that belongs to the sandbox's tenant and derives from the dispatching
// context, and the request body as the answer's source; a dispatching context
// of another tenant does not change the tenant the handler gets.
func TestCallDispatchCarriesSandboxAndTenant(t *testing.T) {
	h := echoHandler("files")
	r := newDispatchRig(t, h)
	type ctxKey struct{}
	ctx := context.WithValue(t.Context(), ctxKey{}, "kept")
	body := []byte(`{"sandbox_id":"sbx-other"}`)
	reply := r.dispatchWith(t, ctx, 1<<20, wire.CallRequest{ID: 7, Service: "files", Body: body})
	if reply.Code != wire.CallCodeOK || string(reply.Body) != string(body) {
		t.Fatalf("reply = code %d body %q cause %q, want the handler's answer", reply.Code, reply.Body, reply.Cause)
	}
	seen := h.calls()
	if len(seen) != 1 {
		t.Fatalf("handler called %d times, want once", len(seen))
	}
	if seen[0].sandboxID != "sbx-1" {
		t.Errorf("handler sandbox ID = %q, want the sandbox the call came from", seen[0].sandboxID)
	}
	if got, ok := tenant.FromContext(seen[0].ctx); !ok || got != tablesTestTenant {
		t.Errorf("handler tenant = %q, %v, want %q", got, ok, tablesTestTenant)
	}
	if seen[0].ctx.Value(ctxKey{}) != "kept" {
		t.Error("handler context does not derive from the dispatching context")
	}
	if got := r.catalog.enteredIDs(); len(got) != 1 || got[0] != tablesTestTenant {
		t.Errorf("EnterRegistered saw %v, want the row's tenant once", got)
	}

	other := tenant.ID("globex")
	if err := r.roster.Put(t.Context(), tenant.Tenant{ID: other, Name: string(other), Status: tenant.StatusActive}); err != nil {
		t.Fatalf("registering tenant %q: %v", other, err)
	}
	otherCtx, err := r.roster.Enter(t.Context(), other)
	if err != nil {
		t.Fatalf("entering tenant %q: %v", other, err)
	}
	if reply = r.dispatchWith(t, otherCtx, 1<<20, wire.CallRequest{ID: 8, Service: "files", Body: body}); reply.Code != wire.CallCodeOK {
		t.Fatalf("reply under another tenant's context = code %d cause %q, want served", reply.Code, reply.Cause)
	}
	if seen = h.calls(); len(seen) != 2 {
		t.Fatalf("handler called %d times, want twice", len(seen))
	}
	if got, ok := tenant.FromContext(seen[1].ctx); !ok || got != tablesTestTenant {
		t.Errorf("handler tenant under a dispatching context of %q = %q, %v, want the row's tenant %q",
			other, got, ok, tablesTestTenant)
	}
}

// TestCallUnknownService68 checks that a service no handler takes is answered
// with code 68 and a cause that does not echo the request.
func TestCallUnknownService68(t *testing.T) {
	h := echoHandler("files")
	r := newDispatchRig(t, h)
	reply := r.dispatch(t, 1<<20, wire.CallRequest{ID: 3, Service: "no-such-service", Body: []byte("payload")})
	if reply.Code != wire.CallCodeNoHandler {
		t.Fatalf("code = %d, want %d", reply.Code, wire.CallCodeNoHandler)
	}
	if reply.Cause == "" || strings.Contains(reply.Cause, "no-such-service") || strings.Contains(reply.Cause, "payload") {
		t.Errorf("cause = %q, want fixed text that echoes nothing of the request", reply.Cause)
	}
	if len(h.calls()) != 0 {
		t.Error("a handler of another service was called")
	}
}

// TestCallTimeout checks that a handler still running when call-timeout passes
// on the manager's clock is answered with code 1 and has its context cancelled
// with the timeout as cause.
func TestCallTimeout(t *testing.T) {
	cause := make(chan error, 1)
	h := &stubCallHandler{service: "slow", fn: func(ctx context.Context, _ string, _ []byte) ([]byte, error) {
		<-ctx.Done()
		cause <- context.Cause(ctx)
		return nil, ctx.Err()
	}}
	r := newDispatchRig(t, h)
	replies := make(chan wire.CallReply, 1)
	go func() {
		payload, err := r.m.dispatchCall(t.Context(), r.ref, 1<<20, wire.CallRequest{ID: 9, Service: "slow"})
		if err != nil {
			t.Errorf("dispatchCall: %v", err)
		}
		reply, err := wire.DecodeCallReply(payload)
		if err != nil {
			t.Errorf("decoding the reply: %v", err)
		}
		replies <- reply
	}()
	leaseEventually(t, "the handler's timer", func() bool { return r.manual.Waiters() >= 1 })
	r.manual.Advance(r.tun.CallTimeout)
	var reply wire.CallReply
	select {
	case reply = <-replies:
	case <-time.After(coretest.Scale(20 * time.Second)):
		t.Fatal("timed out waiting for the reply after call-timeout passed")
	}
	if reply.Code != wire.CallCodeFailed || reply.Cause != causeCallTimeout {
		t.Errorf("reply = code %d cause %q, want code 1 and the timeout cause", reply.Code, reply.Cause)
	}
	select {
	case got := <-cause:
		if !errors.Is(got, errCallTimeout) {
			t.Errorf("handler context cause = %v, want errCallTimeout", got)
		}
	case <-time.After(coretest.Scale(20 * time.Second)):
		t.Fatal("timed out waiting for the handler to see its context end")
	}
}

// TestCallLimitRecounted checks that a request is measured against the smaller
// of the connection's limit and the call-limit now in force, so a change of the
// setting between two requests takes effect at once and the handler is not
// called for a request that is over.
func TestCallLimitRecounted(t *testing.T) {
	cases := []struct {
		name    string
		setting int64
		initial int64
		body    int
		over    bool
	}{
		{"inside both", 200, 100, 50, false},
		{"at the smaller limit", 200, 100, 100, false},
		{"over the connection's limit, inside the setting", 200, 100, 150, true},
		{"over the setting, inside the connection's limit", 50, 100, 60, true},
		{"inside both after the setting dropped", 50, 100, 40, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := &stubCallHandler{service: "files"}
			r := newDispatchRig(t, h)
			r.tun.CallLimit = c.setting
			reply := r.dispatch(t, c.initial, wire.CallRequest{ID: 1, Service: "files", Body: make([]byte, c.body)})
			if c.over {
				if reply.Code != wire.CallCodeFailed || reply.Cause != causeRequestOver {
					t.Errorf("reply = code %d cause %q, want code 1 for an oversized request", reply.Code, reply.Cause)
				}
				if len(h.calls()) != 0 {
					t.Error("the handler was called for an oversized request")
				}
				return
			}
			if reply.Code != wire.CallCodeOK || len(h.calls()) != 1 {
				t.Errorf("reply = code %d cause %q, handler calls %d, want it served", reply.Code, reply.Cause, len(h.calls()))
			}
		})
	}
	t.Run("a setting lowered between two requests applies to the second", func(t *testing.T) {
		h := &stubCallHandler{service: "files"}
		r := newDispatchRig(t, h)
		req := wire.CallRequest{ID: 1, Service: "files", Body: make([]byte, 60)}
		if reply := r.dispatch(t, 100, req); reply.Code != wire.CallCodeOK {
			t.Fatalf("first reply = code %d cause %q, want served", reply.Code, reply.Cause)
		}
		r.tun.CallLimit = 50
		if reply := r.dispatch(t, 100, req); reply.Code != wire.CallCodeFailed {
			t.Errorf("second reply code = %d, want 1 after the setting dropped", reply.Code)
		}
		if got := len(h.calls()); got != 1 {
			t.Errorf("handler calls = %d, want only the first request", got)
		}
	})
}

// TestCallHandlerErrorAndPanicAnswer1 checks that a handler's error becomes the
// cause as its text, a long cause is cut at a character boundary, a panic is
// answered without its value and logged without the request, and a nil answer
// is an empty successful one.
func TestCallHandlerErrorAndPanicAnswer1(t *testing.T) {
	t.Run("error text is the cause", func(t *testing.T) {
		h := &stubCallHandler{service: "files", fn: func(context.Context, string, []byte) ([]byte, error) {
			return []byte("ignored"), errors.New("disk is full")
		}}
		reply := newDispatchRig(t, h).dispatch(t, 1<<20, wire.CallRequest{ID: 1, Service: "files"})
		if reply.Code != wire.CallCodeFailed || reply.Cause != "disk is full" || len(reply.Body) != 0 {
			t.Errorf("reply = code %d cause %q body %q, want code 1 with the error text", reply.Code, reply.Cause, reply.Body)
		}
	})
	t.Run("long cause is cut at a character boundary", func(t *testing.T) {
		long := strings.Repeat("世", wire.MaxCallCause)
		h := &stubCallHandler{service: "files", fn: func(context.Context, string, []byte) ([]byte, error) {
			return nil, errors.New(long)
		}}
		reply := newDispatchRig(t, h).dispatch(t, 1<<20, wire.CallRequest{ID: 1, Service: "files"})
		if len(reply.Cause) == 0 || len(reply.Cause) > wire.MaxCallCause {
			t.Fatalf("cause is %d bytes, want 1 to %d", len(reply.Cause), wire.MaxCallCause)
		}
		if !utf8.ValidString(reply.Cause) || !strings.HasPrefix(long, reply.Cause) {
			t.Error("the cut cause is not a valid prefix of the error text")
		}
		if len(reply.Cause) < wire.MaxCallCause-utf8.UTFMax {
			t.Errorf("cause is %d bytes, cut further than a character boundary needs", len(reply.Cause))
		}
	})
	t.Run("an invalid error text is made valid", func(t *testing.T) {
		h := &stubCallHandler{service: "files", fn: func(context.Context, string, []byte) ([]byte, error) {
			return nil, errors.New("bad \xff byte")
		}}
		reply := newDispatchRig(t, h).dispatch(t, 1<<20, wire.CallRequest{ID: 1, Service: "files"})
		if !utf8.ValidString(reply.Cause) {
			t.Errorf("cause %q is not valid UTF-8", reply.Cause)
		}
	})
	t.Run("panic is answered with a fixed cause and logged", func(t *testing.T) {
		h := &stubCallHandler{service: "files", fn: func(context.Context, string, []byte) ([]byte, error) {
			panic("secret-panic-value")
		}}
		r := newDispatchRig(t, h)
		reply := r.dispatch(t, 1<<20, wire.CallRequest{ID: 1, Service: "files", Body: []byte("request-body-text")})
		if reply.Code != wire.CallCodeFailed || reply.Cause == "" || strings.Contains(reply.Cause, "secret-panic-value") {
			t.Errorf("reply = code %d cause %q, want code 1 with a fixed cause", reply.Code, reply.Cause)
		}
		logged := r.logs.String()
		if !strings.Contains(logged, "level=ERROR") || !strings.Contains(logged, "secret-panic-value") {
			t.Errorf("log = %q, want an Error line with the panic value", logged)
		}
		if strings.Contains(logged, "request-body-text") {
			t.Errorf("log = %q, must not carry the request", logged)
		}
	})
	t.Run("nil answer is an empty success", func(t *testing.T) {
		h := &stubCallHandler{service: "files"}
		reply := newDispatchRig(t, h).dispatch(t, 1<<20, wire.CallRequest{ID: 1, Service: "files"})
		if reply.Code != wire.CallCodeOK || len(reply.Body) != 0 {
			t.Errorf("reply = code %d body %q cause %q, want an empty success", reply.Code, reply.Body, reply.Cause)
		}
	})
}

// TestCallReplyTooLargeAnswers1 checks that an answer over the connection's
// limit is replaced by code 1, and one exactly at it is passed on.
func TestCallReplyTooLargeAnswers1(t *testing.T) {
	size := 0
	h := &stubCallHandler{service: "files", fn: func(context.Context, string, []byte) ([]byte, error) {
		return make([]byte, size), nil
	}}
	r := newDispatchRig(t, h)
	size = 100
	if reply := r.dispatch(t, 100, wire.CallRequest{ID: 1, Service: "files"}); reply.Code != wire.CallCodeOK || len(reply.Body) != 100 {
		t.Errorf("answer at the limit: code %d, %d bytes, want it passed on", reply.Code, len(reply.Body))
	}
	size = 101
	reply := r.dispatch(t, 100, wire.CallRequest{ID: 2, Service: "files"})
	if reply.Code != wire.CallCodeFailed || reply.Cause != causeReplyOver || len(reply.Body) != 0 {
		t.Errorf("reply = code %d cause %q, %d body bytes, want code 1 for an oversized answer", reply.Code, reply.Cause, len(reply.Body))
	}
}

// TestCallDisabledAndDeletedTenantStillServed checks that a sandbox whose tenant
// is disabled or deleted is still served, and that a tenant the catalog refuses
// is answered with code 1 without calling the handler.
func TestCallDisabledAndDeletedTenantStillServed(t *testing.T) {
	serve := func(t *testing.T, r *dispatchRig, h *stubCallHandler) {
		t.Helper()
		reply := r.dispatch(t, 1<<20, wire.CallRequest{ID: 1, Service: "files", Body: []byte("x")})
		if reply.Code != wire.CallCodeOK {
			t.Fatalf("reply = code %d cause %q, want served", reply.Code, reply.Cause)
		}
		seen := h.calls()
		if len(seen) != 1 {
			t.Fatalf("handler called %d times, want once", len(seen))
		}
		if got, ok := tenant.FromContext(seen[0].ctx); !ok || got != tablesTestTenant {
			t.Errorf("handler tenant = %q, %v, want %q", got, ok, tablesTestTenant)
		}
	}
	t.Run("disabled", func(t *testing.T) {
		h := echoHandler("files")
		r := newDispatchRig(t, h)
		if err := r.roster.SetStatus(t.Context(), tablesTestTenant, tenant.StatusDisabled); err != nil {
			t.Fatalf("disabling the tenant: %v", err)
		}
		serve(t, r, h)
	})
	t.Run("deleted", func(t *testing.T) {
		h := echoHandler("files")
		r := newDispatchRig(t, h)
		if err := r.roster.Delete(t.Context(), tablesTestTenant); err != nil {
			t.Fatalf("deleting the tenant: %v", err)
		}
		serve(t, r, h)
	})
	t.Run("refused by the catalog", func(t *testing.T) {
		h := echoHandler("files")
		r := newDispatchRig(t, h)
		r.catalog.fail = tenant.ErrInvalidTenant
		reply := r.dispatch(t, 1<<20, wire.CallRequest{ID: 1, Service: "files"})
		if reply.Code != wire.CallCodeFailed || reply.Cause != causeTenantUnknown {
			t.Errorf("reply = code %d cause %q, want code 1 for an unregistered tenant", reply.Code, reply.Cause)
		}
		if len(h.calls()) != 0 {
			t.Error("the handler was called for a tenant the catalog refused")
		}
		if !strings.Contains(r.logs.String(), "level=ERROR") {
			t.Errorf("log = %q, want an Error line", r.logs.String())
		}
	})
}

// TestCallTenantNotEnteredUnderACancelledContextIsLoggedAtDebug checks that a
// tenant the catalog cannot enter because the connection's context was
// cancelled is still answered with code 1 and logged at Debug, while a passed
// deadline, a failing catalog and a cancellation error under a live context are
// still logged at Error.
func TestCallTenantNotEnteredUnderACancelledContextIsLoggedAtDebug(t *testing.T) {
	check := func(ctx context.Context, fail error, level string) {
		t.Helper()
		h := echoHandler("files")
		r := newDispatchRig(t, h)
		r.m.logger = slog.New(slog.NewTextHandler(r.logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
		r.catalog.fail = cmp.Or(fail, ctx.Err())
		reply := r.dispatchWith(t, ctx, 1<<20, wire.CallRequest{ID: 1, Service: "files"})
		if reply.Code != wire.CallCodeFailed || reply.Cause != causeTenantUnknown {
			t.Errorf("reply = code %d cause %q, want code 1 for a tenant not entered", reply.Code, reply.Cause)
		}
		if len(h.calls()) != 0 {
			t.Error("the handler was called for a tenant not entered")
		}
		if out := r.logs.String(); strings.Count(out, "\n") != 1 || !strings.Contains(out, "level="+level) ||
			!strings.Contains(out, "sandbox call tenant not entered") {
			t.Errorf("with %v and %v the log is %q, want one %s line", ctx.Err(), fail, out, level)
		}
	}
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	expired, stop := context.WithDeadline(t.Context(), time.Unix(0, 0))
	defer stop()
	check(cancelled, nil, "DEBUG")
	check(expired, nil, "ERROR")
	check(t.Context(), errors.New("the roster is down"), "ERROR")
	check(t.Context(), fmt.Errorf("a roster read: %w", context.Canceled), "ERROR")
}
