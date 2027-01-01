package manager

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"golang.org/x/sync/errgroup"

	"github.com/vislake/speed/pkg/sandbox"
	"github.com/vislake/speed/pkg/tenant"
)

// reconcileConcurrency bounds how many dispositions of one round run at once,
// so a deployment with many sandboxes does not flood the daemon and the
// database.
const reconcileConcurrency = 16

// The step names double as the sandbox.reconcile.actions values and as the
// operation field of a failed disposition.
const (
	reconcileStepSuspendLost         = "suspend-lost"
	reconcileStepRelease             = "release"
	reconcileStepCommandsLost        = "commands-lost"
	reconcileStepDestroyTenantDelete = "destroy-tenant-deleted"
	reconcileStepRemoveTombstone     = "remove-tombstone"
	reconcileStepRemoveOrphan        = "remove-orphan"
	reconcileStepEnsurePublished     = "ensure-published"
	reconcileStepServeCalls          = "serve-calls"

	reconcileActionAttribute = "action"
)

const (
	reconcileFailureMessage = "sandbox.manager: a reconciliation action failed"
	reconcileOrphanMessage  = "sandbox.manager: removed a compute instance that has no row"
	reconcileRoundMessage   = "sandbox.manager: a reconciliation round finished"
)

// errReconcileRowChanged is what a disposition answers when the row no longer
// matches what the round read. The next round looks again.
var errReconcileRowChanged = errors.New("sandbox.manager: the row changed since the round read it")

// reconcileState is what reconciliation keeps between rounds. Its zero value
// is ready to use and it is safe for concurrent use.
type reconcileState struct {
	mu sync.Mutex
	// counts is what the latest successful read found; counted tells whether
	// any read has succeeded yet.
	counts  reconcileCounts
	counted bool
	// tombstoneFailures counts, per tombstone, the rounds in a row that failed
	// to remove its compute instance.
	tombstoneFailures map[sandboxRef]int
}

// reconcileCounts is how many rows of each kind one read found.
type reconcileCounts struct {
	Running, Suspended, Destroying int64
}

func (s *reconcileState) setCounts(c reconcileCounts) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.counts, s.counted = c, true
}

// latestCounts returns the counts of the latest successful read; ok is false
// before the first one.
func (s *reconcileState) latestCounts() (counts reconcileCounts, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.counts, s.counted
}

// addTombstoneFailure counts one more failed removal of ref and returns the
// number of failures in a row.
func (s *reconcileState) addTombstoneFailure(ref sandboxRef) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.tombstoneFailures == nil {
		s.tombstoneFailures = make(map[sandboxRef]int)
	}
	s.tombstoneFailures[ref]++
	return s.tombstoneFailures[ref]
}

func (s *reconcileState) clearTombstoneFailure(ref sandboxRef) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.tombstoneFailures, ref)
}

// keepTombstoneFailures drops the counts of every tombstone not in seen.
func (s *reconcileState) keepTombstoneFailures(seen map[sandboxRef]bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for ref := range s.tombstoneFailures {
		if !seen[ref] {
			delete(s.tombstoneFailures, ref)
		}
	}
}

// reconcileRow is the part of a sandbox row one round reads: nothing that is
// sealed on write.
type reconcileRow struct {
	TenantID   string  `gorm:"column:tenant_id"`
	ID         string  `gorm:"column:id"`
	State      string  `gorm:"column:state"`
	Generation int64   `gorm:"column:generation"`
	Published  *string `gorm:"column:published"`
	// ResumePending is true while a resume has not completed: it took the lease
	// and never handed it back with the resumed event staged.
	ResumePending bool `gorm:"column:resume_pending"`
	// Held is true when the database clock has not yet reached lease_until.
	Held bool `gorm:"column:held"`
	// Calls is whether the sandbox takes outbound calls. CallsExpired is true
	// when it does, it runs, and no replica's calls mark is still valid on the
	// database clock.
	Calls        bool `gorm:"column:calls"`
	CallsExpired bool `gorm:"column:calls_expired"`
}

func (r reconcileRow) ref() sandboxRef { return sandboxRef{TenantID: r.TenantID, ID: r.ID} }

