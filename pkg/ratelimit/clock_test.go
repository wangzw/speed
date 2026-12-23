package ratelimit

import (
	"context"
	"errors"
	nethttp "net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/vislake/speed/pkg/clock"
	"github.com/vislake/speed/pkg/clock/clocktest"
	"github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/core"
	speedhttp "github.com/vislake/speed/pkg/http"
)

// limiterOnManualClock builds the module's product on a private registry that
// supplies m for the clock module.
func limiterOnManualClock(t *testing.T, endpoints, addressEndpoints []string, m *clocktest.Manual) *limiter {
	t.Helper()
	reg := core.New()
	reg.Register(config.Module())
	reg.Supply(fakeReader{endpoints: endpoints, addressEndpoints: addressEndpoints}, config.ModuleName)
	reg.Register(clock.Module())
	reg.Supply(m, clock.ModuleName)
	product, err := Module().New(context.Background(), reg)
	if err != nil {
		t.Fatalf("Module().New: %v", err)
	}
	l, ok := product.(*limiter)
	if !ok {
		t.Fatalf("Module().New returned %T, want *limiter", product)
	}
	return l
}

// TestModuleDeclaresTheOptionalClockRequirement pins the descriptor's one
// optional construction-time requirement.
func TestModuleDeclaresTheOptionalClockRequirement(t *testing.T) {
	requires := Module().Requires
	if len(requires) != 1 {
		t.Fatalf("Requires has %d entries, want one optional clock requirement", len(requires))
	}
	if requires[0].Token != (*clock.Clock)(nil) {
		t.Fatalf("Requires[0].Token = %T, want (*clock.Clock)(nil)", requires[0].Token)
	}
	if !requires[0].Optional {
		t.Fatal("Requires[0].Optional = false, want true")
	}
}

// TestWindowWeightAndBoundaryFollowTheModulesClock checks that a decision
// applies the weight the module's clock gives and that crossing the window
// boundary counts in the next window.
func TestWindowWeightAndBoundaryFollowTheModulesClock(t *testing.T) {
	const window = time.Minute
	width := int64(window)
	start := pinnedAt.UnixNano() / width * width
	manual := clocktest.New(time.Unix(0, start+3*width/4))
	l := limiterOnManualClock(t, []string{testEndpoint}, nil, manual)
	counters := newFakeKV()
	l.counters = counters
	l.store = &fakeStore{values: map[string]any{windowPath: window, limitPath: 3}}
	subject := accountKey(t)
	index := start / width
	counters.seed(countKey(testEndpoint, "", subject, index-1), 10)

	// At three quarters into the window the previous ten requests weigh a
	// quarter, so the estimate is 1 + 10/4 = 3.5 and the limit of three refuses.
	d, c := decideWith(t, l, context.Background(), speedhttp.Entry{}, false)
	if d.tripped != "" {
		t.Fatalf("the decision tripped %q, want none", d.tripped)
	}
	if got := c.Writer.Status(); got != nethttp.StatusTooManyRequests {
		t.Fatalf("the decision at three quarters into the window answered %d, want 429 from the weighted estimate 3.5 against a limit of 3", got)
	}
	if got := c.Writer.Header().Get("Retry-After"); got != "15" {
		t.Fatalf("Retry-After is %q, want 15 seconds left of the window", got)
	}
	if got := counters.value(countKey(testEndpoint, "", subject, index)); got != 1 {
		t.Fatalf("the current window holds %v, want the one refused request counted", got)
	}

	manual.Advance(window)

	d, c = decideWith(t, l, context.Background(), speedhttp.Entry{}, false)
	if d.tripped != "" {
		t.Fatalf("the decision in the next window tripped %q, want none", d.tripped)
	}
	if got := c.Writer.Status(); got == nethttp.StatusTooManyRequests {
		t.Fatalf("the decision in the next window answered %d, want it let through: the previous count weights a quarter of one against a limit of 3", got)
	}
	if got := counters.value(countKey(testEndpoint, "", subject, index+1)); got != 1 {
		t.Fatalf("the next window holds %v, want the one request counted under the new window index", got)
	}
	if got := counters.value(countKey(testEndpoint, "", subject, index)); got != 1 {
		t.Fatalf("the previous window holds %v, want it unchanged at one", got)
	}
}

