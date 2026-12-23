package inbox

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/authn/authntest"
	"github.com/vislake/speed/pkg/changelog"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/event"
	"github.com/vislake/speed/pkg/notification"
)

func sample() notification.Message {
	return notification.Message{
		TypeKey: "billing.invoice_paid",
		Group:   "billing",
		Title:   "Invoice paid",
		Body:    "Your invoice was paid.",
		Params:  map[string]any{"invoice": "INV-1", "amount": float64(42)},
		Link:    "/invoices/INV-1",
	}
}

func writeOne(t *testing.T, in notification.Inbox, ctx context.Context, recipient, dedupeKey string) notification.Message {
	t.Helper()
	m, err := in.Write(ctx, recipient, sample(), dedupeKey)
	if err != nil {
		t.Errorf("writing the message: %v", err)
	}
	return m
}

// Writing a message lands one row and one created event; the same dedupe key
// again returns that row and publishes nothing.
func TestWriteIsIdempotentOnTheDedupeKey(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		sink := &sink{}
		e.on(t, host{bus: true, extra: []core.Module{sink.module()}}).drive(t, func(_ context.Context, reg *core.Registry) error {
			in := inboxOf(t, reg)
			s := product(t, reg)
			ctx := tenantCtx(t, reg, "acme")

			first := writeOne(t, in, ctx, "user-1", "key-1")
			if first.ID == "" {
				t.Errorf("the written message carries no identifier")
			}
			if first.TypeKey != "billing.invoice_paid" || first.Group != "billing" {
				t.Errorf("the written message is %+v, want the type and group of the sample", first)
			}
			if first.ReadAt != nil {
				t.Errorf("a freshly written message reads as read at %v", first.ReadAt)
			}

			second := writeOne(t, in, ctx, "user-1", "key-1")
			if second.ID != first.ID {
				t.Errorf("repeating the dedupe key returned %s, want the row already there %s", second.ID, first.ID)
			}
			if n := rowCount(t, s); n != 1 {
				t.Errorf("the table holds %d rows, want the one message", n)
			}
			if got := len(sink.events()); got != 1 {
				t.Errorf("the bus carries %d created events, want one", got)
			}
			if entries := changelogEntries(t, s); len(entries) != 1 {
				t.Errorf("the change log holds %d records, want one", len(entries))
			}
			return nil
		})
	})
}

// TestWriteLandsItsRowAndChangeLogRecordTogether checks that a write lands its
// row and one change-log record with the ruled fields, and publishes its event
// after the commit.
func TestWriteLandsItsRowAndChangeLogRecordTogether(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		sink := &sink{}
		e.on(t, host{bus: true, extra: []core.Module{sink.module()}}).drive(t, func(_ context.Context, reg *core.Registry) error {
			s := product(t, reg)
			ctx := tenantCtx(t, reg, "acme")
			m := writeOne(t, inboxOf(t, reg), ctx, "user-1", "key-1")

			if n := rowCount(t, s); n != 1 {
				t.Errorf("the table holds %d rows, want the one message", n)
			}
			entries := changelogEntries(t, s)
			if len(entries) != 1 {
				t.Errorf("the change log holds %d records, want one", len(entries))
				return errCaseFailed
			}
			entry := entries[0]
			if entry.Stream != ChangeStream || entry.Kind != EventInboxCreated || entry.Key != m.ID || entry.Tenant != "acme" {
				t.Errorf("the record is %+v, want stream %q kind %q key %q tenant acme",
					entry, ChangeStream, EventInboxCreated, m.ID)
			}
			var payload Created
			if err := json.Unmarshal(entry.Data, &payload); err != nil {
				t.Errorf("decoding the record's data: %v", err)
				return errCaseFailed
			}
			want := Created{MessageID: m.ID, TenantID: "acme", RecipientUserID: "user-1", TypeKey: "billing.invoice_paid"}
			if payload != want {
				t.Errorf("the record's data decodes to %+v, want %+v", payload, want)
			}
			if got := len(sink.events()); got != 1 {
				t.Errorf("the bus carries %d created events, want one", got)
			}
			return nil
		})
	})
}

