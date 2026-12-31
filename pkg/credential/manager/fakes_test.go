package manager

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/audit"
	"github.com/vislake/speed/pkg/clock"
	"github.com/vislake/speed/pkg/clock/clocktest"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/event"
	"github.com/vislake/speed/pkg/event/outbox"
	"github.com/vislake/speed/pkg/tenant/catalog"
)

// fakeCalls is the call record of one method of a double. It is safe for
// concurrent use.
type fakeCalls[T any] struct {
	mu   sync.Mutex
	list []T
}

func (c *fakeCalls[T]) record(call T) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.list = append(c.list, call)
}

// all returns a copy of the calls in the order they were made.
func (c *fakeCalls[T]) all() []T {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.list)
}

// count returns how many calls were made.
func (c *fakeCalls[T]) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.list)
}

// fakeTunables answers each setting with the field of the same name and
// records the name of each method called. Set the fields before the fake is
// shared between goroutines. The zero value answers zeros; newFakeTunables
// fills in working values.
type fakeTunables struct {
	RenewBefore    float64
	RenewInterval  time.Duration
	RenewTimeout   time.Duration
	RefreshTimeout time.Duration
	// LeaseDuration is the lease-duration setting; leaseDuration answers the
	// larger of it and the timeout it is asked about plus one minute.
	LeaseDuration        time.Duration
	UseIdleAfter         time.Duration
	RevokeAttempts       int
	ScanInterval         time.Duration
	SnapshotLimit        int64
	AuthSessionTTL       time.Duration
	ExpiryNotice         time.Duration
	TenantMaxCredentials int
	UserMaxCredentials   int

	// calls holds the name of each method called; tenants holds the tenant each
	// tenantMaxCredentials call asked about.
	calls   fakeCalls[string]
	tenants fakeCalls[string]
}

var _ tunables = (*fakeTunables)(nil)

// newFakeTunables returns a fakeTunables with working values that are not the
// declared defaults.
func newFakeTunables() *fakeTunables {
	return &fakeTunables{
		RenewBefore:    0.25,
		RenewInterval:  30 * time.Second,
		RenewTimeout:   10 * time.Second,
		RefreshTimeout: 2 * time.Minute,
		LeaseDuration:  5 * time.Minute,
		UseIdleAfter:   12 * time.Hour,
		RevokeAttempts: 5,
		ScanInterval:   2 * time.Minute,
		SnapshotLimit:  512 << 10,
		AuthSessionTTL: 5 * time.Minute,
		ExpiryNotice:   72 * time.Hour,
	}
}

func (f *fakeTunables) renewBefore(context.Context) float64 {
	f.calls.record("renewBefore")
	return f.RenewBefore
}

func (f *fakeTunables) renewInterval(context.Context) time.Duration {
	f.calls.record("renewInterval")
	return f.RenewInterval
}

func (f *fakeTunables) renewTimeout(context.Context) time.Duration {
	f.calls.record("renewTimeout")
	return f.RenewTimeout
}

func (f *fakeTunables) refreshTimeout(context.Context) time.Duration {
	f.calls.record("refreshTimeout")
	return f.RefreshTimeout
}

func (f *fakeTunables) leaseDuration(_ context.Context, timeout time.Duration) time.Duration {
	f.calls.record("leaseDuration")
	return max(f.LeaseDuration, timeout+time.Minute)
}

func (f *fakeTunables) useIdleAfter(context.Context) time.Duration {
	f.calls.record("useIdleAfter")
	return f.UseIdleAfter
}

func (f *fakeTunables) revokeAttempts(context.Context) int {
	f.calls.record("revokeAttempts")
	return f.RevokeAttempts
}

func (f *fakeTunables) scanInterval(context.Context) time.Duration {
	f.calls.record("scanInterval")
	return f.ScanInterval
}

func (f *fakeTunables) snapshotLimit(context.Context) int64 {
	f.calls.record("snapshotLimit")
	return f.SnapshotLimit
}

func (f *fakeTunables) authSessionTTL(context.Context) time.Duration {
	f.calls.record("authSessionTTL")
	return f.AuthSessionTTL
}

func (f *fakeTunables) expiryNotice(context.Context) time.Duration {
	f.calls.record("expiryNotice")
	return f.ExpiryNotice
}

func (f *fakeTunables) tenantMaxCredentials(_ context.Context, tenant string) int {
	f.calls.record("tenantMaxCredentials")
	f.tenants.record(tenant)
	return f.TenantMaxCredentials
}

func (f *fakeTunables) userMaxCredentials(context.Context) int {
	f.calls.record("userMaxCredentials")
	return f.UserMaxCredentials
}

