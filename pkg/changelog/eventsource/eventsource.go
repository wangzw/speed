// Package eventsource builds an MCP event source, an events.Source of
// pkg/mcp/events, over one stream of the change log. A module whose events are
// change-log entries gives a Match function that decides which entries each
// subscription sees and what event each becomes; the package implements the
// source contract's cursor, truncation, time-floor and wake rules.
package eventsource

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/changelog"
	"github.com/vislake/speed/pkg/mcp/events"
)

const (
	defaultPageSize = 100
	maxPageSize     = 1000
	maxLogReads     = 10
)

// Options configures a source over one stream of the change log.
type Options struct {
	// Log is the change log the source reads. New refuses a nil Log.
	Log changelog.Log
	// DB is the database the change log lives on; each log call runs in a
	// read-only transaction on it. New refuses a nil DB.
	DB *gorm.DB
	// Stream is the name of the log stream the source reads. New refuses an
	// empty Stream.
	Stream string
	// Open is called once per subscription opened from the source, with the
	// ctx, caller and arguments of that Source.Open call, and returns the
	// subscription's Match and the hooks it wants, if any. ctx ends when the
	// subscription ends (events.Source) and may carry work tied to the
	// subscription; what Open builds for the subscription is released in the
	// Subscription's Close. Source.Open wraps Open's error with %w, so
	// events.ErrInvalidArguments and events.ErrEnded stay recognisable; when
	// Open returns a nil error and a Subscription whose Match is nil,
	// Source.Open refuses with a plain error.
	Open func(ctx context.Context, caller events.Caller, arguments json.RawMessage) (Subscription, error)
	// PageSize is the number of entries asked of Log.Read per call; 0 means
	// 100. New refuses a PageSize below 0 or above 1000.
	PageSize int
}

// Subscription is what Options.Open returns for one subscription: the Match
// that filters it and the hooks that subscription alone uses, usually closures
// over what Open built for it. The stream Source.Open returns implements
// events.Rechecker only when Recheck is set and events.WriteReporter only when
// Written is set, so the subscriptions of one source may differ. The hooks of
// one subscription are called one at a time, as the stream's methods are;
// those of different subscriptions may run at once.
type Subscription struct {
	// Match filters the subscription's entries. Source.Open refuses a nil
	// Match.
	Match Match
	// Recheck, when set, is called by each call of the stream's Recheck, and
	// its channel is returned as it is, so the channel rules are
	// events.Rechecker's: it is called before each Read, so a slow Recheck
	// delays the subscription's next Read.
	Recheck func() <-chan struct{}
	// Written, when set, is called by each call of the stream's Written with
	// the ctx and events that call was given, so the call rules are
	// events.WriteReporter's: the subscription's next Read and Close wait for
	// it to return. It may be called after the ctx Open received has ended,
	// with the events of the page the subscription was writing when it ended.
	Written func(ctx context.Context, written []events.Event)
	// Close, when set, is called by the stream's Close, which is called once
	// (events.Stream) and after every Written call has returned
	// (events.WriteReporter). It is where what Open built for the subscription
	// is released. Source.Open returns no stream for a subscription it
	// refuses, so that subscription's Close is never called.
	Close func()
}

// Match decides whether the subscription sees e and what event it becomes. It
// is the only filter: a source filters by tenant and recipient here itself. It
// runs after the log transaction that read e has ended, under the call's
// context.
type Match func(ctx context.Context, e changelog.Entry) (Item, bool, error)

// Item is the event an entry becomes.
type Item struct {
	ID      string // empty takes the entry's decimal position
	Payload any
}

