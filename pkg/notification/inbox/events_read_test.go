package inbox

import (
	"context"
	"database/sql"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/core"
)

func msPtr(v int64) *int64 { return &v }

func readNewMessages(t *testing.T, s *inboxStore, ctx context.Context, q newMessagesQuery) newMessagesPage {
	t.Helper()
	page, err := s.newMessages(ctx, q)
	if err != nil {
		t.Fatalf("reading new messages: %v", err)
	}
	return page
}

func rowIDs(rows []message) []string {
	ids := make([]string, len(rows))
	for i := range rows {
		ids[i] = rows[i].ID
	}
	return ids
}

func sameIDs(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

// TestPositionParsesAndFormats checks the cursor round trip and that every
// form outside the format is unknown, including a time later than now.
func TestPositionParsesAndFormats(t *testing.T) {
	const now = int64(1_700_000_000_000)
	const uuidID = "123e4567-e89b-42d3-a456-426614174000"
	known := []position{
		{at: 0, id: ""},
		{at: 1, id: ""},
		{at: now, id: ""},
		{at: now, id: uuidID},
		{at: now - 1, id: uuidID},
	}
	for _, want := range known {
		text := want.String()
		got, ok := parsePosition(text, now)
		if !ok || got != want {
			t.Errorf("parsePosition(%q, %d) = %+v, %v; want %+v, true", text, now, got, ok, want)
		}
	}
	unknown := []string{
		"",
		"0",
		":",
		"abc:",
		" 1:",
		"+1:",
		"-1:",
		"--1:",
		"1.5:",
		"01:",
		"9223372036854775808:",
		fmt.Sprintf("%d:", now+1),
		fmt.Sprintf("%d:%s", now+1, uuidID),
		"1:not-a-uuid",
		"1:123e4567e89b42d3a456426614174000",
		"1:{123e4567-e89b-42d3-a456-426614174000}",
		"1:123E4567-E89B-42D3-A456-426614174000",
		"1:" + uuidID + "x",
		"1:" + uuidID + "\x00",
		"1:\x00",
		"1\x00:",
		"1:" + uuidID + ":extra",
	}
	for _, text := range unknown {
		if got, ok := parsePosition(text, now); ok {
			t.Errorf("parsePosition(%q, %d) = %+v, true; want unknown", text, now, got)
		}
	}
}

// TestNewMessagesOrdersByTimeThenID checks ascending order by write time and
// id when several messages share a millisecond planted out of id order,
// including a position inside one and the newest millisecond.
func TestNewMessagesOrdersByTimeThenID(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		e.on(t, host{}).drive(t, func(_ context.Context, reg *core.Registry) error {
			s := product(t, reg)
			ctx := tenantCtx(t, reg, "acme")
			for _, id := range []string{"c", "a", "d", "b"} {
				plant(t, s, "acme", message{ID: id, RecipientUserID: "user-1", TypeKey: "t", Group: "g", CreatedAt: 100})
			}
			for _, id := range []string{"o", "m", "p", "n"} {
				plant(t, s, "acme", message{ID: id, RecipientUserID: "user-1", TypeKey: "t", Group: "g", CreatedAt: 150})
			}

			page := readNewMessages(t, s, ctx, newMessagesQuery{
				recipient: "user-1", after: position{at: 100, id: "b"}, until: 200, now: 200,
			})
			if got, want := rowIDs(page.rows), []string{"c", "d", "m", "n", "o", "p"}; !sameIDs(got, want) {
				t.Errorf("rows after b are %v, want %v", got, want)
			}
			if page.more {
				t.Errorf("more is true for a page that holds every later row")
			}
			if want := (position{at: 150, id: "p"}); page.checked != want {
				t.Errorf("checked is %+v, want the bound %+v", page.checked, want)
			}

			all := readNewMessages(t, s, ctx, newMessagesQuery{
				recipient: "user-1", after: position{at: 100, id: ""}, until: 200, now: 200,
			})
			if got, want := rowIDs(all.rows), []string{"a", "b", "c", "d", "m", "n", "o", "p"}; !sameIDs(got, want) {
				t.Errorf("rows after the start of the millisecond are %v, want %v", got, want)
			}

			tail := readNewMessages(t, s, ctx, newMessagesQuery{
				recipient: "user-1", after: position{at: 150, id: "n"}, until: 200, now: 200,
			})
			if got, want := rowIDs(tail.rows), []string{"o", "p"}; !sameIDs(got, want) {
				t.Errorf("rows after n in the newest millisecond are %v, want %v", got, want)
			}
			if want := (position{at: 150, id: "p"}); tail.checked != want {
				t.Errorf("newest-millisecond tail checked is %+v, want the bound %+v", tail.checked, want)
			}
			return nil
		})
	})
}

