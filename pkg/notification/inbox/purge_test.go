package inbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/authn/authntest"
	"github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/mcp/events"
	"github.com/vislake/speed/pkg/notification"
	"github.com/vislake/speed/pkg/tenant/catalog"
)

type lineCapture struct {
	mu     sync.Mutex
	lines  []string
	levels []slog.Level
}

func (h *lineCapture) Enabled(context.Context, slog.Level) bool { return true }

func (h *lineCapture) Handle(_ context.Context, r slog.Record) error {
	line := r.Message
	r.Attrs(func(a slog.Attr) bool {
		line += " " + a.Key + "=" + fmt.Sprint(a.Value.Any())
		return true
	})
	h.mu.Lock()
	defer h.mu.Unlock()
	h.lines = append(h.lines, line)
	h.levels = append(h.levels, r.Level)
	return nil
}

func (h *lineCapture) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *lineCapture) WithGroup(string) slog.Handler      { return h }

func (h *lineCapture) records() ([]string, []slog.Level) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.lines...), append([]slog.Level(nil), h.levels...)
}

func (h *lineCapture) linesOf() []string {
	lines, _ := h.records()
	return lines
}

func (h *lineCapture) warnings() []string {
	lines, levels := h.records()
	var out []string
	for i, level := range levels {
		if level >= slog.LevelWarn {
			out = append(out, lines[i])
		}
	}
	return out
}

func fixedClock(at int64) func() time.Time {
	return func() time.Time { return time.UnixMilli(at) }
}

// watchedContext records that its Done channel was read. Stop reads Done only
// after it has decided to wait for the loop, so the signal tells the test that
// Stop has reached its wait.
type watchedContext struct {
	context.Context
	once   sync.Once
	looked chan struct{}
}

func (c *watchedContext) Done() <-chan struct{} {
	c.once.Do(func() { close(c.looked) })
	return nil
}

