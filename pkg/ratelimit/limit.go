package ratelimit

import (
	"context"
	"fmt"
	"math"
	nethttp "net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/clock"
	"github.com/vislake/speed/pkg/core"
	speedhttp "github.com/vislake/speed/pkg/http"
	"github.com/vislake/speed/pkg/kv"
	"github.com/vislake/speed/pkg/settings"
	"github.com/vislake/speed/pkg/tenant"
)

type limiter struct {
	endpoints        []string
	guarded          map[string]struct{}
	addressEndpoints []string
	addressGuarded   map[string]struct{}
	store            settings.Store
	counters         kv.KV
	signal           *signal
	guard            *addressGuard
	limitsCache      endpointLimitsCache

	clock clock.Clock
}

func newLimiter(endpoints, addressEndpoints []string, clk clock.Clock) *limiter {
	return &limiter{
		endpoints:        append([]string(nil), endpoints...),
		guarded:          endpointSet(endpoints),
		addressEndpoints: append([]string(nil), addressEndpoints...),
		addressGuarded:   endpointSet(addressEndpoints),
		signal:           newSignal(clk),
		guard:            newAddressGuard(),
		clock:            clk,
	}
}

// endpointSet indexes a list of endpoint names for membership tests.
func endpointSet(names []string) map[string]struct{} {
	set := make(map[string]struct{}, len(names))
	for _, name := range names {
		set[name] = struct{}{}
	}
	return set
}

func (*limiter) limit() {}

func (l *limiter) wire(reg *core.Registry) error {
	router, err := core.Resolve[speedhttp.Router](reg)
	if err != nil {
		return takeUp("the entry point", err)
	}
	store, err := core.Resolve[settings.Store](reg)
	if err != nil {
		return takeUp("settings", err)
	}
	counters, err := core.Resolve[kv.KV](reg)
	if err != nil {
		return takeUp("the key-value primitives", err)
	}
	l.store = store
	l.counters = counters

	for _, name := range l.endpoints {
		endpoint, err := router.Endpoint(name)
		if err != nil {
			return takeUp("endpoint "+strconv.Quote(name), err)
		}
		endpoint.Use(l.middleware(name))
	}
	for _, name := range l.addressEndpoints {
		endpoint, err := router.Endpoint(name)
		if err != nil {
			return takeUp("endpoint "+strconv.Quote(name), err)
		}
		endpoint.Use(l.addressMiddleware())
	}
	return nil
}

func takeUp(what string, err error) error {
	return fmt.Errorf("%s: taking up %s: %w", ModuleName, what, err)
}

// middleware is the quota layer for one guarded endpoint. It sits in the
// throttling stage, after identity is settled and before recording, and
// Provides carries the Limiter token.
func (l *limiter) middleware(endpoint string) speedhttp.Middleware {
	return speedhttp.Middleware{
		Name:     ModuleName,
		Provides: []core.Token{(*Limiter)(nil)},
		Stage:    speedhttp.StageThrottle,
		Handler:  func(c *gin.Context) { l.handle(c, endpoint) },
	}
}

func (l *limiter) handle(c *gin.Context, endpoint string) {
	ctx := c.Request.Context()
	identity, identified := authn.FromContext(ctx)
	entry, recorded := speedhttp.EntryOf(ctx)
	l.signal.settle(l.decide(c, endpoint, identity, identified, entry, recorded))
}

type decision struct {
	tripped reason

	evaluated []reason

	tenant string
}

// decide hands the request on with c.Next, or refuses it with a 429 and
// Retry-After; every failing path lets it through.
func (l *limiter) decide(c *gin.Context, endpoint string, identity authn.Identity, identified bool, entry speedhttp.Entry, recorded bool) decision {
	counting := endpoint
	if recorded {
		counting = entry.Endpoint
	}
	// A derived request whose entry endpoint was guarded already counted when it
	// entered; counting it again would count one call twice.
	if _, guarded := l.guarded[counting]; recorded && entry.Derived && guarded {
		c.Next()
		return decision{}
	}
	if !identified {
		c.Next()
		return decision{}
	}

	ctx := c.Request.Context()
	tenantSegment := l.scopeOf(ctx, identity)
	d := decision{tenant: tenantSegment}
	window, limit := l.thresholds(counting, tenantSegment, &d)
	if d.tripped != "" {
		c.Next()
		return d
	}

	allowed, retryAfter := l.count(ctx, counting, identity.Key(), tenantSegment, window, limit, &d)
	if d.tripped != "" {
		c.Next()
		return d
	}
	if !allowed {
		c.Header("Retry-After", strconv.Itoa(retryAfter))
		speedhttp.Fail(c, speedhttp.Problem{
			Status: nethttp.StatusTooManyRequests,
			Type:   typePrefix + "throttled",
		})
		return d
	}
	c.Next()
	return d
}