// TestNewMessagesHonoursUntil checks that a row written at until is given and
// one written a millisecond later is not.
func TestNewMessagesHonoursUntil(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		e.on(t, host{}).drive(t, func(_ context.Context, reg *core.Registry) error {
			s := product(t, reg)
			ctx := tenantCtx(t, reg, "acme")
			plant(t, s, "acme", message{ID: "a", RecipientUserID: "user-1", TypeKey: "t", CreatedAt: 100})
			plant(t, s, "acme", message{ID: "b", RecipientUserID: "user-1", TypeKey: "t", CreatedAt: 150})
			plant(t, s, "acme", message{ID: "c", RecipientUserID: "user-1", TypeKey: "t", CreatedAt: 151})

			page := readNewMessages(t, s, ctx, newMessagesQuery{
				recipient: "user-1", after: position{}, until: 150, now: 1000,
			})
			if got, want := rowIDs(page.rows), []string{"a", "b"}; !sameIDs(got, want) {
				t.Errorf("rows up to until are %v, want %v", got, want)
			}
			if want := (position{at: 150, id: "b"}); page.checked != want {
				t.Errorf("checked is %+v, want the bound %+v", page.checked, want)
			}
			return nil
		})
	})
}

// TestNewMessagesPaginatesWithoutGapsOrRepeats checks pages of at most 100
// messages, reporting more exactly while a matching message is left, with a
// page boundary inside a millisecond whose rows are planted out of id order.
func TestNewMessagesPaginatesWithoutGapsOrRepeats(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		e.on(t, host{}).drive(t, func(_ context.Context, reg *core.Registry) error {
			s := product(t, reg)
			ctx := tenantCtx(t, reg, "acme")

			const total = 205
			want := make([]string, 0, total)
			for i := 0; i < total; i++ {
				want = append(want, fmt.Sprintf("m%03d", i))
			}
			for base := 0; base < total; base += 3 {
				for _, i := range []int{base + 2, base, base + 1} {
					if i >= total {
						continue
					}
					plant(t, s, "acme", message{
						ID: fmt.Sprintf("m%03d", i), RecipientUserID: "user-pages", TypeKey: "t", Group: "g",
						CreatedAt: 1000 + int64(base/3),
					})
				}
			}
			var got []string
			after := position{}
			pages := 0
			for {
				page := readNewMessages(t, s, ctx, newMessagesQuery{
					recipient: "user-pages", after: after, until: 5000, now: 5000,
				})
				pages++
				if pages > 5 {
					t.Fatalf("pagination did not end after %d pages", pages)
				}
				got = append(got, rowIDs(page.rows)...)
				if page.more {
					if len(page.rows) != newMessagesPageSize {
						t.Errorf("page %d reports more with %d rows", pages, len(page.rows))
					}
					last := page.rows[len(page.rows)-1]
					if wantChecked := (position{at: last.CreatedAt, id: last.ID}); page.checked != wantChecked {
						t.Errorf("page %d checked is %+v, want its last row %+v", pages, page.checked, wantChecked)
					}
					after = page.checked
					continue
				}
				last := page.rows[len(page.rows)-1]
				if wantChecked := (position{at: last.CreatedAt, id: last.ID}); page.checked != wantChecked {
					t.Errorf("final page checked is %+v, want the bound %+v", page.checked, wantChecked)
				}
				break
			}
			if pages != 3 {
				t.Errorf("reading %d rows took %d pages, want 3", total, pages)
			}
			if !sameIDs(got, want) {
				t.Errorf("pages gave %d rows, want the %d planted rows in order without gaps or repeats", len(got), total)
			}

			const exact = 100
			for i := 0; i < exact; i++ {
				plant(t, s, "acme", message{
					ID: fmt.Sprintf("e%03d", i), RecipientUserID: "user-exact", TypeKey: "t",
					CreatedAt: 2000 + int64(i),
				})
			}
			exactPage := readNewMessages(t, s, ctx, newMessagesQuery{
				recipient: "user-exact", after: position{}, until: 5000, now: 5000,
			})
			if len(exactPage.rows) != exact || exactPage.more {
				t.Errorf("exactly %d rows gave %d rows and more=%v, want one page with no more", exact, len(exactPage.rows), exactPage.more)
			}
			return nil
		})
	})
}