func waitFor(t *testing.T, limit time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(limit)
	for {
		if cond() {
			return
		}
		if !time.Now().Before(deadline) {
			t.Fatalf("timed out after %s waiting for %s", limit, what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func plantBatch(t *testing.T, s *inboxStore, tenantID string, rows []message) {
	t.Helper()
	const insert = `INSERT INTO ` + tableName + ` (tenant_id, id, recipient_user_id, type_key, "group", title, body, ` +
		`params, link, dedupe_key, expires_at, read_at, created_at, updated_at) ` +
		`VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`
	err := s.handle.Transaction(func(tx *gorm.DB) error {
		for _, r := range rows {
			if r.Params == "" {
				r.Params = "null"
			}
			if r.DedupeKey == "" {
				r.DedupeKey = "plant:" + r.ID
			}
			if r.CreatedAt == 0 {
				r.CreatedAt = 1
			}
			if r.UpdatedAt == 0 {
				r.UpdatedAt = r.CreatedAt
			}
			if execErr := tx.Exec(insert, tenantID, r.ID, r.RecipientUserID, r.TypeKey, r.Group, r.Title, r.Body,
				r.Params, r.Link, r.DedupeKey, r.ExpiresAt, r.ReadAt, r.CreatedAt, r.UpdatedAt).Error; execErr != nil {
				return execErr
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("planting %d rows: %v", len(rows), err)
	}
}

func applyMigration(t *testing.T, s *inboxStore, dialect, name string) {
	t.Helper()
	body, err := fs.ReadFile(migrationsFS, dialect+"/"+name)
	if err != nil {
		t.Fatalf("reading the migration %s: %v", name, err)
	}
	var cleaned strings.Builder
	for line := range strings.SplitSeq(string(body), "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "--") {
			continue
		}
		cleaned.WriteString(line)
		cleaned.WriteString("\n")
	}
	for statement := range strings.SplitSeq(cleaned.String(), ";") {
		statement = strings.TrimSpace(statement)
		if statement == "" {
			continue
		}
		if execErr := s.handle.Exec(statement).Error; execErr != nil {
			t.Fatalf("restoring the schema with %s: %v", name, execErr)
		}
	}
}

func driveInboxConfig(t *testing.T, e engine, section map[string]any, depth core.Stage,
	action func(context.Context, *core.Registry) error,
) error {
	t.Helper()
	document := map[string]any{
		"db":           map[string]any{e.section: map[string]any{"dsn": e.locate(t)}},
		"notification": map[string]any{"inbox": section},
	}
	encoded, err := json.Marshal(document)
	if err != nil {
		t.Fatalf("encoding the configuration: %v", err)
	}
	reader := authntest.ConfigReaderAll(t, string(encoded), Module(), e.database, catalog.Module())
	reg := core.New()
	reg.Register(config.Module())
	reg.Supply(reader, config.ModuleName)
	names := []string{config.ModuleName}
	seen := map[string]bool{config.ModuleName: true}
	for _, m := range []core.Module{e.database, catalog.Module(), Module()} {
		if seen[m.Name] {
			continue
		}
		seen[m.Name] = true
		reg.Register(m)
		names = append(names, m.Name)
	}
	if action == nil {
		action = func(context.Context, *core.Registry) error { return nil }
	}
	return reg.Drive(t.Context(), core.Drive{Depth: depth, Participants: names, Action: action})
}

// TestPurgeConfigDefaults checks that the grace period defaults to zero and
// the interval to one hour.
func TestPurgeConfigDefaults(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		e.on(t, host{}).drive(t, func(_ context.Context, reg *core.Registry) error {
			s := product(t, reg)
			if s.purgeAfter != 0 {
				t.Errorf("purge-after defaults to %s, want 0", s.purgeAfter)
			}
			if s.purgeInterval != time.Hour {
				t.Errorf("purge-interval defaults to %s, want 1h", s.purgeInterval)
			}
			return nil
		})
	})
}

// TestPurgeConfigRefusesInvalidValues checks that a negative grace period and a
// zero or negative interval fail the assembly naming the full key.
func TestPurgeConfigRefusesInvalidValues(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		cases := []struct {
			name    string
			section map[string]any
			key     string
		}{
			{
				name:    "negative purge-after",
				section: map[string]any{"purge-after": "-1h"},
				key:     "notification.inbox.purge-after",
			},
			{
				name:    "zero purge-interval",
				section: map[string]any{"purge-interval": "0s"},
				key:     "notification.inbox.purge-interval",
			},
			{
				name:    "negative purge-interval",
				section: map[string]any{"purge-interval": "-1s"},
				key:     "notification.inbox.purge-interval",
			},
			{
				name:    "zero purge-interval with purge on",
				section: map[string]any{"purge-after": "1h", "purge-interval": "0s"},
				key:     "notification.inbox.purge-interval",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				err := driveInboxConfig(t, e, tc.section, core.StagePrepare, nil)
				if !errors.Is(err, notification.ErrInvalidConfig) {
					t.Fatalf("the assembly ended with %v, want ErrInvalidConfig", err)
				}
				if !strings.Contains(err.Error(), tc.key) {
					t.Errorf("the failure does not name %q: %v", tc.key, err)
				}
			})
		}
	})
}

// TestPurgeDeletesExpiredRowsAcrossTenantsAfterGracePeriod checks that one pass
// removes rows expired at least the grace period ago in every tenant and keeps
// younger, unexpired and never-expiring rows.
func TestPurgeDeletesExpiredRowsAcrossTenantsAfterGracePeriod(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		e.on(t, host{}).drive(t, func(_ context.Context, reg *core.Registry) error {
			s := product(t, reg)
			const now = int64(1_700_000_000_000)
			s.purgeAfter = time.Hour
			s.now = fixedClock(now)
			hour := time.Hour.Milliseconds()
			row := func(id string, expires *int64) message {
				return message{ID: id, RecipientUserID: "user-1", TypeKey: "t", Group: "g", ExpiresAt: expires}
			}
			plant(t, s, "acme", row("gone-acme", new(now-2*hour)))
			plant(t, s, "globex", row("gone-globex", new(now-2*hour)))
			plant(t, s, "acme", row("gone-boundary", new(now-hour)))
			plant(t, s, "acme", row("young", new(now-hour/2)))
			plant(t, s, "acme", row("live", new(now+hour)))
			plant(t, s, "acme", row("never", nil))

			s.purgePass(t.Context(), s.purgeAfter)

			rows := rowsOf(t, s)
			for _, id := range []string{"gone-acme", "gone-globex", "gone-boundary"} {
				if _, found := rows[id]; found {
					t.Errorf("the row %q survived the purge", id)
				}
			}
			for _, id := range []string{"young", "live", "never"} {
				if _, found := rows[id]; !found {
					t.Errorf("the row %q was purged", id)
				}
			}
			return nil
		})
	})
}

