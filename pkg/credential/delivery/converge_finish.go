package delivery

import (
	"context"
	"fmt"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/credential"
)

// settled reports whether c leaves nothing for a later convergence outside the
// delivery rows: every directory that is not lost is placed or was unavailable
// this time, and no alias is pending.
func (c *convergence) settled() bool {
	for _, dir := range c.dirs {
		if !dir.Deleted && !dir.Placed && !c.fetched.unavailable[dir.Alias] {
			return false
		}
	}
	for _, state := range c.snapshot.Uses {
		if state.Reason == credential.ReasonPending {
			return false
		}
	}
	return true
}

// earliestExpiry returns the earliest expiry, in epoch milliseconds, among the
// values s has or keeps; nil when none carries one.
func earliestExpiry(s credential.Snapshot) *int64 {
	var earliest *int64
	for _, state := range s.Uses {
		if state.Outcome != credential.OutcomeValue && state.Outcome != credential.OutcomeKeep {
			continue
		}
		if at := state.Value.ExpiresAt; at != nil && (earliest == nil || at.UnixMilli() < *earliest) {
			earliest = new(at.UnixMilli())
		}
	}
	return earliest
}

// finish is step 6: it records the change sequence step 2 read as converged,
// the earliest expiry among the values as converge_at and this replica's
// configuration digest. The update holds only while the plan row still carries
// the plan_version step 1 read and this lease's token, both judged in the
// statement itself; when it does not, nothing is written.
func (e *convergeEngine) finish(ctx context.Context, c *convergence) error {
	values := map[string]any{"converged": c.snapshot.Sequence, "converge_at": nil, "config_digest": c.configDigest}
	if at := earliestExpiry(c.snapshot); at != nil {
		values["converge_at"] = *at
	}
	return e.inLease(ctx, c, func(tx *gorm.DB) error {
		if err := e.planRows(tx, c).Where("plan_version = ? AND lease_holder = ?", c.row.PlanVersion, c.row.LeaseHolder).
			Updates(values).Error; err != nil {
			return fmt.Errorf("credential.delivery: recording the convergence of %s:%s: %w", c.env.Kind, c.env.ID, err)
		}
		return nil
	})
}