// TestNewMessagesMovesCheckedPastFilteredRows checks that rows filtered by
// group or expiry advance checked and are not examined again.
func TestNewMessagesMovesCheckedPastFilteredRows(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		e.on(t, host{}).drive(t, func(_ context.Context, reg *core.Registry) error {
			s := product(t, reg)
			ctx := tenantCtx(t, reg, "acme")
			expired := int64(50)
			plant(t, s, "acme", message{ID: "m1", RecipientUserID: "user-1", TypeKey: "t", Group: "billing", CreatedAt: 100})
			plant(t, s, "acme", message{ID: "m2", RecipientUserID: "user-1", TypeKey: "t", Group: "billing", CreatedAt: 120})
			plant(t, s, "acme", message{ID: "f1", RecipientUserID: "user-1", TypeKey: "t", Group: "security", CreatedAt: 150})
			plant(t, s, "acme", message{ID: "f2", RecipientUserID: "user-1", TypeKey: "t", Group: "billing", ExpiresAt: &expired, CreatedAt: 160})

			q := newMessagesQuery{recipient: "user-1", group: "billing", after: position{}, until: 1000, now: 300}
			page := readNewMessages(t, s, ctx, q)
			if got, want := rowIDs(page.rows), []string{"m1", "m2"}; !sameIDs(got, want) {
				t.Errorf("filtered page rows are %v, want %v", got, want)
			}
			if want := (position{at: 160, id: "f2"}); page.checked != want {
				t.Errorf("filtered page checked is %+v, want the bound %+v", page.checked, want)
			}
			if page.more {
				t.Errorf("filtered page reports more with no matching row left")
			}

			q.after = page.checked
			again := readNewMessages(t, s, ctx, q)
			if len(again.rows) != 0 || again.checked != q.after || again.more {
				t.Errorf("rereading from the bound gave rows=%v checked=%+v more=%v, want empty at %+v",
					rowIDs(again.rows), again.checked, again.more, q.after)
			}

			plant(t, s, "acme", message{ID: "f3", RecipientUserID: "user-1", TypeKey: "t", Group: "security", CreatedAt: 250})
			moved := readNewMessages(t, s, ctx, q)
			if len(moved.rows) != 0 {
				t.Errorf("a filtered-only range returned rows %v", rowIDs(moved.rows))
			}
			if want := (position{at: 250, id: "f3"}); moved.checked != want {
				t.Errorf("filtered-only range checked is %+v, want the bound %+v", moved.checked, want)
			}
			q.after = moved.checked
			settled := readNewMessages(t, s, ctx, q)
			if len(settled.rows) != 0 || settled.checked != q.after {
				t.Errorf("after filtered rows moved checked, rereading gave rows=%v checked=%+v, want empty at %+v",
					rowIDs(settled.rows), settled.checked, q.after)
			}

			all := readNewMessages(t, s, ctx, newMessagesQuery{recipient: "user-1", after: position{}, until: 1000, now: 300})
			if got, want := rowIDs(all.rows), []string{"m1", "m2", "f1", "f3"}; !sameIDs(got, want) {
				t.Errorf("unfiltered page rows are %v, want %v", got, want)
			}
			return nil
		})
	})
}

