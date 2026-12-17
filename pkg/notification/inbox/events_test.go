package inbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/authn/authntest"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/event"
	"github.com/vislake/speed/pkg/mcp/events"
	"github.com/vislake/speed/pkg/notification"
	"github.com/vislake/speed/pkg/tenant"
)

const eventRegistryModuleName = "stand-in.events"

func eventUUID(n int) string {
	return fmt.Sprintf("123e4567-e89b-42d3-a456-%012x", n)
}

type registryCall struct {
	name   string
	source events.Source
}

type eventRegistry struct {
	mu    sync.Mutex
	calls []registryCall
}

func (r *eventRegistry) Register(name string, source events.Source) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, registryCall{name: name, source: source})
	return nil
}

func (r *eventRegistry) entries() []registryCall {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]registryCall(nil), r.calls...)
}

func (r *eventRegistry) sourceOf(t *testing.T, name string) events.Source {
	t.Helper()
	for _, call := range r.entries() {
		if call.name == name {
			return call.source
		}
	}
	t.Fatalf("no source registered under %q", name)
	return nil
}

func eventsModule(registry *eventRegistry) core.Module {
	return standIn(eventRegistryModuleName, registry, (*events.Registry)(nil))
}

func withRegistry(h host, registry *eventRegistry) host {
	h.extra = append(append([]core.Module(nil), h.extra...), eventsModule(registry))
	return h
}

func eventHost(t *testing.T, h host) host {
	t.Helper()
	e := engines[0]
	h.database = e.database
	h.section = e.section
	if h.dsn == "" {
		h.dsn = e.locate(t)
	}
	return h
}

func messageSourceOf(t *testing.T, registry *eventRegistry) *messageSource {
	t.Helper()
	registered := registry.sourceOf(t, messageCreatedType.Name)
	source, ok := registered.(*messageSource)
	if !ok {
		t.Fatalf("the registered source is a %T, not a *messageSource", registered)
	}
	return source
}

func mustOpen(t *testing.T, source *messageSource, caller events.Caller, arguments string) *messageStream {
	t.Helper()
	stream, err := source.Open(t.Context(), caller, json.RawMessage(arguments))
	if err != nil {
		t.Fatalf("opening the subscription: %v", err)
	}
	ms, ok := stream.(*messageStream)
	if !ok {
		t.Fatalf("Open returned a %T, not a *messageStream", stream)
	}
	t.Cleanup(ms.Close)
	return ms
}

func waitClosed(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	timer := time.NewTimer(coretest.Scale(2 * time.Second))
	defer timer.Stop()
	select {
	case <-ch:
	case <-timer.C:
		t.Fatalf("timed out waiting for %s", what)
	}
}

type subscriptionCall struct {
	eventType string
	name      string
	handler   event.Handler
}

type recordingBus struct {
	mu   sync.Mutex
	subs []subscriptionCall
}

func (b *recordingBus) Subscribe(eventType, name string, handler event.Handler) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.subs = append(b.subs, subscriptionCall{eventType: eventType, name: name, handler: handler})
}

func (b *recordingBus) Publish(context.Context, event.Event) error { return nil }

func (b *recordingBus) subscriptions() []subscriptionCall {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]subscriptionCall(nil), b.subs...)
}

// TestTheModuleStartsWithoutTheEventRegistry checks that without events.Registry
// the inbox still starts and subscribes to nothing.
func TestTheModuleStartsWithoutTheEventRegistry(t *testing.T) {
	bus := &recordingBus{}
	assembly := eventHost(t, host{extra: []core.Module{
		standIn("stand-in.bus", bus, (*event.Bus)(nil)),
	}})
	assembly.drive(t, func(_ context.Context, reg *core.Registry) error {
		if inboxOf(t, reg) == nil {
			t.Error("the inbox was not delivered without the event registry")
		}
		return nil
	})
	if subs := bus.subscriptions(); len(subs) != 0 {
		t.Errorf("the inbox subscribed %v without an event registry", subs)
	}
}

// TestWireRegistersTheSourceAndSubscribes checks that the declared name is
// registered before the missing-router return and that the module subscribes to
// the created event under its own name.
func TestWireRegistersTheSourceAndSubscribes(t *testing.T) {
	registry := &eventRegistry{}
	bus := &recordingBus{}
	assembly := eventHost(t, withRegistry(host{extra: []core.Module{
		standIn("stand-in.bus", bus, (*event.Bus)(nil)),
	}}, registry))
	assembly.drive(t, func(_ context.Context, _ *core.Registry) error { return nil })
	entries := registry.entries()
	if len(entries) != 1 || entries[0].name != messageCreatedType.Name {
		t.Fatalf("registered entries are %+v, want one under %q", entries, messageCreatedType.Name)
	}
	if entries[0].source == nil {
		t.Error("the registered source is nil")
	}
	subs := bus.subscriptions()
	if len(subs) != 1 || subs[0].eventType != EventInboxCreated || subs[0].name != ModuleName {
		t.Errorf("subscriptions are %+v, want one for %s under %s", subs, EventInboxCreated, ModuleName)
	}
}

