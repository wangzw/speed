package sandbox

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	sbx "github.com/vislake/speed/pkg/sandbox"
	"github.com/vislake/speed/pkg/tenant"
)

// runnerSweepPage is the page size Sweep lists with; it is the most List
// takes.
const runnerSweepPage = 200

// Sweep destroys the temporary sandboxes of every tenant that are past their
// deadline. A failure in one tenant or sandbox does not stop the rest; the
// failures are joined and answered at the end.
func (p *product) Sweep(ctx context.Context) error {
	tenants, err := p.catalog.List(ctx)
	if err != nil {
		return fmt.Errorf("credential.sandbox: listing the tenants to sweep: %w", err)
	}
	now := p.clock.Now()
	var errs []error
	for _, t := range tenants {
		if t.Status == tenant.StatusDeleted {
			continue
		}
		if err := ctx.Err(); err != nil {
			errs = append(errs, fmt.Errorf("credential.sandbox: the sweep stopped before tenant %s: %w", t.ID, err))
			break
		}
		errs = append(errs, p.runnerSweepTenant(ctx, t.ID, now)...)
	}
	return errors.Join(errs...)
}

// runnerSweepTenant destroys the expired temporary sandboxes of one tenant and
// returns the failures.
func (p *product) runnerSweepTenant(ctx context.Context, id tenant.ID, now time.Time) []error {
	tenantCtx, err := p.catalog.EnterRegistered(ctx, id)
	if err != nil {
		return []error{fmt.Errorf("credential.sandbox: entering tenant %s to sweep: %w", id, err)}
	}
	var errs []error
	query := sbx.ListQuery{
		Labels: map[string]string{runnerLabel: runnerLabelValue},
		Limit:  runnerSweepPage,
	}
	for {
		page, err := p.sandboxes.List(tenantCtx, query)
		if err != nil {
			return append(errs, fmt.Errorf("credential.sandbox: listing the temporary sandboxes of tenant %s: %w", id, err))
		}
		for _, sb := range page {
			if err := p.runnerSweepSandbox(tenantCtx, id, sb, now); err != nil {
				errs = append(errs, err)
			}
		}
		if len(page) < runnerSweepPage {
			return errs
		}
		last := page[len(page)-1].ID
		if last == query.After {
			return append(errs, fmt.Errorf("credential.sandbox: the listing of tenant %s did not advance past sandbox %s", id, last))
		}
		query.After = last
	}
}

// runnerSweepSandbox destroys sb when its deadline has passed or cannot be
// read.
func (p *product) runnerSweepSandbox(ctx context.Context, id tenant.ID, sb sbx.Sandbox, now time.Time) error {
	deadline, err := runnerDeadlineOf(sb.Labels)
	if err != nil {
		p.logger.Warn("credential.sandbox: a temporary sandbox has no usable deadline, destroying it",
			"tenant_id", string(id), "sandbox_id", sb.ID, "cause", err)
	} else if !deadline.Before(now) {
		return nil
	}
	if err := p.sandboxes.Destroy(ctx, sb.ID); err != nil && !errors.Is(err, sbx.ErrSandboxNotFound) {
		return fmt.Errorf("credential.sandbox: destroying sandbox %s of tenant %s: %w", sb.ID, id, err)
	}
	return nil
}

// runnerDeadlineOf reads the deadline Run put in labels.
func runnerDeadlineOf(labels map[string]string) (time.Time, error) {
	raw, ok := labels[runnerDeadlineLabel]
	if !ok {
		return time.Time{}, fmt.Errorf("label %s is missing", runnerDeadlineLabel)
	}
	millis, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return time.Time{}, fmt.Errorf("label %s is not a decimal number of milliseconds", runnerDeadlineLabel)
	}
	return time.UnixMilli(millis), nil
}
