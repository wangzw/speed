package manager

import (
	"context"

	"go.opentelemetry.io/otel/metric"
)

type stubRevoker struct{}

func newRevoker(*manager) revoker { return stubRevoker{} }

func (stubRevoker) revokeMarked(context.Context, string, revokeSelector) error {
	return errNotImplemented
}

func (m *manager) renewRound(context.Context) error { return errNotImplemented }

// registerGauges registers nothing and returns a nil registration, so the
// module's Start does not wait for the renewal code.
func (m *manager) registerGauges(metric.Meter) (metric.Registration, error) { return nil, nil }
