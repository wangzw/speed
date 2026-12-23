package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	nethttp "net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"

	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/mcp/events"
	"github.com/vislake/speed/pkg/mcp/eventsclient"
)

type streamFrameRecorder struct {
	header       nethttp.Header
	status       int
	headerWrites int
	body         bytes.Buffer
	flushes      int
}

func newStreamFrameRecorder() *streamFrameRecorder {
	return &streamFrameRecorder{header: make(nethttp.Header)}
}

func (r *streamFrameRecorder) Header() nethttp.Header { return r.header }

func (r *streamFrameRecorder) WriteHeader(status int) {
	r.headerWrites++
	if r.status == 0 {
		r.status = status
	}
}

func (r *streamFrameRecorder) Write(p []byte) (int, error) { return r.body.Write(p) }

func (r *streamFrameRecorder) FlushError() error {
	r.flushes++
	return nil
}

func streamFramesRequestID(t *testing.T, value any) jsonrpc.ID {
	t.Helper()
	id, err := jsonrpc.MakeID(value)
	if err != nil {
		t.Fatalf("building a request id from %v: %v", value, err)
	}
	return id
}

type streamFrameStep struct {
	name string
	call func(*streamFrames) error
	want string
}

// TestStreamFramesWritesTheExactBytes checks each frame's bytes, headers and single flushed data field for a string and an integer request id.
func TestStreamFramesWritesTheExactBytes(t *testing.T) {
	payload := map[string]any{"text": "first\nsecond" + string(rune(0x2028)) + "third"}
	data, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshalling the event payload: %v", err)
	}
	lineBreak := string([]byte{92, 'n'})
	lineSeparator := string([]byte{92, 'u', '2', '0', '2', '8'})
	wantData := `{"text":"first` + lineBreak + `second` + lineSeparator + `third"}`
	if got := string(data); got != wantData {
		t.Fatalf("the marshalled payload is %q, want %q", got, wantData)
	}
	cases := []struct {
		name   string
		id     jsonrpc.ID
		idJSON string
	}{
		{"string id", streamFramesRequestID(t, "sub-1"), `"sub-1"`},
		{"integer id", streamFramesRequestID(t, json.Number("7")), `7`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			recorder := newStreamFrameRecorder()
			frames := newStreamFrames(recorder, c.id, 30*time.Second, nil)
			defer frames.close()
			if recorder.headerWrites != 0 || recorder.status != 0 || recorder.body.Len() != 0 ||
				recorder.flushes != 0 {
				t.Fatal("the stream wrote something before the first active message")
			}
			if len(recorder.header) != 0 {
				t.Fatalf("the stream set headers %v before the first active message", recorder.header)
			}

			steps := []streamFrameStep{
				{
					"active",
					func(f *streamFrames) error { return f.active("c1", false) },
					fmt.Sprintf(`data: {"jsonrpc":"2.0","method":"notifications/events/active","params":{"cursor":"c1","truncated":false,"heartbeatMs":30000,"_meta":{"io.modelcontextprotocol/subscriptionId":%s}}}`+"\n\n", c.idJSON),
				},
				{
					"active after a gap",
					func(f *streamFrames) error { return f.active("c-gap", true) },
					fmt.Sprintf(`data: {"jsonrpc":"2.0","method":"notifications/events/active","params":{"cursor":"c-gap","truncated":true,"heartbeatMs":30000,"_meta":{"io.modelcontextprotocol/subscriptionId":%s}}}`+"\n\n", c.idJSON),
				},
				{
					"event with line breaks and U+2028",
					func(f *streamFrames) error {
						return f.event("orders.shipped", events.Event{
							ID:     "evt_001",
							Cursor: "c2",
							Time:   time.Date(2026, 2, 19, 23, 30, 0, 123_000_000, time.FixedZone("CST", 8*60*60)),
						}, data)
					},
					fmt.Sprintf(`data: {"jsonrpc":"2.0","method":"notifications/events/event","params":{"eventId":"evt_001","name":"orders.shipped","timestamp":"2026-02-19T15:30:00.123Z","data":%s,"cursor":"c2","_meta":{"io.modelcontextprotocol/subscriptionId":%s}}}`+"\n\n", wantData, c.idJSON),
				},
				{
					"event without a fraction",
					func(f *streamFrames) error {
						return f.event("orders.shipped", events.Event{
							ID:     "evt_002",
							Cursor: "c3",
							Time:   time.Date(2026, 2, 19, 15, 30, 0, 0, time.UTC),
						}, json.RawMessage(`{"ok":true}`))
					},
					fmt.Sprintf(`data: {"jsonrpc":"2.0","method":"notifications/events/event","params":{"eventId":"evt_002","name":"orders.shipped","timestamp":"2026-02-19T15:30:00Z","data":{"ok":true},"cursor":"c3","_meta":{"io.modelcontextprotocol/subscriptionId":%s}}}`+"\n\n", c.idJSON),
				},
				{
					"heartbeat",
					func(f *streamFrames) error { return f.beat("c3") },
					fmt.Sprintf(`data: {"jsonrpc":"2.0","method":"notifications/events/heartbeat","params":{"cursor":"c3","_meta":{"io.modelcontextprotocol/subscriptionId":%s}}}`+"\n\n", c.idJSON),
				},
				{
					"error",
					func(f *streamFrames) error {
						return f.failed(&jsonrpc.Error{Code: -32603, Message: "internal error"})
					},
					fmt.Sprintf(`data: {"jsonrpc":"2.0","method":"notifications/events/error","params":{"error":{"code":-32603,"message":"internal error"},"_meta":{"io.modelcontextprotocol/subscriptionId":%s}}}`+"\n\n", c.idJSON),
				},
				{
					"error with data",
					func(f *streamFrames) error {
						return f.failed(&jsonrpc.Error{
							Code:    -32603,
							Message: "internal error",
							Data:    json.RawMessage(`{"attempt":1}`),
						})
					},
					fmt.Sprintf(`data: {"jsonrpc":"2.0","method":"notifications/events/error","params":{"error":{"code":-32603,"message":"internal error","data":{"attempt":1}},"_meta":{"io.modelcontextprotocol/subscriptionId":%s}}}`+"\n\n", c.idJSON),
				},
				{
					"terminated",
					func(f *streamFrames) error {
						return f.terminated(&jsonrpc.Error{Code: -32024, Message: "forbidden"})
					},
					fmt.Sprintf(`data: {"jsonrpc":"2.0","method":"notifications/events/terminated","params":{"error":{"code":-32024,"message":"forbidden"},"_meta":{"io.modelcontextprotocol/subscriptionId":%s}}}`+"\n\n", c.idJSON),
				},
				{
					"final result",
					func(f *streamFrames) error { return f.end() },
					fmt.Sprintf(`data: {"jsonrpc":"2.0","id":%s,"result":{"resultType":"complete","_meta":{"io.modelcontextprotocol/subscriptionId":%s}}}`+"\n\n", c.idJSON, c.idJSON),
				},
			}

			wantBody := ""
			for _, step := range steps {
				flushesBefore := recorder.flushes
				if err := step.call(frames); err != nil {
					t.Fatalf("%s: %v", step.name, err)
				}
				wantBody += step.want
				if got := recorder.body.String(); got != wantBody {
					t.Fatalf("after %s, the stream is %q, want %q", step.name, got, wantBody)
				}
				if recorder.flushes != flushesBefore+1 {
					t.Fatalf("after %s, the writer flushed %d times, want one more than %d",
						step.name, recorder.flushes, flushesBefore)
				}
				if recorder.headerWrites != 1 {
					t.Fatalf("after %s, the status was written %d times, want once",
						step.name, recorder.headerWrites)
				}
				if recorder.status != nethttp.StatusOK {
					t.Fatalf("after %s, the status is %d, want 200", step.name, recorder.status)
				}
			}
			if got, want := recorder.header.Get("Content-Type"), "text/event-stream"; got != want {
				t.Errorf("Content-Type is %q, want %q", got, want)
			}
			if got, want := recorder.header.Get("Cache-Control"), "no-cache, no-transform"; got != want {
				t.Errorf("Cache-Control is %q, want %q", got, want)
			}
			if got, want := recorder.header.Get("X-Accel-Buffering"), "no"; got != want {
				t.Errorf("X-Accel-Buffering is %q, want %q", got, want)
			}
		})
	}
}

