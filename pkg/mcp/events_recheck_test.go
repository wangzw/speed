package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"runtime"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"

	"github.com/vislake/speed/pkg/mcp/events"
	"github.com/vislake/speed/pkg/mcp/eventsclient"
)

// recheckStream implements events.Rechecker over a fakeSource and detects a
// stream method called while another one is still running.
type recheckStream struct {
	*fakeSource

	mu         sync.Mutex
	channels   []chan struct{}
	next       int
	rechecks   int
	recheckPan any
	signal     chan struct{}

	active, maxActive, overlaps int
}

func newRecheckStream(fake *fakeSource, channels ...chan struct{}) *recheckStream {
	return &recheckStream{
		fakeSource: fake,
		channels:   channels,
		signal:     make(chan struct{}, 16),
	}
}

func attachRecheckStream(fake *fakeSource, stream events.Stream) {
	fake.openFunc = func(context.Context, events.Caller, json.RawMessage) (events.Stream, error) {
		return stream, nil
	}
}

func (s *recheckStream) enter() {
	s.mu.Lock()
	s.active++
	if s.active > s.maxActive {
		s.maxActive = s.active
	}
	if s.active > 1 {
		s.overlaps++
	}
	s.mu.Unlock()
}

func (s *recheckStream) leave() {
	s.mu.Lock()
	s.active--
	s.mu.Unlock()
}

func (s *recheckStream) Recheck() <-chan struct{} {
	s.enter()
	defer s.leave()
	s.mu.Lock()
	panicValue := s.recheckPan
	index := s.next
	s.next++
	s.rechecks++
	var channel <-chan struct{}
	if index < len(s.channels) {
		channel = s.channels[index]
	}
	signal := s.signal
	s.mu.Unlock()
	if panicValue != nil {
		panic(panicValue)
	}
	select {
	case signal <- struct{}{}:
	default:
	}
	return channel
}

func (s *recheckStream) Latest(ctx context.Context) (string, error) {
	s.enter()
	defer s.leave()
	return s.fakeSource.Latest(ctx)
}

func (s *recheckStream) Read(ctx context.Context, after string,
	notBefore time.Time,
) (events.Page, error) {
	s.enter()
	defer s.leave()
	return s.fakeSource.Read(ctx, after, notBefore)
}

func (s *recheckStream) Changed() <-chan struct{} {
	s.enter()
	defer s.leave()
	return s.fakeSource.Changed()
}

func (s *recheckStream) Close() {
	s.enter()
	defer s.leave()
	s.fakeSource.Close()
}

func (s *recheckStream) channel(index int) chan struct{} {
	return s.channels[index]
}

func (s *recheckStream) recheckCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.rechecks
}

func (s *recheckStream) stats() (rechecks, maxActive, overlaps int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.rechecks, s.maxActive, s.overlaps
}

func waitRecheckTestSignal(t *testing.T, channel <-chan struct{}, what string) {
	t.Helper()
	timer := time.NewTimer(10 * time.Second)
	defer timer.Stop()
	select {
	case <-channel:
	case <-timer.C:
		t.Fatalf("timed out waiting for %s", what)
	}
}

func waitRecheckOutcome(t *testing.T, outcome <-chan subscriptionOutcome,
	what string,
) subscriptionOutcome {
	t.Helper()
	timer := time.NewTimer(10 * time.Second)
	defer timer.Stop()
	select {
	case result := <-outcome:
		return result
	case <-timer.C:
		t.Fatalf("timed out waiting for %s", what)
		return subscriptionOutcome{}
	}
}

