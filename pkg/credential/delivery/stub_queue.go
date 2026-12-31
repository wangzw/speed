package delivery

import (
	"context"

	"github.com/vislake/speed/pkg/credential"
)

// stubHolderQueue holds nothing: push drops the environment and drain finds
// the queue empty.
type stubHolderQueue struct{}

func newHolderQueue(*deliverer) holderQueue { return stubHolderQueue{} }

func (stubHolderQueue) push(string, Environment) {}

func (stubHolderQueue) drain(context.Context) error { return nil }

// HolderChanged does nothing: it has no result to carry an error in.
func (*deliverer) HolderChanged(context.Context, string, credential.Holder) {}
