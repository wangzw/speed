package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	nethttp "net/http"
	"strings"
	"unicode/utf8"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"

	speedhttp "github.com/vislake/speed/pkg/http"
)

// pushProtocolVersion is the oldest protocol version a push tool call accepts.
const pushProtocolVersion = "2026-07-28"

// sseMetaKey carries the SSE event name and identifier in a progress
// notification's _meta.
const sseMetaKey = "io.speed/sse"

// baseMediaType returns the lower-case base type of a media type, so parameters
// and case do not take part in a comparison.
func baseMediaType(value string) string {
	if parsed, _, err := mime.ParseMediaType(value); err == nil {
		return strings.ToLower(parsed)
	}
	return strings.ToLower(strings.TrimSpace(value))
}

// pushCallRefusal reports why a push tool call may not start, or "" when it
// may. A token is valid when it is a string or a JSON number.
func pushCallRefusal(protocolVersion string, token any) string {
	if protocolVersion < pushProtocolVersion {
		return fmt.Sprintf("this is a push tool call, and it requires protocol version %s or "+
			"later; the request negotiated %q", pushProtocolVersion, protocolVersion)
	}
	if !isProgressToken(token) {
		return "this is a push tool call, and it requires a progress token in params._meta, " +
			"as a string or a number"
	}
	return ""
}

func isProgressToken(token any) bool {
	switch token.(type) {
	case string, json.Number,
		float32, float64,
		int, int8, int16, int32, int64,
		uint, uint8, uint16, uint32, uint64:
		return true
	}
	return false
}

// streamCall dispatches a push tool call into a stream recorder and forwards
// every complete target SSE event as a progress notification on this call's
// answer stream.
func (t *tool) streamCall(c call, replay *nethttp.Request, cancelReplay context.CancelFunc,
	dispatcher speedhttp.Dispatcher, resolvedLimits limits,
) *mcpsdk.CallToolResult {
	progress := 0.0
	recorder := newStreamRecorder(resolvedLimits.eventBytes, resolvedLimits.resultBytes,
		func(event sseEvent) error {
			progress++
			meta := map[string]any{"event": event.Event}
			if event.ID != "" {
				meta["id"] = event.ID
			}
			return c.session.NotifyProgress(c.ctx, &mcpsdk.ProgressNotificationParams{
				ProgressToken: c.progressToken,
				Progress:      progress,
				Message:       event.Data,
				Meta:          mcpsdk.Meta{sseMetaKey: meta},
			})
		}, cancelReplay)
	panicked, dispatchErr := t.dispatchPush(c, replay, dispatcher, recorder)
	if callEnded(c) {
		return &mcpsdk.CallToolResult{}
	}
	if panicked != nil {
		if !isAbortPanic(panicked) {
			panic(panicked)
		}
		// When the recorder's own write failed, the target SSE route aborted
		// because the write reported that failure; the recorder's recorded cause
		// is the answer, not an abnormal end of the target stream.
		if recorder.writeErr != nil {
			recorder.finish()
			return recorder.result()
		}
		if recorder.wrote {
			return errorResult("the event stream ended abnormally before it finished")
		}
		return errorResult("the event stream ended abnormally before it started")
	}
	if dispatchErr != nil {
		return dispatchRefusalResult(dispatchErr)
	}
	recorder.finish()
	return recorder.result()
}

func isAbortPanic(panicked any) bool {
	err, isErr := panicked.(error)
	return isErr && errors.Is(err, nethttp.ErrAbortHandler)
}

// dispatchPush runs the replay, returning the panic the endpoint's recovery
// layer lets past, ErrAbortHandler. A panic the recovery layer did not recover
// propagates to this module's caller.
func (t *tool) dispatchPush(c call, replay *nethttp.Request, dispatcher speedhttp.Dispatcher,
	recorder *streamRecorder,
) (panicked any, err error) {
	defer func() {
		recovered := recover()
		if recovered == nil {
			return
		}
		if !isAbortPanic(recovered) {
			panic(recovered)
		}
		panicked = recovered
	}()
	err = dispatcher.Dispatch(c.request.Context(), t.target.endpoint, recorder, replay)
	return panicked, err
}

// callEnded reports whether the client closed the MCP request or the MCP
// endpoint began draining. Such a call is not an error.
func callEnded(c call) bool {
	if c.ctx != nil && c.ctx.Err() != nil {
		return true
	}
	if c.request == nil {
		return false
	}
	if c.request.Context().Err() != nil {
		return true
	}
	if draining := speedhttp.Draining(c.request.Context()); draining != nil {
		select {
		case <-draining:
			return true
		default:
		}
	}
	return false
}

// sseEvent is one complete SSE event: its name (message when the stream names
// none), its optional identifier, and its data lines joined by newlines.
type sseEvent struct {
	Event string
	ID    string
	Data  string
}

