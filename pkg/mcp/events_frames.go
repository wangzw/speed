package mcp

import (
	"bytes"
	"encoding/json"
	"errors"
	nethttp "net/http"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"

	speedhttp "github.com/vislake/speed/pkg/http"
	"github.com/vislake/speed/pkg/mcp/events"
	"github.com/vislake/speed/pkg/mcp/eventsclient"
)

const (
	streamMessageWriteTimeout = 30 * time.Second
	streamDrainWriteTimeout   = 5 * time.Second
)

// streamFrames writes one subscription's SSE messages.
type streamFrames struct {
	writer         nethttp.ResponseWriter
	sender         *speedhttp.SSEWriter
	id             jsonrpc.ID
	heartbeat      time.Duration
	messageTimeout time.Duration
	stop           chan struct{}
	done           chan struct{}
	closeOnce      sync.Once

	mu          sync.Mutex
	started     bool
	draining    bool
	deadlines   bool
	deadlineErr error
}

func newStreamFrames(w nethttp.ResponseWriter, id jsonrpc.ID, heartbeat time.Duration,
	draining <-chan struct{},
) *streamFrames {
	var flusher nethttp.Flusher
	if value, ok := w.(nethttp.Flusher); ok {
		flusher = value
	}
	frames := &streamFrames{
		writer:         w,
		sender:         speedhttp.NewSSEWriter(w, flusher),
		id:             id,
		heartbeat:      heartbeat,
		messageTimeout: streamMessageWriteTimeout,
		stop:           make(chan struct{}),
		done:           make(chan struct{}),
		deadlines:      true,
	}
	if err := frames.sender.SetWriteDeadline(time.Time{}); err != nil {
		if errors.Is(err, nethttp.ErrNotSupported) {
			frames.deadlines = false
		} else {
			frames.deadlineErr = err
		}
	}
	go frames.waitForDrain(draining)
	return frames
}

var _ frames = (*streamFrames)(nil)

// close stops the goroutine that waits for the drain and waits for it to return.
func (f *streamFrames) close() {
	f.closeOnce.Do(func() {
		close(f.stop)
		<-f.done
	})
}

func (f *streamFrames) waitForDrain(draining <-chan struct{}) {
	defer close(f.done)
	select {
	case <-draining:
		f.beginDrain()
	case <-f.stop:
	}
}

func (f *streamFrames) beginDrain() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.draining = true
	if err := f.setDeadlineLocked(time.Now().Add(streamDrainWriteTimeout)); err != nil &&
		f.deadlineErr == nil {
		f.deadlineErr = err
	}
}

func (f *streamFrames) beginWrite() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.deadlineErr != nil {
		return f.deadlineErr
	}
	if f.draining {
		return nil
	}
	return f.setDeadlineLocked(time.Now().Add(f.messageTimeout))
}

func (f *streamFrames) finishWrite() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.draining || !f.deadlines {
		return nil
	}
	return f.setDeadlineLocked(time.Time{})
}

func (f *streamFrames) setDeadlineLocked(deadline time.Time) error {
	if !f.deadlines {
		return nil
	}
	err := f.sender.SetWriteDeadline(deadline)
	if errors.Is(err, nethttp.ErrNotSupported) {
		f.deadlines = false
		return nil
	}
	return err
}

func (f *streamFrames) active(cursor string, truncated bool) error {
	body, err := marshalStreamFrame(streamNotification{
		JSONRPC: "2.0",
		Method:  eventsclient.MethodActive,
		Params: streamActiveParams{
			Cursor:      cursor,
			Truncated:   truncated,
			HeartbeatMs: f.heartbeat.Milliseconds(),
			Meta:        f.meta(),
		},
	})
	if err != nil {
		return err
	}
	if !f.started {
		if err := f.beginWrite(); err != nil {
			return err
		}
		f.started = true
		f.commitResponse()
		return f.writeBody(body, false)
	}
	return f.writeFrame(body, false)
}

func (f *streamFrames) event(name string, event events.Event, data json.RawMessage) error {
	body, err := marshalStreamFrame(streamNotification{
		JSONRPC: "2.0",
		Method:  eventsclient.MethodEvent,
		Params: streamEventParams{
			EventID:   event.ID,
			Name:      name,
			Timestamp: event.Time.UTC().Format(time.RFC3339Nano),
			Data:      data,
			Cursor:    event.Cursor,
			Meta:      f.meta(),
		},
	})
	if err != nil {
		return err
	}
	return f.writeFrame(body, false)
}

