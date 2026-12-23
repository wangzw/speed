package inbox

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/vislake/speed/pkg/changelog"
	"github.com/vislake/speed/pkg/event"
	"github.com/vislake/speed/pkg/notification"
	"github.com/vislake/speed/pkg/notification/inboxtx"
	"github.com/vislake/speed/pkg/tenant"
)

// tableName is the in-app message table. It is stated here and once in each
// dialect's migration file, and the writers keep the two in step.
const tableName = "in_app_messages"

type message struct {
	tenant.Model
	ID              string `gorm:"column:id;primaryKey"`
	RecipientUserID string `gorm:"column:recipient_user_id;not null"`
	TypeKey         string `gorm:"column:type_key;not null"`
	Group           string `gorm:"column:group;not null"`
	Title           string `gorm:"column:title;not null"`
	Body            string `gorm:"column:body;not null"`
	Params          string `gorm:"column:params;not null"`
	Link            string `gorm:"column:link;not null"`
	DedupeKey       string `gorm:"column:dedupe_key;not null"`
	ExpiresAt       *int64 `gorm:"column:expires_at"`
	ReadAt          *int64 `gorm:"column:read_at"`
	CreatedAt       int64  `gorm:"column:created_at;not null"`
	UpdatedAt       int64  `gorm:"column:updated_at;not null"`
}

func (message) TableName() string { return tableName }

func (r *message) view() notification.Message {
	return notification.Message{
		ID:        r.ID,
		TypeKey:   r.TypeKey,
		Group:     r.Group,
		Title:     r.Title,
		Body:      r.Body,
		Params:    decodeParams(r.Params),
		Link:      r.Link,
		ExpiresAt: msTimePtr(r.ExpiresAt),
		ReadAt:    msTimePtr(r.ReadAt),
		CreatedAt: msTime(r.CreatedAt),
	}
}

func msTime(ms int64) time.Time { return time.UnixMilli(ms).UTC() }

func msTimePtr(ms *int64) *time.Time {
	if ms == nil {
		return nil
	}
	t := msTime(*ms)
	return &t
}

func encodeParams(params map[string]any) (string, error) {
	encoded, err := json.Marshal(params)
	if err != nil {
		return "", err
	}
	return string(encoded), nil
}

func decodeParams(encoded string) map[string]any {
	if encoded == "" || encoded == "null" {
		return nil
	}
	var params map[string]any
	if err := json.Unmarshal([]byte(encoded), &params); err != nil {
		return nil
	}
	return params
}

func (s *inboxStore) prepareMessage(recipient string, m notification.Message, dedupeKey string) (message, error) {
	if strings.TrimSpace(recipient) == "" {
		return message{}, fmt.Errorf("%w: the write was handed no recipient", notification.ErrInvalidRequest)
	}
	if strings.TrimSpace(dedupeKey) == "" {
		return message{}, fmt.Errorf("%w: the write was handed no dedupe key", notification.ErrInvalidRequest)
	}
	encodedParams, err := encodeParams(m.Params)
	if err != nil {
		return message{}, fmt.Errorf("%w: the message parameters cannot be encoded: %w",
			notification.ErrInvalidRequest, err)
	}
	now := s.now().UnixMilli()
	var expiresAt *int64
	if m.ExpiresAt != nil {
		ms := m.ExpiresAt.UnixMilli()
		if ms <= now {
			return message{}, fmt.Errorf("%w: the write was handed an expiry at %s, which is not later than the write instant",
				notification.ErrInvalidRequest, m.ExpiresAt.UTC().Format(time.RFC3339Nano))
		}
		expiresAt = &ms
	}
	return message{
		ID:              uuid.NewString(),
		RecipientUserID: recipient,
		TypeKey:         m.TypeKey,
		Group:           m.Group,
		Title:           m.Title,
		Body:            m.Body,
		Params:          encodedParams,
		Link:            m.Link,
		DedupeKey:       dedupeKey,
		ExpiresAt:       expiresAt,
		CreatedAt:       now,
		UpdatedAt:       now,
	}, nil
}

