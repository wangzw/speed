package session

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/vislake/speed/pkg/db"
	"github.com/vislake/speed/pkg/internal/sqlitedialect"
)

type rawTimeZoneDatabase struct{ handle *gorm.DB }

func (d rawTimeZoneDatabase) DB() *gorm.DB           { return d.handle }
func (rawTimeZoneDatabase) Dialect() db.Dialect      { return db.SQLite }
func (rawTimeZoneDatabase) BlindIndex(string) string { return "" }
func (rawTimeZoneDatabase) Open(context.Context, string) (*gorm.DB, error) {
	return nil, errors.New("the raw time-zone fixture opens no further connection")
}

// openRawTimeZoneDatabase opens SQLite without pkg/db's defaults, with a
// locator that names only _time_format=sqlite and no _timezone, so the driver
// performs no timezone conversion on stored or bound times. The UTC guards
// rely on that: a value the module writes or compares outside UTC reaches
// SQLite with its own offset instead of being folded into a configured zone.
func openRawTimeZoneDatabase(t *testing.T, dsn string) db.Database {
	t.Helper()
	pool, err := sql.Open(sqlitedialect.DriverName, dsn)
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
	return rawTimeZoneDatabase{handle: handle}
}

func newTimeZoneFixture(t *testing.T) *fixture {
	t.Helper()
	d := dialects[0]
	d.newDSN = func(t *testing.T) string {
		return filepath.Join(t.TempDir(), "sessions.db") + "?_time_format=sqlite"
	}
	d.open = openRawTimeZoneDatabase
	return newFixture(t, d)
}

// SQLite keeps a time as text and compares it as a string, so a reading left
// in the machine's zone would not compare with one written in UTC.
func TestTheSessionPeriodsAreJudgedInUTCUnderANonUTCLocalZone(t *testing.T) {
	newYork, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatalf("load zone: %v", err)
	}
	saved := time.Local
	time.Local = newYork
	t.Cleanup(func() { time.Local = saved })

	f := newTimeZoneFixture(t)
	f.accounts.add(alice, nil)
	// The clock reads in the local zone, as a wall clock would.
	start := time.Date(2026, time.October, 11, 8, 0, 0, 0, newYork)
	f.clock.mu.Lock()
	f.clock.t = start
	f.clock.mu.Unlock()

	issued := f.create(newBrowser(alice))
	if got := outcomeOf(f.verify(issued.Token)); got.String() != "authenticated" {
		t.Fatalf("the verify under a non-UTC local zone answered %s", got)
	}

	row := f.row(issued.ID)
	if row.CreatedAt.Location() != time.UTC {
		t.Errorf("the created_at reads in %v, want UTC", row.CreatedAt.Location())
	}
	if want := start.Add(defaults.AbsoluteTimeout); !row.ExpiresAt.Time.Equal(want) {
		t.Errorf("expires_at = %s, want the absolute period %s from the creation", row.ExpiresAt.Time, want)
	}

	f.clock.Advance(defaults.IdleTimeout + time.Second)
	if got := outcomeOf(f.verify(issued.Token)); got.String() != "denied" {
		t.Errorf("past the idle period the verdict is %s, want denied", got)
	}
}

// The valid-after comparison against the account is in UTC too: a session made
// before the account's valid-after instant is refused whatever the local zone.
func TestTheValidAfterComparisonHoldsUnderANonUTCLocalZone(t *testing.T) {
	newYork, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatalf("load zone: %v", err)
	}
	saved := time.Local
	time.Local = newYork
	t.Cleanup(func() { time.Local = saved })

	f := newTimeZoneFixture(t)
	f.accounts.add(alice, nil)
	f.clock.mu.Lock()
	f.clock.t = time.Date(2026, time.October, 11, 8, 0, 0, 0, newYork)
	f.clock.mu.Unlock()
	issued := f.create(newBrowser(alice))

	f.clock.Advance(time.Minute)
	f.disable(alice)
	f.enable(alice)
	f.p.caches().accounts.Invalidate(string(alice))

	if got := outcomeOf(f.verify(issued.Token)); got.String() != "denied" {
		t.Errorf("a session older than valid_after is %s under a non-UTC local zone, want denied", got)
	}
}