// New returns an events.Source over one stream of the change log. It refuses
// a nil Log, DB or Open, an empty Stream, and a PageSize below 0 or above
// 1000; each refusal is a plain error.
//
// Source.Open calls Options.Open once per subscription, wraps its error with
// %w, keeping events.ErrInvalidArguments and events.ErrEnded recognisable,
// and refuses a Subscription with a nil Match returned with a nil error. Every
// log call runs in a read-only transaction of its own on DB under the call's
// context, and Match runs only after that transaction has ended. Errors from
// Log or Match returned by Stream.Read or Stream.Latest are temporary
// failures: none matches events.ErrEnded or events.ErrInvalidArguments.
//
// A stream Source.Open returns implements events.Rechecker only when the
// Subscription Options.Open returned for it has Recheck set, and
// events.WriteReporter only when it has Written set; with neither, it
// implements neither.
func New(o Options) (events.Source, error) {
	switch {
	case o.Log == nil:
		return nil, errors.New("eventsource: Options.Log is nil")
	case o.DB == nil:
		return nil, errors.New("eventsource: Options.DB is nil")
	case o.Stream == "":
		return nil, errors.New("eventsource: Options.Stream is empty")
	case o.Open == nil:
		return nil, errors.New("eventsource: Options.Open is nil")
	case o.PageSize < 0 || o.PageSize > maxPageSize:
		return nil, fmt.Errorf("eventsource: Options.PageSize %d is outside 0 to %d", o.PageSize, maxPageSize)
	}
	if o.PageSize == 0 {
		o.PageSize = defaultPageSize
	}
	return &source{options: o}, nil
}

type source struct {
	options Options
}

var (
	_ events.Source = (*source)(nil)
	_ events.Stream = (*stream)(nil)
)

func (s *source) Open(ctx context.Context, caller events.Caller, arguments json.RawMessage) (events.Stream, error) {
	subscription, err := s.options.Open(ctx, caller, arguments)
	if err != nil {
		return nil, fmt.Errorf("eventsource: opening the subscription: %w", err)
	}
	if subscription.Match == nil {
		return nil, errors.New("eventsource: Open returned a nil Match")
	}
	base := &stream{
		source:  s,
		match:   subscription.Match,
		onClose: subscription.Close,
	}
	switch {
	case subscription.Recheck != nil && subscription.Written != nil:
		return &recheckWrittenStream{
			stream:  base,
			recheck: subscription.Recheck,
			written: subscription.Written,
		}, nil
	case subscription.Recheck != nil:
		return &recheckStream{stream: base, recheck: subscription.Recheck}, nil
	case subscription.Written != nil:
		return &writtenStream{stream: base, written: subscription.Written}, nil
	default:
		return base, nil
	}
}

type stream struct {
	source  *source
	match   Match
	onClose func()
}

type recheckStream struct {
	*stream
	recheck func() <-chan struct{}
}

func (st *recheckStream) Recheck() <-chan struct{} {
	return st.recheck()
}

type writtenStream struct {
	*stream
	written func(context.Context, []events.Event)
}

func (st *writtenStream) Written(ctx context.Context, written []events.Event) {
	st.written(ctx, written)
}

type recheckWrittenStream struct {
	*stream
	recheck func() <-chan struct{}
	written func(context.Context, []events.Event)
}

func (st *recheckWrittenStream) Recheck() <-chan struct{} {
	return st.recheck()
}

func (st *recheckWrittenStream) Written(ctx context.Context, written []events.Event) {
	st.written(ctx, written)
}

func (st *stream) Latest(ctx context.Context) (string, error) {
	latest, err := st.latestPosition(ctx)
	if err != nil {
		return "", err
	}
	return strconv.FormatInt(latest, 10), nil
}

func (st *stream) latestPosition(ctx context.Context) (int64, error) {
	var latest int64
	err := st.inReadOnlyTransaction(ctx, func(tx *gorm.DB) error {
		var callErr error
		latest, callErr = st.source.options.Log.Latest(tx, st.source.options.Stream)
		return callErr
	})
	if err != nil {
		return 0, temporaryError("reading the latest position", err)
	}
	return latest, nil
}