// The seam doubles below run the function field of a method when one is set
// and otherwise answer zero values and nil, except fakeChanges.afterCommit,
// which then judges the transaction as the real seam does. Every call is
// recorded before the function field runs, except afterCommit, which is
// recorded after its answer is known so that the record carries the answer.
// Set the function fields before a double is shared between goroutines.

// fakeRenewCall is one renew call of a fakeRenewer.
type fakeRenewCall struct {
	Target renewTarget
	Mode   renewMode
}

// fakeRenewer is a renewer double.
type fakeRenewer struct {
	renewFn func(ctx context.Context, t renewTarget, mode renewMode) error

	renewCalls fakeCalls[fakeRenewCall]
}

var _ renewer = (*fakeRenewer)(nil)

func (r *fakeRenewer) renew(ctx context.Context, t renewTarget, mode renewMode) error {
	r.renewCalls.record(fakeRenewCall{Target: t, Mode: mode})
	if r.renewFn == nil {
		return nil
	}
	return r.renewFn(ctx, t, mode)
}

// fakeRevokeCall is one revokeMarked call of a fakeRevoker.
type fakeRevokeCall struct {
	Tenant   string
	Selector revokeSelector
}

// fakeRevoker is a revoker double.
type fakeRevoker struct {
	revokeMarkedFn func(ctx context.Context, tenant string, sel revokeSelector) error

	revokeMarkedCalls fakeCalls[fakeRevokeCall]
}

var _ revoker = (*fakeRevoker)(nil)

func (r *fakeRevoker) revokeMarked(ctx context.Context, tenant string, sel revokeSelector) error {
	r.revokeMarkedCalls.record(fakeRevokeCall{Tenant: tenant, Selector: sel})
	if r.revokeMarkedFn == nil {
		return nil
	}
	return r.revokeMarkedFn(ctx, tenant, sel)
}

// fakeBumpCall is one bump call of a fakeChanges.
type fakeBumpCall struct {
	Tenant  string
	Holders []credential.Holder
}

// fakeAfterCommitCall is one afterCommit call of a fakeChanges: every
// registration attempt, the refused ones included.
type fakeAfterCommitCall struct {
	Tx *gorm.DB
	// Err is what the call answered.
	Err error
}

// fakeChanges is a changes double that writes no database. bump and stage
// record what they are given. afterCommit records the registration and holds
// the function until the test runs it with runPending, so a case decides when
// "after the commit" is and sees that nothing ran before; it refuses a
// transaction that manager.transact did not open.
type fakeChanges struct {
	bumpFn        func(tx *gorm.DB, tenant string, holders []credential.Holder) error
	stageFn       func(tx *gorm.DB, evt event.Event) error
	afterCommitFn func(tx *gorm.DB, fn func()) error

	bumpCalls        fakeCalls[fakeBumpCall]
	stageCalls       fakeCalls[event.Event]
	afterCommitCalls fakeCalls[fakeAfterCommitCall]

	mu       sync.Mutex
	held     []func()
	accepted int
	executed int
}

var _ changes = (*fakeChanges)(nil)

func (c *fakeChanges) bump(tx *gorm.DB, tenant string, holders []credential.Holder) error {
	c.bumpCalls.record(fakeBumpCall{Tenant: tenant, Holders: slices.Clone(holders)})
	if c.bumpFn == nil {
		return nil
	}
	return c.bumpFn(tx, tenant, holders)
}

func (c *fakeChanges) stage(tx *gorm.DB, evt event.Event) error {
	c.stageCalls.record(evt)
	if c.stageFn == nil {
		return nil
	}
	return c.stageFn(tx, evt)
}

// afterCommit holds fn when it is accepted and drops it when it is refused,
// which is what a refused registration does. afterCommitFn, when set, decides.
// Without it a registration is accepted only on a transaction that
// manager.transact opened and has not ended, and refused with
// errCommitActionOutsideTransact on any other, as the real seam does. The
// probe registers a no-op on the collector of that transaction; the held
// function itself runs only through runPending.
func (c *fakeChanges) afterCommit(tx *gorm.DB, fn func()) error {
	var err error
	if c.afterCommitFn != nil {
		err = c.afterCommitFn(tx, fn)
	} else {
		err = registerCommitAction(tx, func() {})
	}
	c.afterCommitCalls.record(fakeAfterCommitCall{Tx: tx, Err: err})
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.held = append(c.held, fn)
	c.accepted++
	return nil
}

