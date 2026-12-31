package delivery

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/tenant"
)

// convergeEngine is the converger over the plan and delivery tables.
type convergeEngine struct {
	d *deliverer
	// forget is called when the carrier reports the environment gone.
	forget func(ctx context.Context, env Environment) error
	// pending is what the last convergence round counted.
	pending pendingTally
}

// tally returns what the last convergence round counted.
func (e *convergeEngine) tally() *pendingTally { return &e.pending }

func newConverger(d *deliverer) converger {
	return &convergeEngine{
		d:      d,
		forget: func(ctx context.Context, env Environment) error { return d.Forget(ctx, env) },
	}
}

// convergence is what one convergence carries from step to step once the
// lease is held.
type convergence struct {
	env      Environment
	tenantID string
	carrier  Carrier
	info     CarrierInfo
	fetched  prefetched
	lease    heldLease

	// row, plan and dirs are read under the lock of step 1; dirsChanged is set
	// when dirs differs from what the row holds.
	row         planRow
	plan        Plan
	dirs        []dirRecord
	dirsChanged bool

	// at is the instant step 2 recorded, and snapshot what Snapshot answered
	// right after it.
	at       time.Time
	snapshot credential.Snapshot
	desired  []desiredRow

	// configDigest is this replica's configuration digest, which step 6
	// records.
	configDigest string
}

// prefetched is what was gathered before the lease was taken.
type prefetched struct {
	// refs maps the alias of each directory whose location was obtained to
	// that location.
	refs map[string]credential.DirRef
	// unavailable holds the aliases whose directory Directory answered
	// credential.ErrUnavailable for.
	unavailable map[string]bool
	// incomplete is true when Directory answered any other error.
	incomplete bool
}

func (e *convergeEngine) converge(ctx context.Context, env Environment, fg bool) error {
	d := e.d
	tenantID, err := tenantOf(ctx)
	if err != nil {
		return err
	}
	row, _, found, err := d.readPlan(d.db.WithContext(tenant.CrossTenant(ctx)), tenantID, env)
	if err != nil {
		return err
	}
	if !found || row.Withdrawn {
		return nil
	}
	snapshot, err := e.snapshot(ctx, env)
	if err != nil {
		return err
	}
	digest, err := d.configDigest(ctx)
	if err != nil {
		return err
	}
	if !needsConvergence(row, snapshot.Sequence, d.clock.Now(), digest) {
		return nil
	}

	carrier, ok := d.carriers.carrier(env.Kind)
	if !ok {
		return fmt.Errorf("%w: no carrier of kind %q is registered", ErrUnsupported, env.Kind)
	}
	info, err := carrier.Stat(ctx, env.ID)
	switch {
	case errors.Is(err, ErrGone):
		return e.gone(ctx, env)
	case err != nil:
		return fmt.Errorf("credential.delivery: asking the carrier about %s:%s: %w", env.Kind, env.ID, err)
	case !info.Running:
		return nil
	}

	dirs, err := decodeDirs(env.Kind+":"+env.ID, row.Dirs)
	if err != nil {
		return fmt.Errorf("credential.delivery: %w", err)
	}
	// Refresh and Directory may renew, which must not happen inside the lease.
	fetched := e.prefetch(ctx, env, dirs, row.Rewrite)

	lease, err := d.leases.acquire(ctx, env, fg)
	if err != nil {
		return err
	}
	if lease == nil {
		return nil
	}
	c := &convergence{
		env: env, tenantID: tenantID, carrier: carrier, info: info, fetched: fetched, lease: lease,
		configDigest: digest,
	}
	err = func() (runErr error) {
		defer func() {
			if releaseErr := lease.release(ctx); releaseErr != nil && runErr == nil {
				runErr = releaseErr
			}
		}()
		return e.run(ctx, c)
	}()
	switch {
	case errors.Is(err, ErrGone):
		return e.gone(ctx, env)
	case err != nil:
		return fmt.Errorf("credential.delivery: converging %s:%s: %w", env.Kind, env.ID, err)
	}
	return nil
}

// gone forgets env, which its carrier reports no longer exists. The caller
// holds no lease of env.
func (e *convergeEngine) gone(ctx context.Context, env Environment) error {
	e.d.logGone(ctx, env)
	if err := e.forget(ctx, env); err != nil {
		return fmt.Errorf("credential.delivery: forgetting %s:%s, which no longer exists: %w", env.Kind, env.ID, err)
	}
	return nil
}

// logGone writes the line for env, which its carrier reports no longer exists
// and whose records are cleaned up.
func (d *deliverer) logGone(ctx context.Context, env Environment) {
	d.logger.InfoContext(ctx, "credential.delivery: the environment no longer exists",
		slog.String("kind", env.Kind),
		slog.String("environment_id", env.ID))
}

// run takes the steps of a convergence whose lease c holds.
func (e *convergeEngine) run(ctx context.Context, c *convergence) error {
	found, err := e.begin(ctx, c)
	if err != nil || !found {
		return err
	}
	leaseCtx := c.lease.leaseContext()

	c.at = e.d.clock.Now()
	if c.snapshot, err = e.snapshot(leaseCtx, c.env); err != nil {
		return err
	}
	for i, dir := range c.dirs {
		if !dir.Deleted && c.snapshot.Uses[dir.Alias].Reason == credential.ReasonDeleted {
			c.dirs[i].Deleted = true
			c.dirsChanged = true
		}
	}

	scope := renderScope{
		root: c.info.Root,
		socket: func(helperPath string) (string, error) {
			return c.carrier.SocketAddress(leaseCtx, c.env.ID, helperAt(c.plan, helperPath))
		},
	}
	if c.desired, err = e.desiredRows(leaseCtx, c, scope); err != nil {
		return err
	}
	if err = e.record(ctx, c); err != nil {
		return err
	}
	return e.writeRows(ctx, c)
}

