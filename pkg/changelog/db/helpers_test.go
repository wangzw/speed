package db

import (
	"context"
	"encoding/json"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/changelog"
	"github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/db"
	"github.com/vislake/speed/pkg/db/postgres"
	"github.com/vislake/speed/pkg/db/sqlite"
	"github.com/vislake/speed/pkg/internal/configtest"
	pkglog "github.com/vislake/speed/pkg/log"
)

type assemblySpec struct {
	engine    string
	dsn       string
	dbItems   map[string]any
	changelog map[string]any
	extras    []core.Module
}

func sqliteSpec(streams ...changelog.Stream) assemblySpec {
	return assemblySpec{
		engine: "sqlite",
		extras: []core.Module{streamModule("test.streams", streams...)},
	}
}

func streamModule(name string, streams ...changelog.Stream) core.Module {
	resources := make([]any, 0, len(streams))
	for _, s := range streams {
		resources = append(resources, s)
	}
	return core.Module{
		Name:      name,
		Resources: resources,
		Prepare: func(context.Context, *core.Registry) (core.Enablement, error) {
			return core.Enablement{State: core.StateEnabled}, nil
		},
	}
}

func stoodDownModule(name string, streams ...changelog.Stream) core.Module {
	resources := make([]any, 0, len(streams))
	for _, s := range streams {
		resources = append(resources, s)
	}
	return core.Module{
		Name:      name,
		Resources: resources,
		Prepare: func(context.Context, *core.Registry) (core.Enablement, error) {
			return core.Enablement{State: core.StateDisabled, Reason: "test stands this module down"}, nil
		},
	}
}

func assemble(t *testing.T, spec assemblySpec) (*core.Registry, []string) {
	t.Helper()
	engine := spec.engine
	if engine == "" {
		engine = "sqlite"
	}
	if spec.dsn == "" && engine == "sqlite" {
		spec.dsn = filepath.Join(t.TempDir(), "changelog.db")
	}
	var engineModule core.Module
	switch engine {
	case "sqlite":
		engineModule = sqlite.Module()
	case "postgres":
		engineModule = postgres.Module()
	default:
		t.Fatalf("unknown engine %q", engine)
	}
	section := map[string]any{"dsn": spec.dsn}
	for key, value := range spec.dbItems {
		section[key] = value
	}
	document := map[string]any{
		"db": map[string]any{engine: section},
	}
	if len(spec.changelog) > 0 {
		document["changelog"] = map[string]any{"db": spec.changelog}
	}
	encoded, err := json.Marshal(document)
	if err != nil {
		t.Fatalf("encoding the configuration: %v", err)
	}
	modules := []core.Module{engineModule, config.Module(), Module()}
	modules = append(modules, spec.extras...)
	reader := configtest.Reader(t, string(encoded), modules...)

	reg := core.New()
	names := make([]string, 0, len(modules))
	seen := make(map[string]bool, len(modules))
	for _, module := range modules {
		if seen[module.Name] {
			continue
		}
		seen[module.Name] = true
		reg.Register(module)
		names = append(names, module.Name)
	}
	reg.Supply(reader, config.ModuleName)
	return reg, names
}

func driveAssembly(t *testing.T, spec assemblySpec) error {
	t.Helper()
	reg, names := assemble(t, spec)
	return reg.Drive(context.Background(), core.Drive{
		Depth:        core.StageStart,
		Participants: names,
		Action:       func(context.Context, *core.Registry) error { return nil },
	})
}

type liveAssembly struct {
	log       changelog.Log
	positions changelog.Positions
	starter   changelog.Starter
	keyReader changelog.KeyReader
	reader    changelog.PositionReader
	database  db.Database
}

func startAssembly(t *testing.T, spec assemblySpec) *liveAssembly {
	t.Helper()
	reg, names := assemble(t, spec)
	delivered := make(chan *liveAssembly, 1)
	release := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- reg.Drive(context.Background(), core.Drive{
			Depth:        core.StageStart,
			Participants: names,
			Action: func(_ context.Context, reg *core.Registry) error {
				logCap, err := core.Resolve[changelog.Log](reg)
				if err != nil {
					return err
				}
				posCap, err := core.Resolve[changelog.Positions](reg)
				if err != nil {
					return err
				}
				starterCap, err := core.Resolve[changelog.Starter](reg)
				if err != nil {
					return err
				}
				keyCap, err := core.Resolve[changelog.KeyReader](reg)
				if err != nil {
					return err
				}
				readerCap, err := core.Resolve[changelog.PositionReader](reg)
				if err != nil {
					return err
				}
				dbCap, err := core.Resolve[db.Database](reg)
				if err != nil {
					return err
				}
				delivered <- &liveAssembly{
					log: logCap, positions: posCap, starter: starterCap, keyReader: keyCap, reader: readerCap,
					database: dbCap,
				}
				<-release
				return nil
			},
		})
	}()
	select {
	case a := <-delivered:
		t.Cleanup(func() {
			close(release)
			if err := <-done; err != nil {
				t.Errorf("shutting down the assembly: %v", err)
			}
		})
		return a
	case err := <-done:
		t.Fatalf("starting the assembly: %v", err)
		return nil
	}
}