// TestStreamFramesServesAWriterWithoutDeadlines checks that a response writer that cannot set write deadlines still receives every frame.
func TestStreamFramesServesAWriterWithoutDeadlines(t *testing.T) {
	recorder := httptest.NewRecorder()
	frames := newStreamFrames(recorder, streamFramesRequestID(t, json.Number("1")), 30*time.Second, nil)
	defer frames.close()
	if err := frames.active("c1", false); err != nil {
		t.Fatalf("active without a write deadline: %v", err)
	}
	if err := frames.event("orders.shipped", events.Event{
		ID: "evt_1", Cursor: "c2", Time: time.Date(2026, 2, 19, 15, 30, 0, 0, time.UTC),
	}, json.RawMessage(`{"ok":true}`)); err != nil {
		t.Fatalf("event without a write deadline: %v", err)
	}
	if err := frames.end(); err != nil {
		t.Fatalf("end without a write deadline: %v", err)
	}
	if recorder.Code != nethttp.StatusOK {
		t.Errorf("the status is %d, want 200", recorder.Code)
	}
	if !recorder.Flushed {
		t.Error("the writer was never flushed")
	}
	if got := strings.Count(recorder.Body.String(), "data: "); got != 3 {
		t.Errorf("the stream has %d data frames, want 3", got)
	}
}

