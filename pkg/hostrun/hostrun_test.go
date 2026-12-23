package hostrun

import (
	"context"
	"errors"
	"os"
	"os/signal"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/core/coretest"
)

func awaitDone(t *testing.T, ctx context.Context, want error, limit time.Duration) {
	t.Helper()
	timer := time.NewTimer(limit)
	defer timer.Stop()
	select {
	case <-ctx.Done():
	case <-timer.C:
		t.Fatalf("the context was not cancelled within %s", limit)
	}
	if !errors.Is(ctx.Err(), want) {
		t.Fatalf("ctx.Err() = %v, want %v", ctx.Err(), want)
	}
}

// warmSignalLoop starts the process-wide os/signal loop and the runtime's
// background mark workers so that they fall into the goroutine baseline.
func warmSignalLoop() {
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, os.Interrupt)
	signal.Stop(ch)
	runtime.GC()
}

func awaitGoroutinesAtMost(t *testing.T, baseline int, limit time.Duration) {
	t.Helper()
	deadline := time.Now().Add(limit)
	pause := coretest.Scale(2 * time.Millisecond)
	for runtime.NumGoroutine() > baseline {
		if time.Now().After(deadline) {
			t.Fatalf("the goroutine count did not return to %d within %s: %d remain",
				baseline, limit, runtime.NumGoroutine())
		}
		time.Sleep(pause)
	}
}

// TestStopCancelsContextIdempotentlyAndConcurrently checks that stop cancels the context with
// context.Canceled, is safe to call repeatedly and concurrently, and ends its goroutine.
func TestStopCancelsContextIdempotentlyAndConcurrently(t *testing.T) {
	warmSignalLoop()
	baseline := runtime.NumGoroutine()

	ctx, stop := SignalContext(context.Background())
	if err := ctx.Err(); err != nil {
		t.Fatalf("ctx.Err() = %v before stop, want nil", err)
	}

	var calls sync.WaitGroup
	for range 8 {
		calls.Add(1)
		go func() {
			defer calls.Done()
			stop()
		}()
	}
	calls.Wait()
	stop()

	awaitDone(t, ctx, context.Canceled, coretest.Scale(5*time.Second))
	awaitGoroutinesAtMost(t, baseline, coretest.Scale(5*time.Second))
}

// TestCancelledParentCancelsContextWithParentsError checks that a parent ending first cancels
// the returned context with the parent's error and leaves no goroutine behind.
func TestCancelledParentCancelsContextWithParentsError(t *testing.T) {
	warmSignalLoop()
	baseline := runtime.NumGoroutine()

	parent, cancelParent := context.WithDeadline(context.Background(),
		time.Now().Add(coretest.Scale(50*time.Millisecond)))
	defer cancelParent()

	ctx, stop := SignalContext(parent)
	awaitDone(t, ctx, context.DeadlineExceeded, coretest.Scale(5*time.Second))
	awaitGoroutinesAtMost(t, baseline, coretest.Scale(5*time.Second))
	stop()
	if err := ctx.Err(); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("ctx.Err() after stop = %v, want %v", err, context.DeadlineExceeded)
	}
}
