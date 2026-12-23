package ratelimit

import (
	"bytes"
	"context"
	"errors"
	nethttp "net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/audit"
	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/authntest"
	"github.com/vislake/speed/pkg/clock"
	"github.com/vislake/speed/pkg/clock/clocktest"
	"github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/core"
	speedhttp "github.com/vislake/speed/pkg/http"
	"github.com/vislake/speed/pkg/settings"
	"github.com/vislake/speed/pkg/tenant"
)

func init() {
	gin.SetMode(gin.TestMode)
}

var pinnedAt = time.Date(2026, 9, 22, 12, 0, 0, 0, time.UTC)

const testEndpoint = "public"

func pinned(endpoints ...string) *limiter {
	return newLimiter(endpoints, nil, clocktest.New(pinnedAt))
}

// TestEscapeKeepsTwoDistinctPairsApart checks that a colon in a tenant segment
// cannot make two distinct pairs share one key.
func TestEscapeKeepsTwoDistinctPairsApart(t *testing.T) {
	first := countKey(testEndpoint, "a:b", "c", 7)
	second := countKey(testEndpoint, "a", "b:c", 7)
	if first == second {
		t.Fatalf("two distinct pairs built the same key %q", first)
	}
}

// TestTwoEndpointsNeverShareAKey checks that the endpoint is its own segment.
func TestTwoEndpointsNeverShareAKey(t *testing.T) {
	key := accountKey(t)
	if countKey("api", "acme", key, 7) == countKey("admin", "acme", key, 7) {
		t.Fatal("two endpoints built the same key")
	}
}

// TestAColonInTheEndpointCannotCollide checks that a colon in the endpoint name
// cannot make two distinct triples share one key.
func TestAColonInTheEndpointCannotCollide(t *testing.T) {
	first := countKey("a:b", "c", "d", 7)
	second := countKey("a", "b:c", "d", 7)
	if first == second {
		t.Fatalf("two distinct triples built the same key %q", first)
	}
}

// TestAPercentInASegmentCannotCollide checks that a segment carrying a colon and
// one carrying a literal escape build distinct keys, in the endpoint and the
// tenant segment alike.
func TestAPercentInASegmentCannotCollide(t *testing.T) {
	if countKey("a:", "t", "s", 7) == countKey("a%3A", "t", "s", 7) {
		t.Fatal("an endpoint name with a colon and one with a literal escape built the same key")
	}
	if countKey("e", "a:", "s", 7) == countKey("e", "a%3A", "s", 7) {
		t.Fatal("a tenant segment with a colon and one with a literal escape built the same key")
	}
}

// TestTheEndpointSegmentIsEscaped checks the exact form of the endpoint segment.
func TestTheEndpointSegmentIsEscaped(t *testing.T) {
	const want = "ratelimit:a%3Ab%25:t:s:7"
	if got := countKey("a:b%", "t", "s", 7); got != want {
		t.Fatalf("key = %q, want %q", got, want)
	}
}

// TestEscapeLeavesOrdinarySegmentsAlone checks that an ordinary key is unchanged.
func TestEscapeLeavesOrdinarySegmentsAlone(t *testing.T) {
	key := accountKey(t)
	if got := countKey("api", "acme", key, 7); got != "ratelimit:api:acme:"+key+":7" {
		t.Fatalf("key = %q", got)
	}
}

// TestEscapeEscapesTheEscapeItself checks that a literal "%3A" does not read back
// as a colon.
func TestEscapeEscapesTheEscapeItself(t *testing.T) {
	if got := escape("%3A"); got == escape(":") {
		t.Fatalf("a literal escape and a colon both became %q", got)
	}
}

// TestRetryAfterRoundsUpAndNeverReachesZero checks that retryAfterSeconds rounds
// up and never returns zero.
func TestRetryAfterRoundsUpAndNeverReachesZero(t *testing.T) {
	cases := []struct {
		remaining time.Duration
		want      int
	}{
		{time.Second, 1},
		{time.Second + time.Nanosecond, 2},
		{1500 * time.Millisecond, 2},
		{time.Nanosecond, 1},
	}
	for _, c := range cases {
		if got := retryAfterSeconds(int64(c.remaining)); got != c.want {
			t.Errorf("retryAfterSeconds(%v) = %d, want %d", c.remaining, got, c.want)
		}
	}
}

// TestCountLetsThroughUpToTheLimit checks that count allows the limit and refuses
// the next with a retry hint.
func TestCountLetsThroughUpToTheLimit(t *testing.T) {
	kv := newFakeKV()
	l := newLimiter(nil, nil, clock.Real())
	l.counters = kv

	for i := 1; i <= 5; i++ {
		var d decision
		allowed, _ := l.count(context.Background(), testEndpoint, accountKey(t), "acme", time.Minute, 5, &d)
		if d.tripped != "" {
			t.Fatalf("request %d tripped %q", i, d.tripped)
		}
		if !allowed {
			t.Fatalf("request %d was refused, want allowed", i)
		}
	}

	var d decision
	allowed, retry := l.count(context.Background(), testEndpoint, accountKey(t), "acme", time.Minute, 5, &d)
	if d.tripped != "" {
		t.Fatalf("tripped %q", d.tripped)
	}
	if allowed {
		t.Fatal("the request past the limit was allowed")
	}
	if retry < 1 {
		t.Fatalf("retryAfter = %d, want at least one", retry)
	}
}

// TestCountSpendsOnRefusedRequestsToo checks that a refused request still
// consumes a count.
func TestCountSpendsOnRefusedRequestsToo(t *testing.T) {
	kv := newFakeKV()
	l := pinned()
	l.counters = kv

	for i := 0; i < 3; i++ {
		l.count(context.Background(), testEndpoint, accountKey(t), "acme", time.Minute, 2, &decision{})
	}
	key := countKey(testEndpoint, "acme", accountKey(t), pinnedAt.UnixNano()/int64(time.Minute))
	if got := kv.value(key); got != 3 {
		t.Fatalf("count = %v, want 3: refused requests did not consume", got)
	}
}

// TestCountStaysRefusedAfterTheFirstRefusal checks that requests past the limit
// stay refused.
func TestCountStaysRefusedAfterTheFirstRefusal(t *testing.T) {
	kv := newFakeKV()
	l := pinned()
	l.counters = kv

	l.count(context.Background(), testEndpoint, accountKey(t), "acme", time.Minute, 1, &decision{})
	for i := 0; i < 4; i++ {
		allowed, _ := l.count(context.Background(), testEndpoint, accountKey(t), "acme", time.Minute, 1, &decision{})
		if allowed {
			t.Fatalf("request %d past the limit was allowed", i+2)
		}
	}
}

