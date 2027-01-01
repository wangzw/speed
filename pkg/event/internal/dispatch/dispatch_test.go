package dispatch

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"

	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/event"
)

type noopTracer struct{}

func (noopTracer) Start(ctx context.Context, _ string, _ map[string]string) (context.Context, event.Span) {
	return ctx, noopSpan{}
}

type noopSpan struct{}

func (noopSpan) End(error) {}

func newTable() *Table {
	return New("event/test", "test", slog.New(slog.NewTextHandler(io.Discard, nil)),
		noopTracer{}, propagation.TraceContext{})
}

// TestAStopWhoseGraceRunsOutCancelsTheSubscribers pins the bound on the
// stop stage.
func TestAStopWhoseGraceRunsOutCancelsTheSubscribers(t *testing.T) {
	previousGrace := Grace
	Grace = time.Hour
	t.Cleanup(func() { Grace = previousGrace })

	tbl := newTable()
	const grace = 100 * time.Millisecond
	tbl.grace = grace
	released := make(chan struct{})
	defer close(released)
	sawCancel := make(chan error, 1)
	tbl.Subscribe("t", "test", func(ctx context.Context, _ event.Event) error {
		<-ctx.Done()
		sawCancel <- ctx.Err()
		<-released
		return nil
	})
	tbl.Freeze(context.Background())
	tbl.Go(func(_, handling context.Context) { tbl.Deliver(handling, event.Event{Type: "t"}) })

	bound := coretest.DeclaredAgainst(t, 0, grace+settle+time.Second, Grace)
	stopped := make(chan error, 1)
	go func() { stopped <- tbl.Stop() }()
	var err error
	select {
	case err = <-stopped:
	case <-time.After(bound):
		t.Fatalf("the stop stage had not returned within %v, past its grace and the moment it gives a "+
			"cancelled subscriber", bound)
	}
	if err == nil {
		t.Fatal("a stop whose subscribers outlived the grace reported a clean stop")
	}
	select {
	case cancelled := <-sawCancel:
		if !errors.Is(cancelled, context.Canceled) {
			t.Fatalf("the subscriber running past the grace was handed %v, want a cancelled context", cancelled)
		}
	case <-time.After(bound):
		t.Fatal("the subscriber running past the grace was not handed a cancelled context")
	}
	if again := tbl.Stop(); again == nil || again.Error() != err.Error() {
		t.Fatalf("a second Stop reported %v, want what the first reported: %v", again, err)
	}
}

func recordingTable(written *bytes.Buffer) *Table {
	handler := slog.NewTextHandler(written, &slog.HandlerOptions{Level: slog.LevelDebug})
	return New("event/test", "test", slog.New(handler), noopTracer{}, propagation.TraceContext{})
}

// TestASubscriberCutShortByTheStopStageIsNotRecordedAsFailing checks that the
// cancellation a subscriber returns once the stop stage's grace ran out is
// recorded at Debug alone.
func TestASubscriberCutShortByTheStopStageIsNotRecordedAsFailing(t *testing.T) {
	var written bytes.Buffer
	tbl := recordingTable(&written)
	tbl.grace = 20 * time.Millisecond
	tbl.Subscribe("t", "test", func(ctx context.Context, _ event.Event) error {
		<-ctx.Done()
		return fmt.Errorf("the subscriber's call was cut short: %w", ctx.Err())
	})
	tbl.Freeze(context.Background())
	delivered := make(chan struct{})
	tbl.Go(func(_, handling context.Context) {
		defer close(delivered)
		tbl.Deliver(handling, event.Event{Type: "t"})
	})
	if err := tbl.Stop(); err == nil {
		t.Fatal("a stop that cut a subscriber short reported a clean stop")
	}
	select {
	case <-delivered:
	case <-time.After(coretest.Scale(10 * time.Second)):
		t.Fatal("the delivery the stop stage cut short never returned")
	}
	if got := written.String(); strings.Count(got, "level=") != 1 || !strings.Contains(got, "level=DEBUG") {
		t.Fatalf("the delivery the stop stage cut short was recorded as %q, want one Debug record", got)
	}
}