// TestPurgeStopsAfterTheStatementCap checks that one pass runs at most
// purgeMaxStatements delete statements, leaving the remaining eligible rows for
// the next pass.
func TestPurgeStopsAfterTheStatementCap(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		e.on(t, host{}).drive(t, func(_ context.Context, reg *core.Registry) error {
			s := product(t, reg)
			const now = int64(1_700_000_000_000)
			s.purgeAfter = time.Hour
			s.now = fixedClock(now)
			expired := now - (2 * time.Hour).Milliseconds()
			plant(t, s, "acme", message{
				ID: "cap-row", RecipientUserID: "user-1", TypeKey: "t", Group: "g", ExpiresAt: &expired,
			})

			var statements int
			err := s.handle.Callback().Raw().After("gorm:raw").Register("test:purge-statement-cap", func(tx *gorm.DB) {
				if !strings.Contains(tx.Statement.SQL.String(), "DELETE FROM "+tableName) {
					return
				}
				statements++
				// Make every statement look like a full batch until the cap is
				// reached, then let one more statement report a partial batch so a
				// pass without the cap ends instead of looping forever.
				if statements <= purgeMaxStatements+1 {
					tx.RowsAffected = purgeBatchSize
					return
				}
				tx.RowsAffected = 1
			})
			if err != nil {
				t.Fatalf("registering the delete callback: %v", err)
			}

			s.purgePass(t.Context(), s.purgeAfter)

			if statements != purgeMaxStatements {
				t.Errorf("the pass ran %d delete statement(s), want exactly %d", statements, purgeMaxStatements)
			}
			return nil
		})
	})
}

// TestPurgeDeletesEligibleRowsInBatches checks that one pass deletes more than
// one batch of eligible rows.
func TestPurgeDeletesEligibleRowsInBatches(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		e.on(t, host{}).drive(t, func(_ context.Context, reg *core.Registry) error {
			s := product(t, reg)
			const now = int64(1_700_000_000_000)
			const eligible = 2*purgeBatchSize + 500
			if eligible > purgeBatchSize*purgeMaxStatements {
				t.Fatalf("the case needs %d rows, which exceeds one pass's bound of %d statements",
					eligible, purgeMaxStatements)
			}
			s.purgeAfter = time.Hour
			s.now = fixedClock(now)
			expires := now - (2 * time.Hour).Milliseconds()
			rows := make([]message, eligible)
			for i := range rows {
				rows[i] = message{
					ID:              fmt.Sprintf("batch-%04d", i),
					RecipientUserID: "user-1",
					TypeKey:         "t",
					Group:           "g",
					ExpiresAt:       new(expires),
				}
			}
			plantBatch(t, s, "acme", rows)

			var deleted []int64
			err := s.handle.Callback().Raw().After("gorm:raw").Register("test:purge-batch-rows", func(tx *gorm.DB) {
				if strings.Contains(tx.Statement.SQL.String(), "DELETE FROM "+tableName) {
					deleted = append(deleted, tx.RowsAffected)
				}
			})
			if err != nil {
				t.Fatalf("registering the delete callback: %v", err)
			}

			s.purgePass(t.Context(), s.purgeAfter)

			if n := rowCount(t, s); n != 0 {
				t.Errorf("the table holds %d rows after one pass, want none", n)
			}
			if len(deleted) < 2 {
				t.Errorf("the pass ran %d delete statement(s), want the rows split across batches", len(deleted))
			}
			var removed int64
			for i, n := range deleted {
				if n > purgeBatchSize {
					t.Errorf("delete statement %d removed %d rows, want at most %d", i+1, n, purgeBatchSize)
				}
				removed += n
			}
			if removed != eligible {
				t.Errorf("the delete statements removed %d rows in all, want %d", removed, eligible)
			}
			return nil
		})
	})
}