// TestTheDeclaredEventMatchesTheModule checks the declaration's resources,
// servers, guard, arguments and payload schema against the module and its
// OpenAPI fragment.
func TestTheDeclaredEventMatchesTheModule(t *testing.T) {
	var declared *events.Type
	for _, res := range Module().Resources {
		if tpe, ok := res.(events.Type); ok && tpe.Name == messageCreatedType.Name {
			copied := tpe
			declared = &copied
		}
	}
	if declared == nil {
		t.Fatal("the module resources carry no declaration of the event")
	}
	if !reflect.DeepEqual(*declared, messageCreatedType) {
		t.Errorf("the declared resource is %+v, want %+v", *declared, messageCreatedType)
	}

	if messageCreatedType.Name != "notification.inbox.message_created" {
		t.Errorf("Name = %q, want notification.inbox.message_created", messageCreatedType.Name)
	}
	if messageCreatedType.Title != "New in-app message" {
		t.Errorf("Title = %q, want New in-app message", messageCreatedType.Title)
	}
	for _, phrase := range []string{"2 seconds", "group", "params", "organization", "inbox"} {
		if !strings.Contains(messageCreatedType.Description, phrase) {
			t.Errorf("Description does not mention %q: %s", phrase, messageCreatedType.Description)
		}
	}
	if messageCreatedType.Guard != "notification.inbox.listMessages" {
		t.Errorf("Guard = %q, want notification.inbox.listMessages", messageCreatedType.Guard)
	}
	guardFound := false
	for _, op := range operations {
		if op.Descriptor().ID == messageCreatedType.Guard {
			guardFound = true
		}
	}
	if !guardFound {
		t.Errorf("the guard %q is not an operation of this module", messageCreatedType.Guard)
	}

	var doc struct {
		Components struct {
			Schemas map[string]map[string]any `json:"schemas"`
		} `json:"components"`
		Paths map[string]map[string]any `json:"paths"`
	}
	if err := json.Unmarshal(inboxFragment, &doc); err != nil {
		t.Fatalf("decoding the OpenAPI fragment: %v", err)
	}
	get, ok := doc.Paths["/notifications/messages"]["get"].(map[string]any)
	if !ok {
		t.Fatal("the fragment carries no GET /notifications/messages operation")
	}
	extension, ok := get["x-speed-mcp"].(map[string]any)
	if !ok {
		t.Fatal("the listing operation carries no x-speed-mcp extension")
	}
	rawServers, ok := extension["servers"].([]any)
	if !ok {
		t.Fatalf("the listing extension has servers %T", extension["servers"])
	}
	var wantServers []string
	for _, s := range rawServers {
		wantServers = append(wantServers, s.(string))
	}
	if !reflect.DeepEqual(messageCreatedType.Servers, wantServers) {
		t.Errorf("Servers = %v, want the listing operation's %v", messageCreatedType.Servers, wantServers)
	}

	var args map[string]any
	if err := json.Unmarshal(messageCreatedType.Arguments, &args); err != nil {
		t.Fatalf("decoding Arguments: %v", err)
	}
	if args["type"] != "object" {
		t.Errorf("Arguments type = %v, want object", args["type"])
	}
	argProps, ok := args["properties"].(map[string]any)
	if !ok || len(argProps) != 1 {
		t.Fatalf("Arguments properties = %v, want only group", args["properties"])
	}
	groupSchema, ok := argProps["group"].(map[string]any)
	if !ok || groupSchema["type"] != "string" {
		t.Fatalf("group schema = %v, want a string", argProps["group"])
	}
	if groupSchema["description"] != "Filter by group; absent or empty means every group" {
		t.Errorf("group description = %v", groupSchema["description"])
	}
	if required, exists := args["required"].([]any); exists && len(required) != 0 {
		t.Errorf("Arguments required = %v, want no required argument", required)
	}
	if args["additionalProperties"] != false {
		t.Errorf("Arguments additionalProperties = %v, want false", args["additionalProperties"])
	}

	component := doc.Components.Schemas["NotificationMessage"]
	if component == nil {
		t.Fatal("the fragment carries no NotificationMessage component")
	}
	var payload map[string]any
	if err := json.Unmarshal(messageCreatedType.Payload, &payload); err != nil {
		t.Fatalf("decoding Payload: %v", err)
	}
	if payload["type"] != "object" {
		t.Errorf("Payload type = %v, want object", payload["type"])
	}
	payloadProps, ok := payload["properties"].(map[string]any)
	if !ok {
		t.Fatalf("Payload properties = %T, want an object", payload["properties"])
	}
	compProps, ok := component["properties"].(map[string]any)
	if !ok {
		t.Fatalf("component properties = %T", component["properties"])
	}
	if len(payloadProps) != len(compProps)-1 {
		t.Errorf("Payload has %d properties, want %d without read_at", len(payloadProps), len(compProps)-1)
	}
	if _, has := payloadProps["read_at"]; has {
		t.Error("Payload still carries read_at")
	}
	for name, raw := range compProps {
		if name == "read_at" {
			continue
		}
		got, isObject := payloadProps[name].(map[string]any)
		if !isObject {
			t.Errorf("Payload property %q is %T, want an object", name, payloadProps[name])
			continue
		}
		want := make(map[string]any, len(raw.(map[string]any)))
		for k, v := range raw.(map[string]any) {
			want[k] = v
		}
		if name == "params" {
			want["type"] = []any{"object", "null"}
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("Payload property %q is %v, want %v", name, got, want)
		}
	}
	requiredRaw, ok := payload["required"].([]any)
	if !ok {
		t.Fatalf("Payload required = %T, want an array", payload["required"])
	}
	required := map[string]bool{}
	for _, v := range requiredRaw {
		name, ok := v.(string)
		if !ok {
			t.Errorf("required entry %v is not a string", v)
			continue
		}
		required[name] = true
	}
	if len(requiredRaw) != len(payloadProps) || len(required) != len(payloadProps) {
		t.Errorf("Payload required = %v, want every property exactly once", requiredRaw)
	}
	for name := range payloadProps {
		if !required[name] {
			t.Errorf("Payload property %q is not required", name)
		}
	}
}

// TestOpenRefusesBadArgumentsAndIncompleteCallers checks argument decoding and
// the refusal of an empty account or tenant.
func TestOpenRefusesBadArgumentsAndIncompleteCallers(t *testing.T) {
	registry := &eventRegistry{}
	eventHost(t, withRegistry(host{}, registry)).drive(t, func(_ context.Context, _ *core.Registry) error {
		source := messageSourceOf(t, registry)
		caller := events.Caller{Account: "user-1", Tenant: "acme"}
		for _, arguments := range []string{
			``, `null`, `[]`, `not json`, `{"group":5}`, `{"group":null}`, `{"group":"g","other":1}`,
		} {
			stream, err := source.Open(t.Context(), caller, json.RawMessage(arguments))
			if !errors.Is(err, events.ErrInvalidArguments) {
				t.Errorf("Open(%q) = %v, %v; want ErrInvalidArguments", arguments, stream, err)
			}
		}
		for _, incomplete := range []events.Caller{
			{Tenant: "acme"},
			{Account: "user-1"},
		} {
			stream, err := source.Open(t.Context(), incomplete, json.RawMessage(`{}`))
			if err == nil || stream != nil {
				t.Errorf("Open(%+v) = %v, %v; want an ordinary error and no stream", incomplete, stream, err)
			}
			if errors.Is(err, events.ErrInvalidArguments) || errors.Is(err, events.ErrEnded) {
				t.Errorf("Open(%+v) returned %v, want an ordinary error", incomplete, err)
			}
		}
		for _, arguments := range []string{`{}`, `{"group":"billing"}`} {
			stream, err := source.Open(t.Context(), caller, json.RawMessage(arguments))
			if err != nil {
				t.Errorf("Open(%q) failed: %v", arguments, err)
				continue
			}
			stream.Close()
		}
		return nil
	})
}

