package token

import (
	"bytes"
	"context"
	"database/sql"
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

	"github.com/vislake/speed/pkg/audit"
	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/authntest"
	"github.com/vislake/speed/pkg/authn/gate"
	"github.com/vislake/speed/pkg/authn/internal/mount"
	"github.com/vislake/speed/pkg/authn/internal/mount/mounttest"
	"github.com/vislake/speed/pkg/authn/session"
	"github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/db"
	"github.com/vislake/speed/pkg/event"
	"github.com/vislake/speed/pkg/internal/dbtest"
	"github.com/vislake/speed/pkg/internal/sqlitedialect"
	"github.com/vislake/speed/pkg/settings"
)

// epoch is where every fixture's clock starts.
var epoch = time.Date(2026, time.October, 12, 8, 0, 0, 0, time.UTC)

// The issuer and audience the rig's configuration carries, and the accounts the
// cases act as.
const (
	issuer  = "https://auth.example.com"
	account = authn.AccountID("acct-alice")
)

// fakeClock is a clock a test moves by hand.
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

// fakeSettings is a settings store a test writes by hand, carrying every item the
// token module reads so a case changes one and the rest stay at their declared defaults.
type fakeSettings struct {
	settings.Store
	mu     sync.Mutex
	values map[string]any
}

func newFakeSettings() *fakeSettings {
	return &fakeSettings{values: map[string]any{
		accessTTLPath:      defaults.AccessTTL,
		leewayPath:         defaults.Leeway,
		refreshIdleTTLPath: defaults.RefreshIdleTTL,
		refreshGracePath:   defaults.RefreshGrace,
		checkTTLPath:       defaultCheckTTL,
		checkSessionPath:   defaults.CheckSession,
	}}
}

func (f *fakeSettings) set(key string, d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.values[key] = d
}

func (f *fakeSettings) setBool(key string, b bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.values[key] = b
}

func (f *fakeSettings) Get(_ settings.Layer, key string, target any) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	value, ok := f.values[key]
	if !ok {
		return settings.ErrUnknownKey
	}
	switch ptr := target.(type) {
	case *time.Duration:
		d, ok := value.(time.Duration)
		if !ok {
			return fmt.Errorf("token test: the setting %q holds a %T, not a duration", key, value)
		}
		*ptr = d
	case *bool:
		b, ok := value.(bool)
		if !ok {
			return fmt.Errorf("token test: the setting %q holds a %T, not a boolean", key, value)
		}
		*ptr = b
	default:
		return fmt.Errorf("token test: the setting %q was read into a %T", key, target)
	}
	return nil
}

// fakeSessions is a session store a test writes by hand: statuses answers StatusFresh,
// an identifier not there is ErrSessionNotFound, and it records what Revoke and
// ForCredential were called with and whether the cached Status read was used.
type fakeSessions struct {
	authn.Sessions
	mu           sync.Mutex
	statuses     map[authn.SessionID]authn.SessionStatus
	revoked      []authn.SessionID
	revokeReason map[authn.SessionID]string
	freshCalls   int
	cachedCalls  int
	freshErr     error
	freshHook    func()
	revokeErr    error
	forResult    authn.SessionID
	forErr       error
	forCalls     int
	forExpiry    *time.Time
}

func newFakeSessions() *fakeSessions {
	return &fakeSessions{
		statuses:     map[authn.SessionID]authn.SessionStatus{},
		revokeReason: map[authn.SessionID]string{},
	}
}

func (f *fakeSessions) put(id authn.SessionID, s authn.SessionStatus) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.statuses[id] = s
}

func (f *fakeSessions) StatusFresh(_ context.Context, id authn.SessionID) (authn.SessionStatus, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.freshCalls++
	if f.freshErr != nil {
		return authn.SessionStatus{}, f.freshErr
	}
	s, ok := f.statuses[id]
	if !ok {
		return authn.SessionStatus{}, authn.ErrSessionNotFound
	}
	if f.freshHook != nil {
		f.freshHook()
	}
	return s.Clone(), nil
}

func (f *fakeSessions) Status(_ context.Context, _ authn.SessionID) (authn.SessionStatus, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cachedCalls++
	return authn.SessionStatus{}, errors.New("token test: the cached read must not be used")
}

func (f *fakeSessions) Revoke(ctx context.Context, id authn.SessionID, reason string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	// A cancelled context fails here, as the real store's SQL would.
	if err := ctx.Err(); err != nil {
		return err
	}
	if f.revokeErr != nil {
		return f.revokeErr
	}
	f.revoked = append(f.revoked, id)
	f.revokeReason[id] = reason
	return nil
}

func (f *fakeSessions) ForCredential(_ context.Context, _ authn.AccountID, _ string, expiry *time.Time) (authn.SessionID, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.forCalls++
	if expiry != nil {
		e := *expiry
		f.forExpiry = &e
	} else {
		f.forExpiry = nil
	}
	if f.forErr != nil {
		return "", f.forErr
	}
	return f.forResult, nil
}

type fakePasswords struct {
	authn.Passwords
	mu     sync.Mutex
	verify func(clientID, secret string) (authn.AccountID, string, time.Time, error)
	calls  int
}

func newFakePasswords() *fakePasswords { return &fakePasswords{} }

func (f *fakePasswords) VerifyServiceSecret(_ context.Context, clientID, secret string) (authn.AccountID, string, time.Time, error) {
	f.mu.Lock()
	f.calls++
	fn := f.verify
	f.mu.Unlock()
	if fn == nil {
		return "", "", time.Time{}, authn.ErrInvalidCredentials
	}
	return fn(clientID, secret)
}

type fakeThrottle struct {
	authn.Throttle
	mu          sync.Mutex
	retry       time.Duration
	checkErr    error
	checkKeys   []string
	failedKeys  []string
	succeeded   []string
	failErr     error
	succeedErr  error
	failEngaged bool
}

func newFakeThrottle() *fakeThrottle { return &fakeThrottle{} }

func (f *fakeThrottle) Check(_ context.Context, _ authn.ThrottleScope, key string) (time.Duration, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.checkKeys = append(f.checkKeys, key)
	return f.retry, f.checkErr
}

func (f *fakeThrottle) Fail(_ context.Context, _ authn.ThrottleScope, key string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failedKeys = append(f.failedKeys, key)
	return f.failEngaged, f.failErr
}

func (f *fakeThrottle) Succeed(_ context.Context, _ authn.ThrottleScope, key string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.succeeded = append(f.succeeded, key)
	return f.succeedErr
}

type fakeImpersonation struct {
	authn.Impersonation
	mu        sync.Mutex
	revoked   []string
	err       error
	grant     authn.ImpersonationGrant
	active    bool
	activeErr error
}