// TestNewMessagesStaysAtAfterWhenNothingNew checks that checked stays at after
// when there is no new message, on an empty inbox and past the newest row.
func TestNewMessagesStaysAtAfterWhenNothingNew(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		e.on(t, host{}).drive(t, func(_ context.Context, reg *core.Registry) error {
			s := product(t, reg)
			ctx := tenantCtx(t, reg, "acme")

			empty := readNewMessages(t, s, ctx, newMessagesQuery{
				recipient: "user-empty", after: position{}, until: 100, now: 100,
			})
			if len(empty.rows) != 0 || empty.checked != (position{}) || empty.more {
				t.Errorf("empty inbox gave rows=%v checked=%+v more=%v, want empty at 0:",
					rowIDs(empty.rows), empty.checked, empty.more)
			}

			plant(t, s, "acme", message{ID: "a", RecipientUserID: "user-1", TypeKey: "t", CreatedAt: 100})
			after := position{at: 100, id: "a"}
			settled := readNewMessages(t, s, ctx, newMessagesQuery{
				recipient: "user-1", after: after, until: 500, now: 500,
			})
			if len(settled.rows) != 0 || settled.checked != after || settled.more {
				t.Errorf("reading past the newest row gave rows=%v checked=%+v more=%v, want empty at %+v",
					rowIDs(settled.rows), settled.checked, settled.more, after)
			}
			return nil
		})
	})
}

// TestNewMessagesNeverReadsAnotherRecipientOrTenant checks that neither the
// bound nor the rows come from another recipient's or another tenant's inbox.
func TestNewMessagesNeverReadsAnotherRecipientOrTenant(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		e.on(t, host{}).drive(t, func(_ context.Context, reg *core.Registry) error {
			s := product(t, reg)
			acme := tenantCtx(t, reg, "acme")
			globex := tenantCtx(t, reg, "globex")
			plant(t, s, "acme", message{ID: "mine", RecipientUserID: "user-1", TypeKey: "t", CreatedAt: 100})
			plant(t, s, "acme", message{ID: "other-user", RecipientUserID: "user-2", TypeKey: "t", CreatedAt: 150})
			plant(t, s, "globex", message{ID: "other-tenant", RecipientUserID: "user-1", TypeKey: "t", CreatedAt: 200})
			plant(t, s, "globex", message{ID: "other-both", RecipientUserID: "user-2", TypeKey: "t", CreatedAt: 250})

			acmePage := readNewMessages(t, s, acme, newMessagesQuery{
				recipient: "user-1", after: position{}, until: 1000, now: 1000,
			})
			if got, want := rowIDs(acmePage.rows), []string{"mine"}; !sameIDs(got, want) {
				t.Errorf("acme user-1 rows are %v, want %v", got, want)
			}
			if want := (position{at: 100, id: "mine"}); acmePage.checked != want {
				t.Errorf("acme user-1 checked is %+v, want %+v", acmePage.checked, want)
			}

			globexPage := readNewMessages(t, s, globex, newMessagesQuery{
				recipient: "user-1", after: position{}, until: 1000, now: 1000,
			})
			if got, want := rowIDs(globexPage.rows), []string{"other-tenant"}; !sameIDs(got, want) {
				t.Errorf("globex user-1 rows are %v, want %v", got, want)
			}
			if want := (position{at: 200, id: "other-tenant"}); globexPage.checked != want {
				t.Errorf("globex user-1 checked is %+v, want %+v", globexPage.checked, want)
			}
			return nil
		})
	})
}