// TestCountAsksForTwoWindowsOfExpiry checks that the counting key asks for two
// windows of expiry.
func TestCountAsksForTwoWindowsOfExpiry(t *testing.T) {
	kv := newFakeKV()
	l := pinned()
	l.counters = kv

	const window = time.Minute
	l.count(context.Background(), testEndpoint, accountKey(t), "acme", window, 10, &decision{})

	index := pinnedAt.UnixNano() / int64(window)
	ttl := kv.ttlOf(countKey(testEndpoint, "acme", accountKey(t), index))
	if ttl < 2*window {
		t.Fatalf("ttl = %v, want at least %v: the previous window's key would lapse", ttl, 2*window)
	}
}

// TestCountCarriesThePreviousWindowOver checks that the previous window's count
// weighs into the estimate at a window start.
func TestCountCarriesThePreviousWindowOver(t *testing.T) {
	kv := newFakeKV()
	l := pinned()
	l.counters = kv

	const window = time.Minute
	width := int64(window)
	previous := countKey(testEndpoint, "acme", accountKey(t), pinnedAt.UnixNano()/width-1)
	kv.seed(previous, 10)

	var d decision
	allowed, _ := l.count(context.Background(), testEndpoint, accountKey(t), "acme", window, 5, &d)
	if d.tripped != "" {
		t.Fatalf("tripped %q", d.tripped)
	}
	if allowed {
		t.Fatal("the previous window's spending was not carried over")
	}
}

// TestCountWeighsThePreviousWindowByWhatHasNotElapsed checks that the previous
// window weighs by the part of this window that has not elapsed.
func TestCountWeighsThePreviousWindowByWhatHasNotElapsed(t *testing.T) {
	const window = time.Minute
	width := int64(window)
	start := pinnedAt.UnixNano() / width * width

	cases := []struct {
		limit int
		want  bool
	}{
		{4, true},
		{3, false},
	}
	for _, c := range cases {
		kv := newFakeKV()
		l := newLimiter(nil, nil, clocktest.New(time.Unix(0, start+3*width/4)))
		l.counters = kv
		kv.seed(countKey(testEndpoint, "acme", accountKey(t), start/width-1), 10)

		var d decision
		allowed, retry := l.count(context.Background(), testEndpoint, accountKey(t), "acme", window, c.limit, &d)
		if d.tripped != "" {
			t.Fatalf("limit %d: tripped %q", c.limit, d.tripped)
		}
		if allowed != c.want {
			t.Errorf("limit %d: allowed = %v, want %v: the estimate is 3.5 (ten requests weighing a quarter, plus this one)",
				c.limit, allowed, c.want)
		}
		if retry != 15 {
			t.Errorf("limit %d: retryAfter = %d, want the 15 seconds left of the window", c.limit, retry)
		}
	}
}

// TestCountStandsAsideWhenTheReadFails checks that a failed read lets the request
// through and trips the read class.
func TestCountStandsAsideWhenTheReadFails(t *testing.T) {
	l := newLimiter(nil, nil, clock.Real())
	l.counters = &fakeKV{readErr: errors.New("backend down")}

	var d decision
	allowed, _ := l.count(context.Background(), testEndpoint, accountKey(t), "acme", time.Minute, 5, &d)
	if d.tripped != reasonCounterRead {
		t.Fatalf("tripped %q, want %q", d.tripped, reasonCounterRead)
	}
	if !allowed {
		t.Fatal("a failed read refused the request")
	}
}

// TestCountStandsAsideWhenTheIncrementFails checks that a failed increment lets
// the request through and trips its class.
func TestCountStandsAsideWhenTheIncrementFails(t *testing.T) {
	kv := newFakeKV()
	kv.incrementErr = errors.New("backend down")
	l := newLimiter(nil, nil, clock.Real())
	l.counters = kv

	var d decision
	allowed, _ := l.count(context.Background(), testEndpoint, accountKey(t), "acme", time.Minute, 5, &d)
	if d.tripped != reasonCounterIncrement {
		t.Fatalf("tripped %q, want %q", d.tripped, reasonCounterIncrement)
	}
	if !allowed {
		t.Fatal("a failed increment refused the request")
	}
}

// TestCountStandsAsideOnAKeyHoldingNoNumber checks that a foreign value trips the
// not-numeric class and lets the request through.
func TestCountStandsAsideOnAKeyHoldingNoNumber(t *testing.T) {
	kv := newFakeKV()
	l := pinned()
	l.counters = kv

	width := int64(time.Minute)
	kv.putRaw(countKey(testEndpoint, "acme", accountKey(t), pinnedAt.UnixNano()/width-1), "not a number")

	var d decision
	allowed, _ := l.count(context.Background(), testEndpoint, accountKey(t), "acme", time.Minute, 5, &d)
	if d.tripped != reasonCounterNotNumeric {
		t.Fatalf("tripped %q, want %q", d.tripped, reasonCounterNotNumeric)
	}
	if !allowed {
		t.Fatal("a foreign value refused the request")
	}
}

// TestThresholdsReadsTheWindowAndLimit checks that thresholds reads the
// request's window and limit through the store.
func TestThresholdsReadsTheWindowAndLimit(t *testing.T) {
	store := &fakeStore{values: map[string]any{
		windowPath: 2 * time.Minute,
		limitPath:  42,
	}}
	l := newLimiter(nil, nil, clock.Real())
	l.store = store

	var d decision
	window, limit := l.thresholds(testEndpoint, "", &d)
	if d.tripped != "" {
		t.Fatalf("tripped %q", d.tripped)
	}
	if window != 2*time.Minute || limit != 42 {
		t.Fatalf("window = %v, limit = %d", window, limit)
	}
}

// TestThresholdsReadsTheDeclaredPathOfEachItem checks that both layers read
// exactly the declared full paths.
func TestThresholdsReadsTheDeclaredPathOfEachItem(t *testing.T) {
	declared, ok := declaredSettingsSchema()
	if !ok {
		t.Fatal("the module declares no settings.Schema, so the read paths are held to nothing")
	}
	if len(declared.Items) == 0 {
		t.Fatal("the declared schema has no items, so this case would check nothing")
	}

	store := &recordingStore{}
	l := newLimiter(nil, nil, clock.Real())
	l.store = store

	var quota decision
	l.thresholds(testEndpoint, "", &quota)
	if quota.tripped != "" {
		t.Fatalf("the quota tripped %q; the store serves every key, so no read should fail", quota.tripped)
	}
	var shield decision
	l.shieldThresholds(&shield)
	if shield.tripped != "" {
		t.Fatalf("the shield tripped %q; the store serves every key, so no read should fail", shield.tripped)
	}

	want := make([]string, 0, len(declared.Items))
	for key := range declared.Items {
		want = append(want, declared.Namespace+"."+key)
	}
	got := slices.Clone(store.keys)
	slices.Sort(want)
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Fatalf("the layers read %v, want the declared paths %v", store.keys, want)
	}
}

