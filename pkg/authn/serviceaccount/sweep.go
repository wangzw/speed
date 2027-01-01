package serviceaccount

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/vislake/speed/pkg/authn"
)

const (
	sweepInterval = time.Hour
	sweepBatch    = 1000
	sweepBatches  = 100
	stopWait      = 5 * time.Second
)

type sweeper struct {
	cancel context.CancelFunc
	done   chan struct{}
}

func (p *product) start(ctx context.Context) error {
	if !p.conn(ctx).Migrator().HasTable(tableSecrets) {
		return fmt.Errorf("%w: the table %s does not exist. Apply this module's migrations: include it "+
			"in the command that migrates the database, with every declaration of it taken in "+
			"(IncludeAllDeclarations)", authn.ErrNotMigrated, tableSecrets)
	}
	p.sweepMu.Lock()
	defer p.sweepMu.Unlock()
	if p.sweep != nil {
		return nil
	}
	runCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	s := &sweeper{cancel: cancel, done: make(chan struct{})}
	p.sweep = s
	go p.sweepLoop(runCtx, cancel, s.done)
	return nil
}

func (p *product) stop(context.Context) {
	p.sweepMu.Lock()
	s := p.sweep
	p.sweep = nil
	p.sweepMu.Unlock()
	if s == nil {
		return
	}
	s.cancel()
	timer := time.NewTimer(stopWait)
	defer timer.Stop()
	select {
	case <-s.done:
	case <-timer.C:
		p.logger.Warn("authn: " + ModuleName + ": the sweep of expired and revoked service secrets had not " +
			"returned when the wait for it ran out")
	}
}

func (p *product) sweepLoop(ctx context.Context, cancel context.CancelFunc, done chan<- struct{}) {
	defer close(done)
	defer cancel()
	ticker := p.clk.NewTicker(sweepInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C():
			if _, err := p.sweepSecrets(ctx); err != nil && ctx.Err() == nil {
				p.logger.Warn("authn: "+ModuleName+": sweeping expired and revoked service secrets failed",
					slog.String("cause", err.Error()))
			}
		}
	}
}

type sweeperRow struct {
	ID        string     `gorm:"column:id"`
	ExpiresAt *time.Time `gorm:"column:expires_at"`
	RevokedAt *time.Time `gorm:"column:revoked_at"`
}

// sweepSecrets deletes rows past retention in bounded batches. A row's service
// session is revoked before the row is deleted; a failed revocation leaves the
// row for the next round.
func (p *product) sweepSecrets(ctx context.Context) (int, error) {
	now := p.at()
	cutoff := now.Add(-p.settings.secretRetention())
	after := ""
	total := 0
	for range sweepBatches {
		if err := ctx.Err(); err != nil {
			return total, err
		}
		var rows []sweeperRow
		query := "SELECT id, expires_at, revoked_at FROM " + tableSecrets +
			" WHERE ((expires_at IS NOT NULL AND expires_at < ?) OR (revoked_at IS NOT NULL AND revoked_at < ?))"
		args := []any{cutoff, cutoff}
		if after != "" {
			query += " AND id > ?"
			args = append(args, after)
		}
		query += " ORDER BY id LIMIT ?"
		args = append(args, sweepBatch)
		if err := p.conn(ctx).Raw(query, args...).Scan(&rows).Error; err != nil {
			return total, fmt.Errorf("selecting expired or revoked service secrets: %w", err)
		}
		for _, row := range rows {
			reason := authn.ReasonAdmin
			if row.ExpiresAt != nil && !utc(*row.ExpiresAt).After(now) {
				reason = authn.ReasonExpired
			}
			if err := p.sessions.RevokeCredential(ctx, row.ID, reason); err != nil {
				if errors.Is(ctx.Err(), context.Canceled) {
					return total, ctx.Err()
				}
				p.logger.Warn("authn: "+ModuleName+": revoking the session of a swept service secret failed; "+
					"the row is left for the next round",
					slog.String("secret", row.ID), slog.String("cause", err.Error()))
				continue
			}
			if err := p.conn(ctx).Exec("DELETE FROM "+tableSecrets+" WHERE id = ?", row.ID).Error; err != nil {
				return total, fmt.Errorf("deleting a swept service secret: %w", err)
			}
			total++
		}
		if len(rows) < sweepBatch {
			return total, nil
		}
		after = rows[len(rows)-1].ID
	}
	return total, nil
}
