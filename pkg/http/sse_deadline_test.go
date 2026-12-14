package http

import (
	"context"
	"errors"
	nethttp "net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

var errTestWriterReleased = errors.New("the test response writer was released")

type deadlineResponseWriter struct {
	header nethttp.Header

	mu           sync.Mutex
	expired      chan struct{}
	released     chan struct{}
	releaseOnce  sync.Once
	deadline     time.Time
	deadlineErr  error
	blockWrite   bool
	blockFlush   bool
	writeErr     error
	writeStarted chan struct{}
	flushStarted chan struct{}
	writes       int
	flushes      int
}

func newDeadlineResponseWriter() *deadlineResponseWriter {
	return &deadlineResponseWriter{
		header:       nethttp.Header{},
		expired:      make(chan struct{}),
		released:     make(chan struct{}),
		writeStarted: make(chan struct{}, 1),
		flushStarted: make(chan struct{}, 1),
	}
}

func (w *deadlineResponseWriter) Header() nethttp.Header { return w.header }

func (w *deadlineResponseWriter) WriteHeader(int) {}

func (w *deadlineResponseWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	block := w.blockWrite
	w.blockWrite = false
	writeErr := w.writeErr
	expired, released := w.expired, w.released
	w.mu.Unlock()
	if writeErr != nil {
		return 0, writeErr
	}
	if block {
		select {
		case w.writeStarted <- struct{}{}:
		default:
		}
		select {
		case <-expired:
			return 0, os.ErrDeadlineExceeded
		case <-released:
			return 0, errTestWriterReleased
		}
	}
	select {
	case <-expired:
		return 0, os.ErrDeadlineExceeded
	default:
	}
	w.mu.Lock()
	w.writes++
	w.mu.Unlock()
	return len(p), nil
}

func (w *deadlineResponseWriter) FlushError() error {
	w.mu.Lock()
	block := w.blockFlush
	w.blockFlush = false
	expired, released := w.expired, w.released
	w.flushes++
	w.mu.Unlock()
	if block {
		select {
		case w.flushStarted <- struct{}{}:
		default:
		}
		select {
		case <-expired:
			return os.ErrDeadlineExceeded
		case <-released:
			return errTestWriterReleased
		}
	}
	select {
	case <-expired:
		return os.ErrDeadlineExceeded
	default:
		return nil
	}
}

func (w *deadlineResponseWriter) SetWriteDeadline(deadline time.Time) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.deadline = deadline
	switch {
	case deadline.IsZero():
		select {
		case <-w.expired:
			w.expired = make(chan struct{})
		default:
		}
	case !deadline.After(time.Now()):
		select {
		case <-w.expired:
		default:
			close(w.expired)
		}
	}
	return w.deadlineErr
}

func (w *deadlineResponseWriter) unblock() {
	w.releaseOnce.Do(func() { close(w.released) })
}

func (w *deadlineResponseWriter) writeCount() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.writes
}

func (w *deadlineResponseWriter) flushCount() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.flushes
}

func (w *deadlineResponseWriter) writeDeadline() time.Time {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.deadline
}

type unwrapResponseWriter struct {
	nethttp.ResponseWriter
}

func (w unwrapResponseWriter) Unwrap() nethttp.ResponseWriter {
	return w.ResponseWriter
}

var _ interface {
	nethttp.ResponseWriter
	FlushError() error
	SetWriteDeadline(time.Time) error
} = (*deadlineResponseWriter)(nil)

// TestAPastWriteDeadlineInterruptsABlockedSend checks that a deadline in the past ends a Send
// blocked inside the write.
func TestAPastWriteDeadlineInterruptsABlockedSend(t *testing.T) {
	writer := newDeadlineResponseWriter()
	writer.blockWrite = true
	t.Cleanup(writer.unblock)
	events := NewSSEWriter(writer, nil)

	outcome := make(chan error, 1)
	go func() { outcome <- events.Send("tick", []byte("one")) }()

	waitFor(t, writer.writeStarted, "the event write to block")
	if err := events.SetWriteDeadline(time.Now().Add(-time.Second)); err != nil {
		t.Fatalf("setting a past write deadline: %v", err)
	}
	select {
	case err := <-outcome:
		if !errors.Is(err, os.ErrDeadlineExceeded) {
			t.Fatalf("Send returned %v, want the write deadline error", err)
		}
	case <-time.After(waitDeadline()):
		t.Fatal("Send did not return after the write deadline was set in the past")
	}
}