type streamDeadlineWriter struct {
	mu             sync.Mutex
	header         nethttp.Header
	status         int
	body           bytes.Buffer
	flushes        int
	deadline       time.Time
	changed        chan struct{}
	blockWrites    bool
	writeStarted   chan struct{}
	observedWrites []time.Time
	observedFlush  []time.Time
}

func newStreamDeadlineWriter() *streamDeadlineWriter {
	return &streamDeadlineWriter{
		header:       make(nethttp.Header),
		changed:      make(chan struct{}),
		writeStarted: make(chan struct{}, 1),
	}
}

func (w *streamDeadlineWriter) Header() nethttp.Header {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.header
}

func (w *streamDeadlineWriter) WriteHeader(status int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.status == 0 {
		w.status = status
	}
}

func (w *streamDeadlineWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	block := w.blockWrites
	w.observedWrites = append(w.observedWrites, w.deadline)
	if block {
		select {
		case w.writeStarted <- struct{}{}:
		default:
		}
	}
	w.mu.Unlock()
	if block {
		return 0, w.waitForDeadline()
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.body.Write(p)
}

func (w *streamDeadlineWriter) waitForDeadline() error {
	for {
		w.mu.Lock()
		deadline := w.deadline
		changed := w.changed
		w.mu.Unlock()
		if deadline.IsZero() {
			<-changed
			continue
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return os.ErrDeadlineExceeded
		}
		timer := time.NewTimer(remaining)
		select {
		case <-timer.C:
			return os.ErrDeadlineExceeded
		case <-changed:
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
		}
	}
}

func (w *streamDeadlineWriter) FlushError() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.flushes++
	w.observedFlush = append(w.observedFlush, w.deadline)
	return nil
}

func (w *streamDeadlineWriter) SetWriteDeadline(deadline time.Time) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.deadline = deadline
	close(w.changed)
	w.changed = make(chan struct{})
	return nil
}

func (w *streamDeadlineWriter) setBlockWrites(block bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.blockWrites = block
}

func (w *streamDeadlineWriter) currentDeadline() time.Time {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.deadline
}

func (w *streamDeadlineWriter) seedDeadline(deadline time.Time) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.deadline = deadline
}

func (w *streamDeadlineWriter) lastWriteDeadline() time.Time {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.observedWrites) == 0 {
		return time.Time{}
	}
	return w.observedWrites[len(w.observedWrites)-1]
}

func (w *streamDeadlineWriter) lastFlushDeadline() time.Time {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.observedFlush) == 0 {
		return time.Time{}
	}
	return w.observedFlush[len(w.observedFlush)-1]
}

