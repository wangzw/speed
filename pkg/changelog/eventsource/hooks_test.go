package eventsource_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/changelog"
	"github.com/vislake/speed/pkg/changelog/eventsource"
	"github.com/vislake/speed/pkg/mcp/events"
)

type hookContextKey struct{}

func newSubscriptionTestSource(t *testing.T, log *fakeLog,
	open func(context.Context, events.Caller, json.RawMessage) (eventsource.Subscription, error),
) events.Source {
	t.Helper()
	source, err := eventsource.New(eventsource.Options{
		Log:    log,
		DB:     openTestDB(t, 0),
		Stream: "changes",
		Open:   open,
	})
	if err != nil {
		t.Fatalf("eventsource.New: %v", err)
	}
	return source
}

// TestSubscriptionOptionalInterfacesFollowItsHooks checks each stream implements the optional interfaces its hooks ask for.
func TestSubscriptionOptionalInterfacesFollowItsHooks(t *testing.T) {
	cases := []struct {
		name                string
		body                string
		wantRecheck, wantWR bool
	}{
		{name: "neither hook", body: `{}`},
		{name: "Recheck only", body: `{"recheck":true}`, wantRecheck: true},
		{name: "Written only", body: `{"written":true}`, wantWR: true},
		{name: "both hooks", body: `{"recheck":true,"written":true}`, wantRecheck: true, wantWR: true},
	}
	open := func(_ context.Context, _ events.Caller,
		arguments json.RawMessage,
	) (eventsource.Subscription, error) {
		var wanted struct {
			Recheck bool `json:"recheck"`
			Written bool `json:"written"`
		}
		if err := json.Unmarshal(arguments, &wanted); err != nil {
			return eventsource.Subscription{}, err
		}
		sub := eventsource.Subscription{Match: showKey}
		if wanted.Recheck {
			sub.Recheck = func() <-chan struct{} { return nil }
		}
		if wanted.Written {
			sub.Written = func(context.Context, []events.Event) {}
		}
		return sub, nil
	}
	source := newSubscriptionTestSource(t, &fakeLog{}, open)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stream, err := source.Open(context.Background(),
				events.Caller{Account: "alice", Tenant: "acme"}, json.RawMessage(tc.body))
			if err != nil {
				t.Fatalf("Source.Open: %v", err)
			}
			_, isRechecker := stream.(events.Rechecker)
			_, isReporter := stream.(events.WriteReporter)
			if isRechecker != tc.wantRecheck || isReporter != tc.wantWR {
				t.Errorf("implemented (Rechecker, WriteReporter) = (%v, %v), want (%v, %v)",
					isRechecker, isReporter, tc.wantRecheck, tc.wantWR)
			}
		})
	}
}

