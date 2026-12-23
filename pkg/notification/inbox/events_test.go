package inbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os/exec"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/authn/authntest"
	"github.com/vislake/speed/pkg/changelog"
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

func eventSourceOf(t *testing.T, registry *eventRegistry) events.Source {
	t.Helper()
	return registry.sourceOf(t, messageCreatedType.Name)
}

func mustOpen(t *testing.T, source events.Source, caller events.Caller, arguments string) events.Stream {
	t.Helper()
	stream, err := source.Open(t.Context(), caller, json.RawMessage(arguments))
	if err != nil {
		t.Fatalf("opening the subscription: %v", err)
	}
	t.Cleanup(stream.Close)
	return stream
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

// writeAt writes a message at the given instant, so a case can steer its
// expiry without changing the real clock the match uses.
func writeAt(t *testing.T, in notification.Inbox, s *inboxStore, ctx context.Context, at time.Time, recipient string, m notification.Message, key string) notification.Message {
	t.Helper()
	previous := s.now
	s.now = func() time.Time { return at }
	defer func() { s.now = previous }()
	written, err := in.Write(ctx, recipient, m, key)
	if err != nil {
		t.Fatalf("writing %s: %v", key, err)
	}
	return written
}

func appendInboxRecord(t *testing.T, s *inboxStore, rec changelog.Record) int64 {
	t.Helper()
	var pos int64
	err := s.handle.WithContext(t.Context()).Transaction(func(tx *gorm.DB) error {
		var appendErr error
		pos, appendErr = s.changes.Append(tx, ChangeStream, rec)
		return appendErr
	})
	if err != nil {
		t.Fatalf("appending a change-log record: %v", err)
	}
	return pos
}

func appendHiddenRecords(t *testing.T, s *inboxStore, n int) {
	t.Helper()
	err := s.handle.WithContext(t.Context()).Transaction(func(tx *gorm.DB) error {
		for i := 0; i < n; i++ {
			if _, appendErr := s.changes.Append(tx, ChangeStream, changelog.Record{
				Kind:   EventInboxCreated,
				Key:    fmt.Sprintf("hidden-%d", i),
				Tenant: "acme",
				Data:   json.RawMessage(`{"recipient_user_id":"someone-else"}`),
			}); appendErr != nil {
				return appendErr
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("appending hidden records: %v", err)
	}
}

func countRowReads(t *testing.T, s *inboxStore) *atomic.Int64 {
	t.Helper()
	var count atomic.Int64
	const name = "test:count-inbox-row-reads"
	if err := s.handle.Callback().Query().After("gorm:query").Register(name, func(tx *gorm.DB) {
		if strings.Contains(tx.Statement.SQL.String(), tableName) {
			count.Add(1)
		}
	}); err != nil {
		t.Fatalf("registering the row-read counter: %v", err)
	}
	t.Cleanup(func() { _ = s.handle.Callback().Query().Remove(name) })
	return &count
}

func eventIDs(evts []events.Event) []string {
	out := make([]string, len(evts))
	for i, ev := range evts {
		out[i] = ev.ID
	}
	return out
}

// TestTheModuleStartsWithoutTheEventRegistry checks that without events.Registry
// the inbox still starts and subscribes to nothing.
func TestTheModuleStartsWithoutTheEventRegistry(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		bus := &recordingBus{}
		assembly := e.on(t, host{extra: []core.Module{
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
	})
}

// TestWireRegistersTheAdaptedSource checks that the inbox registers the
// change-log event source and subscribes nothing to the bus.
func TestWireRegistersTheAdaptedSource(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		registry := &eventRegistry{}
		bus := &recordingBus{}
		assembly := e.on(t, withRegistry(host{extra: []core.Module{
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
		if subs := bus.subscriptions(); len(subs) != 0 {
			t.Errorf("the inbox subscribed to the bus %v, want no subscription", subs)
		}
	})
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
	for _, phrase := range []string{"transaction that wrote it commits", "group", "params", "organization", "inbox"} {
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

// TestInitRefusesTheRegistryWithoutTheChangeLog checks that the MCP event
// registry with no change log fails startup naming the missing capability, and
// that both absent start cleanly.
func TestInitRefusesTheRegistryWithoutTheChangeLog(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		t.Run("registry without change log", func(t *testing.T) {
			registry := &eventRegistry{}
			assembly := e.on(t, withRegistry(host{withoutChangelog: true}, registry))
			err := assembly.driveErr(t, nil)
			if !errors.Is(err, core.ErrMissingProvider) {
				t.Fatalf("the start ended with %v, want core.ErrMissingProvider", err)
			}
			if err == nil || !strings.Contains(err.Error(), "(*changelog.Log)(nil)") ||
				!strings.Contains(err.Error(), "reads by change-log position") {
				t.Errorf("the failure does not name (*changelog.Log)(nil) and the change-log position: %v", err)
			}
			if got := len(registry.entries()); got != 0 {
				t.Errorf("the refused start registered %d sources, want none", got)
			}
		})
		t.Run("both absent", func(t *testing.T) {
			assembly := e.on(t, host{withoutChangelog: true})
			if err := assembly.driveErr(t, func(_ context.Context, reg *core.Registry) error {
				if inboxOf(t, reg) == nil {
					t.Error("the inbox was not delivered with neither the registry nor the change log")
				}
				return nil
			}); err != nil {
				t.Fatalf("the start failed with neither the registry nor the change log: %v", err)
			}
		})
	})
}

// TestOpenRefusesBadArgumentsAndIncompleteCallers checks argument decoding and
// the refusal of an empty account or tenant.
func TestOpenRefusesBadArgumentsAndIncompleteCallers(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		registry := &eventRegistry{}
		e.on(t, withRegistry(host{}, registry)).drive(t, func(_ context.Context, _ *core.Registry) error {
			source := eventSourceOf(t, registry)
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
	})
}

// TestTheEventPayloadMatchesTheListingWithoutReadAt checks that an event's
// payload is the listing route's JSON for the same message without read_at,
// with params both present and null, and that its time is the record's append
// time.
func TestTheEventPayloadMatchesTheListingWithoutReadAt(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		registry := &eventRegistry{}
		e.on(t, withRegistry(host{}, registry)).drive(t, func(_ context.Context, reg *core.Registry) error {
			s := product(t, reg)
			in := inboxOf(t, reg)
			ctx := tenantCtx(t, reg, "acme")
			first := writeAt(t, in, s, ctx, time.Now(), "user-1", notification.Message{
				TypeKey: "billing.invoice_paid", Group: "billing", Title: "Invoice due",
				Body: "Invoice due at {when}", Params: map[string]any{"when": "2026-01-01T00:00:00Z"},
				Link: "/invoices/1",
			}, "payload-1")
			second := writeAt(t, in, s, ctx, time.Now(), "user-1", notification.Message{
				TypeKey: "billing.invoice_paid", Group: "billing", Title: "Plain",
				Body: "No parameters", Link: "",
			}, "payload-2")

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

			entries := changelogEntries(t, s)
			if len(entries) != 2 {
				t.Fatalf("the change log holds %d records, want 2", len(entries))
			}
			source := eventSourceOf(t, registry)
			stream := mustOpen(t, source, events.Caller{Account: "user-1", Tenant: "acme"}, `{}`)
			page, err := stream.Read(t.Context(), "0", time.Time{})
			if err != nil {
				t.Fatalf("Read: %v", err)
			}
			if page.Truncated || page.More {
				t.Errorf("page is truncated=%v more=%v, want neither", page.Truncated, page.More)
			}
			if page.Cursor != "2" {
				t.Errorf("page cursor is %q, want 2", page.Cursor)
			}
			if len(page.Events) != 2 {
				t.Fatalf("Read gave %d events, want 2", len(page.Events))
			}
			for i, ev := range page.Events {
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
				if wantCursor := fmt.Sprintf("%d", i+1); ev.Cursor != wantCursor {
					t.Errorf("event cursor = %q, want %s", ev.Cursor, wantCursor)
				}
				if !ev.Time.Equal(entries[i].At) {
					t.Errorf("event time = %v, want the record's append time %v", ev.Time, entries[i].At)
				}
				switch ev.ID {
				case first.ID:
					if _, ok := got["params"].(map[string]any); !ok {
						t.Errorf("params = %v, want an object", got["params"])
					}
				case second.ID:
					if got["params"] != nil {
						t.Errorf("params = %v, want null", got["params"])
					}
				default:
					t.Errorf("unexpected event id %s", ev.ID)
				}
			}
			return nil
		})
	})
}

// TestMessagesAreGivenInCommitOrderNotWriteTimeOrder checks that a message
// written earlier but committed later still reaches an open subscription after
// the one committed first, without truncation.
func TestMessagesAreGivenInCommitOrderNotWriteTimeOrder(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		registry := &eventRegistry{}
		e.on(t, withRegistry(host{}, registry)).drive(t, func(_ context.Context, reg *core.Registry) error {
			s := product(t, reg)
			ctx := tenantCtx(t, reg, "acme")
			writer := writerOf(t, reg)
			source := registry.sourceOf(t, messageCreatedType.Name)
			stream, err := source.Open(t.Context(), events.Caller{Account: "user-1", Tenant: "acme"}, json.RawMessage(`{}`))
			if err != nil {
				t.Fatalf("opening the subscription: %v", err)
			}
			t.Cleanup(stream.Close)
			cursor, err := stream.Latest(t.Context())
			if err != nil {
				t.Fatalf("Latest: %v", err)
			}

			now := time.Now()
			s.now = func() time.Time { return now.Add(-5 * time.Second) }
			var bID string
			err = s.handle.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
				m, writeErr := writer.WriteTx(tx, "user-1", sample(), "dedupe-b")
				bID = m.ID
				return writeErr
			})
			if err != nil {
				t.Fatalf("committing B: %v", err)
			}
			first, err := stream.Read(t.Context(), cursor, time.Time{})
			if err != nil {
				t.Fatalf("Read after B: %v", err)
			}
			if first.Truncated || len(first.Events) != 1 || first.Events[0].ID != bID {
				t.Fatalf("Read after B = %+v, want B without truncation", first)
			}
			cursor = first.Cursor

			s.now = func() time.Time { return now.Add(-10 * time.Second) }
			var aID string
			err = s.handle.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
				m, writeErr := writer.WriteTx(tx, "user-1", sample(), "dedupe-a")
				aID = m.ID
				return writeErr
			})
			if err != nil {
				t.Fatalf("committing A: %v", err)
			}
			second, err := stream.Read(t.Context(), cursor, time.Time{})
			if err != nil {
				t.Fatalf("Read after A: %v", err)
			}
			if second.Truncated || len(second.Events) != 1 || second.Events[0].ID != aID {
				t.Fatalf("Read after A = %+v, want A without truncation after B", second)
			}
			cursor = second.Cursor
			again, err := stream.Read(t.Context(), cursor, time.Time{})
			if err != nil {
				t.Fatalf("Read after A again: %v", err)
			}
			if again.Truncated || len(again.Events) != 0 || again.More {
				t.Errorf("Read after A again = %+v, want no events", again)
			}
			return nil
		})
	})
}