// sandbox returns the row as the seams that accept a row without its sealed
// columns expect it.
func (r reconcileRow) sandbox() sandboxRow {
	return sandboxRow{
		TenantID:      tenant.ID(r.TenantID),
		ID:            r.ID,
		State:         r.State,
		Generation:    r.Generation,
		Published:     r.Published,
		ResumePending: r.ResumePending,
	}
}

// reconcileDisposition is what one round does to one sandbox.
type reconcileDisposition int

const (
	reconcileNothing reconcileDisposition = iota
	reconcileSuspendLost
	reconcileRelease
	reconcileCommandsLost
	reconcileDestroyTenantDeleted
	reconcileRemoveTombstone
	reconcileRunning
)

// reconcileStepOf names the disposition for the action counter and for the
// operation field of a failure.
func reconcileStepOf(d reconcileDisposition) string {
	switch d {
	case reconcileSuspendLost:
		return reconcileStepSuspendLost
	case reconcileRelease:
		return reconcileStepRelease
	case reconcileCommandsLost:
		return reconcileStepCommandsLost
	case reconcileDestroyTenantDeleted:
		return reconcileStepDestroyTenantDelete
	case reconcileRemoveTombstone:
		return reconcileStepRemoveTombstone
	case reconcileRunning:
		return reconcileStepEnsurePublished
	default:
		return ""
	}
}

// reconcileFacts is everything classifyForReconcile looks at.
type reconcileFacts struct {
	State string
	// Held is true when someone holds the lease.
	Held bool
	// InstanceRunning is true when the backend reports the compute instance
	// as running.
	InstanceRunning bool
	// HasRunningCommands is true when the row has commands in state running.
	HasRunningCommands bool
	// PublishedUnwritten is true when published is NULL.
	PublishedUnwritten bool
	// ResumePending is true when a resume took the lease and never handed it
	// back with the resumed event staged.
	ResumePending bool
	// TenantDeleted is true when the owning tenant has been deleted.
	TenantDeleted bool
}

// classifyForReconcile picks the one disposition a row gets this round. It
// touches neither the database nor the backend. A held row gets none; a
// tombstone always gets its removal; a live row of a deleted tenant is
// destroyed and gets no other step.
func classifyForReconcile(f reconcileFacts) reconcileDisposition {
	switch {
	case f.Held:
		return reconcileNothing
	case f.State == rowStateDestroyed:
		return reconcileRemoveTombstone
	case f.TenantDeleted:
		return reconcileDestroyTenantDeleted
	}
	switch f.State {
	case rowStateRunning:
		switch {
		case !f.InstanceRunning:
			return reconcileSuspendLost
		case f.HasRunningCommands || f.PublishedUnwritten || f.ResumePending:
			return reconcileRunning
		}
	case rowStateSuspended:
		switch {
		case f.InstanceRunning:
			return reconcileRelease
		case f.HasRunningCommands:
			return reconcileCommandsLost
		}
	}
	return reconcileNothing
}

// reconcileRound is one round's working state. The steps are methods of it so
// that each can count its actions and report its failures.
type reconcileRound struct {
	m *manager
	// actions is the total added to sandbox.reconcile.actions this round.
	actions atomic.Int64
	// sandboxes is how many rows the read returned.
	sandboxes int
}

// did counts n actions of one kind.
func (r *reconcileRound) did(ctx context.Context, action string, n int64) {
	if n <= 0 {
		return
	}
	r.actions.Add(n)
	r.m.inst.reconcileActions.Add(ctx, n, metric.WithAttributes(attribute.String(reconcileActionAttribute, action)))
}

// failed reports one failed disposition. A busy or missing sandbox and a row
// whose state changed, since the read or under a lease, are left for the next
// round without a line; a cancelled round context means the module is stopping
// and logs at Debug, while a passed deadline is still a warning.
func (r *reconcileRound) failed(ctx context.Context, sandboxID, operation string, err error) {
	if errors.Is(err, sandbox.ErrSandboxBusy) || errors.Is(err, sandbox.ErrSandboxNotFound) ||
		errors.Is(err, sandbox.ErrStateConflict) || errors.Is(err, errReconcileRowChanged) {
		return
	}
	level := slog.LevelWarn
	if errors.Is(ctx.Err(), context.Canceled) {
		level = slog.LevelDebug
	}
	r.m.logger.Log(ctx, level, reconcileFailureMessage,
		slog.String("sandbox_id", sandboxID),
		slog.String("operation", operation),
		slog.String("cause", err.Error()))
}