var (
	errInvalidUTF8 = errors.New("the replay response carries an SSE frame that is not " +
		"valid UTF-8")
	errUnfinishedEvent = errors.New("the replay response ends in the middle of an SSE event")
)

var utf8BOM = []byte{0xEF, 0xBB, 0xBF}

// sseParser reads an event stream incrementally. It recognizes CRLF, LF and CR
// line endings, an opening BOM, comments, and the data, event, id and retry
// fields; it dispatches on a blank line and forwards only events with data.
// Every byte from the last dispatch counts toward the event cap.
//
// A CR at the end of a line leaves the line's completion pending: a following
// LF belongs to the same line ending and still counts toward the cap before the
// line dispatches, while a CR followed by anything else ends the line on its
// own. finish completes a pending CR at the end of the stream.
type sseParser struct {
	limit      int64
	event      string
	id         string
	data       []byte
	hasData    bool
	n          int64
	line       []byte
	cr         bool
	bom        []byte
	bomChecked bool
}

func newSSEParser(limit int64) sseParser {
	return sseParser{limit: limit}
}

func (p *sseParser) feed(chunk []byte, emit func(sseEvent) error) error {
	if !p.bomChecked {
		chunk = p.stripBOM(chunk)
		if !p.bomChecked {
			return nil
		}
	}
	for len(chunk) > 0 {
		b := chunk[0]
		if p.cr {
			p.cr = false
			if b == '\n' {
				chunk = chunk[1:]
				p.n++
				if p.n > p.limit {
					return p.tooLarge()
				}
				blank, err := p.lineDone(emit)
				if err != nil {
					return err
				}
				if blank {
					p.n = 0
				}
				continue
			}
			blank, err := p.lineDone(emit)
			if err != nil {
				return err
			}
			if blank {
				p.n = 0
			}
		}
		chunk = chunk[1:]
		p.n++
		if p.n > p.limit {
			return p.tooLarge()
		}
		switch b {
		case '\r':
			p.cr = true
		case '\n':
			blank, err := p.lineDone(emit)
			if err != nil {
				return err
			}
			if blank {
				p.n = 0
			}
		default:
			p.line = append(p.line, b)
		}
	}
	return nil
}

// stripBOM consumes an opening UTF-8 BOM across chunk boundaries and returns
// the bytes that are not part of it. The BOM does not count toward the event
// cap or become part of a line.
func (p *sseParser) stripBOM(chunk []byte) []byte {
	for len(chunk) > 0 {
		p.bom = append(p.bom, chunk[0])
		chunk = chunk[1:]
		if !bytes.HasPrefix(utf8BOM, p.bom) {
			p.bomChecked = true
			leftover := p.bom
			p.bom = nil
			return append(leftover, chunk...)
		}
		if len(p.bom) == len(utf8BOM) {
			p.bomChecked = true
			p.bom = nil
			return chunk
		}
	}
	return nil
}

// lineDone processes one completed line and reports whether it was the blank
// line that dispatches an event.
func (p *sseParser) lineDone(emit func(sseEvent) error) (bool, error) {
	if len(p.line) == 0 {
		event, present, err := p.dispatch()
		p.resetEvent()
		if err != nil {
			return true, err
		}
		if present {
			return true, emit(event)
		}
		return true, nil
	}
	if !utf8.Valid(p.line) {
		return false, errInvalidUTF8
	}
	p.field(string(p.line))
	p.line = p.line[:0]
	return false, nil
}

func (p *sseParser) dispatch() (sseEvent, bool, error) {
	if !p.hasData {
		return sseEvent{}, false, nil
	}
	name := p.event
	if name == "" {
		name = "message"
	}
	return sseEvent{Event: name, ID: p.id, Data: string(p.data)}, true, nil
}

func (p *sseParser) field(line string) {
	if strings.HasPrefix(line, ":") {
		return
	}
	name, value, found := strings.Cut(line, ":")
	if !found {
		value = ""
	}
	value = strings.TrimPrefix(value, " ")
	switch name {
	case "data":
		if p.hasData {
			p.data = append(p.data, '\n')
		}
		p.data = append(p.data, value...)
		p.hasData = true
	case "event":
		p.event = value
	case "id":
		p.id = value
	}
}

func (p *sseParser) resetEvent() {
	p.event = ""
	p.id = ""
	p.data = nil
	p.hasData = false
	p.line = p.line[:0]
}

func (p *sseParser) tooLarge() error {
	return fmt.Errorf("an SSE event in the replay response exceeds the max-event-bytes limit "+
		"of %d bytes", p.limit)
}

// finish completes a pending CR line ending and checks that the stream ended
// at an event boundary.
func (p *sseParser) finish(emit func(sseEvent) error) error {
	if !p.bomChecked {
		if len(p.bom) == 0 {
			return nil
		}
		return errUnfinishedEvent
	}
	if p.cr {
		p.cr = false
		blank, err := p.lineDone(emit)
		if err != nil {
			return err
		}
		if blank {
			p.n = 0
		}
	}
	if p.n > 0 || len(p.line) > 0 || p.hasData {
		return errUnfinishedEvent
	}
	return nil
}