// TestASubscriberFailureOnALiveOrExpiredContextIsAnError checks that only a
// cancelled delivery context keeps a subscriber's failure from being an error.
func TestASubscriberFailureOnALiveOrExpiredContextIsAnError(t *testing.T) {
	expired, cancel := context.WithDeadline(context.Background(), time.Now())
	defer cancel()
	for name, ctx := range map[string]context.Context{
		"live context, error carrying a cancellation": context.Background(),
		"context past its deadline":                   expired,
	} {
		t.Run(name, func(t *testing.T) {
			var written bytes.Buffer
			tbl := recordingTable(&written)
			tbl.Subscribe("t", "test", func(ctx context.Context, _ event.Event) error {
				if err := ctx.Err(); err != nil {
					return err
				}
				return fmt.Errorf("a call the subscriber made was cancelled: %w", context.Canceled)
			})
			tbl.Freeze(context.Background())
			tbl.Deliver(ctx, event.Event{Type: "t"})
			if got := written.String(); strings.Count(got, "level=") != 1 || !strings.Contains(got, "level=ERROR") {
				t.Fatalf("the failure was recorded as %q, want one Error record", got)
			}
		})
	}
}

type endRecordingTracer struct {
	mu   sync.Mutex
	ends []error
}

func (r *endRecordingTracer) Start(ctx context.Context, _ string, _ map[string]string) (context.Context, event.Span) {
	return ctx, endRecordingSpan{tracer: r}
}

func (r *endRecordingTracer) ended() []error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.ends)
}

type endRecordingSpan struct{ tracer *endRecordingTracer }

func (s endRecordingSpan) End(err error) {
	s.tracer.mu.Lock()
	defer s.tracer.mu.Unlock()
	s.tracer.ends = append(s.tracer.ends, err)
}

// TestADeliveryCalledOffLeavesItsSpanUnmarked checks that a subscriber failing
// on a delivery whose context was cancelled ends its span with no error and is
// recorded at Debug, while a failure on a live context, an error carrying a
// cancellation on a live context, or a context past its deadline marks the span
// and is recorded at Error.
func TestADeliveryCalledOffLeavesItsSpanUnmarked(t *testing.T) {
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	expired, cancelExpired := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancelExpired()
	unreachable := errors.New("the subscriber's store is unreachable")
	carrying := fmt.Errorf("a call the subscriber made was cancelled: %w", context.Canceled)
	cases := []struct {
		name   string
		ctx    context.Context
		fails  error
		marked bool
		level  string
	}{
		{"cancelled context", cancelled, nil, false, "level=DEBUG"},
		{"live context, failing subscriber", context.Background(), unreachable, true, "level=ERROR"},
		{"live context, error carrying a cancellation", context.Background(), carrying, true, "level=ERROR"},
		{"context past its deadline", expired, nil, true, "level=ERROR"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var written bytes.Buffer
			spans := &endRecordingTracer{}
			handler := slog.NewTextHandler(&written, &slog.HandlerOptions{Level: slog.LevelDebug})
			tbl := New("event/test", "test", slog.New(handler), spans, propagation.TraceContext{})
			tbl.Subscribe("t", "test", func(ctx context.Context, _ event.Event) error {
				if err := ctx.Err(); err != nil {
					return fmt.Errorf("the subscriber's call was cut short: %w", err)
				}
				return tc.fails
			})
			tbl.Freeze(context.Background())
			tbl.Deliver(tc.ctx, event.Event{Type: "t"})
			if ends := spans.ended(); len(ends) != 1 || (ends[0] != nil) != tc.marked {
				t.Errorf("the delivery ended its spans with %v, want one span, marked as an error: %t", ends, tc.marked)
			}
			if got := written.String(); strings.Count(got, "level=") != 1 || !strings.Contains(got, tc.level) {
				t.Errorf("the failure was recorded as %q, want one %s record", got, tc.level)
			}
		})
	}
}

