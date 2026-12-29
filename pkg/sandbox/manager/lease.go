package manager

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/vislake/speed/pkg/clock"
	"github.com/vislake/speed/pkg/sandbox"
	"github.com/vislake/speed/pkg/tenant"
)

// errLeaseMismatch is what a transaction inside Release returns when the locked
// read shows the lease is no longer this holder's.
var errLeaseMismatch = errors.New("sandbox.manager: lease no longer held")

// liveIdempotencyPredicate must stay the literal predicate of the migrations'
// unique index on the idempotency key: SQLite takes the conflict target only
// when its predicate is the index's own.
const liveIdempotencyPredicate = "state <> '" + rowStateDestroyed + "'"

// dbLeaser is the leaser over the sandboxes table. Every statement names
// tenant_id and runs under tenant.CrossTenant, so it behaves the same for a
// caller's tenant and for reconciliation. Whether a lease is held is decided
// with the database clock; the manager's clock only paces renewals.
type dbLeaser struct{ m *manager }

func newLeaser(m *manager) leaser { return dbLeaser{m: m} }

// session returns a handle bound to ctx that is not narrowed by the tenant
// filter.
func (l dbLeaser) session(ctx context.Context) *gorm.DB {
	return l.m.db.WithContext(tenant.CrossTenant(ctx))
}

// readRow reads one sandbox row, locking it where the dialect does. A missing
// row answers sandbox.ErrSandboxNotFound.
func (l dbLeaser) readRow(tx *gorm.DB, ref sandboxRef) (sandboxRow, error) {
	var row sandboxRow
	result := tx.Raw(`SELECT * FROM `+sandboxesTable+` WHERE tenant_id = ? AND id = ?`+l.m.stmts.Lock,
		ref.TenantID, ref.ID).Scan(&row)
	if result.Error != nil {
		return sandboxRow{}, fmt.Errorf("sandbox %s: reading the row: %w", ref.ID, result.Error)
	}
	if result.RowsAffected == 0 {
		return sandboxRow{}, sandbox.ErrSandboxNotFound
	}
	return row, nil
}

// databaseNow reads the database clock in epoch milliseconds.
func (l dbLeaser) databaseNow(tx *gorm.DB) (int64, error) {
	var now int64
	if err := tx.Raw(`SELECT ` + l.m.stmts.Now).Scan(&now).Error; err != nil {
		return 0, fmt.Errorf("sandbox.manager: reading the database clock: %w", err)
	}
	return now, nil
}

