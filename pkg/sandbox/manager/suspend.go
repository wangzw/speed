package manager

import (
	"context"

	"github.com/vislake/speed/pkg/sandbox"
)

func (m *manager) Suspend(context.Context, string, sandbox.SuspendOptions) error {
	return errNotImplemented
}