// TestThresholdsReadsBothEndpointLimitsLayersOnOneSnapshot checks that a tenant
// request reads endpoint-limits once, for the global layer and the tenant's, in
// that order.
func TestThresholdsReadsBothEndpointLimitsLayersOnOneSnapshot(t *testing.T) {
	store := &readRecordingStore{fakeStore: fakeStore{values: map[string]any{
		windowPath: time.Minute,
		limitPath:  10,
	}}}
	l := newLimiter(nil, nil, clock.Real())
	l.store = store

	var d decision
	l.thresholds(testEndpoint, "acme", &d)
	if d.tripped != "" {
		t.Fatalf("tripped %q", d.tripped)
	}

	var reads []readCall
	for _, call := range store.reads {
		if call.key == endpointLimitsPath {
			reads = append(reads, call)
		}
	}
	if len(reads) != 1 {
		t.Fatalf("endpoint-limits was read in %d calls, want one read of both layers", len(reads))
	}
	want := []settings.Layer{settings.Global(), settings.ForTenant("acme")}
	if !slices.Equal(reads[0].layers, want) {
		t.Fatalf("the layers read are %v, want %v", reads[0].layers, want)
	}
}

// TestThresholdsStandsAsideWhenTheReadFails checks that a failed threshold read
// trips its class.
func TestThresholdsStandsAsideWhenTheReadFails(t *testing.T) {
	l := newLimiter(nil, nil, clock.Real())
	l.store = &fakeStore{err: settings.ErrUnknownKey}

	var d decision
	l.thresholds(testEndpoint, "", &d)
	if d.tripped != reasonThresholdRead {
		t.Fatalf("tripped %q, want %q", d.tripped, reasonThresholdRead)
	}
}

// TestThresholdsStandsAsideOutsideTheDomain checks that a zero or negative window
// or limit trips the domain class.
func TestThresholdsStandsAsideOutsideTheDomain(t *testing.T) {
	cases := map[string]map[string]any{
		"zero limit":      {windowPath: time.Minute, limitPath: 0},
		"zero window":     {windowPath: time.Duration(0), limitPath: 10},
		"negative limit":  {windowPath: time.Minute, limitPath: -1},
		"negative window": {windowPath: -time.Minute, limitPath: 10},
	}
	for name, values := range cases {
		l := newLimiter(nil, nil, clock.Real())
		l.store = &fakeStore{values: values}
		var d decision
		l.thresholds(testEndpoint, "", &d)
		if d.tripped != reasonThresholdDomain {
			t.Errorf("%s: tripped %q, want %q", name, d.tripped, reasonThresholdDomain)
		}
	}
}

// TestThresholdsMergesEndpointLimitsPerField checks the per-field merge over the
// tenant entry, the global entry and the generic values.
func TestThresholdsMergesEndpointLimitsPerField(t *testing.T) {
	withDeliveredStore(t, func(ctx context.Context, store settings.Store) {
		write := func(layer settings.Layer, key string, value any) {
			t.Helper()
			if err := store.Set(ctx, settings.Write{Layer: layer, Key: key, Value: value, Actor: "test"}); err != nil {
				t.Fatalf("writing %s on %v: %v", key, layer, err)
			}
		}
		write(settings.Global(), windowPath, 2*time.Minute)
		write(settings.Global(), limitPath, 100)
		write(settings.Global(), endpointLimitsPath,
			`{"api": {"limit": 2, "window": "30s"}, "mcp": {"limit": 3, "window": "45s"}, "limitonly": {"limit": 7}, "windowonly": {"limit": 2, "window": "30s"}}`)
		write(settings.ForTenant("acme"), windowPath, 3*time.Minute)
		write(settings.ForTenant("acme"), limitPath, 999)
		write(settings.ForTenant("acme"), endpointLimitsPath,
			`{"mcp": {"limit": 5}, "windowonly": {"window": "10s"}}`)

		l := newLimiter(nil, nil, clock.Real())
		l.store = store

		cases := []struct {
			name     string
			endpoint string
			tenant   string
			window   time.Duration
			limit    int
		}{
			{"the tenant entry supplies the limit and the global entry the window it leaves out", "mcp", "acme", 45 * time.Second, 5},
			{"the tenant entry supplies the window and the global entry the limit it leaves out", "windowonly", "acme", 10 * time.Second, 2},
			{"the global entry covers an endpoint the tenant row omits, and the tenant's generic values do not reach it", "api", "acme", 30 * time.Second, 2},
			{"an entry with only a limit takes the tenant's generic window", "limitonly", "acme", 3 * time.Minute, 7},
			{"no entry falls back to the tenant's generic values", "other", "acme", 3 * time.Minute, 999},
			{"a layer with no row yields no entries", "api", "unwritten", 30 * time.Second, 2},
			{"a request without a tenant reads the global row only", "api", "", 30 * time.Second, 2},
			{"a request without a tenant falls back to the global generic values", "other", "", 2 * time.Minute, 100},
			{"endpoint names are compared exactly", "API", "acme", 3 * time.Minute, 999},
		}
		for _, c := range cases {
			var d decision
			window, limit := l.thresholds(c.endpoint, c.tenant, &d)
			if d.tripped != "" {
				t.Errorf("%s: tripped %q", c.name, d.tripped)
				continue
			}
			if window != c.window || limit != c.limit {
				t.Errorf("%s: window = %v, limit = %d, want %v and %d", c.name, window, limit, c.window, c.limit)
			}
		}
	})
}

// TestABadEndpointLimitsTextFailsOpenForItsTenantOnly checks that one tenant's
// text outside the domain trips the domain class for that tenant alone and
// writes one line.
func TestABadEndpointLimitsTextFailsOpenForItsTenantOnly(t *testing.T) {
	withDeliveredStoreSeeded(t, func(handle *gorm.DB) {
		if err := handle.Exec("INSERT INTO settings (tenant_id, key, value, version, updated_at) "+
			"VALUES (?, ?, ?, 1, ?)", "acme", endpointLimitsPath, `{"api": {"limit": 0}}`, time.Now().UTC()).Error; err != nil {
			t.Fatalf("planting a bad tenant row: %v", err)
		}
	}, func(ctx context.Context, store settings.Store) {
		if err := store.Set(ctx, settings.Write{
			Layer: settings.Global(), Key: endpointLimitsPath,
			Value: `{"api": {"limit": 2, "window": "30s"}}`, Actor: "test",
		}); err != nil {
			t.Fatalf("writing the global row: %v", err)
		}

		var out lockedBuffer
		l := newLimiter(nil, nil, clock.Real())
		l.store = store
		l.signal = newSignalTo(&out, clock.Real())

		for range 3 {
			var d decision
			d.tenant = "acme"
			l.thresholds("api", "acme", &d)
			if d.tripped != reasonThresholdDomain {
				t.Fatalf("tripped %q, want %q", d.tripped, reasonThresholdDomain)
			}
			l.signal.settle(d)
		}

		var other decision
		window, limit := l.thresholds("api", "other", &other)
		if other.tripped != "" {
			t.Fatalf("another tenant tripped %q", other.tripped)
		}
		if window != 30*time.Second || limit != 2 {
			t.Fatalf("another tenant reads window %v and limit %d, want 30s and 2", window, limit)
		}

		if got := strings.Count(out.String(), "letting requests through"); got != 1 {
			t.Fatalf("three failing requests wrote %d failure lines, want 1:\n%s", got, out.String())
		}
		if !strings.Contains(out.String(), `"acme"`) {
			t.Errorf("the line does not name the tenant the failure was first seen for:\n%s", out.String())
		}
	})
}