func (f *streamFrames) beat(cursor string) error {
	body, err := marshalStreamFrame(streamNotification{
		JSONRPC: "2.0",
		Method:  eventsclient.MethodHeartbeat,
		Params:  streamHeartbeatParams{Cursor: cursor, Meta: f.meta()},
	})
	if err != nil {
		return err
	}
	return f.writeFrame(body, false)
}

func (f *streamFrames) failed(reason *jsonrpc.Error) error {
	body, err := marshalStreamFrame(streamNotification{
		JSONRPC: "2.0",
		Method:  eventsclient.MethodError,
		Params:  streamErrorParams{Error: reason, Meta: f.meta()},
	})
	if err != nil {
		return err
	}
	return f.writeFrame(body, false)
}

func (f *streamFrames) terminated(reason *jsonrpc.Error) error {
	body, err := marshalStreamFrame(streamNotification{
		JSONRPC: "2.0",
		Method:  eventsclient.MethodTerminated,
		Params:  streamErrorParams{Error: reason, Meta: f.meta()},
	})
	if err != nil {
		return err
	}
	return f.writeFrame(body, false)
}

func (f *streamFrames) end() error {
	body, err := marshalStreamFrame(streamResultFrame{
		JSONRPC: "2.0",
		ID:      f.id.Raw(),
		Result: streamResultBody{
			ResultType: eventsclient.ResultTypeComplete,
			Meta:       f.meta(),
		},
	})
	if err != nil {
		return err
	}
	return f.writeFrame(body, true)
}

func (f *streamFrames) commitResponse() {
	header := f.writer.Header()
	header.Set("Content-Type", "text/event-stream")
	header.Set("Cache-Control", "no-cache, no-transform")
	header.Set("X-Accel-Buffering", "no")
	f.writer.WriteHeader(nethttp.StatusOK)
}

func (f *streamFrames) writeFrame(body []byte, final bool) error {
	if err := f.beginWrite(); err != nil {
		return err
	}
	return f.writeBody(body, final)
}

func (f *streamFrames) writeBody(body []byte, final bool) error {
	sendErr := f.sender.Send("", body)
	if final {
		return sendErr
	}
	clearErr := f.finishWrite()
	if sendErr != nil {
		return sendErr
	}
	return clearErr
}

func (f *streamFrames) meta() streamFrameMeta {
	return streamFrameMeta{SubscriptionID: f.id.Raw()}
}

func marshalStreamFrame(value any) ([]byte, error) {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buffer.Bytes(), []byte("\n")), nil
}

type streamNotification struct {
	JSONRPC string `json:"jsonrpc"`
	Method  string `json:"method"`
	Params  any    `json:"params"`
}

type streamFrameMeta struct {
	SubscriptionID any `json:"io.modelcontextprotocol/subscriptionId"`
}

type streamActiveParams struct {
	Cursor      string          `json:"cursor"`
	Truncated   bool            `json:"truncated"`
	HeartbeatMs int64           `json:"heartbeatMs"`
	Meta        streamFrameMeta `json:"_meta"`
}

type streamEventParams struct {
	EventID   string          `json:"eventId"`
	Name      string          `json:"name"`
	Timestamp string          `json:"timestamp"`
	Data      json.RawMessage `json:"data"`
	Cursor    string          `json:"cursor"`
	Meta      streamFrameMeta `json:"_meta"`
}

type streamHeartbeatParams struct {
	Cursor string          `json:"cursor"`
	Meta   streamFrameMeta `json:"_meta"`
}

type streamErrorParams struct {
	Error *jsonrpc.Error  `json:"error"`
	Meta  streamFrameMeta `json:"_meta"`
}

type streamResultFrame struct {
	JSONRPC string           `json:"jsonrpc"`
	ID      any              `json:"id"`
	Result  streamResultBody `json:"result"`
}

type streamResultBody struct {
	ResultType string          `json:"resultType"`
	Meta       streamFrameMeta `json:"_meta"`
}
