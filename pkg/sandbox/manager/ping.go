package manager

import (
	"context"
	"errors"
	"fmt"

	"github.com/vislake/speed/pkg/clock"
	"github.com/vislake/speed/pkg/sandbox"
)

// errPingTimeout is the cause of a ping's context when exec-timeout ends it.
var errPingTimeout = errors.New("sandbox.manager: ping exceeded exec-timeout")

// Ping is sandbox.Pinger's method: one Runtime.Ping within ctx and the exec-timeout setting,
// whichever ends first, with no retry. It reads neither the tenant nor the database. A failure is
// logged at Debug only, since a caller may ping periodically, and comes back wrapping
// sandbox.ErrRuntimeUnavailable, and ctx's error as well when ctx ended.
func (m *manager) Ping(ctx context.Context) error {
	err := m.ping(ctx)
	m.recordOperation(ctx, "Ping", err)
	return err
}

func (m *manager) ping(ctx context.Context) error {
	pingCtx, cancel := clock.WithTimeoutCause(ctx, m.clock, m.tunables.execTimeout(ctx), errPingTimeout)
	defer cancel()
	start := m.clock.Now()
	err := m.runtime.Ping(pingCtx)
	switch {
	case err == nil:
	case ctx.Err() == nil && errors.Is(context.Cause(pingCtx), errPingTimeout):
		err = fmt.Errorf("%w: the backend did not answer a ping within exec-timeout", sandbox.ErrRuntimeUnavailable)
	default:
		if !errors.Is(err, sandbox.ErrRuntimeUnavailable) {
			err = fmt.Errorf("%w: ping: %w", sandbox.ErrRuntimeUnavailable, err)
		}
		if ctxErr := ctx.Err(); ctxErr != nil && !errors.Is(err, ctxErr) {
			err = fmt.Errorf("%w: %w", ctxErr, err)
		}
	}
	m.recordRuntime(ctx, "ping", start, err)
	if err != nil {
		m.logger.DebugContext(ctx, "sandbox backend ping failed",
			"duration_ms", m.clock.Now().Sub(start).Milliseconds(), "cause", err.Error())
	}
	return err
}