// TestStreamFramesSetsTheWriteDeadlineOnlyWhileWriting checks with a controlled clock that each message is written and flushed under a deadline 30 seconds ahead, that no deadline remains between messages, and that the final result keeps its own.
func TestStreamFramesSetsTheWriteDeadlineOnlyWhileWriting(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		writer := newStreamDeadlineWriter()
		writer.seedDeadline(time.Now().Add(time.Hour))
		frames := newStreamFrames(writer, streamFramesRequestID(t, json.Number("1")), 30*time.Second, nil)
		defer frames.close()
		start := time.Now()
		if got := writer.currentDeadline(); !got.IsZero() {
			t.Fatalf("the constructor left the write deadline at %v, want cleared", got)
		}
		if err := frames.active("c1", false); err != nil {
			t.Fatalf("active: %v", err)
		}
		wantActiveDeadline := start.Add(30 * time.Second)
		if got := writer.lastWriteDeadline(); !got.Equal(wantActiveDeadline) {
			t.Errorf("active was written under deadline %v, want %v", got, wantActiveDeadline)
		}
		if got := writer.lastFlushDeadline(); !got.Equal(wantActiveDeadline) {
			t.Errorf("active was flushed under deadline %v, want %v", got, wantActiveDeadline)
		}
		if got := writer.currentDeadline(); !got.IsZero() {
			t.Errorf("the deadline after active is %v, want cleared", got)
		}

		time.Sleep(2 * time.Second)
		eventAt := time.Now()
		if err := frames.event("orders.shipped", events.Event{
			ID: "evt_1", Cursor: "c2", Time: eventAt,
		}, json.RawMessage(`{"ok":true}`)); err != nil {
			t.Fatalf("event: %v", err)
		}
		wantEventDeadline := eventAt.Add(30 * time.Second)
		if got := writer.lastWriteDeadline(); !got.Equal(wantEventDeadline) {
			t.Errorf("the event was written under deadline %v, want %v", got, wantEventDeadline)
		}
		if got := writer.currentDeadline(); !got.IsZero() {
			t.Errorf("the deadline after the event is %v, want cleared", got)
		}

		if err := frames.beat("c2"); err != nil {
			t.Fatalf("heartbeat: %v", err)
		}
		if got := writer.currentDeadline(); !got.IsZero() {
			t.Errorf("the deadline after the heartbeat is %v, want cleared", got)
		}
		if err := frames.failed(&jsonrpc.Error{Code: -32603, Message: "internal error"}); err != nil {
			t.Fatalf("error notification: %v", err)
		}
		if got := writer.currentDeadline(); !got.IsZero() {
			t.Errorf("the deadline after the error notification is %v, want cleared", got)
		}
		if err := frames.terminated(&jsonrpc.Error{Code: -32024, Message: "forbidden"}); err != nil {
			t.Fatalf("terminated notification: %v", err)
		}
		if got := writer.currentDeadline(); !got.IsZero() {
			t.Errorf("the deadline after the terminated notification is %v, want cleared", got)
		}

		time.Sleep(1 * time.Second)
		endAt := time.Now()
		if err := frames.end(); err != nil {
			t.Fatalf("end: %v", err)
		}
		wantEndDeadline := endAt.Add(30 * time.Second)
		if got := writer.lastWriteDeadline(); !got.Equal(wantEndDeadline) {
			t.Errorf("the final result was written under deadline %v, want %v", got, wantEndDeadline)
		}
		if got := writer.currentDeadline(); !got.Equal(wantEndDeadline) {
			t.Errorf("the deadline after the final result is %v, want %v", got, wantEndDeadline)
		}
	})
}

// TestStreamFramesDropsABlockedWriteAfterThirtySeconds checks with a controlled clock that a write that never completes fails when its 30-second deadline expires.
func TestStreamFramesDropsABlockedWriteAfterThirtySeconds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		writer := newStreamDeadlineWriter()
		writer.setBlockWrites(true)
		frames := newStreamFrames(writer, streamFramesRequestID(t, "sub-1"), 30*time.Second, nil)
		defer frames.close()
		start := time.Now()
		result := make(chan error, 1)
		go func() { result <- frames.active("c1", false) }()
		<-writer.writeStarted
		if got, want := writer.currentDeadline(), start.Add(30*time.Second); !got.Equal(want) {
			t.Fatalf("the blocked write has deadline %v, want %v", got, want)
		}
		err := <-result
		if !errors.Is(err, os.ErrDeadlineExceeded) {
			t.Fatalf("the blocked write returned %v, want the write deadline error", err)
		}
		if elapsed := time.Since(start); elapsed != 30*time.Second {
			t.Errorf("the blocked write failed after %v, want 30s", elapsed)
		}
	})
}

