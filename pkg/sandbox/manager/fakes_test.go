package manager

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go.opentelemetry.io/otel/metric"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/vislake/speed/pkg/clock"
	"github.com/vislake/speed/pkg/clock/clocktest"
	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/event"
	"github.com/vislake/speed/pkg/event/outbox"
	"github.com/vislake/speed/pkg/sandbox"
	"github.com/vislake/speed/pkg/tenant"
)

// fakeCalls is the call record of one fake method. It is safe for concurrent
// use.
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
	return append([]T(nil), c.list...)
}

// fakeRuntime is a sandbox.Runtime whose every method runs a function field
// when one is set and otherwise answers zero values and nil. Set the function
// fields before the fake is shared between goroutines.
type fakeRuntime struct {
	capsMu sync.Mutex
	caps   sandbox.Capabilities

	ensureFn  func(ctx context.Context, inst sandbox.Instance) (sandbox.EnsureResult, error)
	releaseFn func(ctx context.Context, sandboxID string) error
	removeFn  func(ctx context.Context, sandboxID string) error
	execFn    func(ctx context.Context, sandboxID string, req sandbox.ExecRequest) (int, error)
	observeFn func(ctx context.Context) ([]sandbox.Observed, error)
	pingFn    func(ctx context.Context) error

	ensureCalls  fakeCalls[sandbox.Instance]
	releaseCalls fakeCalls[string]
	removeCalls  fakeCalls[string]
	execCalls    fakeCalls[fakeExecCall]
	observeCalls fakeCalls[struct{}]
	pingCalls    fakeCalls[struct{}]
}

// fakeExecCall is one Exec call of a fakeRuntime.
type fakeExecCall struct {
	SandboxID string
	Req       sandbox.ExecRequest
}

var _ sandbox.Runtime = (*fakeRuntime)(nil)

func (r *fakeRuntime) Name() string { return "fake" }

func (r *fakeRuntime) Capabilities() sandbox.Capabilities {
	r.capsMu.Lock()
	defer r.capsMu.Unlock()
	return r.caps
}

// setCapabilities changes what Capabilities answers.
func (r *fakeRuntime) setCapabilities(c sandbox.Capabilities) {
	r.capsMu.Lock()
	defer r.capsMu.Unlock()
	r.caps = c
}

func (r *fakeRuntime) Ensure(ctx context.Context, inst sandbox.Instance) (sandbox.EnsureResult, error) {
	r.ensureCalls.record(inst)
	if r.ensureFn == nil {
		return sandbox.EnsureResult{}, nil
	}
	return r.ensureFn(ctx, inst)
}

func (r *fakeRuntime) Release(ctx context.Context, sandboxID string) error {
	r.releaseCalls.record(sandboxID)
	if r.releaseFn == nil {
		return nil
	}
	return r.releaseFn(ctx, sandboxID)
}

func (r *fakeRuntime) Remove(ctx context.Context, sandboxID string) error {
	r.removeCalls.record(sandboxID)
	if r.removeFn == nil {
		return nil
	}
	return r.removeFn(ctx, sandboxID)
}

func (r *fakeRuntime) Exec(ctx context.Context, sandboxID string, req sandbox.ExecRequest) (int, error) {
	r.execCalls.record(fakeExecCall{SandboxID: sandboxID, Req: req})
	if r.execFn == nil {
		return 0, nil
	}
	return r.execFn(ctx, sandboxID, req)
}

func (r *fakeRuntime) Observe(ctx context.Context) ([]sandbox.Observed, error) {
	r.observeCalls.record(struct{}{})
	if r.observeFn == nil {
		return nil, nil
	}
	return r.observeFn(ctx)
}

func (r *fakeRuntime) Ping(ctx context.Context) error {
	r.pingCalls.record(struct{}{})
	if r.pingFn == nil {
		return nil
	}
	return r.pingFn(ctx)
}

// fakeTunables answers each setting with the field of that name. The Err
// fields fail the four reads that can fail. Set the fields before the fake is
// shared between goroutines. The zero value answers zeros; newFakeTunables
// fills in working values.
type fakeTunables struct {
	MaxSandboxes          int64
	MaxSandboxesErr       error
	TenantMaxSandboxes    int64
	TenantMaxSandboxesErr error
	DefaultLimits         sandbox.Limits
	DefaultLimitsErr      error
	CommandTimeout        time.Duration
	CommandTimeoutErr     error

	CancelGrace   time.Duration
	RecordLimit   int64
	FileLimit     int64
	CallLimit     int64
	CallTimeout   time.Duration
	ExecTimeout   time.Duration
	StartGrace    time.Duration
	LeaseDuration time.Duration

	// calls holds the name of each method called.
	calls fakeCalls[string]
}

var _ tunables = (*fakeTunables)(nil)

// newFakeTunables returns a fakeTunables with working values that are not the
// declared defaults.
func newFakeTunables() *fakeTunables {
	return &fakeTunables{
		MaxSandboxes:       100,
		TenantMaxSandboxes: 10,
		DefaultLimits:      sandbox.Limits{CPUMillis: 1000, MemoryBytes: 1 << 30, PIDs: 256},
		CommandTimeout:     10 * time.Minute,
		CancelGrace:        5 * time.Second,
		RecordLimit:        1 << 20,
		FileLimit:          1 << 20,
		CallLimit:          1 << 16,
		CallTimeout:        20 * time.Second,
		ExecTimeout:        30 * time.Second,
		StartGrace:         10 * time.Second,
		LeaseDuration:      30 * time.Second,
	}
}

func (f *fakeTunables) maxSandboxes(context.Context) (int64, error) {
	f.calls.record("maxSandboxes")
	return f.MaxSandboxes, f.MaxSandboxesErr
}

func (f *fakeTunables) tenantMaxSandboxes(_ context.Context, _ string) (int64, error) {
	f.calls.record("tenantMaxSandboxes")
	return f.TenantMaxSandboxes, f.TenantMaxSandboxesErr
}

func (f *fakeTunables) defaultLimits(context.Context) (sandbox.Limits, error) {
	f.calls.record("defaultLimits")
	return f.DefaultLimits, f.DefaultLimitsErr
}

func (f *fakeTunables) commandTimeout(context.Context) (time.Duration, error) {
	f.calls.record("commandTimeout")
	return f.CommandTimeout, f.CommandTimeoutErr
}

func (f *fakeTunables) cancelGrace(context.Context) time.Duration {
	f.calls.record("cancelGrace")
	return f.CancelGrace
}

func (f *fakeTunables) recordLimit(context.Context) int64 {
	f.calls.record("recordLimit")
	return f.RecordLimit
}

func (f *fakeTunables) fileLimit(context.Context) int64 {
	f.calls.record("fileLimit")
	return f.FileLimit
}

func (f *fakeTunables) callLimit(context.Context) int64 {
	f.calls.record("callLimit")
	return f.CallLimit
}

func (f *fakeTunables) callTimeout(context.Context) time.Duration {
	f.calls.record("callTimeout")
	return f.CallTimeout
}

func (f *fakeTunables) execTimeout(context.Context) time.Duration {
	f.calls.record("execTimeout")
	return f.ExecTimeout
}

func (f *fakeTunables) startGrace(context.Context) time.Duration {
	f.calls.record("startGrace")
	return f.StartGrace
}

func (f *fakeTunables) leaseDuration(context.Context) time.Duration {
	f.calls.record("leaseDuration")
	return f.LeaseDuration
}

// fakeAcquireCall is one acquire call of a fakeLeaser.
type fakeAcquireCall struct {
	Ref  sandboxRef
	Mode leaseMode
	Op   string
}

// fakeReleaseCall is one Release call of a lease of a fakeLeaser.
type fakeReleaseCall struct {
	Ref sandboxRef
	Ctx context.Context
}

// fakeInsertCall is one insertHeld call of a fakeLeaser.
type fakeInsertCall struct {
	Row    sandboxRow
	Labels []labelRow
	Op     string
}

// fakeLeaser is a leaser that runs inTx in a real transaction on db but writes
// no lease column: the lease holder and expiry stay as they are. Without a
// function field it reads and writes generation as the real leaser does:
//
//   - acquire hands inTx the row as read before the call, does not write it
//     back, and adds one to generation after inTx returns.
//   - insertHeld inserts the sandbox row and its labels with generation 1 and
//     rolls back when inTx fails.
//   - Release reads the row with a lock and answers ErrSandboxBusy unless its
//     holder and generation are those the lease was handed out with; when inTx
//     deletes the row it skips the generation bump and returns nil. The
//     lease's own Generation stays the value acquire reached, and a second
//     Release of the same lease answers ErrSandboxBusy.
//
// In exclusive mode acquire answers ErrSandboxNotFound for a missing row or a
// tombstone, without running inTx or touching the row.
//
// acquireFn and insertHeldFn replace the whole method. insertErr, when set,
// makes insertHeld return it before inserting anything; set it to
// errIdempotencyTaken to play an insert that meets the idempotency index.
// Set the fields before the fake is shared between goroutines.
type fakeLeaser struct {
	db *gorm.DB
	// lock is true on a dialect that locks rows with FOR UPDATE.
	lock bool

	acquireFn    func(ctx context.Context, ref sandboxRef, mode leaseMode, op string, inTx func(tx *gorm.DB, row *sandboxRow) error) (heldLease, error)
	insertHeldFn func(ctx context.Context, row *sandboxRow, labels []labelRow, op string, inTx func(tx *gorm.DB) error) (heldLease, error)
	insertErr    error
	// releaseFn, when set, replaces Release of every lease this fake hands out.
	// It can complete the hand-back as the default does by calling h.release.
	releaseFn func(ctx context.Context, h *fakeHeldLease, inTx func(tx *gorm.DB, row *sandboxRow) error) error

	acquireCalls fakeCalls[fakeAcquireCall]
	insertCalls  fakeCalls[fakeInsertCall]
	// releaseCalls records every Release with the context it received, the
	// replaced ones included.
	releaseCalls fakeCalls[fakeReleaseCall]

	mu   sync.Mutex
	held []*fakeHeldLease
}