// TestWriteWithoutAChangeLogAppendsNothing checks that a write with no change
// log assembled lands its row, publishes its event and appends nothing.
func TestWriteWithoutAChangeLogAppendsNothing(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		sink := &sink{}
		e.on(t, host{withoutChangelog: true, bus: true, extra: []core.Module{sink.module()}}).drive(t, func(_ context.Context, reg *core.Registry) error {
			s := product(t, reg)
			if s.changes != nil {
				t.Errorf("the product resolved a change log with none assembled: %v", s.changes)
			}
			m := writeOne(t, inboxOf(t, reg), tenantCtx(t, reg, "acme"), "user-1", "key-1")
			if m.ID == "" {
				t.Error("the written message carries no identifier")
			}
			if n := rowCount(t, s); n != 1 {
				t.Errorf("the table holds %d rows, want the one message", n)
			}
			if got := len(sink.events()); got != 1 {
				t.Errorf("the bus carries %d created events, want one", got)
			}
			return nil
		})
	})
}

// A write whose append fails leaves no row and publishes no event, and the
// failure keeps the change log's sentinel reachable through errors.Is.
func TestWriteRollsBackWhenTheAppendFails(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		sink := &sink{}
		e.on(t, host{bus: true, extra: []core.Module{sink.module()}}).drive(t, func(_ context.Context, reg *core.Registry) error {
			s := product(t, reg)
			failChangelogInserts(t, s, changelog.ErrUnknownStream)
			ctx := tenantCtx(t, reg, "acme")
			if _, err := inboxOf(t, reg).Write(ctx, "user-1", sample(), "key-1"); !errors.Is(err, changelog.ErrUnknownStream) {
				t.Errorf("writing with a failing append gave %v, want a wrapped ErrUnknownStream", err)
			}
			if n := rowCount(t, s); n != 0 {
				t.Errorf("the table holds %d rows, want none after the failed append", n)
			}
			if entries := changelogEntries(t, s); len(entries) != 0 {
				t.Errorf("the change log holds %d committed records, want none", len(entries))
			}
			if latest := latestChangePosition(t, s); latest != 0 {
				t.Errorf("the stream's latest position is %d, want 0", latest)
			}
			if got := len(sink.events()); got != 0 {
				t.Errorf("the bus carries %d created events, want none", got)
			}
			return nil
		})
	})
}

// A write with no event bus in the assembly publishes nothing and lands
// the row exactly as it otherwise would.
func TestWriteLandsTheRowWithoutABus(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		e.on(t, host{}).drive(t, func(_ context.Context, reg *core.Registry) error {
			s := product(t, reg)
			m := writeOne(t, inboxOf(t, reg), tenantCtx(t, reg, "acme"), "user-1", "key-1")
			if m.ID == "" {
				t.Error("the written message carries no identifier")
			}
			if n := rowCount(t, s); n != 1 {
				t.Errorf("the table holds %d rows, want the one message", n)
			}
			return nil
		})
	})
}

// An event the inbox publishes carries the closed set of the payload's fields.
func TestTheCreatedEventCarriesTheClosedPayload(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		sink := &sink{}
		e.on(t, host{bus: true, extra: []core.Module{sink.module()}}).drive(t, func(_ context.Context, reg *core.Registry) error {
			in := inboxOf(t, reg)
			ctx := tenantCtx(t, reg, "acme")
			m := writeOne(t, in, ctx, "user-1", "key-1")

			events := sink.events()
			if len(events) != 1 {
				t.Errorf("the bus carries %d events, want one", len(events))
				return nil
			}
			evt := events[0]
			if evt.Type != EventInboxCreated {
				t.Errorf("the event type is %q, want %q", evt.Type, EventInboxCreated)
			}
			if evt.TenantID != "acme" {
				t.Errorf("the event tenant is %q, want acme", evt.TenantID)
			}
			var payload Created
			if err := event.DecodePayload(evt.Payload, &payload); err != nil {
				t.Errorf("decoding the payload: %v", err)
				return nil
			}
			if payload.MessageID != m.ID || payload.TenantID != "acme" ||
				payload.RecipientUserID != "user-1" || payload.TypeKey != "billing.invoice_paid" {
				t.Errorf("the payload is %+v, want the row's own fields", payload)
			}
			return nil
		})
	})
}