func newFakeImpersonation() *fakeImpersonation { return &fakeImpersonation{} }

func (f *fakeImpersonation) Revoke(_ context.Context, id string, _ authn.Identity, _ string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.revoked = append(f.revoked, id)
	return f.err
}

func (f *fakeImpersonation) Active(_ context.Context, _ string) (authn.ImpersonationGrant, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.grant, f.active, f.activeErr
}

type recordingBus struct {
	event.Bus
	mu     sync.Mutex
	events []event.Event
	subs   map[string][]event.Handler
}

func newRecordingBus() *recordingBus {
	return &recordingBus{subs: make(map[string][]event.Handler)}
}

func (b *recordingBus) Publish(_ context.Context, e event.Event) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.events = append(b.events, e)
	return nil
}

func (b *recordingBus) Subscribe(eventType string, _ string, h event.Handler) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.subs[eventType] = append(b.subs[eventType], h)
}

func (b *recordingBus) subscribedTypes() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]string, 0, len(b.subs))
	for t := range b.subs {
		out = append(out, t)
	}
	return out
}

func (b *recordingBus) deliver(eventType string, payload any) {
	b.mu.Lock()
	handlers := append([]event.Handler(nil), b.subs[eventType]...)
	b.mu.Unlock()
	for _, h := range handlers {
		_ = h(context.Background(), event.Event{Type: eventType, Payload: payload})
	}
}

func (b *recordingBus) types() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]string, len(b.events))
	for i, e := range b.events {
		out[i] = e.Type
	}
	return out
}

type recordingAudit struct {
	audit.Audit
	mu      sync.Mutex
	entries []audit.Entry
	err     error
}

func newRecordingAudit() *recordingAudit { return &recordingAudit{} }

func (a *recordingAudit) Record(_ context.Context, e audit.Entry) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.err != nil {
		return a.err
	}
	a.entries = append(a.entries, e)
	return nil
}

func (a *recordingAudit) actions() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]string, len(a.entries))
	for i, e := range a.entries {
		out[i] = e.Action
	}
	return out
}

type logBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *logBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *logBuffer) logger() *slog.Logger { return slog.New(slog.NewTextHandler(l, nil)) }

