package delivery

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"golang.org/x/sync/errgroup"

	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/tenant"
)

// planKey locates the plan row of one environment of a carrier kind.
type planKey struct {
	tenantID string
	id       string
}

// livenessRun is one liveness round.
type livenessRun struct {
	d      *deliverer
	scope  *tenantScope
	group  errgroup.Group
	forget func(ctx context.Context, env Environment) error
}

// forgetter returns what hands an environment that no longer exists to Forget:
// the function field of the convergence engine, which a case replaces, or
// Forget itself.
func (d *deliverer) forgetter() func(ctx context.Context, env Environment) error {
	if e, ok := d.converger.(*convergeEngine); ok && e.forget != nil {
		return e.forget
	}
	return d.Forget
}

// livenessRound is the body of the liveness loop. It asks the carrier about
// every environment that has a plan row, and about every holder the core keeps
// for a carrier's kind that has none, and hands those the carrier reports gone
// to Forget. An environment's failure is logged and does not end the round;
// reading the plan table or the core's holders does.
func (d *deliverer) livenessRound(ctx context.Context) error {
	r := &livenessRun{d: d, scope: newTenantScope(d, false), forget: d.forgetter()}
	r.group.SetLimit(roundConcurrency)
	err := r.scan(ctx)
	_ = r.group.Wait()
	return err
}

func (r *livenessRun) scan(ctx context.Context) error {
	for _, c := range r.d.carriers.list() {
		if err := r.scanPlans(ctx, c); err != nil {
			return err
		}
		if err := r.scanHolders(ctx, c); err != nil {
			return err
		}
	}
	return nil
}

// scanPlans checks every environment of c's kind that has a plan row, whether
// or not the row holds a plan and whether or not it is withdrawn.
func (r *livenessRun) scanPlans(ctx context.Context, c Carrier) error {
	var after *planKey
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		keys, err := r.d.planKeysAfter(ctx, c.Kind(), after, roundPageSize)
		if err != nil {
			return err
		}
		for _, k := range keys {
			r.start(ctx, c, k.tenantID, Environment{Kind: c.Kind(), ID: k.id}, false)
		}
		if len(keys) < roundPageSize {
			return nil
		}
		after = &keys[len(keys)-1]
	}
}

// scanHolders checks every holder the core keeps for c's kind whose
// environment has no plan row.
func (r *livenessRun) scanHolders(ctx context.Context, c Carrier) error {
	kind := c.Kind()
	var cursor credential.Cursor
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		page, next, err := r.d.uses.Sequences(tenant.CrossTenant(ctx), kind, cursor, roundPageSize)
		if err != nil {
			return fmt.Errorf("credential.delivery: reading the holders of %s environments: %w", kind, err)
		}
		planned, err := r.d.plannedKeys(ctx, kind, page)
		if err != nil {
			return err
		}
		for _, h := range page {
			if !planned[planKey{h.Tenant, h.Holder.ID}] {
				r.start(ctx, c, h.Tenant, h.Holder, true)
			}
		}
		if len(page) == 0 || next == "" {
			return nil
		}
		cursor = next
	}
}

// start has the environment of tenantID checked in the background, unless its
// tenant is deleted. orphan is true for a holder without a plan row.
func (r *livenessRun) start(ctx context.Context, c Carrier, tenantID string, env Environment, orphan bool) {
	t := r.scope.admit(ctx, tenantID)
	if t.err != nil {
		r.warn(ctx, env, t.err)
		return
	}
	if t.ctx == nil {
		return
	}
	r.group.Go(func() error {
		r.check(t.ctx, c, env, orphan)
		return nil
	})
}

// check asks the carrier about env and hands it to Forget when it is gone. A
// forgotten environment is logged as gone when it has a plan row, and as a
// released holder otherwise.
func (r *livenessRun) check(ctx context.Context, c Carrier, env Environment, orphan bool) {
	_, err := c.Stat(ctx, env.ID)
	switch {
	case err == nil:
		return
	case !errors.Is(err, ErrGone):
		r.warn(ctx, env, fmt.Errorf("credential.delivery: asking the carrier about %s:%s: %w", env.Kind, env.ID, err))
		return
	}
	if err = r.forget(ctx, env); err != nil {
		r.warn(ctx, env, fmt.Errorf("credential.delivery: forgetting %s:%s, which no longer exists: %w", env.Kind, env.ID, err))
		return
	}
	if !orphan {
		r.d.logGone(ctx, env)
		return
	}
	r.d.logger.InfoContext(ctx, "credential.delivery: released a holder that has no plan and no environment",
		slog.String("kind", env.Kind),
		slog.String("environment_id", env.ID))
}

// warn logs the failure to check env at Warn, or at Debug once ctx is canceled:
// the module is stopping.
func (r *livenessRun) warn(ctx context.Context, env Environment, cause error) {
	level := slog.LevelWarn
	if errors.Is(ctx.Err(), context.Canceled) {
		level = slog.LevelDebug
	}
	r.d.logger.Log(ctx, level, "credential.delivery: checking an environment failed",
		slog.String("kind", env.Kind),
		slog.String("environment_id", env.ID),
		slog.String("cause", cause.Error()))
}

// planKeysAfter returns up to limit keys of the plan rows of kind across all
// tenants, ordered by tenant then identifier, that come after the key after;
// a nil after starts from the beginning.
func (d *deliverer) planKeysAfter(ctx context.Context, kind string, after *planKey, limit int) ([]planKey, error) {
	query := d.db.WithContext(tenant.CrossTenant(ctx)).Model(&planRow{}).
		Select("tenant_id", "id").Where("kind = ?", kind)
	if after != nil {
		query = query.Where("(tenant_id > ? OR (tenant_id = ? AND id > ?))", after.tenantID, after.tenantID, after.id)
	}
	var rows []planRow
	if err := query.Order("tenant_id, id").Limit(limit).Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("credential.delivery: reading the plan rows of %s environments: %w", kind, err)
	}
	keys := make([]planKey, len(rows))
	for i, row := range rows {
		keys[i] = planKey{tenantID: string(row.TenantID), id: row.ID}
	}
	return keys, nil
}

// plannedKeys returns which of the holders of kind have a plan row.
func (d *deliverer) plannedKeys(ctx context.Context, kind string, holders []credential.HolderSequence) (map[planKey]bool, error) {
	planned := make(map[planKey]bool, len(holders))
	if len(holders) == 0 {
		return planned, nil
	}
	ids := make([]string, len(holders))
	for i, h := range holders {
		ids[i] = h.Holder.ID
	}
	var rows []planRow
	if err := d.db.WithContext(tenant.CrossTenant(ctx)).Model(&planRow{}).
		Select("tenant_id", "id").Where("kind = ? AND id IN ?", kind, ids).Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("credential.delivery: reading the plan rows of %s holders: %w", kind, err)
	}
	for _, row := range rows {
		planned[planKey{tenantID: string(row.TenantID), id: row.ID}] = true
	}
	return planned, nil
}