// TestMatchFiltersRecordsBeforeReadingRows checks that a record of another
// tenant, recipient or kind issues no row statement, and that another group's
// row, an expired row and a deleted row are skipped with the cursor moved past
// them.
func TestMatchFiltersRecordsBeforeReadingRows(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		registry := &eventRegistry{}
		e.on(t, withRegistry(host{}, registry)).drive(t, func(_ context.Context, reg *core.Registry) error {
			s := product(t, reg)
			in := inboxOf(t, reg)
			acme := tenantCtx(t, reg, "acme")
			globex := tenantCtx(t, reg, "globex")

			writeAt(t, in, s, globex, time.Now(), "user-1", notification.Message{TypeKey: "t", Group: "billing"}, "globex-row")
			writeAt(t, in, s, acme, time.Now(), "user-2", notification.Message{TypeKey: "t", Group: "billing"}, "other-recipient")
			matching := writeAt(t, in, s, acme, time.Now(), "user-1", notification.Message{TypeKey: "t", Group: "billing"}, "matching")
			security := writeAt(t, in, s, acme, time.Now(), "user-1", notification.Message{TypeKey: "t", Group: "security"}, "security")
			now := time.Now()
			expires := now.Add(-time.Hour)
			writeAt(t, in, s, acme, now.Add(-2*time.Hour), "user-1", notification.Message{
				TypeKey: "t", Group: "billing", ExpiresAt: &expires,
			}, "expired-row")
			deleted := writeAt(t, in, s, acme, time.Now(), "user-1", notification.Message{TypeKey: "t", Group: "billing"}, "deleted-row")
			if err := s.handle.WithContext(acme).Exec("DELETE FROM "+tableName+" WHERE id = ?", deleted.ID).Error; err != nil {
				t.Fatalf("deleting the row: %v", err)
			}
			appendInboxRecord(t, s, changelog.Record{
				Kind:   "notification.inbox.other",
				Key:    matching.ID,
				Tenant: "acme",
				Data:   json.RawMessage(`{"recipient_user_id":"user-1"}`),
			})

			readCount := countRowReads(t, s)
			source := eventSourceOf(t, registry)
			stream := mustOpen(t, source, events.Caller{Account: "user-1", Tenant: "acme"}, `{"group":"billing"}`)
			page, err := stream.Read(t.Context(), "0", time.Time{})
			if err != nil {
				t.Fatalf("Read: %v", err)
			}
			if page.Truncated || page.More {
				t.Errorf("page is truncated=%v more=%v, want neither", page.Truncated, page.More)
			}
			if got := eventIDs(page.Events); len(got) != 1 || got[0] != matching.ID {
				t.Errorf("events are %v, want only the matching billing message %s", got, matching.ID)
			}
			if page.Cursor != "7" {
				t.Errorf("cursor is %q, want 7 past every filtered record", page.Cursor)
			}
			if got := readCount.Load(); got != 4 {
				t.Errorf("issued %d row statements, want 4 for the tenant-and-recipient-matching records", got)
			}

			all := mustOpen(t, source, events.Caller{Account: "user-1", Tenant: "acme"}, `{}`)
			allPage, err := all.Read(t.Context(), "0", time.Time{})
			if err != nil {
				t.Fatalf("Read without a group: %v", err)
			}
			if allPage.Truncated || len(allPage.Events) != 2 ||
				allPage.Events[0].ID != matching.ID || allPage.Events[1].ID != security.ID {
				t.Errorf("unfiltered Read = %+v, want the billing and security messages", allPage)
			}
			if allPage.Cursor != "7" {
				t.Errorf("unfiltered cursor is %q, want 7", allPage.Cursor)
			}
			return nil
		})
	})
}