// TestRecheckRunsGuardWithoutWaitingForThePeriod checks that closing a stream's
// recheck channel runs the guard at once, and that the subscription watches a
// fresh channel only after the next read.
func TestRecheckRunsGuardWithoutWaitingForThePeriod(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const guardEvery = time.Hour
		now := time.Now()
		req := subscriptionRequest(t, nil)
		req.heartbeat = time.Hour
		fake, rec, sub, _ := newSubscriptionFixture(t, nil, req)
		stream := newRecheckStream(fake, make(chan struct{}), make(chan struct{}))
		attachRecheckStream(fake, stream)
		sub.guardEvery = guardEvery

		var mu sync.Mutex
		var runs []time.Time
		sub.guard = func(context.Context) (verdict, error) {
			mu.Lock()
			runs = append(runs, time.Now())
			mu.Unlock()
			return verdict{}, nil
		}
		guardRuns := func() []time.Time {
			mu.Lock()
			defer mu.Unlock()
			return append([]time.Time(nil), runs...)
		}

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		outcome := startSubscriptionRun(sub, ctx)
		synctest.Wait()
		if got := stream.recheckCount(); got != 1 {
			t.Fatalf("Recheck was called %d times, want 1", got)
		}
		if got := guardRuns(); len(got) != 1 {
			t.Fatalf("the guard ran %d times before a recheck, want 1", len(got))
		}

		openedAt := guardRuns()[0]
		close(stream.channel(0))
		time.Sleep(time.Second)
		synctest.Wait()
		ran := guardRuns()
		if len(ran) != 2 {
			t.Fatalf("the guard ran %d times after a recheck with a %v period, want 2",
				len(ran), guardEvery)
		}
		if gap := ran[1].Sub(openedAt); gap > time.Second {
			t.Errorf("the recheck ran the guard %v after opening, want promptly", gap)
		}

		time.Sleep(10 * time.Second)
		synctest.Wait()
		if got := len(guardRuns()); got != 2 {
			t.Fatalf("the closed recheck channel ran the guard %d times in all, want 2", got)
		}

		fake.add(events.Event{ID: "e1", Time: now, Payload: map[string]any{"n": 1}})
		time.Sleep(changedReadMinSpacing + 50*time.Millisecond)
		synctest.Wait()
		if got := stream.recheckCount(); got != 2 {
			t.Fatalf("Recheck was called %d times after the next read, want 2", got)
		}
		if got := len(rec.successfulEvents()); got != 1 {
			t.Fatalf("the stream wrote %d events, want 1", got)
		}
		if got := len(guardRuns()); got != 2 {
			t.Fatalf("the guard ran %d times with the second recheck channel open, want 2", got)
		}

		secondClosedAt := time.Now()
		close(stream.channel(1))
		time.Sleep(time.Second)
		synctest.Wait()
		ran = guardRuns()
		if len(ran) != 3 {
			t.Fatalf("the guard ran %d times after the second recheck, want 3", len(ran))
		}
		if gap := ran[2].Sub(secondClosedAt); gap > time.Second {
			t.Errorf("the second recheck ran the guard %v after closing, want promptly", gap)
		}
		time.Sleep(10 * time.Second)
		synctest.Wait()
		if got := len(guardRuns()); got != 3 {
			t.Fatalf("the guard ran %d times in all after the second recheck, want 3", got)
		}
		requireFrames(t, rec, "active", "event")
		cancel()
		result := waitRecheckOutcome(t, outcome, "the subscription to end")
		if result.refused != nil || result.cause != nil {
			t.Fatalf("run returned (%v, %v)", result.refused, result.cause)
		}
		if got := fake.closeCount(); got != 1 {
			t.Errorf("Close was called %d times, want 1", got)
		}
	})
}

// TestRecheckNilAndUnsupportedStreamsCauseNoRun checks that a nil recheck channel
// asks for nothing and a stream without Rechecker runs only the periodic guard.
func TestRecheckNilAndUnsupportedStreamsCauseNoRun(t *testing.T) {
	t.Run("a nil channel asks for nothing", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			req := subscriptionRequest(t, nil)
			req.heartbeat = time.Hour
			fake, rec, sub, _ := newSubscriptionFixture(t, nil, req)
			stream := newRecheckStream(fake)
			attachRecheckStream(fake, stream)
			sub.guardEvery = time.Hour
			var mu sync.Mutex
			guardCalls := 0
			sub.guard = func(context.Context) (verdict, error) {
				mu.Lock()
				guardCalls++
				mu.Unlock()
				return verdict{}, nil
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			outcome := startSubscriptionRun(sub, ctx)
			synctest.Wait()
			if got := stream.recheckCount(); got != 1 {
				t.Fatalf("Recheck was called %d times, want 1", got)
			}
			time.Sleep(10 * time.Second)
			synctest.Wait()
			mu.Lock()
			ran := guardCalls
			mu.Unlock()
			if ran != 1 {
				t.Errorf("the guard ran %d times with a nil recheck channel, want 1", ran)
			}
			requireFrames(t, rec, "active")
			cancel()
			result := waitRecheckOutcome(t, outcome, "the subscription to end")
			if result.refused != nil || result.cause != nil {
				t.Fatalf("run returned (%v, %v)", result.refused, result.cause)
			}
		})
	})

	t.Run("a stream without Rechecker behaves as before", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			req := subscriptionRequest(t, nil)
			req.heartbeat = time.Hour
			fake, rec, sub, _ := newSubscriptionFixture(t, nil, req)
			if _, ok := any(fake).(events.Rechecker); ok {
				t.Fatal("fakeSource implements events.Rechecker")
			}
			sub.guardEvery = time.Hour
			var mu sync.Mutex
			guardCalls := 0
			sub.guard = func(context.Context) (verdict, error) {
				mu.Lock()
				guardCalls++
				mu.Unlock()
				return verdict{}, nil
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			outcome := startSubscriptionRun(sub, ctx)
			synctest.Wait()
			time.Sleep(10 * time.Second)
			synctest.Wait()
			mu.Lock()
			ran := guardCalls
			mu.Unlock()
			if ran != 1 {
				t.Errorf("the guard ran %d times without Rechecker, want 1", ran)
			}
			requireFrames(t, rec, "active")
			cancel()
			result := waitRecheckOutcome(t, outcome, "the subscription to end")
			if result.refused != nil || result.cause != nil {
				t.Fatalf("run returned (%v, %v)", result.refused, result.cause)
			}
		})
	})
}