// TestTheEventPayloadMatchesTheListingWithoutReadAt checks that an event's
// payload is the listing route's JSON for the same message without read_at,
// with params both present and null.
func TestTheEventPayloadMatchesTheListingWithoutReadAt(t *testing.T) {
	registry := &eventRegistry{}
	eventHost(t, withRegistry(host{}, registry)).drive(t, func(_ context.Context, reg *core.Registry) error {
		s := product(t, reg)
		ctx := tenantCtx(t, reg, "acme")
		plant(t, s, "acme", message{
			ID: eventUUID(1), RecipientUserID: "user-1", TypeKey: "billing.invoice_paid", Group: "billing",
			Title: "Invoice due", Body: "Invoice due at {when}", Params: `{"when":"2026-01-01T00:00:00Z"}`,
			Link: "/invoices/1", CreatedAt: 1000,
		})
		plant(t, s, "acme", message{
			ID: eventUUID(2), RecipientUserID: "user-1", TypeKey: "billing.invoice_paid", Group: "billing",
			Title: "Plain", Body: "No parameters", Link: "", CreatedAt: 2000,
		})
		source := messageSourceOf(t, registry)
		source.delay = 0

		engine := engineFor(t, s)
		authCtx := requestContext(t, ctx, authntest.WithAccount("user-1"))
		w := send(t, engine, http.MethodGet, pathMessages, authCtx)
		if w.Code != http.StatusOK {
			t.Fatalf("GET %s answered %d, want 200", pathMessages, w.Code)
		}
		var listing struct {
			Messages []map[string]any `json:"messages"`
		}
		decode(t, w, &listing)
		listed := make(map[string]map[string]any, len(listing.Messages))
		for _, m := range listing.Messages {
			id, _ := m["id"].(string)
			listed[id] = m
		}
		if len(listed) != 2 {
			t.Fatalf("the listing gave %d messages, want 2", len(listed))
		}

		stream := mustOpen(t, source, events.Caller{Account: "user-1", Tenant: "acme"}, `{}`)
		page, err := stream.Read(t.Context(), "0:", time.Time{})
		if err != nil {
			t.Fatalf("Read: %v", err)
		}
		if page.Truncated || page.More {
			t.Errorf("page is truncated=%v more=%v, want neither", page.Truncated, page.More)
		}
		if want := (position{at: 2000, id: eventUUID(2)}).String(); page.Cursor != want {
			t.Errorf("page cursor is %q, want %s", page.Cursor, want)
		}
		if len(page.Events) != 2 {
			t.Fatalf("Read gave %d events, want 2", len(page.Events))
		}
		for _, ev := range page.Events {
			encoded, err := json.Marshal(ev.Payload)
			if err != nil {
				t.Fatalf("marshalling the payload of %s: %v", ev.ID, err)
			}
			var got map[string]any
			if err := json.Unmarshal(encoded, &got); err != nil {
				t.Fatalf("decoding the payload of %s: %v", ev.ID, err)
			}
			if _, has := got["read_at"]; has {
				t.Errorf("the payload of %s carries read_at", ev.ID)
			}
			want := make(map[string]any, len(listed[ev.ID]))
			for k, v := range listed[ev.ID] {
				if k == "read_at" {
					continue
				}
				want[k] = v
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("payload of %s is %v, want the listing's %v without read_at", ev.ID, got, want)
			}
			switch ev.ID {
			case eventUUID(1):
				if want := (position{at: 1000, id: eventUUID(1)}).String(); ev.Cursor != want {
					t.Errorf("event cursor = %q, want %s", ev.Cursor, want)
				}
				if !ev.Time.Equal(time.UnixMilli(1000).UTC()) {
					t.Errorf("event time = %v, want %v", ev.Time, time.UnixMilli(1000).UTC())
				}
				if _, ok := got["params"].(map[string]any); !ok {
					t.Errorf("params = %v, want an object", got["params"])
				}
			case eventUUID(2):
				if want := (position{at: 2000, id: eventUUID(2)}).String(); ev.Cursor != want {
					t.Errorf("event cursor = %q, want %s", ev.Cursor, want)
				}
				if !ev.Time.Equal(time.UnixMilli(2000).UTC()) {
					t.Errorf("event time = %v, want %v", ev.Time, time.UnixMilli(2000).UTC())
				}
				if got["params"] != nil {
					t.Errorf("params = %v, want null", got["params"])
				}
			}
		}
		return nil
	})
}

// TestWriteWakesAnOpenSubscriptionAndIsGivenOnce checks that a message written
// after the subscription opened wakes it and is delivered once.
func TestWriteWakesAnOpenSubscriptionAndIsGivenOnce(t *testing.T) {
	registry := &eventRegistry{}
	eventHost(t, withRegistry(host{bus: true}, registry)).drive(t, func(_ context.Context, reg *core.Registry) error {
		ctx := tenantCtx(t, reg, "acme")
		source := messageSourceOf(t, registry)
		source.delay = 60 * time.Millisecond
		stream := mustOpen(t, source, events.Caller{Account: "user-1", Tenant: "acme"}, `{}`)
		changed := stream.Changed()
		written, err := inboxOf(t, reg).Write(ctx, "user-1", notification.Message{
			TypeKey: "billing.invoice_paid", Group: "billing", Title: "New", Body: "Arrived",
		}, "dedupe-write-event")
		if err != nil {
			t.Fatalf("Write: %v", err)
		}
		waitClosed(t, changed, "the wake after a write")
		page, err := stream.Read(t.Context(), "0:", time.Time{})
		if err != nil {
			t.Fatalf("Read: %v", err)
		}
		if len(page.Events) != 1 || page.Events[0].ID != written.ID {
			t.Fatalf("Read gave %d events, want only %s", len(page.Events), written.ID)
		}
		next, err := stream.Read(t.Context(), page.Cursor, time.Time{})
		if err != nil {
			t.Fatalf("second Read: %v", err)
		}
		if len(next.Events) != 0 || next.More {
			t.Errorf("the second Read gave %d events more=%v, want none", len(next.Events), next.More)
		}
		fresh := stream.Changed()
		select {
		case <-fresh:
			t.Error("the subscription woke again without another message")
		default:
		}
		return nil
	})
}

// TestAYoungMessageIsNotGivenAndWakesLater checks that a message younger than
// the delay is withheld and wakes the subscription at its due time, with and
// without a bus.
func TestAYoungMessageIsNotGivenAndWakesLater(t *testing.T) {
	for _, withBus := range []bool{false, true} {
		name := "without bus"
		if withBus {
			name = "with bus"
		}
		t.Run(name, func(t *testing.T) {
			registry := &eventRegistry{}
			eventHost(t, withRegistry(host{bus: withBus}, registry)).drive(t, func(_ context.Context, reg *core.Registry) error {
				s := product(t, reg)
				_ = tenantCtx(t, reg, "acme")
				source := messageSourceOf(t, registry)
				source.delay = coretest.Scale(120 * time.Millisecond)
				fakeNow := int64(1_700_000_000_000)
				source.now = func() time.Time { return time.UnixMilli(fakeNow) }
				plant(t, s, "acme", message{
					ID: eventUUID(3), RecipientUserID: "user-1", TypeKey: "t", Group: "g",
					Title: "Young", Body: "Written just now", CreatedAt: fakeNow,
				})
				stream := mustOpen(t, source, events.Caller{Account: "user-1", Tenant: "acme"}, `{}`)
				changed := stream.Changed()
				page, err := stream.Read(t.Context(), "0:", time.Time{})
				if err != nil {
					t.Fatalf("Read: %v", err)
				}
				if len(page.Events) != 0 || page.Truncated || page.More || page.Cursor != "0:" {
					t.Fatalf("first Read = %+v, want an empty page at 0: with no flags", page)
				}
				select {
				case <-changed:
					t.Fatal("the subscription woke before the message was old enough")
				default:
				}
				waitClosed(t, changed, "the wake when the message becomes old enough")
				fakeNow += source.delay.Milliseconds()
				second, err := stream.Read(t.Context(), "0:", time.Time{})
				if err != nil {
					t.Fatalf("second Read: %v", err)
				}
				if len(second.Events) != 1 || second.Events[0].ID != eventUUID(3) {
					t.Errorf("second Read gave %d events, want only young", len(second.Events))
				}
				return nil
			})
		})
	}
}