func (l *logBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

type rig struct {
	t         *testing.T
	p         *product
	keys      *keySet
	clock     *fakeClock
	settings  *fakeSettings
	sessions  *fakeSessions
	passwords *fakePasswords
	throttle  *fakeThrottle
	imp       *fakeImpersonation
	bus       *recordingBus
	audit     *recordingAudit
	logs      *logBuffer
}

type rawRefreshDatabase struct{ handle *gorm.DB }

func (d rawRefreshDatabase) DB() *gorm.DB           { return d.handle }
func (rawRefreshDatabase) Dialect() db.Dialect      { return db.SQLite }
func (rawRefreshDatabase) BlindIndex(string) string { return "" }
func (rawRefreshDatabase) Open(context.Context, string) (*gorm.DB, error) {
	return nil, errors.New("the raw time-zone fixture opens no further connection")
}

// openRawRefreshDatabase opens SQLite without pkg/db's defaults, with a
// locator that names no time zone, so the driver performs no timezone
// conversion on stored or bound times. The UTC guards rely on that: a value
// the module writes or compares outside UTC reaches SQLite with its own offset
// instead of being folded into a configured zone.
func openRawRefreshDatabase(t *testing.T, dsn string) db.Database {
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
	return rawRefreshDatabase{handle: handle}
}

// newRig builds the product: one signing key, a real refresh table, and the stand-in
// collaborators at their defaults; the caller changes a field and drives the product.
func newRig(t *testing.T) *rig {
	t.Helper()
	dsn := fmt.Sprintf("%s?_time_format=sqlite&_pragma=busy_timeout(%d)&_pragma=journal_mode(WAL)",
		filepath.Join(t.TempDir(), "tokens.db"), coretest.Scale(30*time.Second).Milliseconds())
	database := openRawRefreshDatabase(t, dsn)
	applyTokenMigration(t, database.DB())

	r := &rig{
		t:         t,
		keys:      loadedSet(t, algES256),
		clock:     &fakeClock{t: epoch},
		settings:  newFakeSettings(),
		sessions:  newFakeSessions(),
		passwords: newFakePasswords(),
		throttle:  newFakeThrottle(),
		imp:       newFakeImpersonation(),
		bus:       newRecordingBus(),
		audit:     newRecordingAudit(),
		logs:      &logBuffer{},
	}
	cfg := resolved{
		issuer:    issuer,
		audience:  []string{issuer},
		clientID:  clientIDDefault,
		algorithm: algES256,
	}
	p := newProduct(cfg, r.keys, database, mounttest.New(t), &fakeAccounts{}, r.sessions, r.passwords, r.throttle)
	p.clock = r.clock.Now
	p.refresh.now = r.clock.Now
	p.logger = r.logs.logger()
	p.settings.logger = p.logger
	p.settings.store = r.settings
	p.bus = r.bus
	p.audit = r.audit
	p.impersonation = r.imp
	r.p = p
	return r
}

func (r *rig) activeRecord(id string, endsAt time.Time) {
	r.imp.mu.Lock()
	defer r.imp.mu.Unlock()
	r.imp.grant = authn.ImpersonationGrant{ID: id, Actor: "acct-admin", Target: account, EndsAt: endsAt}
	r.imp.active = true
}

// fakeAccounts is the account store the module requires but the issuing and
// rotation paths never read.
type fakeAccounts struct {
	authn.Accounts
}

func (r *rig) tokenSession() authn.SessionID {
	id := authn.SessionID("sess-token-1")
	r.sessions.put(id, authn.SessionStatus{
		Active:    true,
		Account:   account,
		Kind:      authn.SessionToken,
		Methods:   []authn.Method{authn.MethodPassword},
		Assurance: authn.AssuranceSingle,
		AuthTime:  epoch,
	})
	return id
}

func (r *rig) issueRefresh() (authn.SessionID, authn.RefreshToken) {
	r.t.Helper()
	id := r.tokenSession()
	refresh, err := r.p.NewRefresh(context.Background(), id)
	if err != nil {
		r.t.Fatalf("NewRefresh: %v", err)
	}
	return id, refresh
}

func applyTokenMigration(t *testing.T, handle *gorm.DB) {
	t.Helper()
	body, err := fs.ReadFile(migrationsFS, "sqlite/0001_authn_refresh_tokens.sql")
	if err != nil {
		t.Fatalf("reading the migration: %v", err)
	}
	for statement := range strings.SplitSeq(string(body), ";") {
		if strings.TrimSpace(statement) == "" {
			continue
		}
		if err := handle.Exec(statement).Error; err != nil {
			t.Fatalf("applying the migration: %v", err)
		}
	}
}

// applyModuleMigrations applies each module's SQLite migration set to handle, in
// the order the modules are given, so an assembly test owns every table the
// modules it drives would create.
func applyModuleMigrations(t *testing.T, handle *gorm.DB, modules ...core.Module) {
	t.Helper()
	for _, module := range modules {
		for _, resource := range module.Resources {
			declared, ok := resource.(db.Migrations)
			if !ok {
				continue
			}
			files, err := fs.Glob(declared.FS, string(db.SQLite)+"/*.sql")
			if err != nil {
				t.Fatalf("finding %s's SQLite migrations: %v", module.Name, err)
			}
			for _, name := range files {
				body, err := fs.ReadFile(declared.FS, name)
				if err != nil {
					t.Fatalf("reading %s: %v", name, err)
				}
				for statement := range strings.SplitSeq(string(body), ";") {
					if strings.TrimSpace(statement) == "" {
						continue
					}
					if err := handle.Exec(statement).Error; err != nil {
						t.Fatalf("applying %s: %v", name, err)
					}
				}
			}
		}
	}
}

func (r *rig) rowByDigest(value string) refreshRow {
	r.t.Helper()
	var out []refreshRow
	if err := r.p.handle.Raw("SELECT "+refreshColumns+" FROM "+tableName+" WHERE token_hash = ?",
		digestRefreshToken(value)).Scan(&out).Error; err != nil {
		r.t.Fatalf("reading the row: %v", err)
	}
	if len(out) == 0 {
		r.t.Fatalf("no row for the token")
	}
	out[0].normalize()
	return out[0]
}

func (r *rig) rowsForSession(id authn.SessionID) []refreshRow {
	r.t.Helper()
	var out []refreshRow
	if err := r.p.handle.Raw("SELECT "+refreshColumns+" FROM "+tableName+" WHERE session_id = ? ORDER BY issued_at",
		string(id)).Scan(&out).Error; err != nil {
		r.t.Fatalf("listing rows: %v", err)
	}
	for i := range out {
		out[i].normalize()
	}
	return out
}

// TestNewRefreshOnlyForTokenSessions refuses a refresh token for a session that is
// not a token session.
func TestNewRefreshOnlyForTokenSessions(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []authn.SessionKind{authn.SessionBrowser, authn.SessionService} {
		t.Run(string(kind), func(t *testing.T) {
			r := newRig(t)
			id := authn.SessionID("sess-x")
			r.sessions.put(id, authn.SessionStatus{Active: true, Account: account, Kind: kind})
			if _, err := r.p.NewRefresh(ctx, id); !errors.Is(err, authn.ErrInvalidGrant) {
				t.Fatalf("NewRefresh for a %s session gave %v, want ErrInvalidGrant", kind, err)
			}
			if rows := r.rowsForSession(id); len(rows) != 0 {
				t.Errorf("a %s session got %d refresh rows", kind, len(rows))
			}
		})
	}
	t.Run("an impersonation session", func(t *testing.T) {
		r := newRig(t)
		id := authn.SessionID("sess-imp")
		r.sessions.put(id, authn.SessionStatus{
			Active: true, Account: account, Kind: authn.SessionToken, ImpersonationID: "grant-1",
		})
		if _, err := r.p.NewRefresh(ctx, id); !errors.Is(err, authn.ErrInvalidGrant) {
			t.Fatalf("NewRefresh for an impersonation session gave %v, want ErrInvalidGrant", err)
		}
	})
}

// checks that NewRefresh for a token session stores only the digest.
func TestNewRefreshForATokenSessionStoresOnlyTheDigest(t *testing.T) {
	r := newRig(t)
	id, refresh := r.issueRefresh()
	if !strings.HasPrefix(refresh.Value, refreshTokenPrefix) {
		t.Errorf("the refresh token %q does not carry the prefix", refresh.Value)
	}
	row := r.rowByDigest(refresh.Value)
	if row.TokenHash != digestRefreshToken(refresh.Value) || strings.Contains(row.TokenHash, refresh.Value) {
		t.Errorf("the stored hash %q is not the digest of the token", row.TokenHash)
	}
	if row.SessionID != string(id) || row.UsedAt.Valid {
		t.Errorf("the new row is %+v, want it on the session and unused", row)
	}
	if !row.IdleExpiresAt.Equal(epoch.Add(defaults.RefreshIdleTTL)) {
		t.Errorf("the idle expiry is %v, want %v", row.IdleExpiresAt, epoch.Add(defaults.RefreshIdleTTL))
	}
}

// TestRefreshRotatesIntoASiblingAndReadsTheSessionFresh checks that refresh
// rotates into a sibling and reads the session fresh.
func TestRefreshRotatesIntoASiblingAndReadsTheSessionFresh(t *testing.T) {
	r := newRig(t)
	id, first := r.issueRefresh()

	access, second, err := r.p.Refresh(context.Background(), first.Value)
	if err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	if second.Value == first.Value || !strings.HasPrefix(second.Value, refreshTokenPrefix) {
		t.Errorf("the rotated token is %q, want a different refresh token", second.Value)
	}
	if access.Value == "" {
		t.Error("no access token was issued")
	}
	if r.sessions.cachedCalls != 0 {
		t.Errorf("the rotation used the cached session read %d times", r.sessions.cachedCalls)
	}
	if r.sessions.freshCalls == 0 {
		t.Error("the rotation did not read the session fresh")
	}

	oldRow := r.rowByDigest(first.Value)
	if !oldRow.UsedAt.Valid {
		t.Error("the old row was not marked used")
	}
	newRow := r.rowByDigest(second.Value)
	if !newRow.ParentID.Valid || newRow.ParentID.String != oldRow.ID {
		t.Errorf("the new row's parent is %v, want %s", newRow.ParentID, oldRow.ID)
	}
	if !oldRow.ReplacedBy.Valid || oldRow.ReplacedBy.String != newRow.ID {
		t.Errorf("the old row's replaced_by is %v, want %s", oldRow.ReplacedBy, newRow.ID)
	}
	if rows := r.rowsForSession(id); len(rows) != 2 {
		t.Errorf("the session has %d rows, want 2", len(rows))
	}
}

// TestConcurrentPresentationOfOneTokenHasExactlyOneWinner checks that
// concurrent presentation of one token has exactly one winner.
func TestConcurrentPresentationOfOneTokenHasExactlyOneWinner(t *testing.T) {
	r := newRig(t)
	_, first := r.issueRefresh()
	ctx := context.Background()

	const racers = 4
	var wg sync.WaitGroup
	results := make([]error, racers)
	pairs := make([]bool, racers)
	start := make(chan struct{})
	for i := range racers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, refresh, err := r.p.Refresh(ctx, first.Value)
			results[i] = err
			pairs[i] = refresh.Value != ""
		}()
	}
	close(start)
	wg.Wait()

	winners := 0
	for i, err := range results {
		switch {
		case err == nil && pairs[i]:
			winners++
		case errors.Is(err, authn.ErrRefreshReuse):
		case errors.Is(err, authn.ErrInvalidGrant):
		default:
			t.Errorf("racer %d failed with %v, want a win, ErrRefreshReuse or ErrInvalidGrant", i, err)
		}
	}
	if winners != 1 {
		t.Fatalf("%d of %d concurrent presentations won, want exactly one", winners, racers)
	}
	if got := r.sessions.revoked; len(got) != racers-1 {
		t.Errorf("the family was revoked %d times, want %d", len(got), racers-1)
	}
	if got := r.bus.types(); len(got) != racers-1 {
		t.Errorf("published %v, want %d reuse events", got, racers-1)
	}
	if got := r.audit.actions(); len(got) != racers-1 {
		t.Errorf("wrote audit %v, want %d reuse rows", got, racers-1)
	}
}