// A write with an empty recipient or an empty dedupe key is refused with
// ErrInvalidRequest and lands nothing.
func TestWriteRefusesAnEmptyRecipientOrDedupeKey(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		e.on(t, host{}).drive(t, func(_ context.Context, reg *core.Registry) error {
			in := inboxOf(t, reg)
			s := product(t, reg)
			ctx := tenantCtx(t, reg, "acme")

			if _, err := in.Write(ctx, "", sample(), "key"); !errors.Is(err, notification.ErrInvalidRequest) {
				t.Errorf("writing to an empty recipient gave %v, want ErrInvalidRequest", err)
			}
			if _, err := in.Write(ctx, "user-1", sample(), ""); !errors.Is(err, notification.ErrInvalidRequest) {
				t.Errorf("writing with an empty dedupe key gave %v, want ErrInvalidRequest", err)
			}
			if n := rowCount(t, s); n != 0 {
				t.Errorf("the table holds %d rows, want none written", n)
			}
			return nil
		})
	})
}

// A write with no tenant in the context lands no row.
func TestWriteWithNoTenantLandsNothing(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		e.on(t, host{}).drive(t, func(_ context.Context, reg *core.Registry) error {
			in := inboxOf(t, reg)
			s := product(t, reg)
			if _, err := in.Write(context.Background(), "user-1", sample(), "key"); err == nil {
				t.Errorf("writing with no tenant in the context succeeded, want a refusal")
			}
			if n := rowCount(t, s); n != 0 {
				t.Errorf("the table holds %d rows, want none written", n)
			}
			return nil
		})
	})
}

// A write with a future expiry stores it in milliseconds, returns it in UTC,
// and the listing carries it while the message is live.
func TestWriteStoresFutureExpiryAndReturnsIt(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		e.on(t, host{}).drive(t, func(_ context.Context, reg *core.Registry) error {
			in := inboxOf(t, reg)
			s := product(t, reg)
			ctx := tenantCtx(t, reg, "acme")

			expires := time.Now().Add(time.Hour)
			m := sample()
			m.ExpiresAt = &expires
			written, err := in.Write(ctx, "user-1", m, "key-1")
			if err != nil {
				t.Errorf("writing a message with an expiry: %v", err)
				return errCaseFailed
			}
			want := time.UnixMilli(expires.UnixMilli()).UTC()
			if written.ExpiresAt == nil || !written.ExpiresAt.Equal(want) || written.ExpiresAt.Location() != time.UTC {
				t.Errorf("the written message carries expiry %v, want %v in UTC", written.ExpiresAt, want)
			}
			stored := rowsOf(t, s)[written.ID]
			if stored.ExpiresAt == nil || *stored.ExpiresAt != expires.UnixMilli() {
				t.Errorf("the stored expires_at is %v, want %d", stored.ExpiresAt, expires.UnixMilli())
			}
			page, err := in.List(ctx, "user-1", notification.ListQuery{})
			if err != nil {
				t.Errorf("listing: %v", err)
				return errCaseFailed
			}
			if len(page.Items) != 1 {
				t.Fatalf("the listing holds %d items, want the written message", len(page.Items))
			}
			if got := page.Items[0].ExpiresAt; got == nil || !got.Equal(want) || got.Location() != time.UTC {
				t.Errorf("the listed message carries expiry %v, want %v in UTC", got, want)
			}
			return nil
		})
	})
}

// A write with no expiry stores NULL and returns no expiry.
func TestWriteStoresNilExpiryAsNull(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		e.on(t, host{}).drive(t, func(_ context.Context, reg *core.Registry) error {
			in := inboxOf(t, reg)
			s := product(t, reg)
			ctx := tenantCtx(t, reg, "acme")

			written := writeOne(t, in, ctx, "user-1", "key-1")
			if written.ExpiresAt != nil {
				t.Errorf("the written message carries expiry %v, want nil", written.ExpiresAt)
			}
			if stored := rowsOf(t, s)[written.ID]; stored.ExpiresAt != nil {
				t.Errorf("the stored expires_at is %d, want NULL", *stored.ExpiresAt)
			}
			page, err := in.List(ctx, "user-1", notification.ListQuery{})
			if err != nil {
				t.Errorf("listing: %v", err)
				return errCaseFailed
			}
			if len(page.Items) != 1 {
				t.Fatalf("the listing holds %d items, want the written message", len(page.Items))
			}
			if page.Items[0].ExpiresAt != nil {
				t.Errorf("the listed message carries expiry %v, want nil", page.Items[0].ExpiresAt)
			}
			return nil
		})
	})
}

