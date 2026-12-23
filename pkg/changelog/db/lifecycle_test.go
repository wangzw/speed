package db

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/core/coretest"
)

type recordingNotifications struct {
	mu     sync.Mutex
	closes int
}

func (*recordingNotifications) Wait(ctx context.Context) (string, error) {
	<-ctx.Done()
	return "", ctx.Err()
}

func (n *recordingNotifications) Close(context.Context) error {
	n.mu.Lock()
	n.closes++
	n.mu.Unlock()
	return nil
}

func (n *recordingNotifications) closeCount() int {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.closes
}

// TestAStopThatTimedOutLeavesTheListenerToALaterStopOrClose checks a timed-out Stop does not
// mark cleanup done: a later Close waits for the routine and closes the listener once.
func TestAStopThatTimedOutLeavesTheListenerToALaterStopOrClose(t *testing.T) {
	fake := &recordingNotifications{}
	done := make(chan struct{})
	s := &store{
		started:       true,
		done:          done,
		cancelWork:    func() {},
		notifications: fake,
		logger:        newTestLogger().logger,
	}
	expired, cancel := context.WithCancel(t.Context())
	cancel()
	if err := Module().Stop(expired, nil, s); err == nil {
		t.Fatal("a Stop whose context had already ended returned nil, want a timeout error")
	}
	if got := fake.closeCount(); got != 0 {
		t.Fatalf("the timed-out Stop closed the listener %d times, want 0", got)
	}

	finished := make(chan error, 1)
	go func() { finished <- Module().Close(t.Context(), nil, s) }()
	select {
	case err := <-finished:
		t.Fatalf("the later Close returned %v before the routines ended, want it to wait", err)
	case <-time.After(coretest.Scale(50 * time.Millisecond)):
	}
	close(done)
	select {
	case err := <-finished:
		if err != nil {
			t.Fatalf("the later Close returned %v after the routines ended, want nil", err)
		}
	case <-time.After(coretest.Scale(5 * time.Second)):
		t.Fatal("the later Close did not return after the routines ended")
	}
	if got := fake.closeCount(); got != 1 {
		t.Fatalf("the listener was closed %d times, want 1", got)
	}
	if err := Module().Stop(t.Context(), nil, s); err != nil {
		t.Errorf("a repeated Stop returned %v, want nil", err)
	}
	if err := Module().Close(t.Context(), nil, s); err != nil {
		t.Errorf("a repeated Close returned %v, want nil", err)
	}
	if got := fake.closeCount(); got != 1 {
		t.Errorf("repeated lifecycle calls closed the listener %d times, want 1", got)
	}
}