// TestARetryInsideTheGraceGetsASibling checks that a retry inside the grace
// gets a sibling.
func TestARetryInsideTheGraceGetsASibling(t *testing.T) {
	r := newRig(t)
	r.settings.set(refreshGracePath, time.Minute)
	_, first := r.issueRefresh()
	ctx := context.Background()

	if _, _, err := r.p.Refresh(ctx, first.Value); err != nil {
		t.Fatalf("the first rotation failed: %v", err)
	}
	_, retried, err := r.p.Refresh(ctx, first.Value)
	if err != nil {
		t.Fatalf("a retry inside the grace failed: %v", err)
	}
	if retried.Value == "" || retried.Value == first.Value {
		t.Errorf("the retry returned %q, want a fresh token", retried.Value)
	}
	if len(r.sessions.revoked) != 0 {
		t.Errorf("a retry inside the grace revoked the family: %v", r.sessions.revoked)
	}
	if rows := r.rowsForSession("sess-token-1"); len(rows) != 3 {
		t.Errorf("the session has %d rows, want 3 (the original and two siblings)", len(rows))
	}
}

// TestAPresentationPastTheGraceIsAReuse checks that a presentation past the
// grace is a reuse.
func TestAPresentationPastTheGraceIsAReuse(t *testing.T) {
	r := newRig(t)
	_, first := r.issueRefresh()
	ctx := context.Background()

	if _, _, err := r.p.Refresh(ctx, first.Value); err != nil {
		t.Fatalf("the first rotation failed: %v", err)
	}
	row := r.rowByDigest(first.Value)
	if err := r.p.handle.Exec("UPDATE "+tableName+" SET used_at = ? WHERE id = ?",
		epoch.Add(-time.Hour), row.ID).Error; err != nil {
		t.Fatalf("rewriting used_at: %v", err)
	}

	_, _, err := r.p.Refresh(ctx, first.Value)
	if !errors.Is(err, authn.ErrRefreshReuse) {
		t.Fatalf("a presentation past the grace gave %v, want ErrRefreshReuse", err)
	}
	if got := r.sessions.revoked; len(got) != 1 || got[0] != "sess-token-1" {
		t.Errorf("the family was revoked as %v, want the one session", got)
	}
	if got := r.sessions.revokeReason["sess-token-1"]; got != authn.ReasonRefreshReuse {
		t.Errorf("the revocation reason is %q, want %q", got, authn.ReasonRefreshReuse)
	}
	wantEvent := r.bus.types()
	if len(wantEvent) != 1 || wantEvent[0] != authn.EventTokenReuseDetected {
		t.Errorf("published %v, want one reuse event", wantEvent)
	}
	wantAudit := r.audit.actions()
	if len(wantAudit) != 1 || wantAudit[0] != actionRefreshReuse {
		t.Errorf("wrote audit %v, want one %s row", wantAudit, actionRefreshReuse)
	}
}

// TestRefreshOfAnUnknownTokenIsInvalidGrantAndRevokesNothing checks that
// refresh of an unknown token is invalid grant and revokes nothing.
func TestRefreshOfAnUnknownTokenIsInvalidGrantAndRevokesNothing(t *testing.T) {
	r := newRig(t)
	_, _, err := r.p.Refresh(context.Background(), "spd_rt_"+strings.Repeat("A", 43))
	if !errors.Is(err, authn.ErrInvalidGrant) {
		t.Fatalf("an unknown token gave %v, want ErrInvalidGrant", err)
	}
	if len(r.sessions.revoked) != 0 {
		t.Errorf("an unknown token revoked %v, want nothing", r.sessions.revoked)
	}
}

// TestRefreshAfterTheSessionTurnsInactiveIsInvalidGrant checks that refresh
// after the session turns inactive is invalid grant.
func TestRefreshAfterTheSessionTurnsInactiveIsInvalidGrant(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	id, first := r.issueRefresh()
	r.sessions.put(id, authn.SessionStatus{Active: false, Account: account, Kind: authn.SessionToken})
	if _, _, err := r.p.Refresh(ctx, first.Value); !errors.Is(err, authn.ErrInvalidGrant) {
		t.Fatalf("a refresh over an inactive session gave %v, want ErrInvalidGrant", err)
	}
}

// TestRefreshOfAnIdleExpiredRowIsInvalidGrant checks that refresh of an idle
// expired row is invalid grant.
func TestRefreshOfAnIdleExpiredRowIsInvalidGrant(t *testing.T) {
	r := newRig(t)
	_, first := r.issueRefresh()
	if err := r.p.handle.Exec("UPDATE "+tableName+" SET idle_expires_at = ? WHERE token_hash = ?",
		epoch.Add(-time.Minute), digestRefreshToken(first.Value)).Error; err != nil {
		t.Fatalf("rewriting the idle expiry: %v", err)
	}
	if _, _, err := r.p.Refresh(context.Background(), first.Value); !errors.Is(err, authn.ErrInvalidGrant) {
		t.Fatalf("a refresh of an idle-expired row gave %v, want ErrInvalidGrant", err)
	}
}

// TestARefreshTokenOutlivesTheSessionIdleTimeout checks that a refresh token
// outlives the session idle timeout.
func TestARefreshTokenOutlivesTheSessionIdleTimeout(t *testing.T) {
	r := newRig(t)
	_, first := r.issueRefresh()
	r.clock.advance(2 * time.Hour)
	if _, _, err := r.p.Refresh(context.Background(), first.Value); err != nil {
		t.Fatalf("a refresh past the session idle timeout failed: %v", err)
	}
}

