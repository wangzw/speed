package manager

import (
	"context"
	"errors"
	"io"
	"time"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/sandbox"
)

// tunables reads the runtime settings. The assembly implements it. Only
// tenantMaxSandboxes reads the tenant layer; the rest read the global layer,
// and every item takes its declared default when no settings module is
// assembled.
type tunables interface {
	// maxSandboxes, tenantMaxSandboxes, defaultLimits and commandTimeout fail
	// when the read fails or the value is out of its domain; the caller
	// rejects that create, resume or run with ErrRuntimeUnavailable.
	maxSandboxes(ctx context.Context) (int64, error)
	tenantMaxSandboxes(ctx context.Context, tenantID string) (int64, error)
	// defaultLimits fills only CPUMillis, MemoryBytes and PIDs.
	defaultLimits(ctx context.Context) (sandbox.Limits, error)
	commandTimeout(ctx context.Context) (time.Duration, error)

	// The remaining items take the declared default and log one Error line
	// when the read fails or the value is out of its domain; they return no
	// error.
	cancelGrace(ctx context.Context) time.Duration
	recordLimit(ctx context.Context) int64
	fileLimit(ctx context.Context) int64
	callLimit(ctx context.Context) int64
	callTimeout(ctx context.Context) time.Duration
	execTimeout(ctx context.Context) time.Duration
	startGrace(ctx context.Context) time.Duration
	leaseDuration(ctx context.Context) time.Duration
}

// callsServer is the background part that takes the requests a sandbox sends
// out. start does not block the caller; it does nothing when the sandbox does
// not declare Calls or another replica already holds the mark. stopAll ends
// every serve-calls, cancels the HandleCall calls in progress and clears each
// mark that is still its own. stopAll may be called when start never ran, and a
// start after stopAll does nothing.
type callsServer interface {
	start(tenant, sandboxID string)
	stopAll(ctx context.Context)
}

// config is the decoded and validated configuration.
type config struct {
	Images    sandbox.ImagePolicy
	AllowRoot bool
	// ReconcileInterval at or below zero turns reconciliation off.
	ReconcileInterval time.Duration
	// Supervisors maps GOARCH to the file content read at start.
	Supervisors map[string][]byte
	// SupervisorDigests maps GOARCH to the lower-case hexadecimal SHA-256 of
	// the content.
	SupervisorDigests map[string]string
}

// sandboxRef names one sandbox across tenants.
type sandboxRef struct{ TenantID, ID string }

type leaseMode int

const (
	// leaseExclusive answers ErrSandboxBusy when anyone holds the lease.
	leaseExclusive leaseMode = iota
	// leaseTakeover is Destroy's mode: it ignores a holder and puts its own
	// mark in place.
	leaseTakeover
)

// errIdempotencyTaken is what insertHeld returns when the insert meets the
// unique index on the idempotency key. Only the lease and lifecycle code use
// it; Create reads the existing row.
var errIdempotencyTaken = errors.New("sandbox.manager: idempotency key taken")

// Reconciliation calls the leaser, slotKeeper, destroyer and commandRefresher
// under tenant.CrossTenant, so an implementation names tenant_id in every
// statement and does not rely on the tenant filter.

// leaser takes and releases the lease on a sandbox row.
type leaser interface {
	// acquire locks the row, writes the lease, adds one to generation and runs
	// inTx in the same transaction. inTx receives the row as read before the
	// lease and generation were written; it writes any change itself through
	// tx, and the leaser does not write back to *row.
	//
	// Exclusive mode answers ErrSandboxBusy when someone holds the lease. A
	// missing row answers ErrSandboxNotFound, and in exclusive mode so does a
	// tombstone; takeover mode acquires a tombstone as usual. An error from
	// inTx is returned unchanged and rolls the transaction back.
	acquire(ctx context.Context, ref sandboxRef, mode leaseMode, op string,
		inTx func(tx *gorm.DB, row *sandboxRow) error) (heldLease, error)
	// insertHeld inserts a running sandbox row that already holds the lease,
	// with its label rows and generation 1, in one transaction that also runs
	// inTx (Create occupies a slot there); an error from inTx rolls it back.
	// When the insert meets the unique index on the idempotency key it returns
	// errIdempotencyTaken.
	insertHeld(ctx context.Context, row *sandboxRow, labels []labelRow, op string,
		inTx func(tx *gorm.DB) error) (heldLease, error)
}

// heldLease is a lease its holder renews until Release.
type heldLease interface {
	// Context derives from the ctx given to acquire and is canceled when the
	// lease is lost or handed back; backend calls run under it.
	Context() context.Context
	// Generation is the value after acquire added one.
	Generation() int64
	// Row is the same row inTx received, with every column decrypted. The
	// current generation is Generation, not the row's field.
	Row() sandboxRow
	// Release runs in a context detached from the caller's ctx and limited by
	// exec-timeout. In one transaction it first reads the row's lease_holder
	// and generation under a lock; only when both are the ones this lease
	// holds does it run inTx, clear the lease and add one to generation.
	// Whether the lease is lost is decided by that locked read, never by how
	// many rows an UPDATE changed: a different holder or generation answers
	// ErrSandboxBusy and logs a Warn naming the operation. When inTx deleted
	// the row, Release skips clearing the lease and adding one, logs nothing
	// and returns nil.
	Release(ctx context.Context, inTx func(tx *gorm.DB, row *sandboxRow) error) error
}