// TestRecheckRefusalEndsSubscription checks that a refusal from a recheck run ends
// the subscription as a periodic run does, and a 401 ends it with the final result alone.
func TestRecheckRefusalEndsSubscription(t *testing.T) {
	cases := []struct {
		name      string
		answer    verdict
		wantKinds []string
		wantCode  int64
		reason    string
	}{
		{
			name: "403 terminates with -32024 and the final result",
			answer: verdict{refusal: &jsonrpc.Error{
				Code: eventsclient.CodeForbidden, Message: "revoked",
			}},
			wantKinds: []string{"active", "terminated", "end"},
			wantCode:  eventsclient.CodeForbidden,
			reason:    "access_lost",
		},
		{
			name: "401 ends with the final result alone",
			answer: verdict{
				refusal: &jsonrpc.Error{
					Code: eventsclient.CodeForbidden, Message: "unauthenticated",
				},
				unauthenticated: true,
			},
			wantKinds: []string{"active", "end"},
			reason:    "unauthenticated",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				req := subscriptionRequest(t, nil)
				req.heartbeat = time.Hour
				fake, rec, sub, logs := newSubscriptionFixture(t, nil, req)
				stream := newRecheckStream(fake, make(chan struct{}))
				attachRecheckStream(fake, stream)
				sub.guardEvery = time.Hour
				const guardOperationID = "orders.watch"
				sub.guardName = guardOperationID
				var mu sync.Mutex
				guardCalls := 0
				sub.guard = func(context.Context) (verdict, error) {
					mu.Lock()
					guardCalls++
					call := guardCalls
					mu.Unlock()
					if call == 1 {
						return verdict{}, nil
					}
					if call > 2 {
						t.Errorf("the guard ran %d times, want 2", call)
					}
					return tc.answer, nil
				}
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				outcome := startSubscriptionRun(sub, ctx)
				synctest.Wait()
				if got := stream.recheckCount(); got != 1 {
					t.Fatalf("Recheck was called %d times, want 1", got)
				}
				close(stream.channel(0))
				result := waitRecheckOutcome(t, outcome,
					"the subscription to end after the recheck refusal")
				if result.refused != nil || result.cause != nil {
					t.Fatalf("run returned (%v, %v)", result.refused, result.cause)
				}
				calls := requireFrames(t, rec, tc.wantKinds...)
				if tc.wantCode != 0 {
					if calls[1].reason == nil || calls[1].reason.Code != tc.wantCode {
						t.Errorf("the terminated reason is %v, want code %d",
							calls[1].reason, tc.wantCode)
					}
				}
				mu.Lock()
				ran := guardCalls
				mu.Unlock()
				if ran != 2 {
					t.Errorf("the guard ran %d times, want 2", ran)
				}
				ended := findSubscriptionLog(t, logs, "mcp: an event subscription has ended", "INFO")
				if ended["reason"] != tc.reason {
					t.Errorf("the ended reason is %v, want %s", ended["reason"], tc.reason)
				}
				if got := fake.closeCount(); got != 1 {
					t.Errorf("Close was called %d times, want 1", got)
				}
			})
		})
	}
}