// TestARequestWithoutAnIdentityIsLetThroughAndNotCounted checks that a request
// with no identity is let through and writes nothing.
func TestARequestWithoutAnIdentityIsLetThroughAndNotCounted(t *testing.T) {
	counters := newFakeKV()
	var out lockedBuffer
	l := pinned("public")
	l.counters = counters
	l.store = &fakeStore{values: map[string]any{windowPath: time.Minute, limitPath: 0}}
	l.signal = newSignalTo(&out, clock.Real())
	h := startHost(t, hostOptions{limiter: l, viaModule: true})
	anonymous := map[string]string{anonymousHeader: "1"}

	if got := h.send(t, nethttp.MethodGet, "/things", anonymous); got.status != nethttp.StatusNoContent {
		t.Fatalf("a request with no identity was answered %d, want the route's 204", got.status)
	}
	if got := h.reached.count(); got != 1 {
		t.Fatalf("the route served %d requests, want 1", got)
	}
	requireProblem(t, h.send(t, nethttp.MethodGet, "/nowhere", anonymous), nethttp.StatusNotFound)
	if got := counters.size(); got != 0 {
		t.Fatalf("the layer counted a request with no identity: %d keys written", got)
	}
	if out.String() != "" {
		t.Fatalf("the layer reported on a request it had nothing to decide on: %q", out.String())
	}
}

// TestDecideCountsUnderTheEntryEndpointsName checks that a request carrying an
// entry record is counted under that endpoint's name, not the layer's own.
func TestDecideCountsUnderTheEntryEndpointsName(t *testing.T) {
	counters := newFakeKV()
	l := pinned("public")
	l.counters = counters
	l.store = &fakeStore{values: map[string]any{windowPath: time.Minute, limitPath: 10}}

	d, _ := decideWith(t, l, context.Background(), speedhttp.Entry{Endpoint: "mcp"}, true)
	if d.tripped != "" {
		t.Fatalf("tripped %q", d.tripped)
	}
	if got := counters.value(countKey("mcp", "", accountKey(t), windowIndex())); got != 1 {
		t.Errorf("the entry endpoint's window holds %v, want the one request", got)
	}
	if got := counters.value(countKey("public", "", accountKey(t), windowIndex())); got != 0 {
		t.Errorf("the layer's own endpoint counted %v, want nothing", got)
	}
}

// TestADerivedRequestWithAGuardedEntryEndpointIsNotCounted checks that a
// derived request whose entry endpoint is guarded reads no threshold, writes no
// counter and evaluates no class.
func TestADerivedRequestWithAGuardedEntryEndpointIsNotCounted(t *testing.T) {
	counters := newFakeKV()
	store := &recordingStore{}
	l := pinned("mcp")
	l.counters = counters
	l.store = store

	d, _ := decideWith(t, l, context.Background(),
		speedhttp.Entry{Endpoint: "mcp", Derived: true}, true)
	if d.tripped != "" || len(d.evaluated) != 0 {
		t.Fatalf("the decision is %+v, want one that evaluated nothing", d)
	}
	if len(store.keys) != 0 {
		t.Errorf("the decision read %v, want no threshold read", store.keys)
	}
	if got := counters.size(); got != 0 {
		t.Errorf("the decision wrote %d counter keys, want none", got)
	}
}

// TestADerivedRequestWithAnUnguardedEntryEndpointCountsUnderThatEndpoint checks
// that the target layer counts under the entry endpoint's name and applies that
// endpoint's endpoint-limits entry.
func TestADerivedRequestWithAnUnguardedEntryEndpointCountsUnderThatEndpoint(t *testing.T) {
	counters := newFakeKV()
	l := pinned("api")
	l.counters = counters
	l.store = &fakeStore{values: map[string]any{
		windowPath:         time.Minute,
		limitPath:          10,
		endpointLimitsPath: `{"mcp": {"limit": 2}}`,
	}}
	entry := speedhttp.Entry{Endpoint: "mcp", Derived: true}

	for i := 1; i <= 2; i++ {
		d, c := decideWith(t, l, context.Background(), entry, true)
		if d.tripped != "" {
			t.Fatalf("request %d tripped %q", i, d.tripped)
		}
		if got := c.Writer.Status(); got != nethttp.StatusOK {
			t.Fatalf("request %d was answered %d, want the decision to let it through", i, got)
		}
	}
	d, c := decideWith(t, l, context.Background(), entry, true)
	if d.tripped != "" {
		t.Fatalf("the third request tripped %q", d.tripped)
	}
	if got := c.Writer.Status(); got != nethttp.StatusTooManyRequests {
		t.Fatalf("the third request was answered %d, want the entry endpoint's limit of 2", got)
	}
	if got := counters.value(countKey("mcp", "", accountKey(t), windowIndex())); got != 3 {
		t.Errorf("the entry endpoint's window holds %v, want all three requests", got)
	}
	if got := counters.value(countKey("api", "", accountKey(t), windowIndex())); got != 0 {
		t.Errorf("the target endpoint counted %v, want nothing", got)
	}
}

// TestARequestPastTheLimitIsAnsweredTooManyRequestsWithRetryAfter checks the 429
// shape and the Retry-After left in the window.
func TestARequestPastTheLimitIsAnsweredTooManyRequestsWithRetryAfter(t *testing.T) {
	l := pinned("public")
	l.counters = newFakeKV()
	l.store = &fakeStore{values: map[string]any{windowPath: time.Minute, limitPath: 1}}
	h := startHost(t, hostOptions{limiter: l})

	if got := h.get(t, "/things"); got.status != nethttp.StatusNoContent {
		t.Fatalf("the first request was answered %d, want the route's 204", got.status)
	}

	refused := h.get(t, "/things")
	requireThrottledProblem(t, refused)
	if got := requireRetryAfter(t, refused); got != 60 {
		t.Fatalf("Retry-After is %d, want the 60 seconds left of the window", got)
	}
	if got := h.reached.count(); got != 1 {
		t.Fatalf("the route served %d requests, want only the first", got)
	}
	for i, d := range h.decisions.all() {
		if d.tripped != "" {
			t.Fatalf("decision %d tripped %q", i, d.tripped)
		}
	}
}

