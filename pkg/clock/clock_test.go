package clock

import (
	"strings"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/core/coretest"
)

// TestRealReturnsTheSameComparableClock checks that Real returns the same comparable value on every call.
func TestRealReturnsTheSameComparableClock(t *testing.T) {
	if Real() != Real() {
		t.Fatal("Real() returned unequal values on two calls")
	}
}

// TestRealTimerDelivers checks that the real clock delivers a timer and that Stop and Reset work.
func TestRealTimerDelivers(t *testing.T) {
	fired := receiveWithin(t, Real().NewTimer(5*time.Millisecond).C())
	if fired.IsZero() {
		t.Fatal("the timer sent a zero time")
	}

	stopped := Real().NewTimer(time.Hour)
	if !stopped.Stop() {
		t.Fatal("Stop() on an active timer returned false")
	}

	active := Real().NewTimer(time.Hour)
	if !active.Reset(5 * time.Millisecond) {
		t.Fatal("Reset() on an active timer returned false")
	}
	receiveWithin(t, active.C())
}

// TestRealAfterFuncDelivers checks that AfterFunc runs its function and returns a nil-channel timer.
func TestRealAfterFuncDelivers(t *testing.T) {
	fired := make(chan struct{})
	timer := Real().AfterFunc(5*time.Millisecond, func() { close(fired) })
	if timer.C() != nil {
		t.Fatal("the AfterFunc timer has a non-nil channel")
	}
	select {
	case <-fired:
	case <-time.After(coretest.Scale(5 * time.Second)):
		t.Fatal("timed out waiting for AfterFunc")
	}

	pending := Real().AfterFunc(time.Hour, func() {})
	if !pending.Stop() {
		t.Fatal("Stop() on a pending AfterFunc timer returned false")
	}
}

// TestRealTickerDelivers checks that the real clock delivers ticks and resets its period.
func TestRealTickerDelivers(t *testing.T) {
	ticker := Real().NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	receiveWithin(t, ticker.C())
	ticker.Reset(5 * time.Millisecond)
	receiveWithin(t, ticker.C())
}

// TestRealTickerPanicsOnNonPositivePeriod checks that tickers panic on non-positive periods.
func TestRealTickerPanicsOnNonPositivePeriod(t *testing.T) {
	assertPanics(t, func() { Real().NewTicker(0) })
	assertPanics(t, func() { Real().NewTicker(-time.Millisecond) })

	ticker := Real().NewTicker(time.Millisecond)
	defer ticker.Stop()
	assertPanics(t, func() { ticker.Reset(0) })
	assertPanics(t, func() { ticker.Reset(-time.Millisecond) })
}

// TestNowUTCStripsMonotonicReadingAndConvertsToUTC checks UTC conversion, monotonic stripping and the nil clock.
func TestNowUTCStripsMonotonicReadingAndConvertsToUTC(t *testing.T) {
	source := time.Now()
	stub := &stubClock{now: source}
	got := NowUTC(stub)
	if got.Location() != time.UTC {
		t.Fatalf("Location() = %v, want UTC", got.Location())
	}
	if !got.Equal(got.Round(0)) {
		t.Fatal("NowUTC kept a monotonic reading")
	}
	if strings.Contains(got.String(), " m=") {
		t.Fatalf("String() = %q, want no monotonic reading", got.String())
	}
	if !got.Equal(source) {
		t.Fatalf("NowUTC = %v, want the same instant as %v", got, source)
	}

	nilReading := NowUTC(nil)
	if nilReading.Location() != time.UTC {
		t.Fatalf("NowUTC(nil).Location() = %v, want UTC", nilReading.Location())
	}
	if strings.Contains(nilReading.String(), " m=") {
		t.Fatalf("NowUTC(nil).String() = %q, want no monotonic reading", nilReading.String())
	}
	now := time.Now().UTC()
	if nilReading.Before(now.Add(-time.Second)) || nilReading.After(now.Add(time.Second)) {
		t.Fatalf("NowUTC(nil) = %v, want a reading near %v", nilReading, now)
	}
}

func receiveWithin[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(coretest.Scale(5 * time.Second)):
		t.Fatal("timed out waiting for the real clock")
		var zero T
		return zero
	}
}

func assertPanics(t *testing.T, f func()) {
	t.Helper()
	defer func() {
		if recover() == nil {
			t.Fatal("expected a panic")
		}
	}()
	f()
}
