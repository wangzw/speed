// Package events lets a module offer events to MCP clients: the module declares
// each kind of event as a Type and registers a Source that reads the events
// from a position.
package events

import (
	"context"
	"encoding/json"
	"errors"
	"time"
)

// Type declares one kind of event. A module puts it in core.Module.Resources.
type Type struct {
	// Name is the event name on the wire, unique in the enabled set.
	Name string
	// Title and Description are what a client shows; Description is required.
	Title, Description string
	// Servers names the configured MCP servers that offer the type.
	Servers []string
	// Arguments and Payload are JSON Schemas of type object.
	Arguments, Payload json.RawMessage
	// Guard is the operationId of the read operation that decides whether a
	// caller may subscribe and stay subscribed. It gets only the arguments named
	// like its parameters; any other argument may only narrow what it allows.
	Guard string
}

// Registry takes the sources of the declared types. pkg/mcp delivers it.
type Registry interface {
	// Register attaches the source of the declared type name. It refuses a nil
	// source, a name registered before, and a call after Init.
	Register(name string, source Source) error
}

// Caller is who subscribes. A field is empty when the endpoint's chain
// established nothing for it.
type Caller struct {
	Account string // the account the request is taken to be from
	Tenant  string // the tenant the access token is bound to
}

// Source opens one subscription after its guard has let the caller in. Where
// events belong to an account or a tenant, it gives only those of the caller.
type Source interface {
	// Open starts a subscription. arguments is a JSON object that satisfies
	// Type.Arguments, {} when the client sent none.
	//
	// ctx descends from the events/stream request's context after the chain of
	// the endpoint the MCP server is mounted on, and carries every value that
	// chain and the entry module put there: the identity, the logger, the drain
	// signal, and values the host's middleware stored. It ends when the
	// subscription ends. The values are fixed when Open is called and are not
	// refreshed; what the guard endpoint's chain sets during a guard replay is
	// not among them. http.Draining (pkg/http) on ctx gives the drain signal.
	//
	// An error wraps ErrInvalidArguments or ErrEnded where they apply; any other
	// error is a temporary failure.
	Open(ctx context.Context, caller Caller, arguments json.RawMessage) (Stream, error)
}

// Stream reads the events of one subscription. Its methods are called from one
// goroutine at a time. The ctx of Latest and Read descends from the ctx Open
// received, carries the same values, and covers that call alone with a limit of
// its own; it may end before the subscription does. The values are fixed when
// the subscription opens and are not refreshed: what the guard endpoint's chain
// sets during a guard replay is not added to them.
//
// A cursor is a position in the stream that only the source interprets. One the
// source gives is valid UTF-8 of 1 to 4096 bytes and stays valid across a
// restart.
//
// An error of Latest or Read wraps ErrInvalidArguments or ErrEnded where they
// apply; any other is a temporary failure, after which the caller may call again
// on the same Stream.
type Stream interface {
	// Latest returns the position after every event that exists now. An event
	// Read does not give yet counts as later.
	Latest(ctx context.Context) (cursor string, err error)
	// Read returns the events after a position, oldest first, none older than
	// notBefore unless notBefore is zero. Reading a position again repeats the
	// order. An unknown or expired position is not an error: reading starts from
	// the first event still kept that is not older than notBefore, and the page
	// is Truncated. A position that lies ahead of the source and would hide
	// events still to come, as after its store was restored from a backup, counts
	// as unknown. The page is also Truncated when notBefore makes reading pass
	// over events it would have returned. A position whose later events are all
	// still there is not expired.
	Read(ctx context.Context, after string, notBefore time.Time) (Page, error)
	// Changed returns a channel closed when Read may have something new to give
	// or the source has ended. The caller takes it before Read, so an event that
	// comes between Read and the wait is not missed, and it also reads from time
	// to time without the signal, so a lost one only delays.
	Changed() <-chan struct{}
	// Close releases the subscription. It is called once.
	Close()
}

// Rechecker is an optional interface a Stream may implement to ask for a guard
// run at once. Recheck is called with Changed, before Read; closing the channel
// it returns asks for a guard run, while nil asks for nothing, and the guard
// still decides whether the subscription continues. A source hands out a fresh
// channel after closing one, since an already-closed channel asks for a run
// after every Read; a closed channel must be handed out once before it is
// replaced, or the second request is lost.
type Rechecker interface {
	Recheck() <-chan struct{}
}

// Page is one answer of Read.
type Page struct {
	Events []Event
	// Cursor is the position the source has checked up to. It advances past
	// events the arguments filter out, never past one Read does not give yet. It
	// differs from the position given when Truncated or More is set.
	Cursor string
	// Truncated reports that events after the position were lost or skipped. Such
	// a page has no Events: Cursor is where reading starts again, and the caller
	// reads on from it at once.
	Truncated bool
	// More reports that the source has not been read to its end: the caller
	// reads again at once instead of waiting for Changed. An event Read does not
	// give yet does not set it.
	More bool
}

// Event is one occurrence.
type Event struct {
	// ID identifies the event: it is the same each time the event is sent, and no
	// other event of the type has it. Clients drop an ID they have seen.
	ID string
	// Cursor is the position after this event.
	Cursor  string
	Time    time.Time // when the event occurred
	Payload any       // marshals to a JSON object matching Type.Payload
}

// WriteReporter is an optional interface that a Stream may implement to hear
// which events of a page were written. Written is called once for a page with the
// events whose notifications/events/event frame was handed to the connection
// and flushed, in the order written and as Read gave them; events skipped for
// a missing ID or time, a payload that is not a JSON object or a size above
// mcp.max-event-bytes are left out. A page with no written event, including a
// Truncated page, causes no call. When the page stops early, the events written
// so far are reported once, before Close. Written is not called concurrently
// with another Stream method; the next Read and Close both wait for it to
// return. Its context carries the subscription's values, is not cancelled when
// the subscription ends, and ends at the 30-second call limit and, once the
// endpoint drains, no later than 5 seconds after the drain signal. A panic in
// Written is logged and changes nothing else. Written means handed to the
// connection and flushed, not received: a client may lose the event, and after
// it subscribes again from an earlier cursor the same event may be written and
// reported once more.
type WriteReporter interface {
	Written(ctx context.Context, written []Event)
}

var (
	// ErrEnded reports that the source has ended and no event is left to read.
	// Read returns it only when none follows the position, and Open, which gets
	// no position, only when the source keeps none for the subscription. Ended
	// returns an error wrapping it with the reason the source ended.
	ErrEnded = errors.New("events: the source has ended")
	// ErrInvalidArguments refuses arguments the schema admits but the source does not.
	ErrInvalidArguments = errors.New("events: the subscription's arguments are invalid")
)

// Ended returns an error wrapping ErrEnded with the source's reason for ending.
// The reason is sent to the subscriber as written unless it is empty or
// "about:blank"; a reason longer than 256 bytes, not valid UTF-8 or holding a
// control character is left out as well. Give a short code from a vocabulary
// the host documents, never an error text or another account's data.
func Ended(reason string) error {
	return endedError{reason: reason}
}

type endedError struct {
	reason string
}

func (e endedError) Error() string {
	if e.reason == "" {
		return ErrEnded.Error()
	}
	return ErrEnded.Error() + ": " + e.reason
}

func (e endedError) Unwrap() error {
	return ErrEnded
}

// EndReason returns the reason given to Ended.
func (e endedError) EndReason() string {
	return e.reason
}
