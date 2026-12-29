package manager

import "go.opentelemetry.io/otel/metric"

// registerGauges registers nothing and returns a nil registration.
func (m *manager) registerGauges(metric.Meter) (metric.Registration, error) { //nolint:unused // no caller in this package
	return nil, nil
}