func (s *inboxStore) Write(ctx context.Context, recipient string, m notification.Message, dedupeKey string) (notification.Message, error) {
	row, err := s.prepareMessage(recipient, m, dedupeKey)
	if err != nil {
		return notification.Message{}, err
	}
	var written message
	var landed bool
	err = s.handle.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		session := tx.Session(&gorm.Session{NewDB: true, Context: ctx})
		var writeErr error
		written, landed, writeErr = s.writeIn(ctx, session, row, dedupeKey, false)
		return writeErr
	})
	if err != nil {
		return notification.Message{}, err
	}
	if landed {
		s.publishCreated(ctx, &written)
	}
	return written.view(), nil
}

func (s *inboxStore) WriteTx(tx *gorm.DB, recipient string, m notification.Message, dedupeKey string) (notification.Message, error) {
	if err := s.judgeWriteTx(tx); err != nil {
		return notification.Message{}, err
	}
	row, err := s.prepareMessage(recipient, m, dedupeKey)
	if err != nil {
		return notification.Message{}, err
	}
	if s.bus != nil && s.outbox == nil {
		return notification.Message{}, fmt.Errorf("%s: %w", ModuleName, inboxtx.ErrNoOutbox)
	}
	session := tx.Session(&gorm.Session{NewDB: true, Context: tx.Statement.Context})
	written, _, err := s.writeIn(tx.Statement.Context, session, row, dedupeKey, true)
	if err != nil {
		return notification.Message{}, err
	}
	return written.view(), nil
}

func (s *inboxStore) judgeWriteTx(tx *gorm.DB) error {
	if tx == nil || tx.Statement == nil || tx.Statement.Context == nil {
		return fmt.Errorf("%w: WriteTx was handed no session in a transaction", inboxtx.ErrNoTransaction)
	}
	committer, ok := tx.Statement.ConnPool.(gorm.TxCommitter)
	if !ok || committer == nil || isNilPointer(committer) {
		return fmt.Errorf("%w: write the message on the session the transaction hands its closure, not on "+
			"the handle the transaction was opened on", inboxtx.ErrNoTransaction)
	}
	pool, err := tx.DB()
	if err != nil || pool != s.pool {
		return fmt.Errorf("%w: the inbox writes the messages of the database the database capability "+
			"delivered, and this transaction was begun on another connection pool", inboxtx.ErrOtherDatabase)
	}
	return nil
}

func isNilPointer(v any) bool {
	rv := reflect.ValueOf(v)
	return rv.Kind() == reflect.Pointer && rv.IsNil()
}

func (s *inboxStore) writeIn(ctx context.Context, session *gorm.DB, row message, dedupeKey string, stage bool) (message, bool, error) {
	written := session.Clauses(clause.OnConflict{DoNothing: true}).Create(&row)
	if written.Error != nil {
		return message{}, false, fmt.Errorf("%s: writing an in-app message: %w", ModuleName, written.Error)
	}
	if written.RowsAffected == 0 {
		held, err := byDedupeKey(session, dedupeKey)
		if err != nil {
			return message{}, false, err
		}
		return *held, false, nil
	}
	tenantID, _ := tenant.FromContext(ctx)
	payload := Created{
		MessageID:       row.ID,
		TenantID:        string(tenantID),
		RecipientUserID: row.RecipientUserID,
		TypeKey:         row.TypeKey,
	}
	if stage && s.outbox != nil {
		evt := event.Event{Type: EventInboxCreated, TenantID: string(tenantID), Payload: payload}
		if err := s.outbox.Stage(session, evt); err != nil {
			return message{}, false, fmt.Errorf("%s: staging the created event: %w", ModuleName, err)
		}
	}
	if s.changes != nil {
		data, err := json.Marshal(payload)
		if err != nil {
			return message{}, false, fmt.Errorf("%s: encoding the change-log record: %w", ModuleName, err)
		}
		if _, err := s.changes.Append(session, ChangeStream, changelog.Record{
			Kind:   EventInboxCreated,
			Key:    row.ID,
			Tenant: string(tenantID),
			Data:   data,
		}); err != nil {
			return message{}, false, fmt.Errorf("%s: appending the change-log record: %w", ModuleName, err)
		}
	}
	return row, true, nil
}

func byDedupeKey(session *gorm.DB, dedupeKey string) (*message, error) {
	var row message
	if err := session.Where("dedupe_key = ?", dedupeKey).First(&row).Error; err != nil {
		return nil, fmt.Errorf("%s: reading the message the dedupe key already belongs to: %w", ModuleName, err)
	}
	return &row, nil
}

