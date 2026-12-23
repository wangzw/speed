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
	// caller and arguments of that Open call, and returns the Match that
	// filters the subscription. Source.Open wraps its error with %w, so
	// events.ErrInvalidArguments and events.ErrEnded stay recognisable, and
	// refuses a nil Match with a nil error.
	Open func(ctx context.Context, caller events.Caller, arguments json.RawMessage) (Match, error)
	// PageSize is the number of entries asked of Log.Read per call; 0 means
	// 100. New refuses a PageSize below 0 or above 1000.
	PageSize int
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
// and refuses a nil Match returned with a nil error. Every log call runs in a
// read-only transaction of its own on DB under the call's context, and Match
// runs only after that transaction has ended. Errors from Log or Match
// returned by Stream.Read or Stream.Latest are temporary failures: none
// matches events.ErrEnded or events.ErrInvalidArguments.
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
	match, err := s.options.Open(ctx, caller, arguments)
	if err != nil {
		return nil, fmt.Errorf("eventsource: opening the subscription: %w", err)
	}
	if match == nil {
		return nil, errors.New("eventsource: Open returned a nil Match")
	}
	return &stream{source: s, match: match}, nil
}

type stream struct {
	source *source
	match  Match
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

func (st *stream) Close() {}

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