// A write whose expiry is not later than the write instant fails with
// ErrInvalidRequest, leaves no row and publishes no event.
func TestWriteRefusesExpiryNotAfterWrite(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		sink := &sink{}
		e.on(t, host{bus: true, extra: []core.Module{sink.module()}}).drive(t, func(_ context.Context, reg *core.Registry) error {
			in := inboxOf(t, reg)
			s := product(t, reg)
			ctx := tenantCtx(t, reg, "acme")

			// Pin the write instant ahead of the current wall clock so an equal
			// expiry is refused only when Write reads this instance's clock.
			now := time.Now().Add(time.Hour).UnixMilli()
			s.now = fixedClock(now)
			for _, tc := range []struct {
				key     string
				expires time.Time
			}{
				{"key-equal", time.UnixMilli(now)},
				{"key-past", time.UnixMilli(now - 1000)},
			} {
				m := sample()
				expires := tc.expires
				m.ExpiresAt = &expires
				_, err := in.Write(ctx, "user-1", m, tc.key)
				if !errors.Is(err, notification.ErrInvalidRequest) {
					t.Errorf("writing with expiry %v gave %v, want ErrInvalidRequest", expires, err)
				}
			}
			if n := rowCount(t, s); n != 0 {
				t.Errorf("the table holds %d rows, want none written", n)
			}
			if got := len(sink.events()); got != 0 {
				t.Errorf("the bus carries %d created events, want none", got)
			}
			return nil
		})
	})
}

// A repeat on a held dedupe key returns the first row's expiry even when the
// new call hands a different one.
func TestRepeatWriteKeepsTheHeldExpiry(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		sink := &sink{}
		e.on(t, host{bus: true, extra: []core.Module{sink.module()}}).drive(t, func(_ context.Context, reg *core.Registry) error {
			in := inboxOf(t, reg)
			s := product(t, reg)
			ctx := tenantCtx(t, reg, "acme")

			firstExpiry := time.Now().Add(time.Hour)
			firstMessage := sample()
			firstMessage.ExpiresAt = &firstExpiry
			first, err := in.Write(ctx, "user-1", firstMessage, "key-1")
			if err != nil {
				t.Errorf("writing the first message: %v", err)
				return errCaseFailed
			}
			secondExpiry := time.Now().Add(2 * time.Hour)
			secondMessage := sample()
			secondMessage.ExpiresAt = &secondExpiry
			second, err := in.Write(ctx, "user-1", secondMessage, "key-1")
			if err != nil {
				t.Errorf("repeating the write: %v", err)
				return errCaseFailed
			}
			if second.ID != first.ID {
				t.Errorf("the repeat returned %s, want the held row %s", second.ID, first.ID)
			}
			want := time.UnixMilli(firstExpiry.UnixMilli()).UTC()
			if second.ExpiresAt == nil || !second.ExpiresAt.Equal(want) {
				t.Errorf("the repeat returns expiry %v, want the held row's %v", second.ExpiresAt, want)
			}
			if stored := rowsOf(t, s)[first.ID]; stored.ExpiresAt == nil || *stored.ExpiresAt != firstExpiry.UnixMilli() {
				t.Errorf("the stored expires_at is %v, want the held row's %d", stored.ExpiresAt, firstExpiry.UnixMilli())
			}
			if n := rowCount(t, s); n != 1 {
				t.Errorf("the table holds %d rows, want the one message", n)
			}
			if got := len(sink.events()); got != 1 {
				t.Errorf("the bus carries %d created events, want one", got)
			}
			return nil
		})
	})
}

// The HTTP listing body carries no expiry field even when the message has one.
func TestRouteListingBodyCarriesNoExpiry(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		e.on(t, host{}).drive(t, func(_ context.Context, reg *core.Registry) error {
			in := inboxOf(t, reg)
			s := product(t, reg)
			ctx := requestContext(t, tenantCtx(t, reg, "acme"), authntest.WithAccount("user-1"))

			expires := time.Now().Add(time.Hour)
			m := sample()
			m.ExpiresAt = &expires
			if _, err := in.Write(ctx, "user-1", m, "key-1"); err != nil {
				t.Errorf("writing a message with an expiry: %v", err)
				return errCaseFailed
			}
			w := send(t, engineFor(t, s), http.MethodGet, pathMessages, ctx)
			if w.Code != http.StatusOK {
				t.Errorf("GET %s answered %d, want 200", pathMessages, w.Code)
				return errCaseFailed
			}
			var listing struct {
				Messages []map[string]any `json:"messages"`
			}
			decode(t, w, &listing)
			if len(listing.Messages) != 1 {
				t.Fatalf("the listing holds %d messages, want one", len(listing.Messages))
			}
			for field := range listing.Messages[0] {
				if field == "expires_at" || field == "expiresAt" {
					t.Errorf("the listing body carries the expiry field %q: %v", field, listing.Messages[0])
				}
			}
			return nil
		})
	})
}

