package clocktest

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/clock"
	"github.com/vislake/speed/pkg/core/coretest"
)

var _ clock.Clock = (*Manual)(nil)

func testStart() time.Time {
	return time.Date(2026, time.December, 23, 10, 0, 0, 0, time.UTC)
}

func waitValue[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(coretest.Scale(5 * time.Second)):
		t.Fatal("timed out waiting for a value")
		var zero T
		return zero
	}
}

func waitClosed(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(coretest.Scale(5 * time.Second)):
		t.Fatal("timed out waiting for the channel to close")
	}
}

func assertEmpty[T any](t *testing.T, ch <-chan T) {
	t.Helper()
	select {
	case v := <-ch:
		t.Fatalf("received %v, want no value", v)
	default:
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

func manualTimerOf(t *testing.T, timer clock.Timer) *manualTimer {
	t.Helper()
	mt, ok := timer.(*manualTimer)
	if !ok {
		t.Fatalf("timer is %T, want *manualTimer", timer)
	}
	return mt
}

func assertDeadlines(t *testing.T, m *Manual, want []time.Time) {
	t.Helper()
	got := m.Deadlines()
	if len(got) != len(want) {
		t.Fatalf("Deadlines() = %v (%d), want %v (%d)", got, len(got), want, len(want))
	}
	for i := range want {
		if !got[i].Equal(want[i]) {
			t.Fatalf("Deadlines()[%d] = %v, want %v (all %v)", i, got[i], want[i], got)
		}
	}
	if waiters := m.Waiters(); len(got) != waiters {
		t.Fatalf("len(Deadlines()) = %d, Waiters() = %d, want the same", len(got), waiters)
	}
	next, ok := m.NextDeadline()
	if len(got) == 0 {
		if ok {
			t.Fatalf("NextDeadline() = (%v, true), want (_, false) with no deadlines", next)
		}
		return
	}
	if !ok || !next.Equal(got[0]) {
		t.Fatalf("NextDeadline() = (%v, %v), want (%v, true)", next, ok, got[0])
	}
}

// TestNowAdvanceAndSetMoveTheReading checks that New starts at its argument and Advance and Set move the reading.
func TestNowAdvanceAndSetMoveTheReading(t *testing.T) {
	start := testStart()
	m := New(start)
	if !m.Now().Equal(start) {
		t.Fatalf("Now() = %v, want %v", m.Now(), start)
	}

	m.Advance(3 * time.Second)
	if want := start.Add(3 * time.Second); !m.Now().Equal(want) {
		t.Fatalf("Now() = %v, want %v", m.Now(), want)
	}

	later := start.Add(time.Hour)
	m.Set(later)
	if !m.Now().Equal(later) {
		t.Fatalf("Now() = %v, want %v", m.Now(), later)
	}

	m.Advance(-10 * time.Minute)
	if want := later.Add(-10 * time.Minute); !m.Now().Equal(want) {
		t.Fatalf("Now() = %v, want %v", m.Now(), want)
	}
}

// TestFiringOrderFollowsDeadlineThenArmingOrder checks that waiters due at a reading are handed out in deadline order with ties in arming order.
func TestFiringOrderFollowsDeadlineThenArmingOrder(t *testing.T) {
	start := testStart()
	m := New(start)
	late := m.NewTimer(20 * time.Second)
	firstTie := m.NewTimer(10 * time.Second)
	early := m.NewTimer(5 * time.Second)
	secondTie := m.NewTimer(10 * time.Second)

	m.mu.Lock()
	due := m.dueLocked(start.Add(15 * time.Second))
	m.mu.Unlock()

	wantDeadlines := []time.Time{
		start.Add(5 * time.Second),
		start.Add(10 * time.Second),
		start.Add(10 * time.Second),
	}
	if len(due) != len(wantDeadlines) {
		t.Fatalf("due waiters = %d, want %d", len(due), len(wantDeadlines))
	}
	for i, w := range due {
		if !w.deadline.Equal(wantDeadlines[i]) {
			t.Fatalf("due[%d].deadline = %v, want %v", i, w.deadline, wantDeadlines[i])
		}
	}
	if due[0].timer != manualTimerOf(t, early) ||
		due[1].timer != manualTimerOf(t, firstTie) ||
		due[2].timer != manualTimerOf(t, secondTie) {
		t.Fatal("waiters due at the same reading are not in arming order")
	}
	if slices.ContainsFunc(due, func(w *waiter) bool { return w.timer == manualTimerOf(t, late) }) {
		t.Fatal("a waiter with a later deadline is in the due set")
	}
	if m.Waiters() != 4 {
		t.Fatalf("Waiters() = %d, want 4", m.Waiters())
	}

	m.Advance(15 * time.Second)
	for _, want := range []struct {
		timer    clock.Timer
		deadline time.Time
	}{
		{timer: early, deadline: start.Add(5 * time.Second)},
		{timer: firstTie, deadline: start.Add(10 * time.Second)},
		{timer: secondTie, deadline: start.Add(10 * time.Second)},
	} {
		if got := waitValue(t, want.timer.C()); !got.Equal(want.deadline) {
			t.Fatalf("timer sent %v, want %v", got, want.deadline)
		}
	}
	assertEmpty(t, late.C())
	if deadline, ok := m.NextDeadline(); !ok || !deadline.Equal(start.Add(20*time.Second)) {
		t.Fatalf("NextDeadline() = (%v, %v), want (%v, true)", deadline, ok, start.Add(20*time.Second))
	}
	if m.Waiters() != 1 {
		t.Fatalf("Waiters() = %d, want 1", m.Waiters())
	}
}

// TestTimerSendsItsDeadlineInstant checks that a timer sends its deadline rather than the reading that crossed it.
func TestTimerSendsItsDeadlineInstant(t *testing.T) {
	start := testStart()
	m := New(start)
	timer := m.NewTimer(10 * time.Second)
	m.Advance(25 * time.Second)
	if got := waitValue(t, timer.C()); !got.Equal(start.Add(10 * time.Second)) {
		t.Fatalf("timer sent %v, want %v", got, start.Add(10*time.Second))
	}
}

// TestSetBackwardsFiresNothingAndKeepsAbsoluteDeadlines checks that moving backwards fires nothing and deadlines stay absolute.
func TestSetBackwardsFiresNothingAndKeepsAbsoluteDeadlines(t *testing.T) {
	start := testStart()
	m := New(start)
	timer := m.NewTimer(10 * time.Second)
	ticker := m.NewTicker(10 * time.Second)

	m.Set(start.Add(5 * time.Second))
	assertEmpty(t, timer.C())
	assertEmpty(t, ticker.C())
	m.Set(start.Add(time.Second))
	assertEmpty(t, timer.C())
	assertEmpty(t, ticker.C())
	if deadline, ok := m.NextDeadline(); !ok || !deadline.Equal(start.Add(10*time.Second)) {
		t.Fatalf("NextDeadline() = (%v, %v), want (%v, true)", deadline, ok, start.Add(10*time.Second))
	}
	if m.Waiters() != 2 {
		t.Fatalf("Waiters() = %d, want 2", m.Waiters())
	}

	m.Set(start.Add(10 * time.Second))
	if got := waitValue(t, timer.C()); !got.Equal(start.Add(10 * time.Second)) {
		t.Fatalf("timer sent %v, want %v", got, start.Add(10*time.Second))
	}
	if got := waitValue(t, ticker.C()); !got.Equal(start.Add(10 * time.Second)) {
		t.Fatalf("ticker sent %v, want %v", got, start.Add(10*time.Second))
	}
	if deadline, ok := m.NextDeadline(); !ok || !deadline.Equal(start.Add(20*time.Second)) {
		t.Fatalf("NextDeadline() = (%v, %v), want (%v, true)", deadline, ok, start.Add(20*time.Second))
	}
	if m.Waiters() != 1 {
		t.Fatalf("Waiters() = %d, want 1", m.Waiters())
	}
}

// TestTickerCrossingPeriodsSendsOnlyLastPeriodInstant checks that one advance over several periods sends the last period instant once and re-arms past the reading.
func TestTickerCrossingPeriodsSendsOnlyLastPeriodInstant(t *testing.T) {
	start := testStart()
	m := New(start)
	ticker := m.NewTicker(30 * time.Second)
	m.Advance(75 * time.Second)
	if got := waitValue(t, ticker.C()); !got.Equal(start.Add(60 * time.Second)) {
		t.Fatalf("ticker sent %v, want %v", got, start.Add(60*time.Second))
	}
	assertEmpty(t, ticker.C())
	if m.Waiters() != 1 {
		t.Fatalf("Waiters() = %d, want 1", m.Waiters())
	}
	if deadline, ok := m.NextDeadline(); !ok || !deadline.Equal(start.Add(90*time.Second)) {
		t.Fatalf("NextDeadline() = (%v, %v), want (%v, true)", deadline, ok, start.Add(90*time.Second))
	}
}

// TestTickerDropsTickWhileChannelHoldsValue checks that a tick is dropped when the channel is still full and the next deadline still advances.
func TestTickerDropsTickWhileChannelHoldsValue(t *testing.T) {
	start := testStart()
	m := New(start)
	ticker := m.NewTicker(10 * time.Second)

	m.Advance(10 * time.Second)
	m.Advance(10 * time.Second)
	if deadline, ok := m.NextDeadline(); !ok || !deadline.Equal(start.Add(30*time.Second)) {
		t.Fatalf("NextDeadline() = (%v, %v), want (%v, true)", deadline, ok, start.Add(30*time.Second))
	}
	if got := waitValue(t, ticker.C()); !got.Equal(start.Add(10 * time.Second)) {
		t.Fatalf("ticker sent %v, want %v", got, start.Add(10*time.Second))
	}

	m.Advance(10 * time.Second)
	if deadline, ok := m.NextDeadline(); !ok || !deadline.Equal(start.Add(40*time.Second)) {
		t.Fatalf("NextDeadline() = (%v, %v), want (%v, true)", deadline, ok, start.Add(40*time.Second))
	}
	if got := waitValue(t, ticker.C()); !got.Equal(start.Add(30 * time.Second)) {
		t.Fatalf("ticker sent %v, want %v", got, start.Add(30*time.Second))
	}
}

// TestNonPositiveDurationsFireAtArming checks that timers and AfterFuncs with non-positive durations fire at the arming reading.
func TestNonPositiveDurationsFireAtArming(t *testing.T) {
	start := testStart()
	m := New(start)

	zero := m.NewTimer(0)
	if m.Waiters() != 0 {
		t.Fatalf("Waiters() = %d, want 0", m.Waiters())
	}
	if got := waitValue(t, zero.C()); !got.Equal(start) {
		t.Fatalf("timer with zero duration sent %v, want %v", got, start)
	}
	if zero.Stop() {
		t.Fatal("Stop() on a timer fired at arming returned true")
	}

	m.Advance(5 * time.Second)
	negative := m.NewTimer(-time.Hour)
	if got := waitValue(t, negative.C()); !got.Equal(start.Add(5 * time.Second)) {
		t.Fatalf("timer with negative duration sent %v, want %v", got, start.Add(5*time.Second))
	}

	ran := make(chan time.Time, 2)
	m.AfterFunc(0, func() { ran <- m.Now() })
	negativeFunc := m.AfterFunc(-time.Second, func() { ran <- m.Now() })
	if negativeFunc.C() != nil {
		t.Fatal("AfterFunc timer has a non-nil channel")
	}
	for i := 0; i < 2; i++ {
		if got := waitValue(t, ran); !got.Equal(start.Add(5 * time.Second)) {
			t.Fatalf("AfterFunc with non-positive duration read %v, want %v", got, start.Add(5*time.Second))
		}
	}
	if m.Waiters() != 0 {
		t.Fatalf("Waiters() = %d, want 0", m.Waiters())
	}
}

// TestTimerStopAndResetReturnValuesAndDiscardUnreadValues checks Stop and Reset return values, including true when they discard a fired unread value.
func TestTimerStopAndResetReturnValuesAndDiscardUnreadValues(t *testing.T) {
	start := testStart()
	m := New(start)

	active := m.NewTimer(10 * time.Second)
	if !active.Stop() {
		t.Fatal("Stop() on an active timer returned false")
	}
	if active.Stop() {
		t.Fatal("second Stop() returned true")
	}
	m.Advance(20 * time.Second)
	assertEmpty(t, active.C())

	if active.Reset(5 * time.Second) {
		t.Fatal("Reset() on a stopped timer returned true")
	}
	if m.Waiters() != 1 {
		t.Fatalf("Waiters() = %d, want 1", m.Waiters())
	}
	if !active.Reset(6 * time.Second) {
		t.Fatal("Reset() on an active timer returned false")
	}
	if deadline, ok := m.NextDeadline(); !ok || !deadline.Equal(start.Add(26*time.Second)) {
		t.Fatalf("NextDeadline() = (%v, %v), want (%v, true)", deadline, ok, start.Add(26*time.Second))
	}
	if !active.Stop() {
		t.Fatal("Stop() after Reset() returned false")
	}
	m.Advance(10 * time.Second)
	assertEmpty(t, active.C())

	m = New(start)
	firedStop := m.NewTimer(5 * time.Second)
	m.Advance(5 * time.Second)
	if !firedStop.Stop() {
		t.Fatal("Stop() on a fired timer with an unread value returned false")
	}
	assertEmpty(t, firedStop.C())
	if firedStop.Stop() {
		t.Fatal("Stop() after discarding the unread value returned true")
	}

	m = New(start)
	firedReset := m.NewTimer(5 * time.Second)
	m.Advance(5 * time.Second)
	if !firedReset.Reset(10 * time.Second) {
		t.Fatal("Reset() on a fired timer with an unread value returned false")
	}
	assertEmpty(t, firedReset.C())
	if deadline, ok := m.NextDeadline(); !ok || !deadline.Equal(start.Add(15*time.Second)) {
		t.Fatalf("NextDeadline() = (%v, %v), want (%v, true)", deadline, ok, start.Add(15*time.Second))
	}
	m.Advance(10 * time.Second)
	if got := waitValue(t, firedReset.C()); !got.Equal(start.Add(15 * time.Second)) {
		t.Fatalf("reset timer sent %v, want %v", got, start.Add(15*time.Second))
	}

	m = New(start)
	immediate := m.NewTimer(time.Hour)
	if !immediate.Reset(0) {
		t.Fatal("Reset(0) on an active timer returned false")
	}
	if got := waitValue(t, immediate.C()); !got.Equal(start) {
		t.Fatalf("timer reset with zero duration sent %v, want %v", got, start)
	}
	if immediate.Reset(-time.Second) {
		t.Fatal("Reset(-1s) on a fired timer returned true")
	}
	if got := waitValue(t, immediate.C()); !got.Equal(start) {
		t.Fatalf("timer reset with a negative duration sent %v, want %v", got, start)
	}
	if m.Waiters() != 0 {
		t.Fatalf("Waiters() = %d, want 0", m.Waiters())
	}
}

// TestAfterFuncStopAndReset checks that Stop cancels a pending AfterFunc and Reset schedules it again.
func TestAfterFuncStopAndReset(t *testing.T) {
	m := New(testStart())
	calls := make(chan struct{}, 2)
	timer := m.AfterFunc(5*time.Second, func() { calls <- struct{}{} })
	if timer.C() != nil {
		t.Fatal("AfterFunc timer has a non-nil channel")
	}
	if !timer.Stop() {
		t.Fatal("Stop() on an active AfterFunc timer returned false")
	}
	m.Advance(5 * time.Second)
	select {
	case <-calls:
		t.Fatal("a stopped AfterFunc ran")
	default:
	}
	if timer.Reset(5 * time.Second) {
		t.Fatal("Reset() on a stopped AfterFunc timer returned true")
	}
	m.Advance(5 * time.Second)
	waitValue(t, calls)
	m.Advance(5 * time.Second)
	select {
	case <-calls:
		t.Fatal("AfterFunc ran a second time without Reset")
	default:
	}
}

// TestTickerStopAndReset checks that Stop removes a ticker and Reset schedules it from the current reading.
func TestTickerStopAndReset(t *testing.T) {
	start := testStart()
	m := New(start)
	ticker := m.NewTicker(10 * time.Second)
	m.Advance(7 * time.Second)
	assertEmpty(t, ticker.C())

	ticker.Reset(5 * time.Second)
	if deadline, ok := m.NextDeadline(); !ok || !deadline.Equal(start.Add(12*time.Second)) {
		t.Fatalf("NextDeadline() = (%v, %v), want (%v, true)", deadline, ok, start.Add(12*time.Second))
	}
	m.Advance(5 * time.Second)
	if got := waitValue(t, ticker.C()); !got.Equal(start.Add(12 * time.Second)) {
		t.Fatalf("ticker sent %v, want %v", got, start.Add(12*time.Second))
	}

	ticker.Stop()
	if m.Waiters() != 0 {
		t.Fatalf("Waiters() = %d, want 0", m.Waiters())
	}
	if deadline, ok := m.NextDeadline(); ok {
		t.Fatalf("NextDeadline() = (%v, true), want (_, false)", deadline)
	}
	m.Advance(100 * time.Second)
	assertEmpty(t, ticker.C())
}

// TestTickerStopAndResetDiscardUnreadTick checks that a tick left unread is discarded when Stop or Reset returns.
func TestTickerStopAndResetDiscardUnreadTick(t *testing.T) {
	start := testStart()
	m := New(start)
	stopped := m.NewTicker(10 * time.Second)
	m.Advance(10 * time.Second)
	stopped.Stop()
	assertEmpty(t, stopped.C())

	m = New(start)
	reset := m.NewTicker(10 * time.Second)
	m.Advance(10 * time.Second)
	reset.Reset(5 * time.Second)
	assertEmpty(t, reset.C())
	if deadline, ok := m.NextDeadline(); !ok || !deadline.Equal(start.Add(15*time.Second)) {
		t.Fatalf("NextDeadline() = (%v, %v), want (%v, true)", deadline, ok, start.Add(15*time.Second))
	}
	m.Advance(5 * time.Second)
	if got := waitValue(t, reset.C()); !got.Equal(start.Add(15 * time.Second)) {
		t.Fatalf("ticker sent %v, want %v", got, start.Add(15*time.Second))
	}
}

// TestTickerPanicsOnNonPositivePeriod checks that NewTicker and Ticker.Reset panic on non-positive periods without disturbing the ticker.
func TestTickerPanicsOnNonPositivePeriod(t *testing.T) {
	start := testStart()
	m := New(start)
	assertPanics(t, func() { m.NewTicker(0) })
	assertPanics(t, func() { m.NewTicker(-time.Millisecond) })

	ticker := m.NewTicker(time.Second)
	defer ticker.Stop()
	assertPanics(t, func() { ticker.Reset(0) })
	assertPanics(t, func() { ticker.Reset(-time.Millisecond) })
	if deadline, ok := m.NextDeadline(); !ok || !deadline.Equal(start.Add(time.Second)) {
		t.Fatalf("NextDeadline() = (%v, %v), want (%v, true)", deadline, ok, start.Add(time.Second))
	}
	if m.Waiters() != 1 {
		t.Fatalf("Waiters() = %d, want 1", m.Waiters())
	}
}

// TestWaitersAndNextDeadlineTrackArmingFiringAndStopping checks Waiters and NextDeadline as waiters are armed, fire and stop.
func TestWaitersAndNextDeadlineTrackArmingFiringAndStopping(t *testing.T) {
	start := testStart()
	m := New(start)
	if m.Waiters() != 0 {
		t.Fatalf("Waiters() = %d, want 0", m.Waiters())
	}
	if deadline, ok := m.NextDeadline(); ok {
		t.Fatalf("NextDeadline() = (%v, true), want (_, false)", deadline)
	}

	timer := m.NewTimer(10 * time.Second)
	ticker := m.NewTicker(30 * time.Second)
	after := make(chan struct{})
	m.AfterFunc(5*time.Second, func() { close(after) })
	if m.Waiters() != 3 {
		t.Fatalf("Waiters() = %d, want 3", m.Waiters())
	}
	if deadline, ok := m.NextDeadline(); !ok || !deadline.Equal(start.Add(5*time.Second)) {
		t.Fatalf("NextDeadline() = (%v, %v), want (%v, true)", deadline, ok, start.Add(5*time.Second))
	}

	if !timer.Stop() {
		t.Fatal("Stop() on an active timer returned false")
	}
	if m.Waiters() != 2 {
		t.Fatalf("Waiters() = %d, want 2", m.Waiters())
	}
	if deadline, ok := m.NextDeadline(); !ok || !deadline.Equal(start.Add(5*time.Second)) {
		t.Fatalf("NextDeadline() = (%v, %v), want (%v, true)", deadline, ok, start.Add(5*time.Second))
	}

	m.Advance(5 * time.Second)
	waitClosed(t, after)
	if m.Waiters() != 1 {
		t.Fatalf("Waiters() = %d, want 1", m.Waiters())
	}
	if deadline, ok := m.NextDeadline(); !ok || !deadline.Equal(start.Add(30*time.Second)) {
		t.Fatalf("NextDeadline() = (%v, %v), want (%v, true)", deadline, ok, start.Add(30*time.Second))
	}
	assertEmpty(t, timer.C())

	m.Advance(25 * time.Second)
	if m.Waiters() != 1 {
		t.Fatalf("Waiters() = %d, want 1", m.Waiters())
	}
	if deadline, ok := m.NextDeadline(); !ok || !deadline.Equal(start.Add(60*time.Second)) {
		t.Fatalf("NextDeadline() = (%v, %v), want (%v, true)", deadline, ok, start.Add(60*time.Second))
	}
	ticker.Stop()
	if m.Waiters() != 0 {
		t.Fatalf("Waiters() = %d, want 0", m.Waiters())
	}
	if deadline, ok := m.NextDeadline(); ok {
		t.Fatalf("NextDeadline() = (%v, true), want (_, false)", deadline)
	}
}

// TestDeadlinesListsPendingWaitersInFiringOrder checks Deadlines on an empty
// clock and with timers, an AfterFunc, a ticker and a fired waiter.
func TestDeadlinesListsPendingWaitersInFiringOrder(t *testing.T) {
	start := testStart()
	m := New(start)
	assertDeadlines(t, m, nil)

	m.NewTimer(20 * time.Second)
	m.NewTicker(15 * time.Second)
	timer := m.NewTimer(10 * time.Second)
	after := m.AfterFunc(10*time.Second, func() {})
	assertDeadlines(t, m, []time.Time{
		start.Add(10 * time.Second),
		start.Add(10 * time.Second),
		start.Add(15 * time.Second),
		start.Add(20 * time.Second),
	})
	m.mu.Lock()
	first := m.pending[0].timer
	second := m.pending[1].timer
	m.mu.Unlock()
	if first != manualTimerOf(t, timer) || second != manualTimerOf(t, after) {
		t.Fatal("deadlines at the same instant are not listed in arming order")
	}

	m.Advance(10 * time.Second)
	assertDeadlines(t, m, []time.Time{
		start.Add(15 * time.Second),
		start.Add(20 * time.Second),
	})
}

// TestDeadlinesDropsStoppedWaiters checks that a stopped waiter disappears from Deadlines.
func TestDeadlinesDropsStoppedWaiters(t *testing.T) {
	start := testStart()
	m := New(start)
	first := m.NewTimer(5 * time.Second)
	m.NewTimer(10 * time.Second)
	ticker := m.NewTicker(15 * time.Second)
	assertDeadlines(t, m, []time.Time{
		start.Add(5 * time.Second),
		start.Add(10 * time.Second),
		start.Add(15 * time.Second),
	})

	if !first.Stop() {
		t.Fatal("Stop() on an active timer returned false")
	}
	assertDeadlines(t, m, []time.Time{
		start.Add(10 * time.Second),
		start.Add(15 * time.Second),
	})
	ticker.Stop()
	assertDeadlines(t, m, []time.Time{start.Add(10 * time.Second)})
}

// TestDeadlinesReordersOnTimerReset checks Reset to a later and an earlier duration and ties after another waiter.
func TestDeadlinesReordersOnTimerReset(t *testing.T) {
	start := testStart()
	m := New(start)
	first := m.NewTimer(5 * time.Second)
	second := m.NewTimer(10 * time.Second)
	third := m.NewTimer(20 * time.Second)
	assertDeadlines(t, m, []time.Time{
		start.Add(5 * time.Second),
		start.Add(10 * time.Second),
		start.Add(20 * time.Second),
	})

	if !first.Reset(15 * time.Second) {
		t.Fatal("Reset() on an active timer returned false")
	}
	assertDeadlines(t, m, []time.Time{
		start.Add(10 * time.Second),
		start.Add(15 * time.Second),
		start.Add(20 * time.Second),
	})
	if !third.Reset(3 * time.Second) {
		t.Fatal("Reset() on an active timer returned false")
	}
	assertDeadlines(t, m, []time.Time{
		start.Add(3 * time.Second),
		start.Add(10 * time.Second),
		start.Add(15 * time.Second),
	})

	if !second.Reset(15 * time.Second) {
		t.Fatal("Reset() on an active timer returned false")
	}
	assertDeadlines(t, m, []time.Time{
		start.Add(3 * time.Second),
		start.Add(15 * time.Second),
		start.Add(15 * time.Second),
	})
	m.mu.Lock()
	tieFirst := m.pending[1].timer
	tieSecond := m.pending[2].timer
	m.mu.Unlock()
	if tieFirst != manualTimerOf(t, first) || tieSecond != manualTimerOf(t, second) {
		t.Fatal("a reset waiter due at the same instant is not listed after the earlier one")
	}
}

// TestDeadlinesTracksTickerNextPeriod checks a ticker across several periods and after Reset.
func TestDeadlinesTracksTickerNextPeriod(t *testing.T) {
	start := testStart()
	m := New(start)
	ticker := m.NewTicker(10 * time.Second)
	assertDeadlines(t, m, []time.Time{start.Add(10 * time.Second)})

	m.Advance(35 * time.Second)
	assertDeadlines(t, m, []time.Time{start.Add(40 * time.Second)})
	ticker.Reset(7 * time.Second)
	assertDeadlines(t, m, []time.Time{start.Add(42 * time.Second)})
}

// TestDeadlinesExcludesImmediateWaitersAndReturnsCopy checks non-positive timers and an independent result slice.
func TestDeadlinesExcludesImmediateWaitersAndReturnsCopy(t *testing.T) {
	start := testStart()
	m := New(start)
	m.NewTimer(0)
	m.NewTimer(-time.Second)
	m.AfterFunc(0, func() {})
	m.AfterFunc(-time.Second, func() {})
	assertDeadlines(t, m, nil)

	m.NewTimer(5 * time.Second)
	m.NewTimer(10 * time.Second)
	want := []time.Time{
		start.Add(5 * time.Second),
		start.Add(10 * time.Second),
	}
	assertDeadlines(t, m, want)

	got := m.Deadlines()
	got[0] = start.Add(time.Hour)
	_ = append(got, start.Add(2*time.Hour))
	assertDeadlines(t, m, want)
}

// TestAfterFuncRunsWithoutBlockingAdvanceAndCanAdvance checks that a blocked AfterFunc never blocks a caller and that Advance works from inside one.
func TestAfterFuncRunsWithoutBlockingAdvanceAndCanAdvance(t *testing.T) {
	start := testStart()
	m := New(start)
	release := make(chan struct{})
	defer close(release)
	entered := make(chan struct{})
	m.AfterFunc(time.Second, func() {
		close(entered)
		<-release
	})
	timer := m.NewTimer(time.Second)
	advanced := make(chan struct{})
	go func() {
		m.Advance(time.Second)
		close(advanced)
	}()
	waitClosed(t, entered)
	waitClosed(t, advanced)
	if got := waitValue(t, timer.C()); !got.Equal(start.Add(time.Second)) {
		t.Fatalf("timer sent %v, want %v", got, start.Add(time.Second))
	}

	m = New(start)
	innerTimer := m.NewTimer(2 * time.Second)
	innerDone := make(chan struct{})
	m.AfterFunc(time.Second, func() {
		m.Advance(time.Second)
		close(innerDone)
	})
	m.Advance(time.Second)
	waitClosed(t, innerDone)
	if got := waitValue(t, innerTimer.C()); !got.Equal(start.Add(2 * time.Second)) {
		t.Fatalf("inner timer sent %v, want %v", got, start.Add(2*time.Second))
	}
	if !m.Now().Equal(start.Add(2 * time.Second)) {
		t.Fatalf("Now() = %v, want %v", m.Now(), start.Add(2*time.Second))
	}
}

// TestWorkedExampleFollowsTheDesignWalkthrough checks the worked example of design-clock.md with a context deadline and a ticker.
func TestWorkedExampleFollowsTheDesignWalkthrough(t *testing.T) {
	start := testStart()
	m := New(start)
	ticker := m.NewTicker(30 * time.Second)
	ctx, cancel := clock.WithTimeout(context.Background(), m, 5*time.Second)
	defer cancel()

	if m.Waiters() != 2 {
		t.Fatalf("Waiters() = %d, want 2", m.Waiters())
	}
	if deadline, ok := m.NextDeadline(); !ok || !deadline.Equal(start.Add(5*time.Second)) {
		t.Fatalf("NextDeadline() = (%v, %v), want (%v, true)", deadline, ok, start.Add(5*time.Second))
	}
	assertDeadlines(t, m, []time.Time{
		start.Add(5 * time.Second),
		start.Add(30 * time.Second),
	})

	m.Advance(5*time.Second - time.Nanosecond)
	select {
	case <-ctx.Done():
		t.Fatal("the context ended before the clock reached the deadline")
	default:
	}
	if err := ctx.Err(); err != nil {
		t.Fatalf("ctx.Err() = %v before the deadline", err)
	}
	if m.Waiters() != 2 {
		t.Fatalf("Waiters() = %d, want 2", m.Waiters())
	}
	if deadline, ok := m.NextDeadline(); !ok || !deadline.Equal(start.Add(5*time.Second)) {
		t.Fatalf("NextDeadline() = (%v, %v), want (%v, true)", deadline, ok, start.Add(5*time.Second))
	}
	assertDeadlines(t, m, []time.Time{
		start.Add(5 * time.Second),
		start.Add(30 * time.Second),
	})

	m.Advance(time.Nanosecond)
	waitClosed(t, ctx.Done())
	if err := ctx.Err(); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("ctx.Err() = %v, want context.DeadlineExceeded", err)
	}
	if cause := context.Cause(ctx); !errors.Is(cause, context.DeadlineExceeded) {
		t.Fatalf("context.Cause(ctx) = %v, want context.DeadlineExceeded", cause)
	}
	if !m.Now().Equal(start.Add(5 * time.Second)) {
		t.Fatalf("Now() = %v, want %v", m.Now(), start.Add(5*time.Second))
	}
	if m.Waiters() != 1 {
		t.Fatalf("Waiters() = %d, want 1", m.Waiters())
	}
	if deadline, ok := m.NextDeadline(); !ok || !deadline.Equal(start.Add(30*time.Second)) {
		t.Fatalf("NextDeadline() = (%v, %v), want (%v, true)", deadline, ok, start.Add(30*time.Second))
	}
	assertDeadlines(t, m, []time.Time{start.Add(30 * time.Second)})

	m.Advance(70 * time.Second)
	if got := waitValue(t, ticker.C()); !got.Equal(start.Add(60 * time.Second)) {
		t.Fatalf("ticker sent %v, want %v", got, start.Add(60*time.Second))
	}
	assertEmpty(t, ticker.C())
	if !m.Now().Equal(start.Add(75 * time.Second)) {
		t.Fatalf("Now() = %v, want %v", m.Now(), start.Add(75*time.Second))
	}
	if m.Waiters() != 1 {
		t.Fatalf("Waiters() = %d, want 1", m.Waiters())
	}
	if deadline, ok := m.NextDeadline(); !ok || !deadline.Equal(start.Add(90*time.Second)) {
		t.Fatalf("NextDeadline() = (%v, %v), want (%v, true)", deadline, ok, start.Add(90*time.Second))
	}
	assertDeadlines(t, m, []time.Time{start.Add(90 * time.Second)})
}

// TestManualConcurrentUse arms, stops, resets and advances from several goroutines.
func TestManualConcurrentUse(t *testing.T) {
	m := New(testStart())
	const (
		workers = 4
		rounds  = 40
	)
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < rounds; i++ {
				timer := m.NewTimer(time.Duration(i%5+1) * time.Millisecond)
				switch i % 3 {
				case 0:
					timer.Stop()
				case 1:
					timer.Reset(time.Duration(w+1) * time.Millisecond)
				}
				ticker := m.NewTicker(time.Duration(i%4+1) * time.Millisecond)
				if i%2 == 0 {
					ticker.Reset(time.Duration(i%3+1) * time.Millisecond)
				} else {
					ticker.Stop()
				}
				m.AfterFunc(time.Duration(i%3)*time.Millisecond, func() {})
				if i%4 == 0 {
					m.Set(m.Now().Add(-time.Duration(i%3) * time.Millisecond))
				} else {
					m.Advance(time.Duration(i%7+1) * time.Millisecond)
				}
				_ = m.Waiters()
				_, _ = m.NextDeadline()
				_ = m.Deadlines()
			}
		}(w)
	}
	wg.Wait()
}