// TestEndpointLimitsGiveEachGuardedEndpointItsOwnLimit checks that two guarded
// endpoints are refused at the request their own entry names.
func TestEndpointLimitsGiveEachGuardedEndpointItsOwnLimit(t *testing.T) {
	l := pinned("public", "mcp")
	counters := newFakeKV()
	l.counters = counters
	l.store = &fakeStore{values: map[string]any{
		windowPath:         time.Minute,
		limitPath:          100,
		endpointLimitsPath: `{"public": {"limit": 1}, "mcp": {"limit": 3}}`,
	}}
	h := startHost(t, hostOptions{limiter: l, viaModule: true, extraEndpoints: []string{"mcp"}})

	if got := h.send(t, nethttp.MethodGet, "/things", as(ordinaryCaller)); got.status != nethttp.StatusNoContent {
		t.Fatalf("the public endpoint's first request was answered %d, want the route's 204", got.status)
	}
	requireThrottledProblem(t, h.send(t, nethttp.MethodGet, "/things", as(ordinaryCaller)))

	for i := 1; i <= 3; i++ {
		if got := h.send(t, nethttp.MethodGet, "/mcp/things", as(ordinaryCaller)); got.status != nethttp.StatusNoContent {
			t.Fatalf("the mcp endpoint's request %d was answered %d, want the route's 204", i, got.status)
		}
	}
	requireThrottledProblem(t, h.send(t, nethttp.MethodGet, "/mcp/things", as(ordinaryCaller)))

	index := pinnedAt.UnixNano() / int64(time.Minute)
	if got := counters.value(countKey("public", "", callerKey(t, ordinaryCaller), index)); got != 2 {
		t.Errorf("the public endpoint's window holds %v, want its two requests", got)
	}
	if got := counters.value(countKey("mcp", "", callerKey(t, ordinaryCaller), index)); got != 4 {
		t.Errorf("the mcp endpoint's window holds %v, want its four requests", got)
	}
	if got := counters.size(); got != 2 {
		t.Errorf("the store holds %d keys, want one per guarded endpoint", got)
	}
}

// TestADeliveredErrorResponderDecidesTheShapeOfTheRefusal checks that a supplied
// ErrorResponder decides the refusal's shape and receives the throttled problem.
func TestADeliveredErrorResponderDecidesTheShapeOfTheRefusal(t *testing.T) {
	responder := &capturingResponder{}
	l := pinned("public")
	l.counters = newFakeKV()
	l.store = &fakeStore{values: map[string]any{windowPath: time.Minute, limitPath: 1}}
	h := startHost(t, hostOptions{limiter: l, responder: responder})

	h.get(t, "/things")
	refused := h.get(t, "/things")

	if refused.status != nethttp.StatusTooManyRequests {
		t.Fatalf("the refusal is %d, want 429", refused.status)
	}
	if ct := refused.header.Get("Content-Type"); ct != customMediaType {
		t.Fatalf("the refusal's media type is %q, want the responder's %q", ct, customMediaType)
	}
	if refused.body != `{"code":429}` {
		t.Fatalf("the refusal's body is %q, want the responder's", refused.body)
	}
	if got := requireRetryAfter(t, refused); got != 60 {
		t.Fatalf("Retry-After is %d, want the 60 seconds left of the window", got)
	}
	handed := responder.handed()
	if len(handed) != 1 || handed[0].Status != nethttp.StatusTooManyRequests || handed[0].Type != typePrefix+"throttled" {
		t.Fatalf("the responder was handed %+v, want one Problem carrying the status 429 and the throttled type", handed)
	}
}

// TestARequestMatchingNoRouteIsCountedAndRefusedLikeAnyOther checks that a request
// matching no route is counted and refused by the layer.
func TestARequestMatchingNoRouteIsCountedAndRefusedLikeAnyOther(t *testing.T) {
	counters := newFakeKV()
	var out lockedBuffer
	l := pinned("public")
	l.counters = counters
	l.store = &fakeStore{values: map[string]any{windowPath: time.Minute, limitPath: 1}}
	l.signal = newSignalTo(&out, clock.Real())
	h := startHost(t, hostOptions{limiter: l})

	requireProblem(t, h.get(t, "/nowhere"), nethttp.StatusNotFound)
	refused := h.get(t, "/nowhere")

	requireThrottledProblem(t, refused)
	requireRetryAfter(t, refused)
	index := pinnedAt.UnixNano() / int64(time.Minute)
	if got := counters.value(countKey(guardedEndpoint, "", accountKey(t), index)); got != 2 {
		t.Fatalf("the window holds a count of %v, want both requests counted", got)
	}
	if got := h.reached.count(); got != 0 {
		t.Fatalf("a request that matches no route reached the route's handler %d times", got)
	}
	for i, d := range h.decisions.all() {
		if d.tripped != "" {
			t.Fatalf("decision %d tripped %q", i, d.tripped)
		}
	}
	if out.String() != "" {
		t.Fatalf("the layer reported a failure while counting requests that match no route: %q", out.String())
	}
}

// TestARequestWhoseMethodIsNotAllowedIsCountedAndRefusedLikeAnyOther checks that a
// wrong-method request is counted and the refusal carries no Allow header.
func TestARequestWhoseMethodIsNotAllowedIsCountedAndRefusedLikeAnyOther(t *testing.T) {
	l := pinned("public")
	l.counters = newFakeKV()
	l.store = &fakeStore{values: map[string]any{windowPath: time.Minute, limitPath: 1}}
	h := startHost(t, hostOptions{limiter: l})

	allowed := h.send(t, nethttp.MethodPost, "/things", nil)
	requireProblem(t, allowed, nethttp.StatusMethodNotAllowed)
	if allow := allowed.header.Get("Allow"); !strings.Contains(allow, nethttp.MethodGet) {
		t.Fatalf("the 405 carries Allow %q, want it to list GET", allow)
	}
	refused := h.send(t, nethttp.MethodPost, "/things", nil)

	requireThrottledProblem(t, refused)
	requireRetryAfter(t, refused)
	if allow := refused.header.Get("Allow"); allow != "" {
		t.Fatalf("the refusal carries Allow %q, which lists what the path accepts", allow)
	}
}

// TestARequestIsLetThroughWhenTheThresholdsAreUnreadable checks that an unreadable
// threshold lets the request through and reports its class.
func TestARequestIsLetThroughWhenTheThresholdsAreUnreadable(t *testing.T) {
	var out lockedBuffer
	l := pinned("public")
	l.counters = newFakeKV()
	l.store = &fakeStore{err: settings.ErrTypeMismatch}
	l.signal = newSignalTo(&out, clock.Real())
	h := startHost(t, hostOptions{limiter: l})

	if got := h.get(t, "/things"); got.status != nethttp.StatusNoContent {
		t.Fatalf("an unreadable threshold answered the request %d, want the route's 204", got.status)
	}
	if got := h.reached.count(); got != 1 {
		t.Fatalf("the route served %d requests, want 1", got)
	}
	decided := h.decisions.all()
	if len(decided) != 1 || decided[0].tripped != reasonThresholdRead {
		t.Fatalf("the decisions are %+v, want one that tripped %q", decided, reasonThresholdRead)
	}
	if !containsLine(out.String(), "letting requests through", string(reasonThresholdRead)) {
		t.Fatalf("the class was not reported: %q", out.String())
	}
}