// runPending runs the functions held so far, once each and in registration
// order, and returns how many it ran. A function registered while they run
// stays held for the next call.
func (c *fakeChanges) runPending() int {
	c.mu.Lock()
	run := c.held
	c.held = nil
	c.mu.Unlock()
	for _, fn := range run {
		fn()
		c.mu.Lock()
		c.executed++
		c.mu.Unlock()
	}
	return len(run)
}

// registered returns how many functions afterCommit accepted.
func (c *fakeChanges) registered() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.accepted
}

// ran returns how many accepted functions have run.
func (c *fakeChanges) ran() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.executed
}

// pending returns how many accepted functions are held and have not run.
func (c *fakeChanges) pending() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.held)
}

// fakeDirCall is one call of a fakeDirStore method that takes a tenant and a
// credential ID.
type fakeDirCall struct {
	Tenant string
	ID     string
}

// fakeDirRefreshCall is one refresh call of a fakeDirStore.
type fakeDirRefreshCall struct {
	Row  credentialRow
	Mode renewMode
}

// fakeDirStore is a dirStore double. Unscripted, it answers an empty path and
// reports the root as not mounted.
type fakeDirStore struct {
	createFn      func(ctx context.Context, tenant, id string) error
	ensureFn      func(ctx context.Context, tenant, id string) (string, error)
	clearFn       func(ctx context.Context, tenant, id string) error
	removeFn      func(ctx context.Context, tenant, id string) error
	refreshFn     func(ctx context.Context, row credentialRow, mode renewMode) error
	rootMountedFn func(ctx context.Context) bool

	createCalls      fakeCalls[fakeDirCall]
	ensureCalls      fakeCalls[fakeDirCall]
	clearCalls       fakeCalls[fakeDirCall]
	removeCalls      fakeCalls[fakeDirCall]
	refreshCalls     fakeCalls[fakeDirRefreshCall]
	rootMountedCalls fakeCalls[struct{}]
}

var _ dirStore = (*fakeDirStore)(nil)

func (d *fakeDirStore) create(ctx context.Context, tenant, id string) error {
	d.createCalls.record(fakeDirCall{Tenant: tenant, ID: id})
	if d.createFn == nil {
		return nil
	}
	return d.createFn(ctx, tenant, id)
}

func (d *fakeDirStore) ensure(ctx context.Context, tenant, id string) (string, error) {
	d.ensureCalls.record(fakeDirCall{Tenant: tenant, ID: id})
	if d.ensureFn == nil {
		return "", nil
	}
	return d.ensureFn(ctx, tenant, id)
}

func (d *fakeDirStore) clear(ctx context.Context, tenant, id string) error {
	d.clearCalls.record(fakeDirCall{Tenant: tenant, ID: id})
	if d.clearFn == nil {
		return nil
	}
	return d.clearFn(ctx, tenant, id)
}

func (d *fakeDirStore) remove(ctx context.Context, tenant, id string) error {
	d.removeCalls.record(fakeDirCall{Tenant: tenant, ID: id})
	if d.removeFn == nil {
		return nil
	}
	return d.removeFn(ctx, tenant, id)
}

func (d *fakeDirStore) refresh(ctx context.Context, row credentialRow, mode renewMode) error {
	d.refreshCalls.record(fakeDirRefreshCall{Row: row, Mode: mode})
	if d.refreshFn == nil {
		return nil
	}
	return d.refreshFn(ctx, row, mode)
}

func (d *fakeDirStore) rootMounted(ctx context.Context) bool {
	d.rootMountedCalls.record(struct{}{})
	if d.rootMountedFn == nil {
		return false
	}
	return d.rootMountedFn(ctx)
}

// fakeDeleteCall is one deleteCredential call of a fakeDeleter.
type fakeDeleteCall struct {
	Tenant string
	ID     string
	Mode   deleteMode
}

// fakeDeleter is a deleter double.
type fakeDeleter struct {
	deleteCredentialFn func(ctx context.Context, tenant, id string, m deleteMode) error

	deleteCredentialCalls fakeCalls[fakeDeleteCall]
}

var _ deleter = (*fakeDeleter)(nil)

func (d *fakeDeleter) deleteCredential(ctx context.Context, tenant, id string, m deleteMode) error {
	d.deleteCredentialCalls.record(fakeDeleteCall{Tenant: tenant, ID: id, Mode: m})
	if d.deleteCredentialFn == nil {
		return nil
	}
	return d.deleteCredentialFn(ctx, tenant, id, m)
}

// fakeRunner is a credential.Runner double.
type fakeRunner struct {
	runFn   func(ctx context.Context, s credential.RunSpec) (int, error)
	sweepFn func(ctx context.Context) error

	runCalls   fakeCalls[credential.RunSpec]
	sweepCalls fakeCalls[struct{}]
}

