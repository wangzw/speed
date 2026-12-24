package serviceaccount

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/db"
	"github.com/vislake/speed/pkg/event"
	"github.com/vislake/speed/pkg/internal/dbtest"
	"github.com/vislake/speed/pkg/settings"
)

func sqliteLocator(path string) string {
	return fmt.Sprintf("%s?_busy_timeout=%d", path, coretest.Scale(30*time.Second).Milliseconds())
}

func openDatabase(t *testing.T) *gorm.DB {
	t.Helper()
	handle := dbtest.SQLite(t, sqliteLocator(filepath.Join(t.TempDir(), "serviceaccount.db")), nil).DB()
	handle = handle.Session(&gorm.Session{Logger: logger.Default.LogMode(logger.Silent)})
	applyMigrations(t, handle, "sqlite")
	return handle
}

func applyMigrations(t testing.TB, handle *gorm.DB, dialect string) {
	t.Helper()
	entries, err := fs.ReadDir(migrationsFS, dialect)
	if err != nil {
		t.Fatalf("listing the %s migrations: %v", dialect, err)
	}
	for _, entry := range entries {
		text, err := fs.ReadFile(migrationsFS, dialect+"/"+entry.Name())
		if err != nil {
			t.Fatalf("reading %s: %v", entry.Name(), err)
		}
		for statement := range strings.SplitSeq(string(text), ";") {
			if strings.TrimSpace(statement) == "" {
				continue
			}
			if err := handle.Exec(statement).Error; err != nil {
				t.Fatalf("applying %s: %v", entry.Name(), err)
			}
		}
	}
}

type testClock struct {
	mu  sync.Mutex
	now time.Time
}

func newTestClock() *testClock {
	return &testClock{now: time.Date(2031, 3, 4, 12, 0, 0, 0, time.UTC)}
}

func (c *testClock) read() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *testClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

type logBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *logBuffer) Write(b []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(b)
}

func (l *logBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

type fakeAccounts struct {
	authn.Accounts
	mu          sync.Mutex
	items       map[authn.AccountID]authn.Account
	identifiers map[authn.AccountID][]authn.Identifier
	err         error
	getErrFor   map[authn.AccountID]error
	getCalls    int
}

func newFakeAccounts() *fakeAccounts {
	return &fakeAccounts{
		items:       make(map[authn.AccountID]authn.Account),
		identifiers: make(map[authn.AccountID][]authn.Identifier),
	}
}

func (f *fakeAccounts) put(account authn.Account) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.items[account.ID] = account
}

func (f *fakeAccounts) putIdentifier(id authn.AccountID, identifier authn.Identifier) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.identifiers[id] = append(f.identifiers[id], identifier)
}

func (f *fakeAccounts) Get(_ context.Context, id authn.AccountID) (authn.Account, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.getCalls++
	if err := f.getErrFor[id]; err != nil {
		return authn.Account{}, err
	}
	if f.err != nil {
		return authn.Account{}, f.err
	}
	if _, err := authn.ParseAccountID(id.String()); err != nil {
		return authn.Account{}, err
	}
	account, ok := f.items[id]
	if !ok || account.Status == authn.StatusDeleted {
		return authn.Account{}, authn.ErrAccountNotFound
	}
	account.Attributes = map[string]string(nil)
	return account, nil
}

func (f *fakeAccounts) IdentifiersMany(_ context.Context, ids []authn.AccountID) (map[authn.AccountID][]authn.Identifier, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	out := make(map[authn.AccountID][]authn.Identifier, len(ids))
	for _, id := range ids {
		account, ok := f.items[id]
		if !ok || account.Status == authn.StatusDeleted {
			continue
		}
		out[id] = append([]authn.Identifier(nil), f.identifiers[id]...)
	}
	return out, nil
}

func (f *fakeAccounts) Identifiers(ctx context.Context, id authn.AccountID) ([]authn.Identifier, error) {
	all, err := f.IdentifiersMany(ctx, []authn.AccountID{id})
	if err != nil {
		return nil, err
	}
	return all[id], nil
}

type fakeMemberships struct {
	authn.Memberships
	mu       sync.Mutex
	byAcct   map[authn.AccountID][]authn.Membership
	accounts *fakeAccounts
	err      error
	calls    []authn.MemberQuery
}

