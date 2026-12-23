package inbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/changelog"
	"github.com/vislake/speed/pkg/changelog/eventsource"
	"github.com/vislake/speed/pkg/mcp/events"
	"github.com/vislake/speed/pkg/tenant"
)

var messageCreatedType = events.Type{
	Name:  "notification.inbox.message_created",
	Title: "New in-app message",
	Description: "A new in-app message written to the caller's own inbox in the organization the access token " +
		"is bound to. A message arrives once the transaction that wrote it commits. The optional group " +
		"argument narrows the subscription to messages filed under that group. A time segment in the title " +
		"or body is a marker naming a parameter that the client resolves from params.",
	Servers: []string{"agent"},
	Arguments: json.RawMessage(`{
		"type": "object",
		"properties": {
			"group": {
				"type": "string",
				"description": "Filter by group; absent or empty means every group"
			}
		},
		"additionalProperties": false
	}`),
	Payload: json.RawMessage(`{
		"type": "object",
		"description": "One in-app message as the inbox shows it. The title and body arrive rendered in the delivery's language; a time segment arrives as a marker the client resolves from params in the viewer's display zone. The bookkeeping columns — tenant, recipient, dedupe key, expiry and update time — are not part of this view.",
		"properties": {
			"id": {
				"type": "string",
				"description": "The message identifier; it is the value the per-message mark-read route takes."
			},
			"type_key": {
				"type": "string",
				"description": "The notification type key the message was dispatched under, shaped like <module>.<entity>.<action>."
			},
			"group": {
				"type": "string",
				"description": "The group the message was filed under; the listing filters on it. Empty when the message was filed under none."
			},
			"title": {
				"type": "string",
				"description": "The rendered title, in the language the delivery pipeline rendered it in. A time segment is a marker naming a parameter, not a formatted instant; the client resolves it from params in the viewer's display zone."
			},
			"body": {
				"type": "string",
				"description": "The rendered body, in the language the delivery pipeline rendered it in. A time segment is a marker naming a parameter, not a formatted instant; the client resolves it from params in the viewer's display zone."
			},
			"params": {
				"type": ["object", "null"],
				"additionalProperties": {},
				"description": "The type's parameters after the allow-list filter, as an opaque JSON object the client resolves a time marker from; a time parameter is an RFC 3339 string. null when the message carries none."
			},
			"link": {
				"type": "string",
				"description": "The optional navigation target; the empty string when the message carries none."
			},
			"created_at": {
				"type": "string",
				"format": "date-time",
				"description": "When the message was written, as an RFC 3339 instant in UTC."
			}
		},
		"required": ["id", "type_key", "group", "title", "body", "params", "link", "created_at"]
	}`),
	Guard: "notification.inbox.listMessages",
}

func (s *inboxStore) messageEventSource() (events.Source, error) {
	return eventsource.New(eventsource.Options{
		Log:      s.changes,
		DB:       s.handle,
		Stream:   ChangeStream,
		Open:     s.openMessageEvent,
		PageSize: 100,
	})
}

func (s *inboxStore) openMessageEvent(_ context.Context, caller events.Caller, arguments json.RawMessage) (eventsource.Subscription, error) {
	group, err := messageEventArgs(arguments)
	if err != nil {
		return eventsource.Subscription{}, err
	}
	if caller.Account == "" {
		return eventsource.Subscription{}, fmt.Errorf("%s: the MCP event subscription has no account", ModuleName)
	}
	if caller.Tenant == "" {
		return eventsource.Subscription{}, fmt.Errorf("%s: the MCP event subscription has no tenant", ModuleName)
	}
	return eventsource.Subscription{Match: func(ctx context.Context, e changelog.Entry) (eventsource.Item, bool, error) {
		if !matchesMessageRecord(caller, e) {
			return eventsource.Item{}, false, nil
		}
		row, ok, readErr := s.readMessageEventRow(ctx, caller.Tenant, group, e.Key)
		if readErr != nil || !ok {
			return eventsource.Item{}, false, readErr
		}
		return eventsource.Item{ID: row.ID, Payload: messageEventPayloadOf(row)}, true, nil
	}}, nil
}

func matchesMessageRecord(caller events.Caller, e changelog.Entry) bool {
	if e.Kind != EventInboxCreated || e.Tenant != caller.Tenant {
		return false
	}
	var payload Created
	if err := json.Unmarshal(e.Data, &payload); err != nil {
		return false
	}
	return payload.RecipientUserID == caller.Account
}

func (s *inboxStore) readMessageEventRow(ctx context.Context, tenantID, group, messageID string) (message, bool, error) {
	entered, err := s.enter(ctx, tenantID)
	if err != nil {
		return message{}, false, err
	}
	q := s.handle.WithContext(entered).Model(&message{}).
		Where("id = ?", messageID).
		Where("expires_at IS NULL OR expires_at > ?", s.now().UnixMilli())
	if group != "" {
		q = q.Where(map[string]any{"group": group})
	}
	var row message
	err = q.First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return message{}, false, nil
	}
	if err != nil {
		return message{}, false, fmt.Errorf("%s: reading the message %s for an event: %w", ModuleName, messageID, err)
	}
	return row, true, nil
}

func messageEventArgs(arguments json.RawMessage) (string, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(arguments, &fields); err != nil || fields == nil {
		return "", fmt.Errorf("%w: the arguments are not a JSON object", events.ErrInvalidArguments)
	}
	for name := range fields {
		if name != "group" {
			return "", fmt.Errorf("%w: %q is not an argument of this event", events.ErrInvalidArguments, name)
		}
	}
	raw, ok := fields["group"]
	if !ok {
		return "", nil
	}
	var group *string
	if err := json.Unmarshal(raw, &group); err != nil || group == nil {
		return "", fmt.Errorf("%w: group must be a string", events.ErrInvalidArguments)
	}
	return *group, nil
}

func (s *inboxStore) enter(ctx context.Context, tenantID string) (context.Context, error) {
	entered, err := s.roster.Enter(ctx, tenant.ID(tenantID))
	if err != nil {
		return nil, fmt.Errorf("%s: entering the subscription's tenant: %w", ModuleName, err)
	}
	return entered, nil
}

type messageEventPayload struct {
	ID        string         `json:"id"`
	TypeKey   string         `json:"type_key"`
	Group     string         `json:"group"`
	Title     string         `json:"title"`
	Body      string         `json:"body"`
	Params    map[string]any `json:"params"`
	Link      string         `json:"link"`
	CreatedAt time.Time      `json:"created_at"`
}

func messageEventPayloadOf(row message) messageEventPayload {
	view := row.view()
	return messageEventPayload{
		ID:        view.ID,
		TypeKey:   view.TypeKey,
		Group:     view.Group,
		Title:     view.Title,
		Body:      view.Body,
		Params:    view.Params,
		Link:      view.Link,
		CreatedAt: view.CreatedAt,
	}
}