var _ credential.Runner = (*fakeRunner)(nil)

func (r *fakeRunner) Run(ctx context.Context, s credential.RunSpec) (int, error) {
	r.runCalls.record(s)
	if r.runFn == nil {
		return 0, nil
	}
	return r.runFn(ctx, s)
}

func (r *fakeRunner) Sweep(ctx context.Context) error {
	r.sweepCalls.record(struct{}{})
	if r.sweepFn == nil {
		return nil
	}
	return r.sweepFn(ctx)
}

// fakeHolderChange is one HolderChanged call of a fakeListener.
type fakeHolderChange struct {
	Tenant string
	Holder credential.Holder
}

// fakeListener is a credential.Listener double.
type fakeListener struct {
	holderChangedFn func(ctx context.Context, tenant string, h credential.Holder)

	holderChangedCalls fakeCalls[fakeHolderChange]
}

var _ credential.Listener = (*fakeListener)(nil)

func (l *fakeListener) HolderChanged(ctx context.Context, tenant string, h credential.Holder) {
	l.holderChangedCalls.record(fakeHolderChange{Tenant: tenant, Holder: h})
	if l.holderChangedFn != nil {
		l.holderChangedFn(ctx, tenant, h)
	}
}

// auditSink is the audit double every case of this package uses to assert the
// audit rows a change wrote. It records the entries it is given and answers
// err.
type auditSink struct {
	mu      sync.Mutex
	entries []audit.Entry
	err     error
}

var _ audit.Audit = (*auditSink)(nil)

func (s *auditSink) Record(_ context.Context, e audit.Entry) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.entries = append(s.entries, e)
	return s.err
}

// taken returns a copy of the entries recorded so far, in order.
func (s *auditSink) taken() []audit.Entry {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.entries)
}

// forAction returns the entries recorded so far whose action is action.
func (s *auditSink) forAction(action string) []audit.Entry {
	return slices.DeleteFunc(s.taken(), func(e audit.Entry) bool { return e.Action != action })
}

// testEpoch is the instant the default manual clock of newTestManager starts
// at.
var testEpoch = time.UnixMilli(tablesNow)

// testManagerSetup is what the options of newTestManager change.
type testManagerSetup struct {
	cfg       config
	tunables  tunables
	clock     clock.Clock
	kinds     []core.Resource[credential.Kind]
	runner    credential.Runner
	listeners []credential.Listener
	outbox    outbox.Outbox
	audit     audit.Audit
	kept      map[string]bool
	database  *credentialDatabase
}

// testOption changes how newTestManager builds the manager.
type testOption func(*testManagerSetup)

func withConfig(cfg config) testOption { return func(s *testManagerSetup) { s.cfg = cfg } }

func withTunables(t tunables) testOption { return func(s *testManagerSetup) { s.tunables = t } }

func withClock(c clock.Clock) testOption { return func(s *testManagerSetup) { s.clock = c } }

// withKinds declares kinds, as the module's enabled modules would.
func withKinds(kinds ...core.Resource[credential.Kind]) testOption {
	return func(s *testManagerSetup) { s.kinds = append(s.kinds, kinds...) }
}

func withRunner(r credential.Runner) testOption { return func(s *testManagerSetup) { s.runner = r } }

// withListener adds a listener.
func withListener(l credential.Listener) testOption {
	return func(s *testManagerSetup) { s.listeners = append(s.listeners, l) }
}

func withOutbox(o outbox.Outbox) testOption { return func(s *testManagerSetup) { s.outbox = o } }

func withAudit(a audit.Audit) testOption { return func(s *testManagerSetup) { s.audit = a } }

// withDatabase builds the manager on the database of another test manager
// instead of a new one.
func withDatabase(d credentialDatabase) testOption {
	return func(s *testManagerSetup) { s.database = &d }
}

// withRealConstructors keeps what the real constructors built for the seams of
// those names, instead of replacing them with doubles. The names are
// newRenewer, newRevoker, newChanges, newDirStore, newDeleter,
// newOAuthRenewer, newSSHKeySigner and newSSHAgentSigner.
func withRealConstructors(names ...string) testOption {
	return func(s *testManagerSetup) {
		for _, n := range names {
			s.kept[n] = true
		}
	}
}

