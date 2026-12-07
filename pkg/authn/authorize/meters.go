package authorize

import (
	"context"
	"fmt"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/vislake/speed/pkg/observability"
)

const (
	meterName               = "authn"
	auditFailuresInstrument = "authn.audit.write-failures"
	mandatoryAttribute      = "mandatory"
)

type meters struct {
	auditFailures metric.Int64Counter
}

func newMeters(provider observability.MeterProvider) (*meters, error) {
	counter, err := provider.Meter(meterName).Int64Counter(auditFailuresInstrument,
		metric.WithUnit("{failure}"),
		metric.WithDescription("Audit rows that could not be written, by whether the action required one"))
	if err != nil {
		return nil, fmt.Errorf("creating the %s counter: %w", auditFailuresInstrument, err)
	}
	return &meters{auditFailures: counter}, nil
}

func (m *meters) auditFailed(ctx context.Context) {
	if m == nil || m.auditFailures == nil {
		return
	}
	m.auditFailures.Add(ctx, 1, metric.WithAttributes(attribute.Bool(mandatoryAttribute, false)))
}