// TestRecheckCoalescesWhileGuardRuns checks that recheck requests made while a
// guard run is held in flight share one more run, with never two runs at once.
func TestRecheckCoalescesWhileGuardRuns(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const guardEvery = time.Hour
		const heartbeat = 500 * time.Millisecond
		const readAdvance = heartbeat + 50*time.Millisecond
		req := subscriptionRequest(t, nil)
		req.heartbeat = heartbeat
		fake, rec, sub, _ := newSubscriptionFixture(t, nil, req)
		stream := newRecheckStream(fake,
			make(chan struct{}), make(chan struct{}), make(chan struct{}))
		attachRecheckStream(fake, stream)
		sub.guardEvery = guardEvery

		var mu sync.Mutex
		guardCalls := 0
		activeRuns := 0
		maxActive := 0
		guard2Started := make(chan struct{})
		guard3Started := make(chan struct{})
		release2 := make(chan struct{})
		sub.guard = func(context.Context) (verdict, error) {
			mu.Lock()
			guardCalls++
			call := guardCalls
			activeRuns++
			if activeRuns > maxActive {
				maxActive = activeRuns
			}
			mu.Unlock()
			defer func() {
				mu.Lock()
				activeRuns--
				mu.Unlock()
			}()
			switch call {
			case 2:
				close(guard2Started)
				<-release2
			case 3:
				close(guard3Started)
			}
			return verdict{}, nil
		}
		guardState := func() (calls, peak int) {
			mu.Lock()
			defer mu.Unlock()
			return guardCalls, maxActive
		}

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		outcome := startSubscriptionRun(sub, ctx)
		synctest.Wait()
		if got := stream.recheckCount(); got != 1 {
			t.Fatalf("Recheck was called %d times, want 1", got)
		}
		if calls, _ := guardState(); calls != 1 {
			t.Fatalf("the guard ran %d times before a recheck, want 1", calls)
		}
		close(stream.channel(0))
		waitRecheckTestSignal(t, guard2Started, "the first recheck guard run to start")
		synctest.Wait()
		if calls, peak := guardState(); calls != 2 || peak != 1 {
			t.Errorf("after the first recheck the guard ran %d times with peak %d, want 2 and 1",
				calls, peak)
		}

		time.Sleep(readAdvance)
		synctest.Wait()
		if got := stream.recheckCount(); got != 2 {
			t.Errorf("Recheck was called %d times, want 2", got)
		}
		close(stream.channel(1))
		synctest.Wait()
		if calls, peak := guardState(); calls != 2 || peak != 1 {
			t.Errorf("a recheck during the held run left %d runs with peak %d, want 2 and 1",
				calls, peak)
		}

		time.Sleep(readAdvance)
		synctest.Wait()
		if got := stream.recheckCount(); got != 3 {
			t.Errorf("Recheck was called %d times, want 3", got)
		}
		close(stream.channel(2))
		synctest.Wait()
		if calls, peak := guardState(); calls != 2 || peak != 1 {
			t.Errorf("a second recheck during the held run left %d runs with peak %d, want 2 and 1",
				calls, peak)
		}

		close(release2)
		waitRecheckTestSignal(t, guard3Started, "the coalesced guard run to start")
		synctest.Wait()
		time.Sleep(100 * time.Millisecond)
		synctest.Wait()
		if calls, peak := guardState(); calls != 3 || peak != 1 {
			t.Fatalf("the coalesced runs left %d guard runs with peak %d, want 3 and 1",
				calls, peak)
		}
		requireFrames(t, rec, "active", "beat", "beat")
		cancel()
		result := waitRecheckOutcome(t, outcome, "the subscription to end")
		if result.refused != nil || result.cause != nil {
			t.Fatalf("run returned (%v, %v)", result.refused, result.cause)
		}
		if got := fake.closeCount(); got != 1 {
			t.Errorf("Close was called %d times, want 1", got)
		}
	})
}

