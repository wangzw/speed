package local

import (
	"context"
	"fmt"
	"time"

	"github.com/vislake/speed/pkg/log"
	"github.com/vislake/speed/pkg/loop"
	"github.com/vislake/speed/pkg/tenant"
)

const (
	staleLoopName = ModuleName + ".stale"
	// staleMaxInterval caps the time between two rounds, so a long stale-after
	// does not make the first close wait that long once it has passed.
	staleMaxInterval = time.Minute
	// stalePageSize is how many records a round reads at a time.
	stalePageSize = 100
)

// staleInterval is the time between two rounds for staleAfter, zero when
// stale-after is zero and no round runs.
func staleInterval(staleAfter time.Duration) time.Duration {
	if staleAfter <= 0 {
		return 0
	}
	return min(staleAfter, staleMaxInterval)
}

// startStale starts the loop that closes stale environments. It starts none
// when stale-after is zero or when the carrier already runs one.
func (c *carrier) startStale(ctx context.Context) {
	interval := staleInterval(c.cfg.staleAfter)
	if interval == 0 {
		return
	}
	c.staleMu.Lock()
	defer c.staleMu.Unlock()
	if c.staleLoop != nil {
		return
	}
	started := loop.New(c.staleRound, loop.Options{
		Name:     staleLoopName,
		Interval: interval,
		Clock:    c.clock,
	})
	c.staleLoop = started
	started.Start(log.WithLogger(ctx, c.logger))
}

// stopStale stops the loop startStale started, waiting for a round in
// progress within ctx. It does nothing when no loop runs.
func (c *carrier) stopStale(ctx context.Context) error {
	c.staleMu.Lock()
	stopping := c.staleLoop
	c.staleLoop = nil
	c.staleMu.Unlock()
	if stopping == nil {
		return nil
	}
	return stopping.Stop(ctx)
}

// staleQuiescent reports whether the stale loop, when there is one, has no
// round to run.
func (c *carrier) staleQuiescent() bool {
	c.staleMu.Lock()
	running := c.staleLoop
	c.staleMu.Unlock()
	return running == nil || running.Quiescent()
}

// staleRound closes the environments recorded for this host that were last
// opened longer than stale-after ago and that this process does not hold
// open, across all tenants. A failure to close one is logged and left for the
// next round; only a failure to read the records fails the round.
func (c *carrier) staleRound(ctx context.Context) error {
	cutoff := c.clock.Now().Add(-c.cfg.staleAfter).UnixMilli()
	var after envKey
	for {
		rows, err := c.staleRows(ctx, cutoff, after)
		if err != nil {
			return err
		}
		for _, row := range rows {
			if err = ctx.Err(); err != nil {
				return err
			}
			c.staleClose(ctx, row)
		}
		if len(rows) < stalePageSize {
			return nil
		}
		last := rows[len(rows)-1]
		after = envKey{tenant: string(last.TenantID), id: last.ID}
	}
}

// staleRows reads one page of this host's records opened before cutoff, in
// the order of their keys, those after the key after.
func (c *carrier) staleRows(ctx context.Context, cutoff int64, after envKey) ([]environmentRow, error) {
	var rows []environmentRow
	err := c.db.WithContext(tenant.CrossTenant(ctx)).
		Where("host = ? AND opened_at < ?", c.cfg.host, cutoff).
		Where("(tenant_id > ? OR (tenant_id = ? AND id > ?))", after.tenant, after.tenant, after.id).
		Order("tenant_id, id").Limit(stalePageSize).Find(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("%s: reading the environments to close for staleness: %w", ModuleName, err)
	}
	return rows, nil
}

// staleClose closes the environment row records on the caller's behalf, in
// its tenant, unless this process holds it open or its record changed since
// row was read: another Open then keeps it.
func (c *carrier) staleClose(ctx context.Context, row environmentRow) {
	key := envKey{tenant: string(row.TenantID), id: row.ID}
	if st, held := c.held(key); held && !st.closing {
		return
	}
	entered, err := c.catalog.EnterRegistered(ctx, row.TenantID)
	if err != nil {
		c.staleFailed(ctx, key, fmt.Errorf("entering the tenant: %w", err))
		return
	}
	gaveUp := false
	giveUp := func(now environmentRow, found, open bool) bool {
		gaveUp = open || !found || now.Host != c.cfg.host || now.OpenedAt != row.OpenedAt
		return gaveUp
	}
	if err = c.closeEnv(entered, key, giveUp); err != nil {
		c.staleFailed(ctx, key, err)
		return
	}
	if !gaveUp {
		c.logger.InfoContext(ctx, "closed a stale environment", "environment_id", key.id)
	}
}

// staleFailed logs that closing environment key failed, unless the failure is
// the loop stopping.
func (c *carrier) staleFailed(ctx context.Context, key envKey, err error) {
	if ctx.Err() != nil {
		return
	}
	c.logger.WarnContext(ctx, "closing a stale environment failed", "environment_id", key.id, "error", err)
}