// TestCanonicalCursorsReadAndOtherCursorsTruncate checks that "0" and "42"
// read, and that malformed, old-format and ahead cursors answer a truncated
// page at the floor.
func TestCanonicalCursorsReadAndOtherCursorsTruncate(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		registry := &eventRegistry{}
		e.on(t, withRegistry(host{}, registry)).drive(t, func(_ context.Context, reg *core.Registry) error {
			s := product(t, reg)
			in := inboxOf(t, reg)
			acme := tenantCtx(t, reg, "acme")
			appendHiddenRecords(t, s, 42)
			written := writeAt(t, in, s, acme, time.Now(), "user-1", notification.Message{
				TypeKey: "billing.invoice_paid", Group: "billing", Title: "Forty-three",
			}, "cursor-row")

			source := eventSourceOf(t, registry)
			stream := mustOpen(t, source, events.Caller{Account: "user-1", Tenant: "acme"}, `{}`)
			latest, err := stream.Latest(t.Context())
			if err != nil {
				t.Fatalf("Latest: %v", err)
			}
			if latest != "43" {
				t.Fatalf("Latest = %q, want 43", latest)
			}
			for _, cursor := range []string{"0", "42"} {
				page, err := stream.Read(t.Context(), cursor, time.Time{})
				if err != nil {
					t.Fatalf("Read(%q): %v", cursor, err)
				}
				if page.Truncated || page.More || len(page.Events) != 1 || page.Events[0].ID != written.ID || page.Cursor != "43" {
					t.Errorf("Read(%q) = %+v, want the written event at 43 without truncation", cursor, page)
				}
			}
			unknown := []string{
				"",
				"-1",
				"01",
				"1:",
				"1700000000000:" + eventUUID(1),
				"44",
			}
			for _, cursor := range unknown {
				page, err := stream.Read(t.Context(), cursor, time.Time{})
				if err != nil {
					t.Fatalf("Read(%q): %v", cursor, err)
				}
				if !page.Truncated || len(page.Events) != 0 || page.Cursor != "0" {
					t.Errorf("Read(%q) = %+v, want a truncated empty page at 0", cursor, page)
				}
				continued, err := stream.Read(t.Context(), page.Cursor, time.Time{})
				if err != nil {
					t.Fatalf("Read after truncation at %q: %v", cursor, err)
				}
				if continued.Truncated || len(continued.Events) != 1 || continued.Events[0].ID != written.ID {
					t.Errorf("Read from 0 after %q = %+v, want the written event without truncation", cursor, continued)
				}
			}
			return nil
		})
	})
}

