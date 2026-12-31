package manager

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/tenant"
)

// The kinds a renewRig declares, and the tenant it registers.
const (
	renewSharedKind    = "renew-shared"
	renewPerHolderKind = "renew-per-holder"
	renewDirKind       = "renew-dir"
	renewStaticKind    = "renew-static"
	renewSigningKind   = "renew-signing"
	renewTenant        = "acme"
)

// renewHolder is the holder the uses of the renewal cases belong to.
var renewHolder = credential.Holder{Kind: "sandbox", ID: "sbx-1"}

// renewRig is a test manager that keeps the real renewer, declares one kind of
// each sort and has renewTenant registered. Its tunables answer the declared
// default of renew-before, and its manager logs into logs.
type renewRig struct {
	*testManager
	shared    *testRenewer
	perHolder *testRenewer
	dir       *testDirKind
	signer    *testSigner
	logs      *renewLogs
}

// renewLogs collects what a logger writes. It is safe for concurrent use.
type renewLogs struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *renewLogs) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

// lines returns the lines logged at level whose message contains msg.
func (l *renewLogs) lines(level slog.Level, msg string) []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []string
	for line := range strings.SplitSeq(l.buf.String(), "\n") {
		if strings.Contains(line, "level="+level.String()) && strings.Contains(line, msg) {
			out = append(out, line)
		}
	}
	return out
}

