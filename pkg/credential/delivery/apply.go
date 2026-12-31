package delivery

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/tenant"
)

// Apply checks p and env, registers the uses with the core and writes the plan
// row under the environment lease, then refreshes the values and converges
// outside it. Nothing is written when the plan or the environment is refused.
// The sentinels of the core are returned as they are; a convergence the
// environment cannot take now is a success.
func (d *deliverer) Apply(ctx context.Context, env Environment, p Plan) error {
	tenantID, err := tenantOf(ctx)
	if err != nil {
		return err
	}
	aliases, err := d.aliasInfo(ctx, p.Use)
	if err != nil {
		return err
	}
	if err = validatePlan(p, aliases); err != nil {
		return err
	}
	row, err := d.checkApplyEnvironment(ctx, tenantID, env, p)
	if err != nil {
		return err
	}
	if row == nil {
		if err = d.insertPlanRow(ctx, tenantID, env); err != nil {
			return err
		}
	}

	lease, err := d.leases.acquire(ctx, env, true)
	if err != nil {
		return fmt.Errorf("credential.delivery: taking the lease of %s:%s: %w", env.Kind, env.ID, err)
	}
	err = d.applyInLease(lease, tenantID, env, p)
	if releaseErr := lease.release(ctx); releaseErr != nil {
		d.logger.WarnContext(ctx, "credential.delivery: the environment lease could not be released",
			slog.String("kind", env.Kind), slog.String("environment_id", env.ID), slog.String("cause", releaseErr.Error()))
	}
	if err != nil {
		return err
	}

	refreshErr := d.uses.Refresh(ctx, env)
	convergeErr := d.converger.converge(ctx, env, true)
	if errors.Is(convergeErr, ErrBusy) || errors.Is(convergeErr, ErrNotRunning) {
		convergeErr = nil
	}
	if refreshErr != nil {
		return fmt.Errorf("credential.delivery: the plan of %s:%s is applied; refreshing its values: %w", env.Kind, env.ID, refreshErr)
	}
	if convergeErr != nil {
		return fmt.Errorf("credential.delivery: the plan of %s:%s is applied; converging: %w", env.Kind, env.ID, convergeErr)
	}
	return nil
}

// checkApplyEnvironment checks that env can take p before anything is written:
// the carrier, the environment's existence, its helper support and
// architecture, the signing sockets, the paths of p against the directories it
// gives and those recorded, and the directories p records for the first time.
// It reads the plan row without a lock and returns it, nil when env has
// none; what it reads serves only this early check.
func (d *deliverer) checkApplyEnvironment(ctx context.Context, tenantID string, env Environment, p Plan) (*planRow, error) {
	carrier, ok := d.carriers.carrier(env.Kind)
	if !ok {
		return nil, fmt.Errorf("%w: no carrier of kind %q is registered", ErrUnsupported, env.Kind)
	}
	info, err := carrier.Stat(ctx, env.ID)
	switch {
	case errors.Is(err, ErrGone):
		return nil, fmt.Errorf("%w: environment %s:%s no longer exists: %w", ErrNotFound, env.Kind, env.ID, err)
	case err != nil:
		return nil, fmt.Errorf("credential.delivery: asking about environment %s:%s: %w", env.Kind, env.ID, err)
	}
	helpers := planHelpers(p)
	if len(helpers) > 0 {
		switch {
		case !info.Helper:
			return nil, fmt.Errorf("%w: environment %s:%s cannot host helper calls", ErrUnsupported, env.Kind, env.ID)
		case len(d.cfg.helpers) == 0:
			return nil, fmt.Errorf("%w: the plan has a helper item and no helper program is configured", ErrUnsupported)
		case info.Running && info.Arch != "" && d.cfg.helpers[info.Arch] == nil:
			return nil, fmt.Errorf("%w: no helper program is configured for the architecture %q of environment %s:%s",
				ErrUnsupported, info.Arch, env.Kind, env.ID)
		}
	}
	for _, h := range helpers {
		if h.Protocol != protocolSSHAgent {
			continue
		}
		if _, err = carrier.SocketAddress(ctx, env.ID, h); err != nil {
			return nil, err
		}
	}

	row, _, found, err := d.readPlan(d.db.WithContext(ctx), tenantID, env)
	if err != nil {
		return nil, err
	}
	exists := found || row.Kind != ""
	recorded, err := decodeDirs(env.Kind+":"+env.ID, row.Dirs)
	if err != nil {
		return nil, err
	}
	if err = validateDirOverlap(p, p.Dirs); err != nil {
		return nil, err
	}
	if len(recorded) > 0 {
		if err = validateDirOverlap(p, dirMounts(recorded)); err != nil {
			return nil, err
		}
	} else {
		res, dirsErr := effectiveDirs(p, nil, recordedUser(row))
		if dirsErr != nil {
			return nil, dirsErr
		}
		if err = d.checkNewDirs(ctx, carrier, env, p, res); err != nil {
			return nil, err
		}
	}
	if !exists {
		return nil, nil
	}
	return &row, nil
}