// TestAFlushInterruptedByTheWriteDeadlineFailsSend checks that a successful write followed by a
// flush blocked on the response writer's FlushError reports the flush error once the deadline
// expires.
func TestAFlushInterruptedByTheWriteDeadlineFailsSend(t *testing.T) {
	writer := newDeadlineResponseWriter()
	writer.blockFlush = true
	t.Cleanup(writer.unblock)
	events := NewSSEWriter(writer, nil)

	outcome := make(chan error, 1)
	go func() { outcome <- events.Send("tick", []byte("one")) }()

	waitFor(t, writer.flushStarted, "the event flush to block")
	if err := events.SetWriteDeadline(time.Now().Add(-time.Second)); err != nil {
		t.Fatalf("setting a past write deadline: %v", err)
	}
	select {
	case err := <-outcome:
		if !errors.Is(err, os.ErrDeadlineExceeded) {
			t.Fatalf("Send returned %v, want the flush deadline error", err)
		}
		if got := writer.writeCount(); got != 1 {
			t.Errorf("Send wrote %d times, want the write to have succeeded before the flush", got)
		}
		if got := writer.flushCount(); got != 1 {
			t.Errorf("Send flushed %d times, want one blocked flush", got)
		}
	case <-time.After(waitDeadline()):
		t.Fatal("Send did not return after the flush deadline expired")
	}
}

// TestClearingTheWriteDeadlineAllowsALaterSend checks that the zero time clears a past deadline
// so a later Send succeeds.
func TestClearingTheWriteDeadlineAllowsALaterSend(t *testing.T) {
	writer := newDeadlineResponseWriter()
	writer.blockWrite = true
	t.Cleanup(writer.unblock)
	events := NewSSEWriter(writer, nil)

	first := make(chan error, 1)
	go func() { first <- events.Send("tick", []byte("one")) }()
	waitFor(t, writer.writeStarted, "the first event write to block")
	if err := events.SetWriteDeadline(time.Now().Add(-time.Second)); err != nil {
		t.Fatalf("setting a past write deadline: %v", err)
	}
	select {
	case err := <-first:
		if !errors.Is(err, os.ErrDeadlineExceeded) {
			t.Fatalf("the first Send returned %v, want the write deadline error", err)
		}
	case <-time.After(waitDeadline()):
		t.Fatal("the first Send did not return after the write deadline expired")
	}

	if err := events.SetWriteDeadline(time.Time{}); err != nil {
		t.Fatalf("clearing the write deadline: %v", err)
	}
	if err := events.Send("tick", []byte("two")); err != nil {
		t.Fatalf("Send after clearing the write deadline returned %v", err)
	}
	if got := writer.writeCount(); got != 1 {
		t.Errorf("the writer received %d completed writes, want the one after the deadline was cleared", got)
	}
}

// TestSetWriteDeadlineIsUnsupportedWithoutAWriteDeadlineWriter checks the error for a writer
// that is not a ResponseWriter and for a ResponseWriter whose chain has no write deadline.
func TestSetWriteDeadlineIsUnsupportedWithoutAWriteDeadlineWriter(t *testing.T) {
	deadline := time.Now().Add(-time.Second)
	if err := NewSSEWriter(&strings.Builder{}, nil).SetWriteDeadline(deadline); !errors.Is(err, nethttp.ErrNotSupported) {
		t.Errorf("a non-ResponseWriter event writer returned %v, want net/http.ErrNotSupported", err)
	}

	recorder := httptest.NewRecorder()
	wrapped := unwrapResponseWriter{ResponseWriter: recorder}
	if err := NewSSEWriter(wrapped, nil).SetWriteDeadline(deadline); !errors.Is(err, nethttp.ErrNotSupported) {
		t.Errorf("a response writer without a write deadline returned %v, want net/http.ErrNotSupported", err)
	}
}

// TestSSESendReturnsAWriteErrorWithoutFlushing checks that a failed event write is returned
// unchanged and the event is not flushed.
func TestSSESendReturnsAWriteErrorWithoutFlushing(t *testing.T) {
	writeErr := errors.New("the test event write failed")
	writer := newDeadlineResponseWriter()
	writer.writeErr = writeErr
	events := NewSSEWriter(writer, nil)

	if err := events.Send("tick", []byte("one")); !errors.Is(err, writeErr) || errors.Unwrap(err) != nil {
		t.Fatalf("Send returned %v, want the writer's own %v unwrapped", err, writeErr)
	}
	if got := writer.flushCount(); got != 0 {
		t.Errorf("Send flushed %d times after a failed write, want none", got)
	}
}

// TestAFutureWriteDeadlineReachesTheWriterWithoutExpiring checks that a future write
// deadline is passed to the supporting writer unchanged and does not expire it.
func TestAFutureWriteDeadlineReachesTheWriterWithoutExpiring(t *testing.T) {
	writer := newDeadlineResponseWriter()
	events := NewSSEWriter(writer, nil)
	deadline := time.Now().Add(time.Hour)

	if err := events.SetWriteDeadline(deadline); err != nil {
		t.Fatalf("setting a future write deadline: %v", err)
	}
	if got := writer.writeDeadline(); got != deadline {
		t.Fatalf("the writer received the deadline %v, want the exact %v", got, deadline)
	}
	if err := events.Send("tick", []byte("one")); err != nil {
		t.Fatalf("Send under a future write deadline returned %v", err)
	}
	if got := writer.writeCount(); got != 1 {
		t.Errorf("the writer received %d completed writes, want one", got)
	}
}