// TestTheRowOperationsBindTimesInUTC holds that every time written to the table
// is UTC, which is what makes the string comparisons on SQLite correct.
func TestTheRowOperationsBindTimesInUTC(t *testing.T) {
	r := newRig(t)
	r.clock.t = time.Date(2026, time.October, 12, 16, 0, 0, 0, time.FixedZone("UTC+8", 8*3600))
	_, refresh := r.issueRefresh()
	row := r.rowByDigest(refresh.Value)
	if row.IssuedAt.Location() != time.UTC || row.IdleExpiresAt.Location() != time.UTC {
		t.Errorf("the row times are in %v and %v, want UTC", row.IssuedAt.Location(), row.IdleExpiresAt.Location())
	}
	if row.IssuedAt != time.Date(2026, time.October, 12, 8, 0, 0, 0, time.UTC) {
		t.Errorf("the issued time is %v, want 08:00Z", row.IssuedAt)
	}
}

// TestTheMigrationCreatesTheTable holds the schema the module owns: the columns
// it reads and writes, and the unique hash.
func TestTheMigrationCreatesTheTable(t *testing.T) {
	r := newRig(t)
	if err := r.p.probe(context.Background()); err != nil {
		t.Fatalf("the table is not there after its migration: %v", err)
	}
	var count int
	if err := r.p.handle.Raw("SELECT count(*) FROM " + tableName).Scan(&count).Error; err != nil {
		t.Fatalf("reading the table: %v", err)
	}
	if count != 0 {
		t.Errorf("a fresh table holds %d rows", count)
	}
}

func applyMigrationFile(t *testing.T, handle *gorm.DB, dialect string) {
	t.Helper()
	body, err := fs.ReadFile(migrationsFS, dialect+"/0001_authn_refresh_tokens.sql")
	if err != nil {
		t.Fatalf("reading the %s migration: %v", dialect, err)
	}
	for statement := range strings.SplitSeq(string(body), ";") {
		if strings.TrimSpace(statement) == "" {
			continue
		}
		if err := handle.Exec(statement).Error; err != nil {
			t.Fatalf("applying the %s migration: %v", dialect, err)
		}
	}
}

// TestBothDialectMigrationsRejectADuplicateTokenHash holds that both dialect
// migrations reject a second row carrying the same token_hash.
func TestBothDialectMigrationsRejectADuplicateTokenHash(t *testing.T) {
	for _, dialect := range []string{"sqlite", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			database := dbtest.SQLite(t, filepath.Join(t.TempDir(), "m.db")+"?_pragma=busy_timeout(5000)", nil)
			applyMigrationFile(t, database.DB(), dialect)
			insert := func(id string) error {
				return database.DB().Exec("INSERT INTO "+tableName+
					" (id, session_id, token_hash, parent_id, issued_at, idle_expires_at, used_at, replaced_by) "+
					"VALUES (?, ?, ?, NULL, ?, ?, NULL, NULL)",
					id, "sess-1", "hash-1", epoch, epoch.Add(time.Hour)).Error
			}
			if err := insert("id-1"); err != nil {
				t.Fatalf("the first row: %v", err)
			}
			if err := insert("id-2"); err == nil {
				t.Error("a second row with the same token_hash was accepted, so token_hash is not unique")
			}
		})
	}
}

// TestARotationCopiesTheSessionsAuthenticationFacts holds that a rotation's access
// token carries the session's assurance and authentication time unchanged.
func TestARotationCopiesTheSessionsAuthenticationFacts(t *testing.T) {
	r := newRig(t)
	_, first := r.issueRefresh()
	access, _, err := r.p.Refresh(context.Background(), first.Value)
	if err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	claims := r.issuedClaims(access.Value)
	if claims["acr"] != "1" {
		t.Errorf("the rotated token's acr is %v, want the session's 1", claims["acr"])
	}
	if at, ok := claims["auth_time"].(float64); !ok || int64(at) != epoch.Unix() {
		t.Errorf("the rotated token's auth_time is %v, want the session's %d", claims["auth_time"], epoch.Unix())
	}
}

// TestARotationCarriesAMultiFactorSessionAsMulti holds the other side: the acr
// is copied from the session, so a multi-factor session yields "2".
func TestARotationCarriesAMultiFactorSessionAsMulti(t *testing.T) {
	r := newRig(t)
	id := authn.SessionID("sess-token-1")
	r.sessions.put(id, authn.SessionStatus{
		Active: true, Account: account, Kind: authn.SessionToken,
		Methods:   []authn.Method{authn.MethodPassword, authn.MethodTOTP},
		Assurance: authn.AssuranceMulti, AuthTime: epoch,
	})
	first, err := r.p.NewRefresh(context.Background(), id)
	if err != nil {
		t.Fatalf("NewRefresh: %v", err)
	}
	access, _, err := r.p.Refresh(context.Background(), first.Value)
	if err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	if claims := r.issuedClaims(access.Value); claims["acr"] != "2" {
		t.Errorf("the rotated token's acr is %v, want the session's 2", claims["acr"])
	}
}

// TestTheBoundTenantSurvivesARefresh holds that a rotation and a sibling issued
// inside the grace window both carry the session row's bound tenant as the new
// access token's tenant claim.
func TestTheBoundTenantSurvivesARefresh(t *testing.T) {
	r := newRig(t)
	r.settings.set(refreshGracePath, 30*time.Second)
	id := authn.SessionID("sess-token-1")
	r.sessions.put(id, authn.SessionStatus{
		Active: true, Account: account, Kind: authn.SessionToken,
		Methods:   []authn.Method{authn.MethodPassword},
		Assurance: authn.AssuranceSingle, AuthTime: epoch, BoundTenant: "tenant-a",
	})
	first, err := r.p.NewRefresh(context.Background(), id)
	if err != nil {
		t.Fatalf("NewRefresh: %v", err)
	}

	rotated, _, err := r.p.Refresh(context.Background(), first.Value)
	if err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	if got := r.issuedClaims(rotated.Value)["tenant"]; got != "tenant-a" {
		t.Errorf("the rotation's tenant claim is %v, want tenant-a", got)
	}

	sibling, _, err := r.p.Refresh(context.Background(), first.Value)
	if err != nil {
		t.Fatalf("the grace-window refresh: %v", err)
	}
	if got := r.issuedClaims(sibling.Value)["tenant"]; got != "tenant-a" {
		t.Errorf("the sibling's tenant claim is %v, want tenant-a", got)
	}
}