var _ leaser = (*fakeLeaser)(nil)

// leases returns the leases handed out so far, in order.
func (f *fakeLeaser) leases() []*fakeHeldLease {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]*fakeHeldLease(nil), f.held...)
}

// scoped returns a handle that works across tenants, inside which every
// statement names tenant_id itself.
func (f *fakeLeaser) scoped(ctx context.Context) *gorm.DB {
	return f.db.WithContext(tenant.CrossTenant(ctx))
}

// readRow reads one sandbox row, locking it where the dialect does.
func (f *fakeLeaser) readRow(tx *gorm.DB, ref sandboxRef) (sandboxRow, error) {
	if f.lock {
		tx = tx.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	var row sandboxRow
	err := tx.Where("tenant_id = ? AND id = ?", ref.TenantID, ref.ID).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return sandboxRow{}, sandbox.ErrSandboxNotFound
	}
	return row, err
}

func (f *fakeLeaser) newHeld(ctx context.Context, row *sandboxRow, generation int64) *fakeHeldLease {
	held := &fakeHeldLease{owner: f, row: row, generation: generation}
	held.ctx, held.cancel = context.WithCancel(ctx)
	f.mu.Lock()
	f.held = append(f.held, held)
	f.mu.Unlock()
	return held
}

func (f *fakeLeaser) acquire(ctx context.Context, ref sandboxRef, mode leaseMode, op string,
	inTx func(tx *gorm.DB, row *sandboxRow) error,
) (heldLease, error) {
	f.acquireCalls.record(fakeAcquireCall{Ref: ref, Mode: mode, Op: op})
	if f.acquireFn != nil {
		return f.acquireFn(ctx, ref, mode, op, inTx)
	}
	row := new(sandboxRow)
	var generation int64
	err := f.scoped(ctx).Transaction(func(tx *gorm.DB) error {
		read, err := f.readRow(tx, ref)
		if err != nil {
			return err
		}
		if mode == leaseExclusive && read.State == rowStateDestroyed {
			return sandbox.ErrSandboxNotFound
		}
		*row = read
		if inTx != nil {
			if err = inTx(tx, row); err != nil {
				return err
			}
		}
		generation = read.Generation + 1
		return tx.Table(sandboxesTable).
			Where("tenant_id = ? AND id = ?", ref.TenantID, ref.ID).
			Update("generation", generation).Error
	})
	if err != nil {
		return nil, err
	}
	return f.newHeld(ctx, row, generation), nil
}

func (f *fakeLeaser) insertHeld(ctx context.Context, row *sandboxRow, labels []labelRow, op string,
	inTx func(tx *gorm.DB) error,
) (heldLease, error) {
	f.insertCalls.record(fakeInsertCall{Row: *row, Labels: append([]labelRow(nil), labels...), Op: op})
	if f.insertHeldFn != nil {
		return f.insertHeldFn(ctx, row, labels, op, inTx)
	}
	if f.insertErr != nil {
		return nil, f.insertErr
	}
	row.Generation = 1
	err := f.scoped(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(row).Error; err != nil {
			return err
		}
		if len(labels) > 0 {
			if err := tx.Create(&labels).Error; err != nil {
				return err
			}
		}
		if inTx != nil {
			return inTx(tx)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return f.newHeld(ctx, row, 1), nil
}

// fakeHeldLease is the heldLease of a fakeLeaser. Its Context is canceled by
// lose, to play a lost lease, and when Release returns.
type fakeHeldLease struct {
	owner      *fakeLeaser
	ctx        context.Context
	cancel     context.CancelFunc
	generation int64
	row        *sandboxRow

	releaseCalls fakeCalls[struct{}]
}

var _ heldLease = (*fakeHeldLease)(nil)

func (h *fakeHeldLease) Context() context.Context { return h.ctx }

func (h *fakeHeldLease) Generation() int64 { return h.generation }

func (h *fakeHeldLease) Row() sandboxRow { return *h.row }

// lose cancels Context the way a lost lease does.
func (h *fakeHeldLease) lose() { h.cancel() }

func (h *fakeHeldLease) Release(ctx context.Context, inTx func(tx *gorm.DB, row *sandboxRow) error) error {
	h.releaseCalls.record(struct{}{})
	f := h.owner
	ref := sandboxRef{TenantID: string(h.row.TenantID), ID: h.row.ID}
	f.releaseCalls.record(fakeReleaseCall{Ref: ref, Ctx: ctx})
	defer h.cancel()
	if f.releaseFn != nil {
		return f.releaseFn(ctx, h, inTx)
	}
	return h.release(ctx, inTx)
}

// release is the default hand-back: the checked, transactional Release without
// recording the call or canceling the lease context.
func (h *fakeHeldLease) release(ctx context.Context, inTx func(tx *gorm.DB, row *sandboxRow) error) error {
	f := h.owner
	ref := sandboxRef{TenantID: string(h.row.TenantID), ID: h.row.ID}
	return f.scoped(context.WithoutCancel(ctx)).Transaction(func(tx *gorm.DB) error {
		row, err := f.readRow(tx, ref)
		if err != nil {
			if errors.Is(err, sandbox.ErrSandboxNotFound) {
				return sandbox.ErrSandboxBusy
			}
			return err
		}
		// The lease is still held only while the locked read shows the holder
		// and generation this lease was handed out with.
		if row.LeaseHolder != h.row.LeaseHolder || row.Generation != h.generation {
			return sandbox.ErrSandboxBusy
		}
		if inTx != nil {
			if err = inTx(tx, &row); err != nil {
				return err
			}
		}
		var remaining int64
		if err = tx.Table(sandboxesTable).
			Where("tenant_id = ? AND id = ?", ref.TenantID, ref.ID).
			Count(&remaining).Error; err != nil {
			return err
		}
		if remaining == 0 {
			return nil
		}
		return tx.Table(sandboxesTable).
			Where("tenant_id = ? AND id = ?", ref.TenantID, ref.ID).
			Update("generation", row.Generation+1).Error
	})
}

// fakeOccupyCall is one occupy call of a fakeSlots.
type fakeOccupyCall struct{ TenantID string }

// fakeSlots is a slotKeeper that answers by function field, or with nil.
type fakeSlots struct {
	occupyFn func(ctx context.Context, tx *gorm.DB, tenantID string) error
	vacateFn func(tx *gorm.DB, tenantID string) error

	occupyCalls fakeCalls[fakeOccupyCall]
	vacateCalls fakeCalls[fakeOccupyCall]
}

var _ slotKeeper = (*fakeSlots)(nil)

func (f *fakeSlots) occupy(ctx context.Context, tx *gorm.DB, tenantID string) error {
	f.occupyCalls.record(fakeOccupyCall{TenantID: tenantID})
	if f.occupyFn == nil {
		return nil
	}
	return f.occupyFn(ctx, tx, tenantID)
}

func (f *fakeSlots) vacate(tx *gorm.DB, tenantID string) error {
	f.vacateCalls.record(fakeOccupyCall{TenantID: tenantID})
	if f.vacateFn == nil {
		return nil
	}
	return f.vacateFn(tx, tenantID)
}

// fakeDestroyer is a destroyer that answers by function field, or with nil.
type fakeDestroyer struct {
	destroyFn    func(ctx context.Context, ref sandboxRef) error
	destroyCalls fakeCalls[sandboxRef]
}

var _ destroyer = (*fakeDestroyer)(nil)

func (f *fakeDestroyer) destroy(ctx context.Context, ref sandboxRef) error {
	f.destroyCalls.record(ref)
	if f.destroyFn == nil {
		return nil
	}
	return f.destroyFn(ctx, ref)
}

// fakeRefreshCall is one refresh call of a fakeRefresher.
type fakeRefreshCall struct {
	Sandbox sandboxRow
	Running []commandRow
}

// fakeRefresher is a commandRefresher that answers by function field, or with
// nil rows and nil.
type fakeRefresher struct {
	refreshFn    func(ctx context.Context, sb sandboxRow, running []commandRow) ([]commandRow, error)
	refreshCalls fakeCalls[fakeRefreshCall]
}

var _ commandRefresher = (*fakeRefresher)(nil)

func (f *fakeRefresher) refresh(ctx context.Context, sb sandboxRow, running []commandRow) ([]commandRow, error) {
	f.refreshCalls.record(fakeRefreshCall{Sandbox: sb, Running: append([]commandRow(nil), running...)})
	if f.refreshFn == nil {
		return nil, nil
	}
	return f.refreshFn(ctx, sb, running)
}

// fakeCallRecord is one call of a fakeCaller. Sent holds what the call's Send
// wrote, complete once the call has returned.
type fakeCallRecord struct {
	Sandbox sandboxRow
	Call    supervisorCall
	Sent    []byte
}

// fakeCaller is a supervisorCaller that plays the concurrency contract of
// call: Send writes into a pipe a reader drains while Recv receives Reply in
// order, and call returns after both have returned. An error from either side
// aborts the call and is returned unchanged, Send's first, except an error from
// Send that wraps the error of the ended attempt's context: that is not the
// call's error. callFn, when set, replaces all of that after the call is
// recorded. Set the fields before the fake is shared between goroutines.
type fakeCaller struct {
	// Reply is the frames Recv receives, in order.
	Reply  []frame
	callFn func(ctx context.Context, sb sandboxRow, c supervisorCall) error

	mu    sync.Mutex
	calls []*fakeCallRecord
}

var _ supervisorCaller = (*fakeCaller)(nil)

// callsMade returns the recorded calls in order.
func (f *fakeCaller) callsMade() []fakeCallRecord {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]fakeCallRecord, len(f.calls))
	for i, c := range f.calls {
		out[i] = *c
	}
	return out
}