// TestLatestPlacesTheCursorBeforeYoungMessages checks that Latest is the newest
// message written at least the delay ago, ignoring group and expiry, and that a
// message written within the delay before it is given by the following Read.
func TestLatestPlacesTheCursorBeforeYoungMessages(t *testing.T) {
	registry := &eventRegistry{}
	eventHost(t, withRegistry(host{}, registry)).drive(t, func(_ context.Context, reg *core.Registry) error {
		s := product(t, reg)
		_ = tenantCtx(t, reg, "acme")
		source := messageSourceOf(t, registry)
		fakeNow := int64(1_700_000_000_000)
		source.now = func() time.Time { return time.UnixMilli(fakeNow) }
		plant(t, s, "acme", message{
			ID: eventUUID(4), RecipientUserID: "user-1", TypeKey: "t", Group: "billing",
			CreatedAt: fakeNow - 2500,
		})
		plant(t, s, "acme", message{
			ID: eventUUID(5), RecipientUserID: "user-1", TypeKey: "t", Group: "security",
			ExpiresAt: msPtr(fakeNow - 500), CreatedAt: fakeNow - 2000,
		})
		plant(t, s, "acme", message{
			ID: eventUUID(3), RecipientUserID: "user-1", TypeKey: "t", Group: "billing",
			CreatedAt: fakeNow - 1000,
		})
		stream := mustOpen(t, source, events.Caller{Account: "user-1", Tenant: "acme"}, `{}`)
		latest, err := stream.Latest(t.Context())
		if err != nil {
			t.Fatalf("Latest: %v", err)
		}
		if want := (position{at: fakeNow - 2000, id: eventUUID(5)}).String(); latest != want {
			t.Fatalf("Latest = %q, want %q", latest, want)
		}
		fakeNow += 1000
		page, err := stream.Read(t.Context(), latest, time.Time{})
		if err != nil {
			t.Fatalf("Read: %v", err)
		}
		if len(page.Events) != 1 || page.Events[0].ID != eventUUID(3) {
			t.Errorf("Read from Latest gave %d events, want only young", len(page.Events))
		}
		return nil
	})
}

// TestReadFromUnknownOrFutureCursorIsTruncated checks that every unknown cursor,
// including one later than the source's clock, gives a truncated empty page and
// then the messages, with and without a time floor.
func TestReadFromUnknownOrFutureCursorIsTruncated(t *testing.T) {
	registry := &eventRegistry{}
	eventHost(t, withRegistry(host{}, registry)).drive(t, func(_ context.Context, reg *core.Registry) error {
		s := product(t, reg)
		_ = tenantCtx(t, reg, "acme")
		source := messageSourceOf(t, registry)
		source.delay = 0
		plant(t, s, "acme", message{ID: eventUUID(10), RecipientUserID: "user-1", TypeKey: "t", CreatedAt: 100})
		plant(t, s, "acme", message{ID: eventUUID(11), RecipientUserID: "user-1", TypeKey: "t", CreatedAt: 300})
		stream := mustOpen(t, source, events.Caller{Account: "user-1", Tenant: "acme"}, `{}`)
		nowMs := time.Now().UnixMilli()
		cursors := []string{
			"",
			"bogus",
			fmt.Sprintf("%d:", nowMs+60_000),
			fmt.Sprintf("%d:not-a-uuid", nowMs),
		}
		floor := time.UnixMilli(250)
		for _, cursor := range cursors {
			page, err := stream.Read(t.Context(), cursor, time.Time{})
			if err != nil {
				t.Fatalf("Read(%q): %v", cursor, err)
			}
			if !page.Truncated || len(page.Events) != 0 || page.Cursor != "0:" {
				t.Errorf("Read(%q) = %+v, want truncated empty at 0:", cursor, page)
			}
			next, err := stream.Read(t.Context(), page.Cursor, time.Time{})
			if err != nil {
				t.Fatalf("Read after %q: %v", cursor, err)
			}
			if next.Truncated || len(next.Events) != 2 || next.Events[0].ID != eventUUID(10) || next.Events[1].ID != eventUUID(11) {
				t.Errorf("Read from 0: after %q = %+v, want a and b without truncation", cursor, next)
			}
			if want := (position{at: 300, id: eventUUID(11)}).String(); next.Cursor != want {
				t.Errorf("cursor after %q = %q, want %s", cursor, next.Cursor, want)
			}

			floored, err := stream.Read(t.Context(), cursor, floor)
			if err != nil {
				t.Fatalf("Read(%q, floor): %v", cursor, err)
			}
			if !floored.Truncated || len(floored.Events) != 0 || floored.Cursor != "250:" {
				t.Errorf("floored Read(%q) = %+v, want truncated empty at 250:", cursor, floored)
			}
			afterFloor, err := stream.Read(t.Context(), floored.Cursor, floor)
			if err != nil {
				t.Fatalf("Read from 250: after %q: %v", cursor, err)
			}
			if afterFloor.Truncated || len(afterFloor.Events) != 1 || afterFloor.Events[0].ID != eventUUID(11) {
				t.Errorf("Read from 250: after %q = %+v, want only b without truncation", cursor, afterFloor)
			}
		}
		return nil
	})
}