// checkNewDirs locates the directories res adds through Uses.Preview and asks
// the carrier whether env can take each. A directory Preview does not locate
// makes the plan invalid; the errors of the core and of the carrier are
// returned as they are.
func (d *deliverer) checkNewDirs(ctx context.Context, carrier Carrier, env Environment, p Plan, res dirsResult) error {
	if len(res.added) == 0 {
		return nil
	}
	uses := make(map[string]credential.Use, len(res.added))
	for _, rec := range res.added {
		uses[rec.Alias] = p.Use[rec.Alias]
	}
	refs, err := d.uses.Preview(ctx, credential.HoldOptions{OnBehalfOf: p.OnBehalfOf, User: res.user}, uses)
	if err != nil {
		return err
	}
	for _, rec := range res.added {
		ref, ok := refs[rec.Alias]
		if !ok {
			return invalidPlan("directory (alias %q): the alias names no directory credential", rec.Alias)
		}
		if err = carrier.CheckDir(ctx, env.ID, ref, rec.Target); err != nil {
			return err
		}
	}
	return nil
}

// insertPlanRow inserts the empty plan row of env, one that has never held a
// plan, unless a concurrent call inserted it first.
func (d *deliverer) insertPlanRow(ctx context.Context, tenantID string, env Environment) error {
	row := planRow{TenantID: tenant.ID(tenantID), Kind: env.Kind, ID: env.ID}
	if err := d.db.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&row).Error; err != nil {
		return fmt.Errorf("credential.delivery: inserting the plan row of %s:%s: %w", env.Kind, env.ID, err)
	}
	return nil
}

// applyInLease does the part of Apply that holds the lease: it marks the lost
// directories, works out the directories and the run identity, registers the
// uses with the core and writes the plan row, the lost marks included, in one
// transaction that checks the lease first. A write the lease no longer covers
// answers an error wrapping errLeaseLost.
func (d *deliverer) applyInLease(lease heldLease, tenantID string, env Environment, p Plan) error {
	ctx := lease.leaseContext()
	owner := env.Kind + ":" + env.ID
	row, _, _, err := d.readPlan(d.db.WithContext(ctx), tenantID, env)
	if err != nil {
		return err
	}
	recorded, err := decodeDirs(owner, row.Dirs)
	if err != nil {
		return err
	}
	marked, _, err := d.markLostDirs(ctx, env, recorded)
	if err != nil {
		return err
	}
	res, err := effectiveDirs(p, marked, recordedUser(row))
	if err != nil {
		return err
	}
	if err = validateDirOverlap(p, dirMounts(res.records)); err != nil {
		return err
	}
	set, err := holdSet(p.Use, res.records)
	if err != nil {
		return err
	}
	options := credential.HoldOptions{OnBehalfOf: p.OnBehalfOf, User: res.user, IdleAfter: credential.NeverIdle}
	if err = d.uses.Hold(ctx, env, options, set); err != nil {
		return err
	}

	stored := p
	stored.Dirs, stored.User = nil, nil
	plan, err := encodePlan(stored)
	if err != nil {
		return err
	}
	dirs, err := encodeDirs(res.records)
	if err != nil {
		return err
	}
	var uid, gid *int64
	if res.user != nil {
		u, g := int64(res.user.UID), int64(res.user.GID)
		uid, gid = &u, &g
	}
	err = d.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if checkErr := lease.check(tx); checkErr != nil {
			return fmt.Errorf("credential.delivery: writing the plan of %s: %w", owner, checkErr)
		}
		written := tx.Model(&planRow{}).
			Where("tenant_id = ? AND kind = ? AND id = ?", tenantID, env.Kind, env.ID).
			Updates(map[string]any{
				"plan":         plan,
				"dirs":         dirs,
				"run_uid":      uid,
				"run_gid":      gid,
				"withdrawn":    false,
				"plan_version": gorm.Expr("plan_version + 1"),
				"converged":    nil,
			})
		if written.Error != nil {
			return fmt.Errorf("credential.delivery: writing the plan of %s: %w", owner, written.Error)
		}
		if written.RowsAffected != 1 {
			return fmt.Errorf("credential.delivery: writing the plan of %s: %d rows matched, want 1", owner, written.RowsAffected)
		}
		return nil
	})
	if err != nil && !errors.Is(err, errLeaseLost) && ctx.Err() != nil {
		return fmt.Errorf("%w: %w", errLeaseLost, err)
	}
	return err
}
