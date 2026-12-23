// Package eventsclient is a client of the MCP events extension. It lists the
// event types a server offers and subscribes to one, reading the frames of its
// response stream.
package eventsclient

import (
	"encoding/json"
	"errors"
	"fmt"
	nethttp "net/http"
	"time"
)

const (
	// ProtocolVersion is the events extension's protocol revision.
	ProtocolVersion = "2026-07-28"
	// ExtensionID is the events extension's identifier.
	ExtensionID = "io.modelcontextprotocol/events"

	// MethodList is the JSON-RPC method that lists the server's event types.
	MethodList = "events/list"
	// MethodStream is the JSON-RPC method that opens an event subscription.
	MethodStream = "events/stream"
	// MethodActive is the notification method announcing a subscription's opening or a truncated gap.
	MethodActive = "notifications/events/active"
	// MethodEvent is the notification method delivering one event.
	MethodEvent = "notifications/events/event"
	// MethodHeartbeat is the notification method reporting a position the server has checked.
	MethodHeartbeat = "notifications/events/heartbeat"
	// MethodError is the notification method reporting a failed read the subscription recovers from.
	MethodError = "notifications/events/error"
	// MethodTerminated is the notification method ending a subscription.
	MethodTerminated = "notifications/events/terminated"

	// HeaderProtocolVersion is the request header carrying the protocol version.
	HeaderProtocolVersion = "Mcp-Protocol-Version"
	// HeaderMethod is the request header carrying the JSON-RPC method.
	HeaderMethod = "Mcp-Method"
	// HeaderName is the request header carrying the event name of events/stream.
	HeaderName = "Mcp-Name"

	// MetaProtocolVersion is the _meta key carrying the protocol version.
	MetaProtocolVersion = "io.modelcontextprotocol/protocolVersion"
	// MetaClientInfo is the _meta key carrying the client info.
	MetaClientInfo = "io.modelcontextprotocol/clientInfo"
	// MetaClientCapabilities is the _meta key carrying the client capabilities.
	MetaClientCapabilities = "io.modelcontextprotocol/clientCapabilities"
	// MetaSubscriptionID is the _meta key carrying the subscription's request id.
	MetaSubscriptionID = "io.modelcontextprotocol/subscriptionId"

	// ResultTypeComplete is the resultType of a complete result.
	ResultTypeComplete = "complete"
	// DeliveryPush is the push delivery mode.
	DeliveryPush = "push"

	// CodeHeaderMismatch is the JSON-RPC code for a missing, repeated or mismatched request header.
	CodeHeaderMismatch = -32020
	// CodeUnsupportedVersion is the JSON-RPC code for an unsupported protocol version.
	CodeUnsupportedVersion = -32022
	// CodeNotFound is the JSON-RPC code for an unknown event name or subscription.
	CodeNotFound = -32023
	// CodeForbidden is the JSON-RPC code for a subscription the caller may not have or keep.
	CodeForbidden = -32024
	// CodeInvalidParams is the JSON-RPC code for invalid parameters.
	CodeInvalidParams = -32602
	// CodeInternalError is the JSON-RPC code for an internal error.
	CodeInternalError = -32603
)

// Frame is one message of a subscription. Its concrete types are Active, Event,
// Heartbeat, StreamError, Terminated and Final.
type Frame interface {
	frame()
}

// Active reports the subscription's opening position or a truncated gap.
type Active struct {
	// Cursor is the position after which the subscription continues.
	Cursor string
	// Truncated reports that the server skipped events or cut a page.
	Truncated bool
	// Heartbeat is the heartbeat interval the server granted.
	Heartbeat time.Duration
}

// Event is one occurrence delivered by the subscription.
type Event struct {
	// ID identifies the occurrence within the subscription.
	ID string
	// Name is the event type's name.
	Name string
	// Cursor is the position after this event.
	Cursor string
	// Time is when the event occurred, in UTC.
	Time time.Time
	// Data is the event payload.
	Data json.RawMessage
}

// Heartbeat reports the position the server has checked up to.
type Heartbeat struct {
	// Cursor is the position the server has checked up to.
	Cursor string
}

// StreamError reports a failed read that the subscription recovers from.
type StreamError struct {
	// Code is the JSON-RPC error code.
	Code int
	// Message describes the failure.
	Message string
	// Data is the error's additional data, when present.
	Data json.RawMessage
}

// Terminated reports that the subscription has ended.
type Terminated struct {
	// Code is the JSON-RPC error code.
	Code int
	// Message describes why the subscription ended.
	Message string
	// Data is the error's additional data, when present.
	Data json.RawMessage
}

// Final is the stream's terminal result.
type Final struct {
	// ResultType is the result's type.
	ResultType string
}

// RPCError is a JSON-RPC error answer.
type RPCError struct {
	// Status is the HTTP status of the answer.
	Status int
	// Code is the JSON-RPC error code.
	Code int
	// Message is the JSON-RPC error message.
	Message string
	// Data is the error's additional data, when present.
	Data json.RawMessage
}

// Error returns the HTTP status, code and message of the error.
func (e *RPCError) Error() string {
	return fmt.Sprintf("eventsclient: JSON-RPC error %d at HTTP %d: %s", e.Code, e.Status, e.Message)
}

// HTTPError is an answer that is not a JSON-RPC message.
type HTTPError struct {
	// Status is the HTTP status of the answer.
	Status int
	// Header holds the answer's headers.
	Header nethttp.Header
	// Body holds up to the first 64 KiB of the answer's body.
	Body []byte
}

// Error returns the HTTP status of the error.
func (e *HTTPError) Error() string {
	if text := nethttp.StatusText(e.Status); text != "" {
		return fmt.Sprintf("eventsclient: HTTP %d %s", e.Status, text)
	}
	return fmt.Sprintf("eventsclient: HTTP %d", e.Status)
}

var (
	// ErrMalformed reports that an answer or frame does not follow the events
	// extension; the returned error wraps it.
	ErrMalformed = errors.New("eventsclient: the answer does not follow the events extension")
	// ErrClosed reports that the subscription is closed; the returned error
	// wraps it.
	ErrClosed = errors.New("eventsclient: the subscription is closed")
)

func (Active) frame()      {}
func (Event) frame()       {}
func (Heartbeat) frame()   {}
func (StreamError) frame() {}
func (Terminated) frame()  {}
func (Final) frame()       {}