// TestRecheckCoalescedRunStartsWhenTheHeldRunReturns checks that a guard run
// coalesced during a held run starts at the moment the held run returns, not at
// the next heartbeat. It reliably catches the old defect only under -race; the
// deterministic oracle is TestGuardReturnWaitKeepsClosedChannelSelectedForPendingRun.
func TestRecheckCoalescedRunStartsWhenTheHeldRunReturns(t *testing.T) {
	const (
		heartbeat   = 500 * time.Millisecond
		readAdvance = heartbeat + 50*time.Millisecond
		rounds      = 200
	)
	synctest.Test(t, func(t *testing.T) {
		for round := 0; round < rounds; round++ {
			t0 := time.Now()
			req := subscriptionRequest(t, nil)
			req.heartbeat = heartbeat
			fake, rec, sub, _ := newSubscriptionFixture(t, nil, req)
			stream := newRecheckStream(fake,
				make(chan struct{}), make(chan struct{}), make(chan struct{}))
			attachRecheckStream(fake, stream)
			sub.guardEvery = time.Hour
			var mu sync.Mutex
			var starts []time.Duration
			guard2Started := make(chan struct{})
			guard3Started := make(chan struct{})
			release2 := make(chan struct{})
			sub.guard = func(context.Context) (verdict, error) {
				mu.Lock()
				starts = append(starts, time.Since(t0))
				call := len(starts)
				mu.Unlock()
				switch call {
				case 2:
					close(guard2Started)
					<-release2
				case 3:
					close(guard3Started)
				}
				return verdict{}, nil
			}
			ctx, cancel := context.WithCancel(context.Background())
			outcome := startSubscriptionRun(sub, ctx)
			synctest.Wait()
			close(stream.channel(0))
			<-guard2Started
			synctest.Wait()
			time.Sleep(readAdvance)
			synctest.Wait()
			close(stream.channel(1))
			synctest.Wait()
			time.Sleep(readAdvance)
			synctest.Wait()
			close(stream.channel(2))
			synctest.Wait()
			releasedAt := time.Since(t0)
			close(release2)
			<-guard3Started
			synctest.Wait()
			time.Sleep(100 * time.Millisecond)
			synctest.Wait()
			mu.Lock()
			got := append([]time.Duration(nil), starts...)
			mu.Unlock()
			var frames []string
			for _, call := range rec.snapshot() {
				frames = append(frames, fmt.Sprintf("%s@%v", call.kind, call.at.Sub(t0)))
			}
			rechecks := stream.recheckCount()
			cancel()
			if result := waitRecheckOutcome(t, outcome, "the subscription to end"); result.refused != nil || result.cause != nil {
				t.Fatalf("round %d: run returned (%v, %v)", round, result.refused, result.cause)
			}
			if len(got) != 3 || got[2] != releasedAt {
				t.Fatalf("round %d: released at %v; guard starts %v; frames %v; rechecks %d",
					round, releasedAt, got, frames, rechecks)
			}
		}
	})
}

// TestGuardReturnWaitKeepsClosedChannelSelectedForPendingRun checks that a
// pending guard run watches a returned channel even after it closed, and that a
// closed channel is not selected without a pending run or during one.
func TestGuardReturnWaitKeepsClosedChannelSelectedForPendingRun(t *testing.T) {
	open := make(chan struct{})
	if got := (&subscriptionRunner{guardReturned: open}).guardReturnWait(); got != open {
		t.Errorf("the open returned channel gave %p, want %p", got, open)
	}
	returned := make(chan struct{})
	r := &subscriptionRunner{guardReturned: returned, pendingGuard: true}
	if got := r.guardReturnWait(); got != returned {
		t.Errorf("the open returned channel with a pending run gave %p, want %p", got, returned)
	}
	close(returned)
	if got := r.guardReturnWait(); got != returned {
		t.Errorf("the closed returned channel with a pending run gave %p, want %p", got, returned)
	}
	r.guardInFlight = true
	if got := r.guardReturnWait(); got != nil {
		t.Errorf("the closed returned channel during a run gave %p, want nil", got)
	}
	r = &subscriptionRunner{guardReturned: returned}
	if got := r.guardReturnWait(); got != nil {
		t.Errorf("the closed returned channel without a pending run gave %p, want nil", got)
	}
}