// TestSubscriptionRecheckReturnsItsChannelsAndIsPerSubscription checks Recheck returns its closure's channels and each stream calls only its own closure.
func TestSubscriptionRecheckReturnsItsChannelsAndIsPerSubscription(t *testing.T) {
	ch1 := make(chan struct{})
	ch2 := make(chan struct{})
	chB := make(chan struct{})
	type perSubscription struct {
		calls int
		chs   []<-chan struct{}
	}
	states := map[string]*perSubscription{}
	open := func(_ context.Context, _ events.Caller,
		arguments json.RawMessage,
	) (eventsource.Subscription, error) {
		var key struct {
			Sub string `json:"sub"`
		}
		if err := json.Unmarshal(arguments, &key); err != nil {
			return eventsource.Subscription{}, err
		}
		state := &perSubscription{}
		if key.Sub == "a" {
			state.chs = []<-chan struct{}{ch1, ch2, nil}
		} else {
			state.chs = []<-chan struct{}{chB}
		}
		states[key.Sub] = state
		return eventsource.Subscription{
			Match: showKey,
			Recheck: func() <-chan struct{} {
				index := state.calls
				state.calls++
				if index < len(state.chs) {
					return state.chs[index]
				}
				return nil
			},
		}, nil
	}
	source := newSubscriptionTestSource(t, &fakeLog{}, open)
	streamA, err := source.Open(context.Background(), events.Caller{}, json.RawMessage(`{"sub":"a"}`))
	if err != nil {
		t.Fatalf("the first Source.Open: %v", err)
	}
	streamB, err := source.Open(context.Background(), events.Caller{}, json.RawMessage(`{"sub":"b"}`))
	if err != nil {
		t.Fatalf("the second Source.Open: %v", err)
	}
	recheckerA, ok := streamA.(events.Rechecker)
	if !ok {
		t.Fatal("the first stream does not implement events.Rechecker")
	}
	recheckerB, ok := streamB.(events.Rechecker)
	if !ok {
		t.Fatal("the second stream does not implement events.Rechecker")
	}
	for i, want := range []<-chan struct{}{ch1, ch2, nil} {
		if got := recheckerA.Recheck(); got != want {
			t.Errorf("call %d of the first Recheck returned %p, want %p", i+1, got, want)
		}
	}
	if got := states["a"].calls; got != 3 {
		t.Errorf("the first closure was called %d times, want 3", got)
	}
	if got := states["b"].calls; got != 0 {
		t.Errorf("the second closure was called %d times by the first stream, want 0", got)
	}
	if got := recheckerB.Recheck(); got != chB {
		t.Errorf("the second stream's Recheck returned %p, want %p", got, chB)
	}
	if got := states["a"].calls; got != 3 {
		t.Errorf("the first closure was called %d times after the second stream's Recheck, want 3", got)
	}
	if got := states["b"].calls; got != 1 {
		t.Errorf("the second closure was called %d times, want 1", got)
	}
}

// TestSubscriptionWrittenReceivesTheCallContextAndEvents checks Written passes its closure the call ctx and events in order and calls no other closure.
func TestSubscriptionWrittenReceivesTheCallContextAndEvents(t *testing.T) {
	type perSubscription struct {
		calls   int
		ctxs    []context.Context
		written [][]events.Event
	}
	states := map[string]*perSubscription{}
	open := func(_ context.Context, _ events.Caller,
		arguments json.RawMessage,
	) (eventsource.Subscription, error) {
		var key struct {
			Sub string `json:"sub"`
		}
		if err := json.Unmarshal(arguments, &key); err != nil {
			return eventsource.Subscription{}, err
		}
		state := &perSubscription{}
		states[key.Sub] = state
		return eventsource.Subscription{
			Match: showKey,
			Written: func(ctx context.Context, evs []events.Event) {
				state.calls++
				state.ctxs = append(state.ctxs, ctx)
				state.written = append(state.written, append([]events.Event(nil), evs...))
			},
		}, nil
	}
	source := newSubscriptionTestSource(t, &fakeLog{}, open)
	streamA, err := source.Open(context.Background(), events.Caller{}, json.RawMessage(`{"sub":"a"}`))
	if err != nil {
		t.Fatalf("the first Source.Open: %v", err)
	}
	streamB, err := source.Open(context.Background(), events.Caller{}, json.RawMessage(`{"sub":"b"}`))
	if err != nil {
		t.Fatalf("the second Source.Open: %v", err)
	}
	reporterA, ok := streamA.(events.WriteReporter)
	if !ok {
		t.Fatal("the first stream does not implement events.WriteReporter")
	}
	reporterB, ok := streamB.(events.WriteReporter)
	if !ok {
		t.Fatal("the second stream does not implement events.WriteReporter")
	}
	callCtx := context.WithValue(context.Background(), hookContextKey{}, "from-call")
	payload := []events.Event{
		{ID: "e1", Cursor: "1", Time: baseTime(), Payload: map[string]any{"n": 1}},
		{ID: "e2", Cursor: "2", Time: baseTime().Add(time.Second), Payload: map[string]any{"n": 2}},
	}
	reporterA.Written(callCtx, payload)
	if got := states["a"].calls; got != 1 {
		t.Fatalf("the first closure was called %d times, want 1", got)
	}
	if got := states["a"].ctxs[0]; got != callCtx {
		t.Error("the first closure did not receive the ctx the stream's Written was given")
	}
	if !reflect.DeepEqual(states["a"].written[0], payload) {
		t.Errorf("the first closure received %+v, want %+v", states["a"].written[0], payload)
	}
	if got := states["b"].calls; got != 0 {
		t.Errorf("the second closure was called %d times by the first stream, want 0", got)
	}
	callCtxB := context.WithValue(context.Background(), hookContextKey{}, "from-b-call")
	payloadB := []events.Event{
		{ID: "b1", Cursor: "10", Time: baseTime(), Payload: map[string]any{"n": 10}},
	}
	reporterB.Written(callCtxB, payloadB)
	if got := states["a"].calls; got != 1 {
		t.Errorf("the first closure was called %d times after the second stream's Written, want 1", got)
	}
	if got := states["b"].calls; got != 1 {
		t.Fatalf("the second closure was called %d times, want 1", got)
	}
	if got := states["b"].ctxs[0]; got != callCtxB {
		t.Error("the second closure did not receive the ctx the stream's Written was given")
	}
	if !reflect.DeepEqual(states["b"].written[0], payloadB) {
		t.Errorf("the second closure received %+v, want %+v", states["b"].written[0], payloadB)
	}
}

