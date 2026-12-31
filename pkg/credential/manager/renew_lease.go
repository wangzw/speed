package manager

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/tenant"
)

// renewLeasePoll is how often a foreground renewal that found the lease taken
// reads the rows again.
const renewLeasePoll = 250 * time.Millisecond

// session returns a handle bound to ctx that the tenant filter does not
// narrow; every statement here names the tenant itself.
func (r renewEntry) session(ctx context.Context) *gorm.DB {
	return r.m.db.WithContext(tenant.CrossTenant(ctx))
}

// readCredential reads one credential row and reports whether it exists.
func (r renewEntry) readCredential(ctx context.Context, tenantID, id string) (credentialRow, bool, error) {
	var rows []credentialRow
	if err := r.session(ctx).Where("tenant_id = ? AND id = ?", tenantID, id).Limit(1).Find(&rows).Error; err != nil {
		return credentialRow{}, false, fmt.Errorf("credential.manager: reading credential %s: %w", id, err)
	}
	if len(rows) == 0 {
		return credentialRow{}, false, nil
	}
	return rows[0], true, nil
}

// readUse reads the use row of the target's holder and alias and reports
// whether it exists.
func (r renewEntry) readUse(ctx context.Context, t renewTarget) (useRow, bool, error) {
	var rows []useRow
	err := r.session(ctx).
		Where("tenant_id = ? AND holder_kind = ? AND holder_id = ? AND alias = ?",
			t.tenant, t.holder.Kind, t.holder.ID, t.alias).
		Limit(1).Find(&rows).Error
	if err != nil {
		return useRow{}, false, fmt.Errorf("credential.manager: reading the use %s of %s/%s: %w",
			t.alias, t.holder.Kind, t.holder.ID, err)
	}
	if len(rows) == 0 {
		return useRow{}, false, nil
	}
	return rows[0], true, nil
}

// referencingRatios returns the renew-before ratio of every use that refers to
// the credential.
func (r renewEntry) referencingRatios(ctx context.Context, tenantID, id string) ([]float64, error) {
	var ratios []float64
	err := r.session(ctx).Model(&useRow{}).
		Where("tenant_id = ? AND credential_id = ? AND credential_deleted = ?", tenantID, id, false).
		Pluck("renew_before", &ratios).Error
	if err != nil {
		return nil, fmt.Errorf("credential.manager: reading the uses of credential %s: %w", id, err)
	}
	return ratios, nil
}

// leaseRow returns the table and the condition that select the row the
// attempt's lease is on: the use row for a value issued per holder, the
// credential row otherwise.
func (a *renewAttempt) leaseRow() (table, where string, args []any) {
	if a.use != nil {
		return usesTable, "tenant_id = ? AND holder_kind = ? AND holder_id = ? AND alias = ?",
			[]any{a.target.tenant, a.use.HolderKind, a.use.HolderID, a.use.Alias}
	}
	return credentialsTable, "tenant_id = ? AND id = ?", []any{a.target.tenant, a.cred.ID}
}

// callTimeout is the time limit of the attempt's call: refresh-timeout for a
// directory credential, renew-timeout otherwise.
func (r renewEntry) callTimeout(ctx context.Context, a *renewAttempt) time.Duration {
	if a.kind.Renewer == nil {
		return r.m.tunables.refreshTimeout(ctx)
	}
	return r.m.tunables.renewTimeout(ctx)
}

// takeLease writes a fresh holder token on the attempt's row when its lease is
// absent or has expired by the database clock, and returns the token; an empty
// token means another holder has it. The lease lasts leaseDuration of the call's
// time limit.
func (r renewEntry) takeLease(ctx context.Context, a *renewAttempt) (string, error) {
	token := uuid.NewString()
	duration := r.m.tunables.leaseDuration(ctx, r.callTimeout(ctx, a))
	table, where, args := a.leaseRow()
	result := r.session(ctx).Exec(
		`UPDATE `+table+` SET lease_holder = ?, lease_until = `+r.m.stmts.Now+` + ? WHERE `+where+
			` AND (lease_until IS NULL OR lease_until <= `+r.m.stmts.Now+`)`,
		append([]any{token, duration.Milliseconds()}, args...)...)
	if result.Error != nil {
		return "", fmt.Errorf("credential.manager: taking the renewal lease of credential %s: %w", a.cred.ID, result.Error)
	}
	if result.RowsAffected == 0 {
		return "", nil
	}
	return token, nil
}

// releaseLease clears the attempt's lease on db when the row still carries the
// attempt's token; a lease another holder took since is left alone.
func (r renewEntry) releaseLease(db *gorm.DB, a *renewAttempt) error {
	table, where, args := a.leaseRow()
	err := db.Exec(`UPDATE `+table+` SET lease_holder = '', lease_until = NULL WHERE `+where+` AND lease_holder = ?`,
		append(args, a.token)...).Error
	if err != nil {
		return fmt.Errorf("credential.manager: releasing the renewal lease of credential %s: %w", a.cred.ID, err)
	}
	return nil
}

// acquire takes the lease of a due attempt. A background attempt that finds
// it taken gives up. A foreground one reads the rows again every
// renewLeasePoll of real time, at most renew-timeout by the manager's clock,
// and answers what the reread decides, which is nothing to do once another
// holder has renewed. A nil attempt with a nil error is nothing to do.
func (r renewEntry) acquire(ctx context.Context, a *renewAttempt) (*renewAttempt, error) {
	deadline := r.m.clock.Now().Add(r.m.tunables.renewTimeout(ctx))
	for {
		token, err := r.takeLease(ctx, a)
		if err != nil {
			return nil, err
		}
		if token != "" {
			a.token = token
			return a, nil
		}
		if a.mode == renewBackground {
			return nil, nil
		}
		left := deadline.Sub(r.m.clock.Now())
		if left <= 0 {
			return nil, r.leaseNotWaited(a)
		}
		if err = r.pause(ctx, min(renewLeasePoll, left)); err != nil {
			return nil, err
		}
		if a, err = r.decide(ctx, a.target, a.mode); a == nil || err != nil {
			return nil, err
		}
	}
}

// leaseNotWaited is what a foreground attempt answers when renew-timeout
// passed without the lease: nil for a directory credential or while there is
// an unexpired value, ErrUpstream otherwise.
func (r renewEntry) leaseNotWaited(a *renewAttempt) error {
	if a.kind.Renewer == nil {
		return nil
	}
	if a.value().unexpired(r.m.clock.Now()) {
		return nil
	}
	return fmt.Errorf("credential.manager: credential %s is being renewed elsewhere and no value came within renew-timeout: %w",
		a.cred.ID, credential.ErrUpstream)
}

// pause waits d of real time, or until ctx ends. It does not wait on the
// manager's clock: the lease it waits out expires by the database clock,
// which that clock does not move.
func (r renewEntry) pause(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return fmt.Errorf("credential.manager: waiting for the renewal lease: %w", context.Cause(ctx))
	case <-timer.C:
		return nil
	}
}