// begin is step 1: under the lock of the plan row it reads the plan again and,
// when a rewrite is asked for, marks every delivery row uncertain, clears the
// placed mark of every directory, clears converged and the request. found is
// false when the plan is gone or withdrawn meanwhile.
func (e *convergeEngine) begin(ctx context.Context, c *convergence) (found bool, err error) {
	err = e.inLease(ctx, c, func(tx *gorm.DB) error {
		row, p, ok, readErr := e.d.readPlan(tx, c.tenantID, c.env)
		if readErr != nil {
			return readErr
		}
		if !ok || row.Withdrawn {
			return nil
		}
		dirs, decodeErr := decodeDirs(c.env.Kind+":"+c.env.ID, row.Dirs)
		if decodeErr != nil {
			return fmt.Errorf("credential.delivery: %w", decodeErr)
		}
		if row.Rewrite {
			if updateErr := tx.Model(&deliveryRow{}).
				Where("tenant_id = ? AND kind = ? AND id = ?", c.tenantID, c.env.Kind, c.env.ID).
				Update("uncertain", true).Error; updateErr != nil {
				return fmt.Errorf("credential.delivery: marking the deliveries of %s:%s uncertain: %w", c.env.Kind, c.env.ID, updateErr)
			}
			for i := range dirs {
				dirs[i].Placed = false
			}
			encoded, encodeErr := encodeDirs(dirs)
			if encodeErr != nil {
				return encodeErr
			}
			if updateErr := e.planRows(tx, c).Updates(map[string]any{
				"dirs": encoded, "converged": nil, "rewrite": false,
			}).Error; updateErr != nil {
				return fmt.Errorf("credential.delivery: starting the rewrite of %s:%s: %w", c.env.Kind, c.env.ID, updateErr)
			}
			row.Dirs, row.Converged, row.Rewrite = encoded, nil, false
		}
		c.row, c.plan, c.dirs, found = row, p, dirs, true
		return nil
	})
	return found, err
}

// inLease runs fn in a transaction that first checks the lease. A transaction
// that fails because the lease context ended while ctx did not answers
// errLeaseLost.
func (e *convergeEngine) inLease(ctx context.Context, c *convergence, fn func(tx *gorm.DB) error) error {
	leaseCtx := c.lease.leaseContext()
	err := e.d.db.WithContext(tenant.CrossTenant(leaseCtx)).Transaction(func(tx *gorm.DB) error {
		if err := c.lease.check(tx); err != nil {
			return err
		}
		return fn(tx)
	})
	if err != nil && !errors.Is(err, errLeaseLost) && leaseCtx.Err() != nil && ctx.Err() == nil {
		return fmt.Errorf("%w: %w", errLeaseLost, err)
	}
	return err
}

// planRows is the plan row of c's environment as the target of an update.
func (*convergeEngine) planRows(tx *gorm.DB, c *convergence) *gorm.DB {
	return tx.Model(&planRow{}).Where("tenant_id = ? AND kind = ? AND id = ?", c.tenantID, c.env.Kind, c.env.ID)
}

// snapshot reads env's snapshot. A holder the credential layer does not know
// reads as sequence zero with no alias.
func (e *convergeEngine) snapshot(ctx context.Context, env Environment) (credential.Snapshot, error) {
	s, err := e.d.uses.Snapshot(ctx, env)
	switch {
	case errors.Is(err, credential.ErrNotFound):
		return credential.Snapshot{}, nil
	case err != nil:
		return credential.Snapshot{}, fmt.Errorf("credential.delivery: reading the snapshot of %s:%s: %w", env.Kind, env.ID, err)
	}
	return s, nil
}

// prefetch refreshes env's values and obtains the location of each directory
// in dirs that is not lost and not yet placed, or of every one that is not
// lost when rewrite is set. A failure is logged and leaves the alias without a
// value or the directory without a location.
func (e *convergeEngine) prefetch(ctx context.Context, env Environment, dirs []dirRecord, rewrite bool) prefetched {
	out := prefetched{refs: map[string]credential.DirRef{}, unavailable: map[string]bool{}}
	if err := e.d.uses.Refresh(ctx, env); err != nil {
		e.logPrefetch(ctx, env, err)
	}
	for _, dir := range dirs {
		if dir.Deleted || dir.Placed && !rewrite {
			continue
		}
		ref, err := e.d.uses.Directory(ctx, env, dir.Alias)
		switch {
		case err == nil:
			out.refs[dir.Alias] = ref
		case errors.Is(err, credential.ErrUnavailable):
			out.unavailable[dir.Alias] = true
		default:
			out.incomplete = true
			e.logPrefetch(ctx, env, err)
		}
	}
	return out
}

func (e *convergeEngine) logPrefetch(ctx context.Context, env Environment, cause error) {
	e.d.logger.DebugContext(ctx, "credential.delivery: preparing a convergence failed",
		slog.String("kind", env.Kind),
		slog.String("environment_id", env.ID),
		slog.String("cause", cause.Error()))
}

// helperAt returns the helper item of p at path, or a target that carries only
// the path when p has none.
func helperAt(p Plan, path string) HelperTarget {
	for _, it := range p.Items {
		if it.Helper != nil && it.Helper.Path == path {
			return *it.Helper
		}
	}
	return HelperTarget{Path: path}
}
