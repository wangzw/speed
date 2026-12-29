package manager

import (
	"context"

	"go.opentelemetry.io/otel/metric"
)

// reconcileState carries what reconciliation keeps between rounds. Its zero
// value is ready to use.
type reconcileState struct{} //nolint:unused // referenced only by the manager recon field, which has no reader

func (m *manager) reconcileOnce(context.Context) error { //nolint:unused // no caller in this package
	return errNotImplemented
}

// registerGauges registers nothing and returns a nil registration, so the
// assembly's Start does not wait for reconciliation.
func (m *manager) registerGauges(metric.Meter) (metric.Registration, error) { //nolint:unused // no caller in this package
	return nil, nil
}