// TestTheFailureSignalRecoversOnTheModulesClock checks that a failure class
// recovers only once the module's clock passes the quiet period after its last
// failure.
func TestTheFailureSignalRecoversOnTheModulesClock(t *testing.T) {
	manual := clocktest.New(pinnedAt)
	l := limiterOnManualClock(t, []string{testEndpoint}, nil, manual)
	var out lockedBuffer
	l.signal.out = &out
	l.counters = &fakeKV{readErr: errors.New("backend down")}
	l.store = &fakeStore{values: map[string]any{windowPath: time.Minute, limitPath: 10}}

	if tripped := decideOnce(t, l, context.Background()).tripped; tripped != reasonCounterRead {
		t.Fatalf("the failing decision tripped %q, want %q", tripped, reasonCounterRead)
	}
	if !containsLine(out.String(), "letting requests through", string(reasonCounterRead)) {
		t.Fatalf("the failure was not reported:\n%s", out.String())
	}

	l.counters = newFakeKV()
	manual.Advance(recoveryQuiet - time.Second)
	if tripped := decideOnce(t, l, context.Background()).tripped; tripped != "" {
		t.Fatalf("the passing decision tripped %q, want none", tripped)
	}
	if containsLine(out.String(), "back to limiting", string(reasonCounterRead)) {
		t.Fatalf("the signal reported recovery before the clock passed the quiet period:\n%s", out.String())
	}

	manual.Advance(2 * time.Second)
	if tripped := decideOnce(t, l, context.Background()).tripped; tripped != "" {
		t.Fatalf("the passing decision tripped %q, want none", tripped)
	}
	if !containsLine(out.String(), "back to limiting", string(reasonCounterRead)) {
		t.Fatalf("the signal did not report recovery after the clock passed the quiet period:\n%s", out.String())
	}
}

// TestTheAddressShieldRefillsOnTheModulesClock checks that the shield's token
// bucket refills when the module's clock advances, with the manual clock far
// in the past and far in the future.
func TestTheAddressShieldRefillsOnTheModulesClock(t *testing.T) {
	starts := []struct {
		name  string
		start time.Time
	}{
		{name: "manual clock far in the past", start: time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)},
		{name: "manual clock far in the future", start: time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC)},
	}
	for _, sc := range starts {
		t.Run(sc.name, func(t *testing.T) {
			manual := clocktest.New(sc.start)
			l := limiterOnManualClock(t, nil, []string{testEndpoint}, manual)
			l.store = &fakeStore{values: map[string]any{
				addressRatePath:    1,
				addressBurstPath:   1,
				addressPenaltyPath: 0,
			}}

			call := func() (int, string) {
				rec := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(rec)
				c.Request = httptest.NewRequest(nethttp.MethodGet, "/things", nil)
				l.shield(c, speedhttp.Entry{}, false)
				return c.Writer.Status(), rec.Header().Get("Retry-After")
			}
			first, _ := call()
			if first == nethttp.StatusTooManyRequests {
				t.Fatalf("the first request on a full bucket answered %d, want it let through", first)
			}
			second, retryAfter := call()
			if second != nethttp.StatusTooManyRequests {
				t.Fatalf("the second request at the same instant answered %d, want 429 from the spent bucket", second)
			}
			if retryAfter != "1" {
				t.Errorf("Retry-After is %q, want 1 second from the module clock", retryAfter)
			}

			manual.Advance(time.Second)
			third, _ := call()
			if third == nethttp.StatusTooManyRequests {
				t.Fatalf("after the clock advanced by one refill period the request was still refused (%d; statuses %d %d %d)",
					third, first, second, third)
			}
		})
	}
}

// TestTheAddressShieldLimitChangeTakesEffectAtTheModulesClock checks that a
// changed shield rate and burst are applied at the module clock's reading.
func TestTheAddressShieldLimitChangeTakesEffectAtTheModulesClock(t *testing.T) {
	starts := []struct {
		name  string
		start time.Time
	}{
		{name: "manual clock far in the past", start: time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)},
		{name: "manual clock far in the future", start: time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC)},
	}
	for _, sc := range starts {
		t.Run(sc.name, func(t *testing.T) {
			manual := clocktest.New(sc.start)
			l := limiterOnManualClock(t, nil, []string{testEndpoint}, manual)
			l.store = &fakeStore{values: map[string]any{
				addressRatePath:    1,
				addressBurstPath:   1,
				addressPenaltyPath: 0,
			}}

			call := func() int {
				c, _ := gin.CreateTestContext(httptest.NewRecorder())
				c.Request = httptest.NewRequest(nethttp.MethodGet, "/things", nil)
				l.shield(c, speedhttp.Entry{}, false)
				return c.Writer.Status()
			}
			if first := call(); first == nethttp.StatusTooManyRequests {
				t.Fatalf("the first request on a full bucket answered %d, want it let through", first)
			}
			manual.Advance(500 * time.Millisecond)
			l.store = &fakeStore{values: map[string]any{
				addressRatePath:    2,
				addressBurstPath:   1,
				addressPenaltyPath: 0,
			}}
			if second := call(); second != nethttp.StatusTooManyRequests {
				t.Fatalf("the request after half a second at rate 1 answered %d, want 429: the rate "+
					"change takes effect from now, not retroactively", second)
			}
			manual.Advance(250 * time.Millisecond)
			if third := call(); third == nethttp.StatusTooManyRequests {
				t.Fatalf("the request after a quarter second at the new rate 2 was refused (%d)", third)
			}
		})
	}
}
