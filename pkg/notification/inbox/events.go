package inbox

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/vislake/speed/pkg/event"
	"github.com/vislake/speed/pkg/mcp/events"
	"github.com/vislake/speed/pkg/tenant"
)

const messageEventDelay = 2 * time.Second

var messageCreatedType = events.Type{
	Name:  "notification.inbox.message_created",
	Title: "New in-app message",
	Description: "A new in-app message written to the caller's own inbox in the organization the access token " +
		"is bound to. A message arrives about 2 seconds after it was written. The optional group argument " +
		"narrows the subscription to messages filed under that group. A time segment in the title or body " +
		"is a marker naming a parameter that the client resolves from params.",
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

type messageSource struct {
	store  *inboxStore
	wakers wakers
	delay  time.Duration
	now    func() time.Time
}

func (s *messageSource) created(_ context.Context, evt event.Event) error {
	tenantID, tenantOK := event.PayloadString(evt.Payload, "tenant_id")
	recipient, recipientOK := event.PayloadString(evt.Payload, "recipient_user_id")
	if tenantOK && recipientOK {
		s.wakers.wakeAfter(tenantID, recipient, s.delay)
	}
	return nil
}

func (s *messageSource) Open(_ context.Context, caller events.Caller, arguments json.RawMessage) (events.Stream, error) {
	group, err := messageEventArgs(arguments)
	if err != nil {
		return nil, err
	}
	if caller.Account == "" {
		return nil, fmt.Errorf("%s: the MCP event subscription has no account", ModuleName)
	}
	if caller.Tenant == "" {
		return nil, fmt.Errorf("%s: the MCP event subscription has no tenant", ModuleName)
	}
	return &messageStream{
		source:    s,
		tenantID:  caller.Tenant,
		recipient: caller.Account,
		group:     group,
		waker:     s.wakers.open(caller.Tenant, caller.Account),
	}, nil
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

type messageStream struct {
	source    *messageSource
	tenantID  string
	recipient string
	group     string
	waker     *waker
}

func (s *messageSource) enter(ctx context.Context, tenantID string) (context.Context, error) {
	entered, err := s.store.roster.Enter(ctx, tenant.ID(tenantID))
	if err != nil {
		return nil, fmt.Errorf("%s: entering the subscription's tenant: %w", ModuleName, err)
	}
	return entered, nil
}

func (st *messageStream) Latest(ctx context.Context) (string, error) {
	entered, err := st.source.enter(ctx, st.tenantID)
	if err != nil {
		return "", err
	}
	now := st.source.now().UnixMilli()
	until := now - st.source.delay.Milliseconds()
	p, err := st.source.store.newestPosition(entered, st.recipient, until)
	if err != nil {
		return "", err
	}
	return p.String(), nil
}

func (st *messageStream) Read(ctx context.Context, after string, notBefore time.Time) (events.Page, error) {
	entered, err := st.source.enter(ctx, st.tenantID)
	if err != nil {
		return events.Page{}, err
	}
	nowMs := st.source.now().UnixMilli()
	until := nowMs - st.source.delay.Milliseconds()

	pos, ok := parsePosition(after, nowMs)
	if !ok {
		cursor := position{}
		if !notBefore.IsZero() {
			cursor = position{at: floorMillis(notBefore)}
		}
		return events.Page{Cursor: cursor.String(), Truncated: true}, nil
	}

	q := newMessagesQuery{
		recipient: st.recipient,
		group:     st.group,
		after:     pos,
		until:     until,
		now:       nowMs,
	}
	if !notBefore.IsZero() {
		floor := floorMillis(notBefore)
		if floor > q.after.at {
			skipped, checkErr := st.source.store.matchesBefore(entered, q, floor)
			if checkErr != nil {
				return events.Page{}, checkErr
			}
			if skipped {
				return events.Page{Cursor: position{at: floor}.String(), Truncated: true}, nil
			}
			q.after = position{at: floor}
		}
	}

	page, err := st.source.store.newMessages(entered, q)
	if err != nil {
		return events.Page{}, err
	}

	youngAt, hasYoung, err := st.source.store.firstWrittenAfter(entered, st.recipient, until)
	if err != nil {
		return events.Page{}, err
	}
	if hasYoung {
		due := time.Duration(youngAt+st.source.delay.Milliseconds()-nowMs) * time.Millisecond
		st.waker.wakeAfter(due)
	}

	out := events.Page{
		Events: make([]events.Event, len(page.rows)),
		Cursor: page.checked.String(),
		More:   page.more,
	}
	for i := range page.rows {
		row := page.rows[i]
		out.Events[i] = events.Event{
			ID:      row.ID,
			Cursor:  position{at: row.CreatedAt, id: row.ID}.String(),
			Time:    msTime(row.CreatedAt),
			Payload: messageEventPayloadOf(row),
		}
	}
	return out, nil
}

// floorMillis clamps a time floor at the inbox start, since a cursor carries no negative time.
func floorMillis(t time.Time) int64 {
	if ms := t.UnixMilli(); ms > 0 {
		return ms
	}
	return 0
}

func (st *messageStream) Changed() <-chan struct{} {
	return st.waker.changed()
}

func (st *messageStream) Close() {
	st.waker.close()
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

var (
	_ events.Source = (*messageSource)(nil)
	_ events.Stream = (*messageStream)(nil)
)