func (f *fakeCaller) call(ctx context.Context, sb sandboxRow, c supervisorCall) error {
	rec := &fakeCallRecord{Sandbox: sb, Call: c}
	f.mu.Lock()
	f.calls = append(f.calls, rec)
	f.mu.Unlock()
	if f.callFn != nil {
		return f.callFn(ctx, sb, c)
	}

	pr, pw := io.Pipe()
	var sent bytes.Buffer
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		_, _ = io.Copy(&sent, pr)
	}()

	aborted := make(chan struct{})
	var abort sync.Once
	stop := func() { abort.Do(func() { close(aborted) }) }

	attemptCtx, endAttempt := context.WithCancel(ctx)
	defer endAttempt()
	sendErr := make(chan error, 1)
	sendEnded := false
	go func() {
		var err error
		if c.Send != nil {
			err = c.Send(attemptCtx, pw)
		}
		if ctxErr := attemptCtx.Err(); err != nil && ctxErr != nil && errors.Is(err, ctxErr) {
			sendEnded = true
		}
		if err != nil && !sendEnded {
			stop()
		}
		sendErr <- err
	}()

	recvErr := f.deliver(ctx, c, aborted)
	if recvErr != nil {
		stop()
	}
	endAttempt()
	sendResult := <-sendErr
	_ = pw.Close()
	<-drained
	_ = pr.Close()

	f.mu.Lock()
	rec.Sent = sent.Bytes()
	f.mu.Unlock()

	if sendResult != nil && !sendEnded {
		return sendResult
	}
	return recvErr
}

