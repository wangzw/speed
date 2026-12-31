package delivery

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/clock"
	"github.com/vislake/speed/pkg/tenant"
)

const (
	// leaseRetryCeiling caps the pause between two attempts of a foreground
	// acquire; the pause is otherwise a quarter of the lease duration.
	leaseRetryCeiling = time.Second
	// leaseReleaseTimeout bounds the statement that clears a lease, which runs
	// even when the caller's context has ended.
	leaseReleaseTimeout = 10 * time.Second
)

// planLeaser is the leaser over the plan rows. Every statement is raw SQL run
// under tenant.CrossTenant and names tenant_id itself.
type planLeaser struct{ d *deliverer }

func newLeaser(d *deliverer) leaser { return planLeaser{d: d} }

func (l planLeaser) acquire(ctx context.Context, env Environment, fg bool) (heldLease, error) {
	tenantID, err := tenantOf(ctx)
	if err != nil {
		return nil, err
	}
	for {
		duration := l.d.tunables.leaseDuration(ctx)
		token := uuid.NewString()
		taken, takeErr := l.take(ctx, tenantID, env, token, duration)
		if takeErr != nil {
			return nil, takeErr
		}
		if taken {
			return l.begin(ctx, tenantID, env, token, duration), nil
		}
		if !fg {
			return nil, nil
		}
		if waitErr := l.pause(ctx, min(duration/4, leaseRetryCeiling)); waitErr != nil {
			return nil, fmt.Errorf("credential.delivery: waiting for the lease of %s:%s: %w", env.Kind, env.ID, waitErr)
		}
	}
}

// take replaces the lease of env's plan row with token when the lease it holds
// has expired or there is none, and reports whether it did. A missing plan row
// answers an error wrapping ErrNotFound.
func (l planLeaser) take(ctx context.Context, tenantID string, env Environment, token string, duration time.Duration) (bool, error) {
	now := l.d.stmts.Now
	taken := false
	err := l.d.db.WithContext(tenant.CrossTenant(ctx)).Transaction(func(tx *gorm.DB) error {
		// The UPDATE comes first so SQLite takes the write lock before any read.
		result := tx.Exec(`UPDATE `+plansTable+` SET lease_holder = ?, lease_until = `+now+` + ?`+
			` WHERE tenant_id = ? AND kind = ? AND id = ? AND (lease_until IS NULL OR lease_until <= `+now+`)`,
			token, duration.Milliseconds(), tenantID, env.Kind, env.ID)
		if result.Error != nil {
			return fmt.Errorf("credential.delivery: taking the lease of %s:%s: %w", env.Kind, env.ID, result.Error)
		}
		if result.RowsAffected > 0 {
			taken = true
			return nil
		}
		var rows int64
		if err := tx.Raw(`SELECT COUNT(*) FROM `+plansTable+` WHERE tenant_id = ? AND kind = ? AND id = ?`,
			tenantID, env.Kind, env.ID).Scan(&rows).Error; err != nil {
			return fmt.Errorf("credential.delivery: reading the plan row of %s:%s: %w", env.Kind, env.ID, err)
		}
		if rows == 0 {
			return fmt.Errorf("%w: %s:%s has no plan row", ErrNotFound, env.Kind, env.ID)
		}
		return nil
	})
	return taken, err
}