func (l dbLeaser) acquire(ctx context.Context, ref sandboxRef, mode leaseMode, op string,
	inTx func(tx *gorm.DB, row *sandboxRow) error,
) (heldLease, error) {
	duration := l.m.tunables.leaseDuration(ctx)
	holder := uuid.NewString()
	row := new(sandboxRow)
	var generation int64
	err := l.session(ctx).Transaction(func(tx *gorm.DB) error {
		read, err := l.readRow(tx, ref)
		if err != nil {
			return err
		}
		if mode == leaseExclusive {
			if read.State == rowStateDestroyed {
				return sandbox.ErrSandboxNotFound
			}
			now, nowErr := l.databaseNow(tx)
			if nowErr != nil {
				return nowErr
			}
			if read.LeaseUntil > now {
				return sandbox.ErrSandboxBusy
			}
		}
		if err = tx.Exec(`UPDATE `+sandboxesTable+` SET lease_holder = ?, lease_until = `+l.m.stmts.Now+
			` + ?, generation = generation + 1 WHERE tenant_id = ? AND id = ?`,
			holder, duration.Milliseconds(), ref.TenantID, ref.ID).Error; err != nil {
			return fmt.Errorf("sandbox %s: writing the lease: %w", ref.ID, err)
		}
		*row = read
		generation = read.Generation + 1
		if inTx != nil {
			return inTx(tx, row)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return l.begin(ctx, ref, op, holder, generation, row, duration), nil
}

func (l dbLeaser) insertHeld(ctx context.Context, row *sandboxRow, labels []labelRow, op string,
	inTx func(tx *gorm.DB) error,
) (heldLease, error) {
	duration := l.m.tunables.leaseDuration(ctx)
	holder := uuid.NewString()
	err := l.session(ctx).Transaction(func(tx *gorm.DB) error {
		now, err := l.databaseNow(tx)
		if err != nil {
			return err
		}
		row.State = rowStateRunning
		row.LeaseHolder = holder
		row.LeaseUntil = now + duration.Milliseconds()
		row.Generation = 1
		insert := tx
		if row.IdempotencyKey != nil {
			insert = tx.Clauses(clause.OnConflict{
				Columns:     []clause.Column{{Name: "tenant_id"}, {Name: "idempotency_key"}},
				TargetWhere: clause.Where{Exprs: []clause.Expression{clause.Expr{SQL: liveIdempotencyPredicate}}},
				DoNothing:   true,
			})
		}
		result := insert.Create(row)
		if result.Error != nil {
			return fmt.Errorf("sandbox %s: inserting the row: %w", row.ID, result.Error)
		}
		if result.RowsAffected == 0 {
			return errIdempotencyTaken
		}
		if len(labels) > 0 {
			if err = tx.Create(&labels).Error; err != nil {
				return fmt.Errorf("sandbox %s: inserting the labels: %w", row.ID, err)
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
	ref := sandboxRef{TenantID: string(row.TenantID), ID: row.ID}
	return l.begin(ctx, ref, op, holder, 1, row, duration), nil
}

// begin builds the held lease of a committed acquisition and starts renewing it.
func (l dbLeaser) begin(ctx context.Context, ref sandboxRef, op, holder string, generation int64,
	row *sandboxRow, duration time.Duration,
) *heldDBLease {
	h := &heldDBLease{
		m:          l.m,
		leaser:     l,
		ref:        ref,
		op:         op,
		holder:     holder,
		generation: generation,
		row:        row,
		duration:   duration,
		stop:       make(chan struct{}),
		done:       make(chan struct{}),
	}
	h.ctx, h.cancel = context.WithCancel(ctx)
	interval := duration / 4
	if interval <= 0 {
		interval = time.Millisecond
	}
	ticker := l.m.clock.NewTicker(interval)
	go h.renewLoop(context.WithoutCancel(ctx), ticker, l.m.clock.Now())
	return h
}

// heldDBLease is a lease held in the database and renewed until Release or
// until it is lost. Every path that obtained one must call Release exactly
// once; renewal runs until then, whether or not the caller's ctx has ended, so
// revoking and cleaning up still happen under the lease.
type heldDBLease struct {
	m          *manager
	leaser     dbLeaser
	ref        sandboxRef
	op         string
	holder     string
	generation int64
	row        *sandboxRow
	duration   time.Duration

	ctx    context.Context
	cancel context.CancelFunc

	stopOnce sync.Once
	stop     chan struct{}
	done     chan struct{}
	lostOnce sync.Once
}

var _ heldLease = (*heldDBLease)(nil)

func (h *heldDBLease) Context() context.Context { return h.ctx }

func (h *heldDBLease) Generation() int64 { return h.generation }

func (h *heldDBLease) Row() sandboxRow { return *h.row }

// lose cancels Context and logs once that the lease is gone.
func (h *heldDBLease) lose() {
	h.lostOnce.Do(func() {
		h.warnLost()
		h.cancel()
	})
}

func (h *heldDBLease) warnLost() {
	h.m.logger.Warn("sandbox lease lost", "sandbox_id", h.ref.ID, "operation", h.op)
}

// renewLoop pushes lease_until back on every tick. A renewal that matches no
// row means the lease is lost; a database error is retried on the next tick
// until a whole lease duration has passed since the last success.
func (h *heldDBLease) renewLoop(parent context.Context, ticker clock.Ticker, lastOK time.Time) {
	defer close(h.done)
	defer ticker.Stop()
	for {
		select {
		case <-h.stop:
			return
		case <-ticker.C():
		}
		lost, err := h.renew(parent)
		switch {
		case lost:
			h.lose()
			return
		case err == nil:
			lastOK = h.m.clock.Now()
		case h.m.clock.Now().Sub(lastOK) >= h.duration:
			h.lose()
			return
		}
	}
}

// renew extends the lease once; lost is true when no row still carries this
// holder and generation.
func (h *heldDBLease) renew(parent context.Context) (lost bool, err error) {
	ctx, cancel := h.m.cleanupContext(parent)
	defer cancel()
	result := h.leaser.session(ctx).Exec(`UPDATE `+sandboxesTable+` SET lease_until = `+h.m.stmts.Now+
		` + ? WHERE tenant_id = ? AND id = ? AND lease_holder = ? AND generation = ?`,
		h.duration.Milliseconds(), h.ref.TenantID, h.ref.ID, h.holder, h.generation)
	if result.Error != nil {
		return false, result.Error
	}
	return result.RowsAffected == 0, nil
}

func (h *heldDBLease) Release(ctx context.Context, inTx func(tx *gorm.DB, row *sandboxRow) error) error {
	defer h.cancel()
	cleanup, cancel := h.m.cleanupContext(ctx)
	defer cancel()
	h.stopOnce.Do(func() { close(h.stop) })
	<-h.done

	err := h.leaser.session(cleanup).Transaction(func(tx *gorm.DB) error {
		row, err := h.leaser.readRow(tx, h.ref)
		if errors.Is(err, sandbox.ErrSandboxNotFound) {
			return errLeaseMismatch
		}
		if err != nil {
			return err
		}
		if row.LeaseHolder != h.holder || row.Generation != h.generation {
			return errLeaseMismatch
		}
		if inTx != nil {
			if err = inTx(tx, &row); err != nil {
				return err
			}
		}
		var remaining int64
		if err = tx.Table(sandboxesTable).Where("tenant_id = ? AND id = ?", h.ref.TenantID, h.ref.ID).
			Count(&remaining).Error; err != nil {
			return fmt.Errorf("sandbox %s: checking the row: %w", h.ref.ID, err)
		}
		if remaining == 0 {
			return nil
		}
		if err = tx.Exec(`UPDATE `+sandboxesTable+` SET lease_holder = '', lease_until = 0, `+
			`generation = generation + 1 WHERE tenant_id = ? AND id = ?`,
			h.ref.TenantID, h.ref.ID).Error; err != nil {
			return fmt.Errorf("sandbox %s: clearing the lease: %w", h.ref.ID, err)
		}
		return nil
	})
	if errors.Is(err, errLeaseMismatch) {
		h.warnLost()
		return sandbox.ErrSandboxBusy
	}
	return err
}