// TestSubscriptionOpenReceivesTheOpenContext checks Options.Open receives the ctx given to Source.Open, its value and its cancellation.
func TestSubscriptionOpenReceivesTheOpenContext(t *testing.T) {
	openCtx, cancel := context.WithCancel(context.WithValue(context.Background(),
		hookContextKey{}, "from-open"))
	defer cancel()
	var gotCtx context.Context
	opens := 0
	open := func(ctx context.Context, _ events.Caller,
		_ json.RawMessage,
	) (eventsource.Subscription, error) {
		opens++
		gotCtx = ctx
		return eventsource.Subscription{Match: showKey}, nil
	}
	source := newSubscriptionTestSource(t, &fakeLog{}, open)
	if _, err := source.Open(openCtx, events.Caller{Account: "alice", Tenant: "acme"},
		json.RawMessage(`{}`)); err != nil {
		t.Fatalf("Source.Open: %v", err)
	}
	if opens != 1 {
		t.Errorf("Options.Open was called %d times, want 1", opens)
	}
	if gotCtx != openCtx {
		t.Error("Options.Open did not receive the ctx given to Source.Open")
	}
	if value := gotCtx.Value(hookContextKey{}); value != "from-open" {
		t.Errorf("Options.Open received ctx value %v, want %q", value, "from-open")
	}
	select {
	case <-gotCtx.Done():
		t.Fatal("Open's ctx ended before Source.Open's ctx was cancelled")
	default:
	}
	cancel()
	select {
	case <-gotCtx.Done():
	case <-time.After(time.Second):
		t.Fatal("Open's ctx did not end when Source.Open's ctx was cancelled")
	}
}