// TestSetWriteDeadlineUsesTheResponseWriterResultThroughAnUnwrapChain checks that the method
// follows the Unwrap chain and returns the supporting writer's own result unchanged.
func TestSetWriteDeadlineUsesTheResponseWriterResultThroughAnUnwrapChain(t *testing.T) {
	writer := newDeadlineResponseWriter()
	refusal := errors.New("the test writer refused the deadline")
	writer.deadlineErr = refusal
	events := NewSSEWriter(unwrapResponseWriter{ResponseWriter: writer}, nil)

	if err := events.SetWriteDeadline(time.Now()); !errors.Is(err, refusal) || err.Error() != refusal.Error() {
		t.Fatalf("SetWriteDeadline returned %v, want the response writer's own %v", err, refusal)
	}
}

// TestConcurrentSetWriteDeadlineWithABlockedSendIsRaceFree checks that setting the deadline from
// several goroutines while Send blocks in a write stays race-detector clean.
func TestConcurrentSetWriteDeadlineWithABlockedSendIsRaceFree(t *testing.T) {
	writer := newDeadlineResponseWriter()
	writer.blockWrite = true
	t.Cleanup(writer.unblock)
	events := NewSSEWriter(writer, nil)

	outcome := make(chan error, 1)
	go func() { outcome <- events.Send("tick", []byte("one")) }()
	waitFor(t, writer.writeStarted, "the event write to block")

	deadlines := make(chan error, 4)
	for range cap(deadlines) {
		go func() { deadlines <- events.SetWriteDeadline(time.Now().Add(-time.Second)) }()
	}
	for range cap(deadlines) {
		if err := <-deadlines; err != nil {
			t.Errorf("setting the write deadline returned %v", err)
		}
	}
	select {
	case err := <-outcome:
		if !errors.Is(err, os.ErrDeadlineExceeded) {
			t.Fatalf("Send returned %v, want the write deadline error", err)
		}
	case <-time.After(waitDeadline()):
		t.Fatal("Send did not return after the write deadline expired")
	}
}

// TestSSEReplyReportsAFlushInterruptedByTheWriteDeadline checks that an SSE reply over gin
// reaches the net/http response's FlushError through gin's Unwrap chain and that the callback's
// Send returns the flush error after the deadline expires.
func TestSSEReplyReportsAFlushInterruptedByTheWriteDeadline(t *testing.T) {
	writer := newDeadlineResponseWriter()
	writer.blockFlush = true
	t.Cleanup(writer.unblock)
	operation := NewReplyOperation[struct{}]("the.module.reply", nethttp.MethodGet, "/events", "", "", nil,
		[]Response{{Status: nethttp.StatusOK, Description: "The events", Body: &Body{MediaType: "text/event-stream"}}})

	sendOutcome := make(chan error, 1)
	handler := operation.Handle(func(context.Context, struct{}, *Meta) (Reply, error) {
		return SSEReply(nethttp.StatusOK, func(events *SSEWriter) error {
			outcome := make(chan error, 1)
			go func() { outcome <- events.Send("tick", []byte("one")) }()
			select {
			case <-writer.flushStarted:
			case <-time.After(waitDeadline()):
				return errors.New("the event flush never blocked")
			}
			if err := events.SetWriteDeadline(time.Now().Add(-time.Second)); err != nil {
				return err
			}
			select {
			case err := <-outcome:
				sendOutcome <- err
				return err
			case <-time.After(waitDeadline()):
				return errors.New("Send did not return after the write deadline expired")
			}
		}), nil
	})

	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Handle(nethttp.MethodGet, "/events", handler)
	func() {
		defer func() {
			thrown := recover()
			if err, ok := thrown.(error); !ok || !errors.Is(err, nethttp.ErrAbortHandler) {
				t.Fatalf("a failed event stream panicked with %v, want net/http.ErrAbortHandler", thrown)
			}
		}()
		engine.ServeHTTP(writer, httptest.NewRequest(nethttp.MethodGet, "/events", nil))
	}()

	select {
	case err := <-sendOutcome:
		if !errors.Is(err, os.ErrDeadlineExceeded) {
			t.Fatalf("the event callback's Send returned %v, want the flush deadline error", err)
		}
	default:
		t.Fatal("the event callback's Send did not report an error")
	}
	if got := writer.writeCount(); got != 1 {
		t.Errorf("the event write reached the response writer %d times, want one", got)
	}
}
