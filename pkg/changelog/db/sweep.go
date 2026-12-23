package db

import (
	"context"
	"fmt"
	"time"
)

func (r *store) sweepOnce(ctx context.Context) error {
	var first error
	for _, stream := range r.streams.withRetention() {
		if ctx.Err() != nil {
			if first != nil {
				return first
			}
			return ctx.Err()
		}
		if err := r.sweepStream(ctx, stream, r.streams.retention[stream]); err != nil {
			if ctx.Err() != nil {
				if first != nil {
					return first
				}
				return err
			}
			r.logger.Warn("changelog.db: deleting entries past retention failed; the next sweep retries",
				"stream", stream, "error", err)
			if first == nil {
				first = err
			}
		}
	}
	return first
}

func (r *store) sweepLoop(ctx context.Context) {
	ticker := time.NewTicker(r.set.retireEvery)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		_ = r.sweepOnce(ctx)
	}
}

func retentionMillis(retention time.Duration) int64 {
	ms := retention / time.Millisecond
	if retention%time.Millisecond != 0 {
		ms++
	}
	return int64(ms)
}

func (r *store) sweepStream(ctx context.Context, stream string, retention time.Duration) error {
	qctx, cancel := context.WithTimeout(ctx, statementTimeout)
	defer cancel()
	var boundary int64
	if err := r.handle.WithContext(qctx).Raw(r.sql.sweepBoundary, stream, retentionMillis(retention),
		stream).Row().Scan(&boundary); err != nil {
		return fmt.Errorf("finding the retention boundary of stream %q: %w", stream, err)
	}
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		stmtCtx, stmtCancel := context.WithTimeout(ctx, statementTimeout)
		result := r.handle.WithContext(stmtCtx).Exec(r.sql.sweepDelete, stream, boundary, stream, boundary)
		stmtCancel()
		if result.Error != nil {
			return fmt.Errorf("deleting entries below position %d of stream %q: %w", boundary, stream,
				result.Error)
		}
		if result.RowsAffected < sweepBatchSize {
			return nil
		}
	}
}
