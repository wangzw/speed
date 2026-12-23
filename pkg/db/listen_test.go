package db_test

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vislake/speed/pkg/db"
	"github.com/vislake/speed/pkg/internal/dbtest"
)

// TestListenIsUnsupportedOnSQLite checks that an engine that supplies no listening
// connection refuses Listen with errors.ErrUnsupported.
func TestListenIsUnsupportedOnSQLite(t *testing.T) {
	database := dbtest.SQLite(t, filepath.Join(t.TempDir(), "listen.db"), nil)
	notifications, err := db.Listen(t.Context(), database, "speed_changelog")
	if notifications != nil {
		t.Errorf("Listen on SQLite returned a %T, want no listening connection", notifications)
	}
	if !errors.Is(err, errors.ErrUnsupported) {
		t.Fatalf("Listen on SQLite returned %v, want errors.ErrUnsupported", err)
	}
}

// TestListenIsUnsupportedOnAForeignDatabase checks that an instance this package's New
// did not build, including a nil database, is refused as unsupported.
func TestListenIsUnsupportedOnAForeignDatabase(t *testing.T) {
	for _, c := range []struct {
		name     string
		database db.Database
	}{
		{"the test's own implementation", &hostDatabase{}},
		{"nil", nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			notifications, err := db.Listen(t.Context(), c.database, "speed_changelog")
			if notifications != nil {
				t.Errorf("Listen on %s returned a %T, want no listening connection", c.name, notifications)
			}
			if !errors.Is(err, errors.ErrUnsupported) {
				t.Fatalf("Listen on %s returned %v, want errors.ErrUnsupported", c.name, err)
			}
		})
	}
}

// TestListenRefusesAnInvalidChannelBeforeAnyConnection checks that a channel outside
// the permitted shape is refused with a plain channel error, not an engine refusal.
func TestListenRefusesAnInvalidChannelBeforeAnyConnection(t *testing.T) {
	database := dbtest.SQLite(t, filepath.Join(t.TempDir(), "listen.db"), nil)
	for _, c := range []struct {
		name  string
		value string
	}{
		{"empty", ""},
		{"64 bytes", strings.Repeat("a", 64)},
		{"upper case", "SpeedChangelog"},
		{"quote", `speed"changelog`},
		{"leading digit", "1speed"},
	} {
		t.Run(c.name, func(t *testing.T) {
			notifications, err := db.Listen(t.Context(), database, c.value)
			if notifications != nil {
				t.Errorf("Listen with channel %q returned a %T, want no listening connection", c.value, notifications)
			}
			if err == nil {
				t.Fatalf("Listen with channel %q succeeded, want a plain refusal", c.value)
			}
			if !strings.Contains(err.Error(), "channel") {
				t.Errorf("Listen with channel %q returned %v, want a refusal naming the channel", c.value, err)
			}
			if errors.Is(err, errors.ErrUnsupported) || errors.Is(err, db.ErrConnectFailed) {
				t.Errorf("Listen with channel %q returned %v, want the channel refused before the engine is consulted", c.value, err)
			}
		})
	}
}

// TestListenAcceptsAChannelAtTheEdgesOfTheValidShape checks that channel names on the
// permitted boundaries reach the engine, which on SQLite reports errors.ErrUnsupported.
func TestListenAcceptsAChannelAtTheEdgesOfTheValidShape(t *testing.T) {
	database := dbtest.SQLite(t, filepath.Join(t.TempDir(), "listen.db"), nil)
	for _, channel := range []string{"a", "_", "a1_b", strings.Repeat("a", 63)} {
		notifications, err := db.Listen(t.Context(), database, channel)
		if notifications != nil {
			t.Errorf("Listen with channel %q returned a %T, want no listening connection", channel, notifications)
		}
		if !errors.Is(err, errors.ErrUnsupported) {
			t.Errorf("Listen with channel %q returned %v, want errors.ErrUnsupported", channel, err)
		}
	}
}
