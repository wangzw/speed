package manager

import (
	"context"
	"fmt"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// A dashboard or an alert rule written against one of these names stops
// matching when it changes, so they are fixed here. The three gauges are
// registered by registerGauges; this file only names them.
const (
	meterName = "credential"

	renewalsInstrument        = "credential.renewals"
	refreshesInstrument       = "credential.refreshes"
	signaturesInstrument      = "credential.signatures"
	renewalDurationInstrument = "credential.renewal.duration"

	credentialsGauge        = "credential.credentials" //nolint:gosec // G101 reads "cred" in the name; the value is a metric name.
	holdersGauge            = "credential.holders"
	revocationsPendingGauge = "credential.revocations.pending"

	kindAttribute    = "kind"
	outcomeAttribute = "outcome"
)

// The outcomes of a renewal. The outcomes of a refresh and of a signature are
// set by the code that records them.
const (
	renewalOK        = "ok"
	renewalRetry     = "retry"
	renewalRejected  = "rejected"
	renewalBadParams = "bad-params"
	renewalCanceled  = "canceled"
)

// instruments are the synchronous instruments of the credential meter.
type instruments struct {
	renewals        metric.Int64Counter
	refreshes       metric.Int64Counter
	signatures      metric.Int64Counter
	renewalDuration metric.Float64Histogram
}

func newInstruments(meter metric.Meter) (instruments, error) {
	var in instruments
	var err error
	if in.renewals, err = meter.Int64Counter(renewalsInstrument,
		metric.WithUnit("{renewal}"),
		metric.WithDescription("Renewals of values, by kind and outcome")); err != nil {
		return instruments{}, fmt.Errorf("creating the %s counter: %w", renewalsInstrument, err)
	}
	if in.refreshes, err = meter.Int64Counter(refreshesInstrument,
		metric.WithUnit("{refresh}"),
		metric.WithDescription("Refreshes of directory credentials, by kind and outcome")); err != nil {
		return instruments{}, fmt.Errorf("creating the %s counter: %w", refreshesInstrument, err)
	}
	if in.signatures, err = meter.Int64Counter(signaturesInstrument,
		metric.WithUnit("{signature}"),
		metric.WithDescription("Signatures made with signing credentials, by kind and outcome")); err != nil {
		return instruments{}, fmt.Errorf("creating the %s counter: %w", signaturesInstrument, err)
	}
	if in.renewalDuration, err = meter.Float64Histogram(renewalDurationInstrument,
		metric.WithUnit("s"),
		metric.WithDescription("How long one renewal took, by kind")); err != nil {
		return instruments{}, fmt.Errorf("creating the %s histogram: %w", renewalDurationInstrument, err)
	}
	return in, nil
}

// recordRenewal counts one renewal of a credential of kind that ended with
// outcome and records the seconds from start to the clock's present reading.
func (m *manager) recordRenewal(ctx context.Context, kind, outcome string, start time.Time) {
	m.inst.renewals.Add(ctx, 1, metric.WithAttributes(
		attribute.String(kindAttribute, kind),
		attribute.String(outcomeAttribute, outcome)))
	m.inst.renewalDuration.Record(ctx, m.clock.Now().Sub(start).Seconds(), metric.WithAttributes(
		attribute.String(kindAttribute, kind)))
}

// recordRefresh counts one refresh of a directory credential of kind.
func (m *manager) recordRefresh(ctx context.Context, kind, outcome string) {
	m.inst.refreshes.Add(ctx, 1, metric.WithAttributes(
		attribute.String(kindAttribute, kind),
		attribute.String(outcomeAttribute, outcome)))
}

// recordSignature counts one signature request on a credential of kind.
func (m *manager) recordSignature(ctx context.Context, kind, outcome string) {
	m.inst.signatures.Add(ctx, 1, metric.WithAttributes(
		attribute.String(kindAttribute, kind),
		attribute.String(outcomeAttribute, outcome)))
}