// TestACommittedWriteWakesAnOpenSubscriptionWithoutABus checks that with no
// bus assembled a committed Write closes an open subscription's Changed
// channel within a bounded wait.
func TestACommittedWriteWakesAnOpenSubscriptionWithoutABus(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		registry := &eventRegistry{}
		e.on(t, withRegistry(host{}, registry)).drive(t, func(_ context.Context, reg *core.Registry) error {
			s := product(t, reg)
			in := inboxOf(t, reg)
			acme := tenantCtx(t, reg, "acme")
			if s.bus != nil {
				t.Fatal("a bus was assembled, want none for this case")
			}
			source := eventSourceOf(t, registry)
			stream := mustOpen(t, source, events.Caller{Account: "user-1", Tenant: "acme"}, `{}`)
			changed := stream.Changed()
			select {
			case <-changed:
				t.Fatal("Changed is closed before any write")
			default:
			}
			writeAt(t, in, s, acme, time.Now(), "user-1", notification.Message{TypeKey: "t", Title: "Wake"}, "wake-without-bus")
			waitClosed(t, changed, "the wake of a committed write")
			return nil
		})
	})
}

// TestWriteTxHeldTransactionOrdersBeforeWaitingWrite checks that a WriteTx
// transaction held past two seconds of the store clock commits before a Write
// waiting behind it, and an open subscription receives both once in order
// without truncation.
func TestWriteTxHeldTransactionOrdersBeforeWaitingWrite(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		registry := &eventRegistry{}
		e.on(t, withRegistry(host{}, registry)).drive(t, func(_ context.Context, reg *core.Registry) error {
			s := product(t, reg)
			in := inboxOf(t, reg)
			writer := writerOf(t, reg)
			acme := tenantCtx(t, reg, "acme")
			source := eventSourceOf(t, registry)
			stream := mustOpen(t, source, events.Caller{Account: "user-1", Tenant: "acme"}, `{}`)

			var clock atomic.Int64
			clock.Store(time.Now().UnixMilli())
			s.now = func() time.Time { return time.UnixMilli(clock.Load()) }

			wroteTx := make(chan notification.Message, 1)
			release := make(chan struct{})
			txDone := make(chan error, 1)
			go func() {
				var msg notification.Message
				err := s.handle.WithContext(acme).Transaction(func(tx *gorm.DB) error {
					var writeErr error
					msg, writeErr = writer.WriteTx(tx, "user-1", sample(), "held-key")
					if writeErr != nil {
						return writeErr
					}
					wroteTx <- msg
					<-release
					return nil
				})
				txDone <- err
			}()
			bounded := coretest.Scale(5 * time.Second)
			var txMsg notification.Message
			select {
			case txMsg = <-wroteTx:
			case <-time.After(bounded):
				t.Fatal("timed out waiting for WriteTx to write")
			}

			writeStarted := make(chan struct{})
			writeDone := make(chan error, 1)
			var writeMsg notification.Message
			go func() {
				close(writeStarted)
				msg, err := in.Write(acme, "user-1", notification.Message{TypeKey: "t", Title: "Waiting"}, "waiting-key")
				writeMsg = msg
				writeDone <- err
			}()
			select {
			case <-writeStarted:
			case <-time.After(bounded):
				t.Fatal("timed out waiting for the waiting Write to start")
			}
			select {
			case err := <-writeDone:
				t.Fatalf("Write finished while the WriteTx transaction was open: %v", err)
			case <-time.After(coretest.Scale(100 * time.Millisecond)):
			}

			before, err := stream.Read(t.Context(), "0", time.Time{})
			if err != nil {
				t.Fatalf("Read while the transaction is held: %v", err)
			}
			if before.Truncated || len(before.Events) != 0 {
				t.Errorf("Read while held = %+v, want no events and no truncation", before)
			}
			clock.Add((2*time.Second + 100*time.Millisecond).Milliseconds())
			close(release)

			select {
			case commitErr := <-txDone:
				if commitErr != nil {
					t.Fatalf("committing the WriteTx transaction: %v", commitErr)
				}
			case <-time.After(bounded):
				t.Fatal("timed out waiting for the WriteTx transaction to commit")
			}
			select {
			case waitErr := <-writeDone:
				if waitErr != nil {
					t.Fatalf("the waiting Write: %v", waitErr)
				}
			case <-time.After(bounded):
				t.Fatal("timed out waiting for the waiting Write to commit")
			}

			page, err := stream.Read(t.Context(), "0", time.Time{})
			if err != nil {
				t.Fatalf("Read after both commit: %v", err)
			}
			if page.Truncated || page.More {
				t.Errorf("page is truncated=%v more=%v, want neither", page.Truncated, page.More)
			}
			if len(page.Events) != 2 || page.Events[0].ID != txMsg.ID || page.Events[1].ID != writeMsg.ID {
				t.Fatalf("events are %v, want %s then %s", eventIDs(page.Events), txMsg.ID, writeMsg.ID)
			}
			if page.Events[0].Cursor != "1" || page.Events[1].Cursor != "2" || page.Cursor != "2" {
				t.Errorf("cursors are %q and %q at %q, want 1, 2 at 2",
					page.Events[0].Cursor, page.Events[1].Cursor, page.Cursor)
			}
			again, err := stream.Read(t.Context(), page.Cursor, time.Time{})
			if err != nil {
				t.Fatalf("Read after both events: %v", err)
			}
			if again.Truncated || len(again.Events) != 0 {
				t.Errorf("Read after both events = %+v, want none", again)
			}
			return nil
		})
	})
}