// deliver hands Reply to c.Recv until the call is aborted or ctx ends.
func (f *fakeCaller) deliver(ctx context.Context, c supervisorCall, aborted <-chan struct{}) error {
	for _, fr := range f.Reply {
		select {
		case <-aborted:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		if c.Recv == nil {
			continue
		}
		if err := c.Recv(fr); err != nil {
			return err
		}
	}
	return nil
}

// fakeCallsStart is one start call of a fakeCallsServer.
type fakeCallsStart struct{ TenantID, SandboxID string }

// fakeCallsServer is a callsServer that records its calls. startFn and stopFn,
// when set, run inside the call; set them before the fake is shared between
// goroutines. It is safe for concurrent use.
type fakeCallsServer struct {
	startFn func(tenantID, sandboxID string)
	stopFn  func(ctx context.Context)

	startCalls fakeCalls[fakeCallsStart]
	stopCalls  fakeCalls[struct{}]
}

var _ callsServer = (*fakeCallsServer)(nil)

func (f *fakeCallsServer) start(tenantID, sandboxID string) {
	f.startCalls.record(fakeCallsStart{TenantID: tenantID, SandboxID: sandboxID})
	if f.startFn != nil {
		f.startFn(tenantID, sandboxID)
	}
}

func (f *fakeCallsServer) stopAll(ctx context.Context) {
	f.stopCalls.record(struct{}{})
	if f.stopFn != nil {
		f.stopFn(ctx)
	}
}

// TestFakeCallsServerRecords checks that the fake records every start with its
// arguments and every stopAll, concurrent calls included, and runs the hooks
// inside the call.
func TestFakeCallsServerRecords(t *testing.T) {
	var f fakeCallsServer
	f.stopAll(t.Context())
	if n := len(f.startCalls.all()); n != 0 {
		t.Errorf("start calls before any start = %d, want none", n)
	}
	if n := len(f.stopCalls.all()); n != 1 {
		t.Errorf("stopAll before any start was recorded %d times, want 1", n)
	}

	var (
		hookMu sync.Mutex
		hooked []string
	)
	f.startFn = func(tenantID, sandboxID string) {
		hookMu.Lock()
		defer hookMu.Unlock()
		hooked = append(hooked, tenantID+"/"+sandboxID)
	}
	f.start("acme", "sbx-1")
	f.start("globex", "sbx-2")
	want := []fakeCallsStart{{"acme", "sbx-1"}, {"globex", "sbx-2"}}
	if got := f.startCalls.all(); !reflect.DeepEqual(got, want) {
		t.Errorf("start calls = %+v, want %+v", got, want)
	}
	hookMu.Lock()
	sawHook := slices.Clone(hooked)
	hookMu.Unlock()
	if !reflect.DeepEqual(sawHook, []string{"acme/sbx-1", "globex/sbx-2"}) {
		t.Errorf("the start hook saw %v", sawHook)
	}

	var stopped sync.WaitGroup
	for range 8 {
		stopped.Go(func() {
			f.start("acme", "sbx-3")
			f.stopAll(t.Context())
		})
	}
	stopped.Wait()
	if n := len(f.startCalls.all()); n != 10 {
		t.Errorf("start calls after the concurrent ones = %d, want 10", n)
	}
	if n := len(f.stopCalls.all()); n != 9 {
		t.Errorf("stopAll calls after the concurrent ones = %d, want 9", n)
	}

	var seen context.Context
	f.stopFn = func(ctx context.Context) { seen = ctx }
	f.stopAll(t.Context())
	if seen == nil {
		t.Error("the stop hook did not run")
	}
}

// fakeTxOutboxTable holds the events a fakeTxOutbox stages. It lives in the test
// database, so a staged event is as visible to the transaction it was staged in
// and as durable as the row change beside it: a rollback removes both.
const fakeTxOutboxTable = "fake_outbox_events"

// fakeTxOutbox is an outbox.Outbox that writes each staged event to
// fakeTxOutboxTable through the session it is handed. Like the real outbox it
// refuses a session that is not in a transaction.
type fakeTxOutbox struct {
	db       *gorm.DB
	seq      atomic.Int64
	attempts fakeCalls[event.Event]

	mu      sync.Mutex
	failure error
}

// newFakeTxOutbox creates the table of staged events on the database db.
func newFakeTxOutbox(t *testing.T, db *gorm.DB) *fakeTxOutbox {
	t.Helper()
	f := &fakeTxOutbox{db: db.WithContext(tenant.CrossTenant(t.Context()))}
	create := "CREATE TABLE IF NOT EXISTS " + fakeTxOutboxTable +
		" (seq BIGINT PRIMARY KEY, type TEXT NOT NULL, tenant_id TEXT NOT NULL, payload TEXT NOT NULL)"
	if err := f.db.Exec(create).Error; err != nil {
		t.Fatalf("creating the table of the fake outbox: %v", err)
	}
	return f
}

// failWith makes every later Stage in a transaction answer err; nil restores
// the normal behavior.
func (f *fakeTxOutbox) failWith(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failure = err
}

// Stage implements outbox.Outbox.
func (f *fakeTxOutbox) Stage(tx *gorm.DB, evt event.Event) error {
	if tx == nil || tx.Statement == nil {
		return fmt.Errorf("%w: Stage was handed no session", outbox.ErrNoTransaction)
	}
	if committer, ok := tx.Statement.ConnPool.(gorm.TxCommitter); !ok || committer == nil {
		return fmt.Errorf("%w: the session is not in a transaction", outbox.ErrNoTransaction)
	}
	f.attempts.record(evt)
	f.mu.Lock()
	failure := f.failure
	f.mu.Unlock()
	if failure != nil {
		return failure
	}
	payload, err := json.Marshal(evt.Payload)
	if err != nil {
		return fmt.Errorf("fake outbox: encoding the payload of %q: %w", evt.Type, err)
	}
	session := tx.Session(&gorm.Session{NewDB: true, Context: tx.Statement.Context})
	insert := "INSERT INTO " + fakeTxOutboxTable + " (seq, type, tenant_id, payload) VALUES (?, ?, ?, ?)"
	return session.Exec(insert, f.seq.Add(1), evt.Type, evt.TenantID, string(payload)).Error
}

// stagedIn returns the events visible to the session, oldest first. Their
// payload is the stored JSON as a json.RawMessage.
func (f *fakeTxOutbox) stagedIn(t *testing.T, session *gorm.DB) []event.Event {
	t.Helper()
	var rows []struct {
		Type     string
		TenantID string
		Payload  string
	}
	query := "SELECT type, tenant_id, payload FROM " + fakeTxOutboxTable + " ORDER BY seq"
	if err := session.Raw(query).Scan(&rows).Error; err != nil {
		t.Fatalf("reading the events of the fake outbox: %v", err)
	}
	events := make([]event.Event, 0, len(rows))
	for _, row := range rows {
		events = append(events, event.Event{Type: row.Type, TenantID: row.TenantID, Payload: json.RawMessage(row.Payload)})
	}
	return events
}

// staged returns the committed events, oldest first.
func (f *fakeTxOutbox) staged(t *testing.T) []event.Event {
	t.Helper()
	return f.stagedIn(t, f.db)
}

// fakeCatalog stands in for the tenant catalog; every method panics, so a test
// that needs one answers it by embedding its own.
type fakeCatalog struct{ tenant.Catalog }

// testManagerSetup is what the options of newTestManager change.
type testManagerSetup struct {
	cfg       config
	tunables  tunables
	runtime   sandbox.Runtime
	clock     clock.Clock
	catalog   tenant.Catalog
	meter     metric.Meter
	outbox    bool
	realSeams map[string]bool
}

// testOption changes how newTestManager builds the manager.
type testOption func(*testManagerSetup)

func withConfig(cfg config) testOption { return func(s *testManagerSetup) { s.cfg = cfg } }

func withTunables(t tunables) testOption { return func(s *testManagerSetup) { s.tunables = t } }

func withRuntime(r sandbox.Runtime) testOption { return func(s *testManagerSetup) { s.runtime = r } }

func withClock(c clock.Clock) testOption { return func(s *testManagerSetup) { s.clock = c } }

func withCatalog(c tenant.Catalog) testOption { return func(s *testManagerSetup) { s.catalog = c } }

func withMeter(m metric.Meter) testOption { return func(s *testManagerSetup) { s.meter = m } }

// withOutbox assembles a fakeTxOutbox; without it the manager has no outbox.
func withOutbox() testOption { return func(s *testManagerSetup) { s.outbox = true } }

// withRealSeam keeps the real implementation of one seam. The names are
// leaser, slots, destroyer, refresher, caller and calls.
func withRealSeam(names ...string) testOption {
	return func(s *testManagerSetup) {
		for _, n := range names {
			s.realSeams[n] = true
		}
	}
}

// testManager is a manager built by newTestManager with the doubles that
// replaced its seams. A double is nil when an option kept the real seam, or
// when the option replaced the runtime or tunables with another value.
type testManager struct {
	m         *manager
	engine    engine
	clock     clock.Clock
	manual    *clocktest.Manual
	runtime   *fakeRuntime
	tunables  *fakeTunables
	leaser    *fakeLeaser
	slots     *fakeSlots
	destroyer *fakeDestroyer
	refresher *fakeRefresher
	caller    *fakeCaller
	calls     *fakeCallsServer
	outbox    *fakeTxOutbox
}

// seeded returns the manager's connection handle bound to a context that
// bypasses the tenant filter, for the cases that write or read rows directly.
func (tm *testManager) seeded(t *testing.T) *gorm.DB {
	t.Helper()
	return tm.m.db.WithContext(tenant.CrossTenant(t.Context()))
}

// testEpoch is the instant the default manual clock starts at.
var testEpoch = time.Unix(1_700_000_000, 0)

// newTestManager builds a manager on a real database of the engine, with the
// six seams replaced by doubles, a manual clock, a fake runtime and fake
// tunables. Options replace those or keep a real seam.
func newTestManager(t *testing.T, e engine, opts ...testOption) *testManager {
	t.Helper()
	database := openSandboxDatabase(t, e)
	setup := testManagerSetup{realSeams: map[string]bool{}}
	for _, opt := range opts {
		opt(&setup)
	}
	tm := &testManager{engine: e}
	if setup.clock == nil {
		tm.manual = clocktest.New(testEpoch)
		setup.clock = tm.manual
	}
	tm.clock = setup.clock
	if setup.runtime == nil {
		tm.runtime = &fakeRuntime{}
		setup.runtime = tm.runtime
	} else if r, ok := setup.runtime.(*fakeRuntime); ok {
		tm.runtime = r
	}
	if setup.tunables == nil {
		tm.tunables = newFakeTunables()
		setup.tunables = tm.tunables
	} else if f, ok := setup.tunables.(*fakeTunables); ok {
		tm.tunables = f
	}

	m, err := newManager(deps{
		DB:       database.DB(),
		Dialect:  database.Dialect(),
		Runtime:  setup.runtime,
		Tunables: setup.tunables,
		Config:   setup.cfg,
		Clock:    setup.clock,
		Meter:    setup.meter,
		Catalog:  setup.catalog,
	})
	if err != nil {
		t.Fatalf("building the test manager: %v", err)
	}
	tm.m = m
	if setup.outbox {
		tm.outbox = newFakeTxOutbox(t, m.db)
		m.outbox = tm.outbox
	}
	if !setup.realSeams["leaser"] {
		tm.leaser = &fakeLeaser{db: m.db, lock: m.stmts.Lock != ""}
		m.leases = tm.leaser
	}
	if !setup.realSeams["slots"] {
		tm.slots = &fakeSlots{}
		m.slots = tm.slots
	}
	if !setup.realSeams["destroyer"] {
		tm.destroyer = &fakeDestroyer{}
		m.destroyer = tm.destroyer
	}
	if !setup.realSeams["refresher"] {
		tm.refresher = &fakeRefresher{}
		m.refresher = tm.refresher
	}
	if !setup.realSeams["caller"] {
		tm.caller = &fakeCaller{}
		m.caller = tm.caller
	}
	if !setup.realSeams["calls"] {
		tm.calls = &fakeCallsServer{}
		m.calls = tm.calls
	}
	return tm
}

// TestFakeRuntimeRecordsAndScripts checks that the fake runtime answers zero
// values until a method is scripted, then answers as scripted, and records
// every call, concurrent ones included.
func TestFakeRuntimeRecordsAndScripts(t *testing.T) {
	ctx := t.Context()
	var r fakeRuntime
	var _ sandbox.Runtime = &r

	if r.Name() == "" {
		t.Error("Name answered an empty string")
	}
	if got := r.Capabilities(); got != (sandbox.Capabilities{}) {
		t.Errorf("Capabilities before setCapabilities = %+v, want zero", got)
	}
	r.setCapabilities(sandbox.Capabilities{DiskLimit: true, Isolation: true})
	if got := r.Capabilities(); !got.DiskLimit || !got.Isolation {
		t.Errorf("Capabilities after setCapabilities = %+v", got)
	}

	// Unscripted: zero values and nil.
	if got, err := r.Ensure(ctx, sandbox.Instance{SandboxID: "a"}); !reflect.DeepEqual(got, sandbox.EnsureResult{}) || err != nil {
		t.Errorf("unscripted Ensure = %+v, %v", got, err)
	}
	if err := r.Release(ctx, "a"); err != nil {
		t.Errorf("unscripted Release: %v", err)
	}
	if err := r.Remove(ctx, "a"); err != nil {
		t.Errorf("unscripted Remove: %v", err)
	}
	if code, err := r.Exec(ctx, "a", sandbox.ExecRequest{Argv: []string{"x"}}); code != 0 || err != nil {
		t.Errorf("unscripted Exec = %d, %v", code, err)
	}
	if got, err := r.Observe(ctx); got != nil || err != nil {
		t.Errorf("unscripted Observe = %v, %v", got, err)
	}

	boom := errors.New("boom")
	r.ensureFn = func(_ context.Context, inst sandbox.Instance) (sandbox.EnsureResult, error) {
		return sandbox.EnsureResult{
			Ports: []sandbox.PublishedPort{{Port: 80, HostPort: uint16(inst.Generation)}},
			Arch:  "arm64",
		}, nil
	}
	r.releaseFn = func(context.Context, string) error { return boom }
	r.removeFn = func(context.Context, string) error { return boom }
	r.execFn = func(context.Context, string, sandbox.ExecRequest) (int, error) { return 7, boom }
	r.observeFn = func(context.Context) ([]sandbox.Observed, error) {
		return []sandbox.Observed{{SandboxID: "b", Running: true}}, nil
	}
	if got, err := r.Ensure(ctx, sandbox.Instance{SandboxID: "b", Generation: 9}); err != nil ||
		len(got.Ports) != 1 || got.Ports[0].HostPort != 9 || got.Arch != "arm64" {
		t.Errorf("scripted Ensure = %+v, %v", got, err)
	}
	if err := r.Release(ctx, "b"); !errors.Is(err, boom) {
		t.Errorf("scripted Release = %v", err)
	}
	if err := r.Remove(ctx, "b"); !errors.Is(err, boom) {
		t.Errorf("scripted Remove = %v", err)
	}
	if code, err := r.Exec(ctx, "b", sandbox.ExecRequest{}); code != 7 || !errors.Is(err, boom) {
		t.Errorf("scripted Exec = %d, %v", code, err)
	}
	if got, err := r.Observe(ctx); err != nil || len(got) != 1 || got[0].SandboxID != "b" {
		t.Errorf("scripted Observe = %v, %v", got, err)
	}

	if got := r.ensureCalls.all(); len(got) != 2 || got[0].SandboxID != "a" || got[1].SandboxID != "b" {
		t.Errorf("Ensure calls = %+v", got)
	}
	if got := r.releaseCalls.all(); len(got) != 2 || got[1] != "b" {
		t.Errorf("Release calls = %v", got)
	}
	if got := r.removeCalls.all(); len(got) != 2 {
		t.Errorf("Remove calls = %v", got)
	}
	if got := r.execCalls.all(); len(got) != 2 || got[0].SandboxID != "a" || len(got[0].Req.Argv) != 1 {
		t.Errorf("Exec calls = %+v", got)
	}
	if got := r.observeCalls.all(); len(got) != 2 {
		t.Errorf("Observe calls = %d, want 2", len(got))
	}

	// Concurrent calls are all recorded.
	const n = 32
	var wg sync.WaitGroup
	for range n {
		wg.Go(func() { _, _ = r.Observe(ctx) })
	}
	wg.Wait()
	if got := len(r.observeCalls.all()); got != 2+n {
		t.Errorf("Observe calls after %d concurrent ones = %d, want %d", n, got, 2+n)
	}
}

// TestFakeTunablesAnswerAsSet checks that the fake tunables answer the values
// and errors set on them, zero when unset, and record each read in order.
func TestFakeTunablesAnswerAsSet(t *testing.T) {
	ctx := t.Context()
	var zero fakeTunables
	if v, err := zero.maxSandboxes(ctx); v != 0 || err != nil {
		t.Errorf("zero maxSandboxes = %d, %v", v, err)
	}
	if zero.execTimeout(ctx) != 0 {
		t.Error("zero execTimeout is not zero")
	}

	f := newFakeTunables()
	boom := errors.New("boom")
	f.TenantMaxSandboxesErr = boom
	f.CommandTimeoutErr = boom

	if v, err := f.maxSandboxes(ctx); v != f.MaxSandboxes || err != nil || v == 0 {
		t.Errorf("maxSandboxes = %d, %v", v, err)
	}
	if v, err := f.tenantMaxSandboxes(ctx, "acme"); v != f.TenantMaxSandboxes || !errors.Is(err, boom) {
		t.Errorf("tenantMaxSandboxes = %d, %v", v, err)
	}
	if v, err := f.defaultLimits(ctx); v != f.DefaultLimits || err != nil {
		t.Errorf("defaultLimits = %+v, %v", v, err)
	}
	if v, err := f.commandTimeout(ctx); v != f.CommandTimeout || !errors.Is(err, boom) {
		t.Errorf("commandTimeout = %v, %v", v, err)
	}
	checks := []struct {
		name      string
		got, want any
	}{
		{"cancelGrace", f.cancelGrace(ctx), f.CancelGrace},
		{"recordLimit", f.recordLimit(ctx), f.RecordLimit},
		{"fileLimit", f.fileLimit(ctx), f.FileLimit},
		{"callLimit", f.callLimit(ctx), f.CallLimit},
		{"callTimeout", f.callTimeout(ctx), f.CallTimeout},
		{"execTimeout", f.execTimeout(ctx), f.ExecTimeout},
		{"startGrace", f.startGrace(ctx), f.StartGrace},
		{"leaseDuration", f.leaseDuration(ctx), f.LeaseDuration},
	}
	for _, c := range checks {
		if c.got != c.want {
			t.Errorf("%s = %v, want %v", c.name, c.got, c.want)
		}
	}

	f.ExecTimeout = time.Second
	if got := f.execTimeout(ctx); got != time.Second {
		t.Errorf("execTimeout after a change = %v", got)
	}
	want := []string{
		"maxSandboxes", "tenantMaxSandboxes", "defaultLimits", "commandTimeout", "cancelGrace",
		"recordLimit", "fileLimit", "callLimit", "callTimeout", "execTimeout", "startGrace", "leaseDuration",
		"execTimeout",
	}
	got := f.calls.all()
	if len(got) != len(want) {
		t.Fatalf("recorded calls = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("call %d = %q, want %q", i, got[i], want[i])
		}
	}
}

// seedSandbox inserts one sandbox row of the test tenant through the manager's
// database and returns it as stored.
func seedSandbox(t *testing.T, tm *testManager, id string) sandboxRow {
	t.Helper()
	row := tablesSandboxRow(t, id, tablesDeclaration())
	row.IdempotencyKey = optionalText("key-" + id)
	row.Generation = 4
	if err := tm.seeded(t).Create(&row).Error; err != nil {
		t.Fatalf("seeding sandbox %s: %v", id, err)
	}
	return row
}

func storedSandbox(t *testing.T, tm *testManager, id string) (sandboxRow, error) {
	t.Helper()
	var row sandboxRow
	err := tm.seeded(t).Where("tenant_id = ? AND id = ?", string(tablesTestTenant), id).Take(&row).Error
	return row, err
}

// TestFakeLeaserRunsInTxInRealTransaction checks that the fake leaser runs
// inTx in a real database transaction that keeps its writes or rolls them back
// on error, and writes no row or lease column of its own.
func TestFakeLeaserRunsInTxInRealTransaction(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm := newTestManager(t, e)
		seeded := seedSandbox(t, tm, "sbx-1")
		ref := sandboxRef{TenantID: string(tablesTestTenant), ID: "sbx-1"}
		ctx := tenant.CrossTenant(t.Context())

		var seen sandboxRow
		held, err := tm.m.leases.acquire(ctx, ref, leaseExclusive, "test", func(tx *gorm.DB, row *sandboxRow) error {
			seen = *row
			row.State = "mutated-but-not-written"
			// The statement runs in the transaction: a second connection to the
			// same SQLite file would block, so write through tx and read it back.
			return tx.Table(sandboxesTable).
				Where("tenant_id = ? AND id = ?", ref.TenantID, ref.ID).
				Update("suspend_reason", "from-inTx").Error
		})
		if err != nil {
			t.Fatalf("acquire: %v", err)
		}
		if seen.Generation != seeded.Generation || seen.State != rowStateRunning || seen.Env != seeded.Env {
			t.Errorf("inTx received generation %d, state %q, env %q; want the row as stored (%d, running, %q)",
				seen.Generation, seen.State, seen.Env, seeded.Generation, seeded.Env)
		}
		stored, err := storedSandbox(t, tm, "sbx-1")
		if err != nil {
			t.Fatal(err)
		}
		if stored.SuspendReason != "from-inTx" {
			t.Errorf("the write inTx made through tx was not committed: %q", stored.SuspendReason)
		}
		if stored.State != rowStateRunning {
			t.Errorf("the fake wrote back the row: state %q", stored.State)
		}
		if stored.LeaseHolder != seeded.LeaseHolder || stored.LeaseUntil != seeded.LeaseUntil {
			t.Errorf("the fake wrote a lease column: holder %q until %d", stored.LeaseHolder, stored.LeaseUntil)
		}
		if got := held.Row(); got.State != "mutated-but-not-written" {
			t.Errorf("Row() = state %q, want the row inTx saw and changed", got.State)
		}

		// An error from inTx comes back unchanged and rolls the transaction back.
		boom := errors.New("boom")
		_, err = tm.m.leases.acquire(ctx, ref, leaseExclusive, "test", func(tx *gorm.DB, _ *sandboxRow) error {
			if updateErr := tx.Table(sandboxesTable).
				Where("tenant_id = ? AND id = ?", ref.TenantID, ref.ID).
				Update("suspend_reason", "rolled-back").Error; updateErr != nil {
				return updateErr
			}
			return boom
		})
		if !errors.Is(err, boom) {
			t.Fatalf("acquire with a failing inTx = %v, want boom", err)
		}
		after, err := storedSandbox(t, tm, "sbx-1")
		if err != nil {
			t.Fatal(err)
		}
		if after.SuspendReason != "from-inTx" || after.Generation != stored.Generation {
			t.Errorf("a failed inTx left suspend_reason %q, generation %d; want %q, %d",
				after.SuspendReason, after.Generation, "from-inTx", stored.Generation)
		}

		if _, err = tm.m.leases.acquire(ctx, sandboxRef{TenantID: ref.TenantID, ID: "missing"}, leaseExclusive, "test", nil); !errors.Is(err, sandbox.ErrSandboxNotFound) {
			t.Errorf("acquire of a missing row = %v, want ErrSandboxNotFound", err)
		}
		if calls := tm.leaser.acquireCalls.all(); len(calls) != 3 || calls[0].Ref != ref || calls[0].Op != "test" || calls[0].Mode != leaseExclusive {
			t.Errorf("acquire calls = %+v", calls)
		}
	})
}