// TestMatchesBeforeChecksMatchingRowsBetweenPositionAndTime checks the group,
// expiry, position, strict time bound and scope of matchesBefore.
func TestMatchesBeforeChecksMatchingRowsBetweenPositionAndTime(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		e.on(t, host{}).drive(t, func(_ context.Context, reg *core.Registry) error {
			s := product(t, reg)
			ctx := tenantCtx(t, reg, "acme")
			plant(t, s, "acme", message{ID: "match", RecipientUserID: "matching", TypeKey: "t", Group: "billing", CreatedAt: 150})
			plant(t, s, "acme", message{ID: "seg", RecipientUserID: "othergroup", TypeKey: "t", Group: "security", CreatedAt: 150})
			plant(t, s, "acme", message{ID: "dead", RecipientUserID: "expired", TypeKey: "t", Group: "billing", ExpiresAt: msPtr(400), CreatedAt: 150})
			plant(t, s, "acme", message{ID: "pos-a", RecipientUserID: "before-pos", TypeKey: "t", Group: "billing", CreatedAt: 100})
			plant(t, s, "acme", message{ID: "pos-c", RecipientUserID: "after-pos", TypeKey: "t", Group: "billing", CreatedAt: 100})
			plant(t, s, "acme", message{ID: "other-user", RecipientUserID: "user-2", TypeKey: "t", Group: "billing", CreatedAt: 150})
			plant(t, s, "globex", message{ID: "other-tenant", RecipientUserID: "other-only", TypeKey: "t", Group: "billing", CreatedAt: 150})
			plant(t, s, "acme", message{ID: "other-user-only", RecipientUserID: "user-2", TypeKey: "t", Group: "billing", CreatedAt: 150})

			check := func(name string, q newMessagesQuery, at int64, want bool) {
				t.Helper()
				got, err := s.matchesBefore(ctx, q, at)
				if err != nil {
					t.Errorf("%s: matchesBefore returned %v", name, err)
					return
				}
				if got != want {
					t.Errorf("%s: matchesBefore(at=%d) = %v, want %v", name, at, got, want)
				}
			}

			matching := newMessagesQuery{recipient: "matching", group: "billing", after: position{at: 100, id: "a"}, until: 1000, now: 500}
			check("matching at floor", matching, 150, false)
			check("matching after floor", matching, 151, true)
			check("matching behind position", matching, 100, false)
			check("matching range", matching, 200, true)

			empty := newMessagesQuery{recipient: "empty", group: "billing", after: position{at: 100, id: "a"}, until: 1000, now: 500}
			check("no rows between", empty, 200, false)

			otherGroup := newMessagesQuery{recipient: "othergroup", group: "billing", after: position{at: 100, id: "a"}, until: 1000, now: 500}
			check("another group", otherGroup, 200, false)
			otherGroup.group = ""
			check("every group", otherGroup, 200, true)

			expired := newMessagesQuery{recipient: "expired", group: "billing", after: position{at: 100, id: "a"}, until: 1000, now: 500}
			check("expired", expired, 200, false)
			expired.now = 300
			check("not yet expired", expired, 200, true)

			beforePos := newMessagesQuery{recipient: "before-pos", group: "billing", after: position{at: 100, id: "pos-b"}, until: 1000, now: 500}
			check("before position in same millisecond", beforePos, 200, false)
			afterPos := newMessagesQuery{recipient: "after-pos", group: "billing", after: position{at: 100, id: "pos-b"}, until: 1000, now: 500}
			check("after position in same millisecond", afterPos, 101, true)

			scoped := newMessagesQuery{recipient: "other-only", group: "billing", after: position{at: 100, id: "a"}, until: 1000, now: 500}
			check("other recipient's and tenant's rows", scoped, 200, false)
			plant(t, s, "acme", message{ID: "own", RecipientUserID: "other-only", TypeKey: "t", Group: "billing", CreatedAt: 150})
			check("own row after other recipients exist", scoped, 200, true)
			return nil
		})
	})
}

