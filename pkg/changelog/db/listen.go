package db

import (
	"context"
	"time"
)

// listenLoop keeps one connection outside the pool listening for commit
// notifications on PostgreSQL. A connection that fails to open or is lost is
// logged at Warn and reopened one poll-interval later. Every successful connect
// closes every stream's current channel, since notifications may have been
// dropped while none was open; startup never fails for it.
func (r *store) listenLoop(ctx context.Context) {
	for {
		if ctx.Err() != nil {
			return
		}
		notifications, err := r.listen(ctx, r.database, notifyChannel)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			r.logger.Warn("changelog.db: opening the listening connection failed; Changed waits for the poll "+
				"until it is open", "channel", notifyChannel, "error", err)
			if !sleepContext(ctx, r.listenReopenWait()) {
				return
			}
			continue
		}
		r.mu.Lock()
		r.notifications = notifications
		r.mu.Unlock()
		r.sig.fireAll()
		for {
			payload, waitErr := notifications.Wait(ctx)
			if waitErr == nil {
				r.sig.fire(payload)
				continue
			}
			if ctx.Err() != nil {
				return
			}
			r.logger.Warn("changelog.db: the listening connection was lost; Changed waits for the poll "+
				"until it is reconnected", "channel", notifyChannel, "error", waitErr)
			break
		}
		r.mu.Lock()
		current := r.notifications
		r.notifications = nil
		r.mu.Unlock()
		if current != nil {
			closeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), closeTimeout)
			if closeErr := current.Close(closeCtx); closeErr != nil {
				r.logger.Warn("changelog.db: closing the lost listening connection reported an error",
					"error", closeErr)
			}
			cancel()
		}
		if !sleepContext(ctx, r.listenReopenWait()) {
			return
		}
	}
}

// listenReopenWait is how long listenLoop waits before reopening a lost or failed listening
// connection: poll-interval, or the test hook reopenAfter.
func (r *store) listenReopenWait() time.Duration {
	r.mu.Lock()
	after := r.reopenAfter
	r.mu.Unlock()
	if after > 0 {
		return after
	}
	return r.set.pollInterval
}

func sleepContext(ctx context.Context, delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