// TestFakeLeaserInsertHeld checks that insertHeld writes the sandbox and label
// rows with the held lease, and writes nothing when inTx fails or the insert is
// scripted to fail.
func TestFakeLeaserInsertHeld(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm := newTestManager(t, e)
		ctx := tenant.CrossTenant(t.Context())
		decl := tablesDeclaration()
		row := tablesSandboxRow(t, "sbx-new", decl)
		labels := newLabelRows(tablesTestTenant, "sbx-new", decl.Labels)

		ran := false
		held, err := tm.m.leases.insertHeld(ctx, &row, labels, "create", func(tx *gorm.DB) error {
			ran = true
			var n int64
			if countErr := tx.Table(sandboxesTable).Where("tenant_id = ? AND id = ?", string(tablesTestTenant), "sbx-new").Count(&n).Error; countErr != nil {
				return countErr
			}
			if n != 1 {
				t.Errorf("inTx sees %d sandbox rows, want the inserted one", n)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("insertHeld: %v", err)
		}
		if !ran {
			t.Error("inTx did not run")
		}
		if held.Generation() != 1 || held.Row().ID != "sbx-new" {
			t.Errorf("lease: generation %d, row %q", held.Generation(), held.Row().ID)
		}
		stored, err := storedSandbox(t, tm, "sbx-new")
		if err != nil {
			t.Fatalf("the sandbox row was not written: %v", err)
		}
		if stored.Generation != 1 || stored.State != rowStateRunning {
			t.Errorf("stored row: generation %d, state %q", stored.Generation, stored.State)
		}
		var stored2 []labelRow
		if err = tm.seeded(t).Where("tenant_id = ? AND sandbox_id = ?", string(tablesTestTenant), "sbx-new").Find(&stored2).Error; err != nil {
			t.Fatal(err)
		}
		if len(stored2) != len(decl.Labels) {
			t.Errorf("stored %d label rows, want %d", len(stored2), len(decl.Labels))
		}

		// A failing inTx rolls the sandbox and label rows back.
		boom := errors.New("boom")
		second := tablesSandboxRow(t, "sbx-rolled", decl)
		second.IdempotencyKey = optionalText("other")
		_, err = tm.m.leases.insertHeld(ctx, &second, newLabelRows(tablesTestTenant, "sbx-rolled", decl.Labels), "create",
			func(*gorm.DB) error { return boom })
		if !errors.Is(err, boom) {
			t.Fatalf("insertHeld with a failing inTx = %v, want boom", err)
		}
		if _, err = storedSandbox(t, tm, "sbx-rolled"); !errors.Is(err, gorm.ErrRecordNotFound) {
			t.Errorf("a failed inTx left the sandbox row behind: %v", err)
		}
		var leftover int64
		if err = tm.m.db.Table(labelsTable).Where("sandbox_id = ?", "sbx-rolled").Count(&leftover).Error; err != nil || leftover != 0 {
			t.Errorf("a failed inTx left %d label rows, %v", leftover, err)
		}

		// Scripted to meet the idempotency index.
		tm.leaser.insertErr = errIdempotencyTaken
		third := tablesSandboxRow(t, "sbx-third", decl)
		if _, err = tm.m.leases.insertHeld(ctx, &third, nil, "create", nil); !errors.Is(err, errIdempotencyTaken) {
			t.Errorf("scripted insertHeld = %v, want errIdempotencyTaken", err)
		}
		if _, err = storedSandbox(t, tm, "sbx-third"); !errors.Is(err, gorm.ErrRecordNotFound) {
			t.Errorf("the scripted failure wrote a row: %v", err)
		}
		if calls := tm.leaser.insertCalls.all(); len(calls) != 3 || calls[0].Op != "create" || len(calls[0].Labels) != len(labels) {
			t.Errorf("insertHeld calls = %+v", calls)
		}
	})
}