// TestPurgeLeavesExpiredRowsMarkableUntilPurged checks that an expired row can
// be marked read before the purge and answers not-found after it, and that
// ReadAll counts only the rows still present.
func TestPurgeLeavesExpiredRowsMarkableUntilPurged(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		e.on(t, host{}).drive(t, func(_ context.Context, reg *core.Registry) error {
			s := product(t, reg)
			in := inboxOf(t, reg)
			ctx := tenantCtx(t, reg, "acme")
			const now = int64(1_700_000_000_000)
			s.purgeAfter = time.Hour
			s.now = fixedClock(now)
			expired := now - (2 * time.Hour).Milliseconds()
			plant(t, s, "acme", message{
				ID: "expired-marked", RecipientUserID: "user-1", TypeKey: "t", Group: "g", ExpiresAt: new(expired),
			})
			plant(t, s, "acme", message{
				ID: "expired-unread", RecipientUserID: "user-1", TypeKey: "t", Group: "g", ExpiresAt: new(expired),
			})
			plant(t, s, "acme", message{
				ID: "live-unread", RecipientUserID: "user-1", TypeKey: "t", Group: "g",
			})

			if err := in.MarkRead(ctx, "user-1", "expired-marked"); err != nil {
				t.Fatalf("marking an expired unpurged row read: %v", err)
			}
			if rowsOf(t, s)["expired-marked"].ReadAt == nil {
				t.Fatal("the expired row was not marked read")
			}

			s.purgePass(ctx, s.purgeAfter)

			rows := rowsOf(t, s)
			if _, found := rows["expired-marked"]; found {
				t.Error("the purged row named by a prior mark-read survived the purge")
			}
			if _, found := rows["expired-unread"]; found {
				t.Error("the purged unread row survived the purge")
			}
			for _, id := range []string{"expired-marked", "expired-unread"} {
				err := in.MarkRead(ctx, "user-1", id)
				if !errors.Is(err, notification.ErrMessageNotFound) {
					t.Errorf("marking the purged row %q gave %v, want ErrMessageNotFound", id, err)
				}
			}
			n, err := in.ReadAll(ctx, "user-1")
			if err != nil {
				t.Fatalf("marking all read after the purge: %v", err)
			}
			if n != 1 {
				t.Errorf("ReadAll marked %d rows, want only the live row", n)
			}
			return nil
		})
	})
}

// TestPurgeKeepsEventPositionOnAPurgedRowValid checks that an MCP event read
// from the position of a purged row returns the later messages without
// marking the page truncated.
func TestPurgeKeepsEventPositionOnAPurgedRowValid(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		registry := &eventRegistry{}
		e.on(t, withRegistry(host{}, registry)).drive(t, func(_ context.Context, reg *core.Registry) error {
			s := product(t, reg)
			_ = tenantCtx(t, reg, "acme")
			source := messageSourceOf(t, registry)
			const now = int64(1_700_000_000_000)
			source.delay = 0
			source.now = fixedClock(now)
			s.purgeAfter = time.Hour
			s.now = fixedClock(now)
			purgedID := eventUUID(101)
			laterID := eventUUID(102)
			plant(t, s, "acme", message{
				ID: purgedID, RecipientUserID: "user-1", TypeKey: "t", Group: "g",
				ExpiresAt: new(now - (2 * time.Hour).Milliseconds()),
				CreatedAt: now - 5000,
			})
			plant(t, s, "acme", message{
				ID: laterID, RecipientUserID: "user-1", TypeKey: "t", Group: "g",
				CreatedAt: now - 1000,
			})

			s.purgePass(t.Context(), s.purgeAfter)
			rows := rowsOf(t, s)
			if _, found := rows[purgedID]; found {
				t.Fatal("the expired row was not purged")
			}
			if _, found := rows[laterID]; !found {
				t.Fatal("the live row was purged")
			}

			cursor := (position{at: now - 5000, id: purgedID}).String()
			stream := mustOpen(t, source, events.Caller{Account: "user-1", Tenant: "acme"}, `{}`)
			page, err := stream.Read(t.Context(), cursor, time.Time{})
			if err != nil {
				t.Fatalf("Read from the purged row's position: %v", err)
			}
			if page.Truncated {
				t.Errorf("Read from the purged row's position is truncated: %+v", page)
			}
			if len(page.Events) != 1 || page.Events[0].ID != laterID {
				t.Errorf("Read returned %d events, want only the later message %s", len(page.Events), laterID)
			}
			return nil
		})
	})
}