// TestReadFloorTruncatesOnlyWhenItPassesMatchingMessages checks that a floor
// truncates when it skips a matching message, and does not when it passes over
// nothing, another group's message or an expired one.
func TestReadFloorTruncatesOnlyWhenItPassesMatchingMessages(t *testing.T) {
	registry := &eventRegistry{}
	eventHost(t, withRegistry(host{}, registry)).drive(t, func(_ context.Context, reg *core.Registry) error {
		s := product(t, reg)
		_ = tenantCtx(t, reg, "acme")
		source := messageSourceOf(t, registry)
		source.delay = 0
		floor := time.UnixMilli(250)

		plant(t, s, "acme", message{ID: eventUUID(20), RecipientUserID: "passes", TypeKey: "t", CreatedAt: 100})
		plant(t, s, "acme", message{ID: eventUUID(21), RecipientUserID: "passes", TypeKey: "t", CreatedAt: 200})
		plant(t, s, "acme", message{ID: eventUUID(22), RecipientUserID: "passes", TypeKey: "t", CreatedAt: 300})
		passes := mustOpen(t, source, events.Caller{Account: "passes", Tenant: "acme"}, `{}`)
		page, err := passes.Read(t.Context(), (position{at: 100, id: eventUUID(20)}).String(), floor)
		if err != nil {
			t.Fatalf("Read passing a message: %v", err)
		}
		if !page.Truncated || len(page.Events) != 0 || page.Cursor != "250:" {
			t.Errorf("Read passing a message = %+v, want truncated empty at 250:", page)
		}
		next, err := passes.Read(t.Context(), page.Cursor, floor)
		if err != nil {
			t.Fatalf("Read after the floor truncation: %v", err)
		}
		if next.Truncated || len(next.Events) != 1 || next.Events[0].ID != eventUUID(22) {
			t.Errorf("Read after the floor = %+v, want p3 without truncation", next)
		}
		again, err := passes.Read(t.Context(), next.Cursor, floor)
		if err != nil {
			t.Fatalf("Read after the floor again: %v", err)
		}
		if again.Truncated {
			t.Errorf("the same floor truncated again: %+v", again)
		}

		plant(t, s, "acme", message{ID: eventUUID(23), RecipientUserID: "passes-nothing", TypeKey: "t", CreatedAt: 300})
		plant(t, s, "acme", message{ID: eventUUID(24), RecipientUserID: "passes-nothing", TypeKey: "t", CreatedAt: 400})
		nothing := mustOpen(t, source, events.Caller{Account: "passes-nothing", Tenant: "acme"}, `{}`)
		nothingPage, err := nothing.Read(t.Context(), "100:", floor)
		if err != nil {
			t.Fatalf("Read passing nothing: %v", err)
		}
		if nothingPage.Truncated || len(nothingPage.Events) != 2 ||
			nothingPage.Events[0].ID != eventUUID(23) || nothingPage.Events[1].ID != eventUUID(24) {
			t.Errorf("Read passing nothing = %+v, want n1 and n2 without truncation", nothingPage)
		}

		plant(t, s, "acme", message{ID: eventUUID(25), RecipientUserID: "other-group", TypeKey: "t", Group: "security", CreatedAt: 200})
		plant(t, s, "acme", message{ID: eventUUID(26), RecipientUserID: "other-group", TypeKey: "t", Group: "billing", CreatedAt: 300})
		otherGroup := mustOpen(t, source, events.Caller{Account: "other-group", Tenant: "acme"}, `{"group":"billing"}`)
		groupPage, err := otherGroup.Read(t.Context(), "100:", floor)
		if err != nil {
			t.Fatalf("Read passing another group: %v", err)
		}
		if groupPage.Truncated || len(groupPage.Events) != 1 || groupPage.Events[0].ID != eventUUID(26) {
			t.Errorf("Read passing another group = %+v, want b1 without truncation", groupPage)
		}

		expiredAt := int64(250)
		plant(t, s, "acme", message{
			ID: eventUUID(27), RecipientUserID: "expired-only", TypeKey: "t",
			ExpiresAt: &expiredAt, CreatedAt: 200,
		})
		plant(t, s, "acme", message{ID: eventUUID(28), RecipientUserID: "expired-only", TypeKey: "t", CreatedAt: 300})
		expired := mustOpen(t, source, events.Caller{Account: "expired-only", Tenant: "acme"}, `{}`)
		expiredPage, err := expired.Read(t.Context(), "100:", floor)
		if err != nil {
			t.Fatalf("Read passing an expired message: %v", err)
		}
		if expiredPage.Truncated || len(expiredPage.Events) != 1 || expiredPage.Events[0].ID != eventUUID(28) {
			t.Errorf("Read passing an expired message = %+v, want u1 without truncation", expiredPage)
		}
		return nil
	})
}

// TestCursorContinuesInASecondAssembly checks that a cursor from one assembly
// reads the later messages in a second assembly over the same database.
func TestCursorContinuesInASecondAssembly(t *testing.T) {
	dsn := filepath.Join(t.TempDir(), "shared.db")
	first := &eventRegistry{}
	var cursor string
	eventHost(t, host{dsn: dsn, extra: []core.Module{eventsModule(first)}}).drive(
		t, func(_ context.Context, reg *core.Registry) error {
			s := product(t, reg)
			_ = tenantCtx(t, reg, "acme")
			source := messageSourceOf(t, first)
			source.delay = 0
			plant(t, s, "acme", message{ID: eventUUID(30), RecipientUserID: "user-1", TypeKey: "t", CreatedAt: 100})
			stream := mustOpen(t, source, events.Caller{Account: "user-1", Tenant: "acme"}, `{}`)
			page, err := stream.Read(t.Context(), "0:", time.Time{})
			if err != nil {
				t.Fatalf("first assembly Read: %v", err)
			}
			if len(page.Events) != 1 || page.Events[0].ID != eventUUID(30) || page.Cursor != (position{at: 100, id: eventUUID(30)}).String() {
				t.Fatalf("first assembly Read = %+v, want only a at 100:a", page)
			}
			cursor = page.Cursor
			return nil
		})
	second := &eventRegistry{}
	eventHost(t, host{dsn: dsn, extra: []core.Module{eventsModule(second)}}).drive(
		t, func(_ context.Context, reg *core.Registry) error {
			s := product(t, reg)
			_ = tenantCtx(t, reg, "acme")
			source := messageSourceOf(t, second)
			source.delay = 0
			plant(t, s, "acme", message{ID: eventUUID(31), RecipientUserID: "user-1", TypeKey: "t", CreatedAt: 200})
			stream := mustOpen(t, source, events.Caller{Account: "user-1", Tenant: "acme"}, `{}`)
			page, err := stream.Read(t.Context(), cursor, time.Time{})
			if err != nil {
				t.Fatalf("second assembly Read: %v", err)
			}
			if len(page.Events) != 1 || page.Events[0].ID != eventUUID(31) || page.Cursor != (position{at: 200, id: eventUUID(31)}).String() {
				t.Errorf("second assembly Read = %+v, want only b at 200:b", page)
			}
			return nil
		})
}

// TestReadFailsForADisabledTenant checks that disabling the tenant during a
// subscription makes Latest and Read fail.
func TestReadFailsForADisabledTenant(t *testing.T) {
	registry := &eventRegistry{}
	eventHost(t, withRegistry(host{}, registry)).drive(t, func(_ context.Context, reg *core.Registry) error {
		_ = tenantCtx(t, reg, "acme")
		source := messageSourceOf(t, registry)
		source.delay = 0
		stream := mustOpen(t, source, events.Caller{Account: "user-1", Tenant: "acme"}, `{}`)
		roster, err := core.Resolve[tenant.Catalog](reg)
		if err != nil {
			t.Fatalf("resolving the tenant roster: %v", err)
		}
		if err := roster.SetStatus(t.Context(), tenant.ID("acme"), tenant.StatusDisabled); err != nil {
			t.Fatalf("disabling the tenant: %v", err)
		}
		if _, err := stream.Read(t.Context(), "0:", time.Time{}); err == nil {
			t.Error("Read succeeded for a disabled tenant")
		} else if !errors.Is(err, tenant.ErrTenantDisabled) {
			t.Errorf("Read failed with %v, want ErrTenantDisabled", err)
		}
		if _, err := stream.Latest(t.Context()); err == nil {
			t.Error("Latest succeeded for a disabled tenant")
		} else if !errors.Is(err, tenant.ErrTenantDisabled) {
			t.Errorf("Latest failed with %v, want ErrTenantDisabled", err)
		}
		return nil
	})
}

type hubSubscription struct {
	eventType string
	handler   event.Handler
}

type busHub struct {
	mu    sync.Mutex
	buses []*hubBus
}

type hubBus struct {
	hub      *busHub
	mu       sync.Mutex
	handlers []hubSubscription
}

func newBusHub() *busHub { return &busHub{} }

func (h *busHub) bus() *hubBus {
	b := &hubBus{hub: h}
	h.mu.Lock()
	h.buses = append(h.buses, b)
	h.mu.Unlock()
	return b
}

func (b *hubBus) Subscribe(eventType, _ string, handler event.Handler) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.handlers = append(b.handlers, hubSubscription{eventType: eventType, handler: handler})
}

