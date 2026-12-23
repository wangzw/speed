// Package clock provides an injectable time source for modules: reading the
// current instant, arming timers and tickers, context deadlines that end by
// the clock, and the clock module a host supplies an instance for.
// The design is in docs/design/modules/design-clock.md.
package clock

import "time"

// Clock is the time source a module takes from the registry.
type Clock interface {
	// Now returns the current instant.
	Now() time.Time
	// NewTimer returns a Timer that fires after d.
	NewTimer(d time.Duration) Timer
	// NewTicker returns a Ticker that fires every d. It panics when d is not positive.
	NewTicker(d time.Duration) Ticker
	// AfterFunc returns a Timer whose channel is nil and runs f in its own goroutine after d.
	AfterFunc(d time.Duration, f func()) Timer
}

// Timer is a one-shot timer that sends a value on C when it fires.
type Timer interface {
	// C returns the channel the timer sends on; it is nil for a timer from AfterFunc.
	C() <-chan time.Time
	// Stop prevents the timer from firing and reports whether it stopped it.
	Stop() bool
	// Reset reschedules the timer to fire after d and reports whether it was active before.
	Reset(d time.Duration) bool
}

// Ticker is a periodic timer that sends a value on C every period.
type Ticker interface {
	// C returns the channel the ticker sends on.
	C() <-chan time.Time
	// Stop turns the ticker off without closing C.
	Stop()
	// Reset changes the period to d and schedules the next tick after d. It panics when d is not positive.
	Reset(d time.Duration)
}

type realClock struct{}

var real Clock = realClock{}

// Real returns the real clock. Every call returns the same comparable value.
func Real() Clock { return real }

// NowUTC returns c's reading in UTC without a monotonic reading. A nil c is Real().
func NowUTC(c Clock) time.Time {
	if c == nil {
		c = Real()
	}
	return c.Now().UTC()
}

func (realClock) Now() time.Time { return time.Now() }

func (realClock) NewTimer(d time.Duration) Timer {
	return realTimer{timer: time.NewTimer(d)}
}

func (realClock) NewTicker(d time.Duration) Ticker {
	return realTicker{ticker: time.NewTicker(d)}
}

func (realClock) AfterFunc(d time.Duration, f func()) Timer {
	return realTimer{timer: time.AfterFunc(d, f)}
}

type realTimer struct {
	timer *time.Timer
}

func (t realTimer) C() <-chan time.Time { return t.timer.C }

func (t realTimer) Stop() bool { return t.timer.Stop() }

func (t realTimer) Reset(d time.Duration) bool { return t.timer.Reset(d) }

type realTicker struct {
	ticker *time.Ticker
}

func (t realTicker) C() <-chan time.Time { return t.ticker.C }

func (t realTicker) Stop() { t.ticker.Stop() }

func (t realTicker) Reset(d time.Duration) { t.ticker.Reset(d) }

var (
	_ Clock  = realClock{}
	_ Timer  = realTimer{}
	_ Ticker = realTicker{}
)
