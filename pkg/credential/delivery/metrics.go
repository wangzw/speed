package delivery

import (
	"context"
	"fmt"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// A dashboard or an alert rule written against one of these names stops
// matching when it changes, so they are fixed here. The gauge is registered by
// registerGauges; this file only names it.
const (
	meterName = "credential"

	deliveriesInstrument     = "credential.deliveries"
	helperRequestsInstrument = "credential.helper.requests"
	deliveriesPendingGauge   = "credential.deliveries.pending"

	carrierAttribute  = "carrier"
	formAttribute     = "form"
	protocolAttribute = "protocol"
	outcomeAttribute  = "outcome"
)

// instruments are the synchronous instruments of the credential meter.
type instruments struct {
	deliveries     metric.Int64Counter
	helperRequests metric.Int64Counter
}

func newInstruments(meter metric.Meter) (instruments, error) {
	var in instruments
	var err error
	if in.deliveries, err = meter.Int64Counter(deliveriesInstrument,
		metric.WithUnit("{delivery}"),
		metric.WithDescription("Deliveries of files and helper programs, by carrier, form and outcome")); err != nil {
		return instruments{}, fmt.Errorf("creating the %s counter: %w", deliveriesInstrument, err)
	}
	if in.helperRequests, err = meter.Int64Counter(helperRequestsInstrument,
		metric.WithUnit("{request}"),
		metric.WithDescription("Calls answered for helper programs, by protocol and outcome")); err != nil {
		return instruments{}, fmt.Errorf("creating the %s counter: %w", helperRequestsInstrument, err)
	}
	return in, nil
}

// recordDelivery counts one delivery of a file or helper program of form to an
// environment of carrier that ended with outcome.
func (d *deliverer) recordDelivery(ctx context.Context, carrier, form, outcome string) {
	d.inst.deliveries.Add(ctx, 1, metric.WithAttributes(
		attribute.String(carrierAttribute, carrier),
		attribute.String(formAttribute, form),
		attribute.String(outcomeAttribute, outcome)))
}

// recordHelperRequest counts one call of a helper program under protocol that
// ended with outcome.
func (d *deliverer) recordHelperRequest(ctx context.Context, protocol, outcome string) {
	d.inst.helperRequests.Add(ctx, 1, metric.WithAttributes(
		attribute.String(protocolAttribute, protocol),
		attribute.String(outcomeAttribute, outcome)))
}