// TestReadFailsForADisabledTenant checks that disabling the tenant during a
// subscription makes Read fail through the match.
func TestReadFailsForADisabledTenant(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		registry := &eventRegistry{}
		e.on(t, withRegistry(host{}, registry)).drive(t, func(_ context.Context, reg *core.Registry) error {
			s := product(t, reg)
			in := inboxOf(t, reg)
			acme := tenantCtx(t, reg, "acme")
			writeAt(t, in, s, acme, time.Now(), "user-1", notification.Message{TypeKey: "t"}, "disabled-tenant")
			source := eventSourceOf(t, registry)
			stream := mustOpen(t, source, events.Caller{Account: "user-1", Tenant: "acme"}, `{}`)
			roster, err := core.Resolve[tenant.Catalog](reg)
			if err != nil {
				t.Fatalf("resolving the tenant roster: %v", err)
			}
			if err := roster.SetStatus(t.Context(), tenant.ID("acme"), tenant.StatusDisabled); err != nil {
				t.Fatalf("disabling the tenant: %v", err)
			}
			if _, err := stream.Read(t.Context(), "0", time.Time{}); err == nil {
				t.Error("Read succeeded for a disabled tenant")
			} else if errors.Is(err, events.ErrEnded) || errors.Is(err, events.ErrInvalidArguments) {
				t.Errorf("Read returned %v, want a temporary failure", err)
			}
			return nil
		})
	})
}