// reconcileOnce runs one reconciliation round. It returns an error only when
// the round could not be carried through: the rows could not be read, the
// backend could not be observed, or the slot counts could not be checked.
func (m *manager) reconcileOnce(ctx context.Context) error {
	start := m.clock.Now()
	ctx = tenant.CrossTenant(ctx)
	r := &reconcileRound{m: m}
	err := r.run(ctx)
	elapsed := m.clock.Now().Sub(start)
	m.inst.reconcileDuration.Record(ctx, elapsed.Seconds())
	m.logger.DebugContext(ctx, reconcileRoundMessage,
		slog.Int64("duration_ms", elapsed.Milliseconds()),
		slog.Int("sandboxes", r.sandboxes),
		slog.Int64("actions", r.actions.Load()))
	return err
}

func (r *reconcileRound) run(ctx context.Context) error {
	m := r.m
	rows, commands, err := r.readRows(ctx)
	if err != nil {
		return err
	}
	r.sandboxes = len(rows)
	m.recon.setCounts(countReconcileRows(rows))
	m.recon.keepTombstoneFailures(reconcileTombstoneRefs(rows))

	observed, err := r.observe(ctx)
	if err != nil {
		return err
	}

	deleted := r.deletedTenants(ctx, rows)
	var group errgroup.Group
	group.SetLimit(reconcileConcurrency)
	for _, row := range rows {
		cmds := commands[row.ref()]
		disposition := classifyForReconcile(reconcileFacts{
			State:              row.State,
			Held:               row.Held,
			InstanceRunning:    observed.running[row.ID],
			HasRunningCommands: len(cmds) > 0,
			PublishedUnwritten: row.Published == nil,
			ResumePending:      row.ResumePending,
			TenantDeleted:      deleted[row.TenantID],
		})
		if disposition == reconcileNothing {
			continue
		}
		group.Go(func() error {
			r.dispose(ctx, disposition, row, cmds)
			return nil
		})
	}
	known := make(map[string]bool, len(rows))
	for _, row := range rows {
		known[row.ID] = true
	}
	for _, id := range observed.ids {
		if known[id] {
			continue
		}
		group.Go(func() error {
			r.removeOrphan(ctx, id)
			return nil
		})
	}
	_ = group.Wait() // every task returns nil

	r.serveCalls(ctx, rows, observed)
	return r.correctSlots(ctx)
}

// dispose runs one row's disposition and reports its failure.
func (r *reconcileRound) dispose(ctx context.Context, d reconcileDisposition, row reconcileRow, cmds []commandRow) {
	var err error
	switch d {
	case reconcileSuspendLost:
		err = r.suspendLostInstance(ctx, row)
	case reconcileRelease:
		err = r.releaseSuspendedInstance(ctx, row)
	case reconcileCommandsLost:
		err = r.closeForcedSuspendCommands(ctx, row, cmds)
	case reconcileDestroyTenantDeleted:
		err = r.destroyDeletedTenantSandbox(ctx, row)
	case reconcileRemoveTombstone:
		err = r.removeTombstone(ctx, row)
	case reconcileRunning:
		err = r.refreshAndPublish(ctx, row, cmds)
	}
	if err != nil {
		r.failed(ctx, row.ID, reconcileStepOf(d), err)
	}
}