// TestSubscriptionNoHookRunsOutsideItsMethod checks no hook runs on Source.Open, the other stream methods or a refused Open.
func TestSubscriptionNoHookRunsOutsideItsMethod(t *testing.T) {
	t.Run("successful Open, the other stream methods and Close", func(t *testing.T) {
		recheckCalls, writtenCalls, closeCalls := 0, 0, 0
		opens := 0
		open := func(context.Context, events.Caller,
			json.RawMessage,
		) (eventsource.Subscription, error) {
			opens++
			return eventsource.Subscription{
				Match: showKey,
				Recheck: func() <-chan struct{} {
					recheckCalls++
					return nil
				},
				Written: func(context.Context, []events.Event) {
					writtenCalls++
				},
				Close: func() {
					closeCalls++
				},
			}, nil
		}
		log := &fakeLog{entries: []changelog.Entry{entryAt(1, baseTime(), "k1")}}
		source := newSubscriptionTestSource(t, log, open)
		stream, err := source.Open(context.Background(),
			events.Caller{Account: "alice", Tenant: "acme"}, json.RawMessage(`{}`))
		if err != nil {
			t.Fatalf("Source.Open: %v", err)
		}
		if opens != 1 {
			t.Errorf("Options.Open was called %d times, want 1", opens)
		}
		if recheckCalls != 0 || writtenCalls != 0 || closeCalls != 0 {
			t.Fatalf("Source.Open called Recheck %d times, Written %d times and Close %d times, want 0",
				recheckCalls, writtenCalls, closeCalls)
		}
		if _, err := stream.Latest(context.Background()); err != nil {
			t.Fatalf("Latest: %v", err)
		}
		if _, err := stream.Read(context.Background(), "0", time.Time{}); err != nil {
			t.Fatalf("Read: %v", err)
		}
		_ = stream.Changed()
		if recheckCalls != 0 || writtenCalls != 0 || closeCalls != 0 {
			t.Fatalf("Latest, Read or Changed called Recheck %d times, Written %d times and Close %d times, want 0",
				recheckCalls, writtenCalls, closeCalls)
		}
		stream.Close()
		if closeCalls != 1 {
			t.Errorf("Close called the subscription's Close %d times, want 1", closeCalls)
		}
		if recheckCalls != 0 || writtenCalls != 0 {
			t.Errorf("Close called Recheck %d times and Written %d times, want 0",
				recheckCalls, writtenCalls)
		}
	})

	t.Run("an Open that fails", func(t *testing.T) {
		recheckCalls, writtenCalls, closeCalls := 0, 0, 0
		failure := errors.New("refused")
		open := func(context.Context, events.Caller,
			json.RawMessage,
		) (eventsource.Subscription, error) {
			return eventsource.Subscription{
				Match: showKey,
				Recheck: func() <-chan struct{} {
					recheckCalls++
					return nil
				},
				Written: func(context.Context, []events.Event) {
					writtenCalls++
				},
				Close: func() {
					closeCalls++
				},
			}, failure
		}
		source := newSubscriptionTestSource(t, &fakeLog{}, open)
		stream, err := source.Open(context.Background(), events.Caller{}, json.RawMessage(`{}`))
		if stream != nil {
			t.Errorf("Source.Open returned a stream alongside error %v", err)
		}
		if !errors.Is(err, failure) {
			t.Errorf("Source.Open error %v does not match %v under errors.Is", err, failure)
		}
		if recheckCalls != 0 || writtenCalls != 0 || closeCalls != 0 {
			t.Errorf("a failed Open called Recheck %d times, Written %d times and Close %d times, want 0",
				recheckCalls, writtenCalls, closeCalls)
		}
	})

	t.Run("an Open that returns a nil Match", func(t *testing.T) {
		recheckCalls, writtenCalls, closeCalls := 0, 0, 0
		open := func(context.Context, events.Caller,
			json.RawMessage,
		) (eventsource.Subscription, error) {
			return eventsource.Subscription{
				Recheck: func() <-chan struct{} {
					recheckCalls++
					return nil
				},
				Written: func(context.Context, []events.Event) {
					writtenCalls++
				},
				Close: func() {
					closeCalls++
				},
			}, nil
		}
		source := newSubscriptionTestSource(t, &fakeLog{}, open)
		stream, err := source.Open(context.Background(), events.Caller{}, json.RawMessage(`{}`))
		if stream != nil {
			t.Errorf("Source.Open returned a stream alongside error %v", err)
		}
		if err == nil {
			t.Fatal("Source.Open accepted a nil Match with no error")
		}
		if errors.Is(err, events.ErrEnded) || errors.Is(err, events.ErrInvalidArguments) {
			t.Errorf("nil Match error %v matches an events sentinel, want an error of its own", err)
		}
		if recheckCalls != 0 || writtenCalls != 0 || closeCalls != 0 {
			t.Errorf("an Open with a nil Match called Recheck %d times, Written %d times and Close %d times, want 0",
				recheckCalls, writtenCalls, closeCalls)
		}
	})
}

