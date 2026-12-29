package manager

import (
	"context"
	"fmt"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

const (
	sandboxesInstrument = "sandbox.sandboxes"
	stateAttribute      = "state"

	// A tombstone is a sandbox being destroyed.
	gaugeStateRunning    = "running"
	gaugeStateSuspended  = "suspended"
	gaugeStateDestroying = "destroying"
)

// registerGauges registers the sandbox.sandboxes gauge on meter, which reports
// the row counts of the latest successful reconciliation read. A nil meter
// registers nothing and returns a nil registration.
func (m *manager) registerGauges(meter metric.Meter) (metric.Registration, error) {
	if meter == nil {
		return nil, nil
	}
	gauge, err := meter.Int64ObservableGauge(sandboxesInstrument,
		metric.WithUnit("{sandbox}"),
		metric.WithDescription("Sandbox rows by state, as the latest reconciliation round read them"))
	if err != nil {
		return nil, fmt.Errorf("creating the %s gauge: %w", sandboxesInstrument, err)
	}
	running := metric.WithAttributes(attribute.String(stateAttribute, gaugeStateRunning))
	suspended := metric.WithAttributes(attribute.String(stateAttribute, gaugeStateSuspended))
	destroying := metric.WithAttributes(attribute.String(stateAttribute, gaugeStateDestroying))
	registration, err := meter.RegisterCallback(func(_ context.Context, o metric.Observer) error {
		counts, ok := m.recon.latestCounts()
		if !ok {
			return nil
		}
		o.ObserveInt64(gauge, counts.Running, running)
		o.ObserveInt64(gauge, counts.Suspended, suspended)
		o.ObserveInt64(gauge, counts.Destroying, destroying)
		return nil
	}, gauge)
	if err != nil {
		return nil, fmt.Errorf("registering the %s gauge: %w", sandboxesInstrument, err)
	}
	return registration, nil
}