// readRows is step 1: every sandbox row, tombstones included, and the running
// commands, grouped by sandbox. It selects no sealed column.
func (r *reconcileRound) readRows(ctx context.Context) ([]reconcileRow, map[sandboxRef][]commandRow, error) {
	m := r.m
	session := m.db.WithContext(ctx)
	var rows []reconcileRow
	query := `SELECT tenant_id, id, state, generation, published, resume_pending, ` +
		`CASE WHEN lease_until > ` + m.stmts.Now + ` THEN 1 ELSE 0 END AS held, calls, ` +
		`CASE WHEN ` + m.stmts.callsMarkExpired() + ` THEN 1 ELSE 0 END AS calls_expired FROM ` + sandboxesTable +
		` ORDER BY tenant_id, id`
	if err := session.Raw(query).Scan(&rows).Error; err != nil {
		return nil, nil, fmt.Errorf("sandbox.manager: reading the sandbox rows: %w", err)
	}
	var running []commandRow
	err := session.Model(&commandRow{}).
		Select("tenant_id", "id", "sandbox_id", "idempotency_key", "timeout", "declared_timeout", "stdin", "tty",
			"state", "reason", "exit_code", "no_output", "oom_killed", "started_at", "finished_at", "attempted_at").
		Where("state = ?", rowCommandRunning).
		Order("tenant_id, sandbox_id, id").
		Find(&running).Error
	if err != nil {
		return nil, nil, fmt.Errorf("sandbox.manager: reading the running commands: %w", err)
	}
	commands := make(map[sandboxRef][]commandRow)
	for _, c := range running {
		ref := sandboxRef{TenantID: string(c.TenantID), ID: c.SandboxID}
		commands[ref] = append(commands[ref], c)
	}
	return rows, commands, nil
}

func countReconcileRows(rows []reconcileRow) reconcileCounts {
	var c reconcileCounts
	for _, row := range rows {
		switch row.State {
		case rowStateRunning:
			c.Running++
		case rowStateSuspended:
			c.Suspended++
		case rowStateDestroyed:
			c.Destroying++
		}
	}
	return c
}

func reconcileTombstoneRefs(rows []reconcileRow) map[sandboxRef]bool {
	refs := make(map[sandboxRef]bool)
	for _, row := range rows {
		if row.State == rowStateDestroyed {
			refs[row.ref()] = true
		}
	}
	return refs
}

// reconcileObserved is the backend's answer reduced to what the round uses.
type reconcileObserved struct {
	// ids lists every compute instance the backend reported, once each.
	ids []string
	// running holds the ones reported as running.
	running map[string]bool
}

// observe is step 2.
func (r *reconcileRound) observe(ctx context.Context) (reconcileObserved, error) {
	m := r.m
	start := m.clock.Now()
	list, err := m.runtime.Observe(ctx)
	m.recordRuntime(ctx, "observe", start, err)
	if err != nil {
		return reconcileObserved{}, fmt.Errorf("sandbox.manager: observing the compute instances: %w", runtimeErr(ctx, err))
	}
	out := reconcileObserved{running: make(map[string]bool, len(list))}
	seen := make(map[string]bool, len(list))
	for _, o := range list {
		if !seen[o.SandboxID] {
			seen[o.SandboxID] = true
			out.ids = append(out.ids, o.SandboxID)
		}
		if o.Running {
			out.running[o.SandboxID] = true
		}
	}
	return out, nil
}

// removeOrphan is step 9 for one compute instance the first read found no row
// for. It reads again by id across tenants and states, since a sandbox may
// have been created since, and removes the instance only when there is still
// no row. It takes no lease.
func (r *reconcileRound) removeOrphan(ctx context.Context, id string) {
	m := r.m
	var n int64
	if err := m.db.WithContext(ctx).Model(&sandboxRow{}).Where("id = ?", id).Count(&n).Error; err != nil {
		r.failed(ctx, id, reconcileStepRemoveOrphan, fmt.Errorf("rereading the row: %w", err))
		return
	}
	if n > 0 {
		return
	}
	start := m.clock.Now()
	err := m.runtime.Remove(ctx, id)
	m.recordRuntime(ctx, "remove", start, err)
	if err != nil {
		r.failed(ctx, id, reconcileStepRemoveOrphan, runtimeErr(ctx, err))
		return
	}
	m.logger.WarnContext(ctx, reconcileOrphanMessage, slog.String("sandbox_id", id))
	r.did(ctx, reconcileStepRemoveOrphan, 1)
}