// TestAGraceSiblingCarriesTheSessionsClient holds that a retry inside the grace
// window issues a sibling access token whose client_id is the session's client.
func TestAGraceSiblingCarriesTheSessionsClient(t *testing.T) {
	r := newRig(t)
	r.settings.set(refreshGracePath, 30*time.Second)
	id := authn.SessionID("sess-token-1")
	r.sessions.put(id, authn.SessionStatus{
		Active: true, Account: account, Kind: authn.SessionToken,
		Methods: []authn.Method{authn.MethodPassword}, Assurance: authn.AssuranceSingle,
		AuthTime: epoch, OAuthClientID: "client-1",
	})
	first, err := r.p.NewRefresh(context.Background(), id)
	if err != nil {
		t.Fatalf("NewRefresh: %v", err)
	}
	ctx := context.Background()
	if _, _, err = r.p.refreshWith(ctx, first.Value, "client-1"); err != nil {
		t.Fatalf("the first rotation: %v", err)
	}
	sibling, _, err := r.p.refreshWith(ctx, first.Value, "client-1")
	if err != nil {
		t.Fatalf("the grace-window refresh: %v", err)
	}
	if got := r.issuedClaims(sibling.Value)["client_id"]; got != "client-1" {
		t.Errorf("the sibling's client_id is %v, want client-1", got)
	}
}

// TestARefreshForAnotherClientIsInvalidGrantAndConsumesNothing holds that a
// refresh naming a client other than the session's is refused before the token
// is consumed, and that the right client then rotates it into a token carrying
// the session's client.
func TestARefreshForAnotherClientIsInvalidGrantAndConsumesNothing(t *testing.T) {
	r := newRig(t)
	id := authn.SessionID("sess-token-1")
	r.sessions.put(id, authn.SessionStatus{
		Active: true, Account: account, Kind: authn.SessionToken,
		Methods: []authn.Method{authn.MethodPassword}, Assurance: authn.AssuranceSingle,
		AuthTime: epoch, OAuthClientID: "client-1",
	})
	first, err := r.p.NewRefresh(context.Background(), id)
	if err != nil {
		t.Fatalf("NewRefresh: %v", err)
	}

	if _, _, mismatch := r.p.refreshWith(context.Background(), first.Value, "client-2"); !errors.Is(mismatch, authn.ErrInvalidGrant) {
		t.Fatalf("a refresh for another client gave %v, want ErrInvalidGrant", mismatch)
	}
	if row := r.rowByDigest(first.Value); row.UsedAt.Valid || row.ReplacedBy.Valid {
		t.Errorf("a refused client consumed the refresh token: %+v", row)
	}

	rotated, _, err := r.p.refreshWith(context.Background(), first.Value, "client-1")
	if err != nil {
		t.Fatalf("the right client's refresh: %v", err)
	}
	if got := r.issuedClaims(rotated.Value)["client_id"]; got != "client-1" {
		t.Errorf("the rotated token's client_id is %v, want client-1", got)
	}
}

// TestARefreshSkipsTheClientCheckWhenEitherSideIsEmpty holds that no client on
// the request, and a session that records none, both skip the check.
func TestARefreshSkipsTheClientCheckWhenEitherSideIsEmpty(t *testing.T) {
	t.Run("the request names no client", func(t *testing.T) {
		r := newRig(t)
		id := authn.SessionID("sess-token-1")
		r.sessions.put(id, authn.SessionStatus{
			Active: true, Account: account, Kind: authn.SessionToken,
			Methods: []authn.Method{authn.MethodPassword}, Assurance: authn.AssuranceSingle,
			AuthTime: epoch, OAuthClientID: "client-1",
		})
		first, err := r.p.NewRefresh(context.Background(), id)
		if err != nil {
			t.Fatalf("NewRefresh: %v", err)
		}
		access, _, err := r.p.Refresh(context.Background(), first.Value)
		if err != nil {
			t.Fatalf("a refresh naming no client: %v", err)
		}
		if got := r.issuedClaims(access.Value)["client_id"]; got != "client-1" {
			t.Errorf("the rotated token's client_id is %v, want the session's client-1", got)
		}
	})
	t.Run("the session records no client", func(t *testing.T) {
		r := newRig(t)
		_, first := r.issueRefresh()
		if _, _, err := r.p.refreshWith(context.Background(), first.Value, "client-2"); err != nil {
			t.Fatalf("a refresh of a session with no client: %v", err)
		}
	})
}

// TestTheBoundTenantSurvivesIssueVerifyAndRefresh assembles the real session and
// token modules over SQLite: a bound token session is created, an access token
// is issued and verified, refreshed and verified again, and each identity
// carries the session row's bound tenant.
func TestTheBoundTenantSurvivesIssueVerifyAndRefresh(t *testing.T) {
	database := dbtest.SQLite(t, filepath.Join(t.TempDir(), "assembly.db")+"?_pragma=busy_timeout(5000)", nil)
	applyModuleMigrations(t, database.DB(), Module(), session.Module())

	mounter := mounttest.New(t)
	keyPath := generatedKey(t, algES256)
	body := `{"authn":{"gate":{"mount":{"public-url":"https://app.example.com"}},"token":{` +
		`"issuer":"https://auth.example.com","algorithm":"ES256","signing-key-file":"` + keyPath + `"}}}`
	reader := authntest.ConfigReaderAll(t, body, Module(), session.Module(), gate.Module())
	accounts := &vfyAccounts{accounts: map[authn.AccountID]authn.Account{account: activeAccount(account)}}

	reg := core.New()
	reg.Register(Module())
	reg.Register(session.Module())
	reg.Register(standIn(dbStandIn, (*db.Database)(nil)))
	reg.Register(standIn(mountStandIn, (*mount.Mounter)(nil)))
	reg.Register(standIn(accountsStandIn, (*authn.Accounts)(nil)))
	reg.Register(standIn(passwordsStandIn, (*authn.Passwords)(nil)))
	reg.Register(standIn(throttleStandIn, (*authn.Throttle)(nil)))
	reg.Register(config.Module())
	reg.Supply(database, dbStandIn)
	reg.Supply(mounter, mountStandIn)
	reg.Supply(accounts, accountsStandIn)
	reg.Supply(newFakePasswords(), passwordsStandIn)
	reg.Supply(newFakeThrottle(), throttleStandIn)
	reg.Supply(reader, config.ModuleName)

	var sessions authn.Sessions
	var tokens authn.Tokens
	err := reg.Drive(t.Context(), core.Drive{
		Depth: core.StageInit,
		Participants: []string{
			ModuleName, session.ModuleName, dbStandIn, mountStandIn, accountsStandIn,
			passwordsStandIn, throttleStandIn, config.ModuleName,
		},
		Action: func(_ context.Context, reg *core.Registry) error {
			var err error
			if sessions, err = core.Resolve[authn.Sessions](reg); err != nil {
				return err
			}
			tokens, err = core.Resolve[authn.Tokens](reg)
			return err
		},
	})
	if err != nil {
		t.Fatalf("the drive failed: %v", err)
	}
	verifier, ok := tokens.(authn.Verifier)
	if !ok {
		t.Fatal("the token product does not verify")
	}

	ctx := context.Background()
	authTime := time.Now().UTC()
	issued, err := sessions.Create(ctx, authn.NewSession{
		Account: account, Kind: authn.SessionToken, BoundTenant: "tenant-a",
		Methods: []authn.Method{authn.MethodPassword}, Assurance: authn.AssuranceSingle, AuthTime: authTime,
	})
	if err != nil {
		t.Fatalf("creating the bound token session: %v", err)
	}
	refresh, err := tokens.NewRefresh(ctx, issued.ID)
	if err != nil {
		t.Fatalf("NewRefresh: %v", err)
	}
	access, err := tokens.Issue(ctx, authn.IssueToken{
		Account: account, Session: issued.ID, BoundTenant: "tenant-a",
		Methods: []authn.Method{authn.MethodPassword}, Assurance: authn.AssuranceSingle, AuthTime: authTime,
	})
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	credential := authn.Credential{Scheme: schemeBearer, Value: access.Value}
	if got := principalOf(verifier.Verify(ctx, credential)).BoundTenant; got != "tenant-a" {
		t.Errorf("the issued token's identity carries bound tenant %q, want tenant-a", got)
	}

	rotated, _, err := tokens.Refresh(ctx, refresh.Value)
	if err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	credential = authn.Credential{Scheme: schemeBearer, Value: rotated.Value}
	if got := principalOf(verifier.Verify(ctx, credential)).BoundTenant; got != "tenant-a" {
		t.Errorf("the refreshed token's identity carries bound tenant %q, want tenant-a", got)
	}
}

