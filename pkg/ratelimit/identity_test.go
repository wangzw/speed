package ratelimit

import (
	"context"
	nethttp "net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/authntest"
	speedhttp "github.com/vislake/speed/pkg/http"
	"github.com/vislake/speed/pkg/settings"
	"github.com/vislake/speed/pkg/tenant"
)

const (
	callerHeader = "X-Test-Caller"

	ordinaryCaller      = "ordinary"
	otherCaller         = "other"
	victimCaller        = "victim"
	operatorCaller      = "operator"
	impersonationCaller = "impersonation"
	boundCaller         = "bound"
)

const boundTenant = "acme"

const (
	otherAccount    authn.AccountID = "other-account"
	victimAccount   authn.AccountID = "victim-account"
	operatorAccount authn.AccountID = "operator-account"
)

const impersonationSession authn.SessionID = "0190f3b2-8f3a-7c3e-9d11-5b6f2a1c4e77"

const impersonationScope = "acme"

var callers = map[string][]authntest.Option{
	ordinaryCaller: nil,
	otherCaller:    {authntest.WithAccount(otherAccount)},
	victimCaller:   {authntest.WithAccount(victimAccount)},
	operatorCaller: {authntest.WithAccount(operatorAccount)},
	impersonationCaller: {
		authntest.WithAccount(victimAccount),
		authntest.WithActor(operatorAccount),
		authntest.WithSession(impersonationSession),
		authntest.WithScope(impersonationScope),
	},
	boundCaller: {authntest.WithBoundTenant(boundTenant)},
}

func identityOf(t testing.TB, opts ...authntest.Option) authn.Identity {
	t.Helper()
	id, ok := authn.FromContext(authntest.Context(t, context.Background(), opts...))
	if !ok {
		t.Fatal("authntest.Context left no identity in the context")
	}
	return id
}

func callerKey(t testing.TB, name string) string {
	t.Helper()
	opts, ok := callers[name]
	if !ok {
		t.Fatalf("no caller is named %q", name)
	}
	return identityOf(t, opts...).Key()
}

func accountKey(t testing.TB) string {
	t.Helper()
	return callerKey(t, ordinaryCaller)
}

func checkCallers(t testing.TB) {
	t.Helper()
	for name := range callers {
		callerKey(t, name)
	}
}

func stampingLayer(t testing.TB) speedhttp.Middleware {
	return speedhttp.Middleware{
		Name:  "stand-in.identity",
		Stage: speedhttp.StageIdentify,
		Handler: func(c *gin.Context) {
			if _, anonymous := c.Request.Header[anonymousHeader]; anonymous {
				c.Next()
				return
			}
			name := c.GetHeader(callerHeader)
			if name == "" {
				name = ordinaryCaller
			}
			opts, ok := callers[name]
			if !ok {
				t.Errorf("a request names the caller %q, which no case declares", name)
				c.AbortWithStatus(nethttp.StatusInternalServerError)
				return
			}
			c.Request = c.Request.WithContext(authntest.Context(t, c.Request.Context(), opts...))
			c.Next()
		},
	}
}

func as(name string) map[string]string { return map[string]string{callerHeader: name} }

func windowIndex() int64 { return pinnedAt.UnixNano() / int64(time.Minute) }

// TestTheLayerCountsARequestUnderTheKeyOfTheIdentityItCarries checks that two
// callers each spend a count of their own.
func TestTheLayerCountsARequestUnderTheKeyOfTheIdentityItCarries(t *testing.T) {
	counters := newFakeKV()
	l := pinned("public")
	l.counters = counters
	l.store = &fakeStore{values: map[string]any{windowPath: time.Minute, limitPath: 1}}
	h := startHost(t, hostOptions{limiter: l, viaModule: true})

	if got := h.send(t, nethttp.MethodGet, "/things", as(ordinaryCaller)); got.status != nethttp.StatusNoContent {
		t.Fatalf("the first request of one caller was answered %d, want the route's 204", got.status)
	}
	if got := h.send(t, nethttp.MethodGet, "/things", as(otherCaller)); got.status != nethttp.StatusNoContent {
		t.Fatalf("the first request of another caller was answered %d, want the route's 204: the count is not per identity", got.status)
	}
	requireThrottledProblem(t, h.send(t, nethttp.MethodGet, "/things", as(ordinaryCaller)))

	if got := counters.value(countKey(guardedEndpoint, "", callerKey(t, ordinaryCaller), windowIndex())); got != 2 {
		t.Errorf("the first caller's window holds %v, want both of its requests, the refused one included", got)
	}
	if got := counters.value(countKey(guardedEndpoint, "", callerKey(t, otherCaller), windowIndex())); got != 1 {
		t.Errorf("the second caller's window holds %v, want its one request", got)
	}
	if got := counters.size(); got != 2 {
		t.Errorf("the store holds %d keys, want one per caller", got)
	}
}