// TestRecheckSerializedWithStreamMethods checks that Recheck runs in the source
// call sequence and never overlaps another stream method.
func TestRecheckSerializedWithStreamMethods(t *testing.T) {
	t.Run("source calls order Recheck before Read and one call at a time", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			fake := newFakeSource(events.Event{
				ID: "e1", Time: time.Now(), Payload: map[string]any{"n": 1},
			})
			stream := newRecheckStream(fake, make(chan struct{}), make(chan struct{}))
			attachRecheckStream(fake, stream)
			started := make(chan struct{})
			release := make(chan struct{})
			var mu sync.Mutex
			reads := 0
			fake.setReadFunc(func(_ context.Context, after string,
				notBefore time.Time,
			) (events.Page, error) {
				mu.Lock()
				reads++
				n := reads
				mu.Unlock()
				if n == 1 {
					close(started)
					<-release
				}
				return fake.defaultRead(after, notBefore)
			})
			logger, _ := sourceCallsTestLogger()
			calls := newSourceCalls(fake, logger)
			ctx := context.Background()
			if r := <-calls.open(ctx, events.Caller{},
				json.RawMessage(`{}`)); r.err != nil {
				t.Fatalf("opening the source: %v", r.err)
			}

			first := calls.read(ctx, "0", time.Time{})
			<-started
			second := calls.read(ctx, "0", time.Time{})
			synctest.Wait()
			recheckedWhileBlocked := stream.recheckCount()
			close(release)
			if recheckedWhileBlocked != 1 {
				t.Fatalf("Recheck was called %d times while the first Read ran, want 1",
					recheckedWhileBlocked)
			}
			r1 := <-first
			r2 := <-second
			defer calls.close()
			if r1.err != nil || r2.err != nil {
				t.Fatalf("reads answered errors %v and %v, want none", r1.err, r2.err)
			}
			if got := stream.recheckCount(); got != 2 {
				t.Fatalf("Recheck was called %d times in all, want 2", got)
			}
			if r1.value.recheck != stream.channel(0) || r2.value.recheck != stream.channel(1) {
				t.Errorf("the pages carry recheck channels %p and %p, want %p and %p",
					r1.value.recheck, r2.value.recheck, stream.channel(0), stream.channel(1))
			}
			_, maxActive, overlaps := stream.stats()
			if maxActive != 1 || overlaps != 0 {
				t.Errorf("stream methods reached %d at once with %d overlaps, want one at a time",
					maxActive, overlaps)
			}
		})
	})

	t.Run("a subscription waits for a blocked read before Close", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			now := time.Now()
			req := subscriptionRequest(t, nil)
			req.heartbeat = time.Hour
			fake, _, sub, _ := newSubscriptionFixture(t, nil, req)
			stream := newRecheckStream(fake, make(chan struct{}), make(chan struct{}))
			attachRecheckStream(fake, stream)
			sub.guardEvery = time.Hour
			sub.guard = func(context.Context) (verdict, error) {
				return verdict{}, nil
			}
			started := make(chan struct{})
			release := make(chan struct{})
			var mu sync.Mutex
			reads := 0
			fake.setReadFunc(func(_ context.Context, after string,
				notBefore time.Time,
			) (events.Page, error) {
				mu.Lock()
				reads++
				n := reads
				mu.Unlock()
				if n == 2 {
					close(started)
					<-release
				}
				return fake.defaultRead(after, notBefore)
			})
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			outcome := startSubscriptionRun(sub, ctx)
			synctest.Wait()
			if got := stream.recheckCount(); got != 1 {
				t.Fatalf("Recheck was called %d times, want 1", got)
			}

			fake.add(events.Event{ID: "e1", Time: now, Payload: map[string]any{"n": 1}})
			time.Sleep(changedReadMinSpacing + 50*time.Millisecond)
			waitRecheckTestSignal(t, started, "the second read to start")
			cancel()
			synctest.Wait()
			if got := fake.closeCount(); got != 0 {
				t.Errorf("Close was called %d times while a read ran, want 0", got)
			}
			close(release)
			result := waitRecheckOutcome(t, outcome, "the subscription to end")
			if result.refused != nil || result.cause != nil {
				t.Fatalf("run returned (%v, %v)", result.refused, result.cause)
			}
			if got := fake.closeCount(); got != 1 {
				t.Errorf("Close was called %d times, want 1", got)
			}
			rechecks, maxActive, overlaps := stream.stats()
			if rechecks < 2 {
				t.Errorf("Recheck was called %d times, want at least 2", rechecks)
			}
			if maxActive != 1 || overlaps != 0 {
				t.Errorf("stream methods reached %d at once with %d overlaps, want one at a time",
					maxActive, overlaps)
			}
		})
	})
}