// TestTheOAuthClientSurvivesIssueVerifyAndRefresh assembles the real session and
// token modules over SQLite: a token session records the client it was approved
// for, and the issued and refreshed access tokens both carry it as client_id.
func TestTheOAuthClientSurvivesIssueVerifyAndRefresh(t *testing.T) {
	database := dbtest.SQLite(t, filepath.Join(t.TempDir(), "assembly.db")+"?_pragma=busy_timeout(5000)", nil)
	applyModuleMigrations(t, database.DB(), Module(), session.Module())

	mounter := mounttest.New(t)
	keyPath := generatedKey(t, algES256)
	body := `{"authn":{"gate":{"mount":{"public-url":"https://app.example.com"}},"token":{` +
		`"issuer":"https://auth.example.com","algorithm":"ES256","signing-key-file":"` + keyPath + `"}}}`
	reader := authntest.ConfigReaderAll(t, body, Module(), session.Module(), gate.Module())
	accounts := &vfyAccounts{accounts: map[authn.AccountID]authn.Account{account: activeAccount(account)}}

	reg := core.New()
	reg.Register(Module())
	reg.Register(session.Module())
	reg.Register(standIn(dbStandIn, (*db.Database)(nil)))
	reg.Register(standIn(mountStandIn, (*mount.Mounter)(nil)))
	reg.Register(standIn(accountsStandIn, (*authn.Accounts)(nil)))
	reg.Register(standIn(passwordsStandIn, (*authn.Passwords)(nil)))
	reg.Register(standIn(throttleStandIn, (*authn.Throttle)(nil)))
	reg.Register(config.Module())
	reg.Supply(database, dbStandIn)
	reg.Supply(mounter, mountStandIn)
	reg.Supply(accounts, accountsStandIn)
	reg.Supply(newFakePasswords(), passwordsStandIn)
	reg.Supply(newFakeThrottle(), throttleStandIn)
	reg.Supply(reader, config.ModuleName)

	var sessions authn.Sessions
	var tokens authn.Tokens
	err := reg.Drive(t.Context(), core.Drive{
		Depth: core.StageInit,
		Participants: []string{
			ModuleName, session.ModuleName, dbStandIn, mountStandIn, accountsStandIn,
			passwordsStandIn, throttleStandIn, config.ModuleName,
		},
		Action: func(_ context.Context, reg *core.Registry) error {
			var err error
			if sessions, err = core.Resolve[authn.Sessions](reg); err != nil {
				return err
			}
			tokens, err = core.Resolve[authn.Tokens](reg)
			return err
		},
	})
	if err != nil {
		t.Fatalf("the drive failed: %v", err)
	}

	keys, _, err := loadKeySet(resolved{algorithm: algES256, signingFile: keyPath})
	if err != nil {
		t.Fatalf("loading the key set: %v", err)
	}
	claimsOf := func(raw string) map[string]any {
		t.Helper()
		parsed, parseErr := parseSigned(raw, keys.algorithms)
		if parseErr != nil {
			t.Fatalf("parsing the token: %v", parseErr)
		}
		var claims map[string]any
		if verifyErr := parsed.verify(keys.signing.pub, &claims); verifyErr != nil {
			t.Fatalf("verifying the token: %v", verifyErr)
		}
		return claims
	}

	ctx := context.Background()
	authTime := time.Now().UTC()
	issued, err := sessions.Create(ctx, authn.NewSession{
		Account: account, Kind: authn.SessionToken,
		OAuthClient: authn.OAuthClient{ID: "client-1", Name: "Acme App"},
		Methods:     []authn.Method{authn.MethodPassword}, Assurance: authn.AssuranceSingle, AuthTime: authTime,
	})
	if err != nil {
		t.Fatalf("creating the token session: %v", err)
	}
	if st, statusErr := sessions.StatusFresh(ctx, issued.ID); statusErr != nil || st.OAuthClientID != "client-1" {
		t.Fatalf("the session's client is %q (err %v), want client-1", st.OAuthClientID, statusErr)
	}
	refresh, err := tokens.NewRefresh(ctx, issued.ID)
	if err != nil {
		t.Fatalf("NewRefresh: %v", err)
	}
	access, err := tokens.Issue(ctx, authn.IssueToken{
		Account: account, Session: issued.ID, ClientID: "client-1",
		Methods: []authn.Method{authn.MethodPassword}, Assurance: authn.AssuranceSingle, AuthTime: authTime,
	})
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	if got := claimsOf(access.Value)["client_id"]; got != "client-1" {
		t.Errorf("the issued token's client_id is %v, want client-1", got)
	}

	rotated, _, err := tokens.Refresh(ctx, refresh.Value)
	if err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	if got := claimsOf(rotated.Value)["client_id"]; got != "client-1" {
		t.Errorf("the refreshed token's client_id is %v, want client-1", got)
	}
}