func (b *hubBus) Publish(ctx context.Context, evt event.Event) error {
	encoded, err := json.Marshal(evt.Payload)
	if err != nil {
		return err
	}
	var payload any
	if err := json.Unmarshal(encoded, &payload); err != nil {
		return err
	}
	delivered := evt
	delivered.Payload = payload
	b.hub.mu.Lock()
	buses := append([]*hubBus(nil), b.hub.buses...)
	b.hub.mu.Unlock()
	for _, bus := range buses {
		bus.mu.Lock()
		var matched []event.Handler
		for _, sub := range bus.handlers {
			if sub.eventType == evt.Type {
				matched = append(matched, sub.handler)
			}
		}
		bus.mu.Unlock()
		for _, handler := range matched {
			if err := handler(ctx, delivered); err != nil {
				return err
			}
		}
	}
	return nil
}

// TestAcrossReplicasASharedBusWakesTheOtherSubscription checks that a write on
// one replica wakes a subscription on another through a bus that serializes the
// payload as JSON.
func TestAcrossReplicasASharedBusWakesTheOtherSubscription(t *testing.T) {
	dsn := filepath.Join(t.TempDir(), "shared.db")
	hub := newBusHub()
	registryA := &eventRegistry{}
	registryB := &eventRegistry{}
	hostA := eventHost(t, host{dsn: dsn, extra: []core.Module{
		eventsModule(registryA),
		standIn("stand-in.bus", hub.bus(), (*event.Bus)(nil)),
	}})
	hostB := eventHost(t, host{dsn: dsn, extra: []core.Module{
		eventsModule(registryB),
		standIn("stand-in.bus", hub.bus(), (*event.Bus)(nil)),
	}})
	hostA.drive(t, func(_ context.Context, regA *core.Registry) error {
		hostB.drive(t, func(_ context.Context, regB *core.Registry) error {
			ctxA := tenantCtx(t, regA, "acme")
			_ = tenantCtx(t, regB, "acme")
			sourceA := messageSourceOf(t, registryA)
			sourceB := messageSourceOf(t, registryB)
			sourceA.delay = 60 * time.Millisecond
			sourceB.delay = 60 * time.Millisecond
			stream := mustOpen(t, sourceB, events.Caller{Account: "user-1", Tenant: "acme"}, `{}`)
			changed := stream.Changed()
			written, err := inboxOf(t, regA).Write(ctxA, "user-1", notification.Message{
				TypeKey: "billing.invoice_paid", Group: "billing", Title: "Cross replica", Body: "Arrived",
			}, "dedupe-cross-replica")
			if err != nil {
				t.Fatalf("Write on the first replica: %v", err)
			}
			waitClosed(t, changed, "the wake delivered by the shared bus")
			page, err := stream.Read(t.Context(), "0:", time.Time{})
			if err != nil {
				t.Fatalf("Read on the second replica: %v", err)
			}
			if len(page.Events) != 1 || page.Events[0].ID != written.ID {
				t.Fatalf("the second replica read %d events, want only %s", len(page.Events), written.ID)
			}
			encoded, err := json.Marshal(page.Events[0].Payload)
			if err != nil {
				t.Fatalf("marshalling the event payload: %v", err)
			}
			var payload map[string]any
			if err := json.Unmarshal(encoded, &payload); err != nil {
				t.Fatalf("decoding the event payload: %v", err)
			}
			if payload["title"] != "Cross replica" {
				t.Errorf("payload title = %v, want Cross replica", payload["title"])
			}
			return nil
		})
		return nil
	})
}

// TestAcrossReplicasSeparateBusesDoNotWake checks that an in-process bus on
// each replica does not wake the other replica's subscription, and its next
// Read still gives the message.
func TestAcrossReplicasSeparateBusesDoNotWake(t *testing.T) {
	dsn := filepath.Join(t.TempDir(), "shared.db")
	registryA := &eventRegistry{}
	registryB := &eventRegistry{}
	hostA := eventHost(t, host{dsn: dsn, bus: true, extra: []core.Module{eventsModule(registryA)}})
	hostB := eventHost(t, host{dsn: dsn, bus: true, extra: []core.Module{eventsModule(registryB)}})
	hostA.drive(t, func(_ context.Context, regA *core.Registry) error {
		hostB.drive(t, func(_ context.Context, regB *core.Registry) error {
			ctxA := tenantCtx(t, regA, "acme")
			_ = tenantCtx(t, regB, "acme")
			sourceA := messageSourceOf(t, registryA)
			sourceB := messageSourceOf(t, registryB)
			sourceA.delay = 0
			sourceB.delay = 0
			stream := mustOpen(t, sourceB, events.Caller{Account: "user-1", Tenant: "acme"}, `{}`)
			changed := stream.Changed()
			written, err := inboxOf(t, regA).Write(ctxA, "user-1", notification.Message{
				TypeKey: "billing.invoice_paid", Group: "billing", Title: "Own bus", Body: "Arrived",
			}, "dedupe-own-bus")
			if err != nil {
				t.Fatalf("Write on the first replica: %v", err)
			}
			select {
			case <-changed:
				t.Fatal("the subscription woke from another replica's in-process bus")
			default:
			}
			page, err := stream.Read(t.Context(), "0:", time.Time{})
			if err != nil {
				t.Fatalf("Read on the second replica: %v", err)
			}
			if len(page.Events) != 1 || page.Events[0].ID != written.ID {
				t.Errorf("the second replica read %d events, want only %s", len(page.Events), written.ID)
			}
			return nil
		})
		return nil
	})
}

// TestReadClampsAFloorBefore1970 checks that a time floor before 1970 yields the
// inbox start as its cursor and that the next read returns the messages.
func TestReadClampsAFloorBefore1970(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		registry := &eventRegistry{}
		e.on(t, withRegistry(host{}, registry)).drive(t, func(_ context.Context, reg *core.Registry) error {
			s := product(t, reg)
			_ = tenantCtx(t, reg, "acme")
			source := messageSourceOf(t, registry)
			source.delay = 0
			fakeNow := int64(1_700_000_000_000)
			source.now = func() time.Time { return time.UnixMilli(fakeNow) }
			plant(t, s, "acme", message{ID: eventUUID(50), RecipientUserID: "user-1", TypeKey: "t", CreatedAt: 100})
			plant(t, s, "acme", message{ID: eventUUID(51), RecipientUserID: "user-1", TypeKey: "t", CreatedAt: 300})
			stream := mustOpen(t, source, events.Caller{Account: "user-1", Tenant: "acme"}, `{}`)
			floor := time.UnixMilli(fakeNow - 9_220_000_000_000)
			if floor.UnixMilli() >= 0 {
				t.Fatalf("the test floor %v is not before 1970", floor)
			}
			page, err := stream.Read(t.Context(), "bogus", floor)
			if err != nil {
				t.Fatalf("Read with a floor before 1970: %v", err)
			}
			if !page.Truncated || len(page.Events) != 0 || page.Cursor != "0:" {
				t.Fatalf("Read with a floor before 1970 = %+v, want a truncated empty page at 0:", page)
			}
			next, err := stream.Read(t.Context(), page.Cursor, floor)
			if err != nil {
				t.Fatalf("Read after the floor before 1970: %v", err)
			}
			if next.Truncated || len(next.Events) != 2 ||
				next.Events[0].ID != eventUUID(50) || next.Events[1].ID != eventUUID(51) {
				t.Errorf("Read from the clamped floor = %+v, want both messages without truncation", next)
			}
			return nil
		})
	})
}