// TestAHandlerPanicIsAFailureWhateverTheContext checks that a handler's panic
// marks its span and is recorded at Error whether the delivery context is
// cancelled, live or past its deadline.
func TestAHandlerPanicIsAFailureWhateverTheContext(t *testing.T) {
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	expired, cancelExpired := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancelExpired()
	cases := []struct {
		name string
		ctx  context.Context
	}{
		{"cancelled context", cancelled},
		{"live context", context.Background()},
		{"context past its deadline", expired},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var written bytes.Buffer
			spans := &endRecordingTracer{}
			handler := slog.NewTextHandler(&written, &slog.HandlerOptions{Level: slog.LevelDebug})
			tbl := New("event/test", "test", slog.New(handler), spans, propagation.TraceContext{})
			tbl.Subscribe("t", "test", func(context.Context, event.Event) error {
				panic("this handler panics on purpose")
			})
			tbl.Freeze(context.Background())
			tbl.Deliver(tc.ctx, event.Event{Type: "t"})
			if ends := spans.ended(); len(ends) != 1 || ends[0] == nil || !strings.Contains(ends[0].Error(), "panicked") {
				t.Errorf("the delivery ended its spans with %v, want one span marked with the panic", ends)
			}
			if got := written.String(); strings.Count(got, "level=") != 1 || !strings.Contains(got, "level=ERROR") {
				t.Errorf("the panic was recorded as %q, want one Error record", got)
			}
		})
	}
}

// TestAStopBeforeTheStartStageIsClean covers the rollback shape: a startup that
// failed part-way stops every module it built, whatever stage it reached.
func TestAStopBeforeTheStartStageIsClean(t *testing.T) {
	tbl := newTable()
	if err := tbl.Stop(); err != nil {
		t.Fatalf("Stop on a table that never froze: %v", err)
	}
	if err := tbl.Accepting(); !errors.Is(err, event.ErrClosed) {
		t.Fatalf("Accepting after the stop stage of a table that never froze: %v, want ErrClosed", err)
	}
	if err := tbl.Close(); err != nil {
		t.Fatalf("Close on a table that never froze: %v", err)
	}
	if _, first := tbl.Freeze(context.Background()); first {
		t.Fatal("a table that has stopped opened to publishing")
	}
	if err := tbl.Accepting(); !errors.Is(err, event.ErrClosed) {
		t.Fatalf("Accepting after the stop stage: %v, want ErrClosed", err)
	}
}

// TestNoReaderStartsAfterTheStopStage pins what keeps the wait for the
// readers sound.
func TestNoReaderStartsAfterTheStopStage(t *testing.T) {
	tbl := newTable()
	tbl.Freeze(context.Background())
	if err := tbl.Stop(); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	var ran atomic.Bool
	tbl.Go(func(context.Context, context.Context) { ran.Store(true) })
	time.Sleep(50 * time.Millisecond)
	if ran.Load() {
		t.Fatal("a reader started after the stop stage")
	}
}

// TestAPublishFromARunningSubscriberIsAcceptedDuringTheStopStage pins that the
// stop stage ends reading, not acceptance: only Close refuses a publish.
func TestAPublishFromARunningSubscriberIsAcceptedDuringTheStopStage(t *testing.T) {
	tbl := newTable()
	entered, release := make(chan struct{}), make(chan struct{})
	accepted := make(chan error, 1)
	tbl.Subscribe("t", "test", func(context.Context, event.Event) error {
		close(entered)
		<-release
		accepted <- tbl.Accepting()
		return nil
	})
	tbl.Freeze(context.Background())
	tbl.Go(func(_, handling context.Context) { tbl.Deliver(handling, event.Event{Type: "t"}) })
	select {
	case <-entered:
	case <-time.After(coretest.Scale(10 * time.Second)):
		t.Fatal("timed out waiting for the subscriber to start")
	}
	stopped := make(chan error, 1)
	go func() { stopped <- tbl.Stop() }()
	awaitStopStage(t, tbl)
	close(release)
	if err := <-accepted; err != nil {
		t.Fatalf("a publish from a subscriber running at the stop stage was refused: %v", err)
	}
	if err := <-stopped; err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if err := tbl.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := tbl.Accepting(); !errors.Is(err, event.ErrClosed) {
		t.Fatalf("Accepting after Close: %v, want ErrClosed", err)
	}
}

