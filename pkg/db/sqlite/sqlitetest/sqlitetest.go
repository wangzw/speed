// Package sqlitetest opens a migrated SQLite database for a host's tests.
package sqlitetest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"testing"

	"github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/db"
	"github.com/vislake/speed/pkg/db/sqlite"
	"github.com/vislake/speed/pkg/internal/configtest"
)

// Open returns a db.Database handle on a separate database file in the test's temporary
// directory, with the given modules' migrations applied and their plugins installed. It drives
// db.sqlite and those modules to the migration stage in its own assembly and holds the handle
// until the test's cleanup closes the pool. Configuration carries only db.sqlite.dsn: optional
// items take their defaults, and a missing required item or a failing stage fails the test. It
// calls t.Fatalf on failure, so it must run on the test's goroutine, and calls t.Errorf from
// cleanup when shutdown fails. A module whose name is the same as one Open itself registers
// (config or db.sqlite), or a module name given twice, makes Open panic, naming the module,
// before it assembles anything.
func Open(t testing.TB, modules ...core.Module) db.Database {
	t.Helper()

	seen := make(map[string]bool, len(modules))
	for _, module := range modules {
		if module.Name == config.ModuleName || module.Name == sqlite.ModuleName {
			panic(fmt.Sprintf("sqlitetest: module %q is registered by the fixture and cannot be given to Open", module.Name))
		}
		if seen[module.Name] {
			panic(fmt.Sprintf("sqlitetest: module %q is given to Open more than once", module.Name))
		}
		seen[module.Name] = true
	}

	engine := sqlite.Module()
	// An escaped file: URI, because SQLite reads a plain path's ? as the start of its parameters.
	locator := (&url.URL{
		Scheme: "file",
		Path:   filepath.Join(t.TempDir(), "sqlite.db"),
	}).String()
	body, err := json.Marshal(map[string]any{
		"db": map[string]any{
			"sqlite": map[string]any{"dsn": locator},
		},
	})
	if err != nil {
		t.Fatalf("opening the SQLite fixture: encoding its configuration: %v", err)
		return nil
	}
	reader := configtest.Reader(t, string(body), append([]core.Module{engine}, modules...)...)

	reg := core.New()
	reg.Register(config.Module())
	reg.Register(engine)
	for _, module := range modules {
		reg.Register(module)
	}
	reg.Supply(reader, config.ModuleName)

	participants := make([]string, 0, len(modules)+1)
	participants = append(participants, sqlite.ModuleName)
	for _, module := range modules {
		participants = append(participants, module.Name)
	}

	delivered := make(chan db.Database, 1)
	release := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- reg.Drive(context.Background(), core.Drive{
			Depth:        core.StageMigrate,
			Participants: participants,
			Action: func(_ context.Context, reg *core.Registry) error {
				database, err := core.Resolve[db.Database](reg)
				if err != nil {
					return err
				}
				delivered <- database
				<-release
				return nil
			},
		})
	}()
	select {
	case database := <-delivered:
		t.Cleanup(func() {
			close(release)
			if err := <-done; err != nil {
				t.Errorf("shutting the SQLite fixture assembly down: %v", err)
			}
		})
		return database
	case err := <-done:
		if err == nil {
			err = errors.New("the drive ended without delivering the database capability")
		}
		t.Fatalf("opening the SQLite fixture: %v", err)
		return nil
	}
}