// TestAnImpersonationIsCountedUnderTheActorAndNotTheImpersonatedAccount checks
// that an impersonation spends the operator's allowance, not the victim's.
func TestAnImpersonationIsCountedUnderTheActorAndNotTheImpersonatedAccount(t *testing.T) {
	impersonation := identityOf(t, callers[impersonationCaller]...)
	if impersonation.Account() != victimAccount || impersonation.Actor() != operatorAccount {
		t.Fatalf("the impersonation is account %q by actor %q, want %q by %q",
			impersonation.Account(), impersonation.Actor(), victimAccount, operatorAccount)
	}
	if impersonation.Key() != string(operatorAccount) {
		t.Fatalf("the impersonation's key is %q, want the actor's account %q", impersonation.Key(), operatorAccount)
	}

	counters := newFakeKV()
	l := pinned("public")
	l.counters = counters
	l.store = &fakeStore{values: map[string]any{windowPath: time.Minute, limitPath: 1}}
	h := startHost(t, hostOptions{limiter: l, viaModule: true})

	if got := h.send(t, nethttp.MethodGet, "/things", as(impersonationCaller)); got.status != nethttp.StatusNoContent {
		t.Fatalf("the impersonation's request was answered %d, want the route's 204", got.status)
	}
	if got := h.send(t, nethttp.MethodGet, "/things", as(victimCaller)); got.status != nethttp.StatusNoContent {
		t.Fatalf("the victim's own request was answered %d, want 204: the impersonation was counted against the victim", got.status)
	}
	requireThrottledProblem(t, h.send(t, nethttp.MethodGet, "/things", as(operatorCaller)))

	if got := counters.value(countKey(guardedEndpoint, "", string(operatorAccount), windowIndex())); got != 2 {
		t.Errorf("the operator's window holds %v, want the impersonation and its own refused request", got)
	}
	if got := counters.value(countKey(guardedEndpoint, "", string(victimAccount), windowIndex())); got != 1 {
		t.Errorf("the victim's window holds %v, want its own request alone", got)
	}
	if got := counters.size(); got != 2 {
		t.Errorf("the store holds %d keys, want one for the operator and one for the victim", got)
	}
}

func decideAs(t testing.TB, l *limiter, ctx context.Context, opts ...authntest.Option) (decision, *gin.Context) {
	t.Helper()
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(nethttp.MethodGet, "/things", nil).
		WithContext(authntest.Context(t, ctx, opts...))
	id, identified := authn.FromContext(c.Request.Context())
	if !identified {
		t.Fatal("authntest.Context left no identity on the request")
	}
	d := l.decide(c, testEndpoint, id, identified, speedhttp.Entry{}, false)
	l.signal.settle(d)
	return d, c
}

type layerRecordingStore struct {
	fakeStore
	layers []settings.Layer
}

func (s *layerRecordingStore) Get(layer settings.Layer, key string, target any) error {
	s.layers = append(s.layers, layer)
	return s.fakeStore.Get(layer, key, target)
}

// TestABoundTenantIsTheTenantSegment checks that a token bound to a tenant counts
// under it and reads its settings row when the request carries no tenant.
func TestABoundTenantIsTheTenantSegment(t *testing.T) {
	counters := newFakeKV()
	store := &layerRecordingStore{fakeStore: fakeStore{values: map[string]any{
		windowPath: time.Minute, limitPath: 10,
	}}}
	l := pinned("public")
	l.counters = counters
	l.store = store

	d, _ := decideAs(t, l, context.Background(), callers[boundCaller]...)
	if d.tripped != "" {
		t.Fatalf("tripped %q", d.tripped)
	}
	if d.tenant != boundTenant {
		t.Fatalf("the tenant segment is %q, want the bound tenant %q", d.tenant, boundTenant)
	}
	if got := counters.value(countKey(guardedEndpoint, boundTenant, callerKey(t, boundCaller), windowIndex())); got != 1 {
		t.Errorf("the bound tenant's window holds %v, want the one request", got)
	}
	if want := settings.ForTenant(boundTenant); !slices.Contains(store.layers, want) {
		t.Errorf("the decision read layers %v, want %v among them", store.layers, want)
	}
}