// awaitStopStage waits until tbl's stop stage has begun.
func awaitStopStage(t *testing.T, tbl *Table) {
	t.Helper()
	for deadline := time.Now().Add(coretest.Scale(10 * time.Second)); ; time.Sleep(time.Millisecond) {
		tbl.mu.Lock()
		begun := tbl.stage != accepting
		tbl.mu.Unlock()
		if begun {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the stop stage never began")
		}
	}
}

func noWrite(context.Context, event.Event, []byte) error { return nil }

func await[T any](t *testing.T, what string, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(coretest.Scale(10 * time.Second)):
		t.Fatalf("timed out waiting for %s", what)
		var zero T
		return zero
	}
}

// TestTheStageIsReadOnceTheWriteHasSucceeded pins when a publish is handed to
// this replica's subscribers: after its write, by the stage at that moment.
func TestTheStageIsReadOnceTheWriteHasSucceeded(t *testing.T) {
	tbl := newTable()
	var ran atomic.Int32
	tbl.Subscribe("t", "test", func(context.Context, event.Event) error {
		ran.Add(1)
		return nil
	})
	tbl.Freeze(context.Background())
	publish := func(write func(context.Context, event.Event, []byte) error) error {
		return tbl.Publish(context.Background(), event.Event{Type: "t"}, []byte("null"), write)
	}
	if err := publish(func(context.Context, event.Event, []byte) error { return tbl.Stop() }); err != nil {
		t.Fatalf("a publish whose write ended after the stop stage began: %v, want it accepted", err)
	}
	if n := ran.Load(); n != 1 {
		t.Fatalf("a publish whose write ended after the stop stage began reached the subscriber %d times, want 1", n)
	}
	failed := errors.New("the backend refused the write")
	if err := publish(func(context.Context, event.Event, []byte) error { return failed }); !errors.Is(err, failed) {
		t.Fatalf("a publish whose write failed: %v, want the write's error", err)
	}
	if err := publish(func(context.Context, event.Event, []byte) error { return tbl.Close() }); err != nil {
		t.Fatalf("a publish whose write ended after Close began: %v, want it accepted", err)
	}
	if n := ran.Load(); n != 2 {
		t.Fatalf("the subscriber ran %d times, want 2: once for each publish whose write succeeded", n)
	}
	if err := publish(noWrite); !errors.Is(err, event.ErrClosed) {
		t.Fatalf("a publish after Close: %v, want ErrClosed", err)
	}
}

// TestAHandoverCarriesWhatTheWriteCarried pins what this replica's subscribers
// get once the bus is past its stop stage: the identifier, tenant and tracing
// context written, and the payload decoded as a transport's reader decodes it.
func TestAHandoverCarriesWhatTheWriteCarried(t *testing.T) {
	tbl := newTable()
	got := make(chan event.Event, 1)
	tbl.Subscribe("t", "test", func(_ context.Context, evt event.Event) error {
		got <- evt
		return nil
	})
	tbl.Freeze(context.Background())
	if err := tbl.Stop(); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	type deal struct {
		Amount int64 `json:"amount"`
	}
	published := event.Event{
		Type: "t", TenantID: "tenant-a", Payload: deal{Amount: 9007199254740993},
		TraceContext: map[string]string{"traceparent": "00-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-01"},
	}
	payload, err := json.Marshal(published.Payload)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var written event.Event
	record := func(_ context.Context, evt event.Event, _ []byte) error {
		written = evt
		return nil
	}
	if err := tbl.Publish(context.Background(), published, payload, record); err != nil {
		t.Fatalf("Publish after the stop stage: %v", err)
	}
	handed := await(t, "the handover", got)
	if written.ID == "" || handed.ID != written.ID {
		t.Errorf("the subscriber got identifier %q, want the one written, %q", handed.ID, written.ID)
	}
	if handed.TenantID != written.TenantID {
		t.Errorf("the subscriber got tenant %q, want the one written, %q", handed.TenantID, written.TenantID)
	}
	if !maps.Equal(handed.TraceContext, written.TraceContext) {
		t.Errorf("the subscriber got tracing context %v, want the one written, %v", handed.TraceContext, written.TraceContext)
	}
	fields, ok := handed.Payload.(map[string]any)
	if !ok {
		t.Fatalf("the subscriber got a %T payload, want the map[string]any a reader decodes", handed.Payload)
	}
	if n, ok := fields["amount"].(json.Number); !ok || n.String() != "9007199254740993" {
		t.Errorf("the payload's amount is %#v, want json.Number(\"9007199254740993\")", fields["amount"])
	}
}