// slotKeeper counts the running sandboxes of the deployment and of each tenant.
type slotKeeper interface {
	// occupy takes one slot of the whole deployment and one of the tenant in
	// the caller's transaction, deployment first. The caller has locked the
	// sandbox row first; a scope's row is created on its first occupation.
	// At the limit it answers ErrCapacityExceeded or ErrQuotaExceeded; a limit
	// that cannot be read answers an error wrapping ErrRuntimeUnavailable. The
	// caller rolls the whole transaction back on any error.
	occupy(ctx context.Context, tx *gorm.DB, tenantID string) error
	vacate(tx *gorm.DB, tenantID string) error
}

// destroyer runs the steps of Destroy.
type destroyer interface {
	// destroy takes over the lease, marks the sandbox a tombstone, vacates the
	// slot if it was running, marks its running commands destroyed, calls
	// Runtime.Remove and, once that succeeds, deletes the row with its labels
	// and commands. A sandbox that does not exist, or that another destroy took
	// over, answers nil. A failed Remove answers an error wrapping
	// ErrRuntimeUnavailable and leaves the tombstone for reconciliation.
	destroy(ctx context.Context, ref sandboxRef) error
}

// commandRefresher asks the supervisor for command state and records it.
type commandRefresher interface {
	// refresh asks the supervisor in a running sandbox about the running
	// commands, within exec-timeout; works out from attempted_at and the
	// database clock whether each is past its grace (the larger of start-grace
	// and exec-timeout); records the finished and lost ones with conditional
	// UPDATEs; and returns the refreshed rows.
	//
	// A sandbox that is not running is returned as given without asking. When
	// the supervisor cannot be reached it returns the rows unchanged with an
	// error wrapping ErrRuntimeUnavailable, ErrSupervisorUnavailable or
	// ErrSandboxBusy, and the caller judges by the stored rows. Any caller may
	// pass sb and the rows without encrypted columns; an implementation that
	// needs the full row rereads it under the lease.
	refresh(ctx context.Context, sb sandboxRow, running []commandRow) ([]commandRow, error)
}

// frame is one frame of a supervisor response. Kind is the byte value of the
// wire protocol's frame kind; the executing code converts to and from the wire
// type, so this package does not import it.
type frame struct {
	Kind    byte
	Payload []byte
}

// supervisorCall is one call to the supervisor.
type supervisorCall struct {
	// Sub is the supervisor subcommand, such as "status".
	Sub string
	// CommandID is empty for status, read-file, write-file and remove-file.
	CommandID string
	// Streaming is true for output, input, read-file and write-file: no
	// exec-timeout applies, only ctx.
	Streaming bool
	// Serve marks a call that lasts as long as the connection: no end frame is
	// expected, so a reply stream that ends without one is a normal end, and no
	// runtime duration is recorded for it. The caller sets Streaming as well.
	Serve bool
	// FrameLimit, when positive, replaces the fixed limit on the payload of a
	// reply frame; the smaller limit on data and acknowledgement frames stays.
	FrameLimit int
	// Send writes the request frames, the end frame included. When Serve is set
	// it writes no end frame and expects none back: the reply stream reaching
	// its end, with Exec returning without an error, is a normal end. It runs
	// concurrently with Recv, and standard input stays open after it returns
	// until the response's end frame arrives. When Exec did not start, its
	// writes return an error. Every retry, whether for another architecture or
	// after placing the supervisor, calls Send again, so it reads the caller's
	// data only after the head frame is written. When called again it first
	// resends the bytes already read but not acknowledged; data that cannot be
	// replayed makes it answer an error wrapping ErrRuntimeUnavailable. ctx is
	// one per attempt, and call ends it before it waits for Send to return, so
	// any wait in Send other than a write must watch ctx too. An error from Send
	// is the call's error except in two cases: it is the error a write got
	// because the attempt had stopped reading, or the attempt's ctx has ended
	// and it wraps that ctx's error.
	Send func(ctx context.Context, w io.Writer) error
	// Recv is called once per response frame, the end frame included; an error
	// aborts the call.
	Recv func(f frame) error
}

// supervisorCaller makes one call to the supervisor in the compute instance.
type supervisorCaller interface {
	// call tries each architecture's supervisor path in turn. Every caller may
	// pass an sb without its encrypted columns. When all answer
	// ErrSupervisorUnavailable it takes the lease (ErrSandboxBusy when held),
	// rereads the complete row under the lease, places the supervisor with
	// Runtime.Ensure and tries once more; when that still fails it answers
	// ErrSupervisorUnavailable. Send and
	// Recv run concurrently and call returns after both have; an error from
	// Recv, or from Send other than the two cases supervisorCall.Send lists,
	// aborts the call and is returned unchanged. Exceeding exec-timeout,
	// an oversized or malformed response, a response without an end frame and
	// any other Exec error wrap ErrRuntimeUnavailable; an ended ctx wraps ctx's
	// error. When c.Serve is set no end frame is written or expected: a
	// response that reaches its end without one, with Exec returning without
	// an error, is a normal end and call returns nil.
	call(ctx context.Context, sb sandboxRow, c supervisorCall) error
}