// TestRefreshVerifiesTheSessionEvenInTheStatelessMode holds that a rotation still
// reads the session fresh when check-session is off.
func TestRefreshVerifiesTheSessionEvenInTheStatelessMode(t *testing.T) {
	r := newRig(t)
	id, first := r.issueRefresh()
	r.settings.setBool(checkSessionPath, false)
	r.sessions.put(id, authn.SessionStatus{Active: false, Account: account, Kind: authn.SessionToken})
	if _, _, err := r.p.Refresh(context.Background(), first.Value); !errors.Is(err, authn.ErrInvalidGrant) {
		t.Fatalf("a refresh over an inactive session in the stateless mode gave %v, want ErrInvalidGrant", err)
	}
	if r.sessions.freshCalls == 0 {
		t.Error("the rotation did not read the session fresh")
	}
}

// TestARefreshWhoseRowDisappearsMidCallIsInvalidGrant holds that a row vanishing
// mid-call answers invalid_grant, not a sentinel that maps to 503.
func TestARefreshWhoseRowDisappearsMidCallIsInvalidGrant(t *testing.T) {
	r := newRig(t)
	_, first := r.issueRefresh()
	r.sessions.freshHook = func() {
		if err := r.p.handle.Exec("DELETE FROM " + tableName).Error; err != nil {
			t.Errorf("deleting the row: %v", err)
		}
	}
	if _, _, err := r.p.Refresh(context.Background(), first.Value); !errors.Is(err, authn.ErrInvalidGrant) {
		t.Fatalf("a refresh whose row vanished gave %v, want ErrInvalidGrant", err)
	}
}

// TestTheRowStoresTimesAsUTCText holds that the stored column text carries the UTC
// designator the SQLite string comparisons rely on.
func TestTheRowStoresTimesAsUTCText(t *testing.T) {
	r := newRig(t)
	r.clock.t = time.Date(2026, time.October, 12, 16, 0, 0, 0, time.FixedZone("UTC+8", 8*3600))
	_, refresh := r.issueRefresh()
	var issued, idle string
	if err := r.p.handle.Raw("SELECT issued_at, idle_expires_at FROM "+tableName+" WHERE token_hash = ?",
		digestRefreshToken(refresh.Value)).Row().Scan(&issued, &idle); err != nil {
		t.Fatalf("reading the raw times: %v", err)
	}
	if issued != "2026-10-12T08:00:00Z" {
		t.Errorf("the stored issued time is %q, want 2026-10-12T08:00:00Z", issued)
	}
	if !strings.HasSuffix(idle, "Z") {
		t.Errorf("the stored idle time %q does not carry the UTC designator", idle)
	}
}

// TestTheRefreshIdleTTLSettingIsRead holds that a configured refresh-idle-ttl is
// the idle window a new row carries, not the declared default.
func TestTheRefreshIdleTTLSettingIsRead(t *testing.T) {
	r := newRig(t)
	r.settings.set(refreshIdleTTLPath, 2*time.Hour)
	_, refresh := r.issueRefresh()
	row := r.rowByDigest(refresh.Value)
	if !row.IdleExpiresAt.Equal(epoch.Add(2 * time.Hour)) {
		t.Errorf("the idle expiry is %v, want the configured 2h (%v)", row.IdleExpiresAt, epoch.Add(2*time.Hour))
	}
}

// TestTheReuseRevocationDoesNotDependOnTheRequestContext holds that the family
// revocation, the event and the audit of a detected reuse run on a detached context.
func TestTheReuseRevocationDoesNotDependOnTheRequestContext(t *testing.T) {
	r := newRig(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r.p.revokeFamily(ctx, "sess-token-1", account)
	if got := r.sessions.revoked; len(got) != 1 || got[0] != "sess-token-1" {
		t.Errorf("a reuse on a cancelled request revoked %v, want the family", got)
	}
	if got := r.bus.types(); len(got) != 1 {
		t.Errorf("a reuse on a cancelled request published %v, want the event", got)
	}
	if got := r.audit.actions(); len(got) != 1 {
		t.Errorf("a reuse on a cancelled request wrote audit %v, want the row", got)
	}
}

// TestRefreshRefusesAnImpersonationSession holds that an impersonation session
// never rotates a refresh token.
func TestRefreshRefusesAnImpersonationSession(t *testing.T) {
	r := newRig(t)
	id, first := r.issueRefresh()
	r.sessions.put(id, authn.SessionStatus{
		Active: true, Account: account, Kind: authn.SessionToken, ImpersonationID: "grant-1",
	})
	if _, _, err := r.p.Refresh(context.Background(), first.Value); !errors.Is(err, authn.ErrInvalidGrant) {
		t.Fatalf("a refresh of an impersonation session gave %v, want ErrInvalidGrant", err)
	}
}

// TestAGraceHitIsLoggedAtWarn holds that a second presentation inside the grace
// window is written at Warn, naming the session.
func TestAGraceHitIsLoggedAtWarn(t *testing.T) {
	r := newRig(t)
	r.settings.set(refreshGracePath, time.Minute)
	_, first := r.issueRefresh()
	ctx := context.Background()
	if _, _, err := r.p.Refresh(ctx, first.Value); err != nil {
		t.Fatalf("the first rotation failed: %v", err)
	}
	if _, _, err := r.p.Refresh(ctx, first.Value); err != nil {
		t.Fatalf("a retry inside the grace failed: %v", err)
	}
	logs := r.logs.String()
	if !strings.Contains(logs, "level=WARN") || !strings.Contains(logs, "grace") {
		t.Errorf("a grace hit was not logged at Warn:\n%s", logs)
	}
}

// TestTheRefreshGraceBoundaryIsInclusive holds that a retry exactly one grace
// period after the row was used is a sibling, not a reuse.
func TestTheRefreshGraceBoundaryIsInclusive(t *testing.T) {
	r := newRig(t)
	grace := time.Minute
	r.settings.set(refreshGracePath, grace)
	_, first := r.issueRefresh()
	ctx := context.Background()
	if _, _, err := r.p.Refresh(ctx, first.Value); err != nil {
		t.Fatalf("the first rotation failed: %v", err)
	}
	r.clock.advance(grace)
	_, retried, err := r.p.Refresh(ctx, first.Value)
	if err != nil {
		t.Fatalf("a retry at exactly the grace boundary gave %v, want a sibling", err)
	}
	if retried.Value == "" || len(r.sessions.revoked) != 0 {
		t.Errorf("a retry at exactly the grace boundary was read as reuse: token %q revoked %v",
			retried.Value, r.sessions.revoked)
	}
}
