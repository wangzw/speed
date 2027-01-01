package manager

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"

	"github.com/vislake/speed/pkg/clock"
	"github.com/vislake/speed/pkg/sandbox"
	"github.com/vislake/speed/pkg/tenant"
)

const (
	defaultPageLimit = 50
	maxPageLimit     = 200
)

// tenantOf returns the tenant the context carries. A context without one is an
// internal error that wraps no sentinel.
func tenantOf(ctx context.Context) (string, error) {
	id, ok := tenant.FromContext(ctx)
	if !ok {
		return "", errors.New("sandbox.manager: the context carries no tenant")
	}
	return string(id), nil
}

// cleanupContext returns a context that keeps ctx's values but not its
// cancellation, limited by exec-timeout. Revoking, returning slots and handing
// back a lease run under it.
func (m *manager) cleanupContext(ctx context.Context) (context.Context, context.CancelFunc) {
	detached := context.WithoutCancel(ctx)
	return clock.WithTimeout(detached, m.clock, m.tunables.execTimeout(detached))
}

// pageOf validates the Limit and After of a list query and returns the number
// of items the page holds: 50 for zero, at most 200. A negative Limit, or an
// After that is not the canonical lower-case text of a UUID, wraps
// ErrInvalidRequest.
func pageOf(limit int, after string) (int, error) {
	if limit < 0 {
		return 0, fmt.Errorf("%w: limit %d is negative", sandbox.ErrInvalidRequest, limit)
	}
	if after != "" {
		parsed, err := uuid.Parse(after)
		if err != nil || parsed.String() != after {
			return 0, fmt.Errorf("%w: after %q is not a canonical lower-case UUID", sandbox.ErrInvalidRequest, after)
		}
	}
	switch {
	case limit == 0:
		return defaultPageLimit, nil
	case limit > maxPageLimit:
		return maxPageLimit, nil
	}
	return limit, nil
}

// runtimeErr classifies the error of a backend call. Nil stays nil; a mount
// refusal without a *sandbox.MountNotAllowedError is put inside one with empty
// fields first; an ended ctx gives an error wrapping ctx's error; an error that
// already wraps a sentinel is returned as is; anything else wraps
// ErrRuntimeUnavailable.
func runtimeErr(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	if _, typed := errors.AsType[*sandbox.MountNotAllowedError](err); !typed && errors.Is(err, sandbox.ErrMountNotAllowed) {
		err = &sandbox.MountNotAllowedError{Err: err}
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return fmt.Errorf("%w: %w", ctxErr, err)
	}
	for _, s := range sentinelOutcomes {
		if errors.Is(err, s.err) {
			return err
		}
	}
	return fmt.Errorf("%w: %w", sandbox.ErrRuntimeUnavailable, err)
}
