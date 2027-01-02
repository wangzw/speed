// Package sqlitetest opens a migrated SQLite database for a host's tests.
package sqlitetest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/db"
	"github.com/vislake/speed/pkg/db/sqlite"
	"github.com/vislake/speed/pkg/internal/configtest"
)

// Options adjusts how OpenWith opens the database; the zero value opens it as Open does.
type Options struct {
	// Query is added to the fixture's own file: locator as its query, encoded with
	// url.Values.Encode, and the database file stays the fixture's. The driver and SQLite read
	// the parameters as they read any locator's, so a per-connection setting such as
	// _pragma=foreign_keys(1) holds on every connection of the pool, and a parameter the engine
	// refuses fails the test. The parameters vfs, modeof and mode, which name a VFS or a file or
	// decide whether the database is a file, make OpenWith panic, naming the parameter, before
	// it assembles anything.
	Query url.Values
	// DeclarationsOnly takes the given modules in for their declarations alone: db.sqlite is the
	// drive's one participant and each given module is listed in its DeclaringOnly with
	// AllResources. Their migrations are applied in dependency order, their BeforeMigrate steps
	// run and their plugins are installed; none of their callbacks runs, their requirements are
	// not checked, no capability they provide can be resolved, and their input items are not
	// loaded, so a required item without a value does not fail the test.
	DeclarationsOnly bool
	// Log, when not nil, receives every record the assembly writes through the log capability,
	// among them the failed-statement records db.sqlite writes when a test provokes a refused
	// write on purpose. The fixture registers a module that provides log.Logger and writes each
	// record, as text, to Log.Log; it keeps no redaction rule. It is meant for the tests of
	// a host, where that output belongs to the test. A given module that provides log.Logger
	// as well makes the assembly fail the test, because the capability then has two providers.
	// When nil, no such module is registered and the records go through the process default
	// logger, as they do for Open.
	Log testing.TB
	// SlowStatementThreshold, when not zero, is written as db.sqlite.slow-statement-threshold in
	// Go duration text, so a statement that runs longer is written as slow. The zero value leaves
	// the item out and db.sqlite takes its default, so zero cannot switch the records off: a host
	// that wants none passes a value larger than any statement takes. A negative value makes
	// db.sqlite refuse the configuration and fails the test.
	SlowStatementThreshold time.Duration
}

// Open returns a db.Database handle on a separate database file in the test's temporary
// directory, with the given modules' migrations applied and their plugins installed. It drives
// db.sqlite and those modules to the migration stage in its own assembly and holds the handle
// until the test's cleanup closes the pool. Configuration carries only db.sqlite.dsn: optional
// items take their defaults, and a missing required item or a failing stage fails the test. It
// calls t.Fatalf on failure, so it must run on the test's goroutine, and calls t.Errorf from
// cleanup when shutdown fails. A module whose name is the same as one Open itself registers
// (config or db.sqlite), or a module name given twice, makes Open panic, naming the module,
// before it assembles anything. It is OpenWith with the zero Options.
func Open(t testing.TB, modules ...core.Module) db.Database {
	t.Helper()
	return OpenWith(t, Options{}, modules...)
}

// configTree returns the db.sqlite configuration the fixture supplies; a zero threshold leaves
// slow-statement-threshold out.
func configTree(locator string, threshold time.Duration) map[string]any {
	settings := map[string]any{"dsn": locator}
	if threshold != 0 {
		settings["slow-statement-threshold"] = threshold.String()
	}
	return map[string]any{"db": map[string]any{"sqlite": settings}}
}

// OpenWith opens the database as Open does, with opts applied. With opts.Log the assembly's log
// records are written to that TB; a given module that provides log.Logger then fails the test.
func OpenWith(t testing.TB, opts Options, modules ...core.Module) db.Database {
	t.Helper()

	seen := make(map[string]bool, len(modules))
	for _, module := range modules {
		if module.Name == config.ModuleName || module.Name == sqlite.ModuleName {
			panic(fmt.Sprintf("sqlitetest: module %q is registered by the fixture and cannot be given to it", module.Name))
		}
		if seen[module.Name] {
			panic(fmt.Sprintf("sqlitetest: module %q is given to the fixture more than once", module.Name))
		}
		seen[module.Name] = true
	}
	for _, key := range slices.Sorted(maps.Keys(opts.Query)) {
		name, _, _ := strings.Cut(key, "\x00")
		switch name {
		case "vfs", "modeof", "mode":
			panic(fmt.Sprintf("sqlitetest: query parameter %q is refused: the fixture owns where the database file is and how it is opened", key))
		}
	}

	engine := sqlite.Module()
	// An escaped file: URI, because SQLite reads a plain path's ? as the start of its parameters.
	locator := (&url.URL{
		Scheme:   "file",
		Path:     filepath.Join(t.TempDir(), "sqlite.db"),
		RawQuery: opts.Query.Encode(),
	}).String()
	body, err := json.Marshal(configTree(locator, opts.SlowStatementThreshold))
	if err != nil {
		t.Fatalf("opening the SQLite fixture: encoding its configuration: %v", err)
		return nil
	}
	readerModules := []core.Module{engine}
	if !opts.DeclarationsOnly {
		readerModules = append(readerModules, modules...)
	}
	reader := configtest.Reader(t, string(body), readerModules...)

	reg := core.New()
	reg.Register(config.Module())
	reg.Register(engine)
	for _, module := range modules {
		reg.Register(module)
	}
	if opts.Log != nil {
		reg.Register(logModule(opts.Log))
	}
	reg.Supply(reader, config.ModuleName)

	participants := []string{sqlite.ModuleName}
	if opts.Log != nil {
		participants = append(participants, logModuleName)
	}
	var declaringOnly []core.Declaration
	if opts.DeclarationsOnly {
		declaringOnly = make([]core.Declaration, 0, len(modules))
		for _, module := range modules {
			declaringOnly = append(declaringOnly, core.Declaration{Name: module.Name, AllResources: true})
		}
	} else {
		for _, module := range modules {
			participants = append(participants, module.Name)
		}
	}

	delivered := make(chan db.Database, 1)
	release := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- reg.Drive(context.Background(), core.Drive{
			Depth:         core.StageMigrate,
			Participants:  participants,
			DeclaringOnly: declaringOnly,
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
