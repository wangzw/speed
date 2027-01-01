package delivery

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync/atomic"

	"golang.org/x/sync/errgroup"

	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/tenant"
)

const (
	// roundConcurrency bounds how many environments one round works on at
	// once.
	roundConcurrency = 8
	// roundPageSize is how many holders or plan rows a round reads at a time.
	roundPageSize = 100
)

// tenantScope decides, once per tenant in a round, whether the environments of
// that tenant are worked on, and enters it. A deleted tenant keeps its rows,
// which a round neither converges nor cleans up. It is used by one goroutine.
type tenantScope struct {
	d *deliverer
	// withDigest asks for the configuration digest of each admitted tenant.
	withDigest bool
	byID       map[string]scopedTenant
}

// scopedTenant is the verdict on one tenant. ctx is nil when the tenant is
// skipped; err is set when the verdict could not be reached.
type scopedTenant struct {
	ctx    context.Context
	digest string
	err    error
}

func newTenantScope(d *deliverer, withDigest bool) *tenantScope {
	return &tenantScope{d: d, withDigest: withDigest, byID: map[string]scopedTenant{}}
}

// admit returns the verdict on tenant id, asking the roster the first time
// only. A tenant that is disabled is admitted: its environments still belong
// to it.
func (s *tenantScope) admit(ctx context.Context, id string) scopedTenant {
	if t, ok := s.byID[id]; ok {
		return t
	}
	t := s.look(ctx, id)
	s.byID[id] = t
	return t
}

func (s *tenantScope) look(ctx context.Context, id string) scopedTenant {
	held, found, err := s.d.txCatalog.GetTx(ctx, s.d.db.WithContext(tenant.CrossTenant(ctx)), tenant.ID(id))
	switch {
	case err != nil:
		return scopedTenant{err: fmt.Errorf("credential.delivery: reading tenant %q: %w", id, err)}
	case !found || held.Status == tenant.StatusDeleted:
		return scopedTenant{}
	}
	entered, err := s.d.catalog.EnterRegistered(ctx, tenant.ID(id))
	if err != nil {
		return scopedTenant{err: fmt.Errorf("credential.delivery: entering tenant %q: %w", id, err)}
	}
	t := scopedTenant{ctx: entered}
	if s.withDigest {
		if t.digest, err = s.d.configDigest(entered); err != nil {
			return scopedTenant{err: err}
		}
	}
	return t
}

// readPlanState reads the columns of env's plan row that decide whether it
// converges, without the plan itself. found is false when the environment has
// no row or its row has never held a plan.
func (d *deliverer) readPlanState(ctx context.Context, tenantID string, env Environment) (row planRow, found bool, err error) {
	var rows []planRow
	if err = d.db.WithContext(tenant.CrossTenant(ctx)).
		Select("tenant_id", "kind", "id", "withdrawn", "plan_version", "converged", "converge_at", "rewrite", "config_digest").
		Where("tenant_id = ? AND kind = ? AND id = ?", tenantID, env.Kind, env.ID).
		Limit(1).Find(&rows).Error; err != nil {
		return planRow{}, false, fmt.Errorf("credential.delivery: reading the plan state of %s:%s: %w", env.Kind, env.ID, err)
	}
	if len(rows) == 0 || rows[0].PlanVersion == 0 {
		return planRow{}, false, nil
	}
	return rows[0], true, nil
}

// convergeRun is one convergence round.
type convergeRun struct {
	d     *deliverer
	scope *tenantScope
	group errgroup.Group
	// pending counts, by carrier kind, the environments judged to need a
	// convergence. Only the scanning goroutine touches it.
	pending   map[string]int64
	converged atomic.Int64
	failed    atomic.Int64
}

// convergeRound is the body of the convergence loop. It pages through the
// change sequence of every holder of each carrier's kind and converges, in the
// background way, the environments that need it. An environment's failure is
// logged and counted and does not end the round; reading the sequences or a
// plan row does.
func (d *deliverer) convergeRound(ctx context.Context) error {
	started := d.clock.Now()
	r := &convergeRun{d: d, scope: newTenantScope(d, true), pending: map[string]int64{}}
	r.group.SetLimit(roundConcurrency)
	scanErr := r.scan(ctx)
	_ = r.group.Wait()
	if scanErr != nil {
		return scanErr
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if keeper, ok := d.converger.(tallyKeeper); ok {
		keeper.tally().store(r.pending)
	}
	d.logger.DebugContext(ctx, "credential.delivery: a convergence round ended",
		slog.Int64("duration_ms", d.clock.Now().Sub(started).Milliseconds()),
		slog.Int64("converged", r.converged.Load()),
		slog.Int64("failed", r.failed.Load()))
	return nil
}

func (r *convergeRun) scan(ctx context.Context) error {
	for _, c := range r.d.carriers.list() {
		kind := c.Kind()
		r.pending[kind] = 0
		var cursor credential.Cursor
		for {
			if err := ctx.Err(); err != nil {
				return err
			}
			page, next, err := r.d.uses.Sequences(tenant.CrossTenant(ctx), kind, cursor, roundPageSize)
			if err != nil {
				return fmt.Errorf("credential.delivery: reading the change sequences of %s environments: %w", kind, err)
			}
			for _, h := range page {
				if err = r.consider(ctx, h); err != nil {
					return err
				}
			}
			if len(page) == 0 || next == "" {
				break
			}
			cursor = next
		}
	}
	return nil
}

// consider starts the convergence of the environment of h when it has a plan,
// is not withdrawn and needs one. Only a failed read of the plan row is an
// error.
func (r *convergeRun) consider(ctx context.Context, h credential.HolderSequence) error {
	env := h.Holder
	t := r.scope.admit(ctx, h.Tenant)
	if t.err != nil {
		r.fail(ctx, env, t.err)
		return nil
	}
	if t.ctx == nil {
		return nil
	}
	row, found, err := r.d.readPlanState(ctx, h.Tenant, env)
	if err != nil {
		return err
	}
	if !found || row.Withdrawn || !needsConvergence(row, h.Sequence, r.d.clock.Now(), t.digest) {
		return nil
	}
	r.pending[env.Kind]++
	r.group.Go(func() error {
		r.converge(t.ctx, env)
		return nil
	})
	return nil
}

func (r *convergeRun) converge(ctx context.Context, env Environment) {
	err := r.d.converger.converge(ctx, env, false)
	switch {
	case err == nil:
		r.converged.Add(1)
	case errors.Is(err, errLeaseLost):
	default:
		r.fail(ctx, env, err)
	}
}

// fail logs the failure of env at Warn and counts it. Once ctx is canceled the
// module is stopping, and the failure is logged at Debug and not counted.
func (r *convergeRun) fail(ctx context.Context, env Environment, cause error) {
	level := slog.LevelDebug
	if !errors.Is(ctx.Err(), context.Canceled) {
		level = slog.LevelWarn
		r.failed.Add(1)
	}
	r.d.logger.Log(ctx, level, "credential.delivery: converging an environment failed",
		slog.String("kind", env.Kind),
		slog.String("environment_id", env.ID),
		slog.String("cause", cause.Error()))
}