// TestCursorContinuesInASecondAssembly checks that a cursor from one assembly
// reads the later messages in a second assembly over the same database.
func TestCursorContinuesInASecondAssembly(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		firstRegistry := &eventRegistry{}
		firstHost := e.on(t, host{extra: []core.Module{eventsModule(firstRegistry)}})
		var cursor, firstID string
		firstHost.drive(t, func(_ context.Context, reg *core.Registry) error {
			s := product(t, reg)
			acme := tenantCtx(t, reg, "acme")
			written := writeAt(t, inboxOf(t, reg), s, acme, time.Now(), "user-1",
				notification.Message{TypeKey: "t"}, "first-assembly")
			firstID = written.ID
			source := eventSourceOf(t, firstRegistry)
			stream := mustOpen(t, source, events.Caller{Account: "user-1", Tenant: "acme"}, `{}`)
			page, err := stream.Read(t.Context(), "0", time.Time{})
			if err != nil {
				t.Fatalf("first assembly Read: %v", err)
			}
			if len(page.Events) != 1 || page.Events[0].ID != firstID || page.Cursor != "1" {
				t.Fatalf("first assembly Read = %+v, want only %s at 1", page, firstID)
			}
			cursor = page.Cursor
			return nil
		})
		secondRegistry := &eventRegistry{}
		secondHost := firstHost
		secondHost.extra = []core.Module{eventsModule(secondRegistry)}
		secondHost.drive(t, func(_ context.Context, reg *core.Registry) error {
			s := product(t, reg)
			acme := tenantCtx(t, reg, "acme")
			written := writeAt(t, inboxOf(t, reg), s, acme, time.Now(), "user-1",
				notification.Message{TypeKey: "t"}, "second-assembly")
			source := eventSourceOf(t, secondRegistry)
			stream := mustOpen(t, source, events.Caller{Account: "user-1", Tenant: "acme"}, `{}`)
			page, err := stream.Read(t.Context(), cursor, time.Time{})
			if err != nil {
				t.Fatalf("second assembly Read: %v", err)
			}
			if len(page.Events) != 1 || page.Events[0].ID != written.ID || page.Cursor != "2" {
				t.Errorf("second assembly Read = %+v, want only %s at 2", page, written.ID)
			}
			return nil
		})
	})
}

