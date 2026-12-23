package sso

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	moderncsqlite "modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/authntest"
	"github.com/vislake/speed/pkg/authn/internal/mount/mounttest"
	"github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/db"
	"github.com/vislake/speed/pkg/event"
	"github.com/vislake/speed/pkg/internal/sqlitedialect"
)

var base = time.Date(2026, time.March, 14, 12, 0, 0, 0, time.UTC)

const rootKey = "sso-tests-root-key-0123456789abcdef"

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newClock(at time.Time) *fakeClock { return &fakeClock{now: at} }

func (c *fakeClock) read() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

type logBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *logBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *logBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func (b *logBuffer) logger() *slog.Logger {
	return slog.New(slog.NewTextHandler(b, &slog.HandlerOptions{Level: slog.LevelDebug}))
}

func (b *logBuffer) lines(substrings ...string) []string {
	var out []string
	for _, line := range strings.Split(b.String(), "\n") {
		ok := line != ""
		for _, s := range substrings {
			ok = ok && strings.Contains(line, s)
		}
		if ok {
			out = append(out, line)
		}
	}
	return out
}

type recordingBus struct {
	mu       sync.Mutex
	events   []event.Event
	handlers map[string][]event.Handler
}

func newBus() *recordingBus {
	return &recordingBus{handlers: map[string][]event.Handler{}}
}

func (b *recordingBus) Subscribe(eventType string, _ string, h event.Handler) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.handlers[eventType] = append(b.handlers[eventType], h)
}

func (b *recordingBus) Publish(_ context.Context, evt event.Event) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.events = append(b.events, evt)
	return nil
}

func (b *recordingBus) published() []event.Event {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]event.Event(nil), b.events...)
}

func (b *recordingBus) changes(idpID string) []string {
	var out []string
	for _, evt := range b.published() {
		if evt.Type != authn.EventIDPChanged {
			continue
		}
		var payload authn.IDPChanged
		if err := event.DecodePayload(evt.Payload, &payload); err != nil {
			continue
		}
		if payload.IDPID == idpID {
			out = append(out, payload.Change)
		}
	}
	return out
}

type rig struct {
	t        *testing.T
	p        *product
	h        *gorm.DB
	database db.Database
	bus      *recordingBus
	logs     *logBuffer
	clock    *fakeClock
	mounter  *mounttest.Mounter
	reader   config.Reader

	txt    map[string][]string
	txtErr map[string]error
}

func newRig(t *testing.T, database db.Database) *rig {
	t.Helper()
	return newRigAtBase(t, database, mounttest.DefaultBase)
}

func newRigAtBase(t *testing.T, database db.Database, basePath string) *rig {
	t.Helper()
	reader := authntest.ConfigReaderAll(t, "{}", Module())
	mounter := mounttest.New(t, mounttest.WithBase(basePath))
	p := build(database, mounter, resolved{}, reader)
	r := &rig{
		t: t, p: p, h: database.DB(), database: database,
		bus: newBus(), logs: &logBuffer{}, clock: newClock(base),
		mounter: mounter, reader: reader,
		txt: map[string][]string{}, txtErr: map[string]error{},
	}
	p.logger = r.logs.logger()
	p.bus = r.bus
	p.clock = r.clock.read
	p.lookup = r.lookup
	p.delivered = map[string]bool{authn.SSOProtocolOIDC: true, authn.SSOProtocolSAML: true}
	return r
}

func (r *rig) deliverProtocols(names ...string) {
	r.p.delivered = make(map[string]bool, len(names))
	for _, name := range names {
		r.p.delivered[name] = true
	}
}

func (r *rig) lookup(_ context.Context, name string) ([]string, error) {
	if err := r.txtErr[name]; err != nil {
		return nil, err
	}
	return r.txt[name], nil
}

func (r *rig) publishTXT(domain, token string) {
	r.txt[txtName(domain)] = []string{"speed-authn=" + token}
}

type standInSwitch struct {
	mu       sync.Mutex
	disabled []string
	err      error
	reads    int
}

// DisabledMethods reports what the case set, counting the read.
func (s *standInSwitch) DisabledMethods() ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reads++
	return append([]string(nil), s.disabled...), s.err
}

func (s *standInSwitch) calls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reads
}

func (s *standInSwitch) set(disabled []string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.disabled = append([]string(nil), disabled...)
	s.err = err
}

func (r *rig) failTXT(domain string, err error) {
	r.txtErr[txtName(domain)] = err
}

func newRigSQLite(t *testing.T) *rig {
	t.Helper()
	return newRig(t, openSQLite(t))
}