// pause waits d in real time, or until ctx ends, which it answers. The lease it
// waits for expires on the database clock, which deliverer.clock does not
// move, so the wait does not go through deliverer.clock.
func (planLeaser) pause(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// begin builds the lease a committed take produced and starts renewing it.
func (l planLeaser) begin(ctx context.Context, tenantID string, env Environment, token string, duration time.Duration) *planLease {
	h := &planLease{
		d:        l.d,
		tenantID: tenantID,
		env:      env,
		token:    token,
		duration: duration,
		stop:     make(chan struct{}),
		done:     make(chan struct{}),
	}
	h.ctx, h.cancel = context.WithCancel(ctx)
	interval := max(duration/4, time.Millisecond)
	go h.renewLoop(time.NewTicker(interval), interval)
	return h
}

// planLease is a lease held on one plan row. Its context is the acquiring
// context's child: it carries the tenant and ends with that context too.
type planLease struct {
	d        *deliverer
	tenantID string
	env      Environment
	token    string
	duration time.Duration

	ctx    context.Context
	cancel context.CancelFunc

	// ended is set once the lease is lost or released.
	ended       atomic.Bool
	stop        chan struct{}
	done        chan struct{}
	releaseOnce sync.Once
}

var _ heldLease = (*planLease)(nil)

func (h *planLease) leaseContext() context.Context { return h.ctx }

// renewLoop pushes lease_until back on every tick. A renewal that matches no
// row loses the lease at once; a failing statement loses it once failures have
// lasted half the lease duration since the last success. The ticks, lastOK and
// the statement's timeout run in real time: lease_until expires on the
// database clock, which deliverer.clock does not move.
func (h *planLease) renewLoop(ticker *time.Ticker, interval time.Duration) {
	defer close(h.done)
	defer ticker.Stop()
	lastOK := time.Now()
	for {
		select {
		case <-h.stop:
			return
		case <-h.ctx.Done():
			return
		case <-ticker.C:
		}
		held, err := h.renew(interval)
		switch {
		case err == nil && held:
			lastOK = time.Now()
		case err == nil:
			h.lose("the plan row no longer carries the lease token")
			return
		case time.Since(lastOK) >= h.duration/2:
			h.lose("renewing failed for half the lease duration: " + err.Error())
			return
		}
	}
}

// renew extends the lease once and reports whether the row still carries the
// token.
func (h *planLease) renew(timeout time.Duration) (bool, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(h.ctx), timeout)
	defer cancel()
	result := h.d.db.WithContext(tenant.CrossTenant(ctx)).Exec(`UPDATE `+plansTable+
		` SET lease_until = `+h.d.stmts.Now+` + ? WHERE tenant_id = ? AND kind = ? AND id = ? AND lease_holder = ?`,
		h.duration.Milliseconds(), h.tenantID, h.env.Kind, h.env.ID, h.token)
	if result.Error != nil {
		return false, result.Error
	}
	return result.RowsAffected > 0, nil
}

// lose marks the lease lost and ends its context; only the first loss of a
// lease that was not released is logged.
func (h *planLease) lose(cause string) {
	if h.ended.CompareAndSwap(false, true) {
		h.d.logger.WarnContext(h.ctx, "credential.delivery: the environment lease was lost",
			slog.String("kind", h.env.Kind),
			slog.String("environment_id", h.env.ID),
			slog.String("cause", cause))
	}
	h.cancel()
}

func (h *planLease) check(tx *gorm.DB) error {
	if h.ended.Load() {
		return errLeaseLost
	}
	var holders []string
	if err := tx.WithContext(tenant.CrossTenant(tx.Statement.Context)).Raw(`SELECT lease_holder FROM `+plansTable+
		` WHERE tenant_id = ? AND kind = ? AND id = ?`+h.d.stmts.Lock,
		h.tenantID, h.env.Kind, h.env.ID).Scan(&holders).Error; err != nil {
		return fmt.Errorf("credential.delivery: checking the lease of %s:%s: %w", h.env.Kind, h.env.ID, err)
	}
	if len(holders) == 0 || holders[0] != h.token {
		h.lose("the plan row no longer carries the lease token")
		return errLeaseLost
	}
	return nil
}

func (h *planLease) release(ctx context.Context) error {
	var err error
	h.releaseOnce.Do(func() {
		h.ended.Store(true)
		close(h.stop)
		<-h.done
		h.cancel()
		cleanup, cancel := clock.WithTimeout(context.WithoutCancel(ctx), h.d.clock, leaseReleaseTimeout)
		defer cancel()
		if dbErr := h.d.db.WithContext(tenant.CrossTenant(cleanup)).Exec(`UPDATE `+plansTable+
			` SET lease_holder = '', lease_until = NULL WHERE tenant_id = ? AND kind = ? AND id = ? AND lease_holder = ?`,
			h.tenantID, h.env.Kind, h.env.ID, h.token).Error; dbErr != nil {
			err = fmt.Errorf("credential.delivery: releasing the lease of %s:%s: %w", h.env.Kind, h.env.ID, dbErr)
		}
	})
	return err
}
