package eventsclient

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Subscription is one open events/stream call. Next may be called from one
// goroutine at a time; Close may be called from any goroutine.
type Subscription struct {
	ctx    context.Context
	cancel context.CancelFunc
	body   io.ReadCloser
	reader *bufio.Reader
	id     string

	closed      atomic.Bool
	releaseOnce sync.Once

	terminal error
}

type wireFrameMeta map[string]json.RawMessage

// Next returns the next frame of the stream. It returns io.EOF after Final, an
// error wrapping ErrClosed after Close before the subscription ends, an error
// wrapping ctx.Err() when the Stream context ends, an error wrapping
// io.ErrUnexpectedEOF when the stream ends before Final, and an error wrapping
// ErrMalformed for a frame that does not follow the extension. After an error
// is returned, every later call returns it. Next must not be called
// concurrently.
func (s *Subscription) Next() (Frame, error) {
	if s.terminal != nil {
		return nil, s.terminal
	}
	if s.closed.Load() {
		return nil, s.fail(s.closedError())
	}
	if contextErr := s.contextError(); contextErr != nil {
		return nil, s.fail(contextErr)
	}
	raw, err := s.readEvent()
	if err != nil {
		return nil, s.fail(s.readError(err))
	}
	if s.closed.Load() {
		return nil, s.fail(s.closedError())
	}
	if contextErr := s.contextError(); contextErr != nil {
		return nil, s.fail(contextErr)
	}
	frame, final, err := decodeFrame(raw, s.id)
	if err != nil {
		return nil, s.fail(err)
	}
	if s.closed.Load() {
		return nil, s.fail(s.closedError())
	}
	if contextErr := s.contextError(); contextErr != nil {
		return nil, s.fail(contextErr)
	}
	if final {
		s.terminate(io.EOF)
	}
	return frame, nil
}

// Close ends the subscription and releases its response body and derived
// context. If the subscription has not ended, a blocked or later Next returns an
// error wrapping ErrClosed; after Next has returned a Final frame or a terminal
// error, Close does not change what Next returns. Call Close, or end the Stream
// context, when stopping before a Final frame or a terminal error; Next
// releases the response itself when it returns either. Close may be called from
// any goroutine and more than once; it returns nil.
func (s *Subscription) Close() error {
	s.closed.Store(true)
	s.release()
	return nil
}

func (s *Subscription) release() {
	s.releaseOnce.Do(func() {
		s.cancel()
		_ = s.body.Close()
	})
}

func (s *Subscription) terminate(err error) {
	s.terminal = err
	s.release()
}

func (s *Subscription) fail(err error) error {
	s.terminate(err)
	return err
}

func (s *Subscription) closedError() error {
	return fmt.Errorf("reading the next frame: %w", ErrClosed)
}

func (s *Subscription) contextError() error {
	if err := s.ctx.Err(); err != nil {
		return fmt.Errorf("the stream context ended: %w", err)
	}
	return nil
}

func (s *Subscription) readError(err error) error {
	if s.closed.Load() {
		return s.closedError()
	}
	if ctxErr := s.ctx.Err(); ctxErr != nil {
		return fmt.Errorf("the stream context ended: %w", ctxErr)
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return fmt.Errorf("the stream ended before the final result: %w", io.ErrUnexpectedEOF)
	}
	return fmt.Errorf("reading the event stream: %w", err)
}

func (s *Subscription) readEvent() ([]byte, error) {
	var data []byte
	hasData := false
	for {
		line, err := readSSELine(s.reader)
		if err != nil {
			return nil, err
		}
		if line == "" {
			if hasData {
				return data, nil
			}
			continue
		}
		if strings.HasPrefix(line, ":") {
			continue
		}
		field, value, _ := strings.Cut(line, ":")
		value = strings.TrimPrefix(value, " ")
		if field != "data" {
			continue
		}
		if hasData {
			data = append(data, '\n')
		}
		data = append(data, value...)
		hasData = true
	}
}

func readSSELine(reader *bufio.Reader) (string, error) {
	var line strings.Builder
	for {
		c, err := reader.ReadByte()
		if err != nil {
			return "", err
		}
		switch c {
		case '\n':
			return line.String(), nil
		case '\r':
			next, nextErr := reader.ReadByte()
			if nextErr == nil {
				if next != '\n' {
					if unreadErr := reader.UnreadByte(); unreadErr != nil {
						return "", unreadErr
					}
				}
				return line.String(), nil
			}
			if nextErr == io.EOF {
				return line.String(), nil
			}
			return "", nextErr
		default:
			line.WriteByte(c)
		}
	}
}

func decodeFrame(raw []byte, subscriptionID string) (Frame, bool, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, false, malformed("the frame is not a JSON object")
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &fields); err != nil {
		return nil, false, malformed(fmt.Sprintf("decoding the frame: %v", err))
	}
	versionRaw, ok := fields["jsonrpc"]
	if !ok {
		return nil, false, malformed("the frame carries no jsonrpc version")
	}
	if version, ok := decodeString(versionRaw); !ok || version != "2.0" {
		return nil, false, malformed("the frame's jsonrpc version is not 2.0")
	}
	methodRaw, hasMethod := fields["method"]
	if hasMethod {
		if _, hasID := fields["id"]; hasID {
			return nil, false, malformed("the notification carries an id")
		}
		if _, hasError := fields["error"]; hasError {
			return nil, false, malformed("the notification carries an error member")
		}
		if _, hasResult := fields["result"]; hasResult {
			return nil, false, malformed("the notification carries a result member")
		}
		method, ok := decodeString(methodRaw)
		if !ok {
			return nil, false, malformed("the notification's method is not a string")
		}
		paramsRaw, ok := fields["params"]
		if !ok {
			return nil, false, malformed("the notification carries no params")
		}
		return decodeNotification(method, paramsRaw, subscriptionID)
	}
	idRaw, hasID := fields["id"]
	if !hasID {
		return nil, false, malformed("the frame carries neither a method nor an id")
	}
	if err := checkResponseID(idRaw, subscriptionID); err != nil {
		return nil, false, err
	}
	if _, hasError := fields["error"]; hasError {
		return nil, false, malformed("the final result carries an error member")
	}
	resultRaw, hasResult := fields["result"]
	if !hasResult {
		return nil, false, malformed("the final result carries no result")
	}
	frame, err := decodeFinalResult(resultRaw, subscriptionID)
	if err != nil {
		return nil, false, err
	}
	return frame, true, nil
}