func (r *rig) count(table string) int64 {
	r.t.Helper()
	var n int64
	if err := r.h.Table(table).Count(&n).Error; err != nil {
		r.t.Fatalf("counting %s: %v", table, err)
	}
	return n
}

const sqliteDialect = "sqlite"

type dialect struct {
	name string
	open func(t *testing.T) db.Database
}

func openRawSQLiteDialect(t *testing.T) db.Database {
	t.Helper()
	return openRawSQLite(t, filepath.Join(t.TempDir(), "sso.db"))
}

var dialects = []dialect{{
	name: sqliteDialect,
	open: openRawSQLiteDialect,
}}

func applyMigrations(t *testing.T, h *gorm.DB, dialect string) {
	t.Helper()
	entries, err := fs.ReadDir(migrationsFS, dialect)
	if err != nil {
		t.Fatalf("listing the %s migrations: %v", dialect, err)
	}
	for _, entry := range entries {
		sql, err := fs.ReadFile(migrationsFS, dialect+"/"+entry.Name())
		if err != nil {
			t.Fatalf("reading %s: %v", entry.Name(), err)
		}
		for _, statement := range splitStatements(string(sql)) {
			if err := h.Exec(statement).Error; err != nil {
				t.Fatalf("applying %s: %v", entry.Name(), err)
			}
		}
	}
}

// TestSplitStatementsDropsCommentLinesBeforeSplitting checks that a semicolon
// inside a whole-line comment does not end the statement the comment annotates.
func TestSplitStatementsDropsCommentLinesBeforeSplitting(t *testing.T) {
	sql := "-- the identity providers; the guard is idempotent\n" +
		"CREATE TABLE alpha (id INTEGER);\n" +
		"-- the domains; the guard is idempotent\n" +
		"CREATE TABLE beta (id INTEGER);\n"
	want := []string{
		"CREATE TABLE alpha (id INTEGER)",
		"CREATE TABLE beta (id INTEGER)",
	}
	got := splitStatements(sql)
	if len(got) != len(want) {
		t.Fatalf("split into %d statements, want %d: %q", len(got), len(want), got)
	}
	for i := range want {
		if trimmed := strings.TrimSpace(got[i]); trimmed != want[i] {
			t.Errorf("statement %d is %q, want %q", i, trimmed, want[i])
		}
	}
}

// splitStatements drops whole-line comments before splitting on semicolons, so
// a semicolon inside a comment cannot end the statement the comment annotates.
func splitStatements(sql string) []string {
	var body strings.Builder
	for _, line := range strings.Split(sql, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "--") {
			continue
		}
		body.WriteString(line)
		body.WriteByte('\n')
	}
	var out []string
	for _, part := range strings.Split(body.String(), ";") {
		if strings.TrimSpace(part) == "" {
			continue
		}
		out = append(out, part)
	}
	return out
}

type rawSQLiteDialector struct {
	*sqlitedialect.Dialector
	path string
}

// Initialize opens SQLite with the native modernc driver, not pkg/db/sqlite's
// transaction-driver wrapper: writes in a read-only transaction are not
// refused, a transaction SQLite ends itself is not settled, and a shared-cache
// locator is not refused. The locator names _time_format=sqlite and no
// _timezone, so the driver performs no timezone conversion on stored or bound
// times. pkg/db still opens the handle, so its serializer, key ring and
// encrypted-write guard are the ones it installs.
func (d rawSQLiteDialector) Initialize(handle *gorm.DB) error {
	pool, err := sql.Open(sqlitedialect.DriverName,
		fmt.Sprintf("%s?_time_format=sqlite&_pragma=busy_timeout(%d)", d.path, coretest.Scale(30*time.Second).Milliseconds()))
	if err != nil {
		return err
	}
	if err := (&sqlitedialect.Dialector{Conn: pool}).Initialize(handle); err != nil {
		_ = pool.Close()
		return err
	}
	return nil
}

// rawSQLiteConstraintViolation is the classification pkg/db/sqlite's module
// hands pkg/db, so the fixture keeps the same duplicate-key and foreign-key
// error translation as the delivered module.
func rawSQLiteConstraintViolation(err error) error {
	var refusal *moderncsqlite.Error
	if !errors.As(err, &refusal) {
		return nil
	}
	switch refusal.Code() {
	case sqlite3.SQLITE_CONSTRAINT_UNIQUE, sqlite3.SQLITE_CONSTRAINT_PRIMARYKEY, sqlite3.SQLITE_CONSTRAINT_ROWID:
		return gorm.ErrDuplicatedKey
	case sqlite3.SQLITE_CONSTRAINT_FOREIGNKEY:
		return gorm.ErrForeignKeyViolated
	default:
		return nil
	}
}