// streamRecorder is the nethttp.ResponseWriter a push replay writes into. It
// implements nethttp.Flusher so the target SSE route can flush. A 2xx answer
// whose base media type is text/event-stream streams, another 2xx answer is
// consumed without a cap so the result names its media type, and every other
// answer is buffered up to the result cap.
type streamRecorder struct {
	limitResult int64
	parser      sseParser
	emit        func(sseEvent) error
	cancel      context.CancelFunc
	header      nethttp.Header
	body        bytes.Buffer
	status      int
	contentType string
	wrote       bool
	streaming   bool
	aborted     bool
	overLimit   bool
	frameErr    error
	emitErr     error
	writeErr    error
}

func newStreamRecorder(limitEvent, limitResult int64, emit func(sseEvent) error,
	cancel context.CancelFunc,
) *streamRecorder {
	return &streamRecorder{
		limitResult: limitResult,
		parser:      newSSEParser(limitEvent),
		emit:        emit,
		cancel:      cancel,
		header:      make(nethttp.Header),
	}
}

func (w *streamRecorder) Header() nethttp.Header { return w.header }

func (w *streamRecorder) WriteHeader(status int) {
	if w.wrote {
		return
	}
	w.wrote = true
	w.status = status
	w.contentType = baseMediaType(w.header.Get("Content-Type"))
	w.streaming = status >= 200 && status <= 299 && w.contentType == "text/event-stream"
}

func (w *streamRecorder) Write(p []byte) (int, error) {
	if !w.wrote {
		w.WriteHeader(nethttp.StatusOK)
	}
	if w.streaming {
		switch {
		case w.frameErr != nil:
			return 0, w.frameErr
		case w.emitErr != nil:
			return 0, w.emitErr
		}
		if err := w.parser.feed(p, w.emitEvent); err != nil {
			if w.emitErr == nil {
				w.frameErr = err
				w.writeErr = err
			}
			w.cancel()
			return 0, err
		}
		return len(p), nil
	}
	if w.status >= 200 && w.status <= 299 {
		// A 2xx answer that is not SSE becomes a media-type error result, and its
		// body is neither kept nor charged against the result cap.
		return len(p), nil
	}
	remaining := w.limitResult - int64(w.body.Len())
	if remaining <= 0 {
		w.overLimit = true
		return 0, errResultTooLarge
	}
	if int64(len(p)) > remaining {
		w.overLimit = true
		n, _ := w.body.Write(p[:remaining])
		return n, errResultTooLarge
	}
	return w.body.Write(p)
}

func (w *streamRecorder) emitEvent(event sseEvent) error {
	if err := w.emit(event); err != nil {
		w.emitErr = err
		w.writeErr = err
		w.cancel()
		return err
	}
	return nil
}

// HandlerAborted reports that the target handler panicked after its answer had
// started and the endpoint's recovery layer silently ended the answer. The
// stream recorder then yields the empty success result a normal stream end
// gives, instead of mistaking a partial event for a truncated stream.
func (w *streamRecorder) HandlerAborted() { w.aborted = true }

// Flush reports that the target SSE route has flushed. The progress
// notifications are written synchronously as each event is parsed, so there is
// nothing left to flush here.
func (w *streamRecorder) Flush() {}

// finish checks the stream ended at an event boundary.
func (w *streamRecorder) finish() {
	if !w.streaming || w.frameErr != nil || w.emitErr != nil || w.aborted {
		return
	}
	if err := w.parser.finish(w.emitEvent); err != nil && w.emitErr == nil {
		w.frameErr = err
	}
}

// result turns the recorded answer into a push tool result.
func (w *streamRecorder) result() *mcpsdk.CallToolResult {
	switch {
	case w.frameErr != nil:
		return errorResult(w.frameErr.Error())
	case w.emitErr != nil:
		// The client's stream could not take a notification, so the call ended
		// and its result has nowhere to go.
		return &mcpsdk.CallToolResult{}
	case w.aborted:
		return &mcpsdk.CallToolResult{}
	case w.status >= 200 && w.status <= 299:
		if w.streaming {
			return &mcpsdk.CallToolResult{}
		}
		if w.contentType == "" {
			return errorResult("the replay answered without a content type, not with " +
				"text/event-stream")
		}
		return errorResult(fmt.Sprintf(
			"the replay answered with the media type %q, not text/event-stream", w.contentType))
	case w.overLimit:
		return errorResult(fmt.Sprintf(
			"the response body exceeds the result limit of %d bytes", w.limitResult))
	}
	body := w.body.Bytes()
	if len(body) == 0 {
		return errorResult(fmt.Sprintf("%d %s", w.status, nethttp.StatusText(w.status)))
	}
	return errorResult(string(body))
}