func (st *stream) Read(ctx context.Context, after string, notBefore time.Time) (events.Page, error) {
	start, ok := parseCursor(after)
	if !ok {
		floor, err := st.floor(ctx)
		if err != nil {
			return events.Page{}, err
		}
		return truncatedAtFloor(floor), nil
	}

	checked := start
	readAfter := start
	var collected []events.Event
	passedOver := false
	var lastPassedOver int64
	logReads := 0

	for {
		var latest int64
		if logReads == 0 {
			var latestErr error
			latest, latestErr = st.latestPosition(ctx)
			if latestErr != nil {
				return events.Page{}, latestErr
			}
		}
		var logPage changelog.Page
		err := st.inReadOnlyTransaction(ctx, func(tx *gorm.DB) error {
			var callErr error
			logPage, callErr = st.source.options.Log.Read(tx, st.source.options.Stream, readAfter, st.source.options.PageSize)
			return callErr
		})
		logReads++
		if err != nil {
			if errors.Is(err, changelog.ErrBeforeFloor) {
				return truncatedAtFloor(logPage.Floor), nil
			}
			return events.Page{}, temporaryError("reading the change log", err)
		}

		stoppedEarly := false
		for _, entry := range logPage.Entries {
			item, shown, matchErr := st.match(ctx, entry)
			if matchErr != nil {
				return events.Page{}, temporaryError("matching a change-log entry", matchErr)
			}
			if !shown {
				checked = entry.Position
				continue
			}
			if !notBefore.IsZero() && entry.At.Before(notBefore) {
				if len(collected) > 0 {
					stoppedEarly = true
					break
				}
				passedOver = true
				lastPassedOver = entry.Position
				checked = entry.Position
				continue
			}
			if passedOver {
				stoppedEarly = true
				break
			}
			cursor := strconv.FormatInt(entry.Position, 10)
			id := item.ID
			if id == "" {
				id = cursor
			}
			collected = append(collected, events.Event{
				ID:      id,
				Cursor:  cursor,
				Time:    entry.At,
				Payload: item.Payload,
			})
			checked = entry.Position
		}

		if stoppedEarly {
			if len(collected) > 0 {
				return events.Page{
					Events: collected,
					Cursor: strconv.FormatInt(checked, 10),
					More:   true,
				}, nil
			}
			return events.Page{
				Cursor:    strconv.FormatInt(lastPassedOver, 10),
				Truncated: true,
				More:      true,
			}, nil
		}
		if len(collected) > 0 {
			return events.Page{
				Events: collected,
				Cursor: strconv.FormatInt(checked, 10),
				More:   logPage.More,
			}, nil
		}
		if len(logPage.Entries) == 0 && logReads == 1 && start > latest {
			return truncatedAtFloor(logPage.Floor), nil
		}
		if !logPage.More || logReads >= maxLogReads {
			if passedOver {
				return events.Page{
					Cursor:    strconv.FormatInt(lastPassedOver, 10),
					Truncated: true,
					More:      logPage.More,
				}, nil
			}
			return events.Page{
				Cursor: strconv.FormatInt(checked, 10),
				More:   logPage.More,
			}, nil
		}
		readAfter = logPage.Next
	}
}

func (st *stream) Changed() <-chan struct{} {
	return st.source.options.Log.Changed(st.source.options.Stream)
}

func (st *stream) Close() {
	if st.onClose != nil {
		st.onClose()
	}
}

func (st *stream) floor(ctx context.Context) (int64, error) {
	var page changelog.Page
	err := st.inReadOnlyTransaction(ctx, func(tx *gorm.DB) error {
		var callErr error
		page, callErr = st.source.options.Log.Read(tx, st.source.options.Stream, 0, 1)
		return callErr
	})
	if err != nil {
		if errors.Is(err, changelog.ErrBeforeFloor) {
			return page.Floor, nil
		}
		return 0, temporaryError("reading the log floor", err)
	}
	return page.Floor, nil
}

func (st *stream) inReadOnlyTransaction(ctx context.Context, fn func(tx *gorm.DB) error) error {
	return st.source.options.DB.WithContext(ctx).Transaction(fn, &sql.TxOptions{ReadOnly: true})
}

func truncatedAtFloor(floor int64) events.Page {
	return events.Page{
		Cursor:    strconv.FormatInt(floor-1, 10),
		Truncated: true,
	}
}

func parseCursor(cursor string) (int64, bool) {
	if cursor == "0" {
		return 0, true
	}
	if len(cursor) == 0 || cursor[0] < '1' || cursor[0] > '9' {
		return 0, false
	}
	for i := 1; i < len(cursor); i++ {
		if cursor[i] < '0' || cursor[i] > '9' {
			return 0, false
		}
	}
	position, err := strconv.ParseInt(cursor, 10, 64)
	if err != nil || position <= 0 {
		return 0, false
	}
	return position, true
}

// opaqueError keeps a failure temporary for the events source contract: it
// carries the cause's text without exposing it to errors.Is.
type opaqueError struct {
	what  string
	cause error
}

func (e *opaqueError) Error() string {
	return "eventsource: " + e.what + ": " + e.cause.Error()
}

func temporaryError(what string, err error) error {
	return &opaqueError{what: what, cause: err}
}