var everyClass = decision{evaluated: []reason{
	reasonThresholdRead,
	reasonThresholdDomain,
	reasonCounterRead,
	reasonCounterNotNumeric,
	reasonCounterIncrement,
}}

func stoppedAt(r reason) decision {
	d := decision{}
	for _, c := range everyClass.evaluated {
		d.evaluated = append(d.evaluated, c)
		if c == r {
			d.tripped = r
			return d
		}
	}
	return d
}

// TestSignalReportsEachReasonOnItsOwn checks that each class reports itself while
// another fails.
func TestSignalReportsEachReasonOnItsOwn(t *testing.T) {
	var out bytes.Buffer
	s, clock := signalOnAPinnedClock(&out)

	s.settle(stoppedAt(reasonCounterRead))
	s.settle(stoppedAt(reasonCounterRead))
	clock.advance(recoveryQuiet)
	s.settle(everyClass)
	s.settle(stoppedAt(reasonThresholdRead))

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 3 {
		t.Fatalf("wrote %d lines, want 3:\n%s", len(lines), out.String())
	}
	if !strings.Contains(lines[0], "letting requests through") ||
		!strings.Contains(lines[0], string(reasonCounterRead)) {
		t.Errorf("first line = %q, want the counter reported", lines[0])
	}
	if !strings.Contains(lines[1], "back to limiting") ||
		!strings.Contains(lines[1], string(reasonCounterRead)) {
		t.Errorf("second line = %q, want the counter's recovery", lines[1])
	}
	if !strings.Contains(lines[2], "letting requests through") ||
		!strings.Contains(lines[2], string(reasonThresholdRead)) {
		t.Errorf("third line = %q, want the thresholds reported", lines[2])
	}
}

// TestSignalWritesOneLinePerFailureAndOnePerRecovery checks the failure, recovery,
// failure sequence.
func TestSignalWritesOneLinePerFailureAndOnePerRecovery(t *testing.T) {
	var out bytes.Buffer
	s, clock := signalOnAPinnedClock(&out)

	for i := 0; i < 5; i++ {
		s.settle(stoppedAt(reasonCounterRead))
	}
	clock.advance(recoveryQuiet)
	s.settle(everyClass)
	s.settle(stoppedAt(reasonCounterRead))

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 3 {
		t.Fatalf("wrote %d lines, want 3 (failure, recovery, failure):\n%s", len(lines), out.String())
	}
}

// TestSignalRecoversAClassWhileAnotherKeepsFailing checks that a fixed class
// recovers while another keeps failing.
func TestSignalRecoversAClassWhileAnotherKeepsFailing(t *testing.T) {
	var out bytes.Buffer
	s, clock := signalOnAPinnedClock(&out)

	s.settle(stoppedAt(reasonThresholdRead))
	s.settle(stoppedAt(reasonCounterRead))
	s.settle(stoppedAt(reasonCounterRead))
	clock.advance(recoveryQuiet)
	s.settle(stoppedAt(reasonCounterRead))

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	thresholds := 0
	for _, line := range lines {
		if strings.Contains(line, string(reasonThresholdRead)) {
			thresholds++
		}
	}
	if thresholds != 2 {
		t.Fatalf("the thresholds class wrote %d lines, want 2 (failure, recovery):\n%s",
			thresholds, out.String())
	}
}

// TestDuplicateEndpointFindsTheSecondOne checks that duplicateEndpoint finds the
// repeated name.
func TestDuplicateEndpointFindsTheSecondOne(t *testing.T) {
	if _, twice := duplicateEndpoint([]string{"public", "admin"}); twice {
		t.Fatal("distinct names were read as a repeat")
	}
	name, twice := duplicateEndpoint([]string{"public", "admin", "public"})
	if !twice || name != "public" {
		t.Fatalf("duplicateEndpoint = %q, %v", name, twice)
	}
}

// TestPrepareRefusesAnEmptyEndpointList checks that Prepare refuses an empty
// endpoint list.
func TestPrepareRefusesAnEmptyEndpointList(t *testing.T) {
	_, err := Module().Prepare(context.Background(), registryWith(t, nil))
	if !errors.Is(err, config.ErrMissingRequired) {
		t.Fatalf("err = %v, want ErrMissingRequired", err)
	}
}

// TestPrepareRefusesARepeatedEndpoint checks that Prepare refuses a repeated
// endpoint name.
func TestPrepareRefusesARepeatedEndpoint(t *testing.T) {
	_, err := Module().Prepare(context.Background(), registryWith(t, []string{"public", "public"}))
	if !errors.Is(err, ErrDuplicateEndpoint) {
		t.Fatalf("err = %v, want ErrDuplicateEndpoint", err)
	}
}

// TestPrepareAcceptsAConfiguredEndpoint checks that Prepare accepts a configured
// endpoint and states enabled.
func TestPrepareAcceptsAConfiguredEndpoint(t *testing.T) {
	stance, err := Module().Prepare(context.Background(), registryWith(t, []string{"public"}))
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if stance.State != core.StateEnabled {
		t.Fatalf("state = %v, want enabled", stance.State)
	}
}

type hostLimiter struct{ Limiter }

// TestInitWiresOnlyThisModulesOwnProduct checks that Init wires this module's
// product and leaves a host-supplied instance alone.
func TestInitWiresOnlyThisModulesOwnProduct(t *testing.T) {
	cases := []struct {
		name     string
		instance any
		wired    bool
	}{
		{"an instance of the host's own shape", hostLimiter{}, false},
		{"this module's own product", newLimiter([]string{"public"}, nil, clock.Real()), true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			reg := core.New()
			reg.Register(Module())
			reg.Supply(c.instance, ModuleName)

			err := reg.Drive(context.Background(), core.Drive{Depth: core.StageInit})

			if !c.wired {
				if err != nil {
					t.Fatalf("driving to Init returned %v, want an instance of another shape left alone", err)
				}
				return
			}
			if !errors.Is(err, core.ErrMissingProvider) || !strings.Contains(err.Error(), "the entry point") {
				t.Fatalf("driving to Init returned %v, want the wiring to fail taking up the entry point", err)
			}
		})
	}
}

// TestMiddlewareCarriesItsTokenAndItsStage checks the quota layer's token, stage
// and name.
func TestMiddlewareCarriesItsTokenAndItsStage(t *testing.T) {
	mw := newLimiter(nil, nil, clock.Real()).middleware(testEndpoint)

	if mw.Handler == nil {
		t.Fatal("the layer has no handler")
	}
	if len(mw.Provides) != 1 || mw.Provides[0] != core.Token((*Limiter)(nil)) {
		t.Fatalf("Provides = %v, want the Limiter token", mw.Provides)
	}
	if mw.Stage != speedhttp.StageThrottle {
		t.Fatalf("Stage = %v, want the throttling stage", mw.Stage)
	}
	if len(mw.After) != 0 {
		t.Fatalf("After = %v, want none: the layer's place comes from its stage, not an anchor", mw.After)
	}
	if mw.Name != ModuleName {
		t.Errorf("Name = %q, want %q", mw.Name, ModuleName)
	}
}