// TestReadReportsMoreAndTheNextReadGivesTheRest checks that a stream reports More
// on a page that leaves matching messages behind and that the next read gives them.
func TestReadReportsMoreAndTheNextReadGivesTheRest(t *testing.T) {
	registry := &eventRegistry{}
	eventHost(t, withRegistry(host{}, registry)).drive(t, func(_ context.Context, reg *core.Registry) error {
		s := product(t, reg)
		_ = tenantCtx(t, reg, "acme")
		source := messageSourceOf(t, registry)
		source.delay = 0
		const total = 150
		for i := 0; i < total; i++ {
			plant(t, s, "acme", message{
				ID: eventUUID(1000 + i), RecipientUserID: "user-1", TypeKey: "t",
				CreatedAt: int64(1000 + i),
			})
		}
		stream := mustOpen(t, source, events.Caller{Account: "user-1", Tenant: "acme"}, `{}`)
		first, err := stream.Read(t.Context(), "0:", time.Time{})
		if err != nil {
			t.Fatalf("first Read: %v", err)
		}
		if !first.More || first.Truncated || len(first.Events) != newMessagesPageSize {
			t.Fatalf("first Read has %d events, more=%v, truncated=%v; want %d events and More",
				len(first.Events), first.More, first.Truncated, newMessagesPageSize)
		}
		if want := first.Events[len(first.Events)-1].Cursor; first.Cursor != want {
			t.Errorf("first page cursor = %q, want %q", first.Cursor, want)
		}
		second, err := stream.Read(t.Context(), first.Cursor, time.Time{})
		if err != nil {
			t.Fatalf("second Read: %v", err)
		}
		if second.More || second.Truncated || len(second.Events) != total-newMessagesPageSize {
			t.Fatalf("second Read has %d events, more=%v, truncated=%v; want %d events and no More",
				len(second.Events), second.More, second.Truncated, total-newMessagesPageSize)
		}
		if second.Events[0].ID != eventUUID(1000+newMessagesPageSize) {
			t.Errorf("second page starts at %s, want %s", second.Events[0].ID, eventUUID(1000+newMessagesPageSize))
		}
		return nil
	})
}

// TestReadGivesAReadMessageLikeAnUnreadOne checks that a message already marked
// read is given like an unread one, without read_at in its payload.
func TestReadGivesAReadMessageLikeAnUnreadOne(t *testing.T) {
	registry := &eventRegistry{}
	eventHost(t, withRegistry(host{}, registry)).drive(t, func(_ context.Context, reg *core.Registry) error {
		s := product(t, reg)
		_ = tenantCtx(t, reg, "acme")
		source := messageSourceOf(t, registry)
		source.delay = 0
		plant(t, s, "acme", message{
			ID: eventUUID(60), RecipientUserID: "user-1", TypeKey: "t", Group: "g",
			Title: "Already read", Body: "Read before the subscription", ReadAt: msPtr(150),
			CreatedAt: 100,
		})
		plant(t, s, "acme", message{
			ID: eventUUID(61), RecipientUserID: "user-1", TypeKey: "t", Group: "g",
			Title: "Unread", Body: "Not read yet", CreatedAt: 200,
		})
		stream := mustOpen(t, source, events.Caller{Account: "user-1", Tenant: "acme"}, `{}`)
		page, err := stream.Read(t.Context(), "0:", time.Time{})
		if err != nil {
			t.Fatalf("Read: %v", err)
		}
		if len(page.Events) != 2 || page.Events[0].ID != eventUUID(60) || page.Events[1].ID != eventUUID(61) {
			t.Fatalf("Read gave %d events, want the read message and the unread one", len(page.Events))
		}
		for _, ev := range page.Events {
			encoded, err := json.Marshal(ev.Payload)
			if err != nil {
				t.Fatalf("marshalling the payload of %s: %v", ev.ID, err)
			}
			var got map[string]any
			if err := json.Unmarshal(encoded, &got); err != nil {
				t.Fatalf("decoding the payload of %s: %v", ev.ID, err)
			}
			if _, has := got["read_at"]; has {
				t.Errorf("the payload of %s carries read_at", ev.ID)
			}
			if ev.ID == eventUUID(60) && got["title"] != "Already read" {
				t.Errorf("the read message's payload title = %v, want Already read", got["title"])
			}
		}
		return nil
	})
}

// TestCloseReleasesTheSubscriptionsWaker checks that closing a stream removes its
// waker from the source's registry.
func TestCloseReleasesTheSubscriptionsWaker(t *testing.T) {
	registry := &eventRegistry{}
	eventHost(t, withRegistry(host{}, registry)).drive(t, func(_ context.Context, _ *core.Registry) error {
		source := messageSourceOf(t, registry)
		stream := mustOpen(t, source, events.Caller{Account: "user-1", Tenant: "acme"}, `{}`)
		if got := wakeRegistered(&source.wakers); got != 1 {
			t.Fatalf("the registry holds %d wakers while the subscription is open, want 1", got)
		}
		stream.Close()
		if got := wakeRegistered(&source.wakers); got != 0 {
			t.Errorf("the registry holds %d wakers after Close, want 0", got)
		}
		if got := wakePairs(&source.wakers); got != 0 {
			t.Errorf("the registry holds %d pairs after Close, want 0", got)
		}
		return nil
	})
}

// TestAPartlyAgedMessageWakesWhenItReachesTheDelay checks that a message partly
// aged at the read wakes when it reaches the delay old, not a full delay after the read.
func TestAPartlyAgedMessageWakesWhenItReachesTheDelay(t *testing.T) {
	registry := &eventRegistry{}
	eventHost(t, withRegistry(host{}, registry)).drive(t, func(_ context.Context, reg *core.Registry) error {
		s := product(t, reg)
		_ = tenantCtx(t, reg, "acme")
		source := messageSourceOf(t, registry)
		source.delay = time.Second
		fakeNow := int64(1_700_000_000_000)
		source.now = func() time.Time { return time.UnixMilli(fakeNow) }
		plant(t, s, "acme", message{
			ID: eventUUID(70), RecipientUserID: "user-1", TypeKey: "t",
			CreatedAt: fakeNow - 700,
		})
		stream := mustOpen(t, source, events.Caller{Account: "user-1", Tenant: "acme"}, `{}`)
		changed := stream.Changed()
		started := time.Now()
		page, err := stream.Read(t.Context(), "0:", time.Time{})
		if err != nil {
			t.Fatalf("Read: %v", err)
		}
		if len(page.Events) != 0 || page.Truncated || page.More {
			t.Fatalf("first Read = %+v, want an empty page with no flags", page)
		}
		waitClosed(t, changed, "the wake when the partly aged message becomes old enough")
		took := time.Since(started)
		if limit := coretest.DeclaredAgainst(t, 500*time.Millisecond, 100*time.Millisecond, source.delay); took > limit {
			t.Errorf("the wake came %s after the read, past the %s a message reaching its age wakes at; "+
				"want the wake when it reaches the delay old, not a full delay after the read", took, limit)
		}
		fakeNow += source.delay.Milliseconds()
		second, err := stream.Read(t.Context(), "0:", time.Time{})
		if err != nil {
			t.Fatalf("second Read: %v", err)
		}
		if len(second.Events) != 1 || second.Events[0].ID != eventUUID(70) {
			t.Errorf("second Read gave %d events, want only the partly aged message", len(second.Events))
		}
		return nil
	})
}