// TestSubscriptionHookPanicsReachTheCaller checks a panic in Recheck, Written or Close propagates through the stream's method.
func TestSubscriptionHookPanicsReachTheCaller(t *testing.T) {
	t.Run("Recheck panic propagates", func(t *testing.T) {
		open := func(context.Context, events.Caller,
			json.RawMessage,
		) (eventsource.Subscription, error) {
			return eventsource.Subscription{
				Match: showKey,
				Recheck: func() <-chan struct{} {
					panic("the recheck hook panicked")
				},
			}, nil
		}
		source := newSubscriptionTestSource(t, &fakeLog{}, open)
		stream, err := source.Open(context.Background(), events.Caller{}, json.RawMessage(`{}`))
		if err != nil {
			t.Fatalf("Source.Open: %v", err)
		}
		defer func() {
			if recovered := recover(); recovered != "the recheck hook panicked" {
				t.Errorf("Recheck panicked with %v, want the hook's panic", recovered)
			}
		}()
		stream.(events.Rechecker).Recheck()
		t.Fatal("Recheck returned without panicking")
	})

	t.Run("Written panic propagates", func(t *testing.T) {
		open := func(context.Context, events.Caller,
			json.RawMessage,
		) (eventsource.Subscription, error) {
			return eventsource.Subscription{
				Match: showKey,
				Written: func(context.Context, []events.Event) {
					panic("the written hook panicked")
				},
			}, nil
		}
		source := newSubscriptionTestSource(t, &fakeLog{}, open)
		stream, err := source.Open(context.Background(), events.Caller{}, json.RawMessage(`{}`))
		if err != nil {
			t.Fatalf("Source.Open: %v", err)
		}
		defer func() {
			if recovered := recover(); recovered != "the written hook panicked" {
				t.Errorf("Written panicked with %v, want the hook's panic", recovered)
			}
		}()
		stream.(events.WriteReporter).Written(context.Background(), nil)
		t.Fatal("Written returned without panicking")
	})

	t.Run("Close panic propagates", func(t *testing.T) {
		open := func(context.Context, events.Caller,
			json.RawMessage,
		) (eventsource.Subscription, error) {
			return eventsource.Subscription{
				Match: showKey,
				Close: func() {
					panic("the close hook panicked")
				},
			}, nil
		}
		source := newSubscriptionTestSource(t, &fakeLog{}, open)
		stream, err := source.Open(context.Background(), events.Caller{}, json.RawMessage(`{}`))
		if err != nil {
			t.Fatalf("Source.Open: %v", err)
		}
		defer func() {
			if recovered := recover(); recovered != "the close hook panicked" {
				t.Errorf("Close panicked with %v, want the hook's panic", recovered)
			}
		}()
		stream.Close()
		t.Fatal("Close returned without panicking")
	})
}