// testManager is a manager built by newTestManager with the doubles that
// replaced its seams. A field is nil when the value it stands for is not of
// that double type: an option kept the real constructor or supplied another
// value, as withTunables does.
type testManager struct {
	m        *manager
	engine   engine
	database credentialDatabase
	clock    clock.Clock
	// manual is nil when withClock supplied a clock that is not a
	// clocktest.Manual.
	manual   *clocktest.Manual
	tunables *fakeTunables
	renewer  *fakeRenewer
	revoker  *fakeRevoker
	changes  *fakeChanges
	dirs     *fakeDirStore
	deleter  *fakeDeleter
	oauth    *testRenewer
	sshKey   *testSigner
	sshAgent *testSigner
}

// seeded returns a context that may read and write across tenants.
func (tm *testManager) seeded(t *testing.T) context.Context {
	t.Helper()
	return tm.database.seeded(t)
}

// enter registers the tenant id and returns a context that belongs to it.
func (tm *testManager) enter(t *testing.T, id string) context.Context {
	t.Helper()
	return tm.database.enter(t, id)
}

// seamSwap replaces one seam of a testManager with a double.
type seamSwap struct {
	// constructor is the name of the constructor that builds the real seam.
	constructor string
	install     func(tm *testManager)
}

// seamSwaps lists the seams newTestManager replaces. Nothing here names a
// placeholder type.
var seamSwaps = []seamSwap{
	{"newRenewer", func(tm *testManager) {
		tm.renewer = &fakeRenewer{}
		tm.m.renewer = tm.renewer
	}},
	{"newRevoker", func(tm *testManager) {
		tm.revoker = &fakeRevoker{}
		tm.m.revoker = tm.revoker
	}},
	{"newChanges", func(tm *testManager) {
		tm.changes = &fakeChanges{}
		tm.m.changes = tm.changes
	}},
	{"newDirStore", func(tm *testManager) {
		tm.dirs = &fakeDirStore{}
		tm.m.dirs = tm.dirs
	}},
	{"newDeleter", func(tm *testManager) {
		tm.deleter = &fakeDeleter{}
		tm.m.deleter = tm.deleter
	}},
	{"newOAuthRenewer", func(tm *testManager) {
		tm.oauth = newSharedRenewer()
		tm.m.oauth = tm.oauth
	}},
	{"newSSHKeySigner", func(tm *testManager) {
		tm.sshKey = newTestSigner()
		tm.m.sshKey = tm.sshKey
	}},
	{"newSSHAgentSigner", func(tm *testManager) {
		tm.sshAgent = newTestSigner()
		tm.m.sshAgent = tm.sshAgent
	}},
}

// newTestManager builds a manager through newManager on a migrated database of
// the engine, or on the one withDatabase gives, then replaces its five seams
// and its three built-in kind implementations with doubles. It also supplies
// fake tunables and a manual clock that starts at testEpoch. The manager has
// no runner, listener, outbox or audit unless an option gives one. The options
// replace what is supplied or keep a real constructor.
func newTestManager(t *testing.T, e engine, opts ...testOption) *testManager {
	t.Helper()
	setup := testManagerSetup{kept: map[string]bool{}}
	for _, opt := range opts {
		opt(&setup)
	}
	for name := range setup.kept {
		if !slices.ContainsFunc(seamSwaps, func(s seamSwap) bool { return s.constructor == name }) {
			t.Fatalf("withRealConstructors: %q is not the name of a seam constructor", name)
		}
	}

	var database credentialDatabase
	if setup.database != nil {
		database = *setup.database
	} else {
		database = openCredentialDatabase(t, e)
	}
	txCatalog, ok := database.roster.(catalog.TxCatalog)
	if !ok {
		t.Fatalf("the roster %T does not implement catalog.TxCatalog", database.roster)
	}
	tm := &testManager{engine: e, database: database}
	if setup.clock == nil {
		setup.clock = clocktest.New(testEpoch)
	}
	tm.clock = setup.clock
	tm.manual, _ = setup.clock.(*clocktest.Manual)
	if setup.tunables == nil {
		setup.tunables = newFakeTunables()
	}
	tm.tunables, _ = setup.tunables.(*fakeTunables)

	m, err := newManager(deps{
		DB:         database.DB(),
		Dialect:    database.Dialect(),
		BlindIndex: database.BlindIndex,
		Tunables:   setup.tunables,
		Config:     setup.cfg,
		Clock:      setup.clock,
		Catalog:    database.roster,
		TxCatalog:  txCatalog,
		Outbox:     setup.outbox,
		Audit:      setup.audit,
		Runner:     setup.runner,
		Listeners:  setup.listeners,
		Kinds:      setup.kinds,
	})
	if err != nil {
		t.Fatalf("building the test manager: %v", err)
	}
	tm.m = m
	for _, s := range seamSwaps {
		if !setup.kept[s.constructor] {
			s.install(tm)
		}
	}
	return tm
}
