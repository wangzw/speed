package inbox

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/google/uuid"
)

const newMessagesPageSize = 100

type position struct {
	at int64
	id string
}

func (p position) String() string {
	return strconv.FormatInt(p.at, 10) + ":" + p.id
}

// parsePosition reads a cursor of the form <at>:<id>, where id is empty or a
// canonical UUID and at is not later than now.
func parsePosition(cursor string, now int64) (position, bool) {
	atText, id, found := strings.Cut(cursor, ":")
	if !found || atText == "" {
		return position{}, false
	}
	if len(atText) > 1 && atText[0] == '0' {
		return position{}, false
	}
	for i := 0; i < len(atText); i++ {
		if atText[i] < '0' || atText[i] > '9' {
			return position{}, false
		}
	}
	at, err := strconv.ParseInt(atText, 10, 64)
	if err != nil || at > now {
		return position{}, false
	}
	if id != "" {
		parsed, err := uuid.Parse(id)
		if err != nil || parsed.String() != id {
			return position{}, false
		}
	}
	return position{at: at, id: id}, true
}

type newMessagesQuery struct {
	recipient string
	group     string
	after     position
	until     int64
	now       int64
}

type newMessagesPage struct {
	rows    []message
	checked position
	more    bool
}

// newMessages reads one page of at most 100 messages. It takes the upper bound
// before reading the rows, so a row committed in between lies either in this
// page or beyond the bound for the next read.
func (s *inboxStore) newMessages(ctx context.Context, q newMessagesQuery) (newMessagesPage, error) {
	var newest []message
	err := s.handle.WithContext(ctx).Model(&message{}).
		Select("created_at, id").
		Where("recipient_user_id = ?", q.recipient).
		// Keep created_at >= as its own range: folding the position into the OR
		// form makes the recipient index walk the whole inbox.
		Where("created_at >= ? AND (created_at > ? OR id > ?)", q.after.at, q.after.at, q.after.id).
		Where("created_at <= ?", q.until).
		Order("created_at DESC, id DESC").
		Limit(1).
		Find(&newest).Error
	if err != nil {
		return newMessagesPage{}, fmt.Errorf("%s: taking the upper bound of new messages: %w", ModuleName, err)
	}
	if len(newest) == 0 {
		return newMessagesPage{checked: q.after}, nil
	}
	bound := position{at: newest[0].CreatedAt, id: newest[0].ID}

	query := s.handle.WithContext(ctx).Model(&message{}).
		Where("recipient_user_id = ?", q.recipient).
		Where("expires_at IS NULL OR expires_at > ?", q.now).
		// Keep created_at >= as its own range: folding the position into the OR
		// form makes the recipient index walk the whole inbox.
		Where("created_at >= ? AND (created_at > ? OR id > ?)", q.after.at, q.after.at, q.after.id).
		Where("created_at <= ?", bound.at).
		Where("(created_at < ? OR id <= ?)", bound.at, bound.id).
		Order("created_at ASC, id ASC").
		Limit(newMessagesPageSize + 1)
	if q.group != "" {
		query = query.Where(map[string]any{"group": q.group})
	}
	var rows []message
	if err := query.Find(&rows).Error; err != nil {
		return newMessagesPage{}, fmt.Errorf("%s: reading new messages: %w", ModuleName, err)
	}
	if len(rows) > newMessagesPageSize {
		rows = rows[:newMessagesPageSize]
		last := rows[len(rows)-1]
		return newMessagesPage{
			rows:    rows,
			checked: position{at: last.CreatedAt, id: last.ID},
			more:    true,
		}, nil
	}
	return newMessagesPage{rows: rows, checked: bound, more: false}, nil
}

// matchesBefore reports whether a message q matches lies after q.after and before the write time at.
func (s *inboxStore) matchesBefore(ctx context.Context, q newMessagesQuery, at int64) (bool, error) {
	query := s.handle.WithContext(ctx).Model(&message{}).
		Select("id").
		Where("recipient_user_id = ?", q.recipient).
		Where("expires_at IS NULL OR expires_at > ?", q.now).
		// Keep created_at >= as its own range: folding the position into the OR
		// form makes the recipient index walk the whole inbox.
		Where("created_at >= ? AND (created_at > ? OR id > ?)", q.after.at, q.after.at, q.after.id).
		Where("created_at < ?", at).
		Limit(1)
	if q.group != "" {
		query = query.Where(map[string]any{"group": q.group})
	}
	var found []message
	if err := query.Find(&found).Error; err != nil {
		return false, fmt.Errorf("%s: checking for messages before the time floor: %w", ModuleName, err)
	}
	return len(found) > 0, nil
}

// newestPosition is the position of the newest message written at until or earlier, {0, ""} without one.
func (s *inboxStore) newestPosition(ctx context.Context, recipient string, until int64) (position, error) {
	var rows []message
	err := s.handle.WithContext(ctx).Model(&message{}).
		Select("created_at, id").
		Where("recipient_user_id = ?", recipient).
		Where("created_at <= ?", until).
		Order("created_at DESC, id DESC").
		Limit(1).
		Find(&rows).Error
	if err != nil {
		return position{}, fmt.Errorf("%s: reading the newest position: %w", ModuleName, err)
	}
	if len(rows) == 0 {
		return position{}, nil
	}
	return position{at: rows[0].CreatedAt, id: rows[0].ID}, nil
}

// firstWrittenAfter is the write time of the first message written after at.
func (s *inboxStore) firstWrittenAfter(ctx context.Context, recipient string, at int64) (int64, bool, error) {
	var rows []message
	err := s.handle.WithContext(ctx).Model(&message{}).
		Select("created_at").
		Where("recipient_user_id = ?", recipient).
		Where("created_at > ?", at).
		Order("created_at ASC").
		Limit(1).
		Find(&rows).Error
	if err != nil {
		return 0, false, fmt.Errorf("%s: reading the first write after a time: %w", ModuleName, err)
	}
	if len(rows) == 0 {
		return 0, false, nil
	}
	return rows[0].CreatedAt, true, nil
}