// TestSubscriptionCloseCallsItsCloseHook checks Close calls the subscription's Close while Open's ctx is live and adding Close changes no optional interface.
func TestSubscriptionCloseCallsItsCloseHook(t *testing.T) {
	t.Run("with Close set", func(t *testing.T) {
		openCtx, cancel := context.WithCancel(context.Background())
		defer cancel()
		var gotOpenCtx context.Context
		recheckCalls, writtenCalls, closeCalls := 0, 0, 0
		closeSawOpenCtxDone := false
		open := func(ctx context.Context, _ events.Caller,
			_ json.RawMessage,
		) (eventsource.Subscription, error) {
			gotOpenCtx = ctx
			return eventsource.Subscription{
				Match: showKey,
				Recheck: func() <-chan struct{} {
					recheckCalls++
					return nil
				},
				Written: func(context.Context, []events.Event) {
					writtenCalls++
				},
				Close: func() {
					closeCalls++
					select {
					case <-gotOpenCtx.Done():
						closeSawOpenCtxDone = true
					default:
					}
				},
			}, nil
		}
		source := newSubscriptionTestSource(t, &fakeLog{}, open)
		stream, err := source.Open(openCtx, events.Caller{}, json.RawMessage(`{}`))
		if err != nil {
			t.Fatalf("Source.Open: %v", err)
		}
		if gotOpenCtx != openCtx {
			t.Error("Options.Open did not receive the ctx given to Source.Open")
		}
		if closeCalls != 0 {
			t.Fatalf("Source.Open called Close %d times, want 0", closeCalls)
		}
		if _, err := stream.Latest(context.Background()); err != nil {
			t.Fatalf("Latest: %v", err)
		}
		if _, err := stream.Read(context.Background(), "0", time.Time{}); err != nil {
			t.Fatalf("Read: %v", err)
		}
		_ = stream.Changed()
		stream.(events.Rechecker).Recheck()
		stream.(events.WriteReporter).Written(context.Background(), nil)
		if closeCalls != 0 {
			t.Errorf("the other methods called Close %d times, want 0", closeCalls)
		}
		if recheckCalls != 1 || writtenCalls != 1 {
			t.Errorf("Recheck ran %d times and Written %d times, want 1 each", recheckCalls, writtenCalls)
		}
		stream.Close()
		if closeCalls != 1 {
			t.Errorf("one Close call made %d Close hook calls, want 1", closeCalls)
		}
		if closeSawOpenCtxDone {
			t.Error("the Close hook saw Open's ctx already done while the ctx was live")
		}
		stream.Close()
		if closeCalls != 2 {
			t.Errorf("a second Close call made %d Close hook calls in all, want 2", closeCalls)
		}
	})

	t.Run("with Close unset", func(t *testing.T) {
		recheckCalls, writtenCalls := 0, 0
		open := func(context.Context, events.Caller,
			json.RawMessage,
		) (eventsource.Subscription, error) {
			return eventsource.Subscription{
				Match: showKey,
				Recheck: func() <-chan struct{} {
					recheckCalls++
					return nil
				},
				Written: func(context.Context, []events.Event) {
					writtenCalls++
				},
			}, nil
		}
		source := newSubscriptionTestSource(t, &fakeLog{}, open)
		stream, err := source.Open(context.Background(), events.Caller{}, json.RawMessage(`{}`))
		if err != nil {
			t.Fatalf("Source.Open: %v", err)
		}
		stream.Close()
		if recheckCalls != 0 || writtenCalls != 0 {
			t.Errorf("Close with the hook unset called Recheck %d times and Written %d times, want 0",
				recheckCalls, writtenCalls)
		}
	})

	t.Run("adding Close changes no optional interface", func(t *testing.T) {
		cases := []struct {
			name                string
			body                string
			wantRecheck, wantWR bool
		}{
			{name: "neither hook", body: `{}`},
			{name: "Recheck only", body: `{"recheck":true}`, wantRecheck: true},
			{name: "Written only", body: `{"written":true}`, wantWR: true},
			{name: "both hooks", body: `{"recheck":true,"written":true}`, wantRecheck: true, wantWR: true},
		}
		open := func(_ context.Context, _ events.Caller,
			arguments json.RawMessage,
		) (eventsource.Subscription, error) {
			var wanted struct {
				Recheck bool `json:"recheck"`
				Written bool `json:"written"`
			}
			if err := json.Unmarshal(arguments, &wanted); err != nil {
				return eventsource.Subscription{}, err
			}
			sub := eventsource.Subscription{Match: showKey, Close: func() {}}
			if wanted.Recheck {
				sub.Recheck = func() <-chan struct{} { return nil }
			}
			if wanted.Written {
				sub.Written = func(context.Context, []events.Event) {}
			}
			return sub, nil
		}
		source := newSubscriptionTestSource(t, &fakeLog{}, open)
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				stream, err := source.Open(context.Background(),
					events.Caller{Account: "alice", Tenant: "acme"}, json.RawMessage(tc.body))
				if err != nil {
					t.Fatalf("Source.Open: %v", err)
				}
				_, isRechecker := stream.(events.Rechecker)
				_, isReporter := stream.(events.WriteReporter)
				if isRechecker != tc.wantRecheck || isReporter != tc.wantWR {
					t.Errorf("implemented (Rechecker, WriteReporter) = (%v, %v), want (%v, %v)",
						isRechecker, isReporter, tc.wantRecheck, tc.wantWR)
				}
			})
		}
	})
}