// TestTheLayerSitsInsideIdentityAndOutsideTheJournal checks that the chain places
// the layer after identity and before recording.
func TestTheLayerSitsInsideIdentityAndOutsideTheJournal(t *testing.T) {
	l := pinned("public")
	l.counters = newFakeKV()
	l.store = &fakeStore{values: map[string]any{windowPath: time.Minute, limitPath: 10}}
	standingFor := func(name string, stage speedhttp.Stage, token core.Token) speedhttp.Middleware {
		return speedhttp.Middleware{
			Name:     name,
			Provides: []core.Token{token},
			Stage:    stage,
			Handler:  func(c *gin.Context) { c.Next() },
		}
	}
	h := startHost(t, hostOptions{limiter: l, register: func(_ string, ep speedhttp.Endpoint, _ speedhttp.Dispatcher) {
		ep.Use(standingFor("gate", speedhttp.StageIdentify, (*authn.Gate)(nil)))
		ep.Use(standingFor("resolution", speedhttp.StageIdentify, (*tenant.Resolution)(nil)))
		ep.Use(standingFor("audit", speedhttp.StageRecord, (*audit.Audit)(nil)))
	}})

	limiting := strings.Index(h.chain, ModuleName+"(")
	if limiting < 0 {
		t.Fatalf("the chain %q lists no limiting layer", h.chain)
	}
	for _, inside := range []string{"gate(", "resolution("} {
		at := strings.Index(h.chain, inside)
		if at < 0 || at >= limiting {
			t.Errorf("the chain is %q, want %s ahead of the limiting layer", h.chain, inside)
		}
	}
	if at := strings.Index(h.chain, "audit("); at < 0 || at <= limiting {
		t.Errorf("the chain is %q, want the recording layer inside the limiting layer", h.chain)
	}
}

// TestProductDeliversTheLimiter checks that the product implements Limiter.
func TestProductDeliversTheLimiter(t *testing.T) {
	var delivered any = newLimiter(nil, nil, clock.Real())
	if _, ok := delivered.(Limiter); !ok {
		t.Fatal("the product does not implement Limiter")
	}
}

// TestDecideReportsNothingForACancelledContext checks that a caller cancellation
// trips no class and writes nothing.
func TestDecideReportsNothingForACancelledContext(t *testing.T) {
	cases := []struct {
		name     string
		counters *fakeKV
	}{
		{"the read", &fakeKV{readErr: context.Canceled}},
		{"the increment", &fakeKV{incrementErr: context.Canceled}},
	}
	for _, c := range cases {
		var out bytes.Buffer
		l := pinned()
		l.counters = c.counters
		l.store = &fakeStore{values: map[string]any{windowPath: time.Minute, limitPath: 10}}
		l.signal = newSignalTo(&out, clock.Real())

		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		d := decideOnce(t, l, ctx)

		if d.tripped != "" {
			t.Errorf("%s: tripped %q, want the empty reason", c.name, d.tripped)
		}
		if out.Len() != 0 {
			t.Errorf("%s: wrote %q, want nothing", c.name, out.String())
		}
	}
}

// TestDiagnosticsNameTheModuleOnce checks that each diagnostic and startup error
// names the module once.
func TestDiagnosticsNameTheModuleOnce(t *testing.T) {
	var out bytes.Buffer
	newSignalTo(&out, clock.Real()).settle(stoppedAt(reasonCounterRead))
	if got := strings.Count(strings.TrimSpace(out.String()), ModuleName+":"); got != 1 {
		t.Errorf("the signal line names the module %d times, want 1: %q", got, out.String())
	}

	_, err := Module().Prepare(context.Background(), registryWith(t, nil))
	if err == nil {
		t.Fatal("Prepare accepted an empty endpoint list")
	}
	if got := strings.Count(err.Error(), ModuleName+":"); got != 1 {
		t.Errorf("the startup error names the module %d times, want 1: %q", got, err)
	}
}

// TestDecideClearsOnlyTheClassesItEvaluated checks that a class the decision never
// reached is not reported recovered.
func TestDecideClearsOnlyTheClassesItEvaluated(t *testing.T) {
	var out bytes.Buffer
	l := pinned()
	var clock *pinnedClock
	l.signal, clock = signalOnAPinnedClock(&out)

	step := func() reason {
		return decideOnce(t, l, context.Background()).tripped
	}

	l.counters = &fakeKV{readErr: errors.New("backend down")}
	l.store = &fakeStore{values: map[string]any{windowPath: time.Minute, limitPath: 10}}
	if tripped := step(); tripped != reasonCounterRead {
		t.Fatalf("tripped %q, want %q", tripped, reasonCounterRead)
	}
	if !containsLine(out.String(), "letting requests through", string(reasonCounterRead)) {
		t.Fatalf("the counter class was not reported:\n%s", out.String())
	}

	clock.advance(recoveryQuiet)
	out.Reset()
	l.counters = newFakeKV()
	l.store = &fakeStore{values: map[string]any{windowPath: time.Duration(0), limitPath: 10}}
	if tripped := step(); tripped != reasonThresholdDomain {
		t.Fatalf("tripped %q, want %q", tripped, reasonThresholdDomain)
	}
	if containsLine(out.String(), "back to limiting", string(reasonCounterRead)) {
		t.Fatalf("a class the decision never evaluated was reported recovered:\n%s", out.String())
	}

	out.Reset()
	l.store = &fakeStore{values: map[string]any{windowPath: time.Minute, limitPath: 10}}
	if tripped := step(); tripped != "" {
		t.Fatalf("tripped %q", tripped)
	}
	if !containsLine(out.String(), "back to limiting", string(reasonCounterRead)) {
		t.Fatalf("the counter class was not reported recovered:\n%s", out.String())
	}
}

// TestThresholdsStandsAsideOnAWindowTooLongToDouble checks that a window whose
// double overflows the duration type trips the domain class.
func TestThresholdsStandsAsideOnAWindowTooLongToDouble(t *testing.T) {
	l := newLimiter(nil, nil, clock.Real())
	l.store = &fakeStore{values: map[string]any{
		windowPath: 150 * 365 * 24 * time.Hour,
		limitPath:  10,
	}}
	var d decision
	l.thresholds(testEndpoint, "", &d)
	if d.tripped != reasonThresholdDomain {
		t.Fatalf("tripped %q, want %q", d.tripped, reasonThresholdDomain)
	}
}

func containsLine(out, first, second string) bool {
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, first) && strings.Contains(line, second) {
			return true
		}
	}
	return false
}

func decideOnce(t testing.TB, l *limiter, ctx context.Context) decision {
	t.Helper()
	d, _ := decideWith(t, l, ctx, speedhttp.Entry{}, false)
	return d
}

