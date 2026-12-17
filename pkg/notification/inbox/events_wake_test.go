package inbox

import (
	"runtime"
	"testing"
	"testing/synctest"
	"time"
)

// Waking fires the channel at the due time and installs an open channel for
// the next wait.
func TestWakeFiresAtTheDueTime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var w wakers
		k := w.open("tenant-a", "user-1")
		defer k.close()
		ch := k.changed()

		k.wakeAfter(5 * time.Second)

		time.Sleep(5*time.Second - time.Nanosecond)
		synctest.Wait()
		if wakeIsClosed(ch) {
			t.Fatal("the channel was closed before the due time")
		}

		time.Sleep(time.Nanosecond)
		synctest.Wait()
		if !wakeIsClosed(ch) {
			t.Fatal("the channel was not closed at the due time")
		}
		next := k.changed()
		if next == ch {
			t.Fatal("waking kept the old channel")
		}
		if wakeIsClosed(next) {
			t.Fatal("the channel installed by the wake is already closed")
		}
	})
}

// A delay of zero or less wakes at once and replaces any armed timer.
func TestWakeAfterZeroOrLessWakesAtOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var w wakers
		k := w.open("tenant-a", "user-1")
		defer k.close()

		ch := k.changed()
		k.wakeAfter(0)
		if !wakeIsClosed(ch) {
			t.Fatal("a zero delay did not wake at once")
		}

		ch = k.changed()
		k.wakeAfter(-time.Second)
		if !wakeIsClosed(ch) {
			t.Fatal("a negative delay did not wake at once")
		}

		ch = k.changed()
		w.wakeAfter("tenant-a", "user-1", 0)
		if !wakeIsClosed(ch) {
			t.Fatal("the registry did not wake at once for a zero delay")
		}

		ch = k.changed()
		w.wakeAfter("tenant-a", "user-1", -time.Second)
		if !wakeIsClosed(ch) {
			t.Fatal("the registry did not wake at once for a negative delay")
		}

		k.wakeAfter(time.Hour)
		ch = k.changed()
		k.wakeAfter(0)
		if !wakeIsClosed(ch) {
			t.Fatal("an immediate wake did not close the current channel")
		}
		next := k.changed()
		time.Sleep(2 * time.Hour)
		synctest.Wait()
		if wakeIsClosed(next) {
			t.Fatal("the timer replaced by an immediate wake still fired")
		}
	})
}

// A later wake request leaves the armed timer at its earlier due time.
func TestWakeLaterRequestDoesNotMoveTheTimer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var w wakers
		k := w.open("tenant-a", "user-1")
		defer k.close()
		ch := k.changed()

		k.wakeAfter(4 * time.Second)
		time.Sleep(time.Second)
		k.wakeAfter(9 * time.Second)

		time.Sleep(3*time.Second - time.Nanosecond)
		synctest.Wait()
		if wakeIsClosed(ch) {
			t.Fatal("the channel was closed before the original due time")
		}
		time.Sleep(time.Nanosecond)
		synctest.Wait()
		if !wakeIsClosed(ch) {
			t.Fatal("the later request moved the due time")
		}

		next := k.changed()
		time.Sleep(10 * time.Second)
		synctest.Wait()
		if wakeIsClosed(next) {
			t.Fatal("the later request armed a second timer")
		}
	})
}

// An earlier wake request moves the armed timer and discards the original one.
func TestWakeEarlierRequestMovesTheTimer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var w wakers
		k := w.open("tenant-a", "user-1")
		defer k.close()
		ch := k.changed()

		k.wakeAfter(6 * time.Second)
		time.Sleep(2 * time.Second)
		k.wakeAfter(time.Second)

		time.Sleep(time.Second - time.Nanosecond)
		synctest.Wait()
		if wakeIsClosed(ch) {
			t.Fatal("the channel was closed before the earlier due time")
		}
		time.Sleep(time.Nanosecond)
		synctest.Wait()
		if !wakeIsClosed(ch) {
			t.Fatal("the earlier request did not move the due time")
		}

		next := k.changed()
		time.Sleep(4 * time.Second)
		synctest.Wait()
		if wakeIsClosed(next) {
			t.Fatal("the original timer fired after being moved")
		}
	})
}