// TestNewMessagesFindsRowCommittedBetweenBoundAndRows checks that a row
// inserted between the bound statement and the rows statement is given once in
// the two reads, both when written before and when written after the old newest row.
func TestNewMessagesFindsRowCommittedBetweenBoundAndRows(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		e.on(t, host{}).drive(t, func(_ context.Context, reg *core.Registry) error {
			s := product(t, reg)
			ctx := tenantCtx(t, reg, "acme")
			var (
				armed      bool
				pending    message
				insertErr  error
				insertions int
			)
			const callbackName = "test:insert-between-bound-and-rows"
			err := s.handle.Callback().Query().After("gorm:query").Register(callbackName, func(tx *gorm.DB) {
				if !armed || !strings.Contains(tx.Statement.SQL.String(), "ORDER BY created_at DESC") {
					return
				}
				armed = false
				insertions++
				insertErr = insertPlanted(s, "acme", pending)
			})
			if err != nil {
				t.Fatalf("registering the insert callback: %v", err)
			}

			cases := []struct {
				name     string
				newest   message
				inserted message
				want     []string
			}{
				{
					name:     "written before the newest row",
					newest:   message{ID: "newest-before", RecipientUserID: "user-before", TypeKey: "t", Group: "g", CreatedAt: 100},
					inserted: message{ID: "inserted-before", RecipientUserID: "user-before", TypeKey: "t", Group: "g", CreatedAt: 50},
					want:     []string{"inserted-before", "newest-before"},
				},
				{
					name:     "written after the newest row",
					newest:   message{ID: "newest-after", RecipientUserID: "user-after", TypeKey: "t", Group: "g", CreatedAt: 100},
					inserted: message{ID: "inserted-after", RecipientUserID: "user-after", TypeKey: "t", Group: "g", CreatedAt: 150},
					want:     []string{"newest-after", "inserted-after"},
				},
			}
			for _, c := range cases {
				plant(t, s, "acme", c.newest)
				armed, pending, insertErr = true, c.inserted, nil
				firedBefore := insertions
				q := newMessagesQuery{recipient: c.inserted.RecipientUserID, after: position{}, until: 1000, now: 1000}
				first := readNewMessages(t, s, ctx, q)
				if insertErr != nil {
					t.Fatalf("%s: inserting the row in the query callback: %v", c.name, insertErr)
				}
				if insertions != firedBefore+1 || armed {
					t.Fatalf("%s: the callback fired %d times, want once", c.name, insertions-firedBefore)
				}
				q.after = first.checked
				second := readNewMessages(t, s, ctx, q)
				got := append(rowIDs(first.rows), rowIDs(second.rows)...)
				if !sameIDs(got, c.want) {
					t.Errorf("%s: the two reads gave %v, want %v", c.name, got, c.want)
				}
			}
			return nil
		})
	})
}

// TestNewestPositionIgnoresGroupAndExpiry checks newestPosition on an empty
// inbox, with only young rows, and with several expired rows of another group
// sharing the newest millisecond planted out of id order.
func TestNewestPositionIgnoresGroupAndExpiry(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		e.on(t, host{}).drive(t, func(_ context.Context, reg *core.Registry) error {
			s := product(t, reg)
			ctx := tenantCtx(t, reg, "acme")

			empty, err := s.newestPosition(ctx, "user-empty", 1000)
			if err != nil {
				t.Fatalf("newestPosition on an empty inbox: %v", err)
			}
			if empty != (position{}) {
				t.Errorf("newestPosition on an empty inbox is %+v, want the zero position", empty)
			}

			plant(t, s, "acme", message{ID: "y1", RecipientUserID: "young", TypeKey: "t", CreatedAt: 1200})
			plant(t, s, "acme", message{ID: "y2", RecipientUserID: "young", TypeKey: "t", CreatedAt: 1500})
			young, err := s.newestPosition(ctx, "young", 1000)
			if err != nil {
				t.Fatalf("newestPosition with only young rows: %v", err)
			}
			if young != (position{}) {
				t.Errorf("newestPosition with only young rows is %+v, want the zero position", young)
			}

			plant(t, s, "acme", message{ID: "n1", RecipientUserID: "user-1", TypeKey: "t", Group: "billing", CreatedAt: 100})
			plant(t, s, "acme", message{ID: "g1", RecipientUserID: "user-1", TypeKey: "t", Group: "security", CreatedAt: 200})
			for _, id := range []string{"e2", "e4", "e1", "e3"} {
				plant(t, s, "acme", message{ID: id, RecipientUserID: "user-1", TypeKey: "t", Group: "security", ExpiresAt: msPtr(50), CreatedAt: 300})
			}
			plant(t, s, "acme", message{ID: "other-user", RecipientUserID: "user-2", TypeKey: "t", CreatedAt: 500})
			plant(t, s, "globex", message{ID: "other-tenant", RecipientUserID: "user-1", TypeKey: "t", CreatedAt: 600})

			for _, tc := range []struct {
				until int64
				want  position
			}{
				{until: 250, want: position{at: 200, id: "g1"}},
				{until: 300, want: position{at: 300, id: "e4"}},
				{until: 9999, want: position{at: 300, id: "e4"}},
			} {
				got, err := s.newestPosition(ctx, "user-1", tc.until)
				if err != nil {
					t.Errorf("newestPosition until %d: %v", tc.until, err)
					continue
				}
				if got != tc.want {
					t.Errorf("newestPosition until %d is %+v, want %+v", tc.until, got, tc.want)
				}
			}
			return nil
		})
	})
}