func decideWith(t testing.TB, l *limiter, ctx context.Context, entry speedhttp.Entry, recorded bool) (decision, *gin.Context) {
	t.Helper()
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(nethttp.MethodGet, "/things", nil).
		WithContext(authntest.Context(t, ctx))
	id, identified := authn.FromContext(c.Request.Context())
	if !identified {
		t.Fatal("authntest.Context left no identity on the request")
	}
	d := l.decide(c, testEndpoint, id, identified, entry, recorded)
	l.signal.settle(d)
	return d, c
}

func declaredSettingsSchema() (settings.Schema, bool) {
	for _, resource := range Module().Resources {
		if declared, ok := resource.(settings.Schema); ok {
			return declared, true
		}
	}
	return settings.Schema{}, false
}

type recordingStore struct {
	keys []string
}

func (s *recordingStore) Get(_ settings.Layer, key string, target any) error {
	s.keys = append(s.keys, key)
	switch out := target.(type) {
	case *time.Duration:
		*out = time.Minute
	case *int:
		*out = 10
	case *string:
		*out = "{}"
	default:
		return errors.New("unsupported target")
	}
	return nil
}

func (s *recordingStore) Set(context.Context, settings.Write) error { return nil }
func (s *recordingStore) Delete(context.Context, settings.Layer, string, string) error {
	return nil
}

func (s *recordingStore) List(context.Context, settings.Layer) ([]settings.Entry, error) {
	return nil, nil
}

func (s *recordingStore) Declared() []settings.DeclaredItem { return nil }

func (s *recordingStore) WrittenAt(settings.Layer, string) (time.Time, bool, error) {
	return time.Time{}, false, nil
}

func (s *recordingStore) Read(key string, reads ...settings.LayerRead) ([]settings.LayerReadResult, error) {
	results := make([]settings.LayerReadResult, len(reads))
	for i, read := range reads {
		if err := s.Get(read.Layer, key, read.Target); err != nil {
			return nil, err
		}
		results[i] = settings.LayerReadResult{}
	}
	return results, nil
}

type readCall struct {
	key    string
	layers []settings.Layer
}

type readRecordingStore struct {
	fakeStore
	reads []readCall
}

func (s *readRecordingStore) Read(key string, reads ...settings.LayerRead) ([]settings.LayerReadResult, error) {
	layers := make([]settings.Layer, len(reads))
	for i, read := range reads {
		layers[i] = read.Layer
	}
	s.reads = append(s.reads, readCall{key: key, layers: layers})
	return s.fakeStore.Read(key, reads...)
}

type fakeStore struct {
	values map[string]any
	err    error
}

func (s *fakeStore) Get(_ settings.Layer, key string, target any) error {
	if s.err != nil {
		return s.err
	}
	value, ok := s.values[key]
	if !ok {
		if out, isString := target.(*string); isString && key == endpointLimitsPath {
			*out = "{}"
			return nil
		}
		return settings.ErrUnknownKey
	}
	switch out := target.(type) {
	case *time.Duration:
		*out = value.(time.Duration)
	case *int:
		*out = value.(int)
	case *string:
		*out = value.(string)
	default:
		return errors.New("unsupported target")
	}
	return nil
}

func (s *fakeStore) Set(context.Context, settings.Write) error { return nil }
func (s *fakeStore) Delete(context.Context, settings.Layer, string, string) error {
	return nil
}

func (s *fakeStore) List(context.Context, settings.Layer) ([]settings.Entry, error) {
	return nil, nil
}

func (s *fakeStore) Declared() []settings.DeclaredItem { return nil }

func (s *fakeStore) WrittenAt(settings.Layer, string) (time.Time, bool, error) {
	return time.Time{}, false, nil
}

func (s *fakeStore) Read(key string, reads ...settings.LayerRead) ([]settings.LayerReadResult, error) {
	results := make([]settings.LayerReadResult, len(reads))
	for i, read := range reads {
		if err := s.Get(read.Layer, key, read.Target); err != nil {
			return nil, err
		}
		results[i] = settings.LayerReadResult{}
	}
	return results, nil
}

type fakeKV struct {
	mu           sync.Mutex
	values       map[string]float64
	raw          map[string]string
	ttls         map[string]time.Duration
	readErr      error
	incrementErr error
}

func newFakeKV() *fakeKV {
	return &fakeKV{
		values: make(map[string]float64),
		raw:    make(map[string]string),
		ttls:   make(map[string]time.Duration),
	}
}

func (k *fakeKV) Get(_ context.Context, key string) ([]byte, bool, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.readErr != nil {
		return nil, false, k.readErr
	}
	if raw, ok := k.raw[key]; ok {
		return []byte(raw), true, nil
	}
	value, ok := k.values[key]
	if !ok {
		return nil, false, nil
	}
	return []byte(strconv.FormatFloat(value, 'g', -1, 64)), true, nil
}

func (k *fakeKV) Set(context.Context, string, []byte, time.Duration) error { return nil }
func (k *fakeKV) Delete(context.Context, string) error                     { return nil }

func (k *fakeKV) IncrByFloat(_ context.Context, key string, delta float64) (float64, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.incrementErr != nil {
		return 0, k.incrementErr
	}
	k.values[key] += delta
	return k.values[key], nil
}

func (k *fakeKV) IncrByFloatWithTTL(_ context.Context, key string, delta float64, ttl time.Duration) (float64, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.incrementErr != nil {
		return 0, k.incrementErr
	}
	if _, live := k.values[key]; !live {
		k.ttls[key] = ttl
	}
	k.values[key] += delta
	return k.values[key], nil
}

func (k *fakeKV) CompareAndSwap(context.Context, string, []byte, []byte) (bool, error) {
	return false, nil
}

func (k *fakeKV) SetIfAbsent(context.Context, string, []byte, time.Duration) (bool, error) {
	return false, nil
}

func (k *fakeKV) value(key string) float64 {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.values[key]
}

func (k *fakeKV) ttlOf(key string) time.Duration {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.ttls[key]
}

func (k *fakeKV) size() int {
	k.mu.Lock()
	defer k.mu.Unlock()
	return len(k.values) + len(k.raw)
}

func (k *fakeKV) seed(key string, value float64) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.values[key] = value
}

func (k *fakeKV) putRaw(key, raw string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.raw[key] = raw
}

type fakeReader struct {
	endpoints        []string
	addressEndpoints []string
}

func (r fakeReader) Decode(_ string, target any) error {
	cfg, ok := target.(*Config)
	if !ok {
		return errors.New("unsupported target")
	}
	cfg.Endpoints = r.endpoints
	cfg.AddressEndpoints = r.addressEndpoints
	return nil
}

func registryWith(t *testing.T, endpoints []string) *core.Registry {
	t.Helper()
	return registryReading(t, fakeReader{endpoints: endpoints})
}

func registryReading(t *testing.T, reader fakeReader) *core.Registry {
	t.Helper()
	reg := core.New()
	reg.Register(config.Module())
	reg.Supply(reader, config.ModuleName)
	return reg
}