// TestPurgeStartsNoLoopWhenTheGracePeriodIsZero checks that the purge off starts
// no loop, leaves expired rows, and makes Stop a no-op.
func TestPurgeStartsNoLoopWhenTheGracePeriodIsZero(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		e.on(t, host{inbox: map[string]any{"purge-after": "0s", "purge-interval": "20ms"}}).drive(t,
			func(_ context.Context, reg *core.Registry) error {
				s := product(t, reg)
				if s.purgeAfter != 0 {
					t.Errorf("purge-after is %s, want 0", s.purgeAfter)
				}
				if s.purgeInterval != 20*time.Millisecond {
					t.Errorf("purge-interval is %s, want 20ms", s.purgeInterval)
				}
				if s.cancelPurge != nil || s.purgeDone != nil {
					t.Fatalf("a loop was started with the purge off: cancel=%v done=%v", s.cancelPurge, s.purgeDone)
				}
				capture := &lineCapture{}
				s.logger = slog.New(capture)
				plant(t, s, "acme", message{
					ID: "expired", RecipientUserID: "user-1", TypeKey: "t", Group: "g",
					ExpiresAt: new(time.Now().Add(-2 * time.Hour).UnixMilli()),
				})
				if err := Module().Stop(t.Context(), reg, s); err != nil {
					t.Errorf("Stop without a started loop: %v", err)
				}
				if _, found := rowsOf(t, s)["expired"]; !found {
					t.Error("an expired row was purged with the purge off")
				}
				if lines := capture.linesOf(); len(lines) != 0 {
					t.Errorf("Stop without a started loop logged %v, want nothing", lines)
				}
				return nil
			})
	})
}

// TestPurgeRunsAPassWhenItStarts checks that Start runs one pass at once and
// deletes a row that was already eligible.
func TestPurgeRunsAPassWhenItStarts(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		h := e.on(t, host{inbox: map[string]any{"purge-after": "0s"}})
		h.drive(t, func(_ context.Context, reg *core.Registry) error {
			s := product(t, reg)
			now := time.Now().UnixMilli()
			plant(t, s, "acme", message{
				ID: "pre-expired", RecipientUserID: "user-1", TypeKey: "t", Group: "g",
				ExpiresAt: new(now - (2 * time.Hour).Milliseconds()),
			})
			plant(t, s, "acme", message{
				ID: "pre-live", RecipientUserID: "user-1", TypeKey: "t", Group: "g",
				ExpiresAt: new(now + (2 * time.Hour).Milliseconds()),
			})
			return nil
		})

		h.inbox = map[string]any{"purge-after": "1h"}
		var done chan struct{}
		h.drive(t, func(_ context.Context, reg *core.Registry) error {
			s := product(t, reg)
			done = s.purgeDone
			if done == nil {
				t.Fatal("the purge loop was not started")
			}
			waitFor(t, coretest.Scale(5*time.Second), "the purge pass at Start", func() bool {
				_, found := rowsOf(t, s)["pre-expired"]
				return !found
			})
			if _, found := rowsOf(t, s)["pre-live"]; !found {
				t.Error("the live row was purged")
			}
			return nil
		})
		select {
		case <-done:
		default:
			t.Error("the purge loop was still running after the module stopped")
		}
	})
}

// TestPurgeRunsAPassOnEachIntervalUntilStop checks that Start runs a pass at
// once, a later pass deletes a row that becomes eligible afterwards, and Stop
// returns after the loop has exited.
func TestPurgeRunsAPassOnEachIntervalUntilStop(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		h := e.on(t, host{inbox: map[string]any{"purge-after": "1h", "purge-interval": "20ms"}})
		h.depth = core.StageInit
		var done chan struct{}
		h.drive(t, func(_ context.Context, reg *core.Registry) error {
			s := product(t, reg)
			if s.purgeAfter != time.Hour {
				t.Errorf("purge-after is %s, want 1h", s.purgeAfter)
			}
			if s.purgeInterval != 20*time.Millisecond {
				t.Errorf("purge-interval is %s, want 20ms", s.purgeInterval)
			}
			var clock atomic.Int64
			realNow := time.Now().UnixMilli()
			future := realNow + (10 * time.Hour).Milliseconds()
			clock.Store(realNow)
			s.now = func() time.Time { return time.UnixMilli(clock.Load()) }
			capture := &lineCapture{}
			s.logger = slog.New(capture)

			plant(t, s, "acme", message{
				ID: "start-expired", RecipientUserID: "user-1", TypeKey: "t", Group: "g",
				ExpiresAt: new(realNow - (2 * time.Hour).Milliseconds()),
			})
			plant(t, s, "acme", message{
				ID: "kept", RecipientUserID: "user-1", TypeKey: "t", Group: "g",
				ExpiresAt: new(future + (2 * time.Hour).Milliseconds()),
			})
			if err := Module().Start(t.Context(), reg, s); err != nil {
				t.Fatalf("Start: %v", err)
			}
			done = s.purgeDone
			if done == nil {
				t.Fatal("the purge loop was not started")
			}
			waitFor(t, coretest.Scale(5*time.Second), "the purge pass at Start", func() bool {
				_, found := rowsOf(t, s)["start-expired"]
				return !found
			})

			clock.Store(future)
			plant(t, s, "acme", message{
				ID: "later-expired", RecipientUserID: "user-1", TypeKey: "t", Group: "g",
				ExpiresAt: new(future - (2 * time.Hour).Milliseconds()),
			})
			waitFor(t, coretest.Scale(5*time.Second), "a later purge pass", func() bool {
				_, found := rowsOf(t, s)["later-expired"]
				return !found
			})
			if _, found := rowsOf(t, s)["kept"]; !found {
				t.Error("the unexpired row was purged")
			}
			if warnings := capture.warnings(); len(warnings) != 0 {
				t.Errorf("a successful purge wrote %d warning(s): %v", len(warnings), warnings)
			}
			return nil
		})
		select {
		case <-done:
		default:
			t.Error("the purge loop was still running after the module stopped")
		}
	})
}