// TestStreamFramesEndsABlockedWriteWithinFiveSecondsOfDrain checks with a controlled clock that a drain interrupts a blocked write and sets the deadline 5 seconds after the signal.
func TestStreamFramesEndsABlockedWriteWithinFiveSecondsOfDrain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		writer := newStreamDeadlineWriter()
		writer.setBlockWrites(true)
		draining := make(chan struct{})
		frames := newStreamFrames(writer, streamFramesRequestID(t, json.Number("7")), 30*time.Second, draining)
		defer frames.close()
		result := make(chan error, 1)
		go func() { result <- frames.active("c1", false) }()
		<-writer.writeStarted
		drainAt := time.Now()
		close(draining)
		synctest.Wait()
		wantDeadline := drainAt.Add(5 * time.Second)
		if got := writer.currentDeadline(); !got.Equal(wantDeadline) {
			t.Fatalf("the drain set the deadline to %v, want %v", got, wantDeadline)
		}
		err := <-result
		if !errors.Is(err, os.ErrDeadlineExceeded) {
			t.Fatalf("the blocked write returned %v, want the write deadline error", err)
		}
		if elapsed := time.Since(drainAt); elapsed != 5*time.Second {
			t.Errorf("the blocked write ended %v after the drain, want 5s", elapsed)
		}
	})
}

// TestStreamFramesDrainLeavesFiveSecondsForTheFinalResult checks with a controlled clock that a drain between messages leaves a single 5-second deadline that later messages and the final result do not move.
func TestStreamFramesDrainLeavesFiveSecondsForTheFinalResult(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		writer := newStreamDeadlineWriter()
		draining := make(chan struct{})
		frames := newStreamFrames(writer, streamFramesRequestID(t, "sub-1"), 30*time.Second, draining)
		defer frames.close()
		if err := frames.active("c1", false); err != nil {
			t.Fatalf("active: %v", err)
		}
		time.Sleep(1 * time.Second)
		drainAt := time.Now()
		close(draining)
		synctest.Wait()
		wantDeadline := drainAt.Add(5 * time.Second)
		if got := writer.currentDeadline(); !got.Equal(wantDeadline) {
			t.Fatalf("the drain set the deadline to %v, want %v", got, wantDeadline)
		}

		time.Sleep(1 * time.Second)
		if err := frames.beat("c1"); err != nil {
			t.Fatalf("heartbeat during drain: %v", err)
		}
		if got := writer.lastWriteDeadline(); !got.Equal(wantDeadline) {
			t.Errorf("the heartbeat during drain was written under deadline %v, want %v",
				got, wantDeadline)
		}
		if got := writer.currentDeadline(); !got.Equal(wantDeadline) {
			t.Errorf("the heartbeat moved the drain deadline to %v, want %v", got, wantDeadline)
		}

		time.Sleep(1 * time.Second)
		if err := frames.end(); err != nil {
			t.Fatalf("final result during drain: %v", err)
		}
		if got := writer.lastWriteDeadline(); !got.Equal(wantDeadline) {
			t.Errorf("the final result during drain was written under deadline %v, want %v",
				got, wantDeadline)
		}
		if got := writer.currentDeadline(); !got.Equal(wantDeadline) {
			t.Errorf("the final result moved the drain deadline to %v, want %v", got, wantDeadline)
		}
	})
}

// TestStreamFramesRefusalWriteUsesTheDrainDeadline checks with a controlled clock that a refusal written after a drain keeps the drain's 5-second deadline for its write and flush.
func TestStreamFramesRefusalWriteUsesTheDrainDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		writer := newStreamDeadlineWriter()
		draining := make(chan struct{})
		id := streamFramesRequestID(t, "refuse-1")
		frames := newStreamFrames(writer, id, 30*time.Second, draining)
		defer frames.close()
		drainAt := time.Now()
		close(draining)
		synctest.Wait()
		if err := frames.beginWrite(); err != nil {
			t.Fatalf("beginning the refusal write: %v", err)
		}
		refusalFor(&jsonrpc.Error{Code: eventsclient.CodeNotFound, Message: "ended"}).write(writer, id)
		want := drainAt.Add(streamDrainWriteTimeout)
		if got := writer.lastWriteDeadline(); !got.Equal(want) {
			t.Errorf("the refusal was written under deadline %v, want %v", got, want)
		}
		if got := writer.lastFlushDeadline(); !got.Equal(want) {
			t.Errorf("the refusal was flushed under deadline %v, want %v", got, want)
		}
		if got := writer.currentDeadline(); !got.Equal(want) {
			t.Errorf("the refusal moved the drain deadline to %v, want %v", got, want)
		}
	})
}