// openRawSQLite delivers the SQLite capability through pkg/db's module, with
// the native modernc driver and none of pkg/db/sqlite's transaction-driver
// wrapper (no read-only transaction write refusal, no settlement when SQLite
// ends a transaction itself, no shared-cache refusal). The locator names no
// time zone, so the driver performs no timezone conversion on stored or bound
// times. The UTC guards rely on that: a value the module writes or compares
// outside UTC reaches SQLite with its own offset instead of being folded into
// a configured zone. The serializer, key ring and encrypted-write guard are
// pkg/db's own, so client_secret stays encrypted at rest on SQLite.
func openRawSQLite(t *testing.T, path string) db.Database {
	t.Helper()
	module := db.NewModule(db.Spec{
		ModuleName:      "db.sqlite",
		ConfigNamespace: "db.sqlite",
		Dialect:         db.SQLite,
		Dialector: func(dsn string) gorm.Dialector {
			return rawSQLiteDialector{Dialector: &sqlitedialect.Dialector{DSN: dsn}, path: dsn}
		},
		ConstraintViolation: rawSQLiteConstraintViolation,
	})
	body, err := json.Marshal(map[string]any{
		"db": map[string]any{"sqlite": map[string]any{
			"dsn":            path,
			"encryption-key": rootKey,
		}},
	})
	if err != nil {
		t.Fatalf("encoding the raw SQLite configuration: %v", err)
	}
	reader := authntest.ConfigReaderAll(t, string(body), module)
	reg := core.New()
	reg.Register(config.Module())
	reg.Register(module)
	reg.Supply(reader, config.ModuleName)

	delivered := make(chan db.Database, 1)
	release := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- reg.Drive(context.Background(), core.Drive{
			Depth:        core.StageNew,
			Participants: []string{module.Name},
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
				t.Errorf("shutting down the raw SQLite fixture: %v", err)
			}
		})
		return database
	case err := <-done:
		if err == nil {
			err = errors.New("the drive ended without delivering the capability")
		}
		t.Fatalf("delivering the raw SQLite fixture: %v", err)
		return nil
	}
}

func openSQLite(t *testing.T) db.Database {
	t.Helper()
	database := openRawSQLite(t, filepath.Join(t.TempDir(), "sso.db"))
	handle := database.DB().Session(&gorm.Session{Logger: logger.Discard})
	applyMigrations(t, handle, sqliteDialect)
	return database
}

func openDialect(t *testing.T, dialect string) db.Database {
	t.Helper()
	for _, d := range dialects {
		if d.name == dialect {
			database := d.open(t)
			handle := database.DB().Session(&gorm.Session{Logger: logger.Discard})
			applyMigrations(t, handle, dialect)
			return database
		}
	}
	t.Fatalf("no dialect %q", dialect)
	return nil
}

func forEachDialect(t *testing.T, run func(t *testing.T, database db.Database, dialect string)) {
	t.Helper()
	for _, d := range dialects {
		t.Run(d.name, func(t *testing.T) {
			run(t, openDialect(t, d.name), d.name)
		})
	}
}

func oidcConfig() json.RawMessage {
	return json.RawMessage(`{"issuer":"https://idp.example.com","client_id":"client-1"}`)
}

func samlConfig() json.RawMessage {
	return json.RawMessage(`{"idp_entity_id":"https://idp.example.com/entity","idp_sso_url":"https://idp.example.com/sso","idp_certs":["-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----"]}`)
}

func (r *rig) putSAML(tenant, name string) authn.SSOProvider {
	r.t.Helper()
	p, err := r.p.Put(context.Background(), authn.SSOProvider{
		Tenant:           tenant,
		Protocol:         authn.SSOProtocolSAML,
		Name:             name,
		Enabled:          true,
		Provisioning:     "jit",
		UsernameStrategy: "user-confirm",
		Config:           samlConfig(),
	}, nil)
	if err != nil {
		r.t.Fatalf("Put (create saml): %v", err)
	}
	return p
}

func (r *rig) putOIDC(tenant, name string) authn.SSOProvider {
	r.t.Helper()
	secret := "shh-" + name
	p, err := r.p.Put(context.Background(), authn.SSOProvider{
		Tenant:           tenant,
		Protocol:         "oidc",
		Name:             name,
		Enabled:          true,
		Provisioning:     "jit",
		UsernameStrategy: "user-confirm",
		Config:           oidcConfig(),
	}, &secret)
	if err != nil {
		r.t.Fatalf("Put (create oidc): %v", err)
	}
	return p
}