// TestPurgeKeepsRunningAfterTheStartContextIsCancelled checks that cancelling
// the context handed to Start does not stop the purge loop.
func TestPurgeKeepsRunningAfterTheStartContextIsCancelled(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		h := e.on(t, host{inbox: map[string]any{"purge-after": "1h", "purge-interval": "20ms"}})
		h.depth = core.StageInit
		h.drive(t, func(_ context.Context, reg *core.Registry) error {
			s := product(t, reg)
			const now = int64(1_700_000_000_000)
			s.now = fixedClock(now)
			startCtx, cancel := context.WithCancel(t.Context())
			if err := Module().Start(startCtx, reg, s); err != nil {
				t.Fatalf("Start: %v", err)
			}
			cancel()
			plant(t, s, "acme", message{
				ID: "after-cancel", RecipientUserID: "user-1", TypeKey: "t", Group: "g",
				ExpiresAt: new(now - (2 * time.Hour).Milliseconds()),
			})
			waitFor(t, coretest.Scale(5*time.Second), "a purge pass after the start context ended", func() bool {
				_, found := rowsOf(t, s)["after-cancel"]
				return !found
			})
			return nil
		})
	})
}

// TestPurgeSecondStartLeavesTheRunningLoop checks that a second Start does not
// replace the loop that is already running.
func TestPurgeSecondStartLeavesTheRunningLoop(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		h := e.on(t, host{inbox: map[string]any{"purge-after": "1h", "purge-interval": "20ms"}})
		h.depth = core.StageInit
		var first chan struct{}
		h.drive(t, func(_ context.Context, reg *core.Registry) error {
			s := product(t, reg)
			if err := Module().Start(t.Context(), reg, s); err != nil {
				t.Fatalf("Start: %v", err)
			}
			first = s.purgeDone
			if first == nil {
				t.Fatal("the purge loop was not started")
			}
			if err := Module().Start(t.Context(), reg, s); err != nil {
				t.Fatalf("second Start: %v", err)
			}
			if s.purgeDone != first {
				t.Error("the second Start replaced the running purge loop")
			}
			return nil
		})
		select {
		case <-first:
		default:
			t.Error("the purge loop was still running after the module stopped")
		}
	})
}

// TestPurgeStopWaitsForTheLoopToExit checks that Stop cancels the loop and does
// not return while the pass is still running.
func TestPurgeStopWaitsForTheLoopToExit(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		h := e.on(t, host{inbox: map[string]any{"purge-after": "1h"}})
		h.depth = core.StageInit
		h.drive(t, func(_ context.Context, reg *core.Registry) error {
			s := product(t, reg)
			capture := &lineCapture{}
			s.logger = slog.New(capture)
			entered := make(chan struct{})
			release := make(chan struct{})
			var once sync.Once
			s.now = func() time.Time {
				once.Do(func() { close(entered) })
				<-release
				return time.Now()
			}
			if err := Module().Start(t.Context(), reg, s); err != nil {
				t.Fatalf("Start: %v", err)
			}
			waitFor(t, coretest.Scale(5*time.Second), "the purge loop to enter a pass", func() bool {
				select {
				case <-entered:
					return true
				default:
					return false
				}
			})
			done := s.purgeDone
			stopCtx := &watchedContext{Context: t.Context(), looked: make(chan struct{})}
			stopped := make(chan error, 1)
			go func() { stopped <- Module().Stop(stopCtx, reg, s) }()
			waitFor(t, coretest.Scale(5*time.Second), "Stop to enter its wait for the purge loop", func() bool {
				select {
				case <-stopCtx.looked:
					return true
				default:
					return false
				}
			})
			select {
			case err := <-stopped:
				t.Fatalf("Stop returned (%v) before the purge loop exited", err)
			default:
			}
			select {
			case <-done:
				t.Fatal("the purge loop exited before its pass was released")
			default:
			}
			close(release)
			waitFor(t, coretest.Scale(5*time.Second), "Stop to return", func() bool {
				select {
				case err := <-stopped:
					if err != nil {
						t.Errorf("Stop: %v", err)
					}
					return true
				default:
					return false
				}
			})
			select {
			case <-done:
			default:
				t.Error("Stop returned before the purge loop exited")
			}
			if warnings := capture.warnings(); len(warnings) != 0 {
				t.Errorf("a stopped loop wrote %d warning(s): %v", len(warnings), warnings)
			}
			return nil
		})
	})
}