func newRenewRig(t *testing.T, e engine, opts ...testOption) *renewRig {
	t.Helper()
	r := &renewRig{
		shared:    newSharedRenewer(),
		perHolder: newPerHolderRenewer(),
		dir:       newTestDirKind(),
		signer:    newTestSigner(),
	}
	base := []testOption{
		withRealConstructors("newRenewer"),
		withKinds(
			renewerResource(renewSharedKind, r.shared),
			renewerResource(renewPerHolderKind, r.perHolder),
			dirResource(renewDirKind, r.dir),
			renewerResource(renewStaticKind, nil),
			signerResource(renewSigningKind, r.signer),
		),
	}
	r.testManager = newTestManager(t, e, append(base, opts...)...)
	r.logs = &renewLogs{}
	r.m.logger = slog.New(slog.NewTextHandler(r.logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	r.tunables.RenewBefore = 1.0 / 3
	r.enter(t, renewTenant)
	return r
}

// renewTargetOf names the credential row of id in renewTenant.
func renewTargetOf(id string) renewTarget {
	return renewTarget{tenant: renewTenant, credentialID: id}
}

// renewHolderTarget names renewHolder's use of alias, which points at id.
func renewHolderTarget(id, alias string) renewTarget {
	return renewTarget{tenant: renewTenant, credentialID: id, holder: renewHolder, alias: alias}
}

// seedCredential inserts a valid credential of kind in tenantID, whose original
// is {"refresh": id} and which has no value, after change adjusts it.
func (r *renewRig) seedCredential(t *testing.T, tenantID, id, kind string, change func(*credentialRow)) {
	t.Helper()
	row := renewCredentialRow(t, tenantID, id, kind)
	if change != nil {
		change(&row)
	}
	tablesMustCreate(t, r.database, "credential "+id, &row)
}

// renewCredentialRow builds the row seedCredential inserts before change.
func renewCredentialRow(t *testing.T, tenantID, id, kind string) credentialRow {
	t.Helper()
	form := credential.FormValue
	switch kind {
	case renewDirKind:
		form = credential.FormDirectory
	case renewSigningKind:
		form = credential.FormSigning
	}
	fields, err := encodeObject("fields", map[string][]byte{"refresh": []byte(id)})
	return credentialRow{
		TenantID: tenant.ID(tenantID), ID: id, Name: id, Kind: kind, Form: string(form),
		State: string(credential.StateValid), Version: 1, Fields: tablesMustEncode(t, fields, err),
		CreatedAt: tablesNow, UpdatedAt: tablesNow,
	}
}

// seedUse inserts holder's use of alias pointing at id in tenantID, never
// requested and without a value, after change adjusts it.
func (r *renewRig) seedUse(t *testing.T, tenantID string, holder credential.Holder, alias, id string, change func(*useRow)) {
	t.Helper()
	row := useRow{
		TenantID: tenant.ID(tenantID), HolderKind: holder.Kind, HolderID: holder.ID, Alias: alias,
		CredentialID: id, Version: 1,
	}
	if change != nil {
		change(&row)
	}
	tablesMustCreate(t, r.database, "use "+alias, &row)
}

// renewValueColumns returns the value column and its instants for a value
// issued at issued that lives for lifetime, zero meaning it does not expire.
func renewValueColumns(t *testing.T, issued time.Time, lifetime time.Duration) (string, *int64, *int64) {
	t.Helper()
	value, err := encodeObject("value", map[string][]byte{"token": []byte("issued")})
	var expires *int64
	if lifetime != 0 {
		expires = new(issued.Add(lifetime).UnixMilli())
	}
	return tablesMustEncode(t, value, err), new(issued.UnixMilli()), expires
}

// credential reads the credential row id of renewTenant.
func (r *renewRig) credential(t *testing.T, id string) credentialRow {
	t.Helper()
	var row credentialRow
	if err := r.database.session(t).Where("tenant_id = ? AND id = ?", renewTenant, id).Take(&row).Error; err != nil {
		t.Fatalf("reading credential %s: %v", id, err)
	}
	return row
}

// use reads renewHolder's use of alias in renewTenant.
func (r *renewRig) use(t *testing.T, alias string) useRow {
	t.Helper()
	var row useRow
	err := r.database.session(t).Where("tenant_id = ? AND holder_kind = ? AND holder_id = ? AND alias = ?",
		renewTenant, renewHolder.Kind, renewHolder.ID, alias).Take(&row).Error
	if err != nil {
		t.Fatalf("reading the use %s: %v", alias, err)
	}
	return row
}

// databaseNow reads the database clock in epoch milliseconds.
func (r *renewRig) databaseNow(t *testing.T) int64 {
	t.Helper()
	var now int64
	if err := r.database.session(t).Raw(`SELECT ` + r.m.stmts.Now).Scan(&now).Error; err != nil {
		t.Fatalf("reading the database clock: %v", err)
	}
	return now
}

// leaseCredential writes holder's lease on credential id, lasting offset past
// the database clock's present reading; a negative offset is a lease that has
// expired.
func (r *renewRig) leaseCredential(t *testing.T, id, holder string, offset time.Duration) {
	t.Helper()
	err := r.database.session(t).Exec(`UPDATE `+credentialsTable+` SET lease_holder = ?, lease_until = `+r.m.stmts.Now+
		` + ? WHERE tenant_id = ? AND id = ?`, holder, offset.Milliseconds(), renewTenant, id).Error
	if err != nil {
		t.Fatalf("writing the lease of credential %s: %v", id, err)
	}
}

// leaseUse writes holder's lease on renewHolder's use of alias, as
// leaseCredential does.
func (r *renewRig) leaseUse(t *testing.T, alias, holder string, offset time.Duration) {
	t.Helper()
	err := r.database.session(t).Exec(`UPDATE `+usesTable+` SET lease_holder = ?, lease_until = `+r.m.stmts.Now+
		` + ? WHERE tenant_id = ? AND holder_kind = ? AND holder_id = ? AND alias = ?`,
		holder, offset.Milliseconds(), renewTenant, renewHolder.Kind, renewHolder.ID, alias).Error
	if err != nil {
		t.Fatalf("writing the lease of the use %s: %v", alias, err)
	}
}

// updateCredential writes columns on credential id.
func (r *renewRig) updateCredential(t *testing.T, id string, columns map[string]any) {
	t.Helper()
	err := r.database.session(t).Model(&credentialRow{}).Where("tenant_id = ? AND id = ?", renewTenant, id).
		Updates(columns).Error
	if err != nil {
		t.Fatalf("updating credential %s: %v", id, err)
	}
}

// countWrites counts from now on the statements that may write on the
// manager's database: inserts, updates, deletes and raw executions.
func (r *renewRig) countWrites(t *testing.T) func() int64 {
	t.Helper()
	var n atomic.Int64
	count := func(*gorm.DB) { n.Add(1) }
	callbacks := r.m.db.Callback()
	for _, err := range []error{
		callbacks.Create().After("gorm:create").Register("renew-test:count-create", count),
		callbacks.Update().After("gorm:update").Register("renew-test:count-update", count),
		callbacks.Delete().After("gorm:delete").Register("renew-test:count-delete", count),
		callbacks.Raw().After("gorm:raw").Register("renew-test:count-raw", count),
	} {
		if err != nil {
			t.Fatalf("registering a statement counter: %v", err)
		}
	}
	return n.Load
}

// afterLeaseTaken runs fn once, right after the first statement that takes a
// renewal lease succeeds and before anything else runs on its behalf.
func (r *renewRig) afterLeaseTaken(t *testing.T, fn func()) {
	t.Helper()
	var once sync.Once
	err := r.m.db.Callback().Raw().After("gorm:raw").Register("renew-test:after-lease", func(tx *gorm.DB) {
		if tx.Error == nil && tx.Statement.RowsAffected == 1 &&
			strings.Contains(tx.Statement.SQL.String(), "lease_until IS NULL OR") {
			once.Do(fn)
		}
	})
	if err != nil {
		t.Fatalf("registering the lease hook: %v", err)
	}
}

// renewCalls returns the calls of renewer whose original was that of
// credential id, which seedCredential makes {"refresh": id}.
func renewCalls(renewer *testRenewer, id string) []testRenewCall {
	var out []testRenewCall
	for _, c := range renewer.renewCalls.all() {
		if string(c.State["refresh"]) == id {
			out = append(out, c)
		}
	}
	return out
}

// renewAsync runs renew in its own goroutine and returns where its answer
// arrives.
func (r *renewRig) renewAsync(ctx context.Context, target renewTarget, mode renewMode) <-chan error {
	done := make(chan error, 1)
	go func() { done <- r.m.renewer.renew(ctx, target, mode) }()
	return done
}

// renewAwait returns what arrives on ch, failing the case when nothing does
// within the scaled wait.
func renewAwait[T any](t *testing.T, ch <-chan T, what string) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(coretest.Scale(10 * time.Second)):
		t.Fatalf("%s did not happen", what)
		var zero T
		return zero
	}
}