// TestStreamFramesOutlivesListenerWriteTimeout checks that a stream with a 1-second listener write timeout survives a first message after the timeout and then delivers messages 700 ms apart on HTTP/1.1 and HTTP/2.
func TestStreamFramesOutlivesListenerWriteTimeout(t *testing.T) {
	const (
		writeTimeout = time.Second
		openingDelay = 1200 * time.Millisecond
		spacing      = 700 * time.Millisecond
	)
	cases := []struct {
		name     string
		http2    bool
		protocol int
	}{
		{"HTTP/1.1", false, 1},
		{"HTTP/2", true, 2},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			handlerResult := make(chan error, 1)
			server := httptest.NewUnstartedServer(nethttp.HandlerFunc(func(w nethttp.ResponseWriter, r *nethttp.Request) {
				if _, err := io.Copy(io.Discard, r.Body); err != nil {
					handlerResult <- err
					return
				}
				frames := newStreamFrames(w, streamFramesRequestID(t, json.Number("7")), 30*time.Second, nil)
				defer frames.close()
				time.Sleep(openingDelay)
				if err := frames.active("c0", false); err != nil {
					handlerResult <- err
					return
				}
				for i := range 2 {
					time.Sleep(spacing)
					err := frames.event("orders.shipped", events.Event{
						ID:     fmt.Sprintf("evt_%d", i),
						Cursor: fmt.Sprintf("c%d", i+1),
						Time:   time.Date(2026, 2, 19, 15, 30, 0, 0, time.UTC),
					}, json.RawMessage(fmt.Sprintf(`{"n":%d}`, i)))
					if err != nil {
						handlerResult <- err
						return
					}
				}
				if err := frames.end(); err != nil {
					handlerResult <- err
					return
				}
				handlerResult <- nil
			}))
			server.Config.WriteTimeout = writeTimeout
			server.EnableHTTP2 = c.http2
			if c.http2 {
				server.StartTLS()
			} else {
				server.Start()
			}
			defer server.Close()

			ctx, cancel := context.WithTimeout(t.Context(), coretest.Scale(10*time.Second))
			defer cancel()
			request, err := nethttp.NewRequestWithContext(ctx, nethttp.MethodPost, server.URL,
				strings.NewReader(`{"jsonrpc":"2.0","method":"events/stream","id":7}`))
			if err != nil {
				t.Fatalf("building the request: %v", err)
			}
			request.Header.Set("Content-Type", "application/json")
			start := time.Now()
			response, err := server.Client().Do(request)
			if err != nil {
				t.Fatalf("posting events/stream: %v", err)
			}
			body, readErr := io.ReadAll(response.Body)
			_ = response.Body.Close()
			if readErr != nil {
				t.Fatalf("reading the event stream: %v", readErr)
			}
			if response.StatusCode != nethttp.StatusOK {
				t.Fatalf("the stream answered status %d, want 200", response.StatusCode)
			}
			if response.ProtoMajor != c.protocol {
				t.Fatalf("the response is HTTP/%d, want HTTP/%d", response.ProtoMajor, c.protocol)
			}
			if err := <-handlerResult; err != nil {
				t.Fatalf("the handler failed: %v", err)
			}
			if elapsed := time.Since(start); elapsed < openingDelay+2*spacing {
				t.Errorf("the stream ended after %v, before the opening delay and both %v spacings had passed",
					elapsed, spacing)
			}
			if got := strings.Count(string(body), "data: "); got != 4 {
				t.Errorf("the stream carried %d data frames, want 4 in %q", got, body)
			}
		})
	}
}