// TestPurgeStopWarnsWhenItsContextEndsFirst checks that Stop returns nil with
// one warning when its context ends before the loop exits.
func TestPurgeStopWarnsWhenItsContextEndsFirst(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		h := e.on(t, host{inbox: map[string]any{"purge-after": "1h"}})
		h.depth = core.StageInit
		h.drive(t, func(_ context.Context, reg *core.Registry) error {
			s := product(t, reg)
			capture := &lineCapture{}
			s.logger = slog.New(capture)
			entered := make(chan struct{})
			release := make(chan struct{})
			var once sync.Once
			s.now = func() time.Time {
				once.Do(func() { close(entered) })
				<-release
				return time.Now()
			}
			if err := Module().Start(t.Context(), reg, s); err != nil {
				t.Fatalf("Start: %v", err)
			}
			waitFor(t, coretest.Scale(5*time.Second), "the purge loop to enter a pass", func() bool {
				select {
				case <-entered:
					return true
				default:
					return false
				}
			})
			done := s.purgeDone
			stopCtx, cancel := context.WithCancel(t.Context())
			cancel()
			stopped := make(chan error, 1)
			go func() { stopped <- Module().Stop(stopCtx, reg, s) }()
			select {
			case err := <-stopped:
				if err != nil {
					t.Errorf("Stop: %v", err)
				}
			case <-time.After(coretest.Scale(2 * time.Second)):
				close(release)
				t.Fatal("Stop did not return after its context ended")
			}
			warnings := capture.warnings()
			if len(warnings) != 1 {
				t.Errorf("Stop wrote %d warning(s), want one: %v", len(warnings), warnings)
			} else if !strings.Contains(warnings[0], "purge loop did not stop") {
				t.Errorf("the warning is %q, want the purge loop's failure to stop", warnings[0])
			}
			close(release)
			waitFor(t, coretest.Scale(5*time.Second), "the purge loop to exit after release", func() bool {
				select {
				case <-done:
					return true
				default:
					return false
				}
			})
			if err := Module().Stop(t.Context(), reg, s); err != nil {
				t.Errorf("Stop after the loop exited: %v", err)
			}
			return nil
		})
	})
}

