package delivery

import (
	"context"
	"fmt"
	"maps"
	"sync"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// pendingTally holds what the latest convergence round counted: for each
// carrier kind, the environments the round judged to need a convergence. The
// zero value has counted nothing. It is safe for concurrent use.
type pendingTally struct {
	mu      sync.Mutex
	counted bool
	byKind  map[string]int64
}

// tallyKeeper is what a converger implements when it keeps the tally of the
// convergence rounds.
type tallyKeeper interface {
	tally() *pendingTally
}

var _ tallyKeeper = (*convergeEngine)(nil)

// store replaces the counts with those of a round that ran to its end.
func (t *pendingTally) store(byKind map[string]int64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.counted = true
	t.byKind = maps.Clone(byKind)
}

// latest returns a copy of the counts of the latest round; ok is false before
// any round has ended.
func (t *pendingTally) latest() (byKind map[string]int64, ok bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return maps.Clone(t.byKind), t.counted
}

// registerGauges registers the credential.deliveries.pending gauge on meter,
// which reports what the latest convergence round counted and reads no
// database. A nil meter registers nothing and returns a nil registration.
func (d *deliverer) registerGauges(meter metric.Meter) (metric.Registration, error) {
	if meter == nil {
		return nil, nil
	}
	gauge, err := meter.Int64ObservableGauge(deliveriesPendingGauge,
		metric.WithUnit("{environment}"),
		metric.WithDescription("Environments the latest convergence round found to need a convergence, by carrier"))
	if err != nil {
		return nil, fmt.Errorf("creating the %s gauge: %w", deliveriesPendingGauge, err)
	}
	registration, err := meter.RegisterCallback(func(_ context.Context, o metric.Observer) error {
		keeper, ok := d.converger.(tallyKeeper)
		if !ok {
			return nil
		}
		counts, ran := keeper.tally().latest()
		if !ran {
			return nil
		}
		for kind, n := range counts {
			o.ObserveInt64(gauge, n, metric.WithAttributes(attribute.String(carrierAttribute, kind)))
		}
		return nil
	}, gauge)
	if err != nil {
		return nil, fmt.Errorf("registering the %s gauge: %w", deliveriesPendingGauge, err)
	}
	return registration, nil
}