func newFakeMemberships(accounts *fakeAccounts) *fakeMemberships {
	return &fakeMemberships{byAcct: make(map[authn.AccountID][]authn.Membership), accounts: accounts}
}

func (f *fakeMemberships) add(m authn.Membership) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.byAcct[m.Account] = append(f.byAcct[m.Account], m)
}

func (f *fakeMemberships) removeAccount(id authn.AccountID) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.byAcct, id)
}

func (f *fakeMemberships) Tenants(_ context.Context, id authn.AccountID) ([]authn.Membership, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	out := append([]authn.Membership(nil), f.byAcct[id]...)
	sort.Slice(out, func(i, j int) bool { return out[i].Tenant < out[j].Tenant })
	return out, nil
}

func (f *fakeMemberships) Members(_ context.Context, tenant string, query authn.MemberQuery) ([]authn.Membership, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	f.calls = append(f.calls, query)
	if query.Kind != "" && !query.Kind.Valid() {
		return nil, authn.ErrInvalidArgument
	}
	var out []authn.Membership
	for _, list := range f.byAcct {
		for _, m := range list {
			if m.Tenant != tenant {
				continue
			}
			if query.Kind != "" {
				account, ok := f.accounts.items[m.Account]
				if !ok || account.Kind != query.Kind {
					continue
				}
			}
			if query.After != "" && m.Account.String() <= query.After {
				continue
			}
			out = append(out, m)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Account < out[j].Account })
	if limit := query.EffectiveLimit(); len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (f *fakeMemberships) Membership(_ context.Context, tenant string, id authn.AccountID) (authn.Membership, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return authn.Membership{}, false, f.err
	}
	for _, m := range f.byAcct[id] {
		if m.Tenant == tenant {
			return m, true, nil
		}
	}
	return authn.Membership{}, false, nil
}

func (f *fakeMemberships) IsMember(ctx context.Context, id authn.AccountID, tenant string) (bool, error) {
	m, ok, err := f.Membership(ctx, tenant, id)
	return ok && m.Active, err
}

type fakeAdmin struct {
	authn.AccountAdmin
	mu        sync.Mutex
	accounts  *fakeAccounts
	members   *fakeMemberships
	now       func() time.Time
	err       error
	createErr error
	deleteErr error
	statusErr error
	renameErr error
	creates   []authn.CreateAccount
	renames   []renameCall
	statuses  []statusCall
	deletes   []authn.AccountID
	nextID    int
}

type renameCall struct {
	id   authn.AccountID
	name string
}

type statusCall struct {
	id     authn.AccountID
	status authn.AccountStatus
}

func newFakeAdmin(accounts *fakeAccounts, members *fakeMemberships) *fakeAdmin {
	return &fakeAdmin{accounts: accounts, members: members, now: time.Now}
}

func (f *fakeAdmin) Create(_ context.Context, in authn.CreateAccount) (authn.Account, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.creates = append(f.creates, in)
	if f.createErr != nil {
		return authn.Account{}, f.createErr
	}
	if f.err != nil {
		return authn.Account{}, f.err
	}
	id := in.ID
	if id == "" {
		f.nextID++
		id = authn.AccountID(fmt.Sprintf("generated-%d", f.nextID))
	}
	if _, exists := f.accounts.items[id]; exists {
		return authn.Account{}, authn.ErrAccountExists
	}
	kind := in.Kind
	if kind == "" {
		kind = authn.KindUser
	}
	if kind == authn.KindService {
		if in.Username != "" || in.Email != "" || in.Phone != "" || in.MFARequired || in.Password != "" ||
			in.PasswordHash != "" || in.External != nil || in.Via != authn.ReasonAdmin || in.Membership == nil ||
			!in.Membership.Active {
			return authn.Account{}, authn.ErrInvalidArgument
		}
	}
	account := authn.Account{
		ID: id, Kind: kind, Status: authn.StatusActive, DisplayName: in.DisplayName,
		MFARequired: in.MFARequired, CreatedAt: f.now(),
	}
	f.accounts.items[id] = account
	if in.Membership != nil {
		m := *in.Membership
		m.Account = id
		f.members.add(m)
	}
	return account, nil
}