// A wake that arrives after the channel is taken and before it is waited on
// still ends the wait.
func TestWakeBetweenTakingTheChannelAndWaitingIsNotLost(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var w wakers
		k := w.open("tenant-a", "user-1")
		defer k.close()
		ch := k.changed()

		w.wakeAfter("tenant-a", "user-1", 0)

		done := make(chan struct{})
		go func() {
			<-ch
			close(done)
		}()
		synctest.Wait()
		select {
		case <-done:
		default:
			t.Fatal("the wait on the channel taken before the wake blocked")
		}
		if wakeIsClosed(k.changed()) {
			t.Fatal("waking left the current channel closed")
		}
	})
}

// A wake reaches every waker of the pair and none of another recipient's or
// another tenant's.
func TestWakeWakesEveryWakerOfThePair(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var w wakers
		first := w.open("tenant-a", "user-1")
		second := w.open("tenant-a", "user-1")
		otherRecipient := w.open("tenant-a", "user-2")
		otherTenant := w.open("tenant-b", "user-1")
		defer first.close()
		defer second.close()
		defer otherRecipient.close()
		defer otherTenant.close()

		channels := []<-chan struct{}{
			first.changed(),
			second.changed(),
			otherRecipient.changed(),
			otherTenant.changed(),
		}
		w.wakeAfter("tenant-a", "user-1", time.Second)

		time.Sleep(time.Second - time.Nanosecond)
		synctest.Wait()
		for i, ch := range channels {
			if wakeIsClosed(ch) {
				t.Fatalf("channel %d was closed before the due time", i)
			}
		}

		time.Sleep(time.Nanosecond)
		synctest.Wait()
		if !wakeIsClosed(channels[0]) {
			t.Error("the first waker of the pair was not woken")
		}
		if !wakeIsClosed(channels[1]) {
			t.Error("the second waker of the pair was not woken")
		}
		if wakeIsClosed(channels[2]) {
			t.Error("another recipient's waker was woken")
		}
		if wakeIsClosed(channels[3]) {
			t.Error("another tenant's waker was woken")
		}
		if got := wakeRegistered(&w); got != 4 {
			t.Errorf("the registry holds %d wakers, want 4", got)
		}
	})
}

// Closing a waker before its due time stops its timer, removes it from the
// registry and ignores later wakes.
func TestCloseBeforeTheDueTimeStopsTheWake(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var w wakers
		k := w.open("tenant-a", "user-1")
		ch := k.changed()
		w.wakeAfter("tenant-a", "user-1", 2*time.Second)
		w.mu.Lock()
		armed := k.timer
		w.mu.Unlock()
		if armed == nil {
			t.Fatal("wakeAfter armed no timer")
		}

		k.close()
		if got := wakeRegistered(&w); got != 0 {
			t.Fatalf("the registry holds %d wakers after close, want 0", got)
		}
		if got := wakePairs(&w); got != 0 {
			t.Fatalf("the registry holds %d pairs after close, want 0", got)
		}
		if wakeTimerArmed(k) {
			t.Fatal("close left a timer on the waker")
		}
		if armed.Stop() {
			t.Fatal("close did not stop the timer")
		}

		time.Sleep(5 * time.Second)
		synctest.Wait()
		if wakeIsClosed(ch) {
			t.Fatal("a closed waker was woken at its old due time")
		}
		k.wakeAfter(0)
		w.wakeAfter("tenant-a", "user-1", 0)
		synctest.Wait()
		if wakeIsClosed(ch) {
			t.Fatal("a wake after close closed the channel")
		}
	})
}