func (s *inboxStore) publishCreated(ctx context.Context, row *message) {
	if s.bus == nil {
		return
	}
	tenantID, _ := tenant.FromContext(ctx)
	payload := Created{
		MessageID:       row.ID,
		TenantID:        string(tenantID),
		RecipientUserID: row.RecipientUserID,
		TypeKey:         row.TypeKey,
	}
	evt := event.Event{Type: EventInboxCreated, TenantID: string(tenantID), Payload: payload}
	if err := s.bus.Publish(ctx, evt); err != nil {
		s.logger.Warn("notification.inbox: publishing a created message failed",
			"message", row.ID, "error", err.Error())
	}
}

func (s *inboxStore) listBase(ctx context.Context, recipient, group string, now int64) *gorm.DB {
	q := s.handle.WithContext(ctx).Model(&message{}).
		Where("recipient_user_id = ?", recipient).
		Where("expires_at IS NULL OR expires_at > ?", now)
	if group != "" {
		q = q.Where(map[string]any{"group": group})
	}
	return q
}

func (s *inboxStore) List(ctx context.Context, recipient string, q notification.ListQuery) (notification.MessagePage, error) {
	now := time.Now().UnixMilli()
	var total int64
	if err := s.listBase(ctx, recipient, q.Group, now).Count(&total).Error; err != nil {
		return notification.MessagePage{}, fmt.Errorf("%s: counting the recipient's messages: %w", ModuleName, err)
	}
	page := s.listBase(ctx, recipient, q.Group, now).Order("created_at DESC, id DESC")
	if q.Limit > 0 {
		page = page.Limit(q.Limit)
	}
	if q.Offset > 0 {
		page = page.Offset(q.Offset)
	}
	var rows []message
	if err := page.Find(&rows).Error; err != nil {
		return notification.MessagePage{}, fmt.Errorf("%s: listing the recipient's messages: %w", ModuleName, err)
	}
	items := make([]notification.Message, len(rows))
	for i := range rows {
		items[i] = rows[i].view()
	}
	return notification.MessagePage{Items: items, Total: int(total)}, nil
}

func (s *inboxStore) UnreadCount(ctx context.Context, recipient string) (int, error) {
	now := time.Now().UnixMilli()
	var n int64
	err := s.handle.WithContext(ctx).Model(&message{}).
		Where("recipient_user_id = ?", recipient).
		Where("read_at IS NULL").
		Where("expires_at IS NULL OR expires_at > ?", now).
		Count(&n).Error
	if err != nil {
		return 0, fmt.Errorf("%s: counting the recipient's unread messages: %w", ModuleName, err)
	}
	return int(n), nil
}

func (s *inboxStore) MarkRead(ctx context.Context, recipient, messageID string) error {
	now := time.Now().UnixMilli()
	marked := s.handle.WithContext(ctx).Model(&message{}).
		Where("recipient_user_id = ?", recipient).
		Where("id = ?", messageID).
		Where("read_at IS NULL").
		Updates(map[string]any{"read_at": now, "updated_at": now})
	if marked.Error != nil {
		return fmt.Errorf("%s: marking the message %s read: %w", ModuleName, messageID, marked.Error)
	}
	if marked.RowsAffected > 0 {
		return nil
	}
	var held int64
	err := s.handle.WithContext(ctx).Model(&message{}).
		Where("recipient_user_id = ?", recipient).
		Where("id = ?", messageID).
		Count(&held).Error
	if err != nil {
		return fmt.Errorf("%s: reading the message %s back: %w", ModuleName, messageID, err)
	}
	if held == 0 {
		return fmt.Errorf("%w: %s", notification.ErrMessageNotFound, messageID)
	}
	return nil
}

func (s *inboxStore) ReadAll(ctx context.Context, recipient string) (int, error) {
	now := time.Now().UnixMilli()
	marked := s.handle.WithContext(ctx).Model(&message{}).
		Where("recipient_user_id = ?", recipient).
		Where("read_at IS NULL").
		Updates(map[string]any{"read_at": now, "updated_at": now})
	if marked.Error != nil {
		return 0, fmt.Errorf("%s: marking the recipient's messages read: %w", ModuleName, marked.Error)
	}
	return int(marked.RowsAffected), nil
}
