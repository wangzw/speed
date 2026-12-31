package manager

import "go.opentelemetry.io/otel/metric"

// registerGauges registers nothing and returns a nil registration, so the
// module's Start does not wait for the renewal code.
func (m *manager) registerGauges(metric.Meter) (metric.Registration, error) { return nil, nil }