// TestFakeLeaserGenerations checks that the fake leaser moves the stored
// generation on acquire and on release as the real one does, refuses a second
// release, and cancels the lease context on release or loss.
func TestFakeLeaserGenerations(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm := newTestManager(t, e)
		seeded := seedSandbox(t, tm, "sbx-1")
		ref := sandboxRef{TenantID: string(tablesTestTenant), ID: "sbx-1"}
		ctx := tenant.CrossTenant(t.Context())

		held, err := tm.m.leases.acquire(ctx, ref, leaseTakeover, "destroy", nil)
		if err != nil {
			t.Fatalf("acquire: %v", err)
		}
		if held.Generation() != seeded.Generation+1 {
			t.Errorf("Generation after acquire = %d, want %d", held.Generation(), seeded.Generation+1)
		}
		stored, err := storedSandbox(t, tm, "sbx-1")
		if err != nil {
			t.Fatal(err)
		}
		if stored.Generation != seeded.Generation+1 {
			t.Errorf("stored generation after acquire = %d, want %d", stored.Generation, seeded.Generation+1)
		}

		inTxGeneration := int64(-1)
		if err = held.Release(ctx, func(_ *gorm.DB, row *sandboxRow) error {
			inTxGeneration = row.Generation
			return nil
		}); err != nil {
			t.Fatalf("Release: %v", err)
		}
		if inTxGeneration != seeded.Generation+1 {
			t.Errorf("Release's inTx saw generation %d, want %d", inTxGeneration, seeded.Generation+1)
		}
		stored, err = storedSandbox(t, tm, "sbx-1")
		if err != nil {
			t.Fatal(err)
		}
		if stored.Generation != seeded.Generation+2 {
			t.Errorf("stored generation after Release = %d, want %d", stored.Generation, seeded.Generation+2)
		}
		if held.Generation() != seeded.Generation+1 {
			t.Errorf("Generation after Release = %d, want %d, the value acquire reached", held.Generation(), seeded.Generation+1)
		}
		again := false
		if err = held.Release(ctx, func(*gorm.DB, *sandboxRow) error { again = true; return nil }); !errors.Is(err, sandbox.ErrSandboxBusy) {
			t.Errorf("a second Release of the same lease = %v, want ErrSandboxBusy", err)
		}
		if again {
			t.Error("a second Release ran inTx")
		}
		if held.Context().Err() == nil {
			t.Error("Release did not cancel the lease context")
		}

		// A lost lease cancels the context without touching the row.
		held2, err := tm.m.leases.acquire(ctx, ref, leaseExclusive, "again", nil)
		if err != nil {
			t.Fatal(err)
		}
		if held2.Context().Err() != nil {
			t.Fatal("a fresh lease context is already canceled")
		}
		tm.leaser.leases()[1].lose()
		if held2.Context().Err() == nil {
			t.Error("lose did not cancel the lease context")
		}
		if got := len(tm.leaser.leases()); got != 2 {
			t.Errorf("leases handed out = %d, want 2", got)
		}
	})
}

// TestFakeLeaserReleaseChecksHolderAndGeneration checks that releasing a lease
// that was taken over, by generation or by holder, answers ErrSandboxBusy
// without running inTx, and that a release whose inTx deleted the row succeeds.
func TestFakeLeaserReleaseChecksHolderAndGeneration(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm := newTestManager(t, e)
		seedSandbox(t, tm, "sbx-1")
		ref := sandboxRef{TenantID: string(tablesTestTenant), ID: "sbx-1"}
		ctx := tenant.CrossTenant(t.Context())

		held, err := tm.m.leases.acquire(ctx, ref, leaseExclusive, "op", nil)
		if err != nil {
			t.Fatalf("acquire: %v", err)
		}
		// Another party took the lease over: the generation moved on.
		if err = tm.m.db.Table(sandboxesTable).
			Where("tenant_id = ? AND id = ?", ref.TenantID, ref.ID).
			Update("generation", held.Generation()+5).Error; err != nil {
			t.Fatal(err)
		}
		ran := false
		err = held.Release(ctx, func(*gorm.DB, *sandboxRow) error { ran = true; return nil })
		if !errors.Is(err, sandbox.ErrSandboxBusy) {
			t.Errorf("Release of a lost lease = %v, want ErrSandboxBusy", err)
		}
		if ran {
			t.Error("Release ran inTx for a lease it no longer holds")
		}

		// Another holder took the lease while the generation stayed.
		seedSandbox(t, tm, "sbx-3")
		ref3 := sandboxRef{TenantID: string(tablesTestTenant), ID: "sbx-3"}
		held3, err := tm.m.leases.acquire(ctx, ref3, leaseExclusive, "op", nil)
		if err != nil {
			t.Fatalf("acquire: %v", err)
		}
		if err = tm.m.db.Table(sandboxesTable).
			Where("tenant_id = ? AND id = ?", ref3.TenantID, ref3.ID).
			Update("lease_holder", "another-holder").Error; err != nil {
			t.Fatal(err)
		}
		ran = false
		err = held3.Release(ctx, func(*gorm.DB, *sandboxRow) error { ran = true; return nil })
		if !errors.Is(err, sandbox.ErrSandboxBusy) {
			t.Errorf("Release after only the holder changed = %v, want ErrSandboxBusy", err)
		}
		if ran {
			t.Error("Release ran inTx for a lease whose holder changed")
		}

		// inTx deleting the row skips the clearing and the generation bump.
		seedSandbox(t, tm, "sbx-2")
		ref2 := sandboxRef{TenantID: string(tablesTestTenant), ID: "sbx-2"}
		held2, err := tm.m.leases.acquire(ctx, ref2, leaseExclusive, "op", nil)
		if err != nil {
			t.Fatalf("acquire: %v", err)
		}
		err = held2.Release(ctx, func(tx *gorm.DB, _ *sandboxRow) error {
			return tx.Exec("DELETE FROM "+sandboxesTable+" WHERE tenant_id = ? AND id = ?", ref2.TenantID, ref2.ID).Error
		})
		if err != nil {
			t.Errorf("Release after inTx deleted the row = %v, want nil", err)
		}
		if _, err = storedSandbox(t, tm, "sbx-2"); !errors.Is(err, gorm.ErrRecordNotFound) {
			t.Errorf("the row after a deleting Release: %v, want it gone", err)
		}
	})
}

