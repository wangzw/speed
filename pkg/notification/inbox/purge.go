package inbox

import (
	"context"
	"time"

	"github.com/vislake/speed/pkg/tenant"
)

const (
	purgeBatchSize     = 1000
	purgeMaxStatements = 100
)

// SQLite has no DELETE ... LIMIT, so the batch is bounded by a subquery on the
// key columns; both engines accept the row-value membership test.
const purgeStatement = `DELETE FROM in_app_messages
WHERE expires_at IS NOT NULL AND expires_at <= ?
  AND (tenant_id, id) IN (
    SELECT tenant_id, id FROM in_app_messages
    WHERE expires_at IS NOT NULL AND expires_at <= ?
    LIMIT ?
  )`

func (s *inboxStore) startPurge(startCtx context.Context) {
	if s.cancelPurge != nil {
		return
	}
	after := s.purgeAfter
	if after <= 0 {
		return
	}
	interval := s.purgeInterval
	ctx, cancel := context.WithCancel(context.WithoutCancel(startCtx))
	done := make(chan struct{})
	s.cancelPurge, s.purgeDone = cancel, done
	go func() {
		defer close(done)
		s.purgePass(ctx, after)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.purgePass(ctx, after)
			}
		}
	}()
}

func (s *inboxStore) stopPurge(ctx context.Context) {
	if s.cancelPurge == nil {
		return
	}
	s.cancelPurge()
	select {
	case <-s.purgeDone:
		s.cancelPurge, s.purgeDone = nil, nil
		return
	default:
	}
	select {
	case <-s.purgeDone:
		s.cancelPurge, s.purgeDone = nil, nil
	case <-ctx.Done():
		s.logger.Warn("notification.inbox: the purge loop did not stop before the wait ended; it is left to finish")
	}
}

func (s *inboxStore) purgePass(ctx context.Context, after time.Duration) {
	if after <= 0 || ctx.Err() != nil {
		return
	}
	cutoff := s.now().Add(-after).UnixMilli()
	for range purgeMaxStatements {
		result := s.handle.WithContext(tenant.CrossTenant(ctx)).Exec(purgeStatement,
			cutoff, cutoff, purgeBatchSize)
		if result.Error != nil {
			if s.purgeStopped(ctx, result.Error) {
				return
			}
			s.logger.Warn("notification.inbox: purging expired messages failed; it will try again next pass",
				"error", result.Error)
			return
		}
		if result.RowsAffected < purgeBatchSize {
			return
		}
	}
}

func (s *inboxStore) purgeStopped(ctx context.Context, cause error) bool {
	if ctx.Err() == nil {
		return false
	}
	s.logger.Debug("notification.inbox: a purge statement failed after the module stopped the purge; "+
		"the failure is not reported", "error", cause)
	return true
}