func appendOne(t *testing.T, database db.Database, changelogLog changelog.Log, stream string,
	rec changelog.Record,
) int64 {
	t.Helper()
	var pos int64
	err := database.DB().WithContext(context.Background()).Transaction(func(tx *gorm.DB) error {
		var err error
		pos, err = changelogLog.Append(tx, stream, rec)
		return err
	})
	if err != nil {
		t.Fatalf("appending to stream %q: %v", stream, err)
	}
	return pos
}

func readPage(t *testing.T, database db.Database, changelogLog changelog.Log, stream string,
	after int64, limit int,
) changelog.Page {
	t.Helper()
	page, err := changelogLog.Read(database.DB(), stream, after, limit)
	if err != nil {
		t.Fatalf("reading stream %q after %d: %v", stream, after, err)
	}
	return page
}

func waitClosed(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(coretest.Scale(5 * time.Second)):
		t.Fatalf("timed out waiting for %s", what)
	}
}

func waitOpen(t *testing.T, ch <-chan struct{}, d time.Duration, what string) {
	t.Helper()
	select {
	case <-ch:
		t.Fatalf("%s closed while it should stay open", what)
	case <-time.After(coretest.Scale(d)):
	}
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(coretest.Scale(5 * time.Second))
	for {
		if cond() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(coretest.Scale(2 * time.Millisecond))
	}
}

type captureHandler struct {
	mu      sync.Mutex
	records []slog.Record
}

func (h *captureHandler) Enabled(context.Context, slog.Level) bool { return true }

func (h *captureHandler) Handle(_ context.Context, r slog.Record) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.records = append(h.records, r.Clone())
	return nil
}

func (h *captureHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *captureHandler) WithGroup(string) slog.Handler      { return h }

func (h *captureHandler) atLeast(level slog.Level) []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []string
	for _, rec := range h.records {
		if rec.Level >= level {
			out = append(out, rec.Message)
		}
	}
	return out
}

type testLogger struct {
	logger  *slog.Logger
	handler *captureHandler
}

func newTestLogger() *testLogger {
	h := &captureHandler{}
	return &testLogger{logger: slog.New(h), handler: h}
}

func (l *testLogger) Named(name string) *slog.Logger { return l.logger.With("module", name) }

func (l *testLogger) Redaction() pkglog.Redaction { return testRedaction{} }

type testRedaction struct{}

func (testRedaction) AddKeys(...string)                 {}
func (testRedaction) AddPattern(string, pkglog.Matcher) {}

func (l *testLogger) module() core.Module {
	return core.Module{
		Name:     "test.logger",
		Provides: []core.Provision{{Token: (*pkglog.Logger)(nil), Exclusive: true}},
		New: func(context.Context, *core.Registry) (any, error) {
			return l, nil
		},
	}
}

func containsAll(s string, parts ...string) bool {
	for _, part := range parts {
		if !strings.Contains(s, part) {
			return false
		}
	}
	return true
}

func assertInvalidTextIsRefused(t *testing.T, a *liveAssembly) {
	t.Helper()
	invalid := []string{"nul\x00inside", "bad\xffutf8"}
	base := changelog.Record{Kind: "kind", Key: "key", Tenant: "tenant"}
	for _, value := range invalid {
		for _, field := range []string{"Kind", "Key", "Tenant"} {
			rec := base
			switch field {
			case "Kind":
				rec.Kind = value
			case "Key":
				rec.Key = value
			case "Tenant":
				rec.Tenant = value
			}
			err := a.database.DB().WithContext(context.Background()).Transaction(func(tx *gorm.DB) error {
				_, appendErr := a.log.Append(tx, "s", rec)
				return appendErr
			})
			if err == nil {
				t.Errorf("Append with %s %q was accepted, want a plain error", field, value)
				continue
			}
			assertPlainError(t, err, "Append with "+field)
			if !containsAll(err.Error(), "s", field) {
				t.Errorf("Append refused %s %q with %q, want the error to name the stream and the field",
					field, value, err)
			}
		}
		for _, c := range []struct {
			name string
			call func(*gorm.DB) error
		}{
			{"Claim", func(tx *gorm.DB) error {
				_, claimErr := a.positions.Claim(tx, value, "s")
				return claimErr
			}},
			{"Commit", func(tx *gorm.DB) error {
				return a.positions.Commit(tx, value, "s", 1)
			}},
		} {
			err := a.database.DB().WithContext(context.Background()).Transaction(c.call)
			if err == nil {
				t.Errorf("%s with consumer %q was accepted, want a plain error", c.name, value)
				continue
			}
			assertPlainError(t, err, c.name+" with an invalid consumer")
			if !containsAll(err.Error(), "s", "consumer") {
				t.Errorf("%s refused consumer %q with %q, want the error to name the stream and the consumer",
					c.name, value, err)
			}
		}
	}
	if latest, err := a.log.Latest(a.database.DB(), "s"); err != nil || latest != 0 {
		t.Errorf("Latest after the refused appends is %d, %v, want 0, nil", latest, err)
	}
	if pos := appendOne(t, a.database, a.log, "s", base); pos != 1 {
		t.Errorf("the append after the refusals got position %d, want 1", pos)
	}
}