// The listing is ordered created_at DESC, id DESC, honours the group filter and
// the page bound, and reports the total the filter matches.
func TestListOrdersFiltersAndPaginates(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		e.on(t, host{}).drive(t, func(_ context.Context, reg *core.Registry) error {
			in := inboxOf(t, reg)
			s := product(t, reg)
			ctx := tenantCtx(t, reg, "acme")

			// Two rows in one instant and one later; the two share created_at so
			// their order is decided by the identifier.
			plant(t, s, "acme", message{ID: "a", RecipientUserID: "user-1", TypeKey: "t", Group: "billing", CreatedAt: 100})
			plant(t, s, "acme", message{ID: "b", RecipientUserID: "user-1", TypeKey: "t", Group: "billing", CreatedAt: 100})
			plant(t, s, "acme", message{ID: "c", RecipientUserID: "user-1", TypeKey: "t", Group: "security", CreatedAt: 200})
			// Another recipient's row must never appear.
			plant(t, s, "acme", message{ID: "z", RecipientUserID: "user-2", TypeKey: "t", Group: "billing", CreatedAt: 300})

			page, err := in.List(ctx, "user-1", notification.ListQuery{Limit: 2})
			if err != nil {
				t.Errorf("listing: %v", err)
				return errCaseFailed
			}
			if page.Total != 3 {
				t.Errorf("the total is %d, want 3", page.Total)
			}
			if len(page.Items) != 2 {
				t.Fatalf("the page holds %d items, want 2", len(page.Items))
			}
			if page.Items[0].ID != "c" || page.Items[1].ID != "b" {
				t.Errorf("the first page is %s,%s, want c,b", page.Items[0].ID, page.Items[1].ID)
			}

			next, err := in.List(ctx, "user-1", notification.ListQuery{Limit: 2, Offset: 2})
			if err != nil {
				t.Errorf("listing the second page: %v", err)
				return errCaseFailed
			}
			if len(next.Items) != 1 || next.Items[0].ID != "a" {
				t.Errorf("the second page is %+v, want just a", next.Items)
			}

			grouped, err := in.List(ctx, "user-1", notification.ListQuery{Group: "billing"})
			if err != nil {
				t.Errorf("listing by group: %v", err)
				return errCaseFailed
			}
			if grouped.Total != 2 || len(grouped.Items) != 2 {
				t.Errorf("the billing page is %+v (total %d), want the two billing rows", grouped.Items, grouped.Total)
			}
			return nil
		})
	})
}

// Reading messages back returns each message's own title, body, params and
// link; the result does not change when the messages' stored order differs from
// the order a consumer might see hints arrive in.
func TestReadbackContentFollowsEachMessageNotItsOrder(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		e.on(t, host{}).drive(t, func(_ context.Context, reg *core.Registry) error {
			in := inboxOf(t, reg)
			s := product(t, reg)
			ctx := tenantCtx(t, reg, "acme")

			plant(t, s, "acme", message{
				ID: "later", RecipientUserID: "user-1", TypeKey: "t", Group: "demo",
				Title: "Later title", Body: "Later body",
				Params: `{"to":"later@example.test"}`, Link: "/later",
				CreatedAt: 200,
			})
			plant(t, s, "acme", message{
				ID: "earlier", RecipientUserID: "user-1", TypeKey: "t", Group: "demo",
				Title: "Earlier title", Body: "Earlier body",
				Params: `{"to":"earlier@example.test"}`, Link: "/earlier",
				CreatedAt: 100,
			})

			page, err := in.List(ctx, "user-1", notification.ListQuery{Limit: 10})
			if err != nil {
				t.Errorf("listing: %v", err)
				return errCaseFailed
			}
			want := map[string]struct {
				title, body, params, link string
			}{
				"later":   {"Later title", "Later body", "later@example.test", "/later"},
				"earlier": {"Earlier title", "Earlier body", "earlier@example.test", "/earlier"},
			}
			if len(page.Items) != len(want) {
				t.Errorf("the page holds %d messages, want %d", len(page.Items), len(want))
			}
			for _, got := range page.Items {
				expected, ok := want[got.ID]
				if !ok {
					t.Errorf("the page carries an unexpected message %q", got.ID)
					continue
				}
				if got.Title != expected.title || got.Body != expected.body ||
					got.Link != expected.link || got.Params["to"] != expected.params {
					t.Errorf("the message %q reads back as %+v, want title %q body %q params to=%q link %q",
						got.ID, got, expected.title, expected.body, expected.params, expected.link)
				}
			}
			return nil
		})
	})
}