// TestFakeLeaserRecordsReleaseContext checks that the recorded release context
// is the one the caller passed, deadline and values included, whether or not
// the release function is scripted.
func TestFakeLeaserRecordsReleaseContext(t *testing.T) {
	type ctxKey struct{}
	forEachEngine(t, func(t *testing.T, e engine) {
		deadline := time.Now().Add(coretest.Scale(time.Hour))
		for name, scripted := range map[string]bool{"default": false, "scripted": true} {
			t.Run(name, func(t *testing.T) {
				tm := newTestManager(t, e)
				seeded := seedSandbox(t, tm, "sbx-1")
				ref := sandboxRef{TenantID: string(tablesTestTenant), ID: "sbx-1"}
				ctx, cancel := context.WithDeadline(context.WithValue(tenant.CrossTenant(t.Context()), ctxKey{}, "mark"), deadline)
				defer cancel()
				held, err := tm.m.leases.acquire(ctx, ref, leaseExclusive, "op", nil)
				if err != nil {
					t.Fatalf("acquire: %v", err)
				}
				if scripted {
					tm.leaser.releaseFn = func(ctx context.Context, h *fakeHeldLease, inTx func(*gorm.DB, *sandboxRow) error) error {
						return h.release(ctx, inTx)
					}
				}
				if err = held.Release(ctx, nil); err != nil {
					t.Fatalf("Release: %v", err)
				}
				calls := tm.leaser.releaseCalls.all()
				if len(calls) != 1 || calls[0].Ref != ref {
					t.Fatalf("Release calls = %+v, want one for %+v", calls, ref)
				}
				got, ok := calls[0].Ctx.Deadline()
				if !ok || !got.Equal(deadline) || calls[0].Ctx.Err() != nil || calls[0].Ctx.Value(ctxKey{}) != "mark" {
					t.Errorf("the recorded context has deadline %v (set %v), Err %v, value %v; want the one passed in",
						got, deadline, calls[0].Ctx.Err(), calls[0].Ctx.Value(ctxKey{}))
				}
				stored, err := storedSandbox(t, tm, "sbx-1")
				if err != nil {
					t.Fatal(err)
				}
				if stored.Generation != seeded.Generation+2 {
					t.Errorf("stored generation = %d, want %d: the hand-back did not complete", stored.Generation, seeded.Generation+2)
				}
			})
		}
	})
}

// TestFakeLeaserAcquireNotFound checks that acquiring a missing row or a
// tombstone answers ErrSandboxNotFound with no lease and no inTx run, while a
// takeover still takes a tombstone.
func TestFakeLeaserAcquireNotFound(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm := newTestManager(t, e)
		ctx := tenant.CrossTenant(t.Context())
		missing := sandboxRef{TenantID: string(tablesTestTenant), ID: "absent"}
		tombstone := sandboxRef{TenantID: string(tablesTestTenant), ID: "sbx-dead"}
		seeded := seedSandbox(t, tm, "sbx-dead")
		if err := tm.m.db.Table(sandboxesTable).
			Where("tenant_id = ? AND id = ?", tombstone.TenantID, tombstone.ID).
			Update("state", rowStateDestroyed).Error; err != nil {
			t.Fatal(err)
		}

		for name, ref := range map[string]sandboxRef{"missing row": missing, "tombstone": tombstone} {
			ran := false
			held, err := tm.m.leases.acquire(ctx, ref, leaseExclusive, "op",
				func(*gorm.DB, *sandboxRow) error { ran = true; return nil })
			if !errors.Is(err, sandbox.ErrSandboxNotFound) {
				t.Errorf("%s: acquire = %v, want ErrSandboxNotFound", name, err)
			}
			if held != nil {
				t.Errorf("%s: acquire returned a lease", name)
			}
			if ran {
				t.Errorf("%s: inTx ran", name)
			}
		}
		stored, err := storedSandbox(t, tm, "sbx-dead")
		if err != nil {
			t.Fatal(err)
		}
		if stored.Generation != seeded.Generation || stored.State != rowStateDestroyed {
			t.Errorf("the tombstone changed: generation %d state %q, want %d %q",
				stored.Generation, stored.State, seeded.Generation, rowStateDestroyed)
		}

		// Takeover still takes a tombstone.
		if _, err = tm.m.leases.acquire(ctx, tombstone, leaseTakeover, "destroy", nil); err != nil {
			t.Errorf("takeover of a tombstone = %v, want nil", err)
		}
	})
}

// TestFakeSeamsRecordAndScript checks that the fake slot keeper, destroyer,
// refresher and caller record their calls and answer as scripted, and that the
// fake caller runs Send and Recv concurrently.
func TestFakeSeamsRecordAndScript(t *testing.T) {
	ctx := t.Context()
	boom := errors.New("boom")

	t.Run("slots", func(t *testing.T) {
		var f fakeSlots
		if err := f.occupy(ctx, nil, "acme"); err != nil {
			t.Errorf("unscripted occupy = %v", err)
		}
		if err := f.vacate(nil, "acme"); err != nil {
			t.Errorf("unscripted vacate = %v", err)
		}
		f.occupyFn = func(context.Context, *gorm.DB, string) error { return sandbox.ErrQuotaExceeded }
		f.vacateFn = func(*gorm.DB, string) error { return boom }
		if err := f.occupy(ctx, nil, "globex"); !errors.Is(err, sandbox.ErrQuotaExceeded) {
			t.Errorf("scripted occupy = %v", err)
		}
		if err := f.vacate(nil, "globex"); !errors.Is(err, boom) {
			t.Errorf("scripted vacate = %v", err)
		}
		if got := f.occupyCalls.all(); len(got) != 2 || got[1].TenantID != "globex" {
			t.Errorf("occupy calls = %+v", got)
		}
		if got := f.vacateCalls.all(); len(got) != 2 {
			t.Errorf("vacate calls = %+v", got)
		}
	})

	t.Run("destroyer", func(t *testing.T) {
		var f fakeDestroyer
		ref := sandboxRef{TenantID: "acme", ID: "s"}
		if err := f.destroy(ctx, ref); err != nil {
			t.Errorf("unscripted destroy = %v", err)
		}
		f.destroyFn = func(context.Context, sandboxRef) error { return boom }
		if err := f.destroy(ctx, ref); !errors.Is(err, boom) {
			t.Errorf("scripted destroy = %v", err)
		}
		if got := f.destroyCalls.all(); len(got) != 2 || got[0] != ref {
			t.Errorf("destroy calls = %+v", got)
		}
	})

	t.Run("refresher", func(t *testing.T) {
		var f fakeRefresher
		sb := sandboxRow{ID: "s"}
		running := []commandRow{{ID: "c1"}}
		if rows, err := f.refresh(ctx, sb, running); rows != nil || err != nil {
			t.Errorf("unscripted refresh = %v, %v", rows, err)
		}
		f.refreshFn = func(_ context.Context, _ sandboxRow, in []commandRow) ([]commandRow, error) {
			return in, sandbox.ErrSupervisorUnavailable
		}
		rows, err := f.refresh(ctx, sb, running)
		if len(rows) != 1 || !errors.Is(err, sandbox.ErrSupervisorUnavailable) {
			t.Errorf("scripted refresh = %v, %v", rows, err)
		}
		got := f.refreshCalls.all()
		if len(got) != 2 || got[0].Sandbox.ID != "s" || len(got[1].Running) != 1 {
			t.Errorf("refresh calls = %+v", got)
		}
	})

	t.Run("caller", func(t *testing.T) {
		f := &fakeCaller{Reply: []frame{{Kind: 1, Payload: []byte("a")}, {Kind: 2}}}
		var received []frame
		sendDone := make(chan struct{})
		err := f.call(ctx, sandboxRow{ID: "s"}, supervisorCall{
			Sub:       "status",
			Streaming: true,
			Send: func(_ context.Context, w io.Writer) error {
				defer close(sendDone)
				_, err := io.WriteString(w, "request")
				return err
			},
			Recv: func(fr frame) error {
				received = append(received, fr)
				return nil
			},
		})
		if err != nil {
			t.Fatalf("call: %v", err)
		}
		select {
		case <-sendDone:
		default:
			t.Error("call returned before Send did")
		}
		if len(received) != 2 || received[0].Kind != 1 || string(received[0].Payload) != "a" || received[1].Kind != 2 {
			t.Errorf("Recv got %+v", received)
		}
		calls := f.callsMade()
		if len(calls) != 1 || calls[0].Call.Sub != "status" || !calls[0].Call.Streaming ||
			calls[0].Sandbox.ID != "s" || string(calls[0].Sent) != "request" {
			t.Errorf("recorded calls = %+v", calls)
		}

		// Send and Recv run at the same time: Recv returns only after Send has
		// started, and Send only after Recv has received a frame.
		started := make(chan struct{})
		got := make(chan struct{})
		var once sync.Once
		err = f.call(ctx, sandboxRow{}, supervisorCall{
			Send: func(context.Context, io.Writer) error {
				close(started)
				select {
				case <-got:
					return nil
				case <-time.After(coretest.Scale(10 * time.Second)):
					return errors.New("Recv never ran while Send was in progress")
				}
			},
			Recv: func(frame) error {
				select {
				case <-started:
				case <-time.After(coretest.Scale(10 * time.Second)):
					return errors.New("Send never started")
				}
				once.Do(func() { close(got) })
				return nil
			},
		})
		if err != nil {
			t.Errorf("concurrent call: %v", err)
		}

		// An error on either side comes back unchanged, Send's first.
		err = f.call(ctx, sandboxRow{}, supervisorCall{
			Send: func(context.Context, io.Writer) error { return boom },
			Recv: func(frame) error { return errors.New("recv") },
		})
		if err != boom { //nolint:errorlint // identity comparison: the fake must return the scripted error itself
			t.Errorf("both sides failed: %v, want Send's error unchanged", err)
		}
		recvBoom := errors.New("recv boom")
		err = f.call(ctx, sandboxRow{}, supervisorCall{
			Send: func(context.Context, io.Writer) error { return nil },
			Recv: func(frame) error { return recvBoom },
		})
		if err != recvBoom { //nolint:errorlint // identity comparison: the fake must return the scripted error itself
			t.Errorf("Recv failed: %v, want its error unchanged", err)
		}

		f.callFn = func(context.Context, sandboxRow, supervisorCall) error { return sandbox.ErrSandboxBusy }
		if err = f.call(ctx, sandboxRow{}, supervisorCall{}); !errors.Is(err, sandbox.ErrSandboxBusy) {
			t.Errorf("scripted call = %v", err)
		}
		if got := len(f.callsMade()); got != 5 {
			t.Errorf("calls recorded = %d, want 5", got)
		}
	})
}