// TestRecheckPanicFailsTheRead checks that a panic from Recheck fails that read and is logged.
func TestRecheckPanicFailsTheRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fake := newFakeSource(events.Event{
			ID: "e1", Time: time.Now(), Payload: map[string]any{"n": 1},
		})
		stream := newRecheckStream(fake, make(chan struct{}))
		stream.recheckPan = "Recheck exploded"
		attachRecheckStream(fake, stream)
		logger, logs := sourceCallsTestLogger()
		calls := newSourceCalls(fake, logger)
		ctx := context.Background()
		if r := <-calls.open(ctx, events.Caller{},
			json.RawMessage(`{}`)); r.err != nil {
			t.Fatalf("opening the source: %v", r.err)
		}
		defer calls.close()
		r := <-calls.read(ctx, "0", time.Time{})
		if r.err == nil {
			t.Fatal("a panicking Recheck answered no error")
		}
		sourceCallsRequirePanicLog(t, logs)
	})
}

// TestRecheckKeepsChannelFromFailedRead checks that a recheck channel taken by a
// Read that failed still runs the guard when the source closes it.
func TestRecheckKeepsChannelFromFailedRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const heartbeat = 500 * time.Millisecond
		req := subscriptionRequest(t, nil)
		req.heartbeat = heartbeat
		fake, _, sub, _ := newSubscriptionFixture(t, nil, req)
		stream := newRecheckStream(fake,
			make(chan struct{}), make(chan struct{}), make(chan struct{}), make(chan struct{}))
		attachRecheckStream(fake, stream)
		sub.guardEvery = time.Hour
		var mu sync.Mutex
		guardCalls := 0
		sub.guard = func(context.Context) (verdict, error) {
			mu.Lock()
			guardCalls++
			mu.Unlock()
			return verdict{}, nil
		}
		calls := func() int {
			mu.Lock()
			defer mu.Unlock()
			return guardCalls
		}
		ctx, cancel := context.WithCancel(context.Background())
		outcome := startSubscriptionRun(sub, ctx)
		synctest.Wait()
		close(stream.channel(0))
		synctest.Wait()
		if got := calls(); got != 2 {
			t.Errorf("the guard ran %d times after the first recheck, want 2", got)
		}
		fake.setReadFunc(func(context.Context, string, time.Time) (events.Page, error) {
			return events.Page{}, errors.New("transient")
		})
		time.Sleep(heartbeat + 10*time.Millisecond)
		synctest.Wait()
		if got := stream.recheckCount(); got != 2 {
			t.Errorf("Recheck was called %d times after the failed read, want 2", got)
		}
		fake.setReadFunc(nil)
		close(stream.channel(1))
		synctest.Wait()
		time.Sleep(5 * time.Second)
		synctest.Wait()
		if got := calls(); got != 3 {
			t.Errorf("the channel from the failed read ran the guard %d extra times, want 1", got-2)
		}
		cancel()
		result := waitRecheckOutcome(t, outcome, "the subscription to end")
		if result.refused != nil || result.cause != nil {
			t.Errorf("run returned (%v, %v)", result.refused, result.cause)
		}
		if got := fake.closeCount(); got != 1 {
			t.Errorf("Close was called %d times, want 1", got)
		}
	})
}