// scopeOf returns the tenant segment a decision counts under: the request's
// tenant, otherwise the identity's bound tenant, otherwise the empty segment.
func (l *limiter) scopeOf(ctx context.Context, identity authn.Identity) string {
	if id, ok := tenant.FromContext(ctx); ok {
		return string(id)
	}
	if bound, ok := identity.BoundTenant(); ok {
		return bound
	}
	return ""
}

// maxWindow is the longest window whose double still fits a time.Duration; a
// larger one writes a counting key with no expiry.
const maxWindow = time.Duration(math.MaxInt64) / 2

func (l *limiter) thresholds(endpoint, tenantID string, d *decision) (time.Duration, int) {
	d.evaluated = append(d.evaluated, reasonThresholdRead)

	layer := settings.Global()
	layers := []settings.Layer{settings.Global()}
	if tenantID != "" {
		layer = settings.ForTenant(tenantID)
		layers = append(layers, layer)
	}

	var window time.Duration
	if err := l.store.Get(layer, windowPath, &window); err != nil {
		d.tripped = reasonThresholdRead
		return 0, 0
	}
	var limit int
	if err := l.store.Get(layer, limitPath, &limit); err != nil {
		d.tripped = reasonThresholdRead
		return 0, 0
	}
	values, err := settings.ReadLayers[string](l.store, endpointLimitsPath, layers...)
	if err != nil {
		d.tripped = reasonThresholdRead
		return 0, 0
	}

	d.evaluated = append(d.evaluated, reasonThresholdDomain)
	global := l.endpointLimits(values[0].Value)
	if !global.ok {
		d.tripped = reasonThresholdDomain
		return 0, 0
	}
	tenant := &endpointLimitsParse{ok: true}
	if len(values) > 1 {
		tenant = l.endpointLimits(values[1].Value)
		if !tenant.ok {
			d.tripped = reasonThresholdDomain
			return 0, 0
		}
	}

	if entry, ok := tenant.entries[endpoint]; ok && entry.limit != 0 {
		limit = entry.limit
	} else if entry, ok := global.entries[endpoint]; ok && entry.limit != 0 {
		limit = entry.limit
	}
	if entry, ok := tenant.entries[endpoint]; ok && entry.window != 0 {
		window = entry.window
	} else if entry, ok := global.entries[endpoint]; ok && entry.window != 0 {
		window = entry.window
	}

	if !windowInDomain(window) || !limitInDomain(limit) {
		d.tripped = reasonThresholdDomain
		return 0, 0
	}
	return window, limit
}

// count decides against the current window's count plus the previous window's
// weighted by the part of this window that has not elapsed; the increment
// happens before the decision, so a refused request still consumes.
func (l *limiter) count(ctx context.Context, endpoint, subject, tenantSegment string, window time.Duration, limit int, d *decision) (bool, int) {
	now := l.clock.Now().UnixNano()
	width := int64(window)
	index := now / width
	elapsed := now % width
	weight := float64(width-elapsed) / float64(width)

	previous, present, err := l.counters.Get(ctx, countKey(endpoint, tenantSegment, subject, index-1))
	if err != nil && cancelled(ctx) {
		return true, 0
	}
	d.evaluated = append(d.evaluated, reasonCounterRead)
	if err != nil {
		d.tripped = reasonCounterRead
		return true, 0
	}

	d.evaluated = append(d.evaluated, reasonCounterNotNumeric)
	var carried float64
	if present {
		parsed, parseErr := strconv.ParseFloat(string(previous), 64)
		if parseErr != nil {
			d.tripped = reasonCounterNotNumeric
			return true, 0
		}
		carried = parsed
	}

	// The expiry covers two windows, so the key written in the previous window
	// is still readable throughout this one.
	current, err := l.counters.IncrByFloatWithTTL(ctx, countKey(endpoint, tenantSegment, subject, index), 1, 2*window)
	if err != nil && cancelled(ctx) {
		return true, 0
	}
	d.evaluated = append(d.evaluated, reasonCounterIncrement)
	if err != nil {
		d.tripped = reasonCounterIncrement
		return true, 0
	}

	estimate := current + carried*weight
	return estimate <= float64(limit), retryAfterSeconds(width - elapsed)
}

// cancelled reports whether a failed call failed because the request's own
// context ended, read off the context and not the error.
func cancelled(ctx context.Context) bool {
	return ctx.Err() != nil
}

func retryAfterSeconds(remaining int64) int {
	seconds := (remaining + int64(time.Second) - 1) / int64(time.Second)
	if seconds < 1 {
		return 1
	}
	return int(seconds)
}
