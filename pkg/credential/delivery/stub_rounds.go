package delivery

import (
	"context"

	"go.opentelemetry.io/otel/metric"
)

func (*deliverer) convergeRound(context.Context) error { return errNotImplemented }

func (*deliverer) livenessRound(context.Context) error { return errNotImplemented }

// registerGauges registers nothing and returns a nil registration.
func (*deliverer) registerGauges(metric.Meter) (metric.Registration, error) { return nil, nil }