// countLeaseRefusals counts from now on the statements that tried to take a
// renewal lease and found it held.
func (r *renewRig) countLeaseRefusals(t *testing.T) func() int64 {
	t.Helper()
	var n atomic.Int64
	err := r.m.db.Callback().Raw().After("gorm:raw").Register("renew-test:lease-refused", func(tx *gorm.DB) {
		if tx.Error == nil && tx.Statement.RowsAffected == 0 &&
			strings.Contains(tx.Statement.SQL.String(), "lease_until IS NULL OR") {
			n.Add(1)
		}
	})
	if err != nil {
		t.Fatalf("registering the lease refusal counter: %v", err)
	}
	return n.Load
}

// renewAwaitCount waits until count reaches n, failing the case when it does
// not within the scaled wait.
func renewAwaitCount(t *testing.T, count func() int64, n int64, what string) {
	t.Helper()
	deadline := time.Now().Add(coretest.Scale(10 * time.Second))
	for count() < n {
		if time.Now().After(deadline) {
			t.Fatalf("%s reached %d, want %d", what, count(), n)
		}
		time.Sleep(time.Millisecond)
	}
}

// renewReachedCommit fails the case unless err is what renew answers when the
// call under the lease was made and its result was committed: nil.
func renewReachedCommit(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("renew = %v, want the nil of a committed renewal", err)
	}
}
