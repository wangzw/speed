package account

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/db"
	"github.com/vislake/speed/pkg/internal/sqlitedialect"
)

// newTimeZoneHandle opens SQLite without pkg/db's defaults, with a locator
// that names only _time_format=sqlite and no _timezone, so the driver performs
// no timezone conversion on stored or bound times. The UTC guards rely on
// that: a value the module writes or compares outside UTC reaches SQLite with
// its own offset instead of being folded into a configured zone.
func newTimeZoneHandle(t *testing.T, path string) *gorm.DB {
	t.Helper()
	pool, err := sql.Open(sqlitedialect.DriverName, path+"?_time_format=sqlite")
	if err != nil {
		t.Fatalf("opening the raw SQLite pool: %v", err)
	}
	t.Cleanup(func() {
		if closeErr := pool.Close(); closeErr != nil {
			t.Errorf("closing the raw SQLite pool: %v", closeErr)
		}
	})
	handle, err := gorm.Open(&sqlitedialect.Dialector{Conn: pool}, &gorm.Config{Logger: logger.Discard})
	if err != nil {
		t.Fatalf("opening the raw SQLite handle: %v", err)
	}
	return handle
}

func newTimeZoneHarness(t *testing.T, dialect db.Dialect) *harness {
	t.Helper()
	var database db.Database
	if dialect == db.SQLite {
		database = stubDatabase{handle: newTimeZoneHandle(t, filepath.Join(t.TempDir(), "account.db")), dialect: dialect}
	} else {
		open, ok := databaseOpeners[dialect]
		if !ok {
			t.Fatalf("account: this build runs no case on the %s engine", dialect)
		}
		database = open(t)
	}
	handle := quietly(database.DB())
	applyMigrations(t, handle, dialect)
	cfg, err := configDefaults.resolve()
	if err != nil {
		t.Fatalf("resolving the default configuration: %v", err)
	}
	p := newProduct(stubDatabase{handle: handle, dialect: dialect}, cfg)
	h := &harness{
		t: t, p: p, handle: handle, dialect: dialect,
		clock: newTestClock(), logs: &logBuffer{}, bus: &recordingBus{}, hook: &recordingHook{}, set: &fakeSettings{},
	}
	p.now = h.clock.read
	p.logger = slog.New(slog.NewTextHandler(h.logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	p.bus = h.bus
	p.hooks = []authn.AccountLifecycle{h.hook}
	t.Cleanup(func() { p.stop(context.Background()) })
	return h
}

func forEachTimeZoneDialect(t *testing.T, run func(t *testing.T, h *harness)) {
	t.Helper()
	for _, dialect := range dialectsUnderTest {
		t.Run(string(dialect), func(t *testing.T) {
			run(t, newTimeZoneHarness(t, dialect))
		})
	}
}

// Every time the module writes goes through internal/clock in UTC, so another zone does not break SQLite's string comparison of times.
func TestTimeComparisonsHoldWithANonUTCCLock(t *testing.T) {
	t.Setenv("TZ", "America/New_York")
	loc, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatalf("loading the zone: %v", err)
	}
	forEachTimeZoneDialect(t, func(t *testing.T, h *harness) {
		ctx := context.Background()
		h.p.now = func() time.Time { return h.clock.read().In(loc) }

		id := h.user("zoned", "correct horse battery")
		base := h.clock.read()
		if err := h.p.SetStatus(ctx, id, authn.StatusDisabled, authn.ReasonAdmin); err != nil {
			t.Fatalf("disabling: %v", err)
		}
		var row accountRow
		if err := h.handle.Where("id = ?", id.String()).Take(&row).Error; err != nil {
			t.Fatalf("reading back: %v", err)
		}
		want := base.Truncate(time.Second).Add(time.Second)
		got := utc(row.ValidAfter)
		if !got.Equal(want) || got.Location() != time.UTC {
			t.Errorf("valid_after is %v in %v, want the UTC %v regardless of the clock's zone",
				row.ValidAfter, got.Location(), want)
		}

		const key = "zoned-key"
		for range defaults.ThrottleFreeAttempts + 1 {
			if _, err := h.p.Fail(ctx, authn.ScopeIdentifier, key); err != nil {
				t.Fatalf("failing: %v", err)
			}
		}
		if wait, err := h.p.Check(ctx, authn.ScopeIdentifier, key); err != nil || wait <= 0 || wait > 2*time.Second {
			t.Errorf("Check gave %v and %v, want a positive wait under two seconds", wait, err)
		}
		h.clock.advance(3 * time.Second)
		if wait, err := h.p.Check(ctx, authn.ScopeIdentifier, key); err != nil || wait != 0 {
			t.Errorf("Check after the lock gave %v and %v, want no wait", wait, err)
		}

		service := h.service("zoned-robot")
		expiry := h.clock.read().Add(time.Hour)
		_, secret, err := h.p.CreateServiceSecret(ctx, service, "ci", &expiry)
		if err != nil {
			t.Fatalf("making a secret: %v", err)
		}
		if _, _, _, err := h.p.VerifyServiceSecret(ctx, service.String(), secret); err != nil {
			t.Errorf("a live secret gave %v, want it accepted", err)
		}
		h.clock.advance(2 * time.Hour)
		if _, _, _, err := h.p.VerifyServiceSecret(ctx, service.String(), secret); !errors.Is(err, authn.ErrInvalidCredentials) {
			t.Errorf("an expired secret gave %v, want ErrInvalidCredentials", err)
		}
	})
}