// TestFirstWrittenAfterReturnsTheFirstWriteTime checks the earliest write
// time after a time, including no such row and another inbox's rows.
func TestFirstWrittenAfterReturnsTheFirstWriteTime(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		e.on(t, host{}).drive(t, func(_ context.Context, reg *core.Registry) error {
			s := product(t, reg)
			ctx := tenantCtx(t, reg, "acme")
			plant(t, s, "acme", message{ID: "a", RecipientUserID: "user-1", TypeKey: "t", CreatedAt: 100})
			plant(t, s, "acme", message{ID: "b", RecipientUserID: "user-1", TypeKey: "t", CreatedAt: 200})
			plant(t, s, "acme", message{ID: "c", RecipientUserID: "user-1", TypeKey: "t", CreatedAt: 200})
			plant(t, s, "acme", message{ID: "d", RecipientUserID: "user-1", TypeKey: "t", CreatedAt: 300})
			plant(t, s, "acme", message{ID: "other-user", RecipientUserID: "user-2", TypeKey: "t", CreatedAt: 150})
			plant(t, s, "globex", message{ID: "other-tenant", RecipientUserID: "user-1", TypeKey: "t", CreatedAt: 150})

			for _, tc := range []struct {
				recipient string
				at        int64
				want      int64
				found     bool
			}{
				{recipient: "user-1", at: 0, want: 100, found: true},
				{recipient: "user-1", at: 100, want: 200, found: true},
				{recipient: "user-1", at: 150, want: 200, found: true},
				{recipient: "user-1", at: 200, want: 300, found: true},
				{recipient: "user-1", at: 300, want: 0, found: false},
				{recipient: "user-empty", at: 0, want: 0, found: false},
			} {
				got, found, err := s.firstWrittenAfter(ctx, tc.recipient, tc.at)
				if err != nil {
					t.Errorf("firstWrittenAfter(%q, %d): %v", tc.recipient, tc.at, err)
					continue
				}
				if found != tc.found || (found && got != tc.want) {
					t.Errorf("firstWrittenAfter(%q, %d) = %d, %v; want %d, %v",
						tc.recipient, tc.at, got, found, tc.want, tc.found)
				}
			}
			return nil
		})
	})
}

var (
	createdAtLowerBound = regexp.MustCompile(`created_at\s*(?:>=|>)\s*(?:'?-?\d+'?(?:::\w+)?|\?|\$\d+)`)
	createdAtUpperBound = regexp.MustCompile(`created_at\s*(?:<=|<)\s*(?:'?-?\d+'?(?:::\w+)?|\?|\$\d+)`)
)

func explainLines(t *testing.T, rows *sql.Rows) string {
	t.Helper()
	defer func() { _ = rows.Close() }()
	columns, err := rows.Columns()
	if err != nil {
		t.Fatalf("reading the explain columns: %v", err)
	}
	values := make([]any, len(columns))
	pointers := make([]any, len(columns))
	for i := range values {
		pointers[i] = &values[i]
	}
	var plan strings.Builder
	for rows.Next() {
		if err := rows.Scan(pointers...); err != nil {
			t.Fatalf("scanning the explain row: %v", err)
		}
		parts := make([]string, len(values))
		for i, value := range values {
			switch typed := value.(type) {
			case nil:
				parts[i] = "NULL"
			case []byte:
				parts[i] = string(typed)
			default:
				parts[i] = fmt.Sprint(typed)
			}
		}
		plan.WriteString(strings.Join(parts, " | "))
		plan.WriteByte('\n')
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("reading the explain rows: %v", err)
	}
	return plan.String()
}

