package delivery

import (
	"context"

	"go.opentelemetry.io/otel/metric"

	"github.com/vislake/speed/pkg/credential"
)

type stubConverger struct{}

func newConverger(*deliverer) converger { return stubConverger{} }

func (stubConverger) converge(context.Context, Environment, bool) error { return errNotImplemented }

type stubLeaser struct{}

func newLeaser(*deliverer) leaser { return stubLeaser{} }

func (stubLeaser) acquire(context.Context, Environment, bool) (heldLease, error) {
	return nil, errNotImplemented
}

// stubHolderQueue holds nothing: push drops the environment and drain finds
// the queue empty.
type stubHolderQueue struct{}

func newHolderQueue(*deliverer) holderQueue { return stubHolderQueue{} }

func (stubHolderQueue) push(string, Environment) {}

func (stubHolderQueue) drain(context.Context) error { return nil }

func (*deliverer) Sync(context.Context, Environment) error { return errNotImplemented }

// HolderChanged does nothing: it has no result to carry an error in.
func (*deliverer) HolderChanged(context.Context, string, credential.Holder) {}

func (*deliverer) convergeRound(context.Context) error { return errNotImplemented }

func (*deliverer) livenessRound(context.Context) error { return errNotImplemented }

// registerGauges registers nothing and returns a nil registration.
func (*deliverer) registerGauges(metric.Meter) (metric.Registration, error) { return nil, nil }