// TestAHandoverEndsWithTheGraceItWasMadeIn pins the context of a handover: inside
// the grace it ends when the grace runs out, even on a publisher's context
// stripped of its cancellation; once the stop stage has returned it is the
// publisher's own, which Close does not end.
func TestAHandoverEndsWithTheGraceItWasMadeIn(t *testing.T) {
	tbl := newTable()
	tbl.grace = 100 * time.Millisecond
	entered, release := make(chan struct{}), make(chan struct{})
	republished, nested := make(chan error, 1), make(chan error, 1)
	var afterStop atomic.Bool
	handedAfter := make(chan context.Context, 1)
	tbl.Subscribe("t", "test", func(ctx context.Context, _ event.Event) error {
		close(entered)
		<-release
		republished <- tbl.Publish(context.WithoutCancel(ctx), event.Event{Type: "again"}, []byte("null"), noWrite)
		return nil
	})
	tbl.Subscribe("again", "test", func(ctx context.Context, _ event.Event) error {
		if afterStop.Load() {
			handedAfter <- ctx
			return nil
		}
		select {
		case <-ctx.Done():
			nested <- ctx.Err()
		case <-time.After(coretest.Scale(10 * time.Second)):
			nested <- errors.New("the handover made in the grace was never cancelled")
		}
		return nil
	})
	tbl.Freeze(context.Background())
	readerDone := make(chan struct{})
	tbl.Go(func(_, handling context.Context) {
		defer close(readerDone)
		tbl.Deliver(handling, event.Event{Type: "t"})
	})
	await(t, "the subscriber to start", entered)
	stopped := make(chan error, 1)
	go func() { stopped <- tbl.Stop() }()
	awaitStopStage(t, tbl)
	close(release)
	if err := await(t, "the publish made in the grace", republished); err != nil {
		t.Fatalf("a subscriber publishing again in the grace was refused: %v", err)
	}
	if err := await(t, "the handover made in the grace", nested); !errors.Is(err, context.Canceled) {
		t.Fatalf("the handover made in the grace ended with %v, want it cancelled with the grace", err)
	}
	select {
	case err := <-stopped:
		if err == nil {
			t.Fatal("a stop whose handover outlived the grace reported a clean stop")
		}
	case <-time.After(coretest.Scale(tbl.grace + settle + time.Second)):
		t.Fatal("the stop stage had not returned past its grace and the moment it gives a cancelled subscriber")
	}
	select {
	case <-readerDone:
	default:
		t.Fatal("the reader was still running once the stop stage had returned")
	}
	afterStop.Store(true)
	if err := tbl.Publish(context.Background(), event.Event{Type: "again"}, []byte("null"), noWrite); err != nil {
		t.Fatalf("a publish after the stop stage returned: %v, want it accepted", err)
	}
	handed := await(t, "the handover made after the stop stage", handedAfter)
	_ = tbl.Close() // it reports the grace running out again
	if err := handed.Err(); err != nil {
		t.Fatalf("a handover made after the stop stage returned ran on a context that ended: %v", err)
	}
}

// TestTheDrivesCancellationDoesNotReachTheBus pins where the contexts a
// bus reads and handles under come from.
func TestTheDrivesCancellationDoesNotReachTheBus(t *testing.T) {
	tbl := newTable()
	type key struct{}
	drive, cancel := context.WithCancel(context.WithValue(context.Background(), key{}, "carried"))
	tbl.Freeze(drive)
	seen := make(chan [2]context.Context, 1)
	tbl.Go(func(reading, handling context.Context) { seen <- [2]context.Context{reading, handling} })
	got := <-seen
	cancel()
	for i, ctx := range got {
		if ctx.Err() != nil {
			t.Fatalf("context %d ended with the drive's: %v", i, ctx.Err())
		}
		if ctx.Value(key{}) != "carried" {
			t.Fatalf("context %d lost the values the drive's context carried", i)
		}
	}
	if err := tbl.Stop(); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if got[0].Err() == nil {
		t.Fatal("the reading context outlived the stop stage")
	}
}