func queryPlan(t *testing.T, ctx context.Context, e engine, s *inboxStore, statement string, vars []any) string {
	t.Helper()
	if e.name == "postgres" {
		tx := s.handle.Begin()
		if tx.Error != nil {
			t.Fatalf("starting the explain transaction: %v", tx.Error)
		}
		defer func() { _ = tx.Rollback().Error }()
		if _, err := tx.Statement.ConnPool.ExecContext(ctx, "SET LOCAL enable_seqscan = off"); err != nil {
			t.Fatalf("turning sequential scans off: %v", err)
		}
		rows, err := tx.Statement.ConnPool.QueryContext(ctx, "EXPLAIN "+statement, vars...)
		if err != nil {
			t.Fatalf("running the explain: %v", err)
		}
		return explainLines(t, rows)
	}
	rows, err := s.handle.Statement.ConnPool.QueryContext(ctx, "EXPLAIN QUERY PLAN "+statement, vars...)
	if err != nil {
		t.Fatalf("running the explain: %v", err)
	}
	return explainLines(t, rows)
}

func checkRecipientIndexPlan(t *testing.T, e engine, plan string) {
	t.Helper()
	if !strings.Contains(plan, "in_app_messages_recipient_idx") {
		t.Errorf("the plan does not use in_app_messages_recipient_idx:\n%s", plan)
	}
	var bounds string
	for _, line := range strings.Split(plan, "\n") {
		if e.name == "postgres" {
			if strings.Contains(line, "Index Cond:") {
				bounds += line + "\n"
			}
		} else if strings.Contains(line, "in_app_messages_recipient_idx") {
			bounds += line + "\n"
		}
	}
	if bounds == "" {
		t.Errorf("the plan carries no index condition for in_app_messages_recipient_idx:\n%s", plan)
	}
	if !createdAtLowerBound.MatchString(bounds) {
		t.Errorf("the index condition has no lower bound on created_at:\n%s", plan)
	}
	if !createdAtUpperBound.MatchString(bounds) {
		t.Errorf("the index condition has no upper bound on created_at:\n%s", plan)
	}
}

// TestNewMessagesUsesTheRecipientIndex checks that both statements newMessages
// issues search in_app_messages_recipient_idx with lower and upper bounds on
// created_at, each explained with its captured values bound.
func TestNewMessagesUsesTheRecipientIndex(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		e.on(t, host{}).drive(t, func(_ context.Context, reg *core.Registry) error {
			s := product(t, reg)
			ctx := tenantCtx(t, reg, "acme")
			for i := 0; i < 20; i++ {
				plant(t, s, "acme", message{
					ID: fmt.Sprintf("p%03d", i), RecipientUserID: "user-1", TypeKey: "t",
					Group: "billing", CreatedAt: 1000 + int64(i),
				})
			}

			var (
				boundSQL  string
				boundVars []any
				rowsSQL   string
				rowsVars  []any
			)
			const callbackName = "test:capture-new-message-statements"
			err := s.handle.Callback().Query().After("gorm:query").Register(callbackName, func(tx *gorm.DB) {
				sql := tx.Statement.SQL.String()
				if !strings.Contains(sql, tableName) {
					return
				}
				switch {
				case strings.Contains(sql, "ORDER BY created_at DESC"):
					boundSQL = sql
					boundVars = append([]any(nil), tx.Statement.Vars...)
				case strings.Contains(sql, "ORDER BY created_at ASC"):
					rowsSQL = sql
					rowsVars = append([]any(nil), tx.Statement.Vars...)
				}
			})
			if err != nil {
				t.Fatalf("registering the capture callback: %v", err)
			}
			_, err = s.newMessages(ctx, newMessagesQuery{
				recipient: "user-1", group: "billing",
				after: position{at: 1000, id: "p000"}, until: 2000, now: 2000,
			})
			if err != nil {
				t.Fatalf("reading new messages: %v", err)
			}
			if boundSQL == "" {
				t.Fatal("newMessages did not issue the statement that takes the bound")
			}
			if rowsSQL == "" {
				t.Fatal("newMessages did not issue the rows statement")
			}
			for _, tc := range []struct {
				name string
				sql  string
				vars []any
			}{
				{name: "bound", sql: boundSQL, vars: boundVars},
				{name: "rows", sql: rowsSQL, vars: rowsVars},
			} {
				t.Run(tc.name, func(t *testing.T) {
					plan := queryPlan(t, ctx, e, s, tc.sql, tc.vars)
					checkRecipientIndexPlan(t, e, plan)
				})
			}
			return nil
		})
	})
}