// The listing hides expired rows.
func TestListHidesExpiredRows(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		e.on(t, host{}).drive(t, func(_ context.Context, reg *core.Registry) error {
			in := inboxOf(t, reg)
			s := product(t, reg)
			ctx := tenantCtx(t, reg, "acme")

			future := int64(1) << 62
			past := int64(1)
			plant(t, s, "acme", message{ID: "live", RecipientUserID: "user-1", TypeKey: "t", ExpiresAt: &future, CreatedAt: 100})
			plant(t, s, "acme", message{ID: "dead", RecipientUserID: "user-1", TypeKey: "t", ExpiresAt: &past, CreatedAt: 200})
			plant(t, s, "acme", message{ID: "forever", RecipientUserID: "user-1", TypeKey: "t", CreatedAt: 300})

			page, err := in.List(ctx, "user-1", notification.ListQuery{})
			if err != nil {
				t.Errorf("listing: %v", err)
				return errCaseFailed
			}
			if page.Total != 2 || len(page.Items) != 2 {
				t.Errorf("the page is %+v (total %d), want the unexpired two", page.Items, page.Total)
			}
			for _, m := range page.Items {
				if m.ID == "dead" {
					t.Errorf("the expired row appears in the listing")
				}
			}
			return nil
		})
	})
}

// The unread count counts only unread, unexpired rows.
func TestUnreadCountCountsOnlyUnreadUnexpired(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		e.on(t, host{}).drive(t, func(_ context.Context, reg *core.Registry) error {
			in := inboxOf(t, reg)
			s := product(t, reg)
			ctx := tenantCtx(t, reg, "acme")

			future := int64(1) << 62
			past := int64(1)
			read := int64(50)
			plant(t, s, "acme", message{ID: "unread", RecipientUserID: "user-1", TypeKey: "t", CreatedAt: 100})
			plant(t, s, "acme", message{ID: "read", RecipientUserID: "user-1", TypeKey: "t", ReadAt: &read, CreatedAt: 200})
			plant(t, s, "acme", message{ID: "expired", RecipientUserID: "user-1", TypeKey: "t", ExpiresAt: &past, CreatedAt: 300})
			plant(t, s, "acme", message{ID: "live", RecipientUserID: "user-1", TypeKey: "t", ExpiresAt: &future, CreatedAt: 400})
			plant(t, s, "acme", message{ID: "other", RecipientUserID: "user-2", TypeKey: "t", CreatedAt: 500})

			n, err := in.UnreadCount(ctx, "user-1")
			if err != nil {
				t.Errorf("counting the unread messages: %v", err)
				return errCaseFailed
			}
			if n != 2 {
				t.Errorf("the unread count is %d, want 2 (unread and live)", n)
			}
			return nil
		})
	})
}