// TestFakeCallerIgnoresSendErrorOfEndedAttempt checks that call does not return
// a Send error that wraps the ended attempt's context error, and returns a Send
// error that has nothing to do with that context unchanged.
func TestFakeCallerIgnoresSendErrorOfEndedAttempt(t *testing.T) {
	ctx := t.Context()
	waitThenFail := func(fail func(ctx context.Context) error) func(context.Context, io.Writer) error {
		return func(ctx context.Context, _ io.Writer) error {
			<-ctx.Done()
			return fail(ctx)
		}
	}

	t.Run("wrapped context error", func(t *testing.T) {
		f := &fakeCaller{Reply: []frame{{Kind: 2}}}
		received := 0
		err := f.call(ctx, sandboxRow{}, supervisorCall{
			Send: waitThenFail(func(ctx context.Context) error {
				return fmt.Errorf("waiting for the reply: %w", ctx.Err())
			}),
			Recv: func(frame) error { received++; return nil },
		})
		if err != nil {
			t.Errorf("call = %v, want nil: Recv succeeded and Send only reported the ended attempt", err)
		}
		if received != 1 {
			t.Errorf("Recv got %d frames, want 1", received)
		}
	})

	t.Run("Recv error stands", func(t *testing.T) {
		f := &fakeCaller{Reply: []frame{{Kind: 2}}}
		recvBoom := errors.New("recv boom")
		err := f.call(ctx, sandboxRow{}, supervisorCall{
			Send: waitThenFail(func(ctx context.Context) error {
				return fmt.Errorf("waiting for the reply: %w", ctx.Err())
			}),
			Recv: func(frame) error { return recvBoom },
		})
		if err != recvBoom { //nolint:errorlint // identity comparison: the fake must return the scripted error itself
			t.Errorf("call = %v, want Recv's error unchanged", err)
		}
	})

	t.Run("unrelated error", func(t *testing.T) {
		f := &fakeCaller{Reply: []frame{{Kind: 2}}}
		boom := errors.New("boom")
		err := f.call(ctx, sandboxRow{}, supervisorCall{
			Send: waitThenFail(func(context.Context) error { return boom }),
			Recv: func(frame) error { return nil },
		})
		if err != boom { //nolint:errorlint // identity comparison: the fake must return the scripted error itself
			t.Errorf("call = %v, want Send's error unchanged", err)
		}
	})
}

// TestNewTestManagerSwapsSeams checks that newTestManager installs the doubles
// for every seam and applies each option, and that withRealSeam keeps a seam's
// real implementation.
func TestNewTestManagerSwapsSeams(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm := newTestManager(t, e)
		if tm.m.leases != leaser(tm.leaser) || tm.m.slots != slotKeeper(tm.slots) ||
			tm.m.destroyer != destroyer(tm.destroyer) || tm.m.refresher != commandRefresher(tm.refresher) ||
			tm.m.caller != supervisorCaller(tm.caller) || tm.m.calls != callsServer(tm.calls) {
			t.Error("a seam was not replaced by its double")
		}
		if tm.m.runtime != sandbox.Runtime(tm.runtime) || tm.m.tunables != tunables(tm.tunables) {
			t.Error("the runtime or tunables are not the fakes")
		}
		if tm.manual == nil || tm.m.clock != clock.Clock(tm.manual) || !tm.m.clock.Now().Equal(testEpoch) {
			t.Error("the clock is not the manual clock at its epoch")
		}
		if tm.m.db == nil || tm.m.stmts == (statements{}) {
			t.Error("the manager has no database or statements")
		}
		if tm.leaser.db != tm.m.db {
			t.Error("the fake leaser does not use the manager's database")
		}

		cfg := config{AllowRoot: true, ReconcileInterval: time.Minute}
		custom := newFakeTunables()
		runtime := &fakeRuntime{}
		clk := clocktest.New(testEpoch.Add(time.Hour))
		catalog := &fakeCatalog{}
		reader, meter := readerFor(t)
		kept := newTestManager(t, e,
			withConfig(cfg), withTunables(custom), withRuntime(runtime), withClock(clk),
			withCatalog(catalog), withMeter(meter),
			withRealSeam("leaser", "caller", "calls"),
		)
		if kept.m.cfg.AllowRoot != cfg.AllowRoot || kept.m.cfg.ReconcileInterval != cfg.ReconcileInterval {
			t.Errorf("cfg = %+v, want %+v", kept.m.cfg, cfg)
		}
		if kept.m.tunables != tunables(custom) || kept.tunables != custom {
			t.Error("withTunables was not applied")
		}
		if kept.m.runtime != sandbox.Runtime(runtime) || kept.runtime != runtime {
			t.Error("withRuntime was not applied")
		}
		if kept.m.clock != clock.Clock(clk) || kept.manual != nil {
			t.Error("withClock was not applied")
		}
		if kept.m.catalog != tenant.Catalog(catalog) {
			t.Error("withCatalog was not applied")
		}
		kept.m.recordOperation(t.Context(), "Get", nil)
		if got := collected(t, reader, "sandbox.operations"); got.Name == "" {
			t.Error("withMeter was not applied")
		}
		if kept.leaser != nil || kept.caller != nil || kept.calls != nil {
			t.Error("a kept seam still has a double")
		}
		if _, isFake := kept.m.leases.(*fakeLeaser); isFake {
			t.Error("withRealSeam(leaser) left the fake in place")
		}
		if _, isFake := kept.m.caller.(*fakeCaller); isFake {
			t.Error("withRealSeam(caller) left the fake in place")
		}
		if want := newLeaser(kept.m); !sameKind(kept.m.leases, want) {
			t.Errorf("the kept leaser is %T, want what newLeaser builds (%T)", kept.m.leases, want)
		}
		if want := newSupervisorCaller(kept.m); !sameKind(kept.m.caller, want) {
			t.Errorf("the kept caller is %T, want what newSupervisorCaller builds (%T)", kept.m.caller, want)
		}
		if want := newCallsServer(kept.m); !sameKind(kept.m.calls, want) {
			t.Errorf("the kept calls server is %T, want what newCallsServer builds (%T)", kept.m.calls, want)
		}
		if kept.slots == nil || kept.m.slots != slotKeeper(kept.slots) {
			t.Error("a seam that was not kept lost its double")
		}
	})
}

// sameKind reports whether two values have the same dynamic type.
func sameKind(a, b any) bool { return reflect.TypeOf(a) == reflect.TypeOf(b) }