// TestReadReportsMoreAndTheNextReadGivesTheRest checks that a stream reports
// More on a page that leaves matching messages behind and that the next read
// gives them.
func TestReadReportsMoreAndTheNextReadGivesTheRest(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		registry := &eventRegistry{}
		e.on(t, withRegistry(host{}, registry)).drive(t, func(_ context.Context, reg *core.Registry) error {
			s := product(t, reg)
			in := inboxOf(t, reg)
			acme := tenantCtx(t, reg, "acme")
			const total = 150
			ids := make([]string, total)
			for i := 0; i < total; i++ {
				written := writeAt(t, in, s, acme, time.Now(), "user-1",
					notification.Message{TypeKey: "t", Title: fmt.Sprintf("m%d", i)},
					fmt.Sprintf("paging-%d", i))
				ids[i] = written.ID
			}
			source := eventSourceOf(t, registry)
			stream := mustOpen(t, source, events.Caller{Account: "user-1", Tenant: "acme"}, `{}`)
			first, err := stream.Read(t.Context(), "0", time.Time{})
			if err != nil {
				t.Fatalf("first Read: %v", err)
			}
			if !first.More || first.Truncated || len(first.Events) != 100 {
				t.Fatalf("first Read has %d events, more=%v, truncated=%v; want 100 events and More",
					len(first.Events), first.More, first.Truncated)
			}
			if want := first.Events[len(first.Events)-1].Cursor; first.Cursor != want || want != "100" {
				t.Errorf("first page cursor = %q, want %q and 100", first.Cursor, want)
			}
			second, err := stream.Read(t.Context(), first.Cursor, time.Time{})
			if err != nil {
				t.Fatalf("second Read: %v", err)
			}
			if second.More || second.Truncated || len(second.Events) != total-100 {
				t.Fatalf("second Read has %d events, more=%v, truncated=%v; want %d events and no More",
					len(second.Events), second.More, second.Truncated, total-100)
			}
			if second.Events[0].ID != ids[100] {
				t.Errorf("second page starts at %s, want %s", second.Events[0].ID, ids[100])
			}
			return nil
		})
	})
}