// TestReadAcceptsACursorYoungerThanTheDelay checks that a cursor from a time floor
// under the production delay is accepted and reading continues.
func TestReadAcceptsACursorYoungerThanTheDelay(t *testing.T) {
	registry := &eventRegistry{}
	eventHost(t, withRegistry(host{}, registry)).drive(t, func(_ context.Context, reg *core.Registry) error {
		s := product(t, reg)
		_ = tenantCtx(t, reg, "acme")
		source := messageSourceOf(t, registry)
		if source.delay != 2*time.Second {
			t.Fatalf("the production delay is %v, want 2s", source.delay)
		}
		fakeNow := int64(1_700_000_000_000)
		source.now = func() time.Time { return time.UnixMilli(fakeNow) }
		plant(t, s, "acme", message{ID: eventUUID(40), RecipientUserID: "user-1", TypeKey: "t", CreatedAt: fakeNow - 5000})
		plant(t, s, "acme", message{ID: eventUUID(41), RecipientUserID: "user-1", TypeKey: "t", CreatedAt: fakeNow - 500})
		stream := mustOpen(t, source, events.Caller{Account: "user-1", Tenant: "acme"}, `{}`)
		floor := time.UnixMilli(fakeNow - 1000)
		truncated, err := stream.Read(t.Context(), "bogus", floor)
		if err != nil {
			t.Fatalf("Read from an unknown cursor with a young floor: %v", err)
		}
		wantCursor := position{at: fakeNow - 1000}.String()
		if !truncated.Truncated || len(truncated.Events) != 0 || truncated.Cursor != wantCursor {
			t.Fatalf("Read from an unknown cursor with a young floor = %+v, want a truncated empty page at %s", truncated, wantCursor)
		}
		continued, err := stream.Read(t.Context(), truncated.Cursor, floor)
		if err != nil {
			t.Fatalf("Read from the young cursor: %v", err)
		}
		if continued.Truncated || len(continued.Events) != 0 || continued.Cursor != wantCursor {
			t.Fatalf("Read from the young cursor = %+v, want an untruncated empty page at %s", continued, wantCursor)
		}
		fakeNow += 2000
		page, err := stream.Read(t.Context(), continued.Cursor, floor)
		if err != nil {
			t.Fatalf("Read after the young message became old enough: %v", err)
		}
		if page.Truncated || len(page.Events) != 1 || page.Events[0].ID != eventUUID(41) {
			t.Errorf("Read after the young message became old enough = %+v, want only that message", page)
		}
		return nil
	})
}

// TestCreatedIgnoresMalformedSignals checks that a created payload without string
// tenant_id and recipient_user_id wakes nobody and does not panic.
func TestCreatedIgnoresMalformedSignals(t *testing.T) {
	registry := &eventRegistry{}
	bus := &recordingBus{}
	eventHost(t, withRegistry(host{extra: []core.Module{
		standIn("stand-in.bus", bus, (*event.Bus)(nil)),
	}}, registry)).drive(t, func(_ context.Context, _ *core.Registry) error {
		source := messageSourceOf(t, registry)
		source.delay = 0
		subs := bus.subscriptions()
		if len(subs) != 1 {
			t.Fatalf("the inbox made %d subscriptions, want 1", len(subs))
		}
		handler := subs[0].handler
		stream := mustOpen(t, source, events.Caller{Account: "user-1", Tenant: "acme"}, `{}`)
		changed := stream.Changed()
		payloads := []any{
			nil,
			"not an object",
			[]any{1, 2},
			map[string]any{},
			map[string]any{"tenant_id": "acme"},
			map[string]any{"recipient_user_id": "user-1"},
			map[string]any{"tenant_id": 7, "recipient_user_id": "user-1"},
			map[string]any{"tenant_id": "acme", "recipient_user_id": 7},
			map[string]any{"tenant_id": "acme", "recipient_user_id": nil},
			map[string]any{"tenant_id": "", "recipient_user_id": "user-1"},
		}
		for _, payload := range payloads {
			if err := handler(t.Context(), event.Event{Type: EventInboxCreated, Payload: payload}); err != nil {
				t.Errorf("the created handler rejected payload %v: %v", payload, err)
			}
			if wakeIsClosed(changed) {
				t.Fatalf("payload %v woke the subscription", payload)
			}
		}
		if got := wakeRegistered(&source.wakers); got != 1 {
			t.Errorf("the registry holds %d wakers after malformed signals, want 1", got)
		}
		valid := map[string]any{"tenant_id": "acme", "recipient_user_id": "user-1"}
		if err := handler(t.Context(), event.Event{Type: EventInboxCreated, Payload: valid}); err != nil {
			t.Fatalf("the created handler rejected a valid payload: %v", err)
		}
		if !wakeIsClosed(changed) {
			t.Error("a valid created payload did not wake the subscription")
		}
		return nil
	})
}

// TestMessageSourceUsesTwoSeconds checks the production wake delay.
func TestMessageSourceUsesTwoSeconds(t *testing.T) {
	registry := &eventRegistry{}
	eventHost(t, withRegistry(host{}, registry)).drive(t, func(_ context.Context, _ *core.Registry) error {
		if delay := messageSourceOf(t, registry).delay; delay != 2*time.Second {
			t.Errorf("production delay is %v, want 2s", delay)
		}
		return nil
	})
}

// TestThePackageDependencyClosure checks that the inbox depends on pkg/mcp/events
// and on neither pkg/mcp nor the MCP Go SDK.
func TestThePackageDependencyClosure(t *testing.T) {
	out, err := exec.Command("go", "list", "-deps", ".").CombinedOutput()
	if err != nil {
		t.Fatalf("go list -deps failed: %v\n%s", err, out)
	}
	const eventsPackage = "github.com/vislake/speed/pkg/mcp/events"
	reached := map[string]bool{}
	for line := range strings.SplitSeq(strings.TrimSpace(string(out)), "\n") {
		if pkg := strings.TrimSpace(line); pkg != "" {
			reached[pkg] = true
		}
	}
	if !reached[eventsPackage] {
		t.Errorf("the dependency closure does not contain %s", eventsPackage)
	}
	if reached["github.com/vislake/speed/pkg/mcp"] {
		t.Error("the dependency closure contains github.com/vislake/speed/pkg/mcp")
	}
	for pkg := range reached {
		if strings.HasPrefix(pkg, "github.com/modelcontextprotocol/go-sdk") {
			t.Errorf("the dependency closure contains %s", pkg)
		}
		if strings.HasPrefix(pkg, "github.com/vislake/speed/pkg/mcp/") && pkg != eventsPackage {
			t.Errorf("the dependency closure contains %s", pkg)
		}
	}
}