func (f *fakeAdmin) SetDisplayName(_ context.Context, id authn.AccountID, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.renames = append(f.renames, renameCall{id: id, name: name})
	if f.renameErr != nil {
		return f.renameErr
	}
	account, ok := f.accounts.items[id]
	if !ok || account.Status == authn.StatusDeleted {
		return authn.ErrAccountNotFound
	}
	account.DisplayName = name
	f.accounts.items[id] = account
	return nil
}

func (f *fakeAdmin) SetStatus(_ context.Context, id authn.AccountID, s authn.AccountStatus, _ string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.statuses = append(f.statuses, statusCall{id: id, status: s})
	if f.statusErr != nil {
		return f.statusErr
	}
	account, ok := f.accounts.items[id]
	if !ok || account.Status == authn.StatusDeleted {
		return authn.ErrAccountNotFound
	}
	account.Status = s
	f.accounts.items[id] = account
	return nil
}

func (f *fakeAdmin) Delete(_ context.Context, id authn.AccountID, _ string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deletes = append(f.deletes, id)
	if f.deleteErr != nil {
		return f.deleteErr
	}
	account, ok := f.accounts.items[id]
	if !ok || account.Status == authn.StatusDeleted {
		return authn.ErrAccountNotFound
	}
	account.Status = authn.StatusDeleted
	f.accounts.items[id] = account
	f.members.removeAccount(id)
	return nil
}

type revokeCall struct {
	credentialID string
	reason       string
}

type fakeSessions struct {
	authn.Sessions
	mu           sync.Mutex
	revokes      []revokeCall
	revokeErr    error
	revokeErrors map[string]error
	onRevoke     func(string)
	forCalls     []forCredentialCall
	forErr       error
	forSession   authn.SessionID
	forHook      func()
}

type forCredentialCall struct {
	account     authn.AccountID
	credential  string
	expires     *time.Time
	boundTenant string
}

func (f *fakeSessions) RevokeCredential(_ context.Context, credentialID, reason string) error {
	f.mu.Lock()
	callback := f.onRevoke
	f.revokes = append(f.revokes, revokeCall{credentialID: credentialID, reason: reason})
	err := f.revokeErr
	if f.revokeErrors != nil {
		if specific, ok := f.revokeErrors[credentialID]; ok {
			err = specific
		}
	}
	f.mu.Unlock()
	if callback != nil {
		callback(credentialID)
	}
	return err
}

func (f *fakeSessions) ForCredential(_ context.Context, account authn.AccountID, credentialID string,
	expires *time.Time, boundTenant string,
) (authn.SessionID, error) {
	f.mu.Lock()
	f.forCalls = append(f.forCalls, forCredentialCall{account: account, credential: credentialID, expires: expires, boundTenant: boundTenant})
	hook := f.forHook
	err, session := f.forErr, f.forSession
	f.mu.Unlock()
	if hook != nil {
		hook()
	}
	if err != nil {
		return "", err
	}
	if session != "" {
		return session, nil
	}
	return authn.SessionID("session-" + credentialID), nil
}

type fakeSettings struct {
	mu     sync.Mutex
	values map[string]any
	errs   map[string]error
	reads  int
}

func newFakeSettings() *fakeSettings {
	return &fakeSettings{
		values: map[string]any{
			secretMaxTTLPath:    time.Duration(0),
			secretRetentionPath: defaults.SecretRetention,
			recentWindowPath:    defaultRecentWindow,
			checkTTLPath:        defaultCheckTTL,
		},
	}
}

func (s *fakeSettings) set(key string, value any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.values[key] = value
}

func (s *fakeSettings) Get(_ settings.Layer, key string, target any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reads++
	if err := s.errs[key]; err != nil {
		return err
	}
	value, ok := s.values[key]
	if !ok {
		return settings.ErrUnknownKey
	}
	reflect.ValueOf(target).Elem().Set(reflect.ValueOf(value))
	return nil
}

