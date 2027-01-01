package loop

import (
	"context"
	"errors"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/vislake/speed/pkg/core/coretest"
)

type waitResult struct {
	value uint64
	err   error
}

func startWaits(ctx context.Context, s *Sequence, seen uint64, n int) <-chan waitResult {
	results := make(chan waitResult, n)
	for range n {
		go func() {
			v, err := s.Wait(ctx, seen)
			results <- waitResult{value: v, err: err}
		}()
	}
	return results
}

type bumpOnDone struct {
	context.Context
	s *Sequence
}

func (c bumpOnDone) Done() <-chan struct{} { c.s.Bump(); return c.Context.Done() }

// TestSequenceBumpReleasesEveryWaiter checks that one Bump releases every Wait blocked below the new value, each with that value.
func TestSequenceBumpReleasesEveryWaiter(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const waiters = 8
		var s Sequence
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		results := startWaits(ctx, &s, 0, waiters)
		synctest.Wait()
		if n := len(results); n != 0 {
			t.Fatalf("%d waits returned before any Bump", n)
		}
		s.Bump()
		synctest.Wait()
		if n := len(results); n != waiters {
			t.Fatalf("one Bump released %d of %d waits", n, waiters)
		}
		for range waiters {
			if r := <-results; r.value != 1 || r.err != nil {
				t.Errorf("Wait(0) = (%d, %v), want (1, nil)", r.value, r.err)
			}
		}
	})
}

// TestSequenceWaitReturnsOnlyAboveSeen checks that a Wait stays blocked through a Bump that does not pass seen and returns at the one that does.
func TestSequenceWaitReturnsOnlyAboveSeen(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var s Sequence
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		results := startWaits(ctx, &s, 1, 1)
		synctest.Wait()
		s.Bump()
		synctest.Wait()
		if n := len(results); n != 0 {
			t.Fatal("Wait(1) returned at value 1")
		}
		s.Bump()
		synctest.Wait()
		if n := len(results); n != 1 {
			t.Fatal("Wait(1) did not return at value 2")
		}
		if r := <-results; r.value != 2 || r.err != nil {
			t.Fatalf("Wait(1) = (%d, %v), want (2, nil)", r.value, r.err)
		}
	})
}

// TestSequenceWaitAfterTheBumpReturnsAtOnce checks that a Wait starting after a Bump that passed seen returns without another Bump, so a Bump between Current and Wait is not lost.
func TestSequenceWaitAfterTheBumpReturnsAtOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var s Sequence
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		seen := s.Current()
		s.Bump()
		s.Bump()
		results := startWaits(ctx, &s, seen, 1)
		synctest.Wait()
		if n := len(results); n != 1 {
			t.Fatalf("Wait(%d) starting at value 2 did not return", seen)
		}
		if r := <-results; r.value != 2 || r.err != nil {
			t.Fatalf("Wait(%d) = (%d, %v), want (2, nil)", seen, r.value, r.err)
		}
	})
}

// TestSequenceWaitReturnsTheContextError checks that a Wait whose context ends before the sequence passes seen returns 0 and the context's error, and that an ended context never hides a value above seen, even one a Bump makes as Wait selects.
func TestSequenceWaitReturnsTheContextError(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var s Sequence
		ctx, cancel := context.WithCancel(t.Context())
		results := startWaits(ctx, &s, 0, 1)
		synctest.Wait()
		cancel()
		synctest.Wait()
		if n := len(results); n != 1 {
			t.Fatal("Wait(0) did not return when its context was canceled")
		}
		if r := <-results; r.value != 0 || !errors.Is(r.err, context.Canceled) {
			t.Fatalf("Wait(0) = (%d, %v), want (0, %v)", r.value, r.err, context.Canceled)
		}
		for seen := range uint64(64) {
			if v, err := s.Wait(bumpOnDone{ctx, &s}, seen); v != seen+1 || err != nil {
				t.Fatalf("Wait(%d) with a context that ends as it Bumps = (%d, %v), want (%d, nil)", seen, v, err, seen+1)
			}
		}
	})
}

// TestSequenceWaitRacingTheOnlyBumpOfItsRoundReturns checks that a Wait starting as the one Bump of its round happens always returns, since no later Bump would make up a lost wake-up.
func TestSequenceWaitRacingTheOnlyBumpOfItsRoundReturns(t *testing.T) {
	const rounds = 10000
	var s Sequence
	var entered atomic.Uint64
	ctx, cancel := context.WithTimeout(t.Context(), coretest.Scale(5*time.Second))
	defer cancel()
	go func() {
		for r := uint64(1); r <= rounds && ctx.Err() == nil; runtime.Gosched() {
			if entered.Load() >= r {
				s.Bump()
				r++
			}
		}
	}()
	for r := uint64(1); r <= rounds; r++ {
		entered.Store(r)
		if v, err := s.Wait(ctx, r-1); v != r || err != nil {
			t.Fatalf("round %d: Wait(%d) = (%d, %v), want (%d, nil)", r, r-1, v, err, r)
		}
	}
}

// TestSequenceConcurrentUseRaceSmoke is a smoke test for -race: waiters looping from Current through Wait reach the final value while Bumps run concurrently.
func TestSequenceConcurrentUseRaceSmoke(t *testing.T) {
	const waiters, bumpers, perBumper = 16, 4, 250
	var s Sequence
	ctx, cancel := context.WithTimeout(t.Context(), coretest.Scale(10*time.Second))
	defer cancel()
	var wg sync.WaitGroup
	for range waiters {
		wg.Go(func() {
			for seen := s.Current(); seen < bumpers*perBumper; {
				v, err := s.Wait(ctx, seen)
				if err != nil || v <= seen {
					t.Errorf("Wait(%d) = (%d, %v), want a value above %d", seen, v, err, seen)
					return
				}
				seen = v
			}
		})
	}
	for range bumpers {
		wg.Go(func() {
			for range perBumper {
				s.Bump()
			}
		})
	}
	wg.Wait()
	if got := s.Current(); got != bumpers*perBumper {
		t.Fatalf("Current() = %d, want %d", got, bumpers*perBumper)
	}
}