// TestWithoutATenantOrABoundTenantTheSegmentIsEmpty checks the empty segment and
// the global layer.
func TestWithoutATenantOrABoundTenantTheSegmentIsEmpty(t *testing.T) {
	counters := newFakeKV()
	store := &layerRecordingStore{fakeStore: fakeStore{values: map[string]any{
		windowPath: time.Minute, limitPath: 10,
	}}}
	l := pinned("public")
	l.counters = counters
	l.store = store

	d, _ := decideAs(t, l, context.Background())
	if d.tripped != "" {
		t.Fatalf("tripped %q", d.tripped)
	}
	if d.tenant != "" {
		t.Fatalf("the tenant segment is %q, want empty", d.tenant)
	}
	if got := counters.value(countKey(guardedEndpoint, "", accountKey(t), windowIndex())); got != 1 {
		t.Errorf("the tenantless window holds %v, want the one request", got)
	}
	if !slices.Contains(store.layers, settings.Global()) {
		t.Errorf("the decision read layers %v, want the global layer among them", store.layers)
	}
}

// TestAnImpersonationHasNoTenantSegment checks that an impersonation does not
// count under its scope when the request carries no tenant.
func TestAnImpersonationHasNoTenantSegment(t *testing.T) {
	counters := newFakeKV()
	l := pinned("public")
	l.counters = counters
	l.store = &fakeStore{values: map[string]any{windowPath: time.Minute, limitPath: 10}}

	d, _ := decideAs(t, l, context.Background(), callers[impersonationCaller]...)
	if d.tripped != "" {
		t.Fatalf("tripped %q", d.tripped)
	}
	if d.tenant != "" {
		t.Fatalf("the tenant segment is %q, want empty: an impersonation has no bound tenant", d.tenant)
	}
	if got := counters.value(countKey(guardedEndpoint, "", callerKey(t, impersonationCaller), windowIndex())); got != 1 {
		t.Errorf("the tenantless window holds %v, want the one request", got)
	}
}

// TestABoundTenantWithoutARowReadsTheGlobalRow checks that a bound tenant with no
// settings row falls back to the global row.
func TestABoundTenantWithoutARowReadsTheGlobalRow(t *testing.T) {
	withDeliveredStore(t, func(ctx context.Context, store settings.Store) {
		if err := store.Set(ctx, settings.Write{
			Layer: settings.Global(), Key: limitPath, Value: 1, Actor: "test",
		}); err != nil {
			t.Fatalf("writing the global limit: %v", err)
		}
		l := pinned("public")
		l.counters = newFakeKV()
		l.store = store

		first, _ := decideAs(t, l, context.Background(), callers[boundCaller]...)
		if first.tripped != "" {
			t.Fatalf("the first request tripped %q", first.tripped)
		}
		second, c := decideAs(t, l, context.Background(), callers[boundCaller]...)
		if second.tripped != "" {
			t.Fatalf("the second request tripped %q", second.tripped)
		}
		if got := c.Writer.Status(); got != nethttp.StatusTooManyRequests {
			t.Fatalf("the second request was answered %d, want the global limit of 1", got)
		}
	})
}

// TestATenantContextBeatsTheBoundTenant checks that a request that resolved a
// tenant counts under it rather than under the token's bound tenant.
func TestATenantContextBeatsTheBoundTenant(t *testing.T) {
	counters := newFakeKV()
	l := pinned("public")
	l.counters = counters
	l.store = &fakeStore{values: map[string]any{windowPath: time.Minute, limitPath: 10}}
	h := startHost(t, hostOptions{
		limiter:   l,
		viaModule: true,
		tenantRoster: func(name string) (tenant.Tenant, bool) {
			if name == "acme-name" {
				return tenant.Tenant{ID: "t-acme", Name: "acme-name", Status: tenant.StatusActive}, true
			}
			return tenant.Tenant{}, false
		},
	})

	header := map[string]string{"X-Tenant": "acme-name", callerHeader: boundCaller}
	if got := h.send(t, nethttp.MethodGet, "/things", header); got.status != nethttp.StatusNoContent {
		t.Fatalf("the request was answered %d, want the route's 204 (body %q)", got.status, got.body)
	}
	key := callerKey(t, boundCaller)
	if got := counters.value(countKey(guardedEndpoint, "t-acme", key, windowIndex())); got != 1 {
		t.Errorf("the resolved tenant's window holds %v, want the one request", got)
	}
	if got := counters.value(countKey(guardedEndpoint, boundTenant, key, windowIndex())); got != 0 {
		t.Errorf("the bound tenant's window holds %v, want the resolved tenant to win", got)
	}
}