// TestPayloadKeepsEveryNumberAsItsText pins the transport-side decoding.
func TestPayloadKeepsEveryNumberAsItsText(t *testing.T) {
	got, err := Payload([]byte(`{"id":9007199254740993,"deal":{"amount":9223372036854775807},"ratio":0.25}`))
	if err != nil {
		t.Fatalf("Payload: %v", err)
	}
	fields, ok := got.(map[string]any)
	if !ok {
		t.Fatalf("the payload decoded as %T, want the ordinary map", got)
	}
	if id := fields["id"]; id != json.Number("9007199254740993") {
		t.Fatalf("id decoded as %#v, want its text", id)
	}
	nested, _ := fields["deal"].(map[string]any)
	if amount := nested["amount"]; amount != json.Number("9223372036854775807") {
		t.Fatalf("the nested amount decoded as %#v, want its text", amount)
	}
	if ratio := fields["ratio"]; ratio != json.Number("0.25") {
		t.Fatalf("ratio decoded as %#v, want its text", ratio)
	}
}

// TestPayloadRefusesDataAfterItsValue holds the decoder to a payload being one
// value, with nothing after it but whitespace.
func TestPayloadRefusesDataAfterItsValue(t *testing.T) {
	if _, err := Payload([]byte(`{"a":1} {"b":2}`)); err == nil {
		t.Fatal("a payload carrying a second value decoded without an error")
	}
	if _, err := Payload([]byte(" null \n")); err != nil {
		t.Fatalf("a payload of null with surrounding whitespace: %v", err)
	}
}

type nameRecordingTracer struct {
	mu    sync.Mutex
	names []string
}

func (r *nameRecordingTracer) Start(ctx context.Context, name string, _ map[string]string) (context.Context, event.Span) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.names = append(r.names, name)
	return ctx, noopSpan{}
}

func (r *nameRecordingTracer) started() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.names)
}

// TestEverySubscriberOfOneEventGetsItsOwnNamedSpan checks that a delivery
// starts one named span per subscriber.
func TestEverySubscriberOfOneEventGetsItsOwnNamedSpan(t *testing.T) {
	rec := &nameRecordingTracer{}
	tbl := New("event/test", "test", slog.New(slog.NewTextHandler(io.Discard, nil)), rec, propagation.TraceContext{})
	subscribers := []string{"audit.journal", "webhooks.dispatcher", "case.third"}
	var ran atomic.Int32
	for _, name := range subscribers {
		tbl.Subscribe("t", name, func(context.Context, event.Event) error {
			ran.Add(1)
			return nil
		})
	}
	tbl.Freeze(context.Background())
	tbl.Deliver(context.Background(), event.Event{Type: "t", ID: "e1"})
	if n := ran.Load(); n != int32(len(subscribers)) {
		t.Fatalf("one delivery ran %d subscribers, want %d", n, len(subscribers))
	}
	if got := rec.started(); !slices.Equal(got, subscribers) {
		t.Fatalf("one delivery to %d subscribers started the spans %v, want one span per subscriber named %v, "+
			"in subscription order", len(subscribers), got, subscribers)
	}
}

// TestStampCarriesANonEmptyTracingContext pins the "carried as it is"
// half of what the bus writes into an event's tracing context.
func TestStampCarriesANonEmptyTracingContext(t *testing.T) {
	tbl := newTable()
	publisher := trace.ContextWithSpanContext(context.Background(), trace.NewSpanContext(trace.SpanContextConfig{
		TraceID:    trace.TraceID{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16},
		SpanID:     trace.SpanID{1, 2, 3, 4, 5, 6, 7, 8},
		TraceFlags: trace.FlagsSampled,
	}))
	carried := map[string]string{
		"traceparent": "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01",
	}
	got := tbl.Stamp(publisher, event.Event{Type: "t", TraceContext: carried})
	if got.TraceContext["traceparent"] != carried["traceparent"] {
		t.Fatalf("Stamp wrote the tracing context %v into an event that already carried %v: a "+
			"publisher's own tracing context is carried as it is, not overwritten with the span the "+
			"publisher happens to be in", got.TraceContext, carried)
	}
}