func (s *fakeSettings) Set(context.Context, settings.Write) error                    { return nil }
func (s *fakeSettings) Delete(context.Context, settings.Layer, string, string) error { return nil }
func (s *fakeSettings) List(context.Context, settings.Layer) ([]settings.Entry, error) {
	return nil, nil
}
func (s *fakeSettings) Declared() []settings.DeclaredItem { return nil }
func (s *fakeSettings) WrittenAt(settings.Layer, string) (time.Time, bool, error) {
	return time.Time{}, false, nil
}

func (s *fakeSettings) Read(string, ...settings.LayerRead) ([]settings.LayerReadResult, error) {
	return nil, errors.New("not used")
}

type recordingBus struct {
	mu       sync.Mutex
	handlers map[string][]event.Handler
}

func (b *recordingBus) Publish(context.Context, event.Event) error { return nil }
func (b *recordingBus) Subscribe(eventType, _ string, h event.Handler) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.handlers == nil {
		b.handlers = map[string][]event.Handler{}
	}
	b.handlers[eventType] = append(b.handlers[eventType], h)
}

func (b *recordingBus) deliver(ctx context.Context, evt event.Event) []error {
	b.mu.Lock()
	handlers := append([]event.Handler(nil), b.handlers[evt.Type]...)
	b.mu.Unlock()
	var out []error
	for _, h := range handlers {
		out = append(out, h(ctx, evt))
	}
	return out
}

type harness struct {
	t        *testing.T
	p        *product
	handle   *gorm.DB
	clock    *testClock
	accounts *fakeAccounts
	admin    *fakeAdmin
	members  *fakeMemberships
	sessions *fakeSessions
	settings *fakeSettings
	logs     *logBuffer
	bus      *recordingBus
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	if _, err := fs.ReadDir(migrationsFS, "sqlite"); err != nil {
		t.Fatalf("migrations are not embedded: %v", err)
	}
	handle := openDatabase(t)
	accounts := newFakeAccounts()
	members := newFakeMemberships(accounts)
	admin := newFakeAdmin(accounts, members)
	sessions := &fakeSessions{}
	set := newFakeSettings()
	logs := &logBuffer{}
	bus := &recordingBus{}
	clockSource := newTestClock()
	admin.now = clockSource.read

	p := newProduct(stubDatabase{handle: handle, dialect: db.SQLite}, uses{exchange: true, direct: true})
	p.accounts = accounts
	p.accountAdmin = admin
	p.memberships = members
	p.sessions = sessions
	p.bus = bus
	p.logger = slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	p.now = clockSource.read
	p.settings = newSettingReader(set, p.logger)
	return &harness{
		t: t, p: p, handle: handle, clock: clockSource, accounts: accounts, admin: admin,
		members: members, sessions: sessions, settings: set, logs: logs, bus: bus,
	}
}

type stubDatabase struct {
	handle  *gorm.DB
	dialect db.Dialect
}

func (d stubDatabase) DB() *gorm.DB                                   { return d.handle }
func (d stubDatabase) Dialect() db.Dialect                            { return d.dialect }
func (d stubDatabase) BlindIndex(string) string                       { return "" }
func (d stubDatabase) Open(context.Context, string) (*gorm.DB, error) { return nil, nil }

func (h *harness) addService(id authn.AccountID, tenant string, status authn.AccountStatus) {
	h.t.Helper()
	h.accounts.put(authn.Account{
		ID: id, Kind: authn.KindService, Status: status, DisplayName: "Service " + id.String(),
		CreatedAt: h.clock.read(),
	})
	h.members.add(authn.Membership{Account: id, Tenant: tenant, Active: true, Source: authn.ReasonAdmin, CreatedAt: h.clock.read()})
}

func (h *harness) addUser(id authn.AccountID) {
	h.t.Helper()
	h.accounts.put(authn.Account{ID: id, Kind: authn.KindUser, Status: authn.StatusActive, DisplayName: "User " + id.String(), CreatedAt: h.clock.read()})
}

func (h *harness) rowCount(table string, where string, args ...any) int {
	h.t.Helper()
	var n int64
	query := h.handle.Table(table)
	if where != "" {
		query = query.Where(where, args...)
	}
	if err := query.Count(&n).Error; err != nil {
		h.t.Fatalf("counting %s: %v", table, err)
	}
	return int(n)
}