// MarkRead sets read_at once and keeps it across a repeat, and answers
// ErrMessageNotFound for an unknown, another recipient's or another tenant's message.
func TestMarkReadIsIdempotentAndAnswersOneNotFound(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		e.on(t, host{}).drive(t, func(_ context.Context, reg *core.Registry) error {
			in := inboxOf(t, reg)
			s := product(t, reg)
			acme := tenantCtx(t, reg, "acme")

			plant(t, s, "acme", message{ID: "m1", RecipientUserID: "user-1", TypeKey: "t", CreatedAt: 100})
			plant(t, s, "acme", message{ID: "mine-other", RecipientUserID: "user-2", TypeKey: "t", CreatedAt: 100})
			plant(t, s, "globex", message{ID: "theirs", RecipientUserID: "user-1", TypeKey: "t", CreatedAt: 100})

			if err := in.MarkRead(acme, "user-1", "m1"); err != nil {
				t.Errorf("marking the message read: %v", err)
				return errCaseFailed
			}
			firstRead := rowsOf(t, s)["m1"].ReadAt
			if firstRead == nil {
				t.Errorf("the message carries no first-read timestamp after being marked")
				return errCaseFailed
			}

			// A repeat is a successful no-op that keeps the first-read instant.
			if err := in.MarkRead(acme, "user-1", "m1"); err != nil {
				t.Errorf("repeating the marking gave %v, want success", err)
			}
			if again := rowsOf(t, s)["m1"].ReadAt; again == nil || *again != *firstRead {
				t.Errorf("the first-read timestamp moved from %v to %v across a repeat", *firstRead, again)
			}

			for _, id := range []string{"ghost", "mine-other", "theirs"} {
				if err := in.MarkRead(acme, "user-1", id); !errors.Is(err, notification.ErrMessageNotFound) {
					t.Errorf("marking %q gave %v, want ErrMessageNotFound", id, err)
				}
			}
			return nil
		})
	})
}

// ReadAll marks every unread row of the recipient read, including an expired
// one, returns the count, and a repeat matches nothing.
func TestReadAllIsIdempotentAndIgnoresExpiry(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		e.on(t, host{}).drive(t, func(_ context.Context, reg *core.Registry) error {
			in := inboxOf(t, reg)
			s := product(t, reg)
			ctx := tenantCtx(t, reg, "acme")

			read := int64(50)
			past := int64(1)
			plant(t, s, "acme", message{ID: "a", RecipientUserID: "user-1", TypeKey: "t", CreatedAt: 100})
			plant(t, s, "acme", message{ID: "b", RecipientUserID: "user-1", TypeKey: "t", ReadAt: &read, CreatedAt: 100})
			plant(t, s, "acme", message{ID: "c", RecipientUserID: "user-1", TypeKey: "t", ExpiresAt: &past, CreatedAt: 100})
			plant(t, s, "acme", message{ID: "d", RecipientUserID: "user-2", TypeKey: "t", CreatedAt: 100})

			n, err := in.ReadAll(ctx, "user-1")
			if err != nil {
				t.Errorf("marking all read: %v", err)
				return errCaseFailed
			}
			if n != 2 {
				t.Errorf("ReadAll marked %d rows, want 2 (the unread rows, expired included)", n)
			}
			rows := rowsOf(t, s)
			for _, id := range []string{"a", "c"} {
				if rows[id].ReadAt == nil {
					t.Errorf("the row %q was not marked read", id)
				}
			}
			if rows["b"].ReadAt == nil || *rows["b"].ReadAt != read {
				t.Errorf("the already-read row's timestamp was rewritten to %v", rows["b"].ReadAt)
			}
			if rows["d"].ReadAt != nil {
				t.Errorf("another recipient's row was marked read")
			}

			again, err := in.ReadAll(ctx, "user-1")
			if err != nil {
				t.Errorf("repeating ReadAll: %v", err)
				return errCaseFailed
			}
			if again != 0 {
				t.Errorf("the repeat marked %d rows, want 0", again)
			}
			return nil
		})
	})
}

// A row written under one tenant is invisible to another: the recipient's read
// never reaches across tenants.
func TestRowsAreScopedToTheTenant(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		e.on(t, host{}).drive(t, func(_ context.Context, reg *core.Registry) error {
			in := inboxOf(t, reg)
			s := product(t, reg)
			acme := tenantCtx(t, reg, "acme")
			globex := tenantCtx(t, reg, "globex")

			writeOne(t, in, acme, "user-1", "key-1")

			n, err := in.UnreadCount(globex, "user-1")
			if err != nil {
				t.Errorf("counting in the other tenant: %v", err)
				return errCaseFailed
			}
			if n != 0 {
				t.Errorf("the other tenant sees %d unread messages, want 0", n)
			}
			page, err := in.List(globex, "user-1", notification.ListQuery{})
			if err != nil {
				t.Errorf("listing in the other tenant: %v", err)
				return errCaseFailed
			}
			if page.Total != 0 || len(page.Items) != 0 {
				t.Errorf("the other tenant's page is %+v, want empty", page)
			}
			if n := rowCount(t, s); n != 1 {
				t.Errorf("the table holds %d rows, want the single acme row", n)
			}
			return nil
		})
	})
}