// TestPurgeLogsAFailureAndRetriesOnTheNextPass checks that a failed purge
// statement writes one warning through the module's logger and the next pass
// runs again.
func TestPurgeLogsAFailureAndRetriesOnTheNextPass(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		h := e.on(t, host{inbox: map[string]any{"purge-after": "1h"}})
		h.depth = core.StageInit
		var done chan struct{}
		h.drive(t, func(_ context.Context, reg *core.Registry) error {
			s := product(t, reg)
			capture := &lineCapture{}
			s.logger = slog.New(capture)
			const now = int64(1_700_000_000_000)
			s.now = fixedClock(now)
			s.purgeInterval = coretest.Scale(500 * time.Millisecond)
			if err := s.handle.Exec("DROP TABLE " + tableName).Error; err != nil {
				t.Fatalf("dropping the table: %v", err)
			}
			if err := Module().Start(t.Context(), reg, s); err != nil {
				t.Fatalf("Start: %v", err)
			}
			done = s.purgeDone
			if done == nil {
				t.Fatal("the purge loop was not started")
			}
			waitFor(t, coretest.Scale(5*time.Second), "the failed purge pass to log a warning", func() bool {
				return len(capture.warnings()) > 0
			})
			applyMigration(t, s, e.section, "0001_in_app_messages.sql")
			applyMigration(t, s, e.section, "0002_in_app_messages_expiry.sql")
			plant(t, s, "acme", message{
				ID: "retry-expired", RecipientUserID: "user-1", TypeKey: "t", Group: "g",
				ExpiresAt: new(now - (2 * time.Hour).Milliseconds()),
			})
			plant(t, s, "acme", message{
				ID: "retry-live", RecipientUserID: "user-1", TypeKey: "t", Group: "g",
			})
			waitFor(t, coretest.Scale(10*time.Second), "the next purge pass to delete the eligible row", func() bool {
				_, found := rowsOf(t, s)["retry-expired"]
				return !found
			})
			if _, found := rowsOf(t, s)["retry-live"]; !found {
				t.Error("the unexpired row was purged")
			}
			warnings := capture.warnings()
			if len(warnings) != 1 {
				t.Errorf("the purge wrote %d warning(s), want one: %v", len(warnings), warnings)
			} else if !strings.Contains(warnings[0], "purging expired messages failed") {
				t.Errorf("the warning is %q, want the purge failure", warnings[0])
			}
			return nil
		})
		select {
		case <-done:
		default:
			t.Error("the purge loop was still running after the module stopped")
		}
	})
}

// TestPurgeStoppedStatementIsLoggedAtDebugOnly checks that a purge statement
// failing after Stop cancelled its context reports at Debug and not as a
// warning.
func TestPurgeStoppedStatementIsLoggedAtDebugOnly(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		h := e.on(t, host{inbox: map[string]any{"purge-after": "1h", "purge-interval": "1h"}})
		h.depth = core.StageInit
		h.drive(t, func(_ context.Context, reg *core.Registry) error {
			s := product(t, reg)
			capture := &lineCapture{}
			s.logger = slog.New(capture)
			entered := make(chan struct{})
			canceled := make(chan struct{})
			var once sync.Once
			s.now = func() time.Time {
				once.Do(func() { close(entered) })
				<-canceled
				return time.Now()
			}
			if err := Module().Start(t.Context(), reg, s); err != nil {
				t.Fatalf("Start: %v", err)
			}
			waitFor(t, coretest.Scale(5*time.Second), "the purge loop to enter a pass", func() bool {
				select {
				case <-entered:
					return true
				default:
					return false
				}
			})
			innerCancel := s.cancelPurge
			s.cancelPurge = func() { innerCancel(); close(canceled) }
			stopped := make(chan error, 1)
			go func() { stopped <- Module().Stop(t.Context(), reg, s) }()
			select {
			case err := <-stopped:
				if err != nil {
					t.Fatalf("Stop: %v", err)
				}
			case <-time.After(coretest.Scale(5 * time.Second)):
				t.Fatal("Stop did not return after the pass failed")
			}
			lines, levels := capture.records()
			if len(lines) != 1 || levels[0] != slog.LevelDebug {
				t.Errorf("a stopped statement logged (lines %v, levels %v), want one Debug record", lines, levels)
			}
			return nil
		})
	})
}

// TestPurgeMigrationCreatesTheExpiryIndex checks that the second migration adds
// the partial index on expires_at.
func TestPurgeMigrationCreatesTheExpiryIndex(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		e.on(t, host{}).drive(t, func(_ context.Context, reg *core.Registry) error {
			s := product(t, reg)
			var row struct {
				DDL string `gorm:"column:ddl"`
			}
			var err error
			switch e.section {
			case "sqlite":
				err = s.handle.Raw("SELECT sql AS ddl FROM sqlite_master WHERE type = 'index' AND name = ?",
					"in_app_messages_expires_idx").Scan(&row).Error
			default:
				err = s.handle.Raw("SELECT indexdef AS ddl FROM pg_indexes WHERE schemaname = current_schema() "+
					"AND indexname = ?", "in_app_messages_expires_idx").Scan(&row).Error
			}
			if err != nil {
				t.Fatalf("reading the index definition: %v", err)
			}
			if row.DDL == "" {
				t.Fatal("the migration did not create in_app_messages_expires_idx")
			}
			ddl := strings.ToLower(row.DDL)
			if !strings.Contains(ddl, "where") || !strings.Contains(ddl, "expires_at is not null") {
				t.Errorf("the index is not the partial index on expires_at: %q", row.DDL)
			}
			return nil
		})
	})
}