// TestReadGivesAReadMessageLikeAnUnreadOne checks that a message already marked
// read is given like an unread one, without read_at in its payload.
func TestReadGivesAReadMessageLikeAnUnreadOne(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		registry := &eventRegistry{}
		e.on(t, withRegistry(host{}, registry)).drive(t, func(_ context.Context, reg *core.Registry) error {
			s := product(t, reg)
			in := inboxOf(t, reg)
			acme := tenantCtx(t, reg, "acme")
			read := writeAt(t, in, s, acme, time.Now(), "user-1", notification.Message{
				TypeKey: "t", Group: "g", Title: "Already read", Body: "Read before the subscription",
			}, "read-message")
			unread := writeAt(t, in, s, acme, time.Now(), "user-1", notification.Message{
				TypeKey: "t", Group: "g", Title: "Unread", Body: "Not read yet",
			}, "unread-message")
			if err := in.MarkRead(acme, "user-1", read.ID); err != nil {
				t.Fatalf("MarkRead: %v", err)
			}
			source := eventSourceOf(t, registry)
			stream := mustOpen(t, source, events.Caller{Account: "user-1", Tenant: "acme"}, `{}`)
			page, err := stream.Read(t.Context(), "0", time.Time{})
			if err != nil {
				t.Fatalf("Read: %v", err)
			}
			if len(page.Events) != 2 || page.Events[0].ID != read.ID || page.Events[1].ID != unread.ID {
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
				if ev.ID == read.ID && got["title"] != "Already read" {
					t.Errorf("the read message's payload title = %v, want Already read", got["title"])
				}
			}
			return nil
		})
	})
}

// TestSingleConnectionPoolServesReads checks that a row shown on SQLite with
// one connection completes: the log transaction has ended before Match reads
// the row.
func TestSingleConnectionPoolServesReads(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		registry := &eventRegistry{}
		h := withRegistry(host{databaseItems: map[string]any{
			"max-open-conns": 1,
			"max-idle-conns": 1,
		}}, registry)
		e.on(t, h).drive(t, func(_ context.Context, reg *core.Registry) error {
			s := product(t, reg)
			in := inboxOf(t, reg)
			acme := tenantCtx(t, reg, "acme")
			written := writeAt(t, in, s, acme, time.Now(), "user-1",
				notification.Message{TypeKey: "t", Title: "One connection"}, "single-conn")
			source := eventSourceOf(t, registry)
			stream := mustOpen(t, source, events.Caller{Account: "user-1", Tenant: "acme"}, `{}`)
			ctx, cancel := context.WithTimeout(t.Context(), coretest.Scale(5*time.Second))
			defer cancel()
			page, err := stream.Read(ctx, "0", time.Time{})
			if err != nil {
				t.Fatalf("Read on one connection: %v", err)
			}
			if len(page.Events) != 1 || page.Events[0].ID != written.ID {
				t.Errorf("Read on one connection = %+v, want only %s", page, written.ID)
			}
			return nil
		})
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