func decodeNotification(method string, paramsRaw json.RawMessage, subscriptionID string) (Frame, bool, error) {
	trimmed := bytes.TrimSpace(paramsRaw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, false, malformed("the notification's params is not an object")
	}
	switch method {
	case MethodActive:
		var params struct {
			Cursor      string        `json:"cursor"`
			Truncated   bool          `json:"truncated"`
			HeartbeatMs int64         `json:"heartbeatMs"`
			Meta        wireFrameMeta `json:"_meta"`
		}
		if err := json.Unmarshal(trimmed, &params); err != nil {
			return nil, false, malformed(fmt.Sprintf("decoding %s: %v", method, err))
		}
		if err := checkFrameMeta(params.Meta, subscriptionID); err != nil {
			return nil, false, err
		}
		return Active{
			Cursor:    params.Cursor,
			Truncated: params.Truncated,
			Heartbeat: time.Duration(params.HeartbeatMs) * time.Millisecond,
		}, false, nil
	case MethodEvent:
		var params struct {
			EventID   string          `json:"eventId"`
			Name      string          `json:"name"`
			Timestamp string          `json:"timestamp"`
			Data      json.RawMessage `json:"data"`
			Cursor    string          `json:"cursor"`
			Meta      wireFrameMeta   `json:"_meta"`
		}
		if err := json.Unmarshal(trimmed, &params); err != nil {
			return nil, false, malformed(fmt.Sprintf("decoding %s: %v", method, err))
		}
		if err := checkFrameMeta(params.Meta, subscriptionID); err != nil {
			return nil, false, err
		}
		timestamp, err := time.Parse(time.RFC3339Nano, params.Timestamp)
		if err != nil {
			return nil, false, malformed(fmt.Sprintf("decoding the event timestamp %q: %v", params.Timestamp, err))
		}
		return Event{
			ID:     params.EventID,
			Name:   params.Name,
			Cursor: params.Cursor,
			Time:   timestamp.UTC(),
			Data:   cloneRaw(params.Data),
		}, false, nil
	case MethodHeartbeat:
		var params struct {
			Cursor string        `json:"cursor"`
			Meta   wireFrameMeta `json:"_meta"`
		}
		if err := json.Unmarshal(trimmed, &params); err != nil {
			return nil, false, malformed(fmt.Sprintf("decoding %s: %v", method, err))
		}
		if err := checkFrameMeta(params.Meta, subscriptionID); err != nil {
			return nil, false, err
		}
		return Heartbeat{Cursor: params.Cursor}, false, nil
	case MethodError:
		code, message, data, err := decodeStreamError(trimmed, subscriptionID)
		if err != nil {
			return nil, false, err
		}
		return StreamError{Code: code, Message: message, Data: data}, false, nil
	case MethodTerminated:
		code, message, data, err := decodeStreamError(trimmed, subscriptionID)
		if err != nil {
			return nil, false, err
		}
		return Terminated{Code: code, Message: message, Data: data}, false, nil
	default:
		return nil, false, malformed(fmt.Sprintf("the notification method %q is not part of the events extension", method))
	}
}

func decodeStreamError(params json.RawMessage, subscriptionID string) (int, string, json.RawMessage, error) {
	var wire struct {
		Error json.RawMessage `json:"error"`
		Meta  wireFrameMeta   `json:"_meta"`
	}
	if err := json.Unmarshal(params, &wire); err != nil {
		return 0, "", nil, malformed(fmt.Sprintf("decoding the error notification: %v", err))
	}
	if err := checkFrameMeta(wire.Meta, subscriptionID); err != nil {
		return 0, "", nil, err
	}
	if len(bytes.TrimSpace(wire.Error)) == 0 {
		return 0, "", nil, malformed("the error notification carries no error object")
	}
	return decodeRPCErrorFields(wire.Error)
}

func decodeFinalResult(raw json.RawMessage, subscriptionID string) (Frame, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, malformed("the final result is not an object")
	}
	var wire struct {
		ResultType string        `json:"resultType"`
		Meta       wireFrameMeta `json:"_meta"`
	}
	if err := json.Unmarshal(trimmed, &wire); err != nil {
		return nil, malformed(fmt.Sprintf("decoding the final result: %v", err))
	}
	if err := checkFrameMeta(wire.Meta, subscriptionID); err != nil {
		return nil, err
	}
	return Final{ResultType: wire.ResultType}, nil
}

func checkFrameMeta(meta wireFrameMeta, want string) error {
	raw, ok := meta[MetaSubscriptionID]
	if !ok {
		return malformed("the frame carries no subscription id")
	}
	id, ok := decodeString(raw)
	if !ok || id != want {
		return malformed("the frame's subscription id does not match the request")
	}
	return nil
}