// TestSourceCallsReadReturnsRecheckChannelOnFailure checks that a Read that
// fails, times out, returns an invalid page or panics still hands back the
// recheck channel it took before Read.
func TestSourceCallsReadReturnsRecheckChannelOnFailure(t *testing.T) {
	cases := []struct {
		name  string
		setup func(*fakeSource)
	}{
		{
			name: "read error",
			setup: func(fake *fakeSource) {
				fake.readErr = errors.New("read failed")
			},
		},
		{
			name: "read timeout",
			setup: func(fake *fakeSource) {
				fake.readBlock = true
			},
		},
		{
			name: "invalid page",
			setup: func(fake *fakeSource) {
				fake.setReadFunc(func(context.Context, string, time.Time) (events.Page, error) {
					return events.Page{}, nil
				})
			},
		},
		{
			name: "panic in Read",
			setup: func(fake *fakeSource) {
				fake.readPanic = "read exploded"
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				fake := newFakeSource()
				recheck := make(chan struct{})
				stream := newRecheckStream(fake, recheck)
				attachRecheckStream(fake, stream)
				logger, logs := sourceCallsTestLogger()
				calls := newSourceCalls(fake, logger)
				if r := <-calls.open(context.Background(), events.Caller{},
					json.RawMessage(`{}`)); r.err != nil {
					t.Fatalf("opening the source: %v", r.err)
				}
				defer calls.close()
				tc.setup(fake)
				r := <-calls.read(context.Background(), "0", time.Time{})
				if r.err == nil {
					t.Fatal("the failed read answered no error")
				}
				if r.value.recheck != recheck {
					t.Errorf("the failed read returned recheck channel %p, want %p",
						r.value.recheck, recheck)
				}
				if tc.name == "panic in Read" {
					sourceCallsRequirePanicLog(t, logs)
				}
			})
		})
	}

	t.Run("read cancelled", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			fake := newFakeSource()
			recheck := make(chan struct{})
			stream := newRecheckStream(fake, recheck)
			attachRecheckStream(fake, stream)
			logger, _ := sourceCallsTestLogger()
			calls := newSourceCalls(fake, logger)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if r := <-calls.open(context.Background(), events.Caller{},
				json.RawMessage(`{}`)); r.err != nil {
				t.Fatalf("opening the source: %v", r.err)
			}
			defer calls.close()
			started := make(chan struct{})
			release := make(chan struct{})
			defer close(release)
			fake.setReadFunc(func(context.Context, string, time.Time) (events.Page, error) {
				close(started)
				<-release
				return events.Page{}, errors.New("read returned after cancellation")
			})
			answer := calls.read(ctx, "0", time.Time{})
			<-started
			cancel()
			r := <-answer
			if r.err == nil {
				t.Fatal("the cancelled read answered no error")
			}
			if r.value.recheck != recheck {
				t.Errorf("the cancelled read returned recheck channel %p, want %p",
					r.value.recheck, recheck)
			}
		})
	})

	t.Run("Goexit in Read", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			fake := newFakeSource()
			recheck := make(chan struct{})
			stream := newRecheckStream(fake, recheck)
			attachRecheckStream(fake, stream)
			logger, _ := sourceCallsTestLogger()
			calls := newSourceCalls(fake, logger)
			if r := <-calls.open(context.Background(), events.Caller{},
				json.RawMessage(`{}`)); r.err != nil {
				t.Fatalf("opening the source: %v", r.err)
			}
			defer calls.close()
			fake.setReadFunc(func(context.Context, string, time.Time) (events.Page, error) {
				runtime.Goexit()
				return events.Page{}, nil
			})
			r := <-calls.read(context.Background(), "0", time.Time{})
			if r.err == nil {
				t.Fatal("the Read that exited its goroutine answered no error")
			}
			if r.value.recheck != recheck {
				t.Errorf("the Read that exited its goroutine returned recheck channel %p, want %p",
					r.value.recheck, recheck)
			}
		})
	})
}

// TestRecheckKeepsClosedOldChannelRequest checks that a request on the previous
// recheck channel still runs the guard when a read's fresh channel replaces it.
func TestRecheckKeepsClosedOldChannelRequest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		req := subscriptionRequest(t, nil)
		req.heartbeat = time.Hour
		_, _, sub, _ := newSubscriptionFixture(t, nil, req)
		sub.guardEvery = time.Hour
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		if opened := <-sub.calls.open(ctx, sub.caller, sub.request.arguments); opened.err != nil {
			t.Fatalf("opening the source: %v", opened.err)
		}
		runner := &subscriptionRunner{s: sub, ctx: ctx, retryDelay: readRetryInitialDelay}
		runner.subCtx, runner.cancel = context.WithCancel(ctx)
		runner.openingCtx, runner.cancelOpening = context.WithTimeout(ctx, subscriptionOpeningLimit)
		defer func() {
			runner.cancel()
			runner.cancelOpening()
			sub.calls.close()
		}()
		old := make(chan struct{})
		close(old)
		fresh := make(chan struct{})
		runner.recheck = old
		runner.position = "0"
		runner.lastMessageAt = time.Now()
		runner.readInFlight = true
		if runner.handleReadAnswer(result[sourcePage]{value: sourcePage{
			Page:    events.Page{Cursor: "0"},
			recheck: fresh,
		}}) {
			t.Fatal("the read answer ended the subscription")
		}
		if !runner.pendingGuard {
			t.Error("the request on the closed old channel was lost")
		}
		if runner.recheck != fresh {
			t.Error("the read's fresh channel did not replace the old one")
		}
	})
}