// Waking and closing concurrently neither deadlocks nor leaves a timer or a
// registry entry behind, and leaves the channel taken after close open.
func TestWakeAndCloseAtTheSameTime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for i := 0; i < 32; i++ {
			var w wakers
			k := w.open("tenant-a", "user-1")
			w.wakeAfter("tenant-a", "user-1", time.Hour)

			start := make(chan struct{})
			done := make(chan struct{}, 2)
			go func() {
				<-start
				w.wakeAfter("tenant-a", "user-1", 0)
				done <- struct{}{}
			}()
			go func() {
				<-start
				k.close()
				done <- struct{}{}
			}()
			close(start)
			<-done
			<-done
			synctest.Wait()

			if got := wakeRegistered(&w); got != 0 {
				t.Fatalf("round %d: the registry holds %d wakers, want 0", i, got)
			}
			if got := wakePairs(&w); got != 0 {
				t.Fatalf("round %d: the registry holds %d pairs, want 0", i, got)
			}
			if wakeTimerArmed(k) {
				t.Fatalf("round %d: close left a timer on the waker", i)
			}
			ch := k.changed()
			time.Sleep(2 * time.Hour)
			synctest.Wait()
			if wakeIsClosed(ch) {
				t.Fatalf("round %d: a wake arrived after close", i)
			}
		}
	})
}

// A timer callback that runs after a later request replaced its timer does
// not fire the waker.
func TestWakeCallbackAfterReplacementDoesNotFire(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var w wakers
		k := w.open("tenant-a", "user-1")
		defer k.close()
		ch := k.changed()

		k.wakeAfter(30 * time.Second)
		w.mu.Lock()
		oldGen := k.gen
		w.mu.Unlock()
		k.wakeAfter(10 * time.Second)

		k.timerFired(oldGen)
		if wakeIsClosed(ch) {
			t.Fatal("the replaced timer callback fired the waker")
		}
		time.Sleep(9 * time.Second)
		synctest.Wait()
		if wakeIsClosed(ch) {
			t.Fatal("the waker fired before the replacement timer's due time")
		}
		time.Sleep(time.Second)
		synctest.Wait()
		if !wakeIsClosed(ch) {
			t.Fatal("the replacement timer did not fire at its due time")
		}
	})
}

// Closing every waker empties the registry pair by pair and leaves no
// goroutine behind.
func TestWakeRegistryEmptiesAfterTheLastClose(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var w wakers
		before := runtime.NumGoroutine()

		a1 := w.open("tenant-a", "user-1")
		a2 := w.open("tenant-a", "user-1")
		b := w.open("tenant-b", "user-2")
		w.wakeAfter("tenant-a", "user-1", time.Hour)
		w.wakeAfter("tenant-b", "user-2", time.Hour)

		a1.close()
		if got := wakeRegistered(&w); got != 2 {
			t.Fatalf("the registry holds %d wakers after the first close, want 2", got)
		}
		if got := wakePairs(&w); got != 2 {
			t.Fatalf("the registry holds %d pairs after the first close, want 2", got)
		}

		a2.close()
		if got := wakePairs(&w); got != 1 {
			t.Fatalf("the registry holds %d pairs after a pair emptied, want 1", got)
		}

		b.close()
		if got := wakeRegistered(&w); got != 0 {
			t.Fatalf("the registry holds %d wakers after the last close, want 0", got)
		}
		if got := wakePairs(&w); got != 0 {
			t.Fatalf("the registry holds %d pairs after the last close, want 0", got)
		}

		time.Sleep(2 * time.Hour)
		synctest.Wait()
		if after := runtime.NumGoroutine(); after != before {
			t.Fatalf("goroutines after closing every waker = %d, want %d", after, before)
		}
	})
}

func wakeIsClosed(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

func wakeRegistered(w *wakers) int {
	w.mu.Lock()
	defer w.mu.Unlock()
	n := 0
	for _, group := range w.byPair {
		n += len(group)
	}
	return n
}

func wakePairs(w *wakers) int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.byPair)
}

func wakeTimerArmed(k *waker) bool {
	k.registry.mu.Lock()
	defer k.registry.mu.Unlock()
	return k.timer != nil || !k.due.IsZero()
}
